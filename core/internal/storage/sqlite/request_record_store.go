package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/QuantumNous/astrlink/core/contract"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
)

// Request snapshots and ACP history are written independently. A delayed
// snapshot can arrive after cleanup, or before the initial ACP insert.
// Show links only while the corresponding call exists.
const requestACPCallColumn = `CASE WHEN acp_call_id IS NOT NULL THEN
    (SELECT id FROM acp_relay_calls WHERE id = request_records.acp_call_id)
    END AS acp_call_id`

// Older records omitted cache_read_tokens on Gemini cache misses. Restore
// the ProtoJSON default on read, using the upstream protocol after conversion.
// Skip the plan lookup when the record already has a cache count.
func requestUsageColumn(table string) string {
	return fmt.Sprintf(`CASE WHEN instr(%[1]s.usage_json, '"cache_read_tokens"') = 0
    AND COALESCE(json_extract(NULLIF(%[1]s.plan_json, ''), '$.upstream_protocol'), %[1]s.input_protocol) = '%[2]s'
    THEN json_insert(%[1]s.usage_json, '$.cache_read_tokens', 0)
    ELSE %[1]s.usage_json END`, table, contract.ProtocolGoogleGenerateContent)
}

var requestRecordSelectColumns = `
    id, parent_request_id, attempt_index, started_at, completed_at, status, input_protocol,
    requested_model, reasoning_effort, streaming, route_id, service_id, local_access_token_id, plan_json,
    http_status, latency_ms, ` + requestUsageColumn("request_records") + `, error_json, audit_json, privacy_restore_json,
    session_id, previous_response_id, output_response_id, input_preview, events_json, created_at,
    turn_index, session_link_json, turn_user_messages, turn_user_fingerprint, recovery_json,
    (SELECT COUNT(*) FROM request_records children
     WHERE children.parent_request_id = request_records.id) AS child_count,
    (SELECT json_group_array(json_object('kind', kind, 'direction', direction, 'value', value))
     FROM (SELECT kind, direction, value FROM request_record_cursors
           WHERE request_record_cursors.request_id = request_records.id
           ORDER BY kind, direction, value)) AS cursors_json, first_token_ms, model_redirect_json,
    routing_decision_json, client_type, client_host, ` + requestACPCallColumn + `,
    privacy_decision, privacy_findings_json, conversion_diagnostics_json,
    first_answer_ms, privacy_ignored_json, metadata_json, plugin_records_json, output_json, parent_session_id, context_json,
    input_text, mid_turn_json, reasoning_effort_update, gemini_tool_route, gemini_validated_accepted,
    (SELECT project FROM context_sets WHERE context_sets.id = request_records.context_set_id) AS context_project,
    (SELECT items_json FROM context_sets WHERE context_sets.id = request_records.context_set_id) AS context_items`

const requestRecordInsertColumns = `
    id, parent_request_id, attempt_index, started_at, completed_at, status, input_protocol,
    requested_model, reasoning_effort, streaming, route_id, service_id, local_access_token_id, plan_json,
    http_status, latency_ms, usage_json, error_json, audit_json, privacy_restore_json,
    session_id, previous_response_id, output_response_id, input_preview, events_json, created_at,
    turn_index, session_link_json, turn_user_messages, turn_user_fingerprint, recovery_json, first_token_ms,
    model_redirect_json, routing_decision_json, client_type, client_host, acp_call_id, privacy_decision, privacy_findings_json,
    conversion_diagnostics_json, first_answer_ms, privacy_ignored_json, metadata_json, plugin_records_json, output_json,
    parent_session_id, context_json, context_set_id, input_text, mid_turn_json, reasoning_effort_update, gemini_tool_route, gemini_validated_accepted`

const requestRecordInsertValues = `(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func (row requestRecordRow) insertArgs() []any {
	return []any{
		row.id, row.parentRequestID, row.attemptIndex, row.startedAt, row.completedAt, row.status,
		row.inputProtocol, row.requestedModel, row.reasoningEffort, row.streaming, row.routeID, row.endpointID,
		row.localAccessTokenID, row.planJSON, row.httpStatus, row.latencyMs, row.usageJSON,
		row.errorJSON, row.auditJSON, row.privacyRestoreJSON, row.sessionID, row.previousResponseID,
		row.outputResponseID, row.inputPreview, row.eventsJSON, row.createdAt,
		row.turnIndex, row.sessionLinkJSON, row.turnUserMessages, row.turnUserFingerprint, row.recoveryJSON, row.firstTokenMs,
		row.modelRedirectJSON, row.routingDecisionJSON, row.clientType, row.clientHost, row.acpCallID, row.privacyDecision, row.privacyFindingsJSON,
		row.conversionDiagnosticsJSON, row.firstAnswerMs, row.privacyIgnoredJSON, row.metadataJSON, row.pluginRecordsJSON, row.outputJSON,
		row.parentSessionID, row.contextJSON, row.contextSetID, row.inputText, row.midTurnJSON, row.reasoningEffortUpdate, row.geminiToolRoute, row.geminiValidatedAccepted,
	}
}

func (store *Store) InsertRequestRecord(ctx context.Context, record contract.RequestRecord) error {
	if err := record.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	row, err := encodeRequestRecordRow(record, store.now().UTC())
	if err != nil {
		return err
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin request insert: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	if row.contextSetID, err = recordContextSet(ctx, transaction, record); err != nil {
		return err
	}
	if _, err = transaction.ExecContext(ctx,
		`INSERT INTO request_records (`+requestRecordInsertColumns+`) VALUES `+requestRecordInsertValues,
		row.insertArgs()...,
	); err != nil {
		return fmt.Errorf("insert request record: %w", err)
	}
	if err = storeRequestLinks(ctx, transaction, record); err != nil {
		return err
	}
	if err = recordBilling(ctx, transaction, record, false); err != nil {
		return err
	}
	if err = transaction.Commit(); err != nil {
		return fmt.Errorf("commit request insert: %w", err)
	}
	return nil
}

// UpsertRequestRecord persists a live request snapshot. A terminal row is never
// downgraded by a late pending snapshot, which makes request-start and
// request-finish persistence safe even when their contexts complete out of
// order. Cursor rows follow the main row: they are replaced only when the
// snapshot was applied.
func (store *Store) UpsertRequestRecord(ctx context.Context, record contract.RequestRecord) error {
	if err := record.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	row, err := encodeRequestRecordRow(record, store.now().UTC())
	if err != nil {
		return err
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin request upsert: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	if row.contextSetID, err = recordContextSet(ctx, transaction, record); err != nil {
		return err
	}
	result, err := transaction.ExecContext(ctx, `INSERT INTO request_records (`+requestRecordInsertColumns+`
) VALUES `+requestRecordInsertValues+`
ON CONFLICT(id) DO UPDATE SET
    parent_request_id = excluded.parent_request_id,
    attempt_index = excluded.attempt_index,
    started_at = excluded.started_at,
    completed_at = excluded.completed_at,
    status = excluded.status,
    input_protocol = excluded.input_protocol,
    requested_model = excluded.requested_model,
    reasoning_effort = excluded.reasoning_effort,
    streaming = excluded.streaming,
    route_id = excluded.route_id,
    service_id = excluded.service_id,
    local_access_token_id = excluded.local_access_token_id,
    plan_json = excluded.plan_json,
    http_status = excluded.http_status,
    latency_ms = excluded.latency_ms,
    first_token_ms = excluded.first_token_ms,
    first_answer_ms = excluded.first_answer_ms,
    usage_json = excluded.usage_json,
    error_json = excluded.error_json,
    audit_json = excluded.audit_json,
    privacy_restore_json = excluded.privacy_restore_json,
    session_id = excluded.session_id,
    previous_response_id = excluded.previous_response_id,
    output_response_id = excluded.output_response_id,
    input_preview = excluded.input_preview,
    input_text = excluded.input_text,
    mid_turn_json = excluded.mid_turn_json,
    reasoning_effort_update = excluded.reasoning_effort_update,
    gemini_tool_route = excluded.gemini_tool_route,
    gemini_validated_accepted = excluded.gemini_validated_accepted,
    events_json = excluded.events_json,
    turn_index = excluded.turn_index,
    session_link_json = excluded.session_link_json,
    turn_user_messages = excluded.turn_user_messages,
    recovery_json = excluded.recovery_json,
    turn_user_fingerprint = excluded.turn_user_fingerprint,
    model_redirect_json = excluded.model_redirect_json,
    routing_decision_json = excluded.routing_decision_json,
    client_type = excluded.client_type,
    client_host = COALESCE(excluded.client_host, request_records.client_host),
    acp_call_id = COALESCE(excluded.acp_call_id, request_records.acp_call_id),
    privacy_decision = excluded.privacy_decision,
    privacy_findings_json = excluded.privacy_findings_json,
    privacy_ignored_json = excluded.privacy_ignored_json,
    metadata_json = excluded.metadata_json,
    plugin_records_json = excluded.plugin_records_json,
    conversion_diagnostics_json = excluded.conversion_diagnostics_json,
    output_json = excluded.output_json,
    parent_session_id = COALESCE(excluded.parent_session_id, request_records.parent_session_id),
    context_json = excluded.context_json,
    context_set_id = excluded.context_set_id
