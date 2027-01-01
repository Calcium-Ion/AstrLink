package service

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

type inputCapability struct {
	epoch, keyGen, observed uint64
	accepts                 bool
}

// Only live, authenticated sessions carry private input. Nothing in this
// state is part of a snapshot, sync export, outbox or reconnect attempt.
type inputState struct {
	sequence     atomic.Uint64
	mu           sync.Mutex
	fence        uint64
	capabilities map[*transport.Session]inputCapability
	incoming     *inputBinding
	outgoing     map[string]*inputTarget
}

type inputBinding struct {
	id, peer, digest string
	session          *transport.Session
	epoch, keyGen    uint64
	deadline         time.Time
	ctx              context.Context
	cancel           context.CancelFunc
}

func bindInput(parent context.Context, s *transport.Session, req connect.InputRequestBody) inputBinding {
	deadline := time.UnixMilli(req.ExpiresAtMS)
	ctx, cancel := context.WithDeadline(parent, deadline)
	return inputBinding{id: req.RequestID, peer: s.Peer.DeviceID, digest: req.ManifestDigest, session: s, epoch: s.Epoch, keyGen: req.KeyGen, deadline: deadline, ctx: ctx, cancel: cancel}
}

func (b *inputBinding) matches(s *transport.Session, id string, keyGen uint64) bool {
	return b != nil && b.session == s && b.epoch == s.Epoch && b.peer == s.Peer.DeviceID && b.id == id && b.keyGen == keyGen && s.KeyGen == keyGen
}

func (n *network) inputReady() bool {
	return n.ctx != nil && n.ctx.Err() == nil && !n.forked.Load() && !n.revoked.Load() && !n.vaultLocked.Load() && !n.deliveringRekey.Load()
}

// The caller holds change. Re-read membership even for same-key edits. A
// successful TLS admission or a cached capability alone never authorizes input.
func (n *network) authorizeInput(ctx context.Context, b *inputBinding, incoming bool) (group.Member, error) {
	var empty group.Member
	s := b.session
	if !n.inputReady() || !b.matches(s, b.id, b.keyGen) || s.MigrationOnly || !s.Healthy() || n.manager.Active(b.peer) != s {
		return empty, connect.NotAllowed
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return empty, err
	}
	m := state.Manifest
	if b.keyGen != m.KeyGen || b.digest != m.Digest() || m.Admit(s.Peer) != nil {
		return empty, connect.StaleGeneration
	}
	local, err := m.Member(n.localID)
	peer, peerErr := m.Member(b.peer)
	if err != nil || peerErr != nil || n.localID == b.peer {
		return empty, connect.NotAllowed
	}
	if incoming {
		if !group.CanApproveInput(local.Role, n.allowInput.Load()) || !group.CanRequestInput(peer.Role) {
			return empty, connect.NotAllowed
		}
	} else if !group.CanRequestInput(local.Role) || peer.Role != connect.Primary {
		return empty, connect.NotAllowed
	}
	if b.ctx.Err() != nil || !time.Now().Before(b.deadline) {
		return empty, connect.Expired
	}
	return peer, nil
}

func (n *network) trackInput(s *transport.Session, m group.GroupManifest, seq uint64, accepts bool) {
	i := &n.inputs
	i.mu.Lock()
	defer i.mu.Unlock()
	// A response to an earlier poll must not undo a newer inbound opt-out.
	if seq <= i.fence || seq <= i.capabilities[s].observed || n.manager.Active(s.Peer.DeviceID) != s ||
		s.MigrationOnly || !s.Healthy() || s.KeyGen != m.KeyGen || !n.inputReady() {
		return
	}
	peer, err := m.Member(s.Peer.DeviceID)
	accepts = err == nil && group.CanApproveInput(peer.Role, accepts)
	if i.capabilities == nil {
		i.capabilities = make(map[*transport.Session]inputCapability)
	}
	i.capabilities[s] = inputCapability{epoch: s.Epoch, keyGen: s.KeyGen, observed: seq, accepts: accepts}
	if !accepts {
		for _, p := range i.outgoing {
			if p.session == s {
				i.remove(p, false)
			}
		}
	}
}

// Invalidate a single retired epoch, or every binding at a trust boundary.
func (n *network) invalidateInputs(s *transport.Session) {
	i := &n.inputs
	i.mu.Lock()
	defer i.mu.Unlock()
	if s == nil {
		i.fence = i.sequence.Add(1)
		clear(i.capabilities)
	} else {
		delete(i.capabilities, s)
	}
	if b := i.incoming; b != nil && (s == nil || b.session == s) {
		b.cancel()
		i.incoming = nil
	}
	for _, p := range i.outgoing {
		if s == nil || p.session == s {
			i.remove(p, false)
		}
	}
}

