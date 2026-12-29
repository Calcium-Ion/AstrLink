package acprelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
)

// Exercise the real launcher parser, relay socket and duplex stdio with a
// local test process. An empty request reads the next notification/response.
func roleClient(t *testing.T, r *Relay) func(string) message {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	client, launcher := net.Pipe()
	done := make(chan error, 1)
	go func() {
		defer launcher.Close()
		done <- runCLI(ctx, []string{"--instance", "default", "stdio", "--role", "review"}, launcher, launcher, io.Discard, func(string) (string, error) { return r.path, nil })
	}()
	t.Cleanup(func() {
		client.Close()
		cancel()
		<-done
	})
	reader := bufio.NewReader(client)
	call := func(raw string) message {
		t.Helper()
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))
		if raw != "" {
			if _, err := io.WriteString(client, raw+"\n"); err != nil {
				t.Fatal(err)
			}
		}
		var m message
		if err := readJSON(reader, &m, frameLimit); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"Lody"},"clientCapabilities":{"fs":{"readTextFile":true}}}}`); string(m.ID) != "1" || m.Error != nil {
		t.Fatalf("initialize: %+v", m)
	}
	return call
}

const roleNew = `{"jsonrpc":"2.0","id":"new","method":"session/new","params":{"cwd":"/workspace","mcpServers":[]}}`
const rolePrompt = `{"jsonrpc":"2.0","id":7,"method":"session/prompt","params":{"sessionId":"role-session","prompt":[{"type":"image","data":"YQ==","mimeType":"image/png"},{"type":"text","text":"review","_meta":{"test":"keep"}}],"_meta":{"case":123456789123456789}}}`

func TestStdioRoleNegotiatesAndKeepsOriginalTurn(t *testing.T) {
	r, path := roleRelay(t)
	call := roleClient(t, r)
	m := call(roleNew)
	var cfg sessionConfig
	want := SessionSettings{Model: "large", Mode: "read-only", Effort: "high"}
	if string(m.ID) != `"new"` || json.Unmarshal(m.Result, &cfg) != nil || cfg.capabilities().Current != want || !bytes.Contains(m.Result, []byte(`"name":"xhigh"`)) {
		t.Fatalf("expected verified settings on original response: %s, %s, %+v", m.ID, m.Result, m.Error)
	}
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"role-session","configId":"pick","value":"small"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"session/set_mode","params":{"sessionId":"role-session","modeId":"plan"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"session/set_model","params":{"sessionId":"role-session","modelId":"small"}}`,
		strings.Replace(rolePrompt, "role-session", "foreign", 1),
	} {
		if got := call(raw); got.Error == nil {
			t.Fatal("unexpected override or foreign prompt", got)
		}
	}
	first := r.Snapshot().Roles[0].Role
	check := func(instructions, rev string) {
		t.Helper()
		if got := call(rolePrompt); got.Method != "session/update" {
			t.Fatalf("missing update: %+v", got)
		}
		if got := call(""); string(got.ID) != "7" || got.Error != nil {
			t.Fatal(got)
		}
		body, err := os.ReadFile(path)
		if err != nil || ojson.GetBytes(body, "prompt.0.text").Str != instructions+"\n\n" || ojson.GetBytes(body, "prompt.1.data").Str != "YQ==" || ojson.GetBytes(body, "prompt.2._meta.test").Str != "keep" || ojson.GetBytes(body, "_meta.case").Raw != "123456789123456789" {
			t.Fatalf("unexpected role prompt: %s %v", body, err)
		}
		got := r.Snapshot().Turns[0]
		if got.Task != "review" || got.Directory != "/workspace" || got.Client != "Lody" || got.Role == nil || got.Role.Revision != rev || got.Role.Reported != want || got.Role.State != "verified" || got.Role.Approval != "" {
			t.Fatalf("wrong activity: %+v, role %+v", got, got.Role)
		}
	}
	check(first.Instructions, first.Revision)
	edited := first
	edited.Instructions = "edited instructions"
	saveTestRole(t, r, edited)
	check(first.Instructions, first.Revision)
	if got := call(`{"jsonrpc":"2.0","id":8,"method":"session/load","params":{"sessionId":"role-session","cwd":"/workspace","mcpServers":[]}}`); string(got.ID) != "8" || got.Error != nil {
		t.Fatal(got)
	}
	next := r.Snapshot().Roles[0].Role
	check(next.Instructions, next.Revision)
	if r.Snapshot().Turns[2].Role.Revision != first.Revision {
		t.Fatal("old receipt changed")
	}
	next.Enabled = false
	saveTestRole(t, r, next)
	if got := call(rolePrompt); got.Error == nil {
		t.Fatal("disabled role accepted")
	}
}

