package agents

import (
	"errors"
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
	if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolCodex}); err != nil {
		t.Fatal(err)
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
			if _, err := installCodexDelegate(ctx.local()); err == nil {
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

func TestCodexDelegateRollbackOnGuardFailure(t *testing.T) {
	for _, tc := range []struct {
		name           string
		existing       *string
		shared, reused bool
	}{
		{"fresh", nil, false, false},
		{"restore user file", ptr("Keep these instructions.\n\n"), false, false},
		{"shared with Pi", nil, true, false},
		{"existing skill", ptr(""), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newContext(t.TempDir())
			home := ctx.local()
			allDirs(t, ctx.Home)
			mustWrite(t, ctx.CLISource, "launcher")
			if tc.reused {
				if _, err := writeCanonicalSkill(home, delegateBundle); err != nil {
					t.Fatal(err)
				}
			}
			path := codexAgentsPath(home)
			if tc.existing != nil {
				mustWrite(t, path, *tc.existing)
			}
			// A missing parent behind a symlink permits an absent record to
			// be read, then makes the record write fail after the hint lands.
			mustMkdir(t, AstrlinkHome(ctx.Home))
			guards := hostGuardsPath(ctx.Home)
			if err := os.Symlink(filepath.Join(ctx.Home, "missing", "record.json"), guards); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			tools := []AgentToolID{ToolCodex}
			if tc.shared {
				tools = append(tools, ToolPi)
			}
			if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, tools); err == nil || !strings.Contains(err.Error(), guards) {
				t.Fatalf("expected guard write failure, got %v", err)
			}
			if pathExists(path) != (tc.existing != nil) || tc.existing != nil && mustRead(t, path) != *tc.existing {
				t.Fatal("did not restore original Codex instructions")
			}
			if pathExists(canonicalSkillDir(ctx.Home, delegateBundle)) != (tc.shared || tc.reused) {
				t.Fatal("incorrect rollback of shared delegation directory")
			}
		})
	}
}

func TestSharedDelegateIgnoresUnmanagedCodexInstructions(t *testing.T) {
	for _, id := range []AgentToolID{ToolPi, ToolOi, ToolDsh} {
		t.Run(string(id), func(t *testing.T) {
			ctx := newContext(t.TempDir())
			allDirs(t, ctx.Home)
			mustWrite(t, ctx.CLISource, "launcher")
			path := codexAgentsPath(ctx.local())
			mustMkdir(t, path)
			if _, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{id}); err != nil {
				t.Fatal(err)
			}
			if err := SyncInstalledSkills(ctx.local()); err != nil {
				t.Fatal(err)
			}
			if err := RemoveDelegate(ctx, id); err != nil {
				t.Fatal(err)
			}
			if !isDir(path) || pathExists(canonicalSkillDir(ctx.Home, delegateBundle)) || pathExists(hostGuardsPath(ctx.Home)) {
				t.Fatal("unexpected Codex changes or leftover shared skill")
			}
		})
	}
}

