package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// Exercise the real group handshake and framed RPCs without relying on
// multicast or a particular NIC being available on the build machine.
func linkMesh(t *testing.T, ctx context.Context, client, server *device) {
	t.Helper()
	linkRoute(t, ctx, client, server, transport.LAN)
}

type meteredConn struct {
	net.Conn
	written    atomic.Int64
	failWrites atomic.Bool
	holdWrite  <-chan struct{}
}

func (c *meteredConn) Write(p []byte) (int, error) {
	if c.failWrites.Load() {
		return 0, net.ErrClosed
	}
	// Record bytes before writing so synchronous net.Pipe() establishes a
	// happens-before edge before the peer reads the frame and inspects written.
	c.written.Add(int64(len(p)))
	n, err := c.Conn.Write(p)
	if n != len(p) {
		c.written.Add(int64(n - len(p)))
	}
	if c.holdWrite != nil {
		<-c.holdWrite
	}
	return n, err
}

func linkRoute(t *testing.T, ctx context.Context, client, server *device, route transport.Route) *meteredConn {
	t.Helper()
	remote := server.s.net
	var wire *meteredConn
	candidate := transport.Candidate{Route: route, Dial: func(context.Context) (net.Conn, error) {
		local, peer := net.Pipe()
		remote.run(func() { remote.serve(peer, route) })
		wire = &meteredConn{Conn: local}
		return wire, nil
	}}
	_, err := client.s.net.manager.Dial(ctx, server.id, []transport.Candidate{candidate}, "")
	must(t, err)
	_, err = client.s.net.call(ctx, server.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	wire.written.Store(0)
	return wire
}

func TestMulticastDoesNotCrossDialMembers(t *testing.T) {
	ip := testLAN(t)
	devices := relayGroup(t, Config{AllowedLAN: []netip.Addr{ip}, Clock: isolatedClock()}, "third")
	a, b, c := devices[0], devices[1], devices[2]
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := c.UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(false)})
	must(t, err)
	c.enable(t, "direct_only")
	n := a.s.net
	addr := b.s.net.currentListeners()[0].Address()
	n.discovered(addr)
	_, err = n.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	linkRoute(t, ctx, a, c, transport.Tailscale)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	lan, tail := n.manager.Active(b.id), n.manager.Active(c.id)
	if directRemote(lan) != addr || lan.Route != transport.LAN || tail == nil || !tail.Outbound || tail.Route != transport.Tailscale {
		t.Fatal("expected a LAN connection to B and outbound Tailscale to C")
	}
	checkCandidates := func(want int) {
		t.Helper()
		list, err := n.candidates(ctx, st, c.id, false)
		must(t, err)
		if len(list) != want {
			t.Fatalf("got %d candidates for C, want %d", len(list), want)
		}
	}
	// Even without the persisted listener, B's live socket owns the beacon.
	must(t, n.host.UpdatePeerRoutes(ctx, b.id, nil, time.Time{}))
	for range 2 {
		n.discovered(addr)
		checkCandidates(0)
		n.probeDirect(ctx, st, c.id)
	}
	list, err := n.candidates(ctx, st, b.id, false)
	must(t, err)
	if len(list) != 1 {
		t.Fatal("missing listener for B")
	}
	list[0].OnWrongPeer()
	n.remember(lan)
	list[0].OnWrongPeer() // A delayed result from before the successful dial.
	n.mu.Lock()
	_, blocked := n.wrongPeers[wrongPeerKey{addr, b.id}]
	n.mu.Unlock()
	if blocked {
		t.Fatal("successful direct connection did not clear the mismatch")
	}

	// An unadvertised second listener is still anonymous. Wait for its
	// server-side decision before inspecting the activity log.
	extra, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	must(t, err)
	defer extra.Close()
	alias := extra.Addr().(*net.TCPAddr).AddrPort()
	n.discovered(alias)
	checkCandidates(1)
	done := make(chan error, 1)
	remote := b.s.net
	remote.run(func() {
		conn, err := extra.Accept()
		if err == nil {
			remote.serve(conn, transport.LAN)
		}
		done <- err
	})
	n.probeDirect(ctx, st, c.id)
	select {
	case err := <-done:
		must(t, err)
	case <-ctx.Done():
		t.Fatal("missing probe of the anonymous listener")
	}
	n.discovered(alias)
	checkCandidates(0)
	// A stale saved route must not reintroduce the mismatch either.
	must(t, n.host.UpdatePeerRoutes(ctx, c.id, []netip.AddrPort{alias}, time.Time{}))
	n.probeDirect(ctx, st, c.id)
	checkCandidates(0)
	if n.manager.Active(b.id) != lan || n.manager.Active(c.id) != tail {
		t.Fatal("probe displaced a live connection")
	}
	for _, event := range b.snapshot(t).Activities {
		if event.Kind == store.SessionRejected {
			t.Fatal("wrong-peer probe recorded as a rejected connection")
		}
	}
}

func TestMulticastRediscoversReassignedListener(t *testing.T) {
	ip := testLAN(t)
	devices := relayGroup(t, Config{AllowedLAN: []netip.Addr{ip}, Clock: isolatedClock()}, "third")
	a, b, c := devices[0], devices[1], devices[2]
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// A pipe has no TCP remote address. Only B's authenticated status
	// advertisement can identify the owner of this listener.
	linkMesh(t, ctx, a, b)
	n := a.s.net
	addr := b.s.net.currentListeners()[0].Address()
	n.discovered(addr)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	list, err := n.candidates(ctx, state, c.id, false)
	must(t, err)
	if len(list) != 0 {
		t.Fatal("active B's listener offered to C")
	}
	// Prevent a reverse reconnect while taking B offline.
	unlock, err := b.s.net.lockCall(ctx, a.id)
	must(t, err)
	defer unlock()
	s := n.manager.Active(b.id)
	done := n.stream(s, nil).done
	n.manager.Drop(s)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("B's stream did not retire")
	}
	b.s.Close()
	p, err := n.host.Peer(ctx, b.id)
	must(t, err)
	if len(p.Routes) != 1 || p.Routes[0] != addr {
		t.Fatal("missing B's saved listener")
	}
	c.s.cfg.Port = addr.Port()
	c.enable(t, "direct_only")
	if c.s.net.currentListeners()[0].Address() != addr {
		t.Fatal("C did not reuse B's address")
	}
	n.discovered(addr)
	_, err = n.call(ctx, c.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	if active := n.manager.Active(c.id); directRemote(active) != addr || !active.Healthy() {
		t.Fatal("C was not reachable through B's former listener")
	}
}

func TestWrongPeerCacheBoundsAndExpiry(t *testing.T) {
	now := time.Now()
	n := &network{Service: &Service{cfg: Config{Clock: transport.Clock{Now: func() time.Time { return now }}}}}
	ip := netip.MustParseAddr("192.168.7.2")
	first := wrongPeerKey{netip.AddrPortFrom(ip, 2000), "peer"}
	n.recordWrongPeer(0, first)
	now = now.Add(time.Second)
	for i := range maxWrongPeers {
		n.recordWrongPeer(0, wrongPeerKey{netip.AddrPortFrom(ip, uint16(3000+i)), "peer"})
	}
	last := wrongPeerKey{netip.AddrPortFrom(ip, 3000), "peer"}
	if _, exists := n.wrongPeers[first]; exists || len(n.wrongPeers) != maxWrongPeers ||
		!n.wrongPeers[last].Equal(now.Add(10*time.Minute)) {
		t.Fatal("wrong-peer cache failed to evict the earliest expiry or retain the ten-minute TTL")
	}
	now = now.Add(10 * time.Minute)
	n.recordWrongPeer(0, first)
	if len(n.wrongPeers) != 1 {
		t.Fatal("expired mismatches were retained")
	}
}

