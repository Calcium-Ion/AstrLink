package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// The first upload fails before the direct reply. Optionally let a competing
// primary publish between the retry's GET and PUT to force a real CAS loss.
type delayedRekeyBox struct {
	*memoryBox
	old                    string
	held                   bool
	conflictsBeforePublish int
	beforePut              func()
}

func (b *delayedRekeyBox) Put(ctx context.Context, id, token string, data []byte, opt relayclient.PutOptions) (string, error) {
	if id == b.old {
		if b.held {
			return "", relayclient.ErrUnavailable
		}
		if b.beforePut != nil {
			if b.conflictsBeforePublish > 0 {
				b.conflictsBeforePublish--
				return "", relayclient.ErrConflict
			}
			run := b.beforePut
			b.beforePut = nil
			run()
		}
	}
	return b.memoryBox.Put(ctx, id, token, data, opt)
}

func TestCrossKeyForkDelayedUpload(t *testing.T) {
	for _, scenario := range []string{"existing", "conflict", "restart", "direct restart", "advanced", "damaged", "incompatible", "revoked", "late beacon", "late manifest"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			editor, rotator := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			scope := connect.SyncScope{Services: true}
			_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
			must(t, err)
			edit := checkpoint(t, editor)
			defer edit.GroupKeys.Clear()
			box := new(memoryBox)
			useBox(rotator, box)
			_, err = rotator.ManualRekey(ctx)
			must(t, err)
			intermediate := checkpoint(t, rotator)
			defer intermediate.GroupKeys.Clear()
			old, err := boxFor(intermediate)
			must(t, err)
			delay := &delayedRekeyBox{memoryBox: box, old: old.id, held: true}
			rotator.s.net.box = delay
			loser := loseMergeReply(t, ctx, editor, rotator, edit.Manifest.Generation)
			rows, err := rotator.s.host.PendingRekeys(ctx)
			must(t, err)
			defer clear(rows)
			if len(rows) != 1 || rows[0].KeyGen != 3 || !rows[0].Reconciliation {
				t.Fatal("direct merge was not queued for retry")
			}
			if scenario == "direct restart" {
				restart(t, rotator, "direct_only")
				checkPendingMigration(t, ctx, editor, rotator, edit.Manifest.Generation)
			}
			if scenario == "restart" || scenario == "direct restart" {
				rotator.s.Close()
				cfg := offlineRelayConfig(t, delay)
				rotator.s.cfg.Tunnel, rotator.s.cfg.Box = cfg.Tunnel, cfg.Box
				restart(t, rotator, "relay")
				checkPendingMigration(t, ctx, editor, rotator, edit.Manifest.Generation)
			}
			if scenario == "advanced" {
				_, err = rotator.SetDeviceScope(ctx, editor.id, connect.SyncScope{Policies: true})
				must(t, err)
			}
			useBox(editor, box)
			var published relayclient.Object
			var winner group.GroupManifest
			publish := func() {
				must(t, editor.s.net.poll(ctx))
				result := checkpoint(t, editor)
				defer result.GroupKeys.Clear()
				winner = result.Manifest
				if winner.KeyGen != 3 || winner.Digest() == loser.Digest() {
					t.Fatal("editor did not publish its own merge")
				}
				published, err = box.Get(ctx, old.id, old.read, "")
				must(t, err)
			}
			if scenario == "conflict" {
				// Put the actual competing write on our last allowed attempt.
				delay.conflictsBeforePublish = 2
				delay.beforePut = publish
			} else {
				publish()
			}
			if scenario == "advanced" {
				// A real later edit does not make unauthenticated evidence safe.
				var forged group.RekeyBeacon
				must(t, connect.DecodeBoxStrict(published.Body, &forged))
				forged.Signature.MLDSA65Sig[0] ^= 1
				must(t, editor.s.net.putBox(ctx, old, published.ETag, forged))
				err = rotator.s.net.poll(ctx)
				if v := rotator.snapshot(t); !errors.Is(err, connect.VerifyFailed) || v.Paused || v.ReviewRequired {
					t.Fatal("later edit bypassed verification", err)
				}
				obj, err := box.Get(ctx, old.id, old.read, "")
				must(t, err)
				published.ETag, err = box.Put(ctx, old.id, old.write, published.Body, relayclient.PutOptions{IfMatch: obj.ETag})
				must(t, err)
			}
			if scenario == "damaged" || scenario == "incompatible" || scenario == "revoked" {
				var b group.RekeyBeacon
				if scenario == "damaged" {
					must(t, connect.DecodeBoxStrict(published.Body, &b))
					b.Signature.Ed25519Sig[0] ^= 1
				} else if scenario == "revoked" {
					var keys crypto.GroupKeys
					b, keys, err = intermediate.Manifest.Remove(edit.Device.Identity, rotator.id)
					keys.Clear()
					must(t, err)
				} else {
					// A valid rotation, but it omits the concurrent scope edit.
					var keys crypto.GroupKeys
					b, keys, err = intermediate.Manifest.Rekey(intermediate.Device.Identity, nil)
					keys.Clear()
					must(t, err)
				}
				must(t, editor.s.net.putBox(ctx, old, published.ETag, b))
				published, err = box.Get(ctx, old.id, old.read, "")
				must(t, err)
			}
			if scenario == "late beacon" || scenario == "late manifest" {
				// A late peer sends its competing signed result after the
				// first publisher has already cleared its outbox.
				var req connect.Message
				if scenario == "late beacon" {
					direct, e := rows[0].Beacon.ForPeer()
					must(t, e)
					req, err = message(connect.GroupRekey, direct)
				} else {
					page, e := forkPage(loser)
					must(t, e)
					req, err = message(connect.GroupManifestSync, page)
				}
				must(t, err)
				peer := &crypto.Session{Peer: intermediate.Device.Public(), KeyGen: 3}
				_, _, err = editor.s.net.dispatch(ctx, peer, req)
				if v := editor.snapshot(t); !errors.Is(err, group.ErrForkDetected) || !v.ReviewRequired || !v.Paused {
					t.Fatal("published primary ignored competing signed rekey", err)
				}
				return
			}
			delay.held = false
			err = rotator.s.net.poll(ctx)
			got, e := box.Get(ctx, old.id, old.read, "")
			must(t, e)
			if got.ETag != published.ETag {
				t.Fatal("delayed upload replaced the first beacon")
			}
			if scenario == "advanced" || scenario == "damaged" || scenario == "incompatible" || scenario == "revoked" {
				v := rotator.snapshot(t)
				if scenario == "damaged" {
					if !errors.Is(err, connect.VerifyFailed) || v.Paused || v.ReviewRequired {
						t.Fatal("forged upload conflict changed the installation", err)
					}
				} else if !errors.Is(err, group.ErrForkDetected) || !v.Paused || !v.ReviewRequired {
					t.Fatal("unsafe adoption did not pause for review", err)
				}
				pending, e := rotator.s.host.PendingRekeys(ctx)
				defer clear(pending)
				must(t, e)
				if len(pending) != 1 {
					t.Fatal("review lost the pending merge")
				}
				if scenario == "advanced" {
					cur := checkpoint(t, rotator)
					defer cur.GroupKeys.Clear()
					member, e := cur.Manifest.Member(editor.id)
					must(t, e)
					if member.Scope != (connect.SyncScope{Policies: true}) || cur.Manifest.Generation != loser.Generation+1 {
						t.Fatal("review discarded the later scope edit")
					}
				}
				return
			}
			must(t, err)
			if scenario == "conflict" && box.conflicts != 1 {
				t.Fatal("expected one conflicting PUT")
			}
			for range 3 {
				must(t, editor.s.net.poll(ctx))
				must(t, rotator.s.net.poll(ctx))
			}
			if assertMergedScope(t, editor, rotator, scope).Digest() != winner.Digest() {
				t.Fatal("did not keep the first signed merge")
			}
			pending, err := rotator.s.host.PendingRekeys(ctx)
			defer clear(pending)
			must(t, err)
			if len(pending) != 0 {
				t.Fatal("superseded rekey still pending")
			}
			restart(t, rotator, "direct_only")
			assertMergedScope(t, editor, rotator, scope)
			linkMesh(t, ctx, editor, rotator)
		})
	}
}

