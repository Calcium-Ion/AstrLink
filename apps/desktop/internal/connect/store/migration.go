package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"net"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// A rotation keeps one previous verifier. Only a cross-key fork can
// retain one more for replay, without restarting its original lifetime.
const MigrationLifetime = 24 * time.Hour

func migrationAAD(groupID string, keyGen uint64, expires int64, data []byte) []byte {
	digest := sha256.Sum256(data)
	aad := []byte("astrlink/connect-migration-window/v1/" + groupID)
	aad = binary.BigEndian.AppendUint64(aad, keyGen)
	aad = binary.BigEndian.AppendUint64(aad, uint64(expires))
	return append(aad, digest[:]...)
}

func (tx *transaction) installRekey(old State, b group.RekeyBeacon, keys crypto.GroupKeys, retry *crypto.MigrationKnock) error {
	defer old.GroupKeys.Clear()
	defer keys.Clear()
	if b.Manifest.KeyGen == old.Manifest.KeyGen+1 {
		previous := crypto.NewMigrationKnock(old.GroupKey, tx.now.Add(MigrationLifetime))
		defer clear(previous.Key[:])
		if err := tx.saveMigration(b, previous, retry); err != nil {
			return err
		}
	}
	return tx.install(b.Manifest, keys, GroupRekeyed)
}

// Rebind the existing verifiers to a replacement beacon without extending
// either deadline or storing a retired group key.
func (tx *transaction) saveMigration(b group.RekeyBeacon, previous crypto.MigrationKnock, retry *crypto.MigrationKnock) error {
	defer clear(previous.Key[:])
	peer, err := b.CompactPeer()
	if err != nil {
		return err
	}
	data, err := connect.CanonicalJSON(peer)
	if err != nil {
		return err
	}
	aead, err := tx.outboxCipher()
	if err != nil {
		return err
	}
	expiry := previous.Expires.UnixNano()
	// Ordinary windows retain the original 32-byte encoding. Seal the
	// optional extra verifier and deadline under the same beacon binding.
	credential := make([]byte, len(previous.Key), 2*len(previous.Key)+8)
	copy(credential, previous.Key[:])
	if retry != nil && tx.now.Before(retry.Expires) {
		credential = binary.BigEndian.AppendUint64(credential, uint64(retry.Expires.UnixNano()))
		credential = append(credential, retry.Key[:]...)
	}
	defer clear(credential)
	sealed := aead.Seal(nil, nil, credential, migrationAAD(b.Manifest.GroupID, b.Manifest.KeyGen, expiry, data))
	if _, err := tx.Exec("INSERT OR REPLACE INTO migration_window VALUES (1,?,?,?,?)", b.Manifest.KeyGen, expiry, sealed, data); err != nil {
		return err
	}
	return nil
}

func (tx *transaction) migration(m group.GroupManifest) ([2]crypto.MigrationKnock, []byte, error) {
	var previous [2]crypto.MigrationKnock
	defer clear(previous[:])
	var sealed, data []byte
	var expires int64
	err := tx.QueryRow("SELECT expires,credential,beacon FROM migration_window WHERE key_gen=? AND expires>?", m.KeyGen, tx.now.UnixNano()).Scan(&expires, &sealed, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return previous, nil, nil
	}
	if err != nil {
		return previous, nil, err
	}
	aead, err := tx.outboxCipher()
	if err != nil {
		return previous, nil, err
	}
	key, err := aead.Open(nil, nil, sealed, migrationAAD(m.GroupID, m.KeyGen, expires, data))
	defer clear(key)
	const size = len(previous[0].Key)
	if err != nil || len(key) != size && len(key) != 2*size+8 {
		return previous, nil, ErrReviewRequired
	}
	copy(previous[0].Key[:], key[:size])
	previous[0].Expires = time.Unix(0, expires)
	if len(key) > size {
		until := int64(binary.BigEndian.Uint64(key[size:]))
		if until > tx.now.UnixNano() {
			copy(previous[1].Key[:], key[size+8:])
			previous[1].Expires = time.Unix(0, min(until, expires))
		}
	}
	return previous, data, nil
}

// AcceptGroup owns the stream during authentication. Do not hold a database
// transaction while waiting for network input.
func (s *Store) AcceptGroup(ctx context.Context, raw net.Conn) (*crypto.Session, error) {
	var cur State
	defer cur.GroupKeys.Clear()
	var previous [2]crypto.MigrationKnock
	defer clear(previous[:])
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		if _, err := tx.Exec("DELETE FROM migration_window WHERE expires<=?", tx.now.UnixNano()); err != nil {
			return err
		}
		cur, err = tx.state()
		if err != nil {
			return err
		}
		previous, _, err = tx.migration(cur.Manifest)
		return err
	})
	if err != nil {
		raw.Close()
		return nil, err
	}
	session, err := crypto.AcceptGroup(ctx, raw, cur.Device, cur.GroupKey, cur.Manifest.Admit, previous[:]...)
	if err != nil {
		return nil, err
	}
	session.KeyGen = cur.Manifest.KeyGen
	return session, nil
}