func TestRejectedGroupSessionsAreRecorded(t *testing.T) {
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	outsider := newDevice(t, Config{}, "unknown")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	member, unknown := checkpoint(t, b), checkpoint(t, outsider)
	defer member.GroupKeys.Clear()
	defer unknown.GroupKeys.Clear()
	rejected := func(client crypto.Device, key crypto.GroupSyncKey) {
		t.Helper()
		_, err := a.ClearActivities(ctx)
		must(t, err)
		left, right := net.Pipe()
		defer right.Close()
		done := make(chan struct{})
		n := a.s.net
		n.run(func() { defer close(done); n.serve(left, transport.LAN) })
		_, err = crypto.DialGroup(ctx, right, client, a.id, key, member.Manifest.Admit)
		if err == nil || errors.Is(err, crypto.ErrWrongPeer) {
			t.Fatal("unexpected group dial result", err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("rejection did not finish")
		}
		checkActivities(t, a, store.SessionRejected)
	}
	rejected(member.Device, crypto.NewGroupSyncKey())
	rejected(unknown.Device, member.GroupKey)
	_, err := a.s.host.Remove(ctx, b.id)
	must(t, err)
	current := checkpoint(t, a)
	defer current.GroupKeys.Clear()
	rejected(member.Device, member.GroupKey)
	rejected(member.Device, current.GroupKey)
}

func TestDirectKeepAlive(t *testing.T) {
	fast := Config{StatusInterval: 10 * time.Second}
	fast.setTimingDefaults()
	if fast.DirectKeepAlive != fast.StatusInterval {
		t.Fatal("direct keepalive exceeded the shorter status interval")
	}

	for _, tc := range []struct {
		name         string
		route        transport.Route
		silentDialer bool
		interval     time.Duration
	}{
		{"LAN", transport.LAN, false, 25 * time.Second},
		{"older Tailscale dialer", transport.Tailscale, true, 45 * time.Second},
		{"relay", transport.Relay, false, 60 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Isolate direct traffic from the periodic monitor. Virtual
				// time also drives net.Pipe's real stream read deadlines.
				cfg := Config{}
				if tc.route != transport.Relay {
					cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
						if d == monitorInterval {
							return isolatedClock().Wait(ctx, d)
						}
						return transport.Wait(ctx, d)
					}
				}
				a, b := joined(t, cfg, connect.Follower)
				if tc.silentDialer {
					a.s.Close()
					a.s.cfg.Clock = isolatedClock()
					restart(t, a, "direct_only")
				}
				if tc.route == transport.Relay {
					a.s.net.manager.SetRelay(true)
					b.s.net.manager.SetRelay(true)
				}
				wire := linkRoute(t, t.Context(), a, b, tc.route)
				synctest.Wait()
				original := a.s.net.manager.Active(b.id)
				start := time.Now()
				for range 4 {
					wire.written.Store(0)
					<-time.After(tc.interval - time.Nanosecond)
					synctest.Wait()
					if wire.written.Load() != 0 {
						t.Fatal("premature traffic", time.Since(start))
					}
					<-time.After(time.Nanosecond)
					synctest.Wait()
					if wire.written.Load() == 0 || a.s.net.manager.Active(b.id) != original || !original.Healthy() {
						t.Fatal("missed keepalive or replaced session", time.Since(start))
					}
					if tc.route != transport.Relay {
						sender, silent := a, b
						if tc.silentDialer {
							sender, silent = b, a
						}
						if !sender.snapshot(t).Peers[0].LastSeenAt.Equal(time.Now()) || !silent.snapshot(t).Peers[0].LastSeenAt.Equal(start) {
							t.Fatal("wrong endpoint sent a direct status request")
						}
					}
				}
			})
		})
	}
}

func TestDirectKeepAliveRearmsAfterTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := joined(t, Config{DirectKeepAlive: 10 * time.Second}, connect.Follower)
		wire := linkRoute(t, t.Context(), a, b, transport.LAN)
		synctest.Wait()
		<-time.After(7 * time.Second)
		b.s.net.pinnedStatus(b.s.net.manager.Active(a.id))
		synctest.Wait()
		wire.written.Store(0)
		<-time.After(9 * time.Second)
		synctest.Wait()
		if wire.written.Load() != 0 {
			t.Fatal("recent traffic did not suppress keepalive")
		}
		<-time.After(time.Second)
		synctest.Wait()
		if wire.written.Load() == 0 {
			t.Fatal("waited an extra interval after traffic")
		}
	})
}

func TestTailscaleQuickUpgradeRespectsCooldownAndPreference(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var scans atomic.Int32
		cfg := Config{Clock: isolatedClock(), Interfaces: func() ([]transport.Interface, error) {
			scans.Add(1) // Every direct dial rechecks that the binding is present.
			return nil, nil
		}}
		cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
			if d == transport.StableWindow/2 {
				return transport.Wait(ctx, d)
			}
			return isolatedClock().Wait(ctx, d)
		}
		a, b := joined(t, cfg, connect.Follower)
		n := a.s.net
		linkMesh(t, ctx, a, b)
		synctest.Wait()
		n.manager.Failed(n.manager.Active(b.id))
		synctest.Wait()
		linkRoute(t, ctx, a, b, transport.Tailscale)
		synctest.Wait()
		tail := n.manager.Active(b.id)
		n.mu.Lock()
		n.options.LAN = true
		n.bindings = []transport.Binding{{Route: transport.LAN, Prefix: netip.MustParsePrefix("192.168.7.1/24")}}
		n.mu.Unlock()
		scans.Store(0)
		checkBurst := func(addr string) {
			t.Helper()
			n.learnDirect(ctx, tail.Session, []string{addr})
			synctest.Wait()
			<-time.After(transport.StableWindow)
			synctest.Wait()
			if scans.Load() != 0 || n.manager.Active(b.id) != tail {
				t.Fatal("quick upgrade bypassed cooldown or preferred route")
			}
		}
		checkBurst("192.168.7.2:2345")
		state := checkpoint(t, a)
		defer state.GroupKeys.Clear()
		list, err := n.candidates(ctx, state, b.id, false)
		must(t, err)
		if len(list) != 1 {
			t.Fatal("missing direct candidate before preference change")
		}
		late := list[0].OnWrongPeer
		late()
		_, err = a.SetDeviceRoutePreference(ctx, b.id, string(transport.Tailscale))
		must(t, err)
		late()
		checkBurst("192.168.7.2:3456")
		if len(n.wrongPeers) != 0 {
			t.Fatal("explicit preference did not reset the mismatch")
		}
		_, err = a.SetDeviceRoutePreference(ctx, b.id, "auto")
		must(t, err)
		synctest.Wait()
		if scans.Load() == 0 {
			t.Fatal("LAN remained blocked after restoring automatic routing")
		}
	})
}

