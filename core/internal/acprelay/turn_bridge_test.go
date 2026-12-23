package acprelay

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
)

func TestMain(m *testing.M) {
	if code, handled := RunClientBridge(); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// Stand in for the two CLI protocols. Echo the actual per-turn values
// received by the child, never reading the relay's private directory.
func TestTurnBridgeChild(t *testing.T) {
	if os.Getenv("ACP_TEST_CHILD") == "" {
		return
	}
	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	var headers map[string]string
	for {
		line, err := readFrame(in, frameLimit)
		if err != nil {
			os.Exit(0)
		}
		frame := ojson.ParseBytes(line)
		switch {
		case frame.Get("method").Str == "thread/start":
			_ = out.Encode(map[string]any{"id": frame.Get("id").Int(), "result": map[string]any{
				"modelProvider": frame.Get("params.modelProvider").Str,
				"thread":        map[string]string{"id": frame.Get("params.key").Str},
			}})
			continue
		case frame.Get("method").Str == "turn/start":
			headers = nil
			_ = json.Unmarshal([]byte(frame.Get("params.responsesapiClientMetadata").Raw), &headers)
		case frame.Get("request.subtype").Str == "apply_flag_settings":
			headers = map[string]string{}
			for l := range strings.SplitSeq(frame.Get("request.settings.env.ANTHROPIC_CUSTOM_HEADERS").Str, "\n") {
				if k, v, ok := strings.Cut(l, ": "); ok {
					headers[k] = v
				}
			}
			_ = out.Encode(map[string]any{"type": "control_response", "response": map[string]string{"request_id": frame.Get("request_id").Str, "subtype": "success"}})
			continue
		}
		_ = out.Encode(map[string]any{"pid": os.Getpid(), "headers": headers, "message": json.RawMessage(line)})
	}
}

func TestACPReusedClientRotatesCall(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			key, args := "CODEX_PATH", []string{"app-server"}
			if client == "claude" {
				key, args = "CLAUDE_CODE_EXECUTABLE", []string{"--input-format", "stream-json"}
			}
			adapter := fixtureCmd(t, map[string]string{
				".codex/config.toml":    "[model_providers.local]\nbase_url='" + fixtureGateway + "/v1'\n[model_providers.other]\nbase_url='https://external.invalid'\n",
				".claude/settings.json": `{"env":{"ANTHROPIC_BASE_URL":"` + fixtureGateway + `"}}`,
			}, key+"="+self, "ACP_TEST_CHILD=1", "ANTHROPIC_CUSTOM_HEADERS=X-Other: keep")
			tag, hook := configureClient(adapter, client, fixtureGateway, nil)
			if tag != nil || hook == nil || hook.single {
				t.Fatal("expected per-prompt launch")
			}
			defer hook.close()
			cmd := exec.CommandContext(t.Context(), launchEnv(adapter)[key], append([]string{"-test.run=^TestTurnBridgeChild$", "--"}, args...)...)
			cmd.Dir, cmd.Env, cmd.Stderr = adapter.Dir, adapter.Env, os.Stderr
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = stdin.Close()
				_, _ = io.Copy(io.Discard, stdout)
				if err := cmd.Wait(); err != nil {
					t.Error(err)
				}
			}()
			in := bufio.NewReader(stdout)
			exchange := func(input string) ojson.Result {
				t.Helper()
				if _, err := io.WriteString(stdin, input+"\n"); err != nil {
					t.Fatal(err)
				}
				line, err := readFrame(in, frameLimit)
				if err != nil {
					t.Fatal(err)
				}
				return ojson.ParseBytes(line)
			}
			const session = "repeat"
			var prompt, textPath string
			if client == "codex" {
				exchange(`{"method":"thread/start","id":1,"params":{"modelProvider":"local","key":"repeat"}}`)
				exchange(`{"method":"thread/start","id":2,"params":{"modelProvider":"other","key":"external"}}`)
				prompt = `{"method":"turn/start","id":3,"params":{"threadId":"repeat","responsesapiClientMetadata":{"X-Other":"keep"},"input":[{"type":"text","text":"same task"}]}}`
				textPath = "message.params.input.0.text"
			} else {
				prompt = `{"type":"user","session_id":"repeat","message":{"role":"user","content":"same task"}}`
				textPath = "message.message.content"
			}
			r := emptyRelay(t)
			c := &connection{hello: hello{Mode: "stdio", Agent: client}, relay: r, hook: hook}
			var pid int64
			var previous callTag
			for range 2 {
				turn := r.addTurn(c, "3", session, "", "same task")
				got := exchange(prompt)
				if pid == 0 {
					pid = got.Get("pid").Int()
				}
				if pid == 0 || got.Get("pid").Int() != pid || got.Get(textPath).Str != "same task" || got.Get("headers.X-Other").Str != "keep" {
					t.Fatal("child restarted, private control response visible, or client data changed")
				}
				tag := callTag{got.Get("headers." + contract.ACPCallIDHeader).Str, got.Get("headers." + contract.ACPCallProofHeader).Str}
				if tag.ID != turn.ID || tag.ID == previous.ID || tag.Proof == previous.Proof || !r.ValidACPCall(tag.ID, tag.Proof) {
					t.Fatal("missing fresh ID and proof")
				}
				if client == "codex" {
					hook.prompt(newID(), "external")
					other := exchange(strings.Replace(prompt, "repeat", "external", 1))
					hook.end("external")
					if other.Get("headers." + contract.ACPCallIDHeader).Exists() {
						t.Fatal("tagged external provider")
					}
				}
				r.finish(turn, "completed")
				previous = tag
				if r.ValidACPCall(tag.ID, tag.Proof) || exchange(prompt).Get("headers."+contract.ACPCallIDHeader).Exists() {
					t.Fatal("credentials survived turn completion")
				}
			}
		})
	}
}

