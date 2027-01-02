package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/gorilla/websocket"
)

func TestRelaySchedule(t *testing.T) {
	var defaults Config
	defaults.setTimingDefaults()
	if defaults.StatusInterval != time.Minute || defaults.BoxPollInterval != 10*time.Minute || defaults.SaveDebounce != 2*time.Second {
		t.Fatal("unexpected maintenance, mailbox or save cadence")
	}
	box := &wakeBox{new(memoryBox), make(chan struct{}, 1)}
	cfg := offlineRelayConfig(t, box)
	cfg.BoxPollInterval = 17 * time.Minute
	clock, statusTick := monitorClock(t)
	fallback := make(chan struct{})
	cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
		if d != cfg.BoxPollInterval {
			return clock.Wait(ctx, d)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-fallback:
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d := newDevice(t, cfg, "primary")
	must(t, d.s.host.CreateGroup(ctx))
	d.enable(t, "relay")
	select {
	case <-box.read: // Startup
	default:
		t.Fatal("no startup poll")
	}
	statusTick()
	statusTick()
	select {
	case <-box.read:
		t.Fatal("status tick polled the mailbox")
	default:
	}
	select {
	case fallback <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("mailbox fallback did not start")
	}
	select {
	case <-box.read:
	case <-ctx.Done():
		t.Fatal("fallback did not poll")
	}
}

func TestRelayBackoff(t *testing.T) {
	var cfg Config
	cfg.setTimingDefaults()
	if cfg.RelayRetryBase != 2*time.Second || cfg.RelayRetryMax != 30*time.Second {
		t.Fatal("unexpected relay retry defaults")
	}
	for _, random := range []float64{0, 0.5, 1} {
		b := relayBackoff{base: cfg.RelayRetryBase, limit: cfg.RelayRetryMax}
		b.reset()
		for _, seconds := range []time.Duration{2, 4, 8, 16, 30, 30} {
			want := seconds * time.Second
			got := b.next(random)
			if got < want*3/4 || got > min(want*5/4, 30*time.Second) || random == 0.5 && got != want {
				t.Fatalf("base %v, jitter %v, got %v", want, random, got)
			}
		}
		b.reset()
		if got := b.next(0.5); got != 2*time.Second {
			t.Fatalf("retry after successful registration = %v", got)
		}
	}
}

func awaitView(t *testing.T, d *device, condition func(ConnectSnapshot) bool) {
	t.Helper()
	ready := make(chan struct{}, 1)
	d.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		if condition(v) {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	})
	defer d.s.OnSnapshotChanged(nil)
	select {
	case <-ready:
	case <-d.s.net.ctx.Done():
		t.Fatal("network stopped before convergence")
	case <-time.After(5 * time.Second):
		t.Fatal("device did not converge with the periodic clocks stopped")
	}
}

func TestMailboxSaveHintAndPutTag(t *testing.T) {
	box := new(memoryBox)
	cfg := offlineRelayConfig(t, box)
	cfg.SaveDebounce = time.Millisecond
	a, b := joined(t, cfg, connect.Follower)
	a.enable(t, "relay")
	a.s.Close()
	a.s.cfg.Sync = &saveCore{testSync: a.core, ack: make(chan struct{})}
	restart(t, a, "relay")
	b.enable(t, "relay")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wire := linkRoute(t, ctx, a, b, transport.Relay)
	const doc = `{"doc":"save"}`
	a.core.set(doc)
	a.s.NotifyLocalChange()
	awaitView(t, b, func(v ConnectSnapshot) bool { return v.SyncRevision == 2 })
	b.core.check(t, doc)
	if size := wire.written.Load(); size == 0 || size >= 512 {
		t.Fatalf("expected only sync.head on the relay, wrote %d bytes", size)
	}
	// Inspect the exact published package and conditional tag together.
	a.s.change.Lock()
	p := *a.s.latest
	sum := sha256.Sum256(p.Sealed)
	matches := a.s.boxRevision == p.Header.SyncRevision && a.s.boxDigest == hex.EncodeToString(sum[:]) &&
		a.s.net.lastBoxID == p.Header.MailboxID && a.s.net.lastETag == box.data[p.Header.MailboxID].ETag
	a.s.change.Unlock()
	if !matches {
		t.Fatal("PUT did not cache the matching revision, digest and tag")
	}
	before := box.conditional
	must(t, a.s.net.poll(ctx))
	if box.conditional != before+1 {
		t.Fatal("first poll after publication did not get a 304")
	}
}

