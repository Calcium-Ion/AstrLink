package agents

import (
	"os/exec"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/core/launcher"
)

func opensLinks(scheme string) bool {
	cmd := exec.Command("xdg-mime", "query", "default", "x-scheme-handler/"+scheme)
	cmd.Env = launcher.ChildEnv()
	data, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(data)) != ""
}
