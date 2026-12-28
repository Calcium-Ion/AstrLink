package agentinput

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

// This runs the Linux-to-Windows AskPass hop without requiring sudo, an
// account or a password. Only the isolated CI distribution may be used.
func TestWSLSudoCallback(t *testing.T) {
	const distro = "AstrLinkTest"
	if os.Getenv("ASTRLINK_TEST_INPUT_WSL") != distro {
		t.Skip("isolated WSL fixture only")
	}
	launcher, err := wsl.Program()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Parse([]byte(sudoSpec))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	args := (Runtime{Distribution: distro}).wslArgs("/bin/sh")
	args = append(args, "-ec", `test -x "$SUDO_ASKPASS"
test -z "${SSH_ASKPASS:-}"
exec "$SUDO_ASKPASS" "$1"`, "test", sudoPrompt)
	cmd := exec.CommandContext(ctx, launcher, args...)
	configure(cmd)
	isolateTerminal(cmd)
	calls := 0
	result, delivered, err := runPrompt(ctx, cmd, plan, func(context.Context) ([][]byte, bool, error) {
		calls++
		return [][]byte{[]byte("synthetic-test")}, false, nil
	}, true)
	defer clear(result.Stdout)
	defer clear(result.Stderr)
	if err != nil || calls != 1 || !delivered || result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != "synthetic-test" {
		t.Fatalf("WSL callback failed: %v, prompts %d, exit %d", err, calls, result.ExitCode)
	}
}
