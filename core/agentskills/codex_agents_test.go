package agentskills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortableCodexDelegateHint(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	path := filepath.Join(home, ".codex", "AGENTS.md")
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	install := func(profile string) string {
		t.Helper()
		dir, err := Install(home, Delegate, "codex", profile)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, "SKILL.md")
	}
	install("")
	first := read()
	for _, part := range []string{"<!-- acp-delegate-hint:begin -->", "Only when the user mentions `acpl` or `ACP Link`", "follow the `acp-delegate` skill.", "<!-- acp-delegate-hint:end -->"} {
		if !strings.Contains(first, part) {
			t.Fatalf("missing %q in %s", part, first)
		}
	}
	if first != CodexDelegateBlock(Delegate, "", filepath.Join(home, "SKILL.md"))+"\n" || strings.Contains(first, home) || strings.Contains(strings.ToLower(first), "astrlink") {
		t.Fatalf("local hint exposed a path or branding: %s", first)
	}
	install("")
	if read() != first {
		t.Fatal("reinstall changed the hint")
	}
	const user = "Always run tests.\n"
	if err := os.WriteFile(path, []byte(user), 0600); err != nil {
		t.Fatal(err)
	}
	install("")
	if read() != user+"\n"+first {
		t.Fatal("reusing a skill should restore its hint after user instructions")
	}
	for _, profile := range []string{"team", "team_one"} {
		before := read()
		skill := install(profile)
		name := filepath.Base(filepath.Dir(skill))
		raw := read()
		if !strings.Contains(raw, "<!-- acp-delegate-hint-"+name+":begin -->") ||
			!strings.Contains(raw, "remote profile `"+profile+"`") ||
			!strings.Contains(raw, "follow the `"+name+"` skill.") ||
			strings.Contains(raw, home) || strings.Contains(strings.ToLower(raw), "astrlink") ||
			RemoveCodexDelegateHint(raw, name) != before {
			t.Fatalf("remote hint not isolated: %s", raw)
		}
		install(profile)
		if read() != raw {
			t.Fatal("remote reinstall changed the hint")
		}
	}
}

func TestPortableCodexHintScope(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	for _, tool := range []string{"pi", "dsh", "oi", "claude", "cursor", "grok", "agy", "gemini"} {
		if _, err := Install(home, Delegate, tool, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Install(home, Placeholder, "codex", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Codex directory: %v", err)
	}
}

func TestCodexDelegateHintDanglingMarker(t *testing.T) {
	user := "<!-- acp-delegate-hint:begin -->\nKeep this.\n"
	if got := RemoveCodexDelegateHint(user, Delegate); got != user {
		t.Fatalf("removed user text: %q", got)
	}
	raw := MergeCodexDelegateHint(&user, Delegate, strings.Replace(CodexDelegateBlock(Delegate, "", ""), "`acpl`", "`old`", 1))
	raw += "\nMore user text.\n"
	next := MergeCodexDelegateHint(&raw, Delegate, CodexDelegateBlock(Delegate, "", ""))
	if strings.Contains(next, "`old`") || !strings.Contains(next, "`acpl`") ||
		RemoveCodexDelegateHint(next, Delegate) != user+"\nMore user text.\n" {
		t.Fatalf("unsafe replacement: %s", next)
	}
}

func TestPortableCodexDelegateHintSymlink(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "instructions.md")
	if err := os.WriteFile(target, []byte("Keep me.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Install(home, Delegate, "codex", ""); err != nil {
		t.Fatal(err)
	}
	if link, err := os.Readlink(path); err != nil || link != target {
		t.Fatalf("replaced symlink: %s %v", link, err)
	}
	if data, err := os.ReadFile(target); err != nil || !strings.HasPrefix(string(data), "Keep me.\n\n<!-- acp-delegate-hint:begin -->") {
		t.Fatalf("unexpected symlink target: %s %v", data, err)
	}
}

func TestCodexDelegateLegacyHint(t *testing.T) {
	const legacy = "<!-- astrlink-acp-delegate:begin -->\nOld hint\n<!-- astrlink-acp-delegate:end -->"
	const user = "User instructions.\n"
	block := CodexDelegateBlock(Delegate, "", "")
	for _, raw := range []string{user + "\n" + legacy + "\n", user + "\n" + legacy + "\n\n" + block + "\n"} {
		if got := MergeCodexDelegateHint(&raw, Delegate, block); got != user+"\n"+block+"\n" {
			t.Fatalf("legacy hint remains: %s", got)
		}
		if got := RemoveCodexDelegateHint(raw, Delegate); got != user {
			t.Fatalf("legacy removal: %q", got)
		}
	}
}

func TestPortableDelegateCodexHome(t *testing.T) {
	for _, dir := range []string{t.TempDir(), "relative"} {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", dir)
		if _, err := Install(home, Delegate, "codex", ""); err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(home, ".codex")
		} else if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
			t.Fatal("wrote to default Codex home")
		}
		data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
		if err != nil || string(data) != CodexDelegateBlock(Delegate, "", "")+"\n" {
			t.Fatalf("missing hint in %s: %v", dir, err)
		}
	}
}

