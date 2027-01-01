package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type memoryBox struct {
	mu                             sync.Mutex
	data                           map[string]relayclient.Object
	barrier                        chan struct{}
	writes, conditional, conflicts int
	failID                         string
	retry                          int
}

func (*memoryBox) CloseIdleConnections() {}

func (b *memoryBox) Head(ctx context.Context, id, token string) (relayclient.Metadata, error) {
	obj, err := b.Get(ctx, id, token, "")
	return obj.Metadata, err
}

func (b *memoryBox) Get(_ context.Context, id, token, etag string) (relayclient.Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	obj, ok := b.data[id]
	if !ok {
		return relayclient.Object{}, relayclient.ErrNotFound
	}
	if etag == obj.ETag {
		b.conditional++
		return relayclient.Object{}, relayclient.ErrNotModified
	}
	return obj, nil
}

func (b *memoryBox) Put(ctx context.Context, id, token string, data []byte, opt relayclient.PutOptions) (string, error) {
	b.mu.Lock()
	b.writes++
	if b.barrier != nil && b.writes <= 2 {
		ch := b.barrier
		if b.writes == 2 {
			close(ch)
		}
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		b.mu.Lock()
	}
	defer b.mu.Unlock()
	if b.failID == id {
		return "", relayclient.ErrUnavailable
	}
	if b.retry > 0 {
		b.retry--
		return "", relayclient.ErrConflict
	}
	if b.data == nil {
		b.data = make(map[string]relayclient.Object)
	}
	if b.data[id].ETag != opt.IfMatch {
		b.conflicts++
		return "", relayclient.ErrConflict
	}
	if opt.IfMatch == "" && opt.ReadTokenHash == "" {
		return "", relayclient.ErrInvalid
	}
	etag := fmt.Sprintf("v%d", b.writes)
	b.data[id] = relayclient.Object{Metadata: relayclient.Metadata{ETag: etag}, Body: bytes.Clone(data)}
	return etag, nil
}

func (b *memoryBox) Delete(context.Context, string, string, string) error {
	return relayclient.ErrInvalid
}

func isolatedClock() transport.Clock {
	return transport.Clock{Wait: func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }}
}

func useBox(d *device, b *memoryBox) {
	d.s.net.box = b
	d.s.net.manager.SetRelay(true)
}

// A two-field Core model makes any lost local or remote edit observable.
type mergeCore struct{ *reviewCore }

func (c *mergeCore) Apply(ctx context.Context, scope connect.SyncScope, doc json.RawMessage, tag, groupID, digest string) error {
	incoming := map[string]int{}
	if err := json.Unmarshal(doc, &incoming); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(c.doc), &incoming); err != nil {
		return err
	}
	data, err := json.Marshal(incoming)
	if err != nil {
		return err
	}
	return c.testSync.Apply(ctx, scope, data, tag, groupID, digest)
}

type scheduledMergeCore struct {
	*mergeCore
	active bool
}

func (c *scheduledMergeCore) Status(context.Context, string, connect.SyncScope) (SyncStatus, error) {
	return SyncStatus{WebDAVOrS3AutoActive: c.active}, nil
}

func TestEqualRevisionAutoSchedule(t *testing.T) {
	for _, name := range []string{"manual", "schedule-ended"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			b.s.Close()
			core := &scheduledMergeCore{mergeCore: &mergeCore{&reviewCore{testSync: b.core}}, active: true}
			b.s.cfg.Sync = core
			restart(t, b, "direct_only")
			box := new(memoryBox)
			for i, d := range []*device{a, b} {
				d.core.set([]string{`{"a":1}`, `{"b":2}`}[i])
				state := checkpoint(t, d)
				d.s.change.Lock()
				_, err := d.s.net.publish(ctx, state)
				d.s.change.Unlock()
				state.GroupKeys.Clear()
				must(t, err)
				useBox(d, box)
			}
			must(t, a.s.net.poll(ctx))
			for range 2 {
				must(t, b.s.net.poll(ctx))
				if b.snapshot(t).SyncRevision != 1 || box.writes != 1 || core.applied != 0 || core.acks != 0 {
					t.Fatal("automatic sibling merge competed with another remote")
				}
			}
			if name == "manual" {
				_, err := b.SyncNow(ctx, "")
				must(t, err)
			} else {
				core.active = false
				must(t, b.s.net.poll(ctx))
			}
			b.core.check(t, `{"a":1,"b":2}`)
			if b.snapshot(t).SyncRevision != 2 || box.writes != 2 || core.acks != 1 {
				t.Fatal("did not publish exactly one merged successor")
			}
		})
	}
}

