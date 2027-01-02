package service

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func TestLegacyStatusSameStream(t *testing.T) { testStatusTier(t, statusRC1) }

func testStatusTier(t *testing.T, tier statusTier) {
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	dial := func(ctx context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		b.s.net.run(func() {
			defer server.Close()
			done <- legacyStatusPeer(ctx, b.s.net, server, tier)
		})
		return client, nil
	}
	for range 2 {
		session, err := a.s.net.manager.Dial(ctx, b.id, []transport.Candidate{{Route: transport.LAN, Dial: dial}}, "")
		must(t, err)
		for range 2 {
			plan, err := a.PlanBatchUpdate(ctx, "per_device", []string{b.id})
			if err == nil && (len(plan.Devices) != 1 || plan.Devices[0].TargetVersion != "2.0.0") {
				err = errors.New("legacy batch plan failed")
			}
			if err != nil {
				select {
				case peerErr := <-done:
					t.Fatalf("peer: %v, caller: %v", peerErr, err)
				case <-ctx.Done():
					t.Fatal(err)
				}
			}
		}
		select {
		case err := <-done:
			must(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		a.s.net.manager.Drop(session)
	}
}

// Model older peers' strict status schemas and typed rejection on the wire.
// A second session must negotiate again, not inherit the first one's result.
func legacyStatusPeer(ctx context.Context, n *network, raw net.Conn, tier statusTier) error {
	s, err := n.manager.Accept(ctx, raw, transport.LAN)
	if err != nil {
		return err
	}
	defer n.manager.Drop(s)
	msg, err := connect.ReadMessage(s)
	if err != nil || msg.Method != connect.SessionHello {
		return errors.New("missing hello")
	}
	if _, err = msg.DecodeRequest(); err != nil {
		return err
	}
	h, err := n.hello(ctx)
	if err != nil {
		return err
	}
	write := func(method connect.Method) error {
		reply, err := message(method, h)
		if err != nil {
			return err
		}
		return connect.WriteMessage(s, reply)
	}
	if err = write(connect.SessionHello); err != nil {
		return err
	}
	for i := range int(tier) + 2 {
		msg, err := connect.ReadMessage(s)
		if err != nil || msg.Method != connect.StatusGet {
			return errors.New("missing status request")
		}
		if i < 2 || tier == statusRC2 {
			want := []string{connect.CapRoutesV1, connect.CapPresenceV1}
			if i == 0 {
				want = append(want, connect.CapInputV1)
			}
			var req connect.StatusGetRequest
			if connect.DecodeStrict(msg.Body, &req) != nil || !slices.Equal(req.Capabilities, want) {
				return errors.New("missing capability negotiation")
			}
		} else if string(msg.Body) != "{}" {
			return errors.New("repeated incompatible status request")
		}
		if i < int(tier) {
			err = connect.WriteJSON(s, connect.MaxControlFrame, connect.ErrorResponse{Version: connect.ProtocolVersion, Method: msg.Method, Code: connect.InvalidFrame})
		} else {
			err = write(connect.StatusGet)
			if err != nil {
				return err
			}
			plan, err := connect.ReadMessage(s)
			if err != nil || plan.Method != connect.UpdatePlan {
				return errors.New("missing update plan after legacy retry")
			}
			response, _, err := n.dispatch(ctx, s.Session, plan)
			if err != nil {
				return err
			}
			if err := connect.WriteMessage(s, response); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func TestDirectAddressPriorityAtCap(t *testing.T) {
	var listeners []*transport.Listener
	for _, raw := range []string{
		"fc03::1/64", "fd00::2/64", "fd07::3/64", "fd00::4/64",
		"fd00::5/64", "fd00::6/64", "fd00::7/64", "192.168.7.1/24",
		"10.7.0.1/24", "100.99.0.1/32",
	} {
		prefix := netip.MustParsePrefix(raw)
		route, err := transport.Classify(prefix.Addr())
		must(t, err)
		listeners = append(listeners, &transport.Listener{Binding: transport.Binding{Route: route, Prefix: prefix}})
	}
	want := append([]*transport.Listener{listeners[9], listeners[7], listeners[8]}, listeners[:5]...)
	if got := advertisedListeners(listeners); len(got) != connect.MaxDirectAddrs || !slices.Equal(got, want) {
		t.Fatal("listener cap lost Tailscale, IPv4 LAN or stable order")
	}
}

func TestStatusRoutePolicyAndConsent(t *testing.T) {
	a, b := joined(t, Config{AllowedLAN: []netip.Addr{testLAN(t)}, Clock: isolatedClock()}, connect.Follower)
	ctx := t.Context()
	n := a.s.net
	st := checkpoint(t, b)
	defer st.GroupKeys.Clear()
	auth := &crypto.Session{Peer: st.Device.Public(), KeyGen: st.Manifest.KeyGen}
	for _, caps := range [][]string{nil, {connect.CapPresenceV1}, {connect.CapRoutesV1}} {
		r, err := dispatch(t, a, auth, connect.StatusGet, connect.StatusGetRequest{Capabilities: caps})
		must(t, err)
		reply := r.(*connect.StatusGetResponse)
		if (len(reply.DirectAddrs) > 0) != slices.Contains(caps, connect.CapRoutesV1) || len(reply.OnlinePeers) > 0 {
			t.Fatal("unnegotiated response fields")
		}
		if caps == nil {
			data, err := connect.CanonicalJSON(reply)
			must(t, err)
			must(t, connect.DecodeStrict(data, &connect.SessionHelloRequest{}))
		}
	}
	// Use synthetic bindings to exercise both address families regardless
	// of which interfaces the test host has. No real dials are needed.
	routes := &network{Service: a.s, ctx: n.ctx, manager: n.manager, bindings: []transport.Binding{
		{Route: transport.LAN, Prefix: netip.MustParsePrefix("192.168.7.1/24")},
		{Route: transport.Tailscale, Prefix: netip.MustParsePrefix("100.64.1.1/32")},
		{Route: transport.Tailscale, Prefix: netip.MustParsePrefix("fd7a:115c:a1e0::1/128")},
	}}
	var prior []netip.AddrPort
	for i := range store.MaxPeerRoutes {
		prior = append(prior, netip.AddrPortFrom(netip.MustParseAddr("192.168.7.4"), uint16(2000+i)))
	}
	must(t, n.host.UpdatePeerRoutes(ctx, b.id, prior, time.Time{}))
	routes.learnDirect(ctx, auth, []string{"192.168.7.8:2345", "100.99.0.2:5555", "[fd7a:115c:a1e0::2]:8000", "192.168.8.9:4321", "100.100.100.200:1234", "192.168.7.8:2345", "192.168.7.9:80", "invalid"})
	p, err := n.host.Peer(ctx, b.id)
	must(t, err)
	want := []netip.AddrPort{netip.MustParseAddrPort("192.168.7.8:2345"), netip.MustParseAddrPort("100.99.0.2:5555"), netip.MustParseAddrPort("[fd7a:115c:a1e0::2]:8000")}
	want = append(want, prior[:store.MaxPeerRoutes-len(want)]...)
	if !slices.Equal(p.Routes, want) {
		t.Fatal("unexpected merged routes", p.Routes)
	}
}

func viewOf(v ConnectSnapshot, id string) PeerView {
	for _, peer := range v.Peers {
		if peer.DeviceID == id {
			return peer
		}
	}
	return PeerView{}
}

func TestRelayStarPresence(t *testing.T) {
	cfg := liveRelay(t)
	cfg.Clock = isolatedClock()
	cfg.StatusInterval = time.Minute
	cfg.Interfaces = func() ([]transport.Interface, error) { return nil, nil }
	devices := relayGroup(t, cfg, "third")
	a, b, c := devices[0], devices[1], devices[2]
	for _, d := range devices {
		d.enable(t, "relay")
		awaitRegistration(t, d.s.net)
	}
	for _, f := range []*device{b, c} {
		other := b
		if f == b {
			other = c
		}
		awaitView(t, f, func(v ConnectSnapshot) bool {
			p := viewOf(v, other.id)
			return viewOf(v, a.id).ActiveRoute == transport.Relay && p.Online && p.ActiveRoute == ""
		})
		if f.s.net.manager.Active(other.id) != nil || f.s.net.manager.Latency(other.id, transport.Relay) != 0 {
			t.Fatal("follower opened a lateral bridge")
		}
	}
	ctx := t.Context()
	primary := b.s.net.manager.Active(a.id)
	a.s.seenRevision(c.id, primary.KeyGen, 7)
	_, err := b.s.net.callPeer(ctx, a.id, primary, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	if p := viewOf(b.snapshot(t), c.id); !p.Online || p.SyncedRevision != 7 {
		t.Fatal("missing indirect revision")
	}
	_, err = c.Disable(ctx, false)
	must(t, err)
	awaitView(t, b, func(v ConnectSnapshot) bool {
		p := viewOf(v, c.id)
		return !p.Online && p.SyncedRevision == 0 && viewOf(v, a.id).Online
	})
	if b.s.net.manager.Active(a.id) != primary || b.s.net.manager.Active(c.id) != nil {
		t.Fatal("presence refresh changed the topology")
	}
}

func TestAppliedMailboxStatusPushback(t *testing.T) {
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.StatusInterval = time.Minute
	a, b := joined(t, cfg, connect.Follower)
	a.enable(t, "relay")
	b.enable(t, "relay")
	ctx := t.Context()
	linkRoute(t, ctx, a, b, transport.Relay)
	session := a.s.net.manager.Active(b.id)
	a.core.set(`{"doc":"immediate"}`)
	res, err := a.SyncNow(ctx, b.id)
	must(t, err)
	awaitView(t, b, func(v ConnectSnapshot) bool { return v.SyncRevision == res.Revision })
	b.core.check(t, `{"doc":"immediate"}`)
	received := make(chan struct{}, 1)
	a.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		if p := viewOf(v, b.id); p.Online && p.SyncedRevision == res.Revision {
			select {
			case received <- struct{}{}:
			default:
			}
		}
	})
	defer a.s.OnSnapshotChanged(nil)
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("no applied status within one second")
	}
	if a.s.net.manager.Active(b.id) != session {
		t.Fatal("redialed to acknowledge sync")
	}
}

func TestRelayHotToggle(t *testing.T) {
	cfg := liveRelay(t)
	cfg.Clock = isolatedClock()
	ip := testLAN(t)
	cfg.Interfaces = func() ([]transport.Interface, error) {
		return []transport.Interface{{NIC: net.Interface{Index: 1, Name: "test", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.PrefixFrom(ip, 24)}}}, nil
	}
	a, b := joined(t, cfg, connect.Follower)
	for _, d := range []*device{a, b} {
		d.enable(t, "relay")
		awaitRegistration(t, d.s.net)
	}
	awaitView(t, a, func(v ConnectSnapshot) bool { return viewOf(v, b.id).ActiveRoute == transport.Relay })
	n := a.s.net
	active, remote := n.manager.Active(b.id), b.s.net.manager.Active(a.id)
	if active == nil || remote == nil {
		t.Fatal("missing relay sessions")
	}
	streamDone := n.stream(active, nil).done
	ctx := t.Context()
	for i := range 6 {
		on := i%2 == 0
		refreshed := make(chan struct{})
		go func() { defer close(refreshed); n.refreshInterfaces() }()
		_, err := a.UpdateSettings(ctx, ConnectSettingsPatch{LAN: &on, Tailscale: &on, Discovery: &on})
		<-refreshed
		must(t, err)
		if on != (len(n.currentListeners()) == 1) || n != a.s.net || n.manager.Active(b.id) != active || b.s.net.manager.Active(a.id) != remote {
			t.Fatal("toggle replaced a session or failed to update listeners")
		}
		select {
		case <-streamDone:
			t.Fatal("relay stream closed")
		default:
		}
		_, err = n.callPeer(ctx, b.id, active, connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
	}
}

func TestRelayLearnsAndUpgradesDirect(t *testing.T) {
	testStatusUpgrade(t, transport.Relay)
}

func TestTailscaleLearnsAndUpgradesLAN(t *testing.T) {
	testStatusUpgrade(t, transport.Tailscale)
}

func testStatusUpgrade(t *testing.T, route transport.Route) {
	t.Helper()
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.AllowedLAN = []netip.Addr{testLAN(t)}
	var seconds atomic.Int64
	waiting := make(chan chan struct{})
	cfg.Clock.Now = func() time.Time { return time.Unix(1700000000+seconds.Load(), 0) }
	cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
		if d != transport.StableWindow/2 {
			<-ctx.Done()
			return ctx.Err()
		}
		step := make(chan struct{})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case waiting <- step:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-step:
			return nil
		}
	}
	a, b := joined(t, cfg, connect.Follower)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	workers := 2
	if route == transport.Relay {
		a.enable(t, "relay")
		b.enable(t, "relay")
		linkRoute(t, ctx, a, b, route)
	} else {
		workers = 1 // Only the outbound Tailscale stream may initiate an upgrade.
		_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(false)})
		must(t, err)
		linkRoute(t, ctx, a, b, route)
		n := a.s.net
		n.quickUpgrade(b.id, false)
		old := n.manager.Active(b.id)
		n.mu.Lock()
		probed := n.streams[old].probed
		n.mu.Unlock()
		if probed {
			t.Fatal("Tailscale started a burst without a fresh address")
		}
		_, err = b.UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(true)})
		must(t, err)
		_, err = n.callPeer(ctx, b.id, old, connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
	}
	for _, pair := range [][2]*device{{a, b}, {b, a}} {
		p, err := pair[0].s.host.Peer(ctx, pair[1].id)
		must(t, err)
		if !slices.Contains(p.Routes, pair[1].s.net.currentListeners()[0].Address()) {
			t.Fatal("did not learn authenticated listener")
		}
	}
	for range 2 {
		var steps []chan struct{}
		for range workers {
			select {
			case step := <-waiting:
				steps = append(steps, step)
			case <-ctx.Done():
				t.Fatal("missing prompt probe")
			}
		}
		if s := a.s.net.manager.Active(b.id); s == nil || s.Route != route {
			t.Fatal("upgrade before stable window")
		}
		seconds.Add(int64(transport.StableWindow / 2 / time.Second))
		for _, step := range steps {
			close(step)
		}
	}
	for _, d := range []*device{a, b} {
		awaitView(t, d, func(v ConnectSnapshot) bool { return v.Peers[0].ActiveRoute == transport.LAN })
	}
}

