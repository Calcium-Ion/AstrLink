// Package ingress owns protocol recognition and execution at the public
// inference-plane HTTP boundary. Alpha only creates protocol-preserving native
// plans; it never calls RelayKit or silently changes an ingress protocol.
package ingress

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/autoclassifier"
	"github.com/QuantumNous/astrlink/core/internal/autotext"
	"github.com/QuantumNous/astrlink/core/internal/builtintools"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/imagecompress"
	"github.com/QuantumNous/astrlink/core/internal/planner"
	"github.com/QuantumNous/astrlink/core/internal/plugin"
	"github.com/QuantumNous/astrlink/core/internal/pluginhost"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/relaykitbridge"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/taskplugin"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

type Forwarder interface {
	Forward(http.ResponseWriter, *http.Request, transport.Target) error
}

// AccessTokenAuthenticator resolves a presented local inference credential to
// its stable persistent identifier. Implementations must fail closed when the
// token is missing, deleted, or the persisted token state cannot be trusted.
type AccessTokenAuthenticator interface {
	AuthenticateAccessToken(context.Context, string) (contract.AccessTokenID, error)
}

type AccessTokenAuthenticatorFunc func(context.Context, string) (contract.AccessTokenID, error)

// ScopedAccessTokenAuthenticator also returns the API providers the token may
// use. An authenticator without it lets every token use every provider.
type ScopedAccessTokenAuthenticator interface {
	AuthenticateAccessTokenScope(context.Context, string) (contract.AccessTokenID, contract.AccessTokenServices, error)
}

type ScopedAccessTokenAuthenticatorFunc func(context.Context, string) (contract.AccessTokenID, contract.AccessTokenServices, error)

func (function ScopedAccessTokenAuthenticatorFunc) AuthenticateAccessToken(ctx context.Context, token string) (contract.AccessTokenID, error) {
	id, _, err := function(ctx, token)
	return id, err
}

func (function ScopedAccessTokenAuthenticatorFunc) AuthenticateAccessTokenScope(ctx context.Context, token string) (contract.AccessTokenID, contract.AccessTokenServices, error) {
	return function(ctx, token)
}

func (function AccessTokenAuthenticatorFunc) AuthenticateAccessToken(ctx context.Context, token string) (contract.AccessTokenID, error) {
	return function(ctx, token)
}

type Dependencies struct {
	Admission                *drain.Gate
	ValidACPCall             func(id, proof string) bool
	ModelMetadata            pricing.ModelMetadataStore
	ProxyCredentials         secretstore.SecretStore
	Resolver                 endpoint.Resolver
	Authorizer               endpoint.Authorizer
	Forwarder                Forwarder
	AccessTokenAuthenticator AccessTokenAuthenticator
	PrivacyFilter            privacy.Filter
	PolicyWarningReporter    PolicyWarningReporter
	RequestRecords           RequestRecordStore
	AuditSettings            AuditSettingsProvider
	AuditBlobs               AuditBlobPersister
	RecordLogger             func(string, ...any)
	AllowedHost              string
	// ResponseStartTimeout bounds how long one candidate may wait for
	// upstream response headers. Zero waits indefinitely so slow non-stream
	// generations are not cut off before the first byte. Discovery and
	// health probes keep their own bounds.
	ResponseStartTimeout time.Duration
	ConversionEngine     relaykitbridge.ConversionEngine
	// Classifier is optional. Missing, timeout, or empty text fail-open to
	// an empty category so auto routes flatten every configured target.
	Classifier Classifier
	// MaxConcurrentInspections limits how many requests may parse and
	// classify at once. Zero selects DefaultMaxConcurrentInspections.
	MaxConcurrentInspections int
	// MaxRequestBodyMiB limits incoming request bodies, a compressed one after
	// decoding; zero means unlimited, though a compressed body still decodes
	// to at most maxDecodedRequestBodyBytes.
	MaxRequestBodyMiB uint32
	// SubscriptionRisk is optional. It receives classified upstream ban and
	// quota signals from Claude and Codex subscription accounts.
	SubscriptionRisk SubscriptionRiskReporter
	// ServiceKeyRisk is optional. It persists suspension risks for pooled HTTP
	// API keys when key-level auth or billing errors occur.
	ServiceKeyRisk storage.ServiceKeyRiskStore
	// Identities is optional. It learns the client identity of recognized
	// official Claude Code and Codex requests; nil learns nothing.
	Identities *accountauth.IdentityRegistry
	// Metadata is optional. It resolves each request's metadata from its
	// headers, its session's bindings and its access token's defaults.
	Metadata MetadataResolver
	// Plugins is optional. It runs the plugins' part in each request a
	// client sends; nil runs none.
	Plugins *pluginhost.Host
	// Tasks is optional. It runs the tasks of task plugins: the video,
	// image and Responses requests for the models they claim, their
	// native routes and /v1/tasks; nil serves none.
	Tasks *taskplugin.Engine
	// ClaudeOfficial is optional. It serves official Claude accounts through
	// their claude CLI; nil leaves those accounts unavailable.
	ClaudeOfficial ClaudeOfficial
}

// MetadataResolver resolves a request's metadata; *metadata.Registry
// satisfies it. session holds the values bound to the request's session.
type MetadataResolver interface {
	Resolve(header http.Header, token contract.AccessTokenID, session map[string]storage.MetadataValueRecord) contract.RequestMetadata
}

type Classifier interface {
	Classify(context.Context, string) autoclassifier.Outcome
}

type ClassifierFunc func(context.Context, string) autoclassifier.Outcome

func (function ClassifierFunc) Classify(ctx context.Context, text string) autoclassifier.Outcome {
	return function(ctx, text)
}

// PolicyWarningReporter learns of every request the warn action lets through.
// The warning names kinds, counts and keyed fingerprints, never a value.
type PolicyWarningReporter interface {
	ReportPolicyWarning(privacy.Warning)
}

type PolicyWarningReporterFunc func(privacy.Warning)

func (function PolicyWarningReporterFunc) ReportPolicyWarning(warning privacy.Warning) {
	function(warning)
}

type Handler struct {
	admission        *drain.Gate
	modelMetadata    pricing.ModelMetadataStore
	validACPCall     func(id, proof string) bool
	requestMetadata  MetadataResolver
	plugins          *pluginhost.Host
	tasks            *taskplugin.Engine
	builtinStates    builtintools.Store
	searchRefs       searchRefStore
	codexTurns       codexTurnStore
	codexModels      codexCatalogModels
	images           imagecompress.Compressor
	proxyCredentials secretstore.SecretStore
	affinities       responseAffinities
	resolver         endpoint.Resolver
	authorizer       endpoint.Authorizer
	forwarder        Forwarder
	// providerTransport sends what a plugin's provider adapter asks for,
	// as the forwarder sends every attempt.
	providerTransport        *transport.Forwarder
	accessTokenAuthenticator AccessTokenAuthenticator
	privacyFilter            privacy.Filter
	policyWarningReporter    PolicyWarningReporter
	requestRecords           RequestRecordStore
	auditSettings            AuditSettingsProvider
	auditBlobs               AuditBlobPersister
	recordLogger             func(string, ...any)
	allowedHosts             []string
	networkExposed           bool
	responseStartTimeout     time.Duration
	metadataSlots            chan struct{}
	maxRequestBodyBytes      int64
	conversionEngine         relaykitbridge.ConversionEngine
	classifier               Classifier
	subscriptionRisk         SubscriptionRiskReporter
	serviceKeyRisk           storage.ServiceKeyRiskStore
	identities               *accountauth.IdentityRegistry
	sessionFingerprints      sessionFingerprints
	claudeOfficial           ClaudeOfficial
	claudeOfficialForwarder  Forwarder
}

const (
	DefaultMaxConcurrentInspections    = 16
	MinMaxConcurrentInspections        = 4
	MaxMaxConcurrentInspections        = 128
	DefaultResponseStartTimeoutSeconds = 600
	MaxResponseStartTimeoutSeconds     = 86400
)

func metadataInspectionLimit(requested int) int {
	if requested <= 0 {
		return DefaultMaxConcurrentInspections
	}
	return requested
}

