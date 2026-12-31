package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

// CoreSyncAdapter creates a scoped client per call. The group comes from the
// verified manifest or the original export, never from the WebView.
type CoreSyncAdapter struct{ caller control.Caller }

func NewCoreSyncAdapter(caller control.Caller) *CoreSyncAdapter {
	return &CoreSyncAdapter{caller: caller}
}

var _ SyncBridge = (*CoreSyncAdapter)(nil)

func (a *CoreSyncAdapter) client(groupID string) control.ConnectSync {
	return control.ConnectSync{Caller: a.caller, GroupID: groupID}
}

func (a *CoreSyncAdapter) Status(ctx context.Context, groupID string, scope connect.SyncScope) (SyncStatus, error) {
	v, err := a.client(groupID).ScopedStatus(ctx, contract.SyncScope(scope))
	if err != nil {
		return SyncStatus{}, err
	}
	idle, _ := (control.Drain{Caller: a.caller}).IdleStatus(ctx)
	return SyncStatus{Revision: uint64(v.LocalRevision), PendingChanges: v.PendingChanges,
		BusyRequests: idle.InFlight, WebDAVOrS3AutoActive: v.WebDAVOrS3AutoActive}, nil
}

func (a *CoreSyncAdapter) SetScope(ctx context.Context, groupID string, scope connect.SyncScope) error {
	return a.client(groupID).SetScope(ctx, contract.SyncScope(scope))
}

func (a *CoreSyncAdapter) Export(ctx context.Context, groupID string, scope connect.SyncScope) (SyncExport, error) {
	v, err := a.client(groupID).Export(ctx, contract.SyncScope(scope))
	return SyncExport(v), err
}

func (a *CoreSyncAdapter) AckExport(ctx context.Context, export SyncExport) error {
	err := a.client(export.GroupID).AckExport(ctx, contract.ConnectSyncExport(export))
	if errors.Is(err, control.ErrConnectExportStale) {
		return connect.StaleRevision
	}
	return err
}

func (a *CoreSyncAdapter) Preview(ctx context.Context, groupID string, scope connect.SyncScope, doc json.RawMessage) (Preview, error) {
	v, err := a.client(groupID).Preview(ctx, contract.SyncScope(scope), doc)
	if err != nil {
		return Preview{}, err
	}
	return Preview{ApprovalDigest: v.ApprovalDigest, ConnectSyncDiffSummary: v.Summary}, nil
}

func (a *CoreSyncAdapter) Apply(ctx context.Context, scope connect.SyncScope, doc json.RawMessage, sourceTag, groupID, approval string) error {
	// Mailbox revisions reset on rekey. Core's revision is inside the
	// authenticated document and can advance independently.
	var header struct {
		Revision int64 `json:"revision"`
	}
	data, err := contract.CanonicalConnectDocument(doc)
	defer clear(data)
	if err != nil || json.Unmarshal(data, &header) != nil || header.Revision < 1 {
		return connect.InvalidFrame
	}
	digest := sha256.Sum256(data)
	_, err = a.client(groupID).Apply(ctx, contract.ConnectSyncApplyRequest{
		GroupID: groupID, Scope: contract.SyncScope(scope), DocumentJSON: data, SourceTag: sourceTag,
		RemoteRevision: header.Revision, ExpectedDigest: hex.EncodeToString(digest[:]),
		ExpectedApprovalDigest: approval, ConfirmationMode: approval != "",
	})
	if errors.Is(err, control.ErrConnectApprovalStale) {
		return ErrStaleApproval
	}
	return err
}

func (a *CoreSyncAdapter) ClearGroup(ctx context.Context) error {
	return a.client("").ClearGroup(ctx)
}

func (a *CoreSyncAdapter) ResetGroup(ctx context.Context, previousGroupID, groupID string) error {
	return a.client(groupID).ResetGroup(ctx, previousGroupID)
}