func TestCodexDelegateRemovalPreservesSymlink(t *testing.T) {
	for _, full := range []bool{false, true} {
		ctx := installedDelegateContext(t)
		path := codexAgentsPath(ctx.local())
		target := filepath.Join(ctx.Home, "instructions.md")
		if err := os.Rename(path, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		var err error
		if full {
			err = Uninstall(ctx)
		} else {
			err = RemoveDelegate(ctx, ToolCodex)
		}
		if err != nil {
			t.Fatal(err)
		}
		if link, err := os.Readlink(path); err != nil || link != target || mustRead(t, target) != "" {
			t.Fatalf("expected preserved link and empty target, got link %q, error %v", link, err)
		}
	}
}

func failCodexHintWrite(t *testing.T, ctx *InstallContext) string {
	t.Helper()
	// The target itself and the short preflight probe fit the directory.
	// WriteText's temporary sibling includes the target name and exceeds
	// the filesystem component limit, failing after skill installation.
	target := filepath.Join(ctx.Home, strings.Repeat("x", 254))
	if err := os.WriteFile(target, []byte("User instructions."), 0600); err != nil {
		t.Skipf("long filename unavailable: %v", err)
	}
	if err := os.WriteFile(target+"-extra", nil, 0600); err == nil {
		t.Skip("filesystem accepts longer filenames")
	}
	path := codexAgentsPath(ctx.local())
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return path
}

func TestCodexDelegateHintWriteFailureLeavesNoRecordOrSkill(t *testing.T) {
	ctx := newContext(t.TempDir())
	allDirs(t, ctx.Home)
	mustWrite(t, ctx.CLISource, "launcher")
	path := failCodexHintWrite(t, ctx)
	_, err := installLocal(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolID{ToolCodex})
	if err == nil || !strings.Contains(err.Error(), "unable to write "+path) {
		t.Fatalf("expected failure writing hint after preflight: %v", err)
	}
	if mustRead(t, path) != "User instructions." || pathExists(hostGuardsPath(ctx.Home)) ||
		pathExists(canonicalSkillDir(ctx.Home, delegateBundle)) || pathExists(receiptPath(ctx.Home)) {
		t.Fatal("hint failure left a partial install")
	}
}

func TestCodexHintFailureRestoresManagedPolicy(t *testing.T) {
	ctx := newContext(t.TempDir())
	allDirs(t, ctx.Home)
	mustWrite(t, ctx.CLISource, "launcher")
	install := func(policy string) error {
		_, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: ToolCodex, Approval: policy}})
		return err
	}
	if err := install("manual"); err != nil {
		t.Fatal(err)
	}
	dir := canonicalSkillDir(ctx.Home, delegateBundle)
	// Simulate an older bundle so rollback must also restore manifest.json.
	manifest := filepath.Join(dir, "manifest.json")
	mustWrite(t, manifest, "previous version")
	hashes := managedHashes(t, dir)
	hashes["manifest.json"] = sha256Hex([]byte("previous version"))
	if err := writeManifestWithPolicy(dir, delegateBundle, hashes, "manual"); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, managedFilesPath(dir))
	if err := os.Remove(codexAgentsPath(ctx.local())); err != nil {
		t.Fatal(err)
	}
	path := failCodexHintWrite(t, ctx)
	if err := install("caller"); err == nil || !strings.Contains(err.Error(), "unable to write "+path) {
		t.Fatalf("expected hint write failure: %v", err)
	}
	skill := mustRead(t, filepath.Join(dir, "SKILL.md"))
	record, ok := readManagedManifest(dir)
	if !ok || record.approval != "manual" || !strings.Contains(skill, "Use the `manual` approval policy.") ||
		record.hashes["SKILL.md"] != sha256Hex([]byte(skill)) ||
		mustRead(t, manifest) != "previous version" || mustRead(t, managedFilesPath(dir)) != before {
		t.Fatal("failed hint did not restore the exact skill, policy and hashes")
	}
}

func TestCodexDelegateRollbackPreservesConcurrentChanges(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, edit := range []string{"SKILL.md", "manifest.json", managedFilesName, "new policy"} {
			home := Local(t.TempDir())
			dir := canonicalSkillDir(home.Dir(), delegateBundle)
			if existing {
				if err := writeSkillTreeWithPolicy(home, delegateBundle, dir, "manual"); err != nil {
					t.Fatal(err)
				}
			}
			rollback, err := installCodexDelegateTree(home, dir, "caller")
			if err != nil {
				t.Fatal(err)
			}
			if edit == "new policy" {
				if err := writeSkillTreeWithPolicy(home, delegateBundle, dir, "ask"); err != nil {
					t.Fatal(err)
				}
			} else {
				mustWrite(t, filepath.Join(dir, edit), "concurrent edit")
			}
			want := map[string]string{}
			for _, name := range delegateManagedFiles {
				want[name] = mustRead(t, filepath.Join(dir, name))
			}
			if err := rollback(); err == nil {
				t.Fatalf("accepted stale rollback after %s (existing=%v)", edit, existing)
			}
			for name, content := range want {
				if mustRead(t, filepath.Join(dir, name)) != content {
					t.Fatalf("rollback changed %s after %s (existing=%v)", name, edit, existing)
				}
			}
		}
	}
}

