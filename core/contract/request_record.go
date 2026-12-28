package contract

import (
	"fmt"
	"math"
	"regexp"
	"time"
	"unicode/utf8"
)

// These two hop-local headers link one agent's inference requests to its
// ACP activity. They never grant access to inference or to the transcript.
const (
	ACPCallIDHeader    = "X-AstrLink-ACP-Call-ID"
	ACPCallProofHeader = "X-AstrLink-ACP-Call-Proof"
)

type RequestID string

func (id RequestID) Validate() error {
	return validateResourceID("request", string(id))
}

type SessionID string

func (id SessionID) Validate() error {
	return validateResourceID("session", string(id))
}

type RequestEventKind string

const (
	RequestEventAccepted         RequestEventKind = "accepted"
	RequestEventModelRedirect    RequestEventKind = "model_redirect"
	RequestEventPrivacy          RequestEventKind = "privacy"
	RequestEventImageCompression RequestEventKind = "image_compression"
	RequestEventRouted           RequestEventKind = "routed"
	RequestEventUpstream         RequestEventKind = "upstream"
	RequestEventRestore          RequestEventKind = "restore"
	RequestEventCompleted        RequestEventKind = "completed"
	// RequestEventPlugin is a plugin's part in the request, in the gateway
	// lane. Its title and summary come from the plugin; the details are the
	// record's plugin_records entries of the same plugin.
	RequestEventPlugin RequestEventKind = "plugin"
)

func (kind RequestEventKind) Valid() bool {
	switch kind {
	case RequestEventAccepted, RequestEventModelRedirect, RequestEventPrivacy, RequestEventImageCompression,
		RequestEventRouted, RequestEventUpstream, RequestEventRestore, RequestEventCompleted, RequestEventPlugin:
		return true
	default:
		return false
	}
}

const (
	MaxInputPreviewRunes = 80
	// MaxInputTextRunes bounds a record's whole user message and each
	// message sent while the turn ran.
	MaxInputTextRunes = 4096
	// MaxMidTurnMessages bounds the messages one call carries.
	MaxMidTurnMessages     = 8
	MaxEventSummaryRunes   = 256
	MaxProtocolCursorRunes = 256
	MaxSessionTitleRunes   = 80
)

type RequestEvent struct {
	Kind         RequestEventKind `json:"kind"`
	StartedAt    time.Time        `json:"started_at"`
	EndedAt      *time.Time       `json:"ended_at"`
	Status       RequestStatus    `json:"status"`
	Summary      string           `json:"summary"`
	AttemptIndex int              `json:"attempt_index"`
	// Plugin is the key of the plugin a plugin event belongs to, and Title
	// its name for the event, such as 「记忆」. Both are empty for every
	// other kind.
	Plugin string `json:"plugin,omitempty"`
	Title  string `json:"title,omitempty"`
}

func (event RequestEvent) Validate() error {
	if !event.Kind.Valid() {
		return fmt.Errorf("unknown request event kind %q", event.Kind)
	}
	if (event.Kind == RequestEventPlugin) != (event.Plugin != "") || (event.Plugin != "" && !ValidPluginKey(event.Plugin)) {
		return fmt.Errorf("a plugin event names its plugin, and no other event does")
	}
	if event.Kind != RequestEventPlugin && event.Title != "" {
		return fmt.Errorf("only a plugin event has a title")
	}
	if err := validateBoundedText("title", event.Title, MaxPluginRecordTitleRunes, true); err != nil {
		return err
	}
	if event.StartedAt.IsZero() {
		return fmt.Errorf("started_at is required")
	}
	if !event.Status.Valid() {
		return fmt.Errorf("unknown request status %q", event.Status)
	}
	if err := validateBoundedText("summary", event.Summary, MaxEventSummaryRunes, true); err != nil {
		return err
	}
	if event.AttemptIndex < 0 {
		return fmt.Errorf("attempt_index must be non-negative")
	}
	return nil
}

type RequestStatus string

const (
	RequestStatusPending   RequestStatus = "pending"
	RequestStatusSucceeded RequestStatus = "succeeded"
	RequestStatusFailed    RequestStatus = "failed"
	RequestStatusCancelled RequestStatus = "cancelled"
	RequestStatusBlocked   RequestStatus = "blocked"
)

func (status RequestStatus) Valid() bool {
	switch status {
	case RequestStatusPending, RequestStatusSucceeded, RequestStatusFailed,
		RequestStatusCancelled, RequestStatusBlocked:
		return true
	default:
		return false
	}
}

// SessionStatus is the outcome of a whole conversation. It carries every
// record status plus interrupted, which no single record can hold: the
// conversation produced answers and then the client abandoned the last
// stream. Keeping it off RequestStatus means a record or a phase event can
// never claim an outcome that only exists once calls are aggregated.
type SessionStatus string

const (
	SessionStatusPending     SessionStatus = "pending"
	SessionStatusSucceeded   SessionStatus = "succeeded"
	SessionStatusFailed      SessionStatus = "failed"
	SessionStatusCancelled   SessionStatus = "cancelled"
	SessionStatusBlocked     SessionStatus = "blocked"
	SessionStatusInterrupted SessionStatus = "interrupted"
)

func (status SessionStatus) Valid() bool {
	switch status {
	case SessionStatusPending, SessionStatusSucceeded, SessionStatusFailed,
		SessionStatusCancelled, SessionStatusBlocked, SessionStatusInterrupted:
		return true
	default:
		return false
	}
}

// SessionStatusFromRequest lifts one record outcome onto the session scale.
func SessionStatusFromRequest(status RequestStatus) SessionStatus {
	return SessionStatus(status)
}

