package ui

import (
	"context"
	"sync"
)

// Reservation happens on the broker or transport worker, before either can
// enqueue a window. Only the shell worker may retire an active reservation.
type credentialSlot struct {
	mu              sync.Mutex
	active, waiting *credentialReservation
}

type credentialReservation struct {
	ctx     context.Context
	remote  bool
	present func()
}

func (slot *credentialSlot) reserve(r *credentialReservation) (active, ok bool) {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.active == nil {
		slot.active = r
		return true, true
	}
	// A previous local decision may still be awaiting shell cleanup.
	if r.remote || !slot.active.remote && slot.active.ctx.Err() == nil ||
		slot.waiting != nil && slot.waiting.ctx.Err() == nil {
		return false, false
	}
	slot.waiting = r
	return false, true
}

func (slot *credentialSlot) release(r *credentialReservation) (owned bool, next *credentialReservation) {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.waiting == r {
		slot.waiting = nil
	}
	if slot.active != r {
		return false, nil
	}
	slot.active, slot.waiting = slot.waiting, nil
	return true, slot.active
}
