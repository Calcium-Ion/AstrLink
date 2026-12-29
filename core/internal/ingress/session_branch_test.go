package ingress

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func assertBranch(t *testing.T, source, branch contract.RequestRecord) {
	t.Helper()
	assertNewSession(t, source, branch)
	if branch.BranchFromSessionID == nil || *branch.BranchFromSessionID != *source.SessionID || branch.ParentSessionID != nil {
		t.Fatalf("branch source = %v, parent = %v, want source %s", branch.BranchFromSessionID, branch.ParentSessionID, *source.SessionID)
	}
	assertTurn(t, branch, 1)
}

func TestRewindKeepsClientSessionWithoutReplayedHistory(t *testing.T) {
	for _, tc := range []struct {
		protocol                          contract.ProtocolID
		path, client, header, body, reply string
	}{
		{contract.ProtocolGoogleGenerateContent, "/v1beta/models/gemini-2.5-pro:generateContent", "pi/1.5.0", "X-Session-Id",
			`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}]}`},
		{contract.ProtocolOpenAIChat, "/v1/chat/completions", "pi/1.5.0", "Session_id",
			`{"model":"public-alias","messages":[{"role":"user","content":"hello"}]}`, chatTestReply},
		{contract.ProtocolAnthropicMessages, "/v1/messages", "pi/1.5.0", "Session-Id",
			`{"model":"public-alias","messages":[{"role":"user","content":"hello"}]}`, anthropicTestReply},
		{contract.ProtocolAnthropicMessages, "/v1/messages", "claude-cli/2.1.310", "X-Claude-Code-Session-Id",
			`{"model":"public-alias","messages":[{"role":"user","content":"hello"}]}`, anthropicTestReply},
	} {
		t.Run(tc.header, func(t *testing.T) {
			h := newSessionHarness(t, tc.protocol, tc.path, sessionHarnessOptions{
				auditBlobs: &memoryAuditBlobs{},
				tokens:     map[string]contract.AccessTokenID{"astr_a": "token_a", "astr_b": "token_b"},
			})
			h.token = "astr_a"
			h.headers = http.Header{}
			h.headers.Set("User-Agent", tc.client)
			h.headers.Set(tc.header, claudeCodeTestSession)
			first := h.serve(tc.body, tc.reply)
			h.token = "astr_b"
			assertNewSession(t, first, h.serve(tc.body, tc.reply))
			h.token = "astr_a"
			edited := h.serve(strings.Replace(tc.body, "hello", "changed", 1), tc.reply)
			assertSameSession(t, first, edited)
			assertLinkedVia(t, edited, contract.SessionCursorExplicit)
			h.headers.Del(tc.header)
			unrelated := h.serve(tc.body, tc.reply)
			assertNewSession(t, first, unrelated)
			if edited.BranchFromSessionID != nil || unrelated.BranchFromSessionID != nil {
				t.Fatal("an edit or a repeated prompt created a branch")
			}
		})
	}
}

func TestCodexTurnMetadataNamesThreadAndFork(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{
		tokens: map[string]contract.AccessTokenID{"astr_alpha": "token_alpha", "astr_beta": "token_beta"},
	})
	h.headers = http.Header{}
	h.token = "astr_alpha"
	h.headers.Set("Session-Id", "shared-root")
	h.headers.Set(codexTurnMetadataHeader, `{"thread_id":"original"}`)
	main := h.serve(codexBody(t, "shared", textMessage("user", "hello")), codexTestReply)
	h.headers.Set(codexTurnMetadataHeader, `{"thread_id":"rewound","forked_from_thread_id":"original"}`)
	fork := h.serve(codexBody(t, "shared", textMessage("user", "changed")), codexTestReply)
	assertBranch(t, main, fork)
	h.headers.Del(codexTurnMetadataHeader)
	next := h.serve(`{"model":"public-alias","client_metadata":{"thread_id":"rewound"},"input":"next"}`, codexTestReply)
	assertSameSession(t, fork, next)
	h.headers.Set(codexTurnMetadataHeader, `{"thread_id":"original"}`)
	embedded := h.serve(`{"model":"public-alias","client_metadata":{"x-codex-turn-metadata":"{\"thread_id\":\"nested\",\"forked_from_thread_id\":\"rewound\"}"},"input":"edited again"}`, codexTestReply)
	assertBranch(t, fork, embedded)
	h.headers.Set(codexTurnMetadataHeader, `{"thread_id":"sub","parent_thread_id":"rewound","forked_from_thread_id":"original"}`)
	sub := h.serve(codexBody(t, "shared", textMessage("user", "help")), codexTestReply)
	assertParent(t, sub, fork)
	if sub.BranchFromSessionID != nil {
		t.Fatal("a subagent was recorded as a fork")
	}
	h.headers.Del(codexTurnMetadataHeader)
	h.token = "astr_beta"
	other := h.serve(`{"model":"public-alias","client_metadata":{"thread_id":"other","forked_from_thread_id":"original"},"input":"changed"}`, codexTestReply)
	if other.BranchFromSessionID != nil {
		t.Fatal("branch crossed access tokens")
	}
	sameID := h.serve(`{"model":"public-alias","client_metadata":{"thread_id":"original"},"input":"hello"}`, codexTestReply)
	assertNewSession(t, main, sameID)
	h.token = "astr_alpha"
	assertSameSession(t, main, h.serve(`{"model":"public-alias","client_metadata":{"thread_id":"original"},"input":"again"}`, codexTestReply))
}