func TestTwoPrimaryConvergence(t *testing.T) {
	for _, useMailbox := range []bool{true, false} {
		t.Run(fmt.Sprint("CAS=", useMailbox), func(t *testing.T) {
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			box := &memoryBox{barrier: make(chan struct{})}
			cores := make([]*mergeCore, 2)
			for i, d := range []*device{a, b} {
				d.s.Close()
				d.core.set([]string{`{"a":1}`, `{"b":2}`}[i])
				cores[i] = &mergeCore{&reviewCore{testSync: d.core}}
				d.s.cfg.Sync = cores[i]
				restart(t, d, "direct_only")
				if useMailbox {
					useBox(d, box)
				}
			}
			// Bound the two concurrent writes, independent of SQLite setup.
			// Join both writers even if the first fails at the CAS barrier.
			states := []store.State{checkpoint(t, a), checkpoint(t, b)}
			var writers sync.WaitGroup
			defer writers.Wait()
			publish, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			results := make(chan error, 2)
			for i, d := range []*device{a, b} {
				n := d.s.net
				writers.Go(func() {
					defer states[i].GroupKeys.Clear()
					n.change.Lock()
					_, err := n.publish(publish, states[i])
					n.change.Unlock()
					results <- err
				})
			}
			for range 2 {
				select {
				case err := <-results:
					must(t, err)
				case <-publish.Done():
					t.Fatal(publish.Err())
				}
			}
			ctx := t.Context()
			if useMailbox {
				if box.conflicts != 1 || cores[0].acks != 1 || cores[1].acks != 1 {
					t.Fatal("CAS loser must rebase and only acknowledge its successful publication")
				}
				for _, d := range []*device{a, b} {
					// The successful retry owns revision two. Its very first
					// poll must get a 304, while revision one must download it.
					ownsLatest := d.snapshot(t).SyncRevision == 2
					before := box.conditional
					must(t, d.s.net.poll(ctx))
					if (box.conditional == before+1) != ownsLatest {
						t.Fatal("PUT tag did not follow the exact CAS winner")
					}
					must(t, d.s.net.poll(ctx))
				}
				if box.conditional != 3 {
					t.Fatal("missing If-None-Match")
				}
				restart(t, a, "direct_only")
				useBox(a, box)
				must(t, a.s.net.poll(ctx))
				if a.s.latest == nil || a.snapshot(t).SyncBoxRevision != 2 {
					t.Fatal("missing verified equal-revision cache")
				}
			} else {
				if cores[0].acks+cores[1].acks != 0 {
					t.Fatal("acknowledged unpublished export")
				}
				must(t, a.s.net.receive(ctx, *b.s.latest))
				must(t, b.s.net.receive(ctx, *a.s.latest))
			}
			for _, d := range []*device{a, b} {
				d.core.check(t, `{"a":1,"b":2}`)
				if d.snapshot(t).SyncRevision != 2 {
					t.Fatal("did not publish merged successor")
				}
			}
		})
	}
}

