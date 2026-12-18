package codingplan_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/codingplan"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

func TestFetcherReadsMultiKeyPoolQuotaUsingFirstHealthyKey(t *testing.T) {
	var mu sync.Mutex
	var seenAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/usage/token/":
			mu.Lock()
			seenAuth = append(seenAuth, request.Header.Get("Authorization"))
			mu.Unlock()
			_, _ = writer.Write([]byte(`{"code":true,"message":"ok","data":{"total_granted":500,"total_used":100,"total_available":400,"unlimited_quota":false,"expires_at":0}}`))
		case "/api/status":
			_, _ = writer.Write([]byte(`{"success":true,"data":{"quota_per_unit":100}}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(upstream.Close)

	svcID := contract.ServiceID("svc_newapi_pool")
	refDisabled := contract.ServiceKeyCredentialRef(svcID, "key_disabled")
	refSuspended := contract.ServiceKeyCredentialRef(svcID, "key_suspended")
	refHealthy := contract.ServiceKeyCredentialRef(svcID, "key_healthy")
	keyHealthy := "demo-key-3"

	secrets := &memorySecrets{items: map[secretstore.Ref][]byte{
		secretstore.Ref(refDisabled):  []byte("demo-key-1"),
		secretstore.Ref(refSuspended): []byte("demo-key-2"),
		secretstore.Ref(refHealthy):   []byte(keyHealthy),
	}}
	fetcher := codingplan.New(secrets, upstream.Client())

	service := contract.Service{
		ID: svcID, Name: "NewAPI Pool", Kind: contract.ServiceKindNewAPI, Enabled: true,
		Capabilities: []contract.Capability{{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true}},
		HTTP: &contract.HTTPConnection{
			BaseURL:     upstream.URL + "/v1",
			Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			KeyStrategy: contract.KeyStrategyPriority,
			Keys: []contract.ServiceKey{
				{ID: "key_disabled", Enabled: false, CredentialRef: refDisabled},
				{
					ID: "key_suspended", Enabled: true, CredentialRef: refSuspended,
					Risk: &contract.ServiceKeyRisk{
						State: contract.ServiceKeyRiskSuspended, Code: contract.ServiceKeyRiskCodeInvalidAPIKey, ObservedAt: now,
					},
				},
				{ID: "key_healthy", Enabled: true, CredentialRef: refHealthy},
			},
		},
		CreatedAt: now, UpdatedAt: now,
	}

	usage, err := fetcher.Usage(context.Background(), service)
	if err != nil {
		t.Fatalf("Usage() error = %v", err)
	}
	if usage.Quota == nil || usage.Quota.UsedUSD != "1" || usage.Quota.RemainingUSD != "4" || usage.Quota.TotalUSD != "5" {
		t.Fatalf("Usage() = %#v", usage)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenAuth) != 1 || seenAuth[0] != "Bearer "+keyHealthy {
		t.Fatalf("seenAuth = %v, want [Bearer %s]", seenAuth, keyHealthy)
	}
}
