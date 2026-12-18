package pricing

import (
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/modelmeta"
)

// TestResolveModelStripsProviderGroupPrefix covers grouped model ids such as
// magpie's "auto/<model>": the gateway serves the id verbatim but the first-
// party catalog lists the bare model. Metadata (context window, reasoning
// levels, modalities) must still be found for the bare name.
func TestResolveModelStripsProviderGroupPrefix(t *testing.T) {
	catalog := []modelmeta.Model{
		{Provider: "openai", Model: "gpt-5.6", ContextTokens: 1050000, Input: []string{"text", "image"}},
	}
	cfg := Config{Provider: "openai", Bindings: map[string]Binding{}}

	// The bare name still resolves exactly as before.
	if got, ok := cfg.ResolveModel("gpt-5.6", catalog); !ok || got.ContextTokens != 1050000 {
		t.Fatalf("bare name: got %+v, %t", got, ok)
	}

	// A grouped id should resolve to the same official metadata.
	got, ok := cfg.ResolveModel("auto/gpt-5.6", catalog)
	if !ok {
		t.Fatal("grouped id auto/gpt-5.6 resolved no metadata; want gpt-5.6 metadata")
	}
	if got.ContextTokens != 1050000 {
		t.Fatalf("grouped id metadata = %+v, want context 1050000", got)
	}
}

func TestResolveModelGroupPrefixBoundaries(t *testing.T) {
	catalog := []modelmeta.Model{
		{Provider: "openai", Model: "gpt-5.6", ContextTokens: 1050000},
		{Provider: "openai", Model: "alias", ContextTokens: 99},
	}
	cfg := Config{Provider: "openai", Bindings: map[string]Binding{}}

	// An explicit binding for the grouped id is authoritative. When the binding
	// names an official model present in the catalog, that model wins over the
	// bare-name fallback.
	bound := Config{Provider: "openai", Bindings: map[string]Binding{
		"auto/gpt-5.6": {Provider: "openai", Model: "alias"},
	}}
	if got, ok := bound.ResolveModel("auto/gpt-5.6", catalog); !ok || got.ContextTokens != 99 {
		t.Fatalf("explicit grouped binding ignored: got %+v, %t", got, ok)
	}
	bound.Bindings["auto/gpt-5.6"] = Binding{Provider: "openai", Model: "missing-target"}
	if got, ok := bound.ResolveModel("auto/gpt-5.6", catalog); ok {
		t.Fatalf("missing explicit target fell back to %+v", got)
	}

	// A grouped id with no matching bare name stays unresolved rather than
	// inventing a match.
	if _, ok := cfg.ResolveModel("auto/no-such-model", catalog); ok {
		t.Fatal("unknown grouped id resolved unexpectedly")
	}
}

func TestResolveModelAutoRouterNamespace(t *testing.T) {
	catalog := []modelmeta.Model{{Provider: "morph", Model: "auto"}}
	for _, tc := range []struct {
		model, provider string
		wantMatch       bool
	}{
		{contract.AstrLinkAutoModelID, "", false},
		{"openrouter/auto", "", false},
		{"openrouter/auto", "morph", false},
		{"morph/auto", "", true},
		{"morph/auto", "openai", false},
	} {
		got, ok := (Config{Provider: tc.provider}).ResolveModel(tc.model, catalog)
		if ok != tc.wantMatch || ok && (got.Provider != "morph" || got.Model != "auto") {
			t.Errorf("model %q, provider %q: got %+v, %t; want match %t", tc.model, tc.provider, got, ok, tc.wantMatch)
		}
	}

	bound := Config{Bindings: map[string]Binding{"openrouter/auto": {Provider: "morph", Model: "auto"}}}
	if got, ok := bound.ResolveModel("openrouter/auto", catalog); !ok || got.Provider != "morph" {
		t.Fatalf("explicit router binding: got %+v, %t", got, ok)
	}
}

func TestResolveModelVendorAndRoutingGroupPrefixes(t *testing.T) {
	catalog := []modelmeta.Model{
		{Provider: "openai", Model: "gpt-5.6", ContextTokens: 1050000, Input: []string{"text", "image"}},
		{Provider: "anthropic", Model: "claude-sonnet-4.5", ContextTokens: 1000000, Input: []string{"text", "image"}},
		{Provider: "openai", Model: "auto/gpt-5.6", ContextTokens: 7},
	}
	for _, tc := range []struct {
		name, model, provider, want string
		match                       bool
	}{
		// A routing group can reach a vendor other than the service's configured
		// pricing provider. Its bare name still describes the official model.
		{"cross-vendor group", "auto/claude-sonnet-4.5", "openai", "anthropic/claude-sonnet-4.5", true},
		{"unscoped group", "auto/claude-sonnet-4.5", "", "anthropic/claude-sonnet-4.5", true},
		// A vendor prefix is more specific than the configured provider.
		{"vendor prefix", "anthropic/claude-sonnet-4.5", "openai", "anthropic/claude-sonnet-4.5", true},
		{"vendor inside group", "auto/anthropic/claude-sonnet-4.5", "openai", "anthropic/claude-sonnet-4.5", true},
		{"provider after group", "auto/openai/gpt-5.6", "", "openai/gpt-5.6", true},
		{"vendor case", "Anthropic/claude-sonnet-4.5", "openai", "anthropic/claude-sonnet-4.5", true},
		// A vendor prefix that lists no such model stays unresolved instead of
		// borrowing another vendor's model.
		{"wrong vendor", "openai/claude-sonnet-4.5", "openai", "", false},
		// A literal catalog id keeps exact-match precedence over its bare name.
		{"exact catalog id", "auto/gpt-5.6", "openai", "openai/auto/gpt-5.6", true},
		// Bare names keep their old behavior.
		{"bare name", "gpt-5.6", "openai", "openai/gpt-5.6", true},
	} {
		got, ok := (Config{Provider: tc.provider}).ResolveModel(tc.model, catalog)
		if ok != tc.match || ok && got.Provider+"/"+got.Model != tc.want {
			t.Errorf("%s: ResolveModel(%q) = %s/%s, %t; want %q, %t", tc.name, tc.model, got.Provider, got.Model, ok, tc.want, tc.match)
		}
	}
	// An explicit binding for the bare name is the operator's choice, even when
	// the route names a vendor.
	bound := Config{Provider: "openai", Bindings: map[string]Binding{
		"claude-sonnet-4.5": {Provider: "openai", Model: "gpt-5.6"},
	}}
	if got, ok := bound.ResolveModel("anthropic/claude-sonnet-4.5", catalog); !ok || got.Model != "gpt-5.6" {
		t.Fatalf("bare binding ignored: %s/%s, %t", got.Provider, got.Model, ok)
	}
}

func TestResolveModelAmbiguousGroupsStayUnresolved(t *testing.T) {
	// Two vendors list the same bare name; a routing group that names no vendor
	// cannot pick one.
	catalog := []modelmeta.Model{
		{Provider: "openai", Model: "shared", ContextTokens: 1},
		{Provider: "anthropic", Model: "shared", ContextTokens: 2},
	}
	if got, ok := (Config{}).ResolveModel("auto/shared", catalog); ok {
		t.Fatalf("ambiguous group resolved to %s/%s", got.Provider, got.Model)
	}
	// Naming the vendor resolves it.
	if got, ok := (Config{}).ResolveModel("anthropic/shared", catalog); !ok || got.ContextTokens != 2 {
		t.Fatalf("vendor-prefixed model = %+v, %t", got, ok)
	}
}
