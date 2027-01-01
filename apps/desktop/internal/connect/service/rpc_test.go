package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

func checkpoint(t *testing.T, d *device) store.State {
	t.Helper()
	s, err := d.s.host.Snapshot(t.Context())
	must(t, err)
	return s
}

func joined(t *testing.T, cfg Config, role connect.Role) (*device, *device) {
	t.Helper()
	ctx := t.Context()
	a, b := newDevice(t, cfg, "alpha"), newDevice(t, cfg, "beta")
	must(t, a.s.host.CreateGroup(ctx))
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	peer := checkpoint(t, b)
	m, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: peer.Device.Public(), Role: role, Scope: group.DefaultScope(role)})
	must(t, err)
	must(t, a.s.host.CommitManifest(ctx, m))
	if role != connect.Primary {
		clear(state.GroupWriteSecret[:])
	}
	must(t, b.s.host.Join(ctx, m, state.GroupKeys, a.id, state.Manifest))
	a.enable(t, "direct_only")
	b.enable(t, "direct_only")
	return a, b
}

func dispatch(t *testing.T, target *device, auth *crypto.Session, method connect.Method, body any) (any, error) {
	t.Helper()
	m, err := message(method, body)
	must(t, err)
	reply, err := target.s.Dispatch(t.Context(), auth, m)
	if err != nil {
		return nil, err
	}
	if reply.Method != method {
		t.Fatal("reply mismatch")
	}
	return reply.DecodeResponse()
}

func TestRPCAllowlistConsentAndIdempotence(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Follower)
	alpha, beta := checkpoint(t, a), checkpoint(t, b)
	defer alpha.GroupKeys.Clear()
	defer beta.GroupKeys.Clear()
	sender := &crypto.Session{Peer: alpha.Device.Public(), KeyGen: 1}
	follower := &crypto.Session{Peer: beta.Device.Public(), KeyGen: 1}
	for _, data := range []string{`{"device_id":"other"}`, `{"v":1,"v":2}`, `{"BAD":1}`, `{}{}`, `null`} {
		if _, err := a.s.Dispatch(ctx, follower, connect.Message{Version: 1, Method: connect.GroupLeave, Body: json.RawMessage(data)}); err == nil {
			t.Fatal("malformed leave")
		}
	}
	if _, err := dispatch(t, a, follower, "core.control", struct{}{}); err == nil {
		t.Fatal("unlisted method")
	}
	hello, err := a.s.net.hello(ctx)
	must(t, err)
	_, err = dispatch(t, b, sender, connect.SessionHello, hello)
	must(t, err)
	_, err = dispatch(t, b, sender, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	page, err := dispatch(t, a, follower, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: 1})
	must(t, err)
	if _, err = dispatch(t, a, follower, connect.GroupManifestSync, page); err != connect.NotAllowed {
		t.Fatal("follower pushed manifest", err)
	}
	must(t, b.s.host.SetLocalRemoteUpdateConsent(ctx, new(false)))
	opID := store.NewOperationID().String()
	start := connect.UpdateStartRequest{OperationID: opID, TargetVersion: "2.0.0"}
	requests := map[connect.Method]any{
		connect.UpdatePlan: connect.UpdatePlanRequest{Channel: connect.Stable}, connect.UpdateStart: start, connect.UpdateStatus: connect.UpdateStatusRequest{OperationID: opID}, connect.UpdateCancel: connect.UpdateCancelRequest{OperationID: opID},
	}
	for method, req := range requests {
		if _, err := dispatch(t, a, follower, method, req); err != connect.NotAllowed {
			t.Fatal(method, err)
		}
		if _, err := dispatch(t, b, sender, method, req); err != connect.NotAllowed {
			t.Fatal("local consent", method, err)
		}
	}
	must(t, b.s.host.SetLocalRemoteUpdateConsent(ctx, new(true)))
	_, err = dispatch(t, b, sender, connect.UpdatePlan, requests[connect.UpdatePlan])
	must(t, err)
	for range 2 {
		_, err = dispatch(t, b, sender, connect.UpdateStart, start)
		must(t, err)
	}
	if b.updater.starts != 1 {
		t.Fatal("duplicate update")
	}
	start.TargetVersion = "3.0.0"
	if _, err = dispatch(t, b, sender, connect.UpdateStart, start); err == nil {
		t.Fatal("idempotency mismatch")
	}
	start.TargetVersion = "https://untrusted.test/pkg"
	if _, err = dispatch(t, b, sender, connect.UpdateStart, start); err != connect.InvalidFrame {
		t.Fatal("untrusted installer input")
	}
	_, err = dispatch(t, b, sender, connect.UpdateStatus, requests[connect.UpdateStatus])
	must(t, err)
	_, err = dispatch(t, b, sender, connect.UpdateCancel, requests[connect.UpdateCancel])
	must(t, err)

	_, err = dispatch(t, a, follower, connect.SyncHead, connect.SyncHeadRequest{})
	must(t, err)
	p, err := dispatch(t, a, follower, connect.SyncPull, connect.SyncPullRequest{KeyGen: 1})
	must(t, err)
	if _, err = dispatch(t, a, follower, connect.SyncPush, p); err != connect.NotAllowed {
		t.Fatal("follower wrote snapshot")
	}
	_, err = dispatch(t, b, sender, connect.SyncPush, p)
	must(t, err)
	if _, err = dispatch(t, b, sender, connect.SyncPush, p); err != connect.StaleRevision {
		t.Fatal("replay accepted")
	}
	_, err = dispatch(t, a, follower, connect.GroupLeave, connect.GroupLeaveRequest{})
	must(t, err)
	if a.snapshot(t).KeyGen != 2 || len(a.snapshot(t).Peers) != 0 {
		t.Fatal("leave targeted wrong device")
	}
	if _, err = dispatch(t, a, follower, connect.StatusGet, connect.StatusGetRequest{}); err == nil {
		t.Fatal("old key authorized")
	}
}

