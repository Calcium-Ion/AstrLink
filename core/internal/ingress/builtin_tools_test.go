package ingress

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/builtintools"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

func TestBuiltinToolTestOwnsOneFinishedRecord(t *testing.T) {
	for _, outcome := range []string{"success", "missing-tool", "cancelled", "rate-limited"} {
		for _, auditEnabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/audit=%v", outcome, auditEnabled), func(t *testing.T) {
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					if outcome == "cancelled" {
						<-r.Context().Done()
						return
					}
					// Longer than the former desktop control deadline.
					if outcome == "success" {
						time.Sleep(2100 * time.Millisecond)
					}
					output := []any{builtinMessage("done")}
					if outcome == "success" {
						output = append(output, builtintools.Object{"id": "ws_test", "type": "web_search_call", "status": "completed", "action": builtintools.Object{"type": "search", "query": "OpenAI", "sources": []any{}}})
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if outcome == "rate-limited" {
						_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"private provider context\"}}\n\n")
						return
					}
					_, _ = fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", builtintools.Text(builtintools.Object{"type": "response.completed", "response": builtintools.Object{"id": "resp_test", "status": "completed", "model": "main", "output": output}}))
				}))
				defer upstream.Close()
				candidate := wsCandidate(upstream.URL)
				store := newRedirectSettingsStore()
				handler := NewWithDependencies(Dependencies{
					Resolver:       candidateResolver{candidates: []endpoint.Resolved{candidate}},
					RequestRecords: store,
					AuditSettings: &memoryAuditSettings{settings: contract.AuditSettings{
						RequestBodyEnabled: auditEnabled, ResponseContentEnabled: auditEnabled, HTTPMetaEnabled: auditEnabled,
						RequestBodyMaxBytes: 64 << 10, ResponseContentMaxBytes: 64 << 10,
						MetadataRetentionDays: 30, ContentRetentionDays: 7,
					}},
					AuditBlobs: &memoryAuditBlobs{},
				})
				ctx := context.Background()
				if outcome == "cancelled" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
					defer cancel()
				}
				_, err := handler.TestBuiltinTool(ctx, "web_search", contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: candidate.Service.ID, Model: "main"})
				if (err == nil) != (outcome == "success") {
					t.Fatal(err)
				}
				if outcome == "rate-limited" && (!strings.Contains(err.Error(), "rate_limit_exceeded") || strings.Contains(err.Error(), "private provider context")) {
					t.Fatal("upstream error code was lost or private context exposed", err)
				}
				records := store.snapshot()
				if len(records) != 1 || calls.Load() != 1 {
					t.Fatalf("records=%d upstream calls=%d", len(records), calls.Load())
				}
				if records[0].CompletedAt == nil || records[0].Status == contract.RequestStatusPending {
					t.Fatal("test record left pending", records[0])
				}
				if records[0].ServiceID == nil || *records[0].ServiceID != candidate.Service.ID {
					t.Fatalf("test record provider = %v, want %s", records[0].ServiceID, candidate.Service.ID)
				}
				want := contract.RequestStatusSucceeded
				if outcome == "missing-tool" || outcome == "rate-limited" {
					want = contract.RequestStatusFailed
				}
				if outcome == "cancelled" {
					want = contract.RequestStatusCancelled
				}
				if records[0].Status != want {
					t.Fatal(records[0].Status, want)
				}
			})
		}
	}

}

