package agents

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/QuantumNous/astrlink/core/contract"
)

// The old name is only a lookup key. Never embed or install a second copy.
var oldInputBundle = &skillBundle{name: string(SkillAPIAuthorization)}

func oldInputDirs(home Home, id AgentToolID) []string {
	canonical := canonicalSkillDir(home.Dir(), oldInputBundle)
	dirs := []string{toolSkillDir(home, oldInputBundle, id)}
	if id.usesSharedSkills() {
		dirs = append(dirs, legacyCodexSkillDir(home.Dir(), oldInputBundle))
	}
	return slices.DeleteFunc(dirs, func(dir string) bool {
		return !isOursSkill(dir, canonical, oldInputBundle)
	})
}

// Equal versions are expected during a rename. Check every recorded file
// even then, including scripts where an edited helper would change delivery.
func canRefreshInput(m managedManifest, dir string) bool {
	order, ok := contract.CompareClientVersions(privateInputBundle.version, m.version)
	if !ok || order < 0 || m.hashes["SKILL.md"] == "" || m.modified(privateInputBundle, dir, true) {
		return false
	}
	if m.isOurs(oldInputBundle) {
		// Do not resurrect an intentionally removed file under a new name.
		for _, f := range privateInputBundle.files {
			if m.hashes[f.relative] != "" && !isFile(filepath.Join(dir, filepath.FromSlash(f.relative))) {
				return false
			}
		}
	}
	return true
}

func oldInputStatus(home Home, id AgentToolID) *SkillUpdate {
	dirs := oldInputDirs(home, id)
	if len(dirs) == 0 {
		return nil
	}
	update := &SkillUpdate{State: "available", From: privateInputBundle.version, To: privateInputBundle.version}
	for _, dir := range dirs {
		m, ok := readManagedManifest(dir)
		if m.version != "" {
			update.From = m.version
		}
		if !ok || !m.isOurs(oldInputBundle) || !canRefreshInput(m, dir) {
			update.State = "modified"
		}
	}
	dest := toolSkillDir(home, privateInputBundle, id)
	if info, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		if err != nil || !info.IsDir() {
			update.State = "modified"
			return update
		}
		m, ok := readManagedManifest(dest)
		if !ok || !m.isOurs(privateInputBundle) || !canRefreshInput(m, dest) {
			update.State = "modified"
		}
	}
	return update
}

// Build outside the final name and publish the complete tree first. An
// upgrade interrupted before archival can safely retry on the next sync.
func migratePrivateInput(home Home, id AgentToolID) error {
	dest := toolSkillDir(home, privateInputBundle, id)
	dirs := oldInputDirs(home, id)
	if len(dirs) == 0 {
		return nil
	}
	if _, err := os.Lstat(dest); errors.Is(err, fs.ErrNotExist) {
		parent := filepath.Dir(dest)
		if err := os.MkdirAll(parent, 0755); err != nil {
			return err
		}
		stage, err := os.MkdirTemp(parent, ".input-update-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		m, ok := readManagedManifest(dirs[0])
		if !ok || !m.isOurs(oldInputBundle) || !canRefreshInput(m, dirs[0]) {
			return errChanged
		}
		if err = writeSkillFiles(home, stage, privateInputBundle, &m, cliCommand(home), "", nil); err != nil {
			return err
		}
		if _, err = os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
			return errChanged
		}
		if err = os.Rename(stage, dest); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err = writeSkillTree(home, privateInputBundle, dest); err != nil {
		return err
	}
	if !isFile(filepath.Join(dest, "SKILL.md")) {
		return errChanged
	}
	if update := oldInputStatus(home, id); update == nil || update.State != "available" {
		return errChanged
	}
	return archiveOldInput(home, dirs)
}

func archiveOldInput(home Home, dirs []string) error {
	for _, dir := range dirs {
		if pointsAtCanonical(dir, canonicalSkillDir(home.Dir(), oldInputBundle)) {
			if err := os.Remove(dir); err != nil {
				return err
			}
			continue
		}
		if err := archiveSkill(home, dir, oldInputBundle, "private-input"); err != nil {
			return err
		}
	}
	return nil
}

func retireOldInput(home Home) error {
	for _, id := range allTools {
		if dirs := oldInputDirs(home, id); len(dirs) > 0 {
			if err := archiveOldInput(home, dirs); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncPrivateInputName(home Home) error {
	moved := map[string]string{}
	for _, id := range allTools {
		if id.usesSharedSkills() && id != ToolCodex {
			continue
		}
		if update := oldInputStatus(home, id); update == nil || update.State != "available" {
			continue
		}
		dirs := oldInputDirs(home, id)
		if err := migratePrivateInput(home, id); err != nil {
			return err
		}
		for _, dir := range dirs {
			moved[dir] = toolSkillDir(home, privateInputBundle, id)
		}
	}
	if len(moved) == 0 {
		return nil
	}
	if err := refreshInputReceipt(home.Dir(), moved); err != nil {
		return err
	}
	if home.WSL != nil {
		return refreshInputReceipt(home.Host, moved)
	}
	return nil
}

func refreshInputReceipt(home string, moved map[string]string) error {
	path := receiptPath(home)
	raw, exists, err := ReadOptional(path)
	if err != nil || !exists {
		return err
	}
	var rec storedReceipt
	if json.Unmarshal([]byte(raw), &rec) != nil || rec.Version != receiptVersion {
		return nil
	}
	changed := false
	for i, file := range rec.Files {
		if dest, ok := moved[file]; ok {
			rec.Files[i] = dest
			changed = true
		}
	}
	if !changed {
		return nil
	}
	for i, s := range rec.Skills {
		if s.ID == SkillAPIAuthorization {
			rec.Skills[i] = ReceiptSkill{ID: SkillPrivateInput, Version: privateInputBundle.version}
		}
	}
	rec.Files = deduplicatePaths(rec.Files)
	return writeJSONFile(path, rec)
}
