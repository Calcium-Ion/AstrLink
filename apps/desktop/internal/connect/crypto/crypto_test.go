package crypto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

func testDevice(t *testing.T) Device {
	t.Helper()
	k, err := GenerateEncapKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return Device{Name: "device", Identity: GenerateIdentityKeyPair(), Encap: k}
}

func TestHybridSignature(t *testing.T) {
	k := GenerateIdentityKeyPair()
	pub := k.Public()
	sum := sha256.Sum256(pub)
	if k.DeviceID() != hex.EncodeToString(sum[:]) || len(pub.Fingerprint()) != 71 || strings.ToLower(strings.ReplaceAll(pub.Fingerprint(), "-", "")) != k.DeviceID() {
		t.Fatal("fingerprint")
	}
	message := []byte("test")
	sig, err := k.Sign("test", message)
	if err != nil || pub.Verify("test", message, sig) != nil {
		t.Fatal("verify", err)
	}
	for _, change := range []func(*Signature){
		func(s *Signature) { s.Ed25519Sig = bytes.Clone(s.Ed25519Sig); s.Ed25519Sig[0] ^= 1 },
		func(s *Signature) { s.MLDSA65Sig = bytes.Clone(s.MLDSA65Sig); s.MLDSA65Sig[0] ^= 1 },
		func(s *Signature) { s.Ed25519Sig = nil }, func(s *Signature) { s.MLDSA65Sig = nil },
		func(s *Signature) { s.SigAlg = "ed25519" }, func(s *Signature) { s.SuiteVersion++ },
		func(s *Signature) { s.SignerDeviceID = "other" },
	} {
		bad := sig
		change(&bad)
		if pub.Verify("test", message, bad) == nil {
			t.Fatal("accepted modified signature")
		}
	}
	if pub.Verify("other", message, sig) == nil || pub.Verify("test", nil, sig) == nil {
		t.Fatal("replayed signature")
	}
}

func TestEnvelopeBinding(t *testing.T) {
	alice, bob := testDevice(t), testDevice(t)
	id := alice.Identity.DeviceID()
	k := NewGroupKeys()
	sealed, err := SealGroupKeyEnvelope(alice.Encap.Public(), "g", 2, id, connect.Primary, k)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenGroupKeyEnvelope(alice.Encap, "g", 2, id, connect.Primary, sealed); err != nil || got != k {
		t.Fatal("roundtrip", err)
	}
	for _, tc := range []struct {
		k     *EncapKeyPair
		g, id string
		gen   uint64
	}{
		{bob.Encap, "g", id, 2}, {alice.Encap, "h", id, 2}, {alice.Encap, "g", id, 3}, {alice.Encap, "g", bob.Identity.DeviceID(), 2},
	} {
		if _, err := OpenGroupKeyEnvelope(tc.k, tc.g, tc.gen, tc.id, connect.Primary, sealed); err == nil {
			t.Fatal("unbound envelope")
		}
	}
	sealed[0] ^= 1
	if _, err := OpenGroupKeyEnvelope(alice.Encap, "g", 2, id, connect.Primary, sealed); err == nil {
		t.Fatal("tampered envelope")
	}
}

func TestBoxDomainsAndAAD(t *testing.T) {
	key := NewGroupSyncKey()
	b, err := DeriveReadBoxSecrets(key, "a", 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := hex.DecodeString(b.MailboxID)
	if err != nil || len(id) != 32 || b.MailboxID != strings.ToLower(b.MailboxID) {
		t.Fatal("invalid mailbox")
	}
	writeSecret := NewGroupWriteSecret()
	token, err := DeriveWriteToken(writeSecret, "a", 1)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[[32]byte]bool{}
	for _, v := range [][32]byte{key, [32]byte(id), b.ReadToken, token, b.SyncPayloadKey} {
		if seen[v] || v == ([32]byte{}) {
			t.Fatal("domain collision")
		}
		seen[v] = true
	}
	for _, tc := range []struct {
		id  string
		gen uint64
	}{{"a", 2}, {"b", 1}} {
		other, err := DeriveReadBoxSecrets(key, tc.id, tc.gen)
		if err != nil || other.MailboxID == b.MailboxID || other.ReadToken == b.ReadToken || other.SyncPayloadKey == b.SyncPayloadKey {
			t.Fatal("reused domain")
		}
	}
	h := SyncHeader{1, b.MailboxID, 1, 3, ""}
	msg := []byte("payload")
	sealed, err := SealSyncPackage(b.SyncPayloadKey, &h, msg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenSyncPackage(b.SyncPayloadKey, h, sealed)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatal("open", err)
	}
	for _, bad := range []SyncHeader{{2, b.MailboxID, 1, 3, ""}, {1, strings.Repeat("0", 64), 1, 3, ""}, {1, b.MailboxID, 2, 3, ""}, {1, b.MailboxID, 1, 2, ""}} {
		if _, err := OpenSyncPackage(b.SyncPayloadKey, bad, sealed); err == nil {
			t.Fatal("modified AAD")
		}
	}
	sealed[0] ^= 1
	if _, err := OpenSyncPackage(b.SyncPayloadKey, h, sealed); err == nil {
		t.Fatal("modified nonce")
	}
}

func TestAuthenticatedTLS(t *testing.T) {
	server, client := testDevice(t), testDevice(t)
	config, err := serverTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []*tls.Config{config, clientTLSConfig()} {
		if cfg.MinVersion != tls.VersionTLS13 || len(cfg.CurvePreferences) != 1 || cfg.CurvePreferences[0] != tls.X25519MLKEM768 || !cfg.SessionTicketsDisabled {
			t.Fatal("TLS settings")
		}
	}
	var previous [32]byte
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		a, b := net.Pipe()
		type result struct {
			s   *Session
			err error
		}
		done := make(chan result, 1)
		startTestWorker(t, func() {
			s, err := Accept(ctx, a, server, func(p PublicDevice) error {
				if p.DeviceID != client.Identity.DeviceID() {
					return connect.NotAllowed
				}
				return nil
			})
			done <- result{s, err}
		})
		c, err := Dial(ctx, b, client, server.Identity.DeviceID())
		r := <-done
		cancel()
		a.Close()
		b.Close()
		if err != nil || r.err != nil {
			t.Fatal(err, r.err)
		}
		state := c.ConnectionState()
		if state.Version != tls.VersionTLS13 || state.CurveID != tls.X25519MLKEM768 || c.Binding != r.s.Binding || c.Binding == previous {
			t.Fatal("transport binding")
		}
		previous = c.Binding
	}
}

func TestRejectReplayedHello(t *testing.T) {
	server := testDevice(t)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, err := serverTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	sender := &Session{Conn: tls.Server(a, cfg), Binding: [32]byte{1}}
	receiver := &Session{Conn: tls.Client(b, clientTLSConfig()), Binding: [32]byte{2}}
	stop := context.AfterFunc(ctx, func() { a.Close(); b.Close() })
	defer stop()
	done := make(chan error, 1)
	startTestWorker(t, func() { done <- sender.sendHello(server, "tls-server") })
	if err := receiver.readHello("tls-server"); err != connect.VerifyFailed {
		t.Fatal("channel replay", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func startTestWorker(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() { defer close(done); run() }()
}
