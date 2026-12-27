package contract

import "time"

// RequestActivityCall is the span of one root model call. Retries stay inside
// their root's span, so the spans of a session tell when it was busy.
type RequestActivityCall struct {
	SessionID SessionID `json:"session_id"`
	// ParentSessionID is set on a subagent's calls: the conversation that
	// started it.
	ParentSessionID *SessionID `json:"parent_session_id,omitempty"`
	// ClientType is the inbound client; absent on historical records.
	ClientType ClientType `json:"client_type,omitempty"`
	// ClientHost is the orchestrator that launched the client, when known.
	ClientHost ClientHost `json:"client_host,omitempty"`
	// Model is the model the call ran with, as usage counts it: the one the
	// provider served, else a routing redirect's target, else the client's.
	// Absent when none is known.
	Model       string        `json:"model,omitempty"`
	StartedAt   time.Time     `json:"started_at"`
	CompletedAt *time.Time    `json:"completed_at"`
	Status      RequestStatus `json:"status"`
	// Side is set on a call that works for its conversation without moving
	// it on: a helper call such as a title or a check of a tool call, or a
	// summary for a compaction. The conversation's own calls tell what it
	// does; a side call's text is no answer to it.
	Side bool `json:"side,omitempty"`
	// Output is what the call produced, as on its record.
	Output *OutputActivity `json:"output,omitempty"`
	// OutputTokens is what the upstream reported the call generated,
	// reasoning included. Absent while the call runs, when no usage came back,
	// and when the stream stopped before its usage was final.
	OutputTokens int `json:"output_tokens,omitempty"`
	// TotalTokens is the final input and output total for this call, when reported.
	TotalTokens int `json:"total_tokens,omitempty"`
	// ServiceID is the provider of the call's last attempt, FailedServiceID
	// the one that failed before it took the call over, and Rewrites what the
	// gateway changed, in the order it applies them. All three are set once
	// the call has ended.
	ServiceID       *ServiceID       `json:"service_id,omitempty"`
	FailedServiceID *ServiceID       `json:"failed_service_id,omitempty"`
	Rewrites        []GatewayRewrite `json:"rewrites,omitempty"`
}

// RequestActivity lists the model calls that overlap a recent window, for the
// live view of how many conversations run at once and how many tokens the
// models generate. Now is the gateway's clock, so a client charts the window
// against it instead of its own.
type RequestActivity struct {
	Now   time.Time             `json:"now"`
	Calls []RequestActivityCall `json:"calls"`
}
