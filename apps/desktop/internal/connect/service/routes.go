package service

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type routeTokens struct{ route, register, dial string }

func (routeTokens) String() string   { return "[redacted]" }
func (routeTokens) GoString() string { return "[redacted]" }

// W1 grants already distribute the group key. Derive independent opaque
// rendezvous values per device and rotate both on every key change.
func rendezvous(key crypto.GroupSyncKey, id string) routeTokens {
	defer clear(key[:])
	derive := func(label string) string {
		b, _ := hkdf.Key(sha256.New, key[:], []byte(id), "astrlink/connect-route/v1/"+label, 32)
		defer clear(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return routeTokens{route: derive("route"), dial: derive("dial")}
}

func (n *network) listen(l *transport.Listener) {
	for n.ctx.Err() == nil {
		raw, err := l.Accept()
		if err != nil {
			return
		}
		if !n.present(l.Binding) {
			raw.Close()
			continue
		}
		if !n.accept(func() { n.serveOn(raw, l.Binding.Route, l) }) {
			raw.Close()
		}
	}
}

func (n *network) accept(fn func()) bool {
	select {
	case n.slots <- struct{}{}:
		n.run(func() { defer func() { <-n.slots }(); fn() })
		return true
	default:
		return false
	}
}

func (n *network) currentOptions() settings {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.options
}

func (n *network) allowedLAN(opt settings) []netip.Addr {
	if opt.LAN {
		return n.cfg.AllowedLAN
	}
	return nil
}

func (n *network) detect(opt settings) ([]transport.Binding, error) {
	if !opt.LAN && !opt.Tailscale {
		return nil, nil
	}
	return transport.Detect(n.cfg.Interfaces, n.allowedLAN(opt), opt.Tailscale, opt.approved...)
}

// Reuse management ports across toggles so peers can reconnect without multicast.
func (n *network) openListener(b transport.Binding, opt settings) (*transport.Listener, error) {
	port := n.cfg.Port
	if port == 0 {
		port = n.ports[b.Prefix.Addr()]
	}
	l, err := transport.Listen(n.ctx, b, port, n.cfg.Interfaces, n.allowedLAN(opt), opt.approved...)
	if err != nil && n.cfg.Port == 0 && port != 0 {
		l, err = transport.Listen(n.ctx, b, 0, n.cfg.Interfaces, n.allowedLAN(opt), opt.approved...)
	}
	if err == nil {
		n.ports[b.Prefix.Addr()] = l.Address().Port()
	}
	return l, err
}

func (n *network) present(b transport.Binding) bool {
	all, err := n.detect(n.currentOptions())
	return err == nil && b.Present(all)
}

// A successful snapshot or an explicit resume interrupts vault backoff.
// Only routes restores relay access, after it has rechecked the vault.
func (n *network) wakeVault() {
	if n.vaultLocked.Swap(false) {
		select {
		case n.vaultWake <- struct{}{}:
		default:
		}
	}
}

func (n *network) waitForVault() {
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	tick := make(chan struct{}, 1)
	n.run(func() { _ = n.cfg.Clock.Wait(ctx, vaultRetryInterval); tick <- struct{}{} })
	select {
	case <-n.vaultWake:
	case <-tick:
	}
}

type routeWorkers struct {
	sync.WaitGroup
	cancel context.CancelFunc
}

func (w *routeWorkers) stop() {
	if w.cancel != nil {
		w.cancel()
		w.Wait()
		w.cancel = nil
	}
}

// Key changes restart both sets of workers. Interface and discovery
// changes affect only multicast sockets, never a healthy registration.
func (n *network) routes() {
	var gen uint64
	var registeredKey [sha256.Size]byte
	var paused bool
	var listeners []*transport.Listener
	var registration, discovery routeWorkers
	stop := func() {
		registration.stop()
		discovery.stop()
	}
	defer stop()
	for n.ctx.Err() == nil {
		state, err := n.host.Snapshot(n.ctx)
		if err != nil {
			state.GroupKeys.Clear()
			locked := errors.Is(err, store.ErrKeystoreLocked)
			if locked {
				n.vaultLocked.Store(true)
				n.invalidateInputs(nil)
			}
			stop()
			n.manager.DropAll()
			n.manager.SetRelay(false)
			paused = true
			n.notify()
			if !locked {
				return
			}
			n.waitForVault()
			gen = 0 // Re-register even when the group keys did not change.
			continue
		}
		if n.vaultLocked.Swap(false) || paused {
			paused = false
			n.manager.SetRelay(n.tunnel != nil)
			n.notify()
			n.hintPoll()
			n.wakeMonitor()
		}
		var next []*transport.Listener
		if n.currentOptions().discovery {
			for _, l := range n.currentListeners() {
				if l.Binding.Route == transport.LAN {
					next = append(next, l)
				}
			}
		}
		// A lost publication race can replace the key at the same generation.
		keyID := sha256.Sum256(state.GroupKey[:])
		keyChanged := state.Manifest.KeyGen != gen || keyID != registeredKey
		if keyChanged {
			stop()
			registeredKey = keyID
			gen = state.Manifest.KeyGen
			if gen != 0 && n.tunnel != nil {
				ctx, end := context.WithCancel(n.ctx)
				registration.cancel = end
				tokens := rendezvous(state.GroupKey, state.Device.Identity.DeviceID())
				tokens.register, err = n.host.RegistrationToken(ctx, state.Manifest.GroupID, gen)
				if err != nil {
					state.GroupKeys.Clear()
					stop()
					if errors.Is(err, store.ErrKeystoreLocked) {
						n.manager.DropAll()
						n.manager.SetRelay(false)
						paused = true
						n.vaultLocked.Store(true)
						n.invalidateInputs(nil)
						n.notify()
						n.waitForVault()
					} else if n.cfg.Clock.Wait(n.ctx, time.Second) != nil {
						return
					}
					gen = 0
					continue
				}
				registration.Go(func() {
					_ = n.manager.RelayWork(ctx, func(ctx context.Context) error { return n.register(ctx, tokens) })
				})
			}
		}
		if keyChanged || !slices.Equal(listeners, next) {
			discovery.stop()
			listeners = next
			if gen != 0 && len(listeners) > 0 {
				ctx, end := context.WithCancel(n.ctx)
				discovery.cancel = end
				for _, l := range listeners {
					key := state.GroupKey
					discovery.Go(func() { defer clear(key[:]); _ = l.Discover(ctx, key, n.cfg.Clock.Now, n.discovered) })
				}
			}
		}
		state.GroupKeys.Clear()
		select {
		case <-n.ctx.Done():
			return
		case <-n.vaultWake:
			n.hintPoll()
			n.wakeMonitor()
		case <-n.refresh:
		}
	}
}

const (
	monitorInterval    = 60 * time.Second
	statusTimeout      = 8 * time.Second
	boxPollInterval    = 10 * time.Minute
	saveDebounce       = 2 * time.Second
	vaultRetryInterval = 2 * time.Second
	relayRetryBase     = 2 * time.Second
	relayRetryMax      = 30 * time.Second
)

func (c *Config) setTimingDefaults() {
	if c.StatusInterval <= 0 {
		c.StatusInterval = monitorInterval
	}
	if c.DirectKeepAlive <= 0 {
		c.DirectKeepAlive = 25 * time.Second
	}
	c.DirectKeepAlive = min(c.DirectKeepAlive, c.StatusInterval)
	if c.BoxPollInterval <= 0 {
		c.BoxPollInterval = boxPollInterval
	}
	if c.SaveDebounce <= 0 {
		c.SaveDebounce = saveDebounce
	}
	if c.RelayRetryBase <= 0 {
		c.RelayRetryBase = relayRetryBase
	}
	if c.RelayRetryMax <= 0 {
		c.RelayRetryMax = relayRetryMax
	}
	c.RelayRetryBase = min(c.RelayRetryBase, c.RelayRetryMax)
}

type relayBackoff struct {
	base, limit, delay time.Duration
}

func (b *relayBackoff) reset() { b.delay = b.base }

// Double the unjittered delay. Apply the hard cap to the jittered wait too.
func (b *relayBackoff) next(random float64) time.Duration {
	d := b.delay
	b.delay += min(d, b.limit-d)
	return min(b.limit, time.Duration(float64(d)*(0.75+random*0.5)))
}

// A settings change or explicit refresh can interrupt a retry without
// disturbing a healthy registration or leaving a wake for a future outage.
func (n *network) refreshPeers() {
	n.mu.Lock()
	if n.retryNow != nil {
		n.retryNow()
	}
	n.mu.Unlock()
	n.wakeMonitor()
}

func (n *network) register(ctx context.Context, t routeTokens) error {
	hash, _ := relayclient.DialTokenHash(t.dial)
	backoff := relayBackoff{base: n.cfg.RelayRetryBase, limit: n.cfg.RelayRetryMax}
	backoff.reset()
	for ctx.Err() == nil {
		var readyAt time.Time
		_ = n.tunnel.RegisterWithReady(ctx, t.route, t.register, hash, func() {
			readyAt = n.cfg.Clock.Now()
			// Every successful registration closes an offline window, including
			// reconnects on the same generation with no new peer sessions.
			n.hintPoll()
			n.wakeMonitor()
			n.registration.Do(func() { close(n.registered) })
		}, func(session string) {
			n.accept(func() {
				_ = n.manager.RelayWork(n.ctx, func(ctx context.Context) error {
					life, cancel := context.WithCancel(ctx)
					defer cancel()
					limit := time.AfterFunc(10*time.Second, cancel)
					raw, err := n.tunnel.Accept(life, t.route, t.register, session)
					if !limit.Stop() || err != nil || life.Err() != nil {
						if raw != nil {
							raw.Close()
						}
						return transport.ErrOffline
					}
					n.serve(raw, transport.Relay)
					return nil
				})
			})
		})
		if ctx.Err() != nil {
			break
		}
		// Avoid restarting at the base on a flapping registration.
		if !readyAt.IsZero() && n.cfg.Clock.Now().Sub(readyAt) >= transport.StableWindow {
			backoff.reset()
		}
		wait, cancel := context.WithCancel(ctx)
		n.mu.Lock()
		n.retryNow = cancel
		n.mu.Unlock()
		err := n.cfg.Clock.Wait(wait, backoff.next(rand.Float64()))
		n.mu.Lock()
		n.retryNow = nil
		n.mu.Unlock()
		woken := wait.Err() != nil
		cancel()
		if woken {
			backoff.reset()
		} else if err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Keep Tailscale and private IPv4 LAN listeners ahead of virtual IPv6
// interfaces when the status frame cannot advertise every listener.
func advertisedListeners(listeners []*transport.Listener) []*transport.Listener {
	priority := func(l *transport.Listener) int {
		if l.Binding.Route == transport.Tailscale {
			return 0
		}
		if l.Binding.Prefix.Addr().Is4() {
			return 1
		}
		return 2
	}
	slices.SortStableFunc(listeners, func(a, b *transport.Listener) int {
		return priority(a) - priority(b)
	})
	return listeners[:min(len(listeners), connect.MaxDirectAddrs)]
}

func (n *network) directAddrs() []string {
	var addrs []string
	for _, l := range advertisedListeners(n.currentListeners()) {
		addrs = append(addrs, l.Address().String())
	}
	return addrs
}

// Persist only destinations reachable under the local interface grants.
// A newly advertised listener wins space over stale ports at the route cap.
func (n *network) learnDirect(ctx context.Context, session *crypto.Session, addrs []string) {
	if len(addrs) > connect.MaxDirectAddrs {
		return
	}
	id := session.Peer.DeviceID
	n.mu.Lock()
	var learned []netip.AddrPort
	for _, raw := range addrs {
		addr, err := netip.ParseAddrPort(raw)
		if err != nil || slices.Contains(learned, addr) {
			continue
		}
		if slices.ContainsFunc(n.bindings, func(b transport.Binding) bool { return b.Allows(addr) }) {
			learned = append(learned, addr)
		}
	}
	// Only this stream owns the advertised listeners. Removing the stream
	// also removes the claim, even if its saved routes survive a restart.
	if active := n.manager.Active(id); active != nil && active.Session == session {
		if st := n.streams[active]; st != nil {
			st.peerAddrs = slices.Clone(learned)
		}
	}
	n.mu.Unlock()
	if len(learned) == 0 {
		return
	}
	n.routeMu.Lock()
	defer n.routeMu.Unlock()
	p, err := n.host.Peer(ctx, id)
	if err != nil {
		return
	}
	advertised := learned
	fresh := slices.ContainsFunc(learned, func(a netip.AddrPort) bool { return !slices.Contains(p.Routes, a) })
	for _, addr := range p.Routes {
		if len(learned) >= store.MaxPeerRoutes {
			break
		}
		if !slices.Contains(learned, addr) && transport.ValidateCandidates([]netip.AddrPort{addr}) == nil {
			learned = append(learned, addr)
		}
	}
	if !slices.Equal(learned, p.Routes) {
		if err := n.host.UpdatePeerRoutes(ctx, id, learned, p.LastHandshake); err != nil {
			return
		}
	}
	// Retained old ports have no new evidence of ownership.
	n.confirmAddresses(id, advertised...)
	n.quickUpgrade(id, fresh)
}

func (n *network) discovered(addr netip.AddrPort) {
	if _, ok := n.direct(addr); !ok {
		return
	}
	n.mu.Lock()
	now := n.cfg.Clock.Now()
	for a, expiry := range n.known {
		if !expiry.After(now) {
			delete(n.known, a)
		}
	}
	_, known := n.known[addr]
	var peers []string
	if known || len(n.known) < transport.MaxCandidates {
		n.known[addr] = now.Add(time.Minute)
		if !known {
			// Multicast authenticates the group, not a device. Probe only
			// existing relay sessions and let the handshake identify the peer.
			for s := range n.streams {
				if s.Route == transport.Relay {
					peers = append(peers, s.Peer.DeviceID)
				}
			}
		}
	}
	n.mu.Unlock()
	for _, id := range peers {
		n.quickUpgrade(id, true)
	}
}

func (n *network) direct(a netip.AddrPort) (transport.Candidate, bool) {
	for _, b := range n.currentBindings() {
		if b.Allows(a) {
			return transport.Candidate{Route: b.Route, Dial: func(ctx context.Context) (net.Conn, error) {
				if !n.present(b) {
					return nil, connect.NotAllowed
				}
				for _, l := range n.currentListeners() {
					if b.Present([]transport.Binding{l.Binding}) {
						return l.Dial(ctx, a)
					}
				}
				return nil, connect.NotAllowed
			}}, true
		}
	}
	return transport.Candidate{}, false
}

// Only mailbox-backed idle relay traffic follows the primary topology.
// Direct routes and explicit, on-demand RPCs remain available to all peers.
func (n *network) idleRelay(state store.State, id string) bool {
	defer state.GroupKeys.Clear()
	if n.box == nil {
		return true
	}
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	peer, peerErr := state.Manifest.Member(id)
	return err == nil && peerErr == nil && (me.Role == connect.Primary || peer.Role == connect.Primary)
}

type wrongPeerKey struct {
	addr netip.AddrPort
	peer string
}

const (
	maxWrongPeers = 256
	wrongPeerTTL  = 10 * time.Minute
)

func (n *network) recordWrongPeer(epoch uint64, key wrongPeerKey) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if epoch != n.wrongPeerEpoch {
		return
	}
	if n.wrongPeers == nil {
		n.wrongPeers = make(map[wrongPeerKey]time.Time)
	}
	now := n.cfg.Clock.Now()
	var oldest wrongPeerKey
	var firstExpiry time.Time
	for k, expiry := range n.wrongPeers {
		if !expiry.After(now) {
			delete(n.wrongPeers, k)
		} else if firstExpiry.IsZero() || expiry.Before(firstExpiry) {
			oldest, firstExpiry = k, expiry
		}
	}
	if _, exists := n.wrongPeers[key]; !exists && len(n.wrongPeers) >= maxWrongPeers {
		delete(n.wrongPeers, oldest)
	}
	n.wrongPeers[key] = now.Add(wrongPeerTTL)
}

func (n *network) confirmAddresses(id string, addrs ...netip.AddrPort) {
	n.mu.Lock()
	defer n.mu.Unlock()
	// Invalidate pending callbacks even when the first mismatch has not
	// reached us yet.
	n.wrongPeerEpoch++
	for _, a := range addrs {
		delete(n.wrongPeers, wrongPeerKey{a, id})
	}
}

func directRemote(s *transport.Session) netip.AddrPort {
	if s != nil && s.Route != transport.Relay {
		if remote, ok := s.RemoteAddr().(*net.TCPAddr); ok {
			a := remote.AddrPort()
			return netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
		}
	}
	return netip.AddrPort{}
}

func (n *network) candidateAddrs(m group.GroupManifest, id string, routes []netip.AddrPort) ([]netip.AddrPort, uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.cfg.Clock.Now()
	blocked := func(a netip.AddrPort) bool { return now.Before(n.wrongPeers[wrongPeerKey{a, id}]) }
	routes = slices.DeleteFunc(routes, blocked)
	if len(n.known) == 0 || len(routes) == transport.MaxCandidates {
		return routes, n.wrongPeerEpoch
	}
	// Saved routes are dial hints for their own peer. An offline member
	// cannot reserve an address that DHCP may have reassigned.
	owned := make(map[netip.AddrPort]bool)
	for _, member := range m.Members {
		other := member.DeviceID
		if other == id || other == n.localID {
			continue
		}
		active := n.manager.Active(other)
		if active == nil || active.KeyGen != m.KeyGen {
			continue
		}
		if a := directRemote(active); a.IsValid() {
			owned[a] = true
		}
		if st := n.streams[active]; st != nil {
			for _, a := range st.peerAddrs {
				owned[a] = true
			}
		}
	}
	for a, expiry := range n.known {
		if expiry.After(now) && !owned[a] && !blocked(a) && !slices.Contains(routes, a) {
			routes = append(routes, a)
			if len(routes) == transport.MaxCandidates {
				break
			}
		}
	}
	return routes, n.wrongPeerEpoch
}

func (n *network) candidates(ctx context.Context, state store.State, id string, onDemand bool) ([]transport.Candidate, error) {
	defer state.GroupKeys.Clear()
	if id == state.Device.Identity.DeviceID() {
		return nil, connect.NotAllowed
	}
	if _, err := state.Manifest.Member(id); err != nil {
		return nil, err
	}
	p, err := n.host.Peer(ctx, id)
	if err != nil || transport.ValidateCandidates(p.Routes) != nil {
		return nil, connect.NotAllowed
	}
	routes, epoch := n.candidateAddrs(state.Manifest, id, p.Routes)
	var out []transport.Candidate
	for _, a := range routes {
		if c, ok := n.direct(a); ok {
			c.OnWrongPeer = func() { n.recordWrongPeer(epoch, wrongPeerKey{a, id}) }
			out = append(out, c)
		}
	}
	// Filter the fallback itself, including retries after a direct failure.
	if n.tunnel != nil && (onDemand || n.idleRelay(state, id)) {
		tokens := rendezvous(state.GroupKey, id)
		out = append(out, transport.Candidate{Route: transport.Relay, Dial: func(ctx context.Context) (net.Conn, error) { return n.tunnel.Dial(ctx, tokens.route, tokens.dial) }})
	}
	return out, nil
}

func (n *network) wakeMonitor() {
	select {
	case n.monitorWake <- struct{}{}:
	default:
	}
}

// Peer maintenance and the periodic Core check share a cadence, but
// each loop rearms its own wait independently of the other.
func (n *network) nextTick() <-chan error {
	tick := make(chan error, 1)
	n.run(func() { tick <- n.cfg.Clock.Wait(n.ctx, n.cfg.StatusInterval) })
	return tick
}

func (n *network) monitor() {
	tick := n.nextTick()
	for {
		select {
		case <-n.ctx.Done():
			return
		case err := <-tick:
			if err != nil || n.ctx.Err() != nil {
				return
			}
			n.maintainPeers(false)
			tick = n.nextTick()
		case <-n.monitorWake:
			n.maintainPeers(true)
		}
	}
}

// Serialize debounced saves and periodic checks in one worker. While a
// flush waits for change or the mailbox, localChanges retains one wakeup.
func (n *network) localChangeLoop() {
	tick := n.nextTick()
	var timer *time.Timer
	var saved <-chan time.Time
	var flushBy time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-n.ctx.Done():
			return
		case err := <-tick:
			if err != nil || n.ctx.Err() != nil {
				return
			}
			if saved == nil {
				n.checkLocalChanges(false)
			}
			tick = n.nextTick()
		case <-n.localChanges:
			// Keep the trailing debounce, but force a flush after five
			// windows even if saves never pause.
			now := time.Now()
			if saved == nil {
				flushBy = now.Add(5 * n.cfg.SaveDebounce)
			}
			delay := min(n.cfg.SaveDebounce, flushBy.Sub(now))
			if delay <= 0 {
				timer.Stop()
				saved = nil
				n.checkLocalChanges(true)
				continue
			}
			if timer == nil {
				timer = time.NewTimer(delay)
			} else {
				timer.Reset(delay)
			}
			saved = timer.C
		case <-saved:
			saved = nil
			n.checkLocalChanges(true)
		}
	}
}

func (n *network) pauseLockedVault() {
	n.vaultLocked.Store(true)
	n.invalidateInputs(nil)
	n.manager.DropAll()
	n.signal()
}

func (n *network) maintainPeers(immediate bool) {
	state, err := n.host.Snapshot(n.ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		if errors.Is(err, store.ErrKeystoreLocked) {
			n.pauseLockedVault()
		} else {
			n.manager.DropAll()
		}
		return
	}
	local := state.Device.Identity.DeviceID()
	me, _ := state.Manifest.Member(local)
	n.mu.Lock()
	direct, discovered := len(n.bindings) != 0, len(n.known) != 0
	n.mu.Unlock()
	for _, m := range state.Manifest.Members {
		id := m.DeviceID
		if id == local {
			continue
		}
		if n.manager.Active(id) != nil {
			n.wakePeer(id)
			continue
		}
		relay := n.tunnel != nil && n.idleRelay(state, id)
		if !direct && !relay {
			continue
		}
		// A mesh follower cannot rely on another follower dialing it:
		// that peer may use a mailbox and only dial primaries.
		meshFollowers := relay && n.box == nil && me.Role != connect.Primary && m.Role != connect.Primary
		if !immediate && relay && !meshFollowers && !discovered && local < id {
			n.Service.mu.RLock()
			_, queued := n.queue[id]
			cancel := n.cancellations[id] != ""
			n.Service.mu.RUnlock()
			if !queued && !cancel {
				continue
			}
		}
		// A slow offline dial must not starve established streams of keepalives.
		n.wakePeer(id)
	}
}

// Reserve one status worker per member. Keep established streams
// independent of both the offline dial pool and slow peers.
func (n *network) wakePeer(id string) {
	active := n.manager.Active(id) != nil
	n.mu.Lock()
	if n.waking[id] != nil || len(n.waking) >= group.MaxMembers || n.ctx.Err() != nil || !active && n.tunnel == nil && len(n.bindings) == 0 {
		n.mu.Unlock()
		return
	}
	done := make(chan struct{})
	n.waking[id] = done
	n.mu.Unlock()
	n.run(func() {
		defer func() {
			n.mu.Lock()
			delete(n.waking, id)
			close(done)
			n.mu.Unlock()
		}()
		ctx := n.ctx
		if !active {
			select {
			case <-ctx.Done():
				return
			case n.wakeSlots <- struct{}{}:
				defer func() { <-n.wakeSlots }()
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 2*relayclient.TunnelAttemptTimeout)
			defer cancel()
		}
		state, err := n.host.Snapshot(ctx)
		defer state.GroupKeys.Clear()
		if err != nil {
			return
		}
		if status := n.peerStatus(ctx, state, id); status != nil {
			n.scheduleReconciliation(state, id, *status)
		}
	})
}

// Slow sync, delivery and mailbox work must never own the next keepalive
// slot. Coalesce it separately, with at most one worker per group member.
func (n *network) scheduleReconciliation(state store.State, id string, status connect.StatusGetResponse) {
	n.mu.Lock()
	if n.reconciling[id] || len(n.reconciling) >= group.MaxMembers || n.ctx.Err() != nil {
		n.mu.Unlock()
		state.GroupKeys.Clear()
		return
	}
	n.reconciling[id] = true
	n.mu.Unlock()
	n.run(func() {
		defer state.GroupKeys.Clear()
		defer func() {
			n.mu.Lock()
			delete(n.reconciling, id)
			n.mu.Unlock()
		}()
		n.reconcilePeer(n.ctx, state, id, status)
	})
}

// A save always reconciles the mailbox. The periodic Core check only
// triggers network work for committed local changes on a primary.
func (n *network) checkLocalChanges(saved bool) {
	if !n.auto.Load() || n.cfg.Sync == nil || n.vaultLocked.Load() {
		return
	}
	if !saved {
		state, err := n.host.Snapshot(n.ctx)
		defer state.GroupKeys.Clear()
		if err != nil {
			return
		}
		me, _, err := localMember(n.ctx, n.host, state)
		if err != nil || !n.pendingSave(n.ctx, state.Manifest.GroupID, me) {
			return
		}
	}
	if _, err := n.syncNow(n.ctx, "", true); errors.Is(err, store.ErrKeystoreLocked) {
		n.pauseLockedVault()
	}
}

func (n *network) pendingSave(ctx context.Context, groupID string, me group.Member) bool {
	if me.Role != connect.Primary || !n.auto.Load() {
		return false
	}
	status, err := n.cfg.Sync.Status(ctx, groupID, me.Scope)
	return err == nil && !status.WebDAVOrS3AutoActive && status.PendingChanges > 0 && n.auto.Load()
}

// An authenticated direct socket has only one attempt window to send its
// first frame. Reserve the peer's outbound RPC slot before probing and hold
// it through the first status exchange. The bool reports a promotion even
// when the exchange failed, so a quick probe never redials.
func (n *network) probeDirect(ctx context.Context, state store.State, id string) (*connect.StatusGetResponse, bool) {
	defer state.GroupKeys.Clear()
	old := n.manager.Active(id)
	if old == nil || old.KeyGen != state.Manifest.KeyGen || old.MigrationOnly || old.Route == transport.LAN || !old.Outbound && old.Route != transport.Relay || len(n.currentBindings()) == 0 {
		return nil, false
	}
	unlock, err := n.lockCall(ctx, id)
	if err != nil {
		return nil, false
	}
	defer unlock()
	current := func() bool {
		return ctx.Err() == nil && !n.deliveringRekey.Load() && n.manager.Active(id) == old
	}
	// Avoid loading candidates when no direct upgrade is wanted.
	n.Service.mu.RLock()
	pref := transport.Route(n.peers[id].PreferredRoute)
	n.Service.mu.RUnlock()
	if !current() || pref == old.Route || pref == transport.Relay {
		return nil, false
	}
	// Race each route's addresses in parallel. Even if LAN times out,
	// Tailscale still receives its own attempt window.
	list, _ := n.candidates(ctx, state, id, false)
	for _, route := range []transport.Route{transport.LAN, transport.Tailscale} {
		var candidates []transport.Candidate
		for _, c := range list {
			if c.Route == route {
				candidates = append(candidates, c)
			}
		}
		if len(candidates) == 0 {
			continue
		}
		// Check the candidate before dialing and again after authentication.
		// Keep the preference locked through the swap, never through the dial.
		lockPromotion := func() func() {
			n.Service.mu.RLock()
			pref := transport.Route(n.peers[id].PreferredRoute)
			if !current() || pref.Valid() && pref != route {
				n.Service.mu.RUnlock()
				return nil
			}
			return n.Service.mu.RUnlock
		}
		release := lockPromotion()
		if release == nil {
			continue
		}
		release()
		if !n.manager.ProbeRouteIf(ctx, id, candidates, lockPromotion) {
			continue
		}
		s := n.manager.Active(id)
		if s == nil || !s.Outbound || s.Route != route {
			return nil, true
		}
		// Promotion closes the old stream and cancels its quick-probe context.
		// The new session belongs to the network, independent of that stream.
		status, cancel := context.WithTimeout(n.ctx, statusTimeout)
		v, err := n.callPeerLocked(status, id, s, connect.StatusGet, connect.StatusGetRequest{})
		cancel()
		if err != nil {
			if !s.Healthy() {
				n.manager.Drop(s)
			}
			return nil, true
		}
		n.remember(s)
		return v.(*connect.StatusGetResponse), true
	}
	return nil, false
}

// One short burst per relay epoch or newly learned destination. ProbeRoute
// still requires three successes spanning the full stability window.
func (n *network) quickUpgrade(id string, fresh bool) {
	old := n.manager.Active(id)
	if old == nil || old.MigrationOnly || n.ctx.Err() != nil {
		return
	}
	if old.Route != transport.Relay && !(old.Route == transport.Tailscale && old.Outbound && fresh) {
		return
	}
	n.mu.Lock()
	st := n.streams[old]
	if st == nil || st.stopProbes != nil || st.probed && !fresh {
		n.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(n.ctx)
	st.probed = true
	st.stopProbes = cancel
	n.mu.Unlock()
	n.run(func() {
		defer func() {
			cancel()
			n.mu.Lock()
			st.stopProbes = nil
			n.mu.Unlock()
		}()
		for attempt := range 3 {
			if attempt > 0 && n.cfg.Clock.Wait(ctx, transport.StableWindow/2) != nil {
				return
			}
			if n.manager.Active(id) != old || n.deliveringRekey.Load() || len(n.currentBindings()) == 0 {
				return
			}
			state, err := n.host.Snapshot(ctx)
			if err != nil {
				state.GroupKeys.Clear()
				return
			}
			_, upgraded := n.probeDirect(ctx, state, id)
			state.GroupKeys.Clear()
			if upgraded {
				return
			}
		}
	})
}

func (n *network) pinnedStatus(s *transport.Session) {
	ctx, cancel := context.WithTimeout(n.ctx, statusTimeout)
	defer cancel()
	_, _ = n.callPeer(ctx, s.Peer.DeviceID, s, connect.StatusGet, connect.StatusGetRequest{})
}

func (n *network) peerStatus(ctx context.Context, state store.State, id string) *connect.StatusGetResponse {
	defer state.GroupKeys.Clear()
	if n.deliveringRekey.Load() {
		return nil
	}
	old := n.manager.Active(id)
	allowRelay := n.tunnel != nil && n.idleRelay(state, id)
	if !allowRelay && old == nil && len(n.currentBindings()) == 0 {
		return nil
	}
	if status, upgraded := n.probeDirect(ctx, state, id); upgraded {
		return status
	}
	if active := n.manager.Active(id); active != nil && active.Route == transport.Relay && n.tunnel != nil && !allowRelay {
		// An on-demand or inbound relay stream can finish its work and idle out.
		return nil
	}
	status, cancel := context.WithTimeout(ctx, statusTimeout)
	v, err := n.call(status, id, connect.StatusGet, connect.StatusGetRequest{})
	cancel()
	if err != nil {
		return nil
	}
	return v.(*connect.StatusGetResponse)
}

func (n *network) reconcilePeer(ctx context.Context, state store.State, id string, status connect.StatusGetResponse) {
	defer state.GroupKeys.Clear()
	n.catchUp(ctx, id, state, status.SessionHelloRequest)
	n.deliver(ctx, id)
	n.refreshUpdate(ctx, id)
}

func (n *network) currentBindings() []transport.Binding {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.bindings)
}

func (n *network) currentListeners() []*transport.Listener {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.listeners)
}