WHERE request_records.status = 'pending' OR excluded.status <> 'pending'`,
		row.insertArgs()...,
	)
	if err != nil {
		return fmt.Errorf("upsert request record: %w", err)
	}
	applied, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read request upsert result: %w", err)
	}
	if applied > 0 {
		if err = storeRequestLinks(ctx, transaction, record); err != nil {
			return err
		}
	}
	if applied > 0 {
		if err = recordBilling(ctx, transaction, record, false); err != nil {
			return err
		}
	} else if err = dropUnusedContextSet(ctx, transaction, row.contextSetID); err != nil {
		return err
	}
	if err = transaction.Commit(); err != nil {
		return fmt.Errorf("commit request upsert: %w", err)
	}
	if applied > 0 && record.Status != contract.RequestStatusPending {
		store.requestEnded(record.ID)
	}
	return nil
}

// A snapshot replaces its cursors. A session's first branch link stays
// fixed even when later snapshots no longer carry the opening request.
func storeRequestLinks(ctx context.Context, transaction *sql.Tx, record contract.RequestRecord) error {
	if record.ParentSessionID != nil && record.SessionID != nil && record.ParentRequestID == nil {
		// A later call can identify a subagent whose opening call only
		// replayed the parent's history. Explicit ownership takes priority.
		if _, err := transaction.ExecContext(ctx, `DELETE FROM request_session_branches WHERE session_id = ?`, record.SessionID); err != nil {
			return fmt.Errorf("clear subagent branch: %w", err)
		}
	} else if record.BranchFromSessionID != nil && record.ParentRequestID == nil {
		// A purge can race the opening snapshot. Never recreate a link to
		// a conversation whose last retained root has gone away.
		if _, err := transaction.ExecContext(ctx, `INSERT INTO request_session_branches (session_id, source_session_id)
SELECT ?, ? WHERE EXISTS (SELECT 1 FROM request_records WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = ?)
AND NOT EXISTS (SELECT 1 FROM request_records WHERE parent_request_id IS NULL AND COALESCE(session_id, id) = ? AND parent_session_id IS NOT NULL)
ON CONFLICT(session_id) DO NOTHING`, record.SessionID, record.BranchFromSessionID, record.BranchFromSessionID, record.SessionID); err != nil {
			return fmt.Errorf("store session branch: %w", err)
		}
	}
	if _, err := transaction.ExecContext(ctx,
		`DELETE FROM request_record_cursors WHERE request_id = ?`, string(record.ID),
	); err != nil {
		return fmt.Errorf("clear request record cursors: %w", err)
	}
	for _, cursor := range record.Cursors {
		if _, err := transaction.ExecContext(ctx, `INSERT OR IGNORE INTO request_record_cursors (
    request_id, kind, direction, value, started_at, local_access_token_id
) VALUES (?, ?, ?, ?, ?, ?)`, string(record.ID), string(cursor.Kind), string(cursor.Direction), cursor.Value,
			record.StartedAt.UTC().Format(time.RFC3339Nano), record.LocalAccessTokenID); err != nil {
			return fmt.Errorf("insert request record cursor: %w", err)
		}
	}
	return nil
}

// RecoverPendingRequestRecords closes rows left live by a previous Core
// process. It is intentionally called once at startup, never by the periodic
// retention sweep.
func (store *Store) RecoverPendingRequestRecords(ctx context.Context) (int, error) {
	completedAt := store.now().UTC().Format(time.RFC3339Nano)
	errorJSON, err := json.Marshal(contract.ErrorSummary{
		Category:  "runtime",
		Code:      "core_interrupted",
		Message:   "request was interrupted when AstrLink Core stopped",
		Retryable: true,
	})
	if err != nil {
		return 0, fmt.Errorf("encode interrupted request error: %w", err)
	}
	// A request body stored while its privacy inspection was still running
	// never received a decision. Withhold it for good (plan §5.11.3); while
	// no raw password is set, nothing raw is kept, so its content goes.
	settlePending := `UPDATE audit_blobs SET exposure = 'raw' WHERE exposure = 'pending'`
	if !store.keepsRawCaptures() {
		settlePending = `UPDATE audit_blobs SET ` + dropRawContent + ` WHERE exposure = 'pending'`
	}
	var updated int64
	err = store.withSecureDelete(ctx, true, func(conn *sql.Conn) (err error) {
		updated, err = recoverPendingRequestRecords(ctx, conn, completedAt, string(errorJSON), settlePending)
		return err
	})
	if err != nil {
		return 0, err
	}
	return int(updated), nil
}

func recoverPendingRequestRecords(ctx context.Context, conn *sql.Conn, completedAt, errorJSON, settlePending string) (int64, error) {
	transaction, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer transaction.Rollback()
	result, err := transaction.ExecContext(ctx, `UPDATE request_records