func TestDiscoveryToggleKeepsRegistration(t *testing.T) {
	var attempts atomic.Int32
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{Subprotocols: []string{relayclient.Subprotocol}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct {
			Op string `json:"op"`
		}
		if conn.ReadJSON(&req) != nil || req.Op != "register" {
			return
		}
		if attempts.Add(1) == 1 {
			defer close(closed)
		}
		if conn.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"registered"}`)) == nil {
			_, _, _ = conn.ReadMessage()
		}
	}))
	t.Cleanup(srv.Close)
	tunnel, err := relayclient.NewTunnelClient("ws"+strings.TrimPrefix(srv.URL, "http"), relayclient.WithLoopbackForTest(nil))
	must(t, err)
	d := newDevice(t, Config{Tunnel: tunnel, Box: new(memoryBox), AllowedLAN: []netip.Addr{testLAN(t)}, Clock: isolatedClock()}, "primary")
	ctx := t.Context()
	must(t, d.s.host.CreateGroup(ctx))
	d.enable(t, "relay")
	awaitRegistration(t, d.s.net)
	for _, lan := range []bool{false, true, false, true} {
		_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{LAN: &lan, Discovery: &lan})
		must(t, err)
		select {
		case <-closed:
			t.Fatal("changing multicast closed the registration")
		default:
		}
	}
	_, err = d.Disable(ctx, false)
	must(t, err)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("registration still active after disable")
	}
	if attempts.Load() != 1 {
		t.Fatalf("registered %d times", attempts.Load())
	}
}

func TestRelayRegistrationCatchUp(t *testing.T) {
	// The test relay acknowledges registration but has no peer bridges.
	// Only the new registration can reveal the missed mailbox publication.
	drop := make(chan struct{})
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{Subprotocols: []string{relayclient.Subprotocol}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct {
			Op string `json:"op"`
		}
		if conn.ReadJSON(&req) != nil || req.Op != "register" || attempts.Add(1) <= 2 {
			return
		}
		if conn.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"registered"}`)) != nil {
			return
		}
		select {
		case <-drop:
		case <-t.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	tunnel, err := relayclient.NewTunnelClient("ws"+strings.TrimPrefix(srv.URL, "http"), relayclient.WithLoopbackForTest(nil))
	must(t, err)
	box := &wakeBox{new(memoryBox), make(chan struct{}, 2)}
	cfg := Config{Tunnel: tunnel, Box: box, RelayRetryBase: 40 * time.Millisecond, RelayRetryMax: 80 * time.Millisecond}
	var now atomic.Int64
	cfg.Clock.Now = func() time.Time { return time.Unix(now.Load(), 0) }
	retry := make(chan time.Duration)
	resume := make(chan struct{})
	cfg.Clock.Wait = func(ctx context.Context, d time.Duration) error {
		if d < time.Second {
			select {
			case retry <- d:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	a, b := joined(t, cfg, connect.Follower)
	useBox(a, box.memoryBox)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b.enable(t, "relay")
	for _, bounds := range [][2]time.Duration{{30, 50}, {60, 80}} {
		select {
		case d := <-retry:
			if d < bounds[0]*time.Millisecond || d > bounds[1]*time.Millisecond {
				t.Fatalf("unexpected retry after a failed registration: %v", d)
			}
		case <-ctx.Done():
			t.Fatal("missing retry after failure")
		}
		select {
		case resume <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("retry clock stopped")
		}
	}
	for range 2 {
		select {
		case <-box.read: // Startup and first registration
		case <-ctx.Done():
			t.Fatal("missing initial mailbox reconciliation")
		}
	}
	now.Store(int64(transport.StableWindow / time.Second))
	select {
	case drop <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("registration never became ready")
	}
	select {
	case d := <-retry:
		if d < 30*time.Millisecond || d > 50*time.Millisecond {
			t.Fatalf("unexpected reconnect delay %v", d)
		}
	case <-ctx.Done():
		t.Fatal("registration drop did not schedule a retry")
	}
	a.core.set(`{"offline":1}`)
	must(t, a.s.net.poll(ctx))
	if b.snapshot(t).SyncRevision != 0 {
		t.Fatal("received publication while disconnected")
	}
	// A settings change interrupts the third wait without advancing time.
	_, err = b.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
	must(t, err)
	awaitView(t, b, func(v ConnectSnapshot) bool { return v.SyncRevision == 1 })
	b.core.check(t, `{"offline":1}`)
}

func TestMailboxBroadcastWakesMissingPeer(t *testing.T) {
	dialed := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{Subprotocols: []string{relayclient.Subprotocol}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct {
			Op string `json:"op"`
		}
		if conn.ReadJSON(&req) == nil && req.Op == "dial" {
			select {
			case dialed <- struct{}{}:
			case <-t.Context().Done():
			}
			<-release
		}
	}))
	t.Cleanup(srv.Close)
	defer close(release)
	tunnel, err := relayclient.NewTunnelClient("ws"+strings.TrimPrefix(srv.URL, "http"), relayclient.WithLoopbackForTest(nil))
	must(t, err)
	a, _ := joined(t, Config{Tunnel: tunnel, Box: new(memoryBox), Clock: isolatedClock()}, connect.Follower)
	a.enable(t, "relay")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The dial is held until after SyncNow returns. A blocking broadcast
	// would wait for the deadline and fail this check.
	_, err = a.SyncNow(ctx, "")
	must(t, err)
	select {
	case <-dialed:
		must(t, ctx.Err())
	case <-ctx.Done():
		t.Fatal("a publication with no active session did not wake the peer")
	}
}

func relayFollowers(t *testing.T, cfg Config) []*device {
	t.Helper()
	return relayGroup(t, cfg, "third", "fourth")
}

func relayGroup(t *testing.T, cfg Config, names ...string) []*device {
	t.Helper()
	ctx := t.Context()
	a, b := joined(t, cfg, connect.Follower)
	devices := []*device{a, b}
	for _, name := range names {
		devices = append(devices, newDevice(t, cfg, name))
	}
	for i, next := range devices[2:] {
		st, peer := checkpoint(t, a), checkpoint(t, next)
		defer st.GroupKeys.Clear()
		defer peer.GroupKeys.Clear()
		history, err := a.s.host.ActiveHistory(ctx, st.Manifest.KeyGen)
		must(t, err)
		m, err := st.Manifest.Add(st.Device.Identity, group.Member{PublicDevice: peer.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower)})
		must(t, err)
		for _, prior := range devices[:i+2] {
			must(t, prior.s.host.CommitManifest(ctx, m))
		}
		clear(st.GroupWriteSecret[:])
		must(t, next.s.host.Join(ctx, m, st.GroupKeys, a.id, history...))
	}
	return devices
}