// Give both primaries the same signed grant before the partition.
func forkWithFollower(t *testing.T) (editor, rotator, follower *device) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{Clock: isolatedClock()}
	editor, rotator = joined(t, cfg, connect.Primary)
	follower = newDevice(t, cfg, "follower")
	parent, peer := checkpoint(t, editor), checkpoint(t, follower)
	defer parent.GroupKeys.Clear()
	defer peer.GroupKeys.Clear()
	grant, err := parent.Manifest.Add(parent.Device.Identity, group.Member{
		PublicDevice: peer.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower),
	})
	must(t, err)
	must(t, editor.s.host.CommitManifest(ctx, grant))
	must(t, rotator.s.host.CommitManifest(ctx, grant))
	must(t, follower.s.host.Join(ctx, grant, crypto.GroupKeys{GroupKey: parent.GroupKey}, editor.id, parent.Manifest))
	follower.enable(t, "direct_only")
	return editor, rotator, follower
}

// Exercise the same untrusted mailbox on both paths: a primary trying to
// upload its own merge and one looking for an already published merge.
func checkRejectedForkObjects(t *testing.T, ctx context.Context, d, follower *device, box *memoryBox, old mailbox, replay []byte, conflict group.RekeyBeacon) {
	t.Helper()
	active := d.s.net.manager.Active(follower.id)
	if active == nil {
		t.Fatal("expected an active direct session")
	}
	original, err := box.Get(ctx, old.id, old.read, "")
	must(t, err)
	before := checkpoint(t, d)
	defer before.GroupKeys.Clear()
	pending, err := d.s.host.PendingRekeys(ctx)
	must(t, err)
	defer clear(pending)
	// This manifest has a real primary signature and incompatible contents.
	// Neither is actionable if the outer migration signature is forged.
	conflict.Signature.Ed25519Sig[0] ^= 1
	forged, err := connect.CanonicalJSON(conflict)
	must(t, err)
	conflict.Signature.Ed25519Sig[0] ^= 1
	etag := original.ETag
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"malformed", []byte("{"), connect.InvalidFrame},
		{"incomplete", []byte(`{"manifest":{}}`), connect.VerifyFailed},
		{"replayed", replay, connect.VerifyFailed},
		{"forged", forged, connect.VerifyFailed},
	} {
		etag, err = box.Put(ctx, old.id, old.write, tc.data, relayclient.PutOptions{IfMatch: etag})
		must(t, err)
		err = d.s.net.poll(ctx)
		if v := d.snapshot(t); !errors.Is(err, tc.want) || v.ReviewRequired || v.Paused || d.s.net.ctx.Err() != nil {
			t.Fatal(tc.name, "relay response changed service availability", err)
		}
		got, err := box.Get(ctx, old.id, old.read, "")
		must(t, err)
		after := checkpoint(t, d)
		defer after.GroupKeys.Clear()
		rows, err := d.s.host.PendingRekeys(ctx)
		must(t, err)
		defer clear(rows)
		if got.ETag != etag || len(rows) != len(pending) || after.Manifest.Digest() != before.Manifest.Digest() || after.GroupKeys != before.GroupKeys {
			t.Fatal(tc.name, "changed the mailbox, outbox, or checkpoint")
		}
		if d.s.net.manager.Active(follower.id) != active {
			t.Fatal(tc.name, "dropped the direct session")
		}
	}
	_, err = box.Put(ctx, old.id, old.write, original.Body, relayclient.PutOptions{IfMatch: etag})
	must(t, err)
}

