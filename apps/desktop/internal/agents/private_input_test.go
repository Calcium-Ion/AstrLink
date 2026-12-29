package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func legacyInputFixture(t *testing.T, h Home, dir, version string) {
	t.Helper()
	old := *privateInputBundle
	old.name = string(SkillAPIAuthorization)
	old.version = version
	old.files = slices.Clone(privateInputBundle.files)
	for i := range old.files {
		old.files[i].contents = strings.ReplaceAll(old.files[i].contents, string(SkillPrivateInput), old.name)
		if old.files[i].relative == "SKILL.md" {
			old.files[i].contents = "---\nname: api-authorization\n---\n\nLegacy HTTPS requests\n"
		}
	}
	if err := writeSkillTree(h, &old, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := writeReceipt(h.Dir(), []AgentSkillID{SkillAPIAuthorization}, nil, []string{dir}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateInputRename(t *testing.T) {
	for _, action := range []string{"sync", "install", "codex", "uninstall", "edited", "collision", "unmanaged", "deleted", "wsl"} {
		t.Run(action, func(t *testing.T) {
			home := t.TempDir()
			allDirs(t, home)
			ctx := newContext(home)
			h := Local(home)
			id := ToolClaude
			if action == "codex" || action == "sync" {
				id = ToolCodex
			}
			if action == "wsl" {
				share := t.TempDir()
				ctx.WSL = []WSLHome{wslHome(share, ToolDirs{})}
				h = InWSL(home, &ctx.WSL[0])
				mustMkdir(t, h.ClaudeDir())
			}
			old := toolSkillDir(h, oldInputBundle, id)
			if action == "codex" {
				old = legacyCodexSkillDir(h.Dir(), oldInputBundle)
			}
			next := toolSkillDir(h, privateInputBundle, id)
			legacyInputFixture(t, h, old, privateInputBundle.version)
			if action == "wsl" {
				if _, err := writeReceipt(home, []AgentSkillID{SkillAPIAuthorization}, nil, []string{old}, []string{"Ubuntu"}, []string{"Ubuntu"}); err != nil {
					t.Fatal(err)
				}
			}
			if !APIAuthorizationInstalled(home) {
				t.Fatal("previous opt-in lost")
			}
			got := skillStatus(h, SkillPrivateInput, id, true)
			if !got.Installed || got.ID != SkillPrivateInput || got.Update == nil || got.Update.State != "available" || got.Update.From != got.Update.To || pathExists(next) {
				t.Fatal("expected read-only rename notice", got)
			}
			switch action {
			case "uninstall":
				if err := Uninstall(ctx); err != nil || pathExists(old) || APIAuthorizationInstalled(home) {
					t.Fatal("old uninstall failed", err)
				}
				return
			case "deleted":
				if err := os.Remove(filepath.Join(old, "SKILL.md")); err != nil {
					t.Fatal(err)
				}
				if err := SyncInstalledSkills(h); err != nil || pathExists(next) || APIAuthorizationInstalled(home) {
					t.Fatal("restored removed skill", err)
				}
				return
			case "unmanaged", "collision", "edited":
				path := filepath.Join(old, "SKILL.md")
				switch action {
				case "unmanaged":
					if err := os.Remove(managedFilesPath(old)); err != nil {
						t.Fatal(err)
					}
				case "collision":
					path = filepath.Join(next, "SKILL.md")
				case "edited":
					path = filepath.Join(old, "scripts", "request.sh")
				}
				mustWrite(t, path, "local change")
				if err := SyncInstalledSkills(h); err != nil {
					t.Fatal(err)
				}
				if !pathExists(old) || mustRead(t, path) != "local change" || action != "collision" && pathExists(next) {
					t.Fatal("overwrote local changes")
				}
				status := skillStatus(h, SkillPrivateInput, id, true)
				if action == "unmanaged" {
					if APIAuthorizationInstalled(home) || status.Installed {
						t.Fatal("unmanaged opt-in")
					}
				} else if status.Update == nil || status.Update.State != "modified" {
					t.Fatal("local conflict not shown")
				}
				return
			case "install":
				receipt, err := installLocal(ctx, []AgentSkillID{SkillAPIAuthorization, SkillPrivateInput}, []AgentToolID{id})
				if err != nil || len(receipt.Skills) != 1 || receipt.Skills[0].ID != SkillPrivateInput {
					t.Fatal("legacy request", err)
				}
			default:
				if err := SyncInstalledSkills(h); err != nil {
					t.Fatal(err)
				}
			}
			if err := SyncInstalledSkills(h); err != nil {
				t.Fatal(err)
			}
			if pathExists(old) || !APIAuthorizationInstalled(home) || len(codexBackups(t, h.Dir())) != 1 {
				t.Fatal("missing or duplicate installation")
			}
			if note := skillStatus(h, SkillPrivateInput, id, true).Update; note == nil || note.State != "updated" || note.From != note.To {
				t.Fatal("startup sync lost the rename notification", note)
			}
			if !strings.Contains(mustRead(t, filepath.Join(next, "SKILL.md")), "name: astrlink-private-input\n") {
				t.Fatal("incorrect frontmatter")
			}
			for _, root := range []string{home, h.Dir()} {
				var rec storedReceipt
				if json.Unmarshal([]byte(mustRead(t, receiptPath(root))), &rec) != nil || len(rec.Skills) != 1 || rec.Skills[0].ID != SkillPrivateInput || !slices.Contains(rec.Files, next) || slices.Contains(rec.Files, old) {
					t.Fatal("outdated receipt", rec)
				}
			}
			if action == "wsl" && (!slices.Equal(RecordedAuthorizationWSL(home), []string{"Ubuntu"}) || !strings.Contains(mustRead(t, filepath.Join(next, "scripts", "request.sh")), "wsl_name=Ubuntu")) {
				t.Fatal("lost WSL opt-in")
			}
			if err := Uninstall(ctx); err != nil || pathExists(next) || APIAuthorizationInstalled(home) {
				t.Fatal("new uninstall failed", err)
			}
		})
	}
}

func TestPrivateInputRenameVersionOrder(t *testing.T) {
	for _, version := range []string{"0.2.0", "99.0.0"} {
		t.Run(version, func(t *testing.T) {
			home := t.TempDir()
			allDirs(t, home)
			h := Local(home)
			old := toolSkillDir(h, oldInputBundle, ToolClaude)
			next := toolSkillDir(h, privateInputBundle, ToolClaude)
			legacyInputFixture(t, h, old, version)
			if err := SyncInstalledSkills(h); err != nil {
				t.Fatal(err)
			}
			if version == "99.0.0" {
				if !pathExists(old) || pathExists(next) {
					t.Fatal("newer skill was downgraded")
				}
				return
			}
			note := skillStatus(h, SkillPrivateInput, ToolClaude, true).Update
			if pathExists(old) || !pathExists(next) || note == nil || note.From != version || note.To != privateInputBundle.version || note.State != "updated" {
				t.Fatal("missing version transition", note)
			}
		})
	}
}