func TestPortableDelegatePreflight(t *testing.T) {
	for _, kind := range []string{"directory", "dangling", "blocked parent"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			dir := t.TempDir()
			if kind == "blocked parent" {
				dir = filepath.Join(dir, "file")
				if err := os.WriteFile(dir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("CODEX_HOME", dir)
			path := filepath.Join(dir, "AGENTS.md")
			switch kind {
			case "directory":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "dangling":
				if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			if _, err := Install(home, Delegate, "codex", ""); err == nil {
				t.Fatal("accepted unusable instructions path")
			}
			if _, err := os.Stat(filepath.Join(home, ".agents", "skills", Delegate)); !os.IsNotExist(err) {
				t.Fatal("left a partial skill")
			}
		})
	}
}

func TestPortableCodexInstructionsRejectConcurrentChange(t *testing.T) {
	for _, existing := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "AGENTS.md")
		if existing {
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		before, err := readCodexInstructions(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := before.replace(path, "replacement"); err == nil {
			t.Fatal("accepted a stale write")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "edited" {
			t.Fatalf("lost concurrent edit: %q %v", data, err)
		}
	}
}

func TestDelegateManualTaskReview(t *testing.T) {
	text, err := Bundles.ReadFile("bundle/acp-delegate/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"--approval desktop", "--approval web"} {
		if !strings.Contains(string(text), option) {
			t.Fatalf("missing manual review override %s", option)
		}
	}
}

func TestPortableSkillRollsBackFailedHint(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		home := t.TempDir()
		target := filepath.Join(home, Delegate)
		file := filepath.Join(target, "SKILL.md")
		const original = "Use the `manual` approval policy."
		const replacement = "Use the `caller` approval policy."
		writeSkill := func(dir, policy string) {
			t.Helper()
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{"SKILL.md": policy, "manifest.json": "{}"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !fresh {
			writeSkill(target, original)
		}
		stage := filepath.Join(home, "stage")
		writeSkill(stage, replacement)
		path := filepath.Join(home, ".codex", "AGENTS.md")
		if err := PreflightCodexInstructions(path); err != nil {
			t.Fatal(err)
		}
		called := false
		err := publishSkill(stage, target, "caller", fresh, func() error {
			called = true
			if data, err := os.ReadFile(file); err != nil || string(data) != replacement {
				t.Fatalf("policy not installed before hint: %q %v", data, err)
			}
			// Break the destination after the successful preflight.
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			return installCodexDelegateHint(path, Delegate, "")
		})
		if !called || err == nil {
			t.Fatal("expected hint installation to fail")
		}
		if fresh {
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Fatal("failed hint left a new delegation skill")
			}
		} else if data, err := os.ReadFile(file); err != nil || string(data) != original {
			t.Fatalf("shared policy not restored: %q %v", data, err)
		}
	}
}

func TestPortableRollbackKeepsConcurrentChanges(t *testing.T) {
	for _, name := range []string{"SKILL.md", "manifest.json", "extra.txt"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			target := filepath.Join(home, Delegate)
			stage := filepath.Join(home, "stage")
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"SKILL.md": "skill", "manifest.json": "{}"}
			for file, text := range want {
				if err := os.WriteFile(filepath.Join(stage, file), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			hintErr := errors.New("hint failed")
			err := publishSkill(stage, target, "caller", true, func() error {
				want[name] = "concurrent edit"
				if err := os.WriteFile(filepath.Join(target, name), []byte(want[name]), 0600); err != nil {
					t.Fatal(err)
				}
				return hintErr
			})
			if !errors.Is(err, hintErr) {
				t.Fatalf("missing hint error: %v", err)
			}
			for file, text := range want {
				if got, err := os.ReadFile(filepath.Join(target, file)); err != nil || string(got) != text {
					t.Fatalf("rollback changed %s: %q %v", file, got, err)
				}
			}
		})
	}
}