func TestRelayMailboxStarAndMesh(t *testing.T) {
	cfg := liveRelay(t)
	cfg.Clock = isolatedClock()
	ctx := t.Context()
	devices := relayFollowers(t, cfg)
	a, b, c, d := devices[0], devices[1], devices[2], devices[3]
	for _, device := range devices {
		device.enable(t, "relay")
		awaitRegistration(t, device.s.net)
	}
	for _, follower := range devices[1:] {
		awaitView(t, follower, func(v ConnectSnapshot) bool {
			for _, p := range v.Peers {
				if p.DeviceID == a.id && p.Online && p.ActiveRoute == transport.Relay {
					return true
				}
			}
			return false
		})
		st := checkpoint(t, follower)
		defer st.GroupKeys.Clear()
		for _, other := range devices[1:] {
			if follower != other {
				follower.s.net.maintain(ctx, st, other.id)
			}
		}
	}
	// With a mailbox, a peer with both direct candidates must retain
	// both even if the other peer is restricted. A failed direct attempt
	// must not leave a relay candidate for the transport race.
	st := checkpoint(t, b)
	defer st.GroupKeys.Clear()
	for i, peer := range st.Manifest.Members {
		if peer.DeviceID == c.id {
			st.Manifest.Members[i].Role = connect.Restricted
		}
	}
	routes := &network{
		Service: b.s, manager: b.s.net.manager, tunnel: cfg.Tunnel, box: cfg.Box,
		bindings: []transport.Binding{
			{Route: transport.LAN, Prefix: netip.MustParsePrefix("192.168.2.1/24")},
			{Route: transport.Tailscale, Prefix: netip.MustParsePrefix("100.64.0.1/32")},
		},
		known: map[netip.AddrPort]time.Time{
			netip.MustParseAddrPort("192.168.2.2:4567"): time.Now().Add(time.Minute),
			netip.MustParseAddrPort("100.64.0.2:4567"):  time.Now().Add(time.Minute),
		},
	}
	candidates, err := routes.candidates(ctx, st, c.id, false)
	must(t, err)
	if len(candidates) != 2 || candidates[0].Route == candidates[1].Route || candidates[0].Route == transport.Relay || candidates[1].Route == transport.Relay {
		t.Fatal("expected only LAN and Tailscale candidates between non-primaries")
	}
	const doc = `{"star":1}`
	a.core.set(doc)
	res, err := a.SyncNow(ctx, "")
	must(t, err)
	for _, follower := range devices[1:] {
		awaitView(t, follower, func(v ConnectSnapshot) bool { return v.SyncRevision == res.Revision })
		follower.core.check(t, doc)
		for _, other := range devices[1:] {
			if other != follower && (follower.s.net.manager.Active(other.id) != nil || follower.s.net.manager.Latency(other.id, transport.Relay) != 0) {
				t.Fatal("follower opened an idle relay bridge to another follower")
			}
		}
	}
	result, err := a.StartBatchUpdate(ctx, "stable", []string{d.id}, false)
	must(t, err)
	item := result.Devices[0]
	if item.Error != "" || item.State != string(connect.OperationWaiting) {
		t.Fatalf("star update failed: %v %v", item.Error, item.State)
	}
	_, err = a.CancelRemoteUpdate(ctx, d.id, item.OperationID)
	must(t, err)
	status, err := d.updater.Status(item.OperationID)
	must(t, err)
	if status.Status != connect.OperationCanceled {
		t.Fatal("remote cancellation lost")
	}

	// B alone receives the next publication. C can recover it only via B
	// after both the primary and the mailbox have gone away.
	for _, offline := range []*device{c, d} {
		_, err = offline.Disable(ctx, false)
		must(t, err)
	}
	for _, follower := range []*device{b, c} {
		_, err = follower.UpdateSettings(ctx, ConnectSettingsPatch{SyncBoxEnabled: new(false)})
		must(t, err)
	}
	awaitRegistration(t, b.s.net)
	const mesh = `{"mesh":2}`
	a.core.set(mesh)
	res, err = a.SyncNow(ctx, b.id)
	must(t, err)
	b.core.check(t, mesh)
	_, err = a.Disable(ctx, false)
	must(t, err)
	c.enable(t, "relay")
	awaitView(t, c, func(v ConnectSnapshot) bool { return v.SyncRevision == res.Revision })
	c.core.check(t, mesh)
	if s := c.s.net.manager.Active(b.id); s == nil || s.Route != transport.Relay {
		t.Fatal("mailbox-disabled followers did not mesh-sync over relay")
	}
}