func TestBuiltinToolsGatewayHTTPAndWebSocket(t *testing.T) {
	for _, stream := range []string{"http", "sse", "websocket"} {
		t.Run(stream, func(t *testing.T) {
			var mainCalls, nativeCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Error("tool path attempted upstream websocket")
					w.WriteHeader(400)
					return
				}
				for name, values := range r.Header {
					if strings.Contains(strings.ToLower(name), "astrlink") || strings.Contains(strings.ToLower(strings.Join(values, " ")), "astrlink") {
						t.Error("gateway identity escaped", name)
					}
				}
				var body builtintools.Object
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid body")
					return
				}
				var output []any
				if body["model"] == "search" {
					nativeCalls.Add(1)
					if builtintools.Map(builtintools.Array(body["tools"])[0])["type"] != "web_search" {
						t.Error("native tool got rewritten recursively")
					}
					output = []any{builtintools.Object{"type": "web_search_call", "id": "ws_native", "status": "completed", "action": builtintools.Object{"type": "search", "query": "fact", "sources": []any{builtintools.Object{"type": "url", "url": "https://example.com"}}}}, builtinMessage("The fact is 42.")}
				} else {
					call := mainCalls.Add(1)
					history := builtintools.Text(body["input"])
					if stream == "http" && call == 3 {
						if !strings.Contains(history, `"title":"https://example.com"`) ||
							strings.Contains(history, "ws_tool_") || strings.Contains(history, "The fact is 42.") {
							t.Errorf("unexpected history after restart: %s", history)
						}
					}
					if strings.Contains(history, "function_call_output") {
						output = []any{builtinMessage("[Example](https://example.com) says 42.")}
					} else {
						if len(builtintools.Array(body["tools"])) == 0 {
							t.Error("missing historical search output")
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						tool := builtintools.Map(builtintools.Array(body["tools"])[0])
						if tool["type"] != "function" {
							t.Error("main model received unsupported hosted tool")
						}
						output = []any{builtintools.Object{"type": "function_call", "id": "fc_main", "name": tool["name"], "call_id": "call_main", "arguments": `{"action":"search","query":"fact"}`, "status": "completed"}}
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				response := builtintools.Object{"id": builtintools.ID("resp_"), "object": "response", "model": body["model"], "status": "completed", "output": output,
					"usage": builtintools.Object{"input_tokens": 4, "output_tokens": 2, "total_tokens": 6,
						"input_tokens_details":  builtintools.Object{"cached_tokens": 2, "cache_write_tokens": 1, "cache_write_tokens_details": builtintools.Object{"ttl_12h_tokens": 1}, "audio_tokens": 0},
						"output_tokens_details": builtintools.Object{"reasoning_tokens": 1}}}
				_, _ = fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", builtintools.Text(builtintools.Object{"type": "response.completed", "response": response}))
			}))
			defer upstream.Close()
			main := wsCandidate(upstream.URL)
			main.Service.ID = "service_main"
			main.Service.Models = []string{"main"}
			main.Service.ResponsesWebSocketEnabled = nil
			native := wsCandidate(upstream.URL)
			native.Service.ID = "service_search"
			native.Service.Models = []string{"search"}
			store := newRedirectSettingsStore()
			store.settings.BuiltinTools = &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: "service_search", Model: "search"}}
			deps := Dependencies{Resolver: candidateResolver{candidates: []endpoint.Resolved{main, native}}, RequestRecords: store}
			handler := NewWithDependencies(deps)
			input := builtintools.Object{"model": "main", "input": "Find a fact", "tools": []any{builtintools.Object{"type": "web_search"}}, "stream": stream != "http"}
			var previous string
			if stream == "websocket" {
				client := dialResponses(t, handler, nil)
				for turn := 0; turn < 2; turn++ {
					input["type"] = "response.create"
					if previous != "" {
						input["previous_response_id"] = previous
						input["input"] = "Explain"
					}
					sendWS(t, client, builtintools.Text(input))
					for {
						event := readWS(t, client)
						if event["type"] == "error" || event["type"] == "response.failed" {
							t.Fatal(event)
						}
						if event["type"] == "response.completed" {
							if !strings.Contains(builtintools.Text(event["response"]), `"title":"Example"`) {
								t.Fatal("missing citation title", event)
							}
							previous = builtintools.String(builtintools.Map(event["response"])["id"])
							break
						}
					}
				}
			} else {
				w := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(builtintools.Text(input)))
				request.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(w, request)
				if w.Code != 200 || !strings.Contains(w.Body.String(), "web_search_call") || strings.Contains(w.Body.String(), `"name":"tool_`) {
					t.Fatal(w.Code, w.Body.String())
				}
				for _, detail := range []string{`"input_tokens":8`, `"cached_tokens":4`, `"cache_write_tokens":2`, `"ttl_12h_tokens":2`, `"reasoning_tokens":2`, `"audio_tokens":0`} {
					if !strings.Contains(w.Body.String(), detail) {
						t.Fatalf("client response lacks two main rounds' %s", detail)
					}
				}
				if !strings.Contains(w.Body.String(), `"title":"Example"`) || strings.Contains(w.Body.String(), `"title":null`) {
					t.Fatal("invalid citation title", w.Body.String())
				}
				if stream == "sse" && strings.Count(w.Body.String(), "event: response.completed\n") != 1 {
					t.Fatal(w.Body.String())
				}
				if stream == "http" {
					replaySearchAfterRestart(t, w.Body.Bytes(), deps)
				}
			}
			want := int32(2)
			if stream == "websocket" || stream == "http" {
				want = 3
			}
			if mainCalls.Load() != want || nativeCalls.Load() != 1 {
				t.Fatal(mainCalls.Load(), nativeCalls.Load())
			}
			records := store.snapshot()
			modelCalls := map[contract.RequestID]bool{}
			for _, record := range records {
				if record.ServiceID != nil && *record.ServiceID == main.Service.ID {
					modelCalls[record.ID] = true
				}
			}
			for _, record := range records {
				if record.ServiceID == nil && record.Status == contract.RequestStatusSucceeded &&
					(record.RoutingDecision == nil || !modelCalls[record.RoutingDecision.ResultRequestID]) {
					t.Fatalf("missing main model record for successful tool turn %s", record.ID)
				}
			}
		})
	}
}

