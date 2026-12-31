package crypto

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

func TestRoleBoundKeys(t *testing.T) {
	d := testDevice(t)
	keys := NewGroupKeys()
	id := d.Identity.DeviceID()
	for _, role := range []connect.Role{connect.Primary, connect.Follower, connect.Restricted} {
		sealed, err := SealGroupKeyEnvelope(d.Encap.Public(), "g", 1, id, role, keys)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []connect.Role{connect.Primary, connect.Follower, connect.Restricted} {
			got, err := OpenGroupKeyEnvelope(d.Encap, "g", 1, id, r, sealed)
			if r != role {
				if err == nil {
					t.Fatal("role substitution")
				}
				continue
			}
			if err != nil || !got.Valid(r) || got.GroupKey != keys.GroupKey {
				t.Fatal(r, err)
			}
			if role == connect.Primary && got != keys {
				t.Fatal("primary did not receive write authority")
			}
		}
	}
	token, err := DeriveWriteToken(keys.GroupWriteSecret, "g", 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := DeriveWriteToken(GroupWriteSecret(keys.GroupKey), "g", 1)
	if err != nil || other == token {
		t.Fatal("read key grants write access")
	}
	if _, err := DeriveWriteToken(GroupWriteSecret{}, "g", 1); err == nil {
		t.Fatal("zero write secret")
	}
	if _, err := OpenGroupKeyEnvelope(nil, "g", 1, id, connect.Primary, nil); err == nil {
		t.Fatal("nil key")
	}
}

func TestSyncSignature(t *testing.T) {
	k := GenerateIdentityKeyPair()
	sealed := make([]byte, 32)
	h := SyncHeader{1, "m", 2, 4, ""}
	input, err := syncSignatureInput(h, sealed)
	if err != nil || string(input[:len(input)-32]) != `{"suite_version":1,"mailbox_id":"m","key_gen":2,"sync_revision":4}` || hex.EncodeToString(input[len(input)-32:]) != "66687aadf862bd776c8fc18b8e9f8e20089714856ee233b3902a591d0d5f2925" {
		t.Fatal("signed sync encoding changed", err)
	}
	sig, err := SignSyncPackage(k, h, sealed)
	if err != nil || VerifySyncPackage(k.Public(), h, sealed, sig) != nil {
		t.Fatal(err)
	}
	h.SyncRevision++
	if VerifySyncPackage(k.Public(), h, sealed, sig) == nil {
		t.Fatal("revision substitution")
	}
	h.SyncRevision--
	sealed[0] ^= 1
	if VerifySyncPackage(k.Public(), h, sealed, sig) == nil {
		t.Fatal("ciphertext substitution")
	}
	if _, err := SignSyncPackage(nil, h, sealed); err == nil {
		t.Fatal("nil signer")
	}
}

func TestNamesAndSecretRedaction(t *testing.T) {
	d := testDevice(t)
	p := d.Public()
	for _, name := range []string{" a", "a ", "a\u200b", "a\u202e", "a\u2028", "a\u2029", "a\n", strings.Repeat("名", 41)} {
		p.Name = name
		if p.Validate() == nil {
			t.Fatal("unsafe name")
		}
	}
	p.Name = strings.Repeat("名", 40)
	if p.Validate() != nil {
		t.Fatal("rune length")
	}
	for _, v := range []any{MigrationKnock{}, NewGroupKeys(), NewGroupSyncKey(), NewGroupWriteSecret(), ReadBoxSecrets{}, WriteToken{}, PayloadKey{}, ReadToken{}, d, d.Identity, d.Encap} {
		if _, err := json.Marshal(v); err == nil || fmt.Sprintf("%v %#v", v, v) != "[redacted] [redacted]" {
			t.Fatal("exposed secret")
		}
	}
}

func TestGroupListenerPrivacy(t *testing.T) {
	a, b := testDevice(t), testDevice(t)
	key := NewGroupSyncKey()
	allow := func(PublicDevice) error { return nil }
	for _, valid := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		left, right := net.Pipe()
		done := make(chan error, 1)
		startTestWorker(t, func() { _, err := AcceptGroup(ctx, left, a, key, allow); done <- err })
		t.Cleanup(func() { cancel(); left.Close(); right.Close() })
		if valid {
			if _, err := DialGroup(ctx, right, b, a.Identity.DeviceID(), key, allow); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		} else {
			c := tls.Client(right, clientTLSConfig())
			if err := c.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			if err := connect.WriteFrame(c, connect.MaxControlFrame, make([]byte, 32)); err != nil {
				t.Fatal(err)
			}
			if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
				t.Fatal("listener disclosed identity")
			}
			if err := <-done; err != connect.NotAllowed {
				t.Fatal(err)
			}
		}
		cancel()
		left.Close()
		right.Close()
	}
}