SET status = 'failed',
    completed_at = ?,
    latency_ms = NULL,
    usage_json = CASE WHEN usage_json IS NOT NULL AND usage_json <> 'null' THEN json_set(usage_json, '$.billing_incomplete', json('true')) ELSE usage_json END,
    error_json = ?
WHERE status = 'pending'`, completedAt, errorJSON)
	if err != nil {
		return 0, fmt.Errorf("recover pending request records: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read pending request recovery result: %w", err)
	}
	if _, err = transaction.ExecContext(ctx, `UPDATE billing_ledger SET terminal=1,reason='incomplete_usage',
usage_json=CASE WHEN usage_json IS NOT NULL AND usage_json<>'null' THEN json_set(usage_json,'$.billing_incomplete',json('true')) ELSE usage_json END
WHERE terminal=0`); err != nil {
		return 0, fmt.Errorf("recover pending billing entries: %w", err)
	}
	if _, err = transaction.ExecContext(ctx, settlePending); err != nil {
		return 0, fmt.Errorf("recover pending audit exposure: %w", err)
	}
	if err = transaction.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// AppendRequestPluginRecords adds plugin records to a request record that
// is no longer pending, such as what a capture reported after the request
// ended, up to the records a request keeps.
func (store *Store) AppendRequestPluginRecords(ctx context.Context, id contract.RequestID, records []contract.RequestPluginRecord) error {
	for _, record := range records {
		if err := record.Validate(); err != nil {
			return fmt.Errorf("%w: plugin record: %w", storagecontract.ErrInvalidArgument, err)
		}
		encoded, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("%w: plugin record", storagecontract.ErrInvalidArgument)
		}
		// One statement: no read that a concurrent writer could outdate.
		if _, err := store.db.ExecContext(ctx, `UPDATE request_records
SET plugin_records_json = json_insert(COALESCE(NULLIF(plugin_records_json, ''), '[]'), '$[#]', json(?))
WHERE id = ? AND status <> 'pending' AND json_array_length(COALESCE(NULLIF(plugin_records_json, ''), '[]')) < ?`,
			string(encoded), string(id), contract.MaxRequestPluginRecords); err != nil {
			return fmt.Errorf("append request plugin record: %w", err)
		}
	}
	return nil
}

func (store *Store) GetRequestRecord(ctx context.Context, id contract.RequestID) (contract.RequestRecord, error) {
	if err := id.Validate(); err != nil {
		return contract.RequestRecord{}, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	row := store.db.QueryRowContext(ctx, `SELECT`+requestRecordSelectColumns+`