func replaySearchAfterRestart(t *testing.T, response []byte, deps Dependencies) {
	t.Helper()
	var first struct {
		ID     string
		Output []json.RawMessage
	}
	if err := json.Unmarshal(response, &first); err != nil || len(first.Output) != 2 {
		t.Fatalf("invalid search response: %s", response)
	}
	// Replay the public search and an answer emitted by an older core. The
	// second gateway has neither the private tool cache nor a search backend.
	oldAnswer := bytes.Replace(first.Output[1], []byte(`"title":"Example"`), []byte(`"title":null`), 1)
	if bytes.Equal(oldAnswer, first.Output[1]) || !bytes.Contains(first.Output[0], []byte("ws_tool_")) {
		t.Fatal("missing public search or answer citation")
	}
	deps.RequestRecords = nil
	restarted := NewWithDependencies(deps)
	post := func(body builtintools.Object) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(builtintools.Text(body)))
		request.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		restarted.ServeHTTP(w, request)
		return w
	}
	w := post(builtintools.Object{"model": "main", "previous_response_id": first.ID, "input": "Explain"})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"tool_state_unavailable"`) {
		t.Fatalf("reference-only continuation after restart: HTTP %d, %s", w.Code, w.Body.String())
	}
	input := []any{
		builtintools.Object{"role": "user", "content": "Find a fact"},
		first.Output[0], json.RawMessage(oldAnswer),
		builtintools.Object{"role": "user", "content": "Explain"},
	}
	w = post(builtintools.Object{"model": "main", "input": input})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"title":"Example"`) {
		t.Fatalf("replay after restart: HTTP %d, %s", w.Code, w.Body.String())
	}
}