func TestStdioRoleMismatchBlocksDelivery(t *testing.T) {
	r, path := roleRelay(t)
	t.Setenv("ROLE_MISMATCH", "yes")
	call := roleClient(t, r)
	if m := call(roleNew); string(m.ID) != `"new"` || m.Error == nil || !strings.Contains(m.Error.Message, "thought_level") {
		t.Fatalf("bad failure: %+v", m)
	}
	if m := call(rolePrompt); m.Error == nil {
		t.Fatal("unverified session accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(r.Snapshot().Turns) != 0 {
		t.Fatal("unverified task reached executor or history", err)
	}
}

func TestStdioRoleClientOwnsPermissions(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	saveTestRole(t, r, Role{ID: "review", Name: "Review", Executor: "oi", Approval: "auto", Enabled: true, WhenToUse: "check"})
	call := roleClient(t, r)
	if m := call(`{"jsonrpc":"2.0","id":2,"method":"_fixture/custom","params":{}}`); !bytes.Contains(m.Result, []byte("_fixture/custom")) {
		t.Fatal("extension lost")
	}
	if m := call(`{"jsonrpc":"2.0","id":3,"method":"session/load","params":{"sessionId":"session-A","cwd":"/project","mcpServers":[]}}`); m.Error != nil {
		t.Fatal(m.Error)
	}
	for i := 0; i < 2; i++ {
		m := call(strings.Replace(rolePrompt, "role-session", "session-A", 1))
		for m.Method == "session/update" {
			m = call("")
		}
		turn := r.Snapshot().Turns[0]
		if m.Method != "session/request_permission" || string(m.ID) != `"ask-1"` || turn.Permission == nil || len(turn.Permission.Options) != 0 || turn.Role.Approval != "" {
			t.Fatal("permission not owned by client", m, turn)
		}
		if i == 0 {
			m = call(`{"jsonrpc":"2.0","id":"ask-1","result":{"outcome":{"outcome":"selected","optionId":"deny-1"}}}`)
			if !bytes.Contains(m.Params, []byte("deny-1")) {
				t.Fatal("host decision lost", m)
			}
			m = call("")
		} else {
			m = call(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"session-A"}}`)
			if !bytes.Contains(m.Result, []byte("cancelled")) {
				t.Fatal("cancel lost", m)
			}
		}
		if string(m.ID) != "7" || m.Error != nil {
			t.Fatal(m)
		}
	}
}

func TestStdioRoleRequiresOneLocalUnrestrictedExecutor(t *testing.T) {
	r, _ := roleRelay(t)
	saveTestRole(t, r, Role{ID: "off", Name: "Other", Executor: "oi", Approval: "manual", WhenToUse: "check"})
	saveTestRole(t, r, Role{ID: "team", Name: "Team", Members: []string{"review", "off"}, Enabled: true, WhenToUse: "group"})
	for _, args := range [][]string{
		{"stdio", "--role"}, {"stdio", "--role", "off"}, {"stdio", "--role", "missing"}, {"stdio", "--role", "team"},
		{"stdio", "--role", "review", "--model", "large"}, {"stdio", "--role", "review", "--approval", "caller"},
		{"--remote", "server", "stdio", "--role", "review", "--project", "x"},
	} {
		if _, err := roleCLI(t, r, "", args...); err == nil {
			t.Fatal(args)
		}
	}
	dir := t.TempDir()
	for _, h := range []hello{{Agent: "oi", Role: &RoleRequest{ID: "review"}}, {Role: &RoleRequest{ID: "review", Effort: "low"}}, {Role: &RoleRequest{ID: "review"}, Approval: "auto"}} {
		h.Mode, h.Directory = "stdio", dir
		if conn, _, _, err := dial(r.path, h); err == nil {
			conn.Close()
			t.Fatal(h)
		}
	}
	r.mu.Lock()
	route := r.routes["oi"]
	route.Projects = []string{dir}
	r.routes["oi"] = route
	r.mu.Unlock()
	if _, err := roleCLI(t, r, "", "stdio", "--role", "review", "--cwd", dir); err == nil || !strings.Contains(err.Error(), "delegated") {
		t.Fatal(err)
	}
}

func TestStdioRoleMirroredThinkingLevel(t *testing.T) {
	want := SessionSettings{Effort: "xhigh"}
	cfg, err := newConfiguration("s", json.RawMessage(piSession), want)
	if err != nil {
		t.Fatal(err)
	}
	role := &stdioRole{run: RoleRun{Requested: want}}
	setup := roleSetup{sessionConfiguration: cfg, role: role}
	const update = `{"configOptions":[{"type":"select","id":"thought_level","currentValue":"xhigh"}]}`
	if err := setup.apply(json.RawMessage(update)); err != nil {
		t.Fatal(err)
	}
	setup.rememberOptions([]byte(update))
	reply := frame{raw: []byte(`{"jsonrpc":"2.0","id":1,"result":` + piSession + `}`)}
	if err := setup.finish(&reply); err != nil {
		t.Fatal(err)
	}
	if role.run.Reported != want || ojson.GetBytes(reply.raw, "result.modes.currentModeId").Str != "xhigh" {
		t.Fatalf("wrong receipt or legacy client response: %+v %s", role.run.Reported, reply.raw)
	}
	roles := newStdioRoles()
	roles.ready["s"] = role
	role.changed(json.RawMessage(update))
	for _, raw := range []string{
		`{"id":2,"method":"session/set_mode","params":{"sessionId":"s","modeId":"low"}}`,
		`{"id":3,"method":"session/set_config_option","params":{"sessionId":"s","configId":"thought_level","value":"low"}}`,
	} {
		var f frame
		if err := json.Unmarshal([]byte(raw), &f.m); err != nil {
			t.Fatal(err)
		}
		if err := roles.beforeClient(&connection{}, &f); err == nil {
			t.Fatalf("overrode the role's effort: %s", raw)
		}
	}
	role.changed(json.RawMessage(`{"currentModeId":"low"}`))
	if role.matches() || role.run.Reported != (SessionSettings{Effort: "low"}) {
		t.Fatalf("unexpected mode update: %+v", role.run.Reported)
	}
	role.changed(json.RawMessage(`{"configOptions":[]}`))
	role.changed(json.RawMessage(`{"currentModeId":"xhigh"}`))
	if role.matches() {
		t.Fatal("legacy notification confirmed a missing thinking selector")
	}
	role.changed(json.RawMessage(update))
	if !role.matches() {
		t.Fatal("restored thinking selector did not confirm the role")
	}
}

func TestStdioRoleInterleavedSetupsAndUpdates(t *testing.T) {
	r, _ := roleRelay(t)
	v := r.Snapshot().Roles[0].Role
	v.SessionSettings = SessionSettings{Mode: "read-only"}
	saveTestRole(t, r, v)
	h := hello{Mode: "stdio", Directory: t.TempDir(), Role: &RoleRequest{ID: "review"}}
	if err := r.bindStdioRole(&h); err != nil {
		t.Fatal(err)
	}
	c := &connection{hello: h, relay: r, roles: newStdioRoles(), setups: map[string]sessionSetup{"1": {session: "old"}, "2": {}}}
	var stdin bytes.Buffer
	deliver := func(raw string, held bool) frame {
		t.Helper()
		f := frame{raw: []byte(raw + "\n")}
		if err := json.Unmarshal(f.raw, &f.m); err != nil {
			t.Fatal(err)
		}
		if got, err := c.roles.receive(c, &stdin, &f); err != nil || got != held {
			t.Fatalf("held=%v err=%v frame=%s", got, err, f.raw)
		}
		return f
	}
	request := func(method, session string) message {
		t.Helper()
		var m message
		if json.Unmarshal(stdin.Bytes(), &m) != nil || m.Method != method || ojson.GetBytes(m.Params, "sessionId").Str != session {
			t.Fatalf("wrong config request %s", stdin.String())
		}
		stdin.Reset()
		return m
	}
	deliver(`{"jsonrpc":"2.0","id":1,"result":{"modes":{"currentModeId":"plan","availableModes":[{"id":"read-only","name":"Inspect"}]},"_meta":{"original":true}}}`, true)
	old := request("session/set_mode", "old")
	deliver(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"new","configOptions":[{"id":"mode","type":"select","currentValue":"plan","options":[{"value":"read-only"}]}]}}`, true)
	next := request("session/set_config_option", "new")
	// An agent can issue a callback with the same ID as a client call.
	deliver(`{"jsonrpc":"2.0","id":2,"method":"fs/read_text_file","params":{"sessionId":"new","path":"example"}}`, false)
	deliver(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old","update":{"sessionUpdate":"current_mode_update","currentModeId":"read-only"}}}`, false)
	deliver(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"new","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"mode","type":"select","currentValue":"read-only","_meta":{"custom":true}}]}}}`, false)
	reply := func(req message) frame {
		return deliver(`{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{}}`, false)
	}
	if f := reply(next); string(f.m.ID) != "2" || !ojson.GetBytes(f.raw, "result.configOptions.0._meta.custom").Bool() || len(c.roles.ready) != 1 || c.roles.ready["old"] != nil {
		t.Fatalf("new: %s", f.raw)
	}
	if f := reply(old); string(f.m.ID) != "1" || ojson.GetBytes(f.raw, "result.modes.currentModeId").Str != "read-only" || !ojson.GetBytes(f.raw, "result._meta.original").Bool() || len(c.roles.pending) != 0 {
		t.Fatalf("old: %s", f.raw)
	}
	// Mode drift in one session must not disable another, and unpinned
	// settings remain under the host's control.
	deliver(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old","update":{"sessionUpdate":"current_mode_update","currentModeId":"plan"}}}`, false)
	client := func(raw string) error {
		t.Helper()
		f := frame{raw: []byte(raw + "\n")}
		if err := json.Unmarshal(f.raw, &f.m); err != nil {
			t.Fatal(err)
		}
		return c.roles.beforeClient(c, &f)
	}
	if err := client(strings.Replace(rolePrompt, "role-session", "old", 1)); err == nil {
		t.Fatal("accepted unexpected legacy mode change")
	}
	if err := client(strings.Replace(rolePrompt, "role-session", "new", 1)); err != nil {
		t.Fatal(err)
	}
	if err := client(`{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"new","configId":"level","value":"high"}}`); err != nil {
		t.Fatal(err)
	}
	deliver(`{"jsonrpc":"2.0","id":3,"result":{"configOptions":[{"id":"mode","type":"select","currentValue":"plan"}]}}`, false)
	if err := client(strings.Replace(rolePrompt, "role-session", "new", 1)); err == nil {
		t.Fatal("accepted unexpected select mode change")
	}
}
