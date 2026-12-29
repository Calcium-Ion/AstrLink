package agentinput

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

const delayedSpec = `{"reason":"Check the test server","fields":[{"id":"password","label":"Login password","type":"secret"}],"target":{"type":"terminal","program":"example","args":["status"],"prompt":{"field":"password","via":"askpass","match":"Login password:"}}}`

func TestTerminalDeclaration(t *testing.T) {
	r, err := Parse([]byte(delayedSpec))
	if err != nil || r.Kind != Terminal || r.Prompt.Via != Askpass || !r.FilteredOutput || r.Destinations[0].Kind != Prompt {
		t.Fatal("missing terminal prompt")
	}
	for _, sub := range [][2]string{
		{`"terminal"`, `"process"`}, {`"terminal"`, `"placeholder"`}, {`"password","via"`, `"other","via"`},
		{`"prompt":`, `"stdin":{"field":"password"},"prompt":`},
		{`"status"`, `{"field":"password"}`}, {`"secret"`, `"text"`}, {`"askpass"`, `"keyboard"`},
		{`"match"`, `"regexp"`}, {`Login password:`, `Login\npassword:`}, {`"match":`, `"pid":27,"match":`},
	} {
		if _, err := Parse([]byte(strings.Replace(delayedSpec, sub[0], sub[1], 1))); err == nil {
			t.Errorf("accepted %s", sub[1])
		}
	}
	if _, _, err := r.bind([][]byte{[]byte("one\ntwo")}); err == nil {
		t.Fatal("multiple lines accepted")
	}
	custom := strings.NewReplacer(`"askpass"`, `"stdin"`, `"secret"`, `"select","options":["west","east"]`, "password", "region").Replace(delayedSpec)
	pick, err := Parse([]byte(custom))
	if err != nil || !pick.Accepts(0, "west") || pick.Accepts(0, "other") {
		t.Fatal("prompt lost its declared field constraints")
	}
}

// Re-exec the test binary in place of a real credential consumer. No server,
// account, or system credential provider is contacted.
func TestMain(m *testing.M) {
	if os.Getenv("ASTRLINK_FIXTURE_CLIENT") != "" || os.Getenv(callbackEnv) != "" && len(os.Args) == 2 && os.Args[1] == sudoPrompt {
		if len(os.Args) == 2 && os.Args[1] == "client" {
			os.Exit(fixtureClient())
		}
		if AnswerPrompt(context.Background(), os.Args[1:], os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fixtureClient() int {
	mode, sudo := strings.CutPrefix(os.Getenv("ASTRLINK_FIXTURE_CLIENT"), "sudo-")
	if strings.HasPrefix(mode, "sequence-") {
		return sequenceClient(strings.TrimPrefix(mode, "sequence-"), bufio.NewReader(os.Stdin))
	}
	prompt, helper := "Login password: ", os.Getenv("SSH_ASKPASS")
	if sudo {
		if helper != "" || os.Getenv("SSH_ASKPASS_REQUIRE") != "" || os.Getenv("SUDO_ASKPASS") == "" {
			return 5
		}
		prompt, helper = sudoPrompt, os.Getenv("SUDO_ASKPASS")
		if mode == "no-input" {
			// Even a matching line on stderr isn't an AskPass callback.
			fmt.Fprint(os.Stderr, prompt)
		}
	}
	if mode == "no-input" {
		return 0
	}
	var line []byte
	var err error
	if !sudo && (mode == "stdin" || mode == "deny") {
		fmt.Fprint(os.Stderr, "Ready\n", prompt)
		line, err = io.ReadAll(os.Stdin)
	} else {
		ask := func(label string) ([]byte, error) {
			cmd := exec.Command(helper, label)
			return cmd.Output()
		}
		label := prompt
		if mode == "mismatch" {
			label = "Different destination: "
		}
		line, err = ask(label)
		if mode == "retry" {
			if again, againErr := ask(prompt); againErr == nil || len(again) != 0 {
				return 4
			}
		}
	}
	if err != nil || string(line) != "synthetic-fixture\n" {
		return 2
	}
	fmt.Fprint(os.Stdout, "matched")
	return 0
}

func TestWaitForOneLivePrompt(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	modes := []string{"stdin", "askpass", "mismatch", "deny", "retry", "no-input"}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		modes = append(modes, "sudo-askpass", "sudo-deny", "sudo-retry", "sudo-no-input", "sudo-mismatch")
	}
	for _, name := range modes {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "client")
			cmd.Env = append(os.Environ(), "ASTRLINK_FIXTURE_CLIENT="+name)
			cmd.WaitDelay = time.Second
			spec := delayedSpec
			mode, sudo := strings.CutPrefix(name, "sudo-")
			if sudo {
				spec = sudoSpec
				cmd.Env = []string{"ASTRLINK_FIXTURE_CLIENT=" + name}
			}
			r, err := Parse([]byte(spec))
			if err != nil {
				t.Fatal(err)
			}
			if !sudo && (mode == "stdin" || mode == "deny") {
				r.Prompt.Via = Stdin
			}
			approvals := 0
			denial := errors.New("denied")
			value := []byte("synthetic-fixture")
			result, delivered, err := runPrompt(ctx, cmd, r, func(live context.Context) ([][]byte, bool, error) {
				approvals++
				if live.Err() != nil || cmd.Process == nil {
					t.Fatal("target is not live")
				}
				if mode == "deny" {
					return nil, false, denial
				}
				return [][]byte{value}, true, nil
			}, false)
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			switch mode {
			case "no-input":
				if approvals != 0 || delivered || err != nil || result.ExitCode != 0 {
					t.Fatal("unnecessary prompt")
				}
			case "mismatch":
				if delivered || approvals != 0 || !errors.Is(err, ErrPrompt) {
					t.Fatal("accepted unexpected prompt", err)
				}
			case "deny":
				if delivered || approvals != 1 || !errors.Is(err, denial) {
					t.Fatal("denial ignored", err)
				}
			default:
				if !delivered || approvals != 1 || err != nil || result.ExitCode != 0 || string(result.Stdout) != "matched" {
					t.Fatalf("delivery %v approvals %d err %v exit %d", delivered, approvals, err, result.ExitCode)
				}
				if !bytes.Equal(value, make([]byte, len(value))) {
					t.Fatal("field retained")
				}
			}
		})
	}
}

