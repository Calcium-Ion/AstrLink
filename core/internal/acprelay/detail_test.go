package acprelay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFullTranscriptAndClear(t *testing.T) {
	r := emptyRelay(t)
	c := &connection{hello: hello{Mode: "stdio", Client: "Codex", Agent: "pi"}, name: "Pi", relay: r, prompts: map[string]*turn{}}
	task := "  " + strings.Repeat("完整内容 ", 100) + "\n"
	params, _ := json.Marshal(map[string]any{"sessionId": "first", "prompt": []textBlock{{"text", task}, {"text", "尾部"}}})
	c.fromClient(message{Method: "session/prompt", ID: json.RawMessage("1"), Params: params})
	first := c.prompts["1"]
	send := func(event map[string]any) {
		raw, err := json.Marshal(map[string]any{"sessionId": "first", "update": event})
		if err != nil {
			t.Fatal(err)
		}
		c.fromAgent(message{Method: "session/update", Params: raw})
	}
	title := strings.Repeat("a", 640)
	for i := range 47 {
		send(map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprint(i), "title": title, "rawInput": map[string]int{"line": i}})
	}
	send(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "0", "status": "completed", "rawOutput": "first step result"})
	for _, text := range []string{"answer\n", "part 2  "} {
		send(map[string]any{"sessionUpdate": "agent_message_chunk", "content": textBlock{"text", text}})
	}
	send(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": textBlock{"text", "not a reply"}})
	check := func(relay *Relay) {
		t.Helper()
		rec := httptest.NewRecorder()
		relay.Management(rec, httptest.NewRequest(http.MethodGet, "/?view=detail&turn="+first.ID, nil))
		var d CallDetail
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.Task != task+"尾部" || d.Reply != "answer\npart 2  " || len(d.Steps) != 47 || d.Steps[0].Status != "completed" || d.Steps[0].Title != title || len(d.Updates["0"]) != 2 || !strings.Contains(string(d.Updates["0"][1]), "first step result") {
			t.Fatalf("incomplete transcript: %d %d steps, %q", rec.Code, len(d.Steps), d.Reply)
		}
	}
	check(r)
	c.fromAgent(rpcResult(json.RawMessage("1"), map[string]string{"stopReason": "end_turn"}))
	r.Close()
	next, err := start(t.Context(), r.instance, r.path, r.settings, r.cipher, r.locate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	check(next)
	summary, _ := json.Marshal(next.Snapshot())
	if strings.Contains(string(summary), "part 2") || strings.Contains(string(summary), "尾部") || strings.Contains(string(summary), "first step result") {
		t.Fatal("poll leaked full transcript")
	}
	active := next.addTurn(c, "2", "second", "/project", "running")
	if err := next.Apply(Action{Action: "clearHistory"}); err != nil {
		t.Fatal(err)
	}
	if view := next.Snapshot(); view.Activity.Total != 1 || len(view.Turns) != 1 || view.Turns[0].ID != active.ID {
		t.Fatalf("cleared live call: %+v", view.Turns)
	}
	if _, err := next.detail(t.Context(), first.ID); err == nil {
		t.Fatal("cleared transcript still accessible")
	}
	next.finish(active, "failed")
	if d, err := next.detail(t.Context(), active.ID); err != nil || d.State != "failed" {
		t.Fatalf("live call lost: %v", err)
	}
}

func TestInterruptedCallRecoversCheckpointAndAttachments(t *testing.T) {
	r := emptyRelay(t)
	c := &connection{relay: r, prompts: map[string]*turn{}}
	c.fromClient(message{Method: "session/prompt", ID: json.RawMessage("1"), Params: json.RawMessage(`{"sessionId":"s","prompt":[{"type":"resource_link","name":"input.txt"}]}`)})
	call := c.prompts["1"]
	for _, params := range []string{
		`{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"missing-start","status":"failed","rawOutput":"unavailable"}}`,
		`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"partial answer"}}}`,
		`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"resource_link","name":"output.txt"}}}`,
	} {
		c.fromAgent(message{Method: "session/update", Params: json.RawMessage(params)})
	}
	r.mu.Lock()
	r.checkpointLocked()
	r.mu.Unlock()
	r.Close()
	next, err := start(t.Context(), r.instance, r.path, r.settings, r.cipher, r.locate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	d, err := next.detail(t.Context(), call.ID)
	if err != nil || d.State != "cancelled" || d.Ended == nil || d.Reply != "partial answer" ||
		len(d.Updates["missing-start"]) != 1 || len(d.Steps) != 1 ||
		len(d.TaskAttachments) != 1 || !strings.Contains(string(d.TaskAttachments[0]), "input.txt") ||
		len(d.ReplyAttachments) != 1 || !strings.Contains(string(d.ReplyAttachments[0]), "output.txt") {
		t.Fatalf("lost interrupted transcript: %+v, %v", d, err)
	}
}
