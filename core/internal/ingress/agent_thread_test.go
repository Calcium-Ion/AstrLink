package ingress

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	claudeCodeTestSession = "5d3c1b2a-9e8f-4a7b-8c6d-0e1f2a3b4c5d"
	claudeCodeTestAgent   = "a3f9c2e1b4d6a8c0e"
	anthropicTestReply    = `{"id":"msg_01Jx9Lk2Pq7Zr4Vn8Bc3Wd6T","type":"message","role":"assistant","content":[{"type":"text","text":"Done."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`
)

// claudeCodeBody is a Claude Code Messages body: metadata naming the session,
// the tool list unless tools is false, and the given messages.
func claudeCodeBody(t *testing.T, tools bool, system string, messages ...any) string {
	t.Helper()
	userID, _ := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "", "session_id": claudeCodeTestSession})
	body := map[string]any{
		"model": "public-alias", "max_tokens": 1024, "messages": messages,
		"metadata": map[string]any{"user_id": string(userID)},
	}
	if tools {
		body["tools"] = []any{map[string]any{"name": "Agent", "input_schema": map[string]any{"type": "object"}}}
	}
	if system != "" {
		body["system"] = []any{map[string]any{"type": "text", "text": system}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func textMessage(role, text string) map[string]any {
	return map[string]any{"role": role, "content": text}
}

func toolUseMessage(id string) map[string]any {
	return map[string]any{"role": "assistant", "content": []any{
		map[string]any{"type": "tool_use", "id": id, "name": "Agent", "input": map[string]any{"prompt": "Find the router files"}},
	}}
}

func toolResultMessage(id string) map[string]any {
	return map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": "router.go"},
	}}
}

func assertParent(t *testing.T, record contract.RequestRecord, parent contract.RequestRecord) {
	t.Helper()
	if record.ParentSessionID == nil || parent.SessionID == nil || *record.ParentSessionID != *parent.SessionID {
		t.Fatalf("parent_session_id=%v, want %v", record.ParentSessionID, parent.SessionID)
	}
}

func assertNoPreview(t *testing.T, record contract.RequestRecord) {
	t.Helper()
	if record.InputPreview != nil {
		t.Fatalf("helper call carries a preview %q", *record.InputPreview)
	}
}

func TestClaudeCodeSubagentGetsItsOwnConversation(t *testing.T) {
	harness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "claude-cli/2.1.310 (external, cli)")
	harness.headers.Set("X-Claude-Code-Session-Id", claudeCodeTestSession)
	prompt := textMessage("user", "Refactor the request router")
	const toolID = "toolu_01Hq8Zx3Lm5Pk9Rt2Vb7Nc4D"

	main := harness.serve(claudeCodeBody(t, true, "", prompt), anthropicTestReply)
	assertTurn(t, main, 1)

	harness.headers.Set(claudeCodeAgentHeader, claudeCodeTestAgent)
	task := textMessage("user", "<system-reminder>Context.</system-reminder>\nFind the router files")
	sub := harness.serve(claudeCodeBody(t, true, "", task), anthropicTestReply)
	assertNewSession(t, main, sub)
	assertParent(t, sub, main)
	assertTurn(t, sub, 1)
	if sub.InputPreview == nil || *sub.InputPreview != "Find the router files" {
		t.Fatalf("subagent preview=%v", sub.InputPreview)
	}
	subLoop := harness.serve(claudeCodeBody(t, true, "", task, toolUseMessage("toolu_01Sb7Kx2Qw9Ez4Rt6Yu1Io3P"), toolResultMessage("toolu_01Sb7Kx2Qw9Ez4Rt6Yu1Io3P")), anthropicTestReply)
	assertSameSession(t, sub, subLoop)
	assertParent(t, subLoop, main)
	assertTurn(t, subLoop, 1)

	// A nested subagent hangs off the subagent that started it.
	harness.headers.Set(claudeCodeAgentHeader, "a7e1d4c9b2f60a3b5")
	harness.headers.Set(claudeCodeParentAgentHeader, claudeCodeTestAgent)
	nested := harness.serve(claudeCodeBody(t, true, "", textMessage("user", "Read router.go")), anthropicTestReply)
	assertNewSession(t, sub, nested)
	assertParent(t, nested, sub)

	// The main thread goes on in its own turn: the subagent's calls under
	// the same session id moved nothing.
	harness.headers.Del(claudeCodeAgentHeader)
	harness.headers.Del(claudeCodeParentAgentHeader)
	mainLoop := harness.serve(claudeCodeBody(t, true, "", prompt, toolUseMessage(toolID), toolResultMessage(toolID)), anthropicTestReply)
	assertSameSession(t, main, mainLoop)
	assertTurn(t, mainLoop, 1)
	if mainLoop.ParentSessionID != nil {
		t.Fatalf("main thread got a parent %v", *mainLoop.ParentSessionID)
	}

	// Its title request shares the session but is a helper call.
	title := harness.serve(claudeCodeBody(t, false, "You are naming a coding session so the user can pick it out.",
		textMessage("user", "<session>\nRefactor the request router\n</session>\nWrite the title in English.")), anthropicTestReply)
	assertSameSession(t, main, title)
	assertTurn(t, title, 1)
	assertNoPreview(t, title)

	next := harness.serve(claudeCodeBody(t, true, "", prompt, toolUseMessage(toolID), toolResultMessage(toolID),
		textMessage("assistant", "Refactored."), textMessage("user", "Now add tests")), anthropicTestReply)
	assertSameSession(t, main, next)
	assertTurn(t, next, 2)
}