type localTestVault struct {
	testVault
	account string
}

func (v *localTestVault) UsingLocalFile(account string) bool { return account == v.account }

func TestLocalFileVaultSnapshot(t *testing.T) {
	dir := t.TempDir()
	vault := &localTestVault{account: store.VaultAccount(dir)}
	cfg := Config{Directory: dir, DeviceName: "local", Vault: vault, Clock: isolatedClock()}
	s := installation(t, cfg)
	before, err := s.snapshot(t.Context())
	must(t, err)
	if !before.LocalKeyFileFallback {
		t.Fatal("missing pre-open file backend")
	}
	other := installation(t, Config{Directory: t.TempDir(), DeviceName: "different", Vault: vault})
	unrelated, err := other.snapshot(t.Context())
	must(t, err)
	if unrelated.LocalKeyFileFallback {
		t.Fatal("reported another installation's file")
	}
	v, err := s.Bridge().Enable(t.Context(), "direct_only")
	must(t, err)
	if !v.LocalKeyFileFallback {
		t.Fatal("snapshot omitted the active file backend")
	}
	if newDevice(t, Config{}, "other").snapshot(t).LocalKeyFileFallback {
		t.Fatal("reported file storage for a non-file backend")
	}
}

func TestFirstEnablePreservesAllowedLAN(t *testing.T) {
	ip := testLAN(t)
	for _, mode := range []string{"relay", "direct_only"} {
		t.Run(mode, func(t *testing.T) {
			cfg := offlineRelayConfig(t, new(memoryBox))
			cfg.LANOnFirstDirect = true
			cfg.AllowedLAN = []netip.Addr{ip}
			cfg.Interfaces = func() ([]transport.Interface, error) {
				return []transport.Interface{
					{NIC: net.Interface{Index: 1, Name: "trusted", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.PrefixFrom(ip, 24)}},
					{NIC: net.Interface{Index: 2, Name: "unapproved", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.MustParsePrefix("fd00:abcd::1/64")}},
				}, nil
			}
			d := newDevice(t, cfg, "desktop")
			d.enable(t, mode)
			saved, err := d.s.host.LocalSettings(t.Context())
			must(t, err)
			if saved == nil || !saved.LAN || len(saved.ApprovedLAN) != 0 {
				t.Fatal("fixed LAN policy widened on initial setup")
			}
			n := d.s.net
			bindings, err := n.detect(n.currentOptions())
			must(t, err)
			if len(bindings) != 1 || bindings[0].Prefix.Addr() != ip {
				t.Fatal("unapproved interface enabled")
			}
		})
	}
}

