package contract

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxServiceModels = 2000

// ServiceID is the single stable identity used by configured API services,
// routes, execution plans, health state, and request records.
type ServiceID string

// ServiceKind is a product-level service type. HTTP gateways/providers and
// browser-authorized subscriptions deliberately share this one taxonomy.
type ServiceKind string

const (
	ServiceKindCodexSubscription       ServiceKind = "codex_subscription"
	ServiceKindClaudeSubscription      ServiceKind = "claude_subscription"
	ServiceKindGrokSubscription        ServiceKind = "grok_subscription"
	ServiceKindAntigravitySubscription ServiceKind = "antigravity_subscription"
	ServiceKindCopilotSubscription     ServiceKind = "copilot_subscription"
	ServiceKindDroidSubscription       ServiceKind = "droid_subscription"
	ServiceKindOpenCodeGo              ServiceKind = "opencode_go"
	ServiceKindOpenCodeZen             ServiceKind = "opencode_zen"
	ServiceKindKimiCoding              ServiceKind = "kimi_coding"
	ServiceKindGLMCoding               ServiceKind = "glm_coding"
	ServiceKindMiniMaxCoding           ServiceKind = "minimax_coding"
	ServiceKindNewAPI                  ServiceKind = "newapi"
	ServiceKindMagpie                  ServiceKind = "magpie"
	ServiceKindOpenAI                  ServiceKind = "openai"
	ServiceKindAnthropic               ServiceKind = "anthropic"
	ServiceKindGemini                  ServiceKind = "gemini"
	ServiceKindVertex                  ServiceKind = "vertex"
	ServiceKindOpenAICompatible        ServiceKind = "openai_compatible"
	ServiceKindDeepSeek                ServiceKind = "deepseek"
	ServiceKindQwen                    ServiceKind = "qwen"
	ServiceKindMoonshot                ServiceKind = "moonshot"
	ServiceKindGLM                     ServiceKind = "glm"
	ServiceKindMiniMax                 ServiceKind = "minimax"
	ServiceKindDoubao                  ServiceKind = "doubao"
	ServiceKindXAI                     ServiceKind = "xai"
	ServiceKindCustom                  ServiceKind = "custom"
	// ServiceKindPlugin is a provider a plugin adapts: its HTTP connection
	// holds the address and key, and ServicePlugin names the plugin.
	ServiceKindPlugin ServiceKind = "plugin"
)

func (kind ServiceKind) Valid() bool {
	switch kind {
	case ServiceKindCodexSubscription, ServiceKindNewAPI, ServiceKindMagpie, ServiceKindOpenAI,
		ServiceKindAnthropic, ServiceKindGemini, ServiceKindVertex, ServiceKindOpenAICompatible,
		ServiceKindCustom, ServiceKindClaudeSubscription, ServiceKindGrokSubscription, ServiceKindAntigravitySubscription,
		ServiceKindCopilotSubscription, ServiceKindDroidSubscription, ServiceKindOpenCodeGo,
		ServiceKindOpenCodeZen, ServiceKindKimiCoding, ServiceKindGLMCoding, ServiceKindMiniMaxCoding,
		ServiceKindDeepSeek, ServiceKindQwen, ServiceKindMoonshot, ServiceKindGLM, ServiceKindMiniMax, ServiceKindDoubao, ServiceKindXAI,
		ServiceKindPlugin:
		return true
	default:
		return false
	}
}

func (kind ServiceKind) IsSubscription() bool {
	return kind == ServiceKindCodexSubscription || kind == ServiceKindClaudeSubscription || kind == ServiceKindGrokSubscription ||
		kind == ServiceKindAntigravitySubscription || kind == ServiceKindCopilotSubscription ||
		kind == ServiceKindDroidSubscription
}

func (kind ServiceKind) SubscriptionProvider() SubscriptionProvider {
	switch kind {
	case ServiceKindClaudeSubscription:
		return SubscriptionProviderClaudeCode
	case ServiceKindAntigravitySubscription:
		return SubscriptionProviderAntigravity
	case ServiceKindGrokSubscription:
		return SubscriptionProviderXAIGrok
	case ServiceKindCopilotSubscription:
		return SubscriptionProviderGitHubCopilot
	case ServiceKindDroidSubscription:
		return SubscriptionProviderFactoryDroid
	case ServiceKindCodexSubscription:
		return SubscriptionProviderOpenAICodex
	default:
		return ""
	}
}

