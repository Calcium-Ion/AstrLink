package connect

import (
	"encoding/hex"
	"encoding/json"
)

// Signed documents have concrete nested schemas so a body decoder also
// checks field names inside manifests, signatures and migration envelopes.
type Signature struct {
	SuiteVersion   int    `json:"suite_version"`
	SigAlg         string `json:"sig_alg"`
	SignerDeviceID string `json:"signer_device_id"`
	Ed25519Sig     []byte `json:"ed25519_sig"`
	MLDSA65Sig     []byte `json:"mldsa65_sig"`
}

type Member struct {
	Name     string    `json:"name"`
	DeviceID string    `json:"device_id"`
	Identity []byte    `json:"identity_key"`
	KEMAlg   string    `json:"kem_alg"`
	Encap    []byte    `json:"encap_key"`
	Role     Role      `json:"role"`
	Scope    SyncScope `json:"scope"`
}

type Manifest struct {
	GroupID      string    `json:"group_id"`
	Generation   uint64    `json:"generation"`
	SuiteVersion int       `json:"suite_version"`
	KeyGen       uint64    `json:"key_gen"`
	Previous     string    `json:"previous,omitempty"`
	Members      []Member  `json:"members"`
	Revoked      []string  `json:"revoked"`
	Signature    Signature `json:"signature"`
}

type Envelope struct {
	DeviceID string `json:"device_id"`
	Wrapped  []byte `json:"wrapped"`
}

const SyncEncodingGzip = "gzip"

type SyncHeader struct {
	SuiteVersion int    `json:"suite_version"`
	MailboxID    string `json:"mailbox_id"`
	KeyGen       uint64 `json:"key_gen"`
	SyncRevision uint64 `json:"sync_revision"`
	Encoding     string `json:"encoding,omitempty"`
}

type SyncPackage struct {
	Header    SyncHeader `json:"header"`
	Sealed    []byte     `json:"sealed"`
	Signature Signature  `json:"signature"`
}

type SessionHelloRequest struct {
	SuiteVersion   int               `json:"suite_version"`
	Generation     uint64            `json:"generation"`
	KeyGen         uint64            `json:"key_gen"`
	SyncRevision   uint64            `json:"sync_revision"`
	Platform       string            `json:"platform"`
	Arch           string            `json:"arch"`
	Version        string            `json:"version"`
	Channel        Channel           `json:"channel"`
	Capability     InstallCapability `json:"capability"`
	Busy           bool              `json:"busy"`
	ManifestDigest string            `json:"manifest_digest,omitempty"`
}
type SessionHelloResponse SessionHelloRequest

const (
	CapInputV1     = "input_v1"
	CapRoutesV1    = "routes_v1"
	CapPresenceV1  = "presence_v1"
	MaxDirectAddrs = 8
)

type PeerPresence struct {
	DeviceID     string `json:"device_id"`
	SyncRevision uint64 `json:"sync_revision"`
}

type StatusGetRequest struct {
	AcceptsRemoteInput bool     `json:"accepts_remote_input,omitempty"`
	Capabilities       []string `json:"capabilities,omitempty"`
	DirectAddrs        []string `json:"direct_addrs,omitempty"`
	SyncRevision       uint64   `json:"sync_revision,omitempty"`
}

// Preserve the original flat hello encoding for peers without capabilities.
type StatusGetResponse struct {
	SessionHelloRequest
	DirectAddrs        []string       `json:"direct_addrs,omitempty"`
	AcceptsRemoteInput bool           `json:"accepts_remote_input,omitempty"`
	OnlinePeers        []PeerPresence `json:"online_peers,omitempty"`
}

type GroupManifestSyncRequest struct {
	FromGeneration uint64 `json:"from_generation"`
}
type GroupManifestSyncResponse struct {
	FromGeneration uint64     `json:"from_generation"`
	NextGeneration uint64     `json:"next_generation"`
	HasMore        bool       `json:"has_more"`
	Chain          []Manifest `json:"chain"`
}
type GroupRekeyRequest struct {
	Chain     []Manifest `json:"chain,omitempty"`
	Manifest  Manifest   `json:"manifest"`
	Envelopes []Envelope `json:"envelopes"`
	Signature Signature  `json:"signature"`
}
type GroupRekeyResponse struct {
	Generation uint64 `json:"generation"`
}

// Empty requests retain the original head response. New callers explicitly
// request mailbox details and can check status without scheduling a poll.
const (
	MailboxStatus = "status"
	MailboxNotify = "notify"
)

type SyncHeadRequest struct {
	Mailbox string `json:"mailbox,omitempty"`
}
type SyncHeadResponse struct {
	SyncHeader
	BoxEnabled bool   `json:"box_enabled,omitempty"`
	BoxDigest  string `json:"box_digest,omitempty"` // SHA-256 of verified sealed bytes at this revision
}
type SyncPullRequest struct {
	KeyGen       uint64 `json:"key_gen"`
	SyncRevision uint64 `json:"sync_revision"`
}
type SyncPullResponse SyncPackage
type SyncPushRequest SyncPackage
type SyncPushResponse SyncPullRequest

