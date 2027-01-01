package updates

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func (c *fakeCore) StopDrained(ctx context.Context, id string) error {
	if id != "lease" {
		return errors.New("invalid lease")
	}
	return c.StopAndWait(ctx)
}

// fakeDrain returns the gateway's own idle age. The test clock advances
// only in Wait, so a failed acquisition can simulate intervening work.
type fakeDrain struct {
	h                         *harness
	status                    contract.IdleStatus
	reads, acquires, releases int
	onAcquire                 func()
	onConfirm                 func()
	busy                      bool
	reserveError              error
}

func (d *fakeDrain) IdleStatus(ctx context.Context) (contract.IdleStatus, error) {
	d.reads++
	if d.status.Draining && d.onConfirm != nil {
		d.onConfirm()
	}
	return d.status, ctx.Err()
}

func (d *fakeDrain) AcquireDrainLease(ctx context.Context, ttl, minIdle time.Duration) (contract.DrainResult, error) {
	d.acquires++
	if ttl != 30*time.Second || minIdle != time.Minute || d.status.Draining || ctx.Err() != nil {
		d.h.t.Errorf("unexpected acquisition %s, %s, %+v", ttl, minIdle, d.status)
	}
	if d.reserveError != nil {
		err := d.reserveError
		d.reserveError = nil
		return contract.DrainResult{}, err
	}
	if d.busy {
		d.status = contract.IdleStatus{}
		d.busy = false
		return contract.DrainResult{Decision: contract.DrainBusy, Status: d.status}, nil
	}
	expires := d.h.m.now().Add(ttl)
	d.status.Draining, d.status.LeaseID, d.status.LeaseExpiresAt = true, "lease", &expires
	if d.onAcquire != nil {
		d.onAcquire()
	}
	return contract.DrainResult{Decision: contract.DrainAcquired, Status: d.status}, nil
}

func (d *fakeDrain) ReleaseDrainLease(ctx context.Context, id string) error {
	if ctx.Err() != nil || id != "lease" {
		d.h.t.Errorf("cleanup with canceled context or wrong ID: %v %q", ctx.Err(), id)
	}
	d.releases++
	d.status = contract.IdleStatus{}
	return nil
}

func idleHarness(t *testing.T) (*harness, *fakeDrain) {
	t.Helper()
	d := &fakeDrain{status: contract.IdleStatus{IdleSeconds: 60}}
	h := newHarness(t, "1.0.0", func(cfg *Config) {
		cfg.StateDir = t.TempDir()
		cfg.ProbeInstall = func() InstallCapability { return InstallCapability{Unattended, "user_directory"} }
		cfg.Drain = d
		cfg.HasUnsavedEdits = func() bool { return false }
	})
	d.h = h
	h.m.cfg.Wait = func(ctx context.Context, duration time.Duration) error {
		h.mu.Lock()
		h.now = h.now.Add(duration)
		h.mu.Unlock()
		return ctx.Err()
	}
	settings := h.m.Snapshot().Preferences
	settings.IdleAutoUpdate = true
	if _, err := h.m.SetPreferences(settings); err != nil {
		t.Fatal(err)
	}
	h.releases.publish("1.1.0", false)
	return h, d
}

func TestLocalUpdateDefersForEditsAndRacingWorkThenCommits(t *testing.T) {
	h, d := idleHarness(t)
	c := h.m.Coordinator()
	edits := true
	h.m.cfg.HasUnsavedEdits = func() bool { return edits }
	d.busy = true
	wait := h.m.cfg.Wait
	h.m.cfg.Wait = func(ctx context.Context, delay time.Duration) error {
		if !h.core.running || h.core.stops != 0 || h.m.Snapshot().Phase != PhaseReady {
			t.Fatal("Core stopped before a verified, idle update")
		}
		if edits {
			if d.acquires != 0 {
				t.Fatal("acquired with unsaved edits")
			}
			edits = false
		} else {
			d.status.IdleSeconds += int64(delay / time.Second)
		}
		return wait(ctx, delay)
	}
	h.m.cfg.Publish = func(s UpdateSnapshot) {
		if s.Phase != PhaseInstalling {
			return
		}
		if c.Status().State != "committed" || c.Cancel(c.Status().OperationID) {
			t.Fatal("committed update was cancellable")
		}
		if _, err := h.m.Install(t.Context()); !errors.Is(err, errBusy) {
			t.Fatal("manual install overtook commit")
		}
		if h.core.stops != 0 {
			t.Fatal("commit published too late")
		}
		body, err := os.ReadFile(h.m.statePath(pendingMarkerFile))
		var marker PendingUpdate
		if err != nil || json.Unmarshal(body, &marker) != nil || marker.Source != SourceLocalAuto || marker.OperationID != c.Status().OperationID ||
			marker.ExpectedVersion != "1.1.0" || marker.PreviousVersion != "1.0.0" || !marker.CoreWasRunning || marker.StartedAt.IsZero() {
			t.Fatalf("marker %s %v", body, err)
		}
	}
	status, err := c.RunLocal(t.Context())
	if err != nil || status.State != "committed" || d.acquires != 2 || d.releases != 0 || h.core.stops != 1 || h.relaunched != 1 || len(h.updater.installed) == 0 {
		t.Fatal(status, err, d, h.core)
	}
	if elapsed := h.m.now().Sub(noon); elapsed != 65*time.Second {
		t.Fatal(elapsed)
	}
}

