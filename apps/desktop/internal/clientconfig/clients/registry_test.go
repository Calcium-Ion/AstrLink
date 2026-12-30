package clients

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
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