func TestDirectStatusTimeoutBlocksQuickUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		b.s.Close()
		core := &stalledStatus{testSync: b.core, entered: make(chan struct{}), release: make(chan struct{})}
		b.s.cfg.Sync = core
		restart(t, b, "direct_only")
		n, remote := a.s.net, b.s.net
		linkMesh(t, ctx, a, b)
		synctest.Wait()
		direct := n.manager.Active(b.id)
		core.stall.Store(true)
		start := time.Now()
		n.pinnedStatus(direct)
		close(core.release)
		synctest.Wait()
		if time.Since(start) != statusTimeout || n.manager.Active(b.id) != nil {
			t.Fatal("stalled direct status did not expire at its RPC deadline")
		}
		n.manager.SetRelay(true)
		remote.manager.SetRelay(true)
		linkRoute(t, ctx, a, b, transport.Relay)
		relay := n.manager.Active(b.id)
		var dials atomic.Int32
		lan := transport.Candidate{Route: transport.LAN, Dial: func(context.Context) (net.Conn, error) {
			dials.Add(1)
			local, peer := net.Pipe()
			remote.run(func() { remote.serve(peer, transport.LAN) })
			return local, nil
		}}
		// Repeat the quick-upgrade burst with a working fresh handshake.
		for i := range 3 {
			if i != 0 {
				<-time.After(transport.StableWindow / 2)
			}
			if n.manager.Probe(ctx, b.id, lan) || n.manager.Active(b.id) != relay || dials.Load() != 0 {
				t.Fatal("direct route re-entered the quick-upgrade race")
			}
		}
		_, err := a.SetDeviceRoutePreference(ctx, b.id, "auto")
		must(t, err)
		n.manager.Probe(ctx, b.id, lan)
		if dials.Load() != 1 {
			t.Fatal("explicit preference did not reset the cooldown")
		}
	})
}

// A single probe on the fallback session tests the real admission guard
// without exposing transport internals or waiting out a cooldown.
func checkDirectCooldown(t *testing.T, a, b *device, want bool) {
	t.Helper()
	ctx := t.Context()
	n := a.s.net
	if n.manager.Active(b.id) != nil {
		t.Fatal("old direct session still active")
	}
	n.manager.SetRelay(true)
	b.s.net.manager.SetRelay(true)
	linkRoute(t, ctx, a, b, transport.Relay)
	checkLANProbe(t, n, b.id, want)
}

func checkLANProbe(t *testing.T, n *network, id string, wantCooldown bool) {
	t.Helper()
	var dialed atomic.Bool
	n.manager.Probe(t.Context(), id, transport.Candidate{Route: transport.LAN, Dial: func(context.Context) (net.Conn, error) {
		dialed.Store(true)
		return nil, transport.ErrOffline
	}})
	if dialed.Load() == wantCooldown {
		t.Fatalf("direct probe attempted = %t, want cooldown = %t", dialed.Load(), wantCooldown)
	}
}

func TestDirectRekeyAckThenEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		linkMesh(t, ctx, a, b)
		synctest.Wait()
		n := a.s.net
		direct := n.manager.Active(b.id)
		beacon, err := n.host.Rekey(ctx)
		must(t, err)
		// As in sendRekey, retain the old epoch to receive the final ACK.
		// Leave local invalidation until after the peer closes the stream.
		if !direct.Begin() {
			t.Fatal("could not reserve retiring epoch")
		}
		reply, err := n.stream(direct, nil).call(ctx, connect.GroupRekey, beacon)
		direct.End()
		must(t, err)
		if reply.(*connect.GroupRekeyResponse).Generation != beacon.Manifest.Generation {
			t.Fatal("missing rekey acknowledgement")
		}
		synctest.Wait()
		checkDirectCooldown(t, a, b, false)
	})
}

func TestDirectGroupLeaveAckThenEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		// The follower accepts the leave without rotating the group key.
		wire := linkRoute(t, ctx, b, a, transport.LAN)
		synctest.Wait()
		n := b.s.net
		s := n.manager.Active(a.id)
		// Deliver the ACK bytes but hold Write until the reader has
		// processed EOF. The responder cannot win the retirement race.
		wire.holdWrite = n.stream(s, nil).done
		peer := a.s.net.manager.Active(b.id)
		reply, err := a.s.net.callPeer(ctx, b.id, peer, connect.GroupLeave, connect.GroupLeaveRequest{})
		must(t, err)
		a.s.net.manager.Drop(peer)
		synctest.Wait()
		if !reply.(*connect.GroupLeaveResponse).Accepted || s.ShouldReconnect() {
			t.Fatal("accepted departure scheduled a reconnect")
		}
		checkDirectCooldown(t, b, a, false)
	})
}

func TestDirectStaleGenerationThenEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
		linkMesh(t, ctx, a, b)
		synctest.Wait()
		beacon, err := b.s.host.Rekey(ctx)
		must(t, err)
		n := a.s.net
		// Call directly so the reader must retire the stale session even
		// before callPeerLocked can inspect the response.
		_, err = n.stream(n.manager.Active(b.id), nil).call(ctx, connect.StatusGet, connect.StatusGetRequest{})
		if err != connect.StaleGeneration {
			t.Fatalf("expected stale generation, got %v", err)
		}
		synctest.Wait()
		must(t, a.s.host.ApplyRekey(ctx, beacon))
		checkDirectCooldown(t, a, b, false)
		checkLANProbe(t, b.s.net, a.id, false)
	})
}

func TestDirectRPCCancellationAndDeadline(t *testing.T) {
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
				b.s.Close()
				core := &stalledStatus{testSync: b.core, entered: make(chan struct{}), release: make(chan struct{})}
				b.s.cfg.Sync = core
				restart(t, b, "direct_only")
				linkMesh(t, ctx, a, b)
				synctest.Wait()
				n := a.s.net
				direct := n.manager.Active(b.id)
				core.stall.Store(true)
				rpc, cancel := context.WithTimeout(ctx, statusTimeout)
				defer cancel()
				result := make(chan error, 1)
				go func() {
					_, err := n.callPeer(rpc, b.id, direct, connect.StatusGet, connect.StatusGetRequest{})
					result <- err
				}()
				select {
				case <-core.entered:
				case err := <-result:
					t.Fatal("call returned before the stall", err)
				}
				if want == context.Canceled {
					cancel()
				}
				err := <-result
				close(core.release)
				if !errors.Is(err, want) {
					t.Fatalf("call returned %v, want %v", err, want)
				}
				synctest.Wait()
				checkDirectCooldown(t, a, b, want == context.DeadlineExceeded)
			})
		})
	}
}

func TestDirectResponderWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		wire := linkRoute(t, t.Context(), a, b, transport.LAN)
		synctest.Wait()
		wire.failWrites.Store(true)
		b.s.net.pinnedStatus(b.s.net.manager.Active(a.id))
		synctest.Wait()
		checkDirectCooldown(t, a, b, true)
	})
}

// Count fallback dials at proxy selection, without opening a socket.
func countFallbackDials(t *testing.T, n *network) *atomic.Int32 {
	t.Helper()
	var attempts atomic.Int32
	tunnel, err := relayclient.NewTunnelClient("wss://relay.invalid", relayclient.WithProxy(func(*http.Request) (*url.URL, error) {
		attempts.Add(1)
		return nil, transport.ErrOffline
	}))
	must(t, err)
	n.tunnel = tunnel
	n.manager.SetRelay(true)
	return &attempts
}

