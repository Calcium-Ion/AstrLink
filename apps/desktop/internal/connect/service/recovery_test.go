package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func restart(t *testing.T, d *device, mode string) {
	t.Helper()
	cfg := d.s.cfg
	d.s.Close()
	s, err := New(cfg)
	must(t, err)
	t.Cleanup(s.Close)
	d.Bridge = s.Bridge()
	d.enable(t, mode)
}

type reviewCore struct {
	*testSync
	previews, acks  int
	stale           bool
	groupID, digest string
	acked           SyncExport
}

func (*reviewCore) Status(context.Context, string, connect.SyncScope) (SyncStatus, error) {
	return SyncStatus{Revision: 99999}, nil
}

func (c *reviewCore) AckExport(_ context.Context, out SyncExport) error {
	out.DocumentJSON = bytes.Clone(out.DocumentJSON)
	c.acked = out
	c.acks++
	return nil
}

func (c *reviewCore) Preview(context.Context, string, connect.SyncScope, json.RawMessage) (Preview, error) {
	c.previews++
	if c.stale {
		return Preview{ApprovalDigest: "old"}, nil
	}
	return Preview{ApprovalDigest: "fresh"}, nil
}

func (c *reviewCore) Apply(ctx context.Context, s connect.SyncScope, doc json.RawMessage, tag, groupID, digest string) error {
	c.groupID = groupID
	c.digest = digest
	if c.stale {
		c.stale = false
		return ErrStaleApproval
	}
	return c.testSync.Apply(ctx, s, doc, tag, groupID, digest)
}

func TestDurableReviewAfterRestartAndRemoteRoleEdit(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Restricted)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	auth := &crypto.Session{Peer: state.Device.Public(), KeyGen: 1}
	original := b.s.net
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true), AutoSyncOnSave: new(false)})
	must(t, err)
	if original != b.s.net {
		t.Fatal("restarted transport for local policy change")
	}
	pkg, err := a.s.net.publish(ctx, state)
	must(t, err)
	_, err = dispatch(t, b, auth, connect.SyncPush, pkg)
	must(t, err)
	core := &reviewCore{testSync: b.core, stale: true}
	b.s.Close()
	b.s.cfg.Sync = core
	restart(t, b, "direct_only")
	snap := b.snapshot(t)
	if !snap.LocalConfirmBeforeSync || snap.AutoSyncOnSave || snap.SyncRevision != 0 || len(snap.PendingSyncProposals) != 1 || b.core.applied != 0 {
		t.Fatal("consent lost during recovery")
	}
	id := snap.PendingSyncProposals[0].ProposalID
	if _, err = b.ResolveSyncProposal(ctx, id, true); err != connect.StaleRevision || core.digest != "old" {
		t.Fatal("stale approval accepted", err)
	}
	id2 := b.snapshot(t).PendingSyncProposals[0].ProposalID
	if id == id2 || core.previews != 2 {
		t.Fatal("missing fresh preview")
	}
	_, err = b.ResolveSyncProposal(ctx, id2, true)
	must(t, err)
	if core.digest != "fresh" || core.groupID != state.Manifest.GroupID || b.core.applied != 1 {
		t.Fatal("approval did not bind to group and preview")
	}
	_, err = a.SetDeviceRole(ctx, b.id, "follower", nil)
	must(t, err)
	next := checkpoint(t, a)
	defer next.GroupKeys.Clear()
	if next.Manifest.KeyGen != 1 {
		t.Fatal("unexpected rotation")
	}
	must(t, b.s.host.CommitAuthorizedManifest(ctx, state.Device.Public(), state.Manifest.Generation, next.Manifest))
	pkg, err = a.s.net.publish(ctx, next)
	must(t, err)
	_, err = dispatch(t, b, auth, connect.SyncPush, pkg)
	must(t, err)
	snap = b.snapshot(t)
	if snap.LocalRole != connect.Follower || len(snap.PendingSyncProposals) != 1 || b.core.applied != 1 {
		t.Fatal("remote role edit bypassed consent")
	}
	_, err = b.ResolveSyncProposal(ctx, snap.PendingSyncProposals[0].ProposalID, false)
	must(t, err)
	if b.snapshot(t).SyncRevision != 2 {
		t.Fatal("decline did not consume revision")
	}
	restart(t, b, "direct_only")
	if b.snapshot(t).SyncRevision != 2 || b.core.applied != 1 {
		t.Fatal("global core revision used instead of authenticated watermark")
	}
}

