package agents

import (
	"errors"
	"os"
	"path/filepath"
)

// RemoveDelegate only removes this managed delegation bundle. The CLI,
// watcher, other skills, host rules and other installation roots stay put.
// The operator preview identifies all clients sharing a single directory.
func RemoveDelegate(context *InstallContext, id AgentToolID) error {
	if !id.Valid() {
		return errors.New("unknown delegation client")
	}
	defer LockHostFiles()()
	home := context.local()
	dir := toolSkillDir(home, delegateBundle, id)
	cleanCodex := id == ToolCodex
	if !cleanCodex && id.usesSharedSkills() {
		record, err := readHostGuards(home.Dir())
		cleanCodex = err == nil && record.CodexDelegate != nil
	}
	return removeDelegateTree(home, dir, cleanCodex)
}

func removeDelegateTree(home Home, dir string, cleanCodex bool) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		if cleanCodex {
			return removeCodexDelegate(home)
		}
		return nil
	}
	if err != nil || !info.IsDir() {
		return refuseOverwrite(delegateBundle, dir)
	}
	m, ok := readManagedManifest(dir)
	entries, err := os.ReadDir(dir)
	if !ok || !m.isOurs(delegateBundle) || err != nil || len(entries) != len(delegateBundle.files)+1 {
		return refuseOverwrite(delegateBundle, dir)
	}
	for _, f := range delegateBundle.files {
		path := filepath.Join(dir, f.relative)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return refuseOverwrite(delegateBundle, dir)
		}
		data, err := os.ReadFile(path)
		if err != nil || m.hashes[f.relative] != sha256Hex(data) {
			return refuseOverwrite(delegateBundle, dir)
		}
	}
	// Validate ownership before touching the hint. Move the shared skill
	// aside first so a failed hint edit can restore it intact.
	if cleanCodex {
		// A writable parent allows a rename even when the skill directory
		// itself is read-only. Check that its contents can be removed first.
		probe, err := os.CreateTemp(dir, ".remove-*")
		if err != nil {
			return err
		}
		if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
			return err
		}
		staged := TemporarySibling(filepath.Dir(dir), filepath.Base(dir))
		if err := os.Rename(dir, staged); err != nil {
			return err
		}
		if err := removeCodexDelegate(home); err != nil {
			return errors.Join(err, os.Rename(staged, dir))
		}
		dir = staged
	}
	for _, f := range delegateBundle.files {
		if err := os.Remove(filepath.Join(dir, f.relative)); err != nil {
			return err
		}
	}
	if err := os.Remove(managedFilesPath(dir)); err != nil {
		return err
	}
	return os.Remove(dir)
}
