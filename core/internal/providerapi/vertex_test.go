package providerapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestVertexRejectsUnsupportedOperationsAndUnsafeModelIDs(t *testing.T) {
	vertex := &contract.VertexConnection{ProjectID: "vertex-test", Location: "global"}
	connection := &contract.HTTPConnection{BaseURL: vertex.BaseURL(), Vertex: vertex, Auth: contract.ServiceAuth{Scheme: contract.AuthSchemeGoogleServiceAccount}}
	for _, tc := range []struct{ path, body string }{
		{"/v1/embeddings", `{"model":"gemini-test"}`},
		{"/v1/responses", `{"model":"meta/model"}`},
		{"/v1beta/models/gemini-test:embedContent", `{}`},
		{"/v1beta/models/gemini-test%3Fkey=stolen:generateContent", `{}`},
		{"/v1/messages", `{"model":"claude-test/../../other"}`},
		{"/v1/messages", `{"model":"wrong-family"}`},
		{"/v1/messages", `{"model":42}`},
		{"/v1/messages", `{`},
		{"/v1/chat/completions", `{"model":"missing-publisher"}`},
		{"/v1/chat/completions", `{"model":"meta/a/b"}`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			if err := VertexRequest(r, connection); err == nil {
				t.Fatal("accepted invalid Vertex request")
			}
		})
	}
}

func TestVertexRequestAcceptsExpressMultiKeyPool(t *testing.T) {
	connection := &contract.HTTPConnection{
		BaseURL:     "https://aiplatform.googleapis.com",
		Auth:        contract.ServiceAuth{Scheme: contract.AuthSchemeGoogleAPIKey},
		KeyStrategy: contract.KeyStrategyRoundRobin,
		Keys: []contract.ServiceKey{
			{
				ID:            "key_vertex_1",
				Label:         "Primary",
				Enabled:       true,
				CredentialRef: contract.ServiceKeyCredentialRef("svc_vertex_express", "key_vertex_1"),
			},
			{
				ID:            "key_vertex_2",
				Label:         "Backup",
				Enabled:       true,
				CredentialRef: contract.ServiceKeyCredentialRef("svc_vertex_express", "key_vertex_2"),
			},
		},
	}
	req := httptest.NewRequest(
		http.MethodPost,
		"https://aiplatform.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
	)
	req.Header.Set("X-Goog-Api-Key", "vertex-express-key-1")
	req.Header.Set("Authorization", "Bearer should-be-stripped")

	if err := VertexRequest(req, connection); err != nil {
		t.Fatalf("VertexRequest(express multi-key pool) error = %v", err)
	}
	if req.URL.Path != "/v1/publishers/google/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("rewritten path = %q", req.URL.Path)
	}
	if got := req.Header.Get("X-Goog-Api-Key"); got != "vertex-express-key-1" {
		t.Fatalf("X-Goog-Api-Key = %q, want vertex-express-key-1", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization should be stripped, got %q", got)
	}
}
