package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

func TestInterfaceProvenanceAndCandidates(t *testing.T) {
	ip := netip.MustParseAddr("192.168.1.2")
	list := func() ([]Interface, error) {
		return []Interface{
			{net.Interface{Index: 1, Flags: net.FlagUp, Name: "eth0"}, []netip.Prefix{netip.PrefixFrom(ip, 24), netip.MustParsePrefix("100.65.0.2/32")}},
			{net.Interface{Index: 2, Flags: net.FlagUp, Name: "tailscale0"}, []netip.Prefix{netip.MustParsePrefix("100.65.0.3/32"), netip.MustParsePrefix("fd7a:115c:a1e0::2/128")}},
		}, nil
	}
	if all, err := Detect(list, nil, false); err != nil || len(all) != 0 {
		t.Fatal("implicit interface allowed")
	}
	all, err := Detect(list, []netip.Addr{ip}, true)
	if err != nil || len(all) != 3 || all[0].Route != LAN || all[1].NIC.Index != 2 || all[2].Route != Tailscale {
		t.Fatal("interface filter", err)
	}
	if all[0].Allows(netip.MustParseAddrPort("192.168.2.1:8080")) || !all[0].Allows(netip.MustParseAddrPort("192.168.1.9:8080")) {
		t.Fatal("subnet boundary")
	}
	if _, err := Listen(t.Context(), all[0], 0, list, nil); err == nil {
		t.Fatal("unapproved listener")
	}
	for _, addr := range []string{"0.0.0.0:9000", "[::]:9000", "127.0.0.1:9000", "[::1]:9000", "[::ffff:192.168.1.2]:9000", "[fd00::1%eth0]:9000", "[fd00:ec2::254]:9000", "169.254.169.254:9000", "100.100.100.200:9000", "8.8.8.8:9000", "224.0.0.1:9000", "192.168.1.1:0", "192.168.1.1:80"} {
		if ValidateCandidates([]netip.AddrPort{netip.MustParseAddrPort(addr)}) == nil {
			t.Error("accepted", addr)
		}
	}
	if ValidateCandidates(make([]netip.AddrPort, MaxCandidates+1)) == nil {
		t.Fatal("unbounded candidates")
	}
}

func TestDiscoveryPrivacy(t *testing.T) {
	now := time.Unix(1800, 0)
	k := crypto.NewGroupSyncKey()
	b := beacon{1, groupTag(k, now), 40001}
	data, _ := connect.CanonicalJSON(b)
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil || len(fields) != 3 || fields["v"] != float64(1) || fields["group_tag"] != b.Tag || len(b.Tag) != 16 || fields["port"] != float64(40001) {
		t.Fatal("unexpected beacon fields")
	}
	if groupTag(k, now.Add(time.Minute)) == b.Tag {
		t.Fatal("permanent identifier")
	}
	if port, ok := parseBeacon(data, k, now); !ok || port != 40001 {
		t.Fatal("valid beacon rejected")
	}
	if _, ok := parseBeacon(data, k, now.Add(2*time.Minute)); ok {
		t.Fatal("expired tag")
	}
	if _, ok := parseBeacon(data, crypto.NewGroupSyncKey(), now); ok {
		t.Fatal("foreign tag")
	}
	for _, extra := range []string{`,"v":1}`, `,"name":"device"}`, `,"hostname":"host"}`, `,"fingerprint":"id"}`} {
		if _, ok := parseBeacon(append(bytes.Clone(data[:len(data)-1]), extra...), k, now); ok {
			t.Error("excess beacon fields")
		}
	}
}

