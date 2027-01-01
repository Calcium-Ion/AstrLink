package service

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/internal/syncfixture"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// A deterministic, poorly compressible document that fits the mailbox but
// exceeds the RPC limit even after compression.
func largeBoxDocument(t *testing.T) string {
	t.Helper()
	body := make([]byte, connect.MaxSyncFrame)
	_, err := rand.NewChaCha8([32]byte{42}).Read(body)
	must(t, err)
	doc, err := json.Marshal(map[string][]byte{"blob": body})
	must(t, err)
	return string(doc)
}

type gatedSync struct {
	*testSync
	entered chan<- struct{}
	release <-chan struct{}
}

func (s *gatedSync) Apply(ctx context.Context, scope connect.SyncScope, data json.RawMessage, tag, groupID, digest string) error {
	select {
	case s.entered <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.release:
		return s.testSync.Apply(ctx, scope, data, tag, groupID, digest)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestHeavyMeshPushConcurrent(t *testing.T) {
	cfg := Config{Clock: isolatedClock()}
	a, b := joined(t, cfg, connect.Follower)
	c := newDevice(t, cfg, "third")
	ctx := t.Context()
	state := checkpoint(t, a)
	defer state.GroupKeys.Clear()
	history, err := a.s.host.ActiveHistory(ctx, state.Manifest.KeyGen)
	must(t, err)
	third := checkpoint(t, c)
	defer third.GroupKeys.Clear()
	next, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: third.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower)})
	must(t, err)
	must(t, a.s.host.CommitManifest(ctx, next))
	must(t, b.s.host.CommitManifest(ctx, next))
	clear(state.GroupWriteSecret[:])
	must(t, c.s.host.Join(ctx, next, state.GroupKeys, a.id, history...))

	primary := &reviewCore{testSync: a.core}
	a.s.Close()
	a.s.cfg.Sync = primary
	restart(t, a, "direct_only")
	entered, release := make(chan struct{}, 2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	for _, peer := range []*device{b, c} {
		peer.s.Close()
		peer.s.cfg.Sync = &gatedSync{peer.core, entered, release}
		restart(t, peer, "direct_only")
	}
	mesh, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	linkRoute(t, mesh, a, b, transport.LAN)
	linkRoute(t, mesh, a, c, transport.Tailscale)
	doc := string(syncfixture.HeavyDocument(t))
	a.core.set(doc)
	done := make(chan error, 1)
	go func() {
		_, err := a.SyncNow(mesh, "")
		done <- err
	}()
	// Neither receiver can finish until both have entered Apply.
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatal("Mesh publication returned before both applies", err)
		case <-mesh.Done():
			unblock()
			<-done
			t.Fatal("Mesh deliveries did not overlap")
		}
	}
	unblock()
	select {
	case err := <-done:
		must(t, err)
	case <-mesh.Done():
		<-done
		t.Fatal("Mesh publication stalled")
	}
	b.core.check(t, doc)
	c.core.check(t, doc)
	if primary.acks != 1 || string(primary.acked.DocumentJSON) != doc {
		t.Fatal("Mesh receipt did not acknowledge the original document exactly once")
	}
	prior := a.s.net.manager.Active(b.id)
	a.core.set(largeBoxDocument(t))
	if _, err := a.SyncNow(mesh, b.id); err != connect.InvalidFrame || a.s.net.manager.Active(b.id) != prior || primary.acks != 1 {
		t.Fatal("oversized Mesh publication changed the session or receipt", err)
	}
}

