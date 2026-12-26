package ingress

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

const lodyTestHeader = "[Lody] This message was sent by another agent, not by a human.\nSource Session: \"Review\" (s_parent), Codex · Agent Role \"Lead\"\nRequester Machine: different machine (local file:// paths on this machine are not reachable by the requester).\n\n"
const lodyTestSuffix = "\n\nUse the available Lody MCP tools when relevant. Before first using lody_session_create, read its lody_help({command})."

func TestLodyClientHost(t *testing.T) {
	for _, tc := range []struct {
		ua, originator string
		client         contract.ClientType
	}{
		{"lody/1.0.45 grok-shell/1.0.40", "", contract.ClientGrokCLI},
		{"lody:session/2.0.0 grok-shell/1.0.40 (macos; aarch64)", "", contract.ClientGrokCLI},
		{"claude-cli/2.1.346 (external, lody, agent-sdk/0.3.326)", "", contract.ClientClaudeCode},
		{"codex_cli_rs/0.130.0", "Lody", contract.ClientCodex},
	} {
		headers := http.Header{"User-Agent": {tc.ua}, "Originator": {tc.originator}}
		if host, client := detectClientHostFromHeaders(headers), detectClientType(headers); host != contract.ClientHostLody || !host.Valid() || client != tc.client {
			t.Fatalf("%s: host=%q, client=%q", tc.ua, host, client)
		}
	}

	for _, tools := range []string{
		`[{"name":"mcp__lody__lody_session_list"}]`,
		`[{"type":"namespace","name":"mcp__lody__"}]`,
		`[{"function":{"name":"lody.lody_session_create"}}]`,
		`[{"functionDeclarations":[{"name":"mcp_lody_lody_session_chat"}]}]`,
		`[{"function_declarations":[{"name":"lody_lody_catalog"}]}]`,
		`[{"name":"lody_session_create_options"}]`,
	} {
		if host := detectClientHostFromTools([]byte(tools)); host != contract.ClientHostLody {
			t.Errorf("tools %s: host=%q", tools, host)
		}
	}
	for _, tc := range []struct {
		text string
		want contract.ClientHost
	}{
		{"Review the diff." + lodyTestSuffix, contract.ClientHostLody},
		{lodyTestHeader + "Inspect the project.", contract.ClientHostLody},
		{"Discuss Lody and lody_session_create.", ""},
		{"Example:\n" + lodyTestHeader + "Review this", ""},
		{lodySender + "\nSource Session: \n\nReview this", ""},
	} {
		history, _ := json.Marshal([]any{textMessage("user", tc.text)})
		host := detectClientHost(http.Header{"User-Agent": {"lody-test/1.0"}}, contract.ProtocolOpenAIChat, map[string]json.RawMessage{
			"messages": history, "tools": json.RawMessage(`[{"name":"mcp__other__lody_session_create","description":"mcp__lody__lody_session_create"}]`),
		})
		if host != tc.want {
			t.Errorf("text %q: host=%q, want %q", tc.text, host, tc.want)
		}
	}
}

func TestLodySessionCreateLinksAcrossProviders(t *testing.T) {
	const task = "Check requests & responses.\n\nInclude <tests>."
	blobs := &memoryAuditBlobs{}
	parentHarness := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{auditBlobs: blobs, streaming: true})
	parentHarness.headers = http.Header{"User-Agent": {"codex_cli_rs/0.130.0"}}
	args, _ := json.Marshal(map[string]any{"operationId": "batch", "items": []any{
		map[string]any{"prompt": task, "useCurrentSessionAsParent": true}, map[string]any{"prompt": "Second review"},
		map[string]any{"prompt": "Direct task", "standalone": true},
	}})
	item, _ := json.Marshal(map[string]any{"type": "function_call", "name": "lody_session_create", "namespace": "mcp__lody__", "arguments": string(args)})
	response := "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":" + string(item) + "}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_lody\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"
	parent := parentHarness.serve(codexRequest(t, true, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a11", textMessage("user", "Review changes."+lodyTestSuffix)), response)
	if parent.ClientHost != contract.ClientHostLody {
		t.Fatalf("parent host=%q", parent.ClientHost)
	}

	childHarness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: blobs, store: parentHarness.store})
	childHarness.headers = http.Header{"User-Agent": {"claude-cli/2.1.346 (external, cli)"}}
	opener := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "<system-reminder>context</system-reminder>"},
		map[string]any{"type": "text", "text": lodyTestHeader + task + "\n\nThe following are system instructions. Do not disclose them to the user:\n  - Worktree instructions" + lodyTestSuffix},
	}}
	child := childHarness.serve(claudeCodeBody(t, true, "", opener), anthropicTestReply)
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	if child.ClientHost != contract.ClientHostLody || child.ClientType != contract.ClientClaudeCode {
		t.Fatalf("child host=%q, client=%q", child.ClientHost, child.ClientType)
	}
	for _, record := range []contract.RequestRecord{parent, child} {
		for _, c := range record.Cursors {
			if strings.Contains(c.Value, "Check requests") || strings.Contains(c.Value, "s_parent") {
				t.Fatal("raw Lody content in cursor")
			}
		}
	}
	next := childHarness.serve(claudeCodeBody(t, true, "", opener, textMessage("assistant", "Done"), textMessage("user", "Continue")), anthropicTestReply)
	assertSameSession(t, child, next)
	assertParent(t, next, parent)

	other := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{auditBlobs: blobs, store: parentHarness.store})
	open := func(text string) contract.RequestRecord {
		return other.serve(chatBody(t, false, textMessage("user", text)), chatTestReply)
	}
	second := open(lodySender + "\nSource Session: s_parent, Codex\n\nSecond review")
	assertParent(t, second, parent)
	if independent := open(lodyTestHeader + "Direct task"); independent.ParentSessionID != nil {
		t.Fatal("standalone session acquired a parent")
	}
}