func TestFirstRelayLANAndPartialListen(t *testing.T) {
	ip := testLAN(t)
	transient := netip.MustParseAddr("192.168.232.7")
	for _, mode := range []string{"relay", "direct_only"} {
		t.Run(mode, func(t *testing.T) {
			cfg := offlineRelayConfig(t, new(memoryBox))
			cfg.LANOnFirstDirect = true
			var scans atomic.Int32
			cfg.Interfaces = func() ([]transport.Interface, error) {
				nic := transport.Interface{NIC: net.Interface{Index: 1, Name: "lan", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.PrefixFrom(ip, 24)}}
				// The bridge disappears between Detect and the bind-time check.
				if scans.Add(1) <= 2 {
					return []transport.Interface{{NIC: net.Interface{Index: 2, Name: "bridge", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.PrefixFrom(transient, 24)}}, nic}, nil
				}
				return []transport.Interface{nic}, nil
			}
			d := newDevice(t, cfg, "desktop")
			d.enable(t, mode)
			opt, err := d.s.host.LocalSettings(t.Context())
			must(t, err)
			if opt == nil || !opt.LAN || len(opt.ApprovedLAN) != 2 {
				t.Fatal("first setup did not persist LAN grants")
			}
			if ls := d.s.net.currentListeners(); len(ls) != 1 || ls[0].Address().Addr() != ip || len(d.s.net.currentBindings()) != 1 {
				t.Fatal("failed interface disabled healthy listener or was advertised")
			}
			_, err = d.UpdateSettings(t.Context(), ConnectSettingsPatch{LAN: new(false)})
			must(t, err)
			d.enable(t, mode)
			if d.snapshot(t).Transports.LAN || len(d.s.net.directAddrs()) != 0 {
				t.Fatal("re-enable overwrote saved opt-out")
			}
		})
	}
}

