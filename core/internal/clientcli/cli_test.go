package clientcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/clientupdates"
)

type fakeRunner struct {
	gotOp      string
	gotMode    clientupdates.ProxyMode
	gotTargets []clientupdates.ClientTarget
	emitSteps  []clientupdates.ClientSnapshot
	result     clientupdates.ClientSnapshot
	err        error
	emit       func(clientupdates.ClientSnapshot)
}

func (f *fakeRunner) execute(op string, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error) {
	f.gotOp = op
	f.gotTargets = slices.Clone(targets)
	for _, step := range f.emitSteps {
		if f.emit != nil {
			f.emit(step)
		}
	}
	return f.result, f.err
}

func (f *fakeRunner) CheckSync(_ context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error) {
	return f.execute("check", targets)
}

func (f *fakeRunner) UpdateSync(_ context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error) {
	return f.execute("update", targets)
}

func (f *fakeRunner) RepairSync(_ context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error) {
	return f.execute("repair", targets)
}

func runWithFake(t *testing.T, fake *fakeRunner, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, Environment{
		Stdout: &stdout,
		Stderr: &stderr,
		NewRunner: func(mode clientupdates.ProxyMode, emit func(clientupdates.ClientSnapshot)) Runner {
			fake.gotMode = mode
			fake.emit = emit
			return fake
		},
	})
	return code, stdout.String(), stderr.String()
}

func strPtr(s string) *string { return &s }

