// Package service coordinates Connect independently of the desktop UI and
// the gateway. Only Bridge is intended for binding to the webview.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

type Updater interface {
	Capability() connect.InstallCapability
	CurrentVersion() string
	Channel() connect.Channel
	Plan(context.Context, connect.UpdatePlanRequest) (connect.UpdatePlanResponse, error)
	RequestRemoteUpdate(context.Context, connect.UpdateStartRequest) (connect.UpdateStartResponse, error)
	Status(string) (connect.UpdateStatusResponse, error)
	Cancel(string) (connect.UpdateCancelResponse, error)
}

type SyncStatus struct {
	Revision             uint64
	PendingChanges       int
	BusyRequests         int
	WebDAVOrS3AutoActive bool
}

// SyncExport mirrors Core's ConnectSyncExport so the host can convert it
// directly, including the original Core revision and canonical document.
type SyncExport struct {
	GroupID        string             `json:"group_id"`
	ExportID       string             `json:"export_id"`
	Revision       int64              `json:"revision"`
	DocumentJSON   json.RawMessage    `json:"document_json"`
	ContentDigest  string             `json:"content_digest"`
	Scope          contract.SyncScope `json:"scope"`
	PendingChanges int                `json:"pending_changes"`
}

func (SyncExport) String() string   { return "[sync export]" }
func (SyncExport) GoString() string { return "[sync export]" }

var ErrStaleApproval = errors.New("sync approval is stale")

type Preview struct {
	ApprovalDigest string `json:"-"`
	contract.ConnectSyncDiffSummary
}

type SyncBridge interface {
	Status(context.Context, string, connect.SyncScope) (SyncStatus, error)
	SetScope(context.Context, string, connect.SyncScope) error
	Export(context.Context, string, connect.SyncScope) (SyncExport, error)
	AckExport(ctx context.Context, export SyncExport) error
	Preview(context.Context, string, connect.SyncScope, json.RawMessage) (Preview, error)
	Apply(ctx context.Context, scope connect.SyncScope, docJSON json.RawMessage, sourceTag, groupID, expectedApprovalDigest string) error
	ResetGroup(ctx context.Context, previousGroupID, groupID string) error
	ClearGroup(context.Context) error
}

type RelayBoxClient interface {
	CloseIdleConnections()
	Head(context.Context, string, string) (relayclient.Metadata, error)
	Get(context.Context, string, string, string) (relayclient.Object, error)
	Put(context.Context, string, string, []byte, relayclient.PutOptions) (string, error)
	Delete(context.Context, string, string, string) error
}

var _ RelayBoxClient = (*relayclient.BoxClient)(nil)

// Vault is the system credential store for service-owned installations.
type Vault interface {
	store.SecretVault
	Delete(string) error
}

// RemoteInputHandler reserves a native slot for a validated, manifest-bound
// view. Only a successful ACK runs present. Cancellation releases the slot
// even if present never runs. Neither phase may block the stream on user input.
type RemoteInputHandler interface {
	ReserveRemoteInput(ctx context.Context, req connect.InputRequestBody, view credentialbroker.BrokerApproval, answer func(connect.InputAnswerBody) error) (present func(), busy bool)
}

type Config struct {
	RemoteInputHandler RemoteInputHandler
	// Supply either an existing store or a private installation directory.
	// Directory installations create their identity lazily on first Enable.
	Directory  string
	DeviceName string
	Vault      Vault
	Store      *store.Store
	// ResetStore is supplied by the owner of an injected store. It must
	// securely forget the pairing and return a fresh ungrouped installation.
	ResetStore func(context.Context) (*store.Store, error)
	Updater    Updater
	Sync       SyncBridge
	RelayURL   string
	Proxy      func(*http.Request) (*url.URL, error)
	Tunnel     *relayclient.TunnelClient
	Box        RelayBoxClient
	// AllowedLAN supplies fixed address grants for a host that manages its
	// own policy. Desktop direct onboarding captures the current NICs once.
	AllowedLAN       []netip.Addr
	LANOnFirstDirect bool
	Interfaces       transport.Interfaces
	Port             uint16
	Tailscale        bool
	Discovery        bool
	Clock            transport.Clock

	// Zero durations select the production schedule.
	StatusInterval  time.Duration
	DirectKeepAlive time.Duration
	BoxPollInterval time.Duration
	SaveDebounce    time.Duration
	RelayRetryBase  time.Duration
	RelayRetryMax   time.Duration
}
