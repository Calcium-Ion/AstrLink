package contract

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxServiceKeys bounds how many API keys one HTTP service pool may hold.
const MaxServiceKeys = 64

// KeyRotationStrategy controls how a multi-key HTTP service chooses among its
// eligible keys. An empty strategy defaults to priority.
type KeyRotationStrategy string

const (
	KeyStrategyPriority   KeyRotationStrategy = "priority"
	KeyStrategyRoundRobin KeyRotationStrategy = "round_robin"
	KeyStrategySticky     KeyRotationStrategy = "sticky"
)

func (strategy KeyRotationStrategy) Valid() bool {
	switch strategy {
	case KeyStrategyPriority, KeyStrategyRoundRobin, KeyStrategySticky:
		return true
	default:
		return false
	}
}

func (strategy KeyRotationStrategy) Effective() KeyRotationStrategy {
	if strategy == "" {
		return KeyStrategyPriority
	}
	return strategy
}

// ServiceKeyRiskState describes persistent scheduling suspension on one key of
// a multi-key HTTP provider.
type ServiceKeyRiskState string

const (
	ServiceKeyRiskSuspended ServiceKeyRiskState = "suspended"
)

func (state ServiceKeyRiskState) Valid() bool {
	return state == ServiceKeyRiskSuspended
}

// Risk codes recorded for suspended API keys in a multi-key pool.
const (
	ServiceKeyRiskCodeInvalidAPIKey     = "invalid_api_key"
	ServiceKeyRiskCodeInsufficientQuota = "insufficient_quota"
	ServiceKeyRiskCodeAuthForbidden     = "auth_forbidden"
	ServiceKeyRiskCodePaymentRequired   = "payment_required"
)

// ServiceKeyRisk is the current non-secret upstream suspension state for one
// key in a multi-key HTTP service pool. It never holds credential material.
type ServiceKeyRisk struct {
	State      ServiceKeyRiskState `json:"state"`
	Code       string              `json:"code"`
	Message    string              `json:"message,omitempty"`
	HTTPStatus int                 `json:"http_status,omitempty"`
	ObservedAt time.Time           `json:"observed_at"`
}

var (
	serviceKeyIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)
	apiKeyLeakPattern   = regexp.MustCompile(
		`(?i)(?:sk-[A-Za-z0-9_-]{12,}|AIza[A-Za-z0-9_-]{16,}|(?:x-api-key|x-goog-api-key|api[_-]?key)["']?\s*[:=]\s*["']?[A-Za-z0-9._~+/=-]{8,})`,
	)
)

func ValidServiceKeyRiskCode(code string) bool {
	switch code {
	case ServiceKeyRiskCodeInvalidAPIKey,
		ServiceKeyRiskCodeInsufficientQuota,
		ServiceKeyRiskCodeAuthForbidden,
		ServiceKeyRiskCodePaymentRequired:
		return true
	default:
		return false
	}
}

func containsServiceKeyCredentialLeak(value string) bool {
	return containsCredentialLeak(value) || apiKeyLeakPattern.MatchString(value)
}

func (risk ServiceKeyRisk) Validate() error {
	if !risk.State.Valid() {
		return fmt.Errorf("unknown service key risk state %q", risk.State)
	}
	if !ValidServiceKeyRiskCode(risk.Code) {
		return fmt.Errorf("unknown service key risk code %q", risk.Code)
	}
	if utf8.RuneCountInString(risk.Message) > 240 {
		return fmt.Errorf("service key risk message must be at most 240 characters")
	}
	if strings.ContainsFunc(risk.Message, unicode.IsControl) {
		return fmt.Errorf("service key risk message must not contain control characters")
	}
	if containsServiceKeyCredentialLeak(risk.Message) {
		return fmt.Errorf("service key risk message must not contain credential material")
	}
	if risk.HTTPStatus != 0 && (risk.HTTPStatus < 100 || risk.HTTPStatus > 599) {
		return fmt.Errorf("service key risk http_status must be an HTTP status")
	}
	if risk.ObservedAt.IsZero() {
		return fmt.Errorf("service key risk observed_at is required")
	}
	return nil
}

// Blocks reports whether the key must stay out of scheduling until cleared.
func (risk *ServiceKeyRisk) Blocks() bool {
	return risk != nil && risk.State == ServiceKeyRiskSuspended
}

