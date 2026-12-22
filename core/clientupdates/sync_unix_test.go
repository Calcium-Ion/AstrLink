//go:build !windows

package clientupdates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCheckAndUpdateSyncWorkOnFreshManagerIncludingWSL(t *testing.T) {
	f := newFixture(t)
	fakeCodex(t, f, "echo 'codex-cli 1.1.0' > version")
	service := &fakeService{bodies: map[string]string{codexLatest: `{"version":"1.1.0"}`}}

	m, _ := testManager(t, f, f.environment(), service)
	checked, err := m.CheckSync(context.Background(), []ClientTarget{{ID: ClientCodex}})
	if err != nil {
		t.Fatal(err)
	}
	if checked.Busy || len(checked.Clients) != 1 {
		t.Fatalf("checked = %+v", checked)
	}
	if got := checked.Clients[0]; got.ID != ClientCodex || got.Phase != "available" || !got.CanUpdate {
		t.Fatalf("codex check = %+v", got)
	}

	// UpdateSync with nil targets updates every updatable client locally and in running WSL.
	wslFixture := newFixture(t)
	fakeCodex(t, wslFixture, "echo 'codex-cli 1.1.0' > version")
	m2, _ := testManager(t, f, f.environment(), service)
	m2.distributions = func() []wslDistribution {
		return []wslDistribution{{Name: "Ubuntu", Running: true}, {Name: "Debian"}}
	}
	m2.wslEnvironment = func(name string, _ bool) (*Environment, *clientError) {
		if name != "Ubuntu" {
			return nil, newError("command", "unexpected "+name)
		}
		env := wslFixture.environment()
		env.wsl = fakeWSL(wslFixture)
		return env, nil
	}
	updated, err := m2.UpdateSync(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Busy {
		t.Fatal("snapshot stayed busy")
	}
	if localCodex := statusOf(t, updated, ClientCodex, nil); localCodex.Phase != "updated" || value(localCodex.CurrentVersion) != "1.1.0" {
		t.Fatalf("local codex = %+v", localCodex)
	}
	ubuntu := text("Ubuntu")
	if wslCodex := statusOf(t, updated, ClientCodex, ubuntu); wslCodex.Phase != "updated" || value(wslCodex.CurrentVersion) != "1.1.0" {
		t.Fatalf("wsl codex = %+v", wslCodex)
	}
	if !slices.Equal(updated.WSLUnchecked, []string{"Debian"}) {
		t.Fatalf("wsl_unchecked = %v", updated.WSLUnchecked)
	}
}

func TestUpdateSyncReportsMissingWSLDistributionOnFreshManager(t *testing.T) {
	f := newFixture(t)
	m, _ := testManager(t, f, f.environment(), &fakeService{})
	gone := text("Gone")
	snap, err := m.UpdateSync(context.Background(), []ClientTarget{{ID: ClientCodex, WSL: gone}})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Clients) != 1 {
		t.Fatalf("clients = %+v", snap.Clients)
	}
	got := snap.Clients[0]
	if got.ID != ClientCodex || value(got.WSL) != "Gone" || got.Phase != "error" || value(got.ErrorCode) != "changed" {
		t.Fatalf("got = %+v", got)
	}
}

func TestUpdateSyncRejectsInvalidTargets(t *testing.T) {
	f := newFixture(t)
	m, _ := testManager(t, f, f.environment(), &fakeService{})
	for _, targets := range [][]ClientTarget{
		{{ID: ClientID("unknown")}},
		{{ID: ClientCodex}, {ID: ClientCodex}},
	} {
		if _, err := m.UpdateSync(context.Background(), targets); err == nil {
			t.Errorf("expected error for %+v", targets)
		}
	}
}

func TestRepairSyncRestoresDamagedClient(t *testing.T) {
	n := newNpmFixture(t, "ok")
	// Leave behind an interrupted npm update: retired package + retired shim, no live files.
	pkgDir := filepath.Join(n.prefix, "lib", "node_modules", "@anthropic-ai", "claude-code")
	retiredPkg := filepath.Join(n.prefix, "lib", "node_modules", "@anthropic-ai", ".claude-code-1iARp2zF")
	if err := os.Rename(pkgDir, retiredPkg); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(n.prefix, "bin", "claude")
	retiredShim := filepath.Join(n.prefix, "bin", ".claude-1iARp2zF")
	if err := os.Rename(shim, retiredShim); err != nil {
		t.Fatal(err)
	}

	m, _ := testManager(t, n.fixture, n.env(), &fakeService{})
	snap, err := m.RepairSync(context.Background(), []ClientTarget{{ID: ClientClaude}})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Clients) != 1 {
		t.Fatalf("clients = %+v", snap.Clients)
	}
	got := snap.Clients[0]
	if got.Phase != "repaired" || value(got.CurrentVersion) != "2.1.321" {
		t.Fatalf("repair = %+v", got)
	}
}

func TestRunContextCancelsChildProcessPromptly(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *clientError, 1)
	go func() {
		_, failure := runContext(ctx, systemEnvironment(t), command("/bin/sh", "-c", `echo $$ > "$1"; sleep 30`, "sh", pidFile), 10*time.Second)
		done <- failure
	}()

	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if parsed, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && parsed > 0 {
				pid = parsed
				break
			}
		}
		select {
		case failure := <-done:
			t.Fatalf("command exited before writing pid: %+v", failure)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if pid == 0 {
		t.Fatal("child process did not start in time")
	}

	cancel()
	select {
	case failure := <-done:
		if failure == nil || !strings.Contains(failure.detail, context.Canceled.Error()) {
			t.Fatalf("failure = %+v", failure)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runContext did not stop after context cancellation")
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("canceled child pid %d is still alive", pid)
	}
}

func TestParseClientIDAndProxyMode(t *testing.T) {
	if ids := AllClients(); len(ids) == 0 || !slices.Contains(ids, ClientCodex) || !slices.Contains(ids, ClientClaude) {
		t.Fatalf("AllClients() = %v", ids)
	}
	if id, ok := ParseClientID("  CLAUDE "); !ok || id != ClientClaude {
		t.Fatalf("ParseClientID(CLAUDE) = %q, %v", id, ok)
	}
	if _, ok := ParseClientID("unknown"); ok {
		t.Fatal("expected unknown client to fail")
	}
	for _, raw := range []string{"system", "ENVIRONMENT", " direct "} {
		if _, err := ParseProxyMode(raw); err != nil {
			t.Errorf("ParseProxyMode(%q) = %v", raw, err)
		}
	}
	if _, err := ParseProxyMode("socks"); err == nil {
		t.Fatal("expected invalid proxy mode error")
	}
	// Verify canceled context returns immediately before running anything.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewManager(nil, nil)
	if _, err := m.CheckSync(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRefreshCanRestartImmediatelyFromIdleNotification(t *testing.T) {
	f := newFixture(t)
	m, events := testManager(t, f, &Environment{home: f.root}, &fakeService{})
	for i := range 25 {
		started, err := m.Refresh()
		if err != nil || !started.Busy {
			t.Fatalf("iteration %d: Refresh returned %+v, %v", i, started, err)
		}
		finished(events)
	}
}
