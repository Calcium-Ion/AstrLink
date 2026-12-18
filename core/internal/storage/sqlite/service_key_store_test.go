package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	storagecontract "github.com/QuantumNous/astrlink/core/internal/storage"
)

func testPooledService(id contract.ServiceID) contract.Service {
	return contract.Service{
		ID:      id,
		Name:    "Pooled OpenAI",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     "https://api.example.com",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: contract.KeyStrategyRoundRobin,
			Keys: []contract.ServiceKey{
				{ID: "key_alpha", Label: "Primary", Enabled: true},
				{ID: "key_beta", Label: "Backup", Enabled: true},
			},
		},
	}
}

func TestServiceKeyPoolCRUDPromotionAndSecrets(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "astrlink.db"))
	defer store.Close()

	// 1. Create a multi-key service atomically.
	svc := testPooledService("svc_pool_crud")
	secretA := []byte("keyval-alpha-0001")
	secretB := []byte("keyval-beta-0002")
	created, err := store.CreateService(ctx, svc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_alpha", Secret: secretA},
			{KeyID: "key_beta", Secret: secretB},
		},
	})
	if err != nil {
		t.Fatalf("CreateService multi-key: %v", err)
	}
	if created.Service.HTTP.CredentialRef != "" {
		t.Fatalf("HTTP.CredentialRef = %q, want empty", created.Service.HTTP.CredentialRef)
	}
	if len(created.Service.HTTP.Keys) != 2 {
		t.Fatalf("keys = %d, want 2", len(created.Service.HTTP.Keys))
	}
	wantRefA := contract.ServiceKeyCredentialRef("svc_pool_crud", "key_alpha")
	wantRefB := contract.ServiceKeyCredentialRef("svc_pool_crud", "key_beta")
	if created.Service.HTTP.Keys[0].CredentialRef != wantRefA || created.Service.HTTP.Keys[1].CredentialRef != wantRefB {
		t.Fatalf("unexpected key refs: %+v", created.Service.HTTP.Keys)
	}

	gotA, err := store.Get(ctx, secretstore.Ref(wantRefA))
	if err != nil || string(gotA) != string(secretA) {
		t.Fatalf("Get key_alpha = %q, %v", gotA, err)
	}
	gotB, err := store.Get(ctx, secretstore.Ref(wantRefB))
	if err != nil || string(gotB) != string(secretB) {
		t.Fatalf("Get key_beta = %q, %v", gotB, err)
	}

	// Verify AAD binds (service_id, key_id): copying ciphertext across keys fails decryption.
	var cipherA []byte
	if err := store.db.QueryRow(`SELECT credential_value FROM service_key_credentials WHERE service_id = ? AND key_id = ?`,
		"svc_pool_crud", "key_alpha").Scan(&cipherA); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE service_key_credentials SET credential_value = ? WHERE service_id = ? AND key_id = ?`,
		cipherA, "svc_pool_crud", "key_beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, secretstore.Ref(wantRefB)); err == nil {
		t.Fatal("cross-key ciphertext copy unexpectedly decrypted")
	}
	// Restore key_beta via SecretStore.Put.
	if err := store.Put(ctx, secretstore.Ref(wantRefB), secretB); err != nil {
		t.Fatalf("SecretStore.Put key_beta: %v", err)
	}

	// Verify upstream revision changes when a key secret changes.
	revBefore := created.Service.UpstreamRevision
	updatedSvc := created.Service
	updatedSvc.HTTP.Keys = []contract.ServiceKey{
		{ID: "key_alpha", Label: "Primary Renamed", Enabled: true, CredentialRef: wantRefA},
		{ID: "key_gamma", Label: "Third", Enabled: true},
	}
	updated, err := store.UpdateService(ctx, updatedSvc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_gamma", Secret: []byte("keyval-gamma-0003")},
		},
	}, created.ETag)
	if err != nil {
		t.Fatalf("UpdateService multi-key: %v", err)
	}
	if updated.Service.UpstreamRevision == revBefore {
		t.Fatal("service_upstream_revisions did not advance after key pool update")
	}
	// key_beta was omitted so its secret row must be deleted.
	if _, err := store.Get(ctx, secretstore.Ref(wantRefB)); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("removed key_beta still present: err=%v", err)
	}
	// key_alpha survived untouched.
	if got, err := store.Get(ctx, secretstore.Ref(wantRefA)); err != nil || string(got) != string(secretA) {
		t.Fatalf("retained key_alpha = %q, %v", got, err)
	}

	// SecretStore.Delete removes a single key.
	if err := store.Delete(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_pool_crud", "key_gamma"))); err != nil {
		t.Fatalf("SecretStore.Delete key_gamma: %v", err)
	}
	if err := store.Delete(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_pool_crud", "key_gamma"))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("second delete err = %v, want ErrNotFound", err)
	}

	// 2. Single-key -> multi-key atomic promotion without re-entering plaintext.
	legacy := contract.Service{
		ID:      "svc_promote_01",
		Name:    "Legacy Single Key",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL: "https://api.example.com",
			Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
		},
	}
	legacySecret := []byte("keyval-legacy-promote-9999")
	legacyRec, err := store.CreateService(ctx, legacy, storagecontract.CredentialMutation{
		Present: true,
		Secret:  legacySecret,
	})
	if err != nil {
		t.Fatalf("CreateService legacy: %v", err)
	}
	promotedSvc := legacyRec.Service
	promotedSvc.HTTP.KeyStrategy = contract.KeyStrategySticky
	promotedSvc.HTTP.Keys = []contract.ServiceKey{
		{ID: "key_original", Label: "Original", Enabled: true},
		{ID: "key_second", Label: "Second", Enabled: true},
	}
	promotedRec, err := store.UpdateService(ctx, promotedSvc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_original", PromoteSingleKey: true},
			{KeyID: "key_second", Secret: []byte("keyval-second-8888")},
		},
	}, legacyRec.ETag)
	if err != nil {
		t.Fatalf("UpdateService promote: %v", err)
	}
	if promotedRec.Service.HTTP.CredentialRef != "" {
		t.Fatalf("promoted HTTP.CredentialRef = %q, want empty", promotedRec.Service.HTTP.CredentialRef)
	}
	// Old single-key credential must be gone.
	if _, err := store.Get(ctx, secretstore.Ref("local://service/svc_promote_01")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("old single credential still present: %v", err)
	}
	// Promoted key must decrypt to the original secret.
	gotPromoted, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_promote_01", "key_original")))
	if err != nil || string(gotPromoted) != string(legacySecret) {
		t.Fatalf("promoted key secret = %q, %v", gotPromoted, err)
	}
	// Cascade delete removes all service_key_credentials.
	if err := store.DeleteService(ctx, "svc_promote_01", promotedRec.ETag); err != nil {
		t.Fatalf("DeleteService promoted: %v", err)
	}
	if _, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_promote_01", "key_original"))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("deleted service key still present: %v", err)
	}
}

func TestServiceKeyRiskPersistenceAndCacheIsolation(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "astrlink.db"))
	defer store.Close()

	svc := testPooledService("svc_risk_01")
	created, err := store.CreateService(ctx, svc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_alpha", Secret: []byte("keyval-alpha-risk-1")},
			{KeyID: "key_beta", Secret: []byte("keyval-beta-risk-2")},
		},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	risk := contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "API key rejected",
		HTTPStatus: 401,
		ObservedAt: time.Now().UTC(),
	}
	reported, err := store.ReportServiceKeyRisk(ctx, "svc_risk_01", "key_alpha", risk)
	if err != nil {
		t.Fatalf("ReportServiceKeyRisk: %v", err)
	}
	if reported.ETag == created.ETag {
		t.Fatal("ETag did not change after ReportServiceKeyRisk")
	}
	if reported.Service.HTTP.Keys[0].Risk == nil || reported.Service.HTTP.Keys[0].Risk.Code != contract.ServiceKeyRiskCodeInvalidAPIKey {
		t.Fatalf("key_alpha risk = %+v", reported.Service.HTTP.Keys[0].Risk)
	}
	if reported.Service.HTTP.Keys[1].Risk != nil {
		t.Fatalf("key_beta unexpectedly got risk: %+v", reported.Service.HTTP.Keys[1].Risk)
	}

	// Mutating a cached read must not corrupt subsequent reads.
	read1, err := store.GetService(ctx, "svc_risk_01")
	if err != nil {
		t.Fatal(err)
	}
	read1.Service.HTTP.Keys[0].Risk.Message = "mutated"
	read2, err := store.GetService(ctx, "svc_risk_01")
	if err != nil {
		t.Fatal(err)
	}
	if read2.Service.HTTP.Keys[0].Risk.Message != "API key rejected" {
		t.Fatalf("cache mutated: %q", read2.Service.HTTP.Keys[0].Risk.Message)
	}

	// Clear risk.
	cleared, err := store.ClearServiceKeyRisk(ctx, "svc_risk_01", "key_alpha")
	if err != nil {
		t.Fatalf("ClearServiceKeyRisk: %v", err)
	}
	if cleared.Service.HTTP.Keys[0].Risk != nil {
		t.Fatalf("risk not cleared: %+v", cleared.Service.HTTP.Keys[0].Risk)
	}

	// Unknown key returns ErrNotFound.
	if _, err := store.ClearServiceKeyRisk(ctx, "svc_risk_01", "key_unknown"); !errors.Is(err, storagecontract.ErrNotFound) {
		t.Fatalf("unknown key clear err = %v, want ErrNotFound", err)
	}
}

func TestResponseAffinityPersistsKeyID(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "astrlink.db"))
	defer store.Close()

	want := storagecontract.ResponseAffinity{
		ServiceID:        "svc_pool_aff",
		KeyID:            "key_alpha",
		UpstreamModel:    "gpt-4o",
		UpstreamProtocol: contract.ProtocolOpenAIResponses,
		PlanType:         contract.PlanTypeNative,
	}
	if err := store.PutResponseAffinity(ctx, "tok_1", "resp_123", want); err != nil {
		t.Fatalf("PutResponseAffinity: %v", err)
	}
	got, found, err := store.GetResponseAffinity(ctx, "tok_1", "resp_123")
	if err != nil || !found {
		t.Fatalf("GetResponseAffinity found=%v err=%v", found, err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestReportServiceKeyRiskStaleGuardsAndNoOpClear(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "astrlink.db"))
	defer store.Close()

	baseClock := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	now := baseClock
	store.now = func() time.Time { return now }

	svc := testPooledService("svc_stale_01")
	created, err := store.CreateService(ctx, svc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_alpha", Secret: []byte("demo-secret-v1-1111")},
			{KeyID: "key_beta", Secret: []byte("demo-secret-v1-2222")},
		},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	oldRev := created.Service.UpstreamRevision
	attemptBeforeRotate := now.Add(time.Second)

	// Rotate key_alpha at T+5s.
	now = baseClock.Add(5 * time.Second)
	rotatedSvc := created.Service
	rotated, err := store.UpdateService(ctx, rotatedSvc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_alpha", Secret: []byte("demo-secret-v2-3333")},
		},
	}, created.ETag)
	if err != nil {
		t.Fatalf("UpdateService rotate: %v", err)
	}

	risk := contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "stale 401",
		HTTPStatus: 401,
		ObservedAt: now,
	}

	// 1. Stale UpstreamRevision must fail with ErrPrecondition.
	if _, err := store.ReportServiceKeyRisk(ctx, "svc_stale_01", "key_alpha", risk, storagecontract.ServiceKeyRiskCondition{
		UpstreamRevision: oldRev,
	}); !errors.Is(err, storagecontract.ErrPrecondition) {
		t.Fatalf("stale revision err = %v, want ErrPrecondition", err)
	}

	// 2. Even with current revision, AttemptStartedAt older than credential updated_at must fail.
	if _, err := store.ReportServiceKeyRisk(ctx, "svc_stale_01", "key_alpha", risk, storagecontract.ServiceKeyRiskCondition{
		UpstreamRevision: rotated.Service.UpstreamRevision,
		AttemptStartedAt: attemptBeforeRotate,
	}); !errors.Is(err, storagecontract.ErrPrecondition) {
		t.Fatalf("stale attempt timestamp err = %v, want ErrPrecondition", err)
	}

	// 3. No-op ClearServiceKeyRisk when Risk is already nil must NOT bump ETag or config_change_log.
	var logBefore int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM config_change_log`).Scan(&logBefore); err != nil {
		t.Fatal(err)
	}
	now = baseClock.Add(10 * time.Second)
	noopRec, err := store.ClearServiceKeyRisk(ctx, "svc_stale_01", "key_alpha")
	if err != nil {
		t.Fatalf("ClearServiceKeyRisk noop: %v", err)
	}
	if noopRec.ETag != rotated.ETag {
		t.Fatalf("no-op ClearServiceKeyRisk changed ETag: %q vs %q", noopRec.ETag, rotated.ETag)
	}
	var logAfter int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM config_change_log`).Scan(&logAfter); err != nil {
		t.Fatal(err)
	}
	if logAfter != logBefore {
		t.Fatalf("no-op ClearServiceKeyRisk wrote %d spurious config_change_log row(s)", logAfter-logBefore)
	}

	// 4. Report from before manual ClearServiceKeyRisk must be rejected as stale.
	if _, err := store.ReportServiceKeyRisk(ctx, "svc_stale_01", "key_alpha", risk, storagecontract.ServiceKeyRiskCondition{
		UpstreamRevision: rotated.Service.UpstreamRevision,
		AttemptStartedAt: baseClock.Add(8 * time.Second),
	}); !errors.Is(err, storagecontract.ErrPrecondition) {
		t.Fatalf("report older than manual clear err = %v, want ErrPrecondition", err)
	}

	// 5. Fresh report after both rotation and clear succeeds.
	if reported, err := store.ReportServiceKeyRisk(ctx, "svc_stale_01", "key_alpha", risk, storagecontract.ServiceKeyRiskCondition{
		UpstreamRevision: rotated.Service.UpstreamRevision,
		AttemptStartedAt: baseClock.Add(11 * time.Second),
	}); err != nil || reported.Service.HTTP.Keys[0].Risk == nil {
		t.Fatalf("fresh report failed: rec=%+v err=%v", reported, err)
	}
}

func TestUpdateServicePoolExitCleansKeyCredentialsWithoutKeysPresent(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "astrlink.db"))
	defer store.Close()

	svc := testPooledService("svc_exit_pool")
	created, err := store.CreateService(ctx, svc, storagecontract.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storagecontract.ServiceKeyCredentialMutation{
			{KeyID: "key_alpha", Secret: []byte("demo-exit-alpha-1111")},
			{KeyID: "key_beta", Secret: []byte("demo-exit-beta-2222")},
		},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	// Exit pool mode without setting KeysPresent explicitly.
	exited := created.Service
	exited.HTTP.Keys = nil
	exited.HTTP.KeyStrategy = ""
	if _, err := store.UpdateService(ctx, exited, storagecontract.CredentialMutation{
		Present: true,
		Secret:  []byte("demo-single-key-9999"),
	}, created.ETag); err != nil {
		t.Fatalf("UpdateService exit pool: %v", err)
	}

	for _, keyID := range []string{"key_alpha", "key_beta"} {
		if _, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_exit_pool", keyID))); !errors.Is(err, secretstore.ErrNotFound) {
			t.Fatalf("orphaned key %s survived pool exit: err=%v", keyID, err)
		}
	}
	if single, err := store.Get(ctx, secretstore.Ref("local://service/svc_exit_pool")); err != nil || string(single) != "demo-single-key-9999" {
		t.Fatalf("single credential = %q, %v", single, err)
	}
}
