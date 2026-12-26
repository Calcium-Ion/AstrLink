package updates

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/QuantumNous/astrlink/desktop/internal/core/launcher"
)

// A previous release, autostart or a desktop restart may invoke the ELF
// directly. Enter the installed launcher once before NSGo loads GTK.
// Leave its environment intact for GTK and the WebKit helper processes.
func init() {
	if _, launched := os.LookupEnv("ASTRLINK_ORIGINAL_LIBS"); launched || os.Getenv("APPIMAGE") != "" {
		return
	}
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != "astrlink" {
		return
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(exe), "nsgo-gtk/lib/libgtk-4.so.1")); err != nil {
		return
	}
	cmdline, err := os.ReadFile("/proc/self/cmdline")
	if err != nil {
		log.Printf("GTK runtime launcher: %v", err)
	}
	if err = syscall.Exec(exe+"-launch", launcherArgs(exe+"-launch", cmdline, os.Args), os.Environ()); err != nil {
		log.Printf("GTK runtime launcher: %v", err)
	}
}

func preparePlatform(work, dir, target, _ string) (commitUpdate, error) {
	plan, err := planFiles(dir, target, "astrlink")
	if err != nil {
		return nil, err
	}
	return func() (bool, error) {
		if err := swapFiles(work, dir, target, plan, os.Rename); err != nil {
			return false, err
		}
		if err := refreshDesktopEntry(target); err != nil {
			log.Printf("desktop registration: %v", err)
		}
		return false, nil
	}, nil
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
		cmd := exec.Command(tool, filepath.Dir(path))
		cmd.Env = launcher.ChildEnv()
		return cmd.Run()
	}
	return nil
}
