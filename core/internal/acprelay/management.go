package acprelay

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// Management is mounted on the operator-only control plane. The client
// listener does not expose any of these actions or other clients' history.
func (r *Relay) Management(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, code, msg string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
	}
	switch req.Method {
	case http.MethodGet:
		if view := req.URL.Query().Get("view"); view == "history" || view == "detail" {
			r.serveHistory(w, req)
			return
		}
	case http.MethodPost:
		var a Action
		reader := json.NewDecoder(http.MaxBytesReader(w, req.Body, 512<<10))
		reader.DisallowUnknownFields()
		if reader.Decode(&a) != nil || reader.Decode(&struct{}{}) != io.EOF {
			fail(400, "invalid_request", "invalid ACP Link action")
			return
		}
		if err := r.Apply(a); err != nil {
			fail(409, "acp_action_failed", err.Error())
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		fail(405, "method_not_allowed", "only GET and POST are allowed")
		return
	}
	_ = json.NewEncoder(w).Encode(r.Snapshot())
}

// Both the desktop operator and the authenticated web console use this view.
func (r *Relay) serveHistory(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	if query.Get("view") == "detail" {
		id := query.Get("turn")
		if !validHandle(id) {
			http.Error(w, `{"error":{"code":"invalid_request","message":"invalid activity ID"}}`, 400)
			return
		}
		d, err := r.detail(req.Context(), id)
		if errors.Is(err, storage.ErrNotFound) {
			http.Error(w, `{"error":{"code":"acp_call_not_found","message":"ACP call not found"}}`, 404)
		} else if err != nil {
			http.Error(w, `{"error":{"code":"acp_history_failed","message":"cannot load ACP call"}}`, 500)
		} else {
			_ = json.NewEncoder(w).Encode(d)
		}
		return
	}
	before, filter := query.Get("before"), query.Get("filter")
	if (before != "" && !validHandle(before)) || (filter != "all" && filter != "failed") {
		http.Error(w, `{"error":{"code":"invalid_request","message":"invalid ACP history cursor or filter"}}`, http.StatusBadRequest)
		return
	}
	page, err := r.activityPage(req.Context(), before, filter == "failed")
	if err != nil {
		http.Error(w, `{"error":{"code":"acp_history_failed","message":"cannot load ACP history"}}`, http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(page)
}
