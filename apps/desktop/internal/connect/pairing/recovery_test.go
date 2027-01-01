package pairing

import (
	"encoding/json"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

type interruptedVault struct {
	memoryVault
	beforeSet func() error
}

func (v *interruptedVault) Set(name string, b []byte) error {
	if f := v.beforeSet; f != nil {
		v.beforeSet = nil
		if err := f(); err != nil {
			return err
		}
	}
	return v.memoryVault.Set(name, b)
}

type deadlineConn struct {
	net.Conn
	limit time.Duration
}

func (c *deadlineConn) SetDeadline(deadline time.Time) error {
	c.limit = time.Until(deadline)
	return c.Conn.SetDeadline(deadline)
}

func fresh(t *testing.T, a *store.Store, role connect.Role) (*Invite, Ticket) {
	t.Helper()
	i, err := NewInvite(t.Context(), a, role, group.DefaultScope(role), netip.AddrPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(i.Cancel)
	uri, err := i.URI()
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	return i, ticket
}

func TestPairingWaitsForInstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := host(t, "inviter")
		if err := a.CreateGroup(t.Context()); err != nil {
			t.Fatal(err)
		}
		v := &interruptedVault{}
		b := openHost(t, t.TempDir(), "joiner", v)
		i, ticket := fresh(t, a, connect.Primary)
		// Advance virtual time during installation, after the grant was sent
		// but still within the acknowledgement window.
		v.beforeSet = func() error {
			<-time.After(6 * time.Second)
			return nil
		}
		if _, server, client := attempt(t, i, ticket, b, yes, yes); server != nil || client != nil {
			t.Fatal(server, client)
		}
	})
}

func TestPairingRecovery(t *testing.T) {
	for _, failure := range []string{"install", "ack", "ack-and-rotations", "fork-install", "fork-ack"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			inviterVault := &memoryVault{}
			dir := t.TempDir()
			a := openHost(t, dir, "a", inviterVault)
			restartInviter := func() {
				t.Helper()
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
				a = openHost(t, dir, "a", inviterVault)
			}
			if err := a.CreateGroup(ctx); err != nil {
				t.Fatal(err)
			}
			other := pairMember(t, a, connect.Primary)
			v := &interruptedVault{}
			b := openHost(t, t.TempDir(), "b", v)
			i, ticket := fresh(t, a, connect.Follower)
			left, right := net.Pipe()
			observed := &deadlineConn{Conn: left}
			installFailed := strings.HasSuffix(failure, "install")
			if installFailed {
				v.beforeSet = func() error { return store.ErrKeystoreLocked }
			} else {
				v.beforeSet = right.Close
			}
			done := make(chan error, 1)
			startTestWorker(t, func() { done <- i.Accept(ctx, observed, yes) })
			_, joinErr := Join(ctx, b, ticket, right, yes)
			if acceptErr := <-done; acceptErr == nil || joinErr == nil {
				t.Fatal("expected interruption before acknowledgement", acceptErr, joinErr)
			}
			if observed.limit <= 0 || observed.limit > 15*time.Second {
				t.Fatal("unbounded acknowledgement")
			}
			restartInviter()
			id := snapshot(t, b).Device.Identity.DeviceID()
			grant := snapshot(t, a).Manifest
			var head group.GroupManifest
			if strings.HasPrefix(failure, "fork-") {
				// A concurrent rotation wins deterministically. Its subsequent
				// merge must retain the grant's now two-keys-old parent.
				sibling, err := other.Rekey(ctx)
				if err != nil {
					t.Fatal(err)
				}
				merged, err := other.Reconcile(ctx, grant)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.ApplyReconciliation(ctx, sibling.Manifest, merged); err != nil {
					t.Fatal(err)
				}
				head = merged.Manifest
				restartInviter()
			} else {
				if err := other.CommitManifest(ctx, grant); err != nil {
					t.Fatal(err)
				}
				if failure == "ack" {
					pairMember(t, other, connect.Follower)
				} else {
					if _, err := other.SetRole(ctx, snapshot(t, other).Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Services: true}); err != nil {
						t.Fatal(err)
					}
				}
				head = snapshot(t, other).Manifest
				if err := a.CommitManifest(ctx, head); err != nil {
					t.Fatal(err)
				}
				if failure == "ack-and-rotations" {
					for range 2 {
						beacon, err := other.Rekey(ctx)
						if err != nil {
							t.Fatal(err)
						}
						if err := a.ApplyRekey(ctx, beacon); err != nil {
							t.Fatal(err)
						}
						head = beacon.Manifest
					}
				}
			}
			original, err := a.PendingGrant(ctx, id, head.Generation)
			if err != nil || !reflect.DeepEqual(original, grant) {
				t.Fatal("original grant lost", err)
			}
			if err := a.AcknowledgeJoin(ctx, id, head.Generation); err != connect.StaleGeneration {
				t.Fatal("ack for wrong generation", err)
			}
			if pending, err := a.PendingJoin(ctx, id, grant.Generation); err != nil || !pending {
				t.Fatal("missing pending grant", err)
			}
			if applied := snapshot(t, b).Manifest.Generation != 0; applied != !installFailed {
				t.Fatal("unexpected installation")
			}
			retry, newTicket := fresh(t, a, connect.Follower)
			if _, server, client := attempt(t, retry, newTicket, b, yes, yes); server != nil || client != nil {
				t.Fatal(server, client)
			}
			if pending, err := a.PendingJoin(ctx, id, grant.Generation); err != nil || pending {
				t.Fatal("grant still pending", err)
			}
			if err := a.AcknowledgeJoin(ctx, id, grant.Generation); err != nil {
				t.Fatal("non-idempotent ack", err)
			}
			if strings.HasPrefix(failure, "fork-") {
				history, err := b.ManifestHistory(ctx, 0)
				if err != nil || len(history) != 2 || history[0].VerifyNext(history[1]) != nil || !reflect.DeepEqual(history[1], head) {
					t.Fatal("joiner retained divergent history", err)
				}
			}
			if snapshot(t, a).GroupKey != snapshot(t, b).GroupKey {
				t.Fatal("stale key after catch-up")
			}
			if !reflect.DeepEqual(snapshot(t, a).Manifest, head) || !reflect.DeepEqual(snapshot(t, b).Manifest, head) {
				t.Fatal("duplicate grant")
			}
		})
	}
}