// Usage uses OpenAI-style input accounting: input_tokens includes all
// prompt-side tokens (uncached, cache read, cache write/creation, and
// multimodal input such as images). cache_read_tokens / cache_write_tokens
// are subsets of that input when the upstream reports them.
type Usage struct {
	CacheWrite1hTokens  *int  `json:"cache_write_1h_tokens,omitempty"`
	CacheWrite12hTokens *int  `json:"cache_write_12h_tokens,omitempty"`
	InputAudioTokens    *int  `json:"input_audio_tokens,omitempty"`
	OutputAudioTokens   *int  `json:"output_audio_tokens,omitempty"`
	ThinkingEnabled     *bool `json:"thinking_enabled,omitempty"`
	BillingIncomplete   bool  `json:"billing_incomplete,omitempty"`
	InputTokens         int   `json:"input_tokens"`
	OutputTokens        int   `json:"output_tokens"`
	TotalTokens         int   `json:"total_tokens"`
	CacheReadTokens     *int  `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens    *int  `json:"cache_write_tokens,omitempty"`
}

func (usage Usage) Validate() error {
	for _, count := range []*int{usage.CacheWrite1hTokens, usage.CacheWrite12hTokens, usage.InputAudioTokens, usage.OutputAudioTokens} {
		if count != nil && *count < 0 {
			return fmt.Errorf("billing token counts must be non-negative")
		}
	}
	if usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.TotalTokens < 0 {
		return fmt.Errorf("usage token counts must be non-negative")
	}
	if usage.CacheReadTokens != nil && *usage.CacheReadTokens < 0 {
		return fmt.Errorf("cache_read_tokens must be non-negative")
	}
	if usage.CacheWriteTokens != nil && *usage.CacheWriteTokens < 0 {
		return fmt.Errorf("cache_write_tokens must be non-negative")
	}
	return nil
}

type ErrorSummary struct {
	Category  string `json:"category"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	// Upstream is the provider's own HTTP error response, kept verbatim.
	Upstream *UpstreamErrorResponse `json:"upstream,omitempty"`
}

// MaxUpstreamErrorBodyBytes bounds the verbatim upstream error body a failed
// record keeps; anything longer is cut and marked truncated.
const MaxUpstreamErrorBodyBytes = 16 * 1024

// UpstreamErrorResponse is an upstream HTTP error as the provider sent it:
// its status, media type, and decoded body text, unredacted.
type UpstreamErrorResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Body        string `json:"body"`
	Truncated   bool   `json:"truncated"`
}

func (response UpstreamErrorResponse) Validate() error {
	if response.Status < 400 || response.Status > 599 {
		return fmt.Errorf("upstream error status must be between 400 and 599")
	}
	if utf8.RuneCountInString(response.ContentType) > 256 {
		return fmt.Errorf("upstream error content type must not exceed 256 characters")
	}
	if len(response.Body) > MaxUpstreamErrorBodyBytes || !utf8.ValidString(response.Body) {
		return fmt.Errorf("upstream error body must be valid UTF-8 within %d bytes", MaxUpstreamErrorBodyBytes)
	}
	return nil
}

var errorSummaryTokenPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (summary ErrorSummary) Validate() error {
	if !errorSummaryTokenPattern.MatchString(summary.Category) ||
		utf8.RuneCountInString(summary.Category) > 64 {
		return fmt.Errorf("error category is invalid")
	}
	if !errorSummaryTokenPattern.MatchString(summary.Code) ||
		utf8.RuneCountInString(summary.Code) > 96 {
		return fmt.Errorf("error code is invalid")
	}
	if summary.Message == "" || utf8.RuneCountInString(summary.Message) > 1024 {
		return fmt.Errorf("error message must contain 1 to 1024 characters")
	}
	if summary.Upstream != nil {
		return summary.Upstream.Validate()
	}
	return nil
}

type AuditRecordSummary struct {
	RequestBodyCaptured              bool `json:"request_body_captured"`
	ResponseContentCaptured          bool `json:"response_content_captured"`
	RequestBodyTruncated             bool `json:"request_body_truncated"`
	ResponseContentTruncated         bool `json:"response_content_truncated"`
	UpstreamRequestBodyCaptured      bool `json:"upstream_request_body_captured"`
	UpstreamResponseContentCaptured  bool `json:"upstream_response_content_captured"`
	UpstreamRequestBodyTruncated     bool `json:"upstream_request_body_truncated"`
	UpstreamResponseContentTruncated bool `json:"upstream_response_content_truncated"`
}

// PrivacyHitCount is a request-time snapshot of how many unique placeholders
// a canonical kind produced. It never contains placeholders or originals.
type PrivacyHitCount struct {
	Kind  CanonicalKind `json:"kind"`
	Count int           `json:"count"`
}

// PrivacyRestoreSummary contains bounded, non-sensitive diagnostics for the
// request-scoped response placeholder mapping. Hits are optional kind counts
// recorded when redaction ran. The summary never contains placeholders or
// original values.
//
// RestoredCount is the total across both channels. VisibleRestoredCount and
// ToolArgumentRestoredCount split it, because a placeholder reaching a tool
// argument means the local agent was about to act on it, which is a materially
// different event from the model merely quoting it back to the reader.
type PrivacyRestoreSummary struct {
	Enabled                   bool              `json:"enabled"`
	MappingCount              int               `json:"mapping_count"`
	RestoredCount             int               `json:"restored_count"`
	VisibleRestoredCount      int               `json:"visible_restored_count"`
	ToolArgumentRestoredCount int               `json:"tool_argument_restored_count"`
	FallbackCount             int               `json:"fallback_count"`
	Hits                      []PrivacyHitCount `json:"hits,omitempty"`
}

func (summary PrivacyRestoreSummary) Validate() error {
	if summary.MappingCount < 0 ||
		summary.RestoredCount < 0 ||
		summary.VisibleRestoredCount < 0 ||
		summary.ToolArgumentRestoredCount < 0 ||
		summary.FallbackCount < 0 {
		return fmt.Errorf("privacy restore counts must be non-negative")
	}
	// The per-channel counts are bounded rather than required to sum exactly:
	// records written before the split decode with both channels at zero, and
	// rejecting those would make every historical row unreadable.
	if summary.VisibleRestoredCount > summary.RestoredCount ||
		summary.ToolArgumentRestoredCount > summary.RestoredCount ||
		summary.VisibleRestoredCount+summary.ToolArgumentRestoredCount > summary.RestoredCount {
		return fmt.Errorf("privacy restore channel counts must not exceed restored_count")
	}
	seen := make(map[CanonicalKind]struct{}, len(summary.Hits))
	for _, hit := range summary.Hits {
		if !hit.Kind.Recorded() {
			return fmt.Errorf("privacy restore hit kind is invalid")
		}
		if hit.Count < 1 {
			return fmt.Errorf("privacy restore hit counts must be positive")
		}
		if _, exists := seen[hit.Kind]; exists {
			return fmt.Errorf("privacy restore hit kinds must be unique")
		}
		seen[hit.Kind] = struct{}{}
	}
	return nil
}

// PrivacyDecision is the structured request-time privacy outcome. Retries of
// one request combine to the most severe decision any attempt reached, since
// they all forwarded the same client body.
type PrivacyDecision string

const (
	// PrivacyDecisionNone means no privacy policy applied to the request.
	PrivacyDecisionNone PrivacyDecision = "none"
	// PrivacyDecisionTrusted means the policy applied, but the request went
	// uninspected to a provider the user trusts with the original text.
	PrivacyDecisionTrusted  PrivacyDecision = "trusted"
	PrivacyDecisionAllow    PrivacyDecision = "allow"
	PrivacyDecisionWarn     PrivacyDecision = "warn"
	PrivacyDecisionRedact   PrivacyDecision = "redact"
	PrivacyDecisionBlock    PrivacyDecision = "block"
	PrivacyDecisionFailOpen PrivacyDecision = "fail_open"
)

