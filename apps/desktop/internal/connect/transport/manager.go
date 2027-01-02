package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

var ErrOffline = errors.New("connect peer offline")

const (
	Stagger            = 250 * time.Millisecond
	AttemptTimeout     = 3 * time.Second
	StableWindow       = 30 * time.Second
	ShortSessionWindow = 5 * time.Minute
)

func (r Route) AttemptTimeout() time.Duration {
	if r == Relay {
		return relayclient.TunnelAttemptTimeout
	}
	return AttemptTimeout
}

type Candidate struct {
	Route       Route
	Dial        func(context.Context) (net.Conn, error)
	OnWrongPeer func()
}

type Clock struct {
	Now  func() time.Time
	Wait func(context.Context, time.Duration) error
}

func Wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func rank(r Route) int {
	switch r {
	case LAN:
		return 0
	case Tailscale:
		return 1
	default:
		return 2
	}
}

type Session struct {
	*crypto.Session
	Route                         Route
	Epoch                         uint64
	Outbound                      bool
	cancel                        context.CancelFunc
	mu                            sync.Mutex
	draining, retiring, reconnect bool
	busy, serving, everHealthy    bool
	establishedAt                 time.Time
	relayBase                     context.Context
}

// Begin reserves one ordered RPC. Retired epochs can only finish their
// outstanding response. An idle reader is interrupted immediately.
func (s *Session) Begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining || s.busy {
		return false
	}
	s.busy = true
	return true
}

func (s *Session) End() {
	s.mu.Lock()
	s.busy = false
	drain := s.draining && !s.serving
	s.mu.Unlock()
	if drain {
		s.close()
	}
}

// Inbound work is independent of the one outstanding outbound RPC.
func (s *Session) BeginInbound() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining || s.serving {
		return false
	}
	s.serving = true
	return true
}

func (s *Session) EndInbound() {
	s.mu.Lock()
	s.serving = false
	closeNow := s.draining && !s.busy
	s.mu.Unlock()
	if closeNow {
		s.close()
	}
}

func (s *Session) MarkHealthy() { s.mu.Lock(); s.everHealthy = true; s.mu.Unlock() }
func (s *Session) Healthy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.everHealthy && !s.draining
}

// MarkRetiring anticipates a peer closing its epoch after a final RPC.
// Unlike draining, it still allows that exchange to finish.
func (s *Session) MarkRetiring() {
	s.mu.Lock()
	s.retiring = true
	s.mu.Unlock()
}

// The reader owns the reconnect even when another goroutine failed the RPC.
func (s *Session) ShouldReconnect() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reconnect
}

func (s *Session) close() {
	s.cancel()
	s.NetConn().Close()
}

func (s *Session) retire(force bool) {
	s.mu.Lock()
	s.draining = true
	busy := s.busy || s.serving
	s.mu.Unlock()
	if force || !busy {
		s.close()
	}
}

type health struct {
	count int
	since time.Time
}

type routeCooldown struct {
	until  time.Time
	streak int
}

type peer struct {
	epoch        uint64
	dialing      int
	active       *Session
	last         Route
	failed       Route
	failedUntil  time.Time
	cooldown     map[Route]routeCooldown
	fallbackUsed bool
	probes       map[Route]health
	latency      map[Route]time.Duration
}

type SessionManager struct {
	ctx       context.Context
	host      *store.Store
	localID   string
	clock     Clock
	mu        sync.Mutex
	peers     map[string]*peer
	relay     context.Context
	stopRelay context.CancelFunc
	relayWork sync.WaitGroup
	box       interface{ CloseIdleConnections() }
	toggle    sync.Mutex
}

func NewSessionManager(ctx context.Context, host *store.Store, clock Clock, box interface{ CloseIdleConnections() }) *SessionManager {
	if clock.Now == nil {
		clock.Now = time.Now
	}
	if clock.Wait == nil {
		clock.Wait = Wait
	}
	m := &SessionManager{ctx: ctx, host: host, clock: clock, box: box, peers: make(map[string]*peer)}
	if host != nil {
		state, err := host.Snapshot(ctx)
		if err == nil {
			m.localID = state.Device.Identity.DeviceID()
		}
		state.GroupKeys.Clear()
	}
	context.AfterFunc(ctx, func() { m.SetRelay(false); m.DropAll() })
	return m
}

