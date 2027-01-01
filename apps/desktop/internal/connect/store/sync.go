package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"math"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

// StageSync persists only the signed ciphertext, in the same transaction as
// its authenticated watermark. A newer snapshot can supersede an unapplied one.
func (s *Store) StageSync(ctx context.Context, h crypto.SyncHeader, sealed []byte, sig crypto.Signature) ([]byte, error) {
	return s.StagePackage(ctx, connect.SyncPackage{Header: connect.SyncHeader(h), Sealed: sealed, Signature: sig}, false)
}

// The protected received_digest binds the verified ciphertext to its origin.
// A trailing byte marks mailbox delivery, optionally followed by a scoped
// conditional request tag. Existing 32-byte digests mean unknown origin.
const mailboxOrigin byte = 1

type SyncOrigin struct {
	FromBox  bool
	CacheTag string
}

func splitDigest(data []byte) ([]byte, SyncOrigin) {
	if len(data) > sha256.Size && data[sha256.Size] == mailboxOrigin {
		return data[:sha256.Size], SyncOrigin{true, string(data[sha256.Size+1:])}
	}
	return data, SyncOrigin{}
}

func (s *Store) StagePackage(ctx context.Context, p connect.SyncPackage, fromBox bool) ([]byte, error) {
	return s.StagePackageWithOrigin(ctx, p, SyncOrigin{FromBox: fromBox})
}

func (s *Store) StagePackageWithOrigin(ctx context.Context, p connect.SyncPackage, origin SyncOrigin) ([]byte, error) {
	h, sealed, sig := crypto.SyncHeader(p.Header), p.Sealed, p.Signature
	var plain []byte
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		var err error
		var priorBox SyncOrigin
		plain, priorBox, err = tx.openSync(h, sealed, sig, false)
		if err != nil {
			return err
		}
		header, err := connect.CanonicalJSON(h)
		if err != nil {
			return err
		}
		signature, err := connect.CanonicalJSON(sig)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO staged_sync VALUES (1,?,?,?,?)", h.KeyGen, header, sealed, signature); err != nil {
			return err
		}
		digest := sha256.Sum256(sealed)
		protected := digest[:]
		if !origin.FromBox {
			origin = priorBox
		}
		if origin.FromBox {
			protected = append(protected, mailboxOrigin)
			if len(origin.CacheTag) <= 512 {
				protected = append(protected, origin.CacheTag...)
			}
		}
		_, err = tx.Exec("UPDATE sync_watermarks SET received_revision=?,received_digest=? WHERE group_id=(SELECT group_id FROM group_manifest)", h.SyncRevision, protected)
		return err
	})
	if err != nil {
		clear(plain)
		return nil, err
	}
	return plain, nil
}

// ReadStagedSync rechecks the signature, ciphertext and protected watermark
// after a restart. No pending snapshot returns sql.ErrNoRows.
func (s *Store) ReadStagedSync(ctx context.Context) (crypto.SyncHeader, []byte, error) {
	p, plain, _, err := s.ReadStagedPackage(ctx)
	return crypto.SyncHeader(p.Header), plain, err
}

func (s *Store) ReadStagedPackage(ctx context.Context) (connect.SyncPackage, []byte, bool, error) {
	var p connect.SyncPackage
	var origin SyncOrigin
	var h crypto.SyncHeader
	var plain []byte
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var header, sealed, signature []byte
		var keyGen uint64
		if err := tx.QueryRow("SELECT key_gen,header,sealed,signature FROM staged_sync WHERE id=1").Scan(&keyGen, &header, &sealed, &signature); err != nil {
			return err
		}
		var sig crypto.Signature
		if connect.DecodeStrict(header, &h) != nil || keyGen != h.KeyGen || connect.DecodeStrict(signature, &sig) != nil {
			return connect.VerifyFailed
		}
		var err error
		plain, origin, err = tx.openSync(h, sealed, sig, true)
		p = connect.SyncPackage{Header: connect.SyncHeader(h), Sealed: sealed, Signature: sig}
		return err
	})
	if err != nil {
		clear(plain)
		return connect.SyncPackage{}, nil, false, err
	}
	return p, plain, origin.FromBox, nil
}

func (tx *transaction) openSync(h crypto.SyncHeader, sealed []byte, sig crypto.Signature, recovering bool) ([]byte, SyncOrigin, error) {
	current, err := tx.state()
	if err != nil {
		return nil, SyncOrigin{}, err
	}
	defer current.GroupKeys.Clear()
	m := current.Manifest
	if h.KeyGen != m.KeyGen {
		return nil, SyncOrigin{}, connect.StaleGeneration
	}
	signer, err := m.Member(sig.SignerDeviceID)
	if err != nil {
		return nil, SyncOrigin{}, err
	}
	if signer.Role != connect.Primary {
		return nil, SyncOrigin{}, connect.NotAllowed
	}
	if err := crypto.VerifySyncPackage(signer.Identity, h, sealed, sig); err != nil {
		return nil, SyncOrigin{}, err
	}
	var received, applied uint64
	var prior []byte
	if err := tx.QueryRow("SELECT received_revision,applied_revision,received_digest FROM sync_watermarks WHERE group_id=?", m.GroupID).Scan(&received, &applied, &prior); err != nil {
		return nil, SyncOrigin{}, err
	}
	digest := sha256.Sum256(sealed)
	prior, origin := splitDigest(prior)
	if received != h.SyncRevision {
		origin = SyncOrigin{}
	}
	if h.SyncRevision > math.MaxInt64 || h.SyncRevision <= applied || h.SyncRevision < received || h.SyncRevision == received && !bytes.Equal(digest[:], prior) {
		return nil, SyncOrigin{}, connect.StaleRevision
	}
	if recovering && h.SyncRevision != received {
		return nil, SyncOrigin{}, connect.StaleRevision
	}
	box, err := crypto.DeriveReadBoxSecrets(current.GroupKey, m.GroupID, m.KeyGen)
	defer box.Clear()
	if err != nil || box.MailboxID != h.MailboxID {
		return nil, SyncOrigin{}, connect.VerifyFailed
	}
	plain, err := crypto.OpenSyncPackage(box.SyncPayloadKey, h, sealed)
	return plain, origin, err
}

// AcceptSync stages only. CommitSyncApplied follows a successful Core merge.
func (s *Store) AcceptSync(ctx context.Context, h crypto.SyncHeader, sealed []byte, sig crypto.Signature) ([]byte, error) {
	return s.StageSync(ctx, h, sealed, sig)
}
func (s *Store) CommitSyncApplied(ctx context.Context, keyGen, revision uint64) error {
	return s.consumeSync(ctx, keyGen, revision, true)
}

func (s *Store) DeclineSync(ctx context.Context, keyGen, revision uint64) error {
	return s.consumeSync(ctx, keyGen, revision, false)
}

func (s *Store) consumeSync(ctx context.Context, keyGen, revision uint64, approved bool) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if keyGen == 0 || revision == 0 || keyGen > math.MaxInt64 || revision > math.MaxInt64 {
			return connect.StaleRevision
		}
		result, err := tx.Exec("UPDATE sync_watermarks SET applied_revision=?,received_digest=CASE WHEN ? THEN received_digest ELSE substr(received_digest,1,32) END WHERE max_key_gen=? AND received_revision=?", revision, approved, keyGen, revision)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return connect.StaleRevision
		}
		_, err = tx.Exec("DELETE FROM staged_sync WHERE key_gen=?", keyGen)
		return err
	})
}
