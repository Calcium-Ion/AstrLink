package bridge

import (
	"context"
	"encoding/base64"
	"strconv"
	"time"
)

const (
	maxTransfers    = 4
	transferTimeout = 30 * time.Second
)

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
		req, err = p.beginLocked(msg.ID, true)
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
	if len(p.outgoing) >= maxTransfers {
		p.mu.Unlock()
		return errBusy
	}
	if id == "" {
		p.eventID++
		id = "event:" + strconv.FormatUint(p.eventID, 10)
	}
	if p.outgoing[id] != nil {
		p.mu.Unlock()
		return errBusy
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
