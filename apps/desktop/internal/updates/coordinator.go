package updates

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	minimumIdle = contract.MinDrainIdleSeconds * time.Second
	maxIdleWait = 30 * time.Minute
	idlePoll    = 5 * time.Second
	leaseTTL    = 30 * time.Second
)

// DrainClient is implemented by control.Drain on the local operator channel.
type DrainClient interface {
	IdleStatus(context.Context) (contract.IdleStatus, error)
	AcquireDrainLease(context.Context, time.Duration, time.Duration) (contract.DrainResult, error)
	ReleaseDrainLease(context.Context, string) error
}

type UpdateSource string

const (
	SourceLocalAuto UpdateSource = "local_auto"
	SourceRemote    UpdateSource = "remote"
	SourceManual    UpdateSource = "manual"
)

func (s UpdateSource) priority() int {
	switch s {
	case SourceManual:
		return 3
	case SourceRemote:
		return 2
	default:
		return 1
	}
}

type OperationStatus struct {
	OperationID string
	Source      UpdateSource
	State       string
	Reason      string
}

// UpdateCoordinator is the host-side interface for a future remote caller.
// Only an operation ID crosses that boundary. The release channel, package
// URLs, signature key and installer are always selected locally.
type UpdateCoordinator interface {
	Plan() InstallCapability
	RequestRemoteUpdate(context.Context, string) (OperationStatus, error)
	Status() OperationStatus
	Cancel(string) bool
}

type operation struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	status OperationStatus
}

// Coordinator arbitrates priority. The winner waits for the old download,
// staged files and any uncommitted lease to be released before touching the cache.
type Coordinator struct {
	manager *Manager
	mu      sync.Mutex
	active  *operation
	owner   *operation // may be cleaning up while a higher priority operation waits
	last    OperationStatus
}

func (m *Manager) Coordinator() *Coordinator { return &m.coordinator }

func (c *Coordinator) Plan() InstallCapability {
	m := c.manager
	plan := m.capability()
	if plan != m.Snapshot().InstallCapability {
		m.publish(func() { m.snapshot.InstallCapability = plan })
	}
	return plan
}

func (c *Coordinator) Status() OperationStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active != nil {
		return c.active.status
	}
	return c.last
}

func (c *Coordinator) Cancel(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.status.OperationID != id || c.active.status.State == "committed" {
		return false
	}
	c.active.cancel()
	return true
}

var errBusy = errors.New("An update operation is already running")

func (c *Coordinator) begin(ctx context.Context, source UpdateSource, id string) (*operation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if id == "" {
		id = rand.Text()
	}
	c.mu.Lock()
	if prev := c.active; prev != nil {
		if prev.status.State == "committed" || source.priority() <= prev.status.Source.priority() {
			c.mu.Unlock()
			return nil, errBusy
		}
		prev.cancel()
	}
	ctx, cancel := context.WithCancel(ctx)
	op := &operation{ctx: ctx, cancel: cancel, status: OperationStatus{OperationID: id, Source: source, State: "running"}}
	c.active = op
	if old := c.owner; old != nil {
		c.mu.Unlock()
		select {
		case <-old.done:
		case <-ctx.Done():
		}
		c.mu.Lock()
	}
	// Claim the slot and publish its owner together. Even a canceled
	// preemptor must leave an unfinished previous owner visible.
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		if c.active == op {
			op.status.State = "canceled"
			c.last, c.active = op.status, c.owner
		}
		cancel()
		return nil, err
	}
	op.done = make(chan struct{})
	c.owner = op
	return op, nil
}

// The serialized package pipeline also runs during auto-download inside
// checkRelease. Attribute its progress to the owner, never a waiting preemptor.
func (c *Coordinator) packagePhase(phase string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if op := c.owner; op != nil && op.status.Source == SourceRemote && op.status.State != "committed" {
		op.status.State = phase
	}
}

func (c *Coordinator) state(op *operation, state, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	op.status.State, op.status.Reason = state, reason
}

func (c *Coordinator) complete(op *operation, state, reason string) OperationStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	op.cancel()
	op.status.State, op.status.Reason = state, reason
	if c.owner == op {
		c.owner = nil
		close(op.done)
		c.manager.wakeScheduler()
	}
	if c.active == op && state != "committed" {
		c.last, c.active = op.status, c.owner
	}
	return op.status
}

func (c *Coordinator) finish(op *operation, s UpdateSnapshot) OperationStatus {
	switch {
	case op.status.State == "deferred" || op.status.State == "canceled" || op.status.State == "recovery_required":
		return c.complete(op, op.status.State, op.status.Reason)
	case s.Phase == PhaseError:
		reason := "update"
		if s.ErrorCode != nil {
			reason = *s.ErrorCode
		}
		return c.complete(op, "failed", reason)
	case op.status.State == "committed" && s.Phase == PhaseInstalling:
		return c.complete(op, "committed", "")
	case op.ctx.Err() != nil:
		return c.complete(op, "canceled", "")
	default:
		return c.complete(op, string(s.Phase), "")
	}
}

func (c *Coordinator) RequestRemoteUpdate(ctx context.Context, id string) (OperationStatus, error) {
	if id == "" {
		return OperationStatus{}, errors.New("missing update operation ID")
	}
	return c.run(ctx, SourceRemote, id, false)
}

// RunLocal checks the configured channel now. Only the opt-in policy
// enables automatic installation. The normal scheduler uses the same path.
func (c *Coordinator) RunLocal(ctx context.Context) (OperationStatus, error) {
	return c.run(ctx, SourceLocalAuto, "", false)
}

func (c *Coordinator) run(ctx context.Context, source UpdateSource, id string, scheduled bool) (OperationStatus, error) {
	op, err := c.begin(ctx, source, id)
	if err != nil {
		return OperationStatus{}, err
	}
	return c.runClaimed(op, source, scheduled, nil)
}