func TestMeshQueueSurvivesBoxPut(t *testing.T) {
	ctx := t.Context()
	a, b, target := forkWithFollower(t)
	queue := func(id string) string {
		t.Helper()
		result, err := a.StartBatchUpdate(ctx, "stable", []string{id}, true)
		must(t, err)
		item := result.Devices[0]
		if !item.Queued {
			t.Fatal("offline update was not queued", item.Error)
		}
		return item.OperationID
	}

	// B's update exists only on A when the mailbox is first enabled.
	local := queue(b.id)
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	must(t, a.s.net.poll(ctx))
	published := queue(target.id)
	must(t, b.s.net.poll(ctx))
	if _, err := b.CancelRemoteUpdate(ctx, target.id, published); err != transport.ErrOffline {
		t.Fatal("expected cancellation to await the offline target", err)
	}

	// Publish without an intervening GET on A. The successful intent
	// write alone must distinguish the canceled item from the Mesh item.
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	a.s.change.Lock()
	_, err := a.s.net.publish(ctx, state)
	a.s.change.Unlock()
	must(t, err)
	a.s.mu.RLock()
	kept, removed := a.s.queue[b.id], a.s.queue[target.id]
	a.s.mu.RUnlock()
	if kept.OperationID != local || removed.OperationID != "" {
		t.Fatal("standalone PUT must preserve the Mesh intent and prune the canceled mailbox intent")
	}
	linkMesh(t, ctx, b, a)
	a.s.net.deliver(ctx, b.id)
	status, err := b.updater.Status(local)
	must(t, err)
	if status.Status != connect.OperationWaiting {
		t.Fatal("preserved Mesh update did not start on reconnect")
	}
}