func TestFirstRelayWithoutLAN(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"none", nil}, {"failed", transport.ErrOffline}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := offlineRelayConfig(t, new(memoryBox))
			cfg.Interfaces = func() ([]transport.Interface, error) { return nil, tc.err }
			cfg.Tailscale = true
			d := newDevice(t, cfg, "desktop")
			d.enable(t, "relay")
			if v := d.snapshot(t); v.Transports.LAN || !v.Transports.Relay || len(d.s.net.directAddrs()) != 0 {
				t.Fatal("unavailable LAN prevented relay-only startup")
			}
		})
	}
}

func TestReportedPresenceTrustAndExpiry(t *testing.T) {
	cfg := Config{Clock: isolatedClock(), StatusInterval: time.Minute}
	var seconds atomic.Int64
	cfg.Clock.Now = func() time.Time { return time.Unix(1700000000+seconds.Load(), 0) }
	devices := relayGroup(t, cfg, "third")
	a, b, c := devices[0], devices[1], devices[2]
	ctx := t.Context()
	linkMesh(t, ctx, b, a)
	active := b.s.net.manager.Active(a.id)
	state := checkpoint(t, b)
	defer state.GroupKeys.Clear()
	m := state.Manifest
	// Isolate the cache under test from the live stream's topology events.
	n := &network{Service: b.s, ctx: ctx, manager: b.s.net.manager, presence: make(map[string]map[string]peerPresence)}
	reply := &connect.StatusGetResponse{SessionHelloRequest: connect.SessionHelloRequest{KeyGen: m.KeyGen}, OnlinePeers: []connect.PeerPresence{{DeviceID: c.id, SyncRevision: 5}}}
	n.receiveStatus(ctx, active, reply, n.inputs.sequence.Add(1))
	if n.reportedPresence(m)[c.id] != 5 {
		t.Fatal("missing current report")
	}
	seconds.Add(151)
	if len(n.reportedPresence(m)) != 0 || len(n.presence) != 0 {
		t.Fatal("retained expired report")
	}
	n.receiveStatus(ctx, active, reply, n.inputs.sequence.Add(1))
	demoted := m
	demoted.Members = slices.Clone(m.Members)
	for i := range demoted.Members {
		if demoted.Members[i].DeviceID == a.id {
			demoted.Members[i].Role = connect.Follower
		}
	}
	if len(n.reportedPresence(demoted)) != 0 || len(n.presence) != 0 {
		t.Fatal("trusted demoted primary")
	}
	n.receiveStatus(ctx, active, reply, n.inputs.sequence.Add(1))
	next := m
	next.KeyGen++
	if len(n.reportedPresence(next)) != 0 || len(n.presence) != 0 {
		t.Fatal("retained old generation")
	}
	n.receiveStatus(ctx, active, reply, n.inputs.sequence.Add(1))
	n.manager.Drop(active)
	if len(n.reportedPresence(m)) != 0 || len(n.presence) != 0 {
		t.Fatal("trusted disconnected primary")
	}
}

