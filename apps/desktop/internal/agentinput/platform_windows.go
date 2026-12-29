package agentinput

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func installDirs() []string {
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	return []string{system, filepath.Join(system, "OpenSSH")}
}

func isolateTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

func installRoots() []string {
	roots := installDirs()
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if dir := os.Getenv(key); filepath.IsAbs(dir) {
			roots = append(roots, dir)
		}
	}
	return roots
}

func configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Dir = installDirs()[0]
	cmd.Env = []string{"PATH=" + cmd.Dir}
	for _, key := range []string{"SystemRoot", "USERPROFILE", "TEMP", "TMP", "LOCALAPPDATA", "APPDATA"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
}
