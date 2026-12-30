package ingress

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/providerapi"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

type codingPlanCredentials struct{ region string }

func (codingPlanCredentials) Get(context.Context, secretstore.Ref) ([]byte, error) {
	return []byte("plan-key"), nil
}
func (codingPlanCredentials) Put(context.Context, secretstore.Ref, []byte) error { return nil }
func (codingPlanCredentials) Delete(context.Context, secretstore.Ref) error      { return nil }
func (credentials codingPlanCredentials) AccessToken(context.Context, contract.ServiceID) (accountauth.AccountTokens, error) {
	return accountauth.AccountTokens{AccessToken: "subscription-token", Region: credentials.region}, nil
}

func TestCodingPlanForwardingPathsHeadersAndStreams(t *testing.T) {
	wantDroidProvider := map[string]string{
		"claude-opus-4-6":          "anthropic",
		"gpt-5.4":                  "openai",
		"ergo-1.0":                 "bedrock_openai",
		"muse-spark-1.3":           "google",
		"glm-5.3":                  "fireworks",
		"beam-1.0":                 "baseten",
		"glm-5.4":                  "baseten",
		"deepseek-v4.1-flash-1214": "baseten",
		"deepseek-v4.1-flash-1017": "fireworks",
	}
	for _, test := range []struct {
		kind                contract.ServiceKind
		model, prefix, path string
		protocol            contract.ProtocolID
		auth                contract.AuthScheme
		// upstream and sent default to the joined prefix/path and auth.
		upstream string
		sent     contract.AuthScheme
	}{
		{contract.ServiceKindClaudeSubscription, "claude-sonnet-4-5", "", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "", ""},
		{contract.ServiceKindGrokSubscription, "grok-4.5", "", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "", ""},
		{contract.ServiceKindGrokSubscription, "grok-composer-2.5-fast", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "", ""},
		{contract.ServiceKindCopilotSubscription, "claude-sonnet-4.6", "", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "", ""},
		{contract.ServiceKindCopilotSubscription, "gpt-5.4", "", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/responses", ""},
		{contract.ServiceKindCopilotSubscription, "gpt-4.1", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/chat/completions", ""},
		{contract.ServiceKindDroidSubscription, "claude-opus-4-6", "", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "/api/llm/a/v1/messages", ""},
		{contract.ServiceKindDroidSubscription, "gpt-5.4", "", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/api/llm/o/v1/responses", ""},
		{contract.ServiceKindDroidSubscription, "ergo-1.0", "", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/api/llm/o/v1/responses", ""},
		{contract.ServiceKindDroidSubscription, "muse-spark-1.3", "", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/api/llm/o/v1/responses", ""},
		{contract.ServiceKindDroidSubscription, "glm-5.3", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/llm/o/v1/chat/completions", ""},
		{contract.ServiceKindDroidSubscription, "beam-1.0", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/llm/o/v1/chat/completions", ""},
		{contract.ServiceKindDroidSubscription, "glm-5.4", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/llm/o/v1/chat/completions", ""},
		{contract.ServiceKindDroidSubscription, "deepseek-v4.1-flash-1214", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/llm/o/v1/chat/completions", ""},
		{contract.ServiceKindDroidSubscription, "deepseek-v4.1-flash-1017", "", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/llm/o/v1/chat/completions", ""},
		{contract.ServiceKindKimiCoding, "kimi-for-coding", "/coding", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeAnthropicAPIKey, "", ""},
		{contract.ServiceKindGLMCoding, "glm-5.3", "/api/anthropic", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "", ""},
		{contract.ServiceKindMiniMaxCoding, "MiniMax-M3", "/anthropic", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "", ""},
		// Bases saved for Messages still reach each plan's OpenAI surface.
		{contract.ServiceKindKimiCoding, "kimi-for-coding", "/coding", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeAnthropicAPIKey, "", contract.AuthSchemeBearer},
		{contract.ServiceKindKimiCoding, "kimi-for-coding", "/coding", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeAnthropicAPIKey, "", contract.AuthSchemeBearer},
		{contract.ServiceKindGLMCoding, "glm-5.3", "/api/anthropic", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/api/coding/paas/v4/chat/completions", ""},
		{contract.ServiceKindGLMCoding, "glm-5.3", "/api/coding/paas/v4", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/api/v1/responses", ""},
		{contract.ServiceKindMiniMaxCoding, "MiniMax-M3", "/anthropic", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/v1/chat/completions", ""},
		{contract.ServiceKindMiniMaxCoding, "MiniMax-M3", "/v1", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/v1/responses", ""},
		// OpenCode serves every format under /inference; saved /zen bases move there.
		{contract.ServiceKindOpenCodeGo, "minimax-m3", "/zen/go/v1", "/v1/messages", contract.ProtocolAnthropicMessages, contract.AuthSchemeBearer, "/inference/go/v1/messages", ""},
		{contract.ServiceKindOpenCodeGo, "gpt-5.6-luna", "/zen/go/v1", "/v1/responses", contract.ProtocolOpenAIResponses, contract.AuthSchemeBearer, "/inference/go/v1/responses", ""},
		{contract.ServiceKindOpenCodeZen, "minimax-m3", "/zen/v1", "/v1/chat/completions", contract.ProtocolOpenAIChat, contract.AuthSchemeBearer, "/inference/v1/chat/completions", ""},
	} {
		t.Run(string(test.kind)+"/"+test.model, func(t *testing.T) {
			for _, streaming := range []bool{false, true} {
				t.Run(fmt.Sprintf("stream=%t", streaming), func(t *testing.T) {
					responseBody := `{"id":"message_test","model":"` + test.model + `","content":[{"type":"text","text":"ok"}]}`
					if streaming {
						responseBody = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
					}
					var called atomic.Bool
					upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
						called.Store(true)
						wantPath := strings.TrimSuffix(test.prefix, "/v1") + test.path
						if test.upstream != "" {
							wantPath = test.upstream
						}
						if request.URL.Path != wantPath {
							t.Errorf("path = %q, want %q", request.URL.Path, wantPath)
						}
						authorization, apiKey := "Bearer plan-key", ""
						if test.kind.IsSubscription() {
							authorization = "Bearer subscription-token"
						}
						sent := test.auth
						if test.sent != "" {
							sent = test.sent
						}
						if sent == contract.AuthSchemeAnthropicAPIKey {
							authorization, apiKey = "", "plan-key"
						}
						if request.Header.Get("Authorization") != authorization || request.Header.Get("X-Api-Key") != apiKey {
							t.Error("upstream authentication did not replace local credentials")
						}
						if request.Header.Get("Chatgpt-Account-Id") != "" {
							t.Error("Codex account header reached another provider")
						}
						body, err := io.ReadAll(request.Body)
						if err != nil {
							t.Error(err)
						}
						if !strings.Contains(string(body), "Keep my instructions") {
							t.Error("lost client system prompt")
						}
						if test.kind == contract.ServiceKindClaudeSubscription {
							if !strings.Contains(string(body), claudeCodeBanner) {
								t.Error("missing Claude compatibility banner")
							}
							for _, beta := range []string{"client-feature", "oauth-2025-04-20", "claude-code-20250219"} {
								if !strings.Contains(request.Header.Get("Anthropic-Beta"), beta) {
									t.Errorf("missing beta %s", beta)
								}
							}
							if !strings.HasPrefix(request.UserAgent(), "claude-cli/") {
								t.Error("missing Claude user agent")
							}
						}
						if test.kind == contract.ServiceKindGrokSubscription {
							if request.Header.Get("X-XAI-Token-Auth") != "xai-grok-cli" || request.Header.Get("X-Grok-Client-Version") == "" ||
								!strings.HasPrefix(request.UserAgent(), "grok-shell/") {
								t.Errorf("missing Grok CLI identity: %v", request.Header)
							}
						} else if request.Header.Get("X-XAI-Token-Auth") != "" {
							t.Error("Grok CLI header reached another provider")
						}
						if test.kind == contract.ServiceKindCopilotSubscription {
							// Copilot sees OpenCode alone: its identity, no client fingerprint.
							if request.UserAgent() != "opencode/"+accountauth.DefaultCopilotClientVersion ||
								request.Header.Get("X-Github-Api-Version") == "" || request.Header.Get("X-Initiator") != "user" ||
								!strings.HasPrefix(request.Header.Get("X-Interaction-Id"), "ses_") ||
								request.Header.Get("X-Opencode-Session") != "" ||
								(request.Header.Get("Anthropic-Beta") != "") != (test.protocol == contract.ProtocolAnthropicMessages) {
								t.Errorf("wrong Copilot identity: %v", request.Header)
							}
						}
						if test.kind == contract.ServiceKindDroidSubscription {
							// Factory sees the Droid CLI alone, and every prompt opens as Droid's.
							if got, want := request.Header.Get("X-Api-Provider"), wantDroidProvider[test.model]; want == "" || got != want {
								t.Errorf("X-Api-Provider = %q, want %q", got, want)
							}
							if request.UserAgent() != "factory-cli/"+accountauth.DefaultDroidClientVersion ||
								request.Header.Get("X-Factory-Client") != "cli" || request.Header.Get("X-Client-Version") != "1.42.0" ||
								request.Header.Get("X-Provider-Routing-Source") != "registry_default" ||
								request.Header.Get("X-Session-Id") == "" || request.Header.Get("X-Assistant-Message-Id") == "" ||
								request.Header.Get("X-Opencode-Session") != "" || request.Header.Get("X-AstrLink-Factory-Endpoint") != "" ||
								(request.Header.Get("Anthropic-Beta") != "") != (test.protocol == contract.ProtocolAnthropicMessages) {
								t.Errorf("wrong Droid identity: %v", request.Header)
							}
							if serviceProtocol := test.kind.BuiltinModelProtocol(test.model); serviceProtocol != test.protocol {
								t.Errorf("default protocol = %q, want %q", serviceProtocol, test.protocol)
							}
							if !strings.Contains(string(body), providerapi.DroidSystemPromptLine) {
								t.Error("missing Droid system prompt line")
							}
						}
						if test.kind == contract.ServiceKindOpenCodeGo || test.kind == contract.ServiceKindOpenCodeZen {
							if request.Header.Get("X-Opencode-Session") != "client-session" || request.UserAgent() != "opencode/1.0.0" {
								t.Error("missing OpenCode session or user agent")
							}
						}
						writer.Header().Set("Content-Type", "application/json")
						if streaming {
							writer.Header().Set("Content-Type", "text/event-stream")
						}
						_, _ = io.WriteString(writer, responseBody)
					}))
					defer upstream.Close()
					service := contract.Service{
						ID: "service_plan", Name: "Coding plan", Kind: test.kind, Enabled: true,
						Models:       []string{test.model},
						Capabilities: []contract.Capability{{Protocol: test.protocol, Mode: contract.CapabilityModeNative, Streaming: true}},
						HTTP:         &contract.HTTPConnection{BaseURL: upstream.URL + test.prefix, Auth: contract.ServiceAuth{Scheme: test.auth}, CredentialRef: "local://service/service_plan"},
					}
					if test.kind.IsSubscription() {
						service.HTTP = nil
						service.Capabilities = test.kind.SubscriptionProvider().Capabilities()
						service.Subscription = &contract.SubscriptionConnection{Provider: test.kind.SubscriptionProvider(), Status: contract.SubscriptionStatusConnected, CredentialRef: "keyring://subscription/service_plan"}
					}
					if err := service.Validate(); err != nil {
						t.Fatal(err)
					}
					handler := NewWithDependencies(Dependencies{
						Resolver:   candidateResolver{candidates: []endpoint.Resolved{{Service: service, BaseURL: upstream.URL + test.prefix, UpstreamProtocol: test.protocol}}},
						Authorizer: endpoint.NewServiceAuthorizer(codingPlanCredentials{}, codingPlanCredentials{}),
					})
					body := fmt.Sprintf(`{"model":%q,"stream":%t,"max_tokens":32,"system":"Keep my instructions","messages":[{"role":"user","content":"hello"}]}`, test.model, streaming)
					request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(body))
					request.Header.Set("Content-Type", "application/json")
					request.Header.Set("Authorization", "Bearer local-secret")
					request.Header.Set("X-Api-Key", "local-secret")
					request.Header.Set("Anthropic-Version", "2023-06-01")
					request.Header.Set("Anthropic-Beta", "client-feature")
					request.Header.Set("X-Opencode-Session", "client-session")
					request.Header.Set("User-Agent", "opencode/1.0.0")
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					if !called.Load() || response.Code != http.StatusOK || response.Body.String() != responseBody {
						t.Fatalf("forwarding failed: called=%t status=%d body=%s", called.Load(), response.Code, response.Body.String())
					}
				})
			}
		})
	}
}

func TestDroidForwardingUsesRegionalProviderAndMarksOnlyRegistryRoutes(t *testing.T) {
	for _, tt := range []struct {
		model, region, host, provider string
		source                        []string
	}{
		{"custom-model", "", "api.factory.ai", "fireworks", nil},
		{"glm-5.3", "eu", "api.eu.factory.ai", "mistral", []string{"registry_default"}},
	} {
		t.Run(tt.model, func(t *testing.T) {
			kind := contract.ServiceKindDroidSubscription
			service := contract.Service{
				ID: "service_droid", Name: "Droid", Kind: kind, Enabled: true,
				Models: []string{tt.model}, Capabilities: kind.SubscriptionProvider().Capabilities(),
				Subscription: &contract.SubscriptionConnection{Provider: kind.SubscriptionProvider(), Status: contract.SubscriptionStatusConnected, CredentialRef: "keyring://subscription/service_droid"},
			}
			calls := 0
			handler := NewWithDependencies(Dependencies{
				Resolver: candidateResolver{candidates: []endpoint.Resolved{{
					Service: service, BaseURL: "https://api.factory.ai", UpstreamProtocol: contract.ProtocolOpenAIChat,
				}}},
				Authorizer: endpoint.NewServiceAuthorizer(nil, codingPlanCredentials{region: tt.region}),
				Forwarder: transport.New(roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Host != tt.host || r.URL.Path != "/api/llm/o/v1/chat/completions" {
						t.Errorf("unexpected Factory endpoint: %s", r.URL)
					}
					if got := r.Header.Get("X-Api-Provider"); got != tt.provider {
						t.Errorf("X-Api-Provider = %q, want %q", got, tt.provider)
					}
					if got := r.Header.Values("X-Provider-Routing-Source"); !slices.Equal(got, tt.source) {
						t.Errorf("X-Provider-Routing-Source = %q, want %q", got, tt.source)
					}
					for name := range r.Header {
						if strings.HasPrefix(strings.ToLower(name), "x-astrlink-") {
							t.Errorf("gateway header reached Factory: %s", name)
						}
					}
					return jsonResponse(http.StatusOK, `{"choices":[]}`), nil
				})),
			})
			body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, tt.model)
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Api-Provider", "caller")
			request.Header.Set("X-Provider-Routing-Source", "caller")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if calls != 1 || response.Code != http.StatusOK {
				t.Fatalf("calls = %d, status = %d, body = %s", calls, response.Code, response.Body)
			}
		})
	}
}

type subscriptionIdentitySettings struct{ settings contract.RoutingSettings }

func (store subscriptionIdentitySettings) GetRoutingSettings(context.Context) (contract.RoutingSettings, error) {
	return store.settings, nil
}
func (store subscriptionIdentitySettings) UpdateRoutingSettings(context.Context, contract.RoutingSettings) error {
	return nil
}

func TestSubscriptionIdentityOptOutReachesUpstream(t *testing.T) {
	for _, test := range []struct {
		kind                  contract.ServiceKind
		protocol              contract.ProtocolID
		model, path, clientUA string
	}{
		{contract.ServiceKindClaudeSubscription, contract.ProtocolAnthropicMessages, "claude-sonnet-4-5", "/v1/messages", "claude-cli/2.2.0 (external, cli)"},
		{contract.ServiceKindGrokSubscription, contract.ProtocolOpenAIResponses, "grok-4.5", "/v1/responses", "xai-grok-workspace/0.2.102"},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			var called atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				called.Store(true)
				if request.UserAgent() != test.clientUA {
					t.Errorf("opt-out UA was overwritten: %q", request.UserAgent())
				}
				if request.Header.Get("Authorization") != "Bearer subscription-token" || request.Header.Get("X-Api-Key") != "" {
					t.Error("credentials not replaced")
				}
				if request.Header.Get("X-AstrLink-Debug") != "" || request.Header.Get("X-Client-Feature") != "keep" {
					t.Error("unexpected forwarding headers")
				}
				if test.kind == contract.ServiceKindGrokSubscription && request.Header.Get("X-Grok-Client-Version") != "0.2.102" {
					t.Error("Grok version did not follow UA")
				}
				if test.kind == contract.ServiceKindClaudeSubscription && request.Header.Get("Anthropic-Beta") != "claude-code-20250219,oauth-2025-04-20,client-feature" {
					t.Errorf("invalid beta headers: %s", request.Header.Get("Anthropic-Beta"))
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, `{"id":"test","content":[]}`)
			}))
			defer upstream.Close()
			settings := contract.DefaultRoutingSettings()
			settings.ClaudeIdentityEnforcement = false
			settings.GrokIdentityEnforcement = false
			service := contract.Service{ID: "service_identity", Name: "Subscription", Kind: test.kind, Enabled: true, Models: []string{test.model}, Capabilities: test.kind.SubscriptionProvider().Capabilities(), Subscription: &contract.SubscriptionConnection{Provider: test.kind.SubscriptionProvider(), Status: contract.SubscriptionStatusConnected, CredentialRef: "keyring://subscription/service_identity"}}
			handler := NewWithDependencies(Dependencies{
				Resolver:   candidateResolver{candidates: []endpoint.Resolved{{Service: service, BaseURL: upstream.URL, UpstreamProtocol: test.protocol}}},
				Authorizer: endpoint.NewServiceAuthorizer(codingPlanCredentials{}, codingPlanCredentials{}).WithRoutingSettings(subscriptionIdentitySettings{settings}),
			})
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(fmt.Sprintf(`{"model":%q,"max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`, test.model)))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("User-Agent", test.clientUA)
			request.Header.Set("Authorization", "Bearer local-token")
			request.Header.Set("X-Api-Key", "local-key")
			request.Header.Set("X-Grok-Client-Version", "invalid")
			request.Header.Set("X-AstrLink-Debug", "local-only")
			request.Header.Set("X-Client-Feature", "keep")
			request.Header.Set("Anthropic-Beta", "client-feature,oauth-2025-04-20")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK || !called.Load() {
				t.Fatalf("forwarding failed: %d %s", response.Code, response.Body.String())
			}
		})
	}
}