FROM request_records WHERE id = ?`, id)
	record, err := scanRequestRecord(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q", storagecontract.ErrNotFound, id)
		}
		return contract.RequestRecord{}, err
	}
	return record, nil
}

func (store *Store) DeleteRequestRecord(ctx context.Context, id contract.RequestID) error {
	if err := id.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin request delete: %w", err)
	}
	defer rollbackOnError(transaction, &err)

	var parentID sql.NullString
	if err = transaction.QueryRowContext(ctx,
		`SELECT parent_request_id FROM request_records WHERE id = ?`, id,
	).Scan(&parentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = fmt.Errorf("%w: request %q", storagecontract.ErrNotFound, id)
			return err
		}
		return fmt.Errorf("lookup request record: %w", err)
	}

	// Root delete cascades to children via FK; delete child audit blobs and
	// cursors for the whole group first so purge counts stay accurate even if
	// CASCADE is off.
	if !parentID.Valid {
		if _, err = transaction.ExecContext(ctx, `DELETE FROM audit_blobs WHERE request_id IN (
    SELECT id FROM request_records WHERE id = ? OR parent_request_id = ?
)`, id, id); err != nil {
			return fmt.Errorf("delete request audit blobs: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM request_record_cursors WHERE request_id IN (
    SELECT id FROM request_records WHERE id = ? OR parent_request_id = ?
)`, id, id); err != nil {
			return fmt.Errorf("delete request record cursors: %w", err)
		}
		if _, err = transaction.ExecContext(ctx,
			`DELETE FROM request_records WHERE parent_request_id = ?`, id,
		); err != nil {
			return fmt.Errorf("delete child request records: %w", err)
		}
	} else {
		if _, err = transaction.ExecContext(ctx, `DELETE FROM audit_blobs WHERE request_id = ?`, id); err != nil {
			return fmt.Errorf("delete request audit blobs: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM request_record_cursors WHERE request_id = ?`, id); err != nil {
			return fmt.Errorf("delete request record cursors: %w", err)
		}
	}

	result, err := transaction.ExecContext(ctx, `DELETE FROM request_records WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete request record: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read request delete result: %w", err)
	}
	if deleted == 0 {
		err = fmt.Errorf("%w: request %q", storagecontract.ErrNotFound, id)
		return err
	}
	if err = transaction.Commit(); err != nil {
		return fmt.Errorf("commit request delete: %w", err)
	}
	return nil
}

func appendAccessTokenFilter(query *strings.Builder, args *[]any, ids []contract.AccessTokenID) {
	if len(ids) == 0 {
		return
	}
	query.WriteString(` AND local_access_token_id IN (`)
	query.WriteString(strings.TrimSuffix(strings.Repeat(`?,`, len(ids)), `,`))
	query.WriteString(`)`)
	for _, id := range ids {
		*args = append(*args, string(id))
	}
}

// appendModelFilter keeps roots that name one of models as the client's model,
// its redirect target, or the model a recovery served. The usage summary
// groups by the last name present, so every call it counts for a model lists.
func appendModelFilter(query *strings.Builder, args *[]any, models []string) {
	if len(models) == 0 {
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat(`?,`, len(models)), `,`)
	query.WriteString(` AND (requested_model IN (` + placeholders + `)
    OR json_extract(NULLIF(model_redirect_json, ''), '$.to') IN (` + placeholders + `)
    OR json_extract(NULLIF(recovery_json, ''), '$.upstream_model') IN (` + placeholders + `))`)
	for range 3 {
		for _, model := range models {
			*args = append(*args, model)
		}
	}
}

// escapeLikePattern makes every character of value match itself in a LIKE
// pattern that declares ESCAPE '\'.
func escapeLikePattern(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func (store *Store) ListRequestRecords(
	ctx context.Context,
	options storagecontract.RequestRecordListOptions,
) (storagecontract.RequestRecordPage, error) {
	limit := options.Limit
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 1 || limit > maxListLimit {
		return storagecontract.RequestRecordPage{}, fmt.Errorf(
			"%w: limit must be between 1 and %d",
			storagecontract.ErrInvalidArgument,
			maxListLimit,
		)
	}
	cursorStarted, cursorID, err := decodeRequestRecordCursor(options.Cursor)
	if err != nil {
		return storagecontract.RequestRecordPage{}, err
	}

	query := strings.Builder{}
	query.WriteString(`SELECT` + requestRecordSelectColumns + `
FROM request_records WHERE parent_request_id IS NULL`)
	args := make([]any, 0, 12)
	if options.From != nil {
		query.WriteString(` AND started_at >= ?`)
		args = append(args, options.From.UTC().Format(time.RFC3339Nano))
	}
	if options.To != nil {
		query.WriteString(` AND started_at < ?`)
		args = append(args, options.To.UTC().Format(time.RFC3339Nano))
	}
	appendAccessTokenFilter(&query, &args, options.LocalAccessTokenIDs)
	appendModelFilter(&query, &args, options.Models)
	if options.Query != "" {
		query.WriteString(` AND input_preview LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLikePattern(options.Query)+"%")
	}
	if options.ClientType != nil {
		query.WriteString(` AND client_type = ?`)
		args = append(args, string(*options.ClientType))
	}
	if options.Protocol != nil || options.ServiceID != nil || options.Status != nil {
		query.WriteString(` AND (`)
		directParts := make([]string, 0, 3)
		if options.Protocol != nil {
			directParts = append(directParts, `input_protocol = ?`)
			args = append(args, string(*options.Protocol))
		}
		if options.ServiceID != nil {
			directParts = append(directParts, `service_id = ?`)
			args = append(args, string(*options.ServiceID))
		}
		if options.Status != nil {
			directParts = append(directParts, `status = ?`)
			args = append(args, string(*options.Status))
		}
		query.WriteString(strings.Join(directParts, ` AND `))
		query.WriteString(` OR EXISTS (
    SELECT 1 FROM request_records children
    WHERE children.parent_request_id = request_records.id`)
		if options.Protocol != nil {
			query.WriteString(` AND children.input_protocol = ?`)
			args = append(args, string(*options.Protocol))
		}
		if options.ServiceID != nil {
			query.WriteString(` AND children.service_id = ?`)
			args = append(args, string(*options.ServiceID))
		}
		if options.Status != nil {
			query.WriteString(` AND children.status = ?`)
			args = append(args, string(*options.Status))
		}
		query.WriteString(`))`)
	}
	if options.Cursor != "" {
		query.WriteString(` AND (started_at < ? OR (started_at = ? AND id < ?))`)
		args = append(args, cursorStarted, cursorStarted, cursorID)
	}
	query.WriteString(` ORDER BY started_at DESC, id DESC LIMIT ?`)
	args = append(args, limit+1)

	rows, err := store.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return storagecontract.RequestRecordPage{}, fmt.Errorf("list request records: %w", err)
	}
	defer rows.Close()

	matched := make([]contract.RequestRecord, 0, limit+1)
	for rows.Next() {
		record, err := scanRequestRecord(rows)
		if err != nil {
			return storagecontract.RequestRecordPage{}, err
		}
		matched = append(matched, record)
		if len(matched) == limit+1 {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return storagecontract.RequestRecordPage{}, fmt.Errorf("iterate request records: %w", err)
	}
	page := storagecontract.RequestRecordPage{Items: matched}
	if len(matched) > limit {
		page.Items = matched[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor = encodeRequestRecordCursor(last.StartedAt, last.ID)
	}
	return page, nil
}

func (store *Store) ListRequestRecordChildren(
	ctx context.Context,
	parentID contract.RequestID,
) ([]contract.RequestRecord, error) {
	if err := parentID.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	var exists int
	if err := store.db.QueryRowContext(ctx,
		`SELECT 1 FROM request_records WHERE id = ? AND parent_request_id IS NULL`, parentID,
	).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: request %q", storagecontract.ErrNotFound, parentID)
		}
		return nil, fmt.Errorf("lookup parent request record: %w", err)
	}

	rows, err := store.db.QueryContext(ctx, `SELECT`+requestRecordSelectColumns+`
FROM request_records
WHERE parent_request_id = ?
ORDER BY attempt_index ASC, id ASC`, parentID)
	if err != nil {
		return nil, fmt.Errorf("list request record children: %w", err)
	}
	defer rows.Close()

	children := make([]contract.RequestRecord, 0)
	for rows.Next() {
		record, err := scanRequestRecord(rows)
		if err != nil {
			return nil, err
		}
		children = append(children, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate request record children: %w", err)
	}
	return children, nil
}

func (store *Store) PurgeRequestRecords(
	ctx context.Context,
	request contract.PurgeRequest,
) (contract.PurgeResult, error) {
	if err := request.Validate(); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return contract.PurgeResult{}, fmt.Errorf("begin request purge: %w", err)
	}
	defer rollbackOnError(transaction, &err)

	var blobCount int
	switch request.Scope {
	case contract.PurgeScopeAll:
		if err = transaction.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_blobs`).Scan(&blobCount); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("count purge audit blobs: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM audit_blobs`); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge audit blobs: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM request_record_cursors`); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge request record cursors: %w", err)
		}
		result, execErr := transaction.ExecContext(ctx, `DELETE FROM request_records`)
		if execErr != nil {
			err = execErr
			return contract.PurgeResult{}, fmt.Errorf("purge request records: %w", err)
		}
		deleted, rowsErr := result.RowsAffected()
		if rowsErr != nil {
			err = rowsErr
			return contract.PurgeResult{}, fmt.Errorf("read purge result: %w", err)
		}
		if err = deleteOrphanedStandIns(ctx, transaction); err != nil {
			return contract.PurgeResult{}, err
		}
		if err = transaction.Commit(); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("commit request purge: %w", err)
		}
		return contract.PurgeResult{DeletedRecords: int(deleted), DeletedAuditBlobs: blobCount}, nil
	case contract.PurgeScopeBefore:
		before := request.Before.UTC().Format(time.RFC3339Nano)
		// Aged roots take their children with them. Aged children of surviving
		// roots are removed independently so retention never leaves orphans.
		if err = transaction.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_blobs
WHERE request_id IN (
    SELECT id FROM request_records WHERE started_at < ?
    UNION
    SELECT id FROM request_records WHERE parent_request_id IN (
        SELECT id FROM request_records WHERE parent_request_id IS NULL AND started_at < ?
    )
)`, before, before).Scan(&blobCount); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("count purge audit blobs: %w", err)
		}
		var recordCount int
		if err = transaction.QueryRowContext(ctx, `SELECT COUNT(*) FROM request_records WHERE id IN (
    SELECT id FROM request_records WHERE started_at < ?
    UNION
    SELECT id FROM request_records WHERE parent_request_id IN (
        SELECT id FROM request_records WHERE parent_request_id IS NULL AND started_at < ?
    )
)`, before, before).Scan(&recordCount); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("count purge request records: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM audit_blobs
WHERE request_id IN (
    SELECT id FROM request_records WHERE started_at < ?
    UNION
    SELECT id FROM request_records WHERE parent_request_id IN (
        SELECT id FROM request_records WHERE parent_request_id IS NULL AND started_at < ?
    )
)`, before, before); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge audit blobs: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM request_record_cursors
WHERE request_id IN (
    SELECT id FROM request_records WHERE started_at < ?
    UNION
    SELECT id FROM request_records WHERE parent_request_id IN (
        SELECT id FROM request_records WHERE parent_request_id IS NULL AND started_at < ?
    )
)`, before, before); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge request record cursors: %w", err)
		}
		if _, err = transaction.ExecContext(ctx, `DELETE FROM request_records
WHERE parent_request_id IN (
    SELECT id FROM request_records WHERE parent_request_id IS NULL AND started_at < ?
)`, before); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge child request records: %w", err)
		}
		if _, err = transaction.ExecContext(ctx,
			`DELETE FROM request_records WHERE started_at < ?`, before,
		); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("purge request records: %w", err)
		}
		if err = deleteOrphanedStandIns(ctx, transaction); err != nil {
			return contract.PurgeResult{}, err
		}
		if err = transaction.Commit(); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("commit request purge: %w", err)
		}
		return contract.PurgeResult{DeletedRecords: recordCount, DeletedAuditBlobs: blobCount}, nil
	case contract.PurgeScopeSessions:
		var result contract.PurgeResult
		if result, err = purgeRequestSessions(ctx, transaction, request.SessionIDs); err != nil {
			return contract.PurgeResult{}, err
		}
		if err = deleteOrphanedStandIns(ctx, transaction); err != nil {
			return contract.PurgeResult{}, err
		}
		if err = transaction.Commit(); err != nil {
			return contract.PurgeResult{}, fmt.Errorf("commit request purge: %w", err)
		}
		return result, nil
	default:
		err = fmt.Errorf("%w: unknown purge scope", storagecontract.ErrInvalidArgument)
		return contract.PurgeResult{}, err
	}
}

