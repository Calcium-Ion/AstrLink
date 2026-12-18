package sync

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func createMultiKeySyncService(t *testing.T, store storage.ServiceStore, id contract.ServiceID) storage.ServiceRecord {
	t.Helper()
	service := contract.Service{
		ID:      id,
		Name:    "Synced Pool",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     "https://api.example.com",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: contract.KeyStrategySticky,
			Keys: []contract.ServiceKey{
				{ID: "key_first", Label: "First", Enabled: true},
				{ID: "key_second", Label: "Second", Enabled: true},
			},
		},
	}
	rec, err := store.CreateService(context.Background(), service, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_first", Secret: []byte("sync-secret-first-001")},
			{KeyID: "key_second", Secret: []byte("sync-secret-second-002")},
		},
	})
	if err != nil {
		t.Fatalf("CreateService multi-key: %v", err)
	}
	return rec
}

func TestSyncMultiKeyPoolRoundTripAndDeviceLocalRisk(t *testing.T) {
	ctx := context.Background()
	pair := newPair(t)
	passphrase := []byte("correct horse battery")
	pair.configure(pair.first, passphrase)
	pair.configure(pair.second, passphrase)

	id := serviceID("mk")
	createMultiKeySyncService(t, pair.first.store, id)

	// Mark device-local risk on key_first on device 1.
	if _, err := pair.first.store.ReportServiceKeyRisk(ctx, id, "key_first", contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "rejected locally",
		HTTPStatus: 401,
		ObservedAt: pair.first.clock,
	}); err != nil {
		t.Fatalf("ReportServiceKeyRisk: %v", err)
	}

	pair.sync(pair.first)
	pair.sync(pair.second)

	got, err := pair.second.store.GetService(ctx, id)
	if err != nil {
		t.Fatalf("device 2 missing synced multi-key service: %v", err)
	}
	if got.Service.HTTP == nil || got.Service.HTTP.KeyStrategy != contract.KeyStrategySticky || len(got.Service.HTTP.Keys) != 2 {
		t.Fatalf("device 2 HTTP = %+v", got.Service.HTTP)
	}
	if got.Service.HTTP.CredentialRef != "" {
		t.Fatalf("device 2 single credential_ref = %q, want empty", got.Service.HTTP.CredentialRef)
	}
	// Device-local risk from device 1 must NOT arrive on device 2.
	if got.Service.HTTP.Keys[0].Risk != nil {
		t.Fatalf("device-local risk leaked to device 2: %+v", got.Service.HTTP.Keys[0].Risk)
	}
	// Both keys must have locally bound CredentialRef and decrypt cleanly.
	for idx, want := range []struct {
		keyID, secret string
	}{
		{"key_first", "sync-secret-first-001"},
		{"key_second", "sync-secret-second-002"},
	} {
		wantRef := contract.ServiceKeyCredentialRef(id, want.keyID)
		if got.Service.HTTP.Keys[idx].CredentialRef != wantRef {
			t.Fatalf("key[%d].CredentialRef = %q, want %q", idx, got.Service.HTTP.Keys[idx].CredentialRef, wantRef)
		}
		secret, err := pair.second.store.Get(ctx, secretstore.Ref(wantRef))
		if err != nil || string(secret) != want.secret {
			t.Fatalf("device 2 secret[%s] = %q, %v", want.keyID, secret, err)
		}
	}

	// Device 2 removes key_second and renames the service.
	pair.second.clock = pair.second.clock.Add(time.Minute)
	edited := got.Service
	edited.Name = "Synced Pool Updated"
	edited.HTTP.Keys = []contract.ServiceKey{edited.HTTP.Keys[0]}
	if _, err := pair.second.store.UpdateService(ctx, edited, storage.CredentialMutation{KeysPresent: true}, got.ETag); err != nil {
		t.Fatalf("device 2 UpdateService: %v", err)
	}

	pair.sync(pair.second)
	pair.sync(pair.first)

	afterFirst, err := pair.first.store.GetService(ctx, id)
	if err != nil {
		t.Fatalf("device 1 GetService: %v", err)
	}
	if afterFirst.Service.Name != "Synced Pool Updated" || len(afterFirst.Service.HTTP.Keys) != 1 {
		t.Fatalf("device 1 after pull = %+v", afterFirst.Service)
	}
	// Device 1's local risk on key_first must survive the remote config edit!
	if afterFirst.Service.HTTP.Keys[0].Risk == nil || afterFirst.Service.HTTP.Keys[0].Risk.Code != contract.ServiceKeyRiskCodeInvalidAPIKey {
		t.Fatalf("device 1 local risk lost on sync: %+v", afterFirst.Service.HTTP.Keys[0].Risk)
	}
	// Removed key_second credential must be gone from device 1.
	if _, err := pair.first.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(id, "key_second"))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("removed key_second credential survived on device 1: err=%v", err)
	}
}