func TestStaggerTimeoutAndHardKill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := NewSessionManager(ctx, nil, Clock{}, nil)
		m.SetRelay(true)
		start := time.Now()
		var packets atomic.Int32
		dial := func(r Route, want, timeout time.Duration) Candidate {
			return Candidate{Route: r, Dial: func(ctx context.Context) (net.Conn, error) {
				if got := time.Since(start); got != want {
					t.Errorf("%s started after %v", r, got)
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != timeout {
					t.Errorf("%s dial deadline differs from %v", r, timeout)
				}
				if r == Relay {
					packets.Add(1)
				}
				<-ctx.Done()
				if got := time.Since(start); got != want+timeout {
					t.Errorf("%s unexpected timeout: %v", r, got)
				}
				return nil, ctx.Err()
			}}
		}
		all := []Candidate{dial(Relay, 500*time.Millisecond, 6*time.Second), dial(Tailscale, 250*time.Millisecond, 3*time.Second), dial(LAN, 0, 3*time.Second)}
		if _, err := m.Dial(ctx, "peer", all, ""); err != ErrOffline || packets.Load() != 1 {
			t.Fatal("route race")
		}
		m.SetRelay(false)
		if _, err := m.Dial(ctx, "peer", all[:1], ""); err != ErrOffline || packets.Load() != 1 {
			t.Fatal("direct-only dial")
		}
		m.SetRelay(true)
		started, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			_ = m.RelayWork(ctx, func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() })
		}()
		<-started
		m.SetRelay(false)
		<-done
		if err := m.RelayWork(ctx, func(context.Context) error { packets.Add(1); return nil }); err != connect.NotAllowed || packets.Load() != 1 {
			t.Fatal("registration restarted")
		}
	})
}

type vault struct{ data []byte }

func (v *vault) Get(string) ([]byte, error) {
	if v.data == nil {
		return nil, keystore.ErrNotFound
	}
	return bytes.Clone(v.data), nil
}

func (v *vault) Set(_ string, b []byte) error { v.data = bytes.Clone(b); return nil }

func authenticatedCandidates(t *testing.T, ctx context.Context, clock Clock) (*SessionManager, string, func(Route) Candidate) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	host, err := store.Open(ctx, t.TempDir(), "local", &vault{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	if err := host.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := host.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(state.GroupKeys.Clear)
	enc, err := crypto.GenerateEncapKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	remote := crypto.Device{Name: "peer", Identity: crypto.GenerateIdentityKeyPair(), Encap: enc}
	id := remote.Identity.DeviceID()
	m, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: remote.Public(), Role: connect.Follower})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.CommitManifest(ctx, m); err != nil {
		t.Fatal(err)
	}
	manager := NewSessionManager(ctx, host, clock, nil)
	manager.SetRelay(true)
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); workers.Wait() })
	candidate := func(r Route) Candidate {
		return Candidate{Route: r, Dial: func(ctx context.Context) (net.Conn, error) {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > r.AttemptTimeout() {
				t.Error("missing establishment deadline")
			}
			a, b := net.Pipe()
			workers.Go(func() {
				defer b.Close()
				stop := context.AfterFunc(ctx, func() { b.Close() })
				defer stop()
				s, err := crypto.AcceptGroup(ctx, b, remote, state.GroupKey, m.Admit)
				if err == nil {
					_, _ = s.Read(make([]byte, 1))
				}
			})
			return a, nil
		}}
	}
	return manager, id, candidate
}

func TestOutboundHandshakeCannotOutliveListener(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manager, id, candidate := authenticatedCandidates(t, ctx, Clock{})
	relay, err := manager.Dial(ctx, id, []Candidate{candidate(Relay)}, "")
	if err != nil {
		t.Fatal(err)
	}
	life, stop := context.WithCancel(ctx)
	defer stop()
	c := candidate(LAN)
	dial := c.Dial
	c.Dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		if err != nil {
			return nil, err
		}
		return &listenerConn{Conn: conn, life: life}, nil
	}
	direct, err := manager.authenticate(ctx, id, c)
	if err != nil {
		t.Fatal(err)
	}
	// Remove the local interface between authentication and promotion.
	stop()
	manager.DropLocal(netip.MustParseAddr("192.168.1.2"))
	if manager.promote(direct, relay) || manager.Active(id) != relay {
		t.Fatal("outbound handshake displaced relay after listener removal")
	}
}

