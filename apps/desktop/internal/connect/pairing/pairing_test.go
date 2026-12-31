package pairing

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

type memoryVault struct{ value []byte }

func (v *memoryVault) Get(string) ([]byte, error) {
	if v.value == nil {
		return nil, keystore.ErrNotFound
	}
	return bytes.Clone(v.value), nil
}
func (v *memoryVault) Set(_ string, data []byte) error { v.value = bytes.Clone(data); return nil }

func host(t *testing.T, name string) *store.Store {
	t.Helper()
	return openHost(t, t.TempDir(), name, &memoryVault{})
}

func openHost(t *testing.T, dir, name string, vault store.SecretVault) *store.Store {
	t.Helper()
	h, err := store.Open(t.Context(), dir, name, vault)
	if err != nil {
		t.Fatal(err)
	}
	// Workers registered later must finish before Close and TempDir cleanup.
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Errorf("close %s: %v", name, err)
		}
	})
	return h
}

func snapshot(t *testing.T, h *store.Store) store.State {
	t.Helper()
	state, err := h.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func setup(t *testing.T, role connect.Role, scope connect.SyncScope) (*Invite, Ticket, *store.Store) {
	t.Helper()
	a, b := host(t, "inviter"), host(t, "joiner")
	if err := a.CreateGroup(t.Context()); err != nil {
		t.Fatal(err)
	}
	i, err := NewInvite(t.Context(), a, role, scope, netip.AddrPort{})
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
	return i, ticket, b
}

func yes(context.Context, Confirmation) bool { return true }

func attempt(t *testing.T, i *Invite, ticket Ticket, b *store.Store, server, client Confirm) (group.BoxTokens, error, error) {
	t.Helper()
	// Accept and Join own their pipe ends and enforce the protocol deadlines.
	// Even after Join returns, Accept may still be persisting the acknowledgement.
	ctx := t.Context()
	left, right := net.Pipe()
	done := make(chan error, 1)
	startTestWorker(t, func() { done <- i.Accept(ctx, left, server) })
	tokens, joinErr := Join(ctx, b, ticket, right, client)
	return tokens, <-done, joinErr
}

func TestThreeStepPairing(t *testing.T) {
	for _, role := range []connect.Role{connect.Primary, connect.Follower, connect.Restricted} {
		t.Run(string(role), func(t *testing.T) {
			scope := group.DefaultScope(role)
			scope.Pricing = false
			i, ticket, b := setup(t, role, scope)
			before := snapshot(t, i.host)
			var inviter, joiner Confirmation
			tokens, left, right := attempt(t, i, ticket, b,
				func(_ context.Context, c Confirmation) bool { inviter = c; return true },
				func(_ context.Context, c Confirmation) bool { joiner = c; return true })
			if left != nil || right != nil {
				t.Fatal(left, right)
			}
			if inviter.Code != joiner.Code || !regexp.MustCompile("^[0-9]{6}$").MatchString(joiner.Code) ||
				inviter.Scope != scope || joiner.Scope != scope || inviter.Role != role || joiner.Role != role ||
				inviter.Peer.Name != "joiner" || joiner.Peer.Name != "inviter" {
				t.Fatal("confirmation transcript")
			}
			after, joined := snapshot(t, i.host), snapshot(t, b)
			if after.Manifest.Generation != before.Manifest.Generation+1 || before.Manifest.VerifyNext(joined.Manifest) != nil || joined.GroupKey != before.GroupKey || after.GroupKey != joined.GroupKey {
				t.Fatal("installation")
			}
			id := joined.Device.Identity.DeviceID()
			member, err := joined.Manifest.Member(id)
			if err != nil || member.Role != role || member.Scope != scope {
				t.Fatal("membership", err)
			}
			local, err := b.Peer(t.Context(), id)
			if err != nil || local.AllowRemoteUpdate != group.DefaultRemoteUpdate(role) {
				t.Fatal("update policy", err)
			}
			if !joined.Valid(role) {
				t.Fatal("vault authority mismatch")
			}
			write, err := crypto.DeriveWriteToken(before.GroupWriteSecret, joined.Manifest.GroupID, joined.Manifest.KeyGen)
			if err != nil {
				t.Fatal(err)
			}
			box, err := crypto.DeriveReadBoxSecrets(joined.GroupKey, joined.Manifest.GroupID, joined.Manifest.KeyGen)
			if err != nil || !bytes.Equal(tokens.Read, box.ReadToken[:]) || role == connect.Primary && !bytes.Equal(tokens.Write, write[:]) ||
				role != connect.Primary && tokens.Write != nil {
				t.Fatal("delivered credentials", err)
			}
			if _, err := i.URI(); err != ErrBurned {
				t.Fatal("reusable URI", err)
			}
			if role != connect.Primary {
				if _, err := NewInvite(t.Context(), b, role, scope, netip.AddrPort{}); err != connect.NotAllowed {
					t.Fatal("non-primary inviter", err)
				}
			}
		})
	}
}

func TestWrongProofBurnsOnThirdFailure(t *testing.T) {
	i, ticket, b := setup(t, connect.Primary, group.DefaultScope(connect.Primary))
	ticket.secret[0] ^= 1
	for n := 1; n <= 3; n++ {
		_, server, client := attempt(t, i, ticket, b, nil, nil)
		want := error(ErrInvalidSecret)
		if n == 3 {
			want = connect.RateLimited
		}
		if server != want || client != ErrInvalidSecret {
			t.Fatal(n, server, client)
		}
	}
	if _, err := i.URI(); err != connect.RateLimited {
		t.Fatal(err)
	}
	if snapshot(t, i.host).Manifest.Generation != 1 || snapshot(t, b).Manifest.Generation != 0 {
		t.Fatal("committed with wrong proof")
	}
}

func TestConcurrentHijack(t *testing.T) {
	i, ticket, b := setup(t, connect.Follower, group.DefaultScope(connect.Follower))
	ctx := t.Context()
	a1, b1 := net.Pipe()
	waiting := make(chan struct{})
	release := make(chan struct{})
	server, client := make(chan error, 1), make(chan error, 1)
	startTestWorker(t, func() {
		server <- i.Accept(ctx, a1, func(ctx context.Context, _ Confirmation) bool {
			close(waiting)
			select {
			case <-release:
				return true
			case <-ctx.Done():
				return false
			}
		})
	})
	startTestWorker(t, func() { _, err := Join(ctx, b, ticket, b1, yes); client <- err })
	select {
	case <-waiting:
	case err := <-server:
		t.Fatal("early server exit", err)
	case err := <-client:
		t.Fatal("early client exit", err)
	}
	// A second claim must return Busy before I/O. Close the unused peer so
	// an unexpected handshake fails immediately.
	a2, b2 := net.Pipe()
	b2.Close()
	if err := i.Accept(ctx, a2, yes); err != connect.Busy {
		t.Fatal("hijack", err)
	}
	if snapshot(t, i.host).Manifest.Generation != 1 {
		t.Fatal("committed before both confirmations")
	}
	close(release)
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	if err := <-client; err != nil {
		t.Fatal(err)
	}
}

func TestCancellationAndDisconnect(t *testing.T) {
	for _, side := range []string{"inviter", "joiner", "cancel", "disconnect"} {
		t.Run(side, func(t *testing.T) {
			i, ticket, b := setup(t, connect.Restricted, group.DefaultScope(connect.Restricted))
			if side == "disconnect" {
				a, peer := net.Pipe()
				peer.Close()
				if err := i.Accept(t.Context(), a, yes); err == nil {
					t.Fatal("accepted closed stream")
				}
			} else {
				_, server, client := attempt(t, i, ticket, b, func(_ context.Context, _ Confirmation) bool {
					if side == "cancel" {
						i.Cancel()
					}
					return side != "inviter"
				}, func(context.Context, Confirmation) bool { return side != "joiner" })
				if server == nil || client == nil {
					t.Fatal("committed without consent", server, client)
				}
			}
			if _, err := i.URI(); err != ErrBurned {
				t.Fatal("not burned", err)
			}
			if snapshot(t, i.host).Manifest.Generation != 1 || snapshot(t, b).Manifest.Generation != 0 {
				t.Fatal("partial join")
			}
		})
	}
}

func TestExpiryCancelsActive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		i := &Invite{done: make(chan struct{}), ticket: Ticket{secret: [16]byte{1}}}
		i.start()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if _, err := i.claim(cancel); err != nil {
			t.Fatal(err)
		}
		<-i.Done()
		if time.Since(start) != 5*time.Minute || ctx.Err() == nil {
			t.Fatal("timer did not expire active invite")
		}
		if _, err := i.URI(); err != connect.Expired || i.ticket.secret != ([16]byte{}) {
			t.Fatal("expired secret retained", err)
		}
	})
}