// SetRelay(false) is a barrier for registration, delayed attempts and
// currently authenticated relay sessions, including draining connections.
func (m *SessionManager) SetRelay(on bool) {
	m.toggle.Lock()
	defer m.toggle.Unlock()
	m.mu.Lock()
	if on == (m.relay != nil) {
		m.mu.Unlock()
		return
	}
	if on {
		m.relay, m.stopRelay = context.WithCancel(m.ctx)
		m.mu.Unlock()
		return
	}
	m.stopRelay()
	m.relay = nil
	var retired []*Session
	for _, p := range m.peers {
		if p.active != nil && p.active.Route == Relay {
			retired = append(retired, p.active)
			p.active = nil
		}
		delete(p.probes, Relay)
		delete(p.latency, Relay)
		if p.last == Relay {
			p.last = ""
		}
	}
	m.mu.Unlock()
	for _, s := range retired {
		s.retire(true)
	}
	m.relayWork.Wait()
	// An in-flight mailbox response can return its connection to the pool.
	// Drain the pool only after the last admitted request has exited.
	if m.box != nil {
		m.box.CloseIdleConnections()
	}
}

// RelayWork is also the gate for mailbox traffic and long-lived registrations.
func (m *SessionManager) RelayWork(ctx context.Context, run func(context.Context) error) error {
	m.mu.Lock()
	base := m.relay
	if base == nil || base.Err() != nil || ctx.Err() != nil {
		m.mu.Unlock()
		return connect.NotAllowed
	}
	m.relayWork.Add(1)
	m.mu.Unlock()
	defer m.relayWork.Done()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(base, cancel)
	defer stop()
	if base.Err() != nil {
		return connect.NotAllowed
	}
	return run(child)
}

func (m *SessionManager) get(id string) *peer {
	p := m.peers[id]
	if p == nil {
		p = &peer{probes: make(map[Route]health), latency: make(map[Route]time.Duration)}
		m.peers[id] = p
	}
	return p
}

func (m *SessionManager) Active(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.peers[id]; p != nil {
		return p.active
	}
	return nil
}

func (m *SessionManager) Latency(id string, r Route) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.peers[id]; p != nil {
		return p.latency[r]
	}
	return 0
}

// ConfirmStatus re-arms one prompt fallback for the active epoch. A
// successful handshake or hello alone cannot prove the route carries RPCs.
func (m *SessionManager) ConfirmStatus(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.peers[s.Peer.DeviceID]; p != nil && p.active == s {
		p.fallbackUsed = false
	}
}

// End the epoch under the manager lock. A timeout and the stream reader
// can both report the same failure, but only the first owns the session.
func (p *peer) endSession(now time.Time, failed bool) {
	s := p.active
	p.active = nil
	clear(p.probes)
	s.mu.Lock()
	failed = failed && !s.retiring
	healthy := s.everHealthy
	// If the fallback also fails before a status reply, leave further
	// attempts to the monitor, regardless of how long the RPC took.
	if failed && healthy && !p.fallbackUsed {
		s.reconnect = true
		p.fallbackUsed = true
	}
	s.mu.Unlock()
	if s.Route != Relay && healthy {
		if now.Sub(s.establishedAt) >= ShortSessionWindow {
			delete(p.cooldown, s.Route)
		} else if failed {
			p.coolDown(s.Route, now)
		}
	}
	if failed {
		p.failed = s.Route
		p.failedUntil = now.Add(AttemptTimeout)
		if until := p.cooldown[s.Route].until; until.After(p.failedUntil) {
			p.failedUntil = until
		}
	}
}

func (p *peer) coolDown(r Route, now time.Time) {
	if p.cooldown == nil {
		p.cooldown = make(map[Route]routeCooldown)
	}
	backoff := [...]time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	c := p.cooldown[r]
	c.streak = min(c.streak+1, len(backoff))
	c.until = now.Add(backoff[c.streak-1])
	p.cooldown[r] = c
}

// ResetCooldown forgets direct failures for one peer, or all peers when
// local bindings change and the caller passes an empty ID.
func (m *SessionManager) ResetCooldown(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for peerID, p := range m.peers {
		if id == "" || id == peerID {
			clear(p.cooldown)
			p.failed = ""
			p.failedUntil = time.Time{}
		}
	}
}

