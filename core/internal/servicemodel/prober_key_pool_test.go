package servicemodel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

type memorySecretStore map[secretstore.Ref][]byte

func (store memorySecretStore) Get(_ context.Context, ref secretstore.Ref) ([]byte, error) {
	value, ok := store[ref]
	if !ok {
		return nil, secretstore.ErrNotFound
	}
	return append([]byte(nil), value...), nil
}

func (store memorySecretStore) Put(_ context.Context, ref secretstore.Ref, secret []byte) error {
	store[ref] = append([]byte(nil), secret...)
	return nil
}

func (store memorySecretStore) Delete(_ context.Context, ref secretstore.Ref) error {
	delete(store, ref)
	return nil
}

func TestProbeServiceMultiKeyFallback(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		for name := range request.Header {
			if strings.HasPrefix(strings.ToLower(name), "x-astrlink-") {
				t.Errorf("key-pool probe sent gateway header %s", name)
			}
		}
		if request.URL.Path == "/v1/models" {
			http.Redirect(writer, request, "/catalog", http.StatusFound)
			return
		}
		auth := request.Header.Get("Authorization")
		seen = append(seen, auth)
		if auth == "Bearer key-bad-001" {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4.1"}]}`))
	}))
	defer server.Close()

	svcID := contract.ServiceID("svc_probe_pool")
	secrets := memorySecretStore{
		secretstore.Ref(contract.ServiceKeyCredentialRef(svcID, "key_one")): []byte("key-bad-001"),
		secretstore.Ref(contract.ServiceKeyCredentialRef(svcID, "key_two")): []byte("key-good-002"),
	}
	client := server.Client()
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		req.Header.Set("X-AstrLink-Probe", "local")
		return nil
	}
	prober := New(secrets, nil, client)
	now := time.Now().UTC()
	service := contract.Service{
		ID:      svcID,
		Name:    "Pooled Probe",
		Kind:    contract.ServiceKindOpenAI,
		Enabled: true,
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIModels, Mode: contract.CapabilityModeNative},
		},
		HTTP: &contract.HTTPConnection{
			BaseURL: server.URL,
			Auth:    contract.ServiceAuth{Scheme: contract.AuthSchemeBearer},
			Keys: []contract.ServiceKey{
				{ID: "key_disabled", Enabled: false, CredentialRef: contract.ServiceKeyCredentialRef(svcID, "key_disabled")},
				{ID: "key_suspended", Enabled: true, CredentialRef: contract.ServiceKeyCredentialRef(svcID, "key_suspended"), Risk: &contract.ServiceKeyRisk{
					State: contract.ServiceKeyRiskSuspended, Code: contract.ServiceKeyRiskCodeInvalidAPIKey, ObservedAt: now,
				}},
				{ID: "key_one", Enabled: true, CredentialRef: contract.ServiceKeyCredentialRef(svcID, "key_one")},
				{ID: "key_two", Enabled: true, CredentialRef: contract.ServiceKeyCredentialRef(svcID, "key_two")},
			},
		},
	}

	discovery, err := prober.ProbeService(context.Background(), service, contract.ProtocolOpenAIModels)
	if err != nil {
		t.Fatalf("ProbeService: %v", err)
	}
	if len(discovery.Models) != 2 || discovery.Models[0] != "gpt-4.1" || discovery.Models[1] != "gpt-4o" {
		t.Fatalf("models = %v", discovery.Models)
	}
	if len(seen) != 2 || seen[0] != "Bearer key-bad-001" || seen[1] != "Bearer key-good-002" {
		t.Fatalf("seen auth headers = %v", seen)
	}
}
