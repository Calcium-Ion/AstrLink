package acprelay

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
)

//go:embed *_headers.mjs
var headerModules embed.FS

// Each hook is private to one child. Only file-based hooks need a directory.
type clientHook struct {
	dim      *dimClient
	dir      string
	single   bool
	inFlight map[string]int
}

func newClientHook(tag *callTag, modules ...string) *clientHook {
	dir, err := os.MkdirTemp("", "acp-client-*")
	if err != nil {
		return nil
	}
	h := &clientHook{dir: dir, single: tag != nil}
	for _, name := range append(modules, "turn_headers.mjs") {
		raw, err := headerModules.ReadFile(name)
		switch name {
		case "opencode_headers.mjs":
			name = "index.js"
		case "pi_headers.mjs":
			name = "headers.mjs"
		}
		if err != nil || os.WriteFile(filepath.Join(dir, name), raw, 0600) != nil {
			h.close()
			return nil
		}
	}
	if tag != nil && writePrivate(filepath.Join(dir, "launch"), tag.headers()) != nil {
		h.close()
		return nil
	}
	return h
}

func (h *clientHook) attach(cmd *exec.Cmd, gateway string) {
	single := "0"
	if h.single {
		single = "1"
	}
	cmd.Env = append(cmd.Env, "ASTRLINK_ACP_DIR="+h.dir, "ASTRLINK_ACP_GATEWAY="+gateway, "ASTRLINK_ACP_SINGLE="+single)
}

// pi-acp launches pi in RPC mode using PI_ACP_PI_COMMAND. Load a temporary
// extension on that invocation only, without changing the user's Pi home.
func installPiHook(cmd *exec.Cmd, gateway string, tag *callTag) *clientHook {
	h := newClientHook(tag, "pi_headers.mjs")
	if h == nil {
		return nil
	}
	pi := launchEnv(cmd)["PI_ACP_PI_COMMAND"]
	wrapper := filepath.Join(h.dir, "pi")
	script := `#!/bin/sh
exec "$ASTRLINK_ACP_PI" --extension "$ASTRLINK_ACP_DIR/headers.mjs" "$@"
`
	if runtime.GOOS == "windows" {
		wrapper += ".cmd"
		script = "@\"%ASTRLINK_ACP_PI%\" --extension \"%ASTRLINK_ACP_DIR%\\headers.mjs\" %*\r\n"
		if pi == "" {
			pi = "pi.cmd"
		}
	} else if pi == "" {
		pi = "pi"
	}
	if os.WriteFile(wrapper, []byte(script), 0700) != nil {
		h.close()
		return nil
	}
	h.attach(cmd, gateway)
	cmd.Env = append(cmd.Env, "PI_ACP_PI_COMMAND="+wrapper, "ASTRLINK_ACP_PI="+pi)
	return h
}

func (h *clientHook) close() {
	if h != nil && h.dir != "" {
		_ = os.RemoveAll(h.dir)
	}
}

func (h *clientHook) sessionPath(session string) string {
	return filepath.Join(h.dir, fmt.Sprintf("%x", sha256.Sum256([]byte(session))))
}

func (h *clientHook) prompt(id, session string) *callTag {
	return h.publish(&callTag{ID: id, Proof: newID()}, session)
}

func (h *clientHook) publish(tag *callTag, session string) *callTag {
	if h.inFlight == nil {
		h.inFlight = make(map[string]int)
	}
	h.inFlight[session]++
	// Never substitute one prompt's credentials for another on overlap.
	if h.inFlight[session] != 1 || tag == nil || !validHandle(tag.ID) || !validHandle(tag.Proof) {
		tag = nil
	}
	if h.dim != nil {
		h.dim.next = tag
		return tag
	}
	if tag == nil || writePrivate(h.sessionPath(session), tag.headers()) != nil {
		_ = os.Remove(h.sessionPath(session))
		return nil
	}
	return tag
}

func (h *clientHook) end(session string) {
	if !h.single {
		if h.inFlight[session] <= 1 {
			delete(h.inFlight, session)
		} else {
			h.inFlight[session]--
		}
		if h.dim == nil {
			_ = os.Remove(h.sessionPath(session))
		}
	}
}

// Only the validated provider names appear in the wrapper. The process
// receives header values through environment variables, never CLI arguments.
func codexWrapper(cmd *exec.Cmd, executable string, providers []string, tag *callTag) *clientHook {
	dir, err := os.MkdirTemp("", "acp-codex-*")
	if err != nil {
		return nil
	}
	h := &clientHook{dir: dir, single: true}
	var flags []string
	for _, id := range providers {
		prefix := "model_providers." + id + ".env_http_headers."
		flags = append(flags, "-c", prefix+contract.ACPCallIDHeader+"=ASTRLINK_ACP_ID", "-c", prefix+contract.ACPCallProofHeader+"=ASTRLINK_ACP_PROOF")
	}
	args := strings.Join(flags, " ")
	wrapper := filepath.Join(dir, "codex")
	script := "#!/bin/sh\nexec \"$ASTRLINK_ACP_CODEX\" " + args + " \"$@\"\n"
	if runtime.GOOS == "windows" {
		wrapper += ".cmd"
		script = "@\"%ASTRLINK_ACP_CODEX%\" " + args + " %*\r\n"
	}
	if os.WriteFile(wrapper, []byte(script), 0700) != nil {
		h.close()
		return nil
	}
	cmd.Env = append(cmd.Env, "CODEX_PATH="+wrapper, "ASTRLINK_ACP_CODEX="+executable, "ASTRLINK_ACP_ID="+tag.ID, "ASTRLINK_ACP_PROOF="+tag.Proof)
	return h
}

// Copilot takes a whole registry through COPILOT_PROVIDERS_CONFIG, not
// an overlay. Keep the process-local file private and remove it on exit.
func (env clientEnv) copilotLaunch(cmd *exec.Cmd, gateway string, tag *callTag) (*callTag, *clientHook) {
	const key = "COPILOT_PROVIDERS_CONFIG"
	path := env[key]
	if path == "" {
		root := env["COPILOT_HOME"]
		if root == "" {
			root = filepath.Join(env.home(), ".copilot")
		}
		path = filepath.Join(root, "providers.json")
	}
	data, err := readConfig(path)
	if err != nil {
		return nil, nil
	}
	config, ok := clientObject(string(data))
	if !ok {
		return nil, nil
	}
	providers, _ := config["providers"].([]any)
	changed := false
	for _, item := range providers {
		p, _ := item.(map[string]any)
		base, _ := p["baseUrl"].(string)
		if !gatewayOrigin(base, gateway) {
			continue
		}
		headers := objectAt(p, "headers")
		if headers == nil {
			continue
		}
		for k, value := range tag.headers() {
			headers[k] = value
		}
		changed = true
	}
	if !changed {
		return nil, nil
	}
	dir, err := os.MkdirTemp("", "acp-copilot-*")
	if err != nil {
		return nil, nil
	}
	h := &clientHook{dir: dir, single: true}
	registry := filepath.Join(dir, "providers.json")
	if writePrivate(registry, config) != nil {
		h.close()
		return nil, nil
	}
	cmd.Env = append(cmd.Env, key+"="+registry)
	return tag, h
}
