package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"math"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// Retain two complete key generations. Force an epoch change before growing
// without bound, never silently discard a link needed by an offline device.
const MaxHistoryPerKey = 256

// ErrRekeyRequired tells a caller with an already signed edit to rotate and
// regenerate the edit. SetRole and Rename handle this automatically.
var ErrRekeyRequired = group.ErrRekeyRequired

func (tx *transaction) checkHistory(keyGen uint64, size int) error {
	var count, used int
	// The first manifest is the common key-generation anchor. All later
	// manifests (including their JSON separators) must fit in the old box.
	err := tx.QueryRow(`SELECT count(*),COALESCE(sum(length(signed_manifest)+1),0)-
 COALESCE((SELECT length(signed_manifest)+1 FROM manifest_history WHERE key_gen=? ORDER BY generation LIMIT 1),0)
 FROM manifest_history WHERE key_gen=?`, keyGen, keyGen).Scan(&count, &used)
	if err != nil {
		return err
	}
	if count >= MaxHistoryPerKey || count > 0 && used+size+1 > group.MaxHistoryBytes {
		return ErrRekeyRequired
	}
	return nil
}

func (tx *transaction) remember(m group.GroupManifest, data []byte) error {
	if err := tx.checkHistory(m.KeyGen, len(data)); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO manifest_history VALUES (?,?,?)", m.Generation, m.KeyGen, data)
	return err
}

func (tx *transaction) history(from, keyGen uint64) ([]group.GroupManifest, error) {
	rows, err := tx.Query("SELECT signed_manifest FROM manifest_history WHERE generation>? AND (?=0 OR key_gen=?) ORDER BY generation", from, keyGen, keyGen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []group.GroupManifest
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var step group.GroupManifest
		if connect.DecodeStrict(data, &step) != nil {
			return nil, ErrReviewRequired
		}
		result = append(result, step)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) > 0 && (from != 0 && result[0].Generation != from+1 || result[0].VerifyChain(result[1:]) != nil) {
		return nil, connect.StaleGeneration
	}
	return result, nil
}

// ActiveHistory is the signed prefix needed by a newly paired primary to
// construct migration beacons for members that were offline before it joined.
func (s *Store) ActiveHistory(ctx context.Context, keyGen uint64) ([]group.GroupManifest, error) {
	var chain []group.GroupManifest
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		chain, err = tx.history(0, keyGen)
		return err
	})
	return chain, err
}

// ManifestHistory returns transitions strictly after fromGeneration.
func (s *Store) ManifestHistory(ctx context.Context, fromGeneration uint64) ([]group.GroupManifest, error) {
	var history []group.GroupManifest
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		history, err = tx.history(fromGeneration, 0)
		return err
	})
	return history, err
}

type PendingRekey struct {
	Reconciliation bool // A mailbox-backed merge awaiting publication.
	KeyGen         uint64
	MailboxID      string
	ReadTokenHash  string
	WriteToken     crypto.WriteToken
	Beacon         group.RekeyBeacon
}