func TestIndependentOutboxAndIntentCAS(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	for range 2 {
		_, err := a.ManualRekey(ctx)
		must(t, err)
	}
	pending, err := a.s.host.PendingRekeys(ctx)
	must(t, err)
	if len(pending) != 2 {
		t.Fatal("missing pending rotations")
	}
	box := &memoryBox{failID: pending[0].MailboxID, retry: 1}
	clear(pending)
	useBox(a, box)
	if err = a.s.net.upload(ctx); !errors.Is(err, relayclient.ErrUnavailable) {
		t.Fatal("lost upload error", err)
	}
	pending, err = a.s.host.PendingRekeys(ctx)
	must(t, err)
	if len(pending) != 1 || pending[0].MailboxID != box.failID || box.retry != 0 {
		t.Fatal("one failed upload blocked unrelated entries")
	}
	clear(pending)
	box.failID = ""
	must(t, a.s.net.upload(ctx))
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	mailbox, err := boxFor(state)
	must(t, err)
	q := intent{DeviceID: b.id, OperationID: store.NewOperationID().String(), Strategy: "native", Target: "native", Expires: time.Now().Add(-time.Minute).Unix()}
	expired, err := sealIntent(state, q)
	must(t, err)
	must(t, a.s.net.putBox(ctx, mailbox, "", boxObject{Intents: []connect.SyncPackage{expired}}))
	box.retry = 1
	q.Expires = time.Now().Add(intentTTL).Unix()
	q.OperationID = store.NewOperationID().String()
	must(t, a.s.net.writeIntent(ctx, q, false))
	must(t, a.s.net.poll(ctx))
	if p := a.snapshot(t).Peers[0]; p.UpdateOperationID != q.OperationID || p.QueuedUpdateTarget != "native" {
		t.Fatal("queued operation was not restored from signed intent")
	}
	a.s.mu.Lock()
	clear(a.s.queue)
	a.s.mu.Unlock()
	_, err = a.CancelRemoteUpdate(ctx, b.id, q.OperationID)
	if !errors.Is(err, transport.ErrOffline) || a.snapshot(t).Peers[0].UpdateOperationID != q.OperationID {
		t.Fatal("offline cancellation was reported as complete", err)
	}
	o, err := decodeBox(box.data[mailbox.id].Body)
	must(t, err)
	if len(o.Intents) != 0 {
		t.Fatal("unconsumed or expired intent left in mailbox")
	}
}

func TestStalePrimaryPreservesUnknownMailboxIntent(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Clock: isolatedClock()}
	a, b := joined(t, cfg, connect.Primary)
	c := newDevice(t, cfg, "new member")
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	history, err := a.s.host.ActiveHistory(ctx, state.Manifest.KeyGen)
	must(t, err)
	third := checkpoint(t, c)
	defer third.GroupKeys.Clear()
	next, err := state.Manifest.Add(state.Device.Identity, group.Member{
		PublicDevice: third.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower),
	})
	must(t, err)
	must(t, a.s.host.CommitManifest(ctx, next))
	clear(state.GroupWriteSecret[:])
	must(t, c.s.host.Join(ctx, next, state.GroupKeys, a.id, history...))
	// B still has the original manifest. It can write to the same mailbox
	// but cannot yet verify an intent whose target is C.
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	q := intent{DeviceID: c.id, OperationID: store.NewOperationID().String(), Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
	must(t, a.s.net.writeIntent(ctx, q, false))
	mb, err := boxFor(checkpoint(t, a))
	must(t, err)
	original, err := box.Get(ctx, mb.id, mb.read, "")
	must(t, err)
	must(t, b.s.net.poll(ctx))
	after, err := box.Get(ctx, mb.id, mb.read, "")
	must(t, err)
	if after.ETag != original.ETag || !bytes.Equal(original.Body, after.Body) {
		t.Fatal("polling a stale manifest rewrote the new member's intent")
	}
	// Exercise both CAS paths and snapshot publication while still stale.
	other := q
	other.DeviceID = a.id
	other.OperationID = store.NewOperationID().String()
	must(t, b.s.net.writeIntent(ctx, other, false))
	if _, err := b.CancelRemoteUpdate(ctx, a.id, other.OperationID); !errors.Is(err, transport.ErrOffline) {
		t.Fatal("expected cancellation to remain pending", err)
	}
	_, err = b.s.net.publish(ctx, checkpoint(t, b))
	must(t, err)
	must(t, b.s.net.poll(ctx))
	after, err = box.Get(ctx, mb.id, mb.read, "")
	must(t, err)
	contents, err := decodeBox(after.Body)
	must(t, err)
	if len(contents.Intents) != 1 {
		t.Fatalf("expected only C's intent after cancellation, got %d", len(contents.Intents))
	}
	if got, ok := a.s.net.openIntent(checkpoint(t, a), contents.Intents[0]); !ok || got != q {
		t.Fatal("the original signed intent was lost or changed")
	}

	// The mailbox stays byte-identical as B learns C's membership.
	// First establish a conditional hit under the stale manifest.
	hits, writes := box.conditional, box.writes
	must(t, b.s.net.poll(ctx))
	if box.conditional != hits+1 {
		t.Fatal("unchanged generation did not reuse the ETag")
	}
	must(t, b.s.host.CommitManifest(ctx, next))
	must(t, b.s.net.poll(ctx))
	b.s.mu.RLock()
	got := b.s.queue[c.id]
	b.s.mu.RUnlock()
	q.owner, q.inBox = a.id, true
	if got != q || box.writes != writes || box.conditional != hits+1 {
		t.Fatal("same-key membership change did not recover C's unchanged intent")
	}
	must(t, b.s.net.poll(ctx))
	if box.conditional != hits+2 {
		t.Fatal("conditional polling did not resume under the new generation")
	}
}

