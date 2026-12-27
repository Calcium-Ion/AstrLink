package agents

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// ClientOutput runs an installed client CLI without an interactive shell.
// GUI launches on macOS often do not inherit the user's full PATH.
func ClientOutput(ctx context.Context, client string, args ...string) ([]byte, error) {
	dirs := clientcatalog.ExecutableDirectories()
	if runtime.GOOS == "darwin" {
		app := map[string]string{"paseo": "Paseo.app", "lody": "Lody.app"}[client]
		if app != "" {
			dirs = append(dirs, filepath.Join("/Applications", app, "Contents", "Resources", "bin"))
		}
	}
	path := clientcatalog.FindExecutable(client, dirs)
	if path == "" {
		return nil, exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	hideWindow(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		// No environment, stderr or client account data on the webview bridge.
		return nil, errors.New("client command failed")
	}
	return out, nil
}
