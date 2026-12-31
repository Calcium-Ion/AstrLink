package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

func TestPlatformVault(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		goos                        string
		development, keychain, file bool
	}{
		{"darwin", false, false, false},
		{"darwin", false, true, false},
		{"darwin", true, false, true},
		{"darwin", true, true, false},
		{"windows", false, false, false},
		{"windows", true, false, false},
		{"linux", false, false, false},
		{"linux", true, false, false},
	} {
		for _, isolated := range []bool{false, true} {
			got := platformVault(tc.goos, tc.development, tc.keychain, dir, isolated)
			if tc.file {
				v, ok := got.(*fileVault)
				if !ok || v.path != filepath.Join(dir, "connect-dev.vault") {
					t.Fatalf("development macOS selected %T or wrong path", got)
				}
			} else if v, ok := got.(*migratingVault); !ok || *v != *SystemVault(isolated) {
				t.Fatalf("%+v (isolated=%t) selected %T or wrong namespace", tc, isolated, got)
			}
		}
	}
}

func TestFileVaultRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	v := newFileVault(dir)
	missing := func(account string) {
		t.Helper()
		if data, err := v.Get(account); !errors.Is(err, keystore.ErrNotFound) || data != nil {
			t.Fatal("expected missing account", err)
		}
	}
	missing("local")
	for _, value := range []string{"first", "replacement"} {
		if err := v.Set("local", []byte(value)); err != nil {
			t.Fatal(err)
		}
		missing("other")
		got, err := v.Get("local")
		if err != nil || string(got) != value {
			t.Fatal("vault did not return the current value", err)
		}
		if runtime.GOOS != "windows" {
			for path, want := range map[string]os.FileMode{dir: 0700, v.path: 0600} {
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
					t.Fatalf("expected mode %o: %v", want, err)
				}
			}
		}
	}
	data, err := os.ReadFile(v.path)
	if err != nil || string(data) != `{"account":"local","value":"replacement"}` {
		t.Fatal("unexpected vault envelope", err)
	}
	for range 2 {
		if err := v.Delete("local"); err != nil {
			t.Fatal(err)
		}
		missing("local")
	}
}

func TestFileVaultDeleteScopesAccount(t *testing.T) {
	v := newFileVault(t.TempDir())
	if err := v.Set("acct-1", []byte("test")); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete("other-account"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal("expected missing account", err)
	}
	if got, err := v.Get("acct-1"); err != nil || string(got) != "test" {
		t.Fatal("deleting another account changed the record", err)
	}
	if err := v.Delete("acct-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(v.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("vault file still present", err)
	}
}

func TestFileVaultDeletePreservesUnreadableRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix file permissions")
	}
	v := newFileVault(t.TempDir())
	if err := v.Set("acct-1", []byte("test")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(v.path, 0000); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(v.path); err == nil {
		f.Close()
		t.Skip("process can read mode 0000 files")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := v.Delete("other-account"); !errors.Is(err, ErrKeystoreLocked) {
		t.Errorf("expected locked vault, got %v", err)
	}
	if err := os.Chmod(v.path, 0600); err != nil {
		t.Fatal("unreadable vault was not preserved", err)
	}
	if got, err := v.Get("acct-1"); err != nil || string(got) != "test" {
		t.Fatal("unreadable record changed", err)
	}
}

func TestFileVaultRejectsSymlink(t *testing.T) {
	v := newFileVault(t.TempDir())
	target := v.path + ".target"
	if err := os.WriteFile(target, []byte(`{"account":"local","value":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, v.path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unavailable", err)
		}
		t.Fatal(err)
	}
	if data, err := v.Get("local"); !errors.Is(err, ErrKeystoreLocked) || data != nil {
		t.Fatal("read through a symlink", err)
	}
	if err := v.Delete("local"); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatal("accepted a symlink for deletion", err)
	}
	if _, err := os.Stat(v.path); err != nil {
		t.Fatal("link or target was removed", err)
	}
}

func TestFileVaultRejectsPublicPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix file permissions")
	}
	v := newFileVault(t.TempDir())
	if err := v.Set("local", []byte("test")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0644, 0640, 0604} {
		if err := os.Chmod(v.path, mode); err != nil {
			t.Fatal(err)
		}
		if data, err := v.Get("local"); !errors.Is(err, ErrKeystoreLocked) || data != nil {
			t.Fatalf("accepted mode %o: %v", mode, err)
		}
		if err := v.Delete("local"); !errors.Is(err, ErrKeystoreLocked) {
			t.Fatalf("allowed deletion with mode %o: %v", mode, err)
		}
	}
}

func TestFileVaultLimitsAndCleanup(t *testing.T) {
	dir := t.TempDir()
	v := newFileVault(dir)
	envelope := []byte(`{"account":"local","value":"test"}`)
	padded := append(envelope, bytes.Repeat([]byte(" "), 8193-len(envelope))...)
	for _, data := range [][]byte{padded, []byte("{"), []byte(`{"account":"other"}`)} {
		if err := os.WriteFile(v.path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := v.Get("local"); !errors.Is(err, ErrKeystoreLocked) || got != nil {
			t.Fatal("accepted oversized or malformed record", err)
		}
		if err := v.Delete("local"); err != nil {
			t.Fatal("cannot forget a damaged vault", err)
		}
	}
	// A directory at the destination forces the final rename to fail.
	if err := os.Mkdir(v.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := v.Set("local", []byte("test")); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatal("expected failed rename", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("failed write left a temporary record", err)
	}
}

func TestFileVaultReopenGroup(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := Open(ctx, dir, "local", newFileVault(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateGroup(ctx); err != nil {
		s.Close()
		t.Fatal(err)
	}
	before := snapshot(t, s)
	defer before.GroupKeys.Clear()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dir, "local", newFileVault(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := snapshot(t, reopened)
	defer after.GroupKeys.Clear()
	if after.Device.Identity.DeviceID() != before.Device.Identity.DeviceID() ||
		after.Manifest.GroupID == "" || after.Manifest.GroupID != before.Manifest.GroupID ||
		after.Manifest.Generation != before.Manifest.Generation || after.GroupKeys != before.GroupKeys {
		t.Fatal("reopening lost the device identity or group")
	}
}
