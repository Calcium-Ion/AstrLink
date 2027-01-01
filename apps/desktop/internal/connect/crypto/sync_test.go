package crypto

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/internal/syncfixture"
)

func testSyncHeader() SyncHeader {
	return SyncHeader{SuiteVersion: connect.SuiteVersion, MailboxID: strings.Repeat("a", 64), KeyGen: 2, SyncRevision: 17}
}

func TestHeavySyncPackage(t *testing.T) {
	doc := syncfixture.HeavyDocument(t)
	if len(doc) < 192<<10 || len(doc) > 225<<10 {
		t.Fatalf("expected roughly 200 KiB, got %d bytes", len(doc))
	}
	k := GenerateIdentityKeyPair()
	key := NewGroupSyncKey()
	h := testSyncHeader()
	sealed, err := SealSyncPackage(key, &h, doc)
	if err != nil || h.Encoding != connect.SyncEncodingGzip {
		t.Fatal("compression", err)
	}
	sig, err := SignSyncPackage(k, h, sealed)
	if err != nil || VerifySyncPackage(k.Public(), h, sealed, sig) != nil {
		t.Fatal("signature", err)
	}
	p := connect.SyncPackage{Header: connect.SyncHeader(h), Sealed: sealed, Signature: sig}
	body, err := connect.CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := connect.WriteMessage(&wire, connect.Message{Version: connect.ProtocolVersion, Method: connect.SyncPush, Body: body}); err != nil {
		t.Fatal(err)
	}
	t.Logf("30 providers, 900 models: %d plaintext bytes, %d signed frame bytes", len(doc), wire.Len())
	if wire.Len() >= 40<<10 {
		t.Fatal("signed frame exceeds target")
	}
	got, err := OpenSyncPackage(key, h, sealed)
	if err != nil || !bytes.Equal(got, doc) {
		t.Fatal("round trip", err)
	}
	aead, aad, err := syncCipher(key, h)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := aead.Open(nil, nil, sealed, aad)
	if err != nil || len(compressed) < 10 || binary.LittleEndian.Uint32(compressed[4:8]) != 0 || compressed[9] != 255 {
		t.Fatal("gzip disclosed time or OS", err)
	}
	for _, encoding := range []string{"", "unknown"} {
		bad := h
		bad.Encoding = encoding
		if VerifySyncPackage(k.Public(), bad, sealed, sig) == nil {
			t.Fatal("signature accepted changed encoding")
		}
		if data, err := OpenSyncPackage(key, bad, sealed); err == nil || data != nil {
			t.Fatal("AEAD accepted changed encoding")
		}
	}
}

func TestSyncRawCompatibility(t *testing.T) {
	key := NewGroupSyncKey()
	h := testSyncHeader()
	// Freeze the previous fixed-length AAD independently of syncAAD.
	aead, _, err := syncCipher(key, h)
	if err != nil {
		t.Fatal(err)
	}
	aad, err := hex.DecodeString("01" + strings.Repeat("61", 64) + "00000000000000020000000000000011")
	if err != nil {
		t.Fatal(err)
	}
	doc := bytes.Repeat([]byte("legacy raw snapshot"), 100)
	raw := aead.Seal(nil, nil, doc, aad)
	if got, err := OpenSyncPackage(key, h, raw); err != nil || !bytes.Equal(doc, got) {
		t.Fatal("old raw package", err)
	}
	incompressible := make([]byte, 257)
	for i := range incompressible {
		incompressible[i] = byte(i)
	}
	for _, data := range [][]byte{make([]byte, 256), incompressible} {
		h.Encoding = connect.SyncEncodingGzip
		sealed, err := SealSyncPackage(key, &h, data)
		if err != nil || h.Encoding != "" {
			t.Fatal("expected raw package", err)
		}
		if got, err := aead.Open(nil, nil, sealed, aad); err != nil || !bytes.Equal(got, data) {
			t.Fatal("raw encoding changed", err)
		}
		h.Encoding = connect.SyncEncodingGzip
		if _, err := OpenSyncPackage(key, h, sealed); err != connect.VerifyFailed {
			t.Fatal("raw encoding change did not fail AEAD authentication")
		}
	}
}

func TestSyncDecompressionBounds(t *testing.T) {
	key := NewGroupSyncKey()
	h := testSyncHeader()
	large := make([]byte, MaxSyncPlaintextBytes+1)
	if _, err := SealSyncPackage(key, &h, large); err != errSyncTooLarge {
		t.Fatal("oversized plaintext", err)
	}
	sealed, err := SealSyncPackage(key, &h, large[:MaxSyncPlaintextBytes])
	if err != nil || h.Encoding != connect.SyncEncodingGzip {
		t.Fatal(err)
	}
	if got, err := OpenSyncPackage(key, h, sealed); err != nil || len(got) != MaxSyncPlaintextBytes {
		t.Fatal("exact limit", err)
	}
	aead, aad, err := syncCipher(key, h)
	if err != nil {
		t.Fatal(err)
	}
	gzipData := func(doc []byte) []byte {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		if _, err := w.Write(doc); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	valid := gzipData([]byte("ok"))
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-8] ^= 1
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"bomb", gzipData(large), errSyncTooLarge},
		{"truncated", valid[:len(valid)-1], errSyncGzip},
		{"checksum", corrupt, errSyncGzip},
		{"invalid", []byte("bad"), errSyncGzip},
		{"trailing", append(bytes.Clone(valid), 0), errSyncGzip},
		{"multiple", append(bytes.Clone(valid), valid...), errSyncGzip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sealed := aead.Seal(nil, nil, tc.data, aad)
			if data, err := OpenSyncPackage(key, h, sealed); err != tc.want || data != nil {
				t.Fatal("unexpected result for authenticated gzip", err)
			}
		})
	}
	h.Encoding = ""
	if _, err := OpenSyncPackage(key, h, aead.Seal(nil, nil, large, syncAAD(h))); err != errSyncTooLarge {
		t.Fatal("oversized raw data", err)
	}
	h.Encoding = "unknown"
	if _, err := OpenSyncPackage(key, h, sealed); err != errSyncEncoding {
		t.Fatal("unknown encoding", err)
	}
}
