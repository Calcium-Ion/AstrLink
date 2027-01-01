package controlapi

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
)

const (
	IdleStatusPath        = "/control/v1/idle-status"
	DrainLeasePath        = "/control/v1/drain-lease"
	ReleaseDrainLeasePath = DrainLeasePath + "/release"
)

func (h *Handler) registerHostRoute(path, method string, next http.HandlerFunc) {
	h.mux.HandleFunc(path, h.authenticated(func(w http.ResponseWriter, r *http.Request) {
		// A console session also has RoleOperator. Only the per-start
		// desktop bearer on the local control listener may use host-only routes.
		if h.admission == nil || h.consoleSessions != nil || consoleSessionAuthenticated(r) || LocalSocketAuthenticated(r) {
			writeError(w, http.StatusForbidden, "forbidden", "desktop host required")
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only "+method+" is allowed")
			return
		}
		if method == http.MethodPost && !requireMediaType(w, r) {
			return
		}
		next(w, r)
	}, RoleOperator))
}

func (h *Handler) registerDrainRoutes(tasks func(context.Context) (int, error)) {
	c := drain.Coordinator{Gate: h.admission, Pending: func(ctx context.Context) (int, error) {
		n := h.rawGrants.pendingCount()
		if tasks == nil {
			return n, nil
		}
		queued, err := tasks(ctx)
		return n + queued, err
	}}
	h.registerHostRoute(IdleStatusPath, http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		status, err := c.IdleStatus(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "idle_status_unavailable", "cannot inspect queued work")
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
	h.registerHostRoute(DrainLeasePath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TTL     int64  `json:"ttl_seconds"`
			MinIdle *int64 `json:"min_idle_seconds"`
		}
		if !decodeControlJSON(w, r, &req) {
			return
		}
		if req.TTL < 1 || req.TTL > contract.MaxDrainTTLSeconds || req.MinIdle == nil || *req.MinIdle < contract.MinDrainIdleSeconds || *req.MinIdle > 86400 {
			writeError(w, http.StatusBadRequest, "invalid_duration", "invalid ttl_seconds or min_idle_seconds")
			return
		}
		result, err := c.AcquireDrainLease(r.Context(), time.Duration(req.TTL)*time.Second, time.Duration(*req.MinIdle)*time.Second)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "idle_status_unavailable", "cannot inspect queued work")
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	h.registerHostRoute(ReleaseDrainLeasePath, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req contract.ReleaseDrainRequest
		if !decodeControlJSON(w, r, &req) {
			return
		}
		if req.LeaseID == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "lease_id is required")
			return
		}
		if !c.ReleaseDrainLease(req.LeaseID) {
			writeError(w, http.StatusConflict, "lease_mismatch", "drain lease expired or does not match")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