func TestDirectHandshakeCannotOutliveListener(t *testing.T) {
	ip := testLAN(t)
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.Interfaces = func() ([]transport.Interface, error) {
		return []transport.Interface{{NIC: net.Interface{Index: 1, Name: "lan", Flags: net.FlagUp}, Prefixes: []netip.Prefix{netip.PrefixFrom(ip, 24)}}}, nil
	}
	a, b := joined(t, cfg, connect.Follower)
	a.enable(t, "relay")
	b.enable(t, "relay")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	linkRoute(t, ctx, a, b, transport.Relay)
	n := b.s.net
	relay := n.manager.Active(a.id)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	setLAN := func(on bool) {
		t.Helper()
		_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LAN: &on})
		must(t, err)
	}
	for _, reopen := range []bool{false, true} {
		setLAN(true)
		l := n.currentListeners()[0]
		raw, err := l.Binding.Dial(ctx, l.Address())
		must(t, err)
		// Authentication has completed. The server is waiting for the
		// first application frame before it can promote this connection.
		s, err := crypto.DialGroup(ctx, raw, st.Device, b.id, st.GroupKey, st.Manifest.Admit)
		must(t, err)
		defer raw.Close()
		setLAN(false)
		if reopen {
			setLAN(true)
		}
		msg, err := message(connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
		must(t, s.SetDeadline(time.Now().Add(transport.AttemptTimeout)))
		if err = connect.WriteMessage(s, msg); err == nil {
			_, err = connect.ReadFrame(s, connect.MaxControlFrame)
		}
		var timeout net.Error
		if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
			t.Fatalf("retired listener did not reject the first frame (reopened=%v): %v", reopen, err)
		}
		if active := n.manager.Active(a.id); active != relay || !relay.Healthy() {
			t.Fatal("stale handshake displaced the healthy relay")
		}
	}
}