// This stand-in endpoint possesses a valid hybrid identity but not the one
// in the ticket. Observe the TLS application stream before the client exits.
func TestFingerprintBeforeProof(t *testing.T) {
	i, ticket, b := setup(t, connect.Primary, group.DefaultScope(connect.Primary))
	attacker := snapshot(t, i.host).Device
	ticket.Fingerprint = strings.Repeat("a", 64)
	pubKey, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pubKey, priv)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}}
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	a, c := net.Pipe()
	defer a.Close()
	server := tls.Server(a, cfg)
	done := make(chan error, 1)
	startTestWorker(t, func() { _, err := Join(ctx, b, ticket, c, yes); done <- err })
	if err := server.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	state := server.ConnectionState()
	binding, err := state.ExportKeyingMaterial(crypto.ExporterLabel, nil, 32)
	if err != nil {
		t.Fatal(err)
	}
	pub := attacker.Public()
	data, err := connect.CanonicalJSON(pub)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := attacker.Identity.Sign("tls-server", append(binding, data...))
	if err != nil {
		t.Fatal(err)
	}
	if err := connect.WriteJSON(server, connect.MaxControlFrame, struct {
		Device    crypto.PublicDevice `json:"device"`
		Signature crypto.Signature    `json:"signature"`
	}{pub, sig}); err != nil {
		t.Fatal(err)
	}
	if n, err := server.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatal("client disclosed data before pin verification")
	}
	if err := <-done; err != connect.IdentityChanged {
		t.Fatal(err)
	}
}

