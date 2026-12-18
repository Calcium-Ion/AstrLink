package endpoint

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

type staticServiceReader struct {
	services []contract.Service
	settings contract.RoutingSettings
	hasSett  bool
}

func (reader staticServiceReader) ListServices(_ context.Context, _ storage.ServiceListOptions) (storage.ServicePage, error) {
	items := make([]storage.ServiceRecord, 0, len(reader.services))
	for _, svc := range reader.services {
		items = append(items, storage.ServiceRecord{Service: svc, ETag: `"v1"`})
	}
	return storage.ServicePage{Items: items}, nil
}

func (reader staticServiceReader) GetRoutingSettings(_ context.Context) (contract.RoutingSettings, error) {
	if reader.hasSett {
		return reader.settings, nil
	}
	return contract.DefaultRoutingSettings(), nil
}

func (reader staticServiceReader) UpdateRoutingSettings(_ context.Context, _ contract.RoutingSettings) error {
	return nil
}

func multiKeyService(id contract.ServiceID, strategy contract.KeyRotationStrategy, keys ...contract.ServiceKey) contract.Service {
	for index := range keys {
		if keys[index].CredentialRef == "" {
			keys[index].CredentialRef = contract.ServiceKeyCredentialRef(id, keys[index].ID)
		}
	}
	return contract.Service{
		ID:      id,
		Name:    string(id),
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  []string{"gpt-4o"},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
			{Protocol: contract.ProtocolOpenAIResponses, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL:     "https://api.example.com",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: strategy,
			Keys:        keys,
		},
	}
}