func (PendingRekey) String() string               { return "[redacted]" }
func (PendingRekey) GoString() string             { return "[redacted]" }
func (PendingRekey) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (tx *transaction) outboxCipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(tx.secrets.OutboxKey[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Check the full RPC frame, including the outer method and version, before
// modifying either durable store. The old upload token is sealed to the
// installation, mailbox and immutable signed beacon.
func (tx *transaction) queue(old State, b *group.RekeyBeacon, keys crypto.GroupKeys, retry *crypto.MigrationKnock, awaitPublication bool) error {
	defer old.GroupKeys.Clear()
	defer keys.Clear()
	m := old.Manifest
	if b.Manifest.KeyGen != m.KeyGen+1 {
		return connect.StaleGeneration
	}
	data, err := connect.CanonicalJSON(b)
	if err != nil || len(data) > connect.MaxBoxBytes {
		return connect.InvalidFrame
	}
	peer, err := b.ForPeer()
	if err != nil {
		return err
	}
	*b = peer
	box, err := crypto.DeriveReadBoxSecrets(old.GroupKey, m.GroupID, m.KeyGen)
	defer box.Clear()
	if err != nil {
		return err
	}
	token, err := crypto.DeriveWriteToken(old.GroupWriteSecret, m.GroupID, m.KeyGen)
	defer clear(token[:])
	if err != nil {
		return err
	}
	aead, err := tx.outboxCipher()
	if err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	// Only mailbox-backed merges must wait for the CAS across restarts.
	credential := token[:]
	if awaitPublication {
		credential = append(credential, 1)
		defer clear(credential)
	}
	sealed := aead.Seal(nil, nil, credential, append(digest[:], box.MailboxID...))
	read := base64.RawURLEncoding.AppendEncode(nil, box.ReadToken[:])
	hash := sha256.Sum256(read)
	clear(read)
	if _, err := tx.Exec("INSERT INTO pending_rekeys(key_gen,mailbox_id,credential,beacon,read_token_hash) VALUES (?,?,?,?,?)", b.Manifest.KeyGen, box.MailboxID, sealed, data, base64.RawURLEncoding.EncodeToString(hash[:])); err != nil {
		return err
	}
	// A signer can demote itself while another primary survives.
	local, err := b.Manifest.Member(tx.deviceID)
	if err != nil {
		return err
	}
	if local.Role != connect.Primary {
		clear(keys.GroupWriteSecret[:])
	}
	return tx.installRekey(old, *b, keys, retry)
}

func (s *Store) PendingRekeys(ctx context.Context) ([]PendingRekey, error) {
	var result []PendingRekey
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		aead, err := tx.outboxCipher()
		if err != nil {
			return err
		}
		rows, err := tx.Query("SELECT key_gen,mailbox_id,credential,beacon,COALESCE(read_token_hash,'') FROM pending_rekeys ORDER BY key_gen")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row PendingRekey
			var data, sealed []byte
			if err := rows.Scan(&row.KeyGen, &row.MailboxID, &sealed, &data, &row.ReadTokenHash); err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			token, err := aead.Open(nil, nil, sealed, append(digest[:], row.MailboxID...))
			size := len(row.WriteToken)
			row.Reconciliation = len(token) == size+1 && token[size] == 1
			if err != nil || len(token) != size && !row.Reconciliation || connect.DecodeBoxStrict(data, &row.Beacon) != nil || row.KeyGen != row.Beacon.Manifest.KeyGen {
				clear(token)
				return ErrReviewRequired
			}
			copy(row.WriteToken[:], token)
			clear(token)
			result = append(result, row)
			clear(row.WriteToken[:])
		}
		return rows.Err()
	})
	if err != nil {
		clear(result)
		return nil, err
	}
	return result, nil
}

func (s *Store) MarkRekeyUploaded(ctx context.Context, keyGen uint64) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		_, err := tx.Exec("DELETE FROM pending_rekeys WHERE key_gen=?", keyGen)
		return err
	})
}

type mutation func(State, []group.GroupManifest) (group.RekeyBeacon, crypto.GroupKeys, error)

func (s *Store) rotate(ctx context.Context, makeBeacon mutation) (group.RekeyBeacon, error) {
	var b group.RekeyBeacon
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		current, err := tx.state()
		if err != nil {
			return err
		}
		defer current.GroupKeys.Clear()
		history, err := tx.history(0, current.Manifest.KeyGen)
		if err != nil {
			return err
		}
		if len(history) == 0 {
			return connect.NotAllowed
		}
		var keys crypto.GroupKeys
		b, keys, err = makeBeacon(current, history[1:])
		defer keys.Clear()
		if err != nil {
			return err
		}
		return tx.queue(current, &b, keys, nil, false)
	})
	if err != nil {
		return group.RekeyBeacon{}, err
	}
	return b, nil
}

func (s *Store) Remove(ctx context.Context, id string) (group.RekeyBeacon, error) {
	return s.rotate(ctx, func(cur State, chain []group.GroupManifest) (group.RekeyBeacon, crypto.GroupKeys, error) {
		return cur.Manifest.Remove(cur.Device.Identity, id, chain...)
	})
}

func (s *Store) Rekey(ctx context.Context) (group.RekeyBeacon, error) {
	return s.rotate(ctx, func(cur State, chain []group.GroupManifest) (group.RekeyBeacon, crypto.GroupKeys, error) {
		return cur.Manifest.Rekey(cur.Device.Identity, chain)
	})
}