func TestMailboxForkRequiresAuthenticatedConflict(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	editor, rotator, follower := forkWithFollower(t)
	linkRoute(t, ctx, follower, editor, transport.Tailscale)
	_, err := editor.SetDeviceScope(ctx, rotator.id, connect.SyncScope{Services: true})
	must(t, err)
	box := new(memoryBox)
	useBox(rotator, box)
	_, err = rotator.ManualRekey(ctx)
	must(t, err)
	useBox(editor, box)
	edit, intermediate := checkpoint(t, editor), checkpoint(t, rotator)
	defer edit.GroupKeys.Clear()
	defer intermediate.GroupKeys.Clear()
	first, err := boxFor(edit)
	must(t, err)
	replay, err := box.Get(ctx, first.id, first.read, "")
	must(t, err)
	old, err := boxFor(intermediate)
	must(t, err)
	revoking, keys, err := intermediate.Manifest.Remove(intermediate.Device.Identity, editor.id)
	keys.Clear()
	must(t, err)
	checkRejectedForkObjects(t, ctx, editor, follower, box, old, replay.Body, revoking)
	obj, err := box.Get(ctx, old.id, old.read, "")
	must(t, err)
	must(t, rotator.s.net.putBox(ctx, old, obj.ETag, revoking))
	err = editor.s.net.poll(ctx)
	if v := editor.snapshot(t); !errors.Is(err, group.ErrForkDetected) || !v.ReviewRequired || !v.Paused || v.KeyGen != 1 {
		t.Fatal("signed incompatible revocation did not pause for review", err)
	}
}