func TestReplayedWebSearchCitationTitles(t *testing.T) {
	const input = `{"model":"main","input":[
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"见 [参考](https://example.com)。","annotations":[
			{"type":"url_citation","url":"https://example.com","title":null,"start_index":2,"end_index":27},
			{"type":"url_citation","url":"https://example.com/b"},
			{"type":"url_citation","url":"https://example.com/c","title":42},
			{"type":"url_citation","url":"https://example.com/other","title":"Other"},
			{"type":"file_citation","title":null,"file_id":"file_a"}]}]},
		{"role":"user","content":"继续"}],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","default":{"type":"url_citation","url":"https://example.com","title":null}}}]}`
	want := strings.NewReplacer(
		`"title":null,"start_index"`, `"title":"https://example.com","start_index"`,
		`"url":"https://example.com/b"}`, `"url":"https://example.com/b","title":"https://example.com/b"}`,
		`"title":42`, `"title":"https://example.com/c"`,
	).Replace(input)
	for _, tc := range []struct {
		path     string
		protocol contract.ProtocolID
		wireType string
	}{
		{"/v1/responses", contract.ProtocolOpenAIResponses, "url_citation"},
		{"/v1/responses", contract.ProtocolOpenAIResponses, `url\u005fcitation`},
		{"/v1/responses/compact", contract.ProtocolOpenAIResponsesCompact, `url\u005fcitation`},
	} {
		t.Run(tc.path+"/"+tc.wireType, func(t *testing.T) {
			requestBody := strings.ReplaceAll(input, "url_citation", tc.wireType)
			want := strings.ReplaceAll(want, "url_citation", tc.wireType)
			var calls int
			handler := NewWithDependencies(Dependencies{
				Resolver: candidateResolver{candidates: []endpoint.Resolved{{Endpoint: validEndpoint(tc.protocol, false)}}},
				Forwarder: transport.New(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != want {
						t.Errorf("forwarded replay = %s, error = %v, want %s", body, err, want)
						return jsonResponse(400, `{"error":{"code":"invalid_type"}}`), nil
					}
					return jsonResponse(200, `{"id":"resp_ok","status":"completed","output":[]}`), nil
				})),
			})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(requestBody)))
			if w.Code != http.StatusOK || calls != 1 {
				t.Fatalf("replay returned HTTP %d after %d calls: %s", w.Code, calls, w.Body.String())
			}
		})
	}
}

// A rejected turn is answered as without the tool, so the client sees the
// reason and does not retry a request that cannot pass.
func TestBuiltinToolsPassARejectedTurnThrough(t *testing.T) {
	const problem = `{"type":"error","error":{"type":"invalid_request_error","message":"input_schema does not support oneOf, allOf, or anyOf at the top level"}}`
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, problem)
	}))
	defer upstream.Close()
	main := wsCandidate(upstream.URL)
	main.Service.ID = "service_main"
	main.Service.Models = []string{"main"}
	main.Service.ResponsesWebSocketEnabled = nil
	for _, check := range []struct {
		name       string
		candidates []endpoint.Resolved
		calls      int32
	}{
		{"provider rejects", []endpoint.Resolved{main}, 1},
		{"no provider", nil, 0},
	} {
		for _, stream := range []bool{false, true} {
			answer := func(tool bool) (*httptest.ResponseRecorder, []contract.RequestRecord) {
				store := newRedirectSettingsStore()
				store.settings.BuiltinTools = &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Enabled: tool, Backend: "upstream", ServiceID: "service_search", Model: "search"}}
				handler := NewWithDependencies(Dependencies{Resolver: candidateResolver{candidates: check.candidates}, RequestRecords: store})
				input := builtintools.Object{"model": "main", "input": "Find a fact", "tools": []any{builtintools.Object{"type": "web_search"}}, "stream": stream}
				w := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(builtintools.Text(input)))
				request.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(w, request)
				return w, store.records.records
			}
			// The tool's model call always streams, which AstrLink's own
			// messages can mention; the code is the same.
			code := func(w *httptest.ResponseRecorder) string {
				var body struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				_ = json.Unmarshal(w.Body.Bytes(), &body)
				return body.Error.Code
			}
			calls.Store(0)
			native, nativeRecords := answer(false)
			w, records := answer(true)
			if w.Code < 400 || w.Code != native.Code || code(w) != code(native) || w.Header().Get("Content-Type") != native.Header().Get("Content-Type") ||
				(check.calls > 0 && w.Body.String() != problem) || calls.Load() != 2*check.calls {
				t.Fatal(check.name, stream, w.Code, w.Body.String(), native.Code, native.Body.String(), calls.Load())
			}
			// The client's record and its model call's both end as the
			// call would have without the tool.
			if len(nativeRecords) != 1 || len(records) != 2 {
				t.Fatal(check.name, stream, nativeRecords, records)
			}
			want := nativeRecords[0]
			var delegated int
			for _, record := range records {
				if decision := record.RoutingDecision; decision != nil && decision.ResultRequestID != "" {
					delegated++
					if decision.ResultRequestID == record.ID || (decision.ResultRequestID != records[0].ID && decision.ResultRequestID != records[1].ID) {
						t.Fatal("rejected turn did not reference its model call", decision)
					}
				}
				if record.Status != want.Status || record.HTTPStatus == nil || *record.HTTPStatus != w.Code ||
					record.Error == nil || want.Error == nil || record.Error.Code != want.Error.Code || record.Error.Category != want.Error.Category ||
					(check.calls > 0 && record.Error.Message != want.Error.Message) {
					t.Fatalf("%s stream=%v record %+v error %+v, want %+v", check.name, stream, record, record.Error, want.Error)
				}
			}
			if delegated != 1 {
				t.Fatalf("got %d wrappers for one rejected model call", delegated)
			}
			if check.calls > 0 && (!strings.Contains(want.Error.Message, "input_schema does not support") || records[0].Error.Upstream == nil || records[1].Error.Upstream == nil) {
				t.Fatal(check.name, want.Error)
			}
		}
	}
}