func TestManifestRekeyAndMigrationIsolation(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Follower)
	alpha, beta := checkpoint(t, a), checkpoint(t, b)
	defer alpha.GroupKeys.Clear()
	defer beta.GroupKeys.Clear()
	sender := &crypto.Session{Peer: alpha.Device.Public(), KeyGen: 1}
	_, err := a.SetDeviceRole(ctx, b.id, "restricted", nil)
	must(t, err)
	page, err := a.s.host.ManifestPage(ctx, 2)
	must(t, err)
	_, err = dispatch(t, b, sender, connect.GroupManifestSync, page)
	must(t, err)
	if b.snapshot(t).LocalRole != connect.Restricted {
		t.Fatal("missing signed edit")
	}
	beacon, err := a.s.host.Rekey(ctx)
	must(t, err)
	migration := &crypto.Session{Peer: beta.Device.Public(), KeyGen: 2, MigrationOnly: true}
	hello, err := b.s.net.hello(ctx)
	must(t, err)
	blocked := map[connect.Method]any{
		connect.SessionHello: hello, connect.StatusGet: struct{}{}, connect.SyncHead: struct{}{}, connect.SyncPull: connect.SyncPullRequest{KeyGen: 1}, connect.GroupLeave: struct{}{}, connect.UpdatePlan: connect.UpdatePlanRequest{Channel: connect.Stable}, connect.GroupRekey: beacon, connect.GroupManifestSync: page,
	}
	for method, req := range blocked {
		if _, err := dispatch(t, a, migration, method, req); err != connect.NotAllowed {
			t.Fatal("migration authorization", method, err)
		}
	}
	msg, err := message(connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: 2})
	must(t, err)
	_, compact, err := a.s.net.dispatch(ctx, migration, msg)
	must(t, err)
	if compact == nil || !compact.FitsPeerFrame() || compact.Manifest.KeyGen != 2 {
		t.Fatal("missing compact transition")
	}
	_, err = dispatch(t, b, sender, connect.GroupRekey, beacon)
	must(t, err)
	if b.snapshot(t).KeyGen != 2 {
		t.Fatal("rekey not applied")
	}
}

