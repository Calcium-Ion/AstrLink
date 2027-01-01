package group

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

func TestChainBoundsAndAuthority(t *testing.T) {
	m, a, b, c := fixture(t)
	first, err := m.SetRole(a.Identity, b.Identity.DeviceID(), connect.Primary, DefaultScope(connect.Primary))
	if err != nil || first.KeyGen != m.KeyGen+1 {
		t.Fatal("promotion", err)
	}
	second, err := first.SetRole(a.Identity, b.Identity.DeviceID(), connect.Restricted, DefaultScope(connect.Restricted))
	if err != nil || second.KeyGen != first.KeyGen+1 {
		t.Fatal("demotion", err)
	}
	if err := m.VerifyChain([]GroupManifest{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyChain([]GroupManifest{second}); err == nil {
		t.Fatal("gap")
	}
	for _, tc := range []struct{ prev, next GroupManifest }{{m, first}, {first, second}} {
		body := tc.next.Content
		body.KeyGen--
		bad, err := sign(body, a.Identity)
		if err != nil || tc.prev.VerifyNext(bad) != connect.StaleGeneration {
			t.Fatal("primary change without rotation", err)
		}
	}
	beacon, keys, err := m.Rekey(a.Identity, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []crypto.Device{b, c} {
		got, err := m.OpenRekey(beacon, d)
		if err != nil || got.GroupKey != keys.GroupKey || got.GroupWriteSecret != (crypto.GroupWriteSecret{}) {
			t.Fatal("read-only key delivery", err)
		}
	}
	if _, _, err := m.Remove(nil, b.Identity.DeviceID()); err == nil {
		t.Fatal("nil signer")
	}
}

func TestForkRevocationWins(t *testing.T) {
	m, a, b, c := fixture(t)
	left, _, err := m.Remove(a.Identity, b.Identity.DeviceID())
	if err != nil {
		t.Fatal(err)
	}
	right, err := m.SetRole(a.Identity, c.Identity.DeviceID(), connect.Restricted, DefaultScope(connect.Restricted))
	if err != nil {
		t.Fatal(err)
	}
	if left.Manifest.VerifyNext(right) != ErrForkDetected {
		t.Fatal("undetected fork")
	}
	_, l, err := m.MergeFork(left.Manifest, right)
	if err != nil {
		t.Fatal(err)
	}
	_, r, err := m.MergeFork(right, left.Manifest)
	if err != nil || !reflect.DeepEqual(l, r) {
		t.Fatal("order-dependent reconciliation", err)
	}
	beacon, keys, err := m.Reconcile(left.Manifest, right, a.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenReconciliation(right, left.Manifest, beacon, b); err != connect.Revoked {
		t.Fatal("resurrected member", err)
	}
	if got, err := m.OpenReconciliation(right, left.Manifest, beacon, c); err != nil || got.GroupKey != keys.GroupKey {
		t.Fatal(err)
	}
}
func TestForkRejectsRemovedOrDemotedSigner(t *testing.T) {
	parent, a, b, _ := fixture(t)
	parent, err := parent.SetRole(a.Identity, b.Identity.DeviceID(), connect.Primary, DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	untrusted, err := parent.Add(a.Identity, Member{device(t).Public(), connect.Primary, DefaultScope(connect.Primary)})
	if err != nil {
		t.Fatal(err)
	}
	revoke, keys, err := parent.Remove(b.Identity, a.Identity.DeviceID())
	keys.Clear()
	if err != nil {
		t.Fatal(err)
	}
	demote, err := parent.SetRole(b.Identity, a.Identity.DeviceID(), connect.Follower, DefaultScope(connect.Follower))
	if err != nil {
		t.Fatal(err)
	}
	for _, honest := range []GroupManifest{revoke.Manifest, demote} {
		for _, branches := range [][2]GroupManifest{{honest, untrusted}, {untrusted, honest}} {
			_, merged, err := parent.MergeFork(branches[0], branches[1])
			if err != ErrForkDetected || len(merged.Members) != 0 {
				t.Fatal("accepted changes from a disqualified signer", err)
			}
		}
	}
}

func TestGoldenRekey(t *testing.T) {
	data, err := connect.CanonicalJSON(Migration{Envelopes: []Envelope{{"peer", []byte{1}}}})
	const expected = `{"manifest":{"group_id":"","generation":0,"suite_version":0,"key_gen":0,"members":null,"revoked":null,"signature":{"suite_version":0,"sig_alg":"","signer_device_id":"","ed25519_sig":null,"mldsa65_sig":null}},"envelopes":[{"device_id":"peer","wrapped":"AQ=="}]}`
	if err != nil || string(data) != expected {
		t.Fatal("migration encoding changed", err)
	}
}

func TestMaximumGroupFrame(t *testing.T) {
	m, a, _, _ := fixture(t)
	body := m.successor()
	body.KeyGen++
	for len(body.Members) < MaxMembers {
		body.Members = append(body.Members, Member{device(t).Public(), connect.Restricted, DefaultScope(connect.Restricted)})
	}
	for n := range MaxRevoked {
		body.Revoked = append(body.Revoked, fmt.Sprintf("%064x", n))
	}
	large, err := m.signNext(body, a.Identity)
	if err != nil {
		t.Fatal(err)
	}
	extra := body
	extra.Members = append(extra.Members, Member{device(t).Public(), connect.Follower, DefaultScope(connect.Follower)})
	if extra.validate() == nil {
		t.Fatal("33 members")
	}
	extra = body
	extra.Revoked = append(extra.Revoked, fmt.Sprintf("%064x", MaxRevoked))
	if extra.validate() == nil {
		t.Fatal("257 tombstones")
	}
	// Never sign just a suffix when history exceeds the relay ceiling.
	var chain []GroupManifest
	for i := range 14 {
		large, err = large.SetRole(a.Identity, a.Identity.DeviceID(), connect.Primary, connect.SyncScope{Services: i%2 == 0})
		if err != nil {
			t.Fatal(err)
		}
		chain = append(chain, large)
	}
	if _, _, err := large.Rekey(a.Identity, chain); err != ErrRekeyRequired {
		t.Fatal("trimmed unbounded history", err)
	}
	anchor := chain[3]
	chain = chain[4:]
	box, keys, err := large.Rekey(a.Identity, chain)
	defer keys.Clear()
	if err != nil || !reflect.DeepEqual(box.Chain, chain) || box.PeerSignature == nil {
		t.Fatal("expected complete mailbox history", err)
	}
	mailbox, err := connect.CanonicalJSON(box)
	if err != nil || len(mailbox) > connect.MaxBoxBytes || len(mailbox) <= connect.MaxSyncFrame {
		t.Fatal("mailbox limit", len(mailbox), err)
	}
	var decoded RekeyBeacon
	if connect.DecodeStrict(mailbox, &decoded) != connect.InvalidFrame || connect.DecodeBoxStrict(mailbox, &decoded) != nil {
		t.Fatal("mailbox and peer limits")
	}
	if got, err := anchor.OpenRekey(decoded, a); err != nil || got != keys {
		t.Fatal("mailbox chain", err)
	}
	b, err := box.ForPeer()
	if err != nil || len(b.Chain) != 0 {
		t.Fatal("compact maximum group", err)
	}
	if got, err := large.OpenRekey(b, a); err != nil || got != keys {
		t.Fatal("compact beacon signature", err)
	}
	raw, err := connect.CanonicalJSON(b)
	if err != nil || len(raw) <= connect.MaxControlFrame {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := connect.WriteMessage(&wire, connect.Message{Version: 1, Method: connect.GroupRekey, Body: raw}); err != nil {
		t.Fatal(err)
	}
	message, err := connect.ReadMessage(&wire)
	if err != nil {
		t.Fatal(err)
	}
	typed, err := message.DecodeRequest()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := connect.CanonicalJSON(typed)
	if err != nil || !bytes.Equal(encoded, raw) {
		t.Fatal("contract diverged from signed beacon", err)
	}
}
