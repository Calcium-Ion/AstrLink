package store

import (
	"context"
	"fmt"
	"reflect"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// AdoptPublishedRekey resolves a lost mailbox CAS. The local checkpoint is
// the signed result of MergeFork. Only its signer and key material may change,
// and only while that exact local result is still waiting for publication.
func (s *Store) AdoptPublishedRekey(ctx context.Context, pending, published group.RekeyBeacon) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		defer cur.GroupKeys.Clear()
		if err != nil {
			return err
		}
		// Authenticate against the queued transition's trusted predecessor,
		// even if this installation has since made further edits.
		prev, err := tx.manifestAt(pending.Manifest.Generation - 1)
		if err != nil {
			return err
		}
		keys, err := prev.OpenRekey(published, cur.Device)
		defer keys.Clear()
		if err == connect.Revoked {
			return group.ErrForkDetected
		}
		if err != nil {
			return connect.VerifyFailed
		}
		m := cur.Manifest
		if m.Digest() != pending.Manifest.Digest() || !reflect.DeepEqual(m.Content, published.Manifest.Content) {
			return group.ErrForkDetected
		}
		// Cross-key reconciliation includes the winning key's signed anchor
		// in the queued chain. An ordinary rekey omits that first manifest.
		history, err := tx.history(0, m.KeyGen-1)
		if err != nil {
			return err
		}
		if len(history) != 1 || len(pending.Chain) != 1 ||
			history[0].Digest() != m.Previous || pending.Chain[0].Digest() != m.Previous {
			return group.ErrForkDetected
		}
		signer, err := m.Member(published.Signature.SignerDeviceID)
		if err != nil || signer.Role != connect.Primary {
			return group.ErrForkDetected
		}
		if !keys.Valid(connect.Primary) || keys.GroupKey == cur.GroupKey || keys.GroupWriteSecret == cur.GroupWriteSecret {
			return group.ErrForkDetected
		}
		data, err := connect.CanonicalJSON(pending)
		if err != nil {
			return err
		}
		r, err := tx.Exec("DELETE FROM pending_rekeys WHERE key_gen=? AND beacon=?", m.KeyGen, data)
		if err != nil {
			return err
		}
		if count, err := r.RowsAffected(); err != nil || count != 1 {
			return group.ErrForkDetected
		}

		previous, _, err := tx.migration(m)
		defer clear(previous[:])
		if err != nil {
			return err
		}
		if !previous[0].Expires.IsZero() {
			if err := tx.saveMigration(published, previous[0], &previous[1]); err != nil {
				return err
			}
		}
		// The losing key's ciphertext and revision numbers are unrelated to
		// the winner's. Reinstall just this tip in the same vault transaction.
		if _, err := tx.Exec("DELETE FROM manifest_history WHERE generation=?", m.Generation); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sync_watermarks WHERE group_id=?", m.GroupID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM staged_sync WHERE key_gen=?", m.KeyGen); err != nil {
			return err
		}
		return tx.install(published.Manifest, keys, GroupRekeyed)
	})
}

// A peer cannot override a mailbox winner. Authenticate a late same-key
// transition against its predecessor before reporting a conflicting fork.
func (tx *transaction) checkInstalledRekey(cur State, b group.RekeyBeacon) error {
	defer cur.GroupKeys.Clear()
	m := b.Manifest
	if m.Generation < 2 || m.Generation > cur.Manifest.Generation {
		return connect.StaleGeneration
	}
	parent, err := tx.manifestAt(m.Generation - 1)
	if err != nil {
		return err
	}
	keys, err := parent.OpenRekey(b, cur.Device)
	defer keys.Clear()
	if err == connect.Revoked && parent.VerifyNext(m) == nil {
		return ErrRekeyConflict
	}
	if err != nil {
		return connect.VerifyFailed
	}
	installed, err := tx.manifestAt(m.Generation)
	if err != nil {
		return err
	}
	if installed.Digest() != m.Digest() || keys != cur.GroupKeys {
		return ErrRekeyConflict
	}
	return connect.StaleGeneration
}

// ErrRekeyConflict distinguishes a verified conflicting delivery from an
// unverified digest mismatch in the history of a future beacon.
var ErrRekeyConflict = fmt.Errorf("conflicting rekey: %w", group.ErrForkDetected)