func TestPiAffinityDoesNotReplaceExplicitConversation(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{})
	h.headers = http.Header{"User-Agent": {"pi/1.5.0"}, "X-Session-Affinity": {"shared"}}
	const body = `{"model":"public-alias","conversation_id":"first","messages":[{"role":"user","content":"hello"}]}`
	first := h.serve(body, chatTestReply)
	other := h.serve(strings.Replace(body, "first", "second", 1), chatTestReply)
	assertNewSession(t, first, other)
	if other.BranchFromSessionID != nil {
		t.Fatal("shared affinity is not evidence of a branch")
	}
}

func TestCodexMessageThreadOverridesConnection(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{})
	h.headers = http.Header{"Thread-Id": {"original"}, "User-Agent": {"codex_cli_rs/0.164.0"}}
	main := h.serve(codexBody(t, "shared", textMessage("user", "hello")), codexTestReply)
	h.headers.Set(codexTurnMetadataHeader, `{"thread_id":"original","forked_from_thread_id":"original"}`)
	h.headers.Set(codexParentThreadHeader, "original")
	fork := h.serve(`{"model":"public-alias","client_metadata":{"thread_id":"fork","forked_from_thread_id":"original"},"input":"changed"}`, codexTestReply)
	assertBranch(t, main, fork)
	other := h.serve(`{"model":"public-alias","client_metadata":{"x-codex-turn-metadata":"{\"thread_id\":\"other\"}"},"input":"independent"}`, codexTestReply)
	assertNewSession(t, main, other)
	if other.BranchFromSessionID != nil || other.ParentSessionID != nil {
		t.Fatal("independent thread inherited a branch or parent")
	}
}

func TestAgentThreadIdentityIsLocalToClient(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{})
	h.headers = http.Header{"User-Agent": {"pi/1.11.0"}, "X-Session-Id": {claudeCodeTestSession}}
	const body = `{"model":"public-alias","messages":[{"role":"user","content":"hello"}]}`
	pi := h.serve(body, anthropicTestReply)
	h.headers.Set("User-Agent", "claude-cli/2.1.310")
	claude := h.serve(claudeCodeBody(t, true, "", textMessage("user", "new chat")), anthropicTestReply)
	assertNewSession(t, pi, claude)
	h.headers.Set("User-Agent", "pi/1.11.0")
	assertSameSession(t, pi, h.serve(body, anthropicTestReply))
}

func TestPiResponsesForkKeepsDistinctSession(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{})
	h.headers = http.Header{"User-Agent": {"pi/1.11.0"}, "Session-Id": {claudeCodeTestSession}}
	first := h.serve(`{"model":"public-alias","input":"original"}`, `{"id":"resp_source","output":[]}`)
	h.headers.Set("Session-Id", "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b")
	fork := h.serve(`{"model":"public-alias","previous_response_id":"resp_source","input":"fork"}`, codexTestReply)
	assertBranch(t, first, fork)
}

