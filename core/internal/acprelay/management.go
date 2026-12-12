package acprelay

import (
	"encoding/json"
	"io"
	"net/http"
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
