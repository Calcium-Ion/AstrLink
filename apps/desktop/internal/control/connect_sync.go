package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

// ConnectSync is bound to one verified group and is for the desktop host
// only. Do not embed it in API or a web-view binding.
type ConnectSync struct {
	Caller  Caller
	GroupID string
}

const connectSyncPath = "/control/v1/connect-sync/"

var ErrConnectApprovalStale = errors.New("Connect approval is stale")
var ErrConnectExportStale = errors.New("Connect export is stale")

var errConnectResponse = errors.New("invalid Core Connect sync response")
var errConnectRequest = errors.New("invalid Connect sync request")

func (c ConnectSync) Status(ctx context.Context) (contract.ConnectSyncStatus, error) {
	return c.status(ctx, nil)
}

func (c ConnectSync) ScopedStatus(ctx context.Context, scope contract.SyncScope) (contract.ConnectSyncStatus, error) {
	return c.status(ctx, &scope)
}

func (c ConnectSync) status(ctx context.Context, scope *contract.SyncScope) (contract.ConnectSyncStatus, error) {
	var status contract.ConnectSyncStatus
	if !contract.ValidConnectGroupID(c.GroupID) {
		return status, errConnectRequest
	}
	path := connectSyncPath + "status?group_id=" + c.GroupID
	if scope != nil {
		data, err := json.Marshal(scope)
		if err != nil || scope.Validate() != nil {
			return status, errConnectRequest
		}
		path += "&scope=" + url.QueryEscape(string(data))
	}
	res, err := Send(ctx, c.Caller, Request{Method: http.MethodGet, Path: path})
	if err != nil {
		return status, err
	}
	if !requiredFields(res.Body, "group_id", "local_revision", "pending_changes", "last_applied_revision", "last_applied_at", "active_remote_kind", "webdav_or_s3_auto_active") ||
		json.Unmarshal(res.Body, &status) != nil || status.GroupID != c.GroupID || status.LocalRevision < status.LastAppliedRevision || status.PendingChanges < 0 || status.LastAppliedRevision < 0 ||
		(status.LastAppliedRevision == 0) != (status.LastAppliedAt == nil) || status.LastAppliedAt != nil && status.LastAppliedAt.IsZero() {
		return contract.ConnectSyncStatus{}, errConnectResponse
	}
	switch status.ActiveRemoteKind {
	case contract.SyncRemoteWebDAV, contract.SyncRemoteS3:
	case "", contract.SyncRemoteConnect:
		if status.WebDAVOrS3AutoActive {
			return contract.ConnectSyncStatus{}, errConnectResponse
		}
	default:
		return contract.ConnectSyncStatus{}, errConnectResponse
	}
	return status, nil
}

func (c ConnectSync) post(ctx context.Context, operation string, body any, out any) error {
	if !contract.ValidConnectGroupID(c.GroupID) && !(operation == "reset-group" && c.GroupID == "") {
		return errConnectRequest
	}
	res, err := c.Caller.Call(ctx, Request{Method: http.MethodPost, Path: connectSyncPath + operation, Body: body})
	if err != nil {
		return err
	}
	if !res.OK() {
		var failure struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if res.Status == http.StatusConflict && json.Unmarshal(res.Body, &failure) == nil {
			switch {
			case operation == "apply" && failure.Error.Code == "approval_stale":
				return ErrConnectApprovalStale
			case operation == "ack-export" && failure.Error.Code == "export_stale":
				return ErrConnectExportStale
			}
		}
		return errConnectResponse
	}
	if out == nil {
		if res.Status != http.StatusNoContent {
			return errConnectResponse
		}
		return nil
	}
	if res.Status != http.StatusOK || json.Unmarshal(res.Body, out) != nil {
		return errConnectResponse
	}
	switch operation {
	case "export":
		if !requiredFields(res.Body, "scope", "pending_changes") {
			return errConnectResponse
		}
	case "preview", "apply":
		var wire struct {
			Summary json.RawMessage `json:"summary"`
		}
		if json.Unmarshal(res.Body, &wire) != nil || !requiredFields(wire.Summary, "services", "credentials", "policies", "pricing", "tokens", "deletions", "conflicts") {
			return errConnectResponse
		}
	}
	return nil
}

func requiredFields(data []byte, names ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	for _, name := range names {
		field, ok := fields[name]
		if !ok || name != "last_applied_at" && string(field) == "null" {
			return false
		}
	}
	return true
}

func matchesConnectDocument(data []byte, revision int64, digest string) bool {
	var header struct {
		Version   int             `json:"version"`
		DeviceID  string          `json:"device_id"`
		Revision  int64           `json:"revision"`
		Generated time.Time       `json:"generated_at"`
		Entities  json.RawMessage `json:"entities"`
	}
	sum := sha256.Sum256(data)
	return digest == hex.EncodeToString(sum[:]) && revision > 0 && json.Unmarshal(data, &header) == nil &&
		header.Version >= 1 && header.Version <= 3 && header.DeviceID != "" && !header.Generated.IsZero() && header.Revision == revision &&
		len(header.Entities) > 0 && header.Entities[0] == '{'
}

// SetScope updates the Connect destination only on a local device edit.
func (c ConnectSync) SetScope(ctx context.Context, scope contract.SyncScope) error {
	if err := scope.Validate(); err != nil {
		return err
	}
	return c.post(ctx, "scope", contract.ConnectSyncScopeRequest{GroupID: c.GroupID, Scope: scope}, nil)
}