func TestProbePastBlackholedLAN(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		manager, id, candidate := authenticatedCandidates(t, ctx, Clock{})
		old, err := manager.Dial(ctx, id, []Candidate{candidate(Relay)}, "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range 3 {
			started := make(chan struct{}, 2)
			var stopped atomic.Int32
			stale := Candidate{Route: LAN, Dial: func(ctx context.Context) (net.Conn, error) {
				started <- struct{}{}
				<-ctx.Done()
				stopped.Add(1)
				return nil, ctx.Err()
			}}
			live := candidate(LAN)
			valid := Candidate{Route: LAN, Dial: func(ctx context.Context) (net.Conn, error) {
				for range 2 {
					select {
					case <-started:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return live.Dial(ctx)
			}}
			probe, cancel := context.WithTimeout(ctx, 2*AttemptTimeout)
			promoted := manager.ProbeRoute(probe, id, []Candidate{stale, stale, valid})
			err := probe.Err()
			cancel()
			if err != nil || stopped.Load() != 2 || promoted != (i == 2) {
				t.Fatalf("probe %d did not reach the live LAN address and stop both stale attempts", i+1)
			}
			if i < 2 {
				<-time.After(StableWindow / 2)
			}
		}
		if s := manager.Active(id); s == nil || s.Route != LAN || s.Epoch <= old.Epoch {
			t.Fatal("healthy LAN candidate did not replace relay")
		}
	})
}

func TestAuthenticatedUpgradeDrainAndFailover(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := time.Now()
	manager, id, candidate := authenticatedCandidates(t, ctx, Clock{Now: func() time.Time { return now }})
	var relayDials atomic.Int32
	relay, lan := candidate(Relay), candidate(LAN)
	dial := relay.Dial
	relay.Dial = func(ctx context.Context) (net.Conn, error) {
		relayDials.Add(1)
		return dial(ctx)
	}
	old, err := manager.Dial(ctx, id, []Candidate{relay}, "")
	if err != nil || !old.Begin() {
		t.Fatal("initial epoch", err)
	}
	if list, _ := manager.ordered(id, []Candidate{lan, relay}, ""); list[0].Route != Relay {
		t.Fatal("forgot last success")
	}
	if manager.Probe(ctx, id, lan) {
		t.Fatal("early promotion")
	}
	now = now.Add(30 * time.Second)
	if manager.Probe(ctx, id, Candidate{Route: LAN, Dial: func(context.Context) (net.Conn, error) { return nil, errors.New("unhealthy") }}) {
		t.Fatal("failed probe")
	}
	for i := range 3 {
		stale := Candidate{Route: LAN, Dial: func(context.Context) (net.Conn, error) { return nil, ErrOffline }}
		if promoted := manager.ProbeRoute(ctx, id, []Candidate{stale, lan}); promoted != (i == 2) {
			t.Fatal("hysteresis", i)
		}
		now = now.Add(15 * time.Second)
	}
	current := manager.Active(id)
	if current.Route != LAN || current.Epoch <= old.Epoch || old.Begin() {
		t.Fatal("stale epoch accepted")
	}
	if _, err := old.Write([]byte{1}); err != nil {
		t.Fatal("could not drain final ack")
	}
	old.End()
	if old.Begin() {
		t.Fatal("retired session reentered")
	}
	manager.Drop(current)
	replacement, err := manager.Dial(ctx, id, []Candidate{relay}, "")
	if err != nil || replacement.Epoch <= current.Epoch {
		t.Fatal("failover", err)
	}
	unpublished, err := manager.authenticate(ctx, id, relay)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetRelay(false)
	manager.SetRelay(true)
	if manager.promote(unpublished, nil) {
		t.Fatal("promoted connection from retired relay lifetime")
	}
	manager.SetRelay(false)
	if manager.Active(id) != nil || replacement.Begin() {
		t.Fatal("relay remained active")
	}
	if _, err := manager.Dial(ctx, id, []Candidate{relay}, ""); err != ErrOffline || relayDials.Load() != 3 {
		t.Fatal("relay traffic after kill")
	}
}

