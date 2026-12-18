package controlapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/servicemodel"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/storage/sqlite"
)

type stubKeyServiceTester struct {
	lastService contract.Service
	lastInput   contract.ServiceTestRequest
}

func (tester *stubKeyServiceTester) Test(_ context.Context, service contract.Service, input contract.ServiceTestRequest) contract.ServiceTestResult {
	tester.lastService = service
	tester.lastInput = input
	return contract.ServiceTestResult{
		ServiceID:  service.ID,
		KeyID:      input.KeyID,
		Protocol:   input.Protocol,
		Model:      input.Model,
		Stream:     input.Stream,
		OK:         true,
		StatusCode: http.StatusOK,
		Output:     "OK",
	}
}

func TestControlAPIMultiKeyLifecycleDetailTestAndClearRisk(t *testing.T) {
	ctx := context.Background()
	store, handler := newServiceHandler(t, "svc_pool_api")
	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatal(err)
	}
	tester := &stubKeyServiceTester{}
	handler.rateLimits = resolver
	handler.serviceTester = tester

	// 1. Create a multi-key HTTP service directly.
	keyAlpha := "tok-" + "pool-alpha-1111"
	keyBeta := "tok-" + "pool-beta-2222"
	keyRotated := "tok-" + "pool-rotated-3333"
	keyThird := "tok-" + "pool-third-4444"

	createBody := `{
		"name": "OpenAI Pool",
		"kind": "openai",
		"models": ["gpt-4o"],
		"capabilities": [{"protocol": "openai.chat", "mode": "native", "streaming": true}],
		"http": {
			"base_url": "https://api.example.com",
			"auth": {"scheme": "bearer"},
			"key_strategy": "round_robin",
			"keys": [
				{"label": "Primary", "enabled": true, "secret": "` + keyAlpha + `"},
				{"label": "Backup", "enabled": true, "secret": "` + keyBeta + `"}
			]
		}
	}`
	created := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath, "application/json", createBody, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), "pool-alpha") || strings.Contains(created.Body.String(), "pool-beta") {
		t.Fatalf("raw key leaked in create response: %s", created.Body.String())
	}

	type keyDetailJSON struct {
		ID             string                   `json:"id"`
		Label          string                   `json:"label"`
		Enabled        bool                     `json:"enabled"`
		CredentialRef  string                   `json:"credential_ref"`
		CredentialHint string                   `json:"credential_hint"`
		CooldownUntil  *time.Time               `json:"cooldown_until"`
		Risk           *contract.ServiceKeyRisk `json:"risk"`
	}
	type svcDetailJSON struct {
		ID   contract.ServiceID `json:"id"`
		HTTP struct {
			CredentialRef string                       `json:"credential_ref"`
			KeyStrategy   contract.KeyRotationStrategy `json:"key_strategy"`
			Keys          []keyDetailJSON              `json:"keys"`
		} `json:"http"`
	}

	var detail svcDetailJSON
	if err := json.Unmarshal(created.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.HTTP.KeyStrategy != contract.KeyStrategyRoundRobin || len(detail.HTTP.Keys) != 2 {
		t.Fatalf("unexpected create detail: %+v", detail)
	}
	key1ID, key2ID := detail.HTTP.Keys[0].ID, detail.HTTP.Keys[1].ID
	if !strings.HasPrefix(key1ID, "key_") || detail.HTTP.Keys[0].CredentialHint != "…1111" || detail.HTTP.Keys[1].CredentialHint != "…2222" {
		t.Fatalf("unexpected key hints/ids: %+v", detail.HTTP.Keys)
	}

	// 2. Simulate persisted risk + live cooldown on key1; verify GET detail exposes both.
	if _, err := store.ReportServiceKeyRisk(ctx, detail.ID, key1ID, contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "key rejected",
		HTTPStatus: 401,
		ObservedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	resolver.RecordRateLimit(endpoint.Resolved{
		Service:          contract.Service{ID: detail.ID},
		KeyID:            key1ID,
		UpstreamProtocol: contract.ProtocolOpenAIChat,
		UpstreamModel:    "gpt-4o",
	}, 2*time.Minute)

	got := serviceRequestForTest(t, handler, http.MethodGet, ServicesPath+"/"+string(detail.ID), "", "", "")
	if got.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", got.Code, got.Body.String())
	}
	var gotDetail svcDetailJSON
	if err := json.Unmarshal(got.Body.Bytes(), &gotDetail); err != nil {
		t.Fatal(err)
	}
	if gotDetail.HTTP.Keys[0].Risk == nil || gotDetail.HTTP.Keys[0].Risk.Code != contract.ServiceKeyRiskCodeInvalidAPIKey {
		t.Fatalf("missing persisted risk in detail: %+v", gotDetail.HTTP.Keys[0])
	}
	if gotDetail.HTTP.Keys[0].CooldownUntil == nil {
		t.Fatalf("missing live cooldown_until in detail: %+v", gotDetail.HTTP.Keys[0])
	}
	if gotDetail.HTTP.Keys[1].CooldownUntil != nil {
		t.Fatalf("key2 unexpectedly has cooldown: %+v", gotDetail.HTTP.Keys[1])
	}

	// 3. POST /services/{id}/keys/{key_id}/clear-risk clears BOTH persisted risk AND live cooldown.
	cleared := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath+"/"+string(detail.ID)+"/keys/"+key1ID+"/clear-risk", "", "", "")
	if cleared.Code != http.StatusOK || cleared.Header().Get("ETag") == "" {
		t.Fatalf("clear-risk status=%d body=%s", cleared.Code, cleared.Body.String())
	}
	var clearedDetail svcDetailJSON
	if err := json.Unmarshal(cleared.Body.Bytes(), &clearedDetail); err != nil {
		t.Fatal(err)
	}
	if clearedDetail.HTTP.Keys[0].Risk != nil || clearedDetail.HTTP.Keys[0].CooldownUntil != nil {
		t.Fatalf("risk/cooldown not cleared: %+v", clearedDetail.HTTP.Keys[0])
	}
	if cooldowns := resolver.ServiceKeyCooldowns(detail.ID); len(cooldowns) != 0 {
		t.Fatalf("resolver cooldowns still present: %+v", cooldowns)
	}

	// 4. POST /services/{id}/test with key_id passes key_id through to ServiceTester.
	testResp := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath+"/"+string(detail.ID)+"/test",
		"application/json", `{"protocol":"openai.chat","model":"gpt-4o","stream":false,"key_id":"`+key2ID+`"}`, "")
	if testResp.Code != http.StatusOK {
		t.Fatalf("test status=%d body=%s", testResp.Code, testResp.Body.String())
	}
	if tester.lastInput.KeyID != key2ID {
		t.Fatalf("tester got key_id=%q, want %q", tester.lastInput.KeyID, key2ID)
	}
	// Invalid key_id is rejected with 422.
	badTest := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath+"/"+string(detail.ID)+"/test",
		"application/json", `{"protocol":"openai.chat","model":"gpt-4o","stream":false,"key_id":"key_nonexistent"}`, "")
	if badTest.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad key test status=%d, want 422", badTest.Code)
	}

	// 5. PATCH rotates key1 value (clears risk/cooldown), adds key3, removes omitted key2.
	riskRec, err := store.ReportServiceKeyRisk(ctx, detail.ID, key1ID, contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodePaymentRequired,
		ObservedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	patchBody := `{
		"http": {
			"key_strategy": "sticky",
			"keys": [
				{"id": "` + key1ID + `", "label": "Primary Rotated", "enabled": true, "secret": "` + keyRotated + `"},
				{"label": "Third", "enabled": false, "secret": "` + keyThird + `"}
			]
		}
	}`
	patched := serviceRequestForTest(t, handler, http.MethodPatch, ServicesPath+"/"+string(detail.ID), "application/merge-patch+json", patchBody, riskRec.ETag)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", patched.Code, patched.Body.String())
	}
	var patchedDetail svcDetailJSON
	if err := json.Unmarshal(patched.Body.Bytes(), &patchedDetail); err != nil {
		t.Fatal(err)
	}
	if patchedDetail.HTTP.KeyStrategy != contract.KeyStrategySticky || len(patchedDetail.HTTP.Keys) != 2 {
		t.Fatalf("patched detail = %+v", patchedDetail)
	}
	if patchedDetail.HTTP.Keys[0].Risk != nil || patchedDetail.HTTP.Keys[0].CredentialHint != "…3333" {
		t.Fatalf("rotated key1 = %+v", patchedDetail.HTTP.Keys[0])
	}
	if patchedDetail.HTTP.Keys[1].Enabled || patchedDetail.HTTP.Keys[1].CredentialHint != "…4444" {
		t.Fatalf("added key3 = %+v", patchedDetail.HTTP.Keys[1])
	}
	// Omitted key2 credential must have been deleted from store.
	if _, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(detail.ID, key2ID))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("omitted key2 credential survived: %v", err)
	}
}