func (n *network) startWatcher() {
	if n.watching.CompareAndSwap(false, true) {
		n.run(n.watchInterfaces)
	}
}

func (n *network) watchInterfaces() {
	for n.cfg.Clock.Wait(n.ctx, 5*time.Second) == nil && n.ctx.Err() == nil {
		n.refreshInterfaces()
	}
}

func (n *network) refreshInterfaces() {
	n.interfaceMu.Lock()
	defer n.interfaceMu.Unlock()
	opt := n.currentOptions()
	all, err := n.detect(opt)
	if err != nil {
		all = nil
	}
	previous := n.currentListeners()
	var kept []*transport.Listener
	var bounds []transport.Binding
	for _, l := range previous {
		if l.Binding.Present(all) {
			kept = append(kept, l)
			bounds = append(bounds, l.Binding)
			continue
		}
		l.Close()
		ip := l.Binding.Prefix.Addr()
		n.manager.DropLocal(ip)
		n.Service.mu.Lock()
		if p := n.pair; p != nil && p.local == ip {
			p.cancel()
		}
		n.Service.mu.Unlock()
	}
	for _, b := range all {
		if b.Present(bounds) || n.ctx.Err() != nil {
			continue
		}
		l, err := n.openListener(b, opt)
		if err != nil {
			continue
		}
		kept = append(kept, l)
		bounds = append(bounds, b)
		n.run(func() { n.listen(l) })
	}
	if !slices.Equal(kept, previous) {
		n.manager.ResetCooldown("")
		n.mu.Lock()
		n.listeners = kept
		n.bindings = bounds
		clear(n.known)
		clear(n.wrongPeers)
		n.wrongPeerEpoch++
		for _, st := range n.streams {
			st.peerAddrs = nil
			st.probed = false
		}
		n.mu.Unlock()
		n.signal()
		n.refreshPeers()
		n.notify()
	}
}