func ValidateMaxConcurrentInspections(n int) error {
	if n < MinMaxConcurrentInspections || n > MaxMaxConcurrentInspections {
		return fmt.Errorf(
			"max concurrent inspections must be between %d and %d",
			MinMaxConcurrentInspections,
			MaxMaxConcurrentInspections,
		)
	}
	return nil
}

func ValidateResponseStartTimeoutSeconds(n int) error {
	if n < 0 || n > MaxResponseStartTimeoutSeconds {
		return fmt.Errorf(
			"response start timeout must be between %d and %d seconds",
			0,
			MaxResponseStartTimeoutSeconds,
		)
	}
	return nil
}

const PolicyWarningHeader = "X-AstrLink-Policy-Warning"

const PrivacyWarningHeader = PolicyWarningHeader

// ReachabilityPath answers a token-less, unrecorded probe so the desktop can
// tell whether a client's HTTP stack (including any system proxy) reaches
// this gateway. It reveals nothing beyond the marker header.
const ReachabilityPath = "/astrlink/reachability"

// ReachabilityHeader marks a reachability response as coming from this
// gateway rather than from an intercepting proxy.
const ReachabilityHeader = "X-AstrLink-Reachable"

// ServiceHeader names the one API provider a client wants, such as a terminal
// the desktop opened for that provider. Routing then uses no other provider,
// so the request fails rather than moves on. The forwarder strips it with
// the rest of the X-AstrLink-* namespace.
const ServiceHeader = "X-AstrLink-Service"

// requestedService reads ServiceHeader. A blank value names no provider;
// ok is false when the value is not a provider ID or the header repeats.
func requestedService(request *http.Request) (contract.ServiceID, bool) {
	values := request.Header.Values(ServiceHeader)
	if len(values) > 1 {
		return "", false
	}
	if len(values) == 0 || strings.TrimSpace(values[0]) == "" {
		return "", true
	}
	id := contract.ServiceID(strings.TrimSpace(values[0]))
	return id, id.Validate() == nil
}

type accessTokenIDContextKey struct{}

// AccessTokenIDFromContext returns the stable identifier of the persistent
// local access token that authenticated the inference request.
func AccessTokenIDFromContext(ctx context.Context) (contract.AccessTokenID, bool) {
	id, ok := ctx.Value(accessTokenIDContextKey{}).(contract.AccessTokenID)
	return id, ok && id != ""
}

func New() *Handler {
	return NewWithDependencies(Dependencies{
		ResponseStartTimeout: time.Duration(DefaultResponseStartTimeoutSeconds) * time.Second,
	})
}

// NewProduction requires the complete minimum loopback gate before a resolver
// backed by stored upstream credentials can be installed.
func NewProduction(dependencies Dependencies) (*Handler, error) {
	if err := validateProductionDependencies(dependencies); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(dependencies.AllowedHost)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || host != "127.0.0.1" || portNumber == 0 {
		return nil, fmt.Errorf("production allowed host must be a fixed 127.0.0.1 authority")
	}
	return NewWithDependencies(dependencies), nil
}

// NewNetworkProduction is the server edition's inference gate. Its listener
// is reached from other machines by IP, hostname or container name, so any
// Host is accepted; the access token stays mandatory for browser callers too.
// Requests rejected before their token is accepted are not recorded, so
// whoever can reach the port cannot fill the request records.
func NewNetworkProduction(dependencies Dependencies) (*Handler, error) {
	if err := validateProductionDependencies(dependencies); err != nil {
		return nil, err
	}
	if dependencies.AllowedHost != "" {
		return nil, fmt.Errorf("network production accepts any Host; allowed host must be empty")
	}
	handler := NewWithDependencies(dependencies)
	handler.networkExposed = true
	return handler, nil
}

func validateProductionDependencies(dependencies Dependencies) error {
	if dependencies.Resolver == nil || dependencies.Authorizer == nil {
		return fmt.Errorf("production resolver and authorizer are required")
	}
	if dependencies.AccessTokenAuthenticator == nil {
		return fmt.Errorf("production access token authenticator is required")
	}
	return nil
}