func checkPendingMigration(t *testing.T, ctx context.Context, editor, rotator *device, from uint64) {
	t.Helper()
	retry := dialMigration(t, ctx, editor, rotator)
	defer editor.s.net.manager.Drop(retry)
	must(t, retry.SetDeadline(time.Now().Add(transport.AttemptTimeout)))
	_, err := exchange(retry, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: from})
	if !errors.Is(err, connect.Busy) {
		t.Fatal("unconfirmed merge available for migration", err)
	}
}

func checkFollowerWinner(t *testing.T, editor, rotator, follower *device, scope connect.SyncScope) group.GroupManifest {
	t.Helper()
	winner := assertMergedScope(t, editor, rotator, scope)
	primary, received := checkpoint(t, editor), checkpoint(t, follower)
	defer primary.GroupKeys.Clear()
	defer received.GroupKeys.Clear()
	if received.Manifest.Digest() != winner.Digest() || received.GroupKey != primary.GroupKey || !received.GroupKeys.Valid(connect.Follower) {
		t.Fatal("follower missed the confirmed merge", received.Manifest.KeyGen)
	}
	return winner
}

func TestCrossKeyForkDelayedUploadFollower(t *testing.T) {
	for _, competing := range []bool{true, false} {
		name := "local winner"
		if competing {
			name = "adopted winner"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			editor, rotator, follower := forkWithFollower(t)
			scope := connect.SyncScope{Services: true}
			_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
			must(t, err)
			edit := checkpoint(t, editor)
			defer edit.GroupKeys.Clear()
			box := new(memoryBox)
			useBox(rotator, box)
			linkMesh(t, ctx, follower, rotator)
			_, err = rotator.ManualRekey(ctx)
			must(t, err)
			intermediate := checkpoint(t, rotator)
			defer intermediate.GroupKeys.Clear()
			old, err := boxFor(intermediate)
			must(t, err)
			linkMesh(t, ctx, follower, rotator)
			active := rotator.s.net.manager.Active(follower.id)
			delay := &delayedRekeyBox{memoryBox: box, old: old.id, held: true}
			rotator.s.net.box = delay
			provisional := loseMergeReply(t, ctx, editor, rotator, edit.Manifest.Generation)
			if active == nil || active.KeyGen != 2 || rotator.s.net.manager.Active(follower.id) != active || follower.snapshot(t).KeyGen != 2 {
				t.Fatal("provisional merge escaped or retired the follower session")
			}
			checkPendingMigration(t, ctx, editor, rotator, edit.Manifest.Generation)
			useBox(editor, box)
			if competing {
				first, err := boxFor(edit)
				must(t, err)
				replay, err := box.Get(ctx, first.id, first.read, "")
				must(t, err)
				conflict, keys, err := intermediate.Manifest.Rekey(intermediate.Device.Identity, nil)
				keys.Clear()
				must(t, err)
				checkRejectedForkObjects(t, ctx, rotator, follower, box, old, replay.Body, conflict)
				must(t, editor.s.net.poll(ctx))
			}
			delay.held = false
			must(t, rotator.s.net.poll(ctx))
			must(t, editor.s.net.poll(ctx))
			winner := checkFollowerWinner(t, editor, rotator, follower, scope)
			if competing == (winner.Digest() == provisional.Digest()) {
				t.Fatal("unexpected mailbox winner")
			}
			linkMesh(t, ctx, follower, rotator)
		})
	}
}