const (
	MaxPrivacyFindings         = 64
	MaxPrivacyFindingPathRunes = 256
)

func (decision PrivacyDecision) Valid() bool {
	return decision.Severity() > 0
}

// Severity orders decisions by how much of the client body they withheld from
// the upstream; unknown values are 0.
func (decision PrivacyDecision) Severity() int {
	switch decision {
	case PrivacyDecisionNone:
		return 1
	case PrivacyDecisionTrusted:
		return 2
	case PrivacyDecisionAllow:
		return 3
	case PrivacyDecisionWarn:
		return 4
	case PrivacyDecisionFailOpen:
		return 5
	case PrivacyDecisionRedact:
		return 6
	case PrivacyDecisionBlock:
		return 7
	default:
		return 0
	}
}

// PrivacyFinding says where accepted matches of one kind were found. It is
// stored for warn, redact and block, so a record says what the policy found
// even where the body is withheld; it never contains the matched value or a
// placeholder.
type PrivacyFinding struct {
	Kind     CanonicalKind `json:"kind"`
	JSONPath string        `json:"json_path"`
	Count    int           `json:"count"`
	// Confidence is nil when the regex detector decided and on records
	// written before confidence was kept.
	Confidence *PrivacyConfidence `json:"confidence,omitempty"`
}

// PrivacyConfidence is the range of local model confidence over the matches
// an entry counts, beside the policy threshold they were judged against.
type PrivacyConfidence struct {
	Min       float64 `json:"min"`
	Max       float64 `json:"max"`
	Threshold float64 `json:"threshold"`
}

func (confidence *PrivacyConfidence) validate() error {
	if confidence == nil {
		return nil
	}
	for _, value := range []float64{confidence.Min, confidence.Max, confidence.Threshold} {
		if math.IsNaN(value) || value < 0 || value > 1 {
			return fmt.Errorf("privacy confidence must be between 0 and 1")
		}
	}
	if confidence.Min > confidence.Max {
		return fmt.Errorf("privacy confidence min must not exceed max")
	}
	return nil
}

func validatePrivacyFindings(findings []PrivacyFinding) error {
	if len(findings) > MaxPrivacyFindings {
		return fmt.Errorf("privacy_findings must contain at most %d items", MaxPrivacyFindings)
	}
	for _, finding := range findings {
		if !finding.Kind.Recorded() {
			return fmt.Errorf("privacy finding kind is invalid")
		}
		if err := validateBoundedText("privacy finding json_path", finding.JSONPath, MaxPrivacyFindingPathRunes, false); err != nil {
			return err
		}
		if finding.Count < 1 {
			return fmt.Errorf("privacy finding counts must be positive")
		}
		if err := finding.Confidence.validate(); err != nil {
			return err
		}
	}
	return nil
}

// PrivacyIgnoreReason says why the policy left a match in the request.
type PrivacyIgnoreReason string

const (
	PrivacyIgnoreKindDisabled  PrivacyIgnoreReason = "kind_disabled"
	PrivacyIgnoreLowConfidence PrivacyIgnoreReason = "low_confidence"
	PrivacyIgnoreAllowlisted   PrivacyIgnoreReason = "allowlisted"
	// PrivacyIgnoreAstrLinkIdentifier is an identifier AstrLink generated
	// itself, such as a local access token id or a request id. It names a
	// record without granting access to anything.
	PrivacyIgnoreAstrLinkIdentifier PrivacyIgnoreReason = "astrlink_identifier"
	// PrivacyIgnoreExampleValue is a value only documentation and tests use:
	// a card number payment providers publish for test payments.
	PrivacyIgnoreExampleValue PrivacyIgnoreReason = "example_value"
)

func (reason PrivacyIgnoreReason) Valid() bool {
	switch reason {
	case PrivacyIgnoreKindDisabled, PrivacyIgnoreLowConfidence, PrivacyIgnoreAllowlisted,
		PrivacyIgnoreAstrLinkIdentifier, PrivacyIgnoreExampleValue:
		return true
	default:
		return false
	}
}

// PrivacyIgnored counts the matches of one kind the policy left in the
// request for one reason, whatever it decided. A match that is already a
// placeholder is not counted: it is not private content. Like
// PrivacyFinding it never contains the matched value.
type PrivacyIgnored struct {
	Kind   CanonicalKind       `json:"kind"`
	Reason PrivacyIgnoreReason `json:"reason"`
	Count  int                 `json:"count"`
	// Confidence is nil when the regex detector decided and on records
	// written before confidence was kept.
	Confidence *PrivacyConfidence `json:"confidence,omitempty"`
}

func validatePrivacyIgnored(ignored []PrivacyIgnored) error {
	if len(ignored) > MaxPrivacyFindings {
		return fmt.Errorf("privacy_ignored must contain at most %d items", MaxPrivacyFindings)
	}
	type ignoredKey struct {
		kind   CanonicalKind
		reason PrivacyIgnoreReason
	}
	seen := make(map[ignoredKey]struct{}, len(ignored))
	for _, entry := range ignored {
		if !entry.Kind.Recorded() || !entry.Reason.Valid() {
			return fmt.Errorf("privacy ignored kind or reason is invalid")
		}
		if entry.Count < 1 {
			return fmt.Errorf("privacy ignored counts must be positive")
		}
		if err := entry.Confidence.validate(); err != nil {
			return err
		}
		key := ignoredKey{kind: entry.Kind, reason: entry.Reason}
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("privacy ignored kind and reason must be unique")
		}
		seen[key] = struct{}{}
	}
	return nil
}

// NotCapturedAuditSummary reports that neither body direction was captured.
func NotCapturedAuditSummary() AuditRecordSummary {
	return AuditRecordSummary{}
}

// SessionCursorKind classifies how a session cursor value came to exist. The
// values mirror the convo module's Kind but are declared here so the public
// contract stays self-contained.
type SessionCursorKind string

const (
	// SessionCursorExplicit is an identifier the client sent on purpose
	// (previous_response_id, conversation ids, prompt_cache_key, Claude Code
	// session, Anthropic container, Gemini cachedContent) or the response's
	// own id. Matched globally.
	SessionCursorExplicit SessionCursorKind = "explicit"
	// SessionCursorEchoID is an opaque id the model produced and the client
	// echoed back verbatim (tool call ids, Responses item ids, Gemini thought
	// signatures). Matched within the same access token and a time window.
	SessionCursorEchoID SessionCursorKind = "echo_id"
	// SessionCursorFingerprint is a keyed digest of the last assistant text.
	// The stored value cannot be reversed to the text. Matched like echo ids.
	SessionCursorFingerprint SessionCursorKind = "fingerprint"
)

