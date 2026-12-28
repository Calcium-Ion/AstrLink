package credentialbroker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

// Exercise the installed shell helper, its real /proc lineage probe and
// pinned HTTPS. Substitute local curl for Windows interop and a fixture
// parent for the interactive agent, which is not present on CI.
func TestWSLShellToDesktop(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	home := t.TempDir()
	src, err := os.ReadFile("../agents/bundle/astrlink-private-input/scripts/request.sh")
	if err != nil {
		t.Fatal(err)
	}
	support := &wslSupport{names: []string{"Ubuntu", "Debian"}, lineage: func(_, pid, pipe string) string {
		argv := wsl.LineageCommand(pid, pipe)
		if len(argv) < 2 {
			return ""
		}
		out, err := exec.CommandContext(t.Context(), argv[0], argv[1:]...).Output()
		if err != nil {
			t.Error("live Linux pipe not recognized", err)
			return ""
		}
		lines := strings.Split(string(out), "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[1], pid+" (") {
			t.Error("missing helper metadata")
			return ""
		}
		command, ppid, start := linuxProcessInfo(lines[1])
		if command != "sh" && command != "dash" && command != "bash" || ppid <= 1 || start < 1 {
			t.Error("unexpected helper identity", command, ppid)
			return ""
		}
		return lines[0] + "\n" + fixtureProcess(pid, "sh", "90001", 25) + fixtureProcess("90001", "codex", "1", 20)
	}}
	ctx, api, prompts, _, b := testLocalBroker(t, home, support)
	run := func(name, path, thread, ref, want string, approve bool) string {
		t.Helper()
		cmdCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		script := filepath.Join(home, "request.sh")
		setup := fmt.Sprintf("wsl_name='%s'\nwsl_home='%s/.astrlink'\nwsl_curl='%s'", name, home, curl)
		if err := os.WriteFile(script, bytes.Replace(src, []byte("# WSL desktop paths"), []byte(setup), 1), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{script}
		if ref != "" {
			args = append(args, "--reuse", ref)
		}
		args = append(args, "/bearer/api.example.com/"+path, "核对付款记录", `[{"label":"公司编号","type":"text","header":"X-Company-ID"}]`)
		cmd := exec.CommandContext(cmdCtx, "/bin/sh", args...)
		cmd.WaitDelay = 2 * time.Second
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "CODEX_THREAD_ID=" + thread, "WSL_DISTRO_NAME=" + name}
		var out, meta bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &meta
		result := make(chan error, 1)
		go func() { result <- cmd.Run() }()
		for {
			select {
			case p := <-prompts:
				if !approve || p.Agent != "Codex · WSL · "+name || p.Session == "" || p.Reason != "核对付款记录" || p.ReusePath != "/v1/*" {
					t.Fatal("wrong WSL prompt", p.Agent)
				}
				approve = false
				if err := b.Decide(p.ID, BrokerAnswer{Source: "manual", Secret: "fixture-only", Values: []string{"fixture-company"}, Remember: true}); err != nil {
					t.Fatal(err)
				}
			case err := <-result:
				if cmdCtx.Err() != nil {
					t.Fatalf("request timed out on %s %s: %v (stderr: %q)", name, path, cmdCtx.Err(), strings.TrimSpace(meta.String()))
				}
				if err != nil || approve || strings.TrimSpace(out.String()) != want {
					t.Fatalf("unexpected response on %s %s: %v (stdout=%q, stderr=%q)", name, path, err, strings.TrimSpace(out.String()), strings.TrimSpace(meta.String()))
				}
				return strings.TrimSpace(meta.String())
			case <-cmdCtx.Done():
				<-result
				t.Fatalf("request stalled on %s %s: %v (stderr: %q)", name, path, cmdCtx.Err(), strings.TrimSpace(meta.String()))
			}
		}
	}
	const ok = helperBody
	const blocked = `{"error":"reuse_unavailable"}`
	ref := run("Ubuntu", "v1/balance", testThread, "", ok, true)
	if !refPattern.MatchString(ref) {
		t.Fatal("missing reference")
	}
	run("Ubuntu", "v1/payments", testThread, ref, ok, false)
	run("Ubuntu", "v2/payments", testThread, ref, blocked, false)
	run("Ubuntu", "v1/payments", otherThread, ref, blocked, false)
	run("Debian", "v1/payments", testThread, ref, blocked, false)
	run("Ubuntu", "v1/balance", testThread, "", ok, true)
	run("Ubuntu", "v1/payments", testThread, ref, blocked, false)
	if api.calls.Load() != 3 {
		t.Fatal("unexpected forwarding")
	}
}
