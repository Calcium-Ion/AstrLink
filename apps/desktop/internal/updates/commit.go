package updates

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

var errRetryIdle = errors.New("gateway or editor became busy")

// installLocked owns the manager's operation slot throughout preparation,
// the idle wait and commit. Core keeps serving until all checks have passed.
func (m *Manager) installLocked(op *operation) (UpdateSnapshot, error) {
	manual := op.status.Source == SourceManual
	m.mu.Lock()
	if m.snapshot.Development || m.snapshot.Phase != PhaseReady || m.pending == nil {
		m.mu.Unlock()
		return UpdateSnapshot{}, errors.New("No verified update is ready to install")
	}
	p, generation, genCtx := m.pending, m.generation, m.generationCtx
	if manual {
		m.snapshot.Phase = PhaseInstalling
	}
	m.mu.Unlock()
	if manual {
		m.publish(func() {})
	}
	ctx, cancel := m.operationContext(op.ctx, genCtx)
	defer cancel()
	ready := func() {
		m.publish(func() {
			if m.generation == generation {
				m.snapshot.ready(p.file.Size)
			}
		})
	}
	m.coordinator.packagePhase("verifying")
	if err := m.cache.verified(p.file, m.key); err != nil {
		_ = os.Remove(m.cache.path(p.file))
		m.fail(generation, failure("verification", "%v", err))
		return m.Snapshot(), nil
	}
	if prep, ok := p.installer.(preparer); ok {
		defer prep.Discard()
		err := prep.Prepare(ctx)
		if ctx.Err() != nil {
			ready()
			return m.Snapshot(), nil
		}
		if err != nil {
			m.fail(generation, failure("install", "%v", err))
			return m.Snapshot(), nil
		}
	}
	if ctx.Err() != nil {
		ready()
		return m.Snapshot(), nil
	}
	var r reservation
	var marker PendingUpdate
	var err error
	if m.deb {
		// pkexec combines authorization and the apt transaction. Keep the gateway
		// available during both. Never leave a restart marker for a dismissed prompt.
		if !manual {
			ready()
			return m.Snapshot(), nil
		}
		if _, statErr := os.Stat(m.statePath(pendingMarkerFile)); !errors.Is(statErr, os.ErrNotExist) {
			m.fail(generation, failure("install", "pending update needs verification"))
			return m.Snapshot(), nil
		}
		if err = p.installer.Install(ctx, nil); err != nil {
			if errors.Is(err, errDebNotAuthorized) || ctx.Err() != nil {
				m.coordinator.state(op, "canceled", "authorization_canceled")
				ready()
			} else {
				m.fail(generation, failure("install", "%v", err))
			}
			return m.Snapshot(), nil
		}
		// apt has replaced the installed files. The remaining restart and
		// verification steps must survive cancellation of the original call.
		m.coordinator.state(op, "committed", "")
		ctx = context.WithoutCancel(ctx)
	}
	deadline := m.now().Add(maxIdleWait)
	for {
		if manual {
			r, _, err = m.reserve(ctx, true, false)
		} else {
			r, err = m.coordinator.awaitIdle(ctx, op, deadline)
		}
		if err != nil && ctx.Err() == nil {
			m.fail(generation, failure("shutdown", "%v", err))
			return m.Snapshot(), nil
		}
		if r.release == nil {
			ready()
			return m.Snapshot(), nil
		}
		marker = PendingUpdate{OperationID: op.status.OperationID, Source: op.status.Source,
			ExpectedVersion: p.manifest.Version, PreviousVersion: m.cfg.CurrentVersion,
			StartedAt: m.now().UTC(), CoreWasRunning: r.running}
		err = m.coordinator.commit(ctx, op, r, marker, generation)
		if err == nil {
			m.publish(func() {})
			err = m.stopForUpdate(context.WithoutCancel(ctx), &r, manual)
			if !errors.Is(err, errRetryIdle) {
				break
			}
			// No shutdown was accepted. Undo this attempt, including the
			// durable marker, before another operation can claim the slot.
			if removeErr := os.Remove(m.statePath(pendingMarkerFile)); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				err = removeErr
			}
		}
		m.abort(r)
		if errors.Is(err, errRetryIdle) && ctx.Err() == nil {
			m.coordinator.state(op, "waiting_idle", "")
			ready()
			if err = m.waitIdlePoll(ctx, deadline); err == nil {
				continue
			}
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			ready()
		} else {
			m.fail(generation, failure("install", "%v", err))
		}
		return m.Snapshot(), nil
	}
	ctx = context.WithoutCancel(ctx)
	failed := func(code string, err error, recovery bool) {
		status := "failed"
		if recovery {
			status = "recovery_required"
			m.coordinator.state(op, status, code)
		}
		if _, e := m.terminal(marker, status, err.Error()); e != nil {
			log.Printf("record failed update: %v", e)
		}
		m.fail(generation, failure(code, "%v", err))
	}
	if err != nil {
		var accepted interface{ StoppedAfterAcceptance() bool }
		if errors.As(err, &accepted) {
			// Core may have consumed the lease. Never release it or kill a different generation.
			r.release()
			recovery := true
			if accepted.StoppedAfterAcceptance() {
				if startErr := m.cfg.Core.Start(); startErr == nil {
					recovery = false
				} else {
					err = errors.Join(err, startErr)
				}
			}
			failed("shutdown", err, recovery)
		} else {
			m.abort(r)
			failed("shutdown", err, m.deb)
		}
		return m.Snapshot(), nil
	}
	if err := m.cfg.Core.WaitForProcessTreeExit(ctx, helperExitTimeout); err != nil {
		log.Printf("astrlink: installing the update before the gateway fully exited: %v", err)
	}
	if !m.deb {
		err = p.installer.Install(ctx, nil)
	}
	if err == nil && m.appImage != "" && m.cfg.RelaunchAppImage == nil {
		err = restartAfterExit(m.appImage, relaunchArgs(os.Args[1:]))
	}
	if err != nil {
		r.release()
		recovery := false
		if r.running {
			if startErr := m.cfg.Core.Start(); startErr != nil {
				recovery = true
				err = errors.New(err.Error() + "; gateway recovery failed: " + startErr.Error())
			}
		}
		failed("install", err, recovery)
		return m.Snapshot(), nil
	}
	m.cache.clear()
	m.restart(p.installer)
	return m.Snapshot(), nil
}