func TestMailboxSyncDelivery(t *testing.T) {
	for _, tc := range []struct {
		name            string
		route           transport.Route
		oversized, hint bool
	}{
		{"relay", transport.Relay, false, true},
		{"LAN", transport.LAN, false, false},
		{"tailscale", transport.Tailscale, false, false},
		{"oversized direct", transport.LAN, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box := new(memoryBox)
			a, b := joined(t, offlineRelayConfig(t, box), connect.Follower)
			a.enable(t, "relay")
			b.enable(t, "relay")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			wire := linkRoute(t, ctx, a, b, tc.route)
			active := a.s.net.manager.Active(b.id)
			prior := b.snapshot(t).SyncRevision
			applied := make(chan struct{}, 1)
			b.s.OnSnapshotChanged(func(view ConnectSnapshot) {
				if view.SyncRevision > prior {
					select {
					case applied <- struct{}{}:
					default:
					}
				}
			})
			doc := string(syncfixture.HeavyDocument(t))
			if tc.oversized {
				doc = largeBoxDocument(t)
			}
			a.core.set(doc)
			res, err := a.SyncNow(ctx, "")
			must(t, err)
			if res.Revision <= prior || a.snapshot(t).SyncBoxRevision != res.Revision {
				t.Fatal("mailbox upload did not advance")
			}
			// The injected clock never ticks. Only a live push or a head
			// notification can advance this follower.
			select {
			case <-applied:
			case <-ctx.Done():
				t.Fatal("follower did not receive live delivery")
			}
			b.core.check(t, doc)
			if tc.hint {
				// The primary records the revision before writing its status
				// reply. Wait for the follower to receive it before resetting
				// the meter for catch-up and the rejected push.
				awaitView(t, a, func(v ConnectSnapshot) bool {
					return viewOf(v, b.id).SyncedRevision == res.Revision
				})
				unlock, err := b.s.net.lockCall(ctx, a.id)
				must(t, err)
				unlock()
			}
			sent := wire.written.Swap(0)
			t.Logf("published revision %d, wrote %d bytes on peer session", res.Revision, sent)
			if sent == 0 || (sent < 2048) != tc.hint {
				t.Fatalf("unexpected peer traffic: %d bytes, hint=%t", sent, tc.hint)
			}
			if tc.hint {
				// A delayed status report must not trigger a full resend.
				st := checkpoint(t, a)
				a.s.net.catchUp(ctx, b.id, st, connect.SessionHelloRequest{Generation: st.Manifest.Generation, KeyGen: st.Manifest.KeyGen, SyncRevision: prior})
				st.GroupKeys.Clear()
				if sent := wire.written.Swap(0); sent == 0 || sent >= 2048 {
					t.Fatalf("unexpected catch-up traffic: %d bytes", sent)
				}
			}
			if tc.oversized {
				a.s.mu.RLock()
				p := *a.s.latest
				a.s.mu.RUnlock()
				if _, err := a.s.net.call(ctx, b.id, connect.SyncPush, p); err != connect.InvalidFrame {
					t.Fatal("expected oversized frame rejection", err)
				}
				if sent := wire.written.Load(); sent != 0 {
					t.Fatalf("oversized push wrote %d bytes", sent)
				}
				_, err = a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
				must(t, err)
			}
			if a.s.net.manager.Active(b.id) != active {
				t.Fatal("lost healthy session")
			}
		})
	}
}

