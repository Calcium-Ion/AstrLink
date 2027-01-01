package updates

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

type testHealth struct {
	version            string
	handshake, storage error
	calls              []string
}

func (h *testHealth) StartAndHandshake(context.Context) (CoreIdentity, error) {
	h.calls = append(h.calls, "start")
	return CoreIdentity{Version: h.version, Generation: 1}, h.handshake
}

func (h *testHealth) CheckStorage(context.Context, CoreIdentity) error {
	h.calls = append(h.calls, "storage")
	return h.storage
}

func TestVerifyPendingUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, actual        string
		running             bool
		handshake, storage  error
		want, calls, reason string
	}{
		{"running", "1.1.0", true, nil, nil, "succeeded", "start storage", ""},
		{"stopped", "v1.1.0", false, nil, nil, "succeeded", "", ""},
		{"rollback", "1.0.0", true, nil, nil, "failed", "start storage", "version_mismatch"},
		{"rollback stopped", "v1.0.0", false, nil, nil, "failed", "", "version_mismatch"},
		{"rollback unhealthy", "1.0.0", true, nil, errors.New("unsafe storage"), "recovery_required", "start storage", "unsafe storage"},
		{"unexpected", "1.2.0", true, nil, nil, "recovery_required", "", "version_mismatch"},
		{"migration", "1.1.0", true, errors.New("incompatible migration"), nil, "recovery_required", "start", "incompatible migration"},
		{"storage", "1.1.0", true, nil, errors.New("unreadable local data"), "recovery_required", "start storage", "unreadable local data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.actual, nil)
			health := &testHealth{version: tc.actual, handshake: tc.handshake, storage: tc.storage}
			marker := PendingUpdate{OperationID: "operation", ExpectedVersion: "1.1.0", PreviousVersion: "1.0.0", CoreWasRunning: tc.running, StartedAt: noon.UTC(), Source: SourceLocalAuto}
			path := h.m.statePath(pendingMarkerFile)
			if err := writeRecord(path, marker); err != nil {
				t.Fatal(err)
			}
			result, err := h.m.VerifyPendingUpdate(t.Context(), health)
			if err != nil || result == nil || result.Status != tc.want || result.ActualVersion != tc.actual || !strings.Contains(result.Reason, tc.reason) || result.PendingUpdate != marker || result.FinishedAt.IsZero() {
				t.Fatalf("unexpected receipt %+v %v", result, err)
			}
			if s := h.m.Coordinator().Status(); s.OperationID != marker.OperationID || s.State != tc.want || strings.Contains(s.Reason, ":") {
				t.Fatalf("unexpected restart status %+v", s)
			}
			if (h.m.Snapshot().Phase == PhaseError) != (tc.want != "succeeded") {
				t.Fatal("wrong update phase after startup verification")
			}
			var saved UpdateResult
			body, err := os.ReadFile(h.m.statePath(resultFile))
			if err != nil || json.Unmarshal(body, &saved) != nil || saved != *result {
				t.Fatal(saved, err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("marker still pending", err)
			}
			if again, err := h.m.VerifyPendingUpdate(t.Context(), health); err != nil || again != nil {
				t.Fatal(again, err)
			}
			if got := strings.Join(health.calls, " "); got != tc.calls || h.core.starts+h.core.stops != 0 || h.relaunched != 0 || h.updater.installed != nil {
				t.Fatalf("post-restart actions %q", got)
			}
		})
	}
}

func TestVerificationPreservesEvidenceWhenReceiptCannotBeWritten(t *testing.T) {
	h := newHarness(t, "1.1.0", nil)
	path := h.m.statePath(pendingMarkerFile)
	if err := writeRecord(path, PendingUpdate{OperationID: "id", ExpectedVersion: "1.1.0", PreviousVersion: "1.0.0", StartedAt: noon, Source: SourceManual}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h.m.statePath(resultFile), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.VerifyPendingUpdate(t.Context(), nil); err == nil {
		t.Fatal("missing receipt ignored")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	health := &testHealth{}
	if _, err := h.m.VerifyPendingUpdate(t.Context(), health); err == nil || len(health.calls) != 0 {
		t.Fatal("unsafe recovery from truncated marker")
	}
	for _, missing := range []string{"core_was_running", "source"} {
		record := map[string]any{"operation_id": "id", "expected_version": "1.1.0", "previous_version": "1.0.0",
			"core_was_running": true, "source": SourceRemote, "started_at": noon}
		delete(record, missing)
		if err := writeRecord(path, record); err != nil {
			t.Fatal(err)
		}
		if result, err := h.m.VerifyPendingUpdate(t.Context(), health); err == nil || result != nil || len(health.calls) != 0 {
			t.Fatalf("accepted marker missing %s", missing)
		}
	}
}
