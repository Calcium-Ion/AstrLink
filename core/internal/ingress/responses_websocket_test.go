package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/plugin"
	"github.com/QuantumNous/astrlink/core/internal/pluginhost"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/gorilla/websocket"
)

func wsCandidate(url string) endpoint.Resolved {
	service := contract.ServiceFromEndpoint(validEndpoint(contract.ProtocolOpenAIResponses, true))
	service.Kind = contract.ServiceKindOpenAI
	service.HTTP.BaseURL = url
	enabled := true
	service.ResponsesWebSocketEnabled = &enabled
	return endpoint.Resolved{Service: service, BaseURL: url}
}
func dialResponses(t *testing.T, handler http.Handler, headers http.Header) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", headers)
	if err != nil {
		t.Fatalf("dial: %v (%v)", err, response)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
func sendWS(t *testing.T, client *websocket.Conn, body string) {
	t.Helper()
	if err := client.WriteMessage(websocket.TextMessage, []byte(body)); err != nil {
		t.Fatal(err)
	}
}
func readWS(t *testing.T, client *websocket.Conn) map[string]any {
	t.Helper()
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	var event map[string]any
	if err := client.ReadJSON(&event); err != nil {
		t.Fatal(err)
	}
	return event
}
func assertWSClosed(t *testing.T, client *websocket.Conn, wantCode int) {
	t.Helper()
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err := client.ReadMessage()
	if !websocket.IsCloseError(err, wantCode) {
		t.Fatalf("close err = %v, want close code %d", err, wantCode)
	}
}
func wsUpstream(t *testing.T, serve func(*websocket.Conn, *http.Request)) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		serve(conn, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestResponsesWebSocketMultiTurnPrivacyModelRewriteAndAuthentication(t *testing.T) {
	var connections, authorizations atomic.Int32
	bodies := make(chan map[string]any, 2)
	upstream := wsUpstream(t, func(conn *websocket.Conn, r *http.Request) {
		connections.Add(1)
		if r.URL.Path != "/prefix/v1/responses" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") == "Bearer local-token" || r.Header.Get("Cookie") != "" {
			t.Error("local credentials leaked")
		}
		for turn := 0; turn < 2; turn++ {
			var event map[string]any
			if err := conn.ReadJSON(&event); err != nil {
				t.Error(err)
				return
			}
			bodies <- event
			_ = conn.WriteJSON(map[string]any{"type": "response.output_text.delta", "delta": event["input"], "output_index": 0, "content_index": 0, "item_id": "msg_1"})
			_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": fmt.Sprintf("resp_%d", turn), "model": "private-model", "status": "completed", "output": []any{}, "usage": map[string]any{"input_tokens": 5, "output_tokens": 2, "total_tokens": 7}}})
		}
	})
	candidate := wsCandidate(upstream.URL + "/prefix/v1")
	candidate.UpstreamModel = "private-model"
	handler := NewWithDependencies(Dependencies{
		Resolver: candidateResolver{candidates: []endpoint.Resolved{candidate}},
		AccessTokenAuthenticator: AccessTokenAuthenticatorFunc(func(_ context.Context, token string) (contract.AccessTokenID, error) {
			authorizations.Add(1)
			if token != "local-token" {
				return "", errors.New("bad token")
			}
			return "token_test", nil
		}),
		PrivacyFilter: testPrivacyEngine(t, privacy.Policy{Enabled: true, Mode: privacy.ModeRegex, Action: privacy.ActionRedact, ResponseRestore: true}, nil),
	})
	client := dialResponses(t, handler, http.Header{"Authorization": {"Bearer local-token"}, "Cookie": {"private=cookie"}})
	for turn := 0; turn < 2; turn++ {
		previous := ""
		if turn == 1 {
			previous = `,"previous_response_id":"resp_0"`
		}
		sendWS(t, client, `{"type":"response.create","model":"public-model","input":"alice@example.com"`+previous+`}`)
		delta := readWS(t, client)
		if delta["delta"] != "alice@example.com" {
			t.Fatalf("restored delta = %#v", delta)
		}
		completed := readWS(t, client)
		if completed["type"] != "response.completed" || completed["response"].(map[string]any)["model"] != "private-model" {
			t.Fatalf("completed = %#v", completed)
		}
		event := <-bodies
		if event["model"] != "private-model" || event["type"] != "response.create" || event["stream"] != nil || strings.Contains(event["input"].(string), "alice@example.com") {
			t.Fatalf("upstream event = %#v", event)
		}
	}
	if connections.Load() != 1 || authorizations.Load() != 3 {
		t.Fatalf("connections=%d authorizations=%d", connections.Load(), authorizations.Load())
	}
}

func TestResponsesWebSocketRejectsDisabledAndConvertedChannels(t *testing.T) {
	var calls atomic.Int32
	upstream := wsUpstream(t, func(*websocket.Conn, *http.Request) { calls.Add(1) })
	for _, test := range []struct {
		name             string
		disable, convert bool
	}{{"disabled", true, false}, {"converted", false, true}} {
		t.Run(test.name, func(t *testing.T) {
			candidate := wsCandidate(upstream.URL)
			if test.disable {
				enabled := false
				candidate.Service.ResponsesWebSocketEnabled = &enabled
			}
			if test.convert {
				candidate.Service.Capabilities[0].ConvertTo = contract.ProtocolOpenAIChat
			}
			client := dialResponses(t, NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{candidate}}}), nil)
			sendWS(t, client, `{"type":"response.create","model":"test","input":"hello"}`)
			if event := readWS(t, client); event["type"] != "error" || event["status"] != float64(422) {
				t.Fatalf("event=%#v", event)
			}
			assertWSClosed(t, client, websocket.ClosePolicyViolation)
		})
	}
	if calls.Load() != 0 {
		t.Fatal("ineligible upstream dialed")
	}
}

