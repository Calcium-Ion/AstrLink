package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
		p.prepare(req, msg)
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

// A potentially large read reserves space for the largest legal reply before
// invoking the service. Reserve in call order without blocking Receive on a
// worker, which would prevent acknowledgements and cancels from getting in.
func (p *page) prepare(req *request, msg Envelope) {
	req.method = p.router.lookup(msg.Method)
	if req.method != nil && req.method.largeRead && validInbound(msg) {
		req.slot = p.transfers.reserve(p.router.options.maxEnvelopeBytes)
	}
}

// run owns the request through delivery of the final chunk. In particular,
// large JSON decode, reflection and Core calls never run in a native callback.
func (p *page) run(req *request, msg Envelope, chunks [][]byte) {
	id := msg.ID
	defer func() {
		if req.slot != nil {
			req.slot.release()
		}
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
		p.prepare(req, msg)
	}
	if req.slot != nil && req.slot.wait(req.ctx) != nil {
		return
	}
	if p.ctx.Err() != nil {
		return
	}
	value, err := req.invoke(msg)
	if req.ctx.Err() != nil {
		return
	}
	reply := Envelope{ID: id, Kind: KindResult}
	if err != nil {
		reply = failure(id, err)
	}
	if err := p.deliver(req.ctx, reply, value, req.slot); err != nil && req.ctx.Err() == nil {
		p.reject(id, err)
	}
}

func (req *request) invoke(msg Envelope) (any, error) {
	if !validInbound(msg) {
		return nil, errInvalidEnvelope
	}
	if req.method == nil {
		return nil, errUnknownMethod
	}
	return req.method.invoke(req.ctx, msg.Args)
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

func (p *page) deliver(ctx context.Context, msg Envelope, value any, slot *reservation) error {
	msg.Version = ProtocolVersion
	msg.Document = p.document
	o := p.router.options
	// Ordinary Core reads can also turn out to be large. Once the raw body
	// is known, wait before allocating its encoded response envelope.
	if slot == nil && responseBodySize(value) > o.inlineLimitBytes {
		slot = p.transfers.reserve(o.maxEnvelopeBytes)
		defer slot.release()
		if err := slot.wait(ctx); err != nil {
			return err
		}
	}
	var wire any = msg
	if msg.Kind == KindResult {
		// Marshal the result directly into its envelope, including explicit
		// null, without retaining a second large json.RawMessage.
		wire = struct {
			Envelope
			Value any `json:"value"`
		}{msg, value}
	}
	data, err := encode(wire)
	if err != nil {
		return errInternal
	}
	if len(data) > o.maxEnvelopeBytes {
		return errTooLarge
	}
	if len(data) <= o.inlineLimitBytes {
		return p.write(ctx, data)
	}
	return p.sendChunks(ctx, msg.ID, data, slot)
}

func responseBodySize(value any) int {
	switch v := value.(type) {
	case json.RawMessage:
		return len(v)
	case []byte:
		return len(v)
	case string:
		return len(v)
	}
	return 0
}