// SetRole rotates for authority changes and before an ordinary edit would
// exhaust the mailbox budget. Both outcomes commit the requested change once.
func (s *Store) SetRole(ctx context.Context, id string, role connect.Role, scope connect.SyncScope) (group.RekeyBeacon, error) {
	var b group.RekeyBeacon
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		if id == tx.deviceID {
			// This explicit local edit supersedes the previous local scope.
			tx.localScopeEdit = true
			if err := tx.updatePeer("UPDATE peers SET scope_override=NULL WHERE device_id=?", id); err != nil {
				return err
			}
		}
		next, err := cur.Manifest.SetRole(cur.Device.Identity, id, role, scope)
		if err != nil {
			return err
		}
		return tx.commitEdit(cur, &b, next, func() (group.GroupManifest, error) {
			return cur.Manifest.SetRoleWithRekey(cur.Device.Identity, id, role, scope)
		})
	})
	if err != nil {
		return group.RekeyBeacon{}, err
	}
	return b, nil
}

func (s *Store) Rename(ctx context.Context, id, name string) (group.RekeyBeacon, error) {
	if !crypto.ValidDeviceName(name) {
		return group.RekeyBeacon{}, connect.InvalidFrame
	}
	var b group.RekeyBeacon
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		defer cur.GroupKeys.Clear()
		if err != nil {
			return err
		}
		if cur.Manifest.Generation == 0 {
			if id != tx.deviceID {
				return connect.NotAllowed
			}
			return tx.setLocalName(name)
		}
		if me, err := cur.Manifest.Member(tx.deviceID); err != nil || me.Role != connect.Primary {
			return connect.NotAllowed
		}
		member, err := cur.Manifest.Member(id)
		if err != nil {
			return err
		}
		if member.Name == name {
			return nil
		}
		next, err := cur.Manifest.SetName(cur.Device.Identity, id, name)
		if err != nil {
			return err
		}
		return tx.commitEdit(cur, &b, next, func() (group.GroupManifest, error) {
			return cur.Manifest.SetNameWithRekey(cur.Device.Identity, id, name)
		})
	})
	if err != nil {
		return group.RekeyBeacon{}, err
	}
	return b, nil
}

// Ordinary edits share the same history budget. Re-sign with a new key
// generation only when the edit would exceed it.
func (tx *transaction) commitEdit(cur State, b *group.RekeyBeacon, next group.GroupManifest, rotate func() (group.GroupManifest, error)) error {
	if next.KeyGen == cur.Manifest.KeyGen {
		data, err := connect.CanonicalJSON(next)
		if err != nil {
			return err
		}
		switch err := tx.checkHistory(next.KeyGen, len(data)); err {
		case nil:
			b.Manifest = next
			return tx.install(next, cur.GroupKeys, MembershipChanged)
		case ErrRekeyRequired:
			next, err = rotate()
			if err != nil {
				return err
			}
		default:
			return err
		}
	}
	history, err := tx.history(0, cur.Manifest.KeyGen)
	if err != nil {
		return err
	}
	if len(history) == 0 {
		return ErrReviewRequired
	}
	var keys crypto.GroupKeys
	*b, keys, err = cur.Manifest.WrapRekey(cur.Device.Identity, next, history[1:])
	defer keys.Clear()
	if err != nil {
		return err
	}
	return tx.queue(cur, b, keys, nil, false)
}

func (s *Store) ApplyRekey(ctx context.Context, b group.RekeyBeacon) error {
	if err := b.ValidateFrame(); err != nil {
		return err
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		if b.Manifest.KeyGen == cur.Manifest.KeyGen {
			return tx.checkInstalledRekey(cur, b)
		}
		keys, err := cur.Manifest.OpenRekey(b, cur.Device)
		defer keys.Clear()
		// A concurrent edit may be one key behind its rekeying sibling.
		// A two-key jump is valid only through a fully verified sibling merge.
		crossed := errors.Is(err, connect.StaleGeneration) && b.Manifest.KeyGen == cur.Manifest.KeyGen+2
		if errors.Is(err, group.ErrForkDetected) || crossed {
			for _, step := range b.Chain {
				if step.Generation == cur.Manifest.Generation && (!crossed || step.KeyGen == cur.Manifest.KeyGen+1) {
					return tx.applyReconciliation(cur, step, b)
				}
			}
		}
		if err != nil {
			return err
		}
		for _, step := range b.Chain {
			if step.Generation <= cur.Manifest.Generation {
				continue
			}
			data, err := connect.CanonicalJSON(step)
			if err != nil {
				return err
			}
			if err := tx.remember(step, data); err != nil {
				return err
			}
		}
		return tx.installRekey(cur, b, keys, nil)
	})
}

