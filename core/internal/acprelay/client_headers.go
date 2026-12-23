package acprelay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/tailscale/hujson"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Overrides are scoped to the child launch. Unknown, malformed or conflicting
// settings must leave a functioning, untagged client.
func configureClient(cmd *exec.Cmd, client, gateway string, tag *callTag) (*callTag, *clientHook) {
	if gateway == "" || client == "" || tag != nil && (!validHandle(tag.ID) || !validHandle(tag.Proof)) {
		return nil, nil
	}
	if client == "pi" {
		hook := installPiHook(cmd, gateway, tag)
		if hook == nil {
			return nil, nil
		}
		return tag, hook
	}
	env := launchEnv(cmd)
	if client == "dimagent" {
		if dim := env.dimClient(cmd, gateway); dim != nil {
			dim.next = tag
			return tag, &clientHook{single: tag != nil, dim: dim}
		}
		return nil, nil
	}
	if client == "deepseek_harness" {
		if hook := installDSHHook(cmd, gateway, tag); hook != nil {
			return tag, hook
		}
		return nil, nil
	}
	if tag == nil {
		switch client {
		case "opencode":
			return nil, env.installOpenCodeHook(cmd, gateway)
		case "gemini":
			return nil, env.installGeminiHook(cmd, gateway)
		case "codex", "claude":
		default:
			return nil, nil
		}
	}
	var key, value string
	switch client {
	case "claude":
		if !env.claudeGateway(cmd.Dir, gateway) {
			return nil, nil
		}
		if tag == nil {
			return nil, env.installTurnBridge(cmd, "CLAUDE_CODE_EXECUTABLE", gateway, nil)
		}
		key = "ANTHROPIC_CUSTOM_HEADERS"
		value = tag.appendHeaders(env[key], "\n")
	case "gemini":
		key, value = env.geminiHeaders(cmd.Dir, gateway, tag)
	case "codex":
		return env.codexLaunch(cmd, gateway, tag)
	case "copilot_cli":
		return env.copilotLaunch(cmd, gateway, tag)
	case "grok_build":
		key, value = env.grokConfig(gateway, tag)
	case "opencode":
		key, value = env.openCodeConfig(cmd.Dir, gateway, tag, nil)
	}
	if key == "" {
		return nil, nil
	}
	cmd.Env = append(cmd.Env, key+"="+value)
	return tag, nil
}

type clientEnv map[string]string

