package contract

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ServiceID and EndpointKind remain source-compatible views while callers
// migrate to the product-level Service model.
type EndpointID = ServiceID
type EndpointKind = ServiceKind

const (
	EndpointKindNewAPI           = ServiceKindNewAPI
	EndpointKindOpenAI           = ServiceKindOpenAI
	EndpointKindAnthropic        = ServiceKindAnthropic
	EndpointKindGemini           = ServiceKindGemini
	EndpointKindOpenAICompatible = ServiceKindOpenAICompatible
	EndpointKindCustom           = ServiceKindCustom
)

// CapabilityMode is a legacy passthrough label. Native and delegated both
// forward the ingress protocol unchanged; new writes use native. Local
// conversion is declared on Capability.ConvertTo, not as a mode.
type CapabilityMode string

const (
	CapabilityModeNative    CapabilityMode = "native"
	CapabilityModeDelegated CapabilityMode = "delegated"
)

func (mode CapabilityMode) Valid() bool {
	return mode == CapabilityModeNative || mode == CapabilityModeDelegated
}

type AuthScheme string

const (
	AuthSchemeNone                 AuthScheme = "none"
	AuthSchemeBearer               AuthScheme = "bearer"
	AuthSchemeAnthropicAPIKey      AuthScheme = "anthropic_api_key"
	AuthSchemeGoogleAPIKey         AuthScheme = "google_api_key"
	AuthSchemeGoogleServiceAccount AuthScheme = "google_service_account"
	AuthSchemeCustomHeader         AuthScheme = "custom_header"
)

func (scheme AuthScheme) Valid() bool {
	switch scheme {
	case AuthSchemeNone, AuthSchemeBearer, AuthSchemeAnthropicAPIKey,
		AuthSchemeGoogleAPIKey, AuthSchemeGoogleServiceAccount, AuthSchemeCustomHeader:
		return true
	default:
		return false
	}
}

// SupportsMultiKey reports whether this authentication scheme accepts a
// multi-key API pool. Subscriptions, auth-none, and Google service accounts
// are explicitly excluded.
func (scheme AuthScheme) SupportsMultiKey() bool {
	switch scheme {
	case AuthSchemeBearer, AuthSchemeAnthropicAPIKey, AuthSchemeGoogleAPIKey, AuthSchemeCustomHeader:
		return true
	default:
		return false
	}
}

