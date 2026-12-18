package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/storage/sqlite"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

func TestClassifyServiceKeyRisk(t *testing.T) {
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	secret := []byte("sk-" + "live-abcdef1234567890")

	cases := []struct {
		name       string
		status     int
		header     http.Header
		retryAfter time.Duration
		body       string
		wantCode   string
	}{
		{
			name:     "401 unauthorized suspends with invalid_api_key and scrubs secret",
			status:   http.StatusUnauthorized,
			body:     `{"error":{"message":"Incorrect API key provided: ` + string(secret) + `","code":"invalid_api_key"}}`,
			wantCode: contract.ServiceKeyRiskCodeInvalidAPIKey,
		},
		{
			name:     "402 payment required suspends with payment_required",
			status:   http.StatusPaymentRequired,
			body:     `{"error":{"message":"Payment required"}}`,
			wantCode: contract.ServiceKeyRiskCodePaymentRequired,
		},
		{
			name:     "429 insufficient_quota suspends with insufficient_quota",
			status:   http.StatusTooManyRequests,
			body:     `{"error":{"message":"You exceeded your current quota, please check your plan","type":"insufficient_quota","code":"insufficient_quota"}}`,
			wantCode: contract.ServiceKeyRiskCodeInsufficientQuota,
		},
		{
			name:     "429 ordinary rate limit NEVER suspends",
			status:   http.StatusTooManyRequests,
			body:     `{"error":{"message":"Rate limit reached for requests per min","type":"tokens","code":"rate_limit_exceeded"}}`,
			wantCode: "",
		},
		{
			name:   "429 Gemini transient RESOURCE_EXHAUSTED with RetryInfo NEVER suspends",
			status: http.StatusTooManyRequests,
			body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED",` +
				`"message":"You exceeded your current quota, please check your plan and billing details. For more information on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits. Please retry in 42s.",` +
				`"details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"42s"}]}}`,
			wantCode: "",
		},
		{
			name:   "429 Gemini RetryInfo alone NEVER suspends even with quota wording",
			status: http.StatusTooManyRequests,
			body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED",` +
				`"message":"You exceeded your current quota",` +
				`"details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"15s"}]}}`,
			wantCode: "",
		},
		{
			name:       "429 with Retry-After header NEVER suspends",
			status:     http.StatusTooManyRequests,
			header:     http.Header{"Retry-After": {"30"}},
			retryAfter: 30 * time.Second,
			body:       `{"error":{"message":"You exceeded your current quota","code":"insufficient_quota"}}`,
			wantCode:   "",
		},
		{
			name:     "429 mentioning RPM or TPM NEVER suspends",
			status:   http.StatusTooManyRequests,
			body:     `{"error":{"message":"You exceeded your current quota (10 RPM limit). Try again in 12s."}}`,
			wantCode: "",
		},
		{
			name:     "403 model permission NEVER suspends",
			status:   http.StatusForbidden,
			body:     `{"error":{"message":"Your project does not have access to model gpt-5"}}`,
			wantCode: "",
		},
		{
			name:     "403 invalid_api_key suspends",
			status:   http.StatusForbidden,
			body:     `{"error":{"message":"API key not valid","details":[{"reason":"API_KEY_INVALID"}]}}`,
			wantCode: contract.ServiceKeyRiskCodeInvalidAPIKey,
		},
		{
			name:     "403 account_deactivated suspends with auth_forbidden",
			status:   http.StatusForbidden,
			body:     `{"error":{"code":"account_deactivated","message":"This account has been deactivated"}}`,
			wantCode: contract.ServiceKeyRiskCodeAuthForbidden,
		},
		{
			name:     "400 bad request NEVER suspends",
			status:   http.StatusBadRequest,
			body:     `{"error":{"message":"invalid_api_key"}}`,
			wantCode: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			risk := classifyServiceKeyRisk(tc.status, tc.header, []byte(tc.body), now, secret, tc.retryAfter)
			if tc.wantCode == "" {
				if risk != nil {
					t.Fatalf("unexpected suspension: %+v", risk)
				}
				return
			}
			if risk == nil {
				t.Fatalf("expected suspension code %q, got nil", tc.wantCode)
			}
			if risk.Code != tc.wantCode || risk.State != contract.ServiceKeyRiskSuspended {
				t.Fatalf("risk = %+v, want code=%q", risk, tc.wantCode)
			}
			if strings.Contains(risk.Message, "abcdef123456") {
				t.Fatalf("secret leaked in risk message: %q", risk.Message)
			}
		})
	}
}

