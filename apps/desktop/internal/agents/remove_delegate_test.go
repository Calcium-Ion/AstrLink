package agents

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveOnlyManagedDelegate(t *testing.T) {
	home := t.TempDir()
	ctx := newContext(home)
	mustMkdir(t, filepath.Join(home, ".gemini"))
	mustWrite(t, ctx.CLISource, "fixture")
	if _, err := Install(ctx, []AgentSkillID{SkillACPDelegate, SkillRedactionPlaceholders}, []AgentToolTarget{{ID: ToolGemini}}); err != nil {
		t.Fatal(err)
	}
	dir := toolSkillDir(ctx.local(), delegateBundle, ToolGemini)
	file := filepath.Join(dir, "SKILL.md")
	content := mustRead(t, file)
	mustWrite(t, file, "user changes")
	if err := RemoveDelegate(ctx, ToolGemini); err == nil || mustRead(t, file) != "user changes" {
		t.Fatal("edited skill not preserved")
	}
	mustWrite(t, file, content)
	if err := RemoveDelegate(ctx, ToolGemini); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("skill not removed")
	}
	if !isFile(filepath.Join(toolSkillDir(ctx.local(), placeholderBundle, ToolGemini), "SKILL.md")) {
		t.Fatal("unrelated skill removed")
	}
}
