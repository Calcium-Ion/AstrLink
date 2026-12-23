package updates

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func TestPortableInstallOwnershipAndRollback(t *testing.T) {
	for _, mode := range []string{"ok", "locked", "collision"} {
		t.Run(mode, func(t *testing.T) {
			work, dir, target := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(root, name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0755); err != nil {
					t.Fatal(err)
				}
			}
			write(target, "app", "old")
			write(target, "obsolete", "old")
			write(target, "personal", "mine")
			if err := updatearchive.WriteFileList(target, []string{"app", "obsolete"}); err != nil {
				t.Fatal(err)
			}
			write(dir, "app", "new")
			write(dir, "helper", "new")
			if mode == "collision" {
				write(dir, "personal", "conflict")
			}
			plan, err := planFiles(dir, target, "app")
			if mode == "collision" {
				if err == nil {
					t.Fatal("overwrite permitted")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				err = swapFiles(work, dir, target, plan, func(a, b string) error {
					if mode == "locked" && a == filepath.Join(dir, "helper") {
						return errors.New("locked")
					}
					return os.Rename(a, b)
				})
				if (err != nil) != (mode == "locked") {
					t.Fatal(err)
				}
			}
			want := "old"
			if mode == "ok" {
				want = "new"
			}
			for name, content := range map[string]string{"app": want, "personal": "mine"} {
				if b, err := os.ReadFile(filepath.Join(target, name)); err != nil || string(b) != content {
					t.Fatalf("%s=%q %v", name, b, err)
				}
			}
			if _, err := os.Stat(filepath.Join(target, "obsolete")); os.IsNotExist(err) != (mode == "ok") {
				t.Fatal("obsolete ownership")
			}
		})
	}
}
