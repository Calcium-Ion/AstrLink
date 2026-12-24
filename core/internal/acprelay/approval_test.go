package acprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

type reviewEvents chan reviewNotice

func (events reviewEvents) Write(line []byte) (int, error) {
	var event struct {
		Event   string
		Request reviewNotice
	}
	if err := json.Unmarshal(line, &event); err != nil {
		return 0, err
	}
	switch event.Event {
	case "permission":
		events <- event.Request
	case "session", "tool":
	default:
		return 0, fmt.Errorf("unexpected event: %s", line)
	}
	return len(line), nil
}

func TestCallerReviewsLiveRun(t *testing.T) {
	t.Setenv("AI_AGENT", "codex")
	for _, choice := range []string{"allow", "deny", "ask", "expire", "cancel"} {
		t.Run(choice, func(t *testing.T) {
			r := fixtureRelay(t)
			enableAgent(t, r, "oi", true)
			find := func(string) (string, error) { return r.path, nil }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events := make(reviewEvents, 1)
			var output bytes.Buffer
			done := make(chan error, 1)
			args := []string{"run", "oi", "--caller", "Pi", "--approval", "caller", "--cwd", t.TempDir(), "--", "check this file"}
			go func() { done <- runCLI(ctx, args, nil, &output, events, find) }()
			var notice reviewNotice
			select {
			case notice = <-events:
			case err := <-done:
				t.Fatalf("run finished before review: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("no review event")
			}
			if len(notice.Ticket) != 48 || notice.Tool.Kind != "read" || !bytes.Contains(notice.Tool.RawInput, []byte("fixture.txt")) || !slices.Equal(notice.Choices, []string{"allow", "deny", "ask"}) || !notice.Expires.After(time.Now()) {
				t.Fatalf("review = %+v", notice)
			}
			snapshot := r.Snapshot()
			turn := snapshot.Turns[0]
			if turn.Client != "Pi" || turn.ClientID != "pi" {
				t.Fatalf("explicit caller lost to inherited environment: %q", turn.Client)
			}
			if turn.State != "permission" || turn.Permission == nil || !turn.Permission.Caller || len(turn.Permission.Options) > 0 {
				t.Fatalf("unexpected desktop review: %+v", turn.Permission)
			}
			raw, _ := json.Marshal(snapshot)
			if bytes.Contains(raw, []byte(notice.Ticket)) || bytes.Contains(raw, []byte("fixture.txt")) {
				t.Fatal("private caller review leaked to the desktop")
			}
			desktop := Action{Action: "permission", Turn: turn.ID, Permission: turn.Permission.ID, Option: "deny-1"}
			if err := r.Apply(desktop); err == nil {
				t.Fatal("two reviewers could answer concurrently")
			}
			permit := func(action, ticket string) error {
				return runCLI(ctx, []string{"permit", action, ticket}, nil, io.Discard, io.Discard, find)
			}
			if permit("allow", newID()) == nil || permit("allow", turn.Permission.ID) == nil {
				t.Fatal("accepted a forged or public request ID")
			}
			switch choice {
			case "cancel":
				if err := r.Apply(Action{Action: "cancel", Turn: turn.ID}); err != nil {
					t.Fatal(err)
				}
			case "expire":
				r.mu.Lock()
				r.recent[0].pending[0].until = time.Now().Add(-time.Second)
				r.mu.Unlock()
			default:
				if err := permit(choice, notice.Ticket); err != nil {
					t.Fatal(err)
				}
			}
			if permit("allow", notice.Ticket) == nil {
				t.Fatal("accepted stale ticket")
			}
			if choice == "ask" || choice == "expire" {
				p := r.Snapshot().Turns[0].Permission
				if p == nil || p.Caller || len(p.Options) != 2 {
					t.Fatalf("handoff = %+v", p)
				}
				if err := r.Apply(desktop); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if choice == "cancel" {
					if err == nil {
						t.Fatal("cancelled run succeeded")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("review did not resume run")
			}
			want := "deny-1\n"
			if choice == "allow" {
				want = "allow-1\n"
			}
			if output.String() != want || r.Snapshot().Turns[0].State != "completed" {
				t.Fatalf("output = %q", output.String())
			}
		})
	}
}

func TestCallerReviewDoesNotGrantPersistentOrAmbiguousOptions(t *testing.T) {
	always := Option{"a", "Always", "allow_always"}
	once := Option{"b", "Once", "allow_once"}
	other := Option{"c", "Other", "allow_once"}
	if validOptions([]Option{always, {"a", "Once", "allow_once"}}) {
		t.Fatal("ambiguous option ID")
	}
	r := &Relay{ctx: t.Context()}
	c := &connection{hello: hello{Mode: "run", Approval: "caller"}, relay: r, actions: make(chan decision, 2)}
	turn := r.addTurn(c, "1", "s", "/work", "review")
	register := func(title string, options ...Option) *pendingPermission {
		p := &pendingPermission{turn: turn, display: Permission{ID: newID(), Options: options}}
		c.registerPermission(p, reviewTool{Title: title})
		return p
	}
	for _, p := range []*pendingPermission{register("Always", always), register("Ambiguous", once, other), register(strings.Repeat("x", 33000), once)} {
		if p.reviewing() {
			t.Fatal("expected direct desktop review")
		}
		r.clearPending(p)
	}
	first := register("First", always, once)
	second := register("Second", once)
	if first.ticket == second.ticket || r.permit(first.ticket, "deny") == nil || r.permit(first.ticket, "allow_always") == nil {
		t.Fatal("invalid decision or ticket reuse")
	}
	if err := r.permit(second.ticket, "allow"); err != nil {
		t.Fatal(err)
	}
	if err := r.permit(first.ticket, "ask"); err != nil {
		t.Fatal(err)
	}
	if turn.currentPermission() != first || first.reviewing() {
		t.Fatal("concurrent request was lost")
	}
	select {
	case d := <-c.actions:
		if d.permission != second || d.option != "b" {
			t.Fatal("wrong permission answered")
		}
	default:
		t.Fatal("no decision queued")
	}
}

func TestRejectInvalidCallerFlags(t *testing.T) {
	for _, args := range [][]string{
		{"run", "oi", "--approval", "unknown", "--", "task"},
		{"run", "oi", "--approval", "auto", "--", "task"},
		{"run", "--role", "review", "--approval", "auto", "--", "task"},
		{"--remote", "dev", "run", "build/oi", "--project", "project", "--approval", "auto", "--", "task"},
		{"run", "oi", "--caller", "unknown", "--", "task"},
		{"stdio", "oi", "--caller", "pi"},
		{"stdio", "oi", "--approval", "caller"},
		{"permit", "allow_always", newID()},
	} {
		err := runCLI(t.Context(), args, nil, io.Discard, io.Discard, func(string) (string, error) { t.Fatalf("dialed with %v", args); return "", nil })
		if err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestAutoApprovalRequiresSavedRole(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	role := Role{ID: "review", Name: "Review", WhenToUse: "inspect", Executor: "oi", Enabled: true, Approval: "auto"}
	if err := r.Apply(Action{Action: "saveRole", Role: &role}); err != nil {
		t.Fatal(err)
	}
	for _, h := range []hello{
		{Mode: "run", Agent: "oi"},
		{Mode: "start", Agent: "oi"},
		{Mode: "start", Role: &RoleRequest{ID: role.ID}},
	} {
		h.Approval, h.Directory, h.Task = "auto", t.TempDir(), "inspect"
		conn, _, _, err := dial(r.path, h)
		if err == nil {
			conn.Close()
			t.Fatalf("accepted client-supplied auto: %+v", h)
		}
		if err.Error() != "invalid approval mode" {
			t.Fatal(err)
		}
	}
	task := roleJSON[taskView](t, r, "run", "--role", role.ID, "--async", "--approval", "caller", "--", "inspect")
	if task.Role == nil || task.Role.Approval != "auto" {
		t.Fatalf("role approval missing: %+v", task)
	}
	if got := roleJSON[taskView](t, r, "wait", task.ID, "--timeout", "5"); got.Status != "completed" {
		t.Fatalf("unexpected pause or failure: %+v", got)
	}
	got := roleJSON[taskView](t, r, "result", task.ID)
	if got.Output == nil || *got.Output != "allow-1" || r.Snapshot().Turns[0].Permission != nil {
		t.Fatalf("unexpected automatic decision: %+v", got)
	}
}

func TestAutoApprovalOnlySelectsUnambiguousAllowOnce(t *testing.T) {
	always := Option{"a", "Always", "allow_always"}
	once := Option{"b", "Once", "allow_once"}
	other := Option{"c", "Other", "allow_once"}
	deny := Option{"d", "Deny", "reject_once"}
	for _, tc := range []struct {
		name    string
		options []Option
		auto    bool
	}{
		{"single", []Option{always, once, deny}, true},
		{"persistent", []Option{always}, false},
		{"ambiguous", []Option{once, other, deny}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Relay{ctx: t.Context()}
			c := &connection{hello: hello{Mode: "run", Approval: "auto"}, relay: r, actions: make(chan decision, 1), permissions: map[string]*pendingPermission{}}
			tr := r.addTurn(c, "1", "s", "/work", "review")
			c.prompts = map[string]*turn{"1": tr}
			params, _ := json.Marshal(map[string]any{"sessionId": "s", "options": tc.options})
			m := message{ID: json.RawMessage("2"), Method: "session/request_permission", Params: params}
			reply := c.fromAgent(m)
			if reply == nil || len(c.actions) != 0 {
				t.Fatal("permission leaked or queued on the stream loop")
			}
			if tc.auto {
				var result struct {
					Outcome struct{ Outcome, OptionID string }
				}
				if reply.Method != "" || string(reply.ID) != "2" || json.Unmarshal(reply.Result, &result) != nil || result.Outcome.Outcome != "selected" || result.Outcome.OptionID != once.ID {
					t.Fatalf("unexpected selection: %+v", reply)
				}
				if len(c.permissions) != 0 || len(tr.pending) != 0 {
					t.Fatal("automatic response registered a pending permission")
				}
				return
			}
			p := tr.currentPermission()
			if p == nil || c.permissions["2"] != p || p.ticket != "" || reply.Method != "_relay/permission" || len(reply.Params) != 0 || !slices.Equal(p.display.Options, tc.options) {
				t.Fatalf("expected desktop-only approval: %+v", p)
			}
			if err := r.Apply(Action{Action: "permission", Turn: tr.ID, Permission: p.display.ID, Option: tc.options[0].ID}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExplicitDesktopOverridesAutoRole(t *testing.T) {
	cli := localJobs(t)
	role := Role{ID: "review", Name: "Review", WhenToUse: "inspect", Executor: "oi", Enabled: true, Approval: "auto"}
	if err := cli.relay.Apply(Action{Action: "saveRole", Role: &role}); err != nil {
		t.Fatal(err)
	}
	task := cli.must("run", "--role", role.ID, "--async", "--approval", "desktop", "--", "inspect")
	if task.Role == nil || task.Role.Approval != "manual" {
		t.Fatalf("missing override: %+v", task.Role)
	}
	wait := cli.must("wait", task.ID)
	turn := cli.relay.turns()[0]
	if wait.Status != "awaiting_user" || wait.Reviewer != "desktop" || turn.Permission == nil || turn.Permission.Caller {
		t.Fatalf("expected desktop review: %+v", wait)
	}
	if err := cli.relay.Apply(Action{Action: "permission", Turn: turn.ID, Permission: turn.Permission.ID, Option: "deny-1"}); err != nil {
		t.Fatal(err)
	}
	if got := cli.must("wait", task.ID, "--after", wait.Cursor); got.Status != "completed" {
		t.Fatal(got)
	}
	if got := cli.must("result", task.ID); got.Output == nil || *got.Output != "deny-1" {
		t.Fatal(got)
	}
	// Omission must still inherit the saved policy, even after an override.
	inherited := cli.must("run", "--role", role.ID, "--async", "--", "inspect")
	if inherited.Role == nil || inherited.Role.Approval != "auto" || cli.must("wait", inherited.ID).Status != "completed" {
		t.Fatal(inherited)
	}
}

func TestExplicitOperatorReviewOnDirectRuns(t *testing.T) {
	for _, reviewer := range []string{"desktop", "web"} {
		t.Run(reviewer, func(t *testing.T) {
			var cli taskCLI
			if reviewer == "web" {
				cli = remoteJobs(t, startRemoteFixture(t), "manual", false)
			} else {
				cli = localJobs(t)
			}
			args := append([]string{"run"}, cli.args...)
			task := cli.must(append(args, "--async", "--approval", reviewer, "--", "inspect")...)
			if got := cli.must("wait", task.ID); got.Status != "awaiting_user" || got.Reviewer != reviewer {
				t.Fatal(got)
			}
			cli.must("cancel", task.ID)
			if got := cli.must("wait", task.ID); got.Status != "cancelled" {
				t.Fatal(got)
			}
		})
	}
}

func TestCancelledConnectionDoesNotSendAutoApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	socket, peer := net.Pipe()
	defer socket.Close()
	defer peer.Close()
	c := &connection{hello: hello{Mode: "run", Approval: "auto"}, prompts: map[string]*turn{"1": {session: "s"}}}
	m := message{ID: json.RawMessage("2"), Method: "session/request_permission", Params: json.RawMessage(`{"sessionId":"s","options":[{"optionId":"once","kind":"allow_once"}]}`)}
	var stdin bytes.Buffer
	if err := c.deliver(ctx, socket, &stdin, frame{m: m}); err != context.Canceled || stdin.Len() != 0 {
		t.Fatalf("cancelled delivery: %v %s", err, stdin.String())
	}
}