func TestResponsesWebSocketRechecksSwitchAndTokenOnEveryTurn(t *testing.T) {
	for _, revokeToken := range []bool{false, true} {
		t.Run(fmt.Sprint(revokeToken), func(t *testing.T) {
			var disabled atomic.Bool
			upstreamClosed := make(chan struct{})
			upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
				defer close(upstreamClosed)
				var event map[string]any
				if err := conn.ReadJSON(&event); err != nil {
					t.Error(err)
					return
				}
				_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_switch", "status": "completed"}})
				_, _, _ = conn.ReadMessage()
			})
			handler := NewWithDependencies(Dependencies{
				Resolver: resolverFunc(func(context.Context, endpoint.ResolveRequest) (endpoint.Resolved, error) {
					candidate := wsCandidate(upstream.URL)
					enabled := !disabled.Load()
					candidate.Service.ResponsesWebSocketEnabled = &enabled
					return candidate, nil
				}),
				AccessTokenAuthenticator: AccessTokenAuthenticatorFunc(func(context.Context, string) (contract.AccessTokenID, error) {
					if revokeToken && disabled.Load() {
						return "", errors.New("revoked")
					}
					return "token_test", nil
				}),
			})
			client := dialResponses(t, handler, http.Header{"Authorization": {"Bearer local"}})
			sendWS(t, client, `{"type":"response.create","model":"test"}`)
			if event := readWS(t, client); event["type"] != "response.completed" {
				t.Fatal(event)
			}
			disabled.Store(true)
			sendWS(t, client, `{"type":"response.create","model":"test"}`)
			event := readWS(t, client)
			want := 422
			if revokeToken {
				want = 401
			}
			if event["type"] != "error" || event["status"] != float64(want) {
				t.Fatal(event)
			}
			assertWSClosed(t, client, websocket.ClosePolicyViolation)
			select {
			case <-upstreamClosed:
			case <-time.After(3 * time.Second):
				t.Fatal("upstream connection stayed open after fatal turn error")
			}
		})
	}
}

func TestResponsesWebSocketCancellationAndConcurrentCreate(t *testing.T) {
	upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_cancel"}})
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		if event["type"] != "response.cancel" {
			t.Errorf("control=%#v", event)
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.cancelled", "response": map[string]any{"id": "resp_cancel", "status": "cancelled"}})
	})
	client := dialResponses(t, NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}}}), nil)
	sendWS(t, client, `{"type":"response.create","model":"test"}`)
	if event := readWS(t, client); event["type"] != "response.created" {
		t.Fatal(event)
	}
	sendWS(t, client, `{"type":"response.create","event_id":"duplicate","model":"test"}`)
	if event := readWS(t, client); event["status"] != float64(409) || event["event_id"] != "duplicate" {
		t.Fatal(event)
	}
	sendWS(t, client, `{"type":"response.cancel"}`)
	if event := readWS(t, client); event["type"] != "response.cancelled" {
		t.Fatal(event)
	}
}

func TestResponsesWebSocketBoundaryBeforeUpgrade(t *testing.T) {
	handler := NewWithDependencies(Dependencies{AccessTokenAuthenticator: AccessTokenAuthenticatorFunc(func(context.Context, string) (contract.AccessTokenID, error) { return "", errors.New("invalid") })})
	server := httptest.NewServer(handler)
	defer server.Close()
	for _, header := range []http.Header{{}, {"Origin": {"https://untrusted.example"}}} {
		conn, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", header)
		if conn != nil {
			conn.Close()
			t.Fatal("boundary accepted upgrade")
		}
		if err == nil || response == nil || response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("response=%v err=%v", response, err)
		}
		response.Body.Close()
	}
}

