package crypto

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

type GroupSyncKey [32]byte

func NewGroupSyncKey() (k GroupSyncKey) { rand.Read(k[:]); return k }

type GroupWriteSecret [32]byte
type WriteToken [32]byte
type ReadToken [32]byte
type PayloadKey [32]byte
type GroupKeys struct {
	GroupKey         GroupSyncKey
	GroupWriteSecret GroupWriteSecret
}

func NewGroupWriteSecret() (k GroupWriteSecret) { rand.Read(k[:]); return k }
func NewGroupKeys() GroupKeys                   { return GroupKeys{NewGroupSyncKey(), NewGroupWriteSecret()} }
func (k *GroupKeys) Clear()                     { clear(k.GroupKey[:]); clear(k.GroupWriteSecret[:]) }
func (k GroupKeys) Valid(role connect.Role) bool {
	defer k.Clear()
	return role.Valid() && k.GroupKey != (GroupSyncKey{}) && (role == connect.Primary) == (k.GroupWriteSecret != (GroupWriteSecret{})) && k.GroupKey != GroupSyncKey(k.GroupWriteSecret)
}

type ReadBoxSecrets struct {
	MailboxID      string
	ReadToken      ReadToken
	SyncPayloadKey PayloadKey
}

func (b *ReadBoxSecrets) Clear() { clear(b.ReadToken[:]); clear(b.SyncPayloadKey[:]) }

func DeriveWriteToken(secret GroupWriteSecret, groupID string, keyGen uint64) (WriteToken, error) {
	defer clear(secret[:])
	if secret == (GroupWriteSecret{}) || groupID == "" || keyGen == 0 {
		return WriteToken{}, connect.VerifyFailed
	}
	data, err := hkdf.Key(sha256.New, secret[:], groupContext(groupID, keyGen), "astrlink/connect-write-token/v1", 32)
	defer clear(data)
	if err != nil {
		return WriteToken{}, connect.VerifyFailed
	}
	return WriteToken(data), nil
}

func DeriveReadBoxSecrets(key GroupSyncKey, groupID string, keyGen uint64) (ReadBoxSecrets, error) {
	defer clear(key[:])
	if key == (GroupSyncKey{}) || groupID == "" || keyGen == 0 {
		return ReadBoxSecrets{}, connect.VerifyFailed
	}
	var b ReadBoxSecrets
	defer b.Clear()
	var mailbox [32]byte
	salt := groupContext(groupID, keyGen)
	for _, d := range []struct {
		domain string
		dst    *[32]byte
	}{
		{"astrlink/connect-mailbox/v1", &mailbox},
		{"astrlink/connect-read-token/v1", (*[32]byte)(&b.ReadToken)},
		{"astrlink/connect-sync-payload/v1", (*[32]byte)(&b.SyncPayloadKey)},
	} {
		data, err := hkdf.Key(sha256.New, key[:], salt, d.domain, len(d.dst))
		if err != nil {
			return ReadBoxSecrets{}, connect.VerifyFailed
		}
		copy(d.dst[:], data)
		clear(data)
	}
	b.MailboxID = hex.EncodeToString(mailbox[:])
	return b, nil
}

// SyncHeader is public. The receiver supplies the expected mailbox and key
// generation, and advances its persisted watermark only after authentication.
type SyncHeader connect.SyncHeader

const MaxSyncPlaintextBytes = 8 << 20

var (
	errSyncTooLarge = fmt.Errorf("%w: sync plaintext exceeds 8 MiB", connect.InvalidFrame)
	errSyncEncoding = fmt.Errorf("%w: unsupported sync encoding", connect.InvalidFrame)
	errSyncGzip     = fmt.Errorf("%w: expected one complete gzip member without trailing data", connect.InvalidFrame)
)