func TestTargetedMailboxToMesh(t *testing.T) {
	for _, route := range []transport.Route{transport.Relay, transport.LAN} {
		t.Run(string(route), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cfg := offlineRelayConfig(t, new(memoryBox))
			if route == transport.LAN {
				cfg.AllowedLAN = []netip.Addr{testLAN(t)}
			}
			a, b := joined(t, cfg, connect.Follower)
			a.enable(t, "relay")
			b.enable(t, "relay")
			view, err := b.UpdateSettings(ctx, ConnectSettingsPatch{SyncBoxEnabled: new(false)})
			must(t, err)
			if view.SyncRevision != 1 || view.SyncBoxEnabled {
				t.Fatal("expected mailbox-disabled follower at revision one")
			}
			if route == transport.LAN {
				a.link(t, b)
				if a.s.net.manager.Active(b.id) != nil {
					t.Fatal("expected a fresh targeted dial")
				}
			} else {
				linkRoute(t, ctx, a, b, route)
			}
			doc := string(syncfixture.HeavyDocument(t))
			a.core.set(doc)
			result, err := a.SyncNow(ctx, b.id)
			must(t, err)
			if result.Revision != 2 || b.snapshot(t).SyncRevision != 2 {
				t.Fatal("targeted delivery did not advance the follower")
			}
			b.core.check(t, doc)
			active := a.s.net.manager.Active(b.id)
			if active == nil || active.Route != route {
				t.Fatal("unexpected targeted session")
			}
			a.core.set(largeBoxDocument(t))
			if _, err := a.SyncNow(ctx, b.id); err != connect.InvalidFrame {
				t.Fatal("oversized mailbox-only publication reported delivery", err)
			}
			if a.s.net.manager.Active(b.id) != active || b.snapshot(t).SyncRevision != 2 {
				t.Fatal("rejected fallback changed the session or follower watermark")
			}
		})
	}
}

func TestMatchingMailboxHeadsAvoidRelayPull(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, b := joined(t, offlineRelayConfig(t, new(memoryBox)), connect.Primary)
	a.core.set(string(syncfixture.HeavyDocument(t)))
	a.enable(t, "relay")
	b.enable(t, "relay")
	if a.id > b.id {
		a, b = b, a
	}
	if a.snapshot(t).SyncBoxRevision != 1 || b.snapshot(t).SyncBoxRevision != 1 {
		t.Fatal("primaries did not verify the same mailbox revision")
	}
	// Meter B's responses to A's comparison, including any sync.pull body.
	wire := linkRoute(t, ctx, b, a, transport.Relay)
	must(t, a.s.net.pull(ctx, b.id))
	if sent := wire.written.Swap(0); sent == 0 || sent >= 2048 {
		t.Fatalf("matching mailbox comparison returned %d bytes", sent)
	}
	// The same counter without a verified digest must still fetch the
	// signed package, so independent Mesh siblings can be reconciled.
	b.s.mu.Lock()
	b.s.boxDigest = ""
	b.s.mu.Unlock()
	must(t, a.s.net.pull(ctx, b.id))
	if sent := wire.written.Load(); sent < 2048 {
		t.Fatalf("unverified comparison returned only %d bytes", sent)
	}
}

func TestApprovedMailboxProposalAvoidsRelayPull(t *testing.T) {
	for _, name := range []string{"heavy", "oversized"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			a, b := joined(t, offlineRelayConfig(t, new(memoryBox)), connect.Primary)
			if b.id > a.id {
				a, b = b, a // The lower-ID primary initiates the comparison.
			}
			a.enable(t, "relay")
			b.enable(t, "relay")
			wire := linkRoute(t, ctx, a, b, transport.Relay)
			_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
			must(t, err)
			doc := string(syncfixture.HeavyDocument(t))
			if name == "oversized" {
				doc = largeBoxDocument(t)
			}
			a.core.set(doc)
			_, err = a.SyncNow(ctx, "")
			must(t, err)
			// Join the hinted poll or perform it synchronously if still queued.
			must(t, b.s.net.poll(ctx))
			view := b.snapshot(t)
			if len(view.PendingSyncProposals) != 1 || view.SyncRevision != 1 || view.SyncBoxRevision != 1 {
				t.Fatal("staging changed the applied mailbox revision")
			}
			_, err = b.ResolveSyncProposal(ctx, view.PendingSyncProposals[0].ProposalID, true)
			must(t, err)
			b.core.check(t, doc)
			want, err := a.s.net.head(ctx, "", connect.MailboxStatus)
			must(t, err)
			got, err := b.s.net.head(ctx, "", connect.MailboxStatus)
			must(t, err)
			if got.SyncRevision != 2 || got.BoxDigest == "" || got.BoxDigest != want.BoxDigest {
				t.Fatal("approval lost the verified mailbox digest")
			}
			// A failed comparison (including INVALID_FRAME) evicts the check.
			// A successful redundant pull would put the entire package on the wire.
			wire.written.Store(0)
			for range 2 {
				b.s.net.maintain(ctx, checkpoint(t, b), a.id)
				b.s.net.mu.Lock()
				checked := b.s.net.compared[a.id]
				b.s.net.mu.Unlock()
				if checked.keyGen != got.KeyGen || checked.revision != got.SyncRevision {
					t.Fatal("maintenance failed to compare the approved revision")
				}
				if sent := wire.written.Swap(0); sent == 0 || sent >= 2048 {
					t.Fatalf("unexpected maintenance traffic after approval: %d bytes", sent)
				}
			}
		})
	}
}