var headerNamePattern = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
var forbiddenCustomAuthHeaders = map[string]struct{}{
	"Connection":          {},
	"Content-Length":      {},
	"Host":                {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Proxy-Connection":    {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}
var credentialNamespacePattern = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
var credentialPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/-]*[A-Za-z0-9._~!$&'()*+,;=:@-]$`)

// ServiceAuth is non-secret authentication configuration. Credential bytes
// remain in SecretStore and are referenced separately by CredentialRef.
type ServiceAuth struct {
	Scheme     AuthScheme `json:"scheme"`
	HeaderName string     `json:"header_name,omitempty"`
}

func (auth ServiceAuth) Validate() error {
	if !auth.Scheme.Valid() {
		return fmt.Errorf("unknown auth scheme %q", auth.Scheme)
	}
	if auth.Scheme == AuthSchemeCustomHeader {
		if auth.HeaderName == "" || len(auth.HeaderName) > 128 || !headerNamePattern.MatchString(auth.HeaderName) {
			return fmt.Errorf("custom_header auth requires a valid header_name")
		}
		name := http.CanonicalHeaderKey(auth.HeaderName)
		if _, forbidden := forbiddenCustomAuthHeaders[name]; forbidden || strings.HasPrefix(name, "X-Astrlink-") {
			return fmt.Errorf("custom_header auth cannot use reserved header %q", auth.HeaderName)
		}
		return nil
	}
	if auth.HeaderName != "" {
		return fmt.Errorf("header_name is only valid for custom_header auth")
	}
	return nil
}

// EndpointAuth remains a source-compatible alias for legacy HTTP-only
// adapters. New Service code uses ServiceAuth.
type EndpointAuth = ServiceAuth

type Capability struct {
	Protocol  ProtocolID     `json:"protocol"`
	Mode      CapabilityMode `json:"mode"`
	Streaming bool           `json:"streaming"`
	ConvertTo ProtocolID     `json:"convert_to,omitempty"`
}

func (capability Capability) Validate() error {
	if err := capability.Protocol.Validate(); err != nil {
		return err
	}
	if !capability.Mode.Valid() {
		return fmt.Errorf("unknown capability mode %q", capability.Mode)
	}
	if descriptor, known := LookupProtocolDescriptor(capability.Protocol); known && capability.Streaming && !descriptor.Streaming {
		return fmt.Errorf("protocol %q does not support streaming", capability.Protocol)
	}
	if capability.ConvertTo != "" {
		if err := capability.ConvertTo.Validate(); err != nil {
			return fmt.Errorf("convert_to: %w", err)
		}
		if capability.ConvertTo == capability.Protocol {
			return fmt.Errorf("convert_to must change protocol")
		}
	}
	return nil
}

// ValidateCredentialRef applies the same storage-neutral contract used by
// SecretStore. Local references identify the Service row whose credential is
// stored in a dedicated local table: local://service/<id> for an API key and
// local://subscription/<id> for an account's OAuth tokens. Keyring references
// remain readable for subscription accounts not yet moved into the database.
func ValidateCredentialRef(value string) error {
	if len(value) > 512 {
		return fmt.Errorf("credential_ref exceeds 512 characters")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("parse credential_ref: %w", err)
	}
	if parsed.User != nil || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("credential_ref must not contain credentials, query, or fragment")
	}
	if !credentialNamespacePattern.MatchString(parsed.Host) || !credentialPathPattern.MatchString(parsed.Path) || strings.HasSuffix(parsed.Path, "/") {
		return fmt.Errorf("credential_ref must use local://service/<id> or keyring://<namespace>/<id>")
	}
	switch parsed.Scheme {
	case "local":
		if parsed.Host == "builtin-tool" && ValidBuiltinToolCredentialID(strings.TrimPrefix(parsed.Path, "/")) {
			return nil
		}
		if parsed.Host == "plugin" && validPluginCredentialRef(value) {
			return nil
		}
		if parsed.Host == "service" {
			if _, _, ok := ParseServiceKeyCredentialRef(value); ok {
				return nil
			}
		}
		identifier := strings.TrimPrefix(parsed.Path, "/")
		if (parsed.Host != "service" && parsed.Host != "endpoint" && parsed.Host != "subscription") ||
			strings.Contains(identifier, "/") || ServiceID(identifier).Validate() != nil {
			return fmt.Errorf("credential_ref must use local://service/<id> or keyring://<namespace>/<id>")
		}
	case "keyring":
		// Keyring namespaces and nested adapter-specific paths remain opaque.
	default:
		return fmt.Errorf("credential_ref must use local://service/<id> or keyring://<namespace>/<id>")
	}
	return nil
}

// Endpoint contains only a credential reference. Secret material must be read
// through secretstore.SecretStore and must never be embedded in this contract.
type Endpoint struct {
	ID            ServiceID    `json:"id"`
	Name          string       `json:"name"`
	Kind          EndpointKind `json:"kind"`
	BaseURL       string       `json:"base_url"`
	Auth          EndpointAuth `json:"auth"`
	CredentialRef string       `json:"credential_ref,omitempty"`
	Enabled       bool         `json:"enabled"`
	Models        []string     `json:"models"`
	Capabilities  []Capability `json:"capabilities"`
}

func (endpoint Endpoint) Validate() error {
	if err := endpoint.ID.Validate(); err != nil {
		return err
	}
	if endpoint.Name == "" || utf8.RuneCountInString(endpoint.Name) > 128 {
		return fmt.Errorf("endpoint name must contain 1 to 128 characters")
	}
	if !endpoint.Kind.Valid() {
		return fmt.Errorf("unknown endpoint kind %q", endpoint.Kind)
	}
	if err := endpoint.Auth.Validate(); err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	if len(endpoint.BaseURL) > 2048 {
		return fmt.Errorf("endpoint base_url exceeds 2048 characters")
	}
	parsed, err := url.Parse(endpoint.BaseURL)
	if err != nil {
		return fmt.Errorf("parse endpoint base_url: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("endpoint base_url must be an absolute http(s) URL")
	}
	if parsed.User != nil {
		return fmt.Errorf("endpoint base_url must not contain credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("endpoint base_url must not contain a query or fragment")
	}
	if endpoint.CredentialRef != "" {
		if err := ValidateCredentialRef(endpoint.CredentialRef); err != nil {
			return fmt.Errorf("endpoint %w", err)
		}
	}
	if endpoint.Capabilities == nil {
		return fmt.Errorf("endpoint capabilities must be a non-null array")
	}
	if endpoint.Models != nil {
		if err := validateServiceModels(endpoint.Models); err != nil {
			return err
		}
	}

	seenCapabilities := make(map[string]struct{}, len(endpoint.Capabilities))
	for index, capability := range endpoint.Capabilities {
		if err := capability.Validate(); err != nil {
			return fmt.Errorf("capabilities[%d]: %w", index, err)
		}
		key := string(capability.Protocol) + "\x00" + string(capability.Mode)
		if _, exists := seenCapabilities[key]; exists {
			return fmt.Errorf("capabilities[%d]: duplicate protocol %q and mode %q", index, capability.Protocol, capability.Mode)
		}
		seenCapabilities[key] = struct{}{}
	}
	return nil
}
