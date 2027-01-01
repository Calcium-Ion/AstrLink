// Package group manages the signed history of a private device group.
package group

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

type Member struct {
	crypto.PublicDevice
	Role  connect.Role      `json:"role"`
	Scope connect.SyncScope `json:"scope"`
}

// Content has a stable field order for signing. Member and revocation order
// are integral to the signed document.
type Content struct {
	GroupID      string   `json:"group_id"`
	Generation   uint64   `json:"generation"`
	SuiteVersion int      `json:"suite_version"`
	KeyGen       uint64   `json:"key_gen"`
	Previous     string   `json:"previous,omitempty"`
	Members      []Member `json:"members"`
	Revoked      []string `json:"revoked"`
}

type GroupManifest struct {
	Content
	Signature crypto.Signature `json:"signature"`
}

const (
	MaxMembers = 32
	MaxRevoked = 256
)

var ErrForkDetected = errors.New("connect manifest fork detected")

const manifestDomain = "group-manifest"

func NewManifest(founder crypto.Device) (GroupManifest, error) {
	var id [16]byte
	rand.Read(id[:])
	c := Content{GroupID: hex.EncodeToString(id[:]), Generation: 1, SuiteVersion: connect.SuiteVersion, KeyGen: 1,
		Members: []Member{{founder.Public(), connect.Primary, DefaultScope(connect.Primary)}}, Revoked: []string{}}
	return sign(c, founder.Identity)
}

func (m GroupManifest) Member(id string) (Member, error) {
	if slices.Contains(m.Revoked, id) {
		return Member{}, connect.Revoked
	}
	for _, member := range m.Members {
		if member.DeviceID == id {
			return member, nil
		}
	}
	return Member{}, connect.NotAllowed
}

// Admit is the policy for an established group session after hybrid proof.
func (m GroupManifest) Admit(p crypto.PublicDevice) error {
	member, err := m.Member(p.DeviceID)
	if err != nil {
		return err
	}
	if p.Validate() != nil || !bytes.Equal(p.Identity, member.Identity) || !bytes.Equal(p.Encap, member.Encap) {
		return connect.IdentityChanged
	}
	return nil
}