func (n *network) manifestChanged(m group.GroupManifest) {
	n.invalidateInputs(nil)
	n.updateInputRole(m)
	n.broadcastInputStatus()
}

func (n *network) updateInputRole(m group.GroupManifest) {
	if me, err := m.Member(n.localID); err != nil || me.Role != connect.Primary {
		n.allowInput.Store(false)
		n.Service.mu.Lock()
		n.settings.allowInput = false
		n.Service.mu.Unlock()
	}
}

type inputReview struct {
	view      credentialbroker.BrokerApproval
	decide    func(credentialbroker.BrokerAnswer) error
	remaining int
	done      chan struct{}
}

type inputTarget struct {
	inputBinding
	review   *inputReview
	answered bool
}

// Caller holds inputs.mu. Notify the host immediately even if a late
// request ACK still needs to be drained by the transport worker.
func (i *inputState) remove(p *inputTarget, answered bool) {
	if i.outgoing[p.id] != p {
		return
	}
	delete(i.outgoing, p.id)
	p.answered = answered
	p.cancel()
	p.review.remaining--
	if p.review.remaining == 0 {
		close(p.review.done)
	}
}

func (i *inputState) finish(r *inputReview) {
	for _, p := range i.outgoing {
		if p.review == r {
			i.remove(p, false)
		}
	}
}

// ForwardPrivateInput starts one independent request per eligible live peer.
// done closes when no remote window can still decide. The host retains the
// local window and owns cancellation of the parent review context.
func (s *Service) ForwardPrivateInput(ctx context.Context, view credentialbroker.BrokerApproval, decide func(credentialbroker.BrokerAnswer) error) (int, <-chan struct{}) {
	r := &inputReview{view: view, decide: decide, done: make(chan struct{})}
	n, review, release, err := s.acquire(ctx)
	if err != nil {
		close(r.done)
		return 0, r.done
	}
	// Local presentation must never wait on a long membership or sync
	// operation. Each actual send re-authorizes under change.
	count := n.startInput(review, r)
	if count == 0 {
		close(r.done)
		release()
		return 0, r.done
	}
	n.run(func() {
		defer release()
		select {
		case <-r.done:
		case <-review.Done():
			n.inputs.mu.Lock()
			n.inputs.finish(r)
			n.inputs.mu.Unlock()
		}
	})
	return count, r.done
}

func (n *network) startInput(ctx context.Context, r *inputReview) int {
	if r.decide == nil || ctx.Err() != nil || !n.inputReady() || r.view.Expires <= time.Now().UnixMilli() {
		return 0
	}
	seq := n.inputs.sequence.Add(1)
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return 0
	}
	m := state.Manifest
	me, err := m.Member(n.localID)
	if err != nil || !group.CanRequestInput(me.Role) {
		return 0
	}
	digest := m.Digest()
	req, ok, err := credentialbroker.ExportRemoteInput(r.view, store.NewOperationID().String(), m.KeyGen, digest)
	if err != nil || !ok {
		return 0
	}
	i := &n.inputs
	i.mu.Lock()
	defer i.mu.Unlock()
	if seq <= i.fence || !n.inputReady() {
		return 0
	}
	for s, cap := range i.capabilities {
		id := s.Peer.DeviceID
		member, err := m.Member(id)
		if err != nil || !group.CanApproveInput(member.Role, cap.accepts) || id == n.localID ||
			cap.epoch != s.Epoch || cap.keyGen != m.KeyGen || s.KeyGen != m.KeyGen || s.MigrationOnly ||
			!s.Healthy() || n.manager.Active(id) != s || m.Admit(s.Peer) != nil {
			continue
		}
		body := req
		body.RequestID = store.NewOperationID().String()
		p := &inputTarget{inputBinding: bindInput(ctx, s, body), review: r}
		if i.outgoing == nil {
			i.outgoing = make(map[string]*inputTarget)
		}
		i.outgoing[p.id] = p
		r.remaining++
		n.run(func() { n.sendInput(p, body) })
	}
	return r.remaining
}

func (n *network) sendInput(p *inputTarget, body connect.InputRequestBody) {
	accepted, err := n.inputCall(&p.inputBinding, connect.InputRequest, body)
	if accepted && err == nil {
		<-p.ctx.Done()
	}
	n.inputs.mu.Lock()
	n.inputs.remove(p, false)
	answered := p.answered
	n.inputs.mu.Unlock()
	if accepted && !answered {
		// This also handles an ACK received after the local review ended.
		_, _ = n.inputCall(&p.inputBinding, connect.InputCancel, connect.InputCancelBody{RequestID: p.id, KeyGen: p.keyGen})
	}
}