func TestPutTagAfterRemoteCancellation(t *testing.T) {
	ctx := t.Context()
	a, b, target := forkWithFollower(t)
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	must(t, a.s.net.poll(ctx))
	result, err := a.StartBatchUpdate(ctx, "stable", []string{target.id}, true)
	must(t, err)
	item := result.Devices[0]
	if !item.Queued {
		t.Fatal("offline update was not queued", item.Error)
	}
	must(t, a.s.net.poll(ctx))
	must(t, b.s.net.poll(ctx))
	if _, err = b.CancelRemoteUpdate(ctx, target.id, item.OperationID); err != transport.ErrOffline {
		t.Fatal("expected cancellation to await the offline target", err)
	}
	// A already polled. Only the read immediately before its PUT can
	// observe B's cancellation before we cache the standalone snapshot.
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	a.core.set(`{"after":"cancel"}`)
	a.s.change.Lock()
	_, err = a.s.net.publish(ctx, state)
	a.s.change.Unlock()
	must(t, err)
	before := box.conditional
	must(t, a.s.net.poll(ctx))
	if box.conditional != before+1 {
		t.Fatal("expected a conditional hit on the new snapshot")
	}
	for _, p := range a.snapshot(t).Peers {
		if p.DeviceID == target.id && p.QueuedUpdateTarget != "" {
			t.Fatal("cached tag masked cancellation by the second primary")
		}
	}
	linkMesh(t, ctx, target, a)
	a.s.net.deliver(ctx, target.id)
	target.updater.mu.Lock()
	defer target.updater.mu.Unlock()
	if target.updater.starts != 0 {
		t.Fatal("reconnect started the canceled update")
	}
}

// Tests that inspect the result of a single pass run both phases inline.
func (n *network) maintain(ctx context.Context, state store.State, id string) {
	defer state.GroupKeys.Clear()
	if status := n.peerStatus(ctx, state, id); status != nil {
		n.reconcilePeer(ctx, state, id, *status)
	}
}

// Wait for the dispatch observed after a monitor tick, including its RPC.
func waitMaintenance(t *testing.T, n *network, id string) {
	t.Helper()
	n.mu.Lock()
	done := n.waking[id]
	n.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-n.ctx.Done():
		t.Fatal("network stopped during maintenance")
	case <-time.After(5 * time.Second):
		t.Fatal("peer maintenance did not finish")
	}
}

func TestMixedMailboxFollowerRetry(t *testing.T) {
	cfg := liveRelay(t)
	cfg.Clock = isolatedClock()
	devices := relayFollowers(t, cfg)
	low, high := devices[1], devices[2]
	if high.id < low.id {
		low, high = high, low
	}
	_, err := low.UpdateSettings(t.Context(), ConnectSettingsPatch{SyncBoxEnabled: new(false)})
	must(t, err)
	low.s.Close()
	clock, tick := monitorClock(t)
	low.s.cfg.Clock = clock
	restart(t, low, "relay")
	n := low.s.net
	awaitRegistration(t, n)
	// Let registration and a full monitor pass finish with high offline.
	tick()
	waitMaintenance(t, n, high.id)
	if n.box != nil || n.manager.Active(high.id) != nil {
		t.Fatal("expected a disconnected mesh follower")
	}
	high.enable(t, "relay")
	awaitRegistration(t, high.s.net)
	if high.s.net.box == nil {
		t.Fatal("higher-ID follower must use the mailbox")
	}
	// High never opens an idle bridge to low. Only low's periodic retry
	// can connect the two followers with the primary offline.
	tick()
	waitMaintenance(t, n, high.id)
	if s := n.manager.Active(high.id); s == nil || s.Route != transport.Relay || !s.Outbound || !s.Healthy() {
		t.Fatal("lower-ID mesh follower did not retry the higher-ID mailbox follower")
	}
}

type stalledStatus struct {
	*testSync
	stall            atomic.Bool
	entered, release chan struct{}
}

func (c *stalledStatus) Status(ctx context.Context, _ string, _ connect.SyncScope) (SyncStatus, error) {
	if c.stall.Swap(false) {
		close(c.entered)
		select {
		case <-ctx.Done():
			return SyncStatus{}, ctx.Err()
		case <-c.release:
		}
	}
	return SyncStatus{}, nil
}