func TestControlAPIPromoteSingleKeyToMultiKeyAtomically(t *testing.T) {
	ctx := context.Background()
	store, handler := newServiceHandler(t, "svc_promote_api")

	legacyKey := "tok-" + "legacy-single-7777"
	extraKey := "tok-" + "added-pool-8888"

	createBody := `{
		"name": "Legacy Single",
		"kind": "openai",
		"models": ["gpt-4o"],
		"capabilities": [{"protocol": "openai.chat", "mode": "native", "streaming": true}],
		"http": {
			"base_url": "https://api.example.com",
			"auth": {"scheme": "bearer"},
			"credential": {"secret": "` + legacyKey + `"}
		}
	}`
	created := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath, "application/json", createBody, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create legacy status=%d body=%s", created.Code, created.Body.String())
	}
	etag := created.Header().Get("ETag")

	// Promote single key -> multi-key using keep_single_credential: true.
	patchBody := `{
		"http": {
			"key_strategy": "priority",
			"keys": [
				{"label": "Existing Key", "enabled": true, "keep_single_credential": true},
				{"label": "New Key", "enabled": true, "secret": "` + extraKey + `"}
			]
		}
	}`
	promoted := serviceRequestForTest(t, handler, http.MethodPatch, ServicesPath+"/svc_promote_api", "application/merge-patch+json", patchBody, etag)
	if promoted.Code != http.StatusOK {
		t.Fatalf("promote status=%d body=%s", promoted.Code, promoted.Body.String())
	}
	var body struct {
		HTTP struct {
			CredentialRef string `json:"credential_ref"`
			Keys          []struct {
				ID             string `json:"id"`
				CredentialHint string `json:"credential_hint"`
			} `json:"keys"`
		} `json:"http"`
	}
	if err := json.Unmarshal(promoted.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.HTTP.CredentialRef != "" || len(body.HTTP.Keys) != 2 {
		t.Fatalf("promoted body = %+v", body)
	}
	if body.HTTP.Keys[0].CredentialHint != "…7777" || body.HTTP.Keys[1].CredentialHint != "…8888" {
		t.Fatalf("promoted hints = %+v", body.HTTP.Keys)
	}
	// Verify legacy single-key row is gone and promoted key decrypts to original value.
	if _, err := store.Get(ctx, secretstore.Ref("local://service/svc_promote_api")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("old single credential still present: %v", err)
	}
	got, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef("svc_promote_api", body.HTTP.Keys[0].ID)))
	if err != nil || string(got) != legacyKey {
		t.Fatalf("promoted value = %q, %v", got, err)
	}
}

