package acprelay

import (
	"encoding/json"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

func moduleURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func (env clientEnv) installOpenCodeHook(cmd *exec.Cmd, gateway string) *clientHook {
	h := newClientHook(nil, "opencode_headers.mjs")
	if h == nil {
		return nil
	}
	// V2 loads a package directory. The V1 entrypoint is a file URL.
	manifest := map[string]string{"name": "acp-turn-headers", "type": "module", "main": "index.js"}
	key, value := env.openCodeConfig(cmd.Dir, gateway, nil, h)
	if key == "" || writePrivate(filepath.Join(h.dir, "package.json"), manifest) != nil {
		h.close()
		return nil
	}
	h.attach(cmd, gateway)
	cmd.Env = append(cmd.Env, key+"="+value)
	return h
}

func installDSHHook(cmd *exec.Cmd, gateway string, tag *callTag) *clientHook {
	// Only the ACP profile accepts a launcher patch. Never change a custom
	// command's arguments just because it was labelled DeepSeek Harness.
	if !slices.Contains(cmd.Args, "acp") && !slices.Contains(cmd.Args, "--profile=acp") {
		return nil
	}
	h := newClientHook(tag, "node_headers.mjs", "dsh_headers.mjs")
	if h == nil {
		return nil
	}
	path := filepath.Join(h.dir, "turn.patch.yml")
	// JSON is YAML, including paths with quoting or backslashes.
	entry := map[string]string{"id": "acp-turn-headers", "name": filepath.Join(h.dir, "dsh_headers.mjs")}
	if writePrivate(path, []any{map[string]any{"insert": []any{entry}}}) != nil {
		h.close()
		return nil
	}
	h.attach(cmd, gateway)
	cmd.Args = append(cmd.Args, "--patch", path)
	return h
}

// Only preload the Node distribution whose ACP entrypoint is known. A
// standalone binary or third-party wrapper keeps its normal launch.
func (env clientEnv) installGeminiHook(cmd *exec.Cmd, gateway string) *clientHook {
	if !slices.Contains(cmd.Args, "--acp") {
		return nil
	}
	script, node, args := cmd.Path, "", cmd.Args[1:]
	if len(args) > 0 && filepath.Base(args[0]) == "gemini.js" {
		script, node, args = args[0], cmd.Path, args[1:]
	} else {
		node = clientcatalog.FindExecutable("node", filepath.SplitList(env["PATH"]))
	}
	if node == "" || !strings.EqualFold(strings.TrimSuffix(filepath.Base(node), ".exe"), "node") {
		return nil
	}
	path, err := filepath.EvalSymlinks(script)
	if err != nil || !filepath.IsAbs(path) || filepath.Base(path) != "gemini.js" || filepath.Base(filepath.Dir(path)) != "bundle" {
		return nil
	}
	raw, err := readConfig(filepath.Join(filepath.Dir(filepath.Dir(path)), "package.json"))
	var pkg struct{ Name string }
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Name != "@google/gemini-cli" {
		return nil
	}
	h := newClientHook(nil, "node_headers.mjs", "gemini_headers.mjs")
	if h == nil {
		return nil
	}
	h.attach(cmd, gateway)
	option := "--import=" + moduleURL(filepath.Join(h.dir, "gemini_headers.mjs"))
	// A direct Node option follows Gemini's own bootstrap, without
	// preloading the module in unrelated tools via NODE_OPTIONS.
	cmd.Env = append(cmd.Env, "ASTRLINK_ACP_GEMINI="+path)
	cmd.Path = node
	cmd.Args = append([]string{node, option, script}, args...)
	return h
}