func TestKeepalivePastStalledPeer(t *testing.T) {
	a, slow, healthy := forkWithFollower(t)
	// Stall the first remote in manifest order.
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	for _, m := range state.Manifest.Members {
		if m.DeviceID != a.id {
			if m.DeviceID == healthy.id {
				slow, healthy = healthy, slow
			}
			break
		}
	}
	core := &stalledStatus{testSync: slow.core, entered: make(chan struct{}), release: make(chan struct{})}
	defer close(core.release)
	slow.s.Close()
	slow.s.cfg.Sync = core
	restart(t, slow, "direct_only")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	linkMesh(t, ctx, a, slow)
	wire := linkRoute(t, ctx, a, healthy, transport.LAN)
	n := a.s.net
	session := n.manager.Active(healthy.id)
	core.stall.Store(true)
	dispatched := make(chan struct{})
	n.run(func() {
		n.maintainPeers(false)
		close(dispatched)
	})
	select {
	case <-core.entered:
	case <-ctx.Done():
		t.Fatal("first peer never received status.get")
	}
	select {
	case <-dispatched:
	case <-ctx.Done():
		t.Fatal("stalled status.get blocked the monitor")
	}
	waitMaintenance(t, n, healthy.id)
	if wire.written.Load() == 0 || n.manager.Active(healthy.id) != session || !session.Healthy() {
		t.Fatal("healthy stream missed its keepalive while another peer stalled")
	}
}

type stalledDeliveryBox struct {
	*memoryBox
	entered, release chan struct{}
}

func (b *stalledDeliveryBox) Put(ctx context.Context, id, token string, data []byte, opt relayclient.PutOptions) (string, error) {
	select {
	case <-b.release:
	default:
		close(b.entered)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-b.release:
		}
	}
	return b.memoryBox.Put(ctx, id, token, data, opt)
}

func TestKeepaliveDuringSlowDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
		// Only A's monitor advances. B cannot keep the connection alive.
		a.s.Close()
		a.s.cfg.Clock.Wait = transport.Wait
		restart(t, a, "direct_only")
		wire := linkRoute(t, t.Context(), a, b, transport.LAN)
		synctest.Wait() // Let both hello observers finish.
		n := a.s.net
		session := n.manager.Active(b.id)
		q := intent{owner: a.id, DeviceID: b.id, OperationID: store.NewOperationID().String(),
			Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
		must(t, n.queueOffline(t.Context(), q))
		box := &stalledDeliveryBox{new(memoryBox), make(chan struct{}), make(chan struct{})}
		defer close(box.release)
		n.box = box
		n.manager.SetRelay(true)

		// A manual refresh starts delivery. Only the periodic monitor
		// can keep the stream alive during the blocked mailbox PUT.
		n.wakeMonitor()
		synctest.Wait()
		select {
		case <-box.entered:
		default:
			t.Fatal("delivery never reached its mailbox write")
		}
		wire.written.Store(0)
		<-time.After(monitorInterval)
		synctest.Wait()
		if wire.written.Load() == 0 {
			t.Fatal("blocked delivery suppressed the next status.get")
		}
		// Cross the original 90s stream deadline with delivery still held.
		<-time.After(31 * time.Second)
		synctest.Wait()
		if n.manager.Active(b.id) != session || !session.Healthy() || b.updater.starts != 1 {
			t.Fatal("lost the original session or retried the in-flight update")
		}
	})
}

type pendingSaveCore struct {
	*saveCore
	dirty   atomic.Bool
	checked chan struct{}
}

func (c *pendingSaveCore) Status(ctx context.Context, groupID string, scope connect.SyncScope) (SyncStatus, error) {
	if !c.dirty.Load() {
		return SyncStatus{}, nil
	}
	select {
	case c.checked <- struct{}{}:
	default:
	}
	return c.saveCore.Status(ctx, groupID, scope)
}

func TestKeepaliveDuringBlockedSave(t *testing.T) {
	t.Run("debounced publication", func(t *testing.T) { testBlockedSave(t, false) })
	t.Run("periodic save waiting for delivery", func(t *testing.T) { testBlockedSave(t, true) })
}