func TestFailedFallbackRestoresPreference(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	m, id, candidate := authenticatedCandidates(t, ctx, Clock{Now: func() time.Time { return now }})
	offline := Candidate{Route: Relay, Dial: func(context.Context) (net.Conn, error) { return nil, ErrOffline }}
	lan := candidate(LAN)
	checkFirst := func(want Route) {
		t.Helper()
		list, err := m.ordered(id, []Candidate{lan, offline}, LAN)
		if err != nil || len(list) != 2 || list[0].Route != want {
			t.Fatalf("wanted %s first after failure, got %v (%v)", want, list, err)
		}
	}
	for _, tc := range []struct{ lifetime, window time.Duration }{
		{time.Second, 2 * time.Minute},
		{ShortSessionWindow, AttemptTimeout},
	} {
		s, err := m.Dial(ctx, id, []Candidate{lan}, LAN)
		if err != nil {
			t.Fatal(err)
		}
		s.MarkHealthy()
		now = now.Add(tc.lifetime)
		m.Failed(s)
		checkFirst(Relay)
		if _, err := m.Dial(ctx, id, []Candidate{offline}, LAN); err != ErrOffline {
			t.Fatal("expected failed fallback", err)
		}
		now = now.Add(tc.window - time.Nanosecond)
		checkFirst(Relay)
		now = now.Add(time.Nanosecond)
		checkFirst(LAN)
	}
}

func TestShortDirectSessionCooldown(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	m, id, candidate := authenticatedCandidates(t, ctx, Clock{Now: func() time.Time { return now }})
	dial := func(route Route) *Session {
		t.Helper()
		s, err := m.Dial(ctx, id, []Candidate{candidate(route)}, "")
		if err != nil {
			t.Fatal(err)
		}
		s.MarkHealthy()
		return s
	}
	var tries atomic.Int32
	probe := Candidate{Route: LAN, Dial: func(context.Context) (net.Conn, error) {
		tries.Add(1)
		return nil, ErrOffline
	}}
	for i, minutes := range []int{2, 5, 15, 30, 30} {
		direct := dial(LAN)
		now = now.Add(90 * time.Second)
		m.Failed(direct)
		m.Failed(direct) // The reader and the RPC can both see the timeout.
		until := now.Add(time.Duration(minutes) * time.Minute)
		if got := m.peers[id].cooldown[LAN]; !got.until.Equal(until) {
			t.Fatalf("failure %d: cooldown %v, want %dm", i+1, got.until.Sub(now), minutes)
		}
		candidates := []Candidate{candidate(LAN), candidate(Tailscale), candidate(Relay)}
		fallback, err := m.ordered(id, candidates, LAN)
		if err != nil || fallback[2].Route != LAN {
			t.Fatal("saved preference bypassed direct failover", err)
		}
		// A successful failover clears p.failed, but not the cooldown.
		relay := dial(Relay)
		ordered, err := m.ordered(id, candidates, "")
		if err != nil || ordered[2].Route != LAN {
			t.Fatal("cooling route was not last", err)
		}
		pinned, err := m.ordered(id, candidates, LAN)
		if err != nil || pinned[0].Route != LAN {
			t.Fatal("explicit preference ignored", err)
		}
		tries.Store(0)
		now = until.Add(-time.Nanosecond)
		if m.Probe(ctx, id, probe) || tries.Load() != 0 || m.Active(id) != relay {
			t.Fatal("probed before cooldown expired")
		}
		now = until
		if m.Probe(ctx, id, probe) || tries.Load() != 1 {
			t.Fatal("probe still blocked at expiry")
		}
	}
	stable := dial(LAN)
	now = now.Add(ShortSessionWindow)
	m.Failed(stable)
	if len(m.peers[id].cooldown) != 0 {
		t.Fatal("stable route retained its failure streak")
	}
	m.Failed(dial(Tailscale))
	if got := m.peers[id].cooldown[Tailscale]; got.streak != 1 || got.until.Sub(now) != 2*time.Minute {
		t.Fatal("missing first Tailscale cooldown")
	}
	m.ResetCooldown("other")
	if len(m.peers[id].cooldown) != 1 {
		t.Fatal("reset crossed peer boundary")
	}
	m.ResetCooldown(id)
	if len(m.peers[id].cooldown) != 0 {
		t.Fatal("explicit reset retained cooldown")
	}
	m.Failed(dial(LAN))
	m.Failed(dial(Tailscale))
	if len(m.peers[id].cooldown) != 2 {
		t.Fatal("direct route cooldowns were not independent")
	}
	m.ResetCooldown("")
	if len(m.peers[id].cooldown) != 0 {
		t.Fatal("binding reset retained cooldowns")
	}
}

type localPipe struct{ net.Conn }

func (localPipe) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 1234}
}

