package bridge

import (
	"context"
	"sync"
)

// A page belongs to exactly one native generation. A ready message pins its
// document once. Only a new native endpoint can start a different generation.
type page struct {
	router *router
	ep     Endpoint
	caller Caller
	ctx    context.Context
	cancel context.CancelFunc
	outbox chan packet

	mu            sync.Mutex
	document      string
	documentBytes int
	active        map[string]*request
	incoming      int
	outgoing      map[string]*transmission
	transfers     transferQueue

	events   []queuedEvent
	draining bool
	eventID  uint64
}

type request struct {
	ctx     context.Context
	cancel  context.CancelFunc
	partial *assembly
	large   bool
	method  *method
	slot    *reservation
}

func (r *router) Attach(ep Endpoint) {
	caller := ep.Caller()
	parent := ep.Context()
	if parent.Err() != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.pages[caller.WindowID]; old != nil {
		if old.caller.Epoch >= caller.Epoch {
			return
		}
		old.cancel()
	}
	ctx, cancel := context.WithCancel(ContextWithCaller(parent, caller))
	p := &page{router: r, ep: ep, caller: caller, ctx: ctx, cancel: cancel,
		documentBytes: maxDocumentBytes,
		transfers:     transferQueue{budget: outgoingBudget, headroom: snapshotHeadroom},
		active:        make(map[string]*request), outgoing: make(map[string]*transmission), outbox: make(chan packet, 256)}
	r.pages[caller.WindowID] = p
	context.AfterFunc(ctx, func() {
		r.mu.Lock()
		if r.pages[caller.WindowID] == p {
			delete(r.pages, caller.WindowID)
		}
		r.mu.Unlock()

		p.mu.Lock()
		for _, req := range p.active {
			if req.partial != nil {
				req.partial.timer.Stop()
			}
		}
		clear(p.active)
		for _, e := range p.events {
			p.transfers.replaceEvent(e.charge, eventCharge{})
		}
		p.events = nil
		p.mu.Unlock()
	})
	go p.writeLoop()
}

func (r *router) Detach(caller Caller) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.pages[caller.WindowID]; p != nil && p.caller == caller {
		delete(r.pages, caller.WindowID)
		p.cancel()
	}
}

func (r *router) current(caller Caller) *page {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p := r.pages[caller.WindowID]; p != nil && p.caller == caller && p.ctx.Err() == nil {
		return p
	}
	return nil
}

// readyObserver is optional. Only the native endpoint pinned by Attach may
// observe the first strictly decoded handshake for its document.
type readyObserver interface {
	OnReady(document string)
}

func (p *page) accept(msg Envelope) bool {
	p.mu.Lock()
	if msg.Kind == KindReady && validInbound(msg) && p.document == "" && msg.ID == "" && p.ctx.Err() == nil {
		p.pinDocumentLocked(msg.Document)
		p.startEventsLocked()
		p.mu.Unlock()
		if obs, ok := p.ep.(readyObserver); ok {
			obs.OnReady(msg.Document)
		}
		return false
	}
	accepted := msg.Kind != KindReady && msg.Document == p.document && p.ctx.Err() == nil
	p.mu.Unlock()
	return accepted
}

func (p *page) beginLocked(id string, large, control bool) (*request, error) {
	if p.active[id] != nil || p.outgoing[id] != nil || p.ctx.Err() != nil {
		return nil, errInvalidEnvelope
	}
	// Keep window actions and service-test cancellation available at capacity.
	limit := maxActiveCalls
	if control {
		limit += maxTransfers
	}
	if len(p.active) >= limit || large && p.incoming >= maxTransfers {
		return nil, errBusy
	}
	ctx, cancel := context.WithCancel(p.ctx)
	req := &request{ctx: ctx, cancel: cancel, large: large}
	p.active[id] = req
	if large {
		p.incoming++
	}
	return req, nil
}

func (p *page) finishLocked(id string, req *request) {
	if p.active[id] != req {
		return
	}
	req.cancel()
	if req.partial != nil {
		req.partial.timer.Stop()
	}
	if req.large {
		p.incoming--
	}
	delete(p.active, id)
}

func (p *page) cancelRequests(msg Envelope) {
	ids := make(map[string]struct{}, len(msg.IDs)+1)
	if msg.ID != "" {
		ids[msg.ID] = struct{}{}
	}
	for _, id := range msg.IDs {
		ids[id] = struct{}{}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	// Take the page lock before the queue lock, as in prepare and enqueue.
	// Canceling even one running call can immediately release its slot.
	p.transfers.cancelWaiters(ids)
	for id := range ids {
		if req := p.active[id]; req != nil {
			if req.partial != nil {
				p.finishLocked(id, req)
			} else {
				req.cancel()
			}
		}
		if tx := p.outgoing[id]; tx != nil {
			tx.cancel()
		}
	}
}