// purgeRequestSessions deletes the named conversations and the subagent
// conversations they started: their roots with every retry attempt, cursor
// and audit part. A root still running stays, since its attempts and final
// snapshot are yet to be written; the conversation keeps it and loses the
// rest.
func purgeRequestSessions(
	ctx context.Context,
	transaction *sql.Tx,
	sessionIDs []contract.SessionID,
) (contract.PurgeResult, error) {
	// Write first, so the counts match what is deleted and another
	// connection's write makes this wait on busy_timeout instead of failing a
	// deferred read transaction upgrade with SQLITE_BUSY.
	if _, err := transaction.ExecContext(ctx, `UPDATE request_records SET id = id WHERE 0`); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("lock request records: %w", err)
	}
	args, err := withSubagentSessions(ctx, transaction, sessionIDs)
	if err != nil {
		return contract.PurgeResult{}, err
	}
	withDoomed := `WITH roots AS (
    SELECT id FROM request_records INDEXED BY request_records_session_turns_idx
    WHERE parent_request_id IS NULL AND COALESCE(session_id, id) IN (` + sessionPlaceholders(len(args)) + `)
      AND status <> 'pending'
), doomed AS (
    SELECT id FROM roots
    UNION
    SELECT id FROM request_records WHERE parent_request_id IN (SELECT id FROM roots)
)
`
	var result contract.PurgeResult
	if err := transaction.QueryRowContext(ctx,
		withDoomed+`SELECT COUNT(*) FROM audit_blobs WHERE request_id IN (SELECT id FROM doomed)`, args...,
	).Scan(&result.DeletedAuditBlobs); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("count purge audit blobs: %w", err)
	}
	if err := transaction.QueryRowContext(ctx,
		withDoomed+`SELECT COUNT(*) FROM doomed`, args...,
	).Scan(&result.DeletedRecords); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("count purge request records: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		withDoomed+`DELETE FROM audit_blobs WHERE request_id IN (SELECT id FROM doomed)`, args...,
	); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("purge audit blobs: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		withDoomed+`DELETE FROM request_record_cursors WHERE request_id IN (SELECT id FROM doomed)`, args...,
	); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("purge request record cursors: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		withDoomed+`DELETE FROM request_records WHERE parent_request_id IN (SELECT id FROM roots)`, args...,
	); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("purge child request records: %w", err)
	}
	if _, err := transaction.ExecContext(ctx,
		withDoomed+`DELETE FROM request_records WHERE id IN (SELECT id FROM roots)`, args...,
	); err != nil {
		return contract.PurgeResult{}, fmt.Errorf("purge request records: %w", err)
	}
	return result, nil
}

// withSubagentSessions returns sessionIDs plus every conversation they
// started as subagents, theirs included, as query arguments.
func withSubagentSessions(ctx context.Context, transaction *sql.Tx, sessionIDs []contract.SessionID) ([]any, error) {
	roots := make([]string, len(sessionIDs))
	for index, id := range sessionIDs {
		roots[index] = string(id)
	}
	parents, err := subagentParents(ctx, transaction, roots)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(roots)+len(parents))
	args := make([]any, 0, len(roots)+len(parents))
	for _, id := range roots {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			args = append(args, id)
		}
	}
	for id := range parents {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			args = append(args, id)
		}
	}
	return args, nil
}

type requestRecordRow struct {
	geminiToolRoute           any
	geminiValidatedAccepted   bool
	clientType                any
	clientHost                any
	acpCallID                 any
	recoveryJSON              any
	modelRedirectJSON         any
	routingDecisionJSON       any
	id                        string
	parentRequestID           any
	attemptIndex              int
	startedAt                 string
	completedAt               any
	status                    string
	inputProtocol             string
	requestedModel            any
	reasoningEffort           any
	streaming                 int
	routeID                   any
	endpointID                any
	localAccessTokenID        any
	planJSON                  any
	httpStatus                any
	latencyMs                 any
	firstTokenMs              any
	firstAnswerMs             any
	usageJSON                 any
	errorJSON                 any
	auditJSON                 string
	privacyRestoreJSON        any
	sessionID                 any
	previousResponseID        any
	outputResponseID          any
	inputPreview              any
	inputText                 any
	midTurnJSON               any
	reasoningEffortUpdate     any
	eventsJSON                any
	createdAt                 string
	turnIndex                 any
	sessionLinkJSON           any
	turnUserMessages          any
	turnUserFingerprint       any
	privacyDecision           any
	privacyFindingsJSON       any
	privacyIgnoredJSON        any
	conversionDiagnosticsJSON any
	metadataJSON              any
	pluginRecordsJSON         any
	outputJSON                any
	parentSessionID           any
	contextJSON               any
	contextSetID              any
}

