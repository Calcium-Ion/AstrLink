package acprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type taskCLI struct {
	t       *testing.T
	relay   *Relay
	profile string
	path    string
	args    []string
}

func (c taskCLI) invoke(args ...string) (taskView, error) {
	ctx, stop := context.WithTimeout(c.t.Context(), 8*time.Second)
	defer stop()
	var out bytes.Buffer
	local := func(string) (string, error) { return c.relay.path, nil }
	profile := func(string) (string, error) { return c.path, nil }
	if c.profile != "" {
		args = append([]string{"--remote", c.profile}, args...)
	}
	err := runWithPaths(ctx, args, nil, &out, io.Discard, local, profile)
	var v taskView
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &v)
	}
	return v, err
}

func (c taskCLI) must(args ...string) taskView {
	c.t.Helper()
	v, err := c.invoke(args...)
	if err != nil {
		c.t.Fatalf("%s: %v", args[0], err)
	}
	return v
}

func (c taskCLI) start(caller bool) string {
	c.t.Helper()
	args := append([]string{"run"}, c.args...)
	args = append(args, "--async", "--caller", "pi")
	if caller {
		args = append(args, "--approval", "caller")
	}
	v := c.must(append(args, "--", "check this project")...)
	if v.Status != "running" || !validHandle(v.ID) {
		c.t.Fatalf("bad receipt: %+v", v)
	}
	return v.ID
}

func localJobs(t *testing.T) taskCLI {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	return taskCLI{t: t, relay: r, args: []string{"oi", "--cwd", t.TempDir()}}
}

func remoteJobs(t *testing.T, f *remoteFixture, name string, review bool) taskCLI {
	p := f.grant(t, name, "run", review)
	path := filepath.Join(f.dir, name+".json")
	if err := writePrivate(path, p); err != nil {
		t.Fatal(err)
	}
	return taskCLI{t: t, relay: f.hub.relay, profile: name, path: path, args: []string{"build/codex", "--project", "project"}}
}

func TestAsyncRoundTrip(t *testing.T) {
	for _, backend := range []string{"local", "remote"} {
		t.Run(backend, func(t *testing.T) {
			var cli taskCLI
			if backend == "remote" {
				cli = remoteJobs(t, startRemoteFixture(t), "laptop", true)
			} else {
				cli = localJobs(t)
			}
			a, b := cli.start(true), cli.start(true)
			first := cli.must("wait", a, "--timeout", "5")
			second := cli.must("wait", b)
			if first.Status != "approval_required" || !validHandle(first.RequestID) || first.ID != a || first.Session != "session-A" || first.Tool == nil || !strings.Contains(string(first.Tool.RawInput), "fixture.txt") || first.Expires == nil || first.Cursor == "" || len(first.Choices) != 3 || len(first.Progress) == 0 {
				t.Fatalf("missing review details: %+v", first)
			}
			if first.RequestID == second.RequestID || second.ID != b {
				t.Fatal("two jobs shared a request")
			}
			raw, _ := json.Marshal(cli.relay.turns())
			if bytes.Contains(raw, []byte(a)) || bytes.Contains(raw, []byte("fixture.txt")) {
				t.Fatal("private task data leaked")
			}
			if _, err := cli.invoke("approve", a, second.RequestID); err == nil {
				t.Fatal("accepted another task's permission")
			}
			if cli.must("status", a).RequestID != first.RequestID {
				t.Fatal("lost pending permission")
			}
			cli.must("approve", a, first.RequestID)
			if _, err := cli.invoke("deny", a, first.RequestID); err == nil {
				t.Fatal("permission replay")
			}
			cli.must("deny", b, second.RequestID)
			for id, want := range map[string]string{a: "allow-1", b: "deny-1"} {
				if x := cli.must("wait", id); x.Status != "completed" || x.Output != nil {
					t.Fatalf("completion: %+v", x)
				}
				result := cli.must("result", id)
				if result.Output == nil || *result.Output != want {
					t.Fatalf("result: %+v", result)
				}
			}
		})
	}
}