func TestStoreResolverKeyPoolStrategiesAndExpansion(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)

	t.Run("priority keeps configured order and skips disabled/suspended", func(t *testing.T) {
		svc := multiKeyService("svc_prio", contract.KeyStrategyPriority,
			contract.ServiceKey{ID: "key_disabled", Enabled: false},
			contract.ServiceKey{ID: "key_suspended", Enabled: true, Risk: &contract.ServiceKeyRisk{
				State: contract.ServiceKeyRiskSuspended, Code: contract.ServiceKeyRiskCodeInvalidAPIKey, ObservedAt: now,
			}},
			contract.ServiceKey{ID: "key_first", Label: "First", Enabled: true},
			contract.ServiceKey{ID: "key_second", Label: "Second", Enabled: true},
		)
		resolver, err := NewStoreResolver(staticServiceReader{services: []contract.Service{svc}})
		if err != nil {
			t.Fatal(err)
		}
		candidates, err := resolver.ResolveCandidates(ctx, ResolveRequest{
			Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o",
		})
		if err != nil {
			t.Fatalf("ResolveCandidates: %v", err)
		}
		if len(candidates) != 2 || candidates[0].KeyID != "key_first" || candidates[1].KeyID != "key_second" {
			t.Fatalf("candidates = %+v", candidates)
		}
		ep, err := candidates[0].AuthorizationEndpoint()
		if err != nil || ep.CredentialRef != contract.ServiceKeyCredentialRef("svc_prio", "key_first") {
			t.Fatalf("AuthorizationEndpoint = %+v, err=%v", ep, err)
		}
	})

	t.Run("round_robin rotates start key across calls", func(t *testing.T) {
		svc := multiKeyService("svc_rr", contract.KeyStrategyRoundRobin,
			contract.ServiceKey{ID: "key_a", Enabled: true},
			contract.ServiceKey{ID: "key_b", Enabled: true},
			contract.ServiceKey{ID: "key_c", Enabled: true},
		)
		resolver, err := NewStoreResolver(staticServiceReader{services: []contract.Service{svc}})
		if err != nil {
			t.Fatal(err)
		}
		req := ResolveRequest{Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o"}
		var firsts []string
		for range 4 {
			candidates, err := resolver.ResolveCandidates(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if len(candidates) != 3 {
				t.Fatalf("len = %d, want 3", len(candidates))
			}
			firsts = append(firsts, candidates[0].KeyID)
		}
		if fmt.Sprint(firsts) != "[key_a key_b key_c key_a]" {
			t.Fatalf("round robin order = %v", firsts)
		}
	})

	t.Run("sticky binds session to key and falls back when cooled", func(t *testing.T) {
		svc := multiKeyService("svc_sticky", contract.KeyStrategySticky,
			contract.ServiceKey{ID: "key_a", Enabled: true},
			contract.ServiceKey{ID: "key_b", Enabled: true},
		)
		resolver, err := NewStoreResolver(staticServiceReader{services: []contract.Service{svc}})
		if err != nil {
			t.Fatal(err)
		}
		resolver.clock = func() time.Time { return now }
		resolver.RecordKeySuccess("svc_sticky", "sess_1", "key_b")
		req := ResolveRequest{Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o", SessionID: "sess_1"}
		for range 3 {
			candidates, err := resolver.ResolveCandidates(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if candidates[0].KeyID != "key_b" || candidates[1].KeyID != "key_a" {
				t.Fatalf("sticky order = %s, %s", candidates[0].KeyID, candidates[1].KeyID)
			}
		}
		// PreferredKeyID overrides sticky order.
		reqPref := req
		reqPref.PreferredKeyID = "key_a"
		candidates, err := resolver.ResolveCandidates(ctx, reqPref)
		if err != nil || candidates[0].KeyID != "key_a" {
			t.Fatalf("preferred key ignored: %+v, err=%v", candidates, err)
		}
	})

	t.Run("per-key cooldown isolates cooled key and releases individually", func(t *testing.T) {
		svc := multiKeyService("svc_cool", contract.KeyStrategyPriority,
			contract.ServiceKey{ID: "key_a", Enabled: true},
			contract.ServiceKey{ID: "key_b", Enabled: true},
		)
		resolver, err := NewStoreResolver(staticServiceReader{services: []contract.Service{svc}})
		if err != nil {
			t.Fatal(err)
		}
		resolver.clock = func() time.Time { return now }
		req := ResolveRequest{Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o"}
		candidates, err := resolver.ResolveCandidates(ctx, req)
		if err != nil || len(candidates) != 2 {
			t.Fatalf("initial candidates = %d, %v", len(candidates), err)
		}
		// Cool ONLY key_a.
		resolver.RecordRateLimit(candidates[0], 30*time.Second)
		cooldowns := resolver.ServiceKeyCooldowns("svc_cool")
		if len(cooldowns) != 1 || !cooldowns["key_a"].Equal(now.Add(30*time.Second)) {
			t.Fatalf("cooldowns = %+v", cooldowns)
		}
		// Next resolution must skip key_a and return key_b.
		next, err := resolver.ResolveCandidates(ctx, req)
		if err != nil || len(next) != 1 || next[0].KeyID != "key_b" {
			t.Fatalf("after cooling key_a: next=%+v err=%v", next, err)
		}
		// Cool key_b too -> all keys cooled -> RateLimitedCandidatesError.
		resolver.RecordRateLimit(next[0], 45*time.Second)
		_, err = resolver.ResolveCandidates(ctx, req)
		var rateErr *RateLimitedCandidatesError
		if !errors.As(err, &rateErr) {
			t.Fatalf("expected RateLimitedCandidatesError, got %v", err)
		}
		// Release ONLY key_a -> key_a is immediately available, key_b remains cooled.
		resolver.ReleaseKeyRateLimits("svc_cool", "key_a")
		afterRelease, err := resolver.ResolveCandidates(ctx, req)
		if err != nil || len(afterRelease) != 1 || afterRelease[0].KeyID != "key_a" {
			t.Fatalf("after releasing key_a: got=%+v err=%v", afterRelease, err)
		}
	})

	t.Run("allow_unmatched_failover false still keeps all keys of first service", func(t *testing.T) {
		svc1 := multiKeyService("svc_one", contract.KeyStrategyPriority,
			contract.ServiceKey{ID: "key_1a", Enabled: true},
			contract.ServiceKey{ID: "key_1b", Enabled: true},
		)
		svc2 := multiKeyService("svc_two", contract.KeyStrategyPriority,
			contract.ServiceKey{ID: "key_2a", Enabled: true},
		)
		settings := contract.DefaultRoutingSettings()
		settings.AllowUnmatchedFailover = false
		resolver, err := NewStoreResolver(staticServiceReader{
			services: []contract.Service{svc1, svc2},
			settings: settings,
			hasSett:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		candidates, err := resolver.ResolveCandidates(ctx, ResolveRequest{
			Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o",
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 2 || candidates[0].Service.ID != "svc_one" || candidates[1].Service.ID != "svc_one" {
			t.Fatalf("expected both keys of svc_one only, got %+v", candidates)
		}
	})

	t.Run("all keys suspended or disabled excludes service cleanly", func(t *testing.T) {
		svcSusp := multiKeyService("svc_susp", contract.KeyStrategyPriority,
			contract.ServiceKey{ID: "key_a", Enabled: true, Risk: &contract.ServiceKeyRisk{
				State: contract.ServiceKeyRiskSuspended, Code: contract.ServiceKeyRiskCodePaymentRequired, ObservedAt: now,
			}},
		)
		resolver, err := NewStoreResolver(staticServiceReader{services: []contract.Service{svcSusp}})
		if err != nil {
			t.Fatal(err)
		}
		_, ranking, err := resolver.ResolveRankedCandidates(ctx, ResolveRequest{
			Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o",
		})
		if !errors.Is(err, ErrNoEndpoint) {
			t.Fatalf("expected ErrNoEndpoint, got %v", err)
		}
		if len(ranking) != 1 || ranking[0].Skip != contract.RoutingSkipRiskPaused {
			t.Fatalf("ranking = %+v, want risk_paused", ranking)
		}
	})

	t.Run("sticky LRU evicts oldest when bounded", func(t *testing.T) {
		state := keyPoolState{stickyCap: 2}
		state.recordSuccess("svc_1", "s1", "key_1")
		state.recordSuccess("svc_1", "s2", "key_2")
		// Touch s1 so s2 becomes oldest.
		state.mu.Lock()
		got, ok := state.stickyKeyLocked("svc_1", "s1")
		state.mu.Unlock()
		if !ok || got != "key_1" {
			t.Fatalf("s1 = %q, %v", got, ok)
		}
		state.recordSuccess("svc_1", "s3", "key_3")
		state.mu.Lock()
		_, s1OK := state.stickyKeyLocked("svc_1", "s1")
		_, s2OK := state.stickyKeyLocked("svc_1", "s2")
		_, s3OK := state.stickyKeyLocked("svc_1", "s3")
		state.mu.Unlock()
		if !s1OK || s2OK || !s3OK {
			t.Fatalf("LRU state unexpected: s1=%v s2=%v s3=%v", s1OK, s2OK, s3OK)
		}
	})
}
