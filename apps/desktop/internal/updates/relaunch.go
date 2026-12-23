package updates

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// AppImage mount paths and private GTK settings expire with this process.
func relaunchEnv(env []string) []string {
	var clean []string
	for _, item := range env {
		name, _, _ := strings.Cut(item, "=")
		switch name {
		case "APPIMAGE", "APPDIR", "ARGV0", "OWD", "LD_LIBRARY_PATH", "GTK_PATH", "GIO_EXTRA_MODULES", "GSETTINGS_SCHEMA_DIR", "XDG_DATA_DIRS", "WEBKIT_EXEC_PATH", "ASTRLINK_RUNTIME", "ASTRLINK_APPDIR":
			continue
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
