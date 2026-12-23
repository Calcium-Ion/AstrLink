package updates

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/core/launcher"
)

func TestLinuxLoginThroughInstalledLauncher(t *testing.T) {
	const marker = "--nsgo-launched-at-login"
	if os.Getenv("ASTRLINK_TEST_LOGIN") == "1" {
		raw, err := os.ReadFile("/proc/self/cmdline")
		if err != nil || !slices.Contains(strings.Split(string(raw), "\x00"), marker) || os.Getenv("ASTRLINK_ORIGINAL_LIBS") != "/session/lib" {
			t.Fatalf("lost login marker or bypassed launcher: %q, %v", raw, err)
		}
		return
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "astrlink")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(self, exe); err != nil {
		t.Skipf("cannot hard-link test executable into temporary install: %v", err)
	}
	script, err := os.ReadFile("../../linux/AppRun")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+"-launch", script, 0755); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(dir, "nsgo-gtk/lib")
	if err := os.MkdirAll(lib, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib, "libgtk-4.so.1"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	for _, program := range []string{exe, exe + "-launch"} {
		cmd := exec.CommandContext(t.Context(), program, "-test.run=^TestLinuxLoginThroughInstalledLauncher$", "login", marker)
		cmd.Env = append(launcher.ChildEnv(), "ASTRLINK_TEST_LOGIN=1", "LD_LIBRARY_PATH=/session/lib")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("login via %s: %v\n%s", program, err, out)
		}
	}
}