// NewWithDependencies is the composition seam used by deterministic tests and
// the fail-closed headless handler. Persistent production wiring must use
// NewProduction so stored credentials cannot bypass the minimum local gate.
func NewWithDependencies(dependencies Dependencies) *Handler {
	if dependencies.Resolver == nil {
		dependencies.Resolver = endpoint.UnavailableResolver{}
	}
	if dependencies.Authorizer == nil {
		dependencies.Authorizer = endpoint.NewSecretAuthorizer(nil)
	}
	if dependencies.Forwarder == nil {
		dependencies.Forwarder = transport.New(nil)
	}
	providerTransport, ok := dependencies.Forwarder.(*transport.Forwarder)
	if !ok {
		providerTransport = transport.New(nil)
	}
	var claudeOfficialForwarder Forwarder
	if dependencies.ClaudeOfficial != nil {
		claudeOfficialForwarder = transport.New(dependencies.ClaudeOfficial)
	}
	return &Handler{
		admission:         dependencies.Admission,
		modelMetadata:     dependencies.ModelMetadata,
		providerTransport: providerTransport,
		validACPCall:      dependencies.ValidACPCall,
		requestMetadata:   dependencies.Metadata,
		plugins:           dependencies.Plugins,
		tasks:             dependencies.Tasks,
		claudeOfficial:    dependencies.ClaudeOfficial, claudeOfficialForwarder: claudeOfficialForwarder,
		proxyCredentials: dependencies.ProxyCredentials,
		resolver:         dependencies.Resolver, authorizer: dependencies.Authorizer, forwarder: dependencies.Forwarder,
		accessTokenAuthenticator: dependencies.AccessTokenAuthenticator, privacyFilter: dependencies.PrivacyFilter,
		policyWarningReporter: dependencies.PolicyWarningReporter,
		requestRecords:        dependencies.RequestRecords,
		auditSettings:         dependencies.AuditSettings,
		auditBlobs:            dependencies.AuditBlobs,
		recordLogger:          dependencies.RecordLogger,
		allowedHosts:          allowedHostAliases(dependencies.AllowedHost),
		responseStartTimeout:  dependencies.ResponseStartTimeout,
		metadataSlots:         make(chan struct{}, metadataInspectionLimit(dependencies.MaxConcurrentInspections)),
		maxRequestBodyBytes:   int64(dependencies.MaxRequestBodyMiB) << 20,
		conversionEngine:      dependencies.ConversionEngine,
		classifier:            dependencies.Classifier,
		subscriptionRisk:      dependencies.SubscriptionRisk,
		serviceKeyRisk:        dependencies.ServiceKeyRisk,
		identities:            dependencies.Identities,
	}
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	// Cover the entire handler, including the inspection queue, streaming
	// response, hijacked socket and final record writes. A socket owns its
	// individual turns. Browser preflights and reachability probes are idle.
	if request.Method != http.MethodOptions && request.URL.Path != ReachabilityPath &&
		responsesWSTurnFromContext(request.Context()) == nil && builtinInternalFrom(request.Context()) == nil {
		if !handler.admission.Begin() {
			writer.Header().Set("Access-Control-Allow-Origin", "*")
			writer.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			writer.Header().Set("Retry-After", "5")
			writeInferenceError(writer, http.StatusServiceUnavailable, "gateway_draining", "gateway update in progress", true, nil)
			return
		}
		defer handler.admission.End()
	}
	request = consumeACPHeaders(request)
	// The policy warning header is owned by this local response boundary.
	// Strip any client-supplied value so it cannot be spoofed upstream.
	request.Header.Del(PolicyWarningHeader)
	// The lookup outlet answers neither browsers nor other machines, so it
	// comes before the cross-origin headers every other route sends.
	if builtinInternalFrom(request.Context()) == nil && strings.HasPrefix(request.URL.Path, pluginhost.LookupPath) {
		handler.serveLookup(writer, request)
		return
	}
	if builtinInternalFrom(request.Context()) == nil && hasClaudeProcessHeader(request) {
		// A serving claude CLI's own model call.
		if accepted, ok := handler.acceptClaudeLoopback(writer, request); ok {
			handler.serveClaudeLoopback(writer, accepted)
		}
		return
	}
	if builtinInternalFrom(request.Context()) == nil {
		writer.Header().Set("Access-Control-Allow-Origin", "*")
		writer.Header().Set("Access-Control-Expose-Headers", "*")
		if request.Method == http.MethodOptions {
			handler.servePreflight(writer, request)
			return
		}
	}
	if builtinInternalFrom(request.Context()) == nil && request.URL.Path == ReachabilityPath {
		handler.serveReachability(writer, request)
		return
	}
	if builtinInternalFrom(request.Context()) == nil && handler.tasks != nil && request.URL.Query().Has("access") {
		// A task's artifact link opens without a token: the link is the
		// capability.
		if !handler.allowLocalCaller(writer, request) {
			return
		}
		if handler.serveTaskArtifact(writer, request) {
			return
		}
	}
	if builtinInternalFrom(request.Context()) == nil && handler.plugins != nil &&
		request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, pluginhost.LoginCallbackPath) {
		// A vendor sends a plugin login's browser back here, which carries
		// no access token: the login's state is the capability.
		if handler.allowLocalCaller(writer, request) {
			handler.plugins.ServeLoginCallback(writer, request)
		}
		return
	}
	if builtinInternalFrom(request.Context()) == nil && !handler.allowInferenceBoundary(writer, request) {
		return
	}
	if builtinInternalFrom(request.Context()) == nil && handler.serveTasks(writer, request) {
		return
	}
	if builtinInternalFrom(request.Context()) == nil && strings.HasPrefix(request.URL.Path, PluginHTTPPath) {
		handler.servePluginHTTP(writer, request)
		return
	}
	if isResponsesWebSocket(request) {
		handler.serveResponsesWebSocket(writer, request)
		return
	}
	classified, finishMetadata, err := handler.classify(request)
	defer finishMetadata()
	if request.Context().Err() != nil {
		return
	}
	if errors.Is(err, errProtocolPathNotFound) {
		handler.writeRecordedInferenceError(writer, request, http.StatusNotFound, "not_found", "inference endpoint not found", false, nil)
		return
	}
	var methodErr methodNotAllowedError
	if errors.As(err, &methodErr) {
		writer.Header().Set("Allow", methodErr.allow)
		handler.writeRecordedInferenceError(writer, request, http.StatusMethodNotAllowed, "method_not_allowed", "method is not allowed for this inference endpoint", false, nil)
		return
	}
	if errors.Is(err, errMetadataTooLarge) {
		handler.writeRecordedInferenceError(writer, request, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the configured size limit", false, nil)
		return
	}
	if errors.Is(err, errDecodedBodyTooLarge) {
		handler.writeRecordedInferenceError(writer, request, http.StatusRequestEntityTooLarge, "request_too_large", fmt.Sprintf("decompressed request body exceeds %d MiB", maxDecodedRequestBodyBytes>>20), false, nil)
		return
	}
	if errors.Is(err, errInvalidContentEncoding) {
		handler.writeRecordedInferenceError(writer, request, http.StatusBadRequest, "invalid_content_encoding", "request body could not be decompressed with its Content-Encoding", false, nil)
		return
	}
	if errors.Is(err, errUnsupportedContentEncoding) {
		handler.writeRecordedInferenceError(writer, request, http.StatusUnsupportedMediaType, "unsupported_content_encoding", "request Content-Encoding is not supported; send gzip, deflate, br, zstd or an uncompressed body", false, nil)
		return
	}
	if err != nil {
		handler.writeRecordedInferenceError(writer, request, http.StatusBadRequest, "invalid_request", "request metadata could not be identified", false, nil)
		return
	}

	var session *recordSession
	if mode := builtinInternalFrom(request.Context()); mode != nil && mode.SharedSession != nil {
		session = mode.SharedSession
		session.classified = classified
		session.inputPreview = classified.InputPreview
		session.scanner = newUsageScanner(classified.Protocol, classified.Streaming)
		session.captureHTTPRequestMeta(request)
		session.attachRequestCapture(request)
	} else {
		session = handler.startRecordSession(request, classified)
		handler.beginPlugins(request, classified, session)
	}
	session.persistPending(request.Context(), handler.requestRecords, handler.recordLogger)
	outWriter := session.wrap(writer)
	request = request.WithContext(withRecordSession(request.Context(), session))
	defer func() {
		if mode := builtinInternalFrom(request.Context()); mode != nil && !mode.Native && session.endpointID != nil {
			mode.Target = *session.endpointID
		}
		if request.Context().Err() != nil {
			session.noteCancelled()
		}
		if mode := builtinInternalFrom(request.Context()); mode == nil || !mode.Native {
			// A tool executor's own model call does not serve the turn.
			handler.noteCodexTurn(classified, session)
		}
		if mode := builtinInternalFrom(request.Context()); mode != nil && mode.SharedSession != nil {
			return
		}
		session.finishPlugins(request.Context())
		// Never delay or fail the client response on persistence errors.
		session.finish(context.Background(), handler.requestRecords, handler.auditBlobs, handler.recordLogger)
		session.pluginsPersisted()
		session.reportRequestPlugins()
		if mode := builtinInternalFrom(request.Context()); mode != nil {
			mode.RecordID, mode.Status, mode.Error = session.id, session.status, session.errorSummary
		}
	}()

	// The entry hooks of plugins may refuse the request before routing.
	if session != nil && builtinInternalFrom(request.Context()) == nil {
		if handler.beginExtensions(outWriter, request, classified, session) {
			return
		}
		var stopped bool
		if request, classified, stopped = handler.beginRequestPlugins(outWriter, request, classified, session); stopped {
			return
		}
	}

	// One read serves model redirects, channel binding and discovery.
	routingSettings, routingSettingsLoaded, err := handler.loadRoutingSettings(request.Context())
	if err != nil {
		if request.Context().Err() == nil {
			logRequestRecordFailure(handler.recordLogger, "routing_settings_lookup", err)
		}
		// Redirects choose the routed model, so inference never skips them
		// silently; discovery only loses its redirect-source entries.
		if !classified.Protocol.IsModelDiscovery() {
			session.captureUnreadRequestBody(request)
			handler.writeResolveError(outWriter, request, classified, fmt.Errorf("read routing settings: %w", err))
			return
		}
	}
	if routingSettingsLoaded && err == nil {
		session.routingSettings = &routingSettings
	}
	if builtinInternalFrom(request.Context()) == nil {
		learnSettings := routingSettings
		if !routingSettingsLoaded || err != nil {
			learnSettings = contract.DefaultRoutingSettings()
		}
		handler.learnClientIdentities(request.Context(), classified, request.Header, learnSettings)
	}
	// Codex's own image and search requests skip routing: the built-in tools
	// answer them, or the provider that served the turn.
	switch classified.Protocol {
	case contract.ProtocolOpenAIImages:
		handler.serveImages(outWriter, request, classified, routingSettings)
		return
	case contract.ProtocolOpenAISearch:
		handler.serveSearch(outWriter, request, classified, routingSettings)
		return
	}
	if mode := builtinInternalFrom(request.Context()); (mode == nil || (!mode.Native && mode.Model == "")) && !classified.Protocol.IsModelDiscovery() && classified.Model != "" {
		classified = handler.applyModelRedirect(request.Context(), session, classified, routingSettings)
	}
	if classified.routingModel() == contract.AstrLinkAutoModelID {
		session.captureUnreadRequestBody(request)
		writeInferenceError(outWriter, http.StatusGone, "routing_feature_retired", "astrlink/auto is retired; request an explicit model", false, nil)
		session.noteFailed(errorSummaryFromInference("routing_feature_retired", "automatic routing is retired", false))
		return
	}
	if handler.tryBuiltinTools(outWriter, request, classified, routingSettings) {
		return
	}
	pinned, ok := requestedService(request)
	if !ok {
		session.captureUnreadRequestBody(request)
		message := ServiceHeader + " must hold one API provider ID"
		writeInferenceError(outWriter, http.StatusBadRequest, "invalid_request", message, false, nil)
		session.noteFailed(errorSummaryFromInference("invalid_request", message, false))
		return
	}
	// A named provider serves every turn of the session, so a binding has
	// nothing to choose.
	if pinned == "" {
		session.channelBinding = handler.prepareChannelBinding(session, routingSettings, routingSettingsLoaded)
	}
	preferredKeyID := ""
	if turn := responsesWSTurnFromContext(request.Context()); turn != nil && turn.session.keyID != "" {
		preferredKeyID = turn.session.keyID
	} else if classified.PreviousResponseID != "" {
		if affinity, found, _ := handler.lookupResponseAffinity(request.Context(), classified); found {
			preferredKeyID = affinity.KeyID
		}
	}
	resolveRequest := endpoint.ResolveRequest{
		Protocol:       classified.Protocol,
		Model:          classified.routingModel(),
		Streaming:      classified.Streaming,
		Continuation:   classified.PreviousResponseID != "",
		AllCandidates:  session.channelBinding != nil || responsesWSTurnFromContext(request.Context()) != nil || builtinInternalFrom(request.Context()) != nil,
		Service:        pinned,
		SessionID:      string(session.sessionID),
		PreferredKeyID: preferredKeyID,
	}
	candidates, err := handler.resolveCandidates(request.Context(), resolveRequest)
	if err != nil {
		// No attempt will read the body, so capture it for the audit now.
		session.captureUnreadRequestBody(request)
		var limited *endpoint.RateLimitedCandidatesError
		if errors.As(err, &limited) {
			for _, limit := range limited.Limits {
				session.noteCandidateRejected(limit.Service, string(contract.RoutingSkipRateLimited))
			}
		}
		handler.writeResolveError(outWriter, request, classified, err)
		return
	}
	candidates = filterBuiltinCandidates(request.Context(), candidates)
	if len(candidates) == 0 {
		writeInferenceError(outWriter, 422, "builtin_tool_provider_unavailable", "configured tool provider must support native Responses", false, nil)
		return
	}
	if turn := responsesWSTurnFromContext(request.Context()); turn != nil {
		for _, candidate := range candidates {
			if reason := websocketSkip(candidate, classified.routingModel()); reason != "" {
				session.noteRoutingSkip(candidate.CanonicalService().ID, reason)
			}
		}
		candidates = turn.session.filterCandidates(classified.Model, classified.routingModel(), candidates)
		if len(candidates) == 0 {
			writeInferenceError(outWriter, http.StatusUnprocessableEntity, "responses_websocket_unavailable", "no enabled API provider supports native Responses WebSocket for this model and connection", false, nil)
			session.noteFailed(errorSummaryFromInference("responses_websocket_unavailable", "no enabled API provider supports Responses WebSocket for this connection", false))
			return
		}
		if turn.session.serviceID != "" {
			// Later turns stay on the provider that opened the connection.
			session.noteRoutingPin(contract.RoutingSelectionWebSocketConnection, turn.session.serviceID)
		}
	}
	candidates, err = handler.bindResponseAffinity(request.Context(), classified, candidates)
	if err != nil {
		writeInferenceError(outWriter, http.StatusConflict, "response_affinity_unavailable", err.Error(), false, nil)
		session.noteFailed(errorSummaryFromInference("response_affinity_unavailable", err.Error(), false))
		return
	}
	// The client's choice explains the provider better than a connection or
	// response it implies.
	session.noteRoutingPin(contract.RoutingSelectionClientPin, pinned)
	if classified.Protocol.IsModelDiscovery() {
		handler.aggregateModelDiscovery(outWriter, request, classified, candidates, routingSettings)
		return
	}
	candidates = handler.preferChannelBinding(request, session, candidates)
	classified, candidates = handler.routeExtensions(request.Context(), session, classified, resolveRequest, candidates)
	if len(candidates) > 1 && candidates[0].Failover != nil && !candidates[0].Failover.Enabled {
		candidates = endpoint.KeepFirstServiceCandidates(candidates)
	}
	handler.executeCandidates(outWriter, request, classified, candidates)
}

