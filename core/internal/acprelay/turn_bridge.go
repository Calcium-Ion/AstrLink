package acprelay

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/jsonedit"
)

// The adapters already support selecting the CLI executable. Put a private
// stdio bridge there so each adapter still owns a single long-lived CLI.
// Neither adapter forwards arbitrary session/prompt metadata to the CLI.
type bridgeConfig struct {
	Key, Command, Gateway string
	Args, Providers       []string
}

func (env clientEnv) installTurnBridge(cmd *exec.Cmd, key, gateway string, providers []string) *clientHook {
	path := env[key]
	if !filepath.IsAbs(path) {
		return nil
	}
	client, pkg := "claude", "@anthropic-ai/claude-code"
	if key == "CODEX_PATH" {
		client, pkg = "codex", "@openai/codex"
	}
	launch, ok := localLaunch(path, client, pkg, nil, resolveExecutable)
	if !ok {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "acp-client-*")
	if err != nil {
		return nil
	}
	h := &clientHook{dir: dir}
	wrapper := filepath.Join(dir, client)
	if runtime.GOOS == "windows" {
		wrapper += ".exe"
		err = os.Link(self, wrapper)
	} else {
		err = os.Symlink(self, wrapper)
	}
	cfg := bridgeConfig{Key: key, Command: launch.Command, Gateway: gateway, Args: launch.Args, Providers: providers}
	if err != nil || writePrivate(filepath.Join(dir, "bridge.json"), cfg) != nil {
		h.close()
		return nil
	}
	cmd.Env = append(cmd.Env, key+"="+wrapper, "ASTRLINK_ACP_BRIDGE="+wrapper)
	return h
}

// RunClientBridge handles only the private executable selected above. It
// works in both the local Core and the standalone worker. Restore the real
// client path before starting the child so its tools cannot recurse here.
func RunClientBridge() (int, bool) {
	path := os.Getenv("ASTRLINK_ACP_BRIDGE")
	if path == "" || os.Args[0] != path {
		return 0, false
	}
	dir := filepath.Dir(path)
	var cfg bridgeConfig
	data, err := readConfig(filepath.Join(dir, "bridge.json"))
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return 1, true
	}
	cmd := exec.Command(cfg.Command, append(cfg.Args, os.Args[1:]...)...)
	cmd.Env = append(cmd.Environ(), "ASTRLINK_ACP_BRIDGE=", cfg.Key+"="+cfg.Command)
	cmd.Stderr = os.Stderr
	b := &turnBridge{hook: clientHook{dir: dir}, config: cfg}
	if b.supported(cmd) {
		err = b.run(cmd)
	} else {
		// Includes version and authentication probes.
		cmd.Stdin, cmd.Stdout = os.Stdin, os.Stdout
		err = cmd.Run()
	}
	if err == nil {
		return 0, true
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), true
	}
	fmt.Fprintln(os.Stderr, err)
	return 1, true
}

type turnBridge struct {
	hook     clientHook
	config   bridgeConfig
	env      clientEnv
	headers  string
	disabled bool     // input side only, for unsupported or conflicting SDK settings
	opening  sync.Map // app-server request IDs for thread setup
	threads  sync.Map // thread IDs explicitly opened on a gateway provider
	controls sync.Map // private Claude settings acknowledgments
}

func (b *turnBridge) supported(cmd *exec.Cmd) bool {
	env := launchEnv(cmd)
	if b.config.Key == "CODEX_PATH" {
		b.env = clientEnv{"HOME": env["HOME"], "USERPROFILE": env["USERPROFILE"]}
		return slices.Contains(cmd.Args, "app-server") && !slices.ContainsFunc(cmd.Args, func(arg string) bool {
			return strings.Contains(arg, "model_providers")
		})
	}
	dir, err := os.Getwd()
	if err != nil || !env.claudeGateway(dir, b.config.Gateway) || !slices.Contains(cmd.Args, "stream-json") {
		return false
	}
	b.headers = env["ANTHROPIC_CUSTOM_HEADERS"]
	return !slices.ContainsFunc(cmd.Args, func(arg string) bool { return arg == "--settings" || strings.HasPrefix(arg, "--settings=") })
}

func (b *turnBridge) run(cmd *exec.Cmd) error {
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	// Stay in the adapter's process group/job. The parent closes the
	// entire tree on disconnect, including a blocked pipe in either direction.
	go func() {
		defer in.Close()
		bridgeLines(os.Stdin, in, func(line []byte) []byte { return b.input(line, in) })
	}()
	bridgeLines(out, os.Stdout, b.output)
	_ = out.Close()
	return cmd.Wait()
}