func builtinMessage(text string) builtintools.Object {
	return builtintools.Object{"type": "message", "id": builtintools.ID("msg_"), "role": "assistant", "status": "completed", "content": []any{builtintools.Object{"type": "output_text", "text": text, "annotations": []any{}}}}
}

func TestBuiltinCancelledTurnReferencesItsModelCall(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := newRedirectSettingsStore()
	candidate := wsCandidate("https://example.invalid")
	store.settings.BuiltinTools = &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: candidate.Service.ID, Model: "main"}}
	handler := NewWithDependencies(Dependencies{
		Resolver: candidateResolver{candidates: []endpoint.Resolved{candidate}}, RequestRecords: store,
		Forwarder: transport.New(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cancel()
			return nil, r.Context().Err()
		})),
	})
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"main","input":"hello","tools":[{"type":"web_search"}]}`))
	handler.ServeHTTP(httptest.NewRecorder(), r)
	records := store.snapshot()
	if len(records) != 2 {
		t.Fatalf("recorded %d calls", len(records))
	}
	var modelID, delegatedID contract.RequestID
	for _, record := range records {
		if record.Status != contract.RequestStatusCancelled {
			t.Fatalf("record %s ended as %s", record.ID, record.Status)
		}
		if record.ServiceID != nil {
			modelID = record.ID
		} else if record.RoutingDecision != nil {
			delegatedID = record.RoutingDecision.ResultRequestID
		}
	}
	if modelID == "" || delegatedID != modelID {
		t.Fatalf("model=%s result=%s", modelID, delegatedID)
	}
}

func TestBuiltinToolsDisabledPreservesBody(t *testing.T) {
	store := newRedirectSettingsStore()
	store.settings.BuiltinTools = &contract.BuiltinTools{}
	input := `{"model":"main","input":"Hello","tools":[{"type":"web_search"}],"custom":"keep"}`
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(input))
	handler := NewWithDependencies(Dependencies{})
	if handler.tryBuiltinTools(httptest.NewRecorder(), request, Request{Protocol: contract.ProtocolOpenAIResponses}, store.settings) {
		t.Fatal("disabled tool intercepted")
	}
	var value builtintools.Object
	if json.NewDecoder(request.Body).Decode(&value) != nil || value["custom"] != "keep" {
		t.Fatal("disabled body changed")
	}
}

func TestBuiltinToolCaptureFailure(t *testing.T) {
	c := &builtinCapture{header: make(http.Header)}
	c.header.Set("Content-Type", "text/event-stream")
	_, err := c.Write([]byte("event: response.failed\ndata: {\"type\":\"response.failed\"}\n\n"))
	if err == nil {
		t.Fatal("failed stream accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewWithDependencies(Dependencies{}).builtinModel(ctx, httptest.NewRequest(http.MethodPost, "/v1/responses", nil), builtintools.Object{"model": "main", "input": "a"}, nil); err == nil {
		t.Fatal("cancelled model call succeeded")
	}
}

// codexBackendStream answers the way the Codex backend streams: items arrive
// one by one and the completed response carries no output. The stream goes
// out without the text/event-stream type, and compressed whenever the request
// accepts gzip.
func codexBackendStream(w http.ResponseWriter, r *http.Request, items ...builtintools.Object) {
	w.Header()["Content-Type"] = nil
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		zipped := gzip.NewWriter(w)
		defer zipped.Close()
		out = zipped
	}
	write := func(event builtintools.Object) {
		_, _ = fmt.Fprintf(out, "event: %s\ndata: %s\n\n", event["type"], builtintools.Text(event))
	}
	write(builtintools.Object{"type": "response.created", "response": builtintools.Object{"id": "resp_codex", "status": "in_progress", "output": []any{}}})
	for index, item := range items {
		write(builtintools.Object{"type": "response.output_item.done", "output_index": index, "item": item})
	}
	write(builtintools.Object{"type": "response.completed", "response": builtintools.Object{"id": "resp_codex", "status": "completed", "output": []any{}, "usage": builtintools.Object{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5}}})
}

// noisyTestImage is a PNG whose stream event spans several reads.
func noisyTestImage(t *testing.T) string {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, 192, 192))
	random := rand.New(rand.NewPCG(1, 2))
	for index := range canvas.Pix {
		canvas.Pix[index] = byte(random.Uint32())
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

// The image tool mapped to a Codex subscription reads that backend's stream,
// for an Images API request and for a Responses request with the hosted tool.
func TestBuiltinImageToolReadsTheCodexBackendStream(t *testing.T) {
	picture := noisyTestImage(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body builtintools.Object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		tools := builtintools.Array(body["tools"])
		if len(tools) != 1 {
			t.Errorf("tools = %v", body["tools"])
			return
		}
		tool := builtintools.Map(tools[0])
		switch {
		case tool["type"] == "image_generation":
			codexBackendStream(w, r, builtintools.Object{"id": "ig_codex", "type": "image_generation_call", "status": "completed", "result": picture, "output_format": "png"})
		case strings.Contains(builtintools.Text(body["input"]), "function_call_output"):
			codexBackendStream(w, r, builtinMessage("Here is the fox."))
		default:
			codexBackendStream(w, r, builtintools.Object{"id": "fc_codex", "type": "function_call", "status": "completed", "name": tool["name"], "call_id": "call_codex", "arguments": `{"prompt":"a red fox"}`})
		}
	}))
	defer server.Close()
	store := newRedirectSettingsStore()
	store.settings.BuiltinTools = &contract.BuiltinTools{ImageGeneration: contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: "service_codex", Model: "gpt-6-astra"}}
	handler := NewWithDependencies(Dependencies{
		Resolver:       codexToolResolver{candidateResolver{candidates: []endpoint.Resolved{codexVersionCandidate(server.URL + "/backend-api/codex")}}},
		Authorizer:     endpoint.NewServiceAuthorizer(nil, codingPlanCredentials{}, accountauth.CodexIdentityPolicy{}),
		RequestRecords: store,
	})
	for _, test := range []struct{ path, body string }{
		{"/v1/images/generations", `{"model":"gpt-image-2","prompt":"a red fox"}`},
		{"/v1/responses", `{"model":"gpt-6-astra","input":"Draw a red fox","stream":true,"tools":[{"type":"image_generation"}]}`},
	} {
		t.Run(test.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			// Go clients such as New API ask for gzip on their own.
			request.Header.Set("Accept-Encoding", "gzip")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			answer := response.Body.String()
			if response.Code != http.StatusOK || !strings.Contains(answer, picture) || strings.Contains(answer, "response.failed") {
				t.Fatalf("status = %d, image returned = %v, body starts %.300s", response.Code, strings.Contains(answer, picture), answer)
			}
		})
	}
	for _, record := range store.snapshot() {
		if record.Status != contract.RequestStatusSucceeded {
			t.Fatalf("%s record = %s", record.InputProtocol, record.Status)
		}
	}
}

type serviceImagesResolver struct {
	candidateResolver
	service endpoint.Resolved
}

func (resolver serviceImagesResolver) ResolveService(_ context.Context, id contract.ServiceID) (endpoint.Resolved, error) {
	if id != resolver.service.Service.ID {
		return endpoint.Resolved{}, endpoint.ErrNoEndpoint
	}
	return resolver.service, nil
}

func TestBuiltinServiceImagesCallsOnlyTheSelectedProvider(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nimage"))
	for _, test := range []struct {
		name    string
		kind    contract.ServiceKind
		service contract.ServiceID
		wantErr string
	}{
		{name: "provider", kind: contract.ServiceKindNewAPI, service: "endpoint_test"},
		{name: "unknown provider", kind: contract.ServiceKindNewAPI, service: "endpoint_other", wantErr: "unavailable or disabled"},
		{name: "no images API", kind: contract.ServiceKindAnthropic, service: "endpoint_test", wantErr: "does not offer"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			service := contract.ServiceFromEndpoint(validEndpoint(contract.ProtocolOpenAIResponses, false))
			service.Kind = test.kind
			service.HTTP.BaseURL = "https://images.example/v1"
			forwarder := transport.New(roundTripFunc(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				if request.Method != http.MethodPost || request.URL.String() != "https://images.example/v1/images/generations" {
					t.Errorf("upstream request = %s %s", request.Method, request.URL)
				}
				if request.Header.Get("Authorization") != "Bearer provider-secret" {
					t.Errorf("upstream Authorization = %q", request.Header.Get("Authorization"))
				}
				for name, values := range request.Header {
					if strings.Contains(strings.ToLower(name+strings.Join(values, " ")), "astrlink") {
						t.Errorf("upstream header identifies the gateway: %s: %v", name, values)
					}
				}
				if request.Header.Get("User-Agent") != "" {
					t.Errorf("upstream User-Agent = %q", request.Header.Get("User-Agent"))
				}
				var body builtintools.Object
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body["model"] != "gpt-image-1" || builtintools.String(body["prompt"]) == "" {
					t.Errorf("upstream body = %v (%v)", body, err)
				}
				return &http.Response{
					StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(builtintools.Text(builtintools.Object{"data": []any{builtintools.Object{"b64_json": png}}}))),
				}, nil
			}))
			store := newRedirectSettingsStore()
			handler := NewWithDependencies(Dependencies{
				Resolver: serviceImagesResolver{service: endpoint.Resolved{Service: service, BaseURL: service.HTTP.BaseURL}},
				Authorizer: authorizerFunc(func(context.Context, contract.Endpoint) (http.Header, error) {
					return http.Header{"Authorization": {"Bearer provider-secret"}}, nil
				}),
				Forwarder:      forwarder,
				RequestRecords: store,
			})
			result, err := handler.TestBuiltinTool(context.Background(), "image_generation", contract.BuiltinTool{
				Enabled: true, Backend: "service_images", ServiceID: test.service, Model: "gpt-image-1",
			})
			records := store.snapshot()
			// The record names the tested provider whether or not it answered.
			if len(records) != 1 || records[0].ServiceID == nil || *records[0].ServiceID != test.service {
				t.Fatalf("records = %+v, want one naming %s", records, test.service)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || calls.Load() != 0 {
					t.Fatalf("err=%v upstream calls=%d", err, calls.Load())
				}
				return
			}
			if err != nil || result["result_count"] != 1 || calls.Load() != 1 {
				t.Fatalf("result=%v err=%v upstream calls=%d", result, err, calls.Load())
			}
			if len(records) != 1 || records[0].Status != contract.RequestStatusSucceeded {
				t.Fatalf("records = %+v", records)
			}
			var summaries []string
			for _, event := range records[0].Events {
				summaries = append(summaries, event.Summary)
			}
			if !strings.Contains(strings.Join(summaries, "\n"), "image_generation · service_images") {
				t.Fatalf("record events do not name the provider Images path: %q", summaries)
			}
		})
	}
}
