package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexDelegateOnlyInstallAndRemoval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing *string
		full     bool
	}{
		{"remove", nil, false},
		{"uninstall", nil, true},
		{"empty user file", ptr(""), false},
		{"user text", ptr("My instructions.\n"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newContext(t.TempDir())
			home := ctx.local()
			mustMkdir(t, home.CodexDir())
			mustWrite(t, ctx.CLISource, "launcher")
			path := codexAgentsPath(home)
			if tc.existing != nil {
				mustWrite(t, path, *tc.existing)
			}
			for range 2 {
				if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolCodex}); err != nil {
					t.Fatal(err)
				}
				raw := mustRead(t, path)
				if strings.Count(raw, "<!-- acp-delegate-hint:begin -->") != 1 ||
					!strings.Contains(raw, "follow the `acp-delegate` skill.") ||
					strings.Contains(raw, ctx.Home) || strings.Contains(strings.ToLower(raw), "astrlink") ||
					strings.Contains(raw, codexGuardBegin) || pathExists(codexRulesPath(home)) {
					t.Fatalf("unexpected Codex instructions: %s", raw)
				}
				record, err := readHostGuards(ctx.Home)
				if err != nil || record.Codex != nil || record.CodexDelegate == nil || record.CodexDelegate.CreatedFile != (tc.existing == nil) {
					t.Fatalf("unexpected ownership: %+v %v", record, err)
				}
			}
			if tc.full {
				if err := Uninstall(ctx); err != nil {
					t.Fatal(err)
				}
			} else if err := RemoveDelegate(ctx, ToolCodex); err != nil {
				t.Fatal(err)
			}
			if pathExists(hostGuardsPath(ctx.Home)) || pathExists(path) != (tc.existing != nil) ||
				tc.existing != nil && mustRead(t, path) != *tc.existing {
				t.Fatal("uninstall did not restore the user's files")
			}
		})
	}
}

func TestCodexDelegatePreservesDebugAndUserText(t *testing.T) {
	ctx := installedCodexContext(t)
	path := codexAgentsPath(ctx.local())
	before := "My instructions.\n\n" + mustRead(t, path)
	mustWrite(t, path, before)
	if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolCodex}); err != nil {
		t.Fatal(err)
	}
	record, err := readHostGuards(ctx.Home)
	if err != nil || record.CodexDelegate == nil || record.CodexDelegate.CreatedFile {
		t.Fatalf("delegate claimed the debug file: %+v %v", record, err)
	}
	if err := RemoveDelegate(ctx, ToolCodex); err != nil {
		t.Fatal(err)
	}
	record, err = readHostGuards(ctx.Home)
	if err != nil || record.Codex == nil || !record.CodexRules || record.CodexDelegate != nil || mustRead(t, path) != before {
		t.Fatalf("unexpected remaining guards: %+v %v", record, err)
	}
	if err := Uninstall(ctx); err != nil || mustRead(t, path) != "My instructions.\n" {
		t.Fatalf("user instructions not preserved: %v", err)
	}
}

func TestCodexDelegateRefreshRequiresExistingHint(t *testing.T) {
	ctx := installedCodexContext(t)
	home := ctx.local()
	path := codexAgentsPath(home)
	before := mustRead(t, path)
	mustMkdir(t, filepath.Join(ctx.Home, ".pi"))
	if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolPi}); err != nil {
		t.Fatal(err)
	}
	sync := func() {
		t.Helper()
		if err := SyncInstalledSkills(home); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	record, err := readHostGuards(ctx.Home)
	if err != nil || record.CodexDelegate != nil || mustRead(t, path) != before {
		t.Fatalf("startup selected Codex without permission: %+v %v", record, err)
	}
	want := before + "\n" + codexDelegateBlock() + "\n"
	mustWrite(t, path, before+"\n<!-- astrlink-acp-delegate:begin -->\nOld hint\n<!-- astrlink-acp-delegate:end -->\n")
	sync()
	if mustRead(t, path) != want {
		t.Fatal("did not migrate existing legacy hint")
	}
	mustWrite(t, path, strings.Replace(want, "## `acpl`", "## Old hint", 1))
	sync()
	if mustRead(t, path) != want {
		t.Fatal("stale hint was not refreshed")
	}
	mustWrite(t, path, before)
	sync()
	if mustRead(t, path) != before {
		t.Fatal("startup restored a manually removed hint")
	}
}

func TestDelegateWithoutCodexLeavesCodexAlone(t *testing.T) {
	ctx := newContext(t.TempDir())
	allDirs(t, ctx.Home)
	mustWrite(t, ctx.CLISource, "launcher")
	path := codexAgentsPath(ctx.local())
	mustWrite(t, path, "My instructions.\n")
	for _, id := range []AgentToolID{ToolPi, ToolDsh, ToolOi, ToolClaude, ToolGrok, ToolCursor} {
		if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{id}); err != nil {
			t.Fatal(err)
		}
		if err := SyncInstalledSkills(ctx.local()); err != nil {
			t.Fatal(err)
		}
		if mustRead(t, path) != "My instructions.\n" || pathExists(hostGuardsPath(ctx.Home)) {
			t.Fatalf("%s changed Codex configuration", id)
		}
	}
}