func testBlockedSave(t *testing.T, delivery bool) {
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	a.s.Close()
	clock, timer := monitorTimers(t)
	core := &pendingSaveCore{saveCore: &saveCore{testSync: a.core, ack: make(chan struct{})}, checked: make(chan struct{}, 1)}
	a.s.cfg.Clock, a.s.cfg.Sync = clock, core
	a.s.cfg.SaveDebounce = time.Millisecond
	restart(t, a, "direct_only")
	first, second := timer(), timer()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if delivery {
		result, err := a.StartBatchUpdate(ctx, "stable", []string{b.id}, true)
		must(t, err)
		if !result.Devices[0].Queued {
			t.Fatal("expected an offline update")
		}
	}
	n := a.s.net
	box := &stalledDeliveryBox{new(memoryBox), make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(box.release) })
	defer release()
	n.box = box
	n.manager.SetRelay(true)
	wire := linkRoute(t, ctx, a, b, transport.LAN)
	session := n.manager.Active(b.id)
	a.core.set(`{"saved":true}`)
	core.dirty.Store(true)
	if !delivery {
		a.s.NotifyLocalChange()
	}
	// The PUT holds change, either inside the debounced save itself or
	// inside delivery when the periodic check discovers a pending save.
	select {
	case <-box.entered:
	case <-ctx.Done():
		t.Fatal("mailbox PUT did not start")
	}
	close(first)
	close(second)
	select {
	case <-core.checked:
	case <-ctx.Done():
		t.Fatal("Core did not detect the pending save")
	}
	// Only the peer monitor can rearm now. Drive its next real tick.
	next := timer()
	waitMaintenance(t, n, b.id)
	wire.written.Store(0)
	close(next)
	timer()
	waitMaintenance(t, n, b.id)
	if wire.written.Load() == 0 || n.manager.Active(b.id) != session || !session.Healthy() || core.acked.Load() {
		t.Fatal("blocked save interfered with the stream keepalive")
	}
	release()
	select {
	case <-core.ack:
	case <-ctx.Done():
		t.Fatal("save did not resume after the mailbox PUT")
	}
}

func TestContinuousSavesFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t, Config{Clock: isolatedClock()}, "primary")
		d.s.cfg.Sync = &saveCore{testSync: d.core, ack: make(chan struct{})}
		must(t, d.s.host.CreateGroup(t.Context()))
		d.enable(t, "direct_only")
		for range 10 {
			d.s.NotifyLocalChange()
			synctest.Wait()
			if d.snapshot(t).SyncRevision != 0 {
				t.Fatal("published before the debounce deadline")
			}
			<-time.After(time.Second)
		}
		synctest.Wait()
		if d.snapshot(t).SyncRevision != 1 {
			t.Fatal("continuous saves starved publication past ten seconds")
		}
	})
}

func TestLANFailover(t *testing.T) {
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.AllowedLAN = []netip.Addr{testLAN(t)}
	var elapsed atomic.Int64
	cfg.Clock.Now = func() time.Time { return time.Unix(1700000000+elapsed.Load(), 0) }
	a, b := joined(t, cfg, connect.Follower)
	a.enable(t, "relay")
	b.enable(t, "relay")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	linkRoute(t, ctx, a, b, transport.Relay)
	a.link(t, b)
	n, remote := a.s.net, b.s.net
	old := remote.stream(remote.manager.Active(a.id), nil)
	// Hold every dial slot so B's reverse connection always wins the
	// race with A's newly requested LAN dial.
	for range cap(n.wakeSlots) {
		n.wakeSlots <- struct{}{}
	}
	_, err := a.SetDeviceRoutePreference(ctx, b.id, "lan")
	must(t, err)
	select {
	case <-old.done:
	case <-ctx.Done():
		t.Fatal("old relay stream did not close")
	}
	linkRoute(t, ctx, b, a, transport.Relay)
	if s := n.manager.Active(b.id); s == nil || s.Outbound || s.Route != transport.Relay {
		t.Fatal("expected reverse relay session")
	}
	for range cap(n.wakeSlots) {
		<-n.wakeSlots
	}
	waitMaintenance(t, n, b.id)
	// The queued dial, manual refresh and periodic tick must all probe
	// the inbound relay. Three successes span the stability window.
	elapsed.Add(15)
	n.refreshPeers()
	awaitView(t, a, func(v ConnectSnapshot) bool {
		p := v.Peers[0]
		return p.LastSeenAt != nil && p.LastSeenAt.Equal(cfg.Clock.Now())
	})
	waitMaintenance(t, n, b.id)
	elapsed.Add(15)
	n.maintainPeers(false)
	waitMaintenance(t, n, b.id)
	for _, s := range []*transport.Session{n.manager.Active(b.id), remote.manager.Active(a.id)} {
		if s == nil || s.Route != transport.LAN || !s.Healthy() {
			t.Fatal("reverse relay did not upgrade to LAN at both endpoints")
		}
	}
}