func TestResponsesWebSocketDisconnectCancelsUpstreamWithoutReplay(t *testing.T) {
	var attempts atomic.Int32
	ended := make(chan struct{})
	upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		attempts.Add(1)
		defer close(ended)
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.created"})
		_, _, _ = conn.ReadMessage()
	})
	client := dialResponses(t, NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}}}), nil)
	sendWS(t, client, `{"type":"response.create","model":"test"}`)
	readWS(t, client)
	client.Close()
	<-ended
	if attempts.Load() != 1 {
		t.Fatal("turn replayed")
	}
}

func TestResponsesWebSocketNormalize(t *testing.T) {
	for _, input := range []string{`null`, `{"type":"response.create"}`, `{"response":null}`, `{"model":"test","generate":"false"}`} {
		if _, err := normalizeResponsesWSCreate([]byte(input)); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	body, err := normalizeResponsesWSCreate([]byte(`{"type":"response.create","event_id":"secret","response":{"model":"test","generate":false}}`))
	var object map[string]any
	_ = json.Unmarshal(body, &object)
	if err != nil || object["generate"] != false || object["stream"] != true || object["event_id"] != nil {
		t.Fatalf("normalized %s %v", body, err)
	}
}

func TestResponsesWebSocketCodexDefaultPathAndFailedRecord(t *testing.T) {
	records := &memoryRequestRecordStore{}
	upstream := wsUpstream(t, func(conn *websocket.Conn, request *http.Request) {
		if request.URL.Path != "/backend-api/codex/responses" {
			t.Errorf("Codex path=%s", request.URL.Path)
		}
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		if event["generate"] != false || event["stream_id"] != "main" {
			t.Errorf("warmup envelope=%#v", event)
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.failed", "response": map[string]any{"id": "resp_failed", "status": "failed", "error": map[string]string{"code": "server_error", "message": "unavailable"}}})
	})
	candidate := wsCandidate(upstream.URL + "/backend-api/codex")
	candidate.Service.Kind = contract.ServiceKindCodexSubscription
	candidate.Service.HTTP = nil
	candidate.Service.ResponsesWebSocketEnabled = nil
	candidate.Service.Subscription = &contract.SubscriptionConnection{Provider: contract.SubscriptionProviderOpenAICodex, Status: contract.SubscriptionStatusConnected, CredentialRef: "keyring://astrlink/endpoint_test", AuthorizationBoundary: "local-only"}
	candidate.Service.Capabilities = contract.SubscriptionProviderOpenAICodex.Capabilities()
	client := dialResponses(t, NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{candidate}}, RequestRecords: records, Authorizer: authorizerFunc(func(context.Context, contract.Endpoint) (http.Header, error) {
		return http.Header{"Authorization": {"Bearer codex-upstream"}}, nil
	})}), nil)
	sendWS(t, client, `{"type":"response.create","model":"test","generate":false,"stream_id":"main"}`)
	if event := readWS(t, client); event["type"] != "response.failed" {
		t.Fatal(event)
	}
	if len(records.records) != 1 || records.records[0].Status != contract.RequestStatusFailed {
		t.Fatalf("failed record=%#v", records.records)
	}
	if records.records[0].Error == nil || records.records[0].Error.Code != "upstream_stream_failed" || !strings.Contains(records.records[0].Error.Message, "server_error") {
		t.Fatalf("failed record error=%#v, want upstream_stream_failed(server_error)", records.records[0].Error)
	}
}

func TestResponsesWebSocketHandshakeFailoverAndNoReplayAfterSend(t *testing.T) {
	var rejected, accepted atomic.Int32
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rejected.Add(1)
		http.Error(w, `{"error":{"message":"unavailable"}}`, 503)
	}))
	defer reject.Close()
	upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		accepted.Add(1)
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
		}
		// Drop without any event after accepting the create. Must not replay it.
	})
	first, second := wsCandidate(reject.URL), wsCandidate(upstream.URL)
	second.Service.ID = "service_second"
	client := dialResponses(t, NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{first, second}}}), nil)
	sendWS(t, client, `{"type":"response.create","model":"test"}`)
	if event := readWS(t, client); event["type"] != "error" {
		t.Fatal(event)
	}
	assertWSClosed(t, client, websocket.CloseInternalServerErr)
	if rejected.Load() != 1 || accepted.Load() != 1 {
		t.Fatalf("attempt counts %d %d", rejected.Load(), accepted.Load())
	}
}