func TestMailboxForkDelayedUploadFollower(t *testing.T) {
	for _, name := range []string{"local winner", "adopted winner", "already published"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			editor, rotator, follower := forkWithFollower(t)
			linkMesh(t, ctx, follower, editor)
			scope := connect.SyncScope{Services: true}
			_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
			must(t, err)
			edit := checkpoint(t, editor)
			defer edit.GroupKeys.Clear()
			box := new(memoryBox)
			useBox(rotator, box)
			_, err = rotator.ManualRekey(ctx)
			must(t, err)
			intermediate := checkpoint(t, rotator)
			defer intermediate.GroupKeys.Clear()
			old, err := boxFor(intermediate)
			must(t, err)
			useBox(editor, box)
			if name == "already published" {
				// The follower only knows the editor's signed scope edit. It has
				// no mailbox of its own and must receive the rotator's winner.
				merged, err := rotator.s.net.issueMerge(ctx, intermediate.Manifest, edit.Manifest, nil)
				must(t, err)
				must(t, editor.s.net.poll(ctx))
				if checkFollowerWinner(t, editor, rotator, follower, scope).Digest() != merged.Manifest.Digest() {
					t.Fatal("replaced an already published merge")
				}
				linkMesh(t, ctx, follower, editor)
				return
			}
			delay := &delayedRekeyBox{memoryBox: box, old: old.id, held: true}
			editor.s.net.box = delay
			err = editor.s.net.poll(ctx)
			if !errors.Is(err, relayclient.ErrUnavailable) || follower.snapshot(t).KeyGen != 1 || editor.s.net.manager.Active(follower.id) == nil {
				t.Fatal("mailbox merge did not retain the original session", err)
			}
			if name == "adopted winner" {
				_, err = rotator.s.net.issueMerge(ctx, intermediate.Manifest, edit.Manifest, nil)
				must(t, err)
			}
			delay.held = false
			must(t, editor.s.net.poll(ctx))
			must(t, rotator.s.net.poll(ctx))
			checkFollowerWinner(t, editor, rotator, follower, scope)
		})
	}
}

func TestIncompleteMailboxRekey(t *testing.T) {
	ctx := t.Context()
	primary, follower := joined(t, Config{Clock: isolatedClock()}, connect.Follower)
	linkMesh(t, ctx, follower, primary)
	active := follower.s.net.manager.Active(primary.id)
	state := checkpoint(t, follower)
	defer state.GroupKeys.Clear()
	old, err := boxFor(state)
	must(t, err)
	box := new(memoryBox)
	useBox(follower, box)
	etag, err := box.Put(ctx, old.id, "", []byte(`{"manifest":{}}`), relayclient.PutOptions{ReadTokenHash: relayclient.ReadTokenHash(old.read)})
	must(t, err)
	for range 2 {
		err = follower.s.net.poll(ctx)
		if !errors.Is(err, connect.InvalidFrame) {
			t.Fatal("incomplete mailbox rekey", err)
		}
	}
	obj, err := box.Get(ctx, old.id, old.read, "")
	must(t, err)
	if v := follower.snapshot(t); v.ReviewRequired || v.Paused || v.KeyGen != state.Manifest.KeyGen || obj.ETag != etag || active == nil || follower.s.net.manager.Active(primary.id) != active {
		t.Fatal("incomplete rekey changed the installation, mailbox, or direct session")
	}
}

