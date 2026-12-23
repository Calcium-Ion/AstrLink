package updates

import (
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
)

// A manual update starts a new session. Don't replay the login, Finder
// launch or URL that originally opened the old session.
func relaunchArgs(args []string) []string {
	var clean []string
	for _, arg := range args {
		switch arg {
		case "--nsgo-launched-at-login", "-nsgo-launched-at-login", "--autostart", "--mygo-opened-at-login":
			continue
		}
		if strings.HasPrefix(arg, "-psn_") {
			continue
		}
		if scheme, _, ok := strings.Cut(arg, "://"); ok && (strings.EqualFold(scheme, "astrlink") || strings.EqualFold(scheme, "astrlink-isolated")) {
			continue
		}
		clean = append(clean, arg)
	}
	return clean
}

// AppImage mount paths and private GTK settings expire with this process.
func relaunchEnv(env []string) []string {
	var mount string
	for _, item := range env {
		if dir, ok := strings.CutPrefix(item, "APPDIR="); ok && path.IsAbs(dir) {
			mount = path.Clean(dir)
		}
	}
	var clean []string
	for _, item := range env {
		name, value, _ := strings.Cut(item, "=")
		switch name {
		case "APPIMAGE", "APPDIR", "ARGV0", "OWD", "GTK_PATH", "GIO_EXTRA_MODULES", "GSETTINGS_SCHEMA_DIR", "WEBKIT_EXEC_PATH",
			"ASTRLINK_RUNTIME", "ASTRLINK_APPDIR", "ASTRLINK_ORIGINAL_LIBS", "ASTRLINK_ORIGINAL_DATA":
			continue
		case "LD_LIBRARY_PATH", "XDG_DATA_DIRS":
			// The launcher normally restored the user's search paths already.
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
	return clean
}

func detach(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func restartAfterExit(file string, args []string) error {
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return &os.PathError{Op: "restart", Path: file, Err: os.ErrInvalid}
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c", `pid=$1; shift; while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done; exec "$@"`, "astrlink-restart", strconv.Itoa(os.Getpid()), file}, args...)...)
	cmd.Env = relaunchEnv(os.Environ())
	cmd.Dir = "/"
	return detach(cmd)
}