func TestDirectFallbackRequiresStatusToRearm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		linkMesh(t, ctx, a, b)
		synctest.Wait()
		n, remote := a.s.net, b.s.net
		direct := n.manager.Active(b.id)
		n.manager.Failed(direct)
		synctest.Wait()
		if !direct.ShouldReconnect() {
			t.Fatal("missing first fallback")
		}

		// Supply the fallback over a pipe. Complete the real handshake and
		// hello, then withhold the status response past the RPC deadline.
		attempts := countFallbackDials(t, n)
		remote.manager.SetRelay(true)
		client, server := net.Pipe()
		accepted := make(chan *transport.Session, 1)
		remote.run(func() {
			peer, err := remote.manager.Accept(ctx, server, transport.Relay)
			if err != nil {
				t.Error(err)
			}
			accepted <- peer
		})
		fallback, err := n.manager.Dial(ctx, b.id, []transport.Candidate{{
			Route: transport.Relay, Dial: func(context.Context) (net.Conn, error) { return client, nil },
		}}, "")
		must(t, err)
		peer := <-accepted
		if peer == nil {
			t.Fatal("fallback handshake failed")
		}
		defer remote.manager.Drop(peer)
		n.run(func() { n.pinnedStatus(fallback) })
		hello, err := connect.ReadMessage(peer)
		must(t, err)
		if hello.Method != connect.SessionHello {
			t.Fatal("missing hello")
		}
		reply, _, err := remote.dispatch(ctx, peer.Session, hello)
		must(t, err)
		must(t, connect.WriteMessage(peer, reply))
		request, err := connect.ReadMessage(peer)
		must(t, err)
		if request.Method != connect.StatusGet || !fallback.Healthy() {
			t.Fatal("expected a healthy fallback waiting on status")
		}
		<-time.After(statusTimeout)
		synctest.Wait()
		if n.manager.Active(b.id) != nil || fallback.ShouldReconnect() || attempts.Load() != 0 {
			t.Fatal("hello alone allowed a second immediate fallback")
		}
		<-time.After(3 * statusTimeout)
		synctest.Wait()
		if attempts.Load() != 0 {
			t.Fatal("reconnected before the monitor tick")
		}

		// A later successful poll restores one immediate fallback.
		linkRoute(t, ctx, a, b, transport.Relay)
		synctest.Wait()
		n.manager.Failed(n.manager.Active(b.id))
		synctest.Wait()
		if attempts.Load() != 1 {
			t.Fatal("successful status did not re-arm fallback", attempts.Load())
		}
	})
}

func TestDirectStatusWorkerWakesFallbackOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		b.s.Close()
		core := &stalledStatus{testSync: b.core, entered: make(chan struct{}), release: make(chan struct{})}
		b.s.cfg.Sync = core
		restart(t, b, "direct_only")
		linkMesh(t, t.Context(), a, b)
		synctest.Wait()
		n := a.s.net
		attempts := countFallbackDials(t, n)
		core.stall.Store(true)
		n.wakePeer(b.id)
		synctest.Wait()
		<-time.After(statusTimeout)
		synctest.Wait()
		close(core.release)
		if attempts.Load() != 1 {
			t.Fatalf("expected one prompt fallback attempt, got %d", attempts.Load())
		}
		<-time.After(30 * time.Second)
		synctest.Wait()
		if attempts.Load() != 1 {
			t.Fatal("offline fallback spun")
		}
	})
}

func checkActivities(t *testing.T, d *device, want ...store.EventKind) {
	t.Helper()
	got := d.snapshot(t).Activities
	if len(got) != len(want) {
		t.Fatalf("activities %v, want %v", got, want)
	}
	for i, kind := range want {
		if got[i].Kind != kind {
			t.Fatalf("activity %d = %q, want %q", i, got[i].Kind, kind)
		}
	}
}

func TestClearActivitiesWhilePaused(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	linkMesh(t, ctx, a, b)
	must(t, a.s.host.Record(ctx, store.SessionOpened)) // A legacy row.
	before, err := a.Disable(ctx, false)
	must(t, err)
	if len(before.Activities) == 0 {
		t.Fatal("missing activity before clear")
	}
	cleared, err := a.ClearActivities(ctx)
	must(t, err)
	if cleared.Enabled || cleared.Activities == nil || len(cleared.Activities) != 0 || cleared.GroupID != before.GroupID ||
		len(cleared.Peers) != 1 || cleared.Peers[0].DeviceID != b.id || cleared.LocalScope != before.LocalScope {
		t.Fatal("clearing activity affected the group or failed to return an empty list")
	}
	events, err := a.s.host.Events(ctx)
	must(t, err)
	if len(events) != 0 || len(b.snapshot(t).Activities) == 0 {
		t.Fatal("clear did not stay local")
	}
}

func TestClearActivitiesRequiresUnlockedStore(t *testing.T) {
	ctx := t.Context()
	vault := new(lockableVault)
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault})
	_, err := s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	vault.locked = true
	if _, err := s.Bridge().ClearActivities(ctx); !errors.Is(err, store.ErrKeystoreLocked) {
		t.Fatal("expected locked vault", err)
	}
	vault.locked = false
	before, err := s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if len(before.Activities) != 1 {
		t.Fatal("failed clear removed history")
	}
	after, err := s.Bridge().ClearActivities(ctx)
	must(t, err)
	if len(after.Activities) != 0 || after.GroupID != before.GroupID || after.Enabled {
		t.Fatal("could not clear a disabled group without peers")
	}
}

func TestSyncActivity(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	for _, d := range []*device{a, b} {
		_, err := d.ClearActivities(ctx)
		must(t, err)
	}
	linkMesh(t, ctx, a, b)
	for range 3 {
		a.s.net.remember(a.s.net.manager.Active(b.id))
	}
	checkActivities(t, a)
	checkActivities(t, b)
	a.core.set(`{"value":1}`)
	_, err := a.SyncNow(ctx, b.id)
	must(t, err)
	for range 3 {
		must(t, b.s.net.pull(ctx, a.id))
	}
	checkActivities(t, a, store.SyncApplied)
	checkActivities(t, b, store.SyncApplied)

	_, err = b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	a.core.set(`{"value":2}`)
	_, err = a.SyncNow(ctx, b.id)
	must(t, err)
	for range 3 {
		must(t, b.s.net.pull(ctx, a.id))
	}
	checkActivities(t, b, store.SyncPending, store.SyncApplied)
	proposal := b.snapshot(t).PendingSyncProposals[0]
	_, err = b.ResolveSyncProposal(ctx, proposal.ProposalID, true)
	must(t, err)
	b.core.check(t, `{"value":2}`)
	checkActivities(t, b, store.SyncApplied, store.SyncPending, store.SyncApplied)
}

func TestSyncActivitySiblingCASRetry(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	a.core.set(`{"value":1}`)
	b.core.set(`{"value":2}`)
	_, err := a.s.net.publish(ctx, checkpoint(t, a))
	must(t, err)
	box := new(memoryBox)
	useBox(b, box)
	sibling, err := b.s.net.publish(ctx, checkpoint(t, b))
	must(t, err)
	useBox(a, box)
	_, err = a.ClearActivities(ctx)
	must(t, err)
	// The first successor CAS loses. Rebase must merge the winner again,
	// then acknowledge its republished content just once.
	box.retry = 1
	must(t, a.s.net.receive(ctx, sibling))
	a.core.mu.Lock()
	applied := a.core.applied
	a.core.mu.Unlock()
	if applied != 2 || box.retry != 0 || a.snapshot(t).SyncRevision != 2 {
		t.Fatal("sibling retry did not run to completion", applied)
	}
	checkActivities(t, a, store.SyncApplied)
}