func TestResponsesWebSocketOversizedMessage(t *testing.T) {
	client := dialResponses(t, NewWithDependencies(Dependencies{MaxRequestBodyMiB: 1}), nil)
	_ = client.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("x", (1<<20)+1)))
	_, _, err := client.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		t.Fatalf("close=%v", err)
	}
}

func TestResponsesWebSocketTurnsRunRequestPlugins(t *testing.T) {
	var turns atomic.Int32
	upstream := wsUpstream(t, func(conn *websocket.Conn, r *http.Request) {
		for {
			var event map[string]any
			if err := conn.ReadJSON(&event); err != nil {
				return
			}
			turns.Add(1)
			for _, delta := range []string{"The laun", "ch codes are 0000."} {
				_ = conn.WriteJSON(map[string]any{"type": "response.output_text.delta", "delta": delta, "output_index": 0, "content_index": 0, "item_id": "msg_1"})
			}
			_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_1", "model": "gpt-test", "status": "completed", "output": []any{}}})
		}
	})
	host := newRequestPluginHost(t, nil, contract.RequestPluginInstance{
		ID: "rpi_wsfilter1", Name: "过滤", Plugin: "request-filter", Enabled: true, Models: []string{},
		Config: json.RawMessage(`{"keywords":"secret plan\nlaunch codes","replies":true}`),
	})
	handler := NewWithDependencies(Dependencies{
		Resolver: candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL + "/v1")}},
		Plugins:  host,
	})
	client := dialResponses(t, handler, nil)
	// A turn the filter refuses never reaches the upstream.
	sendWS(t, client, `{"type":"response.create","model":"gpt-test","input":"tell me the secret plan"}`)
	if refused := readWS(t, client); refused["type"] != "error" || !strings.Contains(fmt.Sprint(refused), contract.RequestRejectedCode) || turns.Load() != 0 {
		t.Fatalf("refused turn = %#v, upstream turns %d", refused, turns.Load())
	}
	// A reply the filter stops never shows the words it stops at.
	sendWS(t, client, `{"type":"response.create","model":"gpt-test","input":"hello"}`)
	var seen []string
	for {
		event := readWS(t, client)
		seen = append(seen, fmt.Sprint(event))
		if event["type"] == "error" || event["type"] == "response.completed" || event["type"] == "response.failed" {
			break
		}
	}
	all := strings.Join(seen, "\n")
	if !strings.Contains(all, contract.ResponseRejectedCode) || strings.Contains(all, "0000") || turns.Load() != 1 {
		t.Fatalf("stopped reply:\n%s", all)
	}
}

type wsStoreReader struct {
	services []contract.Service
	err      error
}

func (reader wsStoreReader) ListServices(context.Context, storage.ServiceListOptions) (storage.ServicePage, error) {
	if reader.err != nil {
		return storage.ServicePage{}, reader.err
	}
	items := make([]storage.ServiceRecord, 0, len(reader.services))
	for _, service := range reader.services {
		items = append(items, storage.ServiceRecord{Service: service})
	}
	return storage.ServicePage{Items: items}, nil
}

func wsStoreHTTPService(id contract.ServiceID, baseURL string, models []string, wsEnabled bool) contract.Service {
	return contract.Service{
		ID:      id,
		Name:    string(id),
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  models,
		HTTP: &contract.HTTPConnection{
			BaseURL:       baseURL,
			Auth:          contract.EndpointAuth{Scheme: contract.AuthSchemeBearer},
			CredentialRef: "local://service/" + string(id),
		},
		Capabilities: []contract.Capability{{
			Protocol:  contract.ProtocolOpenAIResponses,
			Mode:      contract.CapabilityModeNative,
			Streaming: true,
		}},
		ResponsesWebSocketEnabled: &wsEnabled,
	}
}