func TestAsyncNotificationClients(t *testing.T) {
	for _, tc := range []struct{ caller, profile string }{
		{"claude", ""}, {"codex", ""}, {"pi", ""}, {"cursor", ""}, {"agy", ""},
		{"claude", "work"}, {"codex", "work"}, {"oi", "work"}, {"agy", "work"},
	} {
		caller := tc.caller
		t.Run(caller+"/"+tc.profile, func(t *testing.T) {
			var cli taskCLI
			if tc.profile != "" {
				cli = remoteJobs(t, startRemoteFixture(t), tc.profile, true)
			} else {
				cli = localJobs(t)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			args := append([]string{"run"}, cli.args...)
			receipt := cli.must(append(args, "--caller", caller, "--async", "--approval", "caller", "--", "inspect")...)
			watch := func(out io.Writer, args ...string) error {
				command := []string{"watch", receipt.ID}
				if cli.profile != "" {
					command = append([]string{"--remote", cli.profile}, command...)
				}
				return runWithPaths(ctx, append(command, args...), nil, out, io.Discard,
					func(string) (string, error) { return cli.relay.path, nil },
					func(string) (string, error) { return cli.path, nil })
			}
			var first bytes.Buffer
			if err := watch(&first, "--once"); err != nil {
				t.Fatal(err)
			}
			var notice watchEvent
			if json.Unmarshal(first.Bytes(), &notice) != nil || notice.Status != "approval_required" || notice.Cursor == "" || strings.Contains(first.String(), "fixture.txt") || strings.Contains(first.String(), receipt.ID) {
				t.Fatal("invalid monitor event")
			}
			turn := cli.relay.turns()[0]
			wantID := caller
			if caller == "agy" {
				wantID = "antigravity"
			}
			if turn.ClientID != wantID {
				t.Fatal("wrong caller", turn.ClientID)
			}
			event := cli.must("status", receipt.ID)
			if event.Cursor != notice.Cursor {
				t.Fatal("inconsistent event")
			}
			var rest bytes.Buffer
			done := make(chan error, 1)
			go func() { done <- watch(&rest, "--after", notice.Cursor) }()
			cli.must("approve", receipt.ID, event.RequestID)
			select {
			case err := <-done:
				if err != nil || rest.String() != "{\"status\":\"completed\"}\n" {
					t.Fatalf("stream: %q %v", rest.String(), err)
				}
			case <-ctx.Done():
				t.Fatal("monitor did not terminate")
			}
		})
	}
}

func TestWatchSuppressesTimeoutsAndDuplicateNotifications(t *testing.T) {
	id := newID()
	cursor := "approval_required-" + newID()
	events := []taskView{{ID: id, Status: "running", Timeout: true}, {ID: id, Status: "approval_required", Cursor: cursor, Tool: &reviewTool{Title: "untrusted"}}, {ID: id, Status: "approval_required", Cursor: cursor, Timeout: true}, {ID: id, Status: "awaiting_user", Reviewer: "web", Cursor: "awaiting_user-" + newID()}, {ID: id, Status: "completed"}}
	var output bytes.Buffer
	err := watchTask(t.Context(), []string{"watch", id}, &output, io.Discard, func(q hello) (*taskView, error) {
		if len(events) == 0 {
			t.Fatal("polled after completion")
		}
		v := events[0]
		events = events[1:]
		return &v, nil
	})
	if err != nil || strings.Count(output.String(), "\n") != 3 || strings.Contains(output.String(), "untrusted") || strings.Contains(output.String(), id) {
		t.Fatal("incorrect event stream")
	}
}

func TestAsyncHandoffAndCancel(t *testing.T) {
	cli := localJobs(t)
	for _, reason := range []string{"ask", "manual", "timeout", "cancel"} {
		id := cli.start(reason != "manual")
		event := cli.must("wait", id)
		turn := cli.relay.turns()[0]
		switch reason {
		case "ask":
			cli.must("ask", id, event.RequestID)
		case "timeout":
			cli.relay.mu.Lock()
			j := cli.relay.tasks[id]
			j.turn.pending[0].until = time.Now().Add(-time.Second)
			j.notify()
			cli.relay.mu.Unlock()
		case "cancel":
			cli.must("cancel", id)
			if cli.must("wait", id).Status != "cancelled" {
				t.Fatal("cancellation lost")
			}
			if _, err := cli.invoke("approve", id, event.RequestID); err == nil {
				t.Fatal("cancelled job approved")
			}
			continue
		}
		manual := cli.must("wait", id)
		if manual.Status != "awaiting_user" || manual.Tool != nil || manual.RequestID != "" || manual.Reviewer != "desktop" || manual.Cursor == "" {
			t.Fatalf("handoff: %+v", manual)
		}
		if _, err := cli.invoke("approve", id, turn.Permission.ID); err == nil {
			t.Fatal("claimed operator permission")
		}
		if reason == "manual" {
			v := cli.must("wait", id, "--after", manual.Cursor, "--timeout", "1")
			if !v.Timeout || v.Status != "awaiting_user" {
				t.Fatalf("busy poll: %+v", v)
			}
		}
		if err := cli.relay.Apply(Action{Action: "permission", Turn: turn.ID, Permission: turn.Permission.ID, Option: "deny-1"}); err != nil {
			t.Fatal(err)
		}
		if v := cli.must("wait", id, "--after", manual.Cursor); v.Status != "completed" {
			t.Fatalf("failed handoff: %+v", v)
		}
	}
}

func TestAsyncRemoteAuthorization(t *testing.T) {
	f := startRemoteFixture(t)
	c := remoteJobs(t, f, "laptop", true)
	other := remoteJobs(t, f, "other", true)
	manual := remoteJobs(t, f, "manual", false)
	if _, err := manual.invoke("run", "build/codex", "--project", "project", "--async", "--approval", "caller", "--", "hi"); err == nil {
		t.Fatal("ungranted review")
	}
	id := c.start(true)
	event := c.must("wait", id)
	for _, args := range [][]string{{"result", id}, {"wait", id}, {"status", id}, {"cancel", id}, {"approve", id, event.RequestID}} {
		if _, err := other.invoke(args...); err == nil {
			t.Fatalf("foreign %s succeeded", args[0])
		}
	}
	grant := f.hub.snapshot().Grants[0]
	if grant.Name != "laptop" {
		t.Fatal(grant.Name)
	}
	if _, err := f.hub.change(manageRequest{Action: "revoke", Access: Access{ID: grant.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.invoke("result", id); !errors.Is(err, errCredential) {
		t.Fatalf("revoked: %v", err)
	}
	c.relay.mu.Lock()
	_, retained := c.relay.tasks[id]
	c.relay.mu.Unlock()
	if retained {
		t.Fatal("credential revocation retained a task")
	}
	id = manual.start(false)
	if v := manual.must("wait", id); v.Reviewer != "web" || v.Expires == nil {
		t.Fatal("missing web handoff")
	}
	manual.must("cancel", id)
}

func TestAsyncRetention(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	r := &Relay{ctx: ctx, stop: cancel, tasks: map[string]*asyncTask{
		"active":  {state: "running"},
		"expired": {finished: time.Now().Add(-taskRetention), output: "old"},
		"recent":  {finished: time.Now(), output: "recent"},
	}}
	defer r.stopWorkers()
	r.expireTasks()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tasks) != 2 || r.tasks["expired"] != nil || r.taskExpiry == nil {
		t.Fatal("idle cleanup did not expire only old results")
	}
}

func TestAsyncValidationAndFailure(t *testing.T) {
	c := localJobs(t)
	for _, args := range [][]string{{"run", "oi", "--async"}, {"wait", newID(), "--timeout", "0"}, {"wait", newID(), "--timeout", "31"}, {"status", "not-an-id"}, {"approve", newID()}, {"run", "disabled", "--async", "--", "task"}} {
		if _, err := c.invoke(args...); err == nil {
			t.Fatalf("accepted %s", args[0])
		}
	}
	dir := t.TempDir()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := c.invoke("run", "oi", "--async", "--cwd", dir, "--", "task"); err == nil {
		t.Fatal("missing directory")
	}
	var out taskOutput
	if _, err := io.WriteString(&out, strings.Repeat("a", 1<<20+1)); err == nil {
		t.Fatal("unbounded output")
	}
}
