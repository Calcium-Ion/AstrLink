package updates

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

// CleanLegacyLeftovers removes .<entry>.old-<pid> entries left beside the
// executable when a previous MyGo Windows or Linux in-place update swapped in
// this release while the old executable was still running.
func CleanLegacyLeftovers() {
	if runtime.GOOS == "darwin" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cleanLegacyLeftoversIn(filepath.Dir(exe))
}

func cleanLegacyLeftoversIn(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if isLegacyUpdateLeftover(entry.Name()) {
			_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	}
}

func isLegacyUpdateLeftover(name string) bool {
	if !strings.HasPrefix(name, ".") {
		return false
	}
	idx := strings.LastIndex(name, ".old-")
	if idx <= 1 {
		return false
	}
	pid := name[idx+len(".old-"):]
	if pid == "" {
		return false
	}
	_, err := strconv.Atoi(pid)
	return err == nil && pid[0] >= '0' && pid[0] <= '9'
}

// NSGo's init may already have consumed --nsgo-launched-at-login. On Linux
// re-exec the launcher with the kernel's argv, including empty arguments.
func launcherArgs(launcher string, cmdline []byte, fallback []string) []string {
	args := fallback
	if raw, ok := strings.CutSuffix(string(cmdline), "\x00"); ok && raw != "" {
		args = strings.Split(raw, "\x00")
	}
	if len(args) == 0 {
		return []string{launcher}
	}
	return append([]string{launcher}, args[1:]...)
}

func hasBackup(work string) bool {
	_, err := os.Stat(filepath.Join(work, "backup"))
	return !errors.Is(err, os.ErrNotExist)
}

// Verify the application's designated identity first. A release may also
// contain a separately signed widget with its own bundle identifier.
func verifyBundleSignatures(dir string, codesign func(...string) ([]byte, error)) error {
	const requirement = `=anchor apple generic and identifier "com.astrlink.desktop" and certificate leaf[subject.OU] = "7XWQYGN832"`
	if out, err := codesign("--verify", "--strict", "-R", requirement, dir); err != nil {
		return fmt.Errorf("bundle identity: %w: %s", err, out)
	}
	widget := filepath.Join(dir, "Contents/PlugIns/AstrLinkWidgets.appex")
	info, err := os.Lstat(widget)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("invalid widget bundle")
	}
	if out, err := codesign("--verify", "--strict", widget); err != nil {
		return fmt.Errorf("widget signature: %w: %s", err, out)
	}
	return nil
}

// Desktop entries have both string escaping and Exec argument quoting.
// Only the executable is quoted, leaving the template's %U field intact.
func desktopExec(exe string) string {
	quoted := strings.NewReplacer("\\", "\\\\\\\\", "\"", "\\\\\"", "$", "\\\\$", "`", "\\\\`", "%", "%%").Replace(exe)
	return `Exec="` + quoted + `"`
}

// The on-disk ownership contract is for top-level entries. A new release
// cannot claim a pre-existing portable file just by including its name.
type filePlan struct {
	Old, New []string
}

func planFiles(dir, target, exe string) (filePlan, error) {
	var plan filePlan
	info, err := os.Lstat(filepath.Join(dir, exe))
	if err != nil || !info.Mode().IsRegular() {
		return plan, fmt.Errorf("missing update executable %s", exe)
	}
	b, err := os.ReadFile(filepath.Join(target, updatearchive.FileList))
	if err != nil {
		return plan, err
	}
	plan.Old = updatearchive.ParseFileList(b)
	slices.Sort(plan.Old)
	plan.Old = append(slices.Compact(plan.Old), updatearchive.FileList)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return plan, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == updatearchive.FileList {
			continue
		}
		if strings.ContainsAny(name, "\r\n") || len(updatearchive.ParseFileList([]byte(name))) != 1 {
			return plan, fmt.Errorf("invalid update entry %q", name)
		}
		if !slices.Contains(plan.Old, name) {
			if _, err := os.Lstat(filepath.Join(target, name)); !errors.Is(err, os.ErrNotExist) {
				return plan, fmt.Errorf("refusing to overwrite unowned %s", name)
			}
		}
		plan.New = append(plan.New, name)
	}
	if err := updatearchive.WriteFileList(dir, plan.New); err != nil {
		return plan, err
	}
	plan.New = append(plan.New, updatearchive.FileList)
	return plan, nil
}

// Keep the rollback journal beside the staged update on the same volume.
// If recovery itself fails the caller leaves backup intact for recovery.
func swapFiles(work, dir, target string, plan filePlan, rename func(string, string) error) (err error) {
	backup := filepath.Join(work, "backup")
	if err = os.Mkdir(backup, 0700); err != nil {
		return err
	}
	var moves [][2]string
	defer func() {
		if err != nil {
			for _, move := range slices.Backward(moves) {
				err = errors.Join(err, os.Rename(move[1], move[0]))
			}
			_ = os.Remove(backup)
		} else {
			_ = os.RemoveAll(backup)
		}
	}()
	move := func(src, dst, name string) error {
		a, b := filepath.Join(src, name), filepath.Join(dst, name)
		if e := rename(a, b); e != nil {
			return e
		}
		moves = append(moves, [2]string{a, b})
		return nil
	}
	for _, name := range plan.Old {
		if err = move(target, backup, name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, name := range plan.New {
		if err = move(dir, target, name); err != nil {
			return err
		}
	}
	return nil
}