func (m *SessionManager) Failed(s *Session) { m.drop(s, true) }
func (m *SessionManager) Drop(s *Session)   { m.drop(s, false) }

func (m *SessionManager) drop(s *Session, failed bool) {
	m.mu.Lock()
	if p := m.peers[s.Peer.DeviceID]; p != nil && p.active == s {
		p.endSession(m.clock.Now(), failed && m.ctx.Err() == nil)
	}
	m.mu.Unlock()
	s.retire(true)
}

func (m *SessionManager) DropAll() {
	m.mu.Lock()
	var retired []*Session
	for _, p := range m.peers {
		if p.active != nil {
			retired = append(retired, p.active)
			p.endSession(m.clock.Now(), false)
		}
	}
	m.mu.Unlock()
	for _, s := range retired {
		s.retire(true)
	}
}

func (m *SessionManager) promote(s *Session, expected *Session) bool {
	m.mu.Lock()
	p := m.get(s.Peer.DeviceID)
	old := p.active
	// Crossed handshakes choose the connection dialed by the lower ID.
	// A confirmed connection wins over a late duplicate. An authenticated
	// higher priority upgrade can still replace its matching remote epoch.
	preferOutbound := m.localID < s.Peer.DeviceID
	duplicate := !s.Outbound && preferOutbound && p.dialing > 0
	if expected == nil && old != nil && old.KeyGen == s.KeyGen && old.Outbound != s.Outbound {
		// A peer that was the relay acceptor can initiate a direct
		// upgrade. Accept its authenticated first request even when our
		// outbound relay is still healthy.
		upgrade := !s.Outbound && old.Route == Relay && s.Route != Relay
		duplicate = !upgrade && (old.Healthy() || s.Outbound != preferOutbound)
	}
	// Listener.Close cancels its lifetime before DropLocal takes m.mu.
	// Either DropLocal sees this session or we reject it here.
	local, bound := s.NetConn().(*listenerConn)
	stale := bound && local.life.Err() != nil
	if duplicate || stale || m.ctx.Err() != nil || s.Route == Relay && (m.relay == nil || s.relayBase != m.relay) || expected != nil && old != expected {
		m.mu.Unlock()
		s.retire(true)
		return false
	}
	s.establishedAt = m.clock.Now()
	if old != nil {
		p.endSession(s.establishedAt, false)
	}
	p.epoch++
	s.Epoch = p.epoch
	p.active = s
	p.last = s.Route
	p.failed = ""
	p.failedUntil = time.Time{}
	clear(p.probes)
	m.mu.Unlock()
	if old != nil {
		old.retire(false)
	}
	return true
}

// Accept authenticates first. The server promotes only after reading the
// first request, so a successful health probe never displaces live traffic.
func (m *SessionManager) Accept(ctx context.Context, raw net.Conn, r Route) (*Session, error) {
	m.mu.Lock()
	base := m.ctx
	if r == Relay {
		base = m.relay
	}
	m.mu.Unlock()
	if !r.Valid() || base == nil {
		raw.Close()
		return nil, connect.NotAllowed
	}
	auth, cancel := context.WithTimeout(ctx, r.AttemptTimeout())
	defer cancel()
	stop := context.AfterFunc(base, cancel)
	defer stop()
	s, err := m.host.AcceptGroup(auth, raw)
	if err != nil || auth.Err() != nil || s.MigrationOnly && r == Relay || base.Err() != nil {
		raw.Close()
		if errors.Is(err, crypto.ErrPeerAborted) && auth.Err() == nil && base.Err() == nil {
			return nil, crypto.ErrPeerAborted
		}
		return nil, connect.NotAllowed
	}
	return newSession(base, s, r, false, func() {}), nil
}

func (m *SessionManager) Activate(s *Session) bool {
	return !s.Outbound && s.Epoch == 0 && m.promote(s, nil)
}

func newSession(ctx context.Context, s *crypto.Session, r Route, out bool, cancel context.CancelFunc) *Session {
	stop := context.AfterFunc(ctx, func() { s.NetConn().Close() })
	return &Session{Session: s, relayBase: ctx, Route: r, Outbound: out, cancel: func() { stop(); cancel() }}
}

