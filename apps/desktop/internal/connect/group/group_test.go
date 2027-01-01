package group

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

func device(t *testing.T) crypto.Device {
	t.Helper()
	k, err := crypto.GenerateEncapKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return crypto.Device{Name: "host", Identity: crypto.GenerateIdentityKeyPair(), Encap: k}
}

func fixture(t *testing.T) (GroupManifest, crypto.Device, crypto.Device, crypto.Device) {
	t.Helper()
	a, b, c := device(t), device(t), device(t)
	m, err := NewManifest(a)
	if err != nil || m.VerifyInitial(a.Identity.DeviceID()) != nil {
		t.Fatal("founder", err)
	}
	for _, d := range []crypto.Device{b, c} {
		m, err = m.Add(a.Identity, Member{d.Public(), connect.Follower, DefaultScope(connect.Follower)})
		if err != nil {
			t.Fatal(err)
		}
	}
	return m, a, b, c
}

func TestAuthorization(t *testing.T) {
	m, a, b, c := fixture(t)
	if _, err := m.SetRole(b.Identity, b.Identity.DeviceID(), connect.Primary, DefaultScope(connect.Primary)); err != connect.NotAllowed {
		t.Fatal(err)
	}
	if _, _, err := m.Remove(b.Identity, c.Identity.DeviceID()); err != connect.NotAllowed {
		t.Fatal(err)
	}
	// B signs a structurally valid self-promotion. Authority in the proposed
	// manifest must never be used to authenticate that manifest.
	body := m.successor()
	body.Members[1].Role = connect.Primary
	forged, err := sign(body, b.Identity)
	if err != nil || m.VerifyNext(forged) != connect.NotAllowed {
		t.Fatal("self-promotion", err)
	}
	legit, err := m.SetRole(a.Identity, b.Identity.DeviceID(), connect.Primary, DefaultScope(connect.Primary))
	if err != nil || m.VerifyNext(legit) != nil {
		t.Fatal("promotion", err)
	}
	if legit.VerifyNext(legit) != connect.StaleGeneration || legit.VerifyNext(m) != connect.StaleGeneration {
		t.Fatal("stale manifest")
	}
	sibling, err := m.SetRole(a.Identity, c.Identity.DeviceID(), connect.Restricted, DefaultScope(connect.Restricted))
	if err != nil {
		t.Fatal(err)
	}
	child, err := legit.SetRole(b.Identity, c.Identity.DeviceID(), connect.Primary, DefaultScope(connect.Primary))
	if err != nil || sibling.VerifyNext(child) != connect.StaleGeneration {
		t.Fatal("fork", err)
	}
	for _, modify := range []func(*Content){
		func(c *Content) { c.KeyGen += 2 },
		func(c *Content) { c.Members[1].Encap = device(t).Encap.Public() },
		func(c *Content) { c.Members = c.Members[:2] },
		func(c *Content) { c.Revoked = append(c.Revoked, c.Members[2].DeviceID); c.Members = c.Members[:2] },
	} {
		bad := m.successor()
		modify(&bad)
		signed, err := sign(bad, a.Identity)
		if err != nil || m.VerifyNext(signed) == nil {
			t.Fatal("invalid signed transition", err)
		}
	}
}