func (tx *transaction) manifestAt(generation uint64) (group.GroupManifest, error) {
	if generation == 0 || generation > math.MaxInt64 {
		return group.GroupManifest{}, connect.StaleGeneration
	}
	var data []byte
	var parent group.GroupManifest
	err := tx.QueryRow("SELECT signed_manifest FROM manifest_history WHERE generation=?", generation).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return parent, connect.StaleGeneration
	}
	if err != nil {
		return parent, err
	}
	if connect.DecodeStrict(data, &parent) != nil {
		return parent, ErrReviewRequired
	}
	return parent, nil
}

// CheckFork verifies both signed children against the local parent without
// replacing history, preparing keys, or modifying the installation.
func (s *Store) CheckFork(ctx context.Context, sibling group.GroupManifest) error {
	return s.transact(ctx, nil, false, func(tx *transaction) error {
		cur, err := tx.state()
		defer cur.GroupKeys.Clear()
		if err != nil {
			return err
		}
		if cur.Manifest.Generation != sibling.Generation || sibling.Generation < 2 {
			return connect.StaleGeneration
		}
		parent, err := tx.manifestAt(sibling.Generation - 1)
		if err != nil {
			return err
		}
		_, _, err = parent.MergeFork(cur.Manifest, sibling)
		if err == nil && cur.Manifest.KeyGen > parent.KeyGen && sibling.KeyGen > parent.KeyGen {
			// These are distinct rotations, not two edits under one key.
			// A peer page cannot establish which one won the mailbox.
			return group.ErrForkDetected
		}
		return err
	})
}

// A same-generation mismatch alone is unauthenticated. Open the sibling
// from its trusted parent before treating a conflict as grounds for review.
func openSiblingRekey(parent group.GroupManifest, cur State, b group.RekeyBeacon) (crypto.GroupKeys, error) {
	defer cur.GroupKeys.Clear()
	m := cur.Manifest
	if b.Manifest.Generation != m.Generation || b.Manifest.KeyGen != m.KeyGen+1 || parent.KeyGen != m.KeyGen {
		return crypto.GroupKeys{}, connect.StaleGeneration
	}
	keys, err := parent.OpenRekey(b, cur.Device)
	defer keys.Clear()
	// A revoked signer has no envelope. MergeFork still authenticates
	// both signed children and rejects the withdrawn authority.
	if err != nil && !errors.Is(err, connect.Revoked) {
		return crypto.GroupKeys{}, connect.VerifyFailed
	}
	if _, _, conflict := parent.MergeFork(m, b.Manifest); conflict != nil {
		return crypto.GroupKeys{}, conflict
	}
	if err != nil {
		return crypto.GroupKeys{}, err
	}
	me, err := m.Member(cur.Device.Identity.DeviceID())
	if err != nil || me.Role != connect.Primary || !keys.Valid(connect.Primary) {
		return crypto.GroupKeys{}, connect.NotAllowed
	}
	return keys, nil
}

// ForkMailbox lets the caller check for a merge already committed by the
// other primary without installing the intermediate key or holding SQL open
// during relay I/O.
func (s *Store) ForkMailbox(ctx context.Context, b group.RekeyBeacon) (crypto.ReadBoxSecrets, error) {
	var box crypto.ReadBoxSecrets
	defer box.Clear()
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		cur, err := tx.state()
		defer cur.GroupKeys.Clear()
		if err != nil {
			return err
		}
		parent, err := tx.manifestAt(cur.Manifest.Generation - 1)
		if err != nil {
			return err
		}
		keys, err := openSiblingRekey(parent, cur, b)
		defer keys.Clear()
		if err != nil {
			return err
		}
		box, err = crypto.DeriveReadBoxSecrets(keys.GroupKey, b.Manifest.GroupID, b.Manifest.KeyGen)
		return err
	})
	return box, err
}