// Report the establishment deadline to HTTP/TLS dialers while allowing
// the authenticated stream to detach from its establishment timer.
type dialContext struct {
	context.Context
	deadline time.Time
}

func (d dialContext) Deadline() (time.Time, bool) { return d.deadline, true }

func (m *SessionManager) authenticate(ctx context.Context, id string, c Candidate) (*Session, error) {
	m.mu.Lock()
	base := m.ctx
	if c.Route == Relay {
		base = m.relay
	}
	m.mu.Unlock()
	if base == nil || base.Err() != nil || ctx.Err() != nil {
		return nil, ErrOffline
	}
	// The winning tunnel outlives its attempt deadline. Keep cancellation
	// attached to the manager and detach the race only after authentication.
	life, closeLife := context.WithCancel(base)
	attempt, cancel := context.WithTimeout(ctx, c.Route.AttemptTimeout())
	defer cancel()
	stop := context.AfterFunc(attempt, closeLife)
	defer stop()
	started := m.clock.Now()
	deadline, _ := attempt.Deadline()
	raw, err := c.Dial(dialContext{life, deadline})
	if err != nil {
		closeLife()
		return nil, ErrOffline
	}
	state, err := m.host.Snapshot(life)
	defer state.GroupKeys.Clear()
	if err != nil {
		raw.Close()
		closeLife()
		return nil, connect.NotAllowed
	}
	s, err := crypto.DialGroup(life, raw, state.Device, id, state.GroupKey, state.Manifest.Admit)
	if err != nil || !stop() || attempt.Err() != nil || life.Err() != nil || s.MigrationOnly && c.Route == Relay {
		raw.Close()
		closeLife()
		if errors.Is(err, crypto.ErrWrongPeer) && c.OnWrongPeer != nil {
			c.OnWrongPeer()
		}
		return nil, ErrOffline
	}
	s.KeyGen = state.Manifest.KeyGen
	m.mu.Lock()
	m.get(id).latency[c.Route] = m.clock.Now().Sub(started)
	m.mu.Unlock()
	out := newSession(life, s, c.Route, true, closeLife)
	out.relayBase = base
	return out, nil
}

func (m *SessionManager) ordered(id string, candidates []Candidate, prefer Route) ([]Candidate, error) {
	if len(candidates) > MaxCandidates+1 {
		return nil, connect.InvalidFrame
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.get(id)
	var out []Candidate
	for _, c := range candidates {
		if c.Dial == nil || !c.Route.Valid() {
			return nil, connect.InvalidFrame
		}
		if c.Route != Relay || m.relay != nil {
			out = append(out, c)
		}
	}
	now := m.clock.Now()
	order := func(r Route) int {
		// Let another route lead the immediate fallback. If all attempts
		// fail, the saved preference recovers when the window expires.
		failed := r == p.failed && now.Before(p.failedUntil)
		if r == prefer && (r == Relay || !failed) {
			return -2
		}
		if failed || now.Before(p.cooldown[r].until) {
			return 3
		}
		if r == p.last {
			return -1
		}
		return rank(r)
	}
	slices.SortStableFunc(out, func(a, b Candidate) int { return order(a.Route) - order(b.Route) })
	return out, nil
}

// Dial races only allowed candidates. The first authenticated stream wins.
// All losers are canceled and joined before returning.
func (m *SessionManager) Dial(ctx context.Context, id string, candidates []Candidate, prefer Route) (*Session, error) {
	list, err := m.ordered(id, candidates, prefer)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	peer := m.get(id)
	if active := peer.active; active != nil && !active.Outbound && active.Healthy() {
		m.mu.Unlock()
		return active, nil
	}
	peer.dialing++
	m.mu.Unlock()
	defer func() { m.mu.Lock(); peer.dialing--; m.mu.Unlock() }()
	first := m.raceCandidates(ctx, id, list, false)
	if first == nil || !m.promote(first, nil) {
		if active := m.Active(id); active != nil && !active.Outbound && ctx.Err() == nil {
			return active, nil
		}
		return nil, ErrOffline
	}
	return first, nil
}

// Normal dials stagger routes by preference. A probe contains only
// same-priority direct candidates, each with its own attempt deadline.
func (m *SessionManager) raceCandidates(ctx context.Context, id string, list []Candidate, probe bool) *Session {
	race, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan *Session, len(list))
	for i, c := range list {
		go func() {
			var s *Session
			run := func(ctx context.Context) error {
				if !probe && i > 0 && m.clock.Wait(ctx, time.Duration(i)*Stagger) != nil {
					return ErrOffline
				}
				s, _ = m.authenticate(ctx, id, c)
				return nil
			}
			if c.Route == Relay {
				_ = m.RelayWork(race, run)
			} else {
				_ = run(race)
			}
			results <- s
		}()
	}
	var first *Session
	for range list {
		s := <-results
		if s == nil {
			continue
		}
		if first == nil && ctx.Err() == nil && (!probe || !s.MigrationOnly) {
			first = s
			cancel()
		} else {
			s.retire(true)
		}
	}
	return first
}

