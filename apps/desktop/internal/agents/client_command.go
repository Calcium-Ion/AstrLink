package agents

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

func clientBundles(client string) []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	app := map[string]string{"paseo": "Paseo.app", "lody": "Lody.app", "t3_code": "T3 Code.app"}[client]
	if app == "" {
		return nil
	}
	paths := []string{filepath.Join("/Applications", app)}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, "Applications", app))
	}
	return paths
}

// GUI launches on macOS often do not inherit the user's full PATH.
func clientExecutable(client string) string {
	dirs := clientcatalog.ExecutableDirectories()
	for _, app := range clientBundles(client) {
		dirs = append(dirs, filepath.Join(app, "Contents", "Resources", "bin"))
	}
	if client == "t3_code" {
		client = "t3"
	}
	return clientcatalog.FindExecutable(client, dirs)
}

// ClientDetected checks for a CLI or desktop app without launching either.
// A leftover settings directory alone does not establish an installation.
func ClientDetected(client string) bool {
	for _, app := range clientBundles(client) {
		if isDir(app) {
			return true
		}
	}
	if clientExecutable(client) != "" {
		return true
	}
	if client == "t3_code" {
		return OpensLinks("t3code")
	}
	return OpensLinks(client)
}

// ClientOutput runs an installed client CLI without an interactive shell.
func ClientOutput(ctx context.Context, client string, args ...string) ([]byte, error) {
	path := clientExecutable(client)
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