func openMultiKeyIngressTest(
	t *testing.T,
	strategy contract.KeyRotationStrategy,
	allowFailover bool,
	upstream func(*http.Request) (*http.Response, error),
) (*Handler, *sqlite.Store, *endpoint.StoreResolver, contract.ServiceID) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "astrlink.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	settings := contract.DefaultRoutingSettings()
	settings.AllowUnmatchedFailover = allowFailover
	settings.DefaultFailurePolicy.InitialDelayMS = 10
	settings.DefaultFailurePolicy.MaxDelayMS = 100
	if err := store.UpdateRoutingSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateRoutingSettings: %v", err)
	}

	svcID := contract.ServiceID("svc_pool_ing")
	svc := contract.Service{
		ID:      svcID,
		Name:    "Pool Service",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
			{Protocol: contract.ProtocolOpenAIResponses, Mode: contract.CapabilityModeNative, Streaming: true},
			{Protocol: contract.ProtocolOpenAIModels, Mode: contract.CapabilityModeNative},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     "https://pool.example.com",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: strategy,
			Keys: []contract.ServiceKey{
				{ID: "key_primary", Label: "Primary", Enabled: true},
				{ID: "key_backup", Label: "Backup", Enabled: true},
			},
		},
	}
	if _, err := store.CreateService(ctx, svc, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_primary", Secret: []byte("sk-primary-aaaa1111")},
			{KeyID: "key_backup", Secret: []byte("sk-backup-bbbb2222")},
		},
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatalf("NewStoreResolver: %v", err)
	}
	handler := NewWithDependencies(Dependencies{
		Resolver:       resolver,
		Authorizer:     endpoint.NewSecretAuthorizer(store),
		Forwarder:      transport.New(roundTripFunc(upstream)),
		RequestRecords: store,
		ServiceKeyRisk: store,
	})
	return handler, store, resolver, svcID
}