func (kind SessionCursorKind) Valid() bool {
	switch kind {
	case SessionCursorExplicit, SessionCursorEchoID, SessionCursorFingerprint:
		return true
	default:
		return false
	}
}

// SessionCursorDirection tells whether the cursor arrived with the request
// (in) or was produced by the response (out).
type SessionCursorDirection string

const (
	SessionCursorIn  SessionCursorDirection = "in"
	SessionCursorOut SessionCursorDirection = "out"
)

func (direction SessionCursorDirection) Valid() bool {
	return direction == SessionCursorIn || direction == SessionCursorOut
}

// MaxSessionCursors bounds the cursors stored per record.
const MaxSessionCursors = 48

// SessionCursor is one typed value that can link this record to others.
type SessionCursor struct {
	Kind      SessionCursorKind      `json:"kind"`
	Direction SessionCursorDirection `json:"direction"`
	Value     string                 `json:"value"`
}

func (cursor SessionCursor) Validate() error {
	if !cursor.Kind.Valid() {
		return fmt.Errorf("unknown session cursor kind %q", cursor.Kind)
	}
	if !cursor.Direction.Valid() {
		return fmt.Errorf("unknown session cursor direction %q", cursor.Direction)
	}
	return validateProtocolCursor("cursor value", cursor.Value)
}

// SessionLink records how a request was attached to an existing session:
// which cursor kind matched and the matching value. Null for the first
// request of a session and for records that started their own session.
type SessionLink struct {
	Kind  SessionCursorKind `json:"kind"`
	Value string            `json:"value"`
}

func (link SessionLink) Validate() error {
	if !link.Kind.Valid() {
		return fmt.Errorf("unknown session link kind %q", link.Kind)
	}
	return validateProtocolCursor("session_link value", link.Value)
}

type RequestRecord struct {
	// Local evidence for a Gemini tool capability, scoped to the actual outbound attempt.
	GeminiToolRoute         string `json:"-"`
	GeminiValidatedAccepted bool   `json:"-"`
	// Set when opening a branch. Storage keeps the relationship once per
	// session, independently of which individual calls are still retained.
	BranchFromSessionID *SessionID `json:"-"`
	// ClientType is absent on historical records.
	ClientType ClientType `json:"client_type,omitempty"`
	// ClientHost names the orchestrator that launched the client, when known.
	ClientHost      ClientHost       `json:"client_host,omitempty"`
	ACPCallID       string           `json:"acp_call_id,omitempty"`
	Recovery        *RequestRecovery `json:"recovery,omitempty"`
	ID              RequestID        `json:"id"`
	ParentRequestID *RequestID       `json:"parent_request_id"`
	AttemptIndex    int              `json:"attempt_index"`
	ChildCount      int              `json:"child_count"`
	StartedAt       time.Time        `json:"started_at"`
	CompletedAt     *time.Time       `json:"completed_at"`
	Status          RequestStatus    `json:"status"`
	InputProtocol   ProtocolID       `json:"input_protocol"`
	RequestedModel  *string          `json:"requested_model"`
	// ModelRedirect is set when a routing-settings redirect replaced
	// RequestedModel for provider selection.
	ModelRedirect *RequestModelRedirect `json:"model_redirect,omitempty"`
	// ReasoningEffort is the level the final attempt sent: the explicitly
	// requested one, or the gateway's when its reasoning settings changed it
	// ("none" when they turned reasoning off). Nil means unspecified or
	// historical.
	ReasoningEffort *string `json:"reasoning_effort"`
	// ReasoningUpdate is the level the latest configuration_update item in
	// a Responses input set, which a client sends to change the level mid
	// conversation without touching ReasoningEffort. Nil when none.
	ReasoningUpdate *string    `json:"reasoning_effort_update,omitempty"`
	Streaming       bool       `json:"streaming"`
	RouteID         *RouteID   `json:"route_id"`
	ServiceID       *ServiceID `json:"service_id"`
	// RoutingDecision explains why routing chose ServiceID, or why no
	// provider was eligible; nil on historical records.
	RoutingDecision    *RequestRoutingDecision `json:"routing_decision,omitempty"`
	LocalAccessTokenID *AccessTokenID          `json:"local_access_token_id"`
	Plan               *ExecutionPlan          `json:"plan"`
	// ConversionDiagnostics lists what this attempt's local protocol
	// conversion dropped or rewrote; empty for unconverted plans and
	// historical records.
	ConversionDiagnostics []ConversionDiagnostic `json:"conversion_diagnostics,omitempty"`
	HTTPStatus            *int                   `json:"http_status"`
	LatencyMs             *int                   `json:"latency_ms"`
	// FirstTokenMs measures upstream send to first generated stream content
	// (text, reasoning, or tool call). Nil for non-streaming and historical calls.
	FirstTokenMs *int `json:"first_token_ms"`
	// FirstAnswerMs measures upstream send to the first generated content that
	// is not reasoning: text, a refusal, a tool call, or media. It is at least
	// FirstTokenMs; the difference is how long the model thought before it
	// answered. Nil without FirstTokenMs and for calls that only reasoned.
	FirstAnswerMs *int `json:"first_answer_ms"`
	// Output is what the response produced: the part arriving now while the
	// call streams, the last part once it ended, and the tool calls it made.
	// Nil before any output and on historical records.
	Output         *OutputActivity        `json:"output,omitempty"`
	Usage          *Usage                 `json:"usage"`
	Error          *ErrorSummary          `json:"error"`
	Audit          AuditRecordSummary     `json:"audit"`
	PrivacyRestore *PrivacyRestoreSummary `json:"privacy_restore"`
	// PrivacyDecision is nil on historical records and while the decision is
	// still pending.
	PrivacyDecision *PrivacyDecision `json:"privacy_decision,omitempty"`
	PrivacyFindings []PrivacyFinding `json:"privacy_findings,omitempty"`
	// PrivacyIgnored is empty when nothing was left in place and on records
	// written before ignored matches were kept.
	PrivacyIgnored     []PrivacyIgnored `json:"privacy_ignored,omitempty"`
	SessionID          *SessionID       `json:"session_id"`
	PreviousResponseID *string          `json:"previous_response_id"`
	OutputResponseID   *string          `json:"output_response_id"`
	InputPreview       *string          `json:"input_preview"`
	// InputText is the whole user message the turn opened with, line breaks
	// kept, where InputPreview is its first line cut for a title. It follows
	// the preview's rules and is absent where the preview is.
	InputText *string `json:"input_text,omitempty"`
	// MidTurnMessages are messages the user sent while the turn ran, which
	// the client handed the model inside this call rather than as a turn of
	// their own. They follow the preview's privacy rules.
	MidTurnMessages []string `json:"mid_turn_messages,omitempty"`
	// TurnIndex is the 1-based user turn within the session. Every model call
	// of one agent loop shares the same value. Null when the protocol has no
	// user turns or on legacy rows.
	TurnIndex *int `json:"turn_index"`
	// TurnUserMessages and TurnUserFingerprint are what the next request in
	// the session compares itself against to decide whether it starts a new
	// turn: the number of user messages this request's history held and the
	// keyed fingerprint of its newest user text (null without a fingerprint
	// key). Set together with TurnIndex; the fingerprint may be null.
	TurnUserMessages    *int    `json:"turn_user_messages"`
	TurnUserFingerprint *string `json:"turn_user_fingerprint"`
	// SessionLink tells how this record joined its session; null when it
	// started the session.
	SessionLink *SessionLink `json:"session_link"`
	// ParentSessionID names the conversation that started this record's
	// session as a subagent; absent for a top-level conversation.
	ParentSessionID *SessionID `json:"parent_session_id,omitempty"`
	// Cursors are the typed values stored for this record: explicit cursors
	// the request named plus everything the response produced.
	Cursors    []SessionCursor `json:"cursors"`
	Events     []RequestEvent  `json:"events"`
	Extensions map[string]any  `json:"extensions,omitempty"`
	// Metadata is the request's metadata: its values and where they came
	// from, and the changes it made. Nil when it had none.
	Metadata *RequestMetadata `json:"metadata,omitempty"`
	// PluginRecords are the plugins' parts in the request, in the order
	// they ran. Empty when no plugin ran.
	PluginRecords []RequestPluginRecord `json:"plugin_records,omitempty"`
	// Context is what the call carried to the model, read from its body;
	// absent on retries, on calls whose body was not read, and on records
	// from before it was kept.
	Context *RequestContext `json:"context,omitempty"`
	// Project is the working directory the agent named, with the home
	// directory written as ~; absent when the request does not say. Only a
	// record with a context names one.
	Project *string `json:"project,omitempty"`
}

