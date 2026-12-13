package agents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/agentskills"
)

func TestInstalledOiSkillsOffline(t *testing.T) {
	bin := os.Getenv("ASTRLINK_TEST_OI_BIN")
	if bin == "" {
		t.Skip("set ASTRLINK_TEST_OI_BIN to check oi skill discovery")
	}
	home := t.TempDir()
	cfg := filepath.Join(home, ".config")
	mustMkdir(t, filepath.Join(cfg, "oi"))
	install := newContext(home)
	mustWrite(t, install.CLISource, "fixture")
	if _, err := installLocal(install, allSkills, []AgentToolID{ToolOi}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "doctor")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + cfg, "XDG_CACHE_HOME=" + home, "XDG_DATA_HOME=" + home, "OI_DB=" + filepath.Join(home, "oi.db"),
		"OI_KEYCHAIN_FILE=" + filepath.Join(home, "dummy"), "OI_OFFLINE=1", "OI_NO_UPDATE=1", "OI_NO_BROWSER=1"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(strings.Join(strings.Fields(string(out)), " "), "skills 3 loaded") || strings.Contains(string(out), "issue(s)") {
		t.Fatalf("oi failed to discover installed skills: %v, %s", err, out)
	}
}

func TestAntigravityDelegationUsesPrivateSkills(t *testing.T) {
	home := t.TempDir()
	ctx := newContext(home)
	mustWrite(t, ctx.CLISource, "cli")
	mustMkdir(t, filepath.Join(home, ".gemini", "antigravity-cli"), filepath.Join(home, ".codex"))
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "skills", "acp-delegate")
	gemini := filepath.Join(home, ".gemini", "skills", "acp-delegate", "SKILL.md")
	mustWrite(t, gemini, "user skill")
	before := toolOf(Status(ctx), ToolAgy).skill(SkillACPDelegate)
	if before.Installed || !slices.Contains(before.PreviewPaths, dir) {
		t.Fatalf("wrong agy preview: %+v", before)
	}
	targets := []AgentToolTarget{{ID: ToolAgy, Approval: "manual"}, {ID: ToolCodex, Approval: "ask"}}
	if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate}, targets); err != nil {
		t.Fatal(err)
	}
	if err := SyncInstalledSkills(ctx.local()); err != nil {
		t.Fatal(err)
	}
	status := Status(ctx)
	for _, target := range targets {
		skill := toolOf(status, target.ID).skill(SkillACPDelegate)
		if !skill.Installed || skill.Approval != target.Approval {
			t.Fatalf("wrong policy for %s: %+v", target.ID, skill)
		}
	}
	text := mustRead(t, filepath.Join(dir, "SKILL.md"))
	if !strings.Contains(text, "--caller agy") || !strings.Contains(text, "Use the `manual` approval policy.") {
		t.Fatal("missing Antigravity delegation instructions")
	}
	if err := Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if pathExists(dir) || mustRead(t, gemini) != "user skill" {
		t.Fatal("uninstall did not respect Antigravity's private directory")
	}
}

func TestDelegationPolicyAndOptionalPiExtension(t *testing.T) {
	home := t.TempDir()
	allDirs(t, home)
	context := newContext(home)
	mustWrite(t, context.CLISource, "cli")
	extension := agentskills.PiExtensionPath(context.local().PiAgentDir())
	install := func(id AgentToolID, approval string, watch *bool) error {
		_, err := Install(context, []AgentSkillID{SkillACPDelegate}, []AgentToolTarget{{ID: id, Approval: approval, PiExtension: watch}})
		return err
	}
	if err := install(ToolCodex, "", nil); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(toolSkillDir(context.local(), delegateBundle, ToolCodex), "SKILL.md")
	if !strings.Contains(mustRead(t, skill), "Use the `caller` approval policy.") {
		t.Fatal("missing default caller review")
	}
	for _, tc := range []struct {
		id                  AgentToolID
		policy, instruction string
	}{{ToolCodex, "caller", "watch TASK --once"}, {ToolClaude, "manual", "Monitor"}, {ToolPi, "ask", "acp_watch"}} {
		if err := install(tc.id, tc.policy, nil); err != nil {
			t.Fatal(err)
		}
		if err := SyncInstalledSkills(context.local()); err != nil {
			t.Fatal(err)
		}
		dir := toolSkillDir(context.local(), delegateBundle, tc.id)
		data := mustRead(t, filepath.Join(dir, "SKILL.md"))
		if !strings.Contains(data, "Use the `"+tc.policy+"` approval policy.") || !strings.Contains(data, tc.instruction) || !strings.Contains(data, "--async") || strings.Contains(data, "{{ACP_CLI}}") {
			t.Fatalf("wrong skill for %s", tc.id)
		}
		if pathExists(extension) {
			t.Fatal("Pi extension installed without opt-in")
		}
	}
	yes, no := true, false
	if install(ToolClaude, "caller", &yes) == nil || install(ToolPi, "always", nil) == nil {
		t.Fatal("invalid install options")
	}
	if err := install(ToolPi, "caller", &yes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustRead(t, extension), "acp_watch") {
		t.Fatal("missing extension")
	}
	for _, id := range []AgentToolID{ToolPi, ToolCodex} {
		status := skillStatus(context.local(), SkillACPDelegate, id, true)
		if status.Approval != "caller" || status.PiExtension != (id == ToolPi) {
			t.Fatalf("shared settings: %+v", status)
		}
	}
	if err := install(ToolPi, "ask", &no); err != nil || pathExists(extension) {
		t.Fatalf("watcher opt-out: %v", err)
	}
	if err := install(ToolPi, "ask", &yes); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(context); err != nil || pathExists(extension) {
		t.Fatalf("uninstall: %v", err)
	}
	mustWrite(t, extension, "user extension")
	if install(ToolPi, "manual", &yes) == nil {
		t.Fatal("replaced another extension")
	}
	if err := Uninstall(context); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(extension); err != nil || string(b) != "user extension" {
		t.Fatal("removed a foreign extension")
	}
}