func TestClaudeCodeTitleBeforeTheFirstCallDoesNotCountATurn(t *testing.T) {
	harness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "claude-cli/2.1.310 (external, cli)")
	title := harness.serve(claudeCodeBody(t, false, "You are naming a coding session so the user can pick it out.",
		textMessage("user", "<session>\nAdd dark mode\n</session>\nWrite the title in English.")), anthropicTestReply)
	assertTurn(t, title, 1)
	assertNoPreview(t, title)
	main := harness.serve(claudeCodeBody(t, true, "", textMessage("user", "Add dark mode")), anthropicTestReply)
	assertSameSession(t, title, main)
	assertTurn(t, main, 1)
	if main.InputPreview == nil || *main.InputPreview != "Add dark mode" {
		t.Fatalf("first real call preview=%v", main.InputPreview)
	}
}

const codexTestReply = `{"id":"resp_0a1b2c3d","output":[{"type":"message","id":"msg_7f6e5d4c3b2a1908","role":"assistant","content":[{"type":"output_text","text":"Done."}]}]}`

func codexBody(t *testing.T, cacheKey string, input ...any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model": "public-alias", "prompt_cache_key": cacheKey, "input": input,
		"tools": []any{map[string]any{"type": "function", "name": "shell"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCodexThreadHeadersSeparateSubagents(t *testing.T) {
	const root = "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a5b"
	const child = "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a6c"
	for _, spelling := range []struct{ name, session, thread string }{
		{"hyphenated", "Session-Id", "Thread-Id"},
		{"underscore", "Session_id", "Thread_id"},
	} {
		t.Run(spelling.name, func(t *testing.T) {
			harness := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
			harness.headers = http.Header{}
			harness.headers.Set("User-Agent", "codex_cli_rs/0.164.0 (Mac OS 26.0.0; arm64)")
			harness.headers[spelling.session] = []string{root}
			harness.headers[spelling.thread] = []string{root}
			prompt := textMessage("user", "Fix the session header grouping")
			main := harness.serve(codexBody(t, root, prompt), codexTestReply)
			assertTurn(t, main, 1)

			// A spawned thread shares the root id and cache key but names
			// its own thread and its parent.
			harness.headers[spelling.thread] = []string{child}
			harness.headers.Set(codexParentThreadHeader, root)
			sub := harness.serve(codexBody(t, root, textMessage("user", "Find every reader of the session header")), codexTestReply)
			assertNewSession(t, main, sub)
			assertParent(t, sub, main)
			again := harness.serve(codexBody(t, root, textMessage("user", "Find every reader of the session header"),
				map[string]any{"type": "function_call", "call_id": "call_Qz8Lk3Mx7Pw2Rt5Vb9Nc", "name": "shell", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "call_Qz8Lk3Mx7Pw2Rt5Vb9Nc", "output": "ok"}), codexTestReply)
			assertSameSession(t, sub, again)

			harness.headers[spelling.thread] = []string{root}
			harness.headers.Del(codexParentThreadHeader)
			mainLoop := harness.serve(codexBody(t, root, prompt,
				map[string]any{"type": "function_call", "call_id": "call_Ab3Cd5Ef7Gh9Ij1Kl2Mn", "name": "spawn_agent", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "call_Ab3Cd5Ef7Gh9Ij1Kl2Mn", "output": "spawned"}), codexTestReply)
			assertSameSession(t, main, mainLoop)
			assertTurn(t, mainLoop, 1)

			// The TUI title runs as a fresh hidden thread that quotes the
			// prompt; it joins the conversation it names as a helper call.
			harness.headers[spelling.session] = []string{"019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a7d"}
			harness.headers[spelling.thread] = []string{"019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a7d"}
			harness.headers.Set(codexTurnMetadataHeader, `{"thread_source":"thread_title","request_kind":"turn"}`)
			title := harness.serve(codexBody(t, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a7d",
				textMessage("user", "Generate a concise, single-line task title of at most 36 characters.\n\nUser prompt:\nFix the session header grouping")), codexTestReply)
			assertSameSession(t, main, title)
			assertTurn(t, title, 1)
			assertNoPreview(t, title)
		})
	}
}

func TestCodexLegacySessionHeaderStillGroups(t *testing.T) {
	harness := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{})
	harness.headers = http.Header{}
	harness.headers.Set("Session_id", "legacy-thread")
	first := harness.serve(codexBody(t, "shared", textMessage("user", "first")), codexTestReply)
	harness.headers.Set("Session_id", "legacy-child")
	harness.headers.Set(codexParentThreadHeader, "legacy-thread")
	child := harness.serve(codexBody(t, "shared", textMessage("user", "child task")), codexTestReply)
	assertNewSession(t, first, child)
	assertParent(t, child, first)
	harness.headers.Set("Session_id", "legacy-thread")
	harness.headers.Del(codexParentThreadHeader)
	again := harness.serve(codexBody(t, "shared", textMessage("user", "first"), textMessage("assistant", "ok"), textMessage("user", "second")), codexTestReply)
	assertSameSession(t, first, again)
	assertTurn(t, again, 2)
}

const chatTestReply = `{"id":"chatcmpl-test","choices":[{"index":0,"message":{"role":"assistant","content":"Done."}}]}`

func chatBody(t *testing.T, tools bool, messages ...any) string {
	t.Helper()
	return chatRequest(t, false, tools, messages...)
}

func chatRequest(t *testing.T, stream, tools bool, messages ...any) string {
	t.Helper()
	body := map[string]any{"model": "public-alias", "messages": messages, "stream": stream}
	if tools {
		body["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "bash"}}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOpenCodeChildSessionLinksToItsParent(t *testing.T) {
	harness := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "opencode/1.19.4 ai-sdk/provider-utils/3.0.0")
	harness.headers.Set(openCodeSessionHeader, "ses_parent0123456789")
	// The title request may arrive before the first real call.
	title := harness.serve(chatBody(t, false, textMessage("user", "Generate a title for this conversation:\n"), textMessage("user", "Add dark mode")), chatTestReply)
	assertNoPreview(t, title)
	main := harness.serve(chatBody(t, true, textMessage("user", "Add dark mode")), chatTestReply)
	assertSameSession(t, title, main)
	assertTurn(t, main, 1)
	if main.InputPreview == nil {
		t.Fatal("first real call lost its preview")
	}

	harness.headers.Set(openCodeSessionHeader, "ses_child0123456789")
	harness.headers.Set("X-Opencode-Parent-Session-Id", "ses_parent0123456789")
	child := harness.serve(chatBody(t, true, textMessage("user", "Find the theme tokens")), chatTestReply)
	assertNewSession(t, main, child)
	assertParent(t, child, main)

	harness.headers.Set(openCodeSessionHeader, "ses_other0123456789")
	harness.headers.Del("X-Opencode-Parent-Session-Id")
	harness.headers.Set("X-Parent-Session-Id", "ses_parent0123456789")
	other := harness.serve(chatBody(t, true, textMessage("user", "Check contrast")), chatTestReply)
	assertParent(t, other, main)
}

const deepSeekHarnessParentNote = `Your parent agent id is "ses_dsh_parent_01". Before you finish, send your result to that agent with send_message({ agent_id: "ses_dsh_parent_01", message: "<self-contained result>" }).`

func deepSeekRuntimeNote() map[string]any {
	return textMessage("user", "Current runtime context. This snapshot supersedes earlier runtime-context snapshots.")
}

func TestDeepSeekHarnessSubagentLinksByItsPrompt(t *testing.T) {
	blobs := &memoryAuditBlobs{}
	harness := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{auditBlobs: blobs, streaming: true})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "deepseek-harness/0.2.1-rc.3 (darwin; arm64)")
	const prompt = "Reply with exactly: child answer 42."
	opening := textMessage("user", "Use the subagent tool once with the prompt: "+prompt)
	// The tool call's arguments stream in pieces.
	spawnStream := `data: {"id":"chatcmpl-p1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_00_oHPNQ1nLoakoaAGXIxCM7404","type":"function","function":{"name":"subagent","arguments":""}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl-p1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"description\":\"echo probe\",\"prompt\":\"Reply with exactly:"}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl-p1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":" child answer 42.\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n" +
		"data: [DONE]\n\n"
	parent := harness.serve(chatRequest(t, true, true, opening, deepSeekRuntimeNote()), spawnStream)
	for _, cursor := range parent.Cursors {
		if strings.Contains(cursor.Value, "child answer") {
			t.Fatalf("a cursor stored the prompt: %#v", cursor)
		}
	}

	childOpener := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": prompt},
		map[string]any{"type": "text", "text": deepSeekHarnessParentNote},
	}}
	child := harness.serve(chatRequest(t, true, true, childOpener, deepSeekRuntimeNote()), "data: {\"id\":\"chatcmpl-c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"child answer 42.\"}}]}\n\ndata: [DONE]\n\n")
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	for _, cursor := range child.Cursors {
		if strings.Contains(cursor.Value, "child answer") || strings.Contains(cursor.Value, "ses_dsh_parent_01") {
			t.Fatalf("a cursor stored client text: %#v", cursor)
		}
	}
	childNext := harness.serve(chatRequest(t, true, true, childOpener, deepSeekRuntimeNote(), textMessage("assistant", "child answer 42."), textMessage("user", "Also say goodbye")),
		"data: {\"id\":\"chatcmpl-c2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Goodbye.\"}}]}\n\ndata: [DONE]\n\n")
	assertSameSession(t, child, childNext)
	assertParent(t, childNext, parent)

	// The parent's next call is its own conversation's, not the child's.
	parentNext := harness.serve(chatRequest(t, true, true, opening, deepSeekRuntimeNote(),
		map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "call_00_oHPNQ1nLoakoaAGXIxCM7404", "type": "function", "function": map[string]any{"name": "subagent", "arguments": "{}"}}}},
		map[string]any{"role": "tool", "tool_call_id": "call_00_oHPNQ1nLoakoaAGXIxCM7404", "content": "started subagent ses_dsh_child_01"}),
		"data: {\"id\":\"chatcmpl-p2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Waiting.\"}}]}\n\ndata: [DONE]\n\n")
	assertSameSession(t, parent, parentNext)
	if parentNext.ParentSessionID != nil {
		t.Fatalf("parent conversation got a parent %v", *parentNext.ParentSessionID)
	}

	// The title request quotes the opening message and joins it.
	title := harness.serve(chatRequest(t, true, false, textMessage("user", deepSeekHarnessTitlePrefix+"\n"+`[{"seq":8,"text":"Use the subagent tool once with the prompt: `+prompt+`"}]`)),
		"data: {\"id\":\"chatcmpl-t\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Echo probe\"}}]}\n\ndata: [DONE]\n\n")
	assertSameSession(t, parent, title)
	assertNoPreview(t, title)
	assertTurn(t, title, *parentNext.TurnIndex)
}

func TestDeepSeekHarnessForkIsNotMergedIntoItsParent(t *testing.T) {
	harness := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "deepseek-harness/0.2.1-rc.3 (darwin; arm64)")
	remember := textMessage("user", "Remember this fact for later: the project codeword is MARMALADE.")
	first := harness.serve(chatBody(t, true, remember, deepSeekRuntimeNote()),
		`{"id":"chatcmpl-f1","choices":[{"index":0,"message":{"role":"assistant","content":"`+longAssistantReply+`"}}]}`)
	const prompt = "What is the project codeword mentioned earlier in this conversation?"
	spawn := harness.serve(chatBody(t, true, remember, deepSeekRuntimeNote(), textMessage("assistant", longAssistantReply), textMessage("user", "Use subagent_fork once.")),
		`{"id":"chatcmpl-f2","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_00_sAtKUseRzHRBvL4CF7XF1334","type":"function","function":{"name":"subagent_fork","arguments":"{\"prompt\":\"`+prompt+`\"}"}}]}}]}`)
	assertSameSession(t, first, spawn)

	// The fork replays the parent's finished turn, whose reply would link it
	// to the parent by fingerprint; its opening note makes it a child.
	fork := harness.serve(chatBody(t, true, remember, deepSeekRuntimeNote(), textMessage("assistant", longAssistantReply),
		textMessage("user", prompt+deepSeekHarnessParentNote), deepSeekRuntimeNote()), chatTestReply)
	assertNewSession(t, first, fork)
	assertParent(t, fork, first)
}

func TestDeepSeekHarnessSubagentOverResponsesLinksByParentID(t *testing.T) {
	const (
		root  = "session-eae2d618-52ee-4fcc-981a-984a4a17b467"
		child = "4f14da9d-4dce-4a8d-88c4-381283f5e1c7"
		fork  = "73aeb0e8-4da1-4815-9a9f-1b84844767d7"
	)
	harness := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "deepseek-harness/0.2.1-rc.2 (darwin; arm64)")
	opening := textMessage("user", "Read the Go sources and the tests with two subagents")
	main := harness.serve(codexBody(t, root, opening, deepSeekRuntimeNote()), codexTestReply)
	assertTurn(t, main, 1)

	note := func(parent string) map[string]any {
		return map[string]any{"type": "input_text", "text": `Your parent agent id is "` + parent + `". Before you finish, send your result to that agent with send_message({ agent_id: "` + parent + `", message: "<self-contained result>" }).`}
	}
	childOpener := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "input_text", "text": "Read every tracked Go source"}, note(root),
	}}
	sub := harness.serve(codexBody(t, child, childOpener, deepSeekRuntimeNote()), codexTestReply)
	assertNewSession(t, main, sub)
	assertParent(t, sub, main)
	subLoop := harness.serve(codexBody(t, child, childOpener, deepSeekRuntimeNote(),
		map[string]any{"type": "function_call", "call_id": "call_4131493c1c154de58a6d3a7b7c6a8fc2", "name": "shell", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "call_4131493c1c154de58a6d3a7b7c6a8fc2", "output": "ok"}), codexTestReply)
	assertSameSession(t, sub, subLoop)
	assertParent(t, subLoop, main)

	// A nested subagent names the subagent that started it.
	nested := harness.serve(codexBody(t, "9c2e41b7-0d3f-4a58-b6e1-7f20c9d84a13", map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "input_text", "text": "Read internal/sidecar"}, note(child),
	}}), codexTestReply)
	assertNewSession(t, sub, nested)
	assertParent(t, nested, sub)

	// A fork replays the parent's turn; its own id and the newest note
	// make it a child.
	forked := harness.serve(codexBody(t, fork, opening, deepSeekRuntimeNote(), textMessage("assistant", "Done."),
		textMessage("user", "Summarize the tests"), map[string]any{"role": "user", "content": []any{note(root)}}), codexTestReply)
	assertNewSession(t, main, forked)
	assertParent(t, forked, main)

	mainNext := harness.serve(codexBody(t, root, opening, deepSeekRuntimeNote(),
		map[string]any{"type": "function_call", "call_id": "call_26aa58af53d64371a51d10db8af7ef52", "name": "subagent", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "call_26aa58af53d64371a51d10db8af7ef52", "output": "started subagent " + child}), codexTestReply)
	assertSameSession(t, main, mainNext)
	if mainNext.ParentSessionID != nil {
		t.Fatalf("main conversation got a parent %v", *mainNext.ParentSessionID)
	}
}

func paseoTestMessage(task string) string {
	return `<paseo-system version="1" kind="agent-message" source-agent-id="7c1e9f42-3b5d-4a86-9e0f-2d4c6b8a1e35" message-id="b2f4d6e8-1a3c-4e5f-8a7b-9c0d1e2f3a4b" source-agent-title="Fix the router">` +
		"\n" + task + "\n</paseo-system>"
}

func messagesBody(t *testing.T, stream bool, sessionID string, messages ...any) string {
	t.Helper()
	userID, _ := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "", "session_id": sessionID})
	raw, err := json.Marshal(map[string]any{
		"model": "public-alias", "max_tokens": 1024, "stream": stream, "messages": messages,
		"metadata": map[string]any{"user_id": string(userID)},
		"tools":    []any{map[string]any{"name": "mcp__paseo__create_agent", "input_schema": map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPaseoSubagentLinksByItsTask(t *testing.T) {
	const task = "Find where the router picks a model & report <file> paths."
	escaped := "Find where the router picks a model &amp; report &lt;file&gt; paths."
	harness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}, streaming: true})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "claude-cli/2.1.300 (external, cli)")
	opening := textMessage("user", "Start a Paseo agent to map the router")
	arguments, _ := json.Marshal(map[string]string{"title": "Map router", "initialPrompt": task})
	half := len(arguments) / 2
	delta := func(part []byte) string {
		encoded, _ := json.Marshal(string(part))
		return "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":" + string(encoded) + "}}\n\n"
	}
	spawnStream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_01Paseo\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_01Paseo\",\"name\":\"mcp__paseo__create_agent\",\"input\":{}}}\n\n" +
		delta(arguments[:half]) + delta(arguments[half:]) +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":20}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	parent := harness.serve(messagesBody(t, true, claudeCodeTestSession, opening), spawnStream)
	for _, cursor := range parent.Cursors {
		if strings.Contains(cursor.Value, "router picks") {
			t.Fatalf("a cursor stored the task: %#v", cursor)
		}
	}

	const childSession = "8e2a4c6d-1f3b-4d5e-9a7c-0b1d2e3f4a5c"
	childOpener := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "<system-reminder>\nAs you answer the user's questions, you can use the following context.\n</system-reminder>"},
		map[string]any{"type": "text", "text": paseoTestMessage(escaped)},
	}}
	child := harness.serve(messagesBody(t, false, childSession, childOpener), anthropicTestReply)
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	for _, cursor := range child.Cursors {
		if strings.Contains(cursor.Value, "router picks") || strings.Contains(cursor.Value, "7c1e9f42") {
			t.Fatalf("a cursor stored client text: %#v", cursor)
		}
	}
	childNext := harness.serve(messagesBody(t, false, childSession, childOpener, textMessage("assistant", "Done."), textMessage("user", "Also list the tests")), anthropicTestReply)
	assertSameSession(t, child, childNext)
	assertParent(t, childNext, parent)

	// An envelope arriving later in a conversation is a message to that
	// agent, not its task, and never moves it under a parent.
	const otherSession = "<PRIVATE_ACCOUNT_NUMBER_e7d0cde5770e36f9>"
	other := harness.serve(messagesBody(t, false, otherSession, textMessage("user", "Review the docs")), anthropicTestReply)
	otherNext := harness.serve(messagesBody(t, false, otherSession, textMessage("user", "Review the docs"), textMessage("assistant", "Done."),
		textMessage("user", paseoTestMessage(escaped))), anthropicTestReply)
	assertSameSession(t, other, otherNext)
	if otherNext.ParentSessionID != nil {
		t.Fatalf("existing conversation got a parent %v", *otherNext.ParentSessionID)
	}

	// Text around the envelope may quote one; nothing is inferred.
	quoted := harness.serve(messagesBody(t, false, "<PRIVATE_ACCOUNT_NUMBER_32f7fc4a6e76ba07>", map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "Explain this message:"},
		map[string]any{"type": "text", "text": paseoTestMessage(escaped)},
	}}), anthropicTestReply)
	if quoted.ParentSessionID != nil {
		t.Fatalf("quoted envelope linked a parent %v", *quoted.ParentSessionID)
	}
}

func TestPaseoSubagentOverResponsesLinksByItsTask(t *testing.T) {
	const task = "Summarize the failing tests"
	harness := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}, streaming: true})
	harness.headers = http.Header{}
	arguments, _ := json.Marshal(map[string]string{"title": "Tests", "initialPrompt": task})
	event := func(value map[string]any) string {
		raw, _ := json.Marshal(value)
		return "event: " + value["type"].(string) + "\ndata: " + string(raw) + "\n\n"
	}
	call := map[string]any{"type": "function_call", "id": "fc_01", "call_id": "call_01", "namespace": "mcp__paseo__", "name": "create_agent", "arguments": string(arguments)}
	response := map[string]any{"id": "resp_9f8e7d6c", "status": "completed", "output": []any{}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 20, "total_tokens": 30}}
	// The Codex backend completes with an empty output after sending its
	// items one by one.
	spawnStream := event(map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_9f8e7d6c", "status": "in_progress", "output": []any{}}}) +
		event(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call}) +
		event(map[string]any{"type": "response.completed", "response": response})
	parent := harness.serve(codexRequest(t, true, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a7d", textMessage("user", "Start an agent for the tests")), spawnStream)
	child := harness.serve(codexRequest(t, false, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a8e", map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "input_text", "text": paseoTestMessage(task)},
	}}), codexTestReply)
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	if child.ClientHost != contract.ClientHostPaseo {
		t.Fatalf("paseo child client_host = %q, want %q", child.ClientHost, contract.ClientHostPaseo)
	}
}

func TestT3CodeSubagentLinksOverMessagesWithRole(t *testing.T) {
	const task = "Review the router changes for race conditions."
	harness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}, streaming: true})
	harness.headers = http.Header{}
	harness.headers.Set("User-Agent", "claude-cli/2.1.346 (external, t3-code)")
	arguments, _ := json.Marshal(map[string]any{"task": task, "role": "reviewer"})
	encodedArgs, _ := json.Marshal(string(arguments))
	spawnStream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_01T3\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_01T3\",\"name\":\"mcp__t3-code__delegate_task\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":" + string(encodedArgs) + "}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":20}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	parentBody := func(sessionID string, messages ...any) string {
		userID, _ := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "", "session_id": sessionID})
		raw, _ := json.Marshal(map[string]any{
			"model": "public-alias", "max_tokens": 1024, "stream": true, "messages": messages,
			"metadata": map[string]any{"user_id": string(userID)},
			"tools":    []any{map[string]any{"name": "mcp__t3-code__delegate_task", "input_schema": map[string]any{"type": "object"}}},
		})
		return string(raw)
	}
	parent := harness.serve(parentBody(claudeCodeTestSession, textMessage("user", "Delegate a review")), spawnStream)
	if parent.ClientType != contract.ClientClaudeCode || parent.ClientHost != contract.ClientHostT3Code {
		t.Fatalf("parent client=%q host=%q", parent.ClientType, parent.ClientHost)
	}

	const childSession = "9a3b5c7d-2e4f-4a6b-8c0d-1e2f3a4b5c6d"
	expectedPrompt := "Act as the reviewer sub-agent for this task.\n\n" + task
	childOpener := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "<system-reminder>\nProject instructions.\n</system-reminder>"},
		map[string]any{"type": "text", "text": expectedPrompt},
	}}
	child := harness.serve(parentBody(childSession, childOpener), "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_02T3\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	if child.ClientHost != contract.ClientHostT3Code {
		t.Fatalf("child host=%q", child.ClientHost)
	}

	// A non-T3 conversation with the same opening text must not link under the T3 parent.
	harness.headers.Set("User-Agent", "claude-cli/2.1.346 (external, cli)")
	nonT3UserID, _ := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "", "session_id": "11111111-2222-4333-8444-555555555555"})
	nonT3Body, _ := json.Marshal(map[string]any{
		"model": "public-alias", "max_tokens": 1024, "stream": true,
		"messages": []any{textMessage("user", expectedPrompt)},
		"metadata": map[string]any{"user_id": string(nonT3UserID)},
		"tools":    []any{map[string]any{"name": "Agent", "input_schema": map[string]any{"type": "object"}}},
	})
	nonT3 := harness.serve(string(nonT3Body), "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_03NonT3\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	if nonT3.ClientHost != "" {
		t.Fatalf("non-T3 host=%q, want empty", nonT3.ClientHost)
	}
	if nonT3.ParentSessionID != nil {
		t.Fatalf("non-T3 conversation got parent %v", *nonT3.ParentSessionID)
	}
}

func TestT3CodeCodexDirectDelegatesCrossModelChild(t *testing.T) {
	const task = "Audit the SQLite migration ordering."
	blobs := &memoryAuditBlobs{}
	responses := newSessionHarness(t, contract.ProtocolOpenAIResponses, "/v1/responses", sessionHarnessOptions{auditBlobs: blobs, streaming: true})
	responses.headers = http.Header{}
	responses.headers.Set("Originator", "T3 Code")
	responses.headers.Set("User-Agent", "T3 Code/0.177.3 (Mac OS 27.2.0; arm64) (T3 Code; 0.1.0)")
	arguments, _ := json.Marshal(map[string]any{"task": task, "role": "general"})
	event := func(value map[string]any) string {
		raw, _ := json.Marshal(value)
		return "event: " + value["type"].(string) + "\ndata: " + string(raw) + "\n\n"
	}
	// Codex registers delegate_task under the t3-code-direct MCP server.
	call := map[string]any{"type": "function_call", "id": "fc_t3", "call_id": "call_t3", "namespace": "mcp__t3-code-direct__", "name": "delegate_task", "arguments": string(arguments)}
	doneResp := map[string]any{"id": "resp_t3_1", "status": "completed", "output": []any{}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 20, "total_tokens": 30}}
	spawnStream := event(map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_t3_1", "status": "in_progress", "output": []any{}}}) +
		event(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call}) +
		event(map[string]any{"type": "response.completed", "response": doneResp})
	parent := responses.serve(codexRequest(t, true, "019a2b3c-4d5e-7f60-8a9b-0c1d2e3f4a11", textMessage("user", "Run a migration audit with Claude")), spawnStream)
	if parent.ClientType != contract.ClientCodex || parent.ClientHost != contract.ClientHostT3Code {
		t.Fatalf("parent client=%q host=%q, want codex/t3_code", parent.ClientType, parent.ClientHost)
	}

	// Child runs over OpenAI Chat (e.g. OpenCode) sharing the same store & link key.
	childHarness := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{auditBlobs: blobs, store: responses.store})
	childHarness.headers = http.Header{}
	childHarness.headers.Set("User-Agent", "opencode/1.19.4")
	wrapped := "<t3_code_instructions>\n## T3 Code orchestration\n</t3_code_instructions>\n\n<user_request>\n" + task + "\n</user_request>"
	childBody, _ := json.Marshal(map[string]any{
		"model":    "public-alias",
		"messages": []any{textMessage("user", wrapped)},
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "t3-code-c26f2f1fb6fbbcc2_delegate_task"}}},
	})
	child := childHarness.serve(string(childBody), chatTestReply)
	assertNewSession(t, parent, child)
	assertParent(t, child, parent)
	if child.ClientType != contract.ClientOpenCode || child.ClientHost != contract.ClientHostT3Code {
		t.Fatalf("child client=%q host=%q, want opencode/t3_code", child.ClientType, child.ClientHost)
	}
}

func TestClientHostDetectionFromToolsAndInstructions(t *testing.T) {
	t.Run("paseo MCP tools set client_host without envelope", func(t *testing.T) {
		harness := newSessionHarness(t, contract.ProtocolAnthropicMessages, "/v1/messages", sessionHarnessOptions{auditBlobs: &memoryAuditBlobs{}})
		harness.headers = http.Header{}
		harness.headers.Set("User-Agent", "claude-cli/2.1.346 (external, sdk-ts)")
		record := harness.serve(messagesBody(t, false, claudeCodeTestSession, textMessage("user", "Inspect routing")), anthropicTestReply)
		if record.ClientType != contract.ClientClaudeCode || record.ClientHost != contract.ClientHostPaseo {
			t.Fatalf("client=%q host=%q, want claude_code/paseo", record.ClientType, record.ClientHost)
		}
		// Helper title call without tools inherits client_host from the matched session.
		title := harness.serve(claudeCodeBody(t, false, "You are naming a coding session.",
			textMessage("user", "<session>\nInspect routing\n</session>")), anthropicTestReply)
		assertSameSession(t, record, title)
		if title.ClientHost != contract.ClientHostPaseo {
			t.Fatalf("title client_host=%q, want paseo", title.ClientHost)
		}
	})

	t.Run("user prose mentioning T3 Code or Paseo does not set client_host", func(t *testing.T) {
		harness := newSessionHarness(t, contract.ProtocolOpenAIChat, "/v1/chat/completions", sessionHarnessOptions{})
		harness.headers = http.Header{}
		harness.headers.Set("User-Agent", "pi/0.74.0 (darwin; arm64)")
		record := harness.serve(chatBody(t, true, textMessage("user", "Compare T3 Code orchestration with Paseo and <paseo-system> envelopes.")), chatTestReply)
		if record.ClientHost != "" {
			t.Fatalf("prose triggered client_host=%q", record.ClientHost)
		}
	})

	t.Run("deferred proxy tool_call and Gemini function_declarations", func(t *testing.T) {
		spawns := &spawnCalls{protocol: contract.ProtocolOpenAIChat}
		spawns.observe([]byte(`{"choices":[{"index":0,"message":{"tool_calls":[{"index":0,"function":{"name":"mcp__t3_code_direct__tool_call","arguments":"{\"name\":\"delegate_task\",\"arguments\":{\"task\":\"Verify proxy\",\"role\":\"security\"}}"}}]}}]}`), false)
		prompts := spawns.prompts()
		if len(prompts) != 1 || prompts[0] != "Act as the security sub-agent for this task.\n\nVerify proxy" {
			t.Fatalf("deferred proxy prompts = %#v", prompts)
		}

		geminiSpawns := &spawnCalls{protocol: contract.ProtocolGoogleGenerateContent}
		geminiSpawns.observe([]byte(`{"candidates":[{"content":{"parts":[{"function_call":{"name":"mcp_t3-code_delegate_task","args":{"task":"Check Gemini"}}}]}}]}`), false)
		if got := geminiSpawns.prompts(); len(got) != 1 || got[0] != "Check Gemini" {
			t.Fatalf("gemini prompts = %#v", got)
		}

		host := detectClientHost(http.Header{}, contract.ProtocolGoogleGenerateContent, map[string]json.RawMessage{
			"tools": json.RawMessage(`[{"function_declarations":[{"name":"mcp__t3_code_direct__delegate_task"}]}]`),
		})
		if host != contract.ClientHostT3Code {
			t.Fatalf("gemini host = %q, want t3_code", host)
		}
	})
}

func codexRequest(t *testing.T, stream bool, cacheKey string, input ...any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model": "public-alias", "prompt_cache_key": cacheKey, "input": input, "stream": stream,
		"tools": []any{map[string]any{"type": "function", "name": "shell"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
