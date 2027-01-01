package endpoint

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

func modelProtocolService() contract.Service {
	return contract.Service{
		ID: "service_newapi", Name: "New API", Kind: contract.ServiceKindNewAPI, Enabled: true,
		Models:         []string{"gemini-x", "gpt-x"},
		ModelRedirects: []contract.ModelRedirect{{From: "gemini-alias", To: "gemini-x", Enabled: true}},
		ModelProtocols: []contract.ModelProtocol{{Model: "gemini-x", Protocol: contract.ProtocolGoogleGenerateContent}},
		Capabilities: []contract.Capability{
			{Protocol: contract.ProtocolOpenAIResponses, Mode: contract.CapabilityModeNative, Streaming: true},
			{Protocol: contract.ProtocolOpenAIResponsesCompact, Mode: contract.CapabilityModeNative},
			{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true, ConvertTo: contract.ProtocolOpenAIResponses},
			{Protocol: contract.ProtocolGoogleGenerateContent, Mode: contract.CapabilityModeNative, Streaming: true},
		},
		HTTP: &contract.HTTPConnection{BaseURL: "https://newapi.example", Auth: contract.ServiceAuth{Scheme: contract.AuthSchemeBearer}},
	}
}

var modelProtocolRuntime = contract.RuntimeProfile{RelayKitAvailable: true, Edges: []contract.ConversionEdge{
	{From: contract.ProtocolOpenAIResponses, To: contract.ProtocolGoogleGenerateContent, Streaming: true},
	{From: contract.ProtocolOpenAIChat, To: contract.ProtocolGoogleGenerateContent, Streaming: true},
	{From: contract.ProtocolOpenAIChat, To: contract.ProtocolOpenAIResponses, Streaming: true},
	{From: contract.ProtocolAnthropicMessages, To: contract.ProtocolOpenAIResponses, Streaming: true},
}}

func TestCodexCatalogRoutesRespectConvertedModelCooldown(t *testing.T) {
	service := modelProtocolService()
	resolver, err := NewStoreResolver(rankingStore{services: []contract.Service{service}})
	if err != nil {
		t.Fatal(err)
	}
	resolver.WithRuntimeProfile(modelProtocolRuntime)
	ctx := t.Context()
	names := []string{"gemini-alias", "gemini-x", "gpt-x"}
	settings := contract.DefaultRoutingSettings()
	routes, err := CodexModelRoutes(ctx, resolver, names, "", settings)
	if err != nil || len(routes) != len(names) || routes["gemini-alias"].Model != "gemini-x" {
		t.Fatalf("initial routes = %v, %v", routes, err)
	}
	candidate, err := resolver.Resolve(ctx, ResolveRequest{Model: "gemini-alias", Protocol: contract.ProtocolOpenAIResponses, Streaming: true})
	if err != nil {
		t.Fatal(err)
	}
	resolver.RecordRateLimit(candidate, time.Minute)
	routes, err = CodexModelRoutes(ctx, resolver, names, "", settings)
	if err != nil || len(routes) != 1 || routes["gpt-x"].Service != service.ID {
		t.Fatalf("routes after cooldown = %v, %v", routes, err)
	}
}

func TestModelRoutesSkipCooledPoolsWithoutRotatingKeys(t *testing.T) {
	first := multiKeyService("first", contract.KeyStrategyRoundRobin,
		contract.ServiceKey{ID: "key_a", Enabled: true}, contract.ServiceKey{ID: "key_b", Enabled: true})
	second := multiKeyService("second", contract.KeyStrategyPriority, contract.ServiceKey{ID: "key_c", Enabled: true})
	resolver, err := NewStoreResolver(rankingStore{services: []contract.Service{first, second}, order: []contract.ServiceID{first.ID, second.ID}})
	if err != nil {
		t.Fatal(err)
	}
	req := ResolveRequest{Protocol: contract.ProtocolOpenAIChat, Model: "gpt-4o", Streaming: true}
	for _, want := range []struct {
		service contract.ServiceID
		key     string
	}{
		{first.ID, "key_a"}, {first.ID, "key_b"}, {second.ID, "key_c"},
	} {
		routes, err := ModelRoutes(t.Context(), resolver, []string{req.Model}, req, contract.DefaultRoutingSettings(), nil)
		if err != nil || routes[req.Model].Service != want.service {
			t.Fatalf("routes = %v, want %v, err %v", routes, want, err)
		}
		candidate, err := resolver.Resolve(t.Context(), req)
		if err != nil || candidate.KeyID != want.key {
			t.Fatalf("key = %s, want %s, err %v", candidate.KeyID, want.key, err)
		}
		resolver.RecordRateLimit(candidate, time.Minute)
	}
}

func TestModelRoutesRequireTheSelectedConversion(t *testing.T) {
	first := modelProtocolService()
	second := modelProtocolService()
	second.ID = "service_native"
	second.Capabilities = []contract.Capability{{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true}}
	resolver, err := NewStoreResolver(rankingStore{services: []contract.Service{first, second}, order: []contract.ServiceID{first.ID, second.ID}})
	if err != nil {
		t.Fatal(err)
	}
	req := ResolveRequest{Model: "gpt-x", Protocol: contract.ProtocolOpenAIChat, Streaming: true}
	for _, tc := range []struct {
		runtime contract.RuntimeProfile
		want    contract.ServiceID
	}{
		{contract.RuntimeProfile{}, second.ID}, {modelProtocolRuntime, first.ID},
	} {
		resolver.WithRuntimeProfile(tc.runtime)
		routes, err := ModelRoutes(t.Context(), resolver, []string{req.Model}, req, contract.DefaultRoutingSettings(), nil)
		if err != nil || routes[req.Model].Service != tc.want {
			t.Fatalf("conversion route %v, want %v, err %v", routes, tc.want, err)
		}
	}
}