func TestGoldenPairing(t *testing.T) {
	p := proposal{Role: connect.Restricted, Scope: group.DefaultScope(connect.Restricted)}
	data, err := connect.CanonicalJSON(p)
	if err != nil || string(data) != `{"role":"restricted","scope":{"services":true,"credentials":false,"policies":true,"pricing":true,"tokens":false}}` {
		t.Fatal("proposal encoding", err)
	}
	for _, v := range []any{Ticket{}, &Invite{}, group.BoxTokens{}} {
		if _, err := json.Marshal(v); err == nil {
			t.Fatal("marshaled a secret")
		}
	}
}
func pairMember(t *testing.T, a *store.Store, role connect.Role) *store.Store {
	t.Helper()
	b := host(t, "joining")
	i, ticket := fresh(t, a, role)
	tokens, server, client := attempt(t, i, ticket, b, yes, yes)
	tokens.Clear()
	if server != nil || client != nil {
		t.Fatal(server, client)
	}
	return b
}

func TestFourDeviceForkConvergence(t *testing.T) {
	ctx := t.Context()
	a := host(t, "founder")
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	b := pairMember(t, a, connect.Primary)
	first := pairMember(t, a, connect.Follower)
	second := pairMember(t, b, connect.Follower)
	left, right := snapshot(t, a).Manifest, snapshot(t, b).Manifest
	beacon, err := a.Reconcile(ctx, right)
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []struct {
		host    *store.Store
		sibling group.GroupManifest
	}{{b, left}, {first, right}, {second, left}} {
		if err := peer.host.ApplyReconciliation(ctx, peer.sibling, beacon); err != nil {
			t.Fatal(err)
		}
		state := snapshot(t, peer.host)
		if len(state.Manifest.Members) != 4 || !reflect.DeepEqual(state.Manifest, beacon.Manifest) || state.GroupKey != snapshot(t, a).GroupKey {
			t.Fatal("divergent branch")
		}
	}
}