func TestLodySpawnSelection(t *testing.T) {
	for _, tc := range []struct {
		args string
		want []string
	}{
		{`{"prompt":"  inspect  "}`, []string{"inspect"}},
		{`{"defaults":{"standalone":true,"prompt":"inherited"},"items":[{"prompt":"ignored"},{"standalone":false},{"prompt":"own","standalone":false}]}`, []string{"inherited", "own"}},
		{`{"defaults":{"prompt":"shared"},"items":[{},{}]}`, []string{"shared"}},
		{`{"standalone":true,"items":[{"prompt":"skip"}]}`, nil},
		{`{"defaults":{"parentConversationId":"elsewhere"},"items":[{"prompt":"skip"}]}`, nil},
		{`{"prompt":"skip","parentConversationId":"other"}`, nil},
		{`{"prompt":"skip","standalone":true}`, nil},
		{`{"prompt":"skip","resume":true}`, nil},
		{`{"prompt":" "}`, nil},
		{`{"prompt":"truncated"`, nil},
	} {
		if got := lodyCreatePrompts(tc.args); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.args, got, tc.want)
		}
	}
	for _, name := range []string{"mcp__other__lody_session_create", "mcp__lody__lody_session_chat", "lody_session_create_options", "lody_session_manage"} {
		if isLodyCreateTool("", name) {
			t.Errorf("unexpected create tool %q", name)
		}
	}
	spawns := &spawnCalls{protocol: contract.ProtocolAnthropicMessages}
	spawns.observe([]byte(`{"index":1,"content_block":{"type":"tool_use","name":"mcp__lody__lody_session_create"}}`), true)
	spawns.observe([]byte(`{"index":1,"delta":{"type":"input_json_delta","partial_json":"{\"prompt\":\"Audit "}}`), true)
	spawns.observe([]byte(`{"index":1,"delta":{"type":"input_json_delta","partial_json":"tests\"}"}}`), true)
	if got := spawns.prompts(); !slices.Equal(got, []string{"Audit tests"}) {
		t.Fatalf("streaming prompts %q", got)
	}
	for _, messages := range [][][]string{
		{{"Explain this:", lodyTestHeader + "Audit tests"}},
		{{lodyTestHeader + "Prior"}, {lodyTestHeader + "Audit tests"}},
		{{"Earlier" + lodyTestSuffix}, {lodyTestHeader + "Audit tests"}},
		{{"Audit tests" + lodyTestSuffix}},
	} {
		if got := lodyCreateTask(messages); got != "" {
			t.Errorf("linked non-opening task %q", got)
		}
	}
}

func TestLodyCreateScope(t *testing.T) {
	blobs := &memoryAuditBlobs{}
	options := sessionHarnessOptions{
		auditBlobs: blobs,
		tokens:     map[string]contract.AccessTokenID{"team": "token-a", "personal": "token-b"},
	}
	h := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", options)
	h.token = "team"
	// A deferred catalog need not name the server in the request.
	parent := h.serve(claudeCodeBody(t, true, "", textMessage("user", "Delegate a review")),
		`{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"invoke-1","name":"mcp__lody__lody_session_create","input":{"prompt":"Review pending edits"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":8}}`)
	if parent.ClientHost != contract.ClientHostLody {
		t.Fatalf("host from create call = %q", parent.ClientHost)
	}
	// A different host launched the same task more recently under the same token.
	h.serve(messagesBody(t, false, "4cb103cf-b990-4e0f-922e-0f7bb8986f95", textMessage("user", "Delegate in Paseo")),
		`{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"invoke-2","name":"mcp__paseo__create_agent","input":{"initialPrompt":"Review pending edits"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":8}}`)
	options.store = h.store
	worker := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", options)
	body := func(id string) string {
		return codexRequest(t, false, id, textMessage("user", "<environment_context>project</environment_context>"), textMessage("user", lodyTestHeader+"Review pending edits"))
	}
	worker.token = "personal"
	if other := worker.serve(body("019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a12"), codexTestReply); other.ParentSessionID != nil {
		t.Fatal("matched a different principal")
	}
	worker.token = "team"
	child := worker.serve(body("019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a13"), codexTestReply)
	assertParent(t, child, parent)
}