var errPrivacyBlocked = errors.New("privacy policy blocked request")

// privacyOutcome carries what the response path needs from the request-side
// decision: the mapping to reverse and how far restoration may reach.
type privacyOutcome struct {
	redactions    []privacy.Redaction
	toolArguments bool
}

// applyPrivacy runs the privacy policy on a request bound for service. A
// backend that is not a configured provider passes an empty service, which is
// never trusted.
func (handler *Handler) applyPrivacy(
	writer http.ResponseWriter,
	request *http.Request,
	classified Request,
	service contract.Service,
) (func(), privacyOutcome, error) {
	session := recordSessionFromContext(request.Context())
	session.beginPrivacyAttempt()
	if handler.privacyFilter == nil {
		session.notePrivacyDecision("allow", contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(contract.PrivacyDecisionNone, nil, nil, nil)
		return func() {}, privacyOutcome{}, nil
	}
	accessTokenID, _ := AccessTokenIDFromContext(request.Context())
	policy, err := handler.privacyFilter.ResolvePolicy(request.Context(), privacy.Scope{
		Protocol:      classified.Protocol,
		Model:         classified.Model,
		ServiceID:     service.ID,
		AccessTokenID: accessTokenID,
	})
	if err != nil {
		return func() {}, privacyOutcome{}, err
	}
	if !policy.Enabled {
		// This branch deliberately does not read, replace, or otherwise touch
		// request.Body. Disabled policy preserves the original byte path.
		session.notePrivacyDecision("allow", contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(contract.PrivacyDecisionNone, nil, nil, nil)
		return func() {}, privacyOutcome{}, nil
	}
	if service.PrivacyTrusted {
		// A trusted provider gets the original byte path, as with a
		// disabled policy, and its attempt keeps no restore mapping.
		session.notePrivacyTrusted()
		session.notePrivacyDecision("allow · trusted", contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(contract.PrivacyDecisionTrusted, nil, nil, nil)
		return func() {}, privacyOutcome{}, nil
	}
	encoding := strings.ToLower(strings.TrimSpace(request.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" {
		return func() {}, privacyOutcome{}, errUnsupportedContentEncoding
	}

	body, buffered, err := handler.bufferPrivacyBody(request)
	if err != nil {
		return func() {}, privacyOutcome{}, err
	}
	finish := func() {}
	if buffered != nil {
		finish = buffered.Close
	}
	session.beginPrivacyInspection(request.Context(), privacyInspectionSummary(policy.Mode, len(body)))
	inspectCtx := privacy.WithInspectionProgress(request.Context(), func(progress privacy.InspectionProgress) {
		// A request served from cache is decided at once; rewriting its
		// record first would only cost a write.
		if progress.Batches == 0 {
			return
		}
		session.updatePrivacyInspection(
			request.Context(),
			privacyProgressSummary(policy.Mode, len(body), progress),
			privacyBatchProgress(progress),
		)
	})
	if session != nil {
		inspectCtx = privacy.WithConversation(inspectCtx, string(session.sessionID))
	}
	policy.ClientType = session.inboundClientType()
	result, err := handler.privacyFilter.Inspect(
		inspectCtx,
		policy,
		classified.Protocol,
		body,
	)
	if err != nil {
		return finish, privacyOutcome{}, err
	}
	threshold := privacyThreshold(policy)
	switch result.Decision {
	case privacy.DecisionAllow:
		session.notePrivacyDecision("allow", contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(contract.PrivacyDecisionAllow, nil, result.SuppressedFindings, threshold)
		return finish, privacyOutcome{}, nil
	case privacy.DecisionWarn:
		// This is a response-only signal. Never add it to request.Header, where
		// it could cross the upstream boundary.
		writer.Header().Set(PolicyWarningHeader, privacy.WarningSummary(result.Findings))
		if handler.policyWarningReporter != nil {
			handler.policyWarningReporter.ReportPolicyWarning(privacy.Warning{
				RequestID:    session.requestID(),
				ClientType:   session.inboundClientType(),
				Protocol:     classified.Protocol,
				ServiceID:    service.ID,
				Findings:     result.Findings,
				Notified:     result.Notified,
				Fingerprints: result.Fingerprints,
			})
		}
		session.notePrivacyDecision("warn", contract.RequestStatusSucceeded)
		session.notePrivacyOutcome(contract.PrivacyDecisionWarn, result.Findings, result.SuppressedFindings, threshold)
		return finish, privacyOutcome{}, nil
	case privacy.DecisionBlock:
		session.notePrivacyDecision("block", contract.RequestStatusBlocked)
		session.notePrivacyOutcome(contract.PrivacyDecisionBlock, result.Findings, result.SuppressedFindings, threshold)
		session.noteProtectedValues(result.Protected)
		return finish, privacyOutcome{}, errPrivacyBlocked
	case privacy.DecisionRedact:
		if buffered == nil {
			return finish, privacyOutcome{}, privacy.ErrUnsafeRewrite
		}
		if handler.maxRequestBodyBytes > 0 && int64(len(result.Body)) > handler.maxRequestBodyBytes {
			return finish, privacyOutcome{}, errMetadataTooLarge
		}
		buffered.Replace(result.Body)
		session.notePrivacyOutcome(contract.PrivacyDecisionRedact, result.Findings, result.SuppressedFindings, threshold)
		session.noteProtectedValues(result.Protected)
		mappingCount := uniqueRedactionMappingCount(result.Redactions)
		session.notePrivacyMapping(
			policy.ResponseRestore,
			mappingCount,
			privacyHitCounts(result.Redactions),
		)
		session.notePrivacyDecision(
			privacyDecisionSummary(mappingCount, result.NoticeInjected, result.SkillListed),
			contract.RequestStatusSucceeded,
		)
		if !policy.ResponseRestore || len(result.Redactions) == 0 {
			return finish, privacyOutcome{}, nil
		}
		return finish, privacyOutcome{
			redactions:    result.Redactions,
			toolArguments: policy.RestoreToolArguments,
		}, nil
	default:
		return finish, privacyOutcome{}, privacy.ErrPolicyUnavailable
	}
}

// privacyInspectionSummary names the detector and input size, never content.
func privacyInspectionSummary(mode privacy.Mode, size int) string {
	summary := "inspecting · " + formatBodySize(size)
	if mode != "" {
		summary = string(mode) + " · " + summary
	}
	return summary
}

// privacyProgressSummary adds how far the model has come. Cached text never
// reaches the model, so it is counted apart from the model's share.
func privacyProgressSummary(mode privacy.Mode, size int, progress privacy.InspectionProgress) string {
	summary := privacyInspectionSummary(mode, size) + " · model " +
		formatBodySize(progress.InspectedBytes) + " of " +
		formatBodySize(progress.Bytes-progress.CachedBytes)
	if progress.CachedBytes > 0 {
		summary += " · cached " + formatBodySize(progress.CachedBytes)
	}
	return summary + " · " + privacyBatchProgress(progress)
}

func privacyBatchProgress(progress privacy.InspectionProgress) string {
	return fmt.Sprintf("batch %d/%d", progress.CompletedBatches, progress.Batches)
}

func formatBodySize(size int) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
}

// detectorFailure names how the detector failed for the local record only;
// the client reply stays generic. A timeout on a long agent transcript and a
// worker that never started need different fixes.
func detectorFailure(err error) (detail, message string) {
	switch {
	case errors.Is(err, privacy.ErrDetectorTimeout):
		return "detector_timeout", "local privacy detector timed out"
	case errors.Is(err, privacy.ErrDetectorLimit):
		return "detector_limit", "local privacy detector input limit exceeded"
	default:
		return "detector_unavailable", "local privacy detector is unavailable"
	}
}

// privacyDecisionSummary records which path explained the placeholders: the
// injected notice, or a placeholder skill the client already listed.
func privacyDecisionSummary(mappingCount int, noticeInjected, skillListed bool) string {
	switch {
	case noticeInjected:
		return fmt.Sprintf("redact · %d · notice", mappingCount)
	case skillListed:
		return fmt.Sprintf("redact · %d · skill", mappingCount)
	default:
		return fmt.Sprintf("redact · %d", mappingCount)
	}
}

func (handler *Handler) writePrivacyError(writer http.ResponseWriter, request *http.Request, err error) {
	session := recordSessionFromContext(request.Context())
	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, errMetadataTooLarge):
		writeInferenceError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the configured size limit", false, nil)
		session.notePrivacyDecision("request_too_large", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("request_too_large", "request body exceeds the configured size limit", false))
	case errors.Is(err, errUnsupportedContentEncoding):
		writeInferenceError(writer, http.StatusUnsupportedMediaType, "unsupported_content_encoding", "encoded inference request bodies cannot be inspected safely", false, nil)
		session.notePrivacyDecision("unsupported_content_encoding", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("unsupported_content_encoding", "encoded inference request bodies cannot be inspected safely", false))
	case errors.Is(err, privacy.ErrPolicyUnavailable):
		writeInferenceError(writer, http.StatusServiceUnavailable, "privacy_policy_unavailable", "privacy policy could not be resolved", true, nil)
		session.notePrivacyDecision("privacy_policy_unavailable", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("privacy_policy_unavailable", "privacy policy could not be resolved", true))
	case errors.Is(err, privacy.ErrDetectorUnavailable),
		errors.Is(err, privacy.ErrDetectorLimit),
		errors.Is(err, privacy.ErrDetectorTimeout):
		detail, message := detectorFailure(err)
		// A stuck frame stops at the same batch on every retry; an inspection
		// that ran out of time stops further along each time.
		if batch := session.privacyInspectionBatch(); batch != "" {
			detail += " · " + batch
		}
		writeInferenceError(writer, http.StatusServiceUnavailable, "safety_engine_unavailable", "local safety engine is unavailable", true, nil)
		session.notePrivacyDecision("safety_engine_unavailable · "+detail, contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("safety_engine_unavailable", message, true))
	case errors.Is(err, privacy.ErrUnsafeInput):
		// These content-dependent processing failures are non-retryable, but
		// are not policy decisions. Only an explicit block is reported as 403.
		writeInferenceError(writer, http.StatusUnprocessableEntity, "privacy_inspection_failed", "local privacy inspection failed: request body could not be inspected safely", false, nil)
		session.notePrivacyDecision("privacy_inspection_failed", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("privacy_inspection_failed", "local privacy inspection failed: request body could not be inspected safely", false))
	case errors.Is(err, privacy.ErrUnsafeRewrite):
		writeInferenceError(writer, http.StatusUnprocessableEntity, "privacy_redaction_failed", "local privacy redaction failed: request body could not be rewritten safely", false, nil)
		session.notePrivacyDecision("privacy_redaction_failed", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("privacy_redaction_failed", "local privacy redaction failed: request body could not be rewritten safely", false))
	case errors.Is(err, errPrivacyBlocked):
		writeInferenceError(writer, http.StatusForbidden, "policy_blocked", "request was blocked by local privacy policy", false, nil)
		session.noteBlocked(errorSummaryFromInference("policy_blocked", "request was blocked by local privacy policy", false))
	default:
		writeInferenceError(writer, http.StatusServiceUnavailable, "safety_engine_unavailable", "local safety engine is unavailable", true, nil)
		session.notePrivacyDecision("safety_engine_unavailable", contract.RequestStatusFailed)
		session.noteFailed(errorSummaryFromInference("safety_engine_unavailable", "local safety engine is unavailable", true))
	}
}

type privacyBufferedBody struct {
	request *http.Request
	current *metadataPermitBody
}

func (handler *Handler) bufferPrivacyBody(request *http.Request) ([]byte, *privacyBufferedBody, error) {
	if request.Body == nil || request.Body == http.NoBody {
		return nil, nil, nil
	}

	var release func()
	if existing, ok := request.Body.(*metadataPermitBody); ok {
		release = existing.transferPermit()
	} else {
		var err error
		release, err = handler.acquireMetadataPermit(request.Context())
		if err != nil {
			return nil, nil, err
		}
	}
	original := request.Body
	body, err := readRequestBody(original, handler.maxRequestBodyBytes)
	if errors.Is(err, errMetadataTooLarge) {
		release()
		_ = original.Close()
		return nil, nil, errMetadataTooLarge
	}
	if err != nil {
		release()
		_ = original.Close()
		return nil, nil, privacy.ErrUnsafeInput
	}
	if err := original.Close(); err != nil {
		release()
		return nil, nil, privacy.ErrUnsafeInput
	}
	buffered := &privacyBufferedBody{request: request}
	buffered.current = &metadataPermitBody{
		ReadCloser: io.NopCloser(bytes.NewReader(body)),
	}
	request.Body = buffered.current
	// The body is already in memory. Free the inspection slot before
	// Detect/forward so concurrent streams are not limited by the inspect cap.
	release()
	return body, buffered, nil
}

func (handler *Handler) acquireMetadataPermit(ctx context.Context) (func(), error) {
	select {
	case handler.metadataSlots <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-handler.metadataSlots })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (body *privacyBufferedBody) Replace(replacement []byte) {
	release := body.current.transferPermit()
	_ = body.current.Close()
	copied := replacement
	body.current = &metadataPermitBody{
		ReadCloser: io.NopCloser(bytes.NewReader(copied)),
		release:    release,
	}
	body.request.Body = body.current
	body.request.ContentLength = int64(len(copied))
	body.request.Header.Set("Content-Length", strconv.Itoa(len(copied)))
	body.request.TransferEncoding = nil
	body.request.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(copied)), nil
	}
}

