package endpoint

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

type wsServiceReader struct {
	services []contract.Service
	err      error
}

func (reader wsServiceReader) ListServices(context.Context, storage.ServiceListOptions) (storage.ServicePage, error) {
	if reader.err != nil {
		return storage.ServicePage{}, reader.err
	}
	items := make([]storage.ServiceRecord, 0, len(reader.services))
	for _, service := range reader.services {
		items = append(items, storage.ServiceRecord{Service: service})
	}
	return storage.ServicePage{Items: items}, nil
}

func wsHTTPService(id contract.ServiceID, models []string, wsEnabled *bool) contract.Service {
	return contract.Service{
		ID:      id,
		Name:    string(id),
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Models:  models,
		HTTP: &contract.HTTPConnection{
			BaseURL:       "https://api.example/v1",
			Auth:          contract.EndpointAuth{Scheme: contract.AuthSchemeBearer},
			CredentialRef: "local://service/" + string(id),
		},
		Capabilities: []contract.Capability{{
			Protocol:  contract.ProtocolOpenAIResponses,
			Mode:      contract.CapabilityModeNative,
			Streaming: true,
		}},
		ResponsesWebSocketEnabled: wsEnabled,
	}
}

func wsCodexService(id contract.ServiceID, models []string, wsEnabled *bool) contract.Service {
	return contract.Service{
		ID:      id,
		Name:    string(id),
		Kind:    contract.ServiceKindCodexSubscription,
		Enabled: true,
		Models:  models,
		Subscription: &contract.SubscriptionConnection{
			Provider:              contract.SubscriptionProviderOpenAICodex,
			Status:                contract.SubscriptionStatusConnected,
			CredentialRef:         "keyring://astrlink/" + string(id),
			AuthorizationBoundary: "local-only",
		},
		Capabilities:              contract.SubscriptionProviderOpenAICodex.Capabilities(),
		ResponsesWebSocketEnabled: wsEnabled,
	}
}