func TestMultiKeyInPoolFailoverOn429And401AndAttribution(t *testing.T) {
	t.Run("429 cools only key_primary and fails over immediately to key_backup", func(t *testing.T) {
		var mu sync.Mutex
		var seenAuth []string
		var leakedAstrLink bool
		handler, store, resolver, svcID := openMultiKeyIngressTest(t, contract.KeyStrategyPriority, false, func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			auth := req.Header.Get("Authorization")
			seenAuth = append(seenAuth, auth)
			for name := range req.Header {
				if strings.HasPrefix(strings.ToLower(name), "x-astrlink-") {
					leakedAstrLink = true
				}
			}
			mu.Unlock()
			if auth == "Bearer sk-primary-aaaa1111" {
				resp := jsonResponse(http.StatusTooManyRequests, `{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached"}}`)
				resp.Header.Set("Retry-After", "60")
				return resp, nil
			}
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`), nil
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if leakedAstrLink {
			t.Fatal("X-AstrLink-* header leaked upstream")
		}
		if len(seenAuth) != 2 || seenAuth[0] != "Bearer sk-primary-aaaa1111" || seenAuth[1] != "Bearer sk-backup-bbbb2222" {
			t.Fatalf("seenAuth = %v", seenAuth)
		}
		// key_primary is cooled (NOT suspended), key_backup is NOT cooled.
		cooldowns := resolver.ServiceKeyCooldowns(svcID)
		if _, ok := cooldowns["key_primary"]; !ok {
			t.Fatalf("expected key_primary cooldown, got %+v", cooldowns)
		}
		if _, ok := cooldowns["key_backup"]; ok {
			t.Fatalf("key_backup should not be cooled: %+v", cooldowns)
		}
		storedSvc, err := store.GetService(context.Background(), svcID)
		if err != nil {
			t.Fatal(err)
		}
		if storedSvc.Service.HTTP.Keys[0].Risk != nil {
			t.Fatalf("ordinary 429 must not suspend key_primary: %+v", storedSvc.Service.HTTP.Keys[0].Risk)
		}

		// Verify request record attribution shows key_backup on final record and key_primary on child attempt.
		page, err := store.ListRequestRecords(context.Background(), storage.RequestRecordListOptions{Limit: 10})
		if err != nil || len(page.Items) == 0 {
			t.Fatalf("ListRequestRecords: %v, len=%d", err, len(page.Items))
		}
		root := page.Items[0]
		if root.Recovery == nil || root.Recovery.ServiceKeyID != "key_backup" || root.Recovery.ServiceKeyLabel != "Backup" || root.Recovery.ServiceKeyHint != "…2222" {
			t.Fatalf("root recovery attribution = %+v", root.Recovery)
		}
		children, err := store.ListRequestRecordChildren(context.Background(), root.ID)
		if err != nil || len(children) != 1 {
			t.Fatalf("children = %d, err = %v", len(children), err)
		}
		if children[0].Recovery == nil || children[0].Recovery.ServiceKeyID != "key_primary" || children[0].Recovery.ServiceKeyHint != "…1111" || children[0].Recovery.Action != "failover" {
			t.Fatalf("child recovery attribution = %+v", children[0].Recovery)
		}
	})

	t.Run("401 invalid key suspends key_primary persistently and fails over to key_backup", func(t *testing.T) {
		var mu sync.Mutex
		var seenAuth []string
		handler, store, _, svcID := openMultiKeyIngressTest(t, contract.KeyStrategyPriority, false, func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			auth := req.Header.Get("Authorization")
			seenAuth = append(seenAuth, auth)
			mu.Unlock()
			if auth == "Bearer sk-primary-aaaa1111" {
				return jsonResponse(http.StatusUnauthorized, `{"error":{"code":"invalid_api_key","message":"Incorrect API key provided: sk-primary-aaaa1111"}}`), nil
			}
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_2","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`), nil
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if len(seenAuth) != 2 || seenAuth[0] != "Bearer sk-primary-aaaa1111" || seenAuth[1] != "Bearer sk-backup-bbbb2222" {
			t.Fatalf("seenAuth = %v", seenAuth)
		}

		// Wait briefly for async persistence goroutine to commit ServiceKeyRisk.
		deadline := time.Now().Add(2 * time.Second)
		var persisted *contract.ServiceKeyRisk
		for time.Now().Before(deadline) {
			record, err := store.GetService(context.Background(), svcID)
			if err == nil && record.Service.HTTP.Keys[0].Risk != nil {
				persisted = record.Service.HTTP.Keys[0].Risk
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if persisted == nil || persisted.Code != contract.ServiceKeyRiskCodeInvalidAPIKey || persisted.State != contract.ServiceKeyRiskSuspended {
			t.Fatalf("persisted risk = %+v, want suspended invalid_api_key", persisted)
		}
		if strings.Contains(persisted.Message, "aaaa1111") {
			t.Fatalf("raw key leaked into persisted risk: %q", persisted.Message)
		}

		// Subsequent request skips key_primary right away.
		rec2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"second"}]}`))
		req2.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("second status = %d", rec2.Code)
		}
		if len(seenAuth) != 3 || seenAuth[2] != "Bearer sk-backup-bbbb2222" {
			t.Fatalf("expected second request to go straight to backup, seenAuth=%v", seenAuth)
		}
	})
}

func TestMultiKeyResponseAffinityPreservesKey(t *testing.T) {
	var seenAuth []string
	handler, _, _, _ := openMultiKeyIngressTest(t, contract.KeyStrategyRoundRobin, true, func(req *http.Request) (*http.Response, error) {
		auth := req.Header.Get("Authorization")
		seenAuth = append(seenAuth, auth)
		body, _ := io.ReadAll(req.Body)
		if strings.Contains(string(body), "resp_from_primary") {
			return jsonResponse(http.StatusOK, `{"id":"resp_turn2","model":"gpt-4o","output":[]}`), nil
		}
		return jsonResponse(http.StatusOK, `{"id":"resp_from_primary","model":"gpt-4o","output":[]}`), nil
	})

	// Turn 1 uses key_primary (round_robin starts at index 0).
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-4o","input":"hello"}`))
	req1.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d, body = %s", rec1.Code, rec1.Body.String())
	}

	// Turn 2 with previous_response_id MUST stay on key_primary even though round_robin would rotate to key_backup!
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-4o","input":"follow up","previous_response_id":"resp_from_primary"}`))
	req2.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("turn 2 status = %d, body = %s", rec2.Code, rec2.Body.String())
	}
	if len(seenAuth) != 2 || seenAuth[0] != "Bearer sk-primary-aaaa1111" || seenAuth[1] != "Bearer sk-primary-aaaa1111" {
		t.Fatalf("response affinity did not preserve key: seenAuth=%v", seenAuth)
	}
}