func syncSignatureInput(h SyncHeader, sealed []byte) ([]byte, error) {
	if !connect.SyncHeader(h).ValidEncoding() {
		return nil, errSyncEncoding
	}
	if len(sealed) < 28 {
		return nil, connect.VerifyFailed
	}
	data, err := connect.CanonicalJSON(h)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(sealed)
	return append(data, digest[:]...), nil
}
func SignSyncPackage(k *IdentityKeyPair, h SyncHeader, sealed []byte) (Signature, error) {
	data, err := syncSignatureInput(h, sealed)
	if err != nil {
		return Signature{}, err
	}
	return k.Sign("sync-package", data)
}
func VerifySyncPackage(pub IdentityPublicKey, h SyncHeader, sealed []byte, s Signature) error {
	data, err := syncSignatureInput(h, sealed)
	if err != nil {
		return err
	}
	return pub.Verify("sync-package", data, s)
}

// Encoding follows the fixed-width fields. The empty suffix preserves v1 AAD.
func syncAAD(h SyncHeader) []byte {
	aad := append([]byte{byte(h.SuiteVersion)}, h.MailboxID...)
	aad = binary.BigEndian.AppendUint64(aad, h.KeyGen)
	aad = binary.BigEndian.AppendUint64(aad, h.SyncRevision)
	return append(aad, h.Encoding...)
}

// NewGCMWithRandomNonce prefixes each ciphertext with its random 96-bit nonce.
func syncCipher(key [32]byte, h SyncHeader) (cipher.AEAD, []byte, error) {
	defer clear(key[:])
	if !connect.SyncHeader(h).ValidEncoding() {
		return nil, nil, errSyncEncoding
	}
	if h.SuiteVersion != connect.SuiteVersion || h.KeyGen == 0 || h.SyncRevision == 0 ||
		len(h.MailboxID) != 64 || h.MailboxID != strings.ToLower(h.MailboxID) || key == ([32]byte{}) {
		return nil, nil, connect.VerifyFailed
	}
	if _, err := hex.DecodeString(h.MailboxID); err != nil {
		return nil, nil, connect.VerifyFailed
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, nil, connect.VerifyFailed
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return aead, syncAAD(h), err
}

// SealSyncPackage selects the encoding. Sign and transmit the resulting header.
func SealSyncPackage(key [32]byte, h *SyncHeader, plaintext []byte) ([]byte, error) {
	defer clear(key[:])
	if h == nil {
		return nil, connect.InvalidFrame
	}
	if len(plaintext) > MaxSyncPlaintextBytes {
		return nil, errSyncTooLarge
	}
	h.Encoding = ""
	if len(plaintext) > 256 {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		gz.Header = gzip.Header{OS: 255}
		if _, err := gz.Write(plaintext); err != nil {
			return nil, errSyncGzip
		}
		if err := gz.Close(); err != nil {
			return nil, errSyncGzip
		}
		defer clear(buf.Bytes())
		if buf.Len() < len(plaintext) {
			h.Encoding = connect.SyncEncodingGzip
			plaintext = buf.Bytes()
		}
	}
	aead, aad, err := syncCipher(key, *h)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, plaintext, aad), nil
}

func OpenSyncPackage(key [32]byte, h SyncHeader, sealed []byte) ([]byte, error) {
	defer clear(key[:])
	aead, aad, err := syncCipher(key, h)
	if err != nil {
		return nil, err
	}
	if len(sealed) > MaxSyncPlaintextBytes+aead.Overhead() {
		return nil, errSyncTooLarge
	}
	data, err := aead.Open(nil, nil, sealed, aad)
	if err != nil {
		return nil, connect.VerifyFailed
	}
	if h.Encoding == "" {
		return data, nil
	}
	defer clear(data)
	// bytes.Reader implements io.ByteReader so gzip stops exactly after
	// the first member, including its checksum and uncompressed size.
	src := bytes.NewReader(data)
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, errSyncGzip
	}
	defer gz.Close()
	gz.Multistream(false)
	plain, err := io.ReadAll(io.LimitReader(gz, MaxSyncPlaintextBytes+1))
	if len(plain) > MaxSyncPlaintextBytes {
		clear(plain)
		return nil, errSyncTooLarge
	}
	if err != nil || src.Len() != 0 {
		clear(plain)
		return nil, errSyncGzip
	}
	return plain, nil
}
