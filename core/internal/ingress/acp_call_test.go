package ingress

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/transport"
	"github.com/gorilla/websocket"
)

func TestACPCallLinkIsLocalToRequestRecords(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	h.headers = http.Header{}
	h.headers.Set("User-Agent", "claude-cli/2.1.310 (external, cli)")
	const id = "5c4ae62e8862418f9526bec313b97677c94c1c74d87ebacc"
	task := strings.Repeat("review all files ", 512)
	const proof = "abcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcd"
	h.handler.validACPCall = func(callID, secret string) bool {
		return callID == id && secret == proof
	}
	h.headers.Set(contract.ACPCallIDHeader, id)
	h.headers.Set(contract.ACPCallProofHeader, proof)
	h.handler.forwarder = forwarderFunc(func(w http.ResponseWriter, r *http.Request, target transport.Target) error {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(body, []byte(task)) || bytes.Contains(body, []byte(id)) || bytes.Contains(body, []byte(proof)) || strings.Contains(r.URL.String(), id) {
			t.Fatal("changed upstream prompt or leaked ACP call ID")
		}
		for k, v := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-astrlink-") || strings.Contains(strings.Join(v, ""), id) {
				t.Fatal("ACP metadata in forwarded headers")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, err = io.WriteString(w, anthropicTestReply)
		return err
	})
	body := claudeCodeBody(t, true, "", textMessage("user", task))
	check := func(want string) {
		t.Helper()
		if got := h.serve(body, anthropicTestReply).ACPCallID; got != want {
			t.Fatalf("request linked to %q, want %q", got, want)
		}
	}
	check(id)
	// No fallback for identical conversations or clients.
	h.headers.Del(contract.ACPCallProofHeader)
	check("")
	h.headers.Set(contract.ACPCallProofHeader, id)
	check("")
	h.headers.Set(contract.ACPCallProofHeader, proof)
	h.headers.Add(contract.ACPCallIDHeader, id)
	check("")
	h.headers.Del(contract.ACPCallIDHeader)
	h.headers.Del(contract.ACPCallProofHeader)
	check("")
}

func TestACPWebSocketChecksEachTurn(t *testing.T) {
	id, proof := strings.Repeat("a", 48), strings.Repeat("b", 48)
	upstream := wsUpstream(t, func(conn *websocket.Conn, request *http.Request) {
		if request.Header.Get(contract.ACPCallIDHeader) != "" || request.Header.Get(contract.ACPCallProofHeader) != "" {
			t.Error("local headers reached the WebSocket provider")
		}
		for _, response := range []string{"one", "two"} {
			if _, _, err := conn.ReadMessage(); err != nil {
				t.Error(err)
				return
			}
			_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": response, "status": "completed", "output": []any{}}})
		}
	})
	store := &lockedRecordStore{}
	var checks atomic.Int32
	h := NewWithDependencies(Dependencies{
		Resolver:       candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}},
		RequestRecords: store,
		ValidACPCall:   func(i, p string) bool { return i == id && p == proof && checks.Add(1) == 1 },
	})
	headers := http.Header{}
	headers.Set(contract.ACPCallIDHeader, id)
	headers.Set(contract.ACPCallProofHeader, proof)
	conn := dialResponses(t, h, headers)
	for range 2 {
		sendWS(t, conn, `{"type":"response.create","model":"test","input":"hello"}`)
		if event := readWS(t, conn); event["type"] != "response.completed" {
			t.Fatal(event)
		}
	}
	if rows := store.records(); len(rows) != 2 || rows[0].ACPCallID != id || rows[1].ACPCallID != "" {
		t.Fatalf("unexpected WebSocket associations (%d records, %d checks)", len(rows), checks.Load())
	}
}

func TestACPCodexTurnMetadata(t *testing.T) {
	first := acpHeaders{strings.Repeat("1", 48), strings.Repeat("a", 48)}
	second := acpHeaders{strings.Repeat("2", 48), strings.Repeat("b", 48)}
	metadata := func(tag acpHeaders) string {
		fields := map[string]string{"session_id": "same", "custom": "kept"}
		if tag.id != "" {
			fields[contract.ACPCallIDHeader] = tag.id
			fields[contract.ACPCallProofHeader] = tag.proof
		}
		raw, _ := json.Marshal(fields)
		return string(raw)
	}
	body := func(tag acpHeaders, ws bool) string {
		request := map[string]any{"model": "public-model", "input": "hello AstrLink", "client_metadata": map[string]string{"x-codex-turn-metadata": metadata(tag), "extra": "unchanged"}}
		if ws {
			request["type"] = "response.create"
		}
		raw, _ := json.Marshal(request)
		return string(raw)
	}
	check := func(h http.Header, b []byte) {
		headers, _ := json.Marshal(h)
		for _, secret := range []string{first.id, first.proof, second.id, second.proof, acpMetadataPrefix} {
			if bytes.Contains(headers, []byte(secret)) || bytes.Contains(b, []byte(secret)) {
				t.Error("ACP credentials reached provider")
			}
		}
		for _, keep := range []string{"hello AstrLink", "kept", "unchanged"} {
			if !bytes.Contains(b, []byte(keep)) {
				t.Errorf("lost caller data %q", keep)
			}
		}
	}
	gateway := func(url string, store *lockedRecordStore) *Handler {
		return NewWithDependencies(Dependencies{
			Resolver:       candidateResolver{candidates: []endpoint.Resolved{wsCandidate(url)}},
			RequestRecords: store,
			ValidACPCall:   func(id, proof string) bool { tag := acpHeaders{id, proof}; return tag == first || tag == second },
		})
	}
	t.Run("http", func(t *testing.T) {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			check(r.Header, b)
			if !strings.Contains(r.Header.Get(codexTurnMetadataHeader), "kept") {
				t.Error("lost unrelated Codex headers")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[]}`)
		}))
		defer up.Close()
		store := &lockedRecordStore{}
		h := gateway(up.URL, store)
		for _, tc := range []struct {
			header, body acpHeaders
			want         string
		}{
			{first, first, first.id}, {second, second, second.id}, {first, second, ""},
			{acpHeaders{}, acpHeaders{first.id, second.proof}, ""}, {acpHeaders{}, acpHeaders{}, ""},
		} {
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body(tc.body, false)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(codexTurnMetadataHeader, metadata(tc.header))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			rows := store.records()
			if len(rows) == 0 || rows[len(rows)-1].ACPCallID != tc.want {
				t.Fatal("wrong HTTP association")
			}
		}
	})
	t.Run("reused websocket", func(t *testing.T) {
		up := wsUpstream(t, func(conn *websocket.Conn, r *http.Request) {
			for _, id := range []string{"one", "two", "untagged"} {
				_, b, err := conn.ReadMessage()
				if err != nil {
					t.Error(err)
					return
				}
				check(r.Header, b)
				_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "status": "completed", "output": []any{}}})
			}
		})
		store := &lockedRecordStore{}
		headers := http.Header{}
		headers.Set(codexTurnMetadataHeader, metadata(first))
		conn := dialResponses(t, gateway(up.URL, store), headers)
		for _, tag := range []acpHeaders{first, second, {}} {
			sendWS(t, conn, body(tag, true))
			if event := readWS(t, conn); event["type"] != "response.completed" {
				t.Fatal(event)
			}
		}
		rows := store.records()
		if len(rows) != 3 || rows[0].ACPCallID != first.id || rows[1].ACPCallID != second.id || rows[2].ACPCallID != "" {
			t.Fatal("reused socket inherited another turn's call ID")
		}
	})
}