func (c ConnectSync) Export(ctx context.Context, scope contract.SyncScope) (contract.ConnectSyncExport, error) {
	var export contract.ConnectSyncExport
	if err := scope.Validate(); err != nil {
		return export, err
	}
	if err := c.post(ctx, "export", contract.ConnectSyncExportRequest{GroupID: c.GroupID, Scope: scope}, &export); err != nil {
		return contract.ConnectSyncExport{}, err
	}
	if len(export.DocumentJSON) > contract.MaxConnectDocumentBytes {
		return contract.ConnectSyncExport{}, errConnectResponse
	}
	data, err := contract.CanonicalConnectDocument(export.DocumentJSON)
	if err != nil || export.GroupID != c.GroupID || export.ExportID == "" || export.Scope != scope || export.PendingChanges < 0 || !matchesConnectDocument(data, export.Revision, export.ContentDigest) {
		return contract.ConnectSyncExport{}, errConnectResponse
	}
	export.DocumentJSON = data
	return export, nil
}

// AckExport is called only after the relay or peer confirms publication.
// Echo the bytes so intervening local edits are never marked published.
func (c ConnectSync) AckExport(ctx context.Context, export contract.ConnectSyncExport) error {
	data, err := contract.CanonicalConnectDocument(export.DocumentJSON)
	if err != nil || export.GroupID != c.GroupID || export.ExportID == "" || export.Scope.Validate() != nil || !matchesConnectDocument(data, export.Revision, export.ContentDigest) {
		return errConnectRequest
	}
	return c.post(ctx, "ack-export", contract.ConnectSyncAckRequest{GroupID: c.GroupID, ExportID: export.ExportID, Scope: export.Scope, Revision: export.Revision, ContentDigest: export.ContentDigest, DocumentJSON: data}, nil)
}

// ResetGroup changes the Core pin. An empty destination explicitly forgets it.
func (c ConnectSync) ResetGroup(ctx context.Context, previousGroupID string) error {
	if previousGroupID == c.GroupID || previousGroupID != "" && !contract.ValidConnectGroupID(previousGroupID) {
		return errConnectRequest
	}
	return c.post(ctx, "reset-group", contract.ConnectSyncResetRequest{PreviousGroupID: previousGroupID, GroupID: c.GroupID}, nil)
}

// ClearGroup is reserved for explicit recovery when there is no trusted
// previous group ID. Normal transitions always use ResetGroup.
func (c ConnectSync) ClearGroup(ctx context.Context) error {
	if c.GroupID != "" {
		return errConnectRequest
	}
	return c.post(ctx, "reset-group", contract.ConnectSyncClearRequest{Clear: true}, nil)
}

func (c ConnectSync) Preview(ctx context.Context, scope contract.SyncScope, documentJSON []byte) (contract.ConnectSyncPreview, error) {
	var preview contract.ConnectSyncPreview
	data, err := contract.CanonicalConnectDocument(documentJSON)
	if err != nil || scope.Validate() != nil {
		return preview, errConnectRequest
	}
	if err := c.post(ctx, "preview", contract.ConnectSyncPreviewRequest{GroupID: c.GroupID, Scope: scope, DocumentJSON: data}, &preview); err != nil {
		return contract.ConnectSyncPreview{}, err
	}
	if !validConnectDigest(preview.ApprovalDigest) || !validConnectSummary(preview.Summary, preview.Conflicts) {
		return contract.ConnectSyncPreview{}, errConnectResponse
	}
	return preview, nil
}

func (c ConnectSync) Apply(ctx context.Context, req contract.ConnectSyncApplyRequest) (contract.ConnectSyncApplyResult, error) {
	var result contract.ConnectSyncApplyResult
	data, err := contract.CanonicalConnectDocument(req.DocumentJSON)
	if err != nil || req.GroupID != c.GroupID || req.Scope.Validate() != nil || strings.TrimSpace(req.SourceTag) == "" ||
		!matchesConnectDocument(data, req.RemoteRevision, req.ExpectedDigest) ||
		(req.ConfirmationMode || req.ExpectedApprovalDigest != "") && !validConnectDigest(req.ExpectedApprovalDigest) {
		return result, errConnectRequest
	}
	req.DocumentJSON = data
	if err := c.post(ctx, "apply", req, &result); err != nil {
		return contract.ConnectSyncApplyResult{}, err
	}
	if !result.Applied || result.RemoteRevision != req.RemoteRevision || result.LocalRevision < req.RemoteRevision || !validConnectSummary(result.Summary, result.Conflicts) {
		return contract.ConnectSyncApplyResult{}, errConnectResponse
	}
	return result, nil
}

func validConnectDigest(d string) bool {
	if len(d) != 64 || d != strings.ToLower(d) {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil
}

func validConnectSummary(s contract.ConnectSyncDiffSummary, conflicts []contract.SyncConflictNotice) bool {
	for _, item := range conflicts {
		if item.Kind == "" || item.Name == "" || item.Resolution == "" || item.At.IsZero() {
			return false
		}
	}
	return conflicts != nil && s.Conflicts == len(conflicts) && s.Services >= 0 && s.Credentials >= 0 && s.Policies >= 0 && s.Pricing >= 0 && s.Tokens >= 0 && s.Deletions >= 0
}