func BenchmarkCodexModelRoutes(b *testing.B) {
	for _, count := range []int{500, contract.MaxServiceModels} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			models := make([]string, count)
			for i := range models {
				models[i] = fmt.Sprintf("model-%04d", i)
			}
			service := resolverEndpoint("service_catalog", contract.CapabilityModeNative, true, models)
			resolver, err := NewStoreResolver(resolverStore{endpoints: []contract.Endpoint{service}})
			if err != nil {
				b.Fatal(err)
			}
			settings := contract.DefaultRoutingSettings()
			b.ReportAllocs()
			for b.Loop() {
				if routes, err := CodexModelRoutes(b.Context(), resolver, models, "", settings); err != nil || len(routes) != count {
					b.Fatal(len(routes), err)
				}
			}
		})
	}
}

// A pinned model is called in its format from every chat entry, after the
// provider's redirects; an entry already in the format passes through, and
// models left on auto keep each row's own choice.
func TestModelProtocolDecidesTheUpstreamFormat(t *testing.T) {
	service := modelProtocolService()
	if err := service.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		entry    contract.ProtocolID
		model    string
		upstream contract.ProtocolID
		plan     contract.PlanType
	}{
		{contract.ProtocolOpenAIResponses, "gemini-x", contract.ProtocolGoogleGenerateContent, contract.PlanTypeRelayKit},
		{contract.ProtocolOpenAIChat, "gemini-x", contract.ProtocolGoogleGenerateContent, contract.PlanTypeRelayKit},
		{contract.ProtocolOpenAIResponses, "gemini-alias", contract.ProtocolGoogleGenerateContent, contract.PlanTypeRelayKit},
		{contract.ProtocolGoogleGenerateContent, "gemini-x", contract.ProtocolGoogleGenerateContent, ""},
		// Auto: the Chat row's own conversion runs at execution, as before.
		{contract.ProtocolOpenAIChat, "gpt-x", contract.ProtocolOpenAIChat, ""},
		{contract.ProtocolOpenAIResponses, "gpt-x", contract.ProtocolOpenAIResponses, ""},
	} {
		request := ResolveRequest{Protocol: test.entry, Model: test.model, Streaming: true}
		candidates := defaultCandidates([]contract.Service{service}, request, "", modelProtocolRuntime)
		if len(candidates) != 1 || candidates[0].UpstreamProtocol != test.upstream || candidates[0].PlanType != test.plan {
			t.Fatalf("%s %s: %#v", test.entry, test.model, candidates)
		}
	}
	// Without a converter the pinned model is skipped instead of sent as is.
	request := ResolveRequest{Protocol: contract.ProtocolOpenAIChat, Model: "gemini-x", Streaming: true}
	if _, skip := planService(service, request, "", contract.RuntimeProfile{}); skip != contract.RoutingSkipConversionUnavailable {
		t.Fatalf("no converter skip = %q", skip)
	}
}

// The format governs chat entries only; compaction keeps its own row.
func TestModelProtocolLeavesOtherEntryProtocolsToTheirRows(t *testing.T) {
	service := modelProtocolService()
	service.ModelProtocols = []contract.ModelProtocol{{Model: "gpt-x", Protocol: contract.ProtocolOpenAIResponses}}
	request := ResolveRequest{Protocol: contract.ProtocolOpenAIResponsesCompact, Model: "gpt-x"}
	candidates := defaultCandidates([]contract.Service{service}, request, "", modelProtocolRuntime)
	if len(candidates) != 1 || candidates[0].UpstreamProtocol != contract.ProtocolOpenAIResponsesCompact || candidates[0].PlanType != "" {
		t.Fatalf("compaction: %#v", candidates)
	}
}

// A provider's own entry replaces its kind's built-in format for that model.
func TestModelProtocolOverridesTheBuiltinFormat(t *testing.T) {
	service := contract.Service{
		ID: "service_opencode", Kind: contract.ServiceKindOpenCodeGo, Enabled: true,
		Models:         []string{"kimi-k3"},
		ModelProtocols: []contract.ModelProtocol{{Model: "kimi-k3", Protocol: contract.ProtocolOpenAIResponses}},
		Capabilities:   []contract.Capability{{Protocol: contract.ProtocolAnthropicMessages, Mode: contract.CapabilityModeNative, Streaming: true}},
	}
	request := ResolveRequest{Protocol: contract.ProtocolAnthropicMessages, Model: "kimi-k3", Streaming: true}
	candidates := defaultCandidates([]contract.Service{service}, request, "", modelProtocolRuntime)
	if len(candidates) != 1 || candidates[0].UpstreamProtocol != contract.ProtocolOpenAIResponses {
		t.Fatalf("override: %#v", candidates)
	}
}