func TestNewPrimaryCanRecoverOlderOfflinePeer(t *testing.T) {
	ctx := t.Context()
	a := host(t, "founder")
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	offline := pairMember(t, a, connect.Follower)
	pairMember(t, a, connect.Restricted)
	primary := pairMember(t, a, connect.Primary)
	beacon, err := primary.Rekey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := offline.ApplyRekey(ctx, beacon); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, offline).GroupKey != snapshot(t, primary).GroupKey {
		t.Fatal("offline migration")
	}
}

func TestLargePairingDelivery(t *testing.T) {
	ctx := t.Context()
	a, b := host(t, "founder"), host(t, "joining")
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	state := snapshot(t, a)
	for range 13 {
		encap, err := crypto.GenerateEncapKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		device := crypto.Device{Name: "member", Identity: crypto.GenerateIdentityKeyPair(), Encap: encap}
		next, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: device.Public(), Role: connect.Follower})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.CommitManifest(ctx, next); err != nil {
			t.Fatal(err)
		}
		state.Manifest = next
	}
	data, err := connect.CanonicalJSON(state.Manifest)
	if err != nil || len(data) <= connect.MaxControlFrame {
		t.Fatal("fixture must exceed control limit")
	}
	i, ticket := fresh(t, a, connect.Follower)
	if _, server, client := attempt(t, i, ticket, b, yes, yes); server != nil || client != nil {
		t.Fatal(server, client)
	}
}

func TestReconciliationIssuerCanRedeliverLosingGrant(t *testing.T) {
	ctx := t.Context()
	a := host(t, "founder")
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	b := pairMember(t, a, connect.Primary)
	parent := snapshot(t, a).Manifest
	type branch struct {
		primary, joiner *store.Store
		grant           group.GroupManifest
	}
	// Both primaries committed an addition before either install finished.
	// Select by the actual signed digest to cover either ordering.
	pending := func(s *store.Store) branch {
		j := host(t, "joiner")
		pub := snapshot(t, j).Device.Public()
		state := snapshot(t, s)
		grant, err := parent.Add(state.Device.Identity, group.Member{PublicDevice: pub, Role: connect.Follower, Scope: group.DefaultScope(connect.Follower)})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CommitPairing(ctx, grant, pub.DeviceID); err != nil {
			t.Fatal(err)
		}
		return branch{s, j, grant}
	}
	left, right := pending(a), pending(b)
	winner, _, err := parent.MergeFork(left.grant, right.grant)
	if err != nil {
		t.Fatal(err)
	}
	loser := left
	if reflect.DeepEqual(winner, left.grant) {
		loser = right
	}
	merged, err := loser.primary.Reconcile(ctx, winner)
	if err != nil {
		t.Fatal(err)
	}
	// A sibling plus an ordinary signed successor is not merge evidence.
	fake, unusedKeys, err := winner.Rekey(snapshot(t, a).Device.Identity, nil)
	unusedKeys.Clear()
	if err != nil {
		t.Fatal(err)
	}
	for _, steps := range [][]group.GroupManifest{{winner}, {winner, fake.Manifest}, {loser.grant, merged.Manifest}} {
		if _, err := loser.grant.GrantPath([]group.GroupManifest{parent}, steps); err == nil {
			t.Fatal("accepted incomplete or unrelated fork evidence")
		}
	}
	if _, err := loser.grant.GrantPath(nil, []group.GroupManifest{winner, merged.Manifest}); err == nil {
		t.Fatal("missing parent")
	}
	i, ticket := fresh(t, loser.primary, connect.Follower)
	if _, server, client := attempt(t, i, ticket, loser.joiner, yes, yes); server != nil || client != nil {
		t.Fatal(server, client)
	}
	got := snapshot(t, loser.joiner)
	if !reflect.DeepEqual(got.Manifest, merged.Manifest) || got.GroupKey != snapshot(t, loser.primary).GroupKey {
		t.Fatal("issuer could not recover losing grant")
	}
	history, err := loser.joiner.ManifestHistory(ctx, parent.Generation)
	if err != nil || len(history) != 2 || !reflect.DeepEqual(history[0], winner) || parent.VerifyChain(history) != nil {
		t.Fatal("missing canonical evidence", err)
	}
}
