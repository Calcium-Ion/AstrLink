package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

var transientRateLimitUnitPattern = regexp.MustCompile(`\b(?:rpm|tpm)\b`)

const (
	serviceKeyRiskReportTimeout = 5 * time.Second
	serviceKeyRiskInspectBytes  = 64 * 1024
)

func serviceKeyRiskStatus(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

// isKeyScopedHTTPStatus reports whether an upstream HTTP error status is
// attributable to a specific API key rather than a service/host-level outage.
func isKeyScopedHTTPStatus(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden,
		http.StatusTooManyRequests, 529:
		return true
	default:
		return false
	}
}

type serviceKeyErrorDetails struct {
	message      string
	codes        []string
	hasRetryInfo bool
	retryDelay   time.Duration
}

const maxParsedKeyRetryDelay = 10 * time.Minute

func parseKeyRetryDelay(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return 0
	}
	return min(parsed, maxParsedKeyRetryDelay)
}

func parseServiceKeyError(body []byte) (serviceKeyErrorDetails, bool) {
	if len(body) == 0 {
		return serviceKeyErrorDetails{}, false
	}
	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil || document == nil {
		return serviceKeyErrorDetails{}, false
	}
	details := serviceKeyErrorDetails{}
	objects := []map[string]any{document}
	for _, path := range [][]string{{"error"}, {"detail"}, {"response", "error"}} {
		if object, ok := jsonObjectAt(document, path...); ok {
			objects = append(objects, object)
		}
	}
	for _, object := range objects {
		if details.message == "" {
			if message, ok := object["message"].(string); ok {
				details.message = message
			}
		}
		for _, field := range []string{"code", "type", "status", "reason"} {
			if value, ok := object[field].(string); ok && value != "" {
				details.codes = append(details.codes, value)
			}
		}
		if retryDelay, ok := object["retryDelay"].(string); ok && strings.TrimSpace(retryDelay) != "" {
			details.hasRetryInfo = true
			if parsed := parseKeyRetryDelay(retryDelay); parsed > details.retryDelay {
				details.retryDelay = parsed
			}
		}
		// Google Gemini error envelopes place API_KEY_INVALID inside error.details[].reason
		// and transient rate-limit hints inside google.rpc.RetryInfo / retryDelay.
		if rawDetails, ok := object["details"].([]any); ok {
			for _, item := range rawDetails {
				if detailObj, ok := item.(map[string]any); ok {
					if reason, ok := detailObj["reason"].(string); ok && reason != "" {
						details.codes = append(details.codes, reason)
					}
					if typeURL, ok := detailObj["@type"].(string); ok && strings.Contains(typeURL, "RetryInfo") {
						details.hasRetryInfo = true
					}
					if retryDelay, ok := detailObj["retryDelay"].(string); ok && strings.TrimSpace(retryDelay) != "" {
						details.hasRetryInfo = true
						if parsed := parseKeyRetryDelay(retryDelay); parsed > details.retryDelay {
							details.retryDelay = parsed
						}
					}
				}
			}
		}
	}
	if details.message == "" {
		for _, field := range []string{"error", "detail"} {
			if message, ok := document[field].(string); ok {
				details.message = message
				break
			}
		}
	}
	return details, true
}

func isTransient429Signal(header http.Header, retryAfter time.Duration, details serviceKeyErrorDetails, messageLower string) bool {
	if retryAfter > 0 {
		return true
	}
	if header != nil && strings.TrimSpace(header.Get("Retry-After")) != "" {
		return true
	}
	if details.hasRetryInfo {
		return true
	}
	for _, phrase := range []string{
		"rate-limit",
		"rate limit",
		"please retry in",
		"try again in",
		"per minute",
		"per second",
		"requests per",
		"tokens per",
	} {
		if strings.Contains(messageLower, phrase) {
			return true
		}
	}
	return transientRateLimitUnitPattern.MatchString(messageLower)
}