// A hello can arrive on either end of a persistent stream. Do not block its
// response on the reverse RPC or hold the per-peer call lock recursively.
func (n *network) observe(s *transport.Session, h connect.SessionHelloRequest) {
	id := s.Peer.DeviceID
	n.mu.Lock()
	if n.catching[id] {
		n.mu.Unlock()
		return
	}
	n.catching[id] = true
	n.mu.Unlock()
	n.run(func() {
		defer func() { n.mu.Lock(); delete(n.catching, id); n.mu.Unlock() }()
		state, err := n.host.Snapshot(n.ctx)
		defer state.GroupKeys.Clear()
		// The hello stays compatible with peers that predate status extensions.
		if err == nil && n.manager.Active(id) == s {
			if len(state.Manifest.Members) > 2 {
				n.notifyTopology()
			}
			n.deliver(n.ctx, id)
			n.refreshUpdate(n.ctx, id)
		}
		// Both ends see the same hello. Let the behind end pull so a
		// single-step push cannot cross its indistinguishable W1 page reply.
		// Periodic maintenance also pushes to passive peers.
		if err == nil && n.manager.Active(id) == s && (divergent(state.Manifest, h) || h.Generation > state.Manifest.Generation || h.SyncRevision > 0 && h.SyncRevision >= n.currentRevision(h.KeyGen)) {
			n.catchUp(n.ctx, id, state, h)
		}
	})
}