func (kind ServiceKind) IsHTTP() bool {
	return kind.Valid() && !kind.IsSubscription()
}

// HTTPConnection contains non-secret transport configuration for an HTTP API
// service. Credential bytes remain in the dedicated local credential table.
type HTTPConnection struct {
	BaseURL       string              `json:"base_url"`
	Auth          ServiceAuth         `json:"auth"`
	CredentialRef string              `json:"credential_ref,omitempty"`
	ModelListPath string              `json:"model_list_path,omitempty"`
	Vertex        *VertexConnection   `json:"vertex,omitempty"`
	KeyStrategy   KeyRotationStrategy `json:"key_strategy,omitempty"`
	Keys          []ServiceKey        `json:"keys,omitempty"`
}

// SupportsMultiKey reports whether this HTTP connection's auth scheme allows a
// multi-key API pool.
func (connection HTTPConnection) SupportsMultiKey() bool {
	return connection.Auth.Scheme.SupportsMultiKey()
}

// HasKeyPool reports whether this HTTP connection uses a multi-key pool rather
// than a single credential.
func (connection HTTPConnection) HasKeyPool() bool {
	return len(connection.Keys) > 0
}

// EffectiveKeyStrategy returns the active rotation strategy, defaulting to
// priority when omitted.
func (connection HTTPConnection) EffectiveKeyStrategy() KeyRotationStrategy {
	return connection.KeyStrategy.Effective()
}

// EffectiveKeys returns a cloned slice of pool keys when multi-key pool mode is
// active, or nil for single-key connections.
func (connection HTTPConnection) EffectiveKeys() []ServiceKey {
	if len(connection.Keys) == 0 {
		return nil
	}
	return slices.Clone(connection.Keys)
}

// KeyByID finds a configured key slot in the pool by ID.
func (connection HTTPConnection) KeyByID(keyID string) (ServiceKey, bool) {
	for _, key := range connection.Keys {
		if key.ID == keyID {
			return key, true
		}
	}
	return ServiceKey{}, false
}

// ValidateModelListPath accepts an absolute URL path appended to base_url for
// model discovery. Query strings and fragments are rejected because the prober
// builds its own pagination query.
func ValidateModelListPath(path string) error {
	if len(path) > 2048 {
		return fmt.Errorf("model_list_path exceeds 2048 characters")
	}
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("model_list_path must start with /")
	}
	if strings.ContainsAny(path, "?#") {
		return fmt.Errorf("model_list_path must not contain a query or fragment")
	}
	if strings.TrimSpace(path) != path || strings.ContainsAny(path, " \t\r\n") {
		return fmt.Errorf("model_list_path must not contain whitespace")
	}
	return nil
}