func launchEnv(cmd *exec.Cmd) clientEnv {
	env := make(clientEnv)
	for _, item := range cmd.Environ() {
		key, value, _ := strings.Cut(item, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		env[key] = value
	}
	return env
}

func (env clientEnv) home() string {
	if runtime.GOOS == "windows" {
		return env["USERPROFILE"]
	}
	return env["HOME"]
}

// Project layers can change the meaning of a provider name. An uncertain
// destination must not receive any local headers.
func (env clientEnv) projectOverride(dir string, names []string, overrides func([]byte) bool) bool {
	// Workers canonicalize project paths. The same home directory may
	// otherwise look like a second, project-level provider definition.
	home := env.home()
	resolvedHome, _ := filepath.EvalSymlinks(home)
	for d := filepath.Clean(dir); filepath.IsAbs(d) && d != home && d != resolvedHome && filepath.Dir(d) != d; d = filepath.Dir(d) {
		for _, name := range names {
			raw, err := readConfig(filepath.Join(d, name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || overrides(raw) {
				return true
			}
		}
	}
	return false
}

// Inspect endpoint settings without copying the user's provider credentials
// into an override or modifying files. Never follow a pipe or device.
func readConfig(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, os.ErrInvalid
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	const limit = 4 << 20
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, os.ErrInvalid
	}
	return data, err
}

func (tag *callTag) headers() map[string]string {
	return map[string]string{contract.ACPCallIDHeader: tag.ID, contract.ACPCallProofHeader: tag.Proof}
}

func (tag *callTag) appendHeaders(existing, sep string) string {
	lines := []string{}
	if existing != "" {
		lines = append(lines, existing)
	}
	return strings.Join(append(lines, contract.ACPCallIDHeader+": "+tag.ID, contract.ACPCallProofHeader+": "+tag.Proof), sep)
}

func (env clientEnv) claudeGateway(dir, gateway string) bool {
	const key = "ANTHROPIC_CUSTOM_HEADERS"
	root := env["CLAUDE_CONFIG_DIR"]
	if root == "" {
		root = filepath.Join(env.home(), ".claude")
	}
	base := env["ANTHROPIC_BASE_URL"]
	if env["CLAUDE_CODE_USE_BEDROCK"] != "" || env["CLAUDE_CODE_USE_VERTEX"] != "" || env["CLAUDE_CODE_USE_FOUNDRY"] != "" {
		return false
	}
	type settings struct{ Env map[string]string }
	conflict := func(s settings) bool {
		return s.Env[key] != "" || s.Env["CLAUDE_CODE_USE_BEDROCK"] != "" || s.Env["CLAUDE_CODE_USE_VERTEX"] != "" || s.Env["CLAUDE_CODE_USE_FOUNDRY"] != ""
	}
	raw, err := readConfig(filepath.Join(root, "settings.json"))
	if !errors.Is(err, os.ErrNotExist) {
		var s settings
		if err != nil || json.Unmarshal(raw, &s) != nil || conflict(s) {
			return false
		}
		if candidate, ok := s.Env["ANTHROPIC_BASE_URL"]; ok {
			if !gatewayOrigin(candidate, gateway) || base != "" && !gatewayOrigin(base, gateway) {
				return false
			}
			base = candidate
		}
	}
	return gatewayOrigin(base, gateway) && !env.projectOverride(dir, []string{".claude/settings.json", ".claude/settings.local.json"}, func(raw []byte) bool {
		var s settings
		if json.Unmarshal(raw, &s) != nil || conflict(s) {
			return true
		}
		origin, ok := s.Env["ANTHROPIC_BASE_URL"]
		return ok && !gatewayOrigin(origin, gateway)
	})
}

func (env clientEnv) geminiHeaders(dir, gateway string, tag *callTag) (string, string) {
	const key = "GEMINI_CLI_CUSTOM_HEADERS"
	base := env["GOOGLE_GEMINI_BASE_URL"]
	if env["GOOGLE_GENAI_USE_VERTEXAI"] == "true" || env["GOOGLE_GENAI_USE_GCA"] == "true" {
		return "", ""
	}
	if base == "" {
		home := env["GEMINI_CLI_HOME"]
		if home == "" {
			home = env.home()
		}
		root := filepath.Join(home, ".gemini")
		raw, err := readConfig(filepath.Join(root, "settings.json"))
		var settings struct {
			Security struct{ Auth struct{ SelectedType string } }
		}
		if err != nil || json.Unmarshal(raw, &settings) != nil || settings.Security.Auth.SelectedType != "gemini-api-key" {
			return "", ""
		}
		// A project environment shadows the global .env. Never assume the
		// endpoint in the user's file wins over a local one.
		for d := dir; d != "" && filepath.Dir(d) != d && d != home; d = filepath.Dir(d) {
			for _, name := range []string{".env", filepath.Join(".gemini", ".env")} {
				if _, err := os.Stat(filepath.Join(d, name)); !errors.Is(err, os.ErrNotExist) {
					return "", ""
				}
			}
		}
		data, err := readConfig(filepath.Join(root, ".env"))
		if err != nil {
			return "", ""
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch strings.TrimSpace(k) {
			case "GOOGLE_GEMINI_BASE_URL":
				base = strings.Trim(strings.TrimSpace(v), "'\"")
			case key, "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA":
				return "", ""
			}
		}
	}
	if !gatewayOrigin(base, gateway) {
		return "", ""
	}
	return key, tag.appendHeaders(env[key], ",")
}

// Codex and Grok can scope headers to individual providers or models.
// Only instrument entries already pointing to the gateway.
type tomlEndpoint struct {
	BaseURL string `toml:"base_url"`
}

func (env clientEnv) tomlConfig(home, folder string, dest any) bool {
	root := env[home]
	if root == "" {
		root = filepath.Join(env.home(), folder)
	}
	raw, err := readConfig(filepath.Join(root, "config.toml"))
	return err == nil && toml.Unmarshal(raw, dest) == nil
}

type codexSettings struct {
	Providers map[string]tomlEndpoint `toml:"model_providers"`
}

func (env clientEnv) codexProjectOverride(dir string) bool {
	return env.projectOverride(dir, []string{".codex/config.toml"}, func(raw []byte) bool {
		var project codexSettings
		return toml.Unmarshal(raw, &project) != nil || len(project.Providers) != 0
	})
}

func (env clientEnv) codexLaunch(cmd *exec.Cmd, gateway string, tag *callTag) (*callTag, *clientHook) {
	var user codexSettings
	if !env.tomlConfig("CODEX_HOME", ".codex", &user) || env.codexProjectOverride(cmd.Dir) {
		return nil, nil
	}
	config, ok := clientObject(env["CODEX_CONFIG"])
	if !ok {
		return nil, nil
	}
	if _, exists := config["model_providers"]; exists {
		return nil, nil
	}
	var names []string
	for id, p := range user.Providers {
		if !routeID.MatchString(id) || !gatewayOrigin(p.BaseURL, gateway) {
			continue
		}
		if _, exists := config["model_providers."+id+".base_url"]; exists {
			continue
		}
		names = append(names, id)
	}
	if len(names) == 0 {
		return nil, nil
	}
	slices.Sort(names)
	if tag == nil {
		return nil, env.installTurnBridge(cmd, "CODEX_PATH", gateway, names)
	}
	if path := env["CODEX_PATH"]; path != "" {
		// Pass overrides to app-server itself so background calls, including
		// title generation, see them as well as the main thread.
		if h := codexWrapper(cmd, path, names, tag); h != nil {
			return tag, h
		}
	}
	// codex-acp may use a bundled CLI with no separate executable path.
	for _, id := range names {
		for k, value := range tag.headers() {
			config["model_providers."+id+".http_headers."+k] = value
		}
	}
	if key, value := configOverride("CODEX_CONFIG", config); key != "" {
		cmd.Env = append(cmd.Env, key+"="+value)
		return tag, nil
	}
	return nil, nil
}

func (env clientEnv) grokConfig(gateway string, tag *callTag) (string, string) {
	const key = "GROK_CONFIG"
	if env["GROK_CONFIG_PATH"] != "" && env[key] == "" {
		return "", ""
	}
	var user struct {
		Models map[string]tomlEndpoint `toml:"model"`
	}
	if !env.tomlConfig("GROK_HOME", ".grok", &user) {
		return "", ""
	}
	config, ok := clientObject(env[key])
	if !ok {
		return "", ""
	}
	changed := false
	for id, model := range user.Models {
		if !gatewayOrigin(model.BaseURL, gateway) {
			continue
		}
		entry := objectAt(config, "model", id)
		if override, present := entry["base_url"]; present && override != model.BaseURL {
			continue
		}
		headers := objectAt(entry, "extra_headers")
		if headers == nil {
			continue
		}
		for k, value := range tag.headers() {
			headers[k] = value
		}
		changed = true
	}
	if !changed {
		return "", ""
	}
	return configOverride(key, config)
}

func clientObject(src string) (map[string]any, bool) {
	obj := map[string]any{}
	if src == "" {
		return obj, true
	}
	raw, err := hujson.Standardize([]byte(src))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err != nil || decoder.Decode(&obj) != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func configOverride(key string, obj map[string]any) (string, string) {
	data, err := json.Marshal(obj)
	if err != nil {
		return "", ""
	}
	return key, string(data)
}

func objectAt(obj map[string]any, path ...string) map[string]any {
	for _, k := range path {
		if obj == nil {
			return nil
		}
		if _, ok := obj[k]; !ok {
			obj[k] = map[string]any{}
		}
		obj, _ = obj[k].(map[string]any)
	}
	return obj
}

func (env clientEnv) openCodeConfig(dir, gateway string, tag *callTag, hook *clientHook) (string, string) {
	const key = "OPENCODE_CONFIG_CONTENT"
	config, ok := clientObject(env[key])
	if !ok || env.projectOverride(dir, []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"}, func(raw []byte) bool {
		project, ok := clientObject(string(raw))
		return !ok || project["provider"] != nil || project["providers"] != nil
	}) {
		return "", ""
	}
	root := env["XDG_CONFIG_HOME"]
	if root == "" {
		root = filepath.Join(env.home(), ".config")
	}
	var defaults map[string]any
	for _, path := range []string{env["OPENCODE_CONFIG"], filepath.Join(root, "opencode", "opencode.jsonc"), filepath.Join(root, "opencode", "opencode.json"), filepath.Join(root, "opencode", "config.json")} {
		if path == "" {
			continue
		}
		raw, err := readConfig(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", ""
		}
		defaults, ok = clientObject(string(raw))
		if !ok {
			return "", ""
		}
		break
	}
	// V1 uses provider.<id>.options.headers. V2 moved headers to the
	// provider, alongside settings.
	for _, v := range []struct{ providers, options string }{{"provider", "options"}, {"providers", "settings"}} {
		files, _ := defaults[v.providers].(map[string]any)
		inline, _ := config[v.providers].(map[string]any)
		usesGateway := func(id string) bool {
			settings := func(table map[string]any) map[string]any {
				p, _ := table[id].(map[string]any)
				opts, _ := p[v.options].(map[string]any)
				return opts
			}
			raw, exists := settings(inline)["baseURL"]
			if !exists {
				raw = settings(files)["baseURL"]
			}
			base, _ := raw.(string)
			return gatewayOrigin(base, gateway)
		}
		if hook != nil {
			// Runtime hooks check the destination again on every request,
			// including when the user gave the provider a custom name.
			var found bool
			for _, table := range []map[string]any{files, inline} {
				for id := range table {
					if usesGateway(id) {
						found = true
						break
					}
				}
			}
			if !found {
				continue
			}
			field, entry := "plugin", moduleURL(filepath.Join(hook.dir, "index.js"))
			if v.providers == "providers" {
				field, entry = "plugins", hook.dir
			}
			plugins, ok := config[field].([]any)
			if !ok && config[field] != nil {
				return "", ""
			}
			config[field] = append(plugins, entry)
			return configOverride(key, config)
		}
		if !usesGateway("astrlink") {
			continue
		}
		path := []string{v.providers, "astrlink", v.options}
		if v.providers == "providers" {
			path = path[:2]
		}
		headers := objectAt(config, append(path, "headers")...)
		if headers == nil {
			return "", ""
		}
		for k, value := range tag.headers() {
			headers[k] = value
		}
		return configOverride(key, config)
	}
	return "", ""
}
