package clientupdates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const wslListTimeout = 10 * time.Second

func wslDistributions() []wslDistribution {
	all, err := runWSL([]string{"--list", "--quiet"}, wslListTimeout)
	if err != nil {
		return nil
	}
	names := parseWSLNames(all)
	var running []string
	if output, err := runWSL([]string{"--list", "--running", "--quiet"}, wslListTimeout); err == nil {
		running = parseWSLNames(output)
	}
	found := make([]wslDistribution, len(names))
	for i, name := range names {
		found[i] = wslDistribution{Name: name, Running: slices.Contains(running, name)}
	}
	return found
}

func wslLauncher() (string, error) {
	system := os.Getenv("SystemRoot")
	if system == "" {
		system = `C:\Windows`
	}
	path := filepath.Join(system, "System32", "wsl.exe")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return path, nil
	}
	return "", errors.New("WSL is not installed")
}

type wslCapped struct{ bytes.Buffer }

func (c *wslCapped) Write(p []byte) (int, error) {
	if room := 64*1024 - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

var _ io.Writer = (*wslCapped)(nil)

func runWSL(args []string, timeout time.Duration) (string, error) {
	path, err := wslLauncher()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	var stdout, stderr wslCapped
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("wsl.exe %s timed out", strings.Join(args, " "))
	}
	out := decodeWSLOutput(stdout.Bytes())
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", fmt.Errorf("wsl.exe %s failed: %s", strings.Join(args, " "), strings.TrimSpace(decodeWSLOutput(stderr.Bytes())+"\n"+out))
	}
	if err != nil {
		return "", fmt.Errorf("unable to run wsl.exe: %v", err)
	}
	return out, nil
}
