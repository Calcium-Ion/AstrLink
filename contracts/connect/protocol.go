// Package connect defines the versioned wire contract between desktop hosts.
package connect

import "encoding/json"

const (
	ProtocolVersion = 1
	SuiteVersion    = 1
	SigAlgHybrid    = "ed25519+ml-dsa-65"
	KEMAlgHybrid    = "mlkem768-x25519"
)

type Role string

const (
	Primary    Role = "primary"
	Follower   Role = "follower"
	Restricted Role = "restricted"
)

func (r Role) Valid() bool { return r == Primary || r == Follower || r == Restricted }

// SyncScope mirrors core/contract.SyncScope without a dependency on Core.
type SyncScope struct {
	Services    bool `json:"services"`
	Credentials bool `json:"credentials"`
	Policies    bool `json:"policies"`
	Pricing     bool `json:"pricing"`
	Tokens      bool `json:"tokens"`
}

func (s SyncScope) Validate() error {
	if !s.Services && (s.Credentials || s.Pricing) {
		return InvalidFrame
	}
	return nil
}

type ErrorCode string

func (e ErrorCode) Error() string { return string(e) }

const (
	NotAllowed         ErrorCode = "NOT_ALLOWED"
	IdentityChanged    ErrorCode = "IDENTITY_CHANGED"
	Revoked            ErrorCode = "REVOKED"
	StaleGeneration    ErrorCode = "STALE_GENERATION"
	StaleRevision      ErrorCode = "STALE_REVISION"
	Busy               ErrorCode = "BUSY"
	UnsupportedInstall ErrorCode = "UNSUPPORTED_INSTALL"
	VerifyFailed       ErrorCode = "VERIFY_FAILED"
	InvalidFrame       ErrorCode = "INVALID_FRAME"
	RateLimited        ErrorCode = "RATE_LIMITED"
	RelayUnavailable   ErrorCode = "RELAY_UNAVAILABLE"
	RelayRoomTaken     ErrorCode = "RELAY_ROOM_TAKEN"
	Expired            ErrorCode = "EXPIRED"
)

type Method string

const (
	SessionHello      Method = "session.hello"
	StatusGet         Method = "status.get"
	GroupManifestSync Method = "group.manifest.sync"
	GroupRekey        Method = "group.rekey"
	SyncHead          Method = "sync.head"
	SyncPull          Method = "sync.pull"
	SyncPush          Method = "sync.push"
	UpdatePlan        Method = "update.plan"
	UpdateStart       Method = "update.start"
	UpdateStatus      Method = "update.status"
	UpdateCancel      Method = "update.cancel"
	InputRequest      Method = "input.request"
	InputAnswer       Method = "input.answer"
	InputCancel       Method = "input.cancel"
	GroupLeave        Method = "group.leave"
)

// Allowed is the role gate. The receiver must additionally enforce membership,
// self-only leave, manifest signatures and its local update permission.
// GroupManifestSync is a history pull. Only primaries can publish edits.
func (m Method) Allowed(role Role) bool {
	switch m {
	case SessionHello, StatusGet, GroupManifestSync, SyncHead, SyncPull, GroupLeave:
		return role.Valid()
	case InputRequest, InputCancel:
		return role == Primary || role == Follower
	case InputAnswer, GroupRekey, SyncPush, UpdatePlan, UpdateStart, UpdateStatus, UpdateCancel:
		return role == Primary
	}
	return false
}

// Message is the outer RPC frame. Decode the body into the concrete method
// schema with DecodeStrict before dispatch. No arbitrary paths or commands.
type Message struct {
	Version int             `json:"version"`
	Method  Method          `json:"method"`
	Body    json.RawMessage `json:"body"`
}

func (m Message) Validate(size int) error {
	if m.Version != ProtocolVersion || len(m.Body) == 0 || m.Body[0] != '{' {
		return InvalidFrame
	}
	if !m.Method.Allowed(Primary) {
		return NotAllowed
	}
	if size > MaxSyncFrame || size > MaxControlFrame && m.Method != SyncPush && m.Method != SyncPull && m.Method != GroupManifestSync && m.Method != GroupRekey {
		return InvalidFrame
	}
	return nil
}