func TestCodeMismatch(t *testing.T) {
	i, ticket, b := setup(t, connect.Primary, group.DefaultScope(connect.Primary))
	ctx := t.Context()
	a, c := net.Pipe()
	defer c.Close()
	done := make(chan error, 1)
	startTestWorker(t, func() { done <- i.Accept(ctx, a, yes) })
	device := snapshot(t, b).Device
	s, err := crypto.Dial(ctx, c, device, ticket.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	var p proposal
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &p); err != nil {
		t.Fatal(err)
	}
	mac, _, err := ticket.bind(s.Binding, s.Peer, device.Public(), p)
	if err != nil {
		t.Fatal(err)
	}
	if err := connect.WriteJSON(s, connect.MaxControlFrame, proof{mac}); err != nil {
		t.Fatal(err)
	}
	var verified receipt
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &verified); err != nil || !verified.OK {
		t.Fatal(err)
	}
	if err := connect.WriteJSON(s, connect.MaxControlFrame, confirmationCode{"wrong"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != ErrConfirmation {
		t.Fatal(err)
	}
	if _, err := i.URI(); err != ErrBurned {
		t.Fatal("reusable invite", err)
	}
	if snapshot(t, i.host).Manifest.Generation != 1 {
		t.Fatal("committed on mismatch")
	}
}

func startTestWorker(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() { defer close(done); run() }()
}