func TestSharedHeadersDoNotJoinIndependentRequests(t *testing.T) {
	const otherID = "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b"
	for _, tc := range []struct {
		name         string
		protocol     contract.ProtocolID
		path, client string
		headers      http.Header
		body, reply  string
	}{
		{"Pi affinity", contract.ProtocolOpenAIChat, "/v1/chat/completions", "pi/1.11.0",
			http.Header{"X-Session-Affinity": {claudeCodeTestSession}}, chatBody(t, false, textMessage("user", "hello")), chatTestReply},
		{"Pi placeholder", contract.ProtocolOpenAIChat, "/v1/chat/completions", "pi/1.11.0",
			http.Header{"X-Session-Id": {"default-workspace"}}, chatBody(t, false, textMessage("user", "hello")), chatTestReply},
		{"Pi conflicting headers", contract.ProtocolOpenAIChat, "/v1/chat/completions", "pi/1.11.0",
			http.Header{"X-Session-Id": {claudeCodeTestSession}, "Session-Id": {otherID}}, chatBody(t, false, textMessage("user", "hello")), chatTestReply},
		{"Pi Responses body", contract.ProtocolOpenAIResponses, "/v1/responses", "pi/1.11.0",
			http.Header{"Session-Id": {claudeCodeTestSession}}, `{"model":"public-alias","conversation_id":"hello","input":"x"}`, codexTestReply},
		{"Claude header on other client", contract.ProtocolAnthropicMessages, "/v1/messages", "other/1.0",
			http.Header{"X-Claude-Code-Session-Id": {claudeCodeTestSession}}, `{"model":"public-alias","messages":[{"role":"user","content":"hello"}]}`, anthropicTestReply},
		{"Codex turn root", contract.ProtocolOpenAIResponses, "/v1/responses", "codex_cli_rs/0.164.0",
			http.Header{codexTurnMetadataHeader: {`{"session_id":"shared-root"}`}}, `{"model":"public-alias","conversation_id":"hello","input":"x"}`, codexTestReply},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSessionHarness(t, tc.protocol, tc.path, sessionHarnessOptions{})
			h.headers = tc.headers
			h.headers.Set("User-Agent", tc.client)
			first := h.serve(tc.body, tc.reply)
			second := h.serve(strings.Replace(tc.body, "hello", "different", 1), tc.reply)
			assertNewSession(t, first, second)
			if second.BranchFromSessionID != nil {
				t.Fatal("shared header created a branch")
			}
		})
	}
}