type receiptCore struct {
	*reviewCore
	result error
}

func (c *receiptCore) AckExport(ctx context.Context, out SyncExport) error {
	_ = c.reviewCore.AckExport(ctx, out)
	return c.result
}

func TestFanOutReceiptSurvivesNewerRevision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		local  bool
		ackErr error
	}{
		{"incoming", false, nil},
		{"local", true, nil},
		{"superseded by Core", false, connect.StaleRevision},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			a, b := joined(t, Config{Clock: isolatedClock()}, connect.Primary)
			primary := &receiptCore{&reviewCore{testSync: a.core}, tc.ackErr}
			a.s.Close()
			a.s.cfg.Sync = primary
			restart(t, a, "direct_only")
			entered, release := make(chan struct{}, 1), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			b.s.Close()
			b.s.cfg.Sync = &gatedSync{b.core, entered, release}
			restart(t, b, "direct_only")
			linkMesh(t, ctx, a, b)
			original := string(syncfixture.HeavyDocument(t))
			a.core.set(original)
			done := make(chan error, 1)
			go func() {
				_, err := a.SyncNow(ctx, "")
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatal("publication finished before peer apply", err)
			case <-ctx.Done():
				unblock()
				<-done
				t.Fatal("peer did not reach apply")
			}
			// Advance A while B is still applying A's original revision.
			const next = `{"next":2}`
			if tc.local {
				a.core.set(next)
				st := checkpoint(t, a)
				defer st.GroupKeys.Clear()
				a.s.change.Lock()
				_, err := a.s.net.publish(ctx, st)
				a.s.change.Unlock()
				must(t, err)
			} else {
				st := checkpoint(t, b)
				defer st.GroupKeys.Clear()
				box, err := crypto.DeriveReadBoxSecrets(st.GroupKey, st.Manifest.GroupID, st.Manifest.KeyGen)
				must(t, err)
				defer box.Clear()
				h := crypto.SyncHeader{SuiteVersion: connect.SuiteVersion, KeyGen: st.Manifest.KeyGen, MailboxID: box.MailboxID, SyncRevision: 2}
				sealed, err := crypto.SealSyncPackage(box.SyncPayloadKey, &h, []byte(next))
				must(t, err)
				sig, err := crypto.SignSyncPackage(st.Device.Identity, h, sealed)
				must(t, err)
				a.s.change.Lock()
				err = a.s.net.receive(ctx, connect.SyncPackage{Header: connect.SyncHeader(h), Sealed: sealed, Signature: sig})
				a.s.change.Unlock()
				must(t, err)
			}
			unblock()
			must(t, <-done)
			b.core.check(t, original)
			a.s.change.Lock()
			defer a.s.change.Unlock()
			if primary.acks != 1 || string(primary.acked.DocumentJSON) != original || a.s.revision != 2 {
				t.Fatal("late ack lost the original document or changed the newer watermark")
			}
			if tc.local && (a.s.export == nil || a.s.export.header.SyncRevision != 2 || a.s.export.acked) {
				t.Fatal("late ack consumed the newer export")
			}
		})
	}
}
