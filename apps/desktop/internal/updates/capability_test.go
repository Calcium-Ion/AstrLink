package updates

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

func simulateContainer(t *testing.T, container bool) {
	t.Helper()
	previous := detectContainer
	t.Cleanup(func() { detectContainer = previous })
	detectContainer = func() bool { return container }
}

func TestExplicitProbePrecedesContainerDetection(t *testing.T) {
	simulateContainer(t, true)
	h := newHarness(t, "1.0.0", func(c *Config) {
		c.ProbeInstall = func() InstallCapability { return InstallCapability{Unattended, "test_install"} }
	})
	if got := h.m.Snapshot().InstallCapability; got.Mode != Unattended || got.Reason != "test_install" {
		t.Fatal(got)
	}
	h.m.cfg.ProbeInstall = nil
	if got := h.m.Coordinator().Plan(); got.Mode != ManualOnly || got.Reason != "container" || InstallSupported() {
		t.Fatal(got)
	}
}

func TestInstallCapabilityLayouts(t *testing.T) {
	t.Setenv("APPIMAGE", "")
	dir := t.TempDir()
	if err := updatearchive.WriteFileList(dir, []string{"astrlink", "AstrLink.exe"}); err != nil {
		t.Fatal(err)
	}
	mac := filepath.Join(dir, "AstrLink.app", "Contents", "MacOS", "AstrLink")
	image := filepath.Join(dir, "AstrLink.AppImage")
	if err := os.WriteFile(image, nil, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, goos, exe, image string
		container, readOnly    bool
		want                   InstallMode
	}{
		{"mac", "darwin", mac, "", false, false, Unattended},
		{"mac protected", "darwin", mac, "", false, true, LocalAuthRequired},
		{"mac layout", "darwin", "/bin/tool", "", false, false, ManualOnly},
		{"user windows", "windows", filepath.Join(dir, "AstrLink.exe"), "", false, false, Unattended},
		{"windows protected", "windows", filepath.Join(dir, "AstrLink.exe"), "", false, true, LocalAuthRequired},
		{"linux", "linux", filepath.Join(dir, "astrlink"), "", false, false, Unattended},
		{"linux protected", "linux", filepath.Join(dir, "astrlink"), "", false, true, LocalAuthRequired},
		{"unowned protected", "linux", filepath.Join(dir, "other"), "", false, true, ManualOnly},
		{"unowned", "linux", filepath.Join(dir, "other"), "", false, false, ManualOnly},
		{"appimage", "linux", "/mount/astrlink", image, false, false, Unattended},
		{"appimage readonly", "linux", "/mount/astrlink", image, false, true, LocalAuthRequired},
		{"container", "linux", "/mount/astrlink", image, true, false, ManualOnly},
		{"other", "plan9", "astrlink", "", false, false, ManualOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := probeLayout(tc.goos, tc.exe, tc.image, tc.container, func(string) bool { return !tc.readOnly })
			if got.Mode != tc.want || got.Reason == "" {
				t.Fatal(got)
			}
		})
	}
}

func TestInstallCapabilityBuilds(t *testing.T) {
	for _, tc := range []struct {
		reason    string
		configure func(*Config)
	}{
		{"development", func(c *Config) { c.Development = true }},
		{"missing_signing_key", func(c *Config) { c.PublicKey = "" }},
		{"missing_signing_key", func(c *Config) { c.PublicKey = "bad" }},
	} {
		h := newHarness(t, "1.0.0", tc.configure)
		if got := h.m.Snapshot().InstallCapability; got.Mode != ManualOnly || got.Reason != tc.reason {
			t.Fatal(got)
		}
	}
}

func TestAppImageEnvironmentAffectsLinuxOnly(t *testing.T) {
	t.Setenv("APPIMAGE", "stale")
	canWrite := func(string) bool { return true }
	mac := filepath.Join(t.TempDir(), "App.app", "Contents", "MacOS", "App")
	if got := probeLayout("darwin", mac, "", false, canWrite); got.Mode != Unattended {
		t.Fatal(got)
	}
	if got := probeLayout("linux", mac, "", false, canWrite); got.Mode != ManualOnly {
		t.Fatal(got)
	}
	if got := probeLayout("windows", filepath.Join(t.TempDir(), "App.exe"), "", false, func(string) bool { t.Fatal("probed unmanaged directory"); return false }); got.Mode != ManualOnly {
		t.Fatal(got)
	}
}
