package controlapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/claudecli"
	"github.com/QuantumNous/astrlink/core/internal/codingplan"
	"github.com/QuantumNous/astrlink/core/internal/providerapi"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/servicemodel"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/subscription"
	"github.com/QuantumNous/astrlink/core/internal/vertexauth"
)

type ServiceModelProber interface {
	ProbeService(context.Context, contract.Service, contract.ProtocolID) (servicemodel.Discovery, error)
	ProbeHTTP(context.Context, contract.ServiceID, contract.ServiceKind, contract.HTTPConnection, []byte, contract.ProtocolID) (servicemodel.Discovery, error)
}

type serviceCreateRequest struct {
	Proxy                     json.RawMessage         `json:"proxy,omitempty"`
	ResponsesWebSocketEnabled json.RawMessage         `json:"responses_websocket_enabled,omitempty"`
	ModelRedirects            json.RawMessage         `json:"model_redirects,omitempty"`
	ModelProtocols            json.RawMessage         `json:"model_protocols,omitempty"`
	FailurePolicy             *contract.FailurePolicy `json:"failure_policy,omitempty"`
	Name                      string                  `json:"name"`
	Kind                      *contract.ServiceKind   `json:"kind"`
	Enabled                   json.RawMessage         `json:"enabled,omitempty"`
	PrivacyTrusted            json.RawMessage         `json:"privacy_trusted,omitempty"`
	Models                    json.RawMessage         `json:"models,omitempty"`
	HTTP                      json.RawMessage         `json:"http,omitempty"`
	Capabilities              json.RawMessage         `json:"capabilities,omitempty"`
	// Plugin names the plugin that adapts a provider of kind plugin.
	Plugin *contract.ServicePlugin `json:"plugin,omitempty"`
	// SubscriptionMode picks how a Claude subscription signs in; without it a
	// new Claude subscription is official.
	SubscriptionMode *contract.SubscriptionMode `json:"subscription_mode,omitempty"`
}

type serviceHTTPInput struct {
	BaseURL       string                        `json:"base_url"`
	Auth          json.RawMessage               `json:"auth"`
	Credential    json.RawMessage               `json:"credential,omitempty"`
	ModelListPath string                        `json:"model_list_path,omitempty"`
	Vertex        *contract.VertexConnection    `json:"vertex,omitempty"`
	KeyStrategy   *contract.KeyRotationStrategy `json:"key_strategy,omitempty"`
	Keys          json.RawMessage               `json:"keys,omitempty"`
}

type serviceKeyInput struct {
	ID                   string `json:"id,omitempty"`
	Label                string `json:"label,omitempty"`
	Enabled              *bool  `json:"enabled,omitempty"`
	Secret               string `json:"secret,omitempty"`
	KeepSingleCredential bool   `json:"keep_single_credential,omitempty"`
	ClearRisk            bool   `json:"clear_risk,omitempty"`
}

