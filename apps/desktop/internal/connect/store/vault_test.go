package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
			if tc.goos == "linux" {
				v, ok := got.(*linuxVault)
				if !ok || v.file.path != filepath.Join(dir, "connect-local.vault") || *v.sys.(*migratingVault) != *SystemVault(isolated) {
					t.Fatalf("Linux selected %T or wrong namespace", got)
				}
			} else if tc.file {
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
	v := newFileVault(dir, "connect-dev.vault")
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
	v := newFileVault(t.TempDir(), "connect-dev.vault")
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
	v := newFileVault(t.TempDir(), "connect-dev.vault")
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
	v := newFileVault(t.TempDir(), "connect-dev.vault")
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
	if err := v.Set("local", []byte("overwrite")); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatal("accepted a symlink for write", err)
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
	v := newFileVault(t.TempDir(), "connect-dev.vault")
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
	v := newFileVault(dir, "connect-dev.vault")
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
	s, err := Open(ctx, dir, "local", newFileVault(dir, "connect-dev.vault"))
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
	reopened, err := Open(ctx, dir, "local", newFileVault(dir, "connect-dev.vault"))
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

type unavailableVault struct{}

func (unavailableVault) Get(string) ([]byte, error) { return nil, keystore.ErrUnavailable }
func (unavailableVault) Set(string, []byte) error   { return keystore.ErrUnavailable }
func (unavailableVault) Delete(string) error        { return keystore.ErrUnavailable }

func testLinuxVault(directory string, sys Vault) *linuxVault {
	v := platformVault("linux", false, false, directory, false).(*linuxVault)
	v.sys = sys
	return v
}

func TestLinuxSystemVault(t *testing.T) {
	sys := new(testVault)
	v := testLinuxVault(t.TempDir(), sys)
	if _, err := v.Get("a"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal(err)
	}
	if err := v.Set("a", []byte("secret")); err != nil {
		t.Fatal(err)
	}
	data, err := v.Get("a")
	if err != nil || !bytes.Equal(data, sys.data) || string(data) != "secret" || v.UsingLocalFile("a") {
		t.Fatal("system store not used", err)
	}
	// Disappearance after a successful read must not move the identity.
	v.sys = unavailableVault{}
	if err := v.Set("a", []byte("other")); err != ErrKeystoreLocked || v.UsingLocalFile("a") {
		t.Fatal("downgraded on outage", err)
	}
	v.sys = sys
	if err := v.Delete("a"); err != nil || sys.data != nil {
		t.Fatal("system delete failed", err)
	}
}

func TestLinuxLockedVault(t *testing.T) {
	v := testLinuxVault(t.TempDir(), &testVault{locked: true})
	_, getErr := v.Get("a")
	for _, err := range []error{getErr, v.Set("a", []byte("secret")), v.Delete("a")} {
		if err != ErrKeystoreLocked {
			t.Fatal("expected redacted lock error", err)
		}
	}
	if _, err := os.Lstat(v.file.path); !errors.Is(err, os.ErrNotExist) || v.UsingLocalFile("a") {
		t.Fatal("downgraded locked keyring", err)
	}
}

func TestLinuxFileVaultReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	v := testLinuxVault(dir, unavailableVault{})
	ctx := t.Context()
	s, err := Open(ctx, dir, "device", v)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, s)
	defer before.GroupKeys.Clear()
	if !s.UsingLocalFile() || !v.UsingLocalFile(s.account) {
		t.Fatal("missing file indicator")
	}
	if runtime.GOOS != "windows" {
		for path, perm := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "connect-local.vault"): 0600} {
			if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != perm {
				t.Fatalf("want mode %o, got %v, %v", perm, info, err)
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again := testLinuxVault(dir, &testVault{locked: true})
	reopened, err := Open(ctx, dir, "device", again)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := snapshot(t, reopened)
	defer after.GroupKeys.Clear()
	if !again.UsingLocalFile(reopened.account) || after.Device.Identity.DeviceID() != before.Device.Identity.DeviceID() || after.Manifest.GroupID == "" || after.Manifest.GroupID != before.Manifest.GroupID || after.GroupKeys != before.GroupKeys {
		t.Fatal("file identity lost after Secret Service started")
	}
	if _, err := again.Get("another"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal("read another account", err)
	}
	if err := again.Set("another", []byte("secret")); err != ErrKeystoreLocked {
		t.Fatal("overwrote another account", err)
	}
	if err := again.Delete("another"); err != ErrKeystoreLocked || !again.UsingLocalFile(reopened.account) {
		t.Fatal("deleted another account", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	again.sys = new(testVault)
	if err := again.Delete(reopened.account); err != nil || again.UsingLocalFile(reopened.account) {
		t.Fatal("file delete failed", err)
	}
}

type failingSystemVault struct{ err error }

func (v failingSystemVault) Get(string) ([]byte, error) { return nil, v.err }
func (v failingSystemVault) Set(string, []byte) error   { return v.err }
func (v failingSystemVault) Delete(string) error        { return v.err }

func TestLinuxFallbackRequiresExplicitUnavailable(t *testing.T) {
	for _, failure := range []error{os.ErrPermission, context.Canceled, io.ErrUnexpectedEOF, errors.New("locked collection")} {
		v := testLinuxVault(t.TempDir(), failingSystemVault{failure})
		if _, err := v.Get("local"); err != ErrKeystoreLocked {
			t.Fatalf("read failure %v returned %v", failure, err)
		}
		if err := v.Set("local", []byte("secret")); err != ErrKeystoreLocked {
			t.Fatalf("write failure %v returned %v", failure, err)
		}
		if _, err := os.Lstat(v.file.path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created a file after a keyring error", err)
		}
	}
	v := testLinuxVault(t.TempDir(), failingSystemVault{fmt.Errorf("secret service: %w", keystore.ErrUnavailable)})
	if _, err := v.Get("local"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal("expected missing file", err)
	}
	if err := v.Set("local", []byte("secret")); err != nil || !v.UsingLocalFile("local") {
		t.Fatal("explicitly unavailable system vault did not select file", err)
	}
}

func TestLinuxForgetRequiresConfirmedRemoval(t *testing.T) {
	for _, failure := range []error{keystore.ErrUnavailable, os.ErrPermission, context.Canceled, ErrKeystoreLocked} {
		v := testLinuxVault(t.TempDir(), failingSystemVault{failure})
		if err := v.Delete("local"); err != ErrKeystoreLocked {
			t.Fatalf("forgot unavailable keyring on %v: %v", failure, err)
		}
		if err := v.file.Set("other", []byte("untouched")); err != nil {
			t.Fatal(err)
		}
		if err := v.Delete("local"); err != ErrKeystoreLocked || !v.file.UsingLocalFile("other") {
			t.Fatal("unrelated file masked keyring failure", err)
		}
	}
	for _, tc := range []struct {
		name         string
		sysErr, want error
	}{
		{"absent", keystore.ErrUnavailable, nil},
		{"missing", keystore.ErrNotFound, nil},
		{"denied", os.ErrPermission, ErrKeystoreLocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := testLinuxVault(t.TempDir(), failingSystemVault{tc.sysErr})
			if err := v.file.Set("local", []byte("private")); err != nil {
				t.Fatal(err)
			}
			if err := v.Delete("local"); err != tc.want {
				t.Fatal("delete result", err)
			}
			if _, err := os.Lstat(v.file.path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("local file retained", err)
			}
			if tc.sysErr == keystore.ErrUnavailable && v.Delete("local") != ErrKeystoreLocked {
				t.Fatal("retry assumed a file still existed")
			}
		})
	}
	sys := &testVault{data: []byte("old")}
	v := testLinuxVault(t.TempDir(), sys)
	if err := v.file.Set("local", []byte("private")); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete("local"); err != nil || sys.data != nil || v.file.UsingLocalFile("local") {
		t.Fatal("did not clear both copies", err)
	}
	if err := v.Delete("local"); err != nil {
		t.Fatal("missing keyring credential should confirm deletion", err)
	}
}

func TestFileVaultReportsOnlyReadableAccount(t *testing.T) {
	v := testLinuxVault(t.TempDir(), unavailableVault{})
	if err := v.Set("mine", []byte("valid")); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		for _, backend := range []interface{ UsingLocalFile(string) bool }{v, v.file} {
			if backend.UsingLocalFile("mine") != want || backend.UsingLocalFile("other") {
				t.Fatal("incorrect file indicator")
			}
		}
	}
	check(true)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(v.file.path, 0644); err != nil {
			t.Fatal(err)
		}
		check(false)
		if err := os.Chmod(v.file.path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"{", `{"account":"mine"}`, `{"account":"mine","value":""}`} {
		if err := os.WriteFile(v.file.path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(false)
		if err := v.Delete("mine"); err != ErrKeystoreLocked {
			t.Fatal("damaged file masked unavailable keyring", err)
		}
	}
}