func TestStoreResolverHasResponsesWebSocketCandidate(t *testing.T) {
	enabled := true
	disabled := false

	t.Run("disabled and converted providers return false", func(t *testing.T) {
		httpOff := wsHTTPService("svc_off", []string{"gpt-5"}, &disabled)
		converted := wsHTTPService("svc_conv", []string{"gpt-5"}, &enabled)
		converted.Capabilities[0].ConvertTo = contract.ProtocolOpenAIChat
		wrongModelProto := wsHTTPService("svc_proto", []string{"claude-sonnet"}, &enabled)
		wrongModelProto.ModelProtocols = []contract.ModelProtocol{{
			Model:    "claude-sonnet",
			Protocol: contract.ProtocolAnthropicMessages,
		}}
		codexOff := wsCodexService("svc_codex_off", []string{"gpt-5"}, &disabled)

		resolver, err := NewStoreResolver(wsServiceReader{
			services: []contract.Service{httpOff, converted, wrongModelProto, codexOff},
		})
		if err != nil {
			t.Fatal(err)
		}
		available, err := resolver.HasResponsesWebSocketCandidate(context.Background(), "")
		if err != nil || available {
			t.Fatalf("available=%t err=%v, want false, nil", available, err)
		}
	})

	t.Run("codex default-on returns true", func(t *testing.T) {
		codex := wsCodexService("svc_codex", []string{"gpt-5"}, nil)
		resolver, err := NewStoreResolver(wsServiceReader{services: []contract.Service{codex}})
		if err != nil {
			t.Fatal(err)
		}
		available, err := resolver.HasResponsesWebSocketCandidate(context.Background(), "")
		if err != nil || !available {
			t.Fatalf("available=%t err=%v, want true, nil", available, err)
		}
	})

	t.Run("access token scope hides out-of-scope ws provider", func(t *testing.T) {
		httpOff := wsHTTPService("svc_http", []string{"gpt-5"}, &disabled)
		codexOn := wsCodexService("svc_codex", []string{"gpt-5"}, nil)
		resolver, err := NewStoreResolver(wsServiceReader{
			services: []contract.Service{httpOff, codexOn},
		})
		if err != nil {
			t.Fatal(err)
		}
		scopedCtx := WithAccessTokenServices(context.Background(), contract.AccessTokenServices{
			Scope:      contract.AccessTokenServicesSelected,
			ServiceIDs: []contract.ServiceID{"svc_http"},
		})
		available, err := resolver.HasResponsesWebSocketCandidate(scopedCtx, "")
		if err != nil || available {
			t.Fatalf("scoped available=%t err=%v, want false, nil", available, err)
		}

		// Pinning the out-of-scope provider returns AccessTokenScopeError.
		_, err = resolver.HasResponsesWebSocketCandidate(scopedCtx, "svc_codex")
		var scopeErr *AccessTokenScopeError
		if !errors.As(err, &scopeErr) {
			t.Fatalf("pinned out-of-scope err=%v, want AccessTokenScopeError", err)
		}
	})

	t.Run("pinned service distinguishes unavailable vs ws-disabled", func(t *testing.T) {
		httpOff := wsHTTPService("svc_http", []string{"gpt-5"}, &disabled)
		httpDisabled := wsHTTPService("svc_disabled", []string{"gpt-5"}, &enabled)
		httpDisabled.Enabled = false
		resolver, err := NewStoreResolver(wsServiceReader{
			services: []contract.Service{httpOff, httpDisabled},
		})
		if err != nil {
			t.Fatal(err)
		}
		available, err := resolver.HasResponsesWebSocketCandidate(context.Background(), "svc_http")
		if err != nil || available {
			t.Fatalf("pinned ws-disabled available=%t err=%v, want false, nil", available, err)
		}

		_, err = resolver.HasResponsesWebSocketCandidate(context.Background(), "svc_disabled")
		var pinnedErr *PinnedServiceError
		if !errors.As(err, &pinnedErr) || pinnedErr.Reason != contract.RoutingSkipDisabled {
			t.Fatalf("pinned disabled err=%v, want PinnedServiceError(disabled)", err)
		}

		_, err = resolver.HasResponsesWebSocketCandidate(context.Background(), "svc_missing")
		if !errors.As(err, &pinnedErr) || pinnedErr.Name != "" {
			t.Fatalf("pinned missing err=%v, want PinnedServiceError(missing)", err)
		}
	})

	t.Run("read-only check does not advance multi-key round robin", func(t *testing.T) {
		pooled := wsHTTPService("svc_pool", []string{"gpt-5"}, &enabled)
		pooled.HTTP.CredentialRef = ""
		pooled.HTTP.KeyStrategy = contract.KeyStrategyRoundRobin
		pooled.HTTP.Keys = []contract.ServiceKey{
			{ID: "key_1", Label: "One", Enabled: true, CredentialRef: "local://service/svc_pool/key/key_1"},
			{ID: "key_2", Label: "Two", Enabled: true, CredentialRef: "local://service/svc_pool/key/key_2"},
		}
		resolver, err := NewStoreResolver(wsServiceReader{services: []contract.Service{pooled}})
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			available, err := resolver.HasResponsesWebSocketCandidate(context.Background(), "")
			if err != nil || !available {
				t.Fatalf("available=%t err=%v, want true, nil", available, err)
			}
		}
		candidates, err := resolver.ResolveCandidates(context.Background(), ResolveRequest{
			Protocol:      contract.ProtocolOpenAIResponses,
			Model:         "gpt-5",
			Streaming:     true,
			AllCandidates: true,
		})
		if err != nil || len(candidates) != 2 || candidates[0].KeyID != "key_1" {
			t.Fatalf("candidates=%#v err=%v, want key_1 first", candidates, err)
		}
	})
}
