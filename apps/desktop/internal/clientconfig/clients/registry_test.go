package clients

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
)

func TestTheCatalogListsEveryClientInTheDialogsOrder(t *testing.T) {
	var ids []string
	for _, client := range cc.All() {
		ids = append(ids, client.ID())
	}
	sameStrings(t, ids, "claude", "claude_desktop", "codex", "gemini", "opencode", "openclaw", "pi", "workbuddy", "codebuddy",
		"deepseek_harness", "qwen_code", "kimi_code", "grok_build", "droid", "copilot_cli", "vscode_copilot",
		"kilo_code", "crush", "cline", "zed", "goose", "mistral_vibe", "codewhale", "reasonix", "dimagent", "zcode",
		"minimax_code", "step_code", "aider", "chatbox", "qoder_cli", "trae_cli")
	if _, ok := cc.Find("pair"); !ok {
		t.Fatal("the test-only client is unknown")
	}
}

func TestCatalogCapabilitiesMatchTokenWriters(t *testing.T) {
	for c := range clientcatalog.All() {
		_, hasWriter := cc.Find(c.ID)
		expectsWriter := c.Token != nil && (c.Token.Kind == "file" || c.Token.Kind == "paste")
		if hasWriter != expectsWriter {
			t.Errorf("%s: registered token writer = %v, want %v", c.ID, hasWriter, expectsWriter)
		}
	}
}

func TestEveryModelListCountsTheDefault(t *testing.T) {
	list := make([]string, cc.MaxListedModels)
	for i := range list {
		list[i] = "route-" + strconv.Itoa(i)
	}
	for _, client := range cc.All() {
		if !client.ListsModels() {
			continue
		}
		if _, err := cc.Select(&cc.Models{Model: some("extra"), Models: list}, client); err == nil {
			t.Errorf("%s accepted a 501st model", client)
		}
		chosen, err := cc.Select(&cc.Models{Model: &list[0], Models: list}, client)
		if err != nil || len(chosen.List) != cc.MaxListedModels {
			t.Errorf("%s rejected a full list including the default: %v", client, err)
		}
	}
}

type limitGateway struct{ networkGateway }

func (*limitGateway) ResolveModels(_ context.Context, query contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	return map[string]json.RawMessage{"auto/large": json.RawMessage(`{"context_tokens":200000,"output_tokens":64000,"streaming":true,"tool_call":false,"input":["text","image"]}`)}, nil
}

func TestSingleModelClientsReceiveLimitsDuringSetup(t *testing.T) {
	home := scratchHome(t)
	mkdir(t, home.Dir(), ".cline")
	mkdir(t, home.Dir(), ".codewhale")
	gateway := &limitGateway{}
	gateway.inferenceURL = origin
	selection := &cc.Models{Model: some("auto/large")}
	items := []cc.ApplyItem{
		{Client: Cline, Action: cc.ActionWrite, Models: selection},
		{Client: CodeWhale, Action: cc.ActionWrite, Models: selection},
	}
	result, err := cc.Apply(t.Context(), gateway, &agents.Homes{Host: home.Dir()}, some("token_01"), origin, items, false)
	if err != nil || len(result.Results) != 2 || !result.Results[0].OK || !result.Results[1].OK {
		t.Fatalf("apply: %+v, %v", result, err)
	}
	settings := at(clineFileValue(t, home), "providers", "openai-compatible", "settings")
	if at(settings, "contextWindow") != number(200_000) || at(settings, "maxTokens") != number(64_000) {
		t.Error("Cline did not receive the model's context and output limits")
	}
	if !reflect.DeepEqual(at(settings, "capabilities"), []any{"streaming", "vision"}) {
		t.Fatalf("Cline capabilities: %v", at(settings, "capabilities"))
	}
	text, _ := readFile(t, codeWhaleFile(home))
	if at(tomlValue(t, text), "providers", "local-gateway", "model_context_windows", "auto/large") != number(200_000) {
		t.Error("Codewhale did not receive the selected model's context window")
	}
}

func TestInvalidModelSettingsOnlyDisableTheirOwnClient(t *testing.T) {
	home := scratchHome(t)
	mkdir(t, OpenCode.Dir(home, ""))
	writeAt(t, home, Claude, connection(nil), false)
	writeAt(t, home, Codex, connection(codexModels()), false)
	path := Codex.ConfigPaths(home, "", nil)[0]
	config, _ := readFile(t, path)
	writeFile(t, path, "model_reasoning_effort = \"x-high\"\n"+config)

	// Recreate a legacy full list plus its separate default, then an
	// external edit that would exceed the largest supported status.
	list := make([]string, cc.MaxListedModels+2)
	for i := range list {
		list[i] = "route-" + strconv.Itoa(i)
	}
	writeAt(t, home, OpenCode, listed(models("model", list[0]), list[:len(list)-1]...), false)
	if s := statusOf(t, home, OpenCode, origin); s.State != cc.Configured || len(s.Models.Models) != cc.MaxListedModels+1 {
		t.Fatal("a legacy list must stay available for editing")
	}
	writeAt(t, home, OpenCode, listed(models("model", list[0]), list...), true)
	got, err := cc.StatusOf(home, []cc.Client{Claude, Codex, OpenCode}, origin, tokens())
	if err != nil || len(got) != 3 || got[0].State != cc.Configured {
		t.Fatalf("lost the valid client: %v, %v", got, err)
	}
	for _, status := range got[1:] {
		if status.State != cc.Invalid || status.Models.ReasoningEffort != nil || len(status.Models.Models) != 0 {
			t.Errorf("%s returned unusable models in state %s", status.Client, status.State)
		}
	}
}