func TestClearLocalRoleOverrideAndPrivateRegistration(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Primary)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	t1, err := a.s.host.RegistrationToken(ctx, st.Manifest.GroupID, 1)
	must(t, err)
	t2, err := b.s.host.RegistrationToken(ctx, st.Manifest.GroupID, 1)
	must(t, err)
	if t1 == t2 || t1 == "" {
		t.Fatal("shared registration capability")
	}
	_, err = a.SetDeviceScope(ctx, a.id, group.DefaultScope(connect.Primary))
	must(t, err)
	v, err := a.SetDeviceRole(ctx, a.id, "restricted", nil)
	must(t, err)
	me, err := a.s.host.Peer(ctx, a.id)
	must(t, err)
	if v.LocalScope.Credentials || v.LocalScope.Tokens || me.ScopeOverride != nil {
		t.Fatal("previous local override survived role change")
	}
}

func TestFailedReservationAndOfficialMode(t *testing.T) {
	ctx := t.Context()
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	raw := "ws://" + server.Addr().String()
	server.Close()
	tunnel, err := relayclient.NewTunnelClient(raw, relayclient.WithLoopbackForTest(nil))
	must(t, err)
	d := newDevice(t, Config{Tunnel: tunnel}, "local")
	d.enable(t, "direct_only")
	_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{SyncBoxEnabled: new(false)})
	must(t, err)
	v, err := d.Enable(ctx, "relay")
	must(t, err)
	if v.Transports.RelayMode != "official" || v.Transports.CustomRelayURL != "" || d.s.net.tunnel != tunnel {
		t.Fatal("relay selection mismatch")
	}
	if _, err = d.StartPairInvite(ctx, "follower", group.DefaultScope(connect.Follower)); err == nil {
		t.Fatal("reservation should fail")
	}
	if d.snapshot(t).GroupGeneration != 0 || d.snapshot(t).PendingPair != nil {
		t.Fatal("persisted a group before a successful reservation")
	}
}

func TestEnablePreservesCustomRelayAcrossResumeAndRestart(t *testing.T) {
	ctx := t.Context()
	official, err := relayclient.NewTunnelClient("wss://official.example")
	must(t, err)
	box, err := relayclient.NewBoxClient("wss://official.example")
	must(t, err)
	d := newDevice(t, Config{Tunnel: official, Box: box}, "local")
	const endpoint = "wss://custom.example:8443"
	_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{RelayMode: new("custom"), CustomRelayURL: new(endpoint)})
	must(t, err)
	check := func() {
		t.Helper()
		v := d.snapshot(t).Transports
		n := d.s.net
		if !v.Relay || v.RelayMode != "custom" || v.CustomRelayURL != endpoint || v != n.options.TransportSettings || n.tunnel == nil || n.tunnel == official || n.box == nil || n.box == box {
			t.Fatal("saved relay endpoint and active clients disagree")
		}
	}
	d.enable(t, "relay")
	check()
	d.enable(t, "direct_only")
	if d.s.net.tunnel != nil || d.s.net.box != nil {
		t.Fatal("direct-only retained clients")
	}
	d.enable(t, "relay")
	check()
	_, err = d.Disable(ctx, false)
	must(t, err)
	restart(t, d, "relay")
	check()
	_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{RelayMode: new("official")})
	must(t, err)
	d.enable(t, "relay")
	if d.snapshot(t).Transports.RelayMode != "official" || d.s.net.tunnel != official || d.s.net.box != box {
		t.Fatal("explicit official selection was ignored")
	}
}