// classifyServiceKeyRisk maps an upstream HTTP error on a pooled API key to a
// persistent ServiceKeyRisk suspension, or nil if the key should NOT be
// suspended. Ordinary rate-limit 429s (including Gemini RPM/TPM RESOURCE_EXHAUSTED
// with RetryInfo or Retry-After), model-permission 403s, and 400s never suspend
// a key.
func classifyServiceKeyRisk(
	status int,
	header http.Header,
	body []byte,
	now time.Time,
	secret []byte,
	retryAfter time.Duration,
) *contract.ServiceKeyRisk {
	if !serviceKeyRiskStatus(status) {
		return nil
	}
	details, structured := parseServiceKeyError(body)
	messageLower := strings.ToLower(details.message)
	hasCode := func(targets ...string) bool {
		for _, code := range details.codes {
			lower := strings.ToLower(strings.TrimSpace(code))
			for _, target := range targets {
				if lower == target {
					return true
				}
			}
		}
		return false
	}
	makeRisk := func(code string) *contract.ServiceKeyRisk {
		return &contract.ServiceKeyRisk{
			State:      contract.ServiceKeyRiskSuspended,
			Code:       code,
			Message:    contract.SanitizeServiceKeyRiskMessage(details.message, secret),
			HTTPStatus: status,
			ObservedAt: now.UTC(),
		}
	}

	switch status {
	case http.StatusUnauthorized:
		if hasCode("account_deactivated", "account_suspended", "organization_disabled") {
			return makeRisk(contract.ServiceKeyRiskCodeAuthForbidden)
		}
		return makeRisk(contract.ServiceKeyRiskCodeInvalidAPIKey)
	case http.StatusPaymentRequired:
		return makeRisk(contract.ServiceKeyRiskCodePaymentRequired)
	case http.StatusForbidden:
		if !structured {
			return nil
		}
		if hasCode("invalid_api_key", "api_key_invalid", "authentication_error", "expired_api_key") {
			return makeRisk(contract.ServiceKeyRiskCodeInvalidAPIKey)
		}
		if hasCode("account_deactivated", "account_suspended", "organization_disabled", "org_disabled", "deactivated_workspace") {
			return makeRisk(contract.ServiceKeyRiskCodeAuthForbidden)
		}
		if hasCode("insufficient_quota", "billing_hard_limit_reached") {
			return makeRisk(contract.ServiceKeyRiskCodeInsufficientQuota)
		}
		// Never suspend on model entitlement / request-scoped 403 errors.
		if strings.Contains(messageLower, "model") {
			return nil
		}
		for _, phrase := range []string{
			"invalid api key",
			"incorrect api key",
			"api key not valid",
			"api key expired",
			"api key has been revoked",
			"api key is disabled",
			"invalid x-api-key",
		} {
			if strings.Contains(messageLower, phrase) {
				return makeRisk(contract.ServiceKeyRiskCodeInvalidAPIKey)
			}
		}
		for _, phrase := range []string{
			"account deactivated",
			"account has been deactivated",
			"organization has been disabled",
			"account is suspended",
		} {
			if strings.Contains(messageLower, phrase) {
				return makeRisk(contract.ServiceKeyRiskCodeAuthForbidden)
			}
		}
		return nil
	case http.StatusTooManyRequests:
		if !structured {
			return nil
		}
		if hasCode("rate_limit_exceeded", "requests_limit_exceeded", "tokens_limit_exceeded") {
			return nil
		}
		// Transient rate limits (including Gemini RPM/TPM RESOURCE_EXHAUSTED
		// with RetryInfo or Retry-After) cool the key only and never suspend it.
		if isTransient429Signal(header, retryAfter, details, messageLower) {
			return nil
		}
		if hasCode("account_deactivated", "account_suspended") {
			return makeRisk(contract.ServiceKeyRiskCodeAuthForbidden)
		}
		if hasCode("insufficient_quota", "billing_hard_limit_reached", "credit_balance_too_low") {
			return makeRisk(contract.ServiceKeyRiskCodeInsufficientQuota)
		}
		for _, phrase := range []string{
			"exceeded your current quota",
			"insufficient quota",
			"insufficient_quota",
			"billing hard limit",
			"credit balance is too low",
		} {
			if strings.Contains(messageLower, phrase) {
				return makeRisk(contract.ServiceKeyRiskCodeInsufficientQuota)
			}
		}
		if strings.Contains(messageLower, "account deactivated") || strings.Contains(messageLower, "account has been deactivated") {
			return makeRisk(contract.ServiceKeyRiskCodeAuthForbidden)
		}
		return nil
	default:
		return nil
	}
}