func TestSyncMultiKeyNarrowScopeWithoutCredentials(t *testing.T) {
	ctx := context.Background()
	pair := newPair(t)
	passphrase := []byte("correct horse battery")
	pair.configure(pair.first, passphrase)

	id := serviceID("mn")
	createMultiKeySyncService(t, pair.first.store, id)
	pair.sync(pair.first)

	// Device 2 syncs services but NOT credentials.
	cfg := pair.syncConfig()
	cfg.Scope.Credentials = false
	if err := pair.second.engine.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := pair.second.engine.SetPassphrase(ctx, passphrase); err != nil {
		t.Fatal(err)
	}
	pair.sync(pair.second)

	got, err := pair.second.store.GetService(ctx, id)
	if err != nil {
		t.Fatalf("device 2 missing service: %v", err)
	}
	if len(got.Service.HTTP.Keys) != 2 {
		t.Fatalf("device 2 keys = %d, want 2", len(got.Service.HTTP.Keys))
	}
	for _, key := range got.Service.HTTP.Keys {
		if key.CredentialRef != "" {
			t.Fatalf("device 2 without credentials bound ref %q", key.CredentialRef)
		}
	}
	// Round-tripping back on device 1 must keep its key credentials intact.
	pair.sync(pair.first)
	if secret, err := pair.first.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(id, "key_first"))); err != nil || string(secret) != "sync-secret-first-001" {
		t.Fatalf("device 1 key_first lost after narrow-scope round trip: %q, %v", secret, err)
	}
}

func TestPruneOrphansDropsOrphanServiceKeyCredentials(t *testing.T) {
	svcDoc, err := json.Marshal(contract.Service{
		ID:      "svc_keep",
		Name:    "Keep",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL: "https://api.example.com",
			Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			Keys: []contract.ServiceKey{
				{ID: "key_alive", Enabled: true},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := NewDocument("dev1", 1, time.Now().UTC())
	doc.Put(KindService, "svc_keep", Entity{Document: svcDoc})
	doc.Put(KindServiceKeyCredential, "svc_keep/key_alive", Entity{Secret: encodeSecret([]byte("alive"))})
	doc.Put(KindServiceKeyCredential, "svc_keep/key_deleted", Entity{Secret: encodeSecret([]byte("deleted"))})
	doc.Put(KindServiceKeyCredential, "svc_gone/key_any", Entity{Secret: encodeSecret([]byte("gone"))})

	pruneOrphans(&doc)

	if _, ok := doc.Get(KindServiceKeyCredential, "svc_keep/key_alive"); !ok {
		t.Fatal("live key credential was erroneously pruned")
	}
	if _, ok := doc.Get(KindServiceKeyCredential, "svc_keep/key_deleted"); ok {
		t.Fatal("removed key credential was not pruned")
	}
	if _, ok := doc.Get(KindServiceKeyCredential, "svc_gone/key_any"); ok {
		t.Fatal("credential of deleted service was not pruned")
	}
}

func TestSyncRemoteKeyRotationClearsLocalRiskAndUpgradesToV3(t *testing.T) {
	ctx := context.Background()
	pair := newPair(t)
	passphrase := []byte("correct horse battery")
	pair.configure(pair.first, passphrase)
	pair.configure(pair.second, passphrase)

	// Wire a live resolver on device 1 so we verify in-memory suspension is cleared too.
	resolver1, err := endpoint.NewStoreResolver(pair.first.store)
	if err != nil {
		t.Fatal(err)
	}
	pair.first.engine.SetOnServiceKeyChanged(resolver1.ReleaseKeyRateLimits)

	id := serviceID("kr")
	createMultiKeySyncService(t, pair.first.store, id)
	pair.sync(pair.first)

	// Remote package MUST upgrade to version 3 when KindServiceKeyCredential is present.
	doc, _, _ := remotePackage(t, pair.first)
	if doc.Version != 3 {
		t.Fatalf("multi-key sync package version = %d, want 3", doc.Version)
	}

	pair.sync(pair.second)

	// Device 1 suspends key_first both persistently and in memory.
	if _, err := pair.first.store.ReportServiceKeyRisk(ctx, id, "key_first", contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "bad key on device 1",
		HTTPStatus: 401,
		ObservedAt: pair.first.clock,
	}); err != nil {
		t.Fatalf("ReportServiceKeyRisk: %v", err)
	}
	resolver1.MarkKeySuspended(id, "key_first")

	// Confirm device 1 currently skips key_first.
	candidatesBefore, err := resolver1.ResolveCandidates(ctx, endpoint.ResolveRequest{
		Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o",
	})
	if err != nil || len(candidatesBefore) != 1 || candidatesBefore[0].KeyID != "key_second" {
		t.Fatalf("expected only key_second before rotation, got %+v err=%v", candidatesBefore, err)
	}

	// Device 2 rotates key_first's secret and syncs.
	pair.second.clock = pair.second.clock.Add(time.Minute)
	rec2, err := pair.second.store.GetService(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	rotatedSecret := "rotated-sync-val-999"
	if _, err := pair.second.store.UpdateService(ctx, rec2.Service, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_first", Secret: []byte(rotatedSecret)},
		},
	}, rec2.ETag); err != nil {
		t.Fatalf("device 2 rotate key_first: %v", err)
	}
	pair.sync(pair.second)

	// Device 1 pulls the rotated secret -> persisted risk AND in-memory suspension must clear!
	pair.sync(pair.first)

	after1, err := pair.first.store.GetService(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after1.Service.HTTP.Keys[0].Risk != nil {
		t.Fatalf("device 1 stale risk survived remote key rotation: %+v", after1.Service.HTTP.Keys[0].Risk)
	}
	gotSecret, err := pair.first.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(id, "key_first")))
	if err != nil || string(gotSecret) != rotatedSecret {
		t.Fatalf("device 1 secret = %q, %v", gotSecret, err)
	}
	candidatesAfter, err := resolver1.ResolveCandidates(ctx, endpoint.ResolveRequest{
		Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o",
	})
	if err != nil || len(candidatesAfter) != 2 {
		t.Fatalf("device 1 resolver did not restore key_first after sync rotation: got %+v err=%v", candidatesAfter, err)
	}
}