func TestRestrictedProposalAndSnapshot(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{}, connect.Restricted)
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	alpha := checkpoint(t, a)
	defer alpha.GroupKeys.Clear()
	auth := &crypto.Session{Peer: alpha.Device.Public(), KeyGen: 1}
	a.core.set(`{"secret":"sensitive-content"}`)
	pkg, err := a.s.net.publish(ctx, alpha)
	must(t, err)
	bad := pkg
	bad.Sealed = bytes.Clone(pkg.Sealed)
	bad.Sealed[0] ^= 1
	if _, err := dispatch(t, b, auth, connect.SyncPush, bad); err == nil {
		t.Fatal("tampered package accepted")
	}
	_, err = dispatch(t, b, auth, connect.SyncPush, pkg)
	must(t, err)
	snap := b.snapshot(t)
	if snap.LocalAllowRemoteUpdate || len(snap.PendingSyncProposals) != 1 || b.core.applied != 0 {
		t.Fatal("review policy")
	}
	first := snap.PendingSyncProposals[0].ProposalID
	pkg, err = a.s.net.publish(ctx, alpha)
	must(t, err)
	_, err = dispatch(t, b, auth, connect.SyncPush, pkg)
	must(t, err)
	if _, err = b.ResolveSyncProposal(ctx, first, true); err == nil {
		t.Fatal("stale approval")
	}
	snap = b.snapshot(t)
	_, err = b.ResolveSyncProposal(ctx, snap.PendingSyncProposals[0].ProposalID, false)
	must(t, err)
	if b.core.applied != 0 || len(b.snapshot(t).PendingSyncProposals) != 0 {
		t.Fatal("decline mutated core")
	}
	pkg, err = a.s.net.publish(ctx, alpha)
	must(t, err)
	_, err = dispatch(t, b, auth, connect.SyncPush, pkg)
	must(t, err)
	snap = b.snapshot(t)
	_, err = b.ResolveSyncProposal(ctx, snap.PendingSyncProposals[0].ProposalID, true)
	must(t, err)
	if b.core.applied != 1 || b.core.scope.Credentials || b.core.scope.Tokens {
		t.Fatal("scope lost")
	}
	box, err := boxFor(alpha)
	must(t, err)
	route := rendezvous(alpha.GroupKey, a.id)
	route.register, err = a.s.host.RegistrationToken(ctx, alpha.Manifest.GroupID, 1)
	must(t, err)
	for _, v := range []ConnectSnapshot{snap, a.snapshot(t)} {
		data, err := json.Marshal(v)
		must(t, err)
		for _, secret := range []string{hex.EncodeToString(alpha.GroupKey[:]), encode(alpha.GroupWriteSecret[:]), box.read, box.write, route.register, route.dial, route.route, "sensitive-content", "private_key", "group_sync_key", "write_token", "sealed", "identity_key"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("snapshot leaked sensitive material")
			}
		}
		fields(t, data, "enabled paused forget_pending review_required keystore_locked local_key_file_fallback local_device_id local_fingerprint local_device_name local_role local_channel local_version group_id group_generation key_gen sync_revision auto_sync_on_save sync_box_enabled sync_box_revision local_allow_remote_update local_allow_remote_input_approval local_confirm_before_sync local_scope transports peers pending_sync_proposals pending_pair activities")
		p, err := json.Marshal(v.Peers[0])
		must(t, err)
		fields(t, p, "device_id fingerprint name platform arch version channel role online active_route preferred_route routes install_capability busy_requests allow_remote_update synced_revision scope update_state update_target queued_update_target last_seen_at")
	}
	if reflect.TypeOf(b.Bridge).NumMethod() != 20 {
		t.Fatal("unexpected bridge method surface")
	}
	if err := fmt.Errorf("sync payload: %w", connect.InvalidFrame); safe(err) != connect.InvalidFrame || wireError(err) != connect.InvalidFrame {
		t.Fatal("wrapped frame error lost its public code")
	}
	if safe(errors.New("private diagnostic")) != connect.VerifyFailed {
		t.Fatal("unsafe diagnostic")
	}
}

func fields(t *testing.T, data []byte, names string) {
	t.Helper()
	var fields map[string]json.RawMessage
	must(t, json.Unmarshal(data, &fields))
	for _, name := range strings.Fields(names) {
		if _, ok := fields[name]; !ok {
			t.Error("missing field", name)
		}
		delete(fields, name)
	}
	if len(fields) != 0 {
		t.Fatal("extra fields")
	}
}

func TestOfflineExpiryAndDirectMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	cfg := Config{AllowedLAN: []netip.Addr{testLAN(t)}}
	cfg.Clock.Now = func() time.Time { return time.Unix(0, now.Load()) }
	a, b := joined(t, cfg, connect.Follower)
	batch, err := a.StartBatchUpdate(ctx, "same_version", []string{b.id}, true)
	must(t, err)
	if !batch.Devices[0].Queued || a.snapshot(t).Peers[0].QueuedUpdateTarget == "" {
		t.Fatal("not queued")
	}
	now.Add(int64(24 * time.Hour))
	a.s.net.deliver(ctx, b.id)
	if a.snapshot(t).Peers[0].QueuedUpdateTarget != "" || b.updater.starts != 0 {
		t.Fatal("expired intent delivered")
	}
	_, err = a.ManualRekey(ctx)
	must(t, err)
	b.link(t, a)
	_, err = b.s.net.call(ctx, a.id, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	if b.snapshot(t).KeyGen != 2 || b.s.net.manager.Active(a.id).MigrationOnly {
		t.Fatal("no current-key reconnection")
	}
}

