package droidcatalog

import (
	"slices"
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	checkRoute := func(id string, model Model) {
		t.Helper()
		switch model.Protocol {
		case "anthropic.messages", "openai.responses", "openai.chat":
		default:
			t.Errorf("%s: invalid protocol %q", id, model.Protocol)
		}
		if model.APIProvider == "" || model.APIProvider == model.EUAPIProvider {
			t.Errorf("%s: invalid providers %+v", id, model)
		}
	}

	ids := DiscoverableIDs()
	if !slices.IsSorted(ids) || len(ids) != 72 || len(byID) != 113 {
		t.Fatalf("unexpected CLI 1.42.0 catalog: %d total, %d discoverable: %v", len(byID), len(ids), ids)
	}
	for i, model := range catalog.Models {
		id := model.ID
		if id == "" || id != strings.ToLower(strings.TrimSpace(id)) || (i > 0 && catalog.Models[i-1].ID >= id) {
			t.Fatalf("invalid, duplicate or unsorted model %q", id)
		}
		checkRoute(id, model)
		if Resolve(id) != model || slices.Contains(ids, id) != model.Discoverable {
			t.Errorf("inconsistent catalog entry: %+v", model)
		}
		if model.Discoverable && (model.Deprecated || strings.HasPrefix(id, "gemini-")) {
			t.Errorf("unexpected discoverable model %q", id)
		}
	}
	checkRoute("default", catalog.Default)
	for _, rule := range catalog.Fallbacks {
		checkRoute(rule.Pattern, rule.Model)
		if !strings.HasPrefix(rule.Pattern, "^") || rule.match.MatchString("") {
			t.Errorf("invalid fallback pattern %q", rule.Pattern)
		}
	}
	ids[0] = "changed"
	if DiscoverableIDs()[0] == "changed" {
		t.Fatal("caller modified the catalog")
	}
}

func TestResolve(t *testing.T) {
	for _, tt := range []struct {
		id, protocol, provider   string
		discoverable, deprecated bool
	}{
		{"deepseek-v4.1-flash-1017", "openai.chat", "fireworks", true, false},
		{"deepseek-v4.1-flash-1214", "openai.chat", "baseten", true, false},
		{"deepseek-v4.1-flash", "openai.chat", "fireworks", false, true},
		{"glm-5.4", "openai.chat", "baseten", true, false},
		{"glm-5.2-fast", "openai.chat", "baseten", false, true},
		{"glm-4.6", "openai.chat", "baseten", false, false},
		{"muse-spark-1.3", "openai.responses", "google", true, false},
		{"muse-spark-1.2", "openai.chat", "fireworks", false, true},
		{"muse-spark-open", "openai.chat", "baseten", true, false},
		{"ergo-1.0", "openai.responses", "bedrock_openai", true, false},
		{"beam-1.0", "openai.chat", "baseten", true, false},
		{"gpt-6.3-astra", "openai.responses", "openai", true, false},
		{"grok-4.7", "openai.responses", "xai", true, false},
		{"claude-sonnet-4-5-20250929", "anthropic.messages", "bedrock_anthropic", false, true},
		{"minimax-m2.7", "anthropic.messages", "fireworks", false, true},
		{"mistral-5-flash", "openai.chat", "mistral", true, false},
	} {
		m := Resolve(" " + strings.ToUpper(tt.id) + " ")
		if m.ID != tt.id || m.Protocol != tt.protocol || m.APIProvider != tt.provider || m.Discoverable != tt.discoverable || m.Deprecated != tt.deprecated {
			t.Errorf("Resolve(%q) = %+v, want %+v", tt.id, m, tt)
		}
	}
}

func TestManualModels(t *testing.T) {
	for _, tt := range []struct{ id, protocol, provider string }{
		{"glm-5.2-experimental", "openai.chat", "baseten"},
		{"glm-5.20", "openai.chat", "fireworks"},
		{"glm-5x2", "openai.chat", "fireworks"},
		{"deepseek-v4.1-flash-12140", "openai.chat", "fireworks"},
		{"nemotron-new", "openai.chat", "baseten"},
		{"gemini-new", "openai.chat", "google"},
		{"mistral-new", "openai.chat", "mistral"},
		{"claude-new", "anthropic.messages", "anthropic"},
		{"minimax-m2.9", "anthropic.messages", "fireworks"},
		{"minimax-m20", "openai.chat", "fireworks"},
		{" GPT-future ", "openai.responses", "openai"},
		{"grok-new", "openai.responses", "xai"},
		{"custom-gpt-model", "openai.chat", "fireworks"},
	} {
		if m := Resolve(tt.id); m != (Model{Protocol: tt.protocol, APIProvider: tt.provider}) {
			t.Errorf("Resolve(%q) = %+v, want %+v", tt.id, m, tt)
		}
	}
}