func threePrimaries(t *testing.T) (*device, *device, *device) {
	t.Helper()
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	c := newDevice(t, Config{Clock: isolatedClock()}, "third")
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	history, err := a.s.host.ActiveHistory(ctx, state.Manifest.KeyGen)
	must(t, err)
	third := checkpoint(t, c)
	defer third.GroupKeys.Clear()
	next, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: third.Device.Public(), Role: connect.Primary, Scope: group.DefaultScope(connect.Primary)})
	must(t, err)
	must(t, a.s.host.CommitManifest(ctx, next))
	must(t, b.s.host.CommitManifest(ctx, next))
	must(t, c.s.host.Join(ctx, next, state.GroupKeys, a.id, history...))
	c.enable(t, "direct_only")
	return a, b, c
}

func TestMailboxRejectsConflictingPrimaryIntent(t *testing.T) {
	ctx := t.Context()
	a, b, c := threePrimaries(t)
	box := new(memoryBox)
	useBox(a, box)
	useBox(b, box)
	mb, err := boxFor(checkpoint(t, a))
	must(t, err)
	q := intent{DeviceID: c.id, Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
	for _, active := range []bool{false, true} {
		// A can replace its own queued request. B cannot displace either
		// a queued request or a running operation on the same device.
		q.OperationID = store.NewOperationID().String()
		q.Active = active
		if active {
			q.Target = "2.1.0"
		}
		must(t, a.s.net.writeIntent(ctx, q, false))
		before, err := box.Get(ctx, mb.id, mb.read, "")
		must(t, err)
		other := q
		other.OperationID = store.NewOperationID().String()
		if err := b.s.net.writeIntent(ctx, other, false); !errors.Is(err, connect.Busy) {
			t.Fatalf("conflicting intent with active=%t returned %v", active, err)
		}
		after, err := box.Get(ctx, mb.id, mb.read, "")
		must(t, err)
		if after.ETag != before.ETag || !bytes.Equal(after.Body, before.Body) {
			t.Fatal("conflicting primary changed the mailbox")
		}
	}
	// B may still remove the exact operation it observed.
	must(t, b.s.net.writeIntent(ctx, q, true))
	obj, err := box.Get(ctx, mb.id, mb.read, "")
	must(t, err)
	contents, err := decodeBox(obj.Body)
	must(t, err)
	if len(contents.Intents) != 0 {
		t.Fatal("matching cancellation did not retire the intent")
	}
}

func TestStalePrimaryRejectsIntentFromUnknownSigner(t *testing.T) {
	ctx := t.Context()
	a, b, c := threePrimaries(t)
	d := newDevice(t, Config{Clock: isolatedClock()}, "new primary")
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	history, err := a.s.host.ActiveHistory(ctx, state.Manifest.KeyGen)
	must(t, err)
	fourth := checkpoint(t, d)
	defer fourth.GroupKeys.Clear()
	next, err := state.Manifest.Add(state.Device.Identity, group.Member{
		PublicDevice: fourth.Device.Public(), Role: connect.Primary, Scope: group.DefaultScope(connect.Primary),
	})
	must(t, err)
	must(t, a.s.host.CommitManifest(ctx, next))
	must(t, d.s.host.Join(ctx, next, state.GroupKeys, a.id, history...))
	d.enable(t, "direct_only")
	box := new(memoryBox)
	useBox(d, box)
	useBox(b, box)
	mb, err := boxFor(state)
	must(t, err)
	q := intent{DeviceID: c.id, OperationID: store.NewOperationID().String(), Strategy: "stable", Target: "stable", Expires: time.Now().Add(intentTTL).Unix()}
	must(t, d.s.net.writeIntent(ctx, q, false))
	before, err := box.Get(ctx, mb.id, mb.read, "")
	must(t, err)

	// B knows C but cannot authorize D until the manifest catches up.
	must(t, b.s.net.poll(ctx))
	b.s.mu.RLock()
	_, queued := b.s.queue[c.id]
	b.s.mu.RUnlock()
	if queued {
		t.Fatal("restored an intent from an unknown primary")
	}
	other := q
	other.OperationID = store.NewOperationID().String()
	if err := b.s.net.writeIntent(ctx, other, false); !errors.Is(err, connect.Busy) {
		t.Fatal("stale primary did not reject a second operation for C", err)
	}
	after, err := box.Get(ctx, mb.id, mb.read, "")
	must(t, err)
	if after.ETag != before.ETag || !bytes.Equal(after.Body, before.Body) {
		t.Fatal("stale primary changed D's intent")
	}
	must(t, b.s.host.CommitManifest(ctx, next))
	must(t, b.s.net.poll(ctx))
	b.s.mu.RLock()
	got := b.s.queue[c.id]
	b.s.mu.RUnlock()
	if got.owner != d.id || got.OperationID != q.OperationID {
		t.Fatal("failed to restore D's original intent after convergence")
	}
}

func TestPrimaryMailboxOperationVisibility(t *testing.T) {
	ctx := t.Context()
	a, b, c := threePrimaries(t)
	box := &memoryBox{}
	useBox(a, box)
	useBox(b, box)
	// The sender can create and cancel a signed update for any other
	// member. Simulate another primary observing an existing active job.
	q := intent{DeviceID: b.id, OperationID: store.NewOperationID().String(), Strategy: "stable", Target: "2.1.0", Expires: time.Now().Add(intentTTL).Unix(), Active: true}
	must(t, a.s.net.writeIntent(ctx, q, false))
	restart(t, c, "direct_only")
	useBox(c, box)
	must(t, c.s.net.poll(ctx))
	var p PeerView
	for _, peer := range c.snapshot(t).Peers {
		if peer.DeviceID == b.id {
			p = peer
		}
	}
	if p.UpdateOperationID != q.OperationID || p.UpdateTarget != q.Target || p.QueuedUpdateTarget != "" {
		t.Fatal("missing active update after restart")
	}
	raw, err := json.Marshal(p)
	must(t, err)
	if !bytes.Contains(raw, []byte(`"update_operation_id":"`+q.OperationID+`"`)) {
		t.Fatal("missing UI cancellation handle")
	}
	must(t, b.s.net.poll(ctx))
	if b.updater.starts != 0 {
		t.Fatal("active metadata was executed as an intent")
	}
}

func TestPrimarySiblingEditsConvergeOnReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	// Each primary edits a different member while neither has a route.
	left := connect.SyncScope{Services: true}
	right := connect.SyncScope{Policies: true}
	_, err := a.SetDeviceScope(ctx, b.id, left)
	must(t, err)
	_, err = b.SetDeviceScope(ctx, a.id, right)
	must(t, err)
	x, y := checkpoint(t, a), checkpoint(t, b)
	defer x.GroupKeys.Clear()
	defer y.GroupKeys.Clear()
	if x.Manifest.Generation != y.Manifest.Generation || x.Manifest.Digest() == y.Manifest.Digest() {
		t.Fatal("missing sibling fork")
	}
	updates := make(chan string, 2)
	for _, d := range []*device{a, b} {
		var once sync.Once
		d.s.OnSnapshotChanged(func(s ConnectSnapshot) {
			if s.KeyGen > x.Manifest.KeyGen {
				once.Do(func() { updates <- d.id })
			}
		})
		defer d.s.OnSnapshotChanged(nil)
	}
	linkMesh(t, ctx, a, b)
	for range 2 {
		select {
		case <-updates:
		case <-ctx.Done():
			t.Fatal("fork was not reconciled")
		}
	}
	p, q := checkpoint(t, a), checkpoint(t, b)
	defer p.GroupKeys.Clear()
	defer q.GroupKeys.Clear()
	ma, err := p.Manifest.Member(a.id)
	must(t, err)
	mb, err := p.Manifest.Member(b.id)
	must(t, err)
	if ma.Scope != right || mb.Scope != left || p.Manifest.Generation != x.Manifest.Generation+1 || p.Manifest.KeyGen != x.Manifest.KeyGen+1 || p.Manifest.Digest() != q.Manifest.Digest() || p.GroupKeys != q.GroupKeys {
		t.Fatal("did not retain both edits under one new generation")
	}
}