func (body *privacyBufferedBody) Close() {
	if body != nil && body.current != nil {
		_ = body.current.Close()
	}
}

// allowedHostAliases accepts the loopback names that reach the same port:
// clients are configured with localhost, which resolves to either family.
func allowedHostAliases(allowedHost string) []string {
	if allowedHost == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(allowedHost)
	if err != nil || host != "127.0.0.1" {
		return []string{allowedHost}
	}
	return []string{allowedHost, net.JoinHostPort("localhost", port), net.JoinHostPort("::1", port)}
}

func (handler *Handler) hostAllowed(host string) bool {
	if handler.allowedHosts == nil {
		return true
	}
	return slices.Contains(handler.allowedHosts, strings.ToLower(host))
}

func (handler *Handler) allowLocalCaller(writer http.ResponseWriter, request *http.Request) bool {
	if !handler.hostAllowed(request.Host) {
		handler.writeBoundaryError(writer, request, http.StatusMisdirectedRequest, "host_forbidden", "request Host does not match the inference listener")
		return false
	}
	return true
}

func (handler *Handler) serveReachability(writer http.ResponseWriter, request *http.Request) {
	if !handler.allowLocalCaller(writer, request) {
		return
	}
	writer.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodGet {
		writer.Header().Set("Allow", http.MethodGet)
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writer.Header().Set(ReachabilityHeader, "1")
	writer.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) allowInferenceBoundary(writer http.ResponseWriter, request *http.Request) bool {
	if !handler.allowLocalCaller(writer, request) {
		return false
	}
	if handler.accessTokenAuthenticator != nil {
		if request.URL.Query().Has("key") || request.URL.Query().Has("api_key") || request.URL.Query().Has("access_token") {
			handler.writeBoundaryError(writer, request, http.StatusUnauthorized, "token_query_forbidden", "local access tokens are not accepted in query parameters")
			return false
		}
		token, ok := localClientCredential(request.Header)
		if !ok {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="astrlink-inference"`)
			handler.writeBoundaryError(writer, request, http.StatusUnauthorized, "invalid_access_token", "a valid local access token is required")
			return false
		}
		var tokenID contract.AccessTokenID
		var services contract.AccessTokenServices
		var err error
		if scoped, ok := handler.accessTokenAuthenticator.(ScopedAccessTokenAuthenticator); ok {
			tokenID, services, err = scoped.AuthenticateAccessTokenScope(request.Context(), token)
		} else {
			tokenID, err = handler.accessTokenAuthenticator.AuthenticateAccessToken(request.Context(), token)
		}
		if err != nil || tokenID == "" {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="astrlink-inference"`)
			handler.writeBoundaryError(writer, request, http.StatusUnauthorized, "invalid_access_token", "a valid local access token is required")
			return false
		}
		ctx := context.WithValue(request.Context(), accessTokenIDContextKey{}, tokenID)
		*request = *request.WithContext(endpoint.WithAccessTokenServices(ctx, services))
	}
	route, _, known := matchProtocolRoute(request.URL.Path)
	if !known || route.method != http.MethodPost || request.Method != http.MethodPost {
		return true
	}
	contentType := request.Header.Get("Content-Type")
	if contentType == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && mediaType == "multipart/form-data" && request.URL.Path == "/v1/images/edits" && handler.tasks != nil && handler.tasks.Claims(plugin.TaskProtocolImage) {
		// A task plugin's image edit may upload its images.
		return true
	}
	if err != nil || mediaType != "application/json" {
		handler.writeRecordedInferenceError(writer, request, http.StatusUnsupportedMediaType, "unsupported_media_type", "inference request bodies must use application/json", false, nil)
		return false
	}
	return true
}