func TestPreferenceChangeDuringLANProbe(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prefer     transport.Route
		quick      bool
		beforeDrop bool
	}{
		{"quick", transport.Tailscale, true, false},
		{"periodic", transport.Tailscale, false, false},
		{"periodic relay", transport.Relay, false, false},
		{"periodic relay before drop", transport.Relay, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ip := testLAN(t)
			var elapsed atomic.Int64
			var hold atomic.Bool
			var scans atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			// Pause in the dialer's interface check, after ProbeRoute has
			// accepted the third attempt but before authentication completes.
			cfg := Config{AllowedLAN: []netip.Addr{ip}, Interfaces: func() ([]transport.Interface, error) {
				scans.Add(1)
				if hold.CompareAndSwap(true, false) {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return []transport.Interface{{NIC: net.Interface{Index: 1, Name: "lan", Flags: net.FlagUp},
					Prefixes: []netip.Prefix{netip.PrefixFrom(ip, 24)}}}, nil
			}}
			waiting, next := make(chan context.Context, 1), make(chan struct{})
			cfg.Clock.Now = func() time.Time { return time.Unix(1700000000+elapsed.Load(), 0) }
			cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
				if d != transport.StableWindow/2 {
					return isolatedClock().Wait(ctx, d)
				}
				select {
				case waiting <- ctx:
				case <-ctx.Done():
					return ctx.Err()
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-next:
					return nil
				}
			}
			a, b := joined(t, cfg, connect.Follower)
			linkRoute(t, ctx, a, b, transport.Tailscale)
			n := a.s.net
			tail := n.manager.Active(b.id)
			var burst context.Context
			select {
			case burst = <-waiting: // First successful probe.
			case <-ctx.Done():
				t.Fatal("quick probe did not start")
			}
			state := checkpoint(t, a)
			defer state.GroupKeys.Clear()
			elapsed.Store(15)
			if _, promoted := n.probeDirect(ctx, state, b.id); promoted {
				t.Fatal("early promotion")
			}
			elapsed.Store(30)
			hold.Store(true)
			done := make(chan bool, 1)
			if tc.quick {
				close(next)
			} else {
				n.run(func() {
					_, promoted := n.probeDirect(ctx, state, b.id)
					done <- promoted
				})
			}
			select {
			case <-entered:
			case promoted := <-done:
				t.Fatal("probe ended before dialing", promoted)
			case <-ctx.Done():
				t.Fatal("third LAN probe did not start")
			}
			if tc.beforeDrop {
				// Reproduce the window between publishing the preference and
				// dropping the old stream. A changed epoch would mask a bad guard.
				n.Service.mu.Lock()
				p := n.peers[b.id]
				p.PreferredRoute = string(tc.prefer)
				n.peers[b.id] = p
				n.Service.mu.Unlock()
			} else {
				_, err := a.SetDeviceRoutePreference(ctx, b.id, string(tc.prefer))
				must(t, err)
				if burst.Err() == nil {
					t.Fatal("preference change left the quick probe running")
				}
				if tc.prefer == transport.Relay && tail.Healthy() {
					t.Fatal("selecting relay left Tailscale active")
				}
			}
			close(release)
			if !tc.quick {
				select {
				case promoted := <-done:
					if promoted {
						t.Fatal("periodic probe ignored the new preference")
					}
				case <-ctx.Done():
					t.Fatal("periodic probe did not finish")
				}
			}
			if tc.beforeDrop {
				before := scans.Load()
				if _, promoted := n.probeDirect(ctx, state, b.id); promoted || scans.Load() != before {
					t.Fatal("probed LAN with an explicit relay preference")
				}
			} else if tc.prefer == transport.Relay {
				// After the old stream is dropped, the wake worker may start a
				// separate fallback dial. Only the probe's result matters here.
				return
			}
			unlock, err := n.lockCall(ctx, b.id)
			must(t, err)
			defer unlock()
			if n.manager.Active(b.id) != tail || !tail.Healthy() || tail.Route != transport.Tailscale {
				t.Fatal("in-flight probe displaced the Tailscale stream")
			}
		})
	}
}

