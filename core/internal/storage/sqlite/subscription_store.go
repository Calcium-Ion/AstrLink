package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
)

func (store *Store) ListSubscriptionAccounts(ctx context.Context) ([]contract.SubscriptionAccount, error) {
	items := make([]contract.SubscriptionAccount, 0)
	options := storagecontract.ServiceListOptions{Limit: maxListLimit}
	for {
		page, err := store.ListServices(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("list subscription accounts: %w", err)
		}
		for _, record := range page.Items {
			if !record.Service.Kind.IsSubscription() {
				continue
			}
			account, err := record.Service.SubscriptionAccountView()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", storagecontract.ErrInvalidRecord, err)
			}
			items = append(items, account)
		}
		if page.NextCursor == "" {
			break
		}
		options.Cursor = page.NextCursor
	}
	return items, nil
}

func (store *Store) GetSubscriptionAccount(ctx context.Context, id contract.SubscriptionAccountID) (contract.SubscriptionAccount, error) {
	record, err := store.GetService(ctx, id)
	if err != nil {
		return contract.SubscriptionAccount{}, err
	}
	account, err := record.Service.SubscriptionAccountView()
	if err != nil {
		return contract.SubscriptionAccount{}, fmt.Errorf("%w: %v", storagecontract.ErrNotFound, err)
	}
	return account, nil
}

func (store *Store) PutSubscriptionAccount(ctx context.Context, account contract.SubscriptionAccount) error {
	if err := account.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	service := contract.ServiceFromSubscriptionAccount(account)
	service.Enabled = true
	if existing, err := store.GetService(ctx, account.ID); err == nil {
		if !existing.Service.Kind.IsSubscription() {
			return fmt.Errorf("%w: service %q has kind %q", storagecontract.ErrConflict, account.ID, existing.Service.Kind)
		}
		service.Proxy = existing.Service.Proxy
		service.ResponsesWebSocketEnabled = existing.Service.ResponsesWebSocketEnabled
		service.ModelRedirects = existing.Service.ModelRedirects
		service.ModelProtocols = existing.Service.ModelProtocols
		service.Enabled = existing.Service.Enabled
		service.PrivacyTrusted = existing.Service.PrivacyTrusted
		service.FailurePolicy = existing.Service.FailurePolicy
		service.Models = append([]string{}, existing.Service.Models...)
		service.CreatedAt = existing.Service.CreatedAt
	} else if !errors.Is(err, storagecontract.ErrNotFound) {
		return err
	}
	service.UpdatedAt = store.now().UTC()
	document, err := encodeService(service)
	if err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	now := store.now().UTC().Format(time.RFC3339Nano)
	_, err = store.db.ExecContext(
		ctx,
		`INSERT INTO services (id, document_json, created_at, updated_at, sort_position)
VALUES (?, ?, ?, ?, (SELECT COALESCE(MAX(sort_position), -1) + 1 FROM services))
ON CONFLICT(id) DO UPDATE SET document_json = json_set(services.document_json,
 '$.subscription', json(json_extract(excluded.document_json, '$.subscription')),
 '$.updated_at', json_extract(excluded.document_json, '$.updated_at')), updated_at = excluded.updated_at`,
		service.ID, string(document), service.CreatedAt.UTC().Format(time.RFC3339Nano), now,
	)
	if err != nil {
		return fmt.Errorf("upsert subscription service: %w", err)
	}
	return nil
}

// ObserveSubscriptionPlan keeps the plan a usage read reported, so the account
// stays in its plan's package after a restart. It writes only while the
// service is signed in to providerAccountID and only when the plan changed, and
// it leaves updated_at alone: a plan is observed, not configured. A blank plan
// is not known and changes nothing. It reports whether it wrote.
func (store *Store) ObserveSubscriptionPlan(ctx context.Context, id contract.ServiceID, providerAccountID, planType string) (bool, error) {
	if err := id.Validate(); err != nil {
		return false, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	if strings.TrimSpace(planType) == "" {
		return false, nil
	}
	if err := contract.ValidatePlanType(planType); err != nil {
		return false, fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	key := contract.NormalizePlanType(planType)
	result, err := store.db.ExecContext(ctx, `UPDATE services SET document_json = json_set(document_json, '$.subscription.plan_type', ?)
WHERE id = ? AND json_type(document_json, '$.subscription') = 'object'
 AND COALESCE(json_extract(document_json, '$.subscription.status'), '') <> 'disconnected'
 AND COALESCE(json_extract(document_json, '$.subscription.provider_account_id'), '') = ?
 AND COALESCE(json_extract(document_json, '$.subscription.plan_type'), '') <> ?`,
		key, id, providerAccountID, key)
	if err != nil {
		return false, fmt.Errorf("store subscription plan: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("subscription plan rows affected: %w", err)
	}
	return affected > 0, nil
}

func (store *Store) DeleteSubscriptionAccount(ctx context.Context, id contract.SubscriptionAccountID) error {
	if err := id.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storagecontract.ErrInvalidArgument, err)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin subscription delete: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM services WHERE id = ? AND json_extract(document_json, '$.kind') IN ('codex_subscription', 'claude_subscription', 'grok_subscription', 'antigravity_subscription', 'copilot_subscription', 'droid_subscription')`, id)
	if err != nil {
		return fmt.Errorf("delete subscription account: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("subscription delete rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: subscription account %q", storagecontract.ErrNotFound, id)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pricing_configs WHERE service_id = ?`, id); err != nil {
		return fmt.Errorf("delete subscription pricing: %w", err)
	}
	return tx.Commit()
}

func containsSubscriptionSecret(document []byte) bool {
	lower := strings.ToLower(string(document))
	for _, needle := range []string{
		`"access_token"`,
		`"refresh_token"`,
		`"id_token"`,
		`"device_auth_id"`,
		`"code_verifier"`,
		`"authorization_code"`,
		"bearer ",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

var _ storagecontract.SubscriptionAccountStore = (*Store)(nil)
