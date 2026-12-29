//go:build windows

package wsl

import (
	"slices"
	"time"
)

func RequestLineage(distribution, pid, pipe string) string {
	probe := LineageCommand(pid, pipe)
	if len(probe) == 0 {
		return ""
	}
	running, err := run([]string{"--list", "--running", "--quiet"}, 3*time.Second)
	if err != nil || !slices.Contains(parseNames(running), distribution) {
		return ""
	}
	out, err := run(append([]string{"--distribution", distribution, "--exec"}, probe...), 3*time.Second)
	if err != nil {
		return ""
	}
	return out
}
