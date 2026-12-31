package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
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
	written atomic.Int64
}

func (c *meteredConn) Write(p []byte) (int, error) {
	// Record bytes before writing so synchronous net.Pipe() establishes a
	// happens-before edge before the peer reads the frame and inspects written.
	c.written.Add(int64(len(p)))
	n, err := c.Conn.Write(p)
	if n != len(p) {
		c.written.Add(int64(n - len(p)))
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
