//go:build !windows

package agentinput

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func installDirs() []string {
	return []string{"/usr/bin", "/bin", "/usr/local/bin", "/opt/homebrew/bin"}
}

func installRoots() []string {
	return append(installDirs(), "/opt/homebrew/Cellar", "/usr/local/Cellar")
}

func isolateTerminal(cmd *exec.Cmd) {
	// A child must not write around the filtered pipes via /dev/tty.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func configure(cmd *exec.Cmd) {
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=" + strings.Join(installDirs(), ":"), "LANG=en_US.UTF-8"}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
}
