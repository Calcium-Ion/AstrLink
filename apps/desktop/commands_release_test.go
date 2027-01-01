package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

type startupCore struct {
	views              []core.View
	starts             int
	storage            string
	checks             int
	replaceDuringCheck bool
}

func (c *startupCore) View() (core.View, <-chan struct{}) {
	view := c.views[0]
	changed := make(chan struct{})
	if len(c.views) > 1 {
		c.views = c.views[1:]
		close(changed)
	}
	return view, changed
}

func (c *startupCore) Start() error {
	c.starts++
	return nil
}

func (c *startupCore) Call(_ context.Context, req control.Request) (control.Response, error) {
	if req.Method != http.MethodGet || req.Path != "/control/v1/local-data" {
		return control.Response{}, errors.New("unexpected storage check")
	}
	c.checks++
	if c.replaceDuringCheck {
		c.views[0].Generation++
	}
	return control.Response{Status: http.StatusOK, Body: []byte(c.storage)}, nil
}

func TestUpdateHealthChecksReadyCoreAndLocalData(t *testing.T) {
	c := &startupCore{views: []core.View{{Phase: core.PhaseStopped}, {Phase: core.PhaseSpawning},
		{Phase: core.PhaseWaitingForReady}, {Phase: core.PhaseHandshaking}, {Phase: core.PhaseReady, CoreVersion: new("1.1.0")}}}
	health := updateHealth{c}
	if _, err := health.StartAndHandshake(t.Context()); err != nil || c.starts != 1 || len(c.views) != 1 {
		t.Fatal(err, c)
	}
	if _, err := health.StartAndHandshake(t.Context()); err != nil || c.starts != 1 {
		t.Fatal("already running Core was restarted", err, c)
	}
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"unreadable_credentials":0,"unreadable_access_tokens":0,"audit_key_missing":false}`, true},
		{`{"unreadable_credentials":1,"unreadable_access_tokens":0,"audit_key_missing":false}`, false},
		{`{"unreadable_credentials":0,"unreadable_access_tokens":2,"audit_key_missing":false}`, false},
		{`{"unreadable_credentials":0,"unreadable_access_tokens":0,"audit_key_missing":true}`, false},
		{`{"audit_key_missing":false}`, false},
		{`null`, false},
	} {
		c.storage = tc.body
		if err := health.CheckStorage(t.Context(), updates.CoreIdentity{Version: "1.1.0"}); (err == nil) != tc.ok {
			t.Fatalf("storage %s: %v", tc.body, err)
		}
	}
	message := "incompatible schema"
	c.views = []core.View{{Phase: core.PhaseHandshaking}, {Phase: core.PhaseError, LastError: &message}}
	if _, err := health.StartAndHandshake(t.Context()); err == nil || err.Error() != message || c.starts != 1 {
		t.Fatal(err, c)
	}
}

func TestBeforeCoreAutoStartDecidesRecoveryAndReportsFailures(t *testing.T) {
	for _, tc := range []struct {
		name, actual, binary, want, reason string
		running                            bool
		starts, checks                     int
	}{
		{"corrupt", "1.1.0", "", "", "", false, 0, 0},
		{"rollback", "v1.0.0", "1.0.0", "failed", "version_mismatch", true, 1, 1},
		{"incompatible", "0.9.0", "", "recovery_required", "version_mismatch", true, 0, 0},
		{"wrong binary", "1.1.0", "1.0.0", "recovery_required", "core_version_mismatch", true, 1, 0},
		{"replaced", "1.1.0", "1.1.0", "recovery_required", "storage", true, 1, 1},
		{"stopped", "1.1.0", "", "succeeded", "", false, 0, 0},
		{"running", "1.1.0", "v1.1.0", "succeeded", "", true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			marker := updates.PendingUpdate{OperationID: "operation", Source: updates.SourceManual, ExpectedVersion: "1.1.0", PreviousVersion: "1.0.0", StartedAt: time.Unix(100, 0), CoreWasRunning: tc.running}
			data, err := json.Marshal(marker)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "corrupt" {
				data = []byte("{")
			}
			path := filepath.Join(dir, "pending_update_marker.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			var notices int
			m := updates.NewManager(updates.Config{CurrentVersion: tc.actual, StateDir: dir, Preferences: func() prefs.Preferences { return prefs.Preferences{} }, Announce: func(kind, version string) {
				if kind != "error" || version != tc.actual {
					t.Error(kind, version)
				}
				notices++
			}})
			c := &startupCore{views: []core.View{{Phase: core.PhaseStopped}, {Phase: core.PhaseReady, Generation: 3, CoreVersion: &tc.binary}}, storage: `{"unreadable_credentials":0,"unreadable_access_tokens":0,"audit_key_missing":false}`, replaceDuringCheck: tc.name == "replaced"}
			release := updates.NewRelease(nil)
			if !verifyBeforeCoreAutoStart(ctx, release, m, updateHealth{c}) || c.starts != tc.starts || c.checks != tc.checks {
				t.Fatal(c)
			}
			snapshot, err := release.AppUpdateStatus(ctx)
			if err != nil || (tc.want != "succeeded" && (snapshot.Phase != updates.PhaseError || snapshot.ErrorDetail == nil || notices != 1)) {
				t.Fatal(snapshot, err, notices)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("marker still blocks autostart", err)
			}
			if tc.name == "corrupt" {
				files, err := filepath.Glob(path + ".invalid-*")
				if err != nil || len(files) != 1 {
					t.Fatal(files, err)
				}
				return
			}
			if status := m.Coordinator().Status(); status.State != tc.want || status.Reason != tc.reason {
				t.Fatal(status)
			}
		})
	}
}
