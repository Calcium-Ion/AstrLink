// Package drain coordinates Core work admission with a short desktop update lease.
package drain

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Gate is shared by all listeners and the storage writer queue.
type Gate struct {
	mu           sync.Mutex
	now          func() time.Time
	lastActivity time.Time
	inFlight     int
	revision     uint64
	shuttingDown bool
	leaseID      string
	expires      time.Time
}

func New(now func() time.Time) *Gate {
	if now == nil {
		now = time.Now
	}
	return &Gate{now: now, lastActivity: now()}
}

// Check expiry on every access, including admission. There is no timer that
// can be delayed by sleep or accidentally release a subsequent lease.
func (g *Gate) expire(now time.Time) {
	if !g.shuttingDown && g.leaseID != "" && !now.Before(g.expires) {
		g.leaseID, g.expires = "", time.Time{}
	}
}

func (g *Gate) touch(now time.Time) {
	g.revision++
	if now.After(g.lastActivity) {
		g.lastActivity = now
	}
}

// Begin admits one unit of work. A successful Begin must be paired with End.
// A nil gate leaves standalone handlers and offline stores uncoordinated.
func (g *Gate) Begin() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	if g.leaseID != "" {
		return false
	}
	g.inFlight++
	g.touch(now)
	return true
}

func (g *Gate) End() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight--
	g.touch(g.now())
}

// Activity records completion of work that expires outside a request.
func (g *Gate) Activity() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.touch(g.now())
}

// Coordinator also considers work that survives the request that created
// it. Changes to that queue must occur under Begin/End or record Activity.
type Coordinator struct {
	*Gate
	Pending func(context.Context) (int, error)
}

func (c Coordinator) IdleStatus(ctx context.Context) (contract.IdleStatus, error) {
	result, err := c.check(ctx, 0, 0)
	return result.Status, err
}

func (c Coordinator) AcquireDrainLease(ctx context.Context, ttl, minIdle time.Duration) (contract.DrainResult, error) {
	if ttl <= 0 || ttl > contract.MaxDrainTTLSeconds*time.Second || minIdle < 0 {
		return contract.DrainResult{}, errors.New("invalid drain lease duration")
	}
	return c.check(ctx, ttl, minIdle)
}

func (c Coordinator) check(ctx context.Context, ttl, minIdle time.Duration) (contract.DrainResult, error) {
	// Never hold the admission mutex across queue or storage reads. Even a
	// request which starts AND finishes during a read invalidates the check.
	c.mu.Lock()
	revision := c.revision
	c.mu.Unlock()
	var pending int
	if c.Pending != nil {
		var err error
		pending, err = c.Pending(ctx)
		if err != nil {
			return contract.DrainResult{}, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return contract.DrainResult{}, err
	}
	now := c.now()
	c.expire(now)
	count := c.inFlight + pending
	idle := max(now.Sub(c.lastActivity), 0)
	if count > 0 {
		idle = 0
	}
	var decision contract.DrainDecision
	if ttl != 0 {
		switch {
		case c.leaseID != "":
			decision = contract.DrainAlreadyLeased
		case count > 0 || revision != c.revision:
			decision = contract.DrainBusy
		case idle < minIdle:
			decision = contract.DrainNotIdle
		default:
			c.leaseID = rand.Text()
			c.expires = now.Add(ttl)
			decision = contract.DrainAcquired
		}
	}
	status := contract.IdleStatus{InFlight: count, IdleSeconds: int64(idle / time.Second), Draining: c.leaseID != "", LeaseID: c.leaseID}
	if status.Draining {
		expiry := c.expires.UTC()
		status.LeaseExpiresAt = &expiry
	}
	return contract.DrainResult{Decision: decision, Status: status}, nil
}

func (g *Gate) ReleaseDrainLease(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(g.now())
	if g.shuttingDown || id == "" || id != g.leaseID {
		return false
	}
	g.leaseID, g.expires = "", time.Time{}
	return true
}

// CommitShutdown permits an ordinary shutdown only without an active lease.
// It consumes a matching lease only when Core itself is about to
// cancel its serving context. From here the listeners must stay closed to
// new work even if shutdown outlasts the lease or the host disconnects.
func (g *Gate) CommitShutdown(id string) bool {
	if g == nil {
		return id == ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(g.now())
	if g.shuttingDown || id != g.leaseID {
		return false
	}
	if id != "" {
		g.shuttingDown = true
	}
	return true
}