func TestIdleDeadlineNeverForcesCommit(t *testing.T) {
	for _, cause := range []string{"edits", "stream", "other lease"} {
		t.Run(cause, func(t *testing.T) {
			h, d := idleHarness(t)
			h.m.cfg.HasUnsavedEdits = func() bool { return cause == "edits" }
			d.status.InFlight = 1
			if cause == "other lease" {
				d.status = contract.IdleStatus{Draining: true, LeaseID: "other"}
			}
			status, err := h.m.Coordinator().RunLocal(t.Context())
			if err != nil || status.State != "deferred" || status.Reason != "idle_timeout" || h.m.now().Sub(noon) != 30*time.Minute ||
				h.core.begins != 0 || d.acquires != 0 || d.releases != 0 || h.m.Snapshot().Phase != PhaseReady {
				t.Fatal(status, err, d)
			}
		})
	}
}

func TestIdleDeadlineCrossedDuringFinalCheck(t *testing.T) {
	h, d := idleHarness(t)
	d.status.InFlight = 1
	h.m.cfg.Wait = func(ctx context.Context, _ time.Duration) error {
		h.mu.Lock()
		h.now = noon.Add(maxIdleWait - time.Second)
		h.mu.Unlock()
		d.status = contract.IdleStatus{IdleSeconds: 60}
		return ctx.Err()
	}
	d.onConfirm = func() {
		h.mu.Lock()
		h.now = noon.Add(maxIdleWait)
		h.mu.Unlock()
	}
	s, err := h.m.Coordinator().RunLocal(t.Context())
	if err != nil || s.State != "deferred" || s.Reason != "idle_timeout" || h.core.stops != 0 ||
		d.releases != 1 || h.core.released != 1 {
		t.Fatal(s, err, d, h.core)
	}
}

func TestCommittedOperationIgnoresCallerCancellation(t *testing.T) {
	h, _ := idleHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.m.cfg.Publish = func(s UpdateSnapshot) {
		if s.Phase == PhaseInstalling {
			cancel()
		}
	}
	s, err := h.m.Coordinator().RequestRemoteUpdate(ctx, "requested")
	if err != nil || s.State != "committed" || h.core.stops != 1 || h.relaunched != 1 || ctx.Err() == nil {
		t.Fatal(s, err, h.core)
	}
}

