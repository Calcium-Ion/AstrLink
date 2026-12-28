package storage

import (
	"context"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

type RequestRecordListOptions struct {
	Limit               int
	Cursor              string
	From                *time.Time
	To                  *time.Time
	Protocol            *contract.ProtocolID
	ServiceID           *contract.ServiceID
	LocalAccessTokenIDs []contract.AccessTokenID
	// Models keeps roots that name one of these models as the client's model,
	// its redirect target, or the model a recovery served. Empty means any.
	Models []string
	Status *contract.RequestStatus
	// Query matches root records whose input preview contains it as a
	// literal, ASCII case-insensitive substring. Empty means no text filter.
	Query string
	// ClientType keeps roots recognized as this client. Nil means any;
	// historical roots recorded before recognition never match.
	ClientType *contract.ClientType
}

type RequestRecordPage struct {
	Items      []contract.RequestRecord
	NextCursor string
}

// AccessTokenBilling matches the billing summary amounts without coupling the
// storage interfaces to the pricing engine and its transport dependencies.
type AccessTokenBilling struct {
	AmountUSD string `json:"amount_usd"`
	Priced    int64  `json:"priced"`
	Unpriced  int64  `json:"unpriced"`
	Pending   int64  `json:"pending"`
	Revalued  int64  `json:"revalued"`
	Requests  int64  `json:"requests"`
}

// AccessTokenUsage counts successful roots in retained request history and
// costs in the durable billing ledger (including billable retry attempts).
type AccessTokenUsage struct {
	TokenID          contract.AccessTokenID `json:"token_id"`
	TodayTokens      int64                  `json:"today_tokens"`
	TotalTokens      int64                  `json:"total_tokens"`
	TodayBilling     AccessTokenBilling     `json:"today_billing"`
	TotalBilling     AccessTokenBilling     `json:"total_billing"`
	TodayPerformance ServicePerformance     `json:"today_performance"`
	TotalPerformance ServicePerformance     `json:"total_performance"`
}

// RequestRecordStore persists always-on inference metadata records (ADR 0007).
// Implementations must validate every row on read so corrupt history fails closed.
type RequestSessionListOptions struct {
	// Kind is empty for all, inference for calls, or discovery for model listings.
	Kind                string
	Limit               int
	Cursor              string
	From                *time.Time
	To                  *time.Time
	Protocol            *contract.ProtocolID
	ServiceID           *contract.ServiceID
	LocalAccessTokenIDs []contract.AccessTokenID
	// Models matches roots as RequestRecordListOptions.Models does.
	Models []string
	Status *contract.RequestStatus
}

type RequestSessionPage struct {
	Items      []contract.RequestSession
	NextCursor string
}

// SessionCursorScope narrows a FindSessionLink query. It mirrors convo.Scope
// with the principal made concrete: AstrLink scopes by local access token.
type SessionCursorScope struct {
	// SamePrincipal restricts matches to roots recorded under
	// LocalAccessTokenID (a nil token only matches other nil-token roots).
	SamePrincipal      bool
	LocalAccessTokenID *contract.AccessTokenID
	// ClientType, when set, keeps agent thread IDs local to their client.
	ClientType contract.ClientType
	// ProducerOnly excludes requests that merely referenced a response.
	ProducerOnly bool
	// NotBefore, when non-zero, excludes roots that started earlier.
	NotBefore time.Time
	// Continues, when not empty, admits only roots whose stored turn state
	// is one of these points (convo.Scope.Continues).
	Continues []SessionTurnPoint
}

// SessionTurnPoint is a turn state a root may have stored: its
// turn_user_messages and turn_user_fingerprint.
type SessionTurnPoint struct {
	UserMessages int
	Fingerprint  string
}

// SessionLinkMatch is the root record FindSessionLink selected.
type SessionLinkMatch struct {
	SessionID contract.SessionID
	// TurnIndex, TurnUserMessages, and TurnUserFingerprint are the matched
	// record's stored turn state (contract.RequestRecord fields of the same
	// name); TurnIndex is nil on rows written before turns existed.
	TurnIndex           *int
	TurnUserMessages    *int
	TurnUserFingerprint string
	// Status is the matched record's status at lookup time.
	Status contract.RequestStatus
	// Value is the queried cursor value that matched.
	Value string
	// ParentSessionID is the matched record's link to the conversation that
	// started its session, nil for a top-level conversation.
	ParentSessionID *contract.SessionID
	// ClientHost is the orchestrator recorded on the matched record, if any.
	ClientHost contract.ClientHost
}

// ProjectMemoryOptions picks the project and client a memory view covers.
type ProjectMemoryOptions struct {
	// Project is the project shown. Without it, and without NoProject, the
	// project of the most recent call is shown.
	Project *string
	// NoProject shows the calls that named no project.
	NoProject bool
	// ClientType is the client shown; nil shows the one that called in the
	// project last.
	ClientType *contract.ClientType
	// DayStart is when the newest day the reads count began, in the
	// reader's time zone; Now is when the view is read.
	DayStart time.Time
	Now      time.Time
}

type RequestRecordStore interface {
	// GeminiValidatedRejections returns upstream model IDs with an explicit
	// rejection as the latest conclusive observation on this connection.
	GeminiValidatedRejections(ctx context.Context, service contract.ServiceID, revision string, models []string) (map[string]bool, error)
	InsertRequestRecord(context.Context, contract.RequestRecord) error
	UpsertRequestRecord(context.Context, contract.RequestRecord) error
	ListRequestRecords(context.Context, RequestRecordListOptions) (RequestRecordPage, error)
	ListAccessTokenUsage(context.Context, time.Time) ([]AccessTokenUsage, error)
	GetUsageSummary(context.Context, UsageSummaryOptions) (UsageSummary, error)
	GetModelStats(context.Context, ModelStatsOptions) (ModelStats, error)
	GetPrivacySummary(context.Context, PrivacySummaryOptions) (PrivacySummary, error)
	GetImageCompressionTotals(context.Context) (ImageCompressionTotals, error)
	ListRequestRecordChildren(context.Context, contract.RequestID) ([]contract.RequestRecord, error)
	GetRequestRecord(context.Context, contract.RequestID) (contract.RequestRecord, error)
	DeleteRequestRecord(context.Context, contract.RequestID) error
	PurgeRequestRecords(context.Context, contract.PurgeRequest) (contract.PurgeResult, error)
	// FindSessionLink returns the most recent root whose stored cursors of
	// kind contain any of values, honouring scope. Roots that produced a
	// value (direction out, or the legacy output_response_id column) win
	// over roots that only named it (direction in / previous_response_id);
	// inbound matches are considered for explicit cursors only. ok is false
	// when nothing matched.
	FindSessionLink(ctx context.Context, kind contract.SessionCursorKind, values []string, scope SessionCursorScope) (match SessionLinkMatch, ok bool, err error)
	ListRequestSessions(context.Context, RequestSessionListOptions) (RequestSessionPage, error)
	GetRequestSession(context.Context, string) (contract.RequestSessionDetail, error)
	// ListRequestActivity returns the root model calls still running or
	// ended at or after since, newest first, plus earlier calls whose tools
	// the client may still be running: they ended on tool calls and their
	// conversation made no later call before since. Model discovery is left
	// out.
	ListRequestActivity(ctx context.Context, since time.Time) ([]contract.RequestActivityCall, error)
	// GetProjectMemory reads what one client's agents keep in one project;
	// see contract.ProjectMemory.
	GetProjectMemory(context.Context, ProjectMemoryOptions) (contract.ProjectMemory, error)
	// GetProjectMemoryEntry reads one memory of that view, by the file its
	// index line links, and what happened to it. ErrNotFound when the view
	// has no such memory.
	GetProjectMemoryEntry(context.Context, ProjectMemoryOptions, string) (contract.MemoryEntryDetail, error)
}