func TestMultiKeyModelDiscoveryFallsBackOnAuthError(t *testing.T) {
	var seenAuth []string
	handler, _, _, _ := openMultiKeyIngressTest(t, contract.KeyStrategyPriority, true, func(req *http.Request) (*http.Response, error) {
		auth := req.Header.Get("Authorization")
		seenAuth = append(seenAuth, auth)
		if auth == "Bearer sk-primary-aaaa1111" {
			return jsonResponse(http.StatusUnauthorized, `{"error":{"message":"bad key"}}`), nil
		}
		return jsonResponse(http.StatusOK, `{"object":"list","data":[{"id":"gpt-4o","object":"model"}]}`), nil
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("discovery status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Data) != 1 || payload.Data[0].ID != "gpt-4o" {
		t.Fatalf("unexpected discovery body: %s", rec.Body.String())
	}
	if len(seenAuth) != 2 || seenAuth[0] != "Bearer sk-primary-aaaa1111" || seenAuth[1] != "Bearer sk-backup-bbbb2222" {
		t.Fatalf("discovery fallback attempts = %v", seenAuth)
	}
}

func TestMultiKeyGeminiTransient429CoolsWithoutSuspending(t *testing.T) {
	var mu sync.Mutex
	var seenAuth []string
	handler, store, resolver, svcID := openMultiKeyIngressTest(t, contract.KeyStrategyPriority, false, func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		auth := req.Header.Get("Authorization")
		seenAuth = append(seenAuth, auth)
		mu.Unlock()
		if strings.HasSuffix(auth, "1111") {
			return jsonResponse(http.StatusTooManyRequests, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"You exceeded your current quota, please check your plan and billing details. For more information on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits. Please retry in 42s.","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"42s"}]}}`), nil
		}
		return jsonResponse(http.StatusOK, `{"id":"chatcmpl_gem","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`), nil
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if len(seenAuth) != 2 {
		t.Fatalf("expected 2 attempts across pool keys, got %v", seenAuth)
	}
	// Key 1 must be cooled (NOT suspended).
	cooldowns := resolver.ServiceKeyCooldowns(svcID)
	if _, ok := cooldowns["key_primary"]; !ok {
		t.Fatalf("expected cooldown on key_primary, got %+v", cooldowns)
	}
	time.Sleep(50 * time.Millisecond)
	stored, err := store.GetService(context.Background(), svcID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Service.HTTP.Keys[0].Risk != nil {
		t.Fatalf("Gemini transient 429 must NOT suspend key_primary: %+v", stored.Service.HTTP.Keys[0].Risk)
	}
}

func TestMultiKeyCodexCatalogDiscoveryIndexAlignment(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "astrlink.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Create a 2-key HTTP provider FIRST, followed by a Codex subscription SECOND.
	httpSvc := contract.Service{
		ID:      "svc_http_first",
		Name:    "HTTP Pool First",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"http-only-model"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIModels, Mode: contract.CapabilityModeNative},
			{Protocol: contract.ProtocolOpenAIResponses, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     "https://http-pool.example.com",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: contract.KeyStrategyPriority,
			Keys: []contract.ServiceKey{
				{ID: "key_one", Enabled: true},
				{ID: "key_two", Enabled: true},
			},
		},
	}
	if _, err := store.CreateService(ctx, httpSvc, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_one", Secret: []byte("demo-pool-one-1111")},
			{KeyID: "key_two", Secret: []byte("demo-pool-two-2222")},
		},
	}); err != nil {
		t.Fatal(err)
	}

	codex := codexVersionCandidate("https://codex.example/backend-api/codex")
	codex.Service.ID = "svc_codex_second"
	codex.Service.Subscription.CredentialRef = "local://subscription/svc_codex_second"
	codex.Service.Models = []string{"codex-exclusive"}
	if _, err := store.CreateService(ctx, codex.Service, storage.CredentialMutation{}); err != nil {
		t.Fatal(err)
	}

	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatal(err)
	}
	resolver.WithSubscriptionBaseURL(codex.BaseURL)
	handler := NewWithDependencies(Dependencies{
		Resolver:   resolver,
		Authorizer: endpoint.NewServiceAuthorizer(store, codingPlanCredentials{}, accountauth.CodexIdentityPolicy{}),
		Forwarder: transport.New(roundTripFunc(func(request *http.Request) (*http.Response, error) {
			if request.URL.Host == "codex.example" {
				return jsonResponse(http.StatusOK, `{"models":[{"slug":"codex-exclusive","display_name":"Codex Exclusive","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high","description":"Deep"}]}]}`), nil
			}
			return jsonResponse(http.StatusOK, `{"object":"list","data":[{"id":"http-only-model","object":"model"}]}`), nil
		})),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.158.0", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var catalog struct {
		Models []struct {
			Slug                  string `json:"slug"`
			DisplayName           string `json:"display_name"`
			DefaultReasoningLevel string `json:"default_reasoning_level"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatalf("decode catalog: %v body=%s", err, rec.Body.String())
	}
	foundCodex := false
	for _, model := range catalog.Models {
		if model.Slug == "codex-exclusive" {
			foundCodex = true
			if model.DisplayName != "Codex Exclusive" || model.DefaultReasoningLevel != "high" {
				t.Fatalf("Codex catalog entry misaligned (lost upstream declaration): %+v", model)
			}
		}
	}
	if !foundCodex {
		t.Fatalf("codex-exclusive missing from catalog: %s", rec.Body.String())
	}
}

func TestMultiKeyServiceOutageFailsOverToBackupProvider(t *testing.T) {
	setupTwoServices := func(t *testing.T, keyCount int, upstream func(*http.Request) (*http.Response, error)) (*Handler, *[]string) {
		t.Helper()
		ctx := context.Background()
		store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "astrlink.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })

		settings := contract.DefaultRoutingSettings()
		settings.AllowUnmatchedFailover = true
		settings.Strategy = contract.FailoverOnly
		settings.MaxAttempts = 6
		settings.DefaultFailurePolicy.InitialDelayMS = 0
		settings.DefaultFailurePolicy.MaxDelayMS = 10
		if err := store.UpdateRoutingSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}

		keys := make([]contract.ServiceKey, keyCount)
		upserts := make([]storage.ServiceKeyCredentialMutation, keyCount)
		for i := range keyCount {
			id := fmt.Sprintf("key_slot_%02d", i+1)
			keys[i] = contract.ServiceKey{ID: id, Label: id, Enabled: true}
			upserts[i] = storage.ServiceKeyCredentialMutation{
				KeyID:  id,
				Secret: []byte(fmt.Sprintf("demo-svc-a-key-%02d", i+1)),
			}
		}
		svcA := contract.Service{
			ID:      "svc_a_pool",
			Name:    "Service A Pool",
			Kind:    contract.ServiceKindOpenAI,
			Enabled: true,
			Models:  []string{"gpt-4o"},
			Capabilities: []contract.Capability{
				{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
			},
			HTTP: &contract.HTTPConnection{
				BaseURL:     "https://svc-a.example.com",
				Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
				KeyStrategy: contract.KeyStrategyPriority,
				Keys:        keys,
			},
		}
		if _, err := store.CreateService(ctx, svcA, storage.CredentialMutation{
			KeysPresent: true,
			KeyUpserts:  upserts,
		}); err != nil {
			t.Fatal(err)
		}

		svcB := contract.Service{
			ID:      "svc_b_backup",
			Name:    "Service B Backup",
			Kind:    contract.ServiceKindOpenAI,
			Enabled: true,
			Models:  []string{"gpt-4o"},
			Capabilities: []contract.Capability{
				{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
			},
			HTTP: &contract.HTTPConnection{
				BaseURL: "https://svc-b.example.com",
				Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			},
		}
		if _, err := store.CreateService(ctx, svcB, storage.CredentialMutation{
			Present: true,
			Secret:  []byte("demo-svc-b-backup-key"),
		}); err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var attempts []string
		resolver, err := endpoint.NewStoreResolver(store)
		if err != nil {
			t.Fatal(err)
		}
		handler := NewWithDependencies(Dependencies{
			Resolver:       resolver,
			Authorizer:     endpoint.NewSecretAuthorizer(store),
			RequestRecords: store,
			ServiceKeyRisk: store,
			Forwarder: transport.New(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				attempts = append(attempts, req.URL.Host+":"+req.Header.Get("Authorization"))
				mu.Unlock()
				return upstream(req)
			})),
		})
		return handler, &attempts
	}

	t.Run("HTTP 502 on 7-key Service A skips sibling keys and succeeds on Service B", func(t *testing.T) {
		handler, attempts := setupTwoServices(t, 7, func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "svc-a.example.com" {
				return jsonResponse(http.StatusBadGateway, `{"error":{"message":"bad gateway"}}`), nil
			}
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_b","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"from-b"},"finish_reason":"stop"}]}`), nil
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s attempts=%v", rec.Code, rec.Body.String(), *attempts)
		}
		if len(*attempts) != 2 {
			t.Fatalf("expected exactly 2 attempts (1 on Service A + 1 on Service B), got %d: %v", len(*attempts), *attempts)
		}
		if !strings.HasPrefix((*attempts)[0], "svc-a.example.com:") || !strings.HasPrefix((*attempts)[1], "svc-b.example.com:") {
			t.Fatalf("unexpected attempt sequence: %v", *attempts)
		}
	})

	t.Run("network error on 7-key Service A skips sibling keys and succeeds on Service B", func(t *testing.T) {
		handler, attempts := setupTwoServices(t, 7, func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "svc-a.example.com" {
				return nil, errors.New("dial tcp: connection refused")
			}
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_b_net","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"from-b"},"finish_reason":"stop"}]}`), nil
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s attempts=%v", rec.Code, rec.Body.String(), *attempts)
		}
		if len(*attempts) != 2 {
			t.Fatalf("expected exactly 2 attempts (1 on Service A + 1 on Service B), got %d: %v", len(*attempts), *attempts)
		}
	})

	t.Run("401 and 429 exhausting 3-key Service A fails over cleanly to Service B", func(t *testing.T) {
		handler, attempts := setupTwoServices(t, 3, func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "svc-a.example.com" {
				if strings.HasSuffix(req.Header.Get("Authorization"), "02") {
					resp := jsonResponse(http.StatusTooManyRequests, `{"error":{"code":"rate_limit_exceeded","message":"rate limit"}}`)
					resp.Header.Set("Retry-After", "30")
					return resp, nil
				}
				return jsonResponse(http.StatusUnauthorized, `{"error":{"code":"invalid_api_key","message":"bad key"}}`), nil
			}
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_b_key","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"from-b"},"finish_reason":"stop"}]}`), nil
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s attempts=%v", rec.Code, rec.Body.String(), *attempts)
		}
		if len(*attempts) != 4 {
			t.Fatalf("expected 4 attempts (3 keys on Service A + Service B), got %d: %v", len(*attempts), *attempts)
		}
		if !strings.HasPrefix((*attempts)[3], "svc-b.example.com:") {
			t.Fatalf("4th attempt did not reach Service B: %v", *attempts)
		}
	})
}