func TestEnableDefaultsEmptyRelayMode(t *testing.T) {
	tunnel, err := relayclient.NewTunnelClient("wss://official.example")
	must(t, err)
	d := newDevice(t, Config{Tunnel: tunnel}, "local")
	must(t, d.s.host.SaveSettings(t.Context(), store.LocalSettings{}, nil, nil))
	restart(t, d, "relay")
	if d.snapshot(t).Transports.RelayMode != "official" || d.s.net.tunnel != tunnel {
		t.Fatal("missing official default")
	}
}

type receiptUpdater struct {
	*testUpdates
	receipt connect.UpdateStatusResponse
	busy    bool
	life    context.Context
}

func (u *receiptUpdater) LastResult() (connect.UpdateStatusResponse, error) { return u.receipt, nil }
func (u *receiptUpdater) RequestRemoteUpdate(ctx context.Context, r connect.UpdateStartRequest) (connect.UpdateStartResponse, error) {
	if u.busy {
		return connect.UpdateStartResponse{}, connect.Busy
	}
	u.life = ctx
	return u.testUpdates.RequestRemoteUpdate(ctx, r)
}

func TestHostUpdateLifetimeBusyAndReceipt(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Follower)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	auth := &crypto.Session{Peer: state.Device.Public(), KeyGen: 1}
	u := &receiptUpdater{testUpdates: b.updater, busy: true}
	b.s.Close()
	b.s.cfg.Updater = u
	restart(t, b, "direct_only")
	id := store.NewOperationID()
	req := connect.UpdateStartRequest{OperationID: id.String(), TargetVersion: "2.0.0"}
	if _, err := dispatch(t, b, auth, connect.UpdateStart, req); err != connect.Busy {
		t.Fatal("masked busy", err)
	}
	u.busy = false
	_, err := dispatch(t, b, auth, connect.UpdateStart, req)
	must(t, err)
	_, err = b.UpdateSettings(ctx, ConnectSettingsPatch{Discovery: new(true)})
	must(t, err)
	if u.life == nil || u.life.Err() != nil {
		t.Fatal("settings canceled update")
	}
	restart(t, b, "direct_only")
	_, err = dispatch(t, b, auth, connect.UpdateStart, req)
	must(t, err)
	if u.starts != 1 || b.s.operations[id.String()].claim == (store.ClaimID{}) {
		t.Fatal("lost pending claim")
	}
	u.receipt = connect.UpdateStatusResponse{OperationID: id.String(), Status: connect.OperationSucceeded}
	restart(t, b, "direct_only")
	v, err := dispatch(t, b, auth, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: id.String()})
	must(t, err)
	if v.(*connect.UpdateStatusResponse).Status != connect.OperationSucceeded {
		t.Fatal("startup receipt not reconciled")
	}
}

func TestSettingsOnLiveSessionAndNICRetirement(t *testing.T) {
	ip := testLAN(t)
	var up atomic.Bool
	up.Store(true)
	cfg := Config{AllowedLAN: []netip.Addr{ip}, Interfaces: func() ([]transport.Interface, error) {
		if !up.Load() {
			return nil, nil
		}
		return transport.SystemInterfaces()
	}}
	a, b := joined(t, cfg, connect.Follower)
	a.link(t, b)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	active := a.s.net.manager.Active(b.id)
	l := a.s.net.currentListeners()[0]
	_, err = a.StartPairInvite(ctx, "restricted", group.DefaultScope(connect.Restricted))
	must(t, err)
	_, err = a.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false), LocalConfirmBeforeSync: new(true)})
	must(t, err)
	if active == nil || a.s.net.manager.Active(b.id) != active || l != a.s.net.currentListeners()[0] || a.snapshot(t).PendingPair == nil {
		t.Fatal("policy update interrupted pairing or transport")
	}
	up.Store(false)
	a.s.net.refreshInterfaces()
	if a.s.net.manager.Active(b.id) != nil || len(a.s.net.currentListeners()) != 0 {
		t.Fatal("untrusted binding remained active")
	}
	up.Store(true)
	a.s.net.refreshInterfaces()
	if len(a.s.net.currentListeners()) != 1 {
		t.Fatal("listener did not recover")
	}
}