func TestPiSessionRoutingIsolation(t *testing.T) {
	var host, key string
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`
	reply := chatTestReply
	handler, store, _, pool := openMultiKeyIngressTest(t, contract.KeyStrategySticky, true, func(r *http.Request) (*http.Response, error) {
		host = r.URL.Host
		key = r.Header.Get("Authorization")
		return jsonResponse(http.StatusOK, reply), nil
	})
	serve := func(header, id string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("User-Agent", "pi/1.11.0")
		req.Header.Set(header, id)
		w := httptest.NewRecorder()
		host, key = "", ""
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK || host == "" {
			t.Fatalf("request failed: %d %s", w.Code, w.Body.String())
		}
	}
	// Sticky key rotation assigns a different key to the next new session.
	serve("X-Session-Affinity", "shared")
	firstHost, firstKey := host, key
	serve("X-Session-Affinity", "shared")
	if firstKey == "" || key == "" || key == firstKey {
		t.Error("independent sessions reused a sticky key")
	}
	reply = chatLoopResponseStep1
	serve("X-Session-Id", claudeCodeTestSession)
	sessionKey := key
	reply = chatTestReply
	// Give a different service first priority. Only the identified session
	// should still be pinned to the pool that answered it.
	ep := validEndpoint(contract.ProtocolOpenAIChat, false)
	ep.ID, ep.Name, ep.Models = "service_preferred", "preferred", []string{"gpt-4o"}
	if _, err := store.CreateEndpoint(t.Context(), ep, storage.CredentialMutation{Present: true, Secret: []byte("test-secret")}); err != nil {
		t.Fatal(err)
	}
	order, err := store.GetServiceOrder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.UpdateServiceOrder(t.Context(), contract.ServiceOrder{ServiceIDs: []contract.ServiceID{ep.ID, pool}}, order.ETag); err != nil {
		t.Fatal(err)
	}
	serve("X-Session-Id", claudeCodeTestSession)
	if host != firstHost || key != sessionKey {
		t.Error("same session lost its channel or key")
	}
	serve("X-Session-Affinity", "shared")
	if host != "upstream.example" {
		t.Errorf("independent session used %q instead of the preferred channel", host)
	}
	// A fork carries a real tool ID but starts with its own routing state.
	body = `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"},{"role":"assistant","tool_calls":[{"id":"` + chatToolCallID + `","type":"function","function":{"name":"list_files","arguments":"{}"}}]},{"role":"tool","tool_call_id":"` + chatToolCallID + `","content":"a.go"}]}`
	serve("X-Session-Id", "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b")
	if host != "upstream.example" {
		t.Errorf("fork inherited the original channel %q", host)
	}
	page, err := store.ListRequestSessions(t.Context(), storage.RequestSessionListOptions{Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].BranchFromSessionID == nil {
		t.Fatalf("expected a linked fork, got %+v, %v", page, err)
	}
}

func TestPiGeminiRewindWithoutSessionHeader(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolGoogleGenerateContent, "/v1beta/models/gemini-2.5-pro:generateContent", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	h.headers = http.Header{"User-Agent": {"pi/1.5.0"}}
	const prompt = `{"role":"user","parts":[{"text":"First question"}]}`
	const reply = `{"role":"model","parts":[{"text":"OK","thoughtSignature":"CikB7Z2p0kzXQ2sample_signature_bytes_base64=="}]}`
	const answer = `{"candidates":[{"content":{"role":"model","parts":[{"text":"Done"}]},"finishReason":"STOP"}]}`
	const firstBody = `{"contents":[` + prompt + `]}`
	const nextBody = `{"contents":[` + prompt + `,` + reply + `,{"role":"user","parts":[{"text":"Next"}]}]}`
	first := h.serve(firstBody, `{"candidates":[{"content":`+reply+`,"finishReason":"STOP"}]}`)
	next := h.serve(nextBody, answer)
	edited := h.serve(strings.Replace(nextBody, "Next", "Edited", 1), answer)
	assertSameSession(t, first, next)
	assertSameSession(t, first, edited)
	assertLinkedVia(t, edited, contract.SessionCursorEchoID)
	// With no retained response and no ID, this could be a fresh chat.
	repeated := h.serve(firstBody, answer)
	assertNewSession(t, first, repeated)
	if repeated.BranchFromSessionID != nil || edited.BranchFromSessionID != nil {
		t.Fatal("an anonymous request created a branch")
	}
}

func TestPaseoClaudeForkUsesOriginalToolID(t *testing.T) {
	h := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	h.headers = http.Header{"User-Agent": {"claude-cli/2.1.310"}}
	const toolID = "toolu_01Hq8Zx3Lm5Pk9Rt2Vb7Nc4D"
	prompt := textMessage("user", "Investigate")
	body := func(id string, messages ...any) string {
		raw := claudeCodeBody(t, true, "", messages...)
		raw = strings.ReplaceAll(raw, claudeCodeTestSession, id)
		return strings.ReplaceAll(raw, `"name":"Agent"`, `"name":"mcp__paseo__ask"`)
	}
	first := h.serve(body("original", prompt), `{"id":"msg_example","type":"message","role":"assistant","content":[{"type":"tool_use","id":"`+toolID+`","name":"Agent","input":{}}],"stop_reason":"tool_use"}`)
	fork := h.serve(body("fork", prompt, toolUseMessage(toolID), toolResultMessage(toolID), textMessage("user", "changed")), anthropicTestReply)
	assertBranch(t, first, fork)
	if fork.ClientHost != contract.ClientHostPaseo {
		t.Fatalf("client host = %s", fork.ClientHost)
	}
	title := h.serve(strings.ReplaceAll(claudeCodeBody(t, false, "You are naming a coding session", prompt), claudeCodeTestSession, "named"), anthropicTestReply)
	afterTitle := h.serve(body("named", prompt, toolUseMessage(toolID), toolResultMessage(toolID), textMessage("user", "another edit")), anthropicTestReply)
	assertSameSession(t, title, afterTitle)
	if title.BranchFromSessionID != nil || afterTitle.BranchFromSessionID == nil || *afterTitle.BranchFromSessionID != *first.SessionID {
		t.Fatal("a title request obscured the branch source")
	}
	plain := h.serve(body("new", prompt, textMessage("assistant", "Done."), textMessage("user", "changed")), anthropicTestReply)
	if plain.BranchFromSessionID != nil {
		t.Fatal("matching text alone created a branch")
	}
}