func TestIntentionalTeardownDoesNotPenalizeRoute(t *testing.T) {
	ctx := t.Context()
	m, id, candidate := authenticatedCandidates(t, ctx, Clock{})
	lan := candidate(LAN)
	dial := lan.Dial
	lan.Dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		return localPipe{conn}, err
	}
	for _, reason := range []string{"drop", "local", "all", "invalidate", "upgrade", "unconfirmed", "relay", "relay off"} {
		c := lan
		switch reason {
		case "upgrade":
			c = candidate(Tailscale)
		case "relay", "relay off":
			c = candidate(Relay)
		}
		s, err := m.Dial(ctx, id, []Candidate{c}, "")
		if err != nil {
			t.Fatal(reason, err)
		}
		if reason != "unconfirmed" {
			s.MarkHealthy()
		}
		switch reason {
		case "drop":
			m.Drop(s)
		case "local":
			m.DropLocal(netip.MustParseAddr("192.168.1.2"))
		case "all":
			m.DropAll()
		case "invalidate":
			m.Invalidate(s.KeyGen+1, nil)
		case "upgrade":
			next, err := m.authenticate(ctx, id, lan)
			if err != nil || !m.promote(next, s) {
				t.Fatal("upgrade", err)
			}
		case "relay off":
			m.SetRelay(false)
		case "unconfirmed", "relay":
			m.Failed(s)
		}
		if m.Active(id) == s {
			t.Fatal(reason, "did not retire the session")
		}
		m.Failed(s) // Late reader exit after retirement.
		if len(m.peers[id].cooldown) != 0 {
			t.Fatal(reason, "added a cooldown")
		}
	}
}

func TestDetectCapsAndPrioritizesBindings(t *testing.T) {
	var list []netip.Prefix
	var allowed []netip.Addr
	for i := byte(1); i <= 22; i++ {
		ip := netip.AddrFrom4([4]byte{192, 168, 1, i})
		list = append(list, netip.PrefixFrom(ip, 24))
		allowed = append([]netip.Addr{ip}, allowed...)
	}
	bindings, err := Detect(func() ([]Interface, error) {
		return []Interface{{net.Interface{Name: "eth0", Flags: net.FlagUp}, list}}, nil
	}, allowed, true)
	if err != nil || len(bindings) != MaxCandidates || bindings[0].Prefix.Addr() != allowed[0] {
		t.Fatal("binding cap", err)
	}
	b := bindings[0]
	source := netip.AddrPortFrom(allowed[1], 42)
	if b.Allows(source) || !b.allowsSource(source.Addr()) {
		t.Fatal("mixed inbound and advertised port policy")
	}
}

func TestListenerAndDiscoveryRetryUntilCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, backoff := range []time.Duration{100 * time.Millisecond, time.Second} {
			started := time.Now()
			count := 0
			err := retryTransient(t.Context(), backoff, func() error {
				count++
				if count < 3 {
					return ErrOffline
				}
				return nil
			})
			if err != nil || count != 3 || time.Since(started) != backoff*2 {
				t.Fatal("transient failure ended worker", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- retryTransient(ctx, backoff, func() error { return ErrOffline }) }()
			synctest.Wait()
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
	})
}

func TestLANConsentSkipsDownLoopbackAndDuplicateAddresses(t *testing.T) {
	ip := netip.MustParsePrefix("192.168.2.15/24")
	list := func() ([]Interface, error) {
		return []Interface{
			{net.Interface{Name: "down"}, []netip.Prefix{ip}},
			{net.Interface{Name: "loop", Flags: net.FlagUp | net.FlagLoopback}, []netip.Prefix{ip}},
			{net.Interface{Name: "wifi", Flags: net.FlagUp}, []netip.Prefix{ip, ip, netip.MustParsePrefix("203.0.113.1/24")}},
		}, nil
	}
	grants, err := CurrentLAN(list)
	if err != nil || len(grants) != 1 || grants[0].Interface != "wifi" || grants[0].Prefix != ip.Masked() {
		t.Fatal("wrong approved networks", err)
	}
	bindings, err := Detect(list, nil, false, grants...)
	if err != nil || len(bindings) != 1 || bindings[0].NIC.Name != "wifi" {
		t.Fatal("wrong listener selection", err)
	}
}