func validHex(id string, n int) bool {
	if len(id) != n || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (c Content) validate() error {
	if len(c.Members) > MaxMembers || len(c.Revoked) > MaxRevoked || !validHex(c.GroupID, 32) || c.SuiteVersion != connect.SuiteVersion || c.KeyGen == 0 || c.Generation < c.KeyGen || c.Generation > math.MaxInt64 ||
		(c.Generation == 1 && (c.Previous != "" || len(c.Members) != 1 || len(c.Revoked) > 0)) ||
		(c.Generation > 1 && !validHex(c.Previous, 64)) || c.Revoked == nil {
		return connect.VerifyFailed
	}
	ids, encaps := map[string]bool{}, map[string]bool{}
	for _, id := range c.Revoked {
		if ids[id] || !validHex(id, 64) {
			return connect.VerifyFailed
		}
		ids[id] = true
	}
	primary := false
	for _, member := range c.Members {
		if ids[member.DeviceID] || encaps[string(member.Encap)] || member.Validate() != nil || !member.Role.Valid() || member.Scope.Validate() != nil {
			return connect.VerifyFailed
		}
		ids[member.DeviceID] = true
		encaps[string(member.Encap)] = true
		primary = primary || member.Role == connect.Primary
	}
	if !primary {
		return connect.NotAllowed
	}
	return nil
}

func sign(c Content, k *crypto.IdentityKeyPair) (GroupManifest, error) {
	if err := c.validate(); err != nil {
		return GroupManifest{}, err
	}
	data, err := connect.CanonicalJSON(c)
	if err != nil {
		return GroupManifest{}, connect.InvalidFrame
	}
	sig, err := k.Sign(manifestDomain, data)
	if err != nil {
		return GroupManifest{}, err
	}
	return GroupManifest{c, sig}, nil
}

func (m GroupManifest) Digest() string {
	data, err := connect.CanonicalJSON(m)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (m GroupManifest) verify(signer Member) error {
	if signer.Role != connect.Primary {
		return connect.NotAllowed
	}
	if err := m.Content.validate(); err != nil {
		return err
	}
	body, err := connect.CanonicalJSON(m.Content)
	if err != nil {
		return connect.InvalidFrame
	}
	return signer.Identity.Verify(manifestDomain, body, m.Signature)
}

// VerifyInitial is only for creation or first join via a pinned inviter.
// All subsequent updates require VerifyNext against a trusted predecessor.
func (m GroupManifest) VerifyInitial(pin string) error {
	signer, err := m.Member(pin)
	if err != nil {
		return err
	}
	return m.verify(signer)
}

// VerifyNext takes authority exclusively from the prior trusted manifest.
// Every disappeared member must be tombstoned, and every removal rotates keys.
func (m GroupManifest) VerifyNext(next GroupManifest) error {
	if next.GroupID == m.GroupID && next.Generation == m.Generation && next.Previous == m.Previous && next.Digest() != m.Digest() {
		return ErrForkDetected
	}
	if next.GroupID != m.GroupID || next.Generation != m.Generation+1 || next.Previous != m.Digest() ||
		next.KeyGen < m.KeyGen || next.KeyGen > m.KeyGen+1 {
		return connect.StaleGeneration
	}
	signer, err := m.Member(next.Signature.SignerDeviceID)
	if err != nil {
		return err
	}
	if err := next.verify(signer); err != nil {
		return err
	}
	for _, id := range m.Revoked {
		if !slices.Contains(next.Revoked, id) {
			return connect.Revoked
		}
	}
	if len(next.Revoked) > len(m.Revoked) && next.KeyGen == m.KeyGen {
		return connect.StaleGeneration
	}
	for _, prev := range m.Members {
		cur, err := next.Member(prev.DeviceID)
		if err == connect.Revoked {
			continue
		}
		if err == nil && (prev.Role == connect.Primary) != (cur.Role == connect.Primary) && next.KeyGen != m.KeyGen+1 {
			return connect.StaleGeneration
		}
		if err != nil || !bytes.Equal(prev.Encap, cur.Encap) || !bytes.Equal(prev.Identity, cur.Identity) {
			return connect.IdentityChanged
		}
	}
	return nil
}

// VerifyChain checks every transition from this trusted checkpoint.
func (m GroupManifest) VerifyChain(chain []GroupManifest) error {
	for _, next := range chain {
		if err := m.VerifyNext(next); err != nil {
			return err
		}
		m = next
	}
	return nil
}

func (m GroupManifest) successor() Content {
	c := m.Content
	c.Previous = m.Digest()
	c.Generation++
	c.Members = slices.Clone(c.Members)
	c.Revoked = slices.Clone(c.Revoked)
	return c
}

func (m GroupManifest) signNext(c Content, k *crypto.IdentityKeyPair) (GroupManifest, error) {
	signer, err := m.Member(k.DeviceID())
	if err != nil {
		return GroupManifest{}, err
	}
	if signer.Role != connect.Primary {
		return GroupManifest{}, connect.NotAllowed
	}
	next, err := sign(c, k)
	if err != nil {
		return GroupManifest{}, err
	}
	if err := m.VerifyNext(next); err != nil {
		return GroupManifest{}, err
	}
	return next, nil
}

func (m GroupManifest) Add(k *crypto.IdentityKeyPair, member Member) (GroupManifest, error) {
	if _, err := m.Member(member.DeviceID); err == connect.Revoked {
		return GroupManifest{}, err
	}
	c := m.successor()
	c.Members = append(c.Members, member)
	return m.signNext(c, k)
}

func (m GroupManifest) SetName(k *crypto.IdentityKeyPair, id, name string) (GroupManifest, error) {
	return m.setName(k, id, name, false)
}

func (m GroupManifest) SetNameWithRekey(k *crypto.IdentityKeyPair, id, name string) (GroupManifest, error) {
	return m.setName(k, id, name, true)
}

func (m GroupManifest) setName(k *crypto.IdentityKeyPair, id, name string, rotate bool) (GroupManifest, error) {
	if !crypto.ValidDeviceName(name) {
		return GroupManifest{}, connect.InvalidFrame
	}
	if _, err := m.Member(id); err != nil {
		return GroupManifest{}, err
	}
	c := m.successor()
	for i := range c.Members {
		if c.Members[i].DeviceID == id {
			c.Members[i].Name = name
			break
		}
	}
	if rotate {
		c.KeyGen++
	}
	return m.signNext(c, k)
}

func (m GroupManifest) SetRole(k *crypto.IdentityKeyPair, id string, role connect.Role, scope connect.SyncScope) (GroupManifest, error) {
	return m.setRole(k, id, role, scope, false)
}

// SetRoleWithRekey also rotates for a scope edit when the active history is full.
func (m GroupManifest) SetRoleWithRekey(k *crypto.IdentityKeyPair, id string, role connect.Role, scope connect.SyncScope) (GroupManifest, error) {
	return m.setRole(k, id, role, scope, true)
}

func (m GroupManifest) setRole(k *crypto.IdentityKeyPair, id string, role connect.Role, scope connect.SyncScope, rotate bool) (GroupManifest, error) {
	if _, err := m.Member(id); err != nil {
		return GroupManifest{}, err
	}
	c := m.successor()
	for i := range c.Members {
		if c.Members[i].DeviceID == id {
			if rotate || (c.Members[i].Role == connect.Primary) != (role == connect.Primary) {
				c.KeyGen++
			}
			c.Members[i].Role = role
			c.Members[i].Scope = scope
		}
	}
	return m.signNext(c, k)
}
