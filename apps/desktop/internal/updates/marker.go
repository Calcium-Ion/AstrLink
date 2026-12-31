package updates

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

const (
	pendingMarkerFile = "pending_update_marker.json"
	resultFile        = "update_result.json"
)

type PendingUpdate struct {
	OperationID     string       `json:"operation_id"`
	ExpectedVersion string       `json:"expected_version"`
	PreviousVersion string       `json:"previous_version"`
	CoreWasRunning  bool         `json:"core_was_running"`
	StartedAt       time.Time    `json:"started_at"`
	Source          UpdateSource `json:"source"`
}

type UpdateResult struct {
	PendingUpdate
	ActualVersion string    `json:"actual_version"`
	Status        string    `json:"status"`
	Reason        string    `json:"reason,omitempty"`
	FinishedAt    time.Time `json:"finished_at"`
}

func (m *Manager) statePath(name string) string {
	dir := m.cfg.StateDir
	if dir == "" {
		dir = m.cfg.CacheDir
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
}

func writeRecord(path string, record any) error {
	if path == "" {
		return errors.New("update state directory unavailable")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return prefs.WriteFileAtomic(path, data)
}

func (m *Manager) terminal(marker PendingUpdate, status, reason string) (*UpdateResult, error) {
	result := &UpdateResult{PendingUpdate: marker, ActualVersion: m.cfg.CurrentVersion, Status: status, Reason: reason, FinishedAt: m.now().UTC()}
	// Never discard the evidence of an interrupted install before its
	// receipt is durable. No recovery path runs an older binary.
	if err := writeRecord(m.statePath(resultFile), result); err != nil {
		return result, err
	}
	return result, os.Remove(m.statePath(pendingMarkerFile))
}

type CoreIdentity struct {
	Version    string
	Generation uint64
}

// StartupHealth is called only for a previously running gateway. The host
// waits for its normal handshake and checks the persisted local data.
type StartupHealth interface {
	StartAndHandshake(context.Context) (CoreIdentity, error)
	CheckStorage(context.Context, CoreIdentity) error
}

func (m *Manager) startupError(reason string) {
	m.publish(func() {
		m.snapshot.Phase = PhaseError
		m.snapshot.ErrorCode = text("install")
		m.snapshot.ErrorDetail = text(reason)
	})
	// Startup has no release metadata to drive the usual announcement.
	if m.cfg.Announce != nil && m.Snapshot().Release == nil {
		m.cfg.Announce("error", m.cfg.CurrentVersion)
	}
}

func normalizedVersion(v string) string { return strings.TrimPrefix(strings.TrimSpace(v), "v") }

// VerifyPendingUpdate returns nil, nil on ordinary startup. The caller must
// let this check precede normal Core autostart, even for a stopped gateway.
func (m *Manager) VerifyPendingUpdate(ctx context.Context, health StartupHealth) (*UpdateResult, error) {
	path := m.statePath(pendingMarkerFile)
	if path == "" {
		return nil, errors.New("update state directory unavailable")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record struct {
		PendingUpdate
		Running *bool `json:"core_was_running"`
	}
	err = json.Unmarshal(data, &record)
	marker := record.PendingUpdate
	if err != nil || marker.OperationID == "" || normalizedVersion(marker.ExpectedVersion) == "" || normalizedVersion(marker.PreviousVersion) == "" ||
		marker.StartedAt.IsZero() || record.Running == nil ||
		(marker.Source != SourceLocalAuto && marker.Source != SourceRemote && marker.Source != SourceManual) {
		// Keep a malformed marker for diagnosis. In particular, never infer
		// that a missing or corrupt field authorized a gateway start.
		err := errors.New("invalid pending update marker")
		if moveErr := os.Rename(path, path+".invalid-"+rand.Text()); moveErr != nil {
			err = errors.Join(err, moveErr)
		}
		m.startupError(err.Error())
		return nil, err
	}
	marker.CoreWasRunning = *record.Running
	finish := func(status, reason string) (*UpdateResult, error) {
		result, err := m.terminal(marker, status, reason)
		// Keep local diagnostics out of the status returned to a remote caller.
		code, _, _ := strings.Cut(reason, ":")
		m.coordinator.mu.Lock()
		m.coordinator.last = OperationStatus{OperationID: marker.OperationID, Source: marker.Source, State: status, Reason: code}
		m.coordinator.mu.Unlock()
		if status != "succeeded" {
			m.startupError(status + ": " + reason)
		}
		return result, err
	}
	actual := normalizedVersion(m.cfg.CurrentVersion)
	rolledBack := actual != normalizedVersion(marker.ExpectedVersion)
	if actual == "" || (rolledBack && actual != normalizedVersion(marker.PreviousVersion)) {
		return finish("recovery_required", "version_mismatch")
	}
	if marker.CoreWasRunning {
		if health == nil {
			return finish("recovery_required", "missing_health_check")
		}
		identity, err := health.StartAndHandshake(ctx)
		if err != nil {
			return finish("recovery_required", fmt.Sprintf("core_handshake: %v", err))
		}
		if normalizedVersion(identity.Version) != actual {
			return finish("recovery_required", "core_version_mismatch")
		}
		if err := health.CheckStorage(ctx, identity); err != nil {
			return finish("recovery_required", fmt.Sprintf("storage: %v", err))
		}
	}
	if rolledBack {
		return finish("failed", "version_mismatch")
	}
	return finish("succeeded", "")
}
