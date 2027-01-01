package clients

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
)

type capabilityGateway struct{ metadataSnippetGateway }

func (capabilityGateway) ResolveModels(context.Context, contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	return map[string]json.RawMessage{
		"auto/vision": json.RawMessage(`{"input":["text","image","pdf"],"tool_call":true,"reasoning":true,"reasoning_levels":["none","low","high"]}`),
		"budget":      json.RawMessage(`{"input":["text"],"tool_call":false,"reasoning":true,"reasoning_levels":[]}`),
	}, nil
}

func TestModelCapabilitiesReachSetupFiles(t *testing.T) {
	gateway := capabilityGateway{metadataSnippetGateway{inferenceURL: origin}}
	selection := &cc.Models{Model: some("auto/vision"), Models: []string{"budget", "unknown"}}
	for _, client := range []cc.Client{OpenCode, KiloCode, OpenClaw, QwenCode, KimiCode, Chatbox, Crush, MiniMaxCode, DimAgent, ZCode, QoderCLI, Zed} {
		t.Run(client.ID(), func(t *testing.T) {
			files, err := cc.SnippetFiles(t.Context(), gateway, t.TempDir(), "token_01", client, selection, origin, false)
			if err != nil || len(files) == 0 {
				t.Fatalf("snippet: %v", err)
			}
			var config any
			switch client {
			case KimiCode:
				config = tomlValue(t, files[0].Contents)
			case MiniMaxCode:
				config = yamlValue(t, files[0].Contents)
			default:
				config = jsonc(t, files[0].Contents)
			}
			switch client {
			case OpenCode, KiloCode:
				provider := cc.ProviderID
				if client == KiloCode {
					provider = kiloProvider
				}
				entries := at(config, "provider", provider, "models")
				want := decode(t, `{
					"auto/vision":{"name":"auto/vision","tool_call":true,"reasoning":true,"attachment":true,"variants":{"none":{"reasoningEffort":"none"},"low":{"reasoningEffort":"low"},"high":{"reasoningEffort":"high"}},"modalities":{"input":["text","image","pdf"]}},
					"budget":{"name":"budget","tool_call":false,"reasoning":true,"attachment":false,"modalities":{"input":["text"]}},
					"unknown":{"name":"unknown"}
				}`)
				if !reflect.DeepEqual(entries, want) {
					t.Fatalf("models: %v", entries)
				}
			case OpenClaw:
				entries := at(config, "models", "providers", cc.ProviderID, "models")
				want := decode(t, `[
					{"id":"auto/vision","name":"auto/vision","reasoning":true,"input":["text","image"],
					 "compat":{"supportsTools":true,"supportedReasoningEfforts":["none","low","high"],"reasoningEffortMap":{"off":"none"}}},
					{"id":"budget","name":"budget","reasoning":true,"input":["text"],"compat":{"supportsTools":false,"supportsReasoningEffort":false}},
					{"id":"unknown","name":"unknown"}
				]`)
				if !reflect.DeepEqual(entries, want) {
					t.Fatalf("models: %v", entries)
				}
			case Crush:
				entries := at(config, "providers", "local-chat", "models")
				if at(item(entries, 0), "reasoning", "thinking") != "toggleable" ||
					!reflect.DeepEqual(at(item(entries, 0), "reasoning", "effort_levels"), decode(t, `[{"value":"low","display":"Low"},{"value":"high","display":"High"}]`)) ||
					at(item(entries, 0), "capabilities", "vision") != true || at(item(entries, 1), "reasoning", "thinking") != "always" ||
					at(item(entries, 2), "reasoning", "thinking") != "never" {
					t.Fatalf("Crush entries: %v", entries)
				}
			case MiniMaxCode:
				entries := at(config, "custom_provider", "local-chat", "models")
				if at(entries, "auto/vision", "tool_call") != true || at(entries, "budget", "tool_call") != false || at(entries, "unknown", "tool_call") != nil ||
					!reflect.DeepEqual(at(entries, "auto/vision", "modalities", "output"), []any{"text"}) {
					t.Fatalf("MiniMax entries: %v", entries)
				}
			case DimAgent, ZCode, QoderCLI, Zed:
				entries := at(config, "providers", "local-chat", "models")
				if client == Zed {
					entries = at(config, "language_models", "openai_compatible", "AstrLink", "available_models")
				}
				if client == ZCode {
					entries = at(config, "config", "modelConfigRules", "providerModelRules")
				}
				// These clients historically enable tools when no facts exist.
				for i, want := range []bool{true, false, true} {
					entry := item(entries, i)
					got := at(entry, "capabilities", "tools")
					switch client {
					case DimAgent:
						got = at(entry, "capabilities", "toolCalling")
					case ZCode:
						got = at(entry, "config", "properties", "supportsToolCall")
					}
					if got != want {
						t.Fatalf("tool support for model %d: got %v, want %t", i, got, want)
					}
				}
			case QwenCode:
				entries := at(config, "modelProviders", "openai").([]any)
				if !reflect.DeepEqual(at(entries[0], "generationConfig", "modalities"), decode(t, `{"image":true,"pdf":true}`)) ||
					at(entries[1], "generationConfig") != nil || at(entries[2], "generationConfig") != nil {
					t.Error("unexpected input modalities")
				}
			case KimiCode:
				entries := at(config, "models")
				if !reflect.DeepEqual(at(entries, "astrlink/auto/vision", "capabilities"), []any{"thinking", "image_in", "tool_use"}) ||
					!reflect.DeepEqual(at(entries, "astrlink/budget", "capabilities"), []any{"thinking"}) ||
					at(entries, "astrlink/budget", "support_efforts") != nil || at(entries, "astrlink/unknown", "capabilities") != nil {
					t.Error("unexpected model capabilities")
				}
			case Chatbox:
				entries := at(config, "settings", "providers", "local-chat", "models").([]any)
				for i, want := range [][]any{{"tool_use", "reasoning", "vision"}, {"reasoning"}, {"tool_use"}} {
					if got := at(entries[i], "capabilities"); !reflect.DeepEqual(got, want) {
						t.Errorf("model %d: %v, want %v", i, got, want)
					}
				}
			}
		})
	}
}

