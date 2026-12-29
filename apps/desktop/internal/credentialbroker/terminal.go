package credentialbroker

import (
	"context"
	"debug/buildinfo"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput/terminalwire"
)

const terminalPath = terminalwire.Path

type terminalPIDKey struct{}
type terminalIdentity struct {
	file   os.FileInfo
	digest string
	path   string
}

// EnableTerminal pins the installed file to the desktop's bundled executable.
// A user ID, command name, environment hint or agent session is insufficient.
func (b *Broker) EnableTerminal(bundled, dir string) {
	digest, err := agentinput.Fingerprint(bundled)
	if err != nil || !filepath.IsAbs(dir) {
		return
	}
	installed := filepath.Join(dir, "astrlink-input"+filepath.Ext(bundled))
	if err = stageTerminal(bundled, installed); err != nil {
		return
	}
	file, err := os.Lstat(installed)
	if err != nil || !file.Mode().IsRegular() {
		return
	}
	if hash, err := agentinput.Fingerprint(installed); err != nil || hash != digest {
		return
	}
	b.mu.Lock()
	b.terminal = &terminalIdentity{file, digest, installed}
	b.mu.Unlock()
}

func stageTerminal(source, dest string) error {
	if info, err := os.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() {
			return terminalwire.ErrLink
		}
		prev, err := buildinfo.ReadFile(dest)
		if err != nil || prev.Path != "github.com/QuantumNous/astrlink/desktop/cmd/astrlink-input" {
			return terminalwire.ErrLink
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dest), ".input-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0700)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(out.Name(), dest)
}

func (t *terminalIdentity) remove() {
	if t == nil {
		return
	}
	if st, err := os.Lstat(t.path); err == nil && os.SameFile(st, t.file) {
		_ = os.Remove(t.path)
	}
}

func (b *Broker) terminalHost() *terminalIdentity {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminal
}

func (b *Broker) verifiedHost(ctx context.Context) bool {
	pin := b.terminalHost()
	pid, _ := ctx.Value(terminalPIDKey{}).(int)
	if pin == nil || pid <= 1 || ctx.Err() != nil {
		return false
	}
	path := peerImage(pid)
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !os.SameFile(pin.file, info) {
		return false
	}
	hash, err := agentinput.Fingerprint(path)
	return err == nil && hash == pin.digest && peerImage(pid) == path
}

func (b *Broker) trustedTerminal(r *http.Request) bool {
	return r.ProtoMajor == 1 && r.ProtoMinor == 1 && len(r.Header.Values("Connection")) == 1 && r.Header.Get("Connection") == "Upgrade" &&
		len(r.Header.Values("Upgrade")) == 1 && r.Header.Get("Upgrade") == terminalwire.Protocol && b.verifiedHost(r.Context())
}

func (b *Broker) serveTerminal(ctx context.Context, w http.ResponseWriter, view BrokerApproval, program *agentinput.Program, rt agentinput.Runtime, scope cacheScope) {
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	if rw.Reader.Buffered() != 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, view.Input.InputWindow()+20*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if _, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+terminalwire.Protocol+"\r\n\r\n"); err != nil {
		return
	}
	if terminalwire.Send(conn, terminalwire.Ready{Path: view.Host, Identity: program.Identity(), BootID: rt.BootID}) != nil {
		return
	}
	var event terminalwire.Event
	if terminalwire.Receive(conn, &event) != nil {
		return
	}
	d := decision{filteredOutput: view.Input.FilteredOutput}
	defer func() { d.clearInputs() }()
	step := 0
	for event.Review {
		part := view
		part.Input = view.Input.ReviewStep(step)
		if part.Input == nil || event.Step != step {
			return
		}
		part.Fields = part.Input.Fields
		if part.Input.UsesPlaceholder() && !b.availableInputs(scope, part.Fields) {
			_ = terminalwire.Bind(conn, nil, false)
			return
		}
		if !d.filteredOutput && part.Input.FilteredOutput {
			part.Input.FilteredOutput = false
		}
		// Monitor the actual host while the user decides. No later invocation
		// can collect this review, including one in the same thread.
		live, withdraw := context.WithCancel(ctx)
		defer withdraw()
		result := make(chan terminalwire.Event, 1)
		go func() {
			var next terminalwire.Event
			if terminalwire.Receive(conn, &next) != nil {
				next = terminalwire.Event{Error: "input_target_changed"}
			}
			withdraw()
			result <- next
		}()
		defer func() {
			if result != nil {
				_ = conn.Close()
				pending := <-result
				clear(pending.Stdout)
				clear(pending.Stderr)
			}
		}()
		agent := agentName(live)
		answer, approved := b.review(live, cacheScope{}, part)
		defer answer.clearInputs()
		if !approved || !b.verifiedHost(live) {
			b.record(agent, agentinput.Terminal, "", 403, "denied", false)
			_ = terminalwire.Bind(conn, nil, false)
			return
		}
		if part.Input.UsesPlaceholder() {
			release, ok := b.takeInputs(scope, part.Fields, answer.values, cancel)
			defer release()
			if !ok {
				_ = terminalwire.Bind(conn, nil, false)
				return
			}
		}
		d.filteredOutput = d.filteredOutput && answer.filteredOutput
		d.values = append(d.values, answer.values...)
		if live.Err() != nil || terminalwire.Bind(conn, answer.values, d.filteredOutput) != nil {
			return
		}
		step++
		event = <-result
		result = nil
	}
	if step == 0 && (view.Input.Prompt == nil || event.Delivered) {
		return
	}
	defer clear(event.Stdout)
	defer clear(event.Stderr)
	if ctx.Err() != nil {
		return
	}
	reply := terminalwire.Status(event.ExitCode, event.Delivered && event.Error == "", step, len(view.Input.Prompts))
	if event.Error != "" {
		reply.Error = "process_failed"
		if event.Error == "input_target_changed" || event.Error == "prompt_not_matched" {
			reply.Error = event.Error
		}
		reply.ExitCode = -1
	} else {
		// A command that finished without asking for input (e.g. an existing
		// signing agent handled authentication) has no secret to inject.
		if d.filteredOutput {
			result := agentinput.Result{ExitCode: event.ExitCode, Stdout: event.Stdout, Stderr: event.Stderr, Overflow: event.Overflow}
			filtered := b.filterProcessOutput(ctx, result, d.values)
			reply.Output, reply.Stdout, reply.Stderr = filtered.Output, filtered.Stdout, filtered.Stderr
		} else if view.Input.FilteredOutput {
			reply.Output = "withheld"
		}
	}
	agent := agentName(ctx)
	if reply.ExitCode != 0 {
		b.record(agent, agentinput.Terminal, "", 422, "process_failed", false)
	} else if event.Delivered {
		b.record(agent, agentinput.Terminal, "", 200, "executed", false)
	}
	_ = terminalwire.Send(conn, reply)
}