func TestConcurrentCallsAndInboundRekey(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	a, b := joined(t, Config{AllowedLAN: []netip.Addr{testLAN(t)}}, connect.Primary)
	a.link(t, b)
	b.link(t, a)
	start := make(chan struct{})
	done := make(chan error, 2)
	var wg sync.WaitGroup
	for _, pair := range [][2]*device{{a, b}, {b, a}} {
		wg.Go(func() {
			<-start
			_, err := pair[0].s.net.call(ctx, pair[1].id, connect.StatusGet, connect.StatusGetRequest{})
			done <- err
		})
	}
	close(start)
	for range 2 {
		select {
		case err := <-done:
			must(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	wg.Wait()
	x, y := a.s.net.manager.Active(b.id), b.s.net.manager.Active(a.id)
	if x == nil || y == nil || x.Outbound == y.Outbound {
		t.Fatal("crossed sessions canceled each other")
	}
	if x.Outbound {
		a, b = b, a
	}
	_, err := a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	if a.s.net.manager.Active(b.id).Outbound {
		t.Fatal("redialed working inbound")
	}
	_, err = a.ManualRekey(ctx)
	must(t, err)
	if b.snapshot(t).KeyGen != 2 {
		t.Fatal("returned before inbound rekey delivery")
	}
}

func TestIntentSkewAndNames(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, strategy := range []string{"native", "stable", "preview", "match"} {
		q := intent{DeviceID: "test", Target: "1.2.3", OperationID: store.NewOperationID().String(), Strategy: strategy, Expires: now.Add(intentTTL + time.Second).Unix()}
		if !q.valid(now) {
			t.Fatal("valid intent dropped", strategy)
		}
		if q.valid(now.Add(-5*time.Minute)) || q.valid(time.Unix(q.Expires, 0)) {
			t.Fatal("invalid skew/expiry accepted")
		}
	}
}

func TestLocalSettingsRejectInvalidPatch(t *testing.T) {
	a, _ := joined(t, Config{}, connect.Primary)
	if _, err := a.UpdateSettings(t.Context(), ConnectSettingsPatch{CustomRelayURL: new("wss://x.localhost")}); !errors.Is(err, connect.InvalidFrame) {
		t.Fatal("unsafe relay setting")
	}
}

func TestInboundHelloCatchUpAndLeave(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cfg := Config{AllowedLAN: []netip.Addr{testLAN(t)}, Clock: isolatedClock()}
	a, b := joined(t, cfg, connect.Follower)
	// Only the follower can initiate. It starts two manifest steps behind.
	for _, role := range []string{"restricted", "follower"} {
		_, err := a.SetDeviceRole(ctx, b.id, role, nil)
		must(t, err)
	}
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	_, err := a.s.net.publish(ctx, state)
	must(t, err)
	fresh, err := store.Open(ctx, t.TempDir(), "fresh", &testVault{})
	must(t, err)
	t.Cleanup(func() { fresh.Close() })
	b.s.cfg.ResetStore = func(context.Context) (*store.Store, error) { return fresh, nil }
	events := make(chan struct{}, 1)
	b.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		if v.GroupGeneration == state.Manifest.Generation && v.SyncRevision == 1 {
			select {
			case events <- struct{}{}:
			default:
			}
		}
	})
	b.link(t, a)
	_, err = b.s.net.call(ctx, a.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	select {
	case <-events:
	case <-ctx.Done():
		t.Fatal("inbound catch-up stalled")
	}
	b.core.check(t, `{"doc":"alpha"}`)
	if active := a.s.net.manager.Active(b.id); active == nil || active.Outbound {
		t.Fatal("lost inbound route during history catch-up")
	}
	old := b.id
	v, err := b.Disable(ctx, true)
	must(t, err)
	if v.Enabled || v.GroupID != "" || v.LocalDeviceID == old {
		t.Fatal("failed to clear pairing")
	}
	if a.snapshot(t).KeyGen != 2 || len(a.snapshot(t).Peers) != 0 {
		t.Fatal("departing peer failed to send authenticated leave")
	}
}

func TestMeshBaselineAndRouteRotation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cfg := Config{AllowedLAN: []netip.Addr{testLAN(t)}, Clock: transport.Clock{Wait: func(ctx context.Context, d time.Duration) error {
		if d < time.Second {
			return ctx.Err()
		}
		<-ctx.Done()
		return ctx.Err()
	}}}
	a, b := joined(t, cfg, connect.Follower)
	core := &reviewCore{testSync: a.core}
	a.s.Close()
	a.s.cfg.Sync = core
	restart(t, a, "direct_only")
	if _, err := a.SyncNow(ctx, b.id); err == nil || core.acks != 0 {
		t.Fatal("advanced baseline on failed Mesh publication")
	}
	addr := b.s.net.currentListeners()[0].Address()
	stale, err := net.Listen("tcp", netip.AddrPortFrom(addr.Addr(), 0).String())
	must(t, err)
	bad := stale.Addr().(*net.TCPAddr).AddrPort()
	stale.Close()
	must(t, a.s.host.UpdatePeerRoutes(ctx, b.id, []netip.AddrPort{bad, addr}, time.Time{}))
	result, err := a.SyncNow(ctx, b.id)
	must(t, err)
	peer, err := a.s.host.Peer(ctx, b.id)
	must(t, err)
	if peer.Routes[0] != addr || core.acks != 1 || core.acked.ExportID != "core-export" || core.acked.Revision != 17 || result.Revision != 2 {
		t.Fatal("working address or published baseline lost")
	}
}

func TestFailedIncomingSessionIsRecorded(t *testing.T) {
	a, _ := joined(t, Config{}, connect.Follower)
	outside, inside := net.Pipe()
	outside.Close()
	a.s.net.serve(inside, transport.LAN)
	for _, e := range a.snapshot(t).Activities {
		if e.Kind == store.SessionRejected {
			return
		}
	}
	t.Fatal("missing rejected handshake activity")
}

type heldUpdater struct {
	*testUpdates
	entered chan context.Context
	release chan struct{}
	done    chan struct{}
}

func (u *heldUpdater) RequestRemoteUpdate(ctx context.Context, v connect.UpdateStartRequest) (connect.UpdateStartResponse, error) {
	defer close(u.done)
	u.entered <- ctx
	select {
	case <-ctx.Done():
		return connect.UpdateStartResponse{}, ctx.Err()
	case <-u.release:
		return u.testUpdates.RequestRemoteUpdate(ctx, v)
	}
}

func TestAcceptedJobDoesNotBlockSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	a, b := joined(t, Config{}, connect.Follower)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	auth := &crypto.Session{Peer: st.Device.Public(), KeyGen: 1}
	u := &heldUpdater{b.updater, make(chan context.Context, 1), make(chan struct{}), make(chan struct{})}
	b.s.Close()
	b.s.cfg.Updater = u
	restart(t, b, "direct_only")
	req, err := message(connect.UpdateStart, connect.UpdateStartRequest{OperationID: store.NewOperationID().String(), TargetVersion: "2.0.0"})
	must(t, err)
	replies := make(chan error, 1)
	go func() { _, err := b.s.Dispatch(ctx, auth, req); replies <- err }()
	var life context.Context
	select {
	case life = <-u.entered:
	case err := <-replies:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	reload := make(chan error, 1)
	go func() { _, err := b.UpdateSettings(ctx, ConnectSettingsPatch{Discovery: new(true)}); reload <- err }()
	select {
	case err := <-reload:
		must(t, err)
	case <-life.Done():
		t.Fatal("host context canceled on reload")
	case <-ctx.Done():
		t.Fatal("reload blocked on admission")
	}
	close(u.release)
	select {
	case <-u.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if life.Err() != nil || u.starts != 1 {
		t.Fatal("accepted work interrupted")
	}
	select {
	case <-replies:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestStartupFailsInterruptedClaim(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	auth := &crypto.Session{Peer: state.Device.Public(), KeyGen: state.Manifest.KeyGen}
	id := store.NewOperationID()
	req := connect.UpdateStartRequest{OperationID: id.String(), TargetVersion: "2.0.0"}
	_, _, created, err := b.s.host.AuthorizeAndBeginOperation(ctx, auth, req)
	must(t, err)
	if !created {
		t.Fatal("missing claim")
	}
	b.s.Close()
	b.s.cfg.Updater = &receiptUpdater{testUpdates: b.updater, receipt: connect.UpdateStatusResponse{OperationID: store.NewOperationID().String(), Status: connect.OperationSucceeded}}
	restart(t, b, "direct_only")
	status, _, err := b.s.host.Operation(ctx, id)
	must(t, err)
	v, err := dispatch(t, b, auth, connect.UpdateStart, req)
	must(t, err)
	if status != store.Failed || v.(*connect.UpdateStartResponse).Status != connect.OperationFailed || b.updater.starts != 0 {
		t.Fatal("interrupted update remained live or restarted")
	}
}

func TestOfflineQueueMailboxFailureCannotDeliver(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	mailbox, err := boxFor(state)
	must(t, err)
	box := &memoryBox{failID: mailbox.id}
	useBox(a, box)
	result, err := a.StartBatchUpdate(ctx, "native", []string{b.id}, true)
	must(t, err)
	item := result.Devices[0]
	if item.Error == "" || item.Queued || item.State == "queued" || a.snapshot(t).Peers[0].QueuedUpdateTarget != "" {
		t.Fatal("failed intent remained eligible for delivery")
	}
	box.failID = ""
	linkMesh(t, ctx, a, b)
	a.s.net.deliver(ctx, b.id)
	b.updater.mu.Lock()
	defer b.updater.mu.Unlock()
	if b.updater.starts != 0 {
		t.Fatal("failed intent executed")
	}
}

func TestMatchPlanRejectsDifferentRelease(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	linkMesh(t, ctx, a, b)
	for _, strategy := range []string{"match", "same_version"} {
		plan, err := a.PlanBatchUpdate(ctx, strategy, []string{b.id})
		must(t, err)
		if plan.Devices[0].Error != connect.UnsupportedInstall {
			t.Fatal("silently replaced an unavailable target")
		}
	}
}

func TestRelayErrorsAndInvalidDeploymentOverride(t *testing.T) {
	for err, want := range map[error]error{relayclient.ErrUnavailable: connect.RelayUnavailable, relayclient.ErrRoomTaken: connect.RelayRoomTaken, relayclient.ErrRateLimited: connect.RateLimited} {
		if safe(safe(fmt.Errorf("private diagnostic: %w", err))) != want {
			t.Fatal("relay code was lost")
		}
	}
	d := newDevice(t, Config{RelayURL: "wss://private@relay.invalid"}, "local")
	if _, err := d.Enable(t.Context(), "relay"); !errors.Is(err, connect.RelayUnavailable) {
		t.Fatal("malformed official relay not isolated")
	}
	d.enable(t, "direct_only")
	_, err := d.UpdateSettings(t.Context(), ConnectSettingsPatch{RelayMode: new("custom"), CustomRelayURL: new("wss://relay.example.org")})
	must(t, err)
	d.enable(t, "relay")
}
