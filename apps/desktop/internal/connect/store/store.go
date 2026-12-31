// Package store owns Connect's private, transactional host database. No
// database handle or remote operation is exposed before checking the vault.
package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

const schema = `
CREATE TABLE IF NOT EXISTS local_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), settings BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS local_state (
 id INTEGER PRIMARY KEY CHECK(id=1), device_id TEXT NOT NULL, name TEXT NOT NULL,
 installation_epoch BLOB NOT NULL, operation_epoch INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS group_manifest (
 id INTEGER PRIMARY KEY CHECK(id=1), group_id TEXT UNIQUE NOT NULL,
 generation INTEGER NOT NULL, key_gen INTEGER NOT NULL, signed_manifest BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS peers (
 device_id TEXT PRIMARY KEY, routes BLOB, last_handshake INTEGER,
 scope_override BLOB, allow_remote_update INTEGER CHECK(allow_remote_update IN (0,1))
);
CREATE TABLE IF NOT EXISTS sync_watermarks (
 group_id TEXT PRIMARY KEY, max_key_gen INTEGER NOT NULL, received_revision INTEGER NOT NULL, applied_revision INTEGER NOT NULL, received_digest BLOB
);
CREATE TABLE IF NOT EXISTS staged_sync (
 id INTEGER PRIMARY KEY CHECK(id=1), key_gen INTEGER NOT NULL,
 header BLOB NOT NULL, sealed BLOB NOT NULL, signature BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS pending_cancels (
 device_id TEXT PRIMARY KEY, operation_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS operations (
 operation_id BLOB PRIMARY KEY CHECK(length(operation_id)=16),
 claim_id BLOB NOT NULL CHECK(length(claim_id)=16),digest BLOB NOT NULL, status TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS manifest_history (
 generation INTEGER PRIMARY KEY, key_gen INTEGER NOT NULL, signed_manifest BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS pending_rekeys (
 key_gen INTEGER PRIMARY KEY, mailbox_id TEXT NOT NULL, credential BLOB NOT NULL, beacon BLOB NOT NULL, read_token_hash TEXT
);
CREATE TABLE IF NOT EXISTS migration_window (
 id INTEGER PRIMARY KEY CHECK(id=1), key_gen INTEGER NOT NULL, expires INTEGER NOT NULL,
 credential BLOB NOT NULL, beacon BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS pending_joins (
 device_id TEXT PRIMARY KEY, generation INTEGER NOT NULL, signed_grant BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
 id INTEGER PRIMARY KEY, kind TEXT NOT NULL, created_at INTEGER NOT NULL
);`

type Store struct {
	db      *sql.DB
	vault   SecretVault
	account string
	paused  atomic.Bool
	now     func() time.Time
	parent  *Store
	preview atomic.Pointer[State]
}

type transaction struct {
	*sql.Tx
	secrets        vaultRecord
	deviceID, name string
	localScopeEdit bool
	now            time.Time
}

func sqliteDSN(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + strings.ReplaceAll(path, "\\", "/")
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
}

func Open(ctx context.Context, directory, name string, vault SecretVault) (*Store, error) {
	if vault == nil {
		return nil, ErrKeystoreLocked
	}
	dir, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "connect.db")
	s := &Store{vault: vault, account: "v1-" + keystore.KeychainAccount(dir), now: time.Now}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		// Avoid creating SQLite files when the platform vault is unavailable.
		slots, err := s.readVault()
		slots.clear()
		if err != nil && !errors.Is(err, keystore.ErrNotFound) {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if err == nil {
			original, statErr := f.Stat()
			// A vault may allow reads but deny the first write. Never remove
			// an existing, replaced or committed database on that path.
			defer func() {
				if statErr == nil {
					if info, err := os.Stat(path); err == nil && info.Size() == 0 && os.SameFile(original, info) {
						_ = os.Remove(path)
					}
				}
			}()
			if err := f.Close(); err != nil {
				return nil, err
			}
		}
	} else if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s.db = db
	if err := s.transact(ctx, &name, true, func(tx *transaction) error {
		if err := tx.upgradePendingJoins(); err != nil {
			return err
		}
		return tx.prune()
	}); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// checkpoint binds the signed document and anti-rollback counters to the