func TestUsageAndHelp(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		inStdout string
		inStderr string
	}{
		{"no args", nil, 2, "", "Usage: astrlink client"},
		{"help", []string{"help"}, 0, "Usage: astrlink client", ""},
		{"--help", []string{"--help"}, 0, "Usage: astrlink client", ""},
		{"help update", []string{"help", "update"}, 0, "astrlink client update", ""},
		{"update --help", []string{"update", "--help"}, 0, "--all", ""},
		{"help unknown", []string{"help", "bogus"}, 2, "", `unknown command "bogus"`},
		{"unknown command", []string{"bogus"}, 2, "", `unknown command "bogus"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runWithFake(t, &fakeRunner{}, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, stdout, stderr)
			}
			if tc.inStdout != "" && !strings.Contains(stdout, tc.inStdout) {
				t.Fatalf("stdout = %q, want %q", stdout, tc.inStdout)
			}
			if tc.inStderr != "" && !strings.Contains(stderr, tc.inStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.inStderr)
			}
		})
	}
}

func TestArgumentValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"update without args", []string{"update"}, "specify one or more clients"},
		{"repair without args", []string{"repair"}, "specify one or more clients"},
		{"update --all with client", []string{"update", "--all", "claude"}, "cannot combine --all"},
		{"unknown client", []string{"check", "gemini"}, `unknown client "gemini"`},
		{"invalid proxy", []string{"check", "--proxy", "socks"}, "proxy mode must be"},
		{"empty wsl", []string{"check", "--wsl", "   "}, "--wsl must be non-empty"},
		{"unknown flag", []string{"check", "--bogus"}, "flag provided but not defined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{}
			code, stdout, stderr := runWithFake(t, fake, tc.args...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, tc.wantErr) || fake.gotOp != "" {
				t.Fatalf("code=%d op=%q stdout=%q stderr=%q", code, fake.gotOp, stdout, stderr)
			}
		})
	}
}

func TestTargetConstructionAndFlags(t *testing.T) {
	t.Run("check all default proxy", func(t *testing.T) {
		fake := &fakeRunner{result: clientupdates.ClientSnapshot{Clients: []clientupdates.ClientStatus{}}}
		code, stdout, _ := runWithFake(t, fake, "check")
		if code != 0 || fake.gotOp != "check" || fake.gotMode != clientupdates.ProxySystem || fake.gotTargets != nil {
			t.Fatalf("code=%d op=%q mode=%q targets=%+v", code, fake.gotOp, fake.gotMode, fake.gotTargets)
		}
		var out outputPayload
		if err := json.Unmarshal([]byte(stdout), &out); err != nil || out.Clients == nil || out.WSLUnchecked == nil {
			t.Fatalf("stdout = %q (%v)", stdout, err)
		}
	})

	t.Run("interspersed flags deduplicate case-insensitively", func(t *testing.T) {
		fake := &fakeRunner{
			result: clientupdates.ClientSnapshot{
				Clients: []clientupdates.ClientStatus{
					{ID: clientupdates.ClientClaude, Phase: "updated", CurrentVersion: strPtr("2.1.2")},
					{ID: clientupdates.ClientCodex, Phase: "up_to_date", CurrentVersion: strPtr("0.2.0")},
				},
			},
		}
		code, stdout, _ := runWithFake(t, fake, "update", "CLAUDE", "--proxy", "direct", "codex", "claude", "--pretty")
		if code != 0 || fake.gotOp != "update" || fake.gotMode != clientupdates.ProxyDirect {
			t.Fatalf("code=%d op=%q mode=%q", code, fake.gotOp, fake.gotMode)
		}
		if len(fake.gotTargets) != 2 || fake.gotTargets[0].ID != clientupdates.ClientClaude || fake.gotTargets[1].ID != clientupdates.ClientCodex {
			t.Fatalf("targets = %+v", fake.gotTargets)
		}
		if !strings.Contains(stdout, "\n  \"clients\": [") {
			t.Fatalf("expected pretty JSON, got %q", stdout)
		}
	})

	t.Run("wsl with check and update --all", func(t *testing.T) {
		ubuntu := "Ubuntu"
		fake := &fakeRunner{
			result: clientupdates.ClientSnapshot{
				Clients: []clientupdates.ClientStatus{
					{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "not_installed"},
				},
			},
		}
		code, _, _ := runWithFake(t, fake, "update", "--all", "--wsl", "Ubuntu", "--proxy", "environment")
		if code != 0 || fake.gotMode != clientupdates.ProxyEnvironment {
			t.Fatalf("code=%d mode=%q", code, fake.gotMode)
		}
		all := clientupdates.AllClients()
		if len(fake.gotTargets) != len(all) {
			t.Fatalf("targets = %+v, want %d", fake.gotTargets, len(all))
		}
		for i, target := range fake.gotTargets {
			if target.ID != all[i] || target.WSL == nil || *target.WSL != "Ubuntu" {
				t.Fatalf("target[%d] = %+v", i, target)
			}
		}
	})
}

func TestProgressReportingAndExitCodes(t *testing.T) {
	t.Run("update emits deduplicated progress on stderr and JSON on stdout", func(t *testing.T) {
		ubuntu := "Ubuntu"
		fake := &fakeRunner{
			emitSteps: []clientupdates.ClientSnapshot{
				{Clients: []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "updating"}}},
				{Clients: []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "updating", CurrentVersion: strPtr("1.0.0"), LatestVersion: strPtr("1.1.0")}}},
				{Clients: []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "updating", CurrentVersion: strPtr("1.0.0"), LatestVersion: strPtr("1.1.0")}}},
				{Clients: []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "updated", CurrentVersion: strPtr("1.1.0"), LatestVersion: strPtr("1.1.0")}}},
			},
			result: clientupdates.ClientSnapshot{
				Clients: []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, WSL: &ubuntu, Phase: "updated", CurrentVersion: strPtr("1.1.0"), LatestVersion: strPtr("1.1.0")}},
			},
		}
		code, stdout, stderr := runWithFake(t, fake, "update", "codex", "--wsl", "Ubuntu")
		if code != 0 {
			t.Fatalf("code = %d, stderr = %q", code, stderr)
		}
		if strings.Count(stderr, "updating codex (WSL Ubuntu) (1.0.0 -> 1.1.0)...") != 1 {
			t.Fatalf("expected deduplicated progress, stderr = %q", stderr)
		}
		if !strings.Contains(stderr, "checking codex (WSL Ubuntu)...") || !strings.Contains(stderr, "codex (WSL Ubuntu): updated to 1.1.0") {
			t.Fatalf("stderr = %q", stderr)
		}
		var out outputPayload
		if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out.Clients) != 1 || out.Clients[0].Phase != "updated" {
			t.Fatalf("stdout = %q (%v)", stdout, err)
		}
	})

	for _, tc := range []struct {
		name     string
		args     []string
		clients  []clientupdates.ClientStatus
		wantCode int
		inStderr string
	}{
		{
			name:     "check succeeds with available and damaged",
			args:     []string{"check"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, Phase: "available"}, {ID: clientupdates.ClientClaude, Phase: "damaged", Repair: strPtr("restore")}},
			wantCode: 0,
		},
		{
			name:     "check fails on error",
			args:     []string{"check"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, Phase: "error", ErrorCode: strPtr("network"), ErrorDetail: strPtr("dial failed\nsecond line")}},
			wantCode: 1,
			inStderr: "codex: error (network): dial failed",
		},
		{
			name:     "explicit update fails on not_installed",
			args:     []string{"update", "cursor"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCursor, Phase: "not_installed"}},
			wantCode: 1,
		},
		{
			name:     "explicit update fails on manual",
			args:     []string{"update", "cursor"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCursor, Phase: "manual", CurrentVersion: strPtr("2026.01.01"), LatestVersion: strPtr("2026.02.01")}},
			wantCode: 1,
		},
		{
			name:     "explicit update prints repair hint on damaged",
			args:     []string{"update", "claude"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, Phase: "damaged", Repair: strPtr("restore")}},
			wantCode: 1,
			inStderr: `astrlink client repair claude`,
		},
		{
			name:     "explicit WSL update prints WSL repair hint on damaged",
			args:     []string{"update", "claude", "--wsl", "Ubuntu"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, WSL: strPtr("Ubuntu"), Phase: "damaged", Repair: strPtr("restore")}},
			wantCode: 1,
			inStderr: `astrlink client repair claude --wsl Ubuntu`,
		},
		{
			name:     "update --all ignores not_installed and manual",
			args:     []string{"update", "--all"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, Phase: "updated", CurrentVersion: strPtr("1.1.0")}, {ID: clientupdates.ClientClaude, Phase: "not_installed"}, {ID: clientupdates.ClientCursor, Phase: "manual"}},
			wantCode: 0,
		},
		{
			name:     "update --all fails on error",
			args:     []string{"update", "--all"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientCodex, Phase: "updated", CurrentVersion: strPtr("1.1.0")}, {ID: clientupdates.ClientPi, Phase: "error", ErrorCode: strPtr("permission")}},
			wantCode: 1,
		},
		{
			name:     "explicit repair succeeds when repaired or healthy",
			args:     []string{"repair", "claude", "codex"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, Phase: "repaired", CurrentVersion: strPtr("2.1.1")}, {ID: clientupdates.ClientCodex, Phase: "up_to_date", CurrentVersion: strPtr("1.0.0")}},
			wantCode: 0,
		},
		{
			name:     "explicit repair fails when not_installed",
			args:     []string{"repair", "claude"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, Phase: "not_installed"}},
			wantCode: 1,
		},
		{
			name:     "repair --all succeeds when nothing damaged",
			args:     []string{"repair", "--all"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, Phase: "up_to_date"}, {ID: clientupdates.ClientCursor, Phase: "not_installed"}},
			wantCode: 0,
		},
		{
			name:     "repair --all fails when still damaged",
			args:     []string{"repair", "--all"},
			clients:  []clientupdates.ClientStatus{{ID: clientupdates.ClientClaude, Phase: "damaged"}},
			wantCode: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{result: clientupdates.ClientSnapshot{Clients: tc.clients}}
			code, stdout, stderr := runWithFake(t, fake, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, stdout, stderr)
			}
			var out outputPayload
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("invalid json stdout %q: %v", stdout, err)
			}
			if tc.inStderr != "" && !strings.Contains(stderr, tc.inStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.inStderr)
			}
		})
	}

	t.Run("runner error exits 1 without stdout", func(t *testing.T) {
		fake := &fakeRunner{err: errors.New("canceled")}
		code, stdout, stderr := runWithFake(t, fake, "check")
		if code != 1 || stdout != "" || !strings.Contains(stderr, "canceled") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}