func TestSyncActivityInterleavedSiblings(t *testing.T) {
	for _, kind := range []store.EventKind{store.SyncApplied, store.SyncPending, store.SyncFailed} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			a, b, c := threePrimaries(t)
			if kind == store.SyncFailed {
				a.s.Close()
				a.s.cfg.Sync = &failingApply{a.core}
				restart(t, a, "direct_only")
			}
			publish := func(d *device) connect.SyncPackage {
				t.Helper()
				p, err := d.s.net.publish(ctx, checkpoint(t, d))
				must(t, err)
				return p
			}
			publish(a)
			first, second := publish(b), publish(c)
			var wantErr error
			switch kind {
			case store.SyncApplied:
				// A failed successor publication leaves both siblings eligible
				// for another merge at the same revision.
				useBox(a, &memoryBox{failID: first.Header.MailboxID})
				wantErr = relayclient.ErrUnavailable
			case store.SyncPending:
				_, err := a.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
				must(t, err)
			case store.SyncFailed:
				wantErr = connect.VerifyFailed
			}
			_, err := a.ClearActivities(ctx)
			must(t, err)
			for range 2 {
				for _, p := range []connect.SyncPackage{first, second} {
					if err := a.s.net.receive(ctx, p); !errors.Is(err, wantErr) {
						t.Fatalf("received sibling: %v, want %v", err, wantErr)
					}
				}
				checkActivities(t, a, kind, kind)
			}
		})
	}
}

func TestSyncActivityBoundedHistory(t *testing.T) {
	d := newDevice(t, Config{Clock: isolatedClock()}, "sync history")
	d.enable(t, "direct_only")
	n := d.s.net
	n.change.Lock()
	defer n.change.Unlock()
	// Fill the history and verify that a duplicate does not displace
	// another document. A new event kind has its own identity.
	for i := range 32 {
		n.recordSync(store.SyncPending, [sha256.Size]byte{byte(i)})
	}
	first := [sha256.Size]byte{}
	n.recordSync(store.SyncPending, first)
	n.recordSync(store.SyncApplied, first)
	n.recordSync(store.SyncPending, [sha256.Size]byte{1})
	n.recordSync(store.SyncPending, first)
	events, err := n.host.Events(t.Context())
	must(t, err)
	if len(events) != 34 || events[0].Kind != store.SyncPending || events[1].Kind != store.SyncApplied {
		t.Fatal("expected exactly the oldest identity to be evicted")
	}
}

func TestSyncActivityRepublishedDocument(t *testing.T) {
	for _, kind := range []store.EventKind{store.SyncApplied, store.SyncPending, store.SyncFailed} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
			switch kind {
			case store.SyncPending:
				_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
				must(t, err)
			case store.SyncFailed:
				b.s.Close()
				b.s.cfg.Sync = &failingApply{b.core}
				restart(t, b, "direct_only")
			}
			_, err := b.ClearActivities(ctx)
			must(t, err)
			// Leave each export unacknowledged. A fresh revision and
			// ciphertext must advance sync without duplicating history.
			for i, doc := range []string{`{"value":1}`, `{"value":1}`, `{"value":2}`} {
				a.core.set(doc)
				pkg, err := a.s.net.publish(ctx, checkpoint(t, a))
				must(t, err)
				if pkg.Header.SyncRevision != uint64(i+1) {
					t.Fatal("export was not republished")
				}
				err = b.s.net.receive(ctx, pkg)
				if kind == store.SyncFailed {
					if err != connect.VerifyFailed {
						t.Fatal("expected apply failure", err)
					}
				} else {
					must(t, err)
				}
				if i < 2 {
					checkActivities(t, b, kind)
				}
			}
			checkActivities(t, b, kind, kind)
		})
	}
}

type failingApply struct{ *testSync }

func (*failingApply) Apply(context.Context, connect.SyncScope, json.RawMessage, string, string, string) error {
	return errors.New("apply failed")
}

func TestSyncFailureActivity(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	b.s.Close()
	b.s.cfg.Sync = &failingApply{b.core}
	restart(t, b, "direct_only")
	_, err := b.ClearActivities(ctx)
	must(t, err)
	if err := b.s.net.pull(ctx, a.id); !errors.Is(err, transport.ErrOffline) {
		t.Fatal("expected offline peer", err)
	}
	checkActivities(t, b)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	pkg, err := a.s.net.publish(ctx, state)
	must(t, err)
	for range 3 {
		if err := b.s.net.receive(ctx, pkg); err != connect.VerifyFailed {
			t.Fatal("expected Core apply failure", err)
		}
	}
	checkActivities(t, b, store.SyncFailed)
}

func TestUpdateActivityOncePerTransition(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	linkMesh(t, ctx, a, b)
	for _, tc := range []struct {
		status connect.OperationStatus
		event  store.EventKind
	}{{connect.OperationSucceeded, store.UpdateSucceeded}, {connect.OperationFailed, store.UpdateFailed}} {
		for _, d := range []*device{a, b} {
			_, err := d.ClearActivities(ctx)
			must(t, err)
		}
		_, err := a.PlanBatchUpdate(ctx, "stable", []string{b.id})
		must(t, err)
		checkActivities(t, a)
		checkActivities(t, b)
		res, err := a.StartBatchUpdate(ctx, "stable", []string{b.id}, false)
		must(t, err)
		item := res.Devices[0]
		if item.State != "waiting" {
			t.Fatal("update did not start", item.Error)
		}
		_, err = a.s.net.call(ctx, b.id, connect.UpdateStart, connect.UpdateStartRequest{OperationID: item.OperationID, TargetVersion: item.TargetVersion})
		must(t, err)
		for range 3 {
			a.s.net.refreshUpdate(ctx, b.id)
		}
		checkActivities(t, a, store.UpdateStarted)
		checkActivities(t, b, store.UpdateStarted)
		b.updater.mu.Lock()
		b.updater.last.Status = tc.status
		b.updater.mu.Unlock()
		for range 3 {
			a.s.net.refreshUpdate(ctx, b.id)
			_, err := a.s.net.call(ctx, b.id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: item.OperationID})
			must(t, err)
		}
		checkActivities(t, a, tc.event, store.UpdateStarted)
		checkActivities(t, b, tc.event, store.UpdateStarted)
	}
}

func TestRecoveredUpdateReceiptActivity(t *testing.T) {
	for _, initial := range []connect.OperationStatus{connect.OperationSucceeded, connect.OperationFailed, connect.OperationWaiting} {
		t.Run(string(initial), func(t *testing.T) {
			ctx := t.Context()
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
			state := checkpoint(t, a)
			defer state.GroupKeys.Clear()
			auth := &crypto.Session{Peer: state.Device.Public(), KeyGen: state.Manifest.KeyGen}
			req := connect.UpdateStartRequest{OperationID: store.NewOperationID().String(), TargetVersion: "2.0.0"}
			_, err := b.ClearActivities(ctx)
			must(t, err)
			_, err = dispatch(t, b, auth, connect.UpdateStart, req)
			must(t, err)
			b.s.Close()
			b.s.cfg.Updater = &receiptUpdater{testUpdates: b.updater, receipt: connect.UpdateStatusResponse{OperationID: req.OperationID, Status: initial}}
			restart(t, b, "direct_only")
			final := initial
			event := store.UpdateSucceeded
			if initial == connect.OperationFailed {
				event = store.UpdateFailed
			}
			if initial == connect.OperationWaiting {
				checkActivities(t, b, store.UpdateStarted)
				final = connect.OperationSucceeded
				b.updater.mu.Lock()
				b.updater.last.Status = final
				b.updater.mu.Unlock()
			} else {
				checkActivities(t, b, event, store.UpdateStarted)
			}
			for range 2 {
				v, err := dispatch(t, b, auth, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: req.OperationID})
				must(t, err)
				if v.(*connect.UpdateStatusResponse).Status != final {
					t.Fatal("lost durable receipt")
				}
				checkActivities(t, b, event, store.UpdateStarted)
				restart(t, b, "direct_only")
			}
			checkActivities(t, b, event, store.UpdateStarted)
		})
	}
}

