package agentinput

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
)

var (
	ErrTargetChanged = errors.New("input_target_changed")
	ErrPrompt        = errors.New("prompt_not_matched")
)

// Authorize is called for each live input step, only while the original
// destination is live. It never runs on the agent's input or output streams.
type Authorize func(context.Context) ([][]byte, bool, error)

// RunTerminal runs in the invoking agent's process tree, under its permissions.
// An initial binding is reviewed before launch. For a delayed binding, only the
// program is started up front. No input is available until its exact prompt.
func (p *Program) RunTerminal(ctx context.Context, r *Request, approve Authorize) (Result, bool, error) {
	if r.Kind != Terminal || approve == nil {
		return Result{}, false, ErrInvalid
	}
	if r.Prompt == nil {
		values, output, err := approve(ctx)
		defer ClearValues(values)
		if err != nil {
			return Result{}, false, err
		}
		plan := *r
		plan.FilteredOutput = output && r.FilteredOutput
		result, err := p.run(ctx, &plan, values)
		return result, err == nil, err
	}
	args := make([]string, len(r.args))
	for i, a := range r.args {
		if a.field >= 0 {
			return Result{}, false, ErrInvalid
		}
		args[i] = a.literal
	}
	cmd, err := p.command(ctx, r, args)
	if err != nil {
		return Result{}, false, err
	}
	window, closeWindow := context.WithTimeout(ctx, r.InputWindow())
	defer closeWindow()
	return runPrompt(window, cmd, r, approve, p.runtime.Distribution != "")
}

func ClearValues(values [][]byte) {
	for _, v := range values {
		clear(v)
	}
}

// promptWatch observes only the two private pipes of our own child. It never
// follows the active window or attaches to an existing console or PTY.
type promptWatch struct {
	mu                          sync.Mutex
	match                       string
	waiting, delivered, invalid bool
	ready                       chan struct{}
	changed                     context.CancelFunc
	stdout, stderr              outputBuffer
	stdoutStart, stderrStart    int
	prompts                     []PromptSpec
}

