package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

// Snapshot events need only their latest queued value. toys:screen carries
// relative movement, so it must stay in the ordered stream.
var snapshotEvents = [...]string{
	"toys:pointer", "toys:frames", "toys:feed", "toys:prefs", "toys:idle",
	EventWindowResized, EventWindowFocus,
}

// Leave room for the latest snapshot per name plus one in flight. The toy
// feed can include a full ordinary Core activity response. Other snapshots
// are small window state updates. Larger encodings share the main pool.
const (
	feedAllowance    = 8<<20 + InlineLimitBytes
	snapshotHeadroom = (len(snapshotEvents)-1)*InlineLimitBytes + 2*feedAllowance
	maxDocumentBytes = 6 * 128 // every byte in a document ID escaped as \uXXXX
)

type eventCharge struct {
	size, protected int
}

type queuedEvent struct {
	msg    Envelope
	charge eventCharge
}

func (p *page) pinDocumentLocked(document string) {
	p.document = document
	doc, _ := encode(document)
	p.documentBytes = len(doc) - 2 // header already counts the quotes
	for i := range p.events {
		e := &p.events[i]
		old := e.charge
		e.charge.size -= maxDocumentBytes - p.documentBytes
		e.charge.protected = min(old.protected, e.charge.size)
		p.transfers.replaceEvent(old, e.charge)
	}
}

// Exchange the old and new charges atomically. A failed replacement keeps
// the previous snapshot intact, and a smaller one can wake a waiting call.
func (q *transferQueue) replaceEvent(old, next eventCharge) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	delta := next.size - old.size
	q.headroom += old.protected - next.protected
	if delta > 0 && delta > q.availableLocked() {
		q.headroom -= old.protected - next.protected
		return false
	}
	q.bytes += delta
	q.advanceLocked()
	return true
}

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
	// Measure the escaped name once for all targets. The payload is already
	// encoded with the same options, so only the document varies by page.
	msg := Envelope{Version: ProtocolVersion, Kind: KindEvent, Name: event, Payload: json.RawMessage("0")}
	header, err := encode(msg)
	if err != nil {
		return errInternal
	}
	size := len(header) - 1 + len(data)
	if size > r.options.maxEnvelopeBytes {
		return errTooLarge
	}
	msg.Payload = data
	var result error
	for _, p := range pages {
		if err := p.enqueue(msg, size); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

// Emit can run on the graph goroutine that must process the next ack. Bound
// the backlog here, returning the same busy error for either queue limit.
func (p *page) enqueue(msg Envelope, size int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	size += p.documentBytes
	if p.document != "" && size > p.router.options.maxEnvelopeBytes {
		return errTooLarge
	}
	next := queuedEvent{msg: msg, charge: eventCharge{size: size}}
	if slices.Contains(snapshotEvents[:], msg.Name) {
		allowance := InlineLimitBytes
		if msg.Name == "toys:feed" {
			allowance = feedAllowance
		}
		next.charge.protected = min(size, allowance)
		for i, e := range p.events {
			if e.msg.Name == msg.Name {
				if !p.transfers.replaceEvent(e.charge, next.charge) {
					return errBusy
				}
				p.events[i] = next
				return nil
			}
		}
	} else if len(p.events) >= 256 {
		return errBusy
	}
	if !p.transfers.replaceEvent(eventCharge{}, next.charge) {
		return errBusy
	}
	p.events = append(p.events, next)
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
	go p.drainEvents()
}

func (p *page) drainEvents() {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer func() { p.draining = false }()
	for len(p.events) > 0 && p.ctx.Err() == nil {
		// Leave the head replaceable while waiting. Only a slot is
		// needed here because enqueue already paid for the full wire size.
		var slot *reservation
		if p.events[0].charge.size > p.router.options.inlineLimitBytes {
			slot = p.transfers.reserve(0)
			p.mu.Unlock()
			err := slot.wait(p.ctx)
			p.mu.Lock()
			if err != nil || p.ctx.Err() != nil {
				slot.release()
				return
			}
		}
		msg, charge := p.events[0].msg, p.events[0].charge
		p.events[0] = queuedEvent{}
		p.events = p.events[1:]
		p.mu.Unlock()
		err := p.deliver(p.ctx, msg, nil, nil)
		p.transfers.replaceEvent(charge, eventCharge{})
		if slot != nil {
			slot.release()
		}
		if err != nil && p.ctx.Err() == nil {
			p.router.log("bridge: event delivery failed")
		}
		p.mu.Lock()
	}
}