func TestControlAPIListServicesEnrichesMultiKeyByRole(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "astrlink.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewWithDependencies(contract.VersionResponse{CoreVersion: "test", ControlAPIVersion: "v1", ProtocolContractVersion: "v1"}, Dependencies{
		ServiceStore:  store,
		RateLimits:    resolver,
		ControlToken:  testControlToken,
		ObserverToken: testObserverToken,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create one multi-key service and one single-key service.
	pooled := contract.Service{
		ID:      "svc_list_pool",
		Name:    "Pooled Service",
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
				{ID: "key_list_01", Label: "Key One", Enabled: true},
				{ID: "key_list_02", Label: "Key Two", Enabled: true},
			},
		},
	}
	if _, err := store.CreateService(ctx, pooled, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_list_01", Secret: []byte("demo-list-key-1111")},
			{KeyID: "key_list_02", Secret: []byte("demo-list-key-2222")},
		},
	}); err != nil {
		t.Fatal(err)
	}
	single := contract.Service{
		ID:      "svc_list_single",
		Name:    "Single Service",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL: "https://single.example.com",
			Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
		},
	}
	if _, err := store.CreateService(ctx, single, storage.CredentialMutation{
		Present: true,
		Secret:  []byte("demo-single-key-9999"),
	}); err != nil {
		t.Fatal(err)
	}

	// Add live cooldown on key_list_01 and persisted risk on key_list_02.
	resolver.RecordRateLimit(endpoint.Resolved{
		Service:          contract.Service{ID: "svc_list_pool"},
		KeyID:            "key_list_01",
		UpstreamProtocol: contract.ProtocolOpenAIChat,
		UpstreamModel:    "gpt-4o",
	}, 2*time.Minute)
	if _, err := store.ReportServiceKeyRisk(ctx, "svc_list_pool", "key_list_02", contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "rejected",
		HTTPStatus: 401,
		ObservedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	type listItem struct {
		ID   string `json:"id"`
		HTTP *struct {
			CredentialHint string `json:"credential_hint"`
			Keys           []struct {
				ID             string                   `json:"id"`
				CredentialHint string                   `json:"credential_hint"`
				CooldownUntil  *time.Time               `json:"cooldown_until"`
				Risk           *contract.ServiceKeyRisk `json:"risk"`
			} `json:"keys"`
		} `json:"http"`
	}
	fetchList := func(token string) []listItem {
		req := httptest.NewRequest(http.MethodGet, ServicesPath, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("listServices status=%d body=%s", rec.Code, rec.Body.String())
		}
		var page struct {
			Items []listItem `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items
	}

	// Operator gets credential_hint + cooldown_until + risk on pooled keys, and NO credential_hint on single-key service.
	opItems := fetchList(testControlToken)
	for _, item := range opItems {
		if item.ID == "svc_list_single" {
			if item.HTTP.CredentialHint != "" {
				t.Fatalf("operator listServices unexpectedly emitted credential_hint on single-key service: %q", item.HTTP.CredentialHint)
			}
		}
		if item.ID == "svc_list_pool" {
			if len(item.HTTP.Keys) != 2 {
				t.Fatalf("operator pooled keys = %d, want 2", len(item.HTTP.Keys))
			}
			if item.HTTP.Keys[0].CredentialHint != "…1111" || item.HTTP.Keys[0].CooldownUntil == nil {
				t.Fatalf("operator key 0 = %+v", item.HTTP.Keys[0])
			}
			if item.HTTP.Keys[1].CredentialHint != "…2222" || item.HTTP.Keys[1].Risk == nil {
				t.Fatalf("operator key 1 = %+v", item.HTTP.Keys[1])
			}
		}
	}

	// Observer gets cooldown_until + risk on pooled keys, and NEVER credential_hint.
	obsItems := fetchList(testObserverToken)
	for _, item := range obsItems {
		if item.ID == "svc_list_pool" {
			if len(item.HTTP.Keys) != 2 {
				t.Fatalf("observer pooled keys = %d, want 2", len(item.HTTP.Keys))
			}
			if item.HTTP.Keys[0].CredentialHint != "" || item.HTTP.Keys[0].CooldownUntil == nil {
				t.Fatalf("observer key 0 = %+v", item.HTTP.Keys[0])
			}
			if item.HTTP.Keys[1].CredentialHint != "" || item.HTTP.Keys[1].Risk == nil {
				t.Fatalf("observer key 1 = %+v", item.HTTP.Keys[1])
			}
		}
	}
}

func TestControlAPIDraftModelProbeMultiKey(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var seenAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		auth := request.Header.Get("Authorization")
		mu.Lock()
		seenAuth = append(seenAuth, auth)
		mu.Unlock()
		if auth == "Bearer draft-bad-key-1111" {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4.1"}]}`))
	}))
	defer upstream.Close()

	store, handler := newServiceHandler(t, "svc_draft_probe")
	handler.serviceModels = servicemodel.New(store, nil, upstream.Client())

	// 1. New multi-key draft probe with inline secrets (disabled key skipped, bad key 401 -> falls back to good key).
	newDraftBody := `{
		"kind": "openai",
		"protocol": "openai.models",
		"http": {
			"base_url": "` + upstream.URL + `",
			"auth": {"scheme": "bearer"},
			"key_strategy": "priority",
			"keys": [
				{"label": "Disabled", "enabled": false, "secret": "draft-disabled-0000"},
				{"label": "Bad", "enabled": true, "secret": "draft-bad-key-1111"},
				{"label": "Good", "enabled": true, "secret": "draft-good-key-2222"}
			]
		}
	}`
	rec := serviceRequestForTest(t, handler, http.MethodPost, ServiceModelProbesPath, "application/json", newDraftBody, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("new multi-key draft probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(seenAuth) != 2 || seenAuth[0] != "Bearer draft-bad-key-1111" || seenAuth[1] != "Bearer draft-good-key-2222" {
		t.Fatalf("new draft probe auth attempts = %v", seenAuth)
	}

	// 2. Save a multi-key service, then probe an edited draft with rotated inline secret & stored fallback.
	svc := contract.Service{
		ID:      "svc_draft_saved",
		Name:    "Saved Pool",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIModels, Mode: contract.CapabilityModeNative},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     upstream.URL,
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: contract.KeyStrategyRoundRobin,
			Keys: []contract.ServiceKey{
				{ID: "key_saved_01", Label: "Saved 1", Enabled: true},
				{ID: "key_saved_02", Label: "Saved 2", Enabled: true},
			},
		},
	}
	if _, err := store.CreateService(ctx, svc, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_saved_01", Secret: []byte("draft-bad-key-1111")},
			{KeyID: "key_saved_02", Secret: []byte("draft-saved-good-3333")},
		},
	}); err != nil {
		t.Fatal(err)
	}

	seenAuth = nil
	editedDraftBody := `{
		"service_id": "svc_draft_saved",
		"kind": "openai",
		"protocol": "openai.models",
		"http": {
			"base_url": "` + upstream.URL + `",
			"auth": {"scheme": "bearer"},
			"keys": [
				{"id": "key_saved_01", "enabled": true, "secret": "draft-rotated-4444"},
				{"id": "key_saved_02", "enabled": true}
			]
		}
	}`
	rec2 := serviceRequestForTest(t, handler, http.MethodPost, ServiceModelProbesPath, "application/json", editedDraftBody, "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("edited draft probe status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if len(seenAuth) != 1 || seenAuth[0] != "Bearer draft-rotated-4444" {
		t.Fatalf("edited draft probe auth attempts = %v", seenAuth)
	}

	// 3. Draft switching auth.scheme to "none" on a saved multi-key service must succeed cleanly.
	seenAuth = nil
	noneAuthDraftBody := `{
		"service_id": "svc_draft_saved",
		"kind": "openai",
		"protocol": "openai.models",
		"http": {
			"base_url": "` + upstream.URL + `",
			"auth": {"scheme": "none"}
		}
	}`
	rec3 := serviceRequestForTest(t, handler, http.MethodPost, ServiceModelProbesPath, "application/json", noneAuthDraftBody, "")
	if rec3.Code != http.StatusOK {
		t.Fatalf("auth=none draft probe status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if len(seenAuth) != 1 || seenAuth[0] != "" {
		t.Fatalf("auth=none draft probe sent unexpected Authorization: %v", seenAuth)
	}
}

func TestControlAPIPoolExitResetsKeyStrategyAndDeleteReleasesMemory(t *testing.T) {
	ctx := context.Background()
	store, handler := newServiceHandler(t, "svc_cleanup_api")
	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatal(err)
	}
	handler.rateLimits = resolver

	createBody := `{
		"name": "Pool Cleanup",
		"kind": "openai",
		"models": ["gpt-4o"],
		"capabilities": [{"protocol": "openai.chat", "mode": "native", "streaming": true}],
		"http": {
			"base_url": "https://api.example.com",
			"auth": {"scheme": "bearer"},
			"key_strategy": "sticky",
			"keys": [
				{"label": "Primary", "enabled": true, "secret": "demo-cleanup-1111"}
			]
		}
	}`
	created := serviceRequestForTest(t, handler, http.MethodPost, ServicesPath, "application/json", createBody, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	var createdDetail struct {
		ID   contract.ServiceID `json:"id"`
		HTTP struct {
			Keys []struct {
				ID string `json:"id"`
			} `json:"keys"`
		} `json:"http"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdDetail); err != nil {
		t.Fatal(err)
	}
	keyID := createdDetail.HTTP.Keys[0].ID

	// Exit pool mode by setting a single credential without keys -> key_strategy must reset to "".
	exitPatch := `{
		"http": {
			"credential": {"secret": "demo-single-replacement-2222"}
		}
	}`
	exited := serviceRequestForTest(t, handler, http.MethodPatch, ServicesPath+"/"+string(createdDetail.ID),
		"application/merge-patch+json", exitPatch, created.Header().Get("ETag"))
	if exited.Code != http.StatusOK {
		t.Fatalf("exit pool patch status=%d body=%s", exited.Code, exited.Body.String())
	}
	storedAfterExit, err := store.GetService(ctx, createdDetail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedAfterExit.Service.HTTP.KeyStrategy != "" || len(storedAfterExit.Service.HTTP.Keys) != 0 {
		t.Fatalf("stale key_strategy/keys after pool exit: %+v", storedAfterExit.Service.HTTP)
	}
	if _, err := store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(createdDetail.ID, keyID))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("pool key credential survived exit: %v", err)
	}

	// Re-enter pool mode briefly, add a live cooldown, and DELETE service -> live cooldown must be released.
	resolver.RecordRateLimit(endpoint.Resolved{
		Service:          contract.Service{ID: createdDetail.ID},
		KeyID:            "key_temp",
		UpstreamProtocol: contract.ProtocolOpenAIChat,
		UpstreamModel:    "gpt-4o",
	}, 5*time.Minute)
	if len(resolver.ServiceKeyCooldowns(createdDetail.ID)) != 1 {
		t.Fatal("expected active cooldown before delete")
	}
	deleted := serviceRequestForTest(t, handler, http.MethodDelete, ServicesPath+"/"+string(createdDetail.ID), "", "", exited.Header().Get("ETag"))
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", deleted.Code, deleted.Body.String())
	}
	if cooldowns := resolver.ServiceKeyCooldowns(createdDetail.ID); len(cooldowns) != 0 {
		t.Fatalf("deleted service leaked cooldowns in memory: %+v", cooldowns)
	}
}