func encodeRequestRecordRow(record contract.RequestRecord, createdAt time.Time) (requestRecordRow, error) {
	auditJSON, err := json.Marshal(record.Audit)
	if err != nil {
		return requestRecordRow{}, fmt.Errorf("encode audit summary: %w", err)
	}
	row := requestRecordRow{
		id:            string(record.ID),
		attemptIndex:  record.AttemptIndex,
		startedAt:     record.StartedAt.UTC().Format(time.RFC3339Nano),
		status:        string(record.Status),
		inputProtocol: string(record.InputProtocol),
		streaming:     boolToInt(record.Streaming),
		auditJSON:     string(auditJSON),
		createdAt:     createdAt.Format(time.RFC3339Nano),
	}
	if record.GeminiToolRoute != "" && record.CompletedAt != nil && record.InputProtocol == contract.ProtocolGoogleGenerateContent &&
		record.Streaming && record.Plan != nil && record.Plan.UpstreamProtocol == record.InputProtocol {
		switch {
		case record.Status == contract.RequestStatusSucceeded && record.GeminiValidatedAccepted:
			row.geminiToolRoute = record.GeminiToolRoute
			row.geminiValidatedAccepted = true
		case record.Status == contract.RequestStatusFailed && record.Error != nil && record.Error.Code == "upstream_http_error" &&
			record.Error.Upstream != nil && record.Error.Upstream.RejectsGeminiValidated():
			row.geminiToolRoute = record.GeminiToolRoute
		}
	}
	if record.ClientType != "" {
		row.clientType = string(record.ClientType)
	}
	if record.ACPCallID != "" {
		row.acpCallID = record.ACPCallID
	}
	if record.ClientHost != "" {
		row.clientHost = string(record.ClientHost)
	}
	if record.Recovery != nil {
		encoded, err := json.Marshal(record.Recovery)
		if err != nil {
			return row, err
		}
		row.recoveryJSON = string(encoded)
	}
	if record.ModelRedirect != nil {
		encoded, err := json.Marshal(record.ModelRedirect)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode model redirect: %w", err)
		}
		row.modelRedirectJSON = string(encoded)
	}
	if record.RoutingDecision != nil {
		encoded, err := json.Marshal(record.RoutingDecision)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode routing decision: %w", err)
		}
		row.routingDecisionJSON = string(encoded)
	}
	if record.ParentRequestID != nil {
		row.parentRequestID = string(*record.ParentRequestID)
	}
	if record.CompletedAt != nil {
		row.completedAt = record.CompletedAt.UTC().Format(time.RFC3339Nano)
	}
	if record.ReasoningEffort != nil {
		row.reasoningEffort = *record.ReasoningEffort
	}
	if record.ReasoningUpdate != nil {
		row.reasoningEffortUpdate = *record.ReasoningUpdate
	}
	if record.RequestedModel != nil {
		row.requestedModel = *record.RequestedModel
	}
	if record.RouteID != nil {
		row.routeID = string(*record.RouteID)
	}
	if record.ServiceID != nil {
		row.endpointID = string(*record.ServiceID)
	}
	if record.LocalAccessTokenID != nil {
		row.localAccessTokenID = string(*record.LocalAccessTokenID)
	}
	if record.Plan != nil {
		encoded, err := json.Marshal(record.Plan)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode plan: %w", err)
		}
		row.planJSON = string(encoded)
	}
	if record.HTTPStatus != nil {
		row.httpStatus = *record.HTTPStatus
	}
	if record.LatencyMs != nil {
		row.latencyMs = *record.LatencyMs
	}
	if record.FirstTokenMs != nil {
		row.firstTokenMs = *record.FirstTokenMs
	}
	if record.FirstAnswerMs != nil {
		row.firstAnswerMs = *record.FirstAnswerMs
	}
	if record.Usage != nil {
		encoded, err := json.Marshal(record.Usage)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode usage: %w", err)
		}
		row.usageJSON = string(encoded)
	}
	if record.Error != nil {
		encoded, err := json.Marshal(record.Error)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode error summary: %w", err)
		}
		row.errorJSON = string(encoded)
	}
	if record.PrivacyRestore != nil {
		encoded, err := json.Marshal(record.PrivacyRestore)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode privacy restore summary: %w", err)
		}
		row.privacyRestoreJSON = string(encoded)
	}
	if record.PrivacyDecision != nil {
		row.privacyDecision = string(*record.PrivacyDecision)
	}
	if len(record.PrivacyFindings) > 0 {
		encoded, err := json.Marshal(record.PrivacyFindings)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode privacy findings: %w", err)
		}
		row.privacyFindingsJSON = string(encoded)
	}
	if len(record.PrivacyIgnored) > 0 {
		encoded, err := json.Marshal(record.PrivacyIgnored)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode privacy ignored: %w", err)
		}
		row.privacyIgnoredJSON = string(encoded)
	}
	if record.Metadata != nil && !record.Metadata.Empty() {
		encoded, err := json.Marshal(record.Metadata)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode metadata: %w", err)
		}
		row.metadataJSON = string(encoded)
	}
	if len(record.PluginRecords) > 0 {
		encoded, err := json.Marshal(record.PluginRecords)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode plugin records: %w", err)
		}
		row.pluginRecordsJSON = string(encoded)
	}
	if len(record.ConversionDiagnostics) > 0 {
		encoded, err := json.Marshal(record.ConversionDiagnostics)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode conversion diagnostics: %w", err)
		}
		row.conversionDiagnosticsJSON = string(encoded)
	}
	if record.Output != nil {
		encoded, err := json.Marshal(record.Output)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode output: %w", err)
		}
		row.outputJSON = string(encoded)
	}
	if record.SessionID != nil {
		row.sessionID = string(*record.SessionID)
	}
	if record.ParentSessionID != nil {
		row.parentSessionID = string(*record.ParentSessionID)
	}
	if record.Context != nil {
		encoded, err := encodeRecordContext(*record.Context)
		if err != nil {
			return requestRecordRow{}, err
		}
		row.contextJSON = encoded
	}
	if record.PreviousResponseID != nil {
		row.previousResponseID = *record.PreviousResponseID
	}
	if record.OutputResponseID != nil {
		row.outputResponseID = *record.OutputResponseID
	}
	if record.InputPreview != nil {
		row.inputPreview = *record.InputPreview
	}
	if record.InputText != nil {
		row.inputText = *record.InputText
	}
	if len(record.MidTurnMessages) > 0 {
		encoded, err := json.Marshal(record.MidTurnMessages)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode mid-turn messages: %w", err)
		}
		row.midTurnJSON = string(encoded)
	}
	if record.Events != nil {
		encoded, err := json.Marshal(record.Events)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode request events: %w", err)
		}
		row.eventsJSON = string(encoded)
	}
	if record.TurnIndex != nil {
		row.turnIndex = *record.TurnIndex
	}
	if record.TurnUserMessages != nil {
		row.turnUserMessages = *record.TurnUserMessages
	}
	if record.TurnUserFingerprint != nil {
		row.turnUserFingerprint = *record.TurnUserFingerprint
	}
	if record.SessionLink != nil {
		encoded, err := json.Marshal(record.SessionLink)
		if err != nil {
			return requestRecordRow{}, fmt.Errorf("encode session link: %w", err)
		}
		row.sessionLinkJSON = string(encoded)
	}
	return row, nil
}