func TestRekeyMigration(t *testing.T) {
	m, a, offline, removed := fixture(t)
	id := removed.Identity.DeviceID()
	beacon, key, err := m.Remove(a.Identity, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(beacon)
	if err != nil {
		t.Fatal(err)
	}
	var received RekeyBeacon
	if err := connect.DecodeStrict(data, &received); err != nil {
		t.Fatal(err)
	}
	next := received.Manifest
	if next.Generation != m.Generation+1 || next.KeyGen != m.KeyGen+1 || len(received.Envelopes) != 2 {
		t.Fatal("wrong generation or recipients")
	}
	for _, d := range []crypto.Device{a, offline} {
		if got, err := m.OpenRekey(received, d); err != nil || got.GroupKey != key.GroupKey || (d.Identity.DeviceID() == a.Identity.DeviceID()) != (got.GroupWriteSecret == key.GroupWriteSecret) {
			t.Fatal("migration", err)
		}
	}
	if _, err := m.OpenRekey(received, removed); err != connect.Revoked {
		t.Fatal(err)
	}
	for _, env := range received.Envelopes {
		if env.DeviceID == id {
			t.Fatal("removed member has envelope")
		}
		if _, err := crypto.OpenGroupKeyEnvelope(removed.Encap, next.GroupID, next.KeyGen, env.DeviceID, connect.Primary, env.Wrapped); err == nil {
			t.Fatal("opened another device's envelope")
		}
	}
	if _, err := next.Add(a.Identity, m.Members[2]); err != connect.Revoked {
		t.Fatal(err)
	}
	resurrect := next.successor()
	resurrect.Revoked = []string{}
	resurrect.Members = append(resurrect.Members, m.Members[2])
	forged, err := sign(resurrect, a.Identity)
	if err != nil || next.VerifyNext(forged) != connect.Revoked {
		t.Fatal("resurrection", err)
	}
	// A forged signer ID can name a revoked device. Only a signed removal
	// of the local recipient may surface as Revoked from OpenRekey.
	fake, unused, err := next.Rekey(a.Identity, nil)
	unused.Clear()
	if err != nil {
		t.Fatal(err)
	}
	fake.Manifest.Signature.SignerDeviceID = id
	if _, err := next.OpenRekey(fake, offline); err != connect.VerifyFailed {
		t.Fatal("unauthenticated revocation", err)
	}
	rollback := next.successor()
	rollback.KeyGen--
	stale, err := sign(rollback, a.Identity)
	if err != nil || next.VerifyNext(stale) != connect.StaleGeneration {
		t.Fatal("key rollback", err)
	}
	received.Envelopes[0].Wrapped[0] ^= 1
	if _, err := m.OpenRekey(received, offline); err == nil {
		t.Fatal("modified other recipient accepted")
	}
	beacon.Manifest.Signature.MLDSA65Sig[0] ^= 1
	if _, err := m.OpenRekey(beacon, offline); err == nil {
		t.Fatal("invalid manifest")
	}
}

func TestRevokedCannotReconnect(t *testing.T) {
	m, a, _, removed := fixture(t)
	b, _, err := m.Remove(a.Identity, removed.Identity.DeviceID())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server, client := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	key := crypto.NewGroupSyncKey()
	startTestWorker(t, func() { _, err := crypto.AcceptGroup(ctx, server, a, key, b.Manifest.Admit); done <- err })
	if _, err := crypto.DialGroup(ctx, client, removed, a.Identity.DeviceID(), key, m.Admit); err == nil {
		t.Fatal("revoked client received an accepted session")
	}
	if err := <-done; err != connect.Revoked {
		t.Fatal("revoked device admitted", err)
	}
}

func TestPresets(t *testing.T) {
	keys := crypto.NewGroupKeys()
	write, err := crypto.DeriveWriteToken(keys.GroupWriteSecret, "group", 1)
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.DeriveReadBoxSecrets(keys.GroupKey, "group", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []connect.Role{connect.Primary, connect.Follower, connect.Restricted} {
		scope := DefaultScope(role)
		full := role != connect.Restricted
		if !scope.Services || !scope.Policies || !scope.Pricing || scope.Tokens != full || scope.Credentials != full || DefaultRemoteUpdate(role) != full {
			t.Fatal(role)
		}
		tokens, err := TokensFor(role, keys, "group", 1)
		if err != nil || !bytes.Equal(tokens.Read, box.ReadToken[:]) || (role == connect.Primary) != bytes.Equal(tokens.Write, write[:]) || role != connect.Primary && tokens.Write != nil {
			t.Fatal(role, err)
		}
	}
}

func startTestWorker(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() { defer close(done); run() }()
}

func TestOpenRekeyChecksFrameBeforeGeneration(t *testing.T) {
	m, a, _, _ := fixture(t)
	b, keys, err := m.Rekey(a.Identity, nil)
	keys.Clear()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manifest.OpenRekey(b, a); err != connect.StaleGeneration {
		t.Fatal("valid replay", err)
	}
	for _, field := range []string{"group", "generation", "envelopes"} {
		incomplete := b
		switch field {
		case "group":
			incomplete.Manifest.GroupID = ""
		case "generation":
			incomplete.Manifest.Generation = 0
		case "envelopes":
			incomplete.Envelopes = nil
		}
		if _, err := b.Manifest.OpenRekey(incomplete, a); err != connect.InvalidFrame {
			t.Fatal("missing", field, err)
		}
	}
}

func TestSetName(t *testing.T) {
	m, a, b, _ := fixture(t)
	id := b.Identity.DeviceID()
	for _, edit := range []func(*crypto.IdentityKeyPair, string, string) (GroupManifest, error){m.SetName, m.SetNameWithRekey} {
		if _, err := edit(a.Identity, id, " "); err != connect.InvalidFrame {
			t.Fatal("invalid name", err)
		}
		if _, err := edit(a.Identity, "missing", "Work"); err != connect.NotAllowed {
			t.Fatal("unknown member", err)
		}
		if _, err := edit(b.Identity, id, "Work"); err != connect.NotAllowed {
			t.Fatal("follower", err)
		}
	}
	next, err := m.SetName(a.Identity, id, "Work")
	if err != nil || m.VerifyNext(next) != nil || next.KeyGen != m.KeyGen || next.Members[1].Name != "Work" || m.Members[1].Name != b.Name {
		t.Fatal("rename", err)
	}
	rotated, err := m.SetNameWithRekey(a.Identity, id, "Home")
	if err != nil || m.VerifyNext(rotated) != nil || rotated.KeyGen != m.KeyGen+1 || rotated.Members[1].Name != "Home" {
		t.Fatal("rotate", err)
	}
}
