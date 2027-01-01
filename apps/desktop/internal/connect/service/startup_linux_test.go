package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxLocalVaultLifecycle(t *testing.T) {
	// With no desktop shell, NSGo reports an unavailable system store.
	// Leave Vault unset to exercise the real platform selection on each start.
	ctx := t.Context()
	cfg := offlineRelayConfig(t, new(memoryBox))
	cfg.Directory, cfg.DeviceName = t.TempDir(), "local"
	db := filepath.Join(cfg.Directory, "connect.db")
	file := filepath.Join(cfg.Directory, "connect-local.vault")
	checkAbsent := func() {
		t.Helper()
		for _, path := range []string{db, file} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected %s to be absent, got %v", path, err)
			}
		}
	}

	s := installation(t, cfg)
	must(t, s.Resume(ctx))
	fresh, err := s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if fresh.Enabled || fresh.Paused || fresh.KeystoreLocked || fresh.LocalKeyFileFallback {
		t.Fatal("fresh startup reported an existing or locked installation")
	}
	checkAbsent()
	first, err := s.Bridge().Enable(ctx, "relay")
	must(t, err)
	if !first.Enabled || !first.Transports.Relay || first.KeystoreLocked || !first.LocalKeyFileFallback || first.LocalDeviceID == "" {
		t.Fatal("relay activation did not create a local identity")
	}
	info, err := os.Lstat(file)
	must(t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected vault mode %v", info.Mode())
	}
	s.Close()

	cold := installation(t, cfg)
	must(t, cold.Resume(ctx))
	resumed, err := cold.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !resumed.Enabled || !resumed.Transports.Relay || resumed.KeystoreLocked || !resumed.LocalKeyFileFallback || resumed.LocalDeviceID != first.LocalDeviceID {
		t.Fatal("resume lost the file-backed relay identity")
	}
	forgotten, err := cold.Bridge().Disable(ctx, true)
	must(t, err)
	if forgotten.Enabled || forgotten.KeystoreLocked || forgotten.ForgetPending || forgotten.LocalKeyFileFallback || forgotten.LocalDeviceID != "" {
		t.Fatal("forget left a local identity or locked state")
	}
	checkAbsent()
}