func TestRecoveredUpdateActivity(t *testing.T) {
	for _, tc := range []struct {
		status connect.OperationStatus
		event  store.EventKind
		live   bool
	}{
		{connect.OperationSucceeded, store.UpdateSucceeded, false},
		{connect.OperationFailed, store.UpdateFailed, false},
		{connect.OperationWaiting, store.UpdateSucceeded, true},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
				box := new(memoryBox)
				useBox(a, box)
				linkMesh(t, ctx, a, b)
				synctest.Wait()
				_, err := a.ClearActivities(ctx)
				must(t, err)
				result, err := a.StartBatchUpdate(ctx, "stable", []string{b.id}, false)
				must(t, err)
				item := result.Devices[0]
				if item.State != "waiting" {
					t.Fatal("update did not start", item.Error)
				}
				mb, err := boxFor(checkpoint(t, a))
				must(t, err)
				setStatus := func(s connect.OperationStatus) {
					b.updater.mu.Lock()
					b.updater.last.Status = s
					b.updater.mu.Unlock()
				}
				setStatus(tc.status)
				if !tc.live {
					// Simulate loss of the mailbox deletion after recording
					// a real result. The next process sees the old intent.
					box.failID = mb.id
					a.s.net.refreshUpdate(ctx, b.id)
					box.failID = ""
					checkActivities(t, a, tc.event, store.UpdateStarted)
				}
				restart(t, a, "direct_only")
				useBox(a, box)
				must(t, a.s.net.poll(ctx))
				if p := a.snapshot(t).Peers[0]; p.UpdateOperationID != item.OperationID || p.UpdateState != connect.OperationPending {
					t.Fatal("missing recovered mailbox intent")
				}
				linkMesh(t, ctx, a, b)
				synctest.Wait()
				a.s.net.refreshUpdate(ctx, b.id)
				if a.snapshot(t).Peers[0].UpdateState != tc.status {
					t.Fatal("recovered intent did not get the actual status")
				}
				if tc.live {
					// Observing progress after restart makes a subsequent
					// terminal reply a new transition.
					setStatus(connect.OperationSucceeded)
				}
				for range 2 {
					a.s.net.refreshUpdate(ctx, b.id)
					must(t, a.s.net.poll(ctx))
				}
				checkActivities(t, a, tc.event, store.UpdateStarted)
				obj, err := a.s.net.getBox(ctx, mb, "")
				must(t, err)
				content, err := decodeBox(obj.Body)
				must(t, err)
				if len(content.Intents) != 0 {
					t.Fatal("completed update stayed in the mailbox")
				}
			})
		})
	}
}

func TestMeshEqualRevisionAutomaticConvergence(t *testing.T) {
	for _, trigger := range []string{"maintenance", "reconnect"} {
		t.Run(trigger, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			if a.id > b.id {
				a, b = b, a
			}
			for _, d := range []*device{a, b} {
				d.s.Close()
				d.s.cfg.Sync = &mergeCore{&reviewCore{testSync: d.core}}
				restart(t, d, "direct_only")
			}
			if trigger == "maintenance" {
				linkMesh(t, ctx, b, a)
			}
			a.core.set(`{"a":1}`)
			b.core.set(`{"b":2}`)
			for _, d := range []*device{a, b} {
				st := checkpoint(t, d)
				d.s.change.Lock()
				pkg, err := d.s.net.publish(ctx, st)
				d.s.change.Unlock()
				st.GroupKeys.Clear()
				must(t, err)
				if pkg.Header.SyncRevision != 1 {
					t.Fatal("expected two independent first publications")
				}
			}
			caughtUp := make(chan struct{}, 1)
			b.s.OnSnapshotChanged(func(s ConnectSnapshot) {
				if s.SyncRevision == 2 {
					select {
					case caughtUp <- struct{}{}:
					default:
					}
				}
			})
			if trigger == "maintenance" {
				st := checkpoint(t, a)
				a.s.net.maintain(ctx, st, b.id)
				st.GroupKeys.Clear()
			} else {
				linkMesh(t, ctx, b, a)
			}
			select {
			case <-caughtUp:
			case <-ctx.Done():
				t.Fatal("equal counter comparison never delivered its successor")
			}
			for _, d := range []*device{a, b} {
				d.core.check(t, `{"a":1,"b":2}`)
				if d.snapshot(t).SyncRevision != 2 {
					t.Fatal("unexpected merged revision")
				}
			}
		})
	}
}

func offlineRelayConfig(t *testing.T, box RelayBoxClient) Config {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	tunnel, err := relayclient.NewTunnelClient("ws"+strings.TrimPrefix(server.URL, "http"), relayclient.WithLoopbackForTest(nil))
	must(t, err)
	return Config{Clock: isolatedClock(), Tunnel: tunnel, Box: box}
}

func TestPrimaryRepairsMailboxAfterDirectOnly(t *testing.T) {
	for _, mode := range []string{"resume", "cold restart", "cold restart with outage"} {
		t.Run(mode, func(t *testing.T) { testPrimaryRepair(t, mode) })
	}
}

