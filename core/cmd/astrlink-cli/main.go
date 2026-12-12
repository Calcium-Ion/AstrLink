// Command astrlink gives coding agents read-only, shell-friendly access to
// the local AstrLink gateway's request records through the Control API, and
// plugin authors the tools of astrlink plugin.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/QuantumNous/astrlink/core/internal/acprelay"
	"github.com/QuantumNous/astrlink/core/internal/agentcli"
	"github.com/QuantumNous/astrlink/core/internal/plugincli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var code int
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "astrlink-acp" {
		if err := acprelay.RunCLI(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	} else if len(os.Args) > 1 && os.Args[1] == "plugin" {
		code = plugincli.Run(ctx, os.Args[2:], plugincli.Environment{
			Stdout: os.Stdout, Stderr: os.Stderr,
			Dial: func() (plugincli.Gateway, error) { return agentcli.Dial(agentcli.DialOptions{}) },
		})
	} else {
		code = agentcli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	}
	stop()
	os.Exit(code)
}
