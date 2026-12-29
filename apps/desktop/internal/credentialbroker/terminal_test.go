package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput/terminalwire"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

func TestTerminalNeedsBundledHost(t *testing.T) {
	b := &Broker{present: func(context.Context, BrokerApproval, Review) { t.Fatal("untrusted host reached the prompt") }}
	ctx := context.WithValue(t.Context(), localUserKey{}, true)
	ctx = context.WithValue(ctx, terminalPIDKey{}, os.Getpid())
	form := strings.Replace(sortForm, `"process"`, `"terminal"`, 1)
	for _, path := range []string{"/v2/input", terminalPath} {
		r := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(`{"request":`+form+`}`))
		r.Host = "localhost"
		r.Header.Set("X-AstrLink-Client", "local-skill")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", terminalwire.Protocol)
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		if w.Code < 400 || b.Pending() != nil {
			t.Fatal("unverified request authorized")
		}
	}
}

func TestSudoDiscovery(t *testing.T) {
	b := &Broker{}
	for _, enabled := range []bool{false, true} {
		if enabled {
			b.terminal = &terminalIdentity{}
		}
		r := httptest.NewRequest("GET", "/capabilities", nil)
		r.Host = "localhost"
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		var caps struct {
			Terminal struct {
				Sudo    bool `json:"sudo_askpass"`
				WSLSudo bool `json:"wsl_sudo_askpass"`
				Prompts int  `json:"max_prompts"`
			} `json:"terminal"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &caps) != nil || caps.Terminal.Sudo != (enabled && agentinput.HasNativeSudo()) ||
			caps.Terminal.WSLSudo != (enabled && runtime.GOOS == "windows") || (caps.Terminal.Prompts == 6) != enabled {
			t.Fatal("wrong sudo capability", w.Body.String())
		}
	}
}

func TestTerminalSkill(t *testing.T) {
	source := filepath.Join(t.TempDir(), "astrlink-input")
	if runtime.GOOS == "windows" {
		source += ".exe"
	}
	compile := exec.CommandContext(t.Context(), "go", "build", "-o", source, "../../cmd/astrlink-input")
	if out, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("helper build: %v %s", err, out)
	}
	if runtime.GOOS == "windows" {
		for _, shell := range []string{"powershell.exe", "pwsh.exe"} {
			t.Run(shell, func(t *testing.T) {
				if _, err := exec.LookPath(shell); err != nil {
					t.Skip("shell unavailable")
				}
				exerciseTerminal(t, source, shell, "")
			})
		}
		if os.Getenv("ASTRLINK_TEST_INPUT_WSL") == "AstrLinkTest" {
			t.Run("WSL", func(t *testing.T) { exerciseTerminal(t, source, "", "AstrLinkTest") })
		}
	} else {
		exerciseTerminal(t, source, "/bin/sh", "")
	}
}

func exerciseTerminal(t *testing.T, source, shell, distro string) {
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	home, err := os.MkdirTemp(base, "al-term-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	install := &agents.InstallContext{Home: home}
	profile := agents.Local(home)
	target := agents.AgentToolTarget{ID: agents.ToolCodex}
	if distro != "" {
		shell, err = wsl.Program()
		if err != nil {
			t.Fatal(err)
		}
		guest := agents.WSLHome{Home: wsl.Home{Distribution: distro, Share: filepath.Join(wsl.ShareRoot(distro), "root", "ci-home"), MountRoot: "/mnt"}}
		install.WSL = []agents.WSLHome{guest}
		profile = agents.InWSL(home, &guest)
		target.WSL = &distro
	}
	if err = os.MkdirAll(profile.CodexDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = agents.Install(install, []agents.AgentSkillID{agents.SkillPrivateInput}, []agents.AgentToolTarget{target}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".astrlink", "requests")
	prompts := make(chan BrokerApproval, 1)
	b, err := openWith(dir, func(_ context.Context, raw []byte) ([]byte, error) {
		if bytes.Contains(raw, []byte("fixture-private")) {
			t.Error("raw data reached policy")
		}
		return raw, nil
	}, providers{}, nil, func(_ context.Context, p BrokerApproval, _ Review) { prompts <- p }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.SetWSL(agents.RecordedAuthorizationWSL(home))
	b.EnableTerminal(source, dir)
	if b.terminalHost() == nil {
		t.Fatal("host not staged")
	}
	if b.verifiedHost(context.WithValue(t.Context(), terminalPIDKey{}, os.Getpid())) {
		t.Fatal("other program accepted")
	}
	spec := strings.Replace(sortForm, `"process"`, `"terminal"`, 1)
	cases := []string{"deny", "status", "filtered", "failed"}
	if runtime.GOOS != "windows" {
		// Only the invoking agent knows this PATH and working directory.
		if err := os.WriteFile(filepath.Join(home, "sample-cli"), []byte("#!/bin/sh\n[ -f ./sample-cli ] || exit 4\nexec /usr/bin/sort\n"), 0700); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, "agent-path")
		if _, err := os.Stat("/usr/bin/ssh"); err == nil {
			cases = append(cases, "askpass")
		}
	}
	for _, choice := range cases {
		if choice == "agent-path" {
			spec = strings.NewReplacer(`"process"`, `"terminal"`, `"sort"`, `"sample-cli"`).Replace(sortForm)
		}
		if choice == "askpass" {
			spec = localSSHCheck(t, home)
		}
		if choice == "failed" {
			name := "grep"
			if runtime.GOOS == "windows" && distro == "" {
				name = "findstr"
			}
			spec = `{"reason":"Check two fields","fields":[{"id":"needle","type":"text","label":"Account"},{"id":"line","type":"secret","label":"Password"}],"target":{"type":"terminal","program":"` + name + `","args":[{"field":"needle"}],"stdin":{"field":"line"}}}`
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		path := profile.Join(".agents", "skills", "astrlink-private-input", "scripts")
		args := []string{filepath.Join(path, "request.sh"), "/terminal", spec}
		if distro != "" {
			script, ok := profile.Seen(args[0])
			if !ok {
				t.Fatal("missing script")
			}
			args = []string{"--distribution", distro, "--exec", "/bin/sh", script, "/terminal", spec}
		} else if runtime.GOOS == "windows" {
			args = []string{"-NoProfile", "-NonInteractive", "-File", filepath.Join(path, "request.ps1"), "/terminal", spec}
		}
		cmd := exec.CommandContext(ctx, shell, args...)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "WSL_UTF8=1", "POWERSHELL_TELEMETRY_OPTOUT=1")
		if choice == "agent-path" {
			cmd.Dir = home
			cmd.Env = append(cmd.Env, "PATH="+home+":/usr/bin:/bin")
		}
		cmd.WaitDelay = time.Second
		var out, diagnostics bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostics
		done := make(chan error, 1)
		go func() { done <- cmd.Run() }()
		var p BrokerApproval
		select {
		case p = <-prompts:
		case err := <-done:
			cancel()
			t.Fatalf("no native review %v, %s %s", err, out.String(), diagnostics.String())
		case <-ctx.Done():
			cancel()
			<-done
			t.Fatal("no prompt")
		}
		if !p.IsTerminal() || !p.Input.FilteredOutput || p.Session != "" || p.Host == "" {
			cancel()
			<-done
			t.Fatal("wrong terminal review")
		}
		a := BrokerAnswer{Source: "manual", TrustProgram: true, Values: []string{"fixture-private-one", "fixture-private-two"}, FilteredOutput: choice != "status"}
		if choice == "deny" {
			a = BrokerAnswer{Source: "deny"}
		} else if choice == "askpass" {
			a.Values = []string{"fixture-private-ssh"}
		}
		if err = b.Decide(p.ID, a); err != nil {
			cancel()
			<-done
			t.Fatal(err)
		}
		select {
		case err = <-done:
		case <-prompts:
			cancel()
			<-done
			t.Fatal("second approval")
		case <-ctx.Done():
			cancel()
			<-done
			t.Fatal("hung command")
		}
		cancel()
		if err != nil || diagnostics.Len() > 0 || strings.Contains(out.String(), "fixture-private") {
			t.Fatal("unexpected output or command failure", err)
		}
		var reply terminalwire.Reply
		if err = json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		if choice == "deny" {
			if reply.Error != "denied" || reply.Input != "" {
				t.Fatal("missing denial", reply.Error)
			}
			continue
		}
		if reply.Input != "filled" || reply.Error != "" {
			t.Fatal("delivery failed", reply.Input, reply.Error)
		}
		switch choice {
		case "askpass":
			if p.Input.Prompt == nil || reply.ExitCode != 0 || reply.Output != "filtered" || !strings.Contains(reply.Stdout, "fixture result") || !strings.Contains(reply.Stderr, "<PRIVATE_CUSTOM_INPUT_") {
				t.Fatal("missing OpenSSH result", reply.ExitCode, reply.Output)
			}
			t.Log("OpenSSH with pinned local test host, one approval, filtered stdout and stderr")
		case "status":
			if reply.Output != "withheld" || reply.Stdout != "" || reply.Stderr != "" {
				t.Fatal("output not withheld")
			}
		case "filtered", "agent-path":
			if choice == "agent-path" && (!filepath.IsAbs(p.Input.Program) || filepath.Base(p.Input.Program) != "sample-cli" || !strings.Contains(p.Host, p.Input.Program)) {
				t.Fatal("review did not name the actual receiver")
			}
			if reply.Output != "filtered" || strings.Count(reply.Stdout, "<PRIVATE_CUSTOM_INPUT_") != 2 || reply.ExitCode != 0 {
				t.Fatal("missing filtered output", reply.Output, reply.ExitCode)
			}
		case "failed":
			if reply.ExitCode != 1 || reply.Output != "filtered" {
				t.Fatal("wrong exit code or output mode")
			}
		}
	}
	state := b.State()
	raw, _ := json.Marshal(state)
	if len(state.Grants) != 0 || len(state.Receipts) != len(cases) || bytes.Contains(raw, []byte("fixture-private")) {
		t.Fatal("terminal input retained")
	}
}