// stopForUpdate keeps unattended windows locked from their final clean
// acknowledgement until relaunch. Every abort or failed install releases them.
func (m *Manager) stopForUpdate(ctx context.Context, r *reservation, manual bool) error {
	if manual {
		if r.running {
			return m.cfg.Core.StopAndWait(ctx)
		}
		return nil
	}
	if lock := m.cfg.LockEditors; lock != nil {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		unlock, ok := lock(probe)
		cancel()
		if !ok || unlock == nil {
			return errRetryIdle
		}
		release := r.release
		r.release = func() { unlock(); release() }
	}
	// A host hold can arrive while the windows acknowledge the lock.
	if m.unsaved() || !m.now().Before(r.deadline) {
		return errRetryIdle
	}
	if !r.running {
		return nil
	}
	if !ownsLease(r.lease, r.lease.LeaseID, m.now()) {
		return errRetryIdle
	}
	err := m.cfg.Core.StopDrained(ctx, r.lease.LeaseID)
	if errors.Is(err, control.ErrDrainLeaseLost) {
		return errRetryIdle
	}
	return err
}

// commit is the point after which a higher priority request or cancellation
// must not overtake this operation. No locks are held across disk or IPC.
func (c *Coordinator) commit(ctx context.Context, op *operation, r reservation, marker PendingUpdate, generation uint64) error {
	m := c.manager
	path := m.statePath(pendingMarkerFile)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("pending update needs verification")
	}
	committed := false
	defer func() {
		if !committed {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("discard uncommitted marker: %v", err)
			}
		}
	}()
	// WriteFileAtomic can fail syncing the directory after the rename.
	if err := writeRecord(path, marker); err != nil {
		return err
	}
	if op.status.Source != SourceManual {
		if r.running {
			// A frozen process, slow disk or Core restart may have lost the
			// lease. Confirm its identity before stopping a serving gateway.
			s, err := m.cfg.Drain.IdleStatus(ctx)
			if err != nil || !ownsLease(s, r.lease.LeaseID, m.now()) {
				return errRetryIdle
			}
		}
		if m.unsaved() {
			return errRetryIdle
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.active != op || (op.status.State != "committed" && op.ctx.Err() != nil) || ctx.Err() != nil || m.generation != generation ||
		op.status.Source == SourceLocalAuto && !m.snapshot.Preferences.IdleAutoUpdate {
		return context.Canceled
	}
	if !r.deadline.IsZero() && !m.now().Before(r.deadline) {
		op.status.State, op.status.Reason = "deferred", "idle_timeout"
		return context.Canceled
	}
	m.snapshot.Phase = PhaseInstalling
	op.status.State = "committed"
	committed = true
	return nil
}

func ownsLease(s contract.IdleStatus, id string, now time.Time) bool {
	return id != "" && s.Draining && s.InFlight == 0 && s.LeaseID == id && s.LeaseExpiresAt != nil && s.LeaseExpiresAt.After(now.Add(time.Second))
}