// Start all three installations from one pinned grant. The remaining signed
// members make the combined sibling and merge too large for a single RPC.
func largeForkWithFollower(t *testing.T) (editor, rotator, follower *device) {
	t.Helper()
	cfg := Config{Clock: isolatedClock()}
	editor, rotator, follower = newDevice(t, cfg, "editor"), newDevice(t, cfg, "rotator"), newDevice(t, cfg, "follower")
	issuer, peer, client := checkpoint(t, editor), checkpoint(t, rotator), checkpoint(t, follower)
	defer issuer.GroupKeys.Clear()
	defer peer.GroupKeys.Clear()
	defer client.GroupKeys.Clear()
	grant, err := group.NewManifest(issuer.Device)
	must(t, err)
	add := func(d crypto.Device, role connect.Role) {
		t.Helper()
		grant, err = grant.Add(issuer.Device.Identity, group.Member{PublicDevice: d.Public(), Role: role, Scope: group.DefaultScope(role)})
		must(t, err)
	}
	add(peer.Device, connect.Primary)
	add(client.Device, connect.Follower)
	for len(grant.Members) < group.MaxMembers {
		encap, err := crypto.GenerateEncapKeyPair()
		must(t, err)
		add(crypto.Device{Name: "offline", Identity: crypto.GenerateIdentityKeyPair(), Encap: encap}, connect.Follower)
	}
	keys := crypto.NewGroupKeys()
	defer keys.Clear()
	for _, d := range []*device{editor, rotator, follower} {
		if d == follower {
			clear(keys.GroupWriteSecret[:])
		}
		must(t, d.s.host.Join(t.Context(), grant, keys, editor.id))
		d.enable(t, "direct_only")
	}
	return editor, rotator, follower
}

func TestCompactMailboxForkFollower(t *testing.T) {
	for _, scenario := range []string{"already published", "delayed upload"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			editor, rotator, follower := largeForkWithFollower(t)
			linkMesh(t, ctx, follower, editor)
			scope := connect.SyncScope{Services: true}
			_, err := editor.SetDeviceScope(ctx, rotator.id, scope)
			must(t, err)
			edit := checkpoint(t, editor)
			defer edit.GroupKeys.Clear()
			box := new(memoryBox)
			useBox(rotator, box)
			_, err = rotator.ManualRekey(ctx)
			must(t, err)
			intermediate := checkpoint(t, rotator)
			defer intermediate.GroupKeys.Clear()
			old, err := boxFor(intermediate)
			must(t, err)
			useBox(editor, box)
			if scenario == "already published" {
				_, err = rotator.s.net.issueMerge(ctx, intermediate.Manifest, edit.Manifest, nil)
				must(t, err)
			} else {
				delay := &delayedRekeyBox{memoryBox: box, old: old.id, held: true}
				editor.s.net.box = delay
				if err := editor.s.net.poll(ctx); !errors.Is(err, relayclient.ErrUnavailable) || follower.snapshot(t).KeyGen != 1 {
					t.Fatal("unconfirmed compact merge", err)
				}
				delay.held = false
			}
			must(t, editor.s.net.poll(ctx))
			must(t, rotator.s.net.poll(ctx))
			obj, err := box.Get(ctx, old.id, old.read, "")
			must(t, err)
			var full group.RekeyBeacon
			must(t, connect.DecodeBoxStrict(obj.Body, &full))
			compact, err := full.ForPeer()
			must(t, err)
			if len(full.Chain) != 1 || full.Chain[0].Digest() != intermediate.Manifest.Digest() || len(compact.Chain) != 0 || !compact.FitsPeerFrame() {
				t.Fatal("expected a stripped intermediate manifest")
			}
			if checkFollowerWinner(t, editor, rotator, follower, scope).Digest() != full.Manifest.Digest() {
				t.Fatal("follower installed a different merge")
			}
			linkMesh(t, ctx, follower, editor)
		})
	}
}

