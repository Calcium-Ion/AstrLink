package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The Tauri shell started at login through its own entries, named after
// the product ("AstrLink", "AstrLink Dev" for the development instance)
// and passing LegacyAutostartArg. The previous login item is named after the
// bundle identifier, so an old entry left behind would start the app a
// second time, or at all once autostart is turned off. They are removed
// at startup; only one that passes the argument is the shell's.

const legacyLoginArg = "--mygo-opened-at-login"

// LegacyAutostartArg is the argument the Tauri shell's login entries
// passed. A launch that has it is a login launch.
const LegacyAutostartArg = "--autostart"

// legacyAutostart finds the shell's login entries of one instance.
type legacyAutostart struct {
	goos string
	home string
	name string
	// identifier and removeMyGo clean up a stale MyGo --mygo-opened-at-login
	// entry under the bundle ID when autostart is disabled in preferences.
	identifier string
	xdgConfig  string
	removeMyGo bool
	// run removes the Windows Run entry; nil elsewhere.
	run legacyRunEntries
}

// legacyRunEntries are the values of the user's Run key and Task Manager's
// StartupApproved\Run key (Windows).
type legacyRunEntries interface {
	Value(name string) (string, bool, error)
	Delete(name string) error
}

// files are the shell's entry files: a launch agent on macOS (the plugin
// used launch agents, not login items) and an autostart desktop entry
// under ~/.config on Linux, whatever XDG_CONFIG_HOME says.
func (l legacyAutostart) files() []string {
	switch l.goos {
	case "darwin":
		return []string{filepath.Join(l.home, "Library", "LaunchAgents", l.name+".plist")}
	case "linux", "freebsd", "openbsd", "netbsd":
		return []string{filepath.Join(l.home, ".config", "autostart", l.name+".desktop")}
	}
	return nil
}

func (l legacyAutostart) myGoFiles() []string {
	if !l.removeMyGo || l.identifier == "" || strings.ContainsAny(l.identifier, "/\\") {
		return nil
	}
	switch l.goos {
	case "darwin":
		return []string{filepath.Join(l.home, "Library", "LaunchAgents", l.identifier+".plist")}
	case "linux", "freebsd", "openbsd", "netbsd":
		config := l.xdgConfig
		if !filepath.IsAbs(config) {
			config = filepath.Join(l.home, ".config")
		}
		return []string{filepath.Join(config, "autostart", l.identifier+".desktop")}
	}
	return nil
}

// isLegacyEntry reports whether an entry file is the shell's: it starts
// the app with arg.
func isLegacyEntry(goos string, data []byte, arg string) bool {
	text := string(data)
	if goos == "darwin" {
		return strings.Contains(text, "<string>"+arg+"</string>")
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if exec, ok := strings.CutPrefix(line, "Exec="); ok && isLegacyCommand(exec, arg) {
			return true
		}
	}
	return false
}

// isLegacyCommand reports whether a login command line passes arg.
func isLegacyCommand(command, arg string) bool {
	return strings.HasSuffix(strings.TrimSpace(command), " "+arg)
}

// Remove deletes the shell's entries and reports those it removed.
func (l legacyAutostart) Remove() ([]string, error) {
	var removed []string
	var errs []error
	removeFiles := func(paths []string, arg string) {
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !isLegacyEntry(l.goos, data, arg) {
				continue
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			removed = append(removed, path)
		}
	}
	removeFiles(l.files(), LegacyAutostartArg)
	removeFiles(l.myGoFiles(), legacyLoginArg)
	removeRun := func(name, arg string) {
		if l.run == nil || name == "" {
			return
		}
		command, ok, err := l.run.Value(name)
		switch {
		case err != nil:
			errs = append(errs, err)
		case ok && isLegacyCommand(command, arg):
			if err := l.run.Delete(name); err != nil {
				errs = append(errs, err)
			} else {
				removed = append(removed, `HKCU\`+legacyRunKey+`\`+name)
			}
		}
	}
	removeRun(l.name, LegacyAutostartArg)
	if l.removeMyGo {
		removeRun(l.identifier, legacyLoginArg)
	}
	return removed, errors.Join(errs...)
}

const (
	legacyRunKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	legacyApprovedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)