func testPrimaryRepair(t *testing.T, mode string) {
	ctx := t.Context()
	box := new(memoryBox)
	a, b := joined(t, offlineRelayConfig(t, box), connect.Follower)
	a.enable(t, "relay")
	b.enable(t, "relay")
	if a.snapshot(t).SyncBoxRevision != 1 || b.snapshot(t).SyncRevision != 1 {
		t.Fatal("initial relay revision")
	}
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	mailbox, err := boxFor(state)
	must(t, err)
	a.enable(t, "direct_only")
	b.enable(t, "direct_only")
	// Start the deadline at the actual Mesh exchange, after both hosts
	// have finished persisting their transport switches.
	mesh, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	linkMesh(t, mesh, a, b)
	a.core.set(`{"doc":"mesh"}`)
	res, err := a.SyncNow(mesh, b.id)
	must(t, err)
	if res.Revision != 2 || b.snapshot(t).SyncRevision != 2 {
		t.Fatal("Mesh failed to advance")
	}
	// A still valid intent has arrived beside the older package.
	obj, err := box.Get(ctx, mailbox.id, mailbox.read, "")
	must(t, err)
	old, err := decodeBox(obj.Body)
	must(t, err)
	q := intent{DeviceID: b.id, OperationID: store.NewOperationID().String(), Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
	sealed, err := sealIntent(state, q)
	must(t, err)
	old.Intents = []connect.SyncPackage{sealed}
	data, err := connect.CanonicalJSON(old)
	must(t, err)
	_, err = box.Put(ctx, mailbox.id, mailbox.write, data, relayclient.PutOptions{IfMatch: obj.ETag})
	must(t, err)
	b.enable(t, "relay")
	if err := b.s.net.poll(ctx); !errors.Is(err, connect.StaleRevision) {
		t.Fatal("follower admitted rollback", err)
	}
	b.core.check(t, `{"doc":"mesh"}`)
	box.retry = 1
	if mode == "resume" {
		a.enable(t, "relay")
	} else {
		if mode == "cold restart with outage" {
			box.failID = mailbox.id
		}
		restart(t, a, "relay")
		if box.failID != "" {
			if a.snapshot(t).SyncRevision != 2 || a.s.net.lastETag != "" {
				t.Fatal("failed repair cached a stale mailbox or advanced the watermark")
			}
			box.failID = ""
			must(t, a.s.net.poll(ctx))
		}
	}
	// Recovery must finish before the user asks for a manual sync.
	repaired, err := box.Get(ctx, mailbox.id, mailbox.read, "")
	must(t, err)
	fresh, err := decodeBox(repaired.Body)
	must(t, err)
	snap := a.snapshot(t)
	if fresh.Package == nil || snap.SyncRevision < 2 || fresh.Package.Header.SyncRevision != snap.SyncRevision || snap.SyncBoxRevision != snap.SyncRevision {
		t.Fatal("automatic mailbox repair lost the Mesh revision")
	}
	doc, same, err := a.s.host.OpenApplied(ctx, *fresh.Package)
	defer clear(doc)
	must(t, err)
	if !same || string(doc) != `{"doc":"mesh"}` {
		t.Fatal("repair published stale content")
	}
	if len(fresh.Intents) != 1 || snap.Peers[0].UpdateOperationID != q.OperationID {
		t.Fatal("intent lost while repairing old mailbox")
	}
	res, err = a.SyncNow(ctx, "")
	must(t, err)
	obj, err = box.Get(ctx, mailbox.id, mailbox.read, "")
	must(t, err)
	current, err := decodeBox(obj.Body)
	must(t, err)
	if current.Package == nil || current.Package.Header.SyncRevision != res.Revision || res.Revision < 2 || len(current.Intents) != 1 {
		t.Fatal("stale mailbox or lost intent")
	}
	plain, same, err := a.s.host.OpenApplied(ctx, *current.Package)
	defer clear(plain)
	must(t, err)
	if !same || string(plain) != `{"doc":"mesh"}` {
		t.Fatal("published rollback")
	}
}

func TestAckExportEchoesOriginalCoreReceipt(t *testing.T) {
	ctx := t.Context()
	a, _ := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	core := &reviewCore{testSync: a.core}
	a.s.Close()
	a.s.cfg.Sync = core
	restart(t, a, "direct_only")
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	me, err := st.Manifest.Member(a.id)
	must(t, err)
	const doc = `{"revision":17,"value":"original"}`
	a.core.set(doc)
	p, err := a.s.net.publish(ctx, st)
	must(t, err)
	if core.acks != 0 || p.Header.SyncRevision != 1 {
		t.Fatal("ack before publication")
	}
	a.core.set(`{"revision":18,"value":"newer"}`)
	useBox(a, new(memoryBox))
	must(t, a.s.net.poll(ctx))
	must(t, a.s.net.poll(ctx))
	digest := sha256.Sum256([]byte(doc))
	got := core.acked
	if core.acks != 1 || got.ExportID != "core-export" || got.Revision != 17 || got.GroupID != st.Manifest.GroupID || connect.SyncScope(got.Scope) != me.Scope || got.PendingChanges != 3 || got.ContentDigest != hex.EncodeToString(digest[:]) || !bytes.Equal(got.DocumentJSON, []byte(doc)) {
		t.Fatal("Core receipt did not match the exact published export")
	}
}

func TestCancelAfterMailboxPickupAndDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	result, err := a.StartBatchUpdate(ctx, "native", []string{b.id}, true)
	must(t, err)
	item := result.Devices[0]
	if !item.Queued || item.Error != "" {
		t.Fatal("expected a mailbox intent")
	}
	must(t, b.s.net.poll(ctx))
	status, err := b.updater.Status(item.OperationID)
	must(t, err)
	if status.Status != connect.OperationWaiting {
		t.Fatal("target did not pick up update")
	}
	_, err = b.Disable(ctx, false)
	must(t, err)
	_, err = a.CancelRemoteUpdate(ctx, b.id, item.OperationID)
	if !errors.Is(err, transport.ErrOffline) {
		t.Fatal("claimed cancellation without target acknowledgement", err)
	}
	// The original intent has been removed. Only the checkpointed local
	// cancellation survives the sender restart.
	restart(t, a, "direct_only")
	useBox(a, box)
	must(t, a.s.net.poll(ctx))
	p := a.snapshot(t).Peers[0]
	if p.UpdateOperationID != item.OperationID || p.QueuedUpdateTarget != "" || p.UpdateState == connect.OperationCanceled {
		t.Fatal("lost pending cancellation after restart")
	}
	status, err = b.updater.Status(item.OperationID)
	must(t, err)
	if status.Status != connect.OperationWaiting {
		t.Fatal("offline target status changed")
	}
	canceled := make(chan struct{}, 1)
	a.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		for _, p := range v.Peers {
			if p.UpdateOperationID == item.OperationID && p.UpdateState == connect.OperationCanceled {
				select {
				case canceled <- struct{}{}:
				default:
				}
			}
		}
	})
	b.enable(t, "direct_only")
	linkMesh(t, ctx, b, a)
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("pending cancel was not retried on reconnect")
	}
	status, err = b.updater.Status(item.OperationID)
	must(t, err)
	pending, err := a.s.host.PendingCancellations(ctx)
	must(t, err)
	if status.Status != connect.OperationCanceled || len(pending) != 0 || b.updater.starts != 1 {
		t.Fatal("cancellation did not reconcile exactly once")
	}
}

func TestRecoveryRequiredSurvivesReceiptAndRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	u := &receiptUpdater{testUpdates: b.updater}
	b.s.Close()
	b.s.cfg.Updater = u
	restart(t, b, "direct_only")
	linkMesh(t, ctx, a, b)
	result, err := a.StartBatchUpdate(ctx, "stable", []string{b.id}, false)
	must(t, err)
	item := result.Devices[0]
	if item.Error != "" || item.State != "waiting" {
		t.Fatal("update did not start", item.Error)
	}
	id, err := store.ParseOperationID(item.OperationID)
	must(t, err)
	u.receipt = connect.UpdateStatusResponse{OperationID: item.OperationID, Status: connect.OperationRecoveryRequired}
	restart(t, b, "direct_only")
	stored, _, err := b.s.host.Operation(ctx, id)
	must(t, err)
	if stored != store.RecoveryRequired {
		t.Fatal("recovery receipt flattened", stored)
	}
	u.receipt = connect.UpdateStatusResponse{}
	restart(t, b, "direct_only")
	linkMesh(t, ctx, a, b)
	v, err := a.s.net.call(ctx, b.id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: item.OperationID})
	must(t, err)
	if v.(*connect.UpdateStatusResponse).Status != connect.OperationRecoveryRequired {
		t.Fatal("lost exact durable status")
	}
	a.s.net.refreshUpdate(ctx, b.id)
	if a.snapshot(t).Peers[0].UpdateState != connect.OperationRecoveryRequired {
		t.Fatal("primary snapshot lost recovery status")
	}
}

func TestCancelBeforePickupBlocksLateIntent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	useBox(a, new(memoryBox))
	linkMesh(t, ctx, a, b)
	q := intent{DeviceID: b.id, OperationID: store.NewOperationID().String(), Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	delayed, err := sealIntent(st, q)
	must(t, err)
	must(t, a.s.net.writeIntent(ctx, q, false))
	_, err = a.CancelRemoteUpdate(ctx, b.id, q.OperationID)
	must(t, err)
	// The target had already fetched an older copy of the mailbox.
	target := checkpoint(t, b)
	defer target.GroupKeys.Clear()
	b.s.net.consumeIntent(ctx, target, delayed)
	res, err := a.s.net.call(ctx, b.id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: q.OperationID})
	must(t, err)
	if b.updater.starts != 0 || res.(*connect.UpdateStatusResponse).Status != connect.OperationCanceled {
		t.Fatal("late intent started after target acknowledged cancellation")
	}
}