func TestIdlePrecommitAbortReleasesGate(t *testing.T) {
	for _, cause := range []string{"cancel", "marker", "edits", "expiry", "lost lease", "shutdown", "disabled"} {
		t.Run(cause, func(t *testing.T) {
			h, d := idleHarness(t)
			c := h.m.Coordinator()
			switch cause {
			case "cancel":
				d.onAcquire = func() {
					if !c.Cancel(c.Status().OperationID) {
						t.Fatal("could not cancel")
					}
				}
			case "marker":
				h.m.cfg.StateDir = filepath.Join(h.m.cfg.StateDir, "blocked")
				if err := os.WriteFile(h.m.cfg.StateDir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "edits":
				d.onConfirm = func() { h.m.cfg.HasUnsavedEdits = func() bool { return true } }
			case "expiry":
				d.onConfirm = func() { h.mu.Lock(); h.now = h.now.Add(leaseTTL); h.mu.Unlock() }
			case "lost lease":
				d.onConfirm = func() { d.status.LeaseID = "replacement" }
			case "shutdown":
				h.core.stopErr = errors.New("shutdown refused")
			case "disabled":
				d.onConfirm = func() {
					settings := h.m.Snapshot().Preferences
					settings.IdleAutoUpdate = false
					if _, err := h.m.SetPreferences(settings); err != nil {
						t.Fatal(err)
					}
				}
			}
			status, err := c.RunLocal(t.Context())
			if cause == "cancel" && (!errors.Is(err, context.Canceled) || status.State != "canceled") {
				t.Fatal(status, err)
			}
			if status.State == "committed" || !h.core.running || h.relaunched != 0 || d.acquires != 1 || d.releases != 1 || h.core.released != 1 ||
				cause != "shutdown" && h.core.stops != 0 {
				t.Fatal(status, err, d, h.core)
			}
			if _, err := os.Stat(h.m.statePath(pendingMarkerFile)); err == nil {
				t.Fatal("stale pending marker")
			}
		})
	}
}

func TestManualPreemptsRemoteWhichPreemptsLocal(t *testing.T) {
	h, d := idleHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := h.m.Coordinator()
	d.status.InFlight = 1
	waiting := make(chan UpdateSource, 2)
	h.m.cfg.Wait = func(ctx context.Context, _ time.Duration) error {
		waiting <- c.Status().Source
		<-ctx.Done()
		return ctx.Err()
	}
	local, remote := make(chan error, 1), make(chan error, 1)
	go func() { _, err := c.RunLocal(ctx); local <- err }()
	select {
	case source := <-waiting:
		if source != SourceLocalAuto {
			t.Fatal(source)
		}
	case err := <-local:
		t.Fatal("local exited early", err)
	}
	go func() { _, err := c.RequestRemoteUpdate(ctx, "remote"); remote <- err }()
	select {
	case source := <-waiting:
		if source != SourceRemote {
			t.Fatal(source)
		}
	case err := <-remote:
		t.Fatal("remote exited early", err)
	}
	if err := <-local; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.RunLocal(ctx); !errors.Is(err, errBusy) {
		t.Fatal("lower priority admitted")
	}
	if _, err := c.RequestRemoteUpdate(ctx, "duplicate"); !errors.Is(err, errBusy) {
		t.Fatal("duplicate admitted")
	}
	if c.Cancel("other") {
		t.Fatal("foreign cancel")
	}
	if s, err := h.m.Install(ctx); err != nil || s.Phase != PhaseInstalling {
		t.Fatal(s, err)
	}
	if err := <-remote; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s := c.Status(); s.Source != SourceManual || s.State != "committed" || h.core.stops != 1 || d.acquires != 0 {
		t.Fatal(s)
	}
}

func TestAutomaticInstallIsOptInAndRechecksCapability(t *testing.T) {
	for _, cause := range []string{"disabled", "manual", "auth", "changed", "signature"} {
		t.Run(cause, func(t *testing.T) {
			h, d := idleHarness(t)
			switch cause {
			case "disabled":
				if _, err := h.m.SetPreferences(prefs.DefaultUpdatePreferences()); err != nil {
					t.Fatal(err)
				}
			case "manual":
				h.m.cfg.ProbeInstall = func() InstallCapability { return InstallCapability{ManualOnly, "container"} }
			case "auth":
				h.m.cfg.ProbeInstall = func() InstallCapability { return InstallCapability{LocalAuthRequired, "install_not_writable"} }
			case "changed":
				probes := 0
				h.m.cfg.ProbeInstall = func() InstallCapability {
					probes++
					if probes == 1 {
						return InstallCapability{Unattended, "app_bundle"}
					}
					return InstallCapability{LocalAuthRequired, "install_not_writable"}
				}
			case "signature":
				h.m.key, _ = parsePublicKey(newTestKey(t).public)
			}
			result, err := h.m.Coordinator().RunLocal(t.Context())
			if err != nil || h.core.begins != 0 || h.core.stops != 0 || d.acquires != 0 || h.relaunched != 0 {
				t.Fatal(result, err)
			}
			if cause == "signature" && (result.State != "failed" || result.Reason != "verification") {
				t.Fatal(result)
			}
		})
	}
}

func TestRemoteUsesLocalSignedPackageAndStoppedCoreStaysStopped(t *testing.T) {
	h, d := idleHarness(t)
	h.core.running = false
	h.m.cfg.CoreStopped = func() bool { return true }
	settings := h.m.Snapshot().Preferences
	settings.IdleAutoUpdate = false
	if _, err := h.m.SetPreferences(settings); err != nil {
		t.Fatal(err)
	}
	status, err := h.m.Coordinator().RequestRemoteUpdate(t.Context(), "remote-request")
	if err != nil || status.State != "committed" || d.reads+d.acquires != 0 || h.core.starts+h.core.stops != 0 || h.relaunched != 1 || h.m.now().Sub(noon) != time.Minute {
		t.Fatal(status, err)
	}
	var marker PendingUpdate
	body, err := os.ReadFile(h.m.statePath(pendingMarkerFile))
	if err != nil || json.Unmarshal(body, &marker) != nil || marker.CoreWasRunning || marker.Source != SourceRemote || marker.OperationID != "remote-request" {
		t.Fatal(marker, err)
	}
}

func TestIdleSchedulerCancelsAndReleasesBeforeExit(t *testing.T) {
	h, d := idleHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.mu.Lock()
	h.now = noon.Add(firstCheckDelay)
	h.mu.Unlock()
	acquired := make(chan struct{})
	d.onAcquire = func() { close(acquired); <-ctx.Done() }
	done := make(chan struct{})
	go func() { defer close(done); h.m.Run(ctx) }()
	select {
	case <-acquired:
	case <-done:
		t.Fatal("scheduler exited before drain")
	}
	cancel()
	<-done
	if h.core.stops != 0 || d.releases != 1 || h.core.released != 1 {
		t.Fatal(d, h.core)
	}
}

func TestReservationRetriesAndDiscardsUncommittedMarker(t *testing.T) {
	for _, why := range []string{"begin", "ipc", "edits"} {
		t.Run(why, func(t *testing.T) {
			h, d := idleHarness(t)
			dirty := false
			switch why {
			case "begin":
				h.core.begin = errors.New("another operation")
			case "ipc":
				d.reserveError = errors.New("brief interruption")
			case "edits":
				h.m.cfg.HasUnsavedEdits = func() bool { return dirty }
				d.onConfirm = func() { dirty = true; d.onConfirm = nil }
			}
			wait := h.m.cfg.Wait
			h.m.cfg.Wait = func(ctx context.Context, duration time.Duration) error {
				if h.core.stops != 0 || h.m.Snapshot().Phase == PhaseError {
					t.Fatal("premature stop or failure")
				}
				if _, err := os.Stat(h.m.statePath(pendingMarkerFile)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("uncommitted marker", err)
				}
				h.core.begin = nil
				dirty = false
				d.status.IdleSeconds = 60
				return wait(ctx, duration)
			}
			s, err := h.m.Coordinator().RunLocal(t.Context())
			if err != nil || s.State != "committed" || h.core.stops != 1 || h.core.begins != 2 || h.m.now().Sub(noon) != idlePoll {
				t.Fatal(s, err, h.core)
			}
			if why == "edits" && d.releases != 1 {
				t.Fatal("lost lease", d)
			}
		})
	}
}

func TestIdleCommitRetriesBeforeShutdownAndUnlocksEditors(t *testing.T) {
	for _, cause := range []string{"expired", "lost", "lock_timeout", "late_edit", "expiry_during_lock", "refused"} {
		t.Run(cause, func(t *testing.T) {
			h, d := idleHarness(t)
			dirty, locked := false, false
			elapsed, expectedStops := idlePoll, 1
			expire := func() {
				h.mu.Lock()
				h.now = h.now.Add(31 * time.Second)
				h.mu.Unlock()
			}
			h.m.cfg.HasUnsavedEdits = func() bool { return dirty }
			h.m.cfg.LockEditors = func(ctx context.Context) (func(), bool) {
				if _, ok := ctx.Deadline(); !ok || locked {
					t.Fatal("missing deadline or previous editors still locked")
				}
				if d.acquires == 1 {
					switch cause {
					case "lock_timeout":
						return nil, false
					case "late_edit":
						dirty = true // hold arrives after the last clean probe
					case "expiry_during_lock":
						expire()
					}
				}
				locked = true
				return func() { locked = false }, true
			}
			switch cause {
			case "expired":
				d.onConfirm = func() { expire(); d.onConfirm = nil }
				elapsed += 31 * time.Second
			case "lost":
				d.onConfirm = func() { d.status.LeaseID = "other"; d.onConfirm = nil }
			case "expiry_during_lock":
				elapsed += 31 * time.Second
			case "refused":
				h.core.stopErr = control.ErrDrainLeaseLost
				expectedStops++
			}
			wait := h.m.cfg.Wait
			h.m.cfg.Wait = func(ctx context.Context, duration time.Duration) error {
				if locked || !h.core.running || h.core.released != 1 || d.releases != 1 ||
					h.core.stops != expectedStops-1 || h.m.Snapshot().Phase != PhaseReady || h.m.Coordinator().Status().State != "waiting_idle" {
					t.Fatal("did not undo first attempt", h.core, d)
				}
				if _, err := os.Stat(h.m.statePath(pendingMarkerFile)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("uncommitted marker", err)
				}
				dirty, h.core.stopErr = false, nil
				d.status.IdleSeconds = 60
				return wait(ctx, duration)
			}
			status, err := h.m.Coordinator().RunLocal(t.Context())
			if err != nil || status.State != "committed" || !locked || h.relaunched != 1 || h.core.stops != expectedStops ||
				h.core.begins != 2 || d.acquires != 2 || d.releases != 1 || h.m.now().Sub(noon) != elapsed {
				t.Fatal(status, err, d, h.core)
			}
		})
	}
}

func TestLeaseRetryKeepsOriginalDeadline(t *testing.T) {
	h, d := idleHarness(t)
	d.onConfirm = func() {
		h.mu.Lock()
		h.now = noon.Add(maxIdleWait - time.Second)
		h.mu.Unlock()
	}
	wait := h.m.cfg.Wait
	h.m.cfg.Wait = func(ctx context.Context, duration time.Duration) error {
		if duration != time.Second {
			t.Fatalf("retry exceeded remaining budget: %v", duration)
		}
		return wait(ctx, duration)
	}
	s, err := h.m.Coordinator().RunLocal(t.Context())
	if err != nil || s.State != "deferred" || s.Reason != "idle_timeout" || h.core.stops != 0 ||
		d.acquires != 1 || d.releases != 1 || h.m.now().Sub(noon) != maxIdleWait {
		t.Fatal(s, err, d, h.core)
	}
}

func TestCanceledPreemptorKeepsOldOwnerVisibleUntilCleanup(t *testing.T) {
	h, _ := idleHarness(t)
	c := h.m.Coordinator()
	owner, err := c.begin(t.Context(), SourceLocalAuto, "local")
	if err != nil {
		t.Fatal(err)
	}
	remoteCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := c.begin(remoteCtx, SourceRemote, "remote"); result <- err }()
	select {
	case <-owner.ctx.Done():
	case err := <-result:
		t.Fatal("preemptor exited early", err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s := c.Status(); s.OperationID != "local" {
		t.Fatal("owner disappeared", s)
	}
	if _, err := c.begin(t.Context(), SourceLocalAuto, "duplicate"); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	c.finish(owner, UpdateSnapshot{})
	if s := c.Status(); s.State != "canceled" {
		t.Fatal(s)
	}
}

func TestRemoteDeferralDoesNotInheritManualError(t *testing.T) {
	h, _ := idleHarness(t)
	h.m.fail(0, failure("download", "previous failure"))
	h.m.cfg.ProbeInstall = func() InstallCapability { return InstallCapability{ManualOnly, "container"} }
	s, err := h.m.Coordinator().RequestRemoteUpdate(t.Context(), "remote")
	if err != nil || s.State != "deferred" || s.Reason != "container" || h.m.Snapshot().InstallCapability.Mode != ManualOnly {
		t.Fatal(s, err)
	}
	h.m.cfg.ProbeInstall = func() InstallCapability { return InstallCapability{Unattended, "app_bundle"} }
	h.m.retryAfter = h.m.now().Add(time.Hour)
	s, err = h.m.Coordinator().RequestRemoteUpdate(t.Context(), "limited")
	if err != nil || s.State != "deferred" || s.Reason != "rate_limit" {
		t.Fatal(s, err)
	}
}

type acceptedStopFailure bool

func (acceptedStopFailure) Error() string                  { return "stop failed after acceptance" }
func (e acceptedStopFailure) StoppedAfterAcceptance() bool { return bool(e) }

func TestAcceptedStopFailureReconcilesWithoutReleasingConsumedLease(t *testing.T) {
	for _, tc := range []struct {
		name                string
		stopped, startFails bool
		starts              int
		want                string
	}{
		{"stopped", true, false, 1, "failed"}, {"start failed", true, true, 1, "recovery_required"}, {"unconfirmed", false, false, 0, "recovery_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d := idleHarness(t)
			h.core.stopErr = acceptedStopFailure(tc.stopped)
			if tc.startFails {
				h.core.startErr = errors.New("could not restart")
			}
			s, err := h.m.Coordinator().RunLocal(t.Context())
			if err != nil || s.State != tc.want || h.core.starts != tc.starts || h.core.released != 1 || d.releases != 0 || h.relaunched != 0 {
				t.Fatal(s, err, d, h.core)
			}
			body, err := os.ReadFile(h.m.statePath(resultFile))
			var result UpdateResult
			if err != nil || json.Unmarshal(body, &result) != nil || result.Status != tc.want {
				t.Fatal(string(body), err)
			}
		})
	}
}