func (p *peer) healthy(r Route, ok bool, now time.Time) bool {
	if !ok {
		delete(p.probes, r)
		return false
	}
	h := p.probes[r]
	if h.count == 0 {
		h.since = now
	}
	h.count++
	p.probes[r] = h
	return h.count >= 3 && now.Sub(h.since) >= StableWindow
}

// Probe swaps only if the same lower-priority epoch is still serving.
func (m *SessionManager) Probe(ctx context.Context, id string, c Candidate) bool {
	return m.ProbeRoute(ctx, id, []Candidate{c})
}

func (m *SessionManager) ProbeRoute(ctx context.Context, id string, list []Candidate) bool {
	return m.ProbeRouteIf(ctx, id, list, nil)
}

// ProbeRouteIf lets the caller recheck route policy after dialing. The
// guard runs outside the manager lock and either vetoes promotion (nil)
// or returns an unlock function to keep the decision valid through the swap.
func (m *SessionManager) ProbeRouteIf(ctx context.Context, id string, list []Candidate, lockPromotion func() func()) bool {
	if len(list) == 0 || len(list) > MaxCandidates {
		return false
	}
	r := list[0].Route
	m.mu.Lock()
	p := m.peers[id]
	if p == nil || m.clock.Now().Before(p.cooldown[r].until) {
		m.mu.Unlock()
		return false
	}
	old := p.active
	m.mu.Unlock()
	if old == nil || !old.Outbound && old.Route != Relay || !r.Valid() || rank(r) >= rank(old.Route) {
		return false
	}
	for _, c := range list {
		if c.Route != r || c.Dial == nil {
			return false
		}
	}
	s := m.raceCandidates(ctx, id, list, true)
	if s != nil && lockPromotion != nil {
		unlock := lockPromotion()
		if unlock == nil {
			s.retire(true)
			return false
		}
		defer unlock()
	}
	m.mu.Lock()
	ready := ctx.Err() == nil && old == p.active && p.healthy(r, s != nil, m.clock.Now())
	m.mu.Unlock()
	if !ready {
		if s != nil {
			s.retire(true)
		}
		return false
	}
	return m.promote(s, old)
}

// Invalidate retires old keys and revoked peers without interrupting a final ack.
func (m *SessionManager) Invalidate(keyGen uint64, revoked []string) {
	m.mu.Lock()
	var retired []*Session
	for id, p := range m.peers {
		if p.active != nil && (p.active.KeyGen != keyGen || slices.Contains(revoked, id)) {
			retired = append(retired, p.active)
			p.endSession(m.clock.Now(), false)
		}
	}
	m.mu.Unlock()
	for _, s := range retired {
		s.retire(false)
	}
}

// DropLocal invalidates connections bound to an interface that is no longer trusted.
func (m *SessionManager) DropLocal(ip netip.Addr) {
	m.mu.Lock()
	var retired []*Session
	for _, p := range m.peers {
		// A removed binding breaks continuity even while relay is active.
		clear(p.probes)
		if s := p.active; s != nil && s.Route != Relay {
			if addr, ok := s.LocalAddr().(*net.TCPAddr); ok && addr.AddrPort().Addr().Unmap() == ip {
				retired = append(retired, s)
				p.endSession(m.clock.Now(), false)
			}
		}
	}
	m.mu.Unlock()
	for _, s := range retired {
		s.retire(true)
	}
}