func TestConflictingPrimaryEditsPauseForReview(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	linkMesh(t, ctx, a, b)
	// Leave both edits unannounced, as if written on isolated branches.
	_, err := a.s.host.SetRole(ctx, a.id, connect.Primary, connect.SyncScope{Services: true})
	must(t, err)
	_, err = b.s.host.SetRole(ctx, a.id, connect.Primary, connect.SyncScope{Policies: true})
	must(t, err)
	x, y := checkpoint(t, a), checkpoint(t, b)
	defer x.GroupKeys.Clear()
	defer y.GroupKeys.Clear()
	// Start from the canonical branch. It must verify its sibling even
	// though it would leave rotation to the peer for a mergeable fork.
	if x.Manifest.Digest() > y.Manifest.Digest() {
		a, b = b, a
		x, y = y, x
	}
	a.s.net.maintain(ctx, x, b.id)
	b.s.net.maintain(ctx, y, a.id)
	first, second := a.snapshot(t), b.snapshot(t)
	if !(first.ReviewRequired && first.Paused && second.ReviewRequired && second.Paused) || first.KeyGen != x.Manifest.KeyGen || second.KeyGen != y.Manifest.KeyGen {
		t.Fatal("conflicting fork did not stop for review")
	}
}

func TestPrimaryScopeAndRekeyConvergeOnReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	scope := connect.SyncScope{Services: true}
	_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
	must(t, err)
	_, err = rotator.ManualRekey(ctx)
	must(t, err)
	x, y := checkpoint(t, editor), checkpoint(t, rotator)
	defer x.GroupKeys.Clear()
	defer y.GroupKeys.Clear()
	if x.Manifest.Generation != y.Manifest.Generation || x.Manifest.KeyGen+1 != y.Manifest.KeyGen {
		t.Fatal("expected siblings across the key boundary")
	}
	// The old key authenticates a migration-only stream. No hello or normal
	// mutation RPC is available until both primaries reach the merged key.
	dialMigration(t, ctx, editor, rotator)
	editor.s.net.maintain(ctx, x, rotator.id)
	merged := assertMergedScope(t, editor, rotator, scope)
	if merged.Generation != x.Manifest.Generation+1 || merged.KeyGen != y.Manifest.KeyGen+1 {
		t.Fatal("unexpected merged generation")
	}
	linkMesh(t, ctx, editor, rotator)
}

