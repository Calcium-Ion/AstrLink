package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/vertexauth"
)

func (store *Store) CreateService(
	ctx context.Context,
	service contract.Service,
	credential storagecontract.CredentialMutation,
) (record storagecontract.ServiceRecord, err error) {
	now := store.now().UTC()
	if service.CreatedAt.IsZero() {
		service.CreatedAt = now
	}
	service.UpdatedAt = now
	service, err = normalizeServiceModels(service)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if service.Kind == contract.ServiceKindVertex && service.HTTP != nil && service.HTTP.Auth.Scheme == contract.AuthSchemeGoogleServiceAccount && credential.Present && len(credential.Secret) > 0 {
		credential.Secret, err = vertexauth.Compact(credential.Secret)
		if err != nil {
			return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
		}
		defer clear(credential.Secret)
	}
	service, err = applyServiceCredentialMutation(service, credential, true)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	service, err = applyProxyCredentialMutation(service, credential)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	document, err := encodeService(service)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return record, fmt.Errorf("begin service create: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	timestamp := now.Format(time.RFC3339Nano)
	if _, err = transaction.ExecContext(ctx,
		`INSERT INTO services (id, document_json, created_at, updated_at, sort_position) VALUES (?, ?, ?, ?, (SELECT COALESCE(MAX(sort_position), -1) + 1 FROM services))`,
		service.ID, string(document), service.CreatedAt.UTC().Format(time.RFC3339Nano), timestamp,
	); err != nil {
		var exists int
		if scanErr := transaction.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM services WHERE id = ?)`, service.ID).Scan(&exists); scanErr == nil && exists == 1 {
			return record, fmt.Errorf("%w: service %q", storagecontract.ErrConflict, service.ID)
		}
		return record, fmt.Errorf("insert service: %w", err)
	}
	if service.Kind.IsHTTP() {
		if len(service.HTTP.Keys) > 0 {
			for _, upsert := range credential.KeyUpserts {
				if err = store.putServiceKeyCredentialTx(ctx, transaction, service.ID, upsert.KeyID, upsert.Secret, timestamp); err != nil {
					return record, err
				}
			}
		} else if credential.Present && len(credential.Secret) > 0 {
			if err = store.putServiceCredentialTx(ctx, transaction, service.ID, credential.Secret, timestamp); err != nil {
				return record, err
			}
		}
	}
	if err = store.putProxyCredentialTx(ctx, transaction, service, credential); err != nil {
		return record, err
	}
	if err = transaction.QueryRowContext(ctx, `SELECT revision FROM service_upstream_revisions WHERE service_id = ?`, service.ID).Scan(&service.UpstreamRevision); err != nil {
		return record, err
	}
	if err = transaction.Commit(); err != nil {
		return record, fmt.Errorf("commit service create: %w", err)
	}
	return storagecontract.ServiceRecord{Service: service, ETag: entityTag(document)}, nil
}

func (store *Store) GetService(ctx context.Context, id contract.ServiceID) (storagecontract.ServiceRecord, error) {
	if err := id.Validate(); err != nil {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	var document, revision string
	if err := store.db.QueryRowContext(ctx, `SELECT document_json, revision FROM services
JOIN service_upstream_revisions ON service_id = id WHERE id = ?`, id).Scan(&document, &revision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return storagecontract.ServiceRecord{}, fmt.Errorf("%w: service %q", storagecontract.ErrNotFound, id)
		}
		return storagecontract.ServiceRecord{}, fmt.Errorf("read service: %w", err)
	}
	record, err := store.serviceDocuments.decode(string(id), document)
	record.Service.UpstreamRevision = revision
	return record, err
}

func (store *Store) ListServices(ctx context.Context, options storagecontract.ServiceListOptions) (storagecontract.ServicePage, error) {
	limit := options.Limit
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 1 || limit > maxListLimit {
		return storagecontract.ServicePage{}, fmt.Errorf("%w: limit must be between 1 and %d", storagecontract.ErrInvalidArgument, maxListLimit)
	}
	after, err := decodeServiceCursor(options.Cursor)
	if err != nil {
		return storagecontract.ServicePage{}, err
	}
	rows, err := store.db.QueryContext(ctx, `SELECT id, document_json, revision FROM services
JOIN service_upstream_revisions ON service_id = id WHERE id > ? ORDER BY id`, after)
	if err != nil {
		return storagecontract.ServicePage{}, fmt.Errorf("list services: %w", err)
	}
	defer rows.Close()
	matched := make([]storagecontract.ServiceRecord, 0, limit+1)
	for rows.Next() {
		var id, document, revision string
		if err := rows.Scan(&id, &document, &revision); err != nil {
			return storagecontract.ServicePage{}, fmt.Errorf("scan service: %w", err)
		}
		record, err := store.serviceDocuments.decode(id, document)
		if err != nil {
			return storagecontract.ServicePage{}, err
		}
		if options.Enabled != nil && record.Service.Enabled != *options.Enabled {
			continue
		}
		if options.Kind != nil && record.Service.Kind != *options.Kind {
			continue
		}
		record.Service.UpstreamRevision = revision
		matched = append(matched, record)
		if len(matched) == limit+1 {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return storagecontract.ServicePage{}, fmt.Errorf("iterate services: %w", err)
	}
	page := storagecontract.ServicePage{Items: matched}
	if len(matched) > limit {
		page.Items = matched[:limit]
		page.NextCursor = encodeServiceCursor(page.Items[len(page.Items)-1].Service.ID)
	}
	return page, nil
}

func (store *Store) UpdateService(
	ctx context.Context,
	service contract.Service,
	credential storagecontract.CredentialMutation,
	expectedETag string,
) (record storagecontract.ServiceRecord, err error) {
	if expectedETag == "" {
		return record, fmt.Errorf("%w: expected ETag is required", storagecontract.ErrInvalidArgument)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return record, fmt.Errorf("begin service update: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	var currentDocument string
	if err = transaction.QueryRowContext(ctx, `SELECT document_json FROM services WHERE id = ?`, service.ID).Scan(&currentDocument); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return record, fmt.Errorf("%w: service %q", storagecontract.ErrNotFound, service.ID)
		}
		return record, fmt.Errorf("read service for update: %w", err)
	}
	current, decodeErr := decodeServiceRecord(string(service.ID), []byte(currentDocument))
	if decodeErr != nil {
		return record, decodeErr
	}
	if entityTag([]byte(currentDocument)) != expectedETag {
		return record, fmt.Errorf("%w: service %q", storagecontract.ErrPrecondition, service.ID)
	}
	if current.Service.Kind != service.Kind {
		return record, fmt.Errorf("%w: service kind is immutable", storagecontract.ErrInvalidArgument)
	}
	if service.Kind == contract.ServiceKindVertex && service.HTTP != nil && current.Service.HTTP.Auth.Scheme != service.HTTP.Auth.Scheme {
		if !hasFreshVertexCredentialMutation(service.HTTP, credential) {
			return record, fmt.Errorf("%w: changing Vertex authentication requires a new credential", storagecontract.ErrInvalidArgument)
		}
	}
	service.CreatedAt = current.Service.CreatedAt
	service.UpdatedAt = store.now().UTC()
	service, err = normalizeServiceModels(service)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if service.Kind == contract.ServiceKindVertex && service.HTTP != nil && service.HTTP.Auth.Scheme == contract.AuthSchemeGoogleServiceAccount && credential.Present && len(credential.Secret) > 0 {
		credential.Secret, err = vertexauth.Compact(credential.Secret)
		if err != nil {
			return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
		}
		defer clear(credential.Secret)
	}
	service, err = applyServiceCredentialMutation(service, credential, false)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	service, err = applyProxyCredentialMutation(service, credential)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	document, err := encodeService(service)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	now := service.UpdatedAt.Format(time.RFC3339Nano)
	if _, err = transaction.ExecContext(ctx, `UPDATE services SET document_json = ?, updated_at = ? WHERE id = ?`, string(document), now, service.ID); err != nil {
		return record, fmt.Errorf("update service: %w", err)
	}
	if service.Kind.IsHTTP() {
		if err = store.applyHTTPUpdateCredentialsTx(ctx, transaction, current.Service, service, credential, now); err != nil {
			return record, err
		}
	}
	if err = store.putProxyCredentialTx(ctx, transaction, service, credential); err != nil {
		return record, err
	}
	if err = transaction.QueryRowContext(ctx, `SELECT revision FROM service_upstream_revisions WHERE service_id = ?`, service.ID).Scan(&service.UpstreamRevision); err != nil {
		return record, err
	}
	if err = transaction.Commit(); err != nil {
		return record, fmt.Errorf("commit service update: %w", err)
	}
	return storagecontract.ServiceRecord{Service: service, ETag: entityTag(document)}, nil
}

func (store *Store) DeleteService(ctx context.Context, id contract.ServiceID, expectedETag string) (err error) {
	if err := id.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if expectedETag == "" {
		return fmt.Errorf("%w: expected ETag is required", storagecontract.ErrInvalidArgument)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin service delete: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	var document string
	if err = transaction.QueryRowContext(ctx, `SELECT document_json FROM services WHERE id = ?`, id).Scan(&document); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: service %q", storagecontract.ErrNotFound, id)
		}
		return fmt.Errorf("read service for delete: %w", err)
	}
	if _, err = decodeServiceRecord(string(id), []byte(document)); err != nil {
		return err
	}
	if entityTag([]byte(document)) != expectedETag {
		return fmt.Errorf("%w: service %q", storagecontract.ErrPrecondition, id)
	}
	// Pricing has no foreign key. Its delete trigger records the sync change
	// in the same transaction as the service deletion.
	if _, err = transaction.ExecContext(ctx, `DELETE FROM pricing_configs WHERE service_id = ?`, id); err != nil {
		return fmt.Errorf("delete service pricing: %w", err)
	}
	if _, err = transaction.ExecContext(ctx, `DELETE FROM services WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete service: %w", err)
	}
	if err = transaction.Commit(); err != nil {
		return fmt.Errorf("commit service delete: %w", err)
	}
	return nil
}

