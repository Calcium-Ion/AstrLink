package updates

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// A previous release, autostart or a desktop restart may invoke the ELF
// directly. Enter the installed launcher once before NSGo loads GTK.
//
// Linux packages must use CGO_ENABLED=0 (checked by verify-desktop.mjs).
// In that build Setenv/Unsetenv update only Go's environment, so Core and
// workers inherit the original paths via os.Environ while purego GTK and
// WebKit helpers still see the launcher's paths in libc. A cgo build also
// updates libc and must not be packaged with the private GTK runtime.
func init() {
	if _, launched := os.LookupEnv("ASTRLINK_ORIGINAL_LIBS"); !launched {
		exe, err := os.Executable()
		if err != nil || filepath.Base(exe) != "astrlink" || os.Getenv("APPIMAGE") != "" {
			return
		}
		dir := filepath.Dir(exe)
		if _, err = os.Stat(filepath.Join(dir, "nsgo-gtk/lib/libgtk-4.so.1")); err != nil {
			return
		}
		launcher := filepath.Join(dir, "astrlink-launch")
		if err = syscall.Exec(launcher, append([]string{launcher}, os.Args[1:]...), os.Environ()); err != nil {
			log.Printf("GTK runtime launcher: %v", err)
		}
		return
	}
	for name, backup := range map[string]string{"LD_LIBRARY_PATH": "ASTRLINK_ORIGINAL_LIBS", "XDG_DATA_DIRS": "ASTRLINK_ORIGINAL_DATA"} {
		if value := os.Getenv(backup); value != "" {
			os.Setenv(name, value)
		} else {
			os.Unsetenv(name)
		}
		os.Unsetenv(backup)
	}
}

func installPlatform(work, dir, target, _ string) (bool, error) {
	plan, err := planFiles(dir, target, "astrlink")
	if err != nil {
		return false, err
	}
	if err = swapFiles(work, dir, target, plan, os.Rename); err != nil {
		return false, err
	}
	if err = refreshDesktopEntry(target); err != nil {
		log.Printf("desktop registration: %v", err)
	}
	return false, nil
}

// Refresh only a registration that points to this portable install.
func refreshDesktopEntry(target string) error {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		data = filepath.Join(home, ".local/share")
	}
	path := filepath.Join(data, "applications/astrlink.desktop")
	old, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	exe := filepath.Join(target, "astrlink")
	if strings.ContainsAny(exe, "\r\n") {
		return fmt.Errorf("invalid desktop executable path")
	}
	// Accept both older unescaped registrations and our refreshed entries.
	matches := func(file string) bool {
		return strings.Contains(string(old), `Exec="`+file+`"`) || strings.Contains(string(old), desktopExec(file))
	}
	if !matches(exe) && !matches(exe+"-launch") {
		return nil
	}
	entry, err := os.ReadFile(filepath.Join(target, "astrlink.desktop"))
	if err != nil {
		return err
	}
	text := strings.NewReplacer("Exec=astrlink", desktopExec(exe+"-launch"), "Icon=astrlink", "Icon="+exe+".png").Replace(string(entry))
	if err = os.WriteFile(path, []byte(text), 0644); err != nil {
		return err
	}
	if tool, err := exec.LookPath("update-desktop-database"); err == nil {
		return exec.Command(tool, filepath.Dir(path)).Run()
	}
	return nil
}