type servicePageResponse struct {
	Items      []any   `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (handler *Handler) publicService(service contract.Service) contract.Service {
	if !service.Kind.IsSubscription() || service.Subscription == nil {
		return service
	}
	connection := *service.Subscription
	// The stored plan only places the account in a package, and packages are
	// read from their own route.
	connection.PlanType = ""
	if handler.subscriptions != nil {
		connection.AuthorizationBoundary = handler.subscriptions.AuthorizationBoundary()
	}
	service.Subscription = &connection
	return service
}

// serviceDetail is the operator's single-service read. It adds the saved API
// key's last characters (and per-key hints / live cooldowns for multi-key
// pools) so the editor can show key status; hints and cooldowns are derived
// dynamically on read and never persisted.
type serviceDetail struct {
	contract.Service
	HTTP *serviceHTTPDetail `json:"http,omitempty"`
}

type serviceHTTPDetail struct {
	contract.HTTPConnection
	CredentialHint string             `json:"credential_hint,omitempty"`
	Keys           []serviceKeyDetail `json:"keys,omitempty"`
}

type serviceKeyDetail struct {
	contract.ServiceKey
	CredentialHint string     `json:"credential_hint,omitempty"`
	CooldownUntil  *time.Time `json:"cooldown_until,omitempty"`
}

func (handler *Handler) serviceKeyPoolInspector() ServiceKeyPoolInspector {
	if inspector, ok := handler.rateLimits.(ServiceKeyPoolInspector); ok && inspector != nil {
		return inspector
	}
	if inspector, ok := handler.modelResolver.(ServiceKeyPoolInspector); ok && inspector != nil {
		return inspector
	}
	return nil
}

func (handler *Handler) serviceKeyPoolDetail(request *http.Request, service contract.Service) serviceDetail {
	isOperator := requestRole(request) >= RoleOperator
	secrets, hasSecrets := handler.serviceStore.(secretstore.SecretStore)
	var cooldowns map[string]time.Time
	if inspector := handler.serviceKeyPoolInspector(); inspector != nil {
		cooldowns = inspector.ServiceKeyCooldowns(service.ID)
	}
	keyDetails := make([]serviceKeyDetail, len(service.HTTP.Keys))
	for index, key := range service.HTTP.Keys {
		detail := serviceKeyDetail{ServiceKey: key}
		if isOperator && hasSecrets && key.CredentialRef != "" {
			if secret, err := secrets.Get(request.Context(), secretstore.Ref(key.CredentialRef)); err == nil {
				detail.CredentialHint = contract.CredentialHint(secret)
				clear(secret)
			}
		}
		if until, ok := cooldowns[key.ID]; ok && !until.IsZero() {
			u := until.UTC()
			detail.CooldownUntil = &u
		}
		keyDetails[index] = detail
	}
	httpCopy := *service.HTTP
	httpCopy.Keys = nil
	return serviceDetail{
		Service: service,
		HTTP: &serviceHTTPDetail{
			HTTPConnection: httpCopy,
			Keys:           keyDetails,
		},
	}
}

func (handler *Handler) serviceDetail(request *http.Request, service contract.Service) any {
	service = handler.publicService(service)
	if service.HTTP == nil {
		return service
	}
	if len(service.HTTP.Keys) > 0 {
		return handler.serviceKeyPoolDetail(request, service)
	}
	if requestRole(request) < RoleOperator || service.HTTP.CredentialRef == "" {
		return service
	}
	if service.HTTP.Auth.Scheme == contract.AuthSchemeGoogleServiceAccount && service.HTTP.Vertex != nil {
		return service
	}
	secrets, ok := handler.serviceStore.(secretstore.SecretStore)
	if !ok {
		return service
	}
	secret, err := secrets.Get(request.Context(), secretstore.Ref(service.HTTP.CredentialRef))
	defer clear(secret)
	if err != nil {
		return service
	}
	if service.Kind == contract.ServiceKindVertex && service.HTTP.Auth.Scheme == contract.AuthSchemeGoogleServiceAccount {
		vertex := &contract.VertexConnection{ProjectID: vertexauth.ProjectID(secret), Location: contract.VertexLocation(service.HTTP.BaseURL)}
		base, _ := url.Parse(service.HTTP.BaseURL)
		if base != nil && vertex.Validate() == nil && strings.TrimRight(providerapi.BaseURL(service.Kind, contract.ProtocolGoogleGenerateContent, base).String(), "/") == vertex.BaseURL() {
			connection := *service.HTTP
			connection.Vertex, connection.BaseURL = vertex, vertex.BaseURL()
			service.HTTP = &connection
		}
		return service
	}
	hint := contract.CredentialHint(secret)
	if hint == "" {
		return service
	}
	return serviceDetail{
		Service: service,
		HTTP:    &serviceHTTPDetail{HTTPConnection: *service.HTTP, CredentialHint: hint},
	}
}

type authorizationStartRequest struct {
	Flow *contract.AuthorizationFlow `json:"flow"`
}

func (handler *Handler) registerServiceRoutes() {
	handler.mux.HandleFunc(ServicesPath, handler.authenticated(handler.serviceCollection, RoleObserver))
	handler.mux.HandleFunc(ServicesPath+"/", handler.authenticatedBy(handler.serviceItem, serviceItemRole))
	handler.mux.HandleFunc(ServiceModelProbesPath, handler.authenticated(handler.probeDraftServiceModels, RoleOperator))
	handler.mux.HandleFunc(ServiceProxyProbesPath, handler.authenticated(handler.probeServiceProxy, RoleOperator))
}

// serviceItemRole lets observers read a service and its usage and risk
// events. The OAuth authorization session carries device codes and sign-in
// URLs, so every method on it is operator-only, like all writes.
func serviceItemRole(request *http.Request) Role {
	if isSafeMethod(request.Method) && !strings.HasSuffix(request.URL.Path, "/authorization") {
		return RoleObserver
	}
	return RoleOperator
}

func (handler *Handler) serviceCollection(writer http.ResponseWriter, request *http.Request) {
	switch request.Method {
	case http.MethodGet:
		handler.listServices(writer, request)
	case http.MethodPost:
		handler.createService(writer, request)
	default:
		writer.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are allowed")
	}
}

func (handler *Handler) serviceItem(writer http.ResponseWriter, request *http.Request) {
	rest := strings.TrimPrefix(request.URL.Path, ServicesPath+"/")
	parts := strings.Split(rest, "/")
	if len(parts) < 1 || parts[0] == "" {
		writeError(writer, http.StatusNotFound, "not_found", "control API path not found")
		return
	}
	id, ok := parseServiceID(writer, parts[0])
	if !ok {
		return
	}
	if len(parts) == 3 {
		if parts[1] == "usage" && parts[2] == "reset-credits" {
			if request.Method != http.MethodGet {
				writeMethodNotAllowed(writer, http.MethodGet)
				return
			}
			handler.getServiceResetCredits(writer, request, id)
			return
		}
		if parts[1] == "usage" && parts[2] == "reset" {
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.resetServiceUsage(writer, request, id)
			return
		}
		if parts[1] == "risk" && parts[2] == "clear" {
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.clearServiceRisk(writer, request, id)
			return
		}
		writeError(writer, http.StatusNotFound, "not_found", "control API path not found")
		return
	}
	if len(parts) == 4 && parts[1] == "keys" && parts[3] == "clear-risk" {
		if request.Method != http.MethodPost {
			writeMethodNotAllowed(writer, http.MethodPost)
			return
		}
		keyID, keyOK := parseServiceKeyID(writer, parts[2])
		if !keyOK {
			return
		}
		handler.clearServiceKeyRisk(writer, request, id, keyID)
		return
	}
	if len(parts) > 2 {
		writeError(writer, http.StatusNotFound, "not_found", "control API path not found")
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "authorization":
			handler.serviceAuthorization(writer, request, id)
		case "logout":
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.logoutService(writer, request, id)
		case "probe-models":
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.probeServiceModels(writer, request, id)
		case "test":
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.testService(writer, request, id)
		case "probe-responses":
			if request.Method != http.MethodPost {
				writeMethodNotAllowed(writer, http.MethodPost)
				return
			}
			handler.probeServiceResponses(writer, request, id)
		case "usage":
			if request.Method != http.MethodGet {
				writeMethodNotAllowed(writer, http.MethodGet)
				return
			}
			handler.getServiceUsage(writer, request, id)
		case "risk-events":
			if request.Method != http.MethodGet {
				writeMethodNotAllowed(writer, http.MethodGet)
				return
			}
			handler.listServiceRiskEvents(writer, request, id)
		default:
			writeError(writer, http.StatusNotFound, "not_found", "control API path not found")
		}
		return
	}
	switch request.Method {
	case http.MethodGet:
		handler.getService(writer, request, id)
	case http.MethodPatch:
		handler.patchService(writer, request, id)
	case http.MethodDelete:
		handler.deleteService(writer, request, id)
	default:
		writer.Header().Set("Allow", http.MethodGet+", "+http.MethodPatch+", "+http.MethodDelete)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "only GET, PATCH, and DELETE are allowed")
	}
}

func (handler *Handler) listServices(writer http.ResponseWriter, request *http.Request) {
	options, err := parseServiceListOptions(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_query", "service list query is invalid")
		return
	}
	page, err := handler.serviceStore.ListServices(request.Context(), options)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	response := servicePageResponse{Items: make([]any, 0, len(page.Items))}
	for _, item := range page.Items {
		service := handler.publicService(item.Service)
		if service.HTTP != nil && len(service.HTTP.Keys) > 0 {
			response.Items = append(response.Items, handler.serviceKeyPoolDetail(request, service))
			continue
		}
		response.Items = append(response.Items, service)
	}
	if page.NextCursor != "" {
		response.NextCursor = &page.NextCursor
	}
	writeJSON(writer, http.StatusOK, response)
}

func (handler *Handler) createService(writer http.ResponseWriter, request *http.Request) {
	if !requireMediaType(writer, request) {
		return
	}
	var input serviceCreateRequest
	if !decodeControlJSON(writer, request, &input) {
		return
	}
	if input.Kind == nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "kind is required")
		return
	}
	id, err := handler.newServiceID()
	if err != nil || id.Validate() != nil {
		writeError(writer, http.StatusInternalServerError, "service_id_unavailable", "could not allocate a service id")
		return
	}
	enabled := true
	if input.Enabled != nil {
		if isJSONNull(input.Enabled) || strictUnmarshal(input.Enabled, &enabled) != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "enabled must be a boolean")
			return
		}
	}
	now := time.Now().UTC()
	service := contract.Service{
		ID: id, Name: input.Name, Kind: *input.Kind, Enabled: enabled, FailurePolicy: input.FailurePolicy,
		Plugin: input.Plugin, CreatedAt: now, UpdatedAt: now,
	}
	if input.ResponsesWebSocketEnabled != nil {
		var enabled bool
		if isJSONNull(input.ResponsesWebSocketEnabled) || strictUnmarshal(input.ResponsesWebSocketEnabled, &enabled) != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "responses_websocket_enabled must be a boolean")
			return
		}
		service.ResponsesWebSocketEnabled = &enabled
	}
	if input.PrivacyTrusted != nil {
		if isJSONNull(input.PrivacyTrusted) || strictUnmarshal(input.PrivacyTrusted, &service.PrivacyTrusted) != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "privacy_trusted must be a boolean")
			return
		}
	}
	if input.ModelRedirects != nil {
		redirects, err := decodeServiceModelRedirects(input.ModelRedirects)
		if err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
			return
		}
		service.ModelRedirects = redirects
	}
	if input.ModelProtocols != nil {
		protocols, err := decodeServiceModelProtocols(*input.Kind, input.ModelProtocols)
		if err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
			return
		}
		service.ModelProtocols = protocols
	}
	models, err := decodeServiceModels(input.Models)
	if err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "models violate the service contract")
		return
	}
	service.Models = models
	if input.SubscriptionMode != nil && !input.Kind.IsSubscription() {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "subscription_mode is only valid for subscription services")
		return
	}
	credential := storage.CredentialMutation{}
	switch {
	case input.Kind.IsSubscription():
		if handler.subscriptions == nil {
			writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
			return
		}
		if input.HTTP != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "subscription services do not accept http")
			return
		}
		service.Capabilities = input.Kind.SubscriptionProvider().Capabilities()
		if input.Capabilities != nil {
			capabilities, decodeErr := decodeServiceCapabilities(input.Capabilities)
			if decodeErr != nil {
				writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "capabilities violate the service contract")
				return
			}
			if err := handler.validateServiceCapabilities(*input.Kind, capabilities); err != nil {
				writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
				return
			}
			service.Capabilities = capabilities
		}
		mode, ok := newSubscriptionMode(input.Kind.SubscriptionProvider(), input.SubscriptionMode)
		if !ok {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "subscription_mode is unsupported by this provider")
			return
		}
		service.Subscription = &contract.SubscriptionConnection{
			Provider:              input.Kind.SubscriptionProvider(),
			Status:                contract.SubscriptionStatusDisconnected,
			Mode:                  mode,
			AuthorizationBoundary: handler.subscriptions.AuthorizationBoundary(),
		}
	case input.Kind.IsHTTP():
		connection, capabilities, mutation, decodeErr := decodeServiceHTTP(id, input.HTTP, input.Capabilities)
		if decodeErr != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "http service configuration violates the contract")
			return
		}
		defer clearCredentialMutation(&mutation)
		if err := handler.validateServiceCapabilities(*input.Kind, capabilities); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
			return
		}
		service.HTTP = &connection
		service.Capabilities = capabilities
		credential = mutation
		if _, err := handler.applyTaskProvider(&service); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
			return
		}
		if err := handler.checkRelayKey(request.Context(), service, credential); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_service", err.Error())
			return
		}
	default:
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service", "service kind is unsupported")
		return
	}
	if err := applyServiceProxyInput(&service, &credential, input.Proxy); err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_proxy", err.Error())
		return
	}
	record, err := handler.serviceStore.CreateService(request.Context(), service, credential)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	writer.Header().Set("Location", ServicesPath+"/"+string(record.Service.ID))
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusCreated, handler.serviceDetail(request, record.Service))
}

func (handler *Handler) getService(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusOK, handler.serviceDetail(request, record.Service))
}

func (handler *Handler) patchService(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if !requireMediaType(writer, request) {
		return
	}
	expectedETag := request.Header.Get("If-Match")
	if expectedETag == "" {
		writeError(writer, http.StatusBadRequest, "if_match_required", "If-Match is required")
		return
	}
	current, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if current.ETag != expectedETag {
		handler.writeStoreError(writer, storage.ErrPrecondition)
		return
	}
	var patch map[string]json.RawMessage
	if !decodeControlJSON(writer, request, &patch) {
		return
	}
	service, credential, clearedKeyCooldowns, err := applyServicePatch(current.Service, patch)
	if err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_patch", "service patch violates the contract")
		return
	}
	defer clearCredentialMutation(&credential)
	if err := handler.validateServiceCapabilities(service.Kind, service.Capabilities); err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_patch", err.Error())
		return
	}
	if _, err := handler.applyTaskProvider(&service); err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_patch", err.Error())
		return
	}
	if err := handler.checkRelayKey(request.Context(), service, credential); err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_patch", err.Error())
		return
	}
	record, err := handler.serviceStore.UpdateService(request.Context(), service, credential, expectedETag)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if inspector := handler.serviceKeyPoolInspector(); inspector != nil {
		for _, keyID := range clearedKeyCooldowns {
			inspector.ReleaseKeyRateLimits(id, keyID)
		}
	}
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusOK, handler.serviceDetail(request, record.Service))
}

func (handler *Handler) deleteService(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	expectedETag := request.Header.Get("If-Match")
	if expectedETag == "" {
		writeError(writer, http.StatusBadRequest, "if_match_required", "If-Match is required")
		return
	}
	current, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if current.ETag != expectedETag {
		handler.writeStoreError(writer, storage.ErrPrecondition)
		return
	}
	if current.Service.Kind.IsSubscription() {
		if handler.subscriptions == nil {
			writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
			return
		}
		if err := handler.subscriptions.CleanupCredentialsForDelete(request.Context(), id); err != nil {
			writeError(writer, http.StatusServiceUnavailable, accountauth.ErrCodeStoreUnavailable, "secure account credential store is unavailable")
			return
		}
	}
	if handler.pluginHost != nil {
		// A credential a plugin logged the provider in with is revoked
		// before it goes.
		handler.pluginHost.RevokePluginCredential(request.Context(), current.Service)
	}
	if err := handler.serviceStore.DeleteService(request.Context(), id, expectedETag); err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if handler.rateLimits != nil {
		handler.rateLimits.ReleaseRateLimits(id)
	}
	writer.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) serviceAuthorization(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if handler.subscriptions == nil {
		writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
		return
	}
	current, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if !current.Service.Kind.IsSubscription() {
		writeError(writer, http.StatusConflict, "service_not_subscription", "service does not support subscription authorization")
		return
	}
	switch request.Method {
	case http.MethodPost:
		var mode contract.SubscriptionMode
		if current.Service.Subscription != nil {
			mode = current.Service.Subscription.Mode
		}
		defaultFlow := contract.AuthorizationFlowBrowser
		if mode == contract.SubscriptionModeOfficial {
			defaultFlow = contract.AuthorizationFlowClaudeCLI
		}
		flow, ok := decodeAuthorizationFlow(writer, request, defaultFlow)
		if !ok {
			return
		}
		if !flow.SupportedByMode(current.Service.Kind.SubscriptionProvider(), mode) {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_authorization_flow", "authorization flow is unsupported by this provider")
			return
		}
		session, err := handler.subscriptions.BeginAuthorization(request.Context(), id, flow)
		if err != nil {
			switch {
			case errors.Is(err, subscription.ErrCredentialUnavailable), errors.Is(err, accountauth.ErrCredentialStoreUnavailable):
				writeError(writer, http.StatusServiceUnavailable, accountauth.ErrCodeStoreUnavailable, "secure account credential store is unavailable")
			case errors.Is(err, accountauth.ErrCallbackPortsUnavailable):
				writeError(
					writer,
					http.StatusServiceUnavailable,
					accountauth.ErrCodeCallbackPortsBusy,
					"OAuth callback ports 1455 and 1457 are unavailable, and Device Code login could not start",
				)
			case errors.Is(err, accountauth.ErrLoopbackCallbackUnavailable):
				writeError(
					writer,
					http.StatusUnprocessableEntity,
					accountauth.ErrCodeLoopbackCallbackUnavailable,
					"this sign-in finishes in a browser on the machine running AstrLink, which the server edition does not support yet",
				)
			case errors.Is(err, accountauth.ErrDeviceCodeUnavailable):
				writeError(
					writer,
					http.StatusUnprocessableEntity,
					accountauth.ErrCodeDeviceCodeUnavailable,
					"Device Code login is not enabled for this OpenAI account or server",
				)
			case errors.Is(err, accountauth.ErrDeviceCodeRequestFailed):
				writeError(
					writer,
					http.StatusBadGateway,
					accountauth.ErrCodeDeviceCodeRequest,
					"OpenAI Device Code login could not be started",
				)
			case errors.Is(err, claudecli.ErrNotInstalled):
				writeError(writer, http.StatusUnprocessableEntity, claudecli.ErrCodeNotInstalled, "Claude Code is not installed")
			case errors.Is(err, claudecli.ErrTooOld):
				writeError(writer, http.StatusUnprocessableEntity, claudecli.ErrCodeCLITooOld, sanitizeSubscriptionError(err))
			case errors.Is(err, claudecli.ErrLoginNoURL):
				writeError(writer, http.StatusBadGateway, claudecli.ErrCodeLoginNoURL, sanitizeSubscriptionError(err))
			case errors.Is(err, subscription.ErrOfficialUnavailable):
				writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "official Claude accounts are unavailable")
			default:
				writeError(writer, http.StatusConflict, "authorization_busy", sanitizeSubscriptionError(err))
			}
			return
		}
		writeJSON(writer, http.StatusAccepted, session)
	case http.MethodPut:
		if !requireMediaType(writer, request) {
			return
		}
		var input struct {
			SessionID contract.AuthorizationSessionID `json:"session_id"`
			Code      string                          `json:"code"`
		}
		if !decodeControlJSON(writer, request, &input) {
			return
		}
		if input.SessionID.Validate() != nil || input.Code == "" || len(input.Code) > 8192 {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_authorization_code", "session_id and authorization code are required")
			return
		}
		session, err := handler.subscriptions.CompleteAuthorizationCode(request.Context(), id, input.SessionID, input.Code)
		if err != nil {
			writeError(writer, http.StatusConflict, "authorization_code_failed", "authorization code could not be accepted; check the code and session, or sign in again")
			return
		}
		writeJSON(writer, http.StatusOK, session)
	case http.MethodGet:
		session, ok := handler.subscriptions.GetAuthorization(request.Context(), id)
		if !ok {
			writeError(writer, http.StatusNotFound, "not_found", "no authorization session exists for this service")
			return
		}
		writeJSON(writer, http.StatusOK, session)
	case http.MethodDelete:
		session, err := handler.subscriptions.CancelAuthorization(request.Context(), id)
		if err != nil {
			if errors.Is(err, accountauth.ErrSessionNotFound) {
				writeError(writer, http.StatusNotFound, "not_found", "no authorization session exists for this service")
			} else {
				writeError(writer, http.StatusConflict, "authorization_not_pending", "authorization session is not pending")
			}
			return
		}
		writeJSON(writer, http.StatusOK, session)
	default:
		writer.Header().Set("Allow", http.MethodPost+", "+http.MethodGet+", "+http.MethodPut+", "+http.MethodDelete)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "only POST, GET, PUT, and DELETE are allowed")
	}
}

func decodeAuthorizationFlow(
	writer http.ResponseWriter,
	request *http.Request,
	defaultFlow contract.AuthorizationFlow,
) (contract.AuthorizationFlow, bool) {
	request.Body = http.MaxBytesReader(writer, request.Body, maxControlBodyBytes)
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return "", false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return defaultFlow, true
	}
	if !requireMediaType(writer, request) {
		return "", false
	}
	if bytes.Equal(raw, []byte("null")) {
		writeError(
			writer,
			http.StatusUnprocessableEntity,
			"invalid_authorization_flow",
			"flow must be browser or device_code",
		)
		return "", false
	}
	var input authorizationStartRequest
	if err := strictUnmarshal(raw, &input); err != nil {
		writeError(
			writer,
			http.StatusUnprocessableEntity,
			"invalid_authorization_flow",
			"flow must be browser or device_code",
		)
		return "", false
	}
	if input.Flow == nil {
		writeError(
			writer,
			http.StatusUnprocessableEntity,
			"invalid_authorization_flow",
			"flow must be browser or device_code",
		)
		return "", false
	}
	flow := *input.Flow
	if !flow.Valid() {
		writeError(
			writer,
			http.StatusUnprocessableEntity,
			"invalid_authorization_flow",
			"flow must be browser or device_code",
		)
		return "", false
	}
	return flow, true
}

func (handler *Handler) logoutService(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	account, err := handler.subscriptions.Logout(request.Context(), id)
	if err != nil {
		if errors.Is(err, subscription.ErrNotFound) {
			writeError(writer, http.StatusNotFound, "not_found", "service not found")
		} else if errors.Is(err, subscription.ErrCredentialUnavailable) {
			writeError(writer, http.StatusServiceUnavailable, accountauth.ErrCodeStoreUnavailable, "secure account credential store is unavailable")
		} else {
			writeError(writer, http.StatusInternalServerError, "internal_error", "failed to logout service")
		}
		return
	}
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	_ = account
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusOK, handler.publicService(record.Service))
}

type serviceModelProbeResponse struct {
	ServiceID contract.ServiceID  `json:"service_id,omitempty"`
	Protocol  contract.ProtocolID `json:"protocol"`
	ModelIDs  []string            `json:"model_ids"`
	// ModelProtocols are the formats the upstream list names for models it
	// serves in exactly one.
	ModelProtocols []contract.ModelProtocol `json:"model_protocols,omitempty"`
}

type serviceModelProbeRequest struct {
	Protocol *contract.ProtocolID `json:"protocol"`
}

type draftServiceModelProbeRequest struct {
	Proxy     json.RawMessage       `json:"proxy,omitempty"`
	ServiceID *contract.ServiceID   `json:"service_id,omitempty"`
	Kind      *contract.ServiceKind `json:"kind"`
	HTTP      json.RawMessage       `json:"http"`
	Protocol  *contract.ProtocolID  `json:"protocol"`
}

type subscriptionResponsesProbeRequest struct {
	Model string `json:"model,omitempty"`
}

func (handler *Handler) probeServiceModels(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if handler.serviceModels == nil {
		writeError(writer, http.StatusServiceUnavailable, "model_probe_unavailable", "model discovery is unavailable")
		return
	}
	protocol := contract.ProtocolOpenAIModels
	if request.Body != nil && request.ContentLength != 0 {
		if !requireMediaType(writer, request) {
			return
		}
		var input serviceModelProbeRequest
		if !decodeControlJSON(writer, request, &input) {
			return
		}
		if input.Protocol == nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "protocol is required")
			return
		}
		protocol = *input.Protocol
	}
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	discovery, err := handler.serviceModels.ProbeService(request.Context(), record.Service, protocol)
	if err != nil {
		writeServiceModelProbeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, serviceModelProbeResponse{
		ServiceID: id, Protocol: protocol, ModelIDs: discovery.Models, ModelProtocols: discovery.Protocols,
	})
}

func (handler *Handler) probeDraftServiceModels(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writeMethodNotAllowed(writer, http.MethodPost)
		return
	}
	if handler.serviceModels == nil {
		writeError(writer, http.StatusServiceUnavailable, "model_probe_unavailable", "model discovery is unavailable")
		return
	}
	if !requireMediaType(writer, request) {
		return
	}
	var input draftServiceModelProbeRequest
	if !decodeControlJSON(writer, request, &input) {
		return
	}
	if input.Kind == nil || input.Protocol == nil || input.HTTP == nil || !input.Kind.IsHTTP() {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "kind, http, and protocol are required")
		return
	}
	var httpInput serviceHTTPInput
	if strictUnmarshal(input.HTTP, &httpInput) != nil || httpInput.Auth == nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "http service configuration is invalid")
		return
	}
	auth, err := decodeServiceAuth(httpInput.Auth)
	if err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "http authentication is invalid")
		return
	}
	serviceID := contract.ServiceID("service_model_probe")
	proxyService := contract.Service{ID: serviceID}
	connection := contract.HTTPConnection{BaseURL: httpInput.BaseURL, Auth: auth, ModelListPath: httpInput.ModelListPath, Vertex: httpInput.Vertex}
	if connection.ModelListPath != "" {
		if *input.Kind != contract.ServiceKindCustom {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "model_list_path is only supported for custom services")
			return
		}
		if err := contract.ValidateModelListPath(connection.ModelListPath); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", err.Error())
			return
		}
	}
	var secret []byte
	if httpInput.Credential != nil {
		if isJSONNull(httpInput.Credential) {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "credential must be an object")
			return
		}
		var credential credentialInput
		if strictUnmarshal(httpInput.Credential, &credential) != nil || credential.Secret == "" {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "credential.secret must not be empty")
			return
		}
		secret = []byte(credential.Secret)
		defer clear(secret)
	}
	if httpInput.KeyStrategy != nil {
		if !httpInput.KeyStrategy.Valid() || !auth.Scheme.SupportsMultiKey() || *input.Kind == contract.ServiceKindPlugin {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "key_strategy is invalid for this service configuration")
			return
		}
	}
	var draftKeys []serviceKeyInput
	if httpInput.Keys != nil && !isJSONNull(httpInput.Keys) {
		if strictUnmarshal(httpInput.Keys, &draftKeys) != nil || len(draftKeys) > contract.MaxServiceKeys {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "http.keys is invalid")
			return
		}
		if len(draftKeys) > 0 {
			if !auth.Scheme.SupportsMultiKey() || *input.Kind == contract.ServiceKindPlugin {
				writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "multi-key pool is not supported for this service configuration")
				return
			}
			if httpInput.Credential != nil {
				writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "cannot provide both credential and keys")
				return
			}
		}
	}
	var currentService *contract.Service
	if input.ServiceID != nil {
		if err := input.ServiceID.Validate(); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "service_id is invalid")
			return
		}
		current, err := handler.serviceStore.GetService(request.Context(), *input.ServiceID)
		if err != nil {
			handler.writeStoreError(writer, err)
			return
		}
		if !current.Service.Kind.IsHTTP() || current.Service.HTTP == nil {
			writeError(writer, http.StatusConflict, "service_not_http", "service does not have an HTTP credential")
			return
		}
		serviceID = *input.ServiceID
		proxyService = current.Service
		svcCopy := current.Service
		currentService = &svcCopy
	}
	probeContext, err := handler.bindDraftProxy(request.Context(), proxyService, input.Proxy)
	if err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_service_proxy", err.Error())
		return
	}
	if len(draftKeys) > 0 {
		type draftKeyTarget struct {
			secret          []byte
			storedKeyID     string
			storedKeyRef    string
			storedSingleRef string
		}
		targets := make([]draftKeyTarget, 0, len(draftKeys))
		defer func() {
			for index := range targets {
				clear(targets[index].secret)
			}
		}()
		seenIDs := make(map[string]struct{}, len(draftKeys))
		promotedCount := 0
		for _, entry := range draftKeys {
			if entry.ID != "" {
				if err := contract.ValidateServiceKeyID(entry.ID); err != nil {
					writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", err.Error())
					return
				}
				if _, dup := seenIDs[entry.ID]; dup {
					writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "duplicate key id in http.keys")
					return
				}
				seenIDs[entry.ID] = struct{}{}
			}
			if entry.KeepSingleCredential {
				promotedCount++
				if promotedCount > 1 || entry.Secret != "" || currentService == nil ||
					currentService.HTTP == nil || currentService.HTTP.CredentialRef == "" || currentService.HasKeyPool() {
					writeError(writer, http.StatusUnprocessableEntity, "invalid_model_probe", "keep_single_credential requires a legacy single-key service with a stored credential")
					return
				}
			}
			enabled := true
			var existing contract.ServiceKey
			var isExisting bool
			if entry.ID != "" && currentService != nil && currentService.HTTP != nil {
				existing, isExisting = currentService.HTTP.KeyByID(entry.ID)
				if isExisting {
					enabled = existing.Enabled
				}
			}
			if entry.Enabled != nil {
				enabled = *entry.Enabled
			}
			if !enabled {
				continue
			}
			switch {
			case entry.Secret != "":
				targets = append(targets, draftKeyTarget{secret: []byte(entry.Secret)})
			case entry.KeepSingleCredential:
				targets = append(targets, draftKeyTarget{storedSingleRef: currentService.HTTP.CredentialRef})
			case isExisting && existing.CredentialRef != "":
				targets = append(targets, draftKeyTarget{storedKeyID: existing.ID, storedKeyRef: existing.CredentialRef})
			}
		}
		if len(targets) == 0 {
			writeServiceModelProbeError(writer, servicemodel.ErrCredentialUnavailable)
			return
		}
		var discovery servicemodel.Discovery
		var probeErr error
		for index, target := range targets {
			attemptConn := connection
			attemptConn.CredentialRef = ""
			attemptConn.Keys = nil
			attemptConn.KeyStrategy = ""
			switch {
			case len(target.secret) > 0:
			case target.storedSingleRef != "":
				attemptConn.CredentialRef = target.storedSingleRef
			case target.storedKeyRef != "":
				attemptConn.Keys = []contract.ServiceKey{{
					ID:            target.storedKeyID,
					Enabled:       true,
					CredentialRef: target.storedKeyRef,
				}}
			}
			discovery, probeErr = handler.serviceModels.ProbeHTTP(
				probeContext, serviceID, *input.Kind, attemptConn, target.secret, *input.Protocol,
			)
			if probeErr == nil {
				break
			}
			if index+1 >= len(targets) || !servicemodel.IsKeyFallbackError(probeErr) {
				break
			}
		}
		if probeErr != nil {
			writeServiceModelProbeError(writer, probeErr)
			return
		}
		response := serviceModelProbeResponse{Protocol: *input.Protocol, ModelIDs: discovery.Models, ModelProtocols: discovery.Protocols}
		if input.ServiceID != nil {
			response.ServiceID = *input.ServiceID
		}
		writeJSON(writer, http.StatusOK, response)
		return
	}
	if currentService != nil && len(secret) == 0 {
		if auth.Scheme != contract.AuthSchemeNone {
			connection.CredentialRef = currentService.HTTP.CredentialRef
		}
		if httpInput.Keys == nil && auth.Scheme.SupportsMultiKey() && *input.Kind != contract.ServiceKindPlugin {
			connection.Keys = currentService.HTTP.EffectiveKeys()
			connection.KeyStrategy = currentService.HTTP.KeyStrategy
		}
	}
	discovery, err := handler.serviceModels.ProbeHTTP(
		probeContext, serviceID, *input.Kind, connection, secret, *input.Protocol,
	)
	if err != nil {
		writeServiceModelProbeError(writer, err)
		return
	}
	response := serviceModelProbeResponse{Protocol: *input.Protocol, ModelIDs: discovery.Models, ModelProtocols: discovery.Protocols}
	if input.ServiceID != nil {
		response.ServiceID = *input.ServiceID
	}
	writeJSON(writer, http.StatusOK, response)
}

var modelProbeStatusPattern = regexp.MustCompile(`(?:status|HTTP) (\d{3})`)

func writeServiceModelProbeError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(writer, http.StatusGatewayTimeout, "upstream_model_discovery_timeout", "upstream model discovery timed out")
	case errors.Is(err, servicemodel.ErrUnsupported):
		writeError(writer, http.StatusUnprocessableEntity, "model_discovery_unsupported", "service does not support this model discovery protocol")
	case errors.Is(err, servicemodel.ErrCredentialUnavailable):
		writeError(writer, http.StatusConflict, "credential_unavailable", "service credential is unavailable")
	case errors.Is(err, servicemodel.ErrNotConnected):
		writeError(writer, http.StatusConflict, "service_not_connected", "subscription service is not connected")
	default:
		var details []errorDetail
		if reason := modelProbeFailureReason(err); reason != "" {
			details = []errorDetail{{Reason: reason}}
		}
		writeErrorDetails(writer, http.StatusBadGateway, "upstream_model_discovery_failed", sanitizedModelProbeMessage(err), details)
	}
}

// modelProbeFailureReason names what went wrong with an upstream model list
// so the UI can tell a wrong key from a wrong address; "" when unknown.
func modelProbeFailureReason(err error) string {
	if err == nil {
		return ""
	}
	if match := modelProbeStatusPattern.FindStringSubmatch(err.Error()); len(match) == 2 {
		status, _ := strconv.Atoi(match[1])
		switch {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return "upstream_unauthorized"
		case status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented:
			return "upstream_not_found"
		case status == http.StatusTooManyRequests:
			return "upstream_rate_limited"
		case status >= http.StatusInternalServerError:
			return "upstream_unavailable"
		default:
			return "upstream_status"
		}
	}
	text := err.Error()
	switch {
	case errors.Is(err, servicemodel.ErrUnreachable):
		return "upstream_unreachable"
	case errors.Is(err, servicemodel.ErrInvalidResponse),
		strings.Contains(text, "decode codex models"), strings.Contains(text, "invalid Codex"):
		return "upstream_invalid_response"
	}
	return ""
}

func sanitizedModelProbeMessage(err error) string {
	if err == nil {
		return "upstream model discovery failed"
	}
	text := err.Error()
	if match := modelProbeStatusPattern.FindStringSubmatch(text); len(match) == 2 {
		return "upstream model discovery failed (HTTP " + match[1] + ")"
	}
	if strings.Contains(text, "decode codex models") || strings.Contains(text, "invalid Codex") {
		return "upstream model discovery failed (invalid catalog)"
	}
	if errors.Is(err, servicemodel.ErrUnreachable) {
		return "upstream model discovery failed (connection failed)"
	}
	if errors.Is(err, servicemodel.ErrInvalidResponse) {
		return "upstream model discovery failed (invalid response)"
	}
	return "upstream model discovery failed"
}

func (handler *Handler) probeServiceResponses(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	probeSubscriptionResponses(writer, request, id, handler.subscriptions)
}

func (handler *Handler) getServiceUsage(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	// ?refresh=1 is an operator asking for the provider's current numbers,
	// not the 30s snapshot; scheduled readers never send it.
	refresh := request.URL.Query().Get("refresh") == "1"
	var usage contract.SubscriptionUsage
	switch {
	case record.Service.Kind.IsSubscription():
		if handler.subscriptions == nil {
			writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
			return
		}
		if refresh {
			handler.subscriptions.ForgetUsage(id)
		}
		usage, err = handler.subscriptions.Usage(request.Context(), id)
	case handler.codingPlans != nil && codingplan.Supports(record.Service.Kind):
		if refresh {
			usage, err = handler.codingPlans.Refresh(request.Context(), record.Service)
		} else {
			usage, err = handler.codingPlans.Usage(request.Context(), record.Service)
		}
	default:
		writeError(writer, http.StatusConflict, "service_not_subscription", "service does not support subscription usage")
		return
	}
	if err != nil {
		log.Printf("control: subscription usage %s failed: %s", id, sanitizeUsageError(err))
		writeServiceUsageError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, usage)
}

func (handler *Handler) getServiceResetCredits(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if !handler.requireSubscriptionService(writer, request, id) {
		return
	}
	result, err := handler.subscriptions.ResetCredits(request.Context(), id)
	if err != nil {
		writeServiceResetError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (handler *Handler) resetServiceUsage(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if handler.subscriptions == nil {
		writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
		return
	}
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if !record.Service.Kind.IsSubscription() {
		writeError(writer, http.StatusConflict, "service_not_subscription", "service does not support subscription usage")
		return
	}
	result, err := handler.subscriptions.ConsumeReset(request.Context(), id)
	if err != nil {
		log.Printf("control: subscription usage reset %s failed: %s", id, sanitizeUsageError(err))
		writeServiceResetError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

const (
	defaultServiceRiskEventLimit = 20
	maxServiceRiskEventLimit     = 50
)

type serviceRiskEventsResponse struct {
	Items []contract.SubscriptionRiskEvent `json:"items"`
}

// requireSubscriptionService loads a subscription service for subscription
// endpoints and writes the error response when it is unavailable.
func (handler *Handler) requireSubscriptionService(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) bool {
	if handler.subscriptions == nil {
		writeError(writer, http.StatusServiceUnavailable, "subscription_unavailable", "subscription services are unavailable")
		return false
	}
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return false
	}
	if !record.Service.Kind.IsSubscription() {
		writeError(writer, http.StatusConflict, "service_not_subscription", "service does not support subscription controls")
		return false
	}
	return true
}

func (handler *Handler) clearServiceKeyRisk(writer http.ResponseWriter, request *http.Request, id contract.ServiceID, keyID string) {
	current, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if !current.Service.Kind.IsHTTP() || current.Service.HTTP == nil {
		writeError(writer, http.StatusConflict, "service_not_http", "service does not support multi-key pool controls")
		return
	}
	if _, found := current.Service.HTTP.KeyByID(keyID); !found {
		writeError(writer, http.StatusNotFound, "not_found", "service key not found")
		return
	}
	riskStore, ok := handler.serviceStore.(storage.ServiceKeyRiskStore)
	if !ok {
		writeError(writer, http.StatusServiceUnavailable, "service_key_risk_unavailable", "service key risk controls are unavailable")
		return
	}
	record, err := riskStore.ClearServiceKeyRisk(request.Context(), id, keyID)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	if inspector := handler.serviceKeyPoolInspector(); inspector != nil {
		inspector.ReleaseKeyRateLimits(id, keyID)
	}
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusOK, handler.serviceDetail(request, record.Service))
}

func (handler *Handler) clearServiceRisk(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	if !handler.requireSubscriptionService(writer, request, id) {
		return
	}
	if _, err := handler.subscriptions.ClearRisk(request.Context(), id); err != nil {
		if errors.Is(err, subscription.ErrNotFound) {
			writeError(writer, http.StatusNotFound, "not_found", "service not found")
		} else {
			log.Printf("control: clear subscription risk %s failed: %v", id, err)
			writeError(writer, http.StatusInternalServerError, "internal_error", "failed to restore subscription scheduling")
		}
		return
	}
	if handler.rateLimits != nil {
		handler.rateLimits.ReleaseRateLimits(id)
	}
	record, err := handler.serviceStore.GetService(request.Context(), id)
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	writer.Header().Set("ETag", record.ETag)
	writeJSON(writer, http.StatusOK, handler.publicService(record.Service))
}

func (handler *Handler) listServiceRiskEvents(writer http.ResponseWriter, request *http.Request, id contract.ServiceID) {
	limit := defaultServiceRiskEventLimit
	if raw, ok := request.URL.Query()["limit"]; ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(raw[0]))
		if len(raw) != 1 || err != nil || parsed < 1 || parsed > maxServiceRiskEventLimit {
			writeError(writer, http.StatusBadRequest, "invalid_query", "limit must be between 1 and 50")
			return
		}
		limit = parsed
	}
	if !handler.requireSubscriptionService(writer, request, id) {
		return
	}
	events, err := handler.subscriptions.RiskEvents(request.Context(), id, limit)
	if err != nil {
		if errors.Is(err, subscription.ErrNotFound) {
			writeError(writer, http.StatusNotFound, "not_found", "service not found")
		} else {
			log.Printf("control: list subscription risk events %s failed: %v", id, err)
			writeError(writer, http.StatusInternalServerError, "internal_error", "failed to list subscription risk events")
		}
		return
	}
	if events == nil {
		events = []contract.SubscriptionRiskEvent{}
	}
	writeJSON(writer, http.StatusOK, serviceRiskEventsResponse{Items: events})
}

func writeServiceResetError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, subscription.ErrNotConnected):
		writeError(writer, http.StatusConflict, "service_not_connected", "subscription service is not connected")
	case errors.Is(err, subscription.ErrNoResetCredit):
		writeError(writer, http.StatusConflict, "no_reset_credit", "no earned reset credits available")
	case errors.Is(err, subscription.ErrNothingToReset):
		writeError(writer, http.StatusConflict, "nothing_to_reset", "no rate-limit window is eligible for a reset")
	case errors.Is(err, context.DeadlineExceeded) || isTimeoutError(err):
		writeError(writer, http.StatusGatewayTimeout, "subscription_usage_reset_timeout", "subscription usage reset timed out")
	default:
		writeError(writer, http.StatusBadGateway, "subscription_usage_reset_failed", sanitizeUsageError(err))
	}
}

func writeServiceUsageError(writer http.ResponseWriter, err error) {
	var limited *codingplan.RateLimitError
	switch {
	case errors.As(err, &limited):
		seconds := max(1, int((limited.RetryAfter+time.Second-1)/time.Second))
		writer.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeErrorDetails(writer, http.StatusTooManyRequests, "subscription_usage_rate_limited", sanitizeUsageError(err),
			[]errorDetail{{Reason: "retry_after", RetryAfterSeconds: seconds}})
	case errors.Is(err, subscription.ErrNotConnected):
		writeError(writer, http.StatusConflict, "service_not_connected", "subscription service is not connected")
	case errors.Is(err, codingplan.ErrUnsupported):
		writeError(writer, http.StatusConflict, "service_not_subscription", "service does not support subscription usage")
	case errors.Is(err, codingplan.ErrCredentialUnavailable):
		writeError(writer, http.StatusConflict, "service_credential_unavailable", "coding plan usage needs the service API key")
	case errors.Is(err, context.DeadlineExceeded) || isTimeoutError(err):
		writeError(writer, http.StatusGatewayTimeout, "subscription_usage_timeout", "subscription usage lookup timed out")
	default:
		// A coding plan read names its reason so the app can explain the
		// failure for that provider.
		if reason := codingplan.ReasonOf(err); reason != "" {
			writeErrorDetails(writer, http.StatusBadGateway, "subscription_usage_failed", sanitizeUsageError(err),
				[]errorDetail{{Reason: string(reason)}})
			return
		}
		writeError(writer, http.StatusBadGateway, "subscription_usage_failed", sanitizeUsageError(err))
	}
}

func sanitizeUsageError(err error) string {
	message := sanitizeSubscriptionError(err)
	if strings.Contains(message, "@") || strings.Contains(strings.ToLower(message), "email") {
		return "subscription usage lookup failed"
	}
	return message
}

func isTimeoutError(err error) bool {
	var timeout timeoutError
	return errors.As(err, &timeout) && timeout.Timeout()
}

type timeoutError interface {
	Timeout() bool
}

// validateServiceCapabilities reports caller-correctable capability errors
// before storage validation collapses them into a generic contract failure.
func (handler *Handler) validateServiceCapabilities(kind contract.ServiceKind, capabilities []contract.Capability) error {
	if kind.IsSubscription() {
		if err := kind.SubscriptionProvider().ValidateCapabilities(capabilities); err != nil {
			return err
		}
	}
	return handler.validateLocalConversions(capabilities)
}

func (handler *Handler) validateLocalConversions(capabilities []contract.Capability) error {
	engine := handler.capabilities.ConversionEngine
	for index, capability := range capabilities {
		if capability.ConvertTo == "" {
			continue
		}
		if !engine.Available {
			return fmt.Errorf("capabilities[%d]: local conversion is unavailable", index)
		}
		matched := false
		for _, edge := range engine.Edges {
			if edge.From == capability.Protocol && edge.To == capability.ConvertTo &&
				(!capability.Streaming || edge.Streaming) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf(
				"capabilities[%d]: no conversion edge from %s to %s",
				index, capability.Protocol, capability.ConvertTo,
			)
		}
	}
	return nil
}

func clearCredentialMutation(mutation *storage.CredentialMutation) {
	if mutation == nil {
		return
	}
	clear(mutation.Secret)
	for index := range mutation.KeyUpserts {
		clear(mutation.KeyUpserts[index].Secret)
	}
}

func newServiceKeyID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "key_" + hex.EncodeToString(raw), nil
}

func decodeCreateServiceKeys(
	serviceID contract.ServiceID,
	rawKeys json.RawMessage,
) ([]contract.ServiceKey, []storage.ServiceKeyCredentialMutation, error) {
	if isJSONNull(rawKeys) {
		return nil, nil, fmt.Errorf("keys must be an array")
	}
	var inputs []serviceKeyInput
	if err := strictUnmarshal(rawKeys, &inputs); err != nil {
		return nil, nil, fmt.Errorf("invalid keys array")
	}
	if len(inputs) == 0 {
		return nil, nil, nil
	}
	if len(inputs) > contract.MaxServiceKeys {
		return nil, nil, fmt.Errorf("keys must contain at most %d items", contract.MaxServiceKeys)
	}
	keys := make([]contract.ServiceKey, 0, len(inputs))
	upserts := make([]storage.ServiceKeyCredentialMutation, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	for _, entry := range inputs {
		if entry.KeepSingleCredential {
			return nil, nil, fmt.Errorf("keep_single_credential is only valid when patching an existing service")
		}
		if entry.Secret == "" {
			return nil, nil, fmt.Errorf("new keys require a secret")
		}
		keyID := entry.ID
		if keyID == "" {
			var err error
			keyID, err = newServiceKeyID()
			if err != nil {
				return nil, nil, fmt.Errorf("allocate key id: %w", err)
			}
		} else if err := contract.ValidateServiceKeyID(keyID); err != nil {
			return nil, nil, err
		}
		if _, dup := seen[keyID]; dup {
			return nil, nil, fmt.Errorf("duplicate key id %q", keyID)
		}
		seen[keyID] = struct{}{}
		enabled := true
		if entry.Enabled != nil {
			enabled = *entry.Enabled
		}
		keys = append(keys, contract.ServiceKey{
			ID:            keyID,
			Label:         strings.TrimSpace(entry.Label),
			Enabled:       enabled,
			CredentialRef: contract.ServiceKeyCredentialRef(serviceID, keyID),
		})
		upserts = append(upserts, storage.ServiceKeyCredentialMutation{
			KeyID:  keyID,
			Secret: []byte(entry.Secret),
		})
	}
	return keys, upserts, nil
}

func decodePatchServiceKeys(
	service contract.Service,
	previousAuthScheme contract.AuthScheme,
	rawKeys json.RawMessage,
) ([]contract.ServiceKey, []storage.ServiceKeyCredentialMutation, []string, error) {
	if isJSONNull(rawKeys) {
		var removed []string
		if service.HTTP != nil {
			for _, existing := range service.HTTP.Keys {
				removed = append(removed, existing.ID)
			}
		}
		return nil, nil, removed, nil
	}
	var inputs []serviceKeyInput
	if err := strictUnmarshal(rawKeys, &inputs); err != nil {
		return nil, nil, nil, fmt.Errorf("invalid keys array")
	}
	if len(inputs) > contract.MaxServiceKeys {
		return nil, nil, nil, fmt.Errorf("keys must contain at most %d items", contract.MaxServiceKeys)
	}
	existingByID := make(map[string]contract.ServiceKey)
	if service.HTTP != nil {
		for _, existing := range service.HTTP.Keys {
			existingByID[existing.ID] = existing
		}
	}
	keys := make([]contract.ServiceKey, 0, len(inputs))
	upserts := make([]storage.ServiceKeyCredentialMutation, 0, len(inputs))
	var clearedCooldowns []string
	seen := make(map[string]struct{}, len(inputs))
	promotedCount := 0
	for _, entry := range inputs {
		if entry.KeepSingleCredential {
			promotedCount++
			if promotedCount > 1 {
				return nil, nil, nil, fmt.Errorf("only one key may use keep_single_credential")
			}
			if entry.Secret != "" {
				return nil, nil, nil, fmt.Errorf("key cannot set both secret and keep_single_credential")
			}
			if service.HTTP == nil || service.HTTP.CredentialRef == "" || len(service.HTTP.Keys) > 0 {
				return nil, nil, nil, fmt.Errorf("keep_single_credential requires a legacy single-key service with a stored credential")
			}
			if !previousAuthScheme.SupportsMultiKey() || (service.Kind == contract.ServiceKindVertex && previousAuthScheme != service.HTTP.Auth.Scheme) {
				return nil, nil, nil, fmt.Errorf("keep_single_credential cannot reuse credentials across incompatible authentication schemes")
			}
		}
		keyID := entry.ID
		var existing contract.ServiceKey
		var isExisting bool
		if keyID == "" {
			if entry.Secret == "" && !entry.KeepSingleCredential {
				return nil, nil, nil, fmt.Errorf("new keys require secret or keep_single_credential")
			}
			var err error
			keyID, err = newServiceKeyID()
			if err != nil {
				return nil, nil, nil, fmt.Errorf("allocate key id: %w", err)
			}
		} else {
			if err := contract.ValidateServiceKeyID(keyID); err != nil {
				return nil, nil, nil, err
			}
			existing, isExisting = existingByID[keyID]
			if !isExisting && entry.Secret == "" && !entry.KeepSingleCredential {
				return nil, nil, nil, fmt.Errorf("unknown key id %q requires secret", keyID)
			}
		}
		if _, dup := seen[keyID]; dup {
			return nil, nil, nil, fmt.Errorf("duplicate key id %q", keyID)
		}
		seen[keyID] = struct{}{}
		enabled := true
		if isExisting {
			enabled = existing.Enabled
		}
		if entry.Enabled != nil {
			enabled = *entry.Enabled
		}
		label := strings.TrimSpace(entry.Label)
		var risk *contract.ServiceKeyRisk
		if isExisting && existing.Risk != nil {
			riskCopy := *existing.Risk
			risk = &riskCopy
		}
		credRef := contract.ServiceKeyCredentialRef(service.ID, keyID)
		if isExisting && entry.Secret == "" && !entry.KeepSingleCredential {
			credRef = existing.CredentialRef
		}
		switch {
		case entry.KeepSingleCredential:
			risk = nil
			clearedCooldowns = append(clearedCooldowns, keyID)
			upserts = append(upserts, storage.ServiceKeyCredentialMutation{
				KeyID:            keyID,
				PromoteSingleKey: true,
			})
		case entry.Secret != "":
			// Rotating a key's secret clears its persisted risk and live cooldown.
			risk = nil
			clearedCooldowns = append(clearedCooldowns, keyID)
			upserts = append(upserts, storage.ServiceKeyCredentialMutation{
				KeyID:  keyID,
				Secret: []byte(entry.Secret),
			})
		case entry.ClearRisk:
			risk = nil
			clearedCooldowns = append(clearedCooldowns, keyID)
		}
		keys = append(keys, contract.ServiceKey{
			ID:            keyID,
			Label:         label,
			Enabled:       enabled,
			CredentialRef: credRef,
			Risk:          risk,
		})
	}
	// Release live cooldowns for any removed keys too.
	for oldID := range existingByID {
		if _, kept := seen[oldID]; !kept {
			clearedCooldowns = append(clearedCooldowns, oldID)
		}
	}
	return keys, upserts, clearedCooldowns, nil
}

func decodeServiceHTTP(
	serviceID contract.ServiceID,
	rawHTTP json.RawMessage,
	rawCapabilities json.RawMessage,
) (contract.HTTPConnection, []contract.Capability, storage.CredentialMutation, error) {
	var connection contract.HTTPConnection
	var mutation storage.CredentialMutation
	if rawHTTP == nil || isJSONNull(rawHTTP) || rawCapabilities == nil {
		return connection, nil, mutation, fmt.Errorf("http and capabilities are required")
	}
	var input serviceHTTPInput
	if err := strictUnmarshal(rawHTTP, &input); err != nil || input.Auth == nil {
		return connection, nil, mutation, fmt.Errorf("invalid http connection")
	}
	auth, err := decodeServiceAuth(input.Auth)
	if err != nil {
		return connection, nil, mutation, err
	}
	capabilities, err := decodeServiceCapabilities(rawCapabilities)
	if err != nil {
		return connection, nil, mutation, err
	}
	connection = contract.HTTPConnection{BaseURL: input.BaseURL, Auth: auth, ModelListPath: input.ModelListPath, Vertex: input.Vertex}
	if input.KeyStrategy != nil {
		connection.KeyStrategy = *input.KeyStrategy
	}
	if input.Keys != nil {
		keys, upserts, err := decodeCreateServiceKeys(serviceID, input.Keys)
		if err != nil {
			return connection, nil, mutation, err
		}
		if len(keys) > 0 && input.Credential != nil {
			return connection, nil, mutation, fmt.Errorf("cannot provide both credential and keys")
		}
		if len(keys) > 0 {
			connection.Keys = keys
			mutation.KeysPresent = true
			mutation.KeyUpserts = upserts
		}
	}
	if input.Credential != nil {
		if isJSONNull(input.Credential) {
			return connection, nil, mutation, fmt.Errorf("credential must be an object")
		}
		var credential credentialInput
		if err := strictUnmarshal(input.Credential, &credential); err != nil || credential.Secret == "" {
			return connection, nil, mutation, fmt.Errorf("credential.secret must not be empty")
		}
		mutation.Present = true
		mutation.Secret = []byte(credential.Secret)
	}
	return connection, capabilities, mutation, nil
}

func applyServicePatch(
	service contract.Service,
	patch map[string]json.RawMessage,
) (contract.Service, storage.CredentialMutation, []string, error) {
	credential := storage.CredentialMutation{}
	var clearedCooldowns []string
	if len(patch) == 0 {
		return service, credential, nil, fmt.Errorf("patch is empty")
	}
	allowed := map[string]bool{
		"proxy": true, "name": true, "enabled": true, "models": true, "failure_policy": true,
		"responses_websocket_enabled": true, "capabilities": true,
		"model_redirects": true, "model_protocols": true, "privacy_trusted": true,
	}
	if service.Kind.IsHTTP() {
		allowed["http"] = true
	}
	for name, raw := range patch {
		if !allowed[name] || (isJSONNull(raw) && name != "failure_policy" && name != "proxy") {
			return service, credential, nil, fmt.Errorf("field %q cannot be patched", name)
		}
	}
	if err := applyServiceProxyInput(&service, &credential, patch["proxy"]); err != nil {
		return service, credential, nil, err
	}
	if raw, ok := patch["failure_policy"]; ok {
		service.FailurePolicy = nil
		if !isJSONNull(raw) {
			if err := strictUnmarshal(raw, &service.FailurePolicy); err != nil {
				return service, credential, nil, err
			}
		}
	}
	if raw, ok := patch["name"]; ok {
		if err := strictUnmarshal(raw, &service.Name); err != nil {
			return service, credential, nil, err
		}
	}
	if raw, ok := patch["enabled"]; ok {
		if err := strictUnmarshal(raw, &service.Enabled); err != nil {
			return service, credential, nil, err
		}
	}
	if raw, ok := patch["responses_websocket_enabled"]; ok {
		var enabled bool
		if err := strictUnmarshal(raw, &enabled); err != nil {
			return service, credential, nil, err
		}
		service.ResponsesWebSocketEnabled = &enabled
	}
	if raw, ok := patch["privacy_trusted"]; ok {
		if err := strictUnmarshal(raw, &service.PrivacyTrusted); err != nil {
			return service, credential, nil, err
		}
	}
	if raw, ok := patch["models"]; ok {
		models, err := decodeServiceModels(raw)
		if err != nil {
			return service, credential, nil, err
		}
		service.Models = models
	}
	if raw, ok := patch["model_redirects"]; ok {
		redirects, err := decodeServiceModelRedirects(raw)
		if err != nil {
			return service, credential, nil, err
		}
		service.ModelRedirects = redirects
	}
	if raw, ok := patch["model_protocols"]; ok {
		protocols, err := decodeServiceModelProtocols(service.Kind, raw)
		if err != nil {
			return service, credential, nil, err
		}
		service.ModelProtocols = protocols
	}
	if raw, ok := patch["capabilities"]; ok {
		capabilities, err := decodeServiceCapabilities(raw)
		if err != nil {
			return service, credential, nil, err
		}
		service.Capabilities = capabilities
	}
	if raw, ok := patch["http"]; ok {
		var fields map[string]json.RawMessage
		if err := strictUnmarshal(raw, &fields); err != nil || service.HTTP == nil {
			return service, credential, nil, fmt.Errorf("invalid http patch")
		}
		for name := range fields {
			if name != "base_url" && name != "auth" && name != "credential" && name != "model_list_path" && name != "vertex" && name != "key_strategy" && name != "keys" {
				return service, credential, nil, fmt.Errorf("unknown http field %q", name)
			}
		}
		httpCopy := *service.HTTP
		previousAuthScheme := httpCopy.Auth.Scheme
		service.HTTP = &httpCopy
		if value, ok := fields["base_url"]; ok {
			if isJSONNull(value) || strictUnmarshal(value, &service.HTTP.BaseURL) != nil {
				return service, credential, nil, fmt.Errorf("invalid base_url")
			}
		}
		if value, ok := fields["auth"]; ok {
			auth, err := decodeServiceAuth(value)
			if err != nil {
				return service, credential, nil, err
			}
			service.HTTP.Auth = auth
		}
		if value, ok := fields["vertex"]; ok {
			if isJSONNull(value) {
				service.HTTP.Vertex = nil
			} else if strictUnmarshal(value, &service.HTTP.Vertex) != nil {
				return service, credential, nil, fmt.Errorf("invalid vertex configuration")
			}
		}
		if value, ok := fields["model_list_path"]; ok {
			service.HTTP.ModelListPath = ""
			if !isJSONNull(value) && strictUnmarshal(value, &service.HTTP.ModelListPath) != nil {
				return service, credential, nil, fmt.Errorf("invalid model_list_path")
			}
		}
		_, hasKeyStrategy := fields["key_strategy"]
		if value, ok := fields["key_strategy"]; ok {
			service.HTTP.KeyStrategy = ""
			if !isJSONNull(value) {
				if err := strictUnmarshal(value, &service.HTTP.KeyStrategy); err != nil {
					return service, credential, nil, fmt.Errorf("invalid key_strategy")
				}
			}
		}
		if value, ok := fields["keys"]; ok {
			keys, upserts, cleared, err := decodePatchServiceKeys(service, previousAuthScheme, value)
			if err != nil {
				return service, credential, nil, err
			}
			service.HTTP.Keys = keys
			if len(keys) > 0 {
				service.HTTP.CredentialRef = ""
			} else if !hasKeyStrategy {
				service.HTTP.KeyStrategy = ""
			}
			credential.KeysPresent = true
			credential.KeyUpserts = upserts
			clearedCooldowns = append(clearedCooldowns, cleared...)
		}
		if value, ok := fields["credential"]; ok {
			credential.Present = true
			if !isJSONNull(value) {
				var input credentialInput
				if err := strictUnmarshal(value, &input); err != nil || input.Secret == "" {
					return service, credential, nil, fmt.Errorf("credential.secret must not be empty")
				}
				credential.Secret = []byte(input.Secret)
				// Explicitly setting a single credential exits pool mode when keys wasn't also passed.
				if _, hasKeys := fields["keys"]; !hasKeys && len(service.HTTP.Keys) > 0 {
					for _, old := range service.HTTP.Keys {
						clearedCooldowns = append(clearedCooldowns, old.ID)
					}
					service.HTTP.Keys = nil
					if !hasKeyStrategy {
						service.HTTP.KeyStrategy = ""
					}
					credential.KeysPresent = true
				}
			}
		}
	}
	return service, credential, clearedCooldowns, nil
}

func parseServiceListOptions(request *http.Request) (storage.ServiceListOptions, error) {
	query := request.URL.Query()
	for name := range query {
		if name != "limit" && name != "cursor" && name != "enabled" && name != "kind" {
			return storage.ServiceListOptions{}, fmt.Errorf("unknown query parameter")
		}
		if len(query[name]) != 1 {
			return storage.ServiceListOptions{}, fmt.Errorf("query parameter must occur once")
		}
	}
	options := storage.ServiceListOptions{Cursor: query.Get("cursor")}
	if len(options.Cursor) > 512 {
		return options, fmt.Errorf("cursor too long")
	}
	if value := query.Get("limit"); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 || limit > 200 {
			return options, fmt.Errorf("invalid limit")
		}
		options.Limit = limit
	}
	if value := query.Get("enabled"); value != "" {
		if value != "true" && value != "false" {
			return options, fmt.Errorf("invalid enabled filter")
		}
		enabled := value == "true"
		options.Enabled = &enabled
	}
	if value := query.Get("kind"); value != "" {
		kind := contract.ServiceKind(value)
		if !kind.Valid() {
			return options, fmt.Errorf("invalid kind filter")
		}
		options.Kind = &kind
	}
	return options, nil
}

func parseServiceID(writer http.ResponseWriter, rawID string) (contract.ServiceID, bool) {
	decodedID, err := url.PathUnescape(rawID)
	if err != nil || decodedID != rawID {
		writeError(writer, http.StatusBadRequest, "invalid_service_id", "service_id must use its canonical form")
		return "", false
	}
	id := contract.ServiceID(decodedID)
	if err := id.Validate(); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_service_id", "service_id is invalid")
		return "", false
	}
	return id, true
}

func parseServiceKeyID(writer http.ResponseWriter, rawID string) (string, bool) {
	decodedID, err := url.PathUnescape(rawID)
	if err != nil || decodedID != rawID {
		writeError(writer, http.StatusBadRequest, "invalid_service_key_id", "key_id must use its canonical form")
		return "", false
	}
	if err := contract.ValidateServiceKeyID(decodedID); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_service_key_id", "key_id is invalid")
		return "", false
	}
	return decodedID, true
}

func writeMethodNotAllowed(writer http.ResponseWriter, allowed string) {
	writer.Header().Set("Allow", allowed)
	writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "method is not allowed")
}

func probeSubscriptionResponses(
	writer http.ResponseWriter,
	request *http.Request,
	id contract.ServiceID,
	manager *subscription.Manager,
) {
	account, err := manager.Get(request.Context(), id)
	if err != nil || account.Provider != contract.SubscriptionProviderOpenAICodex {
		writeError(writer, http.StatusUnprocessableEntity, "subscription_probe_unsupported", "Responses probe requires a Codex subscription")
		return
	}
	var body subscriptionResponsesProbeRequest
	if request.Body != nil && request.ContentLength != 0 {
		if !decodeControlJSON(writer, request, &body) {
			return
		}
	}
	proxyContext, proxyErr := manager.ProxyContext(request.Context(), id)
	if proxyErr != nil {
		writeError(writer, http.StatusBadGateway, "instance_proxy_unavailable", "instance proxy configuration unavailable")
		return
	}
	request = request.WithContext(proxyContext)
	tokens, err := manager.AccessToken(request.Context(), id)
	if err != nil {
		writeError(writer, http.StatusConflict, "service_not_connected", "subscription service is not connected")
		return
	}
	raw, status, err := manager.Provider().ProbeNonStreamingResponse(request.Context(), tokens, body.Model)
	if err != nil {
		writeError(writer, http.StatusBadGateway, "subscription_probe_failed", "responses probe through subscription failed")
		return
	}
	responseID := ""
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		responseID, _ = parsed["id"].(string)
	}
	writeJSON(writer, http.StatusOK, struct {
		ServiceID  contract.ServiceID `json:"service_id"`
		StatusCode int                `json:"status_code"`
		OK         bool               `json:"ok"`
		ResponseID string             `json:"response_id,omitempty"`
	}{ServiceID: id, StatusCode: status, OK: status >= 200 && status < 300, ResponseID: responseID})
}

func sanitizeSubscriptionError(err error) string {
	message := err.Error()
	lower := strings.ToLower(message)
	if strings.Contains(lower, "bearer ") ||
		strings.Contains(lower, "access_token") ||
		strings.Contains(lower, "refresh_token") ||
		strings.Contains(lower, "id_token") ||
		strings.Contains(lower, "device_auth_id") ||
		strings.Contains(lower, "code_verifier") ||
		strings.Contains(lower, "authorization_code") {
		return "authorization request failed"
	}
	if len(message) > 180 {
		return message[:180]
	}
	return message
}