// current keystore epoch. An old snapshot from this same installation also
// fails this check, even when it has the correct long-lived device ID.
func (tx *transaction) checkpoint() ([]byte, error) {
	var generation, keyGen, maxGen, received, applied uint64
	var manifest, scope, digest []byte
	var updates int64
	var groupID string
	err := tx.QueryRow(`SELECT m.group_id, generation, key_gen, signed_manifest, max_key_gen, received_revision,applied_revision,received_digest,
 COALESCE(p.allow_remote_update,-1), p.scope_override
 FROM group_manifest m LEFT JOIN sync_watermarks USING(group_id)
 LEFT JOIN peers p ON p.device_id=? WHERE m.id=1`, tx.deviceID).Scan(&groupID, &generation, &keyGen, &manifest, &maxGen, &received, &applied, &digest, &updates, &scope)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReviewRequired
	}
	if len(manifest) == 0 {
		if tx.secrets.GroupKeys != (crypto.GroupKeys{}) {
			return nil, ErrReviewRequired
		}
	} else {
		var m group.GroupManifest
		if connect.DecodeStrict(manifest, &m) != nil || m.GroupID != groupID || m.KeyGen != keyGen || m.Generation != generation || maxGen != keyGen || received < applied {
			return nil, ErrReviewRequired
		}
		me, err := m.Member(tx.deviceID)
		if err != nil || !tx.secrets.Valid(me.Role) {
			return nil, ErrReviewRequired
		}
	}
	mac := hmac.New(sha256.New, tx.secrets.Epoch[:])
	mac.Write([]byte("astrlink/connect-installation/v1"))
	mac.Write(tx.secrets.GroupKey[:])
	mac.Write(tx.secrets.GroupWriteSecret[:])
	mac.Write(tx.secrets.OutboxKey[:])
	// Claims, acknowledgements and the pending grant set are durable security
	// state. Activity logging and routing observations intentionally are not.
	var opEpoch uint64
	if err := tx.QueryRow("SELECT operation_epoch FROM local_state WHERE id=1").Scan(&opEpoch); err != nil {
		return nil, err
	}
	mac.Write(binary.BigEndian.AppendUint64(nil, opEpoch))
	rows, err := tx.Query(`SELECT device_id, generation FROM pending_joins
 UNION ALL SELECT mailbox_id,key_gen FROM pending_rekeys ORDER BY 1,2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var generation uint64
		if err := rows.Scan(&id, &generation); err != nil {
			return nil, err
		}
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(id))))
		mac.Write([]byte(id))
		mac.Write(binary.BigEndian.AppendUint64(nil, generation))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, v := range []string{tx.deviceID, tx.name, groupID} {
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(v))))
		mac.Write([]byte(v))
	}
	for _, v := range []uint64{generation, keyGen, maxGen, received, applied, uint64(updates), uint64(len(digest)), uint64(len(scope))} {
		mac.Write(binary.BigEndian.AppendUint64(nil, v))
	}
	mac.Write(digest)
	mac.Write(scope)
	mac.Write(manifest)
	// Omit absent extensions to preserve checkpoints written by v1.
	var settings []byte
	if err := tx.QueryRow("SELECT settings FROM local_settings WHERE id=1").Scan(&settings); err == nil {
		mac.Write([]byte("settings/v1"))
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(settings))))
		mac.Write(settings)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	hashes, err := tx.Query("SELECT key_gen, read_token_hash FROM pending_rekeys WHERE read_token_hash IS NOT NULL ORDER BY key_gen")
	if err != nil {
		return nil, err
	}
	defer hashes.Close()
	for hashes.Next() {
		var gen uint64
		var hash string
		if err := hashes.Scan(&gen, &hash); err != nil || len(hash) != 43 {
			return nil, ErrReviewRequired
		}
		mac.Write([]byte("outbox-read-hash/v1"))
		mac.Write(binary.BigEndian.AppendUint64(nil, gen))
		mac.Write([]byte(hash))
	}
	if err := hashes.Err(); err != nil {
		return nil, err
	}
	cancels, err := tx.Query("SELECT device_id,operation_id FROM pending_cancels ORDER BY device_id")
	if err != nil {
		return nil, err
	}
	defer cancels.Close()
	for cancels.Next() {
		var id, op string
		if err := cancels.Scan(&id, &op); err != nil || len(id) != 64 || !connect.ValidOperationID(op) {
			return nil, ErrReviewRequired
		}
		mac.Write([]byte("cancel/v1"))
		mac.Write([]byte(id))
		mac.Write([]byte(op))
	}
	if err := cancels.Err(); err != nil {
		return nil, err
	}
	return mac.Sum(nil), nil
}

func (s *Store) load(tx *transaction, initialName *string) (bool, error) {
	var epoch []byte
	rowErr := tx.QueryRow("SELECT device_id,name,installation_epoch FROM local_state WHERE id=1").Scan(&tx.deviceID, &tx.name, &epoch)
	if rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
		return false, rowErr
	}
	slots, err := s.readVault()
	defer slots.clear()
	if errors.Is(err, keystore.ErrNotFound) || err == nil && slots.Current == (vaultRecord{}) && errors.Is(rowErr, sql.ErrNoRows) {
		if rowErr == nil || initialName == nil {
			return false, ErrReviewRequired
		}
		var existing bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM group_manifest) OR EXISTS(SELECT 1 FROM peers) OR EXISTS(SELECT 1 FROM sync_watermarks) OR EXISTS(SELECT 1 FROM operations) OR EXISTS(SELECT 1 FROM events) OR EXISTS(SELECT 1 FROM manifest_history) OR EXISTS(SELECT 1 FROM pending_rekeys) OR EXISTS(SELECT 1 FROM pending_joins) OR EXISTS(SELECT 1 FROM migration_window) OR EXISTS(SELECT 1 FROM staged_sync) OR EXISTS(SELECT 1 FROM local_settings)").Scan(&existing); err != nil || existing {
			return false, ErrReviewRequired
		}
		tx.secrets = slots.Prepared
		if tx.secrets == (vaultRecord{}) {
			tx.secrets = newRecord()
		}
		tx.name = *initialName
		device, err := tx.secrets.device(tx.name)
		if err != nil || device.Public().Validate() != nil {
			return false, connect.InvalidFrame
		}
		tx.deviceID = device.Identity.DeviceID()
		_, err = tx.Exec("INSERT INTO local_state (id,device_id,name,installation_epoch) VALUES (1,?,?,X'')", tx.deviceID, tx.name)
		return true, err
	}
	if err != nil {
		return false, err
	}
	if rowErr != nil {
		return false, ErrReviewRequired
	}
	if slots.Prepared != (vaultRecord{}) {
		// Select only the slot authenticated by the actual SQL transaction.
		tx.secrets = slots.Prepared
		expected, err := tx.checkpoint()
		if err != nil || !hmac.Equal(epoch, expected) {
			tx.secrets = slots.Current
		}
	} else {
		tx.secrets = slots.Current
	}
	expected, err := tx.checkpoint()
	if !tx.secrets.valid() || err != nil || !hmac.Equal(epoch, expected) {
		return false, ErrReviewRequired
	}
	if slots.Prepared != (vaultRecord{}) {
		if err := s.writeVault(tx.secrets, vaultRecord{}); err != nil {
			return false, err
		}
	}
	return false, nil
}

// An immediate SQL transaction serializes hosts before reading the vault.
// Prepare a successor only if the protected state actually changed. The
// previous slot is erased after SQL commit, including during crash recovery.
func (s *Store) transact(ctx context.Context, initialName *string, write bool, fn func(*transaction) error) (err error) {
	if s.parent != nil {
		return s.parent.transact(ctx, initialName, write, fn)
	}
	if s.paused.Load() {
		return ErrReviewRequired
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if s.paused.Load() {
		return ErrReviewRequired
	}
	// Once the secure-store replacement begins cancellation must not cause
	// database/sql to roll back SQL underneath it.
	raw, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer raw.Rollback()
	defer func() {
		if errors.Is(err, ErrReviewRequired) {
			s.paused.Store(true)
		}
	}()
	tx := &transaction{Tx: raw, now: s.now()}
	if initialName != nil {
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		// Older installations retain their authenticated rows with a NULL hash.
		var hasHash bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('pending_rekeys') WHERE name='read_token_hash')").Scan(&hasHash); err != nil {
			return err
		}
		if !hasHash {
			if _, err := tx.Exec("ALTER TABLE pending_rekeys ADD COLUMN read_token_hash TEXT"); err != nil {
				return err
			}
		}
	}
	defer tx.secrets.clear()
	created, err := s.load(tx, initialName)
	if err != nil {
		return err
	}
	var previous vaultRecord
	defer previous.clear()
	var oldMAC []byte
	if !created && write {
		previous = tx.secrets
		if err := tx.QueryRow("SELECT installation_epoch FROM local_state WHERE id=1").Scan(&oldMAC); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if write && !created {
		current, err := tx.checkpoint()
		if err != nil {
			return err
		}
		if hmac.Equal(current, oldMAC) {
			return raw.Commit()
		}
	}
	if write || created {
		rand.Read(tx.secrets.Epoch[:])
		epoch, err := tx.checkpoint()
		if err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE local_state SET installation_epoch=? WHERE id=1", epoch); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.writeVault(previous, tx.secrets); err != nil {
			return err
		}
		if err := raw.Commit(); err != nil {
			return err
		}
		// Serialize finalization against other connections. A concurrent opener
		// may already have finalized this preparation under its own immediate lock.
		finalize, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return err
		}
		defer finalize.Rollback()
		slots, err := s.readVault()
		defer slots.clear()
		if err != nil {
			return err
		}
		if slots.Prepared == tx.secrets {
			if err := s.writeVault(tx.secrets, vaultRecord{}); err != nil {
				return err
			}
		}
		return finalize.Commit()
	}
	return raw.Commit()
}
