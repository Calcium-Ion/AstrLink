package acplink

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

func testLauncher(t *testing.T, home string) StdioLauncher {
	t.Helper()
	path := filepath.Join(home, ".astrlink", "acp", "astrlink-acp")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return StdioLauncher{Path: path, Instance: "default"}
}

func writeSettings(t *testing.T, home string, editor EditorID, text string) string {
	t.Helper()
	path := SettingsPath(home, editor)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readValue(t *testing.T, path string, editor EditorID) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := format.ParseJSON(string(data), settingsFormat(editor))
	if err != nil {
		t.Fatal(err)
	}
	value, _ := doc.Value()
	return value.(map[string]any)
}

func TestApplyCreatesZedSettingsAndReadsThemBack(t *testing.T) {
	home := t.TempDir()
	launcher := testLauncher(t, home)
	change, err := Apply(home, Zed, launcher, []Route{{ID: "codex", Name: "Codex"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !change.Changed || change.Backup != "" || !reflect.DeepEqual(change.Lines, []EditorLine{{Kind: "add", Name: "Codex · AstrLink", Route: "codex"}}) {
		t.Fatalf("change = %+v", change)
	}
	servers := readValue(t, change.Path, Zed)["agent_servers"].(map[string]any)
	want := map[string]any{"type": "custom", "command": launcher.Path, "args": []any{"--instance", "default", "stdio", "codex"}}
	if !reflect.DeepEqual(servers["Codex · AstrLink"], want) {
		t.Fatalf("servers = %#v", servers)
	}
	zed := Read(home, launcher)[0]
	if zed.Editor != Zed || !zed.Detected || zed.Invalid != "" || !reflect.DeepEqual(zed.Entries, []EditorEntry{{Name: "Codex · AstrLink", Route: "codex"}}) {
		t.Fatalf("status = %+v", zed)
	}
	again, err := Apply(home, Zed, launcher, []Route{{ID: "codex", Name: "Codex"}}, true)
	if err != nil || again.Changed || again.Lines[0].Kind != "keep" {
		t.Fatalf("second apply = %+v, %v", again, err)
	}
}

func TestApplyKeepsUserSettingsAndOnlyEditsThisInstance(t *testing.T) {
	home := t.TempDir()
	launcher := testLauncher(t, home)
	original := `{
  // my agents
  "theme": "One Dark",
  "agent_servers": {
    "My agent": { "command": "my-agent", "args": ["--acp"] },
    "My Codex": {
      "type": "custom",
      "command": "/old/astrlink-acp",
      "args": ["--instance", "default", "stdio", "codex"],
      "env": { "DEBUG": "1" },
    },
    "Claude · AstrLink": { "type": "custom", "command": "/x/astrlink-acp", "args": ["stdio", "claude"] },
    "Claude · AstrLink Dev": { "type": "custom", "command": "/x/astrlink-acp", "args": ["--instance", "dev", "stdio", "claude"] },
  },
}
`
	path := writeSettings(t, home, Zed, original)
	routes := []Route{{ID: "codex", Name: "Codex"}, {ID: "gemini", Name: "Gemini CLI"}}

	preview, err := Apply(home, Zed, launcher, routes, false)
	if err != nil {
		t.Fatal(err)
	}
	wantLines := []EditorLine{
		{Kind: "context", Name: "My agent"},
		{Kind: "update", Name: "My Codex", Route: "codex"},
		{Kind: "remove", Name: "Claude · AstrLink", Route: "claude"},
		{Kind: "context", Name: "Claude · AstrLink Dev"},
		{Kind: "add", Name: "Gemini CLI · AstrLink", Route: "gemini"},
	}
	if !preview.Changed || !reflect.DeepEqual(preview.Lines, wantLines) {
		t.Fatalf("preview = %+v", preview)
	}
	if data, _ := os.ReadFile(path); string(data) != original {
		t.Fatal("a preview wrote the file")
	}
	stale := Read(home, launcher)[0].Entries
	if len(stale) != 2 || !stale[0].Stale || stale[1].Route != "claude" {
		t.Fatalf("entries = %+v", stale)
	}

	change, err := Apply(home, Zed, launcher, routes, true)
	if err != nil {
		t.Fatal(err)
	}
	if change.Backup != path+BackupSuffix {
		t.Fatalf("backup = %q", change.Backup)
	}
	if backup, _ := os.ReadFile(change.Backup); string(backup) != original {
		t.Fatal("the backup is not the replaced file")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "// my agents") {
		t.Fatalf("comment lost:\n%s", data)
	}
	value := readValue(t, path, Zed)
	servers := value["agent_servers"].(map[string]any)
	codex := servers["My Codex"].(map[string]any)
	if value["theme"] != "One Dark" || codex["command"] != launcher.Path || !reflect.DeepEqual(codex["env"], map[string]any{"DEBUG": "1"}) {
		t.Fatalf("settings = %#v", value)
	}
	if _, ok := servers["Claude · AstrLink"]; ok {
		t.Fatal("a route no longer shared kept its entry")
	}
	if _, ok := servers["Claude · AstrLink Dev"]; !ok {
		t.Fatal("the development instance's entry was removed")
	}
	if len(servers) != 4 {
		t.Fatalf("servers = %#v", servers)
	}
}

func TestApplyRemovingEveryRouteLeavesOtherEntries(t *testing.T) {
	home := t.TempDir()
	launcher := testLauncher(t, home)
	if _, err := Apply(home, Zed, launcher, []Route{{ID: "codex", Name: "Codex"}}, true); err != nil {
		t.Fatal(err)
	}
	change, err := Apply(home, Zed, launcher, nil, true)
	if err != nil || !change.Changed {
		t.Fatalf("change = %+v, %v", change, err)
	}
	if _, ok := readValue(t, change.Path, Zed)["agent_servers"]; ok {
		t.Fatal("an emptied agent_servers remained")
	}
	if empty, err := Apply(t.TempDir(), JetBrains, launcher, nil, true); err != nil || empty.Changed {
		t.Fatalf("an empty change created a file: %+v, %v", empty, err)
	}
}

func TestJetBrainsNamesAndStrictJSON(t *testing.T) {
	home := t.TempDir()
	launcher := StdioLauncher{Path: testLauncher(t, home).Path, Instance: "dev"}
	writeSettings(t, home, JetBrains, `{"default_mcp_settings": {}, "agent_servers": {"Codex · AstrLink Dev": {"command": "codex-acp"}}}`)
	change, err := Apply(home, JetBrains, launcher, []Route{{ID: "codex", Name: "Codex"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if change.Lines[1] != (EditorLine{Kind: "add", Name: "Codex 2 · AstrLink Dev", Route: "codex"}) {
		t.Fatalf("lines = %+v", change.Lines)
	}
	entry := readValue(t, change.Path, JetBrains)["agent_servers"].(map[string]any)["Codex 2 · AstrLink Dev"]
	if !reflect.DeepEqual(entry, map[string]any{"command": launcher.Path, "args": []any{"--instance", "dev", "stdio", "codex"}}) {
		t.Fatalf("entry = %#v", entry)
	}

	writeSettings(t, home, JetBrains, "{ // comment\n}")
	if _, err := Apply(home, JetBrains, launcher, nil, false); err == nil {
		t.Fatal("JetBrains settings with a comment were accepted")
	}
	if status := Read(home, launcher)[1]; status.Invalid == "" || len(status.Entries) != 0 {
		t.Fatalf("status = %+v", status)
	}
}
