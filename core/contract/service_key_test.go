package contract_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestServiceKeyValidationAndHelpers(t *testing.T) {
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	baseService := func(scheme contract.AuthScheme) contract.Service {
		auth := contract.ServiceAuth{Scheme: scheme}
		if scheme == contract.AuthSchemeCustomHeader {
			auth.HeaderName = "X-Custom-Key"
		}
		return contract.Service{
			ID:      "svc_pool_01",
			Name:    "Pooled Provider",
			Kind:    contract.ServiceKindOpenAI,
			Enabled: true,
			Models:  []string{"gpt-4o"},
			Capabilities: []contract.Capability{
				{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
			},
			HTTP: &contract.HTTPConnection{
				BaseURL:     "https://api.example.com",
				Auth:        auth,
				KeyStrategy: contract.KeyStrategyRoundRobin,
				Keys: []contract.ServiceKey{
					{
						ID:            "key_alpha",
						Label:         "Primary Key",
						Enabled:       true,
						CredentialRef: "local://service/svc_pool_01/key/key_alpha",
					},
					{
						ID:            "key_beta",
						Label:         "Backup Key",
						Enabled:       true,
						CredentialRef: "local://service/svc_pool_01/key/key_beta",
						Risk: &contract.ServiceKeyRisk{
							State:      contract.ServiceKeyRiskSuspended,
							Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
							Message:    "API key rejected",
							HTTPStatus: 401,
							ObservedAt: now,
						},
					},
				},
			},
			CreatedAt: now,
			UpdatedAt: now,
		}
	}

	for _, scheme := range []contract.AuthScheme{
		contract.AuthSchemeBearer,
		contract.AuthSchemeAnthropicAPIKey,
		contract.AuthSchemeGoogleAPIKey,
		contract.AuthSchemeCustomHeader,
	} {
		service := baseService(scheme)
		if !service.SupportsMultiKey() || !service.HasKeyPool() {
			t.Fatalf("scheme %s should support and have key pool", scheme)
		}
		if len(service.EffectiveKeys()) != 2 {
			t.Fatalf("scheme %s effective keys = %d, want 2", scheme, len(service.EffectiveKeys()))
		}
		if err := service.Validate(); err != nil {
			t.Fatalf("scheme %s valid pool failed: %v", scheme, err)
		}
	}

	// Single-key service retains legacy behavior.
	single := baseService(contract.AuthSchemeBearer)
	single.HTTP.Keys = nil
	single.HTTP.KeyStrategy = ""
	single.HTTP.CredentialRef = "local://service/svc_pool_01"
	if !single.SupportsMultiKey() || single.HasKeyPool() || single.EffectiveKeys() != nil {
		t.Fatalf("single-key helpers mismatch: supports=%v hasPool=%v keys=%v", single.SupportsMultiKey(), single.HasKeyPool(), single.EffectiveKeys())
	}
	if single.HTTP.EffectiveKeyStrategy() != contract.KeyStrategyPriority {
		t.Fatalf("default strategy = %q, want priority", single.HTTP.EffectiveKeyStrategy())
	}
	if err := single.Validate(); err != nil {
		t.Fatalf("single-key service failed: %v", err)
	}

	// Disallowed schemes.
	noneSvc := baseService(contract.AuthSchemeNone)
	if noneSvc.SupportsMultiKey() {
		t.Fatal("AuthSchemeNone must not support multi-key")
	}
	if err := noneSvc.Validate(); err == nil {
		t.Fatal("AuthSchemeNone with keys unexpectedly passed")
	}

	vertexSA := baseService(contract.AuthSchemeGoogleServiceAccount)
	vertexSA.Kind = contract.ServiceKindVertex
	vertexSA.HTTP.Vertex = &contract.VertexConnection{ProjectID: "my-project-123", Location: "us-central1"}
	vertexSA.HTTP.BaseURL = vertexSA.HTTP.Vertex.BaseURL()
	if vertexSA.SupportsMultiKey() {
		t.Fatal("Vertex service account must not support multi-key")
	}
	if err := vertexSA.Validate(); err == nil {
		t.Fatal("Vertex service account with keys unexpectedly passed")
	}

	// Subscription service must not support multi-key.
	subSvc := contract.Service{
		ID:           "svc_sub_01",
		Name:         "Codex Sub",
		Kind:         contract.ServiceKindCodexSubscription,
		Enabled:      true,
		Capabilities: contract.SubscriptionProviderOpenAICodex.Capabilities(),
		Subscription: &contract.SubscriptionConnection{
			Provider: contract.SubscriptionProviderOpenAICodex,
			Status:   contract.SubscriptionStatusConnected,
		},
	}
	if subSvc.SupportsMultiKey() || subSvc.HasKeyPool() {
		t.Fatal("subscription service must not support multi-key")
	}

	// Plugin services manage their own credentials and must not support multi-key.
	pluginSvc := baseService(contract.AuthSchemeBearer)
	pluginSvc.Kind = contract.ServiceKindPlugin
	pluginSvc.Plugin = &contract.ServicePlugin{Key: "demo", Provider: contract.PluginProviderRelay}
	if pluginSvc.SupportsMultiKey() {
		t.Fatal("plugin service must not support multi-key")
	}
	if err := pluginSvc.Validate(); err == nil {
		t.Fatal("plugin service with keys unexpectedly passed")
	}
	pluginStratOnly := pluginSvc
	pluginStratOnly.HTTP = &contract.HTTPConnection{
		BaseURL:     "https://api.example.com",
		Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
		KeyStrategy: contract.KeyStrategyRoundRobin,
	}
	if err := pluginStratOnly.Validate(); err == nil {
		t.Fatal("plugin service with key_strategy unexpectedly passed")
	}

	// Reject duplicate key IDs.
	dup := baseService(contract.AuthSchemeBearer)
	dup.HTTP.Keys[1].ID = dup.HTTP.Keys[0].ID
	dup.HTTP.Keys[1].CredentialRef = dup.HTTP.Keys[0].CredentialRef
	if err := dup.Validate(); err == nil {
		t.Fatal("duplicate key IDs unexpectedly passed")
	}

	// Reject setting both HTTP.CredentialRef and Keys.
	both := baseService(contract.AuthSchemeBearer)
	both.HTTP.CredentialRef = "local://service/svc_pool_01"
	if err := both.Validate(); err == nil {
		t.Fatal("service with both single credential_ref and keys unexpectedly passed")
	}

	// Reject mismatched key credential_ref.
	mismatch := baseService(contract.AuthSchemeBearer)
	mismatch.HTTP.Keys[0].CredentialRef = "local://service/svc_pool_01/key/other_key"
	if err := mismatch.Validate(); err == nil {
		t.Fatal("mismatched key credential_ref unexpectedly passed")
	}

	// Reject > MaxServiceKeys.
	tooMany := baseService(contract.AuthSchemeBearer)
	tooMany.HTTP.Keys = make([]contract.ServiceKey, contract.MaxServiceKeys+1)
	for i := range tooMany.HTTP.Keys {
		id := fmt.Sprintf("key_%03d", i)
		tooMany.HTTP.Keys[i] = contract.ServiceKey{
			ID:            id,
			Enabled:       true,
			CredentialRef: contract.ServiceKeyCredentialRef(tooMany.ID, id),
		}
	}
	if err := tooMany.Validate(); err == nil {
		t.Fatal("more than MaxServiceKeys unexpectedly passed")
	}

	// Reject invalid strategy, untrimmed label, control chars in label.
	badStrat := baseService(contract.AuthSchemeBearer)
	badStrat.HTTP.KeyStrategy = "random"
	if err := badStrat.Validate(); err == nil {
		t.Fatal("unknown key_strategy unexpectedly passed")
	}

	badLabel := baseService(contract.AuthSchemeBearer)
	badLabel.HTTP.Keys[0].Label = " padded "
	if err := badLabel.Validate(); err == nil {
		t.Fatal("untrimmed key label unexpectedly passed")
	}

	ctrlLabel := baseService(contract.AuthSchemeBearer)
	ctrlLabel.HTTP.Keys[0].Label = "bad\nlabel"
	if err := ctrlLabel.Validate(); err == nil {
		t.Fatal("control char in key label unexpectedly passed")
	}
}

func TestServiceKeyCredentialRefValidation(t *testing.T) {
	valid := []string{
		"local://service/service_01",
		"local://service/service_01/key/key_01",
		"local://service/service_01/key/Key-Alpha_99",
	}
	for _, ref := range valid {
		if err := contract.ValidateCredentialRef(ref); err != nil {
			t.Errorf("ValidateCredentialRef(%q) failed: %v", ref, err)
		}
	}
	invalid := []string{
		"local://service/service_01/child",
		"local://service/service_01/key/",
		"local://service/service_01/key/ab",
		"local://service/service_01/key/key_01/extra",
		"local://service/Service_01/key/key_01",
		"local://subscription/service_01/key/key_01",
		"local://service/service_01/key/bad$key",
	}
	for _, ref := range invalid {
		if err := contract.ValidateCredentialRef(ref); err == nil {
			t.Errorf("ValidateCredentialRef(%q) unexpectedly passed", ref)
		}
	}
}

func TestServiceKeyRiskSanitizeAndValidate(t *testing.T) {
	now := time.Now().UTC()
	secret := []byte("sk-live-supersecretvalue123456")
	sanitized := contract.SanitizeServiceKeyRiskMessage("Incorrect API key provided: "+string(secret)+"\nPlease check.", secret)
	if strings.Contains(sanitized, "supersecret") {
		t.Fatalf("secret leaked into sanitized message: %q", sanitized)
	}
	if !strings.Contains(sanitized, "[redacted]") {
		t.Fatalf("expected redacted marker, got %q", sanitized)
	}

	// Reject credential leaks on validation.
	leaking := contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       contract.ServiceKeyRiskCodeInvalidAPIKey,
		Message:    "bad key sk-1234567890abcdef123456",
		HTTPStatus: 401,
		ObservedAt: now,
	}
	if err := leaking.Validate(); err == nil {
		t.Fatal("risk with leaked API key unexpectedly passed")
	}

	// Reject unknown risk code.
	badCode := contract.ServiceKeyRisk{
		State:      contract.ServiceKeyRiskSuspended,
		Code:       "mystery_error",
		ObservedAt: now,
	}
	if err := badCode.Validate(); err == nil {
		t.Fatal("unknown risk code unexpectedly passed")
	}
}