func (connection HTTPConnection) Validate(serviceID ServiceID) error {
	if connection.Vertex != nil {
		if err := connection.Vertex.Validate(); err != nil {
			return err
		}
		if connection.BaseURL != connection.Vertex.BaseURL() || connection.Auth.Scheme != AuthSchemeGoogleServiceAccount {
			return fmt.Errorf("vertex requires its official regional base_url and service account authentication")
		}
	}
	if err := connection.Auth.Validate(); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if len(connection.BaseURL) > 2048 {
		return fmt.Errorf("base_url exceeds 2048 characters")
	}
	parsed, err := url.Parse(connection.BaseURL)
	if err != nil {
		return fmt.Errorf("parse base_url: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("base_url must be an absolute http(s) URL")
	}
	if parsed.User != nil {
		return fmt.Errorf("base_url must not contain credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("base_url must not contain a query or fragment")
	}
	if connection.ModelListPath != "" {
		if err := ValidateModelListPath(connection.ModelListPath); err != nil {
			return err
		}
	}
	if connection.CredentialRef != "" {
		if err := ValidateCredentialRef(connection.CredentialRef); err != nil {
			return err
		}
		want := "local://service/" + string(serviceID)
		if connection.CredentialRef != want {
			return fmt.Errorf("http credential_ref must equal %q", want)
		}
	}
	if connection.KeyStrategy != "" {
		if !connection.KeyStrategy.Valid() {
			return fmt.Errorf("unknown key_strategy %q", connection.KeyStrategy)
		}
		if !connection.SupportsMultiKey() {
			return fmt.Errorf("key_strategy requires an API-key authentication scheme")
		}
	}
	if len(connection.Keys) > 0 {
		if !connection.SupportsMultiKey() {
			return fmt.Errorf("multi-key pool requires an API-key authentication scheme")
		}
		if connection.CredentialRef != "" {
			return fmt.Errorf("http credential_ref must be empty when keys are configured")
		}
		if len(connection.Keys) > MaxServiceKeys {
			return fmt.Errorf("keys must contain at most %d items", MaxServiceKeys)
		}
		seen := make(map[string]struct{}, len(connection.Keys))
		for index, key := range connection.Keys {
			if err := key.Validate(serviceID); err != nil {
				return fmt.Errorf("keys[%d]: %w", index, err)
			}
			if _, duplicate := seen[key.ID]; duplicate {
				return fmt.Errorf("keys[%d]: duplicate key id %q", index, key.ID)
			}
			seen[key.ID] = struct{}{}
		}
	}
	return nil
}

// SubscriptionConnection is the non-secret lifecycle state for a
// browser-authorized subscription. OAuth tokens never enter this document.
type SubscriptionConnection struct {
	Provider          SubscriptionProvider `json:"provider"`
	Status            SubscriptionStatus   `json:"status"`
	AccountHint       string               `json:"account_hint,omitempty"`
	ProviderAccountID string               `json:"provider_account_id,omitempty"`
	// PlanType is the plan the last usage read reported, kept so the account
	// stays in its plan's package after a restart. It never leaves the device.
	PlanType string `json:"plan_type,omitempty"`
	// Mode is empty on documents written before modes existed; they are legacy.
	Mode                  SubscriptionMode   `json:"mode,omitempty"`
	CredentialRef         string             `json:"credential_ref,omitempty"`
	AuthorizationBoundary string             `json:"authorization_boundary,omitempty"`
	TokenExpiresAt        *time.Time         `json:"token_expires_at,omitempty"`
	LastRefreshAt         *time.Time         `json:"last_refresh_at,omitempty"`
	LastError             *SubscriptionError `json:"last_error,omitempty"`
	Risk                  *SubscriptionRisk  `json:"risk,omitempty"`
}

func (connection SubscriptionConnection) Validate(serviceID ServiceID) error {
	account := SubscriptionAccount{
		ID:                    serviceID,
		Provider:              connection.Provider,
		Status:                connection.Status,
		DisplayName:           "service",
		AccountHint:           connection.AccountHint,
		ProviderAccountID:     connection.ProviderAccountID,
		PlanType:              connection.PlanType,
		Mode:                  connection.Mode,
		CredentialRef:         connection.CredentialRef,
		Capabilities:          connection.Provider.Capabilities(),
		AuthorizationBoundary: connection.AuthorizationBoundary,
		TokenExpiresAt:        connection.TokenExpiresAt,
		LastRefreshAt:         connection.LastRefreshAt,
		LastError:             connection.LastError,
		Risk:                  connection.Risk,
		CreatedAt:             time.Unix(1, 0).UTC(),
		UpdatedAt:             time.Unix(1, 0).UTC(),
	}
	return account.Validate()
}

// Service is the canonical configured API-service aggregate. Exactly one
// variant payload is present, determined by Kind.
type Service struct {
	// UpstreamRevision identifies this local connection for observations made in flight.
	UpstreamRevision string        `json:"-"`
	Proxy            *ServiceProxy `json:"proxy,omitempty"`
	// Nil preserves the provider default for existing documents; explicit false is retained.
	ResponsesWebSocketEnabled *bool `json:"responses_websocket_enabled,omitempty"`
	// PrivacyTrusted forwards requests to this provider as the client wrote
	// them: the privacy policy neither inspects nor rewrites them.
	PrivacyTrusted bool `json:"privacy_trusted,omitempty"`
	// ModelRedirects belong to this provider alone: a requested model is
	// served as the rule's target when the provider lists it. Routing keeps
	// the requested model, so other providers that list it can still serve it.
	ModelRedirects []ModelRedirect `json:"model_redirects,omitempty"`
	// ModelProtocols pin the protocol this provider is called in for a model
	// it serves, replacing the kind's built-in choice for that model.
	ModelProtocols []ModelProtocol         `json:"model_protocols,omitempty"`
	FailurePolicy  *FailurePolicy          `json:"failure_policy,omitempty"`
	ID             ServiceID               `json:"id"`
	Name           string                  `json:"name"`
	Kind           ServiceKind             `json:"kind"`
	Enabled        bool                    `json:"enabled"`
	Models         []string                `json:"models"`
	Capabilities   []Capability            `json:"capabilities"`
	HTTP           *HTTPConnection         `json:"http,omitempty"`
	Subscription   *SubscriptionConnection `json:"subscription,omitempty"`
	// Plugin names the plugin that adapts a provider of kind plugin.
	Plugin    *ServicePlugin `json:"plugin,omitempty"`
	CreatedAt time.Time      `json:"created_at,omitempty"`
	UpdatedAt time.Time      `json:"updated_at,omitempty"`
}

// copilotClaudeRedirects maps the model ids Claude Code sends to the dotted
// ids GitHub Copilot lists, newest first. Ids without a dot (claude-opus-5)
// need no rule. Keep it in step with serviceBuiltinRedirects in
// apps/desktop/src/service-model.ts.
var copilotClaudeRedirects = []ModelRedirect{
	{From: "claude-fable-5-2", To: "claude-fable-5.2", Enabled: true},
	{From: "claude-fable-5-1", To: "claude-fable-5.1", Enabled: true},
	{From: "claude-opus-5-5", To: "claude-opus-5.5", Enabled: true},
	{From: "claude-sonnet-5-5", To: "claude-sonnet-5.5", Enabled: true},
	{From: "claude-haiku-5-5", To: "claude-haiku-5.5", Enabled: true},
	{From: "claude-opus-4-8", To: "claude-opus-4.8", Enabled: true},
	{From: "claude-opus-4-6", To: "claude-opus-4.6", Enabled: true},
	{From: "claude-sonnet-4-6", To: "claude-sonnet-4.6", Enabled: true},
	{From: "claude-opus-4-5", To: "claude-opus-4.5", Enabled: true},
	{From: "claude-sonnet-4-5", To: "claude-sonnet-4.5", Enabled: true},
	{From: "claude-haiku-4-5", To: "claude-haiku-4.5", Enabled: true},
	{From: "claude-opus-4-1", To: "claude-opus-4.1", Enabled: true},
}

// BuiltinModelRedirects are the rules a kind applies until a service stores
// its own rule for the same source model.
func (kind ServiceKind) BuiltinModelRedirects() []ModelRedirect {
	if kind == ServiceKindCopilotSubscription {
		return slices.Clone(copilotClaudeRedirects)
	}
	return nil
}

// EffectiveModelRedirects is the service's own rules followed by each
// built-in rule whose source model the service has no rule for. A stored
// rule, enabled or not, replaces the built-in rule with the same source.
func (service Service) EffectiveModelRedirects() []ModelRedirect {
	redirects := slices.Clone(service.ModelRedirects)
	for _, builtin := range service.Kind.BuiltinModelRedirects() {
		if !slices.ContainsFunc(service.ModelRedirects, func(redirect ModelRedirect) bool { return redirect.From == builtin.From }) {
			redirects = append(redirects, builtin)
		}
	}
	return redirects
}

// UpstreamModelFor returns the model this provider serves for a requested
// one, trying in order an enabled redirect rule whose target it lists, the
// model itself, and then the rule for the Claude id without its release
// date, so claude-haiku-4-5-20251001 follows a claude-haiku-4-5 rule. ok is
// false when the provider cannot serve the model.
func (service Service) UpstreamModelFor(model string) (string, bool) {
	redirects := service.EffectiveModelRedirects()
	listed := func(id string) bool { return slices.Contains(service.Models, id) }
	redirect := func(id string) string {
		rule, _ := ResolveModelRedirect(redirects, id)
		return rule.To
	}
	return upstreamModelFor(model, listed, redirect)
}

func upstreamModelFor(model string, listed func(string) bool, redirect func(string) string) (string, bool) {
	if target := redirect(model); target != "" && listed(target) {
		return target, true
	}
	if model != "" && listed(model) {
		return model, true
	}
	if undated := UndatedClaudeModel(model); undated != model {
		if target := redirect(undated); target != "" && listed(target) {
			return target, true
		}
	}
	return "", false
}

// IndexModels resolves names and upstream formats for a batch against one
// service snapshot, with the same precedence as UpstreamModelFor and ModelProtocol.
func (service Service) IndexModels() func(string) (string, ProtocolID, bool) {
	listed := make(map[string]bool, len(service.Models))
	for _, id := range service.Models {
		listed[id] = true
	}
	redirects := make(map[string]string)
	for _, rule := range service.EffectiveModelRedirects() {
		if rule.Enabled {
			redirects[rule.From] = rule.To
		}
	}
	formats := make(map[string]ProtocolID, len(service.ModelProtocols))
	for _, entry := range service.ModelProtocols {
		formats[entry.Model] = entry.Protocol
	}
	kind := service.Kind
	isListed := func(id string) bool { return listed[id] }
	redirect := func(id string) string { return redirects[id] }
	return func(model string) (string, ProtocolID, bool) {
		id, ok := upstreamModelFor(model, isListed, redirect)
		if !ok {
			return "", "", false
		}
		format := formats[id]
		if format == "" {
			format = kind.BuiltinModelProtocol(id)
		}
		return id, format, true
	}
}

// ModelProtocol returns the protocol this provider is called in for model,
// the model it serves after redirects: its own entry, else the kind's
// built-in choice. An empty result leaves each capability row to decide.
func (service Service) ModelProtocol(model string) ProtocolID {
	for _, entry := range service.ModelProtocols {
		if entry.Model == model {
			return entry.Protocol
		}
	}
	return service.Kind.BuiltinModelProtocol(model)
}

// ResponsesWebSocket reports the effective per-channel transport setting.
// Copilot, Droid and Vertex do not expose native Responses WebSockets, and
// a task plugin's provider answers Responses through its tasks over HTTP.
func (service Service) ResponsesWebSocket() bool {
	if service.Kind == ServiceKindCopilotSubscription || service.Kind == ServiceKindDroidSubscription || service.Kind == ServiceKindVertex {
		return false
	}
	if service.Plugin != nil && service.Plugin.Provider == PluginProviderTask {
		return false
	}
	if service.ResponsesWebSocketEnabled != nil {
		return *service.ResponsesWebSocketEnabled
	}
	return service.Kind == ServiceKindCodexSubscription
}

// SupportsMultiKey reports whether this service may configure a multi-key pool.
// Plugin providers manage their own plugin/task/login credentials and are excluded.
func (service Service) SupportsMultiKey() bool {
	return service.Kind.IsHTTP() && service.Kind != ServiceKindPlugin && service.HTTP != nil && service.HTTP.SupportsMultiKey()
}

// HasKeyPool reports whether this service has an active multi-key pool.
func (service Service) HasKeyPool() bool {
	return service.Kind.IsHTTP() && service.HTTP != nil && service.HTTP.HasKeyPool()
}

// EffectiveKeys returns the pool's keys when active, or nil for single-key and
// subscription services.
func (service Service) EffectiveKeys() []ServiceKey {
	if !service.Kind.IsHTTP() || service.HTTP == nil {
		return nil
	}
	return service.HTTP.EffectiveKeys()
}

func (service Service) Validate() error {
	if err := service.Proxy.Validate(service.ID); err != nil {
		return err
	}
	if service.FailurePolicy != nil {
		if err := service.FailurePolicy.Validate(); err != nil {
			return fmt.Errorf("failure_policy: %w", err)
		}
	}
	if err := service.ID.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(service.Name) == "" || utf8.RuneCountInString(service.Name) > 128 {
		return fmt.Errorf("service name must contain 1 to 128 characters")
	}
	if !service.Kind.Valid() {
		return fmt.Errorf("unknown service kind %q", service.Kind)
	}
	switch {
	case service.Kind.IsHTTP():
		if service.HTTP == nil || service.Subscription != nil {
			return fmt.Errorf("http service requires only the http connection")
		}
		if err := service.HTTP.Validate(service.ID); err != nil {
			return fmt.Errorf("http: %w", err)
		}
		if service.Kind == ServiceKindVertex {
			if service.HTTP.Auth.Scheme != AuthSchemeGoogleServiceAccount && service.HTTP.Auth.Scheme != AuthSchemeGoogleAPIKey {
				return fmt.Errorf("vertex requires a service account or Express API key")
			}
		} else if service.HTTP.Vertex != nil || service.HTTP.Auth.Scheme == AuthSchemeGoogleServiceAccount {
			return fmt.Errorf("vertex configuration and service accounts require a vertex service")
		}
		if service.HTTP.ModelListPath != "" && service.Kind != ServiceKindCustom {
			return fmt.Errorf("http: model_list_path is only supported for custom services")
		}
		if service.Kind == ServiceKindPlugin && (len(service.HTTP.Keys) > 0 || service.HTTP.KeyStrategy != "") {
			return fmt.Errorf("http: multi-key pool is not supported for plugin services")
		}
	case service.Kind.IsSubscription():
		if service.Subscription == nil || service.HTTP != nil {
			return fmt.Errorf("subscription service requires only the subscription connection")
		}
		if service.Subscription.Provider != service.Kind.SubscriptionProvider() {
			return fmt.Errorf("%s requires provider %q", service.Kind, service.Kind.SubscriptionProvider())
		}
		if err := service.Subscription.Validate(service.ID); err != nil {
			return fmt.Errorf("subscription: %w", err)
		}
	}
	if err := service.Plugin.validate(service.Kind); err != nil {
		return err
	}
	if service.Capabilities == nil {
		return fmt.Errorf("service capabilities must be a non-null array")
	}
	if err := validateServiceModels(service.Models); err != nil {
		return err
	}
	if err := ValidateModelRedirects(service.ModelRedirects); err != nil {
		return fmt.Errorf("model_redirects: %w", err)
	}
	if err := ValidateModelProtocols(service.Kind, service.ModelProtocols); err != nil {
		return err
	}
	if service.VertexExpress() {
		for _, model := range service.ModelProtocols {
			if model.Protocol != ProtocolGoogleGenerateContent {
				return fmt.Errorf("Vertex Express only supports Gemini upstream models")
			}
		}
	}
	if service.Kind.IsSubscription() {
		if err := service.Kind.SubscriptionProvider().ValidateCapabilities(service.Capabilities); err != nil {
			return err
		}
	}
	seen := make(map[string]struct{}, len(service.Capabilities))
	for index, capability := range service.Capabilities {
		if service.Kind == ServiceKindVertex {
			if service.VertexExpress() && capability.Protocol.IsModelFormat() {
				upstream := capability.Protocol
				if capability.ConvertTo != "" {
					upstream = capability.ConvertTo
				}
				if upstream != ProtocolGoogleGenerateContent {
					return fmt.Errorf("Vertex Express entries must use or convert to Gemini")
				}
			}
			if capability.Protocol == ProtocolOpenAIResponses && capability.ConvertTo == "" {
				return fmt.Errorf("Vertex Responses entry requires a conversion target")
			}
			if !capability.Protocol.IsModelFormat() && !capability.Protocol.IsModelDiscovery() {
				return fmt.Errorf("vertex only supports chat and model discovery protocols")
			}
			if capability.ConvertTo != "" && !slices.Contains(service.Kind.ModelFormats(), capability.ConvertTo) {
				return fmt.Errorf("unsupported Vertex upstream protocol")
			}
		}
		if err := capability.Validate(); err != nil {
			return fmt.Errorf("capabilities[%d]: %w", index, err)
		}
		key := string(capability.Protocol) + "\x00" + string(capability.Mode)
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("capabilities[%d]: duplicate protocol %q and mode %q", index, capability.Protocol, capability.Mode)
		}
		seen[key] = struct{}{}
	}
	if !service.CreatedAt.IsZero() && !service.UpdatedAt.IsZero() && service.UpdatedAt.Before(service.CreatedAt) {
		return fmt.Errorf("updated_at must not precede created_at")
	}
	return nil
}

// ServiceFromEndpoint converts the legacy HTTP-only view into the canonical
// Service aggregate.
func ServiceFromEndpoint(endpoint Endpoint) Service {
	credentialRef := strings.Replace(endpoint.CredentialRef, "local://endpoint/", "local://service/", 1)
	return Service{
		ID: endpoint.ID, Name: endpoint.Name, Kind: endpoint.Kind,
		Enabled: endpoint.Enabled, Models: cloneServiceModels(endpoint.Models),
		Capabilities: append([]Capability(nil), endpoint.Capabilities...),
		HTTP: &HTTPConnection{
			BaseURL: endpoint.BaseURL, Auth: endpoint.Auth,
			CredentialRef: credentialRef,
		},
	}
}

func (service Service) EndpointView() (Endpoint, error) {
	if !service.Kind.IsHTTP() || service.HTTP == nil {
		return Endpoint{}, fmt.Errorf("service %q is not an HTTP service", service.ID)
	}
	endpoint := Endpoint{
		ID: service.ID, Name: service.Name, Kind: service.Kind,
		BaseURL: service.HTTP.BaseURL, Auth: service.HTTP.Auth,
		CredentialRef: service.HTTP.CredentialRef, Enabled: service.Enabled,
		Models:       cloneServiceModels(service.Models),
		Capabilities: append([]Capability(nil), service.Capabilities...),
	}
	return endpoint, endpoint.Validate()
}

func validateServiceModels(models []string) error {
	return validateModelList("models", models)
}

func validateModelList(field string, models []string) error {
	if len(models) > MaxServiceModels {
		return fmt.Errorf("service %s must contain at most %d items", field, MaxServiceModels)
	}
	seen := make(map[string]struct{}, len(models))
	for index, model := range models {
		if model == "" || utf8.RuneCountInString(model) > 256 {
			return fmt.Errorf("%s[%d] must contain 1 to 256 characters", field, index)
		}
		if _, duplicate := seen[model]; duplicate {
			return fmt.Errorf("%s[%d] duplicates model %q", field, index, model)
		}
		seen[model] = struct{}{}
	}
	return nil
}

func cloneServiceModels(models []string) []string {
	if models == nil {
		return nil
	}
	return append([]string{}, models...)
}

// NormalizeServiceModels returns the canonical service-level model allow-list.
func NormalizeServiceModels(models []string) ([]string, error) {
	if models == nil {
		models = []string{}
	}
	seen := make(map[string]struct{}, len(models))
	result := make([]string, 0, len(models))
	for _, model := range models {
		if _, duplicate := seen[model]; duplicate {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	if result == nil {
		result = []string{}
	}
	sort.Strings(result)
	if err := validateServiceModels(result); err != nil {
		return nil, err
	}
	return result, nil
}

func ServiceFromSubscriptionAccount(account SubscriptionAccount) Service {
	return Service{
		ID: account.ID, Name: account.DisplayName, Kind: account.Provider.ServiceKind(),
		Enabled:      account.Status != SubscriptionStatusDisconnected,
		Models:       []string{},
		Capabilities: append([]Capability(nil), account.Capabilities...),
		Subscription: &SubscriptionConnection{
			Provider: account.Provider, Status: account.Status, AccountHint: account.AccountHint,
			ProviderAccountID: account.ProviderAccountID, PlanType: account.PlanType, Mode: account.Mode,
			CredentialRef:         account.CredentialRef,
			AuthorizationBoundary: account.AuthorizationBoundary, TokenExpiresAt: account.TokenExpiresAt,
			LastRefreshAt: account.LastRefreshAt, LastError: account.LastError, Risk: account.Risk,
		},
		CreatedAt: account.CreatedAt, UpdatedAt: account.UpdatedAt,
	}
}

func (service Service) SubscriptionAccountView() (SubscriptionAccount, error) {
	if !service.Kind.IsSubscription() || service.Subscription == nil {
		return SubscriptionAccount{}, fmt.Errorf("service %q is not a subscription service", service.ID)
	}
	account := SubscriptionAccount{
		ID: service.ID, Provider: service.Subscription.Provider, Status: service.Subscription.Status,
		DisplayName: service.Name, AccountHint: service.Subscription.AccountHint,
		ProviderAccountID:     service.Subscription.ProviderAccountID,
		PlanType:              service.Subscription.PlanType,
		Mode:                  service.Subscription.Mode,
		CredentialRef:         service.Subscription.CredentialRef,
		Capabilities:          append([]Capability(nil), service.Capabilities...),
		AuthorizationBoundary: service.Subscription.AuthorizationBoundary,
		TokenExpiresAt:        service.Subscription.TokenExpiresAt, LastRefreshAt: service.Subscription.LastRefreshAt,
		LastError: service.Subscription.LastError, Risk: service.Subscription.Risk,
		CreatedAt: service.CreatedAt, UpdatedAt: service.UpdatedAt,
	}
	return account, account.Validate()
}
