package acprelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/storage/sqlite"
	"github.com/QuantumNous/astrlink/core/internal/testutil/sqliteschema"
)

// A real child process lets the tests exercise framing, session ownership,
// permission round trips and shutdown without using an account.
func TestACPBackendHelper(t *testing.T) {
	if os.Getenv("ACP_RELAY_HELPER") != "1" {
		return
	}
	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	var promptID json.RawMessage
	for {
		var m message
		if err := readJSON(in, &m, frameLimit); err != nil {
			os.Exit(0)
		}
		switch m.Method {
		case "initialize":
			_ = out.Encode(rpcResult(m.ID, map[string]any{"protocolVersion": 1}))
			if os.Getenv("ACP_TEST_AUTH_STATUS") == "1" {
				for _, method := range []string{"_auth/status_update", "auth/status_update"} {
					_ = out.Encode(message{Version: "2.0", Method: method, Params: json.RawMessage(`{"account":"local-only"}`)})
				}
			}
		case "_fixture/launch":
			_ = out.Encode(rpcResult(m.ID, map[string]any{"arg": os.Args[len(os.Args)-1], "value": os.Getenv("RELAY_FIXTURE_VALUE"), "gatewayEnv": os.Getenv("ASTRLINK_FIXTURE_PRIVATE")}))
		case "session/new":
			_ = out.Encode(rpcResult(m.ID, map[string]string{"sessionId": "session-A"}))
		case "session/load":
			_ = out.Encode(rpcResult(m.ID, map[string]any{}))
		case "session/prompt":
			promptID = m.ID
			if origin := os.Getenv("ACP_FIXTURE_GATEWAY"); origin != "" {
				req, _ := http.NewRequest("POST", origin+"/v1/messages", nil)
				for line := range strings.SplitSeq(os.Getenv("ANTHROPIC_CUSTOM_HEADERS"), "\n") {
					if key, value, ok := strings.Cut(line, ":"); ok {
						req.Header.Set(key, strings.TrimSpace(value))
					}
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					os.Exit(1)
				}
				resp.Body.Close()
				_ = out.Encode(rpcResult(promptID, map[string]string{"stopReason": "end_turn"}))
				continue
			}
			update := func(kind string, fields map[string]any) {
				fields["sessionUpdate"] = kind
				_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "session-A", "update": fields}})
			}
			if os.Getenv("ACP_RELAY_LONG_ANSWER") == "1" {
				for _, part := range []string{strings.Repeat("x", 1<<20+1), "final chunk"} {
					update("agent_message_chunk", map[string]any{"content": textBlock{"text", part}})
				}
				_ = out.Encode(rpcResult(promptID, map[string]string{"stopReason": "end_turn"}))
				continue
			}
			title := "Read relay.go"
			if dir := os.Getenv("ASTRLINK_ACP_DIR"); dir != "" {
				hook := clientHook{dir: dir}
				raw, err := os.ReadFile(hook.sessionPath("session-A"))
				var headers map[string]string
				if err != nil || json.Unmarshal(raw, &headers) != nil || !validHandle(headers[contract.ACPCallProofHeader]) {
					os.Exit(1)
				}
				title = headers[contract.ACPCallIDHeader]
			}
			update("tool_call", map[string]any{"toolCallId": "call-1", "title": title, "kind": "read", "status": "in_progress"})
			update("tool_call_update", map[string]any{"toolCallId": "call-1", "status": "completed"})
			update("tool_call_update", map[string]any{"toolCallId": "unknown", "status": "completed"})
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": "ask-1", "method": "session/request_permission", "params": map[string]any{"sessionId": "session-A", "toolCall": map[string]any{"title": "Read project file", "kind": "read", "rawInput": map[string]string{"path": "fixture.txt"}}, "options": []Option{{"allow-1", "Allow once", "allow_once"}, {"deny-1", "Deny once", "reject_once"}}}})
		case "session/cancel":
			_ = out.Encode(rpcResult(promptID, map[string]string{"stopReason": "cancelled"}))
		case "":
			var p struct{ Outcome struct{ OptionID string } }
			_ = json.Unmarshal(m.Result, &p)
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "session-A", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": textBlock{"text", p.Outcome.OptionID}}}})
			_ = out.Encode(rpcResult(promptID, map[string]string{"stopReason": "end_turn"}))
		default:
			_ = out.Encode(rpcResult(m.ID, map[string]string{"extension": m.Method}))
		}
	}
}