type scannable interface {
	Scan(dest ...any) error
}

func scanRequestRecord(row scannable) (contract.RequestRecord, error) {
	var recoveryJSON, modelRedirectJSON, routingDecisionJSON, clientType, clientHost, acpCallID sql.NullString
	var privacyDecision, privacyFindingsJSON, privacyIgnoredJSON, conversionDiagnosticsJSON sql.NullString
	var metadataJSON, pluginRecordsJSON, outputJSON, parentSessionID, contextJSON, contextProject, contextItems sql.NullString
	var inputText, midTurnJSON, reasoningUpdate, geminiToolRoute sql.NullString
	var geminiValidatedAccepted bool
	var firstTokenMs, firstAnswerMs sql.NullInt64
	var (
		id, startedAt, status, inputProtocol, auditJSON, createdAt        string
		parentRequestID                                                   sql.NullString
		attemptIndex, childCount, streaming                               int
		completedAt, requestedModel, reasoningEffort, routeID, endpointID sql.NullString
		localAccessTokenID, planJSON, usageJSON, errorJSON                sql.NullString
		privacyRestoreJSON                                                sql.NullString
		sessionID, previousResponseID, outputResponseID                   sql.NullString
		inputPreview, eventsJSON                                          sql.NullString
		sessionLinkJSON, cursorsJSON, turnUserFingerprint                 sql.NullString
		httpStatus, latencyMs, turnIndex, turnUserMessages                sql.NullInt64
	)
	if err := row.Scan(
		&id, &parentRequestID, &attemptIndex, &startedAt, &completedAt, &status, &inputProtocol,
		&requestedModel, &reasoningEffort, &streaming, &routeID, &endpointID, &localAccessTokenID, &planJSON,
		&httpStatus, &latencyMs, &usageJSON, &errorJSON, &auditJSON, &privacyRestoreJSON,
		&sessionID, &previousResponseID, &outputResponseID, &inputPreview, &eventsJSON,
		&createdAt, &turnIndex, &sessionLinkJSON, &turnUserMessages, &turnUserFingerprint, &recoveryJSON, &childCount, &cursorsJSON, &firstTokenMs,
		&modelRedirectJSON, &routingDecisionJSON, &clientType, &clientHost, &acpCallID, &privacyDecision, &privacyFindingsJSON,
		&conversionDiagnosticsJSON, &firstAnswerMs, &privacyIgnoredJSON, &metadataJSON, &pluginRecordsJSON, &outputJSON,
		&parentSessionID, &contextJSON, &inputText, &midTurnJSON, &reasoningUpdate, &geminiToolRoute, &geminiValidatedAccepted, &contextProject, &contextItems,
	); err != nil {
		return contract.RequestRecord{}, err
	}
	started, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil {
		return contract.RequestRecord{}, fmt.Errorf("%w: request %q started_at", storagecontract.ErrInvalidRecord, id)
	}
	record := contract.RequestRecord{
		GeminiToolRoute: geminiToolRoute.String, GeminiValidatedAccepted: geminiValidatedAccepted,
		ClientType:    contract.ClientType(clientType.String),
		ClientHost:    contract.ClientHost(clientHost.String),
		ACPCallID:     acpCallID.String,
		ID:            contract.RequestID(id),
		AttemptIndex:  attemptIndex,
		ChildCount:    childCount,
		StartedAt:     started.UTC(),
		Status:        contract.RequestStatus(status),
		InputProtocol: contract.ProtocolID(inputProtocol),
		Streaming:     streaming != 0,
	}
	if recoveryJSON.Valid {
		if err := json.Unmarshal([]byte(recoveryJSON.String), &record.Recovery); err != nil {
			return record, fmt.Errorf("%w: recovery metadata", storagecontract.ErrInvalidRecord)
		}
	}
	if modelRedirectJSON.Valid && modelRedirectJSON.String != "" {
		var redirect contract.RequestModelRedirect
		if err := json.Unmarshal([]byte(modelRedirectJSON.String), &redirect); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q model_redirect", storagecontract.ErrInvalidRecord, id)
		}
		record.ModelRedirect = &redirect
	}
	if routingDecisionJSON.Valid && routingDecisionJSON.String != "" {
		var decision contract.RequestRoutingDecision
		if err := json.Unmarshal([]byte(routingDecisionJSON.String), &decision); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q routing_decision", storagecontract.ErrInvalidRecord, id)
		}
		record.RoutingDecision = &decision
	}
	if parentRequestID.Valid {
		value := contract.RequestID(parentRequestID.String)
		record.ParentRequestID = &value
	}
	if parentSessionID.Valid && parentSessionID.String != "" {
		value := contract.SessionID(parentSessionID.String)
		record.ParentSessionID = &value
	}
	if completedAt.Valid {
		completed, err := time.Parse(time.RFC3339Nano, completedAt.String)
		if err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q completed_at", storagecontract.ErrInvalidRecord, id)
		}
		completed = completed.UTC()
		record.CompletedAt = &completed
	}
	if reasoningEffort.Valid {
		record.ReasoningEffort = &reasoningEffort.String
	}
	if reasoningUpdate.Valid {
		value := reasoningUpdate.String
		record.ReasoningUpdate = &value
	}
	if requestedModel.Valid {
		model := requestedModel.String
		record.RequestedModel = &model
	}
	if routeID.Valid {
		value := contract.RouteID(routeID.String)
		record.RouteID = &value
	}
	if endpointID.Valid {
		value := contract.ServiceID(endpointID.String)
		record.ServiceID = &value
	}
	if localAccessTokenID.Valid {
		value := contract.AccessTokenID(localAccessTokenID.String)
		record.LocalAccessTokenID = &value
	}
	if planJSON.Valid {
		var plan contract.ExecutionPlan
		if err := json.Unmarshal([]byte(planJSON.String), &plan); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q plan", storagecontract.ErrInvalidRecord, id)
		}
		record.Plan = &plan
	}
	if httpStatus.Valid {
		value := int(httpStatus.Int64)
		record.HTTPStatus = &value
	}
	if latencyMs.Valid {
		value := int(latencyMs.Int64)
		record.LatencyMs = &value
	}
	if firstTokenMs.Valid {
		value := int(firstTokenMs.Int64)
		record.FirstTokenMs = &value
	}
	if firstAnswerMs.Valid {
		value := int(firstAnswerMs.Int64)
		record.FirstAnswerMs = &value
	}
	if usageJSON.Valid {
		var usage contract.Usage
		if err := json.Unmarshal([]byte(usageJSON.String), &usage); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q usage", storagecontract.ErrInvalidRecord, id)
		}
		record.Usage = &usage
	}
	if errorJSON.Valid {
		var summary contract.ErrorSummary
		if err := json.Unmarshal([]byte(errorJSON.String), &summary); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q error", storagecontract.ErrInvalidRecord, id)
		}
		record.Error = &summary
	}
	if err := json.Unmarshal([]byte(auditJSON), &record.Audit); err != nil {
		return contract.RequestRecord{}, fmt.Errorf("%w: request %q audit", storagecontract.ErrInvalidRecord, id)
	}
	if privacyRestoreJSON.Valid {
		var summary contract.PrivacyRestoreSummary
		if err := json.Unmarshal([]byte(privacyRestoreJSON.String), &summary); err != nil {
			return contract.RequestRecord{}, fmt.Errorf(
				"%w: request %q privacy_restore",
				storagecontract.ErrInvalidRecord,
				id,
			)
		}
		record.PrivacyRestore = &summary
	}
	if privacyDecision.Valid {
		decision := contract.PrivacyDecision(privacyDecision.String)
		record.PrivacyDecision = &decision
	}
	if privacyFindingsJSON.Valid && privacyFindingsJSON.String != "" {
		if err := json.Unmarshal([]byte(privacyFindingsJSON.String), &record.PrivacyFindings); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q privacy_findings", storagecontract.ErrInvalidRecord, id)
		}
	}
	if privacyIgnoredJSON.Valid && privacyIgnoredJSON.String != "" {
		if err := json.Unmarshal([]byte(privacyIgnoredJSON.String), &record.PrivacyIgnored); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q privacy_ignored", storagecontract.ErrInvalidRecord, id)
		}
	}
	if metadataJSON.Valid && metadataJSON.String != "" {
		record.Metadata = &contract.RequestMetadata{}
		if err := json.Unmarshal([]byte(metadataJSON.String), record.Metadata); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q metadata", storagecontract.ErrInvalidRecord, id)
		}
	}
	if pluginRecordsJSON.Valid && pluginRecordsJSON.String != "" {
		if err := json.Unmarshal([]byte(pluginRecordsJSON.String), &record.PluginRecords); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q plugin_records", storagecontract.ErrInvalidRecord, id)
		}
	}
	if conversionDiagnosticsJSON.Valid && conversionDiagnosticsJSON.String != "" {
		if err := json.Unmarshal([]byte(conversionDiagnosticsJSON.String), &record.ConversionDiagnostics); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q conversion_diagnostics", storagecontract.ErrInvalidRecord, id)
		}
	}
	if outputJSON.Valid && outputJSON.String != "" {
		record.Output = &contract.OutputActivity{}
		if err := json.Unmarshal([]byte(outputJSON.String), record.Output); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q output", storagecontract.ErrInvalidRecord, id)
		}
	}
	if contextJSON.Valid && contextJSON.String != "" {
		var items []contract.ContextItem
		if contextItems.Valid {
			if items, err = decodeContextItems(contextItems.String); err != nil {
				return contract.RequestRecord{}, fmt.Errorf("%w: request %q context items", storagecontract.ErrInvalidRecord, id)
			}
		}
		if record.Context, err = assembleContext(contextJSON.String, items, record.Usage); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q context", storagecontract.ErrInvalidRecord, id)
		}
		if contextProject.Valid && contextProject.String != "" {
			value := contextProject.String
			record.Project = &value
		}
	}
	if sessionID.Valid {
		value := contract.SessionID(sessionID.String)
		record.SessionID = &value
	}
	if previousResponseID.Valid {
		value := previousResponseID.String
		record.PreviousResponseID = &value
	}
	if outputResponseID.Valid {
		value := outputResponseID.String
		record.OutputResponseID = &value
	}
	if inputPreview.Valid {
		value := inputPreview.String
		record.InputPreview = &value
	}
	if inputText.Valid && inputText.String != "" {
		value := inputText.String
		record.InputText = &value
	}
	if midTurnJSON.Valid && midTurnJSON.String != "" {
		if err := json.Unmarshal([]byte(midTurnJSON.String), &record.MidTurnMessages); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q mid-turn messages", storagecontract.ErrInvalidRecord, id)
		}
	}
	if eventsJSON.Valid && eventsJSON.String != "" {
		var events []contract.RequestEvent
		if err := json.Unmarshal([]byte(eventsJSON.String), &events); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q events", storagecontract.ErrInvalidRecord, id)
		}
		record.Events = events
	}
	if turnIndex.Valid {
		value := int(turnIndex.Int64)
		record.TurnIndex = &value
		if turnUserMessages.Valid {
			users := int(turnUserMessages.Int64)
			record.TurnUserMessages = &users
		}
		if turnUserFingerprint.Valid && turnUserFingerprint.String != "" {
			fingerprint := turnUserFingerprint.String
			record.TurnUserFingerprint = &fingerprint
		}
	}
	if sessionLinkJSON.Valid && sessionLinkJSON.String != "" {
		var link contract.SessionLink
		if err := json.Unmarshal([]byte(sessionLinkJSON.String), &link); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q session_link", storagecontract.ErrInvalidRecord, id)
		}
		record.SessionLink = &link
	}
	if cursorsJSON.Valid && cursorsJSON.String != "" && cursorsJSON.String != "[]" {
		var cursors []contract.SessionCursor
		if err := json.Unmarshal([]byte(cursorsJSON.String), &cursors); err != nil {
			return contract.RequestRecord{}, fmt.Errorf("%w: request %q cursors", storagecontract.ErrInvalidRecord, id)
		}
		record.Cursors = cursors
	}
	if _, err := time.Parse(time.RFC3339Nano, createdAt); err != nil {
		return contract.RequestRecord{}, fmt.Errorf("%w: request %q created_at", storagecontract.ErrInvalidRecord, id)
	}
	if err := record.Validate(); err != nil {
		return contract.RequestRecord{}, fmt.Errorf("%w: request %q: %v", storagecontract.ErrInvalidRecord, id, err)
	}
	return record, nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func encodeRequestRecordCursor(startedAt time.Time, id contract.RequestID) string {
	payload := startedAt.UTC().Format(time.RFC3339Nano) + "|" + string(id)
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

func decodeRequestRecordCursor(cursor string) (string, string, error) {
	if cursor == "" {
		return "", "", nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != cursor {
		return "", "", fmt.Errorf("%w: request cursor encoding", storagecontract.ErrInvalidCursor)
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("%w: request cursor payload", storagecontract.ErrInvalidCursor)
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[0]); err != nil {
		return "", "", fmt.Errorf("%w: request cursor timestamp", storagecontract.ErrInvalidCursor)
	}
	id := contract.RequestID(parts[1])
	if err := id.Validate(); err != nil {
		return "", "", fmt.Errorf("%w: request cursor id", storagecontract.ErrInvalidCursor)
	}
	return parts[0], string(id), nil
}

var _ storagecontract.RequestRecordStore = (*Store)(nil)