// SanitizeServiceKeyRiskMessage converts an upstream error excerpt into a
// single-line non-secret message fitting ServiceKeyRisk (<= 240 runes).
// Supplied secrets and recognizable API-key patterns are scrubbed; if
// credential material still appears afterward, the message is dropped.
func SanitizeServiceKeyRiskMessage(value string, secrets ...[]byte) string {
	value = strings.Join(strings.Fields(strings.ToValidUTF8(value, "")), " ")
	for _, secret := range secrets {
		if text := strings.TrimSpace(string(secret)); len(text) >= 6 {
			value = strings.ReplaceAll(value, text, "[redacted]")
		}
	}
	value = apiKeyLeakPattern.ReplaceAllString(value, "[redacted]")
	if containsServiceKeyCredentialLeak(value) {
		return ""
	}
	if utf8.RuneCountInString(value) > 240 {
		runes := []rune(value)
		value = strings.TrimSpace(string(runes[:239])) + "…"
	}
	return value
}

// ValidateServiceKeyID checks one key's identifier inside a service key pool.
func ValidateServiceKeyID(id string) error {
	if !serviceKeyIDPattern.MatchString(id) {
		return fmt.Errorf("invalid service key id %q", id)
	}
	return nil
}

// ServiceKeyCredentialRef returns the canonical local credential reference for
// one key inside an HTTP service's key pool.
func ServiceKeyCredentialRef(serviceID ServiceID, keyID string) string {
	return "local://service/" + string(serviceID) + "/key/" + keyID
}

// ParseServiceKeyCredentialRef parses local://service/<serviceID>/key/<keyID>.
func ParseServiceKeyCredentialRef(ref string) (ServiceID, string, bool) {
	const prefix = "local://service/"
	if !strings.HasPrefix(ref, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(ref, prefix)
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[1] != "key" {
		return "", "", false
	}
	serviceID := ServiceID(parts[0])
	keyID := parts[2]
	if serviceID.Validate() != nil || ValidateServiceKeyID(keyID) != nil {
		return "", "", false
	}
	return serviceID, keyID, true
}

// CredentialHint shows the last four runes of an API key prefixed with an
// ellipsis, like "…a1b2". Short keys (< 12 runes) get no hint so the suffix
// never reveals most of the key.
func CredentialHint(secret []byte) string {
	const visibleSuffix = 4
	if utf8.RuneCount(secret) < 3*visibleSuffix {
		return ""
	}
	start := len(secret)
	for range visibleSuffix {
		_, size := utf8.DecodeLastRune(secret[:start])
		start -= size
	}
	return "…" + string(secret[start:])
}

// ServiceKey describes one non-secret API key slot inside an HTTP service's
// multi-key pool. Secret bytes live in service_key_credentials behind
// CredentialRef.
type ServiceKey struct {
	ID            string          `json:"id"`
	Label         string          `json:"label,omitempty"`
	Enabled       bool            `json:"enabled"`
	CredentialRef string          `json:"credential_ref,omitempty"`
	Risk          *ServiceKeyRisk `json:"risk,omitempty"`
}

func (key ServiceKey) Validate(serviceID ServiceID) error {
	if err := ValidateServiceKeyID(key.ID); err != nil {
		return err
	}
	if key.Label != "" {
		if !utf8.ValidString(key.Label) || strings.TrimSpace(key.Label) != key.Label ||
			utf8.RuneCountInString(key.Label) > 64 || strings.ContainsFunc(key.Label, unicode.IsControl) {
			return fmt.Errorf("key %q label must be trimmed UTF-8 with at most 64 characters and no control characters", key.ID)
		}
	}
	if key.CredentialRef != "" {
		if err := ValidateCredentialRef(key.CredentialRef); err != nil {
			return err
		}
		want := ServiceKeyCredentialRef(serviceID, key.ID)
		if key.CredentialRef != want {
			return fmt.Errorf("key %q credential_ref must equal %q", key.ID, want)
		}
	}
	if key.Risk != nil {
		if err := key.Risk.Validate(); err != nil {
			return fmt.Errorf("key %q risk: %w", key.ID, err)
		}
	}
	return nil
}