// Large tool results and non-protocol output pass through byte for byte.
func bridgeLines(src io.Reader, dst io.Writer, visit func([]byte) []byte) {
	r := bufio.NewReader(src)
	var line []byte
	var streaming bool
	for {
		part, err := r.ReadSlice('\n')
		if !streaming {
			line = append(line, part...)
			streaming = len(line) > frameLimit
			if !streaming && err == bufio.ErrBufferFull {
				continue
			}
			part = line
			line = nil
			if !streaming && err == nil {
				part = visit(part)
			}
		}
		if len(part) > 0 {
			if _, err := dst.Write(part); err != nil {
				return
			}
		}
		if err == nil {
			streaming = false
		} else if err != bufio.ErrBufferFull {
			return
		}
	}
}

func (b *turnBridge) tag(session string) *callTag {
	if session == "" {
		return nil
	}
	data, err := readConfig(b.hook.sessionPath(session))
	var headers map[string]string
	if err != nil || json.Unmarshal(data, &headers) != nil {
		return nil
	}
	tag := &callTag{ID: headers[contract.ACPCallIDHeader], Proof: headers[contract.ACPCallProofHeader]}
	if !validHandle(tag.ID) || !validHandle(tag.Proof) {
		return nil
	}
	return tag
}

func (b *turnBridge) input(line []byte, in io.Writer) []byte {
	frame := ojson.ParseBytes(line)
	if b.config.Key == "CODEX_PATH" {
		return b.codexTurn(line, frame)
	}
	switch frame.Get("type").Str {
	case "control_request":
		// A provider override delivered by the SDK can supersede the
		// launch environment. Do not overwrite it or send local headers.
		if frame.Get("request.settings.env").Exists() {
			b.disabled = true
		}
	case "user":
		if !b.disabled {
			b.claudeSettings(in, b.tag(frame.Get("session_id").Str))
		}
	}
	return line
}

func (b *turnBridge) output(line []byte) []byte {
	frame := ojson.ParseBytes(line)
	if b.config.Key == "CODEX_PATH" {
		b.codexReply(frame)
	} else if frame.Get("type").Str == "control_response" {
		if ack, ok := b.controls.LoadAndDelete(frame.Get("response.request_id").Str); ok {
			ack.(chan bool) <- frame.Get("response.subtype").Str == "success"
			return nil
		}
	}
	return line
}

func (b *turnBridge) codexReply(frame ojson.Result) {
	switch frame.Get("method").Str {
	case "thread/closed":
		b.threads.Delete(frame.Get("params.threadId").Str)
	case "":
		allowed, ok := b.opening.LoadAndDelete(frame.Get("id").Raw)
		if !ok {
			return
		}
		thread := frame.Get("result.thread.id").Str
		if thread == "" {
			return
		}
		if allowed == true && slices.Contains(b.config.Providers, frame.Get("result.modelProvider").Str) {
			b.threads.Store(thread, true)
		} else {
			b.threads.Delete(thread)
		}
	}
}

func (b *turnBridge) codexTurn(line []byte, frame ojson.Result) []byte {
	switch frame.Get("method").Str {
	case "thread/start", "thread/resume", "thread/fork":
		// An adapter can supply a different provider table per thread.
		// Bind only the provider actually acknowledged by app-server.
		allowed := !b.env.codexProjectOverride(frame.Get("params.cwd").Str)
		for key := range frame.Get("params.config").Map() {
			if key == "model_providers" || strings.HasPrefix(key, "model_providers.") {
				allowed = false
			}
		}
		b.opening.Store(frame.Get("id").Raw, allowed)
		return line
	case "turn/start":
	default:
		return line
	}
	id := frame.Get("params.threadId").Str
	if _, ok := b.threads.Load(id); !ok {
		return line
	}
	tag := b.tag(id)
	if tag == nil {
		return line
	}
	const path = "params.responsesapiClientMetadata"
	meta := frame.Get(path)
	if meta.Exists() && !meta.IsObject() && meta.Type != ojson.Null {
		return line
	}
	updated := line
	for k, v := range tag.headers() {
		if meta.Get(k).Exists() {
			return line
		}
		var err error
		updated, err = jsonedit.Set(updated, path+"."+k, v)
		if err != nil {
			return line
		}
	}
	return updated
}

// The SDK applies a flag-layer overlay in the running CLI. Wait for its
// response before forwarding the user frame, and hide this private RPC
// from the adapter. An older CLI can refuse the update and still run.
func (b *turnBridge) claudeSettings(in io.Writer, tag *callTag) {
	headers := b.headers
	if tag != nil {
		headers = tag.appendHeaders(headers, "\n")
	}
	id := newID()
	ack := make(chan bool, 1)
	b.controls.Store(id, ack)
	request := map[string]any{
		"type": "control_request", "request_id": id,
		"request": map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{
			"env": map[string]string{"ANTHROPIC_CUSTOM_HEADERS": headers},
		}},
	}
	if json.NewEncoder(in).Encode(request) != nil {
		b.controls.Delete(id)
		return
	}
	select {
	case ok := <-ack:
		b.disabled = !ok
	case <-time.After(3 * time.Second):
		// Suppress a late acknowledgment too. Do not hold up later prompts.
		b.disabled = true
	}
}