func TestMultiKeyStale401DoesNotSuspendRotatedKey(t *testing.T) {
	ctx := context.Background()
	inFlight := make(chan struct{})
	release := make(chan struct{})
	var reqCount int
	var mu sync.Mutex

	handler, store, resolver, svcID := openMultiKeyIngressTest(t, contract.KeyStrategyPriority, false, func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		reqCount++
		call := reqCount
		mu.Unlock()
		auth := req.Header.Get("Authorization")
		if call == 1 {
			close(inFlight)
			<-release
			return jsonResponse(http.StatusUnauthorized, `{"error":{"code":"invalid_api_key","message":"old key revoked"}}`), nil
		}
		if strings.HasSuffix(auth, "rotated-9999") {
			return jsonResponse(http.StatusOK, `{"id":"chatcmpl_rot","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"rotated-ok"},"finish_reason":"stop"}]}`), nil
		}
		return jsonResponse(http.StatusOK, `{"id":"chatcmpl_bak","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"backup-ok"},"finish_reason":"stop"}]}`), nil
	})

	// Launch Request 1 in background so it stalls mid-flight while using the old key_primary secret.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"first"}]}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		done <- rec
	}()

	select {
	case <-inFlight:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request 1 to reach upstream")
	}

	// While Request 1 is in flight, operator rotates key_primary's secret and releases cooldowns.
	current, err := store.GetService(ctx, svcID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateService(ctx, current.Service, storage.CredentialMutation{
		KeysPresent: true,
		KeyUpserts: []storage.ServiceKeyCredentialMutation{
			{KeyID: "key_primary", Secret: []byte("demo-key-rotated-9999")},
		},
	}, current.ETag); err != nil {
		t.Fatalf("rotate key_primary: %v", err)
	}
	resolver.ReleaseKeyRateLimits(svcID, "key_primary")

	// Now release Request 1 so it receives the stale 401 from the old key.
	close(release)
	select {
	case rec1 := <-done:
		if rec1.Code != http.StatusOK {
			t.Fatalf("request 1 status=%d body=%s", rec1.Code, rec1.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request 1")
	}

	// Give the async risk reporter goroutine time to run and get rejected as stale.
	time.Sleep(100 * time.Millisecond)

	// key_primary MUST NOT be suspended in SQLite OR in memory.
	after, err := store.GetService(ctx, svcID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Service.HTTP.Keys[0].Risk != nil {
		t.Fatalf("stale 401 suspended newly rotated key_primary: %+v", after.Service.HTTP.Keys[0].Risk)
	}

	// Request 2 must schedule key_primary with the newly rotated secret!
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"second"}]}`))
	req2.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "rotated-ok") {
		t.Fatalf("request 2 did not use rotated key_primary: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
}
