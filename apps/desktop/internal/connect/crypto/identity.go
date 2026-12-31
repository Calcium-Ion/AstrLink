// Package crypto implements Connect suite v1. Signing and key encapsulation
// have independent seeds and distinct private key types.
package crypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

const IdentitySeedSize = ed25519.SeedSize + mldsa65.SeedSize

type IdentityKeyPair struct {
	ed     ed25519.PrivateKey
	pq     *mldsa65.PrivateKey
	public IdentityPublicKey
}

// IdentityPublicKey is the fixed-width concatenation Ed25519 || ML-DSA-65.
// The wire encoding of the bytes is standard padded base64.
type IdentityPublicKey []byte

func GenerateIdentityKeyPair() *IdentityKeyPair {
	var seed [IdentitySeedSize]byte
	rand.Read(seed[:])
	defer clear(seed[:])
	return IdentityFromSeed(seed)
}

func IdentityFromSeed(seed [IdentitySeedSize]byte) *IdentityKeyPair {
	defer clear(seed[:])
	ed := ed25519.NewKeyFromSeed(seed[:ed25519.SeedSize])
	pub, pq := mldsa65.NewKeyFromSeed((*[mldsa65.SeedSize]byte)(seed[ed25519.SeedSize:]))
	return &IdentityKeyPair{ed: ed, pq: pq, public: append(IdentityPublicKey(ed.Public().(ed25519.PublicKey)), pub.Bytes()...)}
}

func (k *IdentityKeyPair) Public() IdentityPublicKey {
	if k == nil {
		return nil
	}
	return append(IdentityPublicKey(nil), k.public...)
}
func (k *IdentityKeyPair) DeviceID() string {
	if k == nil {
		return ""
	}
	return k.public.DeviceID()
}

func (p IdentityPublicKey) DeviceID() string {
	if len(p) != ed25519.PublicKeySize+mldsa65.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(p)
	return hex.EncodeToString(sum[:])
}

func (p IdentityPublicKey) Fingerprint() string {
	id := strings.ToUpper(p.DeviceID())
	var groups []string
	for i := 0; i < len(id); i += 8 {
		groups = append(groups, id[i:i+8])
	}
	return strings.Join(groups, "-")
}

type Signature = connect.Signature

// Bind both component keys via the device ID and distinguish each use of a
// signature (channel direction, manifest or migration beacon).
func signatureInput(domain, id string, message []byte) []byte {
	b := []byte("astrlink/connect-signature/v1\x00" + connect.SigAlgHybrid + "\x00" + id)
	b = binary.BigEndian.AppendUint64(b, uint64(len(domain)))
	b = append(b, domain...)
	return append(b, message...)
}

func (k *IdentityKeyPair) Sign(domain string, message []byte) (Signature, error) {
	if k == nil || k.DeviceID() == "" || domain == "" {
		return Signature{}, connect.VerifyFailed
	}
	id := k.DeviceID()
	data := signatureInput(domain, id, message)
	sig := Signature{SuiteVersion: connect.SuiteVersion, SigAlg: connect.SigAlgHybrid, SignerDeviceID: id,
		Ed25519Sig: ed25519.Sign(k.ed, data), MLDSA65Sig: make([]byte, mldsa65.SignatureSize)}
	if err := mldsa65.SignTo(k.pq, data, nil, true, sig.MLDSA65Sig); err != nil {
		return Signature{}, connect.VerifyFailed
	}
	return sig, nil
}

func (p IdentityPublicKey) Verify(domain string, message []byte, s Signature) error {
	id := p.DeviceID()
	if domain == "" || id == "" || s.SuiteVersion != connect.SuiteVersion || s.SigAlg != connect.SigAlgHybrid || s.SignerDeviceID != id ||
		len(s.Ed25519Sig) != ed25519.SignatureSize || len(s.MLDSA65Sig) != mldsa65.SignatureSize {
		return connect.VerifyFailed
	}
	var pq mldsa65.PublicKey
	data := signatureInput(domain, id, message)
	if pq.UnmarshalBinary(p[ed25519.PublicKeySize:]) != nil ||
		!ed25519.Verify(ed25519.PublicKey(p[:ed25519.PublicKeySize]), data, s.Ed25519Sig) ||
		!mldsa65.Verify(&pq, data, nil, s.MLDSA65Sig) {
		return connect.VerifyFailed
	}
	return nil
}

type Device struct {
	Name     string
	Identity *IdentityKeyPair `json:"-"`
	Encap    *EncapKeyPair    `json:"-"`
}

type PublicDevice struct {
	Name     string            `json:"name"`
	DeviceID string            `json:"device_id"`
	Identity IdentityPublicKey `json:"identity_key"`
	KEMAlg   string            `json:"kem_alg"`
	Encap    []byte            `json:"encap_key"`
}

func (d Device) Public() PublicDevice {
	return PublicDevice{Name: d.Name, DeviceID: d.Identity.DeviceID(), Identity: d.Identity.Public(), KEMAlg: connect.KEMAlgHybrid, Encap: d.Encap.Public()}
}

// ValidDeviceName checks the display name before creating or accepting an identity.
func ValidDeviceName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 40 && strings.TrimSpace(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) < 0
}

func (p PublicDevice) Validate() error {
	if !ValidDeviceName(p.Name) || p.DeviceID == "" || p.DeviceID != p.Identity.DeviceID() || p.KEMAlg != connect.KEMAlgHybrid {
		return connect.VerifyFailed
	}
	if _, err := parseEncap(p.Encap); err != nil {
		return connect.VerifyFailed
	}
	return nil
}