func (w *promptWatch) write(b *outputBuffer, p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := b.Write(p)
	if w.delivered || w.match == "" {
		return n, err
	}
	if w.waiting && !b.overflow && len(bytes.Trim(p, " \r\n\t")) == 0 {
		return n, err
	}
	if b.overflow || w.waiting {
		// Even another prompt from the same process invalidates this review.
		w.invalid = true
		w.changed()
		return n, err
	}
	start := w.stdoutStart
	if b == &w.stderr {
		start = w.stderrStart
	}
	line := bytes.TrimSuffix(b.data.Bytes()[start:], []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	line = line[bytes.LastIndexByte(line, '\n')+1:]
	line = bytes.TrimRight(line, " \t")
	if bytes.Equal(line, []byte(w.match)) {
		w.waiting = true
		close(w.ready)
	} else {
		for _, p := range w.prompts {
			if bytes.Equal(line, []byte(p.Match)) {
				w.invalid = true
				w.changed()
				break
			}
		}
	}
	return n, err
}

type captured struct {
	watch *promptWatch
	buf   *outputBuffer
}

func (c captured) Write(p []byte) (int, error) { return c.watch.write(c.buf, p) }

// arm runs under the watch lock before writing the preceding answer. Some
// programs print the next prompt without a newline or before Write returns.
func (w *promptWatch) arm(step int) {
	w.stdoutStart, w.stderrStart = w.stdout.data.Len(), w.stderr.data.Len()
	w.waiting, w.match = false, ""
	w.delivered = step == len(w.prompts)
	if !w.delivered && w.prompts[step].Via == Stdin {
		w.match = w.prompts[step].Match
		w.ready = make(chan struct{})
	}
}

// Only the input window expires here. cmd has the invoking agent's context.
func runPrompt(window context.Context, cmd *exec.Cmd, r *Request, approve Authorize, wsl bool) (Result, bool, error) {
	review, cancel := context.WithCancel(window)
	defer cancel()
	w := &promptWatch{changed: cancel, prompts: r.Prompts}
	w.arm(0)
	cmd.Stdout, cmd.Stderr = captured{w, &w.stdout}, captured{w, &w.stderr}
	var input io.WriteCloser
	var callback *askpass
	var err error
	callbacks := 0
	for _, prompt := range r.Prompts {
		if prompt.Via == Askpass {
			callbacks++
		}
	}
	if callbacks > 0 {
		callback, err = prepareAskpass(cmd, wsl, r.IsSudo())
		if err != nil {
			return Result{}, false, err
		}
		callback.remaining = callbacks
		defer callback.close()
	}
	if callbacks < len(r.Prompts) {
		input, err = cmd.StdinPipe()
		if err != nil {
			return Result{}, false, ErrRun
		}
		defer input.Close()
	}
	if err = cmd.Start(); err != nil {
		return Result{}, false, ErrRun
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		cancel()
		close(exited)
	}()
	var delivered, release bool
	defer func() {
		if !release {
			_ = cmd.Process.Kill()
			<-exited
			clear(w.stdout.data.Bytes())
			clear(w.stderr.data.Bytes())
		}
	}()
	finish := func() (Result, bool, error) {
		<-exited
		var exit *exec.ExitError
		if waitErr != nil && (!errors.As(waitErr, &exit) || !exit.Exited()) {
			return Result{}, false, ErrRun
		}
		release = true
		return Result{ExitCode: cmd.ProcessState.ExitCode(), Stdout: w.stdout.data.Bytes(), Stderr: w.stderr.data.Bytes(), Overflow: w.stdout.overflow || w.stderr.overflow}, delivered, nil
	}
	for step := range r.Prompts {
		plan := r.ReviewStep(step)
		err := w.prompt(review, plan, cmd.Process.Pid, input, callback, approve)
		if err != nil {
			if errors.Is(err, errNoPrompt) {
				// If the private channel expired while waiting, a later read
				// gets EOF. The agent still owns the lifetime of its command.
				if input != nil {
					_ = input.Close()
				}
				if callback != nil {
					callback.close()
				}
				return finish()
			}
			return Result{}, false, err
		}
		delivered = true
	}
	if input != nil {
		_ = input.Close()
	}
	return finish()
}

var errNoPrompt = errors.New("process exited before prompt")

func (w *promptWatch) prompt(ctx context.Context, plan *Request, pid int, input io.Writer, callback *askpass, approve Authorize) error {
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	if plan.Prompt.Via == Askpass {
		conn, err := callback.accept(live, plan.Prompt.Match, pid)
		if err != nil {
			if ctx.Err() != nil {
				return errNoPrompt
			}
			return err
		}
		input = conn
		// The callback belongs only to this step. Closing it must not
		// withdraw the next review.
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			var extra [1]byte
			_, _ = conn.Read(extra[:])
			cancel()
		}()
		defer func() { _ = conn.Close(); <-watched }()
	} else {
		select {
		case <-live.Done():
			w.mu.Lock()
			bad := w.stdout.overflow || w.stderr.overflow || w.waiting || w.invalid
			w.mu.Unlock()
			if bad {
				return ErrTargetChanged
			}
			return errNoPrompt
		case <-w.ready:
		}
	}
	if live.Err() != nil {
		return ErrTargetChanged
	}
	values, _, err := approve(live)
	defer ClearValues(values)
	if live.Err() != nil {
		return ErrTargetChanged
	}
	if err != nil {
		return err
	}
	if !plan.validAnswers(values) {
		return ErrInvalid
	}
	line := make([]byte, len(values[0])+1)
	copy(line, values[0])
	line[len(line)-1] = '\n'
	defer clear(line)
	w.mu.Lock()
	if live.Err() != nil || w.invalid {
		w.mu.Unlock()
		return ErrTargetChanged
	}
	w.arm(plan.Destinations[0].Position)
	w.mu.Unlock()
	if n, err := input.Write(line); err != nil || n != len(line) {
		return ErrTargetChanged
	}
	return nil
}
