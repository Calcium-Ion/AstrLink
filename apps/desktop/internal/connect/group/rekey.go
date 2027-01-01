package group

import (
	"errors"
	"slices"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

const rekeyDomain = "group-rekey"

// MaxHistoryBytes reserves a full peer frame for the next manifest and
// every envelope, plus the extra hybrid signature and JSON field names.
const MaxHistoryBytes = connect.MaxBoxBytes - connect.MaxSyncFrame - (8 << 10)

var ErrRekeyRequired = errors.New("connect manifest history full: rekey before retrying")

type Envelope struct {
	DeviceID string `json:"device_id"`
	Wrapped  []byte `json:"wrapped"`
}

// Migration is the complete payload left in the old mailbox. The outer
// signature covers the exact ordered recipient list and all ciphertexts.
type Migration struct {
	Chain     []GroupManifest `json:"chain,omitempty"`
	Manifest  GroupManifest   `json:"manifest"`
	Envelopes []Envelope      `json:"envelopes"`
}

type RekeyBeacon struct {
	Migration
	Signature crypto.Signature `json:"signature"`
	// Mailbox deliveries share the exact manifest and envelopes between
	// two signatures. The second signs the zero-history peer encoding.
	PeerSignature *crypto.Signature `json:"peer_signature,omitempty"`
}

func (m GroupManifest) Remove(k *crypto.IdentityKeyPair, id string, chain ...GroupManifest) (RekeyBeacon, crypto.GroupKeys, error) {
	var empty crypto.GroupKeys
	if _, err := m.Member(id); err != nil {
		return RekeyBeacon{}, empty, err
	}
	if id == k.DeviceID() {
		return RekeyBeacon{}, empty, connect.NotAllowed
	}
	c := m.successor()
	c.KeyGen++
	c.Members = slices.DeleteFunc(c.Members, func(member Member) bool { return member.DeviceID == id })
	c.Revoked = append(c.Revoked, id)
	next, err := m.signNext(c, k)
	if err != nil {
		return RekeyBeacon{}, empty, err
	}
	return m.WrapRekey(k, next, chain)
}

func (m GroupManifest) Rekey(k *crypto.IdentityKeyPair, chain []GroupManifest) (RekeyBeacon, crypto.GroupKeys, error) {
	c := m.successor()
	c.KeyGen++
	next, err := m.signNext(c, k)
	if err != nil {
		return RekeyBeacon{}, crypto.GroupKeys{}, err
	}
	return m.WrapRekey(k, next, chain)
}

// WrapRekey always signs the complete chain supplied by the host.
func (m GroupManifest) WrapRekey(k *crypto.IdentityKeyPair, next GroupManifest, chain []GroupManifest) (RekeyBeacon, crypto.GroupKeys, error) {
	var empty crypto.GroupKeys
	if err := m.VerifyNext(next); err != nil {
		return RekeyBeacon{}, empty, err
	}
	if k.DeviceID() != next.Signature.SignerDeviceID || next.KeyGen != m.KeyGen+1 {
		return RekeyBeacon{}, empty, connect.NotAllowed
	}
	if len(chain) > 0 && (chain[len(chain)-1].Digest() != m.Digest() || chain[0].KeyGen != m.KeyGen || chain[0].VerifyChain(chain[1:]) != nil) {
		return RekeyBeacon{}, empty, connect.StaleGeneration
	}
	key := crypto.NewGroupKeys()
	defer key.Clear()
	b := RekeyBeacon{Migration: Migration{Manifest: next}}
	for _, member := range next.Members {
		sealed, err := crypto.SealGroupKeyEnvelope(member.Encap, next.GroupID, next.KeyGen, member.DeviceID, member.Role, key)
		if err != nil {
			return RekeyBeacon{}, empty, err
		}
		b.Envelopes = append(b.Envelopes, Envelope{member.DeviceID, sealed})
	}
	if err := b.sign(k); err != nil {
		return RekeyBeacon{}, empty, err
	}
	if !b.FitsPeerFrame() {
		return RekeyBeacon{}, empty, connect.InvalidFrame
	}
	if len(chain) != 0 {
		peer := b.Signature
		b.PeerSignature = &peer
		b.Chain = chain
		if err := b.sign(k); err != nil {
			return RekeyBeacon{}, empty, err
		}
	}
	data, err := connect.CanonicalJSON(b)
	if err != nil {
		return RekeyBeacon{}, empty, err
	}
	if len(data) > connect.MaxBoxBytes {
		return RekeyBeacon{}, empty, ErrRekeyRequired
	}
	return b, key, nil
}

func (b *RekeyBeacon) sign(k *crypto.IdentityKeyPair) error {
	data, err := connect.CanonicalJSON(b.Migration)
	if err != nil {
		return connect.InvalidFrame
	}
	b.Signature, err = k.Sign(rekeyDomain, data)
	return err
}

// ForPeer includes history on small RPCs so a peer can migrate in one step.
func (b RekeyBeacon) ForPeer() (RekeyBeacon, error) {
	full := b
	full.PeerSignature = nil
	if full.FitsPeerFrame() {
		return full, nil
	}
	return b.CompactPeer()
}

// CompactPeer reconstructs the separately signed direct beacon without
// requiring the receiving device to possess the issuer's signing key.
func (b RekeyBeacon) CompactPeer() (RekeyBeacon, error) {
	if b.PeerSignature != nil {
		b.Signature = *b.PeerSignature
		b.PeerSignature = nil
		b.Chain = nil
	}
	if !b.FitsPeerFrame() {
		return RekeyBeacon{}, connect.InvalidFrame
	}
	return b, nil
}

func (b RekeyBeacon) FitsPeerFrame() bool {
	if b.PeerSignature != nil {
		return false
	}
	body, err := connect.CanonicalJSON(b)
	if err != nil || len(body) > connect.MaxSyncFrame {
		return false
	}
	wire, err := connect.CanonicalJSON(connect.Message{Version: connect.ProtocolVersion, Method: connect.GroupRekey, Body: body})
	return err == nil && len(wire)+4 <= connect.MaxSyncFrame
}

// ValidateFrame checks the required rekey fields before routing by generation.
// OpenRekey authenticates the full manifest and envelopes against the predecessor.
func (b RekeyBeacon) ValidateFrame() error {
	m := b.Manifest
	if !validHex(m.GroupID, 32) || m.KeyGen < 2 || m.Generation < m.KeyGen ||
		len(b.Envelopes) == 0 || len(b.Envelopes) != len(m.Members) ||
		m.Signature.SignerDeviceID == "" || b.Signature.SignerDeviceID == "" {
		return connect.InvalidFrame
	}
	return nil
}

func (m GroupManifest) OpenRekey(b RekeyBeacon, local crypto.Device) (crypto.GroupKeys, error) {
	var empty crypto.GroupKeys
	if err := b.ValidateFrame(); err != nil {
		return empty, err
	}
	if b.Manifest.KeyGen != m.KeyGen+1 {
		return empty, connect.StaleGeneration
	}
	for _, step := range b.Chain {
		if step.Generation < m.Generation {
			continue
		}
		if step.Generation == m.Generation && step.Digest() == m.Digest() {
			continue
		}
		if err := m.VerifyNext(step); err != nil {
			// Reserve Revoked for local removal after both signatures verify.
			if err == connect.Revoked {
				return empty, connect.VerifyFailed
			}
			return empty, err
		}
		m = step
	}
	next := b.Manifest
	if err := m.VerifyNext(next); err != nil {
		if err == connect.Revoked {
			return empty, connect.VerifyFailed
		}
		return empty, err
	}
	if next.KeyGen != m.KeyGen+1 || b.Signature.SignerDeviceID != next.Signature.SignerDeviceID ||
		len(b.Envelopes) != len(next.Members) {
		return empty, connect.VerifyFailed
	}
	signer, err := m.Member(b.Signature.SignerDeviceID)
	if err != nil {
		return empty, connect.VerifyFailed
	}
	data, err := connect.CanonicalJSON(b.Migration)
	if err != nil || signer.Identity.Verify(rekeyDomain, data, b.Signature) != nil {
		return empty, connect.VerifyFailed
	}
	if b.PeerSignature != nil {
		peer, err := b.CompactPeer()
		if err != nil || len(b.Chain) == 0 {
			return empty, connect.VerifyFailed
		}
		data, err := connect.CanonicalJSON(peer.Migration)
		if err != nil || signer.Identity.Verify(rekeyDomain, data, peer.Signature) != nil {
			return empty, connect.VerifyFailed
		}
	}
	if err := next.Admit(local.Public()); err != nil {
		return empty, err
	}
	var sealed []byte
	for i, env := range b.Envelopes {
		if env.DeviceID != next.Members[i].DeviceID {
			return empty, connect.VerifyFailed
		}
		if env.DeviceID == local.Identity.DeviceID() {
			sealed = env.Wrapped
		}
	}
	member, err := next.Member(local.Identity.DeviceID())
	if err != nil {
		return empty, err
	}
	return crypto.OpenGroupKeyEnvelope(local.Encap, next.GroupID, next.KeyGen, member.DeviceID, member.Role, sealed)
}