func TestAConfigPastedFromTheManualSetupNamesItsToken(t *testing.T) {
	home := scratchHome(t)
	url := origin + "/"
	state := func(client cc.Client, url string, tokens cc.Tokens) (cc.State, *string, cc.CurrentModels) {
		t.Helper()
		statuses, err := cc.StatusOf(home, []cc.Client{client}, url, tokens)
		if err != nil {
			t.Fatal(err)
		}
		return statuses[0].State, statuses[0].TokenID, statuses[0].Models
	}
	for _, tc := range []struct {
		client cc.Client
		file   string
		models []cc.Field
	}{
		{Claude, ".claude/settings.json", nil},
		{Codex, ".codex/config.toml", codexModels()},
	} {
		path := filepath.Join(home.Dir(), tc.file)
		paste := func(token string) {
			t.Helper()
			connection := connection(tc.models)
			connection.Token = token
			files, err := cc.Snippet(tc.client, home, connection, cc.Catalog{})
			if err != nil {
				t.Fatal(err)
			}
			wantFiles := 1
			if tc.client.ID() == Codex.ID() {
				wantFiles = 2
			}
			if len(files) != wantFiles {
				t.Fatalf("%s: %d snippet files", tc.client, len(files))
			}
			for _, file := range files {
				target := filepath.Join(filepath.Dir(path), filepath.Base(file.Path))
				if err := os.WriteFile(target, []byte(file.Contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		paste(token)
		found, tokenID, current := state(tc.client, url, tokens())
		if found != cc.Manual || tokenID == nil || *tokenID != "token_01" {
			t.Fatalf("%s: %s %v", tc.client, found, tokenID)
		}
		text, _ := readFile(t, path)
		currentFiles := texts(text)
		if tc.client.ID() == Codex.ID() {
			catalog, exists := readFile(t, filepath.Join(filepath.Dir(path), CodexCatalogFilename))
			if exists {
				currentFiles = append(currentFiles, &catalog)
			} else {
				currentFiles = append(currentFiles, nil)
			}
		}
		if want := cc.CurrentModelsOf(tc.client, currentFiles); !reflect.DeepEqual(current, want) {
			t.Fatalf("%s: models %+v, want %+v", tc.client, current, want)
		}
		// Writing over it is a plain write: nothing to confirm.
		if asked := writeAt(t, home, tc.client, connection(tc.models), false); asked != nil {
			t.Fatalf("%s: asked %+v", tc.client, asked)
		}
		if found, _, _ := state(tc.client, url, tokens()); found != cc.Configured {
			t.Fatalf("%s: %s after the write", tc.client, found)
		}
		// Removing it brings back what the user pasted.
		removeAt(t, home, tc.client)
		if found, _, _ := state(tc.client, url, tokens()); found != cc.Manual {
			t.Fatalf("%s: %s after the removal", tc.client, found)
		}

		// A token whose hint no gateway token has, or a hint two tokens
		// share, names none.
		paste(otherToken)
		if found, tokenID, current := state(tc.client, url, tokens()); found != cc.NotConfigured || tokenID != nil || !reflect.DeepEqual(current, cc.CurrentModels{}) {
			t.Fatalf("%s: %s %v %+v with another token", tc.client, found, tokenID, current)
		}
		paste(token)
		twice := cc.Tokens{"token_01": cc.TokenHint(token), "token_02": cc.TokenHint(token)}
		if found, _, _ := state(tc.client, url, twice); found != cc.NotConfigured {
			t.Fatalf("%s: %s with a shared hint", tc.client, found)
		}
		// Another port is another gateway's.
		if found, _, _ := state(tc.client, "http://127.0.0.1:9000/", tokens()); found != cc.NotConfigured {
			t.Fatalf("%s: %s on another port", tc.client, found)
		}
		// A changed connection key is not what the manual setup shows.
		text, _ = readFile(t, path)
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, token, token+"x")), 0o600); err != nil {
			t.Fatal(err)
		}
		if found, _, _ := state(tc.client, url, tokens()); found != cc.NotConfigured {
			t.Fatalf("%s: %s with a changed token", tc.client, found)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTokensMatchOnlyOneHint(t *testing.T) {
	tokens := cc.Tokens{"token_01": cc.TokenHint(token), "token_02": cc.TokenHint(otherToken)}
	if id, ok := tokens.Matching(otherToken); !ok || id != "token_02" {
		t.Fatalf("matching %q %v", id, ok)
	}
	if _, ok := (cc.Tokens{"a": cc.TokenHint(token), "b": cc.TokenHint(token)}).Matching(token); ok {
		t.Fatal("a shared hint matched")
	}
	if _, ok := tokens.Matching("abc"); ok {
		t.Fatal("a short token matched")
	}
}

func TestAConfirmationShowsEachReplacedValueBeforeAndAfter(t *testing.T) {
	home := scratchHome(t)
	settings := `{"env": {
		"ANTHROPIC_BASE_URL": "https://me:pw@relay.example/v1?key=abc",
		"ANTHROPIC_AUTH_TOKEN": "sk-relay-0123456789",
		"ANTHROPIC_MODEL": "relay-opus",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL": "relay-haiku",
		"ANTHROPIC_CUSTOM_HEADERS": "{\"x\": 1}"
	}}`
	if err := os.WriteFile(filepath.Join(home.Dir(), ".claude/settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	confirmation := writeAt(t, home, Claude, connection(models("model", "main-route")), false)
	if confirmation == nil {
		t.Fatal("expected a confirmation")
	}
	type row struct {
		key           string
		current, next string
		removed       bool
	}
	text := func(value *string) string {
		if value == nil {
			return "<nil>"
		}
		return *value
	}
	var shown []row
	for _, key := range confirmation.Keys {
		shown = append(shown, row{key.Key, text(key.Current), text(key.Next), key.Removed})
	}
	masked := token[:4] + "…" + token[len(token)-3:]
	want := []row{
		// An address drops what may carry a credential.
		{"env.ANTHROPIC_BASE_URL", "https://relay.example/v1", Claude.BaseURL(origin), false},
		{"env.ANTHROPIC_AUTH_TOKEN", "sk-r…789", masked, false},
		{"env.ANTHROPIC_MODEL", "relay-opus", "main-route", false},
		// A tier the write leaves empty goes; an object shows as nothing.
		{"env.ANTHROPIC_DEFAULT_HAIKU_MODEL", "relay-haiku", "<nil>", true},
		{"env.ANTHROPIC_CUSTOM_HEADERS", "<nil>", "<nil>", true},
	}
	if !reflect.DeepEqual(shown, want) {
		t.Fatalf("shown %+v\nwant  %+v", shown, want)
	}
	all := fmt.Sprintf("%+v", shown)
	for _, secret := range []string{"sk-relay-0123456789", token, "pw", "abc"} {
		if strings.Contains(all, secret) {
			t.Fatalf("%q shown: %s", secret, all)
		}
	}
}

func TestClientRatesAndLimitsRoundTripWithoutConflicts(t *testing.T) {
	cost := &contract.ModelCost{ModelRates: contract.ModelRates{
		Input: cc.Some(2.5), Output: cc.Some(15.0), CacheRead: cc.Some(0.0),
	}}
	details := cc.Catalog{"alias.v1": {
		Cost: cost, HasReasoning: true, ReasoningKnown: true, Reasoning: []string{"none", "high"}, ToolCall: cc.Some(false),
		Input: []string{"text", "image"}, InputTokens: cc.Some(uint64(18000)), ContextWindow: cc.Some(uint64(24000)), MaxTokens: cc.Some(uint64(4000)),
	}}
	for _, client := range []cc.Client{Aider, Pi, Crush, OpenClaw, Goose, MistralVibe, MiniMaxCode} {
		t.Run(client.ID(), func(t *testing.T) {
			c := listed(models("model", "alias.v1"), "alias.v1")
			plan := planWriteWith(t, client, make([]*string, len(client.Files())), c, details, nil)
			again := planWriteWith(t, client, texts(plan.Contents...), c, details, plan.Record)
			if len(again.Conflicts) != 0 || !reflect.DeepEqual(again.Contents, plan.Contents) {
				t.Fatalf("repeat write conflicts %v or changed content", again.Conflicts)
			}
			switch client {
			case Aider:
				m := at(decode(t, plan.Contents[1]), "openai/alias.v1")
				if at(m, "input_cost_per_token") != decode(t, "0.0000025") || at(m, "max_input_tokens") != number(18000) {
					t.Fatal(m)
				}
			case Pi:
				m := item(piList(t, plan.Contents[0]), 0)
				if !reflect.DeepEqual(at(m, "cost"), decode(t, `{"input":2.5,"output":15.0,"cacheRead":0.0,"cacheWrite":0}`)) {
					t.Fatal(m)
				}
			case Crush:
				m := item(at(decode(t, plan.Contents[0]), "providers", "local-chat", "models"), 0)
				if !reflect.DeepEqual(at(m, "pricing"), decode(t, `{"input":2.5,"output":15.0,"cache_hit":0.0}`)) {
					t.Fatal(m)
				}
			case OpenClaw:
				m := item(at(jsonc(t, plan.Contents[0]), "models", "providers", "astrlink", "models"), 0)
				if at(m, "cost", "cacheRead") != decode(t, "0.0") || at(m, "cost", "input") != decode(t, "2.5") {
					t.Fatal(m)
				}
			case Goose:
				m := item(at(decode(t, plan.Contents[1]), "models"), 0)
				if at(m, "input_token_cost") != decode(t, "0.0000025") || at(m, "supports_vision") != true {
					t.Fatal(m)
				}
			case MistralVibe:
				if text := plan.Contents[0]; !strings.Contains(text, "output_price = 15\n") || !strings.Contains(text, `thinking_levels = ["off", "high"]`) {
					t.Fatal("Vibe lost rates or thinking levels")
				}
			case MiniMaxCode:
				m := at(yamlValue(t, plan.Contents[0]), "custom_provider", "local-chat", "models", "alias.v1")
				if at(m, "limit", "input") != number(18000) || at(m, "tool_call") != false {
					t.Fatal(m)
				}
			}
		})
	}
}
