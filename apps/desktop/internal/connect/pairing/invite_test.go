package pairing

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

func TestNativeURI(t *testing.T) {
	i, ticket, _ := setup(t, connect.Follower, group.DefaultScope(connect.Follower))
	uri, err := i.URI()
	if err != nil || !strings.HasPrefix(uri, "astrlink://pair?v=1&room=") || ticket.Addr.IsValid() {
		t.Fatal("room URI", err)
	}
	for _, bad := range []string{
		strings.Replace(uri, "astrlink:", "https:", 1), strings.Replace(uri, "pair?", "pair/download?", 1),
		strings.Replace(uri, "v=1", "v=2", 1), strings.Replace(uri, "room=", "relay=", 1),
		strings.Replace(uri, "room="+ticket.Room, "room=https://example.org", 1),
		strings.Replace(uri, "role=follower", "role=other", 1),
		uri + "&s=00", uri + "&addr=192.168.0.1:1", uri + "&relay=wss://example.org",
		uri + "&download=https://example.org", uri + "#fragment", uri + "&%73=bad",
		strings.Replace(uri, "s=", "s=%", 1), strings.Replace(uri, "fp=", "fp=f", 1),
	} {
		if _, err := ParseURI(bad); err != connect.InvalidFrame {
			t.Fatal("invalid URI accepted")
		}
	}
	for _, addr := range []string{"192.168.2.4:1234", "100.64.1.1:1010", "[fd00::4]:443"} {
		direct, err := NewInvite(t.Context(), i.host, connect.Restricted, connect.SyncScope{}, netip.MustParseAddrPort(addr))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := direct.URI()
		if err != nil || strings.Contains(raw, "room=") {
			t.Fatal("direct URI", err)
		}
		parsed, err := ParseURI(raw)
		if err != nil || parsed.Addr.String() != addr || parsed.Room != "" {
			t.Fatal("direct address", err)
		}
		direct.Cancel()
	}
	for _, addr := range []string{"8.8.8.8:443", "0.0.0.0:80", "127.0.0.1:9", "192.168.0.1:0", "[fe80::1%eth0]:80"} {
		if _, err := NewInvite(t.Context(), i.host, connect.Primary, connect.SyncScope{}, netip.MustParseAddrPort(addr)); err != connect.InvalidFrame {
			t.Fatal("unexpected direct address", err)
		}
	}
	if _, err := NewInvite(t.Context(), i.host, connect.Primary, connect.SyncScope{Pricing: true}, netip.AddrPort{}); err != connect.InvalidFrame {
		t.Fatal(err)
	}
}

func TestProofCoversTranscript(t *testing.T) {
	i, ticket, b := setup(t, connect.Restricted, group.DefaultScope(connect.Restricted))
	a, j := snapshot(t, i.host).Device.Public(), snapshot(t, b).Device.Public()
	p := proposal{ticket.Role, i.scope}
	binding := [32]byte{1}
	proof, code, err := ticket.bind(binding, a, j, p)
	if err != nil {
		t.Fatal(err)
	}
	same, sameCode, err := ticket.bind(binding, a, j, p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(same, proof) || sameCode != code {
		t.Fatal("inconsistent transcript")
	}
	changed, _, err := ticket.bind([32]byte{2}, a, j, p)
	if err != nil {
		t.Fatal(err)
	}
	swapped, _, err := ticket.bind(binding, j, a, p)
	if err != nil {
		t.Fatal(err)
	}
	role, _, err := ticket.bind(binding, a, j, proposal{connect.Primary, p.Scope})
	if err != nil {
		t.Fatal(err)
	}
	p.Scope.Tokens = true
	scope, _, err := ticket.bind(binding, a, j, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, mac := range [][]byte{changed, swapped, role, scope} {
		if bytes.Equal(mac, proof) {
			t.Fatal("proof was reusable")
		}
	}
}

func TestDeliveryMustMatchConfirmation(t *testing.T) {
	i, ticket, b := setup(t, connect.Restricted, group.DefaultScope(connect.Restricted))
	inviter, local := snapshot(t, i.host), snapshot(t, b).Device
	p := proposal{ticket.Role, i.scope}
	member := group.Member{PublicDevice: local.Public(), Role: p.Role, Scope: p.Scope}
	for _, change := range []func(*delivery, *proposal){
		func(d *delivery, _ *proposal) { d.Envelope[0] ^= 1 },
		func(d *delivery, _ *proposal) { d.Tokens.Read[0] ^= 1 },
		func(d *delivery, _ *proposal) { d.Tokens.Write = make([]byte, 32) },
		func(d *delivery, _ *proposal) { d.Manifest.Signature.Ed25519Sig[0] ^= 1 },
		func(_ *delivery, p *proposal) { p.Scope.Credentials = true },
		func(_ *delivery, p *proposal) { p.Role = connect.Primary },
	} {
		d, err := prepare(inviter, member)
		if err != nil {
			t.Fatal(err)
		}
		expected := p
		change(&d, &expected)
		if _, err := d.verify(inviter.Device.Public(), local, expected); err == nil {
			t.Fatal("accepted changed delivery")
		}
	}
}

func TestStaleInviteCannotCommit(t *testing.T) {
	i, ticket, b := setup(t, connect.Follower, group.DefaultScope(connect.Follower))
	state := snapshot(t, i.host)
	next, err := state.Manifest.SetRole(state.Device.Identity, state.Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Policies: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := i.host.CommitManifest(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if _, err, client := attempt(t, i, ticket, b, yes, yes); err != connect.StaleGeneration || client == nil {
		t.Fatal(err, client)
	}
	if _, err := i.URI(); err != ErrBurned {
		t.Fatal("stale invite not burned")
	}
}