func TestACPCodexThreadIsolation(t *testing.T) {
	b := &turnBridge{
		hook:   clientHook{dir: t.TempDir()},
		config: bridgeConfig{Key: "CODEX_PATH", Providers: []string{"local"}},
	}
	first := b.hook.prompt(newID(), "first")
	second := b.hook.prompt(newID(), "second")
	if first == nil || second == nil {
		t.Fatal("missing credentials")
	}
	// Both threads are active and their setup replies arrive out of order.
	b.input([]byte(`{"id":1,"method":"thread/resume","params":{"threadId":"first"}}`), io.Discard)
	b.input([]byte(`{"id":2,"method":"thread/start","params":{}}`), io.Discard)
	b.output([]byte(`{"id":2,"result":{"thread":{"id":"second"},"modelProvider":"local"}}`))
	b.output([]byte(`{"id":1,"result":{"thread":{"id":"first"},"modelProvider":"local"}}`))
	check := func(thread, want string) {
		t.Helper()
		line := []byte(`{"method":"turn/start","params":{"threadId":"` + thread + `","input":[]}}` + "\n")
		out := b.input(line, io.Discard)
		if id := ojson.GetBytes(out, "params.responsesapiClientMetadata."+contract.ACPCallIDHeader).Str; id != want {
			t.Errorf("thread %s got wrong call ID", thread)
		}
	}
	check("first", first.ID)
	check("second", second.ID)
	b.output([]byte(`{"method":"thread/closed","params":{"threadId":"first"}}`))
	check("first", "")
	b.input([]byte(`{"id":3,"method":"thread/resume","params":{"threadId":"second","config":{"model_providers.local.base_url":"https://other.invalid"}}}`), io.Discard)
	b.output([]byte(`{"id":3,"result":{"thread":{"id":"second"},"modelProvider":"local"}}`))
	check("second", "")
}

func TestACPClaudeSDKOverrideIsUnchanged(t *testing.T) {
	b := &turnBridge{hook: clientHook{dir: t.TempDir()}, config: bridgeConfig{Key: "CLAUDE_CODE_EXECUTABLE"}}
	if b.hook.prompt(newID(), "active") == nil {
		t.Fatal("missing credentials")
	}
	var control strings.Builder
	for _, line := range []string{
		`{"type":"control_request","request":{"subtype":"initialize","settings":{"env":{"ANTHROPIC_BASE_URL":"https://other.invalid"}}}}`,
		`{"type":"user","session_id":"active","message":{"content":"hello"}}`,
	} {
		if string(b.input([]byte(line), &control)) != line || control.Len() != 0 {
			t.Fatal("changed client-supplied provider or credentials")
		}
	}
}