type meshCheck struct {
	epoch, keyGen, revision uint64
}

// The sync counter is independent of the membership digest. Once per session and
// revision, the lower-ID primary compares verified mailbox digests or
// pulls the signed package to reconcile divergent Mesh publications.
func (n *network) compareMesh(ctx context.Context, id string, gen, rev uint64) bool {
	active := n.manager.Active(id)
	if active == nil || active.KeyGen != gen {
		return false
	}
	key := meshCheck{active.Epoch, gen, rev}
	n.mu.Lock()
	if n.compared[id] == key {
		n.mu.Unlock()
		return false
	}
	n.compared[id] = key
	n.mu.Unlock()
	if err := n.pull(ctx, id); err != nil {
		n.mu.Lock()
		if n.compared[id] == key {
			delete(n.compared, id)
		}
		n.mu.Unlock()
		return false
	}
	return true
}

func (n *network) staged(gen, revision uint64) bool {
	n.Service.mu.RLock()
	defer n.Service.mu.RUnlock()
	return n.proposal != nil && n.proposal.header.KeyGen == gen && n.proposal.header.SyncRevision == revision
}

func (n *network) catchUp(ctx context.Context, id string, state store.State, h connect.SessionHelloRequest) {
	defer state.GroupKeys.Clear()
	m := state.Manifest
	if divergent(m, h) {
		if errors.Is(n.reconcileFork(ctx, id, state, h), group.ErrForkDetected) {
			// Give the other primary signed evidence before closing this session,
			// even when maintenance runs sequentially on the two peers.
			if active := n.manager.Active(id); active != nil {
				if page, err := forkPage(m); err == nil {
					_, _ = n.callPeer(ctx, id, active, connect.GroupManifestSync, page)
				}
			}
			n.pauseFork()
		}
		return
	}
	if h.KeyGen != m.KeyGen {
		return
	}
	if h.Generation > m.Generation {
		if n.pullHistory(ctx, id) != nil {
			return
		}
	} else if h.Generation < m.Generation && m.Signature.SignerDeviceID == state.Device.Identity.DeviceID() {
		for from := h.Generation; from < m.Generation; {
			page, err := n.host.ManifestPage(ctx, from)
			if err != nil || len(page.Chain) == 0 {
				return
			}
			for _, step := range page.Chain {
				if step.Signature.SignerDeviceID != state.Device.Identity.DeviceID() {
					return
				}
				push := connect.GroupManifestSyncResponse{FromGeneration: from, NextGeneration: from + 1, Chain: []connect.Manifest{step}}
				ack, err := n.call(ctx, id, connect.GroupManifestSync, push)
				if err != nil || ack.(*connect.GroupManifestSyncResponse).NextGeneration != from+1 {
					return
				}
				from++
			}
		}
	}
	if n.cfg.Sync == nil || n.staged(h.KeyGen, h.SyncRevision) {
		return
	}
	rev := n.currentRevision(h.KeyGen)
	if h.SyncRevision > rev {
		// Prefer the mailbox on a relay session. A Mesh-only publisher
		// may still have a revision the mailbox does not carry.
		if active := n.manager.Active(id); n.box != nil && active != nil && active.Route == transport.Relay {
			_ = n.poll(ctx)
			n.Service.mu.RLock()
			received := n.keyGen == h.KeyGen && (n.revision >= h.SyncRevision ||
				n.proposal != nil && n.proposal.header.SyncRevision >= h.SyncRevision)
			n.Service.mu.RUnlock()
			if received {
				return
			}
		}
		_ = n.pull(ctx, id)
		return
	}
	me, err := m.Member(state.Device.Identity.DeviceID())
	if err != nil || me.Role != connect.Primary {
		return
	}
	if rev > 0 && h.SyncRevision == rev && me.DeviceID < id {
		peer, err := m.Member(id)
		if err != nil || peer.Role != connect.Primary || !n.compareMesh(ctx, id, h.KeyGen, rev) {
			return
		}
		rev = n.currentRevision(h.KeyGen)
	}
	if h.SyncRevision < rev {
		if p, err := n.packageFor(ctx, connect.SyncPullRequest{KeyGen: h.KeyGen, SyncRevision: h.SyncRevision}); err == nil {
			n.Service.mu.RLock()
			uploaded := n.box != nil && n.keyGen == p.Header.KeyGen && n.boxRevision >= p.Header.SyncRevision
			n.Service.mu.RUnlock()
			_ = n.sendSync(ctx, id, syncDelivery{pkg: p, uploaded: uploaded, fits: func() bool { return validateSyncPush(p) == nil }})
		}
	}
}
