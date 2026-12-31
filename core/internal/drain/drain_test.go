package drain

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestContinuousIdleLeaseOwnershipAndExpiry(t *testing.T) {
	now := time.Unix(100, 0)
	c := Coordinator{Gate: New(func() time.Time { return now })}
	acquire := func(want contract.DrainDecision) contract.IdleStatus {
		t.Helper()
		r, err := c.AcquireDrainLease(t.Context(), time.Minute, time.Minute)
		if err != nil || r.Decision != want {
			t.Fatalf("acquire = %+v, %v, want %s", r, err, want)
		}
		return r.Status
	}
	now = now.Add(2 * time.Minute)
	if !c.Begin() {
		t.Fatal("work refused")
	}
	now = now.Add(3 * time.Minute)
	if s := acquire(contract.DrainBusy); s.InFlight != 1 || s.IdleSeconds != 0 {
		t.Fatal(s)
	}
	c.End()
	last := now
	now = now.Add(-time.Minute)
	c.Activity()
	now = last.Add(time.Minute - time.Nanosecond)
	if s := acquire(contract.DrainNotIdle); s.IdleSeconds != 59 {
		t.Fatal(s)
	}
	now = last.Add(time.Minute)
	s := acquire(contract.DrainAcquired)
	if !s.Draining || s.LeaseID == "" || !s.LeaseExpiresAt.Equal(now.Add(time.Minute)) || c.Begin() {
		t.Fatal(s)
	}
	acquire(contract.DrainAlreadyLeased)
	if c.ReleaseDrainLease("wrong") || c.Begin() {
		t.Fatal("foreign release succeeded")
	}
	now = now.Add(time.Minute)
	if !c.Begin() {
		t.Fatal("expiry did not restore admission")
	}
	c.End()
	now = now.Add(time.Minute)
	next := acquire(contract.DrainAcquired)
	if c.ReleaseDrainLease(s.LeaseID) || !c.ReleaseDrainLease(next.LeaseID) || !c.Begin() {
		t.Fatal("stale or current release mishandled")
	}
	c.End()
}

func TestAdmissionAndDrainAreExclusive(t *testing.T) {
	for _, first := range []string{"work", "drain"} {
		t.Run(first, func(t *testing.T) {
			c := Coordinator{Gate: New(func() time.Time { return time.Unix(100, 0) })}
			started, proceed := make(chan struct{}), make(chan struct{})
			c.Pending = func(context.Context) (int, error) { close(started); <-proceed; return 0, nil }
			result := make(chan contract.DrainResult, 1)
			go func() {
				r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
				if err != nil {
					t.Error(err)
				}
				result <- r
			}()
			<-started
			if first == "work" {
				admitted := c.Begin()
				close(proceed)
				if r := <-result; !admitted || r.Decision != contract.DrainBusy {
					t.Fatal(admitted, r)
				}
				c.End()
			} else {
				close(proceed)
				if r := <-result; r.Decision != contract.DrainAcquired || c.Begin() {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestQueueReadDoesNotBlockAdmissionOrMissCompletedWork(t *testing.T) {
	c := Coordinator{Gate: New(nil)}
	c.Pending = func(context.Context) (int, error) {
		if !c.Begin() {
			t.Fatal("admission refused")
		}
		c.End()
		return 0, nil
	}
	r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
	if err != nil || r.Decision != contract.DrainBusy {
		t.Fatal(r, err)
	}
	c.Pending = func(context.Context) (int, error) { return 0, errors.New("storage unavailable") }
	if _, err := c.AcquireDrainLease(t.Context(), time.Minute, 0); err == nil || !c.Begin() {
		t.Fatal("queue error did not fail safely")
	}
	c.End()
}