func (handler *Handler) loadAuditSettings(ctx context.Context) contract.AuditSettings {
	settings := contract.DefaultAuditSettings()
	if handler.auditSettings == nil {
		return settings
	}
	loaded, err := handler.auditSettings.GetAuditSettings(ctx)
	if err != nil {
		if handler.recordLogger != nil {
			handler.recordLogger("audit settings load failed: %v", err)
		}
		return settings
	}
	return loaded
}

func (handler *Handler) startRecordSession(request *http.Request, classified Request) *recordSession {
	accessTokenID, _ := AccessTokenIDFromContext(request.Context())
	session := newRecordSession(classified, accessTokenID, handler.loadAuditSettings(request.Context()))
	if test, _ := request.Context().Value(serviceTestKey{}).(bool); test {
		session.clientType = contract.ClientAstrLink
	} else {
		session.clientType = detectClientType(request.Header)
	}
	session.clientHost = classified.clientHost
	if session.clientHost == "" {
		session.clientHost = detectClientHostFromHeaders(request.Header)
	}
	session.privacyGated = handler.privacyFilter != nil
	session.bindPersistence(handler.requestRecords, handler.auditBlobs, handler.recordLogger)
	if handler.requestRecords != nil {
		fingerprinter, linkFingerprinter, contextFingerprinter := handler.sessionFingerprints.get(request.Context(), handler.auditBlobs, handler.recordLogger)
		session.fingerprinter, session.linkFingerprinter = fingerprinter, linkFingerprinter
		session.observeContext(classified.context, contextFingerprinter)
		if session.linkFingerprinter != nil {
			// For agents without parent thread IDs, match the delegated prompts.
			session.scanner.watchSpawns(session.clientType == contract.ClientDeepSeekHarness)
		}
	}
	session.resolveSession(request.Context(), handler.requestRecords, handler.recordLogger)
	if tag, ok := request.Context().Value(acpHeadersKey{}).(acpHeaders); ok && tag.id != "" && handler.validACPCall != nil && handler.validACPCall(tag.id, tag.proof) {
		session.acpCallID = tag.id
	}
	if handler.requestMetadata != nil {
		session.metadata = handler.requestMetadata.Resolve(request.Header, accessTokenID, nil)
	}
	// Snapshot the redacted HTTP envelope before any privacy or routing
	// rewrite mutates the request (ADR 0008).
	session.captureHTTPRequestMeta(request)
	session.attachRequestCapture(request)
	return session
}

// writeBoundaryError rejects a request before its access token is accepted.
// The loopback listener records it like any inference error; a
// network-exposed listener does not, since anyone who reaches the port could
// otherwise fill the request records.
func (handler *Handler) writeBoundaryError(writer http.ResponseWriter, request *http.Request, status int, code, message string) {
	if handler.networkExposed {
		writeInferenceError(writer, status, code, message, false, nil)
		return
	}
	handler.writeRecordedInferenceError(writer, request, status, code, message, false, nil)
}

