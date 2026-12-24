package agents

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/agentskills"
)

func codexDelegateBlock() string {
	return agentskills.CodexDelegateBlock(agentskills.Delegate, "", "")
}

func writeCodexInstructions(path string, existing *string, next string) error {
	var text string
	if existing != nil {
		text = *existing
		if next == text {
			return nil
		}
	}
	return WriteText(path, next, WriteOptions{Expected: ExpectText(text, existing != nil)})
}

var delegateManagedFiles = [...]string{"SKILL.md", "manifest.json", managedFilesName}

func snapshotDelegateFiles(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := make(map[string]string, len(delegateManagedFiles))
	for _, entry := range entries {
		name := entry.Name()
		if !slices.Contains(delegateManagedFiles[:], name) {
			return nil, refuseOverwrite(delegateBundle, dir)
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, refuseOverwrite(delegateBundle, dir)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		files[name] = string(data)
	}
	return files, nil
}

// A nil snapshot denotes a new directory. Missing files in an existing
// managed directory stay absent if the hint installation must be undone.
func snapshotCodexDelegate(dir string) (map[string]string, error) {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || !isOursSkill(dir, dir, delegateBundle) {
		return nil, refuseOverwrite(delegateBundle, dir)
	}
	return snapshotDelegateFiles(dir)
}

func installCodexDelegateTree(home Home, dir, approval string) (func() error, error) {
	before, err := snapshotCodexDelegate(dir)
	if err != nil {
		return nil, err
	}
	// The writer leaves locally edited files untouched.
	written := make(map[string]string, len(delegateManagedFiles))
	maps.Copy(written, before)
	rollback := func() error {
		// Check the whole set before reverting any file. A later installation
		// may be internally consistent but have a different approval policy.
		current, err := snapshotDelegateFiles(dir)
		if err != nil {
			return err
		}
		if !maps.Equal(current, written) {
			return errChanged
		}
		if before == nil {
			if current == nil {
				return nil
			}
			for _, name := range delegateManagedFiles {
				if _, ok := written[name]; !ok {
					continue
				}
				if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
			return os.Remove(dir)
		}
		for _, name := range delegateManagedFiles {
			path := filepath.Join(dir, name)
			original, existed := before[name]
			if !existed {
				if _, wrote := written[name]; wrote {
					if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
				}
			} else if original != written[name] {
				if err := WriteText(path, original, WriteOptions{Expected: ExpectText(written[name], true)}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := writeSkillTreeTracked(home, delegateBundle, dir, approval, written); err != nil {
		if !maps.Equal(before, written) {
			err = errors.Join(err, rollback())
		}
		return nil, err
	}
	return rollback, nil
}

func installCodexDelegate(home Home) (func() error, error) {
	path := codexAgentsPath(home)
	if err := agentskills.PreflightCodexInstructions(path); err != nil {
		return nil, err
	}
	guardsFile := hostGuardsPath(home.Dir())
	prevGuardsRaw, err := readOptionalText(guardsFile)
	if err != nil {
		return nil, err
	}
	record, err := readHostGuards(home.Dir())
	if err != nil {
		return nil, err
	}
	existing, err := readOptionalText(path)
	if err != nil {
		return nil, err
	}
	next := agentskills.MergeCodexDelegateHint(existing, agentskills.Delegate, codexDelegateBlock())
	if err := writeCodexInstructions(path, existing, next); err != nil {
		return nil, err
	}
	revertInstructions := func() error {
		if existing == nil {
			return clearCodexInstructions(path, next, "")
		}
		if next == *existing {
			return nil
		}
		return writeCodexInstructions(path, &next, *existing)
	}
	created := existing == nil || record.CodexDelegate != nil && record.CodexDelegate.CreatedFile
	record.CodexDelegate = &codexInstructionsRecord{CreatedFile: created}
	if err := writeHostGuards(home.Dir(), &record); err != nil {
		return nil, errors.Join(err, revertInstructions())
	}
	writtenGuardsRaw, _ := readOptionalText(guardsFile)
	return func() error {
		var errs []error
		if prevGuardsRaw == nil {
			if writtenGuardsRaw != nil {
				cur, err := readOptionalText(guardsFile)
				if err == nil && cur != nil && *cur == *writtenGuardsRaw {
					errs = append(errs, os.Remove(guardsFile))
				}
			}
		} else if writtenGuardsRaw != nil && *prevGuardsRaw != *writtenGuardsRaw {
			errs = append(errs, WriteText(guardsFile, *prevGuardsRaw, WriteOptions{Expected: ExpectText(*writtenGuardsRaw, true)}))
		}
		errs = append(errs, revertInstructions())
		return errors.Join(errs...)
	}, nil
}

// Neither a shared skill nor a debug guard implies Codex delegation consent.
func syncCodexDelegate(home Home) error {
	record, err := readHostGuards(home.Dir())
	if err != nil || record.CodexDelegate == nil {
		return nil
	}
	path := codexAgentsPath(home)
	raw, ok, err := agentskills.ReadCodexInstructions(path)
	if err != nil || !ok {
		return err
	}
	if _, _, found := agentskills.CodexDelegateRange(raw, agentskills.Delegate); !found {
		return nil
	}
	next := agentskills.MergeCodexDelegateHint(&raw, agentskills.Delegate, codexDelegateBlock())
	return writeCodexInstructions(path, &raw, next)
}

// Markers identify our sections even if the record was lost. Only the record
// can establish that AstrLink created the file itself.
func removeCodexInstructions(home Home, record hostGuardRecord, includeDebug bool) error {
	path := codexAgentsPath(home)
	raw, ok, err := agentskills.ReadCodexInstructions(path)
	if err != nil || !ok {
		return err
	}
	next := agentskills.RemoveCodexDelegateHint(raw, agentskills.Delegate)
	created := record.CodexDelegate != nil && record.CodexDelegate.CreatedFile
	if includeDebug {
		next = RemoveCodexAgentsGuard(next)
		created = created || record.Codex != nil && record.Codex.CreatedFile
	}
	removed := next != raw
	if !removed {
		return nil
	}
	if created && strings.TrimSpace(next) == "" {
		return clearCodexInstructions(path, raw, next)
	}
	return writeCodexInstructions(path, &raw, next)
}

// A user may have moved the file and symlinked it since installation.
// Keep the link and clean its target in that case.
func clearCodexInstructions(path, raw, next string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return writeCodexInstructions(path, &raw, next)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(current) != raw {
		return errChanged
	}
	return os.Remove(path)
}

func removeCodexDelegate(home Home) error {
	record, err := readHostGuards(home.Dir())
	if err != nil {
		return err
	}
	if err := removeCodexInstructions(home, record, false); err != nil {
		return err
	}
	if record.CodexDelegate == nil {
		return nil
	}
	// If debug was installed second, retain ownership for full uninstall.
	if record.Codex != nil && record.CodexDelegate.CreatedFile {
		record.Codex.CreatedFile = true
	}
	record.CodexDelegate = nil
	if record.Codex == nil && !record.CodexRules && record.Claude == nil && record.ClaudeAllow == nil {
		return RemovePath(hostGuardsPath(home.Dir()))
	}
	return writeHostGuards(home.Dir(), &record)
}
