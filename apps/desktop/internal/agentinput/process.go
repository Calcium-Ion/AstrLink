package agentinput

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// MaxOutput is the per-stream bound. Never release truncated text.
const MaxOutput = 32 << 10

// Runtime is selected by the desktop from the authenticated local connection.
// No part of it is read from a field, the JSON payload or a session hint.
type Runtime struct {
	WSL          string
	Distribution string
	BootID       string
}

type Program struct {
	Path     string
	entry    string
	runtime  Runtime
	identity string
}

func (p *Program) Identity() string { return p.identity }

type Result struct {
	ExitCode int `json:"exit_code"`
	// The broker must redact and inspect both streams before releasing either.
	Stdout, Stderr []byte `json:"-"`
	Overflow       bool   `json:"-"`
}

// Legacy desktop execution runs with the desktop's permissions. Its installation
// policy does not apply to commands launched by the agent's terminal host.
var commandName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,127}$`)

func validName(name string) bool {
	if !commandName.MatchString(name) || strings.HasSuffix(name, ".") {
		return false
	}
	// Do not turn explicit process approval into approval of a shell string.
	switch strings.TrimSuffix(strings.ToLower(name), ".exe") {
	case "sh", "ash", "dash", "bash", "zsh", "fish", "ksh", "csh", "tcsh", "cmd", "powershell", "powershell_ise", "pwsh", "wsl", "wscript", "cscript", "mshta", "env", "busybox", "xargs", "sudo", "su", "doas", "runas":
		return false
	}
	return true
}

func (r Runtime) Resolve(ctx context.Context, name string) (*Program, error) {
	if ctx.Err() != nil || !Visible(name, 512) {
		return nil, ErrProgram
	}
	if r.Distribution != "" {
		if !validName(name) || r.WSL == "" || r.BootID == "" {
			return nil, ErrProgram
		}
		return r.resolveWSL(ctx, name, false)
	}
	path, entry, ok := installed(ctx, name)
	if !ok {
		return nil, ErrProgram
	}
	id, err := Fingerprint(path)
	if err != nil {
		return nil, ErrProgram
	}
	return &Program{Path: path, entry: entry, runtime: r, identity: id}, nil
}

// Both sides pin the program receiving input. For sudo the recipient is
// system sudo itself. Only sudo decides how to resolve the subsequent command.
func (r Runtime) ResolveRequest(ctx context.Context, req *Request) (*Program, error) {
	if req.Kind != Terminal {
		return r.Resolve(ctx, req.Program)
	}
	if ctx.Err() != nil || !Visible(req.Program, 512) {
		return nil, ErrProgram
	}
	if req.IsSudo() && (len(req.args) == 0 || req.Prompt == nil ||
		req.Prompt.Via != Askpass || req.Prompt.Match != sudoPrompt) {
		return nil, ErrProgram
	}
	if r != (Runtime{}) {
		if runtime.GOOS != "windows" || r.Distribution == "" || r.WSL == "" || r.BootID == "" {
			return nil, ErrProgram
		}
		if req.IsSudo() {
			return r.resolveWSLSudo(ctx)
		}
		return r.resolveWSL(ctx, req.Program, true)
	}
	if !req.IsSudo() {
		return terminalProgram(req.Program)
	}
	id, err := sudoIdentity()
	if err != nil {
		return nil, err
	}
	return &Program{Path: sudoPath, identity: id}, nil
}

// ReviewPath shows both the local command and the executable when an app
// dispatches multiple commands according to the name it was invoked under.
func (p *Program) ReviewPath() string {
	if p.entry != "" {
		return p.entry + " → " + p.Path
	}
	return p.Path
}

func installed(ctx context.Context, name string) (string, string, bool) {
	// Do not use cwd, PATHEXT, shell lookup or a caller-provided PATH.
	candidates := []string{}
	if validName(name) {
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
			name += ".exe"
		}
		for _, d := range installDirs() {
			candidates = append(candidates, filepath.Join(d, name))
		}
	} else if filepath.IsAbs(name) && filepath.Clean(name) == name && validName(filepath.Base(name)) && installedPath(name) {
		candidates = append(candidates, name)
	}
	for _, p := range candidates {
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || !Visible(resolved, 512) || !validName(filepath.Base(resolved)) {
			continue
		}
		if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(resolved), ".exe") {
			continue
		}
		if installedPath(resolved) {
			return resolved, "", true
		}
		if runtime.GOOS == "darwin" && signedAppCommand(ctx, p, resolved) {
			return resolved, p, true
		}
	}
	return "", "", false
}

// Only accept app tools exposed by a command in an existing installation
// directory. A caller cannot select an arbitrary file inside an application.
func appCommandPath(entry, path string) bool {
	if filepath.Clean(entry) != entry || filepath.Clean(path) != path || !validName(filepath.Base(entry)) || !validName(filepath.Base(path)) {
		return false
	}
	if dir := filepath.Dir(entry); dir != "/usr/local/bin" && dir != "/opt/homebrew/bin" {
		return false
	}
	rel, ok := strings.CutPrefix(path, "/Applications/")
	app, rest, found := strings.Cut(rel, "/")
	return ok && found && len(app) > len(".app") && strings.HasSuffix(app, ".app") && (strings.HasPrefix(rest, "Contents/MacOS/") || strings.HasPrefix(rest, "Contents/Resources/"))
}

func signedAppCommand(ctx context.Context, entry, path string) bool {
	if !appCommandPath(entry, path) {
		return false
	}
	st, err := os.Lstat(entry)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	check := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "-R=anchor apple generic", path)
	check.Dir = "/"
	check.Env = []string{"PATH=/usr/bin:/bin"}
	return check.Run() == nil
}

func installedPath(name string) bool {
	if !filepath.IsAbs(name) || strings.HasPrefix(name, `\\`) {
		return false
	}
	for _, dir := range installRoots() {
		rel, err := filepath.Rel(dir, name)
		if err == nil && filepath.IsLocal(rel) && rel != "." {
			return true
		}
	}
	return false
}

// Fingerprint accepts only regular native binaries, including the bundled
// terminal helper. The desktop pins its own copy, not a caller-supplied hash.
func Fingerprint(path string) (string, error) {
	return fingerprint(path, false)
}

func fingerprint(path string, terminal bool) (string, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() < 4 || st.Size() > 256<<20 ||
		st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 ||
		runtime.GOOS != "windows" && (st.Mode()&0111 == 0 || st.Mode()&0002 != 0) {
		return "", ErrProgram
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ErrProgram
	}
	defer f.Close()
	var magic [4]byte
	if _, err = io.ReadFull(f, magic[:]); err != nil {
		return "", ErrProgram
	}
	switch {
	case terminal && runtime.GOOS != "windows" && string(magic[:2]) == "#!":
		// Only the agent host may start a reviewed executable script.
	case runtime.GOOS == "linux":
		if string(magic[:]) != "\x7fELF" {
			return "", ErrProgram
		}
	case runtime.GOOS == "windows":
		if string(magic[:2]) != "MZ" {
			return "", ErrProgram
		}
	case runtime.GOOS == "darwin":
		switch string(magic[:]) {
		case "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf":
		default:
			return "", ErrProgram
		}
	default:
		return "", ErrProgram
	}
	h := sha256.New()
	h.Write(magic[:])
	if n, err := io.Copy(h, io.LimitReader(f, st.Size())); err != nil || n != st.Size()-4 {
		return "", ErrProgram
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type outputBuffer struct {
	data     bytes.Buffer
	overflow bool
}

func (b *outputBuffer) Write(p []byte) (int, error) {
	if n := MaxOutput - b.data.Len(); len(p) > n {
		b.overflow = true
		_, _ = b.data.Write(p[:n])
		return len(p), nil
	}
	return b.data.Write(p)
}

// Run rechecks the reviewed target after the dialog closes. The caller
// owns both buffers and must clear them even when the exit status is nonzero.
func (p *Program) Run(ctx context.Context, r *Request, values [][]byte) (Result, error) {
	if r.Kind != Process {
		return Result{}, ErrInvalid
	}
	return p.run(ctx, r, values)
}

func (p *Program) command(ctx context.Context, r *Request, args []string) (*exec.Cmd, error) {
	current, err := p.runtime.ResolveRequest(ctx, r)
	if err != nil || *current != *p || ctx.Err() != nil {
		return nil, ErrProgram
	}
	executable := p.Path
	if r.IsSudo() {
		// Let sudo decide whether a password is needed. Do not invalidate
		// timestamps, preflight authentication or read a password from stdin.
		args = append([]string{"-A", "-p", sudoPrompt, "--"}, args...)
	}
	if p.runtime.Distribution != "" {
		args = append(p.runtime.wslArgs(p.Path), args...)
		executable = p.runtime.WSL
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	// Exec the verified binary directly, never reopen the symlink after review.
	if p.entry != "" {
		cmd.Args[0] = p.entry
	}
	if r.IsSudo() && p.runtime.Distribution == "" {
		// Preserve the invoking terminal for sudo's own timestamp policy.
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=en_US.UTF-8"}
	} else {
		configure(cmd)
		if r.Kind == Terminal {
			if p.runtime.Distribution == "" {
				cmd.Dir = "" // Inherit the invoking agent's working directory.
				// Preserve the caller's toolchain and existing signing agent.
				// Do not copy arbitrary environment secrets or loader settings.
				for _, key := range []string{"PATH", "SSH_AUTH_SOCK"} {
					if value, ok := os.LookupEnv(key); ok {
						cmd.Env = append(cmd.Env, key+"="+value)
					}
				}
			}
			isolateTerminal(cmd)
		}
	}
	cmd.WaitDelay = time.Second
	return cmd, nil
}

func (p *Program) run(ctx context.Context, r *Request, values [][]byte) (Result, error) {
	args, input, err := r.bind(values)
	if err != nil {
		return Result{}, err
	}
	defer clear(input)
	if r.Kind == Terminal {
		ClearValues(values) // The terminal host owns this copy of the answers.
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}
	cmd, err := p.command(ctx, r, args)
	if err != nil {
		return Result{}, ErrProgram
	}
	stdin := privateInput(input)
	cmd.Stdin = &stdin
	var stdout, stderr outputBuffer
	if r.FilteredOutput {
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
	}
	err = cmd.Run()
	var exited *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &exited) {
		clear(stdout.data.Bytes())
		clear(stderr.data.Bytes())
		return Result{}, ErrRun
	}
	return Result{ExitCode: cmd.ProcessState.ExitCode(), Stdout: stdout.data.Bytes(), Stderr: stderr.data.Bytes(), Overflow: stdout.overflow || stderr.overflow}, nil
}

// Erase each chunk as it passes to the command's private pipe. The command
// may keep running long after it has consumed the input.
type privateInput []byte

func (p *privateInput) Read(dst []byte) (int, error) {
	if len(*p) == 0 {
		return 0, io.EOF
	}
	n := copy(dst, *p)
	clear((*p)[:n])
	*p = (*p)[n:]
	return n, nil
}