// writeRecordedInferenceError writes a local inference-plane error and, when
// the path maps to a known protocol, persists a failed request record so
// boundary failures such as invalid_access_token appear in the operator list.
// A HEAD request only probes the endpoint, so it gets the answer unrecorded.
func (handler *Handler) writeRecordedInferenceError(
	writer http.ResponseWriter,
	request *http.Request,
	status int,
	code, message string,
	retryable bool,
	details []errorDetail,
) {
	classified, ok := classifyFromPath(request)
	if !ok || request.Method == http.MethodHead {
		writeInferenceError(writer, status, code, message, retryable, details)
		return
	}
	session := handler.startRecordSession(request, classified)
	writeInferenceError(session.wrap(writer), status, code, message, retryable, details)
	if request.Context().Err() != nil {
		session.noteCancelled()
	} else {
		session.noteFailed(errorSummaryFromInference(code, message, retryable))
	}
	session.finish(context.Background(), handler.requestRecords, handler.auditBlobs, handler.recordLogger)
}

func localClientCredential(header http.Header) (string, bool) {
	credentials := make([]string, 0, 3)
	if values := header.Values("Authorization"); len(values) > 0 {
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
			return "", false
		}
		credentials = append(credentials, strings.TrimPrefix(values[0], "Bearer "))
	}
	for _, name := range []string{"X-Api-Key", "X-Goog-Api-Key"} {
		if values := header.Values(name); len(values) > 0 {
			if len(values) != 1 {
				return "", false
			}
			credentials = append(credentials, values[0])
		}
	}
	if len(credentials) == 0 || credentials[0] == "" {
		return "", false
	}
	// Anthropic-compatible clients (Cherry Studio, official SDK) commonly send
	// the same token as both Authorization and X-Api-Key. That is one
	// credential, not an ambiguous pair. Differing values stay rejected.
	for _, credential := range credentials[1:] {
		if credential != credentials[0] {
			return "", false
		}
	}
	return credentials[0], true
}

func (handler *Handler) autoCategory(ctx context.Context, classified Request) string {
	if classified.Model != contract.AstrLinkAutoModelID {
		return ""
	}
	if handler.classifier == nil || autotext.IsBlank(classified.lastUserText) {
		return ""
	}
	outcome := handler.classifier.Classify(ctx, classified.lastUserText)
	if !outcome.OK() {
		return ""
	}
	return outcome.Category
}

func (handler *Handler) classify(request *http.Request) (Request, func(), error) {
	release, err := handler.acquireMetadataPermit(request.Context())
	if err != nil {
		return Request{}, func() {}, err
	}
	limit, tooLarge := handler.decodedBodyLimit()
	sentBodyHeaders, err := decodeRequestBody(request, limit, tooLarge)
	if err != nil {
		release()
		return Request{}, func() {}, err
	}
	classified, classifyErr := classify(request, handler.maxRequestBodyBytes)
	if classifyErr != nil {
		if replay, buffered := request.Body.(*replayReadCloser); buffered {
			_ = replay.Close()
		}
		release()
		return Request{}, func() {}, classifyErr
	}
	classified.sentBodyHeaders = sentBodyHeaders
	// Inspection is done. Holding the slot through resolve + upstream
	// streaming caps the whole gateway at four in-flight AI requests.
	release()
	return classified, func() {}, nil
}

// metadataPermitBody keeps an inspection permit until the body is consumed,
// closed, or the caller transfers/releases it. The permit only bounds
// concurrent parse/inspect work, not in-flight upstream streams.
type metadataPermitBody struct {
	io.ReadCloser
	releaseMu sync.Mutex
	release   func()
	closeOnce sync.Once
	closeErr  error
}

func (body *metadataPermitBody) Read(buffer []byte) (int, error) {
	read, err := body.ReadCloser.Read(buffer)
	if errors.Is(err, io.EOF) {
		body.releasePermit()
	}
	return read, err
}

func (body *metadataPermitBody) Close() error {
	body.closeOnce.Do(func() {
		body.closeErr = body.ReadCloser.Close()
		body.releasePermit()
	})
	return body.closeErr
}

func (body *metadataPermitBody) releasePermit() {
	body.releaseMu.Lock()
	release := body.release
	body.release = nil
	body.releaseMu.Unlock()
	if release != nil {
		release()
	}
}

func (body *metadataPermitBody) transferPermit() func() {
	body.releaseMu.Lock()
	release := body.release
	body.release = nil
	body.releaseMu.Unlock()
	if release == nil {
		return func() {}
	}
	return release
}

func (handler *Handler) writeResolveError(writer http.ResponseWriter, request *http.Request, classified Request, err error) {
	if request.Context().Err() != nil {
		return
	}
	session := recordSessionFromContext(request.Context())
	var capabilityErr *endpoint.CapabilityUnavailableError
	var pinnedErr *endpoint.PinnedServiceError
	var scopeErr *endpoint.AccessTokenScopeError
	switch {
	case errors.As(err, &scopeErr):
		message := accessTokenScopeMessage(scopeErr, classified)
		writeInferenceError(writer, http.StatusForbidden, "access_token_scope", message, false, nil)
		session.noteFailed(errorSummaryFromInference("access_token_scope", message, false))
	case errors.As(err, &pinnedErr):
		message := pinnedServiceMessage(pinnedErr, classified)
		writeInferenceError(writer, http.StatusUnprocessableEntity, "api_provider_unavailable", message, false, nil)
		session.noteFailed(errorSummaryFromInference("api_provider_unavailable", message, false))
	case errors.As(err, &capabilityErr):
		message := writeMissingCapability(
			writer,
			capabilityErr.Protocol,
			// The resolver saw the routing model; report what the client sent.
			classified.Model,
			capabilityErr.Modes,
			capabilityErr.Streaming,
		)
		session.noteFailed(errorSummaryFromInference("missing_protocol_capability", message, false))
	case errors.Is(err, endpoint.ErrNoEndpoint):
		message := writeMissingCapability(
			writer,
			classified.Protocol,
			classified.Model,
			[]contract.CapabilityMode{
				contract.CapabilityModeNative,
				contract.CapabilityModeDelegated,
			},
			classified.Streaming,
		)
		session.noteFailed(errorSummaryFromInference("missing_protocol_capability", message, false))
	case errors.Is(err, endpoint.ErrNoHealthyEndpoint):
		var limited *endpoint.RateLimitedCandidatesError
		_ = errors.As(err, &limited)
		session.noteFailed(writeRateLimited(writer, classified, limited, time.Now()))
	case errors.Is(err, endpoint.ErrUnavailable):
		writeInferenceError(writer, http.StatusServiceUnavailable, "endpoint_resolver_unavailable", "upstream endpoint configuration is not available yet", true, []errorDetail{{
			Protocol: string(classified.Protocol), RequiredPlanTypes: []string{string(contract.PlanTypeNative), string(contract.PlanTypeDelegated)},
		}})
		session.noteFailed(errorSummaryFromInference("endpoint_resolver_unavailable", "upstream endpoint configuration is not available yet", true))
	default:
		writeInferenceError(writer, http.StatusServiceUnavailable, "endpoint_resolver_unavailable", "upstream endpoint resolution failed", true, []errorDetail{{
			Protocol: string(classified.Protocol), RequiredPlanTypes: []string{string(contract.PlanTypeNative), string(contract.PlanTypeDelegated)},
		}})
		session.noteFailed(errorSummaryFromInference("endpoint_resolver_unavailable", "upstream endpoint resolution failed", true))
	}
}

// accessTokenScopeMessage names only what the client sent: the provider ID
// or the model. It never lists providers the token cannot use.
func accessTokenScopeMessage(err *endpoint.AccessTokenScopeError, classified Request) string {
	if err.Service != "" {
		return fmt.Sprintf("this access token may not use the API provider named in %s", ServiceHeader)
	}
	if classified.Model != "" {
		return fmt.Sprintf("none of the API providers this access token may use serve model %q", classified.Model)
	}
	return "none of the API providers this access token may use can serve this request"
}