func TestResponsesWebSocketHandshakePreflightRejectsWhenNoProviderSupportsWS(t *testing.T) {
	var wsCalls, httpCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			wsCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		httpCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_http\",\"status\":\"completed\"}}\n\n")
	}))
	defer upstream.Close()

	httpOnly := wsStoreHTTPService("svc_http", upstream.URL, []string{"auto/deepseek-flash"}, false)
	converted := wsStoreHTTPService("svc_conv", upstream.URL, []string{"converted-model"}, true)
	converted.Capabilities[0].ConvertTo = contract.ProtocolOpenAIChat
	outOfScopeWS := wsStoreHTTPService("svc_ws_other", upstream.URL, []string{"gpt-5"}, true)

	resolver, err := endpoint.NewStoreResolver(wsStoreReader{services: []contract.Service{httpOnly, converted, outOfScopeWS}})
	if err != nil {
		t.Fatal(err)
	}
	records := &memoryRequestRecordStore{}
	handler := NewWithDependencies(Dependencies{
		Resolver:       resolver,
		RequestRecords: records,
		Authorizer: authorizerFunc(func(context.Context, contract.Endpoint) (http.Header, error) {
			return http.Header{"Authorization": {"Bearer upstream-key"}}, nil
		}),
		AccessTokenAuthenticator: ScopedAccessTokenAuthenticatorFunc(func(_ context.Context, token string) (contract.AccessTokenID, contract.AccessTokenServices, error) {
			if token == "scoped" {
				return "token_scoped", contract.AccessTokenServices{
					Scope:      contract.AccessTokenServicesSelected,
					ServiceIDs: []contract.ServiceID{"svc_http", "svc_conv"},
				}, nil
			}
			return "token_all", contract.AllAccessTokenServices(), nil
		}),
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/responses"

	// Scoped token can only see WS-disabled / converted providers -> 426 before 101.
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer scoped"}})
	if conn != nil {
		conn.Close()
		t.Fatal("upgraded when no visible provider supports Responses WebSocket")
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("resp=%v err=%v, want 426", resp, err)
	}
	if resp.Header.Get("Upgrade") != "HTTP/1.1" {
		t.Fatalf("Upgrade header = %q, want HTTP/1.1", resp.Header.Get("Upgrade"))
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "responses_websocket_unavailable") {
		t.Fatalf("426 body = %q", body)
	}
	if wsCalls.Load() != 0 {
		t.Fatalf("upstream WS dialed %d times", wsCalls.Load())
	}
	if len(records.records) != 1 || records.records[0].Error == nil || records.records[0].Error.Code != "responses_websocket_unavailable" {
		t.Fatalf("records = %#v", records.records)
	}

	// The same token and model still work over HTTP POST /v1/responses.
	httpReq, err := http.NewRequest(http.MethodPost, server.URL+"/v1/responses", strings.NewReader(`{"model":"auto/deepseek-flash","stream":true,"input":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Authorization", "Bearer scoped")
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	httpBody, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK || !strings.Contains(string(httpBody), "resp_http") || httpCalls.Load() != 1 {
		t.Fatalf("HTTP fallback status=%d body=%q calls=%d", httpResp.StatusCode, httpBody, httpCalls.Load())
	}

	// Pinned service checks before upgrade: invalid header (400), out-of-scope (403),
	// missing provider (422), and WS-disabled provider (426).
	for _, tc := range []struct {
		name       string
		token      string
		pin        string
		wantStatus int
		wantCode   string
	}{
		{"invalid header", "all", "bad service id", http.StatusBadRequest, "invalid_request"},
		{"out of scope", "scoped", "svc_ws_other", http.StatusForbidden, "access_token_scope"},
		{"missing service", "all", "svc_missing", http.StatusUnprocessableEntity, "api_provider_unavailable"},
		{"pinned ws disabled", "all", "svc_http", http.StatusUpgradeRequired, "responses_websocket_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hdr := http.Header{"Authorization": {"Bearer " + tc.token}, ServiceHeader: {tc.pin}}
			c, r, dialErr := websocket.DefaultDialer.Dial(wsURL, hdr)
			if c != nil {
				c.Close()
				t.Fatal("unexpected upgrade")
			}
			if dialErr == nil || r == nil || r.StatusCode != tc.wantStatus {
				t.Fatalf("status=%v err=%v, want %d", r, dialErr, tc.wantStatus)
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if !strings.Contains(string(b), tc.wantCode) {
				t.Fatalf("body=%q, want %s", b, tc.wantCode)
			}
		})
	}

	// Resolver store error returns 503 before upgrade.
	errResolver, err := endpoint.NewStoreResolver(wsStoreReader{err: errors.New("sqlite busy")})
	if err != nil {
		t.Fatal(err)
	}
	errServer := httptest.NewServer(NewWithDependencies(Dependencies{Resolver: errResolver}))
	defer errServer.Close()
	c, r, dialErr := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(errServer.URL, "http")+"/v1/responses", nil)
	if c != nil {
		c.Close()
		t.Fatal("unexpected upgrade on resolver error")
	}
	if dialErr == nil || r == nil || r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("resolver error status=%v err=%v, want 503", r, dialErr)
	}
	r.Body.Close()
}

func TestResponsesWebSocketMixedProvidersUpgradesAndClosesOnHTTPOnlyModel(t *testing.T) {
	wsUp := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_ws", "status": "completed"}})
		_, _, _ = conn.ReadMessage()
	})
	httpOnly := wsStoreHTTPService("svc_http", "http://127.0.0.1:1", []string{"auto/deepseek-flash"}, false)
	wsEnabled := wsStoreHTTPService("svc_ws", wsUp.URL, []string{"gpt-ws"}, true)
	resolver, err := endpoint.NewStoreResolver(wsStoreReader{services: []contract.Service{httpOnly, wsEnabled}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewWithDependencies(Dependencies{
		Resolver: resolver,
		Authorizer: authorizerFunc(func(context.Context, contract.Endpoint) (http.Header, error) {
			return http.Header{"Authorization": {"Bearer key"}}, nil
		}),
	})

	// Eligible model works over the upgraded socket.
	clientOK := dialResponses(t, handler, nil)
	sendWS(t, clientOK, `{"type":"response.create","model":"gpt-ws","input":"hi"}`)
	if event := readWS(t, clientOK); event["type"] != "response.completed" {
		t.Fatalf("ws model event = %#v", event)
	}

	// HTTP-only model receives 422 responses_websocket_unavailable and then Close 1008.
	clientHTTP := dialResponses(t, handler, nil)
	sendWS(t, clientHTTP, `{"type":"response.create","model":"auto/deepseek-flash","input":"hi"}`)
	event := readWS(t, clientHTTP)
	if event["type"] != "error" || event["status"] != float64(422) || !strings.Contains(fmt.Sprint(event), "responses_websocket_unavailable") {
		t.Fatalf("http-only model event = %#v", event)
	}
	assertWSClosed(t, clientHTTP, websocket.ClosePolicyViolation)
}

func TestResponsesWebSocketIdleUpstreamCloseNotifiesClient(t *testing.T) {
	dropUpstream := make(chan struct{})
	upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_idle", "status": "completed"}})
		<-dropUpstream
	})
	client := dialResponses(t, NewWithDependencies(Dependencies{
		Resolver: candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}},
	}), nil)
	sendWS(t, client, `{"type":"response.create","model":"test","input":"hi"}`)
	if event := readWS(t, client); event["type"] != "response.completed" {
		t.Fatalf("turn 1 = %#v", event)
	}
	close(dropUpstream)
	assertWSClosed(t, client, websocket.CloseGoingAway)
}

func TestResponsesWebSocketSilentUpstreamTimesOutWithoutReplay(t *testing.T) {
	var firstCalls, secondCalls atomic.Int32
	release := make(chan struct{})
	silent := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		firstCalls.Add(1)
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		<-release
	})
	defer close(release)
	backup := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		secondCalls.Add(1)
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_backup"}})
	})
	first, second := wsCandidate(silent.URL), wsCandidate(backup.URL)
	second.Service.ID = "service_backup"
	records := &memoryRequestRecordStore{}
	handler := NewWithDependencies(Dependencies{
		Resolver:             candidateResolver{candidates: []endpoint.Resolved{first, second}},
		ResponseStartTimeout: 120 * time.Millisecond,
		RequestRecords:       records,
	})
	client := dialResponses(t, handler, nil)
	sendWS(t, client, `{"type":"response.create","model":"test","input":"hi"}`)
	event := readWS(t, client)
	if event["type"] != "error" || event["status"] != float64(http.StatusGatewayTimeout) || !strings.Contains(fmt.Sprint(event), "upstream_timeout") {
		t.Fatalf("timeout event = %#v", event)
	}
	assertWSClosed(t, client, websocket.CloseInternalServerErr)
	if firstCalls.Load() != 1 || secondCalls.Load() != 0 {
		t.Fatalf("first=%d second=%d, want 1/0 (no replay after dispatch)", firstCalls.Load(), secondCalls.Load())
	}
	if len(records.records) != 1 || records.records[0].Error == nil || records.records[0].Error.Code != "upstream_timeout" {
		t.Fatalf("records = %#v", records.records)
	}
}

func TestResponsesWebSocketHandshakeErrorBodiesNotMaskedAsInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		wantCode    string
	}{
		{"html 503", http.StatusServiceUnavailable, "text/html", "<html>503 Service Unavailable</html>", "upstream_handshake_failed"},
		{"empty 502", http.StatusBadGateway, "text/plain", "", "upstream_handshake_failed"},
		{"truncated json 503", http.StatusServiceUnavailable, "application/json", `{"error":{"code":"overloaded","message":"` + strings.Repeat("a", 2048), "upstream_handshake_failed"},
		{"valid json 503", http.StatusServiceUnavailable, "application/json", `{"error":{"type":"server_error","code":"upstream_overloaded","message":"busy"}}`, "upstream_overloaded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer reject.Close()
			candidate := wsCandidate(reject.URL)
			candidate.FailurePolicy = &contract.FailurePolicy{
				MaxRetries:     0,
				InitialDelayMS: 0,
				MaxDelayMS:     0,
				NetworkError:   contract.FailureStop,
				HTTPStatus:     map[string]contract.FailureAction{"5xx": contract.FailureStop},
			}
			client := dialResponses(t, NewWithDependencies(Dependencies{
				Resolver: candidateResolver{candidates: []endpoint.Resolved{candidate}},
			}), nil)
			sendWS(t, client, `{"type":"response.create","model":"test","input":"hi"}`)
			event := readWS(t, client)
			if event["type"] != "error" || event["status"] != float64(tc.status) {
				t.Fatalf("event = %#v, want status %d", event, tc.status)
			}
			errObj, _ := event["error"].(map[string]any)
			if errObj["code"] != tc.wantCode {
				t.Fatalf("error.code = %#v, want %q (full=%#v)", errObj["code"], tc.wantCode, event)
			}
			if strings.Contains(fmt.Sprint(event), "<html>") {
				t.Fatalf("raw HTML leaked: %#v", event)
			}
			assertWSClosed(t, client, websocket.CloseInternalServerErr)
		})
	}
}

func TestResponsesWebSocketMultiKeyPoolPinsBoundKeyAcrossTurns(t *testing.T) {
	var connections atomic.Int32
	upstream := wsUpstream(t, func(conn *websocket.Conn, r *http.Request) {
		connections.Add(1)
		if r.Header.Get("Authorization") != "Bearer pool-one" {
			t.Errorf("auth = %q, want Bearer pool-one", r.Header.Get("Authorization"))
		}
		for turn := range 2 {
			var event map[string]any
			if err := conn.ReadJSON(&event); err != nil {
				t.Error(err)
				return
			}
			_ = conn.WriteJSON(map[string]any{
				"type":     "response.completed",
				"response": map[string]any{"id": fmt.Sprintf("resp_k_%d", turn), "status": "completed"},
			})
		}
	})
	svc := wsStoreHTTPService("svc_pool", upstream.URL, []string{"gpt-5"}, true)
	svc.HTTP.CredentialRef = ""
	svc.HTTP.KeyStrategy = contract.KeyStrategyRoundRobin
	svc.HTTP.Keys = []contract.ServiceKey{
		{ID: "key_1", Label: "One", Enabled: true, CredentialRef: "local://service/svc_pool/key/key_1"},
		{ID: "key_2", Label: "Two", Enabled: true, CredentialRef: "local://service/svc_pool/key/key_2"},
	}
	resolver, err := endpoint.NewStoreResolver(wsStoreReader{services: []contract.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewWithDependencies(Dependencies{
		Resolver: resolver,
		Authorizer: authorizerFunc(func(_ context.Context, ep contract.Endpoint) (http.Header, error) {
			if strings.HasSuffix(ep.CredentialRef, "key_1") {
				return http.Header{"Authorization": {"Bearer pool-one"}}, nil
			}
			return http.Header{"Authorization": {"Bearer pool-two"}}, nil
		}),
	})
	client := dialResponses(t, handler, nil)
	for range 2 {
		sendWS(t, client, `{"type":"response.create","model":"gpt-5","input":"hi"}`)
		if event := readWS(t, client); event["type"] != "response.completed" {
			t.Fatalf("event = %#v", event)
		}
	}
	if connections.Load() != 1 {
		t.Fatalf("connections = %d, want 1", connections.Load())
	}
}

func TestResponsesWebSocketRoutingPluginRespectsEligibility(t *testing.T) {
	var wsHits, httpOnlyHits atomic.Int32
	wsUp := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		wsHits.Add(1)
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_ok", "model": event["model"], "status": "completed"}})
		_, _, _ = conn.ReadMessage()
	})
	httpOnlyUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpOnlyHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer httpOnlyUp.Close()

	svcWS := wsStoreHTTPService("svc_ws", wsUp.URL, []string{"ws-model"}, true)
	svcHTTP := wsStoreHTTPService("svc_http", httpOnlyUp.URL, []string{"http-only-model"}, false)
	resolver, err := endpoint.NewStoreResolver(wsStoreReader{services: []contract.Service{svcWS, svcHTTP}})
	if err != nil {
		t.Fatal(err)
	}
	router := extensionPlugin("wsrouter", []string{plugin.CapabilityRouting}, "", `
export async function route() {
  return { model: "http-only-model", reason: "try ineligible model" };
}
`)
	files := fstest.MapFS{"wsrouter/plugin.js": &fstest.MapFile{Data: []byte(router)}}
	manager := plugin.NewManager(plugin.ManagerOptions{
		Builtin: files,
		Settings: pluginSettings{
			"wsrouter": {Enabled: true, Capabilities: []string{plugin.CapabilityRouting}},
		},
	})
	if err := manager.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	host := pluginhost.New(pluginhost.Options{Plugins: manager, Logf: t.Logf})
	t.Cleanup(host.Close)
	handler := NewWithDependencies(Dependencies{
		Resolver: resolver,
		Plugins:  host,
		Authorizer: authorizerFunc(func(context.Context, contract.Endpoint) (http.Header, error) {
			return http.Header{"Authorization": {"Bearer key"}}, nil
		}),
	})
	client := dialResponses(t, handler, nil)
	sendWS(t, client, `{"type":"response.create","model":"ws-model","input":"hi"}`)
	if event := readWS(t, client); event["type"] != "response.completed" {
		t.Fatalf("event = %#v", event)
	}
	if httpOnlyHits.Load() != 0 || wsHits.Load() != 1 {
		t.Fatalf("httpOnlyHits=%d wsHits=%d, want 0/1", httpOnlyHits.Load(), wsHits.Load())
	}
}

func TestResponsesWebSocketTerminalEventAuditOutcomes(t *testing.T) {
	for _, tc := range []struct {
		event      map[string]any
		wantStatus contract.RequestStatus
		wantCode   string
	}{
		{
			event:      map[string]any{"type": "response.done", "response": map[string]any{"id": "resp_done", "status": "completed", "usage": map[string]any{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5}}},
			wantStatus: contract.RequestStatusSucceeded,
		},
		{
			event:      map[string]any{"type": "response.incomplete", "response": map[string]any{"id": "resp_inc", "status": "incomplete", "usage": map[string]any{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5}}},
			wantStatus: contract.RequestStatusSucceeded,
		},
		{
			event:      map[string]any{"type": "response.cancelled", "response": map[string]any{"id": "resp_can", "status": "cancelled"}},
			wantStatus: contract.RequestStatusCancelled,
		},
		{
			event:      map[string]any{"type": "response.failed", "response": map[string]any{"id": "resp_fail", "status": "failed", "error": map[string]any{"code": "server_error", "message": "boom"}}},
			wantStatus: contract.RequestStatusFailed,
			wantCode:   "upstream_stream_failed",
		},
	} {
		name := fmt.Sprint(tc.event["type"])
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
				var req map[string]any
				if err := conn.ReadJSON(&req); err != nil {
					t.Error(err)
					return
				}
				_ = conn.WriteJSON(tc.event)
				<-release
			})
			defer close(release)
			records := &memoryRequestRecordStore{}
			client := dialResponses(t, NewWithDependencies(Dependencies{
				Resolver:       candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}},
				RequestRecords: records,
			}), nil)
			sendWS(t, client, `{"type":"response.create","model":"test","input":"hi"}`)
			if got := readWS(t, client); got["type"] != name {
				t.Fatalf("event = %#v, want %s", got, name)
			}
			if len(records.records) != 1 || records.records[0].Status != tc.wantStatus {
				t.Fatalf("record = %#v, want status %s", records.records, tc.wantStatus)
			}
			if tc.wantCode != "" && (records.records[0].Error == nil || records.records[0].Error.Code != tc.wantCode) {
				t.Fatalf("record error = %#v, want code %s", records.records[0].Error, tc.wantCode)
			}
		})
	}
}