func TestPromptChangeInvalidatesReview(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &promptWatch{match: "Password:", changed: cancel, ready: make(chan struct{})}
	for _, part := range []string{"Old Password: ", "\nPa", "ssword: "} {
		_, _ = w.write(&w.stderr, []byte(part))
	}
	select {
	case <-w.ready:
	default:
		t.Fatal("missed split prompt")
	}
	if ctx.Err() != nil {
		t.Fatal("substring matched")
	}
	_, _ = w.write(&w.stdout, []byte("New target"))
	if ctx.Err() == nil {
		t.Fatal("did not invalidate pending input")
	}
}

func TestExpiredInputWindowLeavesCommandWithAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix stdin fixture")
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	window, expire := context.WithCancel(ctx)
	expire()
	req, err := Parse([]byte(strings.Replace(delayedSpec, `"askpass"`, `"stdin"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	// The fixture cannot finish until the host closes the expired input.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `if read -r line; then exit 5; fi; printf finished; exit 7`)
	result, delivered, err := runPrompt(window, cmd, req, func(context.Context) ([][]byte, bool, error) {
		t.Fatal("expired prompt received input")
		return nil, false, ErrPrompt
	}, false)
	if err != nil || delivered || result.ExitCode != 7 || string(result.Stdout) != "finished" {
		t.Fatalf("command stopped with the window: delivered=%v exit=%d err=%v", delivered, result.ExitCode, err)
	}
}

func TestOriginalProcessExitsDuringReview(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "client")
	cmd.Env = append(os.Environ(), "ASTRLINK_FIXTURE_CLIENT=stdin")
	r, err := Parse([]byte(delayedSpec))
	if err != nil {
		t.Fatal(err)
	}
	r.Prompt.Via = Stdin
	value := []byte("synthetic-fixture")
	_, filled, err := runPrompt(ctx, cmd, r, func(live context.Context) ([][]byte, bool, error) {
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-live.Done():
		case <-ctx.Done():
			t.Fatal("review did not close")
		}
		return [][]byte{value}, true, nil
	}, false)
	if !errors.Is(err, ErrTargetChanged) || filled || ctx.Err() != nil || !bytes.Equal(value, make([]byte, len(value))) {
		t.Fatal("stale prompt accepted or retained")
	}
}
