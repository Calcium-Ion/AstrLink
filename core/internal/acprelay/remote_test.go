package acprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use a real process and both websocket legs. No account, home or installed
// agent is involved in this test.
type startedLog chan struct{}

func (l startedLog) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("online")) {
		l <- struct{}{}
	}
	return len(b), nil
}

type remoteFixture struct {
	hub        *Hub
	server     string
	credential string
	dir        string
}

func startRemoteFixture(t *testing.T) *remoteFixture {
	t.Helper()
	t.Setenv("ACP_RELAY_HELPER", "1")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := OpenHub(t.Context(), dir, false, testActivityStore(t))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	t.Cleanup(h.Close)
	token, err := h.change(manageRequest{Action: "worker", Access: Access{Name: "build"}})
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "workspace")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	w := &worker{profile: profile{server.URL, token}, projects: map[string]string{"project": project}, agents: map[string]Launch{"codex": {Command: os.Args[0], Args: []string{"-test.run=^TestACPBackendHelper$"}}}}
	w.agents["pi"] = Launch{clientID: "pi", Command: os.Args[0], Args: []string{"-test.run=^TestACPBackendHelper$"}, env: map[string]string{"ACP_TEST_AUTH_STATUS": "1"}}
	ready := make(startedLog, 1)
	done := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() { done <- w.serve(ctx, io.MultiWriter(ready, os.Stderr)) }()
	select {
	case <-ready:
	case err := <-done:
		stop()
		t.Fatalf("worker exited before registration: %v", err)
	case <-time.After(5 * time.Second):
		stop()
		t.Fatal("no registration")
	}
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})
	return &remoteFixture{h, server.URL, token, dir}
}
func (f *remoteFixture) grant(t *testing.T, name, mode string, review bool) profile {
	t.Helper()
	return f.agentGrant(t, "codex", name, mode, review)
}
func (f *remoteFixture) agentGrant(t *testing.T, agent, name, mode string, review bool) profile {
	t.Helper()
	secret, err := f.hub.change(manageRequest{Action: "grant", Access: Access{Name: name, Worker: "build", Agent: agent, Project: "project", Mode: mode, Review: review}})
	if err != nil {
		t.Fatal(err)
	}
	return profile{f.server, secret}
}
func TestRemoteDelegation(t *testing.T) {
	f := startRemoteFixture(t)
	client := f.grant(t, "mac", "run", true)
	other := f.grant(t, "other", "run", true)
	raw, _ := os.ReadFile(f.hub.path)
	snapshot, _ := json.Marshal(f.hub.snapshot())
	for _, key := range []string{client.Token, f.credential} {
		if bytes.Contains(raw, []byte(key)) || bytes.Contains(snapshot, []byte(key)) {
			t.Fatal("credential disclosure")
		}
	}
	secret := filepath.Join(f.dir, "token")
	if err := os.WriteFile(secret, []byte(client.Token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	locate := func(name string) (string, error) { return filepath.Join(f.dir, name+".json"), nil }
	cli := func(output, log io.Writer, args ...string) error {
		return runWithPaths(t.Context(), args, nil, output, log, func(string) (string, error) { return "", errors.New("unexpected desktop fallback") }, locate)
	}
	if err := cli(io.Discard, io.Discard, "login", f.server, "--token-file", secret, "--name", "dev"); err != nil {
		t.Fatal(err)
	}
	var list bytes.Buffer
	if err := cli(&list, io.Discard, "--remote", "dev", "list"); err != nil || !strings.Contains(list.String(), "build/codex") || !strings.Contains(list.String(), `"project":"project"`) || !strings.Contains(list.String(), `"callerReview":true`) || !strings.Contains(list.String(), `"mode":"run"`) {
		t.Fatalf("list=%s, %v", list.String(), err)
	}
	for _, op := range []string{"allow", "ask", "revoke"} {
		events := make(reviewEvents, 1)
		done := make(chan error, 1)
		var output bytes.Buffer
		args := []string{"--remote", "dev", "run", "build/codex", "--project", "project", "--caller", "pi", "--approval", "caller"}
		if op == "ask" {
			args = append(args, "--session", "session-A")
		}
		args = append(args, "--", "review")
		go func() { done <- cli(&output, events, args...) }()
		var notice reviewNotice
		select {
		case notice = <-events:
		case err := <-done:
			t.Fatal("ended before permission", err)
		case <-time.After(5 * time.Second):
			t.Fatal("no permission")
		}
		turn := f.hub.snapshot().Turns[0]
		if turn.ClientID != "pi" || turn.Agent != "codex" || turn.Worker != "build" || turn.Device != "mac" || turn.Directory != "project" || turn.Permission == nil || !turn.Permission.Caller {
			t.Fatalf("turn=%+v", turn)
		}
		if c, _, _, err := other.connect(t.Context(), hello{Mode: "permit", Ticket: notice.Ticket, Decision: "allow"}); err == nil {
			c.Close()
			t.Fatal("foreign approval accepted")
		}
		if op == "revoke" {
			id := f.hub.snapshot().Grants[0].ID
			if _, err := f.hub.change(manageRequest{Action: "revoke", Access: Access{ID: id}}); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := cli(io.Discard, io.Discard, "--remote", "dev", "permit", op, notice.Ticket); err != nil {
				t.Fatal(err)
			}
			if op == "ask" {
				p := f.hub.snapshot().Turns[0].Permission
				if p == nil || p.Caller || len(p.Options) != 2 {
					t.Fatal("missing handoff")
				}
				if err := f.hub.relay.Apply(Action{Action: "permission", Turn: turn.ID, Permission: p.ID, Option: "deny-1"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case err := <-done:
			if op == "revoke" {
				if err == nil {
					t.Fatal("revoked turn succeeded")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("turn not released")
		}
		if op == "allow" && output.String() != "allow-1\n" || op == "ask" && output.String() != "deny-1\n" {
			t.Fatalf("%s: %q", op, output.String())
		}
	}
	if err := cli(io.Discard, io.Discard, "--remote", "dev", "list"); !errors.Is(err, errCredential) {
		t.Fatalf("revoked grant: %v", err)
	}
}

func TestRemoteScopes(t *testing.T) {
	f := startRemoteFixture(t)
	client := f.grant(t, "pi", "run", false)
	for _, h := range []hello{
		{Mode: "run", Project: "project", Agent: "build/codex", Approval: "caller"},
		{Mode: "run", Project: "../other", Agent: "build/codex"},
		{Mode: "run", Project: "project", Agent: "build/other"},
		{Mode: "stdio", Project: "project", Agent: "build/codex"},
		{Mode: "permit", Decision: "allow", Ticket: newID()},
	} {
		if c, _, _, err := client.connect(t.Context(), h); err == nil {
			c.Close()
			t.Fatal("accepted call beyond grant")
		}
	}
	if c, err := client.dial(t.Context(), workerPath); err == nil {
		c.Close()
		t.Fatal("client registered as a worker")
	}
	for _, server := range []string{"http://example.com", "https://admin@example.com", "https://example.com/secret?token=x"} {
		if _, err := socketURL(server, clientPath); err == nil {
			t.Fatal("unsafe remote URL")
		}
	}
	h, err := OpenHub(t.Context(), f.dir, false, f.hub.relay.history.store)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if len(h.snapshot().Grants) != 1 || h.snapshot().Workers[0].Online {
		t.Fatal("persistent state")
	}
	if _, err = f.hub.change(manageRequest{Action: "revoke", Access: Access{ID: f.hub.snapshot().Workers[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if len(f.hub.snapshot().Grants) > 0 {
		t.Fatal("orphan grant")
	}
}

func TestRemoteEditorPermissions(t *testing.T) {
	f := startRemoteFixture(t)
	editor := f.agentGrant(t, "pi", "zed", "stdio", false)
	conn, in, _, err := editor.connect(t.Context(), hello{Mode: "stdio", Agent: "build/pi", Project: "project"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	send := func(v any) {
		t.Helper()
		if err := json.NewEncoder(conn).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	read := func() message {
		t.Helper()
		var m message
		if err := readJSON(in, &m, frameLimit); err != nil {
			t.Fatal(err)
		}
		return m
	}
	send(message{Version: "2.0", ID: json.RawMessage("1"), Method: "initialize", Params: json.RawMessage(`{"clientInfo":{"name":"Zed"},"clientCapabilities":{"terminal":true}}`)})
	read()
	send(message{Version: "2.0", ID: json.RawMessage("2"), Method: "session/new", Params: json.RawMessage(`{"cwd":"/local/private","mcpServers":[{"name":"local"}]}`)})
	if m := read(); string(m.ID) != "2" || m.Method != "" {
		t.Fatal("worker forwarded local account information")
	}
	var previous string
	for _, id := range []string{"3", "4"} {
		seen := false
		send(message{Version: "2.0", ID: json.RawMessage(id), Method: "session/prompt", Params: json.RawMessage(`{"sessionId":"session-A","prompt":[{"type":"text","text":"hi"}]}`)})
		for m := read(); ; m = read() {
			if m.Method == "session/request_permission" {
				turn := f.hub.snapshot().Turns[0]
				if turn.Directory != "project" || turn.ClientID != "zed" || turn.Permission == nil || len(turn.Permission.Options) != 0 {
					t.Fatalf("editor=%+v", turn)
				}
				if turn.ID == previous || len(turn.Steps) == 0 || turn.Steps[0].Title != turn.ID || turn.Task != "hi" {
					t.Fatal("worker did not receive the exact public call ID separately from the prompt")
				}
				previous = turn.ID
				seen = true
				send(rpcResult(m.ID, map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": "deny-1"}}))
			}
			if string(m.ID) == id {
				break
			}
		}
		if !seen {
			t.Fatal("worker skipped editor permission")
		}
	}
}
func TestRemoteStdioDrainsAfterEOF(t *testing.T) {
	f := startRemoteFixture(t)
	editor := f.grant(t, "zed", "stdio", false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, in, _, err := editor.connect(ctx, hello{Mode: "stdio", Project: "project", Agent: "build/codex"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var output bytes.Buffer
	if err := relayStdio(strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n"), &output, conn, in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"protocolVersion":1`) {
		t.Fatal("lost final editor response")
	}
}

func TestRemoteStartupError(t *testing.T) {
	f := startRemoteFixture(t)
	client := f.grant(t, "pi", "run", false)
	// The worker verified the project on registration, but it is no longer available.
	if err := os.Remove(filepath.Join(f.dir, "workspace")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if conn, _, _, err := client.connect(ctx, hello{Mode: "run", Project: "project", Agent: "build/codex"}); err == nil {
		conn.Close()
		t.Fatal("worker accepted a missing directory")
	} else if !strings.Contains(err.Error(), "could not start") || strings.Contains(err.Error(), f.dir) {
		t.Fatalf("wrong error: %v", err)
	}
}

func TestRemoteSessionIsolation(t *testing.T) {
	h, err := OpenHub(t.Context(), t.TempDir(), false, testActivityStore(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	c := &connection{setups: map[string]sessionSetup{}, directories: map[string]string{}}
	s := &remoteSession{hub: h, grant: Access{ID: "a", Project: "project"}, initialized: true}
	c.remote = s
	other := &remoteSession{hub: h, grant: Access{ID: "b", Project: "project"}, initialized: true}
	s.remember("original")
	load := message{ID: json.RawMessage("1"), Method: "session/load", Params: json.RawMessage(`{"sessionId":"original","cwd":"/client/dir"}`)}
	if other.acceptClient(c, &load) || !s.acceptClient(c, &load) {
		t.Fatal("unscoped load")
	}
	c.fromClient(load)
	prompt := message{ID: json.RawMessage("2"), Method: "session/prompt", Params: json.RawMessage(`{"sessionId":"original","prompt":[{"type":"text","text":"task"}]}`)}
	if s.acceptClient(c, &prompt) || s.acceptClient(c, &load) {
		t.Fatal("accepted unfinished setup or duplicate ID")
	}
	c.fromAgent(message{ID: load.ID, Error: &rpcError{-1, "failed"}})
	if s.acceptClient(c, &prompt) {
		t.Fatal("failed load became available")
	}
	c.fromClient(load)
	c.fromAgent(rpcResult(load.ID, map[string]any{}))
	if !s.acceptClient(c, &prompt) {
		t.Fatal("successful load unavailable")
	}
	prompt.Params = json.RawMessage(`{"sessionId":"other","SESSIONID":"original","prompt":[{"type":"text","text":"task"}]}`)
	if s.acceptClient(c, &prompt) && strings.Contains(string(prompt.Params), "other") {
		t.Fatal("forwarded unchecked session ID")
	}
}

func TestWorkerScope(t *testing.T) {
	m, err := workerMessage(message{Method: "session/new", Params: json.RawMessage(`{"cwd":"elsewhere","mcpServers":[{"command":"local"}]}`)}, "/project")
	if err != nil || strings.Contains(string(m.Params), "local") || !strings.Contains(string(m.Params), "/project") {
		t.Fatalf("setup=%s", m.Params)
	}
	if _, err := workerMessage(message{Method: "terminal/create"}, "/project"); err == nil {
		t.Fatal("accepted terminal creation")
	}
}
