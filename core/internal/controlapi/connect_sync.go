package controlapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	syncengine "github.com/QuantumNous/astrlink/core/internal/sync"
)

const (
	ConnectSyncStatusPath  = "/control/v1/connect-sync/status"
	ConnectSyncScopePath   = "/control/v1/connect-sync/scope"
	ConnectSyncExportPath  = "/control/v1/connect-sync/export"
	ConnectSyncAckPath     = "/control/v1/connect-sync/ack-export"
	ConnectSyncResetPath   = "/control/v1/connect-sync/reset-group"
	ConnectSyncPreviewPath = "/control/v1/connect-sync/preview"
	ConnectSyncApplyPath   = "/control/v1/connect-sync/apply"
)

type ConnectSyncManager interface {
	ConnectSyncStatusForScope(context.Context, string, *contract.SyncScope) (contract.ConnectSyncStatus, error)
	SetConnectSyncScope(context.Context, string, contract.SyncScope) error
	ExportForConnect(context.Context, string, contract.SyncScope) (contract.ConnectSyncExport, error)
	AckExportForConnect(context.Context, contract.ConnectSyncAckRequest) error
	ResetConnectSyncGroup(context.Context, contract.ConnectSyncResetRequest) error
	ClearConnectSyncGroup(context.Context) error
	PreviewConnectDocument(context.Context, string, contract.SyncScope, []byte) (contract.ConnectSyncPreview, error)
	ApplyConnectDocument(context.Context, contract.ConnectSyncApplyRequest) (contract.ConnectSyncApplyResult, error)
}

func (h *Handler) registerConnectSyncRoutes(manager ConnectSyncManager) {
	register := func(path, method string, handle http.HandlerFunc) {
		h.registerHostRoute(path, method, func(w http.ResponseWriter, r *http.Request) {
			if manager == nil {
				writeError(w, 503, "sync_unavailable", "Connect sync is unavailable")
				return
			}
			handle(w, r)
		})
	}
	register(ConnectSyncStatusPath, http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["group_id"]
		if len(ids) != 1 || !contract.ValidConnectGroupID(ids[0]) {
			writeError(w, 400, "invalid_request", "a Connect group ID is required")
			return
		}
		var scope *contract.SyncScope
		if values, ok := r.URL.Query()["scope"]; ok {
			decoder := json.NewDecoder(strings.NewReader(values[0]))
			decoder.DisallowUnknownFields()
			if len(values) != 1 || decoder.Decode(&scope) != nil || scope == nil || scope.Validate() != nil || ensureControlJSONEOF(decoder) != nil {
				writeError(w, 400, "invalid_request", "invalid Connect sync scope")
				return
			}
		}
		status, err := manager.ConnectSyncStatusForScope(r.Context(), ids[0], scope)
		writeConnectResult(w, status, err)
	})
	type scopeRequest struct {
		GroupID string              `json:"group_id"`
		Scope   *contract.SyncScope `json:"scope"`
	}
	register(ConnectSyncScopePath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req scopeRequest
		if !decodeConnectRequest(w, r, &req, &req.Scope, nil) {
			return
		}
		writeConnectResult(w, nil, manager.SetConnectSyncScope(r.Context(), req.GroupID, *req.Scope))
	})
	register(ConnectSyncExportPath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req scopeRequest
		if !decodeConnectRequest(w, r, &req, &req.Scope, nil) {
			return
		}
		export, err := manager.ExportForConnect(r.Context(), req.GroupID, *req.Scope)
		writeConnectResult(w, export, err)
	})
	register(ConnectSyncAckPath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			contract.ConnectSyncAckRequest
			Scope *contract.SyncScope `json:"scope"`
		}
		if !decodeConnectRequest(w, r, &req, &req.Scope, &req.DocumentJSON) {
			return
		}
		req.ConnectSyncAckRequest.Scope = *req.Scope
		writeConnectResult(w, nil, manager.AckExportForConnect(r.Context(), req.ConnectSyncAckRequest))
	})
	register(ConnectSyncResetPath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		// The two wire forms are disjoint. Even a null ID must not be
		// interpreted as confirmation to clear the current pin.
		var req map[string]json.RawMessage
		if !decodeConnectRequest(w, r, &req, nil, nil) {
			return
		}
		if len(req) == 1 && string(req["clear"]) == "true" {
			writeConnectResult(w, nil, manager.ClearConnectSyncGroup(r.Context()))
			return
		}
		var previous, next *string
		if len(req) != 2 || json.Unmarshal(req["previous_group_id"], &previous) != nil ||
			json.Unmarshal(req["group_id"], &next) != nil || previous == nil || next == nil {
			writeError(w, 400, "invalid_request", "provide both group IDs or clear=true alone")
			return
		}
		writeConnectResult(w, nil, manager.ResetConnectSyncGroup(r.Context(), contract.ConnectSyncResetRequest{PreviousGroupID: *previous, GroupID: *next}))
	})
	register(ConnectSyncPreviewPath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			GroupID      string              `json:"group_id"`
			Scope        *contract.SyncScope `json:"scope"`
			DocumentJSON json.RawMessage     `json:"document_json"`
		}
		if !decodeConnectRequest(w, r, &req, &req.Scope, &req.DocumentJSON) {
			return
		}
		preview, err := manager.PreviewConnectDocument(r.Context(), req.GroupID, *req.Scope, req.DocumentJSON)
		writeConnectResult(w, preview, err)
	})
	register(ConnectSyncApplyPath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			contract.ConnectSyncApplyRequest
			Scope *contract.SyncScope `json:"scope"`
		}
		if !decodeConnectRequest(w, r, &req, &req.Scope, &req.DocumentJSON) {
			return
		}
		req.ConnectSyncApplyRequest.Scope = *req.Scope
		result, err := manager.ApplyConnectDocument(r.Context(), req.ConnectSyncApplyRequest)
		if err == nil && result.Summary.Policies > 0 && h.policyChanged != nil && h.policyStore != nil {
			if record, err := h.policyStore.GetPolicy(r.Context(), contract.DefaultPrivacyPolicyID); err == nil {
				h.policyChanged(record.Policy)
			}
		}
		writeConnectResult(w, result, err)
	})
}

