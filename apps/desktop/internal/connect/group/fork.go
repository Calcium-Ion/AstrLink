package group

import (
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

// MergeFork requires two independently authenticated children of a trusted
// common parent. Prefer the higher key generation, then the lower digest.
// Revocations win. Conflicting edits to a survivor require a human decision.
func (parent GroupManifest) MergeFork(left, right GroupManifest) (GroupManifest, Content, error) {
	var zero GroupManifest
	if err := parent.VerifyNext(left); err != nil {
		return zero, Content{}, err
	}
	if err := parent.VerifyNext(right); err != nil {
		return zero, Content{}, err
	}
	// Authority on the parent alone cannot make a sibling's edits safe
	// after the other branch has withdrawn the signer's authority.
	l, lerr := right.Member(left.Signature.SignerDeviceID)
	r, rerr := left.Member(right.Signature.SignerDeviceID)
	if lerr != nil || rerr != nil || l.Role != connect.Primary || r.Role != connect.Primary {
		return zero, Content{}, ErrForkDetected
	}
	if left.Digest() == right.Digest() {
		return zero, Content{}, connect.StaleGeneration
	}
	if right.KeyGen > left.KeyGen || right.KeyGen == left.KeyGen && right.Digest() < left.Digest() {
		left, right = right, left
	}
	c := left.successor()
	c.KeyGen++
	c.Revoked = append(c.Revoked, right.Revoked...)
	slices.Sort(c.Revoked)
	c.Revoked = slices.Compact(c.Revoked)
	survivors := make(map[string]Member)
	for _, branch := range []GroupManifest{left, right} {
		for _, v := range branch.Members {
			if slices.Contains(c.Revoked, v.DeviceID) {
				continue
			}
			if existing, ok := survivors[v.DeviceID]; ok && !reflect.DeepEqual(existing, v) {
				old, err := parent.Member(v.DeviceID)
				if err != nil {
					return zero, Content{}, ErrForkDetected
				}
				if reflect.DeepEqual(old, v) {
					continue
				}
				if !reflect.DeepEqual(old, existing) {
					return zero, Content{}, ErrForkDetected
				}
			}
			survivors[v.DeviceID] = v
		}
	}
	c.Members = nil
	for _, v := range survivors {
		c.Members = append(c.Members, v)
	}
	slices.SortFunc(c.Members, func(a, b Member) int { return strings.Compare(a.DeviceID, b.DeviceID) })
	if err := c.validate(); err != nil {
		return zero, Content{}, err
	}
	return left, c, nil
}

func (parent GroupManifest) Reconcile(left, right GroupManifest, k *crypto.IdentityKeyPair, history ...GroupManifest) (RekeyBeacon, crypto.GroupKeys, error) {
	winner, c, err := parent.MergeFork(left, right)
	if err != nil {
		return RekeyBeacon{}, crypto.GroupKeys{}, err
	}
	for _, branch := range []GroupManifest{left, right} {
		member, err := branch.Member(k.DeviceID())
		if err != nil || member.Role != connect.Primary {
			return RekeyBeacon{}, crypto.GroupKeys{}, connect.NotAllowed
		}
	}
	next, err := winner.signNext(c, k)
	if err != nil {
		return RekeyBeacon{}, crypto.GroupKeys{}, err
	}
	return winner.WrapRekey(k, next, history)
}

// Only compare authenticated children. A mismatch is actionable evidence
// of a fork, so an untrusted mailbox must never reach this check on its own.
func checkMerge(left, right, merged GroupManifest, expected Content) error {
	if !reflect.DeepEqual(expected, merged.Content) {
		return ErrForkDetected
	}
	for _, branch := range []GroupManifest{left, right} {
		member, err := branch.Member(merged.Signature.SignerDeviceID)
		if err != nil || member.Role != connect.Primary {
			return ErrForkDetected
		}
	}
	return nil
}

func (parent GroupManifest) verifyReconciliation(left, right, merged GroupManifest) (GroupManifest, error) {
	winner, expected, err := parent.MergeFork(left, right)
	if err != nil {
		return GroupManifest{}, err
	}
	if winner.VerifyNext(merged) != nil {
		return GroupManifest{}, connect.VerifyFailed
	}
	return winner, checkMerge(left, right, merged, expected)
}

func (parent GroupManifest) OpenReconciliation(left, right GroupManifest, b RekeyBeacon, d crypto.Device) (crypto.GroupKeys, error) {
	winner, expected, err := parent.MergeFork(left, right)
	if err != nil {
		return crypto.GroupKeys{}, err
	}
	// OpenRekey authenticates both the manifest and the enclosing migration.
	// Even a genuine manifest can be replayed inside a forged envelope.
	keys, err := winner.OpenRekey(b, d)
	defer keys.Clear()
	if err != nil && err != connect.Revoked {
		return crypto.GroupKeys{}, connect.VerifyFailed
	}
	if conflict := checkMerge(left, right, b.Manifest, expected); conflict != nil {
		return crypto.GroupKeys{}, conflict
	}
	return keys, err
}

// GrantPath returns the canonical history starting at a pinned grant's
// generation. A same-generation first frame is the winning sibling. The
// original grant authenticates the common parent by its signed digest.
// Require both branch signatures, the deterministic merge, and its signature
// before following the winner's chain.
func (grant GroupManifest) GrantPath(prefix, tail []GroupManifest) ([]GroupManifest, error) {
	if len(prefix) > 0 && (prefix[0].KeyGen != grant.KeyGen || prefix[0].VerifyChain(prefix[1:]) != nil || prefix[len(prefix)-1].VerifyNext(grant) != nil) {
		return nil, connect.StaleGeneration
	}
	if len(tail) > 0 && tail[0].Generation == grant.Generation {
		if len(prefix) == 0 || len(tail) < 2 {
			return nil, ErrForkDetected
		}
		winner, err := prefix[len(prefix)-1].verifyReconciliation(grant, tail[0], tail[1])
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(winner, tail[0]) {
			return nil, ErrForkDetected
		}
		if err := tail[1].VerifyChain(tail[2:]); err != nil {
			return nil, err
		}
		return tail, nil
	}
	if err := grant.VerifyChain(tail); err != nil {
		return nil, err
	}
	return append([]GroupManifest{grant}, tail...), nil
}