func (c *Coordinator) runClaimed(op *operation, source UpdateSource, scheduled bool, exact *githubRelease) (OperationStatus, error) {
	var err error
	m := c.manager
	if scheduled {
		if delay, on := m.automaticCheckDelay(); !on || delay > 0 {
			return c.complete(op, "deferred", "not_due"), nil
		}
	}
	plan := c.Plan()
	if source == SourceRemote && plan.Mode != Unattended {
		return c.complete(op, "deferred", plan.Reason), nil
	}
	if source == SourceRemote {
		m.mu.Lock()
		limited := m.retryAfter.After(m.now())
		m.mu.Unlock()
		if limited {
			return c.complete(op, "deferred", "rate_limit"), nil
		}
	}
	s := m.checkRelease(op.ctx, exact)
	if exact != nil && (s.LatestVersion == nil || normalizedVersion(exact.TagName) != *s.LatestVersion) {
		return c.complete(op, "failed", "target"), nil
	}
	if op.ctx.Err() == nil && (source == SourceRemote || s.Preferences.IdleAutoUpdate) {
		switch {
		case plan.Mode != Unattended:
			c.state(op, "deferred", plan.Reason)
		case s.Phase == PhaseAvailable || s.Phase == PhaseReady:
			m.mu.Lock()
			generation := m.generation
			m.mu.Unlock()
			if s.Phase == PhaseAvailable {
				m.downloadLocked(op.ctx, generation, nil)
				m.scheduleNextCheck(generation)
				s = m.Snapshot()
			}
			if op.ctx.Err() == nil && s.Phase == PhaseReady {
				s, err = m.installLocked(op)
				if err != nil {
					c.state(op, "deferred", "not_ready")
				}
			}
		}
	}
	if op.ctx.Err() != nil && op.status.State != "committed" {
		err = op.ctx.Err()
	}
	return c.finish(op, s), err
}

func waitForPoll(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) unsaved() bool {
	return m.cfg.HasUnsavedEdits != nil && m.cfg.HasUnsavedEdits()
}

// reservation holds off Core starts while a lease is acquired and consumed.
// Abort it on every return before shutdown, using a fresh cleanup context.
type reservation struct {
	release  func()
	running  bool
	lease    contract.IdleStatus
	deadline time.Time
}

func (m *Manager) abort(r reservation) {
	if r.lease.LeaseID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.cfg.Drain.ReleaseDrainLease(ctx, r.lease.LeaseID); err != nil {
			log.Printf("release update lease: %v", err)
		}
	}
	r.release()
}

func (m *Manager) reserve(ctx context.Context, manual bool, stopped bool) (reservation, bool, error) {
	release, running, err := m.cfg.Core.BeginUpdate()
	if err != nil {
		return reservation{}, false, err
	}
	r := reservation{release: release, running: running}
	if manual {
		return r, true, nil
	}
	if stopped == running {
		release()
		return reservation{}, false, nil
	}
	if running {
		// If cancellation races a successful response, still collect the
		// ID so we can explicitly release it instead of waiting for expiry.
		request, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		result, err := m.cfg.Drain.AcquireDrainLease(request, leaseTTL, minimumIdle)
		cancel()
		if result.Decision != contract.DrainAcquired || err != nil {
			if result.Decision == contract.DrainAcquired {
				r.lease = result.Status
			}
			m.abort(r)
			return reservation{}, false, err
		}
		r.lease = result.Status
	}
	return r, true, nil
}

func (c *Coordinator) awaitIdle(ctx context.Context, op *operation, deadline time.Time) (reservation, error) {
	m := c.manager
	c.state(op, "waiting_idle", "")
	var stoppedAt time.Time
	for {
		if err := ctx.Err(); err != nil {
			return reservation{}, err
		}
		if !m.now().Before(deadline) {
			c.state(op, "deferred", "idle_timeout")
			return reservation{}, nil
		}
		if op.status.Source == SourceLocalAuto && !m.Snapshot().Preferences.IdleAutoUpdate {
			c.state(op, "deferred", "disabled")
			return reservation{}, nil
		}
		stopped := m.cfg.CoreStopped != nil && m.cfg.CoreStopped()
		if !stopped {
			stoppedAt = time.Time{}
		} else if stoppedAt.IsZero() {
			stoppedAt = m.now()
		}
		ready := stopped && m.now().Sub(stoppedAt) >= minimumIdle
		if !stopped && m.cfg.Drain != nil {
			s, err := m.cfg.Drain.IdleStatus(ctx)
			ready = err == nil && !s.Draining && s.InFlight == 0 && s.IdleSeconds >= int64(minimumIdle/time.Second)
		}
		if ready && !m.unsaved() && ctx.Err() == nil && m.now().Before(deadline) {
			if plan := c.Plan(); plan.Mode != Unattended {
				c.state(op, "deferred", plan.Reason)
				return reservation{}, nil
			}
			r, ok, err := m.reserve(ctx, false, stopped)
			if err == nil && ok {
				if ctx.Err() == nil && !m.unsaved() && m.now().Before(deadline) {
					r.deadline = deadline
					return r, nil
				}
				m.abort(r)
			}
		}
		if err := m.waitIdlePoll(ctx, deadline); err != nil {
			return reservation{}, err
		}
	}
}

func (m *Manager) waitIdlePoll(ctx context.Context, deadline time.Time) error {
	remaining := deadline.Sub(m.now())
	if remaining <= 0 {
		return ctx.Err()
	}
	wait := m.cfg.Wait
	if wait == nil {
		wait = waitForPoll
	}
	return wait(ctx, min(idlePoll, remaining))
}
