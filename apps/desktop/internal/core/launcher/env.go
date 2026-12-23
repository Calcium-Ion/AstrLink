// Package launcher separates the desktop's native runtime from its children.
package launcher

import (
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
)

// ChildEnv returns a fresh environment for Core, its workers and external tools.
func ChildEnv() []string {
	env := os.Environ()
	if runtime.GOOS == "linux" {
		return SanitizeChildEnv(env)
	}
	// A program in a newly opened terminal does not own the supervisor's pipe.
	return slices.DeleteFunc(env, func(item string) bool {
		name, _, _ := strings.Cut(item, "=")
		return strings.EqualFold(name, "ASTRLINK_DEV_SHUTDOWN_STDIN")
	})
}

// SanitizeChildEnv undoes AppRun's changes in a copy. Changing the process
// environment here would also affect GTK and the helpers WebKit starts.
func SanitizeChildEnv(env []string) []string {
	var mount string
	var packaged bool
	original := make(map[string]string)
	for _, item := range env {
		name, value, _ := strings.Cut(item, "=")
		switch name {
		case "ASTRLINK_ORIGINAL_LIBS":
			original["LD_LIBRARY_PATH"] = value
		case "ASTRLINK_ORIGINAL_DATA":
			original["XDG_DATA_DIRS"] = value
		case "APPDIR":
			packaged = true
			if path.IsAbs(value) {
				mount = path.Clean(value)
			}
		case "APPIMAGE", "ASTRLINK_RUNTIME", "ASTRLINK_APPDIR":
			packaged = true
		}
	}
	clean := make([]string, 0, len(env))
	for _, item := range env {
		name, value, _ := strings.Cut(item, "=")
		if strings.HasPrefix(name, "ASTRLINK_ORIGINAL_") || name == "ASTRLINK_DEV_SHUTDOWN_STDIN" {
			continue
		}
		switch name {
		case "APPIMAGE", "APPDIR", "ARGV0", "OWD", "GTK_PATH", "GIO_EXTRA_MODULES", "GSETTINGS_SCHEMA_DIR", "WEBKIT_EXEC_PATH",
			"ASTRLINK_RUNTIME", "ASTRLINK_APPDIR":
			if packaged || len(original) > 0 {
				continue
			}
		case "LD_LIBRARY_PATH", "XDG_DATA_DIRS":
			if _, saved := original[name]; saved {
				continue
			}
			// Older images did not save both paths. Drop only entries in
			// the expiring mount, preserving the rest of the session.
			if mount != "" {
				paths := slices.DeleteFunc(strings.Split(value, ":"), func(dir string) bool {
					dir = path.Clean(dir)
					return dir == mount || strings.HasPrefix(dir, mount+"/")
				})
				if len(paths) == 0 {
					continue
				}
				item = name + "=" + strings.Join(paths, ":")
			}
		}
		clean = append(clean, item)
	}
	for _, name := range []string{"LD_LIBRARY_PATH", "XDG_DATA_DIRS"} {
		if value := original[name]; value != "" {
			clean = append(clean, name+"="+value)
		}
	}
	return clean
}
