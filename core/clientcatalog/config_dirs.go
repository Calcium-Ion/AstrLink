package clientcatalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ToolDirs holds the configuration directories that moved away from their
// default place in a home, as CC Switch's directory settings record them;
// "" keeps the default. Cursor has none.
type ToolDirs struct {
	Claude string
	Codex  string
	Grok   string
	// Gemini is Gemini CLI's directory, `~/.gemini` by default.
	Gemini string
	// OpenCode is OpenCode's config directory, `~/.config/opencode` by
	// default.
	OpenCode string
	// OpenClaw is OpenClaw's directory, `~/.openclaw` by default.
	OpenClaw string
	// Pi is Pi's agent directory, `~/.pi/agent` by default.
	Pi string
}

// ConfigDirs returns the configuration directories CC Switch's settings
// move each app to, so agent installs and client configs reach the same
// directories, inside WSL included. Missing or unreadable settings move
// nothing.
func ConfigDirs(home string) ToolDirs {
	var settings map[string]any
	if raw, err := os.ReadFile(filepath.Join(home, ".cc-switch", "settings.json")); err == nil {
		_ = json.Unmarshal(raw, &settings)
	}
	dir := func(key string) string {
		raw, _ := settings[key].(string)
		return resolveDir(home, raw)
	}
	return ToolDirs{
		Claude:   dir("claudeConfigDir"),
		Codex:    dir("codexConfigDir"),
		Grok:     dir("grokConfigDir"),
		Gemini:   dir("geminiConfigDir"),
		OpenCode: dir("opencodeConfigDir"),
		OpenClaw: dir("openclawConfigDir"),
		Pi:       dir("piConfigDir"),
	}
}

// resolveDir resolves a directory setting the way CC Switch does: `~` is
// the home, and anything still relative is ignored.
func resolveDir(home, raw string) string {
	raw = strings.TrimSpace(raw)
	path := raw
	switch {
	case raw == "":
		return ""
	case raw == "~":
		path = home
	case strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`):
		parts := strings.FieldsFunc(raw[2:], func(c rune) bool { return c == '/' || c == '\\' })
		path = filepath.Join(append([]string{home}, parts...)...)
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return path
}