// Reconcile explicitly resolves a signed sibling fork. Every branch checks
// the same common ancestor and deterministic merge before installing keys.
func (s *Store) Reconcile(ctx context.Context, sibling group.GroupManifest) (group.RekeyBeacon, error) {
	return s.reconcile(ctx, sibling, nil, true)
}

// ReconcileDirect commits a merge issued without a mailbox. It still queues
// the beacon for future uploads, but direct delivery is already authoritative.
func (s *Store) ReconcileDirect(ctx context.Context, sibling group.GroupManifest) (group.RekeyBeacon, error) {
	return s.reconcile(ctx, sibling, nil, false)
}

// ReconcileMailbox revalidates the winning sibling in the commit transaction.
// Only the final keys, canonical history and durable upload are committed.
func (s *Store) ReconcileMailbox(ctx context.Context, winner group.RekeyBeacon) (group.RekeyBeacon, error) {
	return s.reconcile(ctx, winner.Manifest, &winner, true)
}

func (s *Store) reconcile(ctx context.Context, sibling group.GroupManifest, winner *group.RekeyBeacon, awaitPublication bool) (group.RekeyBeacon, error) {
	var b group.RekeyBeacon
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		parent, err := tx.manifestAt(cur.Manifest.Generation - 1)
		if err != nil {
			return err
		}
		if winner != nil {
			keys, err := openSiblingRekey(parent, cur, *winner)
			defer keys.Clear()
			if err != nil {
				return err
			}
			// Issue from the winning mailbox while retaining the original
			// edit as the sibling for the deterministic merge.
			cur.GroupKeys.Clear()
			cur.GroupKeys = keys
			cur.Manifest, sibling = sibling, cur.Manifest
		}
		if err := tx.selectBranch(parent, cur.Manifest, sibling, true); err != nil {
			return err
		}
		history, err := tx.history(0, max(cur.Manifest.KeyGen, sibling.KeyGen))
		if err != nil {
			return err
		}
		if len(history) == 0 {
			return connect.StaleGeneration
		}
		// The older sibling lacks the first manifest of the new key. Include
		// this signed anchor in the beacon so it can verify the two transitions.
		if cur.Manifest.KeyGen == sibling.KeyGen {
			history = history[1:]
		}
		var keys crypto.GroupKeys
		b, keys, err = parent.Reconcile(cur.Manifest, sibling, cur.Device.Identity, history...)
		defer keys.Clear()
		if err != nil {
			return err
		}
		if winner == nil && cur.Manifest.KeyGen > sibling.KeyGen {
			// The old primary can lose the reply after we commit. Keep only
			// the verifier it already used, with its original expiry.
			prior, _, err := tx.migration(cur.Manifest)
			defer clear(prior[:])
			if err != nil {
				return err
			}
			return tx.queue(cur, &b, keys, &prior[0], awaitPublication)
		}
		return tx.queue(cur, &b, keys, nil, awaitPublication)
	})
	if err != nil {
		return group.RekeyBeacon{}, err
	}
	return b, nil
}

func (s *Store) ApplyReconciliation(ctx context.Context, sibling group.GroupManifest, b group.RekeyBeacon) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		return tx.applyReconciliation(cur, sibling, b)
	})
}

func (tx *transaction) applyReconciliation(cur State, sibling group.GroupManifest, b group.RekeyBeacon) error {
	defer cur.GroupKeys.Clear()
	parent, err := tx.manifestAt(cur.Manifest.Generation - 1)
	if err != nil {
		return err
	}
	keys, err := parent.OpenReconciliation(cur.Manifest, sibling, b, cur.Device)
	defer keys.Clear()
	if err != nil {
		return err
	}
	if err := tx.selectBranch(parent, cur.Manifest, sibling, false); err != nil {
		return err
	}
	return tx.installRekey(cur, b, keys, nil)
}

// Only canonical history changes here. pending_joins keeps each original
// grant so a retry can verify the sibling and merge against their parent.
func (tx *transaction) selectBranch(parent, left, right group.GroupManifest, issuing bool) error {
	winner, _, err := parent.MergeFork(left, right)
	if err != nil {
		return err
	}
	if issuing && left.KeyGen < winner.KeyGen {
		return connect.StaleGeneration
	}
	data, err := connect.CanonicalJSON(winner)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE manifest_history SET key_gen=?,signed_manifest=? WHERE generation=?", winner.KeyGen, data, winner.Generation)
	return err
}
