package updates

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func hasBackup(work string) bool {
	_, err := os.Stat(filepath.Join(work, "backup"))
	return !errors.Is(err, os.ErrNotExist)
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
