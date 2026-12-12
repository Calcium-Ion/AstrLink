package clientcatalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// UnixBinDirectories are conventional installation locations that desktop
// processes may not inherit from a terminal. WSL checks use the same list.
func UnixBinDirectories(home string) []string {
	return []string{
		filepath.Join(home, ".local", "bin"), filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".volta", "bin"),
		filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".opencode", "bin"), filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".local", "share", "mise", "shims"), filepath.Join(home, ".asdf", "shims"), filepath.Join(home, ".nvm", "current", "bin"),
		"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin",
	}
}

func WindowsBinDirectories(appData, local string) []string {
	var paths []string
	if appData != "" {
		paths = append(paths, filepath.Join(appData, "npm"))
	}
	if local != "" {
		paths = append(paths, filepath.Join(local, "Programs", "OpenAI", "Codex", "bin"), filepath.Join(local, "agy", "bin"), filepath.Join(local, "Programs", "oi"))
	}
	return paths
}

// ExecutableDirectories only uses absolute paths, and never executes a
// login shell or a candidate program during discovery.
func ExecutableDirectories() []string {
	home, _ := os.UserHomeDir()
	candidates := filepath.SplitList(os.Getenv("PATH"))
	candidates = append(candidates, os.Getenv("NVM_BIN"), os.Getenv("PNPM_HOME"))
	if runtime.GOOS == "windows" {
		candidates = append(candidates, WindowsBinDirectories(os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"))...)
		candidates = append(candidates, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".bun", "bin"))
	} else {
		candidates = append(candidates, UnixBinDirectories(home)...)
	}
	paths := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		if filepath.IsAbs(dir) && !slices.Contains(paths, dir) {
			paths = append(paths, dir)
		}
	}
	return paths
}

func FindExecutable(command string, dirs []string) string {
	if strings.HasPrefix(command, "~/") || strings.HasPrefix(command, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			command = filepath.Join(home, command[2:])
		}
	}
	if filepath.IsAbs(command) {
		if path, err := exec.LookPath(command); err == nil {
			return path
		}
		return ""
	}
	if command == "" || command == "." || command == ".." || filepath.VolumeName(command) != "" || strings.ContainsAny(command, `/\`) {
		return ""
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
			return path
		}
	}
	return ""
}