func TestCodexDelegateInstalledBeforeDebug(t *testing.T) {
	ctx := newContext(t.TempDir())
	mustMkdir(t, ctx.local().CodexDir())
	mustWrite(t, ctx.CLISource, "launcher")
	for _, skill := range []AgentSkillID{SkillACPDelegate, SkillAstrlinkDebug} {
		if _, err := installLocal(ctx, []AgentSkillID{skill}, []AgentToolID{ToolCodex}); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveDelegate(ctx, ToolCodex); err != nil {
		t.Fatal(err)
	}
	path := codexAgentsPath(ctx.local())
	if raw := mustRead(t, path); !strings.Contains(raw, codexGuardBegin) || strings.Contains(raw, "acp-delegate") {
		t.Fatalf("unexpected instructions: %s", raw)
	}
	if err := Uninstall(ctx); err != nil || pathExists(path) {
		t.Fatalf("failed to clean up the installer-created file: %v", err)
	}
}

func TestCodexDelegatePreflight(t *testing.T) {
	for _, kind := range []string{"directory", "dangling"} {
		t.Run(kind, func(t *testing.T) {
			ctx := newContext(t.TempDir())
			allDirs(t, ctx.Home)
			mustWrite(t, ctx.CLISource, "launcher")
			path := codexAgentsPath(ctx.local())
			if kind == "directory" {
				mustMkdir(t, path)
			} else if err := os.Symlink(filepath.Join(ctx.Home, "missing"), path); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolPi, ToolCodex}); err == nil {
				t.Fatal("installed a skill with a broken instructions target")
			}
			if err := installCodexDelegate(ctx.local()); err == nil {
				t.Fatal("recorded a broken instructions target")
			}
			for _, file := range []string{canonicalSkillDir(ctx.Home, delegateBundle), hostGuardsPath(ctx.Home), receiptPath(ctx.Home), acpBinaryDest(ctx.Home)} {
				if pathExists(file) {
					t.Fatalf("left partial install at %s", file)
				}
			}
		})
	}
}

func TestCodexInstructionsRejectConcurrentChange(t *testing.T) {
	path := codexAgentsPath(Local(t.TempDir()))
	mustWrite(t, path, "user edit")
	for _, expected := range []*string{nil, ptr("old")} {
		if err := writeCodexInstructions(path, expected, "replacement"); err == nil || mustRead(t, path) != "user edit" {
			t.Fatalf("stale write did not protect user edit: %v", err)
		}
	}
}

func installedDelegateContext(t *testing.T) *InstallContext {
	t.Helper()
	ctx := newContext(t.TempDir())
	allDirs(t, ctx.Home)
	mustWrite(t, ctx.CLISource, "launcher")
	if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolCodex}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestCodexDelegateRemovalPreservesUnmarkedEmptyFile(t *testing.T) {
	for _, full := range []bool{false, true} {
		ctx := installedDelegateContext(t)
		path := codexAgentsPath(ctx.local())
		mustWrite(t, path, "")
		var err error
		if full {
			err = Uninstall(ctx)
		} else {
			err = RemoveDelegate(ctx, ToolCodex)
		}
		if err != nil || mustRead(t, path) != "" {
			t.Fatalf("unmarked empty file lost: %v", err)
		}
	}
}

func TestRemoveSharedDelegateCleansCodexHint(t *testing.T) {
	for _, id := range []AgentToolID{ToolPi, ToolOi, ToolDsh} {
		ctx := installedDelegateContext(t)
		path := codexAgentsPath(ctx.local())
		mustWrite(t, path, "User text.\n\n"+mustRead(t, path))
		if err := RemoveDelegate(ctx, id); err != nil {
			t.Fatal(err)
		}
		if pathExists(canonicalSkillDir(ctx.Home, delegateBundle)) || pathExists(hostGuardsPath(ctx.Home)) || mustRead(t, path) != "User text.\n" {
			t.Fatalf("%s left a shared skill or hint", id)
		}
	}
}

func TestRemoveSharedDelegateProtectsEditsAndRollsBack(t *testing.T) {
	ctx := installedDelegateContext(t)
	path := codexAgentsPath(ctx.local())
	hint := mustRead(t, path)
	skill := filepath.Join(canonicalSkillDir(ctx.Home, delegateBundle), "SKILL.md")
	original := mustRead(t, skill)
	mustWrite(t, skill, "user edit")
	if err := RemoveDelegate(ctx, ToolPi); err == nil || mustRead(t, path) != hint || mustRead(t, skill) != "user edit" {
		t.Fatal("edited skill or its hint was removed")
	}
	mustWrite(t, skill, original)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, path)
	if err := RemoveDelegate(ctx, ToolPi); err == nil || mustRead(t, skill) != original || !pathExists(hostGuardsPath(ctx.Home)) {
		t.Fatal("failed cleanup did not restore the skill")
	}
}

func TestRemoveReadOnlySharedDelegateKeepsHint(t *testing.T) {
	ctx := installedDelegateContext(t)
	dir := canonicalSkillDir(ctx.Home, delegateBundle)
	path := codexAgentsPath(ctx.local())
	hint := mustRead(t, path)
	if err := os.Chmod(dir, 0500); err != nil {
		t.Skipf("cannot make directory read-only: %v", err)
	}
	defer os.Chmod(dir, 0700)
	if f, err := os.CreateTemp(dir, ".probe-*"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("directory remains writable on this system")
	}
	if err := RemoveDelegate(ctx, ToolPi); err == nil || mustRead(t, path) != hint || !pathExists(dir) {
		t.Fatal("removed hint for a protected shared skill")
	}
}