func TestCodexDelegateMidWriteFailureRestoresManagedPolicy(t *testing.T) {
	for _, blocked := range []string{"manifest.json", managedFilesName} {
		t.Run(blocked, func(t *testing.T) {
			ctx := newContext(t.TempDir())
			allDirs(t, ctx.Home)
			mustWrite(t, ctx.CLISource, "launcher")
			if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: ToolCodex, Approval: "manual"}}); err != nil {
				t.Fatal(err)
			}
			dir := canonicalSkillDir(ctx.Home, delegateBundle)
			want := map[string]string{}
			for _, name := range delegateManagedFiles {
				want[name] = mustRead(t, filepath.Join(dir, name))
			}
			// Simulate an atomic staged write failure (e.g. disk full or close error)
			// after SKILL.md has already been replaced with the new policy.
			origWriter := writeSkillFile
			t.Cleanup(func() { writeSkillFile = origWriter })
			sawSkillWrite := false
			writeSkillFile = func(path, contents string, options WriteOptions) error {
				if filepath.Base(path) == "SKILL.md" {
					sawSkillWrite = true
				}
				if filepath.Base(path) == blocked {
					// Verify staged temp sibling failure leaves the destination untouched.
					tmp := TemporarySibling(filepath.Dir(path), filepath.Base(path))
					_ = os.WriteFile(tmp, []byte("partial"), 0o600)
					_ = os.Remove(tmp)
					return errors.New("simulated staged write failure on " + blocked)
				}
				return origWriter(path, contents, options)
			}
			if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: ToolCodex, Approval: "caller"}}); err == nil {
				t.Fatalf("expected failure writing %s", blocked)
			}
			if !sawSkillWrite {
				t.Fatal("expected SKILL.md to be replaced before the simulated failure")
			}
			for _, name := range delegateManagedFiles {
				if got := mustRead(t, filepath.Join(dir, name)); got != want[name] {
					t.Fatalf("%s was not restored after %s write failure", name, blocked)
				}
			}
			record, ok := readManagedManifest(dir)
			if !ok || record.approval != "manual" {
				t.Fatalf("unexpected approval policy after mid-write failure: %+v %v", record, ok)
			}
		})
	}
}

func TestCodexDelegateReceiptFailureRollsBackPolicyAndHint(t *testing.T) {
	ctx := newContext(t.TempDir())
	allDirs(t, ctx.Home)
	mustWrite(t, ctx.CLISource, "launcher")
	if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: ToolCodex, Approval: "manual"}}); err != nil {
		t.Fatal(err)
	}
	dir := canonicalSkillDir(ctx.Home, delegateBundle)
	wantSkill := mustRead(t, filepath.Join(dir, "SKILL.md"))
	wantManifest := mustRead(t, managedFilesPath(dir))
	wantAgents := mustRead(t, codexAgentsPath(ctx.local()))
	// Replace the receipt file with a non-empty directory so writeReceipt fails.
	receipt := receiptPath(ctx.Home)
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, filepath.Join(receipt, "block"))
	if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: ToolCodex, Approval: "caller"}}); err == nil {
		t.Fatal("expected receipt write failure")
	}
	if mustRead(t, filepath.Join(dir, "SKILL.md")) != wantSkill ||
		mustRead(t, managedFilesPath(dir)) != wantManifest ||
		mustRead(t, codexAgentsPath(ctx.local())) != wantAgents {
		t.Fatal("receipt failure did not restore prior skill policy and instructions")
	}
}
