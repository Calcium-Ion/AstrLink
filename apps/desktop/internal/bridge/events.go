package bridge

import (
	"context"
	"encoding/json"
	"errors"
)

func (r *router) Emit(caller Caller, event string, payload any) error {
	p := r.current(caller)
	if p == nil {
		return context.Canceled
	}
	return r.emit([]*page{p}, event, payload)
}

func (r *router) EmitLabel(label string, event string, payload any) error {
	return r.emit(r.targets(label, false), event, payload)
}

func (r *router) Broadcast(event string, payload any) error {
	return r.emit(r.targets("", true), event, payload)
}

func (r *router) targets(label string, all bool) []*page {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var pages []*page
	for _, p := range r.pages {
		if all || p.caller.Label == label {
			pages = append(pages, p)
		}
	}
	return pages
}

func (r *router) emit(pages []*page, event string, payload any) error {
	if event == "" {
		return errInvalidEnvelope
	}
	data, err := encode(payload)
	if err != nil {
		return errInternal
	}
	if len(data) > r.options.maxEnvelopeBytes {
		return errTooLarge
	}
	var result error
	for _, p := range pages {
		if err := p.enqueue(Envelope{Kind: KindEvent, Name: event, Payload: data}); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (p *page) enqueue(msg Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	switch msg.Name {
	case "toys:pointer", "toys:frames", EventWindowResized:
		for i, e := range p.events {
			if e.Name == msg.Name {
				p.events[i] = msg
				return nil
			}
		}
	}
	if len(p.events) >= 256 {
		return errBusy
	}
	p.events = append(p.events, msg)
	p.startEventsLocked()
	return nil
}

// Queue early events until ready. Drain a page in order, including the last
// acknowledgement of a chunked event, without blocking any other page.
func (p *page) startEventsLocked() {
	if p.document == "" || p.draining || len(p.events) == 0 {
		return
	}
	p.draining = true
	go func() {
		for {
			p.mu.Lock()
			if len(p.events) == 0 || p.ctx.Err() != nil {
				p.draining = false
				p.mu.Unlock()
				return
			}
			msg := p.events[0]
			p.events[0] = Envelope{}
			p.events = p.events[1:]
			p.mu.Unlock()
			if err := p.deliverEvent(msg); err != nil && p.ctx.Err() == nil {
				p.router.log("bridge: event delivery failed")
			}
		}
	}()
}

func (p *page) deliverEvent(msg Envelope) error {
	// emit already encoded the payload with our wire options. Measure the
	// escaped header with a one-byte placeholder so an event can use the
	// remaining budget without copying the whole payload while it waits.
	var slot *reservation
	if len(msg.Payload) > p.router.options.inlineLimitBytes {
		header := msg
		header.Version, header.Document, header.Payload = ProtocolVersion, p.document, json.RawMessage("0")
		data, err := encode(header)
		if err != nil {
			return errInternal
		}
		size := len(data) - 1 + len(msg.Payload)
		if size > p.router.options.maxEnvelopeBytes {
			return errTooLarge
		}
		slot = p.transfers.reserve(size)
		defer slot.release()
		if err := slot.wait(p.ctx); err != nil {
			return err
		}
	}
	return p.deliver(p.ctx, msg, nil, slot)
}
