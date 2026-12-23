package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/QuantumNous/astrlink/core/internal/storage"
)

const acpCallsTable = "acp_relay_calls"

// RecoverACPCalls runs once before this instance starts accepting calls.
// A relay process cannot resume another process's sessions or approvals.
func (store *Store) RecoverACPCalls(ctx context.Context, instance string) (total, failed int, err error) {
	_, err = store.db.ExecContext(ctx, `UPDATE acp_relay_calls SET state='cancelled', ended_at=max(started_at, ?)
WHERE instance=? AND ended_at IS NULL`, store.now().UnixNano(), instance)
	if err != nil {
		return 0, 0, fmt.Errorf("close interrupted ACP calls: %w", err)
	}
	err = store.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER(WHERE state='failed')
FROM acp_relay_calls WHERE instance=?`, instance).Scan(&total, &failed)
	return total, failed, err
}

// Update in place so finishing a long-running call cannot move it across pages.
func (store *Store) SaveACPCall(ctx context.Context, instance string, call storage.ACPCall) error {
	summary, err := store.keys.sealColumn(acpCallsTable, instance+"/"+call.ID+"/summary", call.Summary)
	if err != nil {
		return err
	}
	sealed, err := store.keys.sealColumn(acpCallsTable, instance+"/"+call.ID, call.Detail)
	if err != nil {
		return err
	}
	var end *int64
	if call.Ended != nil {
		value := call.Ended.UnixNano()
		end = &value
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO acp_relay_calls (instance, id, state, started_at, ended_at, summary, detail)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id, instance) DO UPDATE SET state=excluded.state, ended_at=excluded.ended_at, summary=excluded.summary, detail=excluded.detail`,
		instance, call.ID, call.State, call.Started.UnixNano(), end, summary, sealed)
	if err != nil {
		return fmt.Errorf("save ACP call: %w", err)
	}
	return nil
}

// Page by admission order, even when starts share a timestamp or new calls
// arrive while the operator is looking at an older page.
func (store *Store) ListACPCalls(ctx context.Context, instance, before string, failed bool, limit int) ([]storage.ACPCall, error) {
	if limit < 1 || limit > maxListLimit {
		return nil, storage.ErrInvalidArgument
	}
	query := `SELECT id, state, started_at, ended_at, summary FROM acp_relay_calls WHERE instance=?`
	args := []any{instance}
	if failed {
		query += ` AND state='failed'`
	}
	if before != "" {
		query += ` AND seq < (SELECT seq FROM acp_relay_calls WHERE instance=? AND id=?)`
		args = append(args, instance, before)
	}
	rows, err := store.db.QueryContext(ctx, query+` ORDER BY seq DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list ACP calls: %w", err)
	}
	defer rows.Close()
	calls := make([]storage.ACPCall, 0, limit)
	for rows.Next() {
		var c storage.ACPCall
		var start int64
		var end sql.NullInt64
		var sealed []byte
		if err := rows.Scan(&c.ID, &c.State, &start, &end, &sealed); err != nil {
			return nil, err
		}
		c.Started = time.Unix(0, start).UTC()
		if end.Valid {
			ended := time.Unix(0, end.Int64).UTC()
			c.Ended = &ended
		}
		c.Summary, err = store.keys.openColumn(acpCallsTable, instance+"/"+c.ID+"/summary", sealed)
		if err != nil {
			return nil, err
		}
		calls = append(calls, c)
	}
	return calls, rows.Err()
}

// GetACPCall decrypts the selected call only, independently of the list.
func (store *Store) GetACPCall(ctx context.Context, instance, id string) (storage.ACPCall, error) {
	var call storage.ACPCall
	var start int64
	var end sql.NullInt64
	var sealed []byte
	err := store.db.QueryRowContext(ctx, `SELECT id, state, started_at, ended_at, detail FROM acp_relay_calls
WHERE instance=? AND id=?`, instance, id).Scan(&call.ID, &call.State, &start, &end, &sealed)
	if err == sql.ErrNoRows {
		return call, storage.ErrNotFound
	}
	if err != nil {
		return call, err
	}
	call.Started = time.Unix(0, start).UTC()
	if end.Valid {
		ended := time.Unix(0, end.Int64).UTC()
		call.Ended = &ended
	}
	call.Detail, err = store.keys.openColumn(acpCallsTable, instance+"/"+id, sealed)
	return call, err
}

// ClearACPCalls leaves active calls and inference records intact.
func (store *Store) ClearACPCalls(ctx context.Context, instance string) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE request_records SET acp_call_id=NULL WHERE acp_call_id IN
(SELECT id FROM acp_relay_calls WHERE instance=? AND ended_at IS NOT NULL)`, instance); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM acp_relay_calls WHERE instance=? AND ended_at IS NOT NULL`, instance); err != nil {
		return err
	}
	return tx.Commit()
}
