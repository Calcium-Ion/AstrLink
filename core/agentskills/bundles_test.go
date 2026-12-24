package agentskills

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortableArchive(t *testing.T) {
	w := httptest.NewRecorder()
	Download(w, httptest.NewRequest("GET", DownloadPath, nil))
	zipFile, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zipFile.File) != 3 {
		t.Fatal("unexpected skill archive")
	}
	for _, name := range []string{"SKILL.md", "manifest.json", "references/shapes.md"} {
		file, err := zipFile.Open(Placeholder + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(file)
		file.Close()
		expected, e := os.ReadFile(filepath.Join("..", "..", "agent-bundle", Placeholder, name))
		if err != nil || e != nil || !bytes.Equal(data, expected) {
			t.Fatalf("mismatch for %s", name)
		}
	}
}

func TestPortableDelegatePolicy(t *testing.T) {
	home := t.TempDir()
	path, err := Install(home, Delegate, "pi", "my-server")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "Use the `caller` approval policy.") || !strings.Contains(string(data), "astrlink-acp --remote my-server watch TASK") || !strings.Contains(string(data), "--project PROJECT --async") {
		t.Fatal("missing remote async instructions")
	}
	if _, err := InstallWithPolicy(home, Delegate, "pi", "other", "always"); err == nil {
		t.Fatal("unsupported approval mode")
	}
	if _, err := InstallWithPolicy(home, Placeholder, "codex", "", "caller"); err == nil {
		t.Fatal("unrelated skill accepted policy")
	}
}

func TestOiDelegationAndPrivacySkills(t *testing.T) {
	home := t.TempDir()
	shared := filepath.Join(home, ".agents", "skills")
	path, err := Install(home, Delegate, "oi", "lab")
	if err != nil || path != filepath.Join(shared, "acp-delegate-lab") {
		t.Fatalf("remote oi install: %s %v", path, err)
	}
	data, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "--caller oi") ||
		!strings.Contains(string(data), "astrlink-acp --remote lab watch TASK --once") ||
		!strings.Contains(string(data), "Use the `caller` approval policy.") {
		t.Fatal("missing oi delegation instructions")
	}
	if dir, err := Install(home, Placeholder, "oi", ""); err != nil || dir != filepath.Join(shared, Placeholder) {
		t.Fatalf("oi privacy skill: %s %v", dir, err)
	}
}

func TestAntigravityPortableDelegate(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".gemini", "antigravity-cli", "skills")
	path, err := InstallWithPolicy(home, Delegate, "agy", "lab", "manual")
	if err != nil || path != filepath.Join(root, "acp-delegate-lab") {
		t.Fatalf("remote agy install: %s %v", path, err)
	}
	data, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "--caller agy") ||
		!strings.Contains(string(data), "astrlink-acp --remote lab wait TASK") ||
		!strings.Contains(string(data), "Use the `manual` approval policy.") {
		t.Fatalf("missing agy delegation instructions: %v", err)
	}
	if dir, err := Install(home, Placeholder, "agy", ""); err != nil || dir != filepath.Join(root, Placeholder) {
		t.Fatalf("agy privacy skill: %s %v", dir, err)
	}
}

func TestSharedPortableDelegate(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	path, err := InstallWithPolicy(home, Delegate, "codex", "team", "caller")
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"caller", "manual", "ask"} {
		if dir, err := InstallWithPolicy(home, Delegate, "pi", "team", policy); err != nil || dir != path {
			t.Fatalf("reusing shared installation: %s %v", dir, err)
		}
		if _, err := Install(home, Delegate, "codex", "team"); err != nil {
			t.Fatalf("reinstall without a policy must preserve %s: %v", policy, err)
		}
		text, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
		if err != nil || !strings.Contains(string(text), "Use the `"+policy+"` approval policy.") {
			t.Fatal("approval setting not applied")
		}
	}
	file := filepath.Join(path, "SKILL.md")
	if err := os.WriteFile(file, []byte("user edits"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallWithPolicy(home, Delegate, "pi", "team", "manual"); err == nil {
		t.Fatal("accepted a modified shared skill")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "user edits" {
		t.Fatal("lost local changes")
	}
}

func TestInstallPortableSkills(t *testing.T) {
	home := t.TempDir()
	dir, err := Install(home, Placeholder, "pi", "")
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(home, ".agents", "skills", Placeholder) {
		t.Fatal(dir)
	}
	if _, err := Install(home, Placeholder, "codex", ""); err == nil {
		t.Fatal("overwrote shared skill")
	}
	if _, err := Install(home, "astrlink-debug", "pi", ""); err == nil {
		t.Fatal("debug skill exposed")
	}
	local, err := Install(home, Delegate, "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(local, "SKILL.md")); err != nil || !strings.Contains(string(text), "Use the `caller` approval policy.") {
		t.Fatal("new local delegation skills must default to caller review")
	}
	dir, err = Install(home, Delegate, "claude", "work")
	if err != nil {
		t.Fatal(err)
	}
	if dir == local || filepath.Base(dir) != "acp-delegate-work" {
		t.Fatal("remote and local skills must coexist")
	}
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "name: acp-delegate-work\n") || strings.Contains(string(data), "{{ACP_CLI}}") || !strings.Contains(string(data), "astrlink-acp --remote work list") {
		t.Fatal("remote profile not rendered")
	}
}