// pinnedServiceMessage tells the client why the provider it named in
// ServiceHeader cannot serve the request, since no other provider will.
func pinnedServiceMessage(err *endpoint.PinnedServiceError, classified Request) string {
	if err.Name == "" {
		return fmt.Sprintf("API provider %q named in %s does not exist", err.Service, ServiceHeader)
	}
	switch err.Reason {
	case contract.RoutingSkipDisabled:
		return fmt.Sprintf("API provider %q is turned off", err.Name)
	case contract.RoutingSkipNotConnected:
		return fmt.Sprintf("API provider %q is not signed in", err.Name)
	case contract.RoutingSkipRiskPaused:
		return fmt.Sprintf("API provider %q is paused after its upstream reported a risk", err.Name)
	case contract.RoutingSkipModelNotListed:
		return fmt.Sprintf("API provider %q does not serve model %q", err.Name, classified.Model)
	case contract.RoutingSkipStreamingUnsupported:
		return fmt.Sprintf("API provider %q cannot stream model %q", err.Name, classified.Model)
	case contract.RoutingSkipConversionUnavailable:
		return fmt.Sprintf("API provider %q serves model %q in a format this request cannot be converted to", err.Name, classified.Model)
	default:
		return fmt.Sprintf("API provider %q does not accept %s requests", err.Name, classified.Protocol)
	}
}

// writeMissingCapability returns the message it wrote, for the record.
func writeMissingCapability(
	writer http.ResponseWriter,
	protocol contract.ProtocolID,
	model string,
	modes []contract.CapabilityMode,
	streaming bool,
) string {
	modeDescription, planTypes := capabilityModeDescription(modes)
	message := fmt.Sprintf(
		"no enabled endpoint provides protocol %q in %s mode with streaming=%t",
		protocol,
		modeDescription,
		streaming,
	)
	reason := fmt.Sprintf("required mode=%s; streaming=%t", modeDescription, streaming)
	if model != "" {
		message += fmt.Sprintf(" for model %q", model)
		reason += fmt.Sprintf("; model=%q", model)
	}
	writeInferenceError(
		writer,
		http.StatusUnprocessableEntity,
		"missing_protocol_capability",
		message,
		false,
		[]errorDetail{{
			Protocol:          string(protocol),
			Reason:            reason,
			RequiredPlanTypes: planTypes,
		}},
	)
	return message
}

func writePlannerCapability(writer http.ResponseWriter, capability *planner.CapabilityUnavailableError) {
	if capability == nil {
		writeMissingCapability(
			writer,
			"",
			"",
			[]contract.CapabilityMode{
				contract.CapabilityModeNative,
				contract.CapabilityModeDelegated,
			},
			false,
		)
		return
	}
	writeMissingCapability(
		writer,
		capability.Protocol,
		"",
		[]contract.CapabilityMode{capability.Mode},
		capability.Streaming,
	)
}

func capabilityModeDescription(modes []contract.CapabilityMode) (string, []string) {
	description := make([]string, 0, len(modes))
	planTypes := make([]string, 0, len(modes))
	seen := make(map[contract.CapabilityMode]struct{}, len(modes))
	for _, mode := range modes {
		if _, duplicate := seen[mode]; duplicate || !mode.Valid() {
			continue
		}
		seen[mode] = struct{}{}
		description = append(description, string(mode))
		planTypes = append(planTypes, string(mode))
	}
	if len(description) == 0 {
		return "native or delegated", []string{
			string(contract.PlanTypeNative),
			string(contract.PlanTypeDelegated),
		}
	}
	return strings.Join(description, " or "), planTypes
}

type errorEnvelope struct {
	// Type is "error" for Anthropic clients.
	Type      string         `json:"type,omitempty"`
	Error     inferenceError `json:"error"`
	RequestID string         `json:"request_id"`
}

type inferenceError struct {
	// Type and Status carry the client protocol's own error classification.
	Type      string        `json:"type,omitempty"`
	Status    string        `json:"status,omitempty"`
	Code      string        `json:"code"`
	Message   string        `json:"message"`
	Retryable bool          `json:"retryable"`
	Details   []errorDetail `json:"details"`
}

type errorDetail struct {
	Protocol          string   `json:"protocol,omitempty"`
	ServiceID         string   `json:"service_id,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	RequiredPlanTypes []string `json:"required_plan_types,omitempty"`
	RetryAfterSeconds int      `json:"retry_after_seconds,omitempty"`
}

// writeRateLimited reports that every route is cooling after an upstream
// rate limit or overload, so nothing was sent upstream. The record keeps
// the same text the client received.
func writeRateLimited(
	writer http.ResponseWriter,
	classified Request,
	limited *endpoint.RateLimitedCandidatesError,
	now time.Time,
) contract.ErrorSummary {
	details := make([]errorDetail, 0)
	routes := make([]string, 0)
	retryAfter := 0
	if limited != nil {
		for _, limit := range limited.Limits {
			seconds := max(int(math.Ceil(limit.Until.Sub(now).Seconds())), 1)
			name := limit.ServiceName
			if name == "" {
				name = string(limit.Service)
			}
			details = append(details, errorDetail{
				Protocol:          string(classified.Protocol),
				ServiceID:         string(limit.Service),
				Reason:            fmt.Sprintf("upstream reported a rate limit or overload for model %q", limit.Model),
				RetryAfterSeconds: seconds,
			})
			routes = append(routes, fmt.Sprintf("%s (model %q, %ds left)", name, limit.Model, seconds))
		}
		if retryAt := limited.RetryAt(); !retryAt.IsZero() {
			retryAfter = max(int(math.Ceil(retryAt.Sub(now).Seconds())), 1)
		}
	}
	subject := "this request"
	if classified.Model != "" {
		subject = fmt.Sprintf("model %q", classified.Model)
	}
	message := fmt.Sprintf(
		"every provider for %s is waiting out an upstream rate limit or overload cooldown; nothing was sent upstream",
		subject,
	)
	if len(routes) > 0 {
		message += ": " + strings.Join(routes, ", ")
	}
	message = contract.ClampRunes(message, 1024)
	if retryAfter > 0 {
		writer.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	writeInferenceError(writer, http.StatusTooManyRequests, "upstream_rate_limited", message, true, details)
	return errorSummaryFromInference("upstream_rate_limited", message, true)
}

func writeInferenceError(writer http.ResponseWriter, status int, code, message string, retryable bool, details []errorDetail) {
	if details == nil {
		details = []errorDetail{}
	}
	header := writer.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	envelope := errorEnvelope{
		Error:     inferenceError{Code: code, Message: message, Retryable: retryable, Details: details},
		RequestID: newRequestID(),
	}
	if session := recordSessionFromWriter(writer); session != nil {
		// The id the client sees is the record the operator looks up.
		envelope.RequestID = string(session.id)
		switch session.classified.Protocol {
		case contract.ProtocolAnthropicMessages:
			// Anthropic SDKs classify errors by error.type.
			envelope.Type = "error"
			envelope.Error.Type = anthropicErrorType(status)
		case contract.ProtocolGoogleGenerateContent, contract.ProtocolGoogleModels, contract.ProtocolGoogleEmbeddings:
			envelope.Error.Status = googleErrorStatus(status)
		}
	}
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(envelope)
}

// recordSessionFromWriter finds the request record behind writer's wrappers.
func recordSessionFromWriter(writer http.ResponseWriter) *recordSession {
	for writer != nil {
		if recorded, ok := writer.(*recordStatusWriter); ok {
			return recorded.session
		}
		wrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		writer = wrapper.Unwrap()
	}
	return nil
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusPaymentRequired:
		return "billing_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusGatewayTimeout:
		return "timeout_error"
	}
	if status >= http.StatusInternalServerError {
		return "api_error"
	}
	return "invalid_request_error"
}

func googleErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "ABORTED"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	}
	if status >= http.StatusInternalServerError {
		return "INTERNAL"
	}
	return "FAILED_PRECONDITION"
}

func newRequestID() string {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "req_unavailable"
	}
	return "req_" + hex.EncodeToString(value[:])
}