func (record RequestRecord) Validate() error {
	if record.ClientType != "" && !record.ClientType.Valid() {
		return fmt.Errorf("unknown client type %q", record.ClientType)
	}
	if record.ClientHost != "" && !record.ClientHost.Valid() {
		return fmt.Errorf("unknown client host %q", record.ClientHost)
	}
	if record.Recovery != nil {
		if err := record.Recovery.Validate(); err != nil {
			return err
		}
	}
	if err := record.ID.Validate(); err != nil {
		return err
	}
	if record.ParentRequestID != nil {
		if err := record.ParentRequestID.Validate(); err != nil {
			return fmt.Errorf("parent_request_id: %w", err)
		}
		if *record.ParentRequestID == record.ID {
			return fmt.Errorf("parent_request_id must not equal id")
		}
	}
	if record.AttemptIndex < 0 {
		return fmt.Errorf("attempt_index must be non-negative")
	}
	if record.ChildCount < 0 {
		return fmt.Errorf("child_count must be non-negative")
	}
	if record.ParentRequestID != nil && record.ChildCount != 0 {
		return fmt.Errorf("child records must have child_count 0")
	}
	if record.StartedAt.IsZero() {
		return fmt.Errorf("started_at is required")
	}
	if !record.Status.Valid() {
		return fmt.Errorf("unknown request status %q", record.Status)
	}
	if err := record.InputProtocol.Validate(); err != nil {
		return fmt.Errorf("input protocol: %w", err)
	}
	if record.RequestedModel != nil {
		if *record.RequestedModel == "" || utf8.RuneCountInString(*record.RequestedModel) > 256 {
			return fmt.Errorf("requested_model must contain 1 to 256 characters when set")
		}
	}
	if record.ModelRedirect != nil {
		if err := record.ModelRedirect.Validate(); err != nil {
			return err
		}
	}
	if record.RoutingDecision != nil {
		if err := record.RoutingDecision.Validate(); err != nil {
			return err
		}
	}
	if record.ReasoningEffort != nil {
		if err := validateBoundedText("reasoning_effort", *record.ReasoningEffort, 32, false); err != nil {
			return err
		}
	}
	if record.ReasoningUpdate != nil {
		if err := validateBoundedText("reasoning_effort_update", *record.ReasoningUpdate, 32, false); err != nil {
			return err
		}
	}
	if record.RouteID != nil {
		if err := record.RouteID.Validate(); err != nil {
			return fmt.Errorf("route_id: %w", err)
		}
	}
	if record.ServiceID != nil {
		if err := record.ServiceID.Validate(); err != nil {
			return fmt.Errorf("service_id: %w", err)
		}
	}
	if record.LocalAccessTokenID != nil {
		if err := record.LocalAccessTokenID.Validate(); err != nil {
			return fmt.Errorf("local_access_token_id: %w", err)
		}
	}
	if record.Plan != nil {
		if err := record.Plan.Validate(); err != nil {
			return fmt.Errorf("plan: %w", err)
		}
	}
	if record.HTTPStatus != nil {
		if *record.HTTPStatus < 100 || *record.HTTPStatus > 599 {
			return fmt.Errorf("http_status must be between 100 and 599")
		}
	}
	if record.LatencyMs != nil && *record.LatencyMs < 0 {
		return fmt.Errorf("latency_ms must be non-negative")
	}
	if record.FirstTokenMs != nil && (!record.Streaming || *record.FirstTokenMs < 0 ||
		(record.LatencyMs != nil && *record.FirstTokenMs > *record.LatencyMs)) {
		return fmt.Errorf("first_token_ms requires streaming and must be between zero and latency_ms")
	}
	if record.FirstAnswerMs != nil && (record.FirstTokenMs == nil || *record.FirstAnswerMs < *record.FirstTokenMs ||
		(record.LatencyMs != nil && *record.FirstAnswerMs > *record.LatencyMs)) {
		return fmt.Errorf("first_answer_ms requires first_token_ms and must be between it and latency_ms")
	}
	if record.Usage != nil {
		if err := record.Usage.Validate(); err != nil {
			return err
		}
	}
	if record.Error != nil {
		if err := record.Error.Validate(); err != nil {
			return err
		}
	}
	if record.PrivacyRestore != nil {
		if err := record.PrivacyRestore.Validate(); err != nil {
			return err
		}
	}
	if record.PrivacyDecision != nil && !record.PrivacyDecision.Valid() {
		return fmt.Errorf("unknown privacy decision %q", *record.PrivacyDecision)
	}
	if err := validatePrivacyFindings(record.PrivacyFindings); err != nil {
		return err
	}
	if err := validatePrivacyIgnored(record.PrivacyIgnored); err != nil {
		return err
	}
	if record.Metadata != nil {
		if err := record.Metadata.Validate(); err != nil {
			return fmt.Errorf("metadata: %w", err)
		}
	}
	if len(record.PluginRecords) > MaxRequestPluginRecords {
		return fmt.Errorf("a request keeps at most %d plugin records", MaxRequestPluginRecords)
	}
	for index, plugin := range record.PluginRecords {
		if err := plugin.Validate(); err != nil {
			return fmt.Errorf("plugin_records[%d]: %w", index, err)
		}
	}
	if err := validateConversionDiagnostics(record.ConversionDiagnostics); err != nil {
		return err
	}
	if record.SessionID != nil {
		if err := record.SessionID.Validate(); err != nil {
			return fmt.Errorf("session_id: %w", err)
		}
	}
	if err := validateSessionSource(record.ParentSessionID, record.BranchFromSessionID, record.SessionID); err != nil {
		return err
	}
	if record.PreviousResponseID != nil {
		if err := validateProtocolCursor("previous_response_id", *record.PreviousResponseID); err != nil {
			return err
		}
	}
	if record.OutputResponseID != nil {
		if err := validateProtocolCursor("output_response_id", *record.OutputResponseID); err != nil {
			return err
		}
	}
	if record.InputPreview != nil {
		if err := validateBoundedText("input_preview", *record.InputPreview, MaxInputPreviewRunes, false); err != nil {
			return err
		}
	}
	if record.InputText != nil {
		if err := validateMultilineText("input_text", *record.InputText, MaxInputTextRunes); err != nil {
			return err
		}
	}
	if len(record.MidTurnMessages) > MaxMidTurnMessages {
		return fmt.Errorf("mid_turn_messages lists at most %d messages", MaxMidTurnMessages)
	}
	for _, message := range record.MidTurnMessages {
		if err := validateMultilineText("mid_turn_messages", message, MaxInputTextRunes); err != nil {
			return err
		}
	}
	if record.TurnIndex != nil && *record.TurnIndex < 1 {
		return fmt.Errorf("turn_index must be at least 1 when set")
	}
	if record.TurnUserMessages != nil {
		if record.TurnIndex == nil {
			return fmt.Errorf("turn_user_messages requires turn_index")
		}
		if *record.TurnUserMessages < 0 {
			return fmt.Errorf("turn_user_messages must be non-negative")
		}
	}
	if record.TurnUserFingerprint != nil {
		if record.TurnIndex == nil {
			return fmt.Errorf("turn_user_fingerprint requires turn_index")
		}
		if err := validateProtocolCursor("turn_user_fingerprint", *record.TurnUserFingerprint); err != nil {
			return err
		}
	}
	if record.SessionLink != nil {
		if err := record.SessionLink.Validate(); err != nil {
			return fmt.Errorf("session_link: %w", err)
		}
	}
	if len(record.Cursors) > MaxSessionCursors {
		return fmt.Errorf("cursors must contain at most %d entries", MaxSessionCursors)
	}
	for index, cursor := range record.Cursors {
		if err := cursor.Validate(); err != nil {
			return fmt.Errorf("cursors[%d]: %w", index, err)
		}
	}
	for index, event := range record.Events {
		if err := event.Validate(); err != nil {
			return fmt.Errorf("events[%d]: %w", index, err)
		}
	}
	if record.Output != nil {
		if err := record.Output.Validate(); err != nil {
			return fmt.Errorf("output: %w", err)
		}
	}
	if record.Context != nil {
		if err := record.Context.Validate(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
	}
	if record.Project != nil {
		if record.Context == nil {
			return fmt.Errorf("project needs a context")
		}
		if err := validateBoundedText("project", *record.Project, MaxContextPathRunes, false); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveStatus is the user-visible outcome. A completed relay that still
// returned HTTP 4xx/5xx is failed, including legacy rows stored as succeeded.
func (record RequestRecord) EffectiveStatus() RequestStatus {
	if record.Status == RequestStatusSucceeded &&
		record.HTTPStatus != nil &&
		*record.HTTPStatus >= 400 {
		return RequestStatusFailed
	}
	return record.Status
}

type RequestSession struct {
	// ClientType mirrors the latest call, like the model and provider fields.
	ClientType ClientType `json:"client_type,omitempty"`
	// ClientHost mirrors the latest known orchestrator that launched the session.
	ClientHost ClientHost `json:"client_host,omitempty"`
	ACPCallID  string     `json:"acp_call_id,omitempty"`
	ID         SessionID  `json:"id"`
	// Title is empty when no call has a preview or model; clients name it.
	Title         string     `json:"title"`
	StartedAt     time.Time  `json:"started_at"`
	LastStartedAt time.Time  `json:"last_started_at"`
	CompletedAt   *time.Time `json:"completed_at"`
	// DurationMs is the union of finished call runtimes: overlapping calls
	// count once, and gaps between calls never count.
	DurationMs int64 `json:"duration_ms"`
	// RunningSince starts the one merged runtime block that contains every call
	// still running, so a client adds the elapsed time once instead of once per
	// call. Nil when nothing runs.
	RunningSince *time.Time `json:"running_since"`
	// ToolDurationMs estimates gaps between calls in the same user turn;
	// retry backoff and gaps between user turns are excluded. Nil if unknown.
	ToolDurationMs        *int64        `json:"tool_duration_ms"`
	AverageTTFTMs         *float64      `json:"average_ttft_ms"`
	OutputTokensPerSecond *float64      `json:"output_tokens_per_second"`
	ActiveRequestStarts   []time.Time   `json:"active_request_starts"`
	TurnCount             int           `json:"turn_count"`
	CallCount             int           `json:"call_count"`
	Status                SessionStatus `json:"status"`
	RequestedModel        *string       `json:"requested_model"`
	// ModelRedirect mirrors the latest call's redirect, if any.
	ModelRedirect *RequestModelRedirect `json:"model_redirect,omitempty"`
	// Output mirrors the latest call's output, so a list can tell what a
	// conversation is doing: thinking, answering, or running tools.
	Output          *OutputActivity `json:"output,omitempty"`
	ReasoningEffort *string         `json:"reasoning_effort"`
	// ReasoningUpdate mirrors the latest call's configuration_update level.
	ReasoningUpdate    *string        `json:"reasoning_effort_update,omitempty"`
	InputProtocol      ProtocolID     `json:"input_protocol"`
	ServiceID          *ServiceID     `json:"service_id"`
	LocalAccessTokenID *AccessTokenID `json:"local_access_token_id"`
	// PrivacyWarned is set when the warn action let at least one call of the
	// session through, so the list can mark it without loading every call.
	PrivacyWarned bool `json:"privacy_warned,omitempty"`
	// ParentSessionID names the conversation that started this one as a
	// subagent; absent for a top-level conversation.
	ParentSessionID *SessionID `json:"parent_session_id,omitempty"`
	// BranchFromSessionID links a fork to its source while both are retained.
	// A branch has its own calls, totals and deletion lifecycle.
	BranchFromSessionID *SessionID `json:"branch_from_session_id,omitempty"`
	BranchCount         int        `json:"branch_count,omitempty"`
	// SubagentCount is how many conversations this one started as
	// subagents, theirs included.
	SubagentCount int `json:"subagent_count,omitempty"`
	// ContextTokens is the context the newest main call sent: its input
	// tokens, cache reads and writes included. Nil while no call reported
	// usage.
	ContextTokens *int `json:"context_tokens,omitempty"`
	// CompactionPointTokens is where the client compacts this conversation:
	// the larger context of its last two compactions, each just before it
	// happened. Nil until the context was compacted.
	CompactionPointTokens *int `json:"compaction_point_tokens,omitempty"`
	// ContextWindowTokens is the model's context window from LLM Metadata,
	// for the official model the newest priced call reached. Nil when the
	// catalog gives none.
	ContextWindowTokens *int `json:"context_window_tokens,omitempty"`
	// CompactionCount counts the compactions the client marked or a drop in
	// context showed.
	CompactionCount int `json:"compaction_count,omitempty"`
	// Usage sums the tokens of every call, retries included. Nil while no
	// call reported usage.
	Usage *SessionUsage `json:"usage,omitempty"`
	// Cost values the calls at official API prices. Only a session's detail
	// carries it; lists leave it out.
	Cost *SessionCost `json:"cost,omitempty"`
	// FailedRepeats is set while the newest main call's history ends with
	// one tool call repeated with the same arguments, failing each time.
	FailedRepeats *FailedRepeats `json:"failed_repeats,omitempty"`
}

func (session RequestSession) Validate() error {
	if session.ClientType != "" && !session.ClientType.Valid() {
		return fmt.Errorf("unknown client type %q", session.ClientType)
	}
	if session.ClientHost != "" && !session.ClientHost.Valid() {
		return fmt.Errorf("unknown client host %q", session.ClientHost)
	}
	if err := session.ID.Validate(); err != nil {
		return err
	}
	if err := validateSessionSource(session.ParentSessionID, session.BranchFromSessionID, &session.ID); err != nil {
		return err
	}
	if session.BranchCount < 0 {
		return fmt.Errorf("branch_count must be non-negative")
	}
	if session.SubagentCount < 0 {
		return fmt.Errorf("subagent_count must be non-negative")
	}
	if err := validateBoundedText("title", session.Title, MaxSessionTitleRunes, true); err != nil {
		return err
	}
	if session.StartedAt.IsZero() || session.LastStartedAt.IsZero() {
		return fmt.Errorf("session timestamps are required")
	}
	if session.TurnCount < 1 || session.CallCount < 1 {
		return fmt.Errorf("session counts must be at least 1")
	}
	if session.DurationMs < 0 {
		return fmt.Errorf("duration_ms must be non-negative")
	}
	if session.RunningSince != nil && session.RunningSince.IsZero() {
		return fmt.Errorf("running_since must be a valid timestamp")
	}
	if session.ToolDurationMs != nil && *session.ToolDurationMs < 0 {
		return fmt.Errorf("tool_duration_ms must be non-negative")
	}
	for _, metric := range []struct {
		name  string
		value *float64
	}{
		{"average_ttft_ms", session.AverageTTFTMs}, {"output_tokens_per_second", session.OutputTokensPerSecond},
	} {
		if metric.value != nil && (*metric.value < 0 || math.IsNaN(*metric.value) || math.IsInf(*metric.value, 0)) {
			return fmt.Errorf("%s must be finite and non-negative", metric.name)
		}
	}
	for _, started := range session.ActiveRequestStarts {
		if started.IsZero() {
			return fmt.Errorf("active_request_starts must contain valid timestamps")
		}
	}
	if !session.Status.Valid() {
		return fmt.Errorf("unknown session status %q", session.Status)
	}
	if err := session.InputProtocol.Validate(); err != nil {
		return fmt.Errorf("input protocol: %w", err)
	}
	if session.RequestedModel != nil {
		if *session.RequestedModel == "" || utf8.RuneCountInString(*session.RequestedModel) > 256 {
			return fmt.Errorf("requested_model must contain 1 to 256 characters when set")
		}
	}
	if session.ModelRedirect != nil {
		if err := session.ModelRedirect.Validate(); err != nil {
			return err
		}
	}
	if session.Output != nil {
		if err := session.Output.Validate(); err != nil {
			return fmt.Errorf("output: %w", err)
		}
	}
	if session.ReasoningEffort != nil {
		if err := validateBoundedText("reasoning_effort", *session.ReasoningEffort, 32, false); err != nil {
			return err
		}
	}
	if session.ReasoningUpdate != nil {
		if err := validateBoundedText("reasoning_effort_update", *session.ReasoningUpdate, 32, false); err != nil {
			return err
		}
	}
	if session.ServiceID != nil {
		if err := session.ServiceID.Validate(); err != nil {
			return fmt.Errorf("service_id: %w", err)
		}
	}
	if session.LocalAccessTokenID != nil {
		if err := session.LocalAccessTokenID.Validate(); err != nil {
			return fmt.Errorf("local_access_token_id: %w", err)
		}
	}
	for _, tokens := range []*int{session.ContextTokens, session.CompactionPointTokens, session.ContextWindowTokens} {
		if tokens != nil && *tokens < 0 {
			return fmt.Errorf("context token counts must be non-negative")
		}
	}
	if session.CompactionCount < 0 {
		return fmt.Errorf("compaction_count must be non-negative")
	}
	if session.Usage != nil {
		if err := session.Usage.Validate(); err != nil {
			return err
		}
	}
	if session.Cost != nil {
		if err := session.Cost.Validate(); err != nil {
			return err
		}
	}
	if session.FailedRepeats != nil {
		if err := session.FailedRepeats.Validate(); err != nil {
			return fmt.Errorf("failed_repeats: %w", err)
		}
	}
	return nil
}

type RequestSessionPage struct {
	Items      []RequestSession `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

// SessionBranch is the navigation link to a direct fork. Opening a source
// conversation does not load any branch's calls or usage.
type SessionBranch struct {
	ID        SessionID `json:"id"`
	Title     string    `json:"title"`
	StartedAt time.Time `json:"started_at"`
}

type RequestSessionDetail struct {
	RequestSession
	Turns []RequestRecord `json:"turns"`
	// Subagents are the conversations this one started, theirs included:
	// each comes right after the one that started it, siblings oldest first.
	Subagents []RequestSession `json:"subagents,omitempty"`
	// Branches lists direct forks only, newest first.
	Branches []SessionBranch `json:"branches,omitempty"`
	// Context follows the context the conversation sent call by call; nil
	// for model listings.
	Context *SessionContext `json:"context,omitempty"`
	// WithSubagents sums this conversation together with every subagent
	// under it; absent when it started none.
	WithSubagents *SessionTotals `json:"with_subagents,omitempty"`
}

// SessionTotals sums the calls of a group of conversations and the tokens
// they reported, retries included.
type SessionTotals struct {
	CallCount    int   `json:"call_count"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

func (totals SessionTotals) Validate() error {
	if totals.CallCount < 1 {
		return fmt.Errorf("call_count must be at least 1")
	}
	if totals.InputTokens < 0 || totals.OutputTokens < 0 {
		return fmt.Errorf("token counts must be non-negative")
	}
	return nil
}

func (detail RequestSessionDetail) Validate() error {
	if err := detail.RequestSession.Validate(); err != nil {
		return err
	}
	if len(detail.Turns) == 0 {
		return fmt.Errorf("session turns are required")
	}
	for index, turn := range detail.Turns {
		if err := turn.Validate(); err != nil {
			return fmt.Errorf("turns[%d]: %w", index, err)
		}
	}
	for index, subagent := range detail.Subagents {
		if err := subagent.Validate(); err != nil {
			return fmt.Errorf("subagents[%d]: %w", index, err)
		}
	}
	for index, branch := range detail.Branches {
		if branch.ID == detail.ID || branch.ID.Validate() != nil || branch.StartedAt.IsZero() {
			return fmt.Errorf("branches[%d]: invalid branch", index)
		}
		if err := validateBoundedText("title", branch.Title, MaxSessionTitleRunes, true); err != nil {
			return fmt.Errorf("branches[%d]: %w", index, err)
		}
	}
	if detail.Context != nil {
		if err := detail.Context.Validate(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
	}
	if detail.WithSubagents != nil {
		if err := detail.WithSubagents.Validate(); err != nil {
			return fmt.Errorf("with_subagents: %w", err)
		}
	}
	return nil
}

func validateSessionSource(parent, branchFrom, own *SessionID) error {
	field, source := "parent_session_id", parent
	if branchFrom != nil {
		if parent != nil || own == nil {
			return fmt.Errorf("branch_from_session_id requires an independent session")
		}
		field, source = "branch_from_session_id", branchFrom
	}
	if source == nil {
		return nil
	}
	if err := source.Validate(); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if own != nil && *source == *own {
		return fmt.Errorf("%s must not equal the session id", field)
	}
	return nil
}

func validateProtocolCursor(field, value string) error {
	return validateBoundedText(field, value, MaxProtocolCursorRunes, false)
}

func validateBoundedText(field, value string, maxRunes int, allowEmpty bool) error {
	if value == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%s must not be empty", field)
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s must contain at most %d characters", field, maxRunes)
	}
	for _, runeValue := range value {
		if runeValue < 32 && runeValue != '\t' {
			return fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return nil
}

func ClampRunes(value string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes])
}

type PurgeScope string

const (
	PurgeScopeAll      PurgeScope = "all"
	PurgeScopeBefore   PurgeScope = "before"
	PurgeScopeSessions PurgeScope = "sessions"
)

// MaxPurgeSessionIDs bounds one sessions purge; the desktop sends the
// conversations an operator selected in the list it has loaded.
const MaxPurgeSessionIDs = 1000

func (scope PurgeScope) Valid() bool {
	return scope == PurgeScopeAll || scope == PurgeScopeBefore || scope == PurgeScopeSessions
}

type PurgeRequest struct {
	Scope  PurgeScope `json:"scope"`
	Before *time.Time `json:"before,omitempty"`
	// SessionIDs names the conversations a sessions purge deletes, as the
	// session list identifies them: a root without a session id is its own
	// conversation, named by its request id.
	SessionIDs []SessionID `json:"session_ids,omitempty"`
	Confirm    bool        `json:"confirm"`
}

func (request PurgeRequest) Validate() error {
	if !request.Scope.Valid() {
		return fmt.Errorf("unknown purge scope %q", request.Scope)
	}
	if !request.Confirm {
		return fmt.Errorf("confirm must be true")
	}
	if request.Scope != PurgeScopeSessions && len(request.SessionIDs) > 0 {
		return fmt.Errorf("session_ids must be omitted unless scope is sessions")
	}
	switch request.Scope {
	case PurgeScopeBefore:
		if request.Before == nil || request.Before.IsZero() {
			return fmt.Errorf("before is required when scope is before")
		}
	case PurgeScopeAll:
		if request.Before != nil {
			return fmt.Errorf("before must be omitted when scope is all")
		}
	case PurgeScopeSessions:
		if request.Before != nil {
			return fmt.Errorf("before must be omitted when scope is sessions")
		}
		if len(request.SessionIDs) == 0 {
			return fmt.Errorf("session_ids is required when scope is sessions")
		}
		if len(request.SessionIDs) > MaxPurgeSessionIDs {
			return fmt.Errorf("session_ids must contain at most %d ids", MaxPurgeSessionIDs)
		}
		seen := make(map[SessionID]struct{}, len(request.SessionIDs))
		for _, id := range request.SessionIDs {
			if err := id.Validate(); err != nil {
				return err
			}
			if _, repeated := seen[id]; repeated {
				return fmt.Errorf("session_ids must not repeat %q", id)
			}
			seen[id] = struct{}{}
		}
	}
	return nil
}

type PurgeResult struct {
	DeletedRecords    int `json:"deleted_records"`
	DeletedAuditBlobs int `json:"deleted_audit_blobs"`
}

func (result PurgeResult) Validate() error {
	if result.DeletedRecords < 0 || result.DeletedAuditBlobs < 0 {
		return fmt.Errorf("purge counts must be non-negative")
	}
	return nil
}

type RequestRecordPage struct {
	Items      []RequestRecord `json:"items"`
	NextCursor *string         `json:"next_cursor"`
}
