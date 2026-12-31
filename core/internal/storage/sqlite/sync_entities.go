package sqlite

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// SyncEntities returns every row of one kind this device holds. A credential
// kind returns the plaintext under Secret; every other kind returns the stored
// document. The engine seals the result into the package, so this is the only
// place a credential is read in the clear for sync.
//
// Each entity carries when this device last changed it. A credential table has
// no timestamp of its own, so its query takes the later of the owning row's
// time and the change log's, which is what keeps a credential changed with its
// provider from looking older than the provider.
func (store *Store) SyncEntities(ctx context.Context, kind string) ([]storage.SyncLocalEntity, error) {
	return store.syncSession().SyncEntities(ctx, kind)
}

func (store *syncSession) SyncEntities(ctx context.Context, kind string) ([]storage.SyncLocalEntity, error) {
	times, err := store.entityTimes(ctx, kind)
	if err != nil {
		return nil, err
	}
	switch kind {
	case syncKindService:
		// The plan of a subscription account and per-key suspension risks are
		// device-local runtime observations; another device observes its own.
		entities, err := store.syncDocuments(ctx, kind, times, `SELECT id, CASE
    WHEN NOT json_valid(document_json) THEN document_json
    WHEN json_type(document_json, '$.subscription.plan_type') IS NULL THEN document_json
    ELSE json_remove(document_json, '$.subscription.plan_type') END
FROM services`)
		if err != nil {
			return nil, err
		}
		for index := range entities {
			if store.connect() {
				// A Connect merge compares portable service data. Local refs
				// and subscription state must not turn into outbound edits.
				row := &entities[index]
				row.Document, err = normalizeStoredService(contract.ServiceID(row.LocalID), row.Document)
				if err != nil {
					return nil, err
				}
			} else {
				entities[index].Document = stripServiceLocalKeyRisk(entities[index].Document)
			}
		}
		return entities, nil
	case syncKindPolicy:
		return store.syncDocuments(ctx, kind, times, `SELECT id, document_json FROM policies`)
	case syncKindPricingConfig:
		// Older service deletions could leave pricing without an owner.
		return store.syncDocuments(ctx, kind, times, `SELECT p.service_id, p.document_json
FROM pricing_configs p INNER JOIN services s ON s.id = p.service_id`)
	case syncKindServiceCredential:
		return store.syncSecrets(ctx, kind, times, `SELECT service_id, credential_value, sealed FROM service_credentials`, serviceCredentialsTable)
	case syncKindServiceKeyCredential:
		return store.syncSecrets(ctx, kind, times, `SELECT service_id || '/' || key_id, credential_value, sealed FROM service_key_credentials`, serviceKeyCredentialsTable)
	case syncKindServiceProxyCredential:
		return store.syncSecrets(ctx, kind, times, `SELECT service_id, credential_value, sealed FROM service_proxy_credentials`, serviceProxyCredentialsTable)
	case syncKindBuiltinToolCredential:
		return store.syncSecrets(ctx, kind, times, `SELECT kind, credential_value, sealed FROM builtin_tool_credentials`, builtinToolCredentialsTable)
	case syncKindAccessToken:
		return store.syncAccessTokens(ctx, times)
	default:
		return nil, fmt.Errorf("%w: %s is not an entity kind", storage.ErrInvalidArgument, kind)
	}
}

// entityTimes returns the last write time of every row of one kind, keyed by
// the row's local id.
func (store *syncSession) entityTimes(ctx context.Context, kind string) (map[string]string, error) {
	rows, err := store.db.QueryContext(ctx, syncEntityTimeQuery(kind))
	if err != nil {
		return nil, fmt.Errorf("read %s times: %w", kind, err)
	}
	defer rows.Close()
	times := map[string]string{}
	for rows.Next() {
		var id, stamp string
		if err := rows.Scan(&id, &stamp); err != nil {
			return nil, fmt.Errorf("read %s time: %w", kind, err)
		}
		times[id] = stamp
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s times: %w", kind, err)
	}
	return times, nil
}

