package agentinput

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const sudoSpec = `{"reason":"Check the effective user ID","target":{"type":"terminal","program":"sudo","args":["/usr/bin/id","-u"]}}`

func TestSudoCallbackRequiresChild(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("native Unix callback")
	}
	a, err := prepareAskpass(&exec.Cmd{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	addr := a.listener.Addr().String()
	conn, err := net.Dial("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// This connection is from the test itself, not its AskPass child.
	if _, err := a.accept(t.Context(), sudoPrompt, os.Getpid()); !errors.Is(err, ErrPrompt) {
		t.Fatal("accepted an unrelated callback")
	}
	if _, err := os.Lstat(addr); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("one-shot socket retained")
	}
}

func TestSudoTerminalOnly(t *testing.T) {
	rt := Runtime{}
	for _, name := range []string{"sudo", sudoPath} {
		if _, err := rt.Resolve(t.Context(), name); !errors.Is(err, ErrProgram) {
			t.Fatal("ordinary execution must still reject sudo")
		}
	}
	for _, change := range [][2]string{
		{`"terminal"`, `"process"`},
		{`"target":`, `"fields":[{"id":"p","type":"secret","label":"Other"}],"target":`},
		{`"args":`, `"prompt":{"via":"stdin","field":"password","match":"Custom:"},"args":`},
		{`"args":`, `"stdin":{"field":"password"},"args":`},
		{`"/usr/bin/id","-u"`, ``},
		{`"/usr/bin/id"`, `"-S","/usr/bin/id"`},
		{`"/usr/bin/id"`, `"-k","/usr/bin/id"`},
		{`"/usr/bin/id"`, `"KEY=value"`},
		{`"-u"`, `{"field":"password"}`},
		{`"sudo"`, `"/usr/local/bin/sudo"`},
	} {
		if _, err := Parse([]byte(strings.Replace(sudoSpec, change[0], change[1], 1))); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid declaration %s", change[1])
		}
	}
	req, err := Parse([]byte(sudoSpec))
	if err != nil || !req.IsSudo() || req.Prompt == nil || req.Prompt.Via != Askpass ||
		req.Prompt.Match != sudoPrompt || len(req.Fields) != 1 || req.Fields[0].Type != "secret" ||
		req.Destinations[0].Kind != Prompt || req.UsesPlaceholder() || len(req.StdinIDs()) != 0 {
		t.Fatal("expected a fixed, deferred sudo password", err)
	}
	if _, err := (Runtime{Distribution: "Linux"}).ResolveRequest(t.Context(), req); !errors.Is(err, ErrProgram) {
		t.Fatal("sudo crossed runtimes")
	}
	// Inspect argv and environment only. Never run the real setuid program.
	prog, err := rt.ResolveRequest(t.Context(), req)
	if !HasNativeSudo() {
		if !errors.Is(err, ErrProgram) {
			t.Fatal("unexpected native sudo")
		}
		return
	}
	if err != nil || prog.ReviewPath() != sudoPath || prog.Identity() == "" {
		t.Fatal("missing system sudo", err)
	}
	for _, child := range []string{"id", "/bin/sh", "/usr/local/bin/tool", "/opt/example/program", "./project-cli"} {
		request, err := Parse([]byte(strings.Replace(sudoSpec, "/usr/bin/id", child, 1)))
		if err != nil {
			t.Fatalf("command rejected %q: %v", child, err)
		}
		cmd, err := prog.command(t.Context(), request, []string{child, "-u"})
		if err != nil || cmd.Path != sudoPath || !slices.Equal(cmd.Args, []string{sudoPath, "-A", "-p", sudoPrompt, "--", child, "-u"}) {
			t.Fatalf("wrong sudo argument boundary %q: %v", child, err)
		}
	}
	cmd, err := prog.command(t.Context(), req, []string{"/usr/bin/id", "-u"})
	if err != nil || cmd.Path != sudoPath || !slices.Equal(cmd.Args, []string{sudoPath, "-A", "-p", sudoPrompt, "--", "/usr/bin/id", "-u"}) ||
		cmd.Stdin != nil || cmd.SysProcAttr != nil || len(cmd.Env) != 2 {
		t.Fatal("unexpected sudo invocation", err)
	}
	if _, err := prog.Run(t.Context(), req, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("desktop execution must reject this request")
	}
}

func TestWSLSudoEnvironment(t *testing.T) {
	cmd := &exec.Cmd{}
	a, err := prepareAskpass(cmd, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	env := strings.Join(cmd.Env, "\n")
	if !strings.Contains(env, "WSLENV=SUDO_ASKPASS/up:"+callbackEnv+"\n") ||
		!strings.Contains(env, "\nSUDO_ASKPASS=") || !strings.Contains(env, callbackEnv+"="+wslSudoPrefix) ||
		strings.Contains(env, "SSH_ASKPASS") || a.listener.Addr().Network() != "tcp" {
		t.Fatal("unexpected environment for WSL interop")
	}
}