// The plaintext document may be larger than an ordinary settings request.
// Require explicit scope, including when all groups have been disabled.
func decodeConnectRequest(w http.ResponseWriter, r *http.Request, out any, scope **contract.SyncScope, document *json.RawMessage) bool {
	limit := int64(contract.MaxConnectDocumentBytes)
	if document != nil {
		limit = contract.MaxConnectEnvelopeBytes
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || ensureControlJSONEOF(decoder) != nil ||
		document != nil && len(*document) > contract.MaxConnectDocumentBytes ||
		scope != nil && (*scope == nil || (*scope).Validate() != nil) {
		writeError(w, 400, "invalid_request", "invalid Connect sync request or scope")
		return false
	}
	return true
}

// Never echo a document, secret, entity decoder error or storage detail.
func writeConnectResult(w http.ResponseWriter, result any, err error) {
	switch {
	case err == nil && result == nil:
		w.WriteHeader(http.StatusNoContent)
	case err == nil:
		writeJSON(w, 200, result)
	case errors.Is(err, syncengine.ErrDraining):
		writeDraining(w)
	case errors.Is(err, syncengine.ErrConnectGroup):
		writeError(w, 409, "group_mismatch", "Connect group changed or requires an explicit reset")
	case errors.Is(err, syncengine.ErrApprovalStale):
		writeError(w, 409, "approval_stale", "Connect merge changed, refresh the preview")
	case errors.Is(err, syncengine.ErrExportStale):
		writeError(w, 409, "export_stale", "Connect publication does not match the pending export")
	case errors.Is(err, syncengine.ErrConnectDigest):
		writeError(w, 409, "document_mismatch", "Connect document does not match the approved digest or revision")
	case errors.Is(err, storage.ErrInvalidArgument):
		writeError(w, 400, "invalid_request", "invalid Connect sync document")
	case errors.Is(err, storage.ErrConflict):
		writeError(w, 409, "conflict", "Connect sync conflicts with local state")
	default:
		writeError(w, 500, "sync_failed", "Connect sync failed")
	}
}