func TestRequestRecoveryServiceKeyAttributionValidation(t *testing.T) {
	valid := contract.RequestRecovery{
		UpstreamModel:   "gpt-4o",
		ServiceKeyID:    "key_primary",
		ServiceKeyLabel: "Org A",
		ServiceKeyHint:  "…8f2a",
		Action:          "failover",
		Reason:          "http_429",
		DelayMS:         0,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid recovery with key attribution failed: %v", err)
	}

	badID := valid
	badID.ServiceKeyID = "x"
	if err := badID.Validate(); err == nil {
		t.Fatal("invalid service_key_id unexpectedly passed")
	}

	badHint := valid
	badHint.ServiceKeyHint = "sk-1234567890abcdef"
	if err := badHint.Validate(); err == nil {
		t.Fatal("raw key in service_key_hint unexpectedly passed")
	}
}

func TestServiceTestRequestKeyIDValidation(t *testing.T) {
	svc := contract.Service{
		ID:      "svc_test_01",
		Name:    "Test",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL: "https://api.example.com",
			Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			Keys: []contract.ServiceKey{
				{ID: "key_one", Enabled: true, CredentialRef: "local://service/svc_test_01/key/key_one"},
			},
		},
	}

	req := contract.ServiceTestRequest{
		Protocol: contract.ProtocolOpenAIChat,
		Model:    "gpt-4o",
		KeyID:    "key_one",
	}
	if err := req.Validate(svc); err != nil {
		t.Fatalf("valid key_id failed: %v", err)
	}

	req.KeyID = "key_missing"
	if err := req.Validate(svc); err == nil {
		t.Fatal("missing key_id unexpectedly passed")
	}

	single := svc
	single.HTTP = &contract.HTTPConnection{
		BaseURL:       "https://api.example.com",
		Auth:          contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
		CredentialRef: "local://service/svc_test_01",
	}
	req.KeyID = "key_one"
	if err := req.Validate(single); err == nil {
		t.Fatal("key_id on single-key service unexpectedly passed")
	}
}
