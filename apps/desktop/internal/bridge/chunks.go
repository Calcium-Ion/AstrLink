package bridge

import (
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	maxTransfers    = 4
	outgoingBudget  = 192 << 20
	transferTimeout = 30 * time.Second
)

// bytes includes handler reservations, encoded replies and all accepted
// events, even those still waiting for the handshake or a transfer slot.
type transferQueue struct {
	mu                    sync.Mutex
	budget, bytes, active int
	headroom              int
	waiting               []*reservation
}

type reservation struct {
	queue    *transferQueue
	callID   string
	size     int
	ready    chan struct{}
	canceled bool // Removed from waiting without a grant, guarded by queue.mu.
}

func (q *transferQueue) reserve(size int) *reservation {
	return q.reserveCall("", size)
}

// Enqueue synchronously in receive order. Only the worker waits for a grant.
func (q *transferQueue) reserveCall(callID string, size int) *reservation {
	r := &reservation{queue: q, callID: callID, size: size, ready: make(chan struct{})}
	q.mu.Lock()
	q.waiting = append(q.waiting, r)
	q.advanceLocked()
	q.mu.Unlock()
	return r
}

// Remove the whole batch before advancing past a blocked head. The workers
// wake on context cancellation, never on a grant for a removed reservation.
func (q *transferQueue) cancelWaiters(ids map[string]struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting = slices.DeleteFunc(q.waiting, func(r *reservation) bool {
		_, cancel := ids[r.callID]
		if cancel {
			r.canceled = true
		}
		return cancel
	})
	q.advanceLocked()
}

func (q *transferQueue) availableLocked() int {
	// Keep space for the next window/toy snapshots. A reduced test budget
	// must still be able to carry a single maximum-size envelope.
	return q.budget - q.bytes - min(q.headroom, max(0, q.budget-MaxEnvelopeBytes))
}

func (q *transferQueue) advanceLocked() {
	for len(q.waiting) > 0 && q.active < maxTransfers {
		i := 0
		if q.waiting[0].size > q.availableLocked() && (q.active > 0 || q.bytes > 0) {
			// Only an already charged event (size zero) may pass the
			// FIFO head. The head may need those very bytes to run.
			i = slices.IndexFunc(q.waiting, func(r *reservation) bool { return r.size == 0 })
			if i < 0 {
				return
			}
		}
		r := q.waiting[i]
		q.waiting = slices.Delete(q.waiting, i, i+1)
		q.active++
		q.bytes += r.size
		close(r.ready)
	}
}

func (r *reservation) wait(ctx context.Context) error {
	select {
	case <-r.ready:
	case <-ctx.Done():
	}
	return ctx.Err()
}

// An unusually large encoding can grow into unused space, up to the full
// envelope limit. Never wait with uncharged data or let two growers deadlock.
func (r *reservation) resize(size int) bool {
	q := r.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if size > r.size && size-r.size > q.availableLocked() {
		return false
	}
	q.bytes += size - r.size
	r.size = size
	q.advanceLocked()
	return true
}

// Also called when cancellation races a grant or interrupts a queued wait.
func (r *reservation) release() {
	q := r.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.canceled {
		return
	}
	select {
	case <-r.ready:
		q.bytes -= r.size
		q.active--
	default:
		i := slices.Index(q.waiting, r)
		q.waiting = slices.Delete(q.waiting, i, i+1)
	}
	q.advanceLocked()
}

// Allocate only for chunks actually received. A declared 128 MiB size in a
// first frame must not itself reserve 128 MiB.
type assembly struct {
	size  int
	parts [][]byte
	timer *time.Timer
}

func (p *page) receiveChunk(msg Envelope) {
	o := p.router.options
	if msg.Size > o.maxEnvelopeBytes {
		p.reject(msg.ID, errTooLarge)
		return
	}
	if msg.Index == nil || *msg.Index < 0 || *msg.Index >= msg.Count || msg.Size <= o.inlineLimitBytes ||
		msg.Count != (msg.Size+o.chunkRawBytes-1)/o.chunkRawBytes {
		p.reject(msg.ID, errInvalidEnvelope)
		return
	}
	i := *msg.Index
	want := min(o.chunkRawBytes, msg.Size-i*o.chunkRawBytes)
	if len(msg.Data) != base64.StdEncoding.EncodedLen(want) {
		p.reject(msg.ID, errInvalidEnvelope)
		return
	}
	part, err := base64.StdEncoding.Strict().DecodeString(msg.Data)
	if err != nil || len(part) != want {
		p.reject(msg.ID, errInvalidEnvelope)
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	req := p.active[msg.ID]
	if req == nil && i == 0 {
		req, err = p.beginLocked(msg.ID, true, false)
		if err != nil {
			p.reject(msg.ID, err)
			return
		}
		req.partial = &assembly{size: msg.Size}
	}
	if req == nil || req.partial == nil || len(req.partial.parts) != i || req.partial.size != msg.Size {
		p.reject(msg.ID, errInvalidEnvelope)
		return
	}
	a := req.partial
	if a.timer != nil {
		a.timer.Stop()
	}
	a.parts = append(a.parts, part)
	p.control(Envelope{Kind: KindChunkAck, ID: msg.ID, Index: msg.Index})
	if len(a.parts) == msg.Count {
		req.partial = nil
		go p.run(req, msg, a.parts)
		return
	}
	id := msg.ID
	a.timer = time.AfterFunc(transferTimeout, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.active[id] == req && req.partial == a && len(a.parts) == i+1 {
			p.finishLocked(id, req)
			p.reject(id, context.DeadlineExceeded)
		}
	})
}

// Stop-and-wait keeps just one unacknowledged native frame per transfer.
type transmission struct {
	index  int
	ack    chan struct{}
	cancel context.CancelFunc
}

func (p *page) acknowledge(msg Envelope) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tx := p.outgoing[msg.ID]
	if tx != nil && msg.Index != nil && *msg.Index == tx.index && tx.ack != nil {
		close(tx.ack)
		tx.ack = nil
	}
}

func (p *page) sendChunks(parent context.Context, id string, raw []byte) error {
	p.mu.Lock()
	if id == "" {
		for {
			p.eventID++
			id = "event:" + strconv.FormatUint(p.eventID, 10)
			if p.active[id] == nil {
				break
			}
		}
	}
	if p.outgoing[id] != nil {
		p.mu.Unlock()
		return errInvalidEnvelope
	}
	ctx, cancel := context.WithCancel(parent)
	tx := &transmission{cancel: cancel}
	p.outgoing[id] = tx
	p.mu.Unlock()
	defer func() {
		cancel()
		p.mu.Lock()
		delete(p.outgoing, id)
		p.mu.Unlock()
	}()

	step := p.router.options.chunkRawBytes
	count := (len(raw) + step - 1) / step
	for i := range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := raw[i*step : min((i+1)*step, len(raw))]
		data, err := encode(Envelope{Version: ProtocolVersion, Kind: KindChunk, Document: p.document,
			ID: id, Index: &i, Count: count, Size: len(raw), Data: base64.StdEncoding.EncodeToString(part)})
		if err != nil {
			return errInternal
		}
		ack := make(chan struct{})
		p.mu.Lock()
		tx.index, tx.ack = i, ack
		p.mu.Unlock()
		frame, stop := context.WithTimeout(ctx, transferTimeout)
		err = p.write(frame, data)
		if err == nil {
			select {
			case <-ack:
			case <-frame.Done():
				err = frame.Err()
			}
		}
		stop()
		if err != nil {
			return err
		}
	}
	return nil
}
