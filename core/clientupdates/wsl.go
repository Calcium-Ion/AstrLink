package clientupdates

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// wslDistribution is a registered WSL distribution.
type wslDistribution struct {
	Name    string
	Running bool
}

// wslShareRoot is the distribution's root as Windows reaches it. Reaching it
// starts a stopped distribution.
func wslShareRoot(distribution string) string { return `\\wsl$\` + distribution }

// wslMountRoot is where the distribution mounts Windows drives, read from its
// `/etc/wsl.conf`.
func wslMountRoot(distribution string) string {
	conf, _ := os.ReadFile(filepath.Join(wslShareRoot(distribution), "etc", "wsl.conf"))
	return parseWSLMountRoot(string(conf))
}

func parseWSLMountRoot(conf string) string {
	root := "/mnt"
	section := ""
	for _, line := range strings.Split(conf, "\n") {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "["); ok {
			if name, ok := strings.CutSuffix(name, "]"); ok {
				section = strings.ToLower(strings.TrimSpace(name))
				continue
			}
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if section == "automount" && strings.EqualFold(strings.TrimSpace(key), "root") {
			value = strings.Trim(strings.TrimSpace(value), `"`)
			if strings.HasPrefix(value, "/") {
				return strings.TrimRight(value, "/")
			}
		}
	}
	return root
}

// decodeWSLOutput reads wsl.exe's output: its own in UTF-16 unless it honours
// `WSL_UTF8`, the Linux commands it runs in UTF-8.
func decodeWSLOutput(data []byte) string {
	var text string
	if strings.IndexByte(string(data), 0) >= 0 {
		units := make([]uint16, len(data)/2)
		for i := range units {
			units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
		}
		text = string(utf16.Decode(units))
	} else {
		text = strings.ToValidUTF8(string(data), string(utf8.RuneError))
	}
	return strings.TrimLeft(text, "\ufeff")
}

// parseWSLNames reads `wsl.exe --list --quiet`, skipping Docker Desktop's
// internal distributions and any name that cannot be a share path segment.
func parseWSLNames(output string) []string {
	var names []string
	for _, line := range strings.Split(output, "\n") {
		name := strings.TrimFunc(line, func(c rune) bool { return unicode.IsSpace(c) || c == 0 })
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "docker-desktop") ||
			strings.IndexFunc(name, func(c rune) bool { return unicode.IsControl(c) || strings.ContainsRune(`\/:*?"<>|`, c) }) >= 0 {
			continue
		}
		names = append(names, name)
	}
	return names
}
