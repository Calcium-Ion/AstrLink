package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// syncSession runs the same entity readers and writers on the pool (legacy
// sync) or on one pinned SQLite transaction (Connect).
type syncSession struct {
	*Store
	db interface {
		executor
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	}
	readOnly bool
	through  int64
	rotated  map[contract.ServiceID]map[string]bool
}

func (store *Store) syncSession() *syncSession {
	return &syncSession{Store: store, db: store.db}
}

func (s *syncSession) connect() bool {
	_, ok := s.db.(*sql.Tx)
	return ok
}

func (s *syncSession) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if tx, ok := s.db.(*sql.Tx); ok {
		return fn(tx)
	}
	tx, err := s.Store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (store *Store) WithConnectSync(ctx context.Context, readOnly bool, fn func(storage.ConnectSyncTx) error) error {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s := &syncSession{Store: store, db: tx, readOnly: readOnly, rotated: make(map[contract.ServiceID]map[string]bool)}
	// BEGIN IMMEDIATE excludes other writers. The trigger IDs above this
	// watermark belong exclusively to this import, even within the same ms.
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM config_change_log").Scan(&s.through); err != nil {
		return err
	}
	if err := fn(s); err != nil {
		return err
	}
	if readOnly {
		return tx.Rollback()
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM config_change_log WHERE id > ?", s.through); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for id, keys := range s.rotated {
		for key := range keys {
			store.noteKeyRiskCleared(id, key, store.now().UTC())
		}
	}
	return nil
}

// SetConnectScope changes only the Connect policy inside the same transaction
// that checked the current destination and group pin.
func (s *syncSession) SetConnectScope(ctx context.Context, scope contract.SyncScope) error {
	if scope.Validate() != nil {
		return storage.ErrInvalidArgument
	}
	data, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sync_state
SET config_json = json_set(config_json, '$.scope', json(?))
WHERE id = 1 AND json_extract(config_json, '$.remote.kind') = ?`, string(data), contract.SyncRemoteConnect)
	return err
}

// ChangeCounts adds the live log to the per-kind totals previously cleared
// by the ordinary sync scheduler. No entity IDs or contents are archived.
func (s *syncSession) ChangeCounts(ctx context.Context) (map[string]int, error) {
	return s.changeCountsThrough(ctx, "")
}

func (s *syncSession) changeCountsThrough(ctx context.Context, through string) (map[string]int, error) {
	counts := make(map[string]int)
	data, err := s.ConnectBaseline(ctx, "cleared")
	if err == nil {
		if json.Unmarshal(data, &counts) != nil || counts == nil {
			return nil, storage.ErrInvalidRecord
		}
	} else if !errors.Is(err, secretstore.ErrNotFound) {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT entity_kind, COUNT(*) FROM config_change_log
WHERE ?1='' OR changed_at <= ?1 GROUP BY entity_kind`, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			return nil, err
		}
		counts[kind] += count
	}
	return counts, rows.Err()
}

// Preserve Connect's independent cursor when another remote acknowledges a
// save first. Installs that never used Connect keep no extra baseline.
func (store *Store) clearSyncChanges(ctx context.Context, through time.Time) error {
	return store.syncSession().withTx(ctx, func(tx *sql.Tx) error {
		active, err := rowExistsTx(ctx, tx, "SELECT EXISTS(SELECT 1 FROM sync_baseline WHERE key='connect/status')")
		if err != nil {
			return err
		}
		stamp := formatChangeStamp(through)
		if active {
			s := &syncSession{Store: store, db: tx}
			counts, err := s.changeCountsThrough(ctx, stamp)
			if err != nil {
				return err
			}
			data, err := json.Marshal(counts)
			if err != nil {
				return err
			}
			if err := s.PutConnectBaseline(ctx, "cleared", data, 0); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM config_change_log WHERE changed_at <= ?", stamp)
		return err
	})
}

func (s *syncSession) ConnectBaseline(ctx context.Context, key string) ([]byte, error) {
	data, _, err := s.baseline(ctx, "connect/"+key)
	return data, err
}

func (s *syncSession) PutConnectBaseline(ctx context.Context, key string, payload []byte, revision int64) error {
	return s.putBaseline(ctx, "connect/"+key, payload, revision)
}

func (s *syncSession) ResetConnectBaselines(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sync_baseline WHERE key GLOB 'connect/*'")
	return err
}

func (s *syncSession) ChangeLogHead() int64 { return s.through }

// Refuse a parent deletion that would cascade into a disabled group. Test
// existence only, without opening a credential or loading a pricing document.
func (s *syncSession) CheckServiceDeletion(ctx context.Context, id string, scope contract.SyncScope) error {
	var blocked bool
	// OAuth is always device-local, even with credential sync enabled.
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM subscription_credentials WHERE service_id=?)", id).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return storage.ErrConflict
	}
	if !scope.Credentials {
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM service_credentials WHERE service_id=?1)
OR EXISTS(SELECT 1 FROM service_proxy_credentials WHERE service_id=?1)
OR EXISTS(SELECT 1 FROM service_key_credentials WHERE service_id=?1)`, id).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return storage.ErrConflict
		}
	}
	if !scope.Pricing {
		if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pricing_configs WHERE service_id=?)", id).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return storage.ErrConflict
		}
	}
	return nil
}

// Use the import decoders for preview too, without performing a trial write.
func (s *syncSession) ValidateSyncEntity(kind, id string, document, secret []byte) error {
	switch kind {
	case syncKindService:
		service, err := decodeSyncedService(contract.ServiceID(id), document)
		if err != nil {
			return err
		}
		_, err = encodeService(service)
		return err
	case syncKindPolicy:
		_, err := normalizeSyncedPolicy(document)
		return err
	case syncKindPricingConfig:
		_, err := normalizeSyncedPricingConfig(document)
		return err
	case syncKindAccessToken:
		_, err := validateSyncedToken(id, document, secret)
		return err
	case syncKindServiceProxyCredential:
		var credential contract.ProxyCredential
		if len(secret) > 4096 {
			return storage.ErrInvalidArgument
		}
		decoder := json.NewDecoder(bytes.NewReader(secret))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&credential) != nil || decoder.Decode(new(any)) != io.EOF {
			return storage.ErrInvalidArgument
		}
		return credential.Validate()
	case syncKindServiceCredential, syncKindServiceKeyCredential, syncKindBuiltinToolCredential:
		return validateCredential(secret)
	default:
		return storage.ErrInvalidArgument
	}
}