func TestDirectInviteAndCancellation(t *testing.T) {
	cfg := Config{AllowedLAN: []netip.Addr{testLAN(t)}}
	a, b := newDevice(t, cfg, "source"), newDevice(t, cfg, "target")
	a.enable(t, "direct_only")
	b.enable(t, "direct_only")
	ctx := t.Context()
	view, err := a.StartPairInvite(ctx, "follower", group.DefaultScope(connect.Follower))
	must(t, err)
	if !strings.Contains(view.URI, "addr=") || strings.Contains(view.URI, "room=") {
		t.Fatal("invalid direct ticket")
	}
	_, err = a.CancelPair(ctx)
	must(t, err)
	if a.snapshot(t).PendingPair != nil {
		t.Fatal("lingering invite")
	}
	// Pair confirmation and the first background Mesh delivery can finish
	// in either order. Observe the applied watermark before reading Core.
	applied := make(chan uint64, 1)
	b.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		if v.SyncRevision != 0 {
			select {
			case applied <- v.SyncRevision:
			default:
			}
		}
	})
	pair(t, a, b, connect.Follower)
	select {
	case revision := <-applied:
		if revision != 1 {
			t.Fatal("unexpected first Mesh revision", revision)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("initial Mesh sync did not apply")
	}
	b.core.check(t, `{"doc":"source"}`)
	a.core.set(`{"doc":"next"}`)
	_, err = a.SyncNow(ctx, b.id)
	must(t, err)
	b.core.check(t, `{"doc":"next"}`)
}

func TestRenameDeviceLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	linkMesh(t, ctx, a, b)
	for _, name := range []string{"  ", "bad\nname", strings.Repeat("名", 41)} {
		if _, err := a.RenameDevice(ctx, b.id, name); err != connect.InvalidFrame {
			t.Fatal("invalid name", err)
		}
	}
	if _, err := a.RenameDevice(ctx, "", "Work"); err != connect.InvalidFrame {
		t.Fatal("empty id", err)
	}
	if _, err := b.RenameDevice(ctx, b.id, "Work"); err != connect.NotAllowed {
		t.Fatal("follower", err)
	}
	v, err := a.RenameDevice(ctx, a.id, "  Home  ")
	must(t, err)
	if v.LocalDeviceName != "Home" || b.snapshot(t).Peers[0].Name != "Home" {
		t.Fatal("primary name did not propagate")
	}
	v, err = a.RenameDevice(ctx, b.id, "Work")
	must(t, err)
	if v.Peers[0].Name != "Work" || b.snapshot(t).LocalDeviceName != "Work" {
		t.Fatal("peer name did not propagate")
	}
	same, err := a.RenameDevice(ctx, b.id, " Work ")
	must(t, err)
	if same.GroupGeneration != v.GroupGeneration || same.KeyGen != v.KeyGen {
		t.Fatal("no-op changed group")
	}
}

func TestPeerRevisionFollowsKeyGeneration(t *testing.T) {
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	state := checkpoint(t, b)
	defer state.GroupKeys.Clear()
	peer := state.Device.Public()
	old := connect.SessionHelloRequest{KeyGen: state.Manifest.KeyGen, SyncRevision: 9}
	a.s.seen(peer, old)
	if a.snapshot(t).Peers[0].SyncedRevision != 9 {
		t.Fatal("missing current peer revision")
	}
	v, err := a.ManualRekey(t.Context())
	must(t, err)
	if v.KeyGen <= old.KeyGen || v.Peers[0].SyncedRevision != 0 {
		t.Fatal("rekey retained old peer revision")
	}
	a.s.seen(peer, old)
	if a.snapshot(t).Peers[0].SyncedRevision != 0 {
		t.Fatal("late status restored old peer revision")
	}
	a.s.seen(peer, connect.SessionHelloRequest{KeyGen: v.KeyGen, SyncRevision: 1})
	if a.snapshot(t).Peers[0].SyncedRevision != 1 {
		t.Fatal("missing peer revision after rekey")
	}
	next := checkpoint(t, a)
	defer next.GroupKeys.Clear()
	a.s.net.resetGroup(next.Manifest, true)
	if a.snapshot(t).Peers[0].SyncedRevision != 0 {
		t.Fatal("replacement key retained old peer revision")
	}
}