func TestCompactForkProofIsBoundToOneStreamAndOneRekey(t *testing.T) {
	editor, rotator, follower := forkWithFollower(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	linkMesh(t, ctx, follower, editor)
	linkMesh(t, ctx, follower, rotator)
	parent := checkpoint(t, rotator)
	defer parent.GroupKeys.Clear()
	_, err := editor.SetDeviceScope(ctx, rotator.id, connect.SyncScope{Services: true})
	must(t, err)
	edit := checkpoint(t, follower)
	defer edit.GroupKeys.Clear()
	winner, intermediate, err := parent.Manifest.Rekey(parent.Device.Identity, nil)
	intermediate.Clear()
	must(t, err)
	b, keys, err := parent.Manifest.Reconcile(edit.Manifest, winner.Manifest, parent.Device.Identity, winner.Manifest)
	defer keys.Clear()
	must(t, err)
	compact, err := b.CompactPeer()
	must(t, err)
	page, err := forkPage(winner.Manifest)
	must(t, err)
	if _, err := follower.s.net.call(ctx, editor.id, connect.GroupManifestSync, page); !errors.Is(err, connect.NotAllowed) {
		t.Fatal("follower forwarded a winner page", err)
	}
	pushPage := func() {
		t.Helper()
		_, err := editor.s.net.call(ctx, follower.id, connect.GroupManifestSync, page)
		must(t, err)
	}
	pushPage()
	// Even the original signer cannot borrow the forwarding stream's page.
	if _, err := rotator.s.net.call(ctx, follower.id, connect.GroupRekey, compact); !errors.Is(err, connect.StaleGeneration) {
		t.Fatal("compact rekey on a different session", err)
	}
	compact.Signature.Ed25519Sig[0] ^= 1
	if _, err := editor.s.net.call(ctx, follower.id, connect.GroupRekey, compact); !errors.Is(err, connect.VerifyFailed) {
		t.Fatal("damaged compact signature", err)
	}
	compact.Signature.Ed25519Sig[0] ^= 1
	if _, err := editor.s.net.call(ctx, follower.id, connect.GroupRekey, compact); !errors.Is(err, connect.NotAllowed) {
		t.Fatal("reused a consumed winner page", err)
	}
	before := checkpoint(t, follower)
	defer before.GroupKeys.Clear()
	if before.Manifest.Digest() != edit.Manifest.Digest() || before.GroupKeys != edit.GroupKeys {
		t.Fatal("a page or rejected rekey changed the follower")
	}
	pushPage()
	_, err = editor.s.net.call(ctx, follower.id, connect.GroupRekey, compact)
	must(t, err)
	after := checkpoint(t, follower)
	defer after.GroupKeys.Clear()
	if after.Manifest.Digest() != b.Manifest.Digest() || after.GroupKey != keys.GroupKey || !after.GroupKeys.Valid(connect.Follower) {
		t.Fatal("fresh signed page and compact rekey did not converge")
	}
}

func TestCompactForkSignedConflictPausesReview(t *testing.T) {
	for _, conflict := range []string{"sibling", "merge"} {
		t.Run(conflict, func(t *testing.T) {
			editor, rotator, follower := forkWithFollower(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			linkMesh(t, ctx, follower, editor)
			parent := checkpoint(t, rotator)
			defer parent.GroupKeys.Clear()
			_, err := editor.SetDeviceScope(ctx, rotator.id, connect.SyncScope{Services: true})
			must(t, err)
			scope := group.DefaultScope(connect.Primary)
			if conflict == "sibling" {
				scope = connect.SyncScope{Policies: true}
			}
			winner, err := parent.Manifest.SetRoleWithRekey(parent.Device.Identity, rotator.id, connect.Primary, scope)
			must(t, err)
			page, err := forkPage(winner)
			must(t, err)
			_, err = editor.s.net.call(ctx, follower.id, connect.GroupManifestSync, page)
			if conflict == "merge" {
				must(t, err)
				// A signed rotation that omits the editor's change.
				beacon, keys, e := winner.Rekey(parent.Device.Identity, nil)
				keys.Clear()
				must(t, e)
				_, err = editor.s.net.call(ctx, follower.id, connect.GroupRekey, beacon)
			}
			if v := follower.snapshot(t); err == nil || !v.ReviewRequired || !v.Paused || v.KeyGen != 1 {
				t.Fatal("verified conflict did not pause the original installation", err)
			}
		})
	}
}