// Never use callPeer here. No dials, route substitution, retries or mailbox.
// A review ending during an ordered call must not close the shared socket.
// Once written, drain the reply under a separate short network deadline.
func (n *network) inputCall(b *inputBinding, method connect.Method, body any) (bool, error) {
	const rpcTimeout = 10 * time.Second
	parent := b.ctx
	if method == connect.InputCancel {
		parent = n.ctx // Cancellation is sent after the review ends.
	}
	waitCtx, stopWaiting := context.WithTimeout(parent, rpcTimeout)
	defer stopWaiting()
	unlock, err := n.lockCall(waitCtx, b.peer)
	if err != nil {
		return false, err
	}
	defer unlock()
	s := b.session
	n.mu.Lock()
	st := n.streams[s]
	n.mu.Unlock()
	if st == nil || !b.matches(s, b.id, b.keyGen) || !s.Healthy() || s.MigrationOnly || n.manager.Active(b.peer) != s || !s.Begin() {
		return false, transport.ErrOffline
	}
	defer s.End()
	if method != connect.InputCancel {
		n.change.Lock()
		_, err = n.authorizeInput(waitCtx, b, method == connect.InputAnswer)
		n.change.Unlock()
		if err != nil {
			return false, err
		}
	}
	if waitCtx.Err() != nil {
		return false, connect.Expired
	}
	// callIf closes the shared connection if its wire deadline elapses.
	// Only a network timeout may interrupt an already-written frame.
	wire, cancel := context.WithTimeout(n.ctx, rpcTimeout)
	defer cancel()
	v, err := st.callIf(wire, method, body, func() bool {
		return n.manager.Active(b.peer) == s && s.Healthy() && (method == connect.InputCancel ||
			n.inputReady() && b.ctx.Err() == nil && time.Now().Before(b.deadline))
	})
	if err != nil {
		return false, err
	}
	return v.(*connect.InputAck).Accepted, nil
}

func (n *network) handleInput(st *stream, req any) (connect.InputAck, error) {
	switch body := req.(type) {
	case *connect.InputRequestBody:
		return n.presentInput(st, *body)
	case *connect.InputAnswerBody:
		return n.commitInput(st.s, *body)
	case *connect.InputCancelBody:
		n.inputs.mu.Lock()
		defer n.inputs.mu.Unlock()
		if b := n.inputs.incoming; b.matches(st.s, body.RequestID, body.KeyGen) {
			n.inputs.incoming = nil
			b.cancel()
			return connect.InputAck{Accepted: true}, nil
		}
		return connect.InputAck{}, nil
	}
	return connect.InputAck{}, connect.InvalidFrame
}