func (store *syncSession) syncDocuments(ctx context.Context, kind string, times map[string]string, query string) ([]storage.SyncLocalEntity, error) {
	rows, err := store.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", kind, err)
	}
	defer rows.Close()
	var entities []storage.SyncLocalEntity
	for rows.Next() {
		var id, document string
		if err := rows.Scan(&id, &document); err != nil {
			return nil, fmt.Errorf("read %s: %w", kind, err)
		}
		entities = append(entities, storage.SyncLocalEntity{
			LocalID:   id,
			Document:  []byte(document),
			UpdatedAt: parseEntityTime(times[id]),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", kind, err)
	}
	return entities, nil
}

func (store *syncSession) syncSecrets(ctx context.Context, kind string, times map[string]string, query, table string) ([]storage.SyncLocalEntity, error) {
	rows, err := store.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", kind, err)
	}
	defer rows.Close()
	var entities []storage.SyncLocalEntity
	for rows.Next() {
		var id string
		var stored []byte
		var sealed bool
		if err := rows.Scan(&id, &stored, &sealed); err != nil {
			return nil, fmt.Errorf("read %s: %w", kind, err)
		}
		plaintext, err := store.openSecret(table, id, stored, sealed)
		if err != nil {
			if store.connect() {
				// An incomplete Connect snapshot could revoke the credential.
				return nil, err
			}
			// A value this device cannot open is skipped rather than failing
			// the sync: the row stays where it is, and the local-data status
			// already reports it as unreadable.
			continue
		}
		entities = append(entities, storage.SyncLocalEntity{
			LocalID:   id,
			Secret:    plaintext,
			UpdatedAt: parseEntityTime(times[id]),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", kind, err)
	}
	return entities, nil
}

// syncAccessTokens returns every gateway access token this device holds, with
// the value a client presents. The value is opened here and travels in the
// package, which is the only place a token is read in the clear for sync.
//
// A missing or unreadable value aborts the snapshot. Omitting that token would
// make the three-way merge interpret the read failure as a local deletion.
func (store *syncSession) syncAccessTokens(ctx context.Context, times map[string]string) ([]storage.SyncLocalEntity, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT token.id, token.name, token.source, token.created_at,
    token.service_scope, token.service_ids_json, secret.token_value, COALESCE(secret.sealed, 1)
FROM local_access_tokens token
LEFT JOIN local_access_token_secrets secret ON secret.token_id = token.id`)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", syncKindAccessToken, err)
	}
	defer rows.Close()
	var entities []storage.SyncLocalEntity
	for rows.Next() {
		var id, name, source, createdAt, scope, serviceIDs string
		var stored []byte
		var sealed bool
		if err := rows.Scan(&id, &name, &source, &createdAt, &scope, &serviceIDs, &stored, &sealed); err != nil {
			return nil, fmt.Errorf("read %s: %w", syncKindAccessToken, err)
		}
		plaintext, err := store.openSecret(accessTokenSecretsTable, id, stored, sealed)
		if err != nil {
			return nil, fmt.Errorf("open synced access token %s: %w", id, err)
		}
		services, err := decodeAccessTokenServices(scope, serviceIDs)
		if err != nil {
			clear(plaintext)
			return nil, fmt.Errorf("read %s %s: %w", syncKindAccessToken, id, err)
		}
		record := contract.AccessTokenDocument{
			Name:      name,
			Source:    source,
			CreatedAt: parseEntityTime(createdAt),
		}
		// An unrestricted token keeps the document older builds read.
		if services.Restricted() {
			record.ServiceScope = string(services.Scope)
			record.ServiceIDs = services.ServiceIDs
		}
		document, err := json.Marshal(record)
		if err != nil {
			clear(plaintext)
			return nil, fmt.Errorf("encode %s: %w", syncKindAccessToken, err)
		}
		entities = append(entities, storage.SyncLocalEntity{
			LocalID:   id,
			Document:  document,
			Secret:    plaintext,
			UpdatedAt: parseEntityTime(times[id]),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", syncKindAccessToken, err)
	}
	return entities, nil
}

// SyncServiceOrder returns the provider priority list, in order.
func (store *Store) SyncServiceOrder(ctx context.Context) ([]contract.ServiceID, error) {
	return store.syncSession().SyncServiceOrder(ctx)
}

func (store *syncSession) SyncServiceOrder(ctx context.Context) ([]contract.ServiceID, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT id FROM services ORDER BY sort_position, id`)
	if err != nil {
		return nil, fmt.Errorf("read service order: %w", err)
	}
	defer rows.Close()
	var ids []contract.ServiceID
	for rows.Next() {
		var id contract.ServiceID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read service order: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read service order: %w", err)
	}
	return ids, nil
}

// syncEntityTimeQuery is the timestamp query for one entity kind. Every kind a
// package carries is listed; an unknown kind reads nothing rather than
// scanning an arbitrary table.
//
// Times are compared with julianday rather than as text: a Go time is written
// without its trailing zeros, so "12:00:00Z" sorts after "12:00:00.5Z" as text
// while being earlier in fact.
func syncEntityTimeQuery(kind string) string {
	later := func(left, right string) string {
		// The change log may already have been consumed, or the row came
		// from Connect and never had a local edit. Fall back to its owner.
		return "CASE WHEN julianday(" + left + ") >= julianday(" + right + ") THEN " + left + " ELSE COALESCE(" + right + ", " + left + ") END"
	}
	lastChange := func(kind, id string) string {
		return "(SELECT MAX(changed_at) FROM config_change_log WHERE entity_kind = '" + kind + "' AND entity_id = " + id + ")"
	}
	switch kind {
	case syncKindService:
		return `SELECT id, updated_at FROM services`
	case syncKindServiceCredential:
		return `SELECT credential.service_id, ` + later("service.updated_at", "credential.updated_at") + `
FROM service_credentials credential JOIN services service ON service.id = credential.service_id`
	case syncKindServiceKeyCredential:
		return `SELECT credential.service_id || '/' || credential.key_id, ` + later("service.updated_at", "credential.updated_at") + `
FROM service_key_credentials credential JOIN services service ON service.id = credential.service_id`
	case syncKindServiceProxyCredential:
		change := lastChange(syncKindServiceProxyCredential, "credential.service_id")
		return `SELECT credential.service_id, ` + later("service.updated_at", change) + `
FROM service_proxy_credentials credential JOIN services service ON service.id = credential.service_id`
	case syncKindBuiltinToolCredential:
		// Every write of this table is logged by a trigger, and the log's own
		// stamp is a fixed-width format, so MAX is chronological here.
		return `SELECT entity_id, MAX(changed_at) FROM config_change_log
WHERE entity_kind = 'builtin_tool_credential' GROUP BY entity_id`
	case syncKindPolicy:
		return `SELECT id, updated_at FROM policies`
	case syncKindAccessToken:
		// A token has no updated_at of its own, so its last change is the newest
		// change-log entry; a token that has none yet is as old as its creation.
		return `SELECT token.id, CASE
    WHEN julianday(MAX(change.changed_at)) >= julianday(token.created_at) THEN MAX(change.changed_at)
    ELSE token.created_at END
FROM local_access_tokens token
LEFT JOIN config_change_log change
    ON change.entity_kind = 'access_token' AND change.entity_id = token.id
GROUP BY token.id`
	case syncKindPricingConfig:
		change := lastChange(syncKindPricingConfig, "pricing.service_id")
		return `SELECT pricing.service_id, ` + later("service.updated_at", change) + `
FROM pricing_configs pricing JOIN services service ON service.id = pricing.service_id`
	default:
		return `SELECT '' AS id, '' AS stamp WHERE 0`
	}
}

// SyncImportCredential re-seals one credential a package carried under the row
// this device stores it on. The credential tables other than the builtin tools'
// cascade from services, so the owning service must already be written.
func (store *Store) SyncImportCredential(ctx context.Context, kind, localID string, plaintext []byte) error {
	return store.syncSession().SyncImportCredential(ctx, kind, localID, plaintext)
}

func (store *syncSession) SyncImportCredential(ctx context.Context, kind, localID string, plaintext []byte) error {
	table, err := syncCredentialTable(kind)
	if err != nil {
		return err
	}
	return store.ImportCredential(ctx, table, localID, plaintext)
}

// SyncDeleteCredential removes one credential a merge decided is gone.
func (store *Store) SyncDeleteCredential(ctx context.Context, kind, localID string) error {
	return store.syncSession().SyncDeleteCredential(ctx, kind, localID)
}

func (store *syncSession) SyncDeleteCredential(ctx context.Context, kind, localID string) error {
	table, err := syncCredentialTable(kind)
	if err != nil {
		return err
	}
	if table == serviceKeyCredentialsTable {
		serviceID, keyID, ok := parseSyncServiceKeyID(localID)
		if !ok {
			return fmt.Errorf("%w: invalid service key credential id %q", storage.ErrInvalidArgument, localID)
		}
		if _, err := store.db.ExecContext(ctx, `DELETE FROM service_key_credentials WHERE service_id = ? AND key_id = ?`, serviceID, keyID); err != nil {
			return fmt.Errorf("delete synced service key credential: %w", err)
		}
		return nil
	}
	statement := `DELETE FROM ` + table + ` WHERE ` + syncTableKeyColumn(table) + ` = ?`
	if _, err := store.db.ExecContext(ctx, statement, localID); err != nil {
		return fmt.Errorf("delete synced credential: %w", err)
	}
	return nil
}

// syncCredentialTable names the table one credential kind is stored in.
func syncCredentialTable(kind string) (string, error) {
	switch kind {
	case syncKindServiceCredential:
		return serviceCredentialsTable, nil
	case syncKindServiceKeyCredential:
		return serviceKeyCredentialsTable, nil
	case syncKindServiceProxyCredential:
		return serviceProxyCredentialsTable, nil
	case syncKindBuiltinToolCredential:
		return builtinToolCredentialsTable, nil
	default:
		return "", fmt.Errorf("%w: %s is not a credential kind", storage.ErrInvalidArgument, kind)
	}
}

func stripServiceLocalKeyRisk(document []byte) []byte {
	var parsed map[string]any
	if err := json.Unmarshal(document, &parsed); err != nil || parsed == nil {
		return document
	}
	httpObj, ok := parsed["http"].(map[string]any)
	if !ok {
		return document
	}
	keys, ok := httpObj["keys"].([]any)
	if !ok || len(keys) == 0 {
		return document
	}
	changed := false
	for _, entry := range keys {
		keyObj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if _, hasRisk := keyObj["risk"]; hasRisk {
			delete(keyObj, "risk")
			changed = true
		}
	}
	if !changed {
		return document
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return document
	}
	return encoded
}