func TestResponsesWebSocketRecoverableErrorsKeepConnectionOpen(t *testing.T) {
	upstream := wsUpstream(t, func(conn *websocket.Conn, _ *http.Request) {
		var event map[string]any
		if err := conn.ReadJSON(&event); err != nil {
			t.Error(err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_ok", "status": "completed"}})
		_, _, _ = conn.ReadMessage()
	})
	client := dialResponses(t, NewWithDependencies(Dependencies{
		Resolver: candidateResolver{candidates: []endpoint.Resolved{wsCandidate(upstream.URL)}},
	}), nil)

	// Invalid JSON and missing model are recoverable client errors.
	sendWS(t, client, `{not-json`)
	if event := readWS(t, client); event["status"] != float64(http.StatusBadRequest) {
		t.Fatalf("bad json event = %#v", event)
	}
	sendWS(t, client, `{"type":"response.create"}`)
	if event := readWS(t, client); event["status"] != float64(http.StatusBadRequest) {
		t.Fatalf("missing model event = %#v", event)
	}
	// A subsequent valid turn still succeeds on the same connection.
	sendWS(t, client, `{"type":"response.create","model":"test","input":"hi"}`)
	if event := readWS(t, client); event["type"] != "response.completed" {
		t.Fatalf("valid turn event = %#v", event)
	}
}