func TestPendingCancelCleansMailboxWhileTargetOffline(t *testing.T) {
	for _, when := range []string{"startup", "next poll", "cached mailbox"} {
		t.Run(when, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			box := new(memoryBox)
			a, b := joined(t, offlineRelayConfig(t, box), connect.Follower)
			_, err := b.Disable(ctx, false)
			must(t, err)
			a.enable(t, "relay")
			st := checkpoint(t, a)
			defer st.GroupKeys.Clear()
			m, err := boxFor(st)
			must(t, err)
			result, err := a.StartBatchUpdate(ctx, "native", []string{b.id}, true)
			must(t, err)
			item := result.Devices[0]
			if !item.Queued || item.Error != "" {
				t.Fatal("expected queued offline update")
			}
			must(t, a.s.net.poll(ctx)) // Cache the object including the intent.
			read := func() boxObject {
				t.Helper()
				obj, err := box.Get(ctx, m.id, m.read, "")
				must(t, err)
				o, err := decodeBox(obj.Body)
				must(t, err)
				return o
			}
			box.failID = m.id
			_, err = a.CancelRemoteUpdate(ctx, b.id, item.OperationID)
			if !errors.Is(err, transport.ErrOffline) || len(read().Intents) != 1 {
				t.Fatal("expected a failed mailbox deletion and offline target", err)
			}
			if when == "startup" {
				box.failID = ""
			}
			if when != "cached mailbox" {
				restart(t, a, "relay")
			}
			if when != "startup" {
				box.failID = ""
				box.retry = 1
				must(t, a.s.net.poll(ctx))
			}
			clean := read()
			if len(clean.Intents) != 0 || clean.Package == nil || clean.Package.Header.SyncRevision != 1 {
				t.Fatal("offline cleanup failed or changed the sync package")
			}
			conditional := box.conditional
			must(t, a.s.net.poll(ctx))
			if box.conditional != conditional+1 {
				t.Fatal("cleanup did not resume conditional mailbox polling")
			}
			pending, err := a.s.host.PendingCancellations(ctx)
			must(t, err)
			if pending[b.id] != item.OperationID {
				t.Fatal("cleanup lost the cancellation before target acknowledgement")
			}
			b.enable(t, "relay")
			if b.updater.starts != 0 || b.snapshot(t).SyncRevision != 1 {
				t.Fatal("waking target consumed the canceled intent or missed sync")
			}
		})
	}
}

func TestStagedReviewDoesNotPollMeshOrRefreshCoreIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	b.s.Close()
	core := &reviewCore{testSync: b.core}
	b.s.cfg.Sync = core
	restart(t, b, "direct_only")
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	wire := linkRoute(t, ctx, b, a, transport.LAN)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	p, err := a.s.net.publish(ctx, st)
	must(t, err)
	local := checkpoint(t, b)
	defer local.GroupKeys.Clear()
	h, err := a.s.net.hello(ctx)
	must(t, err)
	b.s.net.catchUp(ctx, a.id, local, h)
	if core.previews != 1 || len(b.snapshot(t).PendingSyncProposals) != 1 {
		t.Fatal("missing initial preview")
	}
	before := wire.written.Load()
	for range 3 {
		b.s.net.catchUp(ctx, a.id, local, h)
		must(t, b.s.net.receive(ctx, p))
	}
	if wire.written.Load() != before || core.previews != 1 || core.applied != 0 {
		t.Fatal("pending proposal caused network or Core activity")
	}
}

func TestRestartApproveRestoresBoxDigest(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	must(t, a.s.net.poll(ctx))
	must(t, b.s.net.poll(ctx))
	p := *a.s.latest
	must(t, b.s.net.receive(ctx, p))
	restart(t, b, "direct_only")
	snap := b.snapshot(t)
	if len(snap.PendingSyncProposals) != 1 || b.core.applied != 0 {
		t.Fatal("lost review")
	}
	snap, err = b.ResolveSyncProposal(ctx, snap.PendingSyncProposals[0].ProposalID, true)
	must(t, err)
	digest := sha256.Sum256(p.Sealed)
	if snap.SyncBoxRevision != p.Header.SyncRevision || b.s.boxDigest != hex.EncodeToString(digest[:]) || b.core.applied != 1 {
		t.Fatal("lost verified mailbox origin")
	}
	b.s.cfg.Tunnel = offlineRelayConfig(t, box).Tunnel
	b.s.cfg.Box = box
	before := box.conditional
	restart(t, b, "relay")
	head, err := b.s.net.head(ctx, "", connect.MailboxStatus)
	must(t, err)
	if b.snapshot(t).SyncBoxRevision != p.Header.SyncRevision || head.BoxDigest != hex.EncodeToString(digest[:]) || b.core.applied != 1 || box.conditional != before+1 {
		t.Fatal("cold start lost approved mailbox provenance or downloaded unchanged data")
	}
	if _, same, err := b.s.host.OpenApplied(ctx, p); err != nil || !same {
		t.Fatal("mailbox origin changed the applied digest", err)
	}
}

func TestManualSyncRefreshesReviewAfterScopeChange(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	b.s.Close()
	core := &reviewCore{testSync: b.core}
	b.s.cfg.Sync = core
	restart(t, b, "direct_only")
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	p, err := a.s.net.publish(ctx, st)
	must(t, err)
	must(t, b.s.net.receive(ctx, p))
	old := b.snapshot(t).PendingSyncProposals[0].ProposalID
	scope := connect.SyncScope{Services: true}
	_, err = b.SetDeviceScope(ctx, b.id, scope)
	must(t, err)
	res, err := b.SyncNow(ctx, a.id)
	must(t, err)
	current := b.snapshot(t).PendingSyncProposals[0].ProposalID
	if !res.Pending || current == old || core.previews != 2 || core.applied != 0 {
		t.Fatal("changed scope did not refresh the pending review")
	}
	if _, err := b.ResolveSyncProposal(ctx, old, true); !errors.Is(err, connect.NotAllowed) {
		t.Fatal("old approval remained valid")
	}
	_, err = b.ResolveSyncProposal(ctx, current, true)
	must(t, err)
	if core.scope != scope || core.applied != 1 {
		t.Fatal("wrong approval scope")
	}
}

type saveCore struct {
	*testSync
	ack   chan struct{}
	acked atomic.Bool
}

func (c *saveCore) Status(context.Context, string, connect.SyncScope) (SyncStatus, error) {
	if c.acked.Load() {
		return SyncStatus{}, nil
	}
	return SyncStatus{PendingChanges: 1}, nil
}
func (c *saveCore) AckExport(context.Context, SyncExport) error {
	if !c.acked.Swap(true) {
		close(c.ack)
	}
	return nil
}

func TestNotifySaveDebouncesAndHonorsDisabledBootstrap(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	box := new(memoryBox)
	cfg := offlineRelayConfig(t, box)
	cfg.SaveDebounce = time.Millisecond
	d := newDevice(t, cfg, "primary")
	core := &saveCore{testSync: d.core, ack: make(chan struct{})}
	d.s.cfg.Sync = core
	must(t, d.s.host.CreateGroup(ctx))
	_, err := d.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
	must(t, err)
	d.enable(t, "relay")
	_, err = d.s.net.packageFor(ctx, connect.SyncPullRequest{KeyGen: 1})
	if !errors.Is(err, connect.StaleRevision) || box.writes != 0 {
		t.Fatal("disabled bootstrap published data")
	}
	_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(true)})
	must(t, err)
	for range 4 {
		d.s.NotifyLocalChange()
	}
	select {
	case <-core.ack:
	case <-ctx.Done():
		t.Fatal("save did not wake isolated monitor")
	}
	if d.snapshot(t).SyncBoxRevision != 1 {
		t.Fatal("unexpected save revision")
	}
}
