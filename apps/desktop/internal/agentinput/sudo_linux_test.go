package agentinput

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Opt in only in a disposable container. Exercise the real AskPass
// executable with an empty response. Never submit a password.
func TestLinuxSudoIntegration(t *testing.T) {
	if os.Getenv("ASTRLINK_TEST_SUDO") != "isolated-debian" {
		t.Skip("isolated Linux fixture only")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req, err := Parse([]byte(sudoSpec))
	if err != nil {
		t.Fatal(err)
	}
	program, err := (Runtime{}).ResolveRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	probe := exec.CommandContext(ctx, "/bin/sh", "-c", wslSudoProbe, "probe")
	out, err := probe.Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 3 || lines[1] != sudoPath || !strings.HasSuffix(lines[2], "  -") {
		t.Fatalf("WSL probe failed: %v", err)
	}
	denied := errors.New("declined by fixture")
	reviews := 0
	result, delivered, err := program.RunTerminal(ctx, req, func(context.Context) ([][]byte, bool, error) {
		reviews++
		return nil, false, denied
	})
	if delivered {
		t.Fatal("unexpected password delivery")
	}
	if os.Getuid() == 0 {
		if err != nil || reviews != 0 || result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != "0" {
			t.Fatalf("unexpected root prompt or failure: %v %d %s", err, reviews, result.Stderr)
		}
	} else if !errors.Is(err, denied) || reviews != 1 {
		t.Fatalf("missing password request: %v %d %s", err, reviews, result.Stderr)
	}
	t.Logf("system sudo, user %d, password requests %d, delivered %t", os.Getuid(), reviews, delivered)
}