// hasFreshVertexCredentialMutation verifies that switching Vertex between
// Service Account and Express API Key authentication supplies brand-new
// credential material for the target mode (never reusing or promoting the
// previous mode's secret).
func hasFreshVertexCredentialMutation(httpConn *contract.HTTPConnection, credential storagecontract.CredentialMutation) bool {
	if httpConn != nil && len(httpConn.Keys) > 0 {
		if !credential.KeysPresent {
			return false
		}
		fresh := make(map[string]struct{}, len(credential.KeyUpserts))
		for _, upsert := range credential.KeyUpserts {
			if upsert.PromoteSingleKey || len(upsert.Secret) == 0 {
				return false
			}
			fresh[upsert.KeyID] = struct{}{}
		}
		for _, key := range httpConn.Keys {
			if _, ok := fresh[key.ID]; !ok {
				return false
			}
		}
		return true
	}
	return credential.Present && len(credential.Secret) > 0
}

func (store *Store) applyHTTPUpdateCredentialsTx(
	ctx context.Context,
	transaction *sql.Tx,
	current contract.Service,
	next contract.Service,
	credential storagecontract.CredentialMutation,
	now string,
) error {
	if credential.KeysPresent || (next.HTTP != nil && len(next.HTTP.Keys) > 0) || (current.HTTP != nil && len(current.HTTP.Keys) > 0) {
		if next.HTTP == nil || len(next.HTTP.Keys) == 0 {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM service_key_credentials WHERE service_id = ?`, next.ID); err != nil {
				return fmt.Errorf("delete service key credentials: %w", err)
			}
			if credential.Present {
				if len(credential.Secret) == 0 {
					if _, err := transaction.ExecContext(ctx, `DELETE FROM service_credentials WHERE service_id = ?`, next.ID); err != nil {
						return fmt.Errorf("delete service credential: %w", err)
					}
				} else if err := store.putServiceCredentialTx(ctx, transaction, next.ID, credential.Secret, now); err != nil {
					return err
				}
			}
			return nil
		}

		promoted := false
		for _, upsert := range credential.KeyUpserts {
			if !upsert.PromoteSingleKey {
				continue
			}
			if current.HTTP == nil || len(current.HTTP.Keys) > 0 {
				return fmt.Errorf("%w: keep_single_credential is only valid when promoting a single-key service", storagecontract.ErrInvalidArgument)
			}
			if err := store.promoteServiceCredentialToKeyTx(ctx, transaction, next.ID, upsert.KeyID, now); err != nil {
				return err
			}
			promoted = true
		}
		if !promoted {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM service_credentials WHERE service_id = ?`, next.ID); err != nil {
				return fmt.Errorf("delete legacy service credential: %w", err)
			}
		}
		for _, upsert := range credential.KeyUpserts {
			if upsert.PromoteSingleKey {
				continue
			}
			if err := store.putServiceKeyCredentialTx(ctx, transaction, next.ID, upsert.KeyID, upsert.Secret, now); err != nil {
				return err
			}
		}
		// Prune key credentials no longer referenced in the service's pool.
		keepArgs := make([]any, 0, len(next.HTTP.Keys)+1)
		keepArgs = append(keepArgs, next.ID)
		placeholders := make([]string, 0, len(next.HTTP.Keys))
		for _, key := range next.HTTP.Keys {
			keepArgs = append(keepArgs, key.ID)
			placeholders = append(placeholders, "?")
		}
		if _, err := transaction.ExecContext(
			ctx,
			`DELETE FROM service_key_credentials WHERE service_id = ? AND key_id NOT IN (`+strings.Join(placeholders, ",")+`)`,
			keepArgs...,
		); err != nil {
			return fmt.Errorf("prune removed service key credentials: %w", err)
		}
		// Ensure every key claiming a local credential_ref has a backing row.
		for _, key := range next.HTTP.Keys {
			if key.CredentialRef == "" {
				continue
			}
			exists, err := rowExistsTx(ctx, transaction, `SELECT EXISTS(SELECT 1 FROM service_key_credentials WHERE service_id = ? AND key_id = ?)`, next.ID, key.ID)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("%w: missing stored credential for key %q", storagecontract.ErrInvalidArgument, key.ID)
			}
		}
		return nil
	}
	if credential.Present {
		if len(credential.Secret) == 0 {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM service_credentials WHERE service_id = ?`, next.ID); err != nil {
				return fmt.Errorf("delete service credential: %w", err)
			}
		} else if err := store.putServiceCredentialTx(ctx, transaction, next.ID, credential.Secret, now); err != nil {
			return err
		}
	}
	return nil
}

const keyRiskClearedRetention = 10 * time.Minute

func (store *Store) noteKeyRiskCleared(serviceID contract.ServiceID, keyID string, at time.Time) {
	store.keyRiskClearedMu.Lock()
	defer store.keyRiskClearedMu.Unlock()
	if store.keyRiskCleared == nil {
		store.keyRiskCleared = make(map[string]time.Time)
	}
	cutoff := at.Add(-keyRiskClearedRetention)
	for entry, ts := range store.keyRiskCleared {
		if ts.Before(cutoff) {
			delete(store.keyRiskCleared, entry)
		}
	}
	key := string(serviceID) + "\x00" + keyID
	if existing, ok := store.keyRiskCleared[key]; !ok || at.After(existing) {
		store.keyRiskCleared[key] = at
	}
}

func (store *Store) keyRiskClearedAt(serviceID contract.ServiceID, keyID string) (time.Time, bool) {
	store.keyRiskClearedMu.Lock()
	defer store.keyRiskClearedMu.Unlock()
	if store.keyRiskCleared == nil {
		return time.Time{}, false
	}
	ts, ok := store.keyRiskCleared[string(serviceID)+"\x00"+keyID]
	return ts, ok
}

// ReportServiceKeyRisk atomically persists a non-secret suspension risk on one
// key of a multi-key HTTP service. UpdatedAt is left unchanged because risk is
// device-local runtime state rather than a user configuration edit.
// Optional conditions reject stale observations from attempts that began before
// a key rotation or manual risk clear with ErrPrecondition.
func (store *Store) ReportServiceKeyRisk(
	ctx context.Context,
	serviceID contract.ServiceID,
	keyID string,
	risk contract.ServiceKeyRisk,
	conditions ...storagecontract.ServiceKeyRiskCondition,
) (storagecontract.ServiceRecord, error) {
	risk.ObservedAt = risk.ObservedAt.UTC()
	if err := risk.Validate(); err != nil {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	var condition storagecontract.ServiceKeyRiskCondition
	if len(conditions) > 0 {
		condition = conditions[0]
	}
	return store.updateServiceKeyRisk(ctx, serviceID, keyID, &risk, condition)
}

// ClearServiceKeyRisk atomically clears any persisted suspension risk on one
// key of a multi-key HTTP service.
func (store *Store) ClearServiceKeyRisk(
	ctx context.Context,
	serviceID contract.ServiceID,
	keyID string,
) (storagecontract.ServiceRecord, error) {
	return store.updateServiceKeyRisk(ctx, serviceID, keyID, nil, storagecontract.ServiceKeyRiskCondition{})
}

func (store *Store) updateServiceKeyRisk(
	ctx context.Context,
	serviceID contract.ServiceID,
	keyID string,
	risk *contract.ServiceKeyRisk,
	condition storagecontract.ServiceKeyRiskCondition,
) (record storagecontract.ServiceRecord, err error) {
	if err := serviceID.Validate(); err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if err := contract.ValidateServiceKeyID(keyID); err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return record, fmt.Errorf("begin service key risk update: %w", err)
	}
	defer rollbackOnError(transaction, &err)
	var currentDocument, revision string
	if err = transaction.QueryRowContext(ctx, `SELECT s.document_json, u.revision FROM services s
JOIN service_upstream_revisions u ON u.service_id = s.id WHERE s.id = ?`, serviceID).Scan(&currentDocument, &revision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return record, fmt.Errorf("%w: service %q", storagecontract.ErrNotFound, serviceID)
		}
		return record, fmt.Errorf("read service for key risk: %w", err)
	}
	current, decodeErr := decodeServiceRecord(string(serviceID), []byte(currentDocument))
	if decodeErr != nil {
		return record, decodeErr
	}
	current.Service.UpstreamRevision = revision
	if !current.Service.Kind.IsHTTP() || current.Service.HTTP == nil {
		return record, fmt.Errorf("%w: service %q is not an HTTP service", storagecontract.ErrInvalidArgument, serviceID)
	}
	if risk != nil {
		if condition.UpstreamRevision != "" && revision != condition.UpstreamRevision {
			return current, fmt.Errorf("%w: service upstream revision changed", storagecontract.ErrPrecondition)
		}
		if !condition.AttemptStartedAt.IsZero() {
			if clearedAt, ok := store.keyRiskClearedAt(serviceID, keyID); ok && clearedAt.After(condition.AttemptStartedAt) {
				return current, fmt.Errorf("%w: service key risk was cleared after attempt started", storagecontract.ErrPrecondition)
			}
			var credUpdatedAt string
			scanErr := transaction.QueryRowContext(
				ctx,
				`SELECT updated_at FROM service_key_credentials WHERE service_id = ? AND key_id = ?`,
				serviceID, keyID,
			).Scan(&credUpdatedAt)
			if scanErr != nil {
				if errors.Is(scanErr, sql.ErrNoRows) {
					return current, fmt.Errorf("%w: service key credential %q not found", storagecontract.ErrNotFound, keyID)
				}
				return record, fmt.Errorf("read service key credential timestamp: %w", scanErr)
			}
			if parsed, parseErr := time.Parse(time.RFC3339Nano, credUpdatedAt); parseErr == nil && parsed.After(condition.AttemptStartedAt) {
				return current, fmt.Errorf("%w: service key credential was updated after attempt started", storagecontract.ErrPrecondition)
			}
		}
	}
	found := false
	targetIndex := -1
	keys := make([]contract.ServiceKey, len(current.Service.HTTP.Keys))
	copy(keys, current.Service.HTTP.Keys)
	for index := range keys {
		if keys[index].ID == keyID {
			found = true
			targetIndex = index
			break
		}
	}
	if !found {
		return record, fmt.Errorf("%w: service key %q", storagecontract.ErrNotFound, keyID)
	}
	if risk == nil {
		store.noteKeyRiskCleared(serviceID, keyID, store.now().UTC())
		if keys[targetIndex].Risk == nil {
			// Avoid a no-op UPDATE that would spuriously bump config_change_log.
			if err = transaction.Commit(); err != nil {
				return record, fmt.Errorf("commit service key risk noop: %w", err)
			}
			return current, nil
		}
		keys[targetIndex].Risk = nil
	} else {
		riskCopy := *risk
		keys[targetIndex].Risk = &riskCopy
	}
	service := current.Service
	connection := *service.HTTP
	connection.Keys = keys
	service.HTTP = &connection
	document, err := encodeService(service)
	if err != nil {
		return record, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if _, err = transaction.ExecContext(ctx, `UPDATE services SET document_json = ? WHERE id = ?`, string(document), serviceID); err != nil {
		return record, fmt.Errorf("update service key risk: %w", err)
	}
	if err = transaction.QueryRowContext(ctx, `SELECT revision FROM service_upstream_revisions WHERE service_id = ?`, serviceID).Scan(&service.UpstreamRevision); err != nil {
		return record, err
	}
	if err = transaction.Commit(); err != nil {
		return record, fmt.Errorf("commit service key risk update: %w", err)
	}
	return storagecontract.ServiceRecord{Service: service, ETag: entityTag(document)}, nil
}

func applyServiceCredentialMutation(service contract.Service, credential storagecontract.CredentialMutation, isCreate bool) (contract.Service, error) {
	if !service.Kind.IsHTTP() {
		if credential.Present || credential.KeysPresent || len(credential.KeyUpserts) > 0 {
			return service, fmt.Errorf("subscription services cannot store HTTP credentials")
		}
		return service, nil
	}
	if service.HTTP == nil {
		return service, fmt.Errorf("http connection is required")
	}
	if len(service.HTTP.Keys) > 0 {
		if credential.Present && len(credential.Secret) > 0 {
			return service, fmt.Errorf("cannot supply both single credential and multi-key pool")
		}
		if !service.HTTP.SupportsMultiKey() {
			return service, fmt.Errorf("multi-key pool requires an API-key authentication scheme")
		}
		keyIndex := make(map[string]int, len(service.HTTP.Keys))
		for index, key := range service.HTTP.Keys {
			if err := contract.ValidateServiceKeyID(key.ID); err != nil {
				return service, err
			}
			if _, dup := keyIndex[key.ID]; dup {
				return service, fmt.Errorf("duplicate key id %q", key.ID)
			}
			keyIndex[key.ID] = index
		}
		upserts := make(map[string]storagecontract.ServiceKeyCredentialMutation, len(credential.KeyUpserts))
		promotedCount := 0
		for _, upsert := range credential.KeyUpserts {
			if _, ok := keyIndex[upsert.KeyID]; !ok {
				return service, fmt.Errorf("credential mutation references unknown key %q", upsert.KeyID)
			}
			if _, dup := upserts[upsert.KeyID]; dup {
				return service, fmt.Errorf("duplicate credential mutation for key %q", upsert.KeyID)
			}
			if upsert.PromoteSingleKey {
				if isCreate {
					return service, fmt.Errorf("keep_single_credential is not valid on service creation")
				}
				if len(upsert.Secret) > 0 {
					return service, fmt.Errorf("key %q cannot set both secret and keep_single_credential", upsert.KeyID)
				}
				promotedCount++
				if promotedCount > 1 {
					return service, fmt.Errorf("only one key may use keep_single_credential")
				}
			} else if err := validateCredential(upsert.Secret); err != nil {
				return service, fmt.Errorf("key %q: %w", upsert.KeyID, err)
			}
			upserts[upsert.KeyID] = upsert
		}
		connection := *service.HTTP
		connection.CredentialRef = ""
		keys := make([]contract.ServiceKey, len(connection.Keys))
		copy(keys, connection.Keys)
		for index, key := range keys {
			if _, hasUpsert := upserts[key.ID]; hasUpsert {
				keys[index].CredentialRef = contract.ServiceKeyCredentialRef(service.ID, key.ID)
			} else if isCreate {
				return service, fmt.Errorf("key %q requires a credential secret", key.ID)
			}
		}
		connection.Keys = keys
		service.HTTP = &connection
		return service, nil
	}
	if len(credential.KeyUpserts) > 0 {
		return service, fmt.Errorf("key credentials require http.keys")
	}
	if !credential.Present {
		return service, nil
	}
	if len(credential.Secret) == 0 {
		service.HTTP.CredentialRef = ""
		return service, nil
	}
	if err := validateCredential(credential.Secret); err != nil {
		return service, err
	}
	service.HTTP.CredentialRef = localServiceRef(service.ID)
	return service, nil
}

func normalizeServiceModels(service contract.Service) (contract.Service, error) {
	models, err := contract.NormalizeServiceModels(service.Models)
	if err != nil {
		return service, err
	}
	service.Models = models
	return service, nil
}

func encodeService(service contract.Service) ([]byte, error) {
	service, err := normalizeServiceModels(service)
	if err != nil {
		return nil, err
	}
	if err := service.Validate(); err != nil {
		return nil, err
	}
	document, err := json.Marshal(service)
	if err != nil {
		return nil, fmt.Errorf("encode service: %w", err)
	}
	if containsSubscriptionSecret(document) {
		return nil, fmt.Errorf("service document must not embed secret material")
	}
	return document, nil
}

func decodeServiceRecord(id string, document []byte) (storagecontract.ServiceRecord, error) {
	if containsSubscriptionSecret(document) {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: service %q contains secret material", storagecontract.ErrInvalidRecord, id)
	}
	decoder := json.NewDecoder(strings.NewReader(string(document)))
	decoder.DisallowUnknownFields()
	var service contract.Service
	if err := decoder.Decode(&service); err != nil {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: decode service %q: %v", storagecontract.ErrInvalidRecord, id, err)
	}
	if string(service.ID) != id {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: service id mismatch", storagecontract.ErrInvalidRecord)
	}
	if err := service.Validate(); err != nil {
		return storagecontract.ServiceRecord{}, fmt.Errorf("%w: service %q: %v", storagecontract.ErrInvalidRecord, id, err)
	}
	return storagecontract.ServiceRecord{Service: service, ETag: entityTag(document)}, nil
}

func localServiceRef(id contract.ServiceID) string {
	return "local://service/" + string(id)
}

func encodeServiceCursor(id contract.ServiceID) string {
	return encodeCursor(id)
}

func decodeServiceCursor(cursor string) (contract.ServiceID, error) {
	decoded, err := decodeCursor(cursor)
	return contract.ServiceID(decoded), err
}

var _ storagecontract.ServiceStore = (*Store)(nil)
var _ storagecontract.ServiceKeyRiskStore = (*Store)(nil)