type UpdatePlanRequest struct {
	Channel       Channel `json:"channel"`
	TargetVersion string  `json:"target_version,omitempty"`
}
type UpdatePlanResponse struct {
	TargetVersion string            `json:"target_version"`
	Capability    InstallCapability `json:"capability"`
}
type UpdateStartRequest struct {
	OperationID   string `json:"operation_id"`
	TargetVersion string `json:"target_version"`
}
type UpdateStatusRequest struct {
	OperationID string `json:"operation_id"`
}
type UpdateCancelRequest UpdateStatusRequest
type UpdateStatusResponse struct {
	OperationID string          `json:"operation_id"`
	Status      OperationStatus `json:"status"`
}
type UpdateStartResponse UpdateStatusResponse
type UpdateCancelResponse UpdateStatusResponse

// Leave always targets the authenticated sender.
type GroupLeaveRequest struct{}
type GroupLeaveResponse struct {
	Accepted bool `json:"accepted"`
}

type ErrorResponse struct {
	Version int       `json:"version"`
	Method  Method    `json:"method"`
	Code    ErrorCode `json:"code"`
}

func DecodeError(data []byte) (ErrorResponse, error) {
	var e ErrorResponse
	if len(data) > MaxControlFrame || DecodeStrict(data, &e) != nil || e.Version != ProtocolVersion || !e.Method.Allowed(Primary) {
		return ErrorResponse{}, InvalidFrame
	}
	switch e.Code {
	case NotAllowed, IdentityChanged, Revoked, StaleGeneration, StaleRevision, Busy, UnsupportedInstall, VerifyFailed, InvalidFrame, RateLimited, RelayUnavailable, RelayRoomTaken, Expired:
		return e, nil
	}
	return ErrorResponse{}, InvalidFrame
}

func (m Message) DecodeRequest() (any, error)  { return m.decode(false) }
func (m Message) DecodeResponse() (any, error) { return m.decode(true) }

func (m Message) decode(response bool) (any, error) {
	data, err := CanonicalJSON(m)
	defer clear(data)
	if err != nil {
		return nil, InvalidFrame
	}
	if err := m.Validate(len(data)); err != nil {
		return nil, err
	}
	var req, res interface{ Validate() error }
	switch m.Method {
	case SessionHello:
		req, res = &SessionHelloRequest{}, &SessionHelloResponse{}
	case StatusGet:
		req, res = &StatusGetRequest{}, &StatusGetResponse{}
	case GroupManifestSync:
		req, res = &GroupManifestSyncRequest{}, &GroupManifestSyncResponse{}
	case GroupRekey:
		req, res = &GroupRekeyRequest{}, &GroupRekeyResponse{}
	case SyncHead:
		req, res = &SyncHeadRequest{}, &SyncHeadResponse{}
	case SyncPull:
		req, res = &SyncPullRequest{}, &SyncPullResponse{}
	case SyncPush:
		req, res = &SyncPushRequest{}, &SyncPushResponse{}
	case UpdatePlan:
		req, res = &UpdatePlanRequest{}, &UpdatePlanResponse{}
	case UpdateStart:
		req, res = &UpdateStartRequest{}, &UpdateStartResponse{}
	case UpdateStatus:
		req, res = &UpdateStatusRequest{}, &UpdateStatusResponse{}
	case UpdateCancel:
		req, res = &UpdateCancelRequest{}, &UpdateCancelResponse{}
	case InputRequest:
		req, res = &InputRequestBody{}, &InputAck{}
	case InputAnswer:
		req, res = &InputAnswerBody{}, &InputAck{}
	case InputCancel:
		req, res = &InputCancelBody{}, &InputAck{}
	case GroupLeave:
		req, res = &GroupLeaveRequest{}, &GroupLeaveResponse{}
	default:
		return nil, NotAllowed
	}
	dst := req
	if response {
		dst = res
	}
	if err := DecodeStrict(m.Body, dst); err != nil {
		return nil, err
	}
	if err := dst.Validate(); err != nil {
		if answer, ok := dst.(*InputAnswerBody); ok {
			answer.Manual.Clear()
		}
		return nil, InvalidFrame
	}
	// These fields have meaningful zero values. Distinguish omission and null.
	var required []string
	switch dst.(type) {
	case *SessionHelloRequest, *SessionHelloResponse, *StatusGetResponse:
		required = []string{"busy", "sync_revision"}
	case *GroupManifestSyncResponse:
		required = []string{"has_more"}
	case *GroupLeaveResponse, *InputAck:
		required = []string{"accepted"}
	case *SyncHeadResponse, *SyncPullRequest:
		required = []string{"sync_revision"}
	}
	if len(required) != 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(m.Body, &fields) != nil {
			return nil, InvalidFrame
		}
		for _, name := range required {
			if value := fields[name]; len(value) == 0 || string(value) == "null" {
				return nil, InvalidFrame
			}
		}
	}
	return dst, nil
}

func ValidOperationID(id string) bool {
	if len(id) != 32 {
		return false
	}
	var decoded [16]byte
	_, err := hex.Decode(decoded[:], []byte(id))
	return err == nil && decoded != ([16]byte{}) && hex.EncodeToString(decoded[:]) == id
}
