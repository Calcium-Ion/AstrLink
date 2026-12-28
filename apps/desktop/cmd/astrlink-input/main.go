// Command astrlink-input is the trusted, one-shot command host invoked by
// the agent. Its normal stdout is exclusively a filtered result from the
// desktop. In particular there is no command for printing a field value.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput/terminalwire"
	"github.com/QuantumNous/astrlink/desktop/internal/localtls"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if os.Getenv("ASTRLINK_ASKPASS_ONCE") != "" {
		if agentinput.AnswerPrompt(ctx, os.Args[1:], os.Stdout) != nil {
			os.Exit(1)
		}
		return
	}
	// An AskPass invocation with a stripped environment must never write
	// a JSON error to the password pipe.
	if len(os.Args) < 2 || (os.Args[1] != "requests" && os.Args[1] != "requests-dev") {
		os.Exit(1)
	}
	reply, err := run(ctx, os.Args[1:], os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err != nil {
		code := "terminal_unavailable"
		switch err.Error() {
		case "input_target_changed", "denied", "invalid_input_request", "program_unavailable", "prompt_not_matched", "request_busy", "wsl_unverified", "placeholder_unavailable", "session_required":
			code = err.Error()
		}
		_ = encoder.Encode(map[string]string{"error": code})
		return
	}
	_ = encoder.Encode(reply)
}

func dial(ctx context.Context, dir string) (net.Conn, string, error) {
	d := &net.Dialer{Timeout: 4 * time.Second}
	if runtime.GOOS != "windows" {
		c, err := d.DialContext(ctx, "unix", filepath.Join(dir, "api.sock"))
		return c, "localhost", err
	}
	var meta struct {
		Port uint16
		Pin  string
	}
	data, err := os.ReadFile(filepath.Join(dir, "api.json"))
	if err != nil || len(data) > 256 || json.Unmarshal(data, &meta) != nil || meta.Port == 0 {
		return nil, "", terminalwire.ErrLink
	}
	addr := "127.0.0.1:" + strconv.Itoa(int(meta.Port))
	// The desktop has an ephemeral self-signed certificate. The exact SPKI
	// published for this run is the trust anchor, as in the curl helper.
	client := tls.Dialer{NetDialer: d, Config: localtls.Client(meta.Pin)}
	c, err := client.DialContext(ctx, "tcp4", addr)
	return c, addr, err
}

func run(ctx context.Context, args []string, stdin io.Reader) (terminalwire.Reply, error) {
	var reply terminalwire.Reply
	if len(args) != 1 && (len(args) != 3 || runtime.GOOS != "windows") {
		return reply, agentinput.ErrInvalid
	}
	var envelope agentinput.Envelope
	const limit = agentinput.MaxRequest + 2048
	data, err := io.ReadAll(io.LimitReader(stdin, limit+1))
	if err != nil || len(data) > limit || jsonv2.Unmarshal(data, &envelope, jsonv2.RejectUnknownMembers(true)) != nil {
		return reply, agentinput.ErrInvalid
	}
	plan, err := envelope.PrepareTerminal(len(args) == 3)
	if err != nil {
		return reply, err
	}
	data, err = jsonv2.Marshal(envelope)
	if err != nil || len(data) > limit {
		return reply, agentinput.ErrInvalid
	}
	// Only the adjacent endpoint belongs to this host, even when the agent
	// overrides HOME, runs through WSL, or uses a different working directory.
	exe, err := os.Executable()
	dir := filepath.Dir(exe)
	if err != nil || filepath.Base(dir) != args[0] {
		return reply, terminalwire.ErrLink
	}
	linkCtx, cancel := context.WithTimeout(ctx, plan.InputWindow()+25*time.Second)
	defer cancel()
	conn, host, err := dial(linkCtx, dir)
	if err != nil {
		return reply, terminalwire.ErrLink
	}
	defer conn.Close()
	stop := context.AfterFunc(linkCtx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := linkCtx.Deadline()
	_ = conn.SetDeadline(deadline)
	req, err := http.NewRequestWithContext(linkCtx, "POST", "http://"+host+terminalwire.Path, bytes.NewReader(data))
	if err != nil {
		return reply, terminalwire.ErrLink
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AstrLink-Client", "local-skill")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", terminalwire.Protocol)
	if len(args) == 3 {
		req.Header.Set("X-AstrLink-WSL", args[1])
		req.Header.Set("X-AstrLink-WSL-Peer", args[2])
	}
	if req.Write(conn) != nil {
		return reply, terminalwire.ErrLink
	}
	in := bufio.NewReader(conn)
	resp, err := http.ReadResponse(in, req)
	if err != nil {
		return reply, terminalwire.ErrLink
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Upgrade") != terminalwire.Protocol {
		var problem struct{ Error string }
		if json.NewDecoder(io.LimitReader(resp.Body, 512)).Decode(&problem) == nil {
			return reply, errors.New(problem.Error)
		}
		return reply, terminalwire.ErrLink
	}
	var ready terminalwire.Ready
	if terminalwire.Receive(in, &ready) != nil {
		return reply, terminalwire.ErrLink
	}
	var rt agentinput.Runtime
	if len(args) == 3 {
		launcher, err := wsl.Program()
		if err != nil || ready.BootID == "" {
			return reply, terminalwire.ErrLink
		}
		rt = agentinput.Runtime{WSL: launcher, Distribution: args[1], BootID: ready.BootID}
	}
	program, err := rt.ResolveRequest(linkCtx, plan)
	if err != nil || program.ReviewPath() != ready.Path || program.Identity() != ready.Identity {
		return reply, agentinput.ErrProgram
	}
	var reviewErr error
	output := plan.FilteredOutput
	step := 0
	result, delivered, err := program.RunTerminal(ctx, plan, func(live context.Context) ([][]byte, bool, error) {
		current := plan.ReviewStep(step)
		if current == nil || live.Err() != nil || terminalwire.Send(conn, terminalwire.Event{Review: true, Step: step}) != nil {
			return nil, false, terminalwire.ErrLink
		}
		withdraw := context.AfterFunc(live, func() { _ = conn.Close() })
		values, allow, err := terminalwire.Take(in, current)
		withdraw()
		reviewErr = err
		output = output && allow
		step++
		return values, allow, err
	})
	defer clear(result.Stdout)
	defer clear(result.Stderr)
	if errors.Is(err, agentinput.ErrTargetChanged) {
		return reply, err
	}
	if reviewErr != nil {
		return reply, reviewErr
	}
	event := terminalwire.Event{Delivered: delivered, ExitCode: result.ExitCode, Overflow: result.Overflow}
	if err != nil {
		event.Error = err.Error()
	} else if output && !result.Overflow {
		event.Stdout, event.Stderr = result.Stdout, result.Stderr
	}
	if ctx.Err() != nil {
		return reply, terminalwire.ErrLink
	}
	return finish(conn, in, event, step, len(plan.Prompts))
}

func finish(conn io.Writer, in io.Reader, event terminalwire.Event, step, prompts int) (terminalwire.Reply, error) {
	var reply terminalwire.Reply
	if terminalwire.Send(conn, event) != nil || terminalwire.Receive(in, &reply) != nil {
		// A long-running command can finish after the desktop has dropped
		// the private inputs used to filter output. Return status only.
		if event.Error == "" {
			status := terminalwire.Status(event.ExitCode, event.Delivered, step, prompts)
			status.Output = "withheld"
			return status, nil
		}
		return terminalwire.Reply{}, terminalwire.ErrLink
	}
	return reply, nil
}