func testActivityStore(t *testing.T) *sqlite.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "activity.sqlite")
	sqliteschema.Seed(t, path)
	store, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func emptyRelay(t *testing.T) *Relay {
	t.Helper()
	dir := t.TempDir()
	r, err := start(t.Context(), "default", filepath.Join(dir, "relay.json"), filepath.Join(dir, "settings.json"), testActivityStore(t), resolveExecutable, drain.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func setupRelay(t *testing.T, binary, arg string) *Relay {
	t.Helper()
	r := emptyRelay(t)
	for _, id := range []string{"oi", "antigravity"} {
		if err := r.Apply(Action{Action: "add", Agent: id, Route: &RouteDraft{ID: id, Name: id, Command: binary, Args: []string{arg}}}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func fixtureRelay(t *testing.T) *Relay {
	t.Helper()
	t.Setenv("ACP_RELAY_HELPER", "1")
	return setupRelay(t, os.Args[0], "-test.run=^TestACPBackendHelper$")
}

func enableAgent(t *testing.T, r *Relay, id string, enabled bool) {
	t.Helper()
	if err := r.Apply(Action{Action: "enable", Agent: id, Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledAndUnauthenticatedCannotLaunch(t *testing.T) {
	r := fixtureRelay(t)
	h := hello{Mode: "stdio", Agent: "oi", Directory: t.TempDir()}
	if conn, _, _, err := dial(r.path, h); err == nil {
		conn.Close()
		t.Fatal("disabled agent accepted")
	}
	enableAgent(t, r, "oi", true)
	c, err := net.Dial("tcp", r.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	h.Token = "observer"
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if err := json.NewEncoder(c).Encode(h); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if n, err := c.Read(b[:]); n != 0 || err != io.EOF {
		t.Fatalf("invalid credential got %d bytes, %v", n, err)
	}
	listed, _, answer, err := dial(r.path, hello{Mode: "list"})
	if listed != nil {
		listed.Close()
	}
	if err != nil || len(answer.Agents) != 2 || !slices.ContainsFunc(answer.Agents, func(a Destination) bool { return a.ID == "oi" && a.Enabled }) {
		t.Fatalf("agent catalog: %+v, %v", answer, err)
	}
}

type permissionNotice struct{ ready chan struct{} }

func (n permissionNotice) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("permission request")) {
		select {
		case n.ready <- struct{}{}:
		default:
		}
	}
	return len(b), nil
}

func TestDelegatedPermissionAndResume(t *testing.T) {
	t.Setenv("AI_AGENT", "pi")
	r := fixtureRelay(t)
	enableAgent(t, r, "antigravity", true)
	for _, resume := range []bool{false, true} {
		args := []string{"run", "antigravity", "--cwd", t.TempDir()}
		if resume {
			args = append(args, "--session", "session-A")
		}
		args = append(args, "--", "review this change")
		var output bytes.Buffer
		notice := permissionNotice{make(chan struct{}, 1)}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		done := make(chan error, 1)
		go func() {
			done <- runCLI(ctx, args, strings.NewReader(""), &output, notice, func(string) (string, error) { return r.path, nil })
		}()
		select {
		case <-notice.ready:
		case err := <-done:
			t.Fatalf("delegate ended early: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("no permission request")
		}
		turn := r.Snapshot().Turns[0]
		if turn.Client != "Pi" || turn.ClientID != "pi" || turn.Agent != "antigravity" {
			t.Fatalf("unexpected caller or target: %+v", turn)
		}
		if turn.Task != "review this change" || turn.State != "permission" || turn.Permission == nil || len(turn.Permission.Options) != 2 || turn.Ended != nil {
			t.Fatalf("turn = %+v", turn)
		}
		if len(turn.Steps) != 1 || turn.Steps[0] != (Step{ID: "call-1", Title: "Read relay.go", Kind: "read", Status: "completed", Time: turn.Steps[0].Time}) {
			t.Fatalf("steps = %+v", turn.Steps)
		}
		action := Action{Action: "permission", Turn: turn.ID, Permission: turn.Permission.ID, Option: "unknown"}
		if err := r.Apply(action); err == nil {
			t.Fatal("accepted unknown option")
		}
		action.Option = "deny-1"
		if err := r.Apply(action); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("turn hung")
		}
		if finished := r.Snapshot().Turns[0]; output.String() != "deny-1\n" || finished.State != "completed" || finished.Ended == nil {
			t.Fatalf("answer=%q turn=%+v", output.String(), finished)
		}
		if err := r.Apply(action); err == nil {
			t.Fatal("accepted stale decision")
		}
	}
}

func TestNativeACPBothDirectionsAndCancel(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	c, reader, _, err := dial(r.path, hello{Mode: "stdio", Agent: "oi", Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	out := json.NewEncoder(c)
	call := func(id int, method string, params any) message {
		t.Helper()
		if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		var m message
		if err := readJSON(reader, &m, frameLimit); err != nil {
			t.Fatal(err)
		}
		return m
	}
	call(1, "initialize", map[string]any{"protocolVersion": 1, "clientInfo": map[string]string{"name": "Zed"}})
	if m := call(2, "_oi/example", nil); !bytes.Contains(m.Result, []byte("_oi/example")) {
		t.Fatal("extension lost")
	}
	call(3, "session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	m := call(4, "session/prompt", map[string]any{"sessionId": "session-A", "prompt": []textBlock{{"text", "review"}}})
	updates := 0
	for ; m.Method == "session/update"; updates++ {
		if err := readJSON(reader, &m, frameLimit); err != nil {
			t.Fatal(err)
		}
	}
	if m.Method != "session/request_permission" || updates != 3 {
		t.Fatalf("native messages were not forwarded: %s after %d updates", m.Method, updates)
	}
	turn := r.Snapshot().Turns[0]
	if turn.Client != "Zed" || turn.ClientID != "zed" || turn.Permission == nil || len(turn.Permission.Options) > 0 || len(turn.Steps) != 1 {
		t.Fatalf("native turn = %+v", turn)
	}
	if err := r.Apply(Action{Action: "cancel", Turn: turn.ID}); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(reader, &m, frameLimit); err != nil || !bytes.Contains(m.Result, []byte("cancelled")) {
		t.Fatalf("cancel: %+v %v", m, err)
	}
	enableAgent(t, r, "oi", false)
	var b [1]byte
	if _, err = c.Read(b[:]); err == nil {
		t.Fatal("disabled agent remained connected")
	}
}

func TestInstalledOiOffline(t *testing.T) {
	bin := os.Getenv("ASTRLINK_TEST_OI_BIN")
	if bin == "" {
		t.Skip("set ASTRLINK_TEST_OI_BIN to exercise the released oi binary")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for key, value := range map[string]string{"XDG_DATA_HOME": dir, "XDG_CONFIG_HOME": dir, "XDG_CACHE_HOME": dir, "OI_OFFLINE": "1", "OI_NO_UPDATE": "1", "OI_NO_BROWSER": "1", "OI_KEYCHAIN_FILE": filepath.Join(dir, "test-credentials"), "OI_DB": filepath.Join(dir, "oi.db"), "OI_MOCK_SCRIPT": filepath.Join(dir, "model.jsonl")} {
		t.Setenv(key, value)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.jsonl"), []byte("{\"text\":\"local ACP verified\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := setupRelay(t, bin, "rpc")
	enableAgent(t, r, "oi", true)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	var output bytes.Buffer
	err := runCLI(ctx, []string{"run", "oi", "--cwd", dir, "--", "hello"}, strings.NewReader(""), &output, io.Discard, func(string) (string, error) { return r.path, nil })
	if err != nil || !strings.Contains(output.String(), "local ACP verified") {
		t.Fatalf("answer = %q, error = %v", output.String(), err)
	}
}

func TestCustomRouteRegistrationAndLiveChanges(t *testing.T) {
	r := emptyRelay(t)
	initial := r.Snapshot()
	if len(initial.Agents) != 0 || len(initial.Candidates) == 0 {
		t.Fatal("presets must be separate from published routes")
	}
	var empty bytes.Buffer
	if err := runCLI(t.Context(), []string{"list"}, nil, &empty, io.Discard, func(string) (string, error) { return r.path, nil }); err != nil || empty.String() != "[]\n" {
		t.Fatalf("empty list: %q, %v", empty.String(), err)
	}
	t.Setenv("ACP_RELAY_HELPER", "1")
	t.Setenv("ASTRLINK_FIXTURE_PRIVATE", "gateway-only")
	id := "my-review"
	on := true
	secret := "private-fixture-value"
	privateArg := "argument with spaces and $literal"
	route := RouteDraft{ID: id, Name: "Local review", Command: os.Args[0], Args: []string{"-test.run=^TestACPBackendHelper$", "--", privateArg}, Env: map[string]*string{"RELAY_FIXTURE_VALUE": &secret}}
	if err := r.Apply(Action{Action: "add", Agent: id, Route: &route, Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	original := r.Snapshot().Agents[0]
	if !slices.Equal(original.EnvKeys, []string{"RELAY_FIXTURE_VALUE"}) {
		t.Fatal("missing environment key")
	}
	raw, err := os.ReadFile(r.settings)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(privateArg)) || bytes.Contains(raw, []byte(secret)) {
		t.Fatal("configuration stored in plaintext")
	}
	catalog, err := loadCatalog(r.settings, r.cipher)
	if err != nil || catalog[id].Env["RELAY_FIXTURE_VALUE"] != secret {
		t.Fatalf("persisted config: %v", err)
	}
	listed, _, answer, err := dial(r.path, hello{Mode: "list"})
	if err != nil {
		t.Fatal(err)
	}
	listed.Close()
	wire, _ := json.Marshal(answer)
	if bytes.Contains(wire, []byte(privateArg)) || bytes.Contains(wire, []byte("RELAY_FIXTURE_VALUE")) || len(answer.Agents) != 1 || answer.Agents[0].ID != id {
		t.Fatal("caller discovery must only expose public route metadata")
	}
	connect := func() (net.Conn, *bufio.Reader) {
		t.Helper()
		c, reader, _, err := dial(r.path, hello{Mode: "stdio", Agent: id, Directory: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		return c, reader
	}
	check := func(c net.Conn, reader *bufio.Reader, arg, value string) {
		t.Helper()
		if err := json.NewEncoder(c).Encode(message{Version: "2.0", Method: "_fixture/launch", ID: json.RawMessage(`1`)}); err != nil {
			t.Fatal(err)
		}
		var response message
		var got struct{ Arg, Value, GatewayEnv string }
		if err := readJSON(reader, &response, frameLimit); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(response.Result, &got) != nil || got.Arg != arg || got.Value != value || got.GatewayEnv != "" {
			t.Fatalf("launch failed to preserve arguments and environment isolation: %+v", got)
		}
	}
	old, oldIn := connect()
	check(old, oldIn, privateArg, secret)
	route.Args[2] = "second argument"
	route.Env = nil
	edit := Action{Action: "update", Agent: id, Route: &route, Revision: original.Revision}
	if err := r.Apply(edit); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(edit); err == nil {
		t.Fatal("accepted stale edit")
	}
	fresh, freshIn := connect()
	check(fresh, freshIn, "second argument", secret)
	check(old, oldIn, privateArg, secret)
	route.Env = map[string]*string{"RELAY_FIXTURE_VALUE": nil}
	edit.Revision = r.Snapshot().Agents[0].Revision
	if err := r.Apply(edit); err != nil {
		t.Fatal(err)
	}
	if len(r.Snapshot().Agents[0].EnvKeys) != 0 {
		t.Fatal("environment override not removed")
	}
	// Probe uses a real process and exchanges initialize, without session/new.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	launch, _ := r.routes[id].launch(r.locate)
	if _, err := probeAgent(ctx, r.routes[id], launch); err != nil {
		t.Fatal(err)
	}
	if len(r.Snapshot().Turns) != 0 {
		t.Fatal("probing created a turn")
	}
	if err := r.Apply(Action{Action: "remove", Agent: id, Revision: r.Snapshot().Agents[0].Revision}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []net.Conn{old, fresh} {
		var next [1]byte
		if _, err := c.Read(next[:]); err != io.EOF {
			t.Fatalf("removed route remained connected: %v", err)
		}
	}
	if err := r.Apply(edit); err == nil || len(r.destinations()) != 0 {
		t.Fatal("removed route still registered")
	}
}

func TestLegacyFlagsAreReadAsRoutes(t *testing.T) {
	r := emptyRelay(t)
	if err := os.WriteFile(r.settings, []byte(`{"oi":true,"antigravity":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	routes, err := loadCatalog(r.settings, r.cipher)
	if err != nil || !routes["oi"].Enabled || routes["antigravity"].Enabled || routes["oi"].Args[0] != "rpc" {
		t.Fatalf("migrate enable flags: %v", err)
	}
}

// This optional smoke test uses the released agy with a disposable profile.
// Only the native ACP initialize request is sent; the account is not used.
func TestInstalledAntigravityHandshake(t *testing.T) {
	bin := os.Getenv("ASTRLINK_TEST_AGY_BIN")
	if bin == "" {
		t.Skip("set ASTRLINK_TEST_AGY_BIN to exercise the official agy executable")
	}
	r := emptyRelay(t)
	dir := t.TempDir()
	// Child-only settings; the caller's profile and project never enter this session.
	env := map[string]*string{"HOME": &dir, "USERPROFILE": &dir, "XDG_CONFIG_HOME": &dir, "XDG_DATA_HOME": &dir, "XDG_CACHE_HOME": &dir}
	id := "temporary-agy"
	on := true
	if err := r.Apply(Action{Action: "add", Agent: id, Enabled: &on, Route: &RouteDraft{ID: id, Name: "Antigravity", Command: bin, Args: []string{"acp"}, Env: env}}); err != nil {
		t.Fatal(err)
	}
	c, reader, _, err := dial(r.path, hello{Mode: "stdio", Agent: id, Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	client := delegate{in: reader, out: json.NewEncoder(c), text: &out, log: io.Discard}
	result, err := client.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		ProtocolVersion int
		AgentInfo       struct{ Name, Version string }
	}
	if err = json.Unmarshal(result, &response); err != nil || response.ProtocolVersion != 1 {
		t.Fatalf("invalid initialize response: %v", err)
	}
	t.Logf("ACP v%d · %s %s", response.ProtocolVersion, response.AgentInfo.Name, response.AgentInfo.Version)
}