func inspectServiceKeyRisk(
	status int,
	response *http.Response,
	inspect func() ([]byte, bool),
	now time.Time,
	secret []byte,
	retryAfter time.Duration,
) (*contract.ServiceKeyRisk, time.Duration) {
	if !serviceKeyRiskStatus(status) {
		return nil, 0
	}
	var body []byte
	var header http.Header
	if response != nil {
		header = response.Header
		if inspect != nil {
			if data, complete := inspect(); complete {
				encoding := strings.Join(response.Header.Values("Content-Encoding"), ",")
				if decoded, err := transport.DecodeBody(data, encoding, serviceKeyRiskInspectBytes); err == nil {
					body = decoded
				}
			}
		}
	}
	details, _ := parseServiceKeyError(body)
	return classifyServiceKeyRisk(status, header, body, now, secret, retryAfter), details.retryDelay
}

func extractAuthHeaderSecret(auth contract.ServiceAuth, headers http.Header) []byte {
	if headers == nil {
		return nil
	}
	switch auth.Scheme {
	case contract.AuthSchemeBearer:
		if value, ok := strings.CutPrefix(headers.Get("Authorization"), "Bearer "); ok && value != "" {
			return []byte(value)
		}
	case contract.AuthSchemeAnthropicAPIKey:
		if value := headers.Get("X-Api-Key"); value != "" {
			return []byte(value)
		}
	case contract.AuthSchemeGoogleAPIKey:
		if value := headers.Get("X-Goog-Api-Key"); value != "" {
			return []byte(value)
		}
	case contract.AuthSchemeCustomHeader:
		if auth.HeaderName != "" {
			if value := headers.Get(auth.HeaderName); value != "" {
				return []byte(value)
			}
		}
	}
	return nil
}

func (handler *Handler) serviceKeyRiskStore() storage.ServiceKeyRiskStore {
	if handler.serviceKeyRisk != nil {
		return handler.serviceKeyRisk
	}
	if store, ok := handler.requestRecords.(storage.ServiceKeyRiskStore); ok {
		return store
	}
	return nil
}

// reportServiceKeyRisk marks the failing key immediately unavailable in memory
// so concurrent requests skip it right away, and persists ServiceKeyRisk on a
// bounded non-blocking timeout so in-pool failover proceeds without delay.
// Stale observations from attempts that began before a key rotation or manual
// risk clear are rejected and their optimistic in-memory mark is undone.
func (handler *Handler) reportServiceKeyRisk(
	ctx context.Context,
	candidate endpoint.Resolved,
	risk contract.ServiceKeyRisk,
	attemptStartedAt time.Time,
) {
	serviceID := candidate.CanonicalService().ID
	keyID := candidate.KeyID
	if serviceID == "" || keyID == "" {
		return
	}
	controller, hasController := handler.resolver.(endpoint.KeyPoolController)
	if hasController {
		controller.MarkKeySuspended(serviceID, keyID, attemptStartedAt)
	}
	store := handler.serviceKeyRiskStore()
	if store == nil {
		return
	}
	condition := storage.ServiceKeyRiskCondition{
		UpstreamRevision: candidate.Service.UpstreamRevision,
		AttemptStartedAt: attemptStartedAt,
	}
	detached := context.WithoutCancel(ctx)
	go func() {
		persistCtx, cancel := context.WithTimeout(detached, serviceKeyRiskReportTimeout)
		defer cancel()
		if _, err := store.ReportServiceKeyRisk(persistCtx, serviceID, keyID, risk, condition); err != nil {
			if errors.Is(err, storage.ErrPrecondition) || errors.Is(err, storage.ErrNotFound) {
				if hasController {
					controller.ClearStaleKeySuspension(serviceID, keyID, attemptStartedAt)
				}
				return
			}
			if handler.recordLogger != nil {
				handler.recordLogger("record service key risk: service_id=%s key_id=%s code=%s: %v", serviceID, keyID, risk.Code, err)
			}
		}
	}()
}