func TestUpgradeWaitsForOutboundRPC(t *testing.T) {
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.AllowedLAN = []netip.Addr{testLAN(t)}
	var elapsed atomic.Int64
	first := make(chan struct{}, 2)
	cfg.Clock.Now = func() time.Time { return time.Unix(1700000000+elapsed.Load(), 0) }
	cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
		if d == transport.StableWindow/2 {
			select {
			case first <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	a, b := joined(t, cfg, connect.Follower)
	a.enable(t, "relay")
	b.s.Close()
	core := &stalledStatus{testSync: b.core, entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(core.release) })
	defer release()
	b.s.cfg.Sync = core
	restart(t, b, "relay")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	linkRoute(t, ctx, a, b, transport.Relay)
	// Both quick workers have completed their first probes and are parked.
	for range 2 {
		select {
		case <-first:
		case <-ctx.Done():
			t.Fatal("quick probe did not start")
		}
	}
	n := a.s.net
	relay := n.manager.Active(b.id)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	elapsed.Store(15)
	if _, promoted := n.probeDirect(ctx, state, b.id); promoted {
		t.Fatal("early promotion")
	}
	elapsed.Store(30)
	core.stall.Store(true)
	done := make(chan error, 1)
	n.run(func() {
		_, err := n.callPeer(ctx, b.id, relay, connect.StatusGet, connect.StatusGetRequest{})
		done <- err
	})
	select {
	case <-core.entered:
	case err := <-done:
		t.Fatalf("expected a pending relay RPC, got %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// An upgrade whose call-slot wait expires must leave both epochs
	// untouched. A third successful probe is now eligible for promotion.
	wait, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_, promoted := n.probeDirect(wait, state, b.id)
	if promoted || wait.Err() != context.DeadlineExceeded || n.manager.Active(b.id) != relay || !relay.Healthy() {
		t.Fatal("a waiting upgrade retired the busy relay")
	}
	release()
	select {
	case err := <-done:
		must(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	reply, promoted := n.probeDirect(ctx, state, b.id)
	if !promoted || reply == nil {
		t.Fatal("stable route did not complete its first RPC")
	}
	for _, s := range []*transport.Session{n.manager.Active(b.id), b.s.net.manager.Active(a.id)} {
		if s == nil || s.Route != transport.LAN || !s.Healthy() {
			t.Fatal("direct status did not activate both ends")
		}
	}
}