func (n *network) commitInput(s *transport.Session, body connect.InputAnswerBody) (connect.InputAck, error) {
	defer body.Manual.Clear()
	n.change.Lock()
	defer n.change.Unlock()
	i := &n.inputs
	i.mu.Lock()
	p := i.outgoing[body.RequestID]
	i.mu.Unlock()
	if p == nil || !p.matches(s, body.RequestID, body.KeyGen) {
		return connect.InputAck{}, nil
	}
	a, err := credentialbroker.DecodeRemoteAnswer(p.review.view, body)
	if err != nil {
		return connect.InputAck{}, err
	}
	if _, err = n.authorizeInput(n.ctx, &p.inputBinding, false); err != nil {
		return connect.InputAck{}, nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.outgoing[p.id] != p || p.ctx.Err() != nil || !time.Now().Before(p.deadline) ||
		!n.inputReady() || n.manager.Active(p.peer) != s || !s.Healthy() {
		return connect.InputAck{}, nil
	}
	if a.Source == "dismiss" {
		i.remove(p, true)
		return connect.InputAck{Accepted: true}, nil
	}
	// Only the broker can win the race against a simultaneous local click.
	won := p.review.decide(a) == nil
	i.remove(p, true)
	if won {
		i.finish(p.review)
	}
	return connect.InputAck{Accepted: won}, nil
}

func (n *network) cancelIncomingInput(b *inputBinding) {
	n.inputs.mu.Lock()
	defer n.inputs.mu.Unlock()
	if current := n.inputs.incoming; current != nil && (b == nil || b == current) {
		n.inputs.incoming = nil
		current.cancel()
	}
}

func (n *network) presentInput(st *stream, req connect.InputRequestBody) (connect.InputAck, error) {
	s := st.s
	h := n.cfg.RemoteInputHandler
	if h == nil {
		return connect.InputAck{}, connect.NotAllowed
	}
	b := bindInput(n.ctx, s, req)
	view, err := n.reserveInput(&b, req)
	if err != nil {
		b.cancel()
		return connect.InputAck{}, err
	}
	context.AfterFunc(b.ctx, func() { n.cancelIncomingInput(&b) })
	var sending atomic.Bool
	answer := func(body connect.InputAnswerBody) error {
		defer body.Manual.Clear()
		if !b.matches(s, body.RequestID, body.KeyGen) || view.ValidateRemoteAnswer(body) != nil {
			return connect.InvalidFrame
		}
		if !sending.CompareAndSwap(false, true) {
			return connect.Busy
		}
		defer sending.Store(false)
		if b.ctx.Err() != nil {
			return connect.Expired
		}
		// An asynchronous native callback can race shutdown or a new network.
		live, _, release, err := n.Service.acquire(b.ctx)
		if err != nil {
			n.cancelIncomingInput(&b)
			return connect.Expired
		}
		defer release()
		if live != n {
			n.cancelIncomingInput(&b)
			return connect.Expired
		}
		accepted, err := n.inputCall(&b, connect.InputAnswer, body)
		// A negative ACK means the origin has already retired this review.
		// A dismissed display cannot retry. Otherwise keep a live binding
		// on delivery errors so the user can submit again.
		if err == nil || body.Decision == "dismiss" {
			n.cancelIncomingInput(&b)
		}
		if err != nil {
			return err
		}
		if !accepted {
			return connect.Expired
		}
		return nil
	}
	present, busy := h.ReserveRemoteInput(b.ctx, req, view, answer)
	if busy || present == nil || b.ctx.Err() != nil {
		n.cancelIncomingInput(&b)
		if busy {
			return connect.InputAck{}, connect.Busy
		}
		return connect.InputAck{}, nil
	}
	st.afterInputAck = func(written bool) {
		if !written {
			n.cancelIncomingInput(&b)
		} else if b.ctx.Err() == nil {
			present()
		}
	}
	return connect.InputAck{Accepted: true}, nil
}

func (n *network) reserveInput(b *inputBinding, req connect.InputRequestBody) (credentialbroker.BrokerApproval, error) {
	var empty credentialbroker.BrokerApproval
	n.change.Lock()
	defer n.change.Unlock()
	peer, err := n.authorizeInput(n.ctx, b, true)
	if err != nil {
		return empty, err
	}
	view, err := credentialbroker.ImportRemoteInput(req, peer.DeviceID, peer.Name, string(peer.Role), peer.Identity.Fingerprint())
	if err != nil {
		return empty, err
	}
	n.inputs.mu.Lock()
	defer n.inputs.mu.Unlock()
	if current := n.inputs.incoming; current != nil && current.ctx.Err() == nil {
		return empty, connect.Busy
	}
	if !n.inputReady() || n.manager.Active(b.peer) != b.session || !b.session.Healthy() {
		return empty, connect.NotAllowed
	}
	if err := n.inputLimits.admit(b, n.cfg.Clock.Now()); err != nil {
		return empty, err
	}
	n.inputs.incoming = b
	return view, nil
}

type inputBucket struct {
	tokens float64
	last   time.Time
}

func (b *inputBucket) refill(now time.Time, capacity float64, period time.Duration) {
	if b.last.IsZero() {
		b.tokens = capacity
	} else if now.After(b.last) {
		b.tokens = min(capacity, b.tokens+float64(now.Sub(b.last))/float64(period))
	}
	b.last = now
}

// The service owns these limits so changing routes cannot reset a burst or
// replay a dismissed request. The single incoming slot is shared by all peers.
type inputLimits struct {
	peers  map[string]inputBucket
	global inputBucket
	seen   map[string]time.Time
}

func (l *inputLimits) admit(b *inputBinding, now time.Time) error {
	// A local review lasts at most two minutes. Bound replay retention even
	// for an untrusted timestamp, allowing one minute of clock skew.
	if !now.Before(b.deadline) || b.deadline.After(now.Add(3*time.Minute)) {
		return connect.Expired
	}
	if l.peers == nil {
		l.peers = make(map[string]inputBucket)
		l.seen = make(map[string]time.Time)
	}
	for id, until := range l.seen {
		if !now.Before(until) {
			delete(l.seen, id)
		}
	}
	if _, dup := l.seen[b.id]; dup {
		return connect.NotAllowed
	}
	l.global.refill(now, 12, 5*time.Second)
	if l.global.tokens < 1 {
		return connect.RateLimited
	}
	const capacity, period = 6, 10 * time.Second
	p, known := l.peers[b.peer]
	if !known {
		// The incoming slot is idle. A full bucket is equivalent to a
		// new one. Replay protection remains independent until expiry.
		for id, bucket := range l.peers {
			bucket.refill(now, capacity, period)
			if bucket.tokens == capacity {
				delete(l.peers, id)
			}
		}
	}
	p.refill(now, capacity, period)
	if p.tokens < 1 {
		return connect.RateLimited
	}
	p.tokens--
	l.peers[b.peer] = p
	l.global.tokens--
	l.seen[b.id] = b.deadline
	return nil
}
