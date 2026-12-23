package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"sync"
)

type router struct {
	registry
	options routerOptions
	mu      sync.RWMutex
	pages   map[uint64]*page
}

func NewRouter(opts ...RouterOption) Router {
	o := newRouterOptions(opts...)
	o.maxEnvelopeBytes = min(max(o.maxEnvelopeBytes, 1), MaxEnvelopeBytes)
	o.inlineLimitBytes = min(max(o.inlineLimitBytes, 1), InlineLimitBytes)
	o.chunkRawBytes = min(max(o.chunkRawBytes, 1), ChunkRawBytes)
	return &router{options: o, pages: make(map[uint64]*page)}
}

// Diagnostics are fixed strings. Even errors from a service, Send, or a JSON
// decoder may contain credentials or request content.
func (r *router) log(message string) {
	if r.options.errorLogger != nil {
		r.options.errorLogger("%s", message)
	}
}

func (r *router) Receive(ep Endpoint, raw string) {
	p := r.current(ep.Caller())
	if p == nil {
		return
	}
	// The base64 field alone can fill an entire inline frame. Allow bounded
	// space for its header, and never parse an unbounded string on the UI thread.
	o := r.options
	if len(raw) > max(o.inlineLimitBytes, base64.StdEncoding.EncodedLen(o.chunkRawBytes)+2048) {
		r.log("bridge: oversized frame")
		return
	}
	msg, err := decode([]byte(raw))
	if err != nil {
		r.log("bridge: invalid envelope")
		return
	}
	if !p.accept(msg) || msg.ID == "" {
		return
	}
	if msg.Kind != KindCall && !validInbound(msg) {
		p.reject(msg.ID, errInvalidEnvelope)
		return
	}
	if msg.Kind == KindCall && len(raw) > min(o.inlineLimitBytes, o.maxEnvelopeBytes) {
		p.reject(msg.ID, errTooLarge)
		return
	}
	switch msg.Kind {
	case KindCall:
		p.mu.Lock()
		req, err := p.beginLocked(msg.ID, false)
		p.mu.Unlock()
		if err != nil {
			p.reject(msg.ID, err)
			return
		}
		go p.run(req, msg, nil)
	case KindCancel:
		p.cancelRequest(msg.ID)
	case KindChunk:
		p.receiveChunk(msg)
	case KindChunkAck:
		p.acknowledge(msg)
	default:
		p.reject(msg.ID, errInvalidEnvelope)
	}
}

// run owns the request through delivery of the final chunk. In particular,
// large JSON decode, reflection and Core calls never run in a native callback.
func (p *page) run(req *request, msg Envelope, chunks [][]byte) {
	id := msg.ID
	defer func() {
		if recover() != nil {
			p.router.log("bridge: panic dispatching command")
			if req.ctx.Err() == nil {
				p.reject(id, errInternal)
			}
		}
		p.mu.Lock()
		p.finishLocked(id, req)
		p.mu.Unlock()
	}()
	if req.ctx.Err() != nil {
		return
	}
	if chunks != nil {
		call, err := decode(bytes.Join(chunks, nil))
		if err != nil || call.Document != msg.Document || call.ID != id || call.Kind != KindCall {
			p.reject(id, errInvalidEnvelope)
			return
		}
		msg = call
	}
	reply := p.router.dispatch(req.ctx, msg)
	if req.ctx.Err() != nil {
		return
	}
	if err := p.deliver(req.ctx, reply); err != nil && req.ctx.Err() == nil {
		p.reject(id, err)
	}
}

func (r *router) dispatch(ctx context.Context, msg Envelope) Envelope {
	if !validInbound(msg) {
		return failure(msg.ID, errInvalidEnvelope)
	}
	m := r.lookup(msg.Method)
	if m == nil {
		return failure(msg.ID, errUnknownMethod)
	}
	value, err := m.invoke(ctx, msg.Args)
	if ctx.Err() != nil {
		return failure(msg.ID, context.Canceled)
	}
	if err != nil {
		return failure(msg.ID, err)
	}
	data, err := encode(value)
	if err != nil {
		return failure(msg.ID, errInternal)
	}
	return Envelope{ID: msg.ID, Kind: KindResult, Value: data}
}

// A single writer serializes native posts without holding registry/page locks.
// Control frames from Receive must never block the graph thread on a Send.
type packet struct {
	ctx  context.Context
	data []byte
	done chan error
}

func (p *page) writeLoop() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case pkt := <-p.outbox:
			err := pkt.ctx.Err()
			if err == nil {
				err = p.send(pkt.data)
			}
			if pkt.done != nil {
				pkt.done <- err
			}
		}
	}
}

func (p *page) send(data []byte) (err error) {
	defer func() {
		if recover() != nil {
			p.router.log("bridge: panic sending message")
			err = errInternal
		}
	}()
	if p.router.current(p.caller) != p {
		return context.Canceled
	}
	if p.ep.Send(data) != nil {
		p.router.log("bridge: native delivery failed")
		return errInternal
	}
	return nil
}

func (p *page) write(ctx context.Context, raw []byte) error {
	done := make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.outbox <- packet{ctx, raw, done}:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func (p *page) control(msg Envelope) {
	msg.Version = ProtocolVersion
	msg.Document = p.document
	data, err := encode(msg)
	if err != nil {
		return
	}
	select {
	case p.outbox <- packet{ctx: p.ctx, data: data}:
	case <-p.ctx.Done():
	default:
		p.router.log("bridge: control queue full")
	}
}

func (p *page) reject(id string, err error) {
	p.control(failure(id, err))
}

func (p *page) deliver(ctx context.Context, msg Envelope) error {
	msg.Version = ProtocolVersion
	msg.Document = p.document
	data, err := encode(msg)
	if err != nil {
		return errInternal
	}
	o := p.router.options
	if len(data) > o.maxEnvelopeBytes {
		return errTooLarge
	}
	if len(data) <= o.inlineLimitBytes {
		return p.write(ctx, data)
	}
	return p.sendChunks(ctx, msg.ID, data)
}
