package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// W1 has no request IDs. Each direction permits one ordered call. A single
// reader routes typed responses to the waiting caller and sends unsolicited
// requests to an independent worker (which can itself wait on a peer).
type stream struct {
	n          *network
	s          *transport.Session
	done       chan struct{}
	requests   chan connect.Message
	write      sync.Mutex
	mu         sync.Mutex
	pending    *pendingCall
	statusTier statusTier // serialized by the per-peer outbound call lock
	// Protected by n.mu. Work and negotiation belong to this epoch.
	stopProbes                   context.CancelFunc
	probed                       bool
	sendingStatus, statusPending bool
	// Only the responder accesses this proof, for the next inbound frame.
	winner *group.GroupManifest
	// Responder only, consumed immediately after writing the request ACK.
	afterInputAck func(written bool)
}

type pendingCall struct {
	method connect.Method
	push   bool
	reply  chan answer
}

type answer struct {
	value any
	err   error
}

func (n *network) stream(s *transport.Session, first *connect.Message) *stream {
	n.mu.Lock()
	defer n.mu.Unlock()
	if st := n.streams[s]; st != nil {
		if first != nil {
			select {
			case st.requests <- *first:
			default:
				clear(first.Body)
				n.manager.Drop(s)
			}
		}
		return st
	}
	st := &stream{n: n, s: s, done: make(chan struct{}), requests: make(chan connect.Message, 1)}
	n.streams[s] = st
	if first != nil {
		st.requests <- *first
	}
	n.run(st.read)
	n.run(st.respond)
	n.notify()
	return st
}

func (st *stream) read() {
	n, s := st.n, st.s
	defer func() {
		reconnect := s.Healthy() && n.manager.Active(s.Peer.DeviceID) == s
		n.manager.Failed(s)
		n.invalidateInputs(s)
		n.mu.Lock()
		delete(n.streams, s)
		if st.stopProbes != nil {
			st.stopProbes()
		}
		for id, p := range n.presence[s.Peer.DeviceID] {
			if p.epoch == s.Epoch {
				delete(n.presence[s.Peer.DeviceID], id)
			}
		}
		if len(n.presence[s.Peer.DeviceID]) == 0 {
			delete(n.presence, s.Peer.DeviceID)
		}
		close(st.done)
		// If the responder has already stopped, wipe the one queued body.
		select {
		case msg := <-st.requests:
			clear(msg.Body)
		default:
		}
		n.mu.Unlock()
		n.notify()
		n.notifyTopology()
		if reconnect {
			// The other end may have released the relay to switch to a
			// direct route. Give that dial the same head start it gets
			// in a candidate race. Status and explicit RPCs are already
			// unblocked, and relay-only peers reconnect immediately.
			if s.Route == transport.Relay && len(n.currentBindings()) != 0 {
				if n.cfg.Clock.Wait(n.ctx, transport.Stagger) != nil || n.manager.Active(s.Peer.DeviceID) != nil {
					return
				}
			}
			n.wakePeer(s.Peer.DeviceID)
		}
	}()
	for n.ctx.Err() == nil {
		_ = s.SetReadDeadline(time.Now().Add(90 * time.Second))
		data, err := connect.ReadFrame(s, connect.MaxSyncFrame)
		if err != nil {
			return
		}
		st.mu.Lock()
		wait := st.pending
		st.mu.Unlock()
		var msg connect.Message
		if connect.DecodeStrict(data, &msg) != nil {
			e, err := connect.DecodeError(data)
			clear(data)
			if err != nil || wait == nil || e.Method != wait.method {
				return
			}
			if !st.deliver(wait, answer{err: e.Code}) {
				return
			}
			continue
		}
		clear(data)
		if msg.Validate(len(data)) != nil {
			clear(msg.Body)
			return
		}
		if wait != nil && wait.method == msg.Method {
			if v, err := msg.DecodeResponse(); err == nil {
				page, isPage := v.(*connect.GroupManifestSyncResponse)
				// A push receives an empty acknowledgement. History pulls stop
				// at the key boundary, so a next-key page is always a push,
				// even if it crosses a pull in the other direction.
				if !isPage || len(page.Chain) == 0 || !wait.push && !st.isWinnerPage(page) {
					clear(msg.Body)
					if !st.deliver(wait, answer{value: v}) {
						return
					}
					continue
				}
			}
		}
		select {
		case st.requests <- msg:
		default:
			clear(msg.Body)
			return
		}
	}
}

func (st *stream) deliver(p *pendingCall, a answer) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.pending != p {
		return false
	}
	st.pending = nil
	p.reply <- a
	return true
}

func (st *stream) respond() {
	for {
		select {
		case <-st.done:
			return
		case <-st.n.ctx.Done():
			return
		case msg := <-st.requests:
			if !st.s.BeginInbound() {
				clear(msg.Body)
				return
			}
			end := st.respondTo(msg)
			st.s.EndInbound()
			if end {
				st.n.manager.Drop(st.s)
				return
			}
		}
	}
}

// A deadline belongs to one RPC write. Clear it before another writer
// can acquire the stream, including on error and on the final reply.
func writeRPC(s *transport.Session, write *sync.Mutex, send func() error) error {
	write.Lock()
	defer write.Unlock()
	if err := s.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	defer s.SetWriteDeadline(time.Time{})
	return send()
}

func (st *stream) call(ctx context.Context, method connect.Method, req any) (any, error) {
	return st.callIf(ctx, method, req, nil)
}

// Check eligibility after waiting for the shared writer. Once any bytes
// have been written only the wire context controls the ordered exchange.
func (st *stream) callIf(ctx context.Context, method connect.Method, req any, ready func() bool) (any, error) {
	msg, err := message(method, req)
	defer clear(msg.Body)
	if err != nil {
		return nil, err
	}
	p := &pendingCall{method: method, reply: make(chan answer, 1)}
	decoded, err := msg.DecodeRequest()
	if answer, ok := decoded.(*connect.InputAnswerBody); ok {
		answer.Manual.Clear()
	}
	if err != nil {
		if method != connect.GroupManifestSync {
			return nil, err
		}
		if _, err = msg.DecodeResponse(); err != nil {
			return nil, err
		}
		p.push = true
	}
	st.mu.Lock()
	if st.pending != nil {
		st.mu.Unlock()
		return nil, connect.Busy
	}
	st.pending = p
	st.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { st.s.NetConn().Close() })
	defer stop()
	var started bool
	err = writeRPC(st.s, &st.write, func() error {
		if ready != nil && !ready() {
			return connect.Expired
		}
		started = true
		return connect.WriteMessage(st.s, msg)
	})
	if err != nil {
		// Deadline setup, eligibility and frame validation can all fail
		// before the first byte. No reply is due, so permit another call.
		if !started || err == connect.InvalidFrame {
			st.mu.Lock()
			st.pending = nil
			st.mu.Unlock()
		} else {
			// A failed TLS write may have sent a partial frame.
			st.n.manager.Drop(st.s)
		}
		if err == connect.InvalidFrame || err == connect.Expired {
			return nil, err
		}
		return nil, transport.ErrOffline
	}
	select {
	case a := <-p.reply:
		return a.value, a.err
	case <-ctx.Done():
		st.n.manager.Drop(st.s)
		return nil, transport.ErrOffline
	case <-st.done:
		// A final acknowledgement and EOF can arrive in the same read.
		select {
		case a := <-p.reply:
			return a.value, a.err
		default:
			return nil, transport.ErrOffline
		}
	}
}
