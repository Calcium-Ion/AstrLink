package agents

import (
	"os/exec"
	"strings"
)

func opensLinks(scheme string) bool {
	data, err := exec.Command("xdg-mime", "query", "default", "x-scheme-handler/"+scheme).Output()
	return err == nil && strings.TrimSpace(string(data)) != ""
}