// AuthorizeSession is the dispatcher gate. A migration request may only read
// signed catch-up material via MigrationCatchUp. It cannot publish changes.
func (s *Store) AuthorizeSession(ctx context.Context, session *crypto.Session, method connect.Method) error {
	return s.transact(ctx, nil, false, func(tx *transaction) error { return tx.authorizeSession(session, method) })
}

func (tx *transaction) authorizeSession(session *crypto.Session, method connect.Method) error {
	if session == nil || session.KeyGen == 0 || session.Peer.DeviceID == tx.deviceID {
		return connect.NotAllowed
	}
	var gen uint64
	if err := tx.QueryRow("SELECT key_gen FROM group_manifest").Scan(&gen); err != nil {
		return err
	}
	if gen != session.KeyGen {
		return connect.StaleGeneration
	}
	if !session.MigrationOnly {
		return tx.authorize(session.Peer, method)
	}
	if method != connect.GroupManifestSync && method != connect.GroupRekey {
		return connect.NotAllowed
	}
	cur, err := tx.state()
	if err != nil {
		return err
	}
	defer cur.GroupKeys.Clear()
	if err := cur.Manifest.Admit(session.Peer); err != nil {
		return err
	}
	if session.MigrationDepth == 2 {
		peer, err := cur.Manifest.Member(session.Peer.DeviceID)
		if err != nil || peer.Role != connect.Primary {
			return connect.NotAllowed
		}
		previous, _, err := tx.migration(cur.Manifest)
		defer clear(previous[:])
		if err != nil {
			return err
		}
		if previous[1].Expires.IsZero() {
			return connect.Expired
		}
		return nil
	}
	var active bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM migration_window WHERE key_gen=? AND expires>?)", gen, tx.now.UnixNano()).Scan(&active); err != nil {
		return err
	}
	if !active {
		return connect.Expired
	}
	return nil
}

// MigrationCatchUp returns one manifest page. The final page is followed
// by the compact beacon in a separate group.rekey frame.
func (s *Store) MigrationCatchUp(ctx context.Context, session *crypto.Session, from uint64) (connect.GroupManifestSyncResponse, *group.RekeyBeacon, error) {
	var page connect.GroupManifestSyncResponse
	var beacon *group.RekeyBeacon
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		if session == nil || !session.MigrationOnly {
			return connect.NotAllowed
		}
		if err := tx.authorizeSession(session, connect.GroupManifestSync); err != nil {
			return err
		}
		var err error
		page, err = tx.manifestPage(from)
		if err != nil {
			return err
		}
		var previous uint64
		if err := tx.QueryRow("SELECT key_gen FROM manifest_history WHERE generation=?", from).Scan(&previous); err != nil {
			return err
		}
		if previous+1 != session.KeyGen {
			return connect.StaleGeneration
		}
		if session.MigrationDepth == 2 && (page.HasMore || page.NextGeneration != from) {
			return connect.StaleGeneration
		}
		if page.HasMore {
			return nil
		}
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		knock, data, err := tx.migration(cur.Manifest)
		defer clear(knock[:])
		if err != nil {
			return err
		}
		var b group.RekeyBeacon
		if connect.DecodeStrict(data, &b) != nil || b.Manifest.Generation != page.NextGeneration+1 {
			return ErrReviewRequired
		}
		if session.MigrationDepth == 2 {
			// Replay the signed winner before the compact merged beacon.
			// The requester has a sibling at this very generation.
			var data []byte
			if err := tx.QueryRow("SELECT signed_manifest FROM manifest_history WHERE generation=?", from).Scan(&data); err != nil {
				return err
			}
			var winner connect.Manifest
			if connect.DecodeStrict(data, &winner) != nil || winner.Generation != from || winner.KeyGen != previous {
				return ErrReviewRequired
			}
			page.FromGeneration = from - 1
			page.Chain = []connect.Manifest{winner}
			if page.Validate() != nil || !pageFits(page) {
				return connect.InvalidFrame
			}
		}
		beacon = &b
		return nil
	})
	if err != nil {
		return connect.GroupManifestSyncResponse{}, nil, err
	}
	return page, beacon, nil
}
