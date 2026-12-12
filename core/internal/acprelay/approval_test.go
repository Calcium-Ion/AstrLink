package acprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