func TestForkPullWhileMergedRekeyIsInFlight(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	linkMesh(t, ctx, a, b)
	_, err := a.s.host.SetRole(ctx, b.id, connect.Primary, connect.SyncScope{Services: true})
	must(t, err)
	_, err = b.s.host.SetRole(ctx, a.id, connect.Primary, connect.SyncScope{Policies: true})
	must(t, err)
	x, y := checkpoint(t, a), checkpoint(t, b)
	defer x.GroupKeys.Clear()
	defer y.GroupKeys.Clear()
	if x.Manifest.Digest() > y.Manifest.Digest() {
		a, b = b, a
		x, y = y, x
	}
	hello, err := b.s.net.hello(ctx)
	must(t, err)

	// Hold delivery between the issuer's durable rotation and the first
	// write of the beacon. The canonical peer still sees the old hello.
	unlock, err := b.s.net.lockCall(ctx, a.id)
	must(t, err)
	release := sync.OnceFunc(unlock)
	defer release()
	rotated := make(chan struct{})
	signal := sync.OnceFunc(func() { close(rotated) })
	b.s.OnSnapshotChanged(func(v ConnectSnapshot) {
		if v.KeyGen > y.Manifest.KeyGen {
			signal()
		}
	})
	defer b.s.OnSnapshotChanged(nil)
	done := make(chan error, 1)
	go func() {
		_, err := b.s.net.issueMerge(ctx, y.Manifest, x.Manifest, nil)
		done <- err
	}()
	select {
	case <-rotated:
	case err := <-done:
		t.Fatal("rekey ended before delivery", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err = a.s.net.reconcileFork(ctx, b.id, x, hello)
	release()
	select {
	case e := <-done:
		must(t, e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err != connect.Busy || a.snapshot(t).KeyGen != y.Manifest.KeyGen+1 {
		t.Fatal("late fork pull interrupted the merged rekey", err)
	}
}

func dialMigration(t *testing.T, ctx context.Context, editor, rotator *device) *transport.Session {
	t.Helper()
	peer := rotator.s.net
	candidate := transport.Candidate{Route: transport.LAN, Dial: func(context.Context) (net.Conn, error) {
		local, remote := net.Pipe()
		peer.run(func() { peer.serve(remote, transport.LAN) })
		return local, nil
	}}
	s, err := editor.s.net.manager.Dial(ctx, rotator.id, []transport.Candidate{candidate}, "")
	must(t, err)
	if !s.MigrationOnly {
		t.Fatal("expected migration-only connection")
	}
	return s
}

func TestCrossKeyForkInterruptedResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	scope := connect.SyncScope{Services: true}
	_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
	must(t, err)
	_, err = rotator.ManualRekey(ctx)
	must(t, err)
	x := checkpoint(t, editor)
	defer x.GroupKeys.Clear()
	merged := loseMergeReply(t, ctx, editor, rotator, x.Manifest.Generation)
	restart(t, rotator, "direct_only")
	dialMigration(t, ctx, editor, rotator)
	editor.s.net.maintain(ctx, x, rotator.id)
	if assertMergedScope(t, editor, rotator, scope).Digest() != merged.Digest() {
		t.Fatal("reconnection issued a second merge")
	}
	linkMesh(t, ctx, editor, rotator)
}

func assertMergedScope(t *testing.T, editor, rotator *device, scope connect.SyncScope) group.GroupManifest {
	t.Helper()
	x, y := checkpoint(t, editor), checkpoint(t, rotator)
	defer x.GroupKeys.Clear()
	defer y.GroupKeys.Clear()
	member, err := x.Manifest.Member(rotator.id)
	must(t, err)
	if member.Scope != scope || x.Manifest.KeyGen != 3 || x.Manifest.Digest() != y.Manifest.Digest() || x.GroupKeys != y.GroupKeys {
		t.Fatal("different merged manifests or keys", x.Manifest.KeyGen, y.Manifest.KeyGen)
	}
	return x.Manifest
}

func TestCrossKeyForkMailboxOnly(t *testing.T) {
	for _, scenario := range []string{"merge", "demoted", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			scope := connect.SyncScope{Services: true}
			_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
			must(t, err)
			box := new(memoryBox)
			useBox(rotator, box)
			switch scenario {
			case "merge":
				_, err = rotator.ManualRekey(ctx)
			case "demoted":
				_, err = rotator.SetDeviceRole(ctx, editor.id, string(connect.Follower), nil)
			case "revoked":
				_, err = rotator.RemoveDevice(ctx, editor.id)
			}
			must(t, err)
			if rotator.snapshot(t).KeyGen != 2 || editor.snapshot(t).KeyGen != 1 {
				t.Fatal("expected sibling edits across a key boundary")
			}
			useBox(editor, box)
			err = editor.s.net.poll(ctx)
			if scenario != "merge" {
				v := editor.snapshot(t)
				if !errors.Is(err, group.ErrForkDetected) || !v.ReviewRequired || !v.Paused || v.KeyGen != 1 {
					t.Fatal("unsafe sibling did not pause for review", err)
				}
				return
			}
			must(t, err)
			must(t, rotator.s.net.poll(ctx))
			assertMergedScope(t, editor, rotator, scope)
		})
	}
}

func TestCrossKeyForkConflictingMailboxEdit(t *testing.T) {
	ctx := t.Context()
	editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	_, err := editor.SetDeviceScope(ctx, rotator.id, connect.SyncScope{Services: true})
	must(t, err)
	state := checkpoint(t, rotator)
	defer state.GroupKeys.Clear()
	next, err := state.Manifest.SetRoleWithRekey(state.Device.Identity, rotator.id, connect.Primary, connect.SyncScope{Policies: true})
	must(t, err)
	beacon, keys, err := state.Manifest.WrapRekey(state.Device.Identity, next, nil)
	defer keys.Clear()
	must(t, err)
	must(t, rotator.s.host.ApplyRekey(ctx, beacon))
	box := new(memoryBox)
	useBox(editor, box)
	useBox(rotator, box)
	old, err := boxFor(state)
	must(t, err)
	// The same-generation mismatch alone must never let an unauthenticated
	// delivery force this installation into review.
	beacon.Signature.Ed25519Sig[0] ^= 1
	must(t, rotator.s.net.putBox(ctx, old, "", beacon))
	err = editor.s.net.poll(ctx)
	if v := editor.snapshot(t); !errors.Is(err, connect.VerifyFailed) || v.ReviewRequired || v.Paused || v.KeyGen != 1 {
		t.Fatal("invalid beacon changed the installation", err)
	}
	beacon.Signature.Ed25519Sig[0] ^= 1
	obj, err := box.Get(ctx, old.id, old.read, "")
	must(t, err)
	must(t, rotator.s.net.putBox(ctx, old, obj.ETag, beacon))
	err = editor.s.net.poll(ctx)
	if v := editor.snapshot(t); !errors.Is(err, group.ErrForkDetected) || !v.ReviewRequired || !v.Paused || v.KeyGen != 1 {
		t.Fatal("conflicting signed scopes did not pause", err)
	}
}

func TestCrossKeyForkMailboxReusesCommittedMerge(t *testing.T) {
	ctx := t.Context()
	editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
	scope := connect.SyncScope{Services: true}
	_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
	must(t, err)
	box := new(memoryBox)
	useBox(rotator, box)
	_, err = rotator.ManualRekey(ctx)
	must(t, err)
	edit, winner := checkpoint(t, editor), checkpoint(t, rotator)
	defer edit.GroupKeys.Clear()
	defer winner.GroupKeys.Clear()
	// The issuer published both transitions but the editor missed the reply.
	merged, err := rotator.s.net.issueMerge(ctx, winner.Manifest, edit.Manifest, nil)
	must(t, err)
	useBox(editor, box)
	must(t, editor.s.net.poll(ctx))
	if assertMergedScope(t, editor, rotator, scope).Digest() != merged.Manifest.Digest() {
		t.Fatal("mailbox recovery replaced a committed merge")
	}
}

func loseMergeReply(t *testing.T, ctx context.Context, editor, rotator *device, from uint64) group.GroupManifest {
	t.Helper()
	s := dialMigration(t, ctx, editor, rotator)
	must(t, s.SetDeadline(time.Now().Add(transport.AttemptTimeout)))
	v, err := exchange(s, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: from})
	must(t, err)
	request, ok := v.(*connect.GroupManifestSyncRequest)
	if !ok || request.FromGeneration+1 != from {
		t.Fatal("expected a request for the signed sibling")
	}
	page, err := editor.s.host.ManifestPage(ctx, request.FromGeneration)
	must(t, err)
	v, err = exchange(s, connect.GroupManifestSync, page)
	// An offline mailbox withholds the provisional reply entirely. For
	// direct-only merges cut the pipe before reading the group.rekey frame.
	if rotator.s.net.box != nil {
		if err != connect.RelayUnavailable {
			t.Fatal("expected deferred delivery during the mailbox outage", err)
		}
	} else {
		must(t, err)
		winner, err := readSibling(v, from)
		must(t, err)
		if winner.KeyGen != 2 {
			t.Fatal("expected the signed intermediate winner")
		}
	}
	editor.s.net.manager.Drop(s)
	merged := checkpoint(t, rotator)
	defer merged.GroupKeys.Clear()
	if merged.Manifest.KeyGen != 3 || editor.snapshot(t).KeyGen != 1 {
		t.Fatal("expected an interrupted 1 → 3 migration")
	}
	return merged.Manifest
}
