package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/astrlink/core/agentskills"
)

func profilePath(name string) (string, error) {
	if !routeID.MatchString(name) {
		return "", errors.New("invalid remote profile name")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".astrlink", "acp-remotes", name+".json"), nil
}

func credential(path, prefix string) (string, error) {
	token := os.Getenv("ASTRLINK_ACP_TOKEN")
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 1024))
		if err != nil {
			return "", err
		}
		token = string(b)
	}
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, prefix) || len(token) != 53 {
		return "", errors.New("provide the matching ACP credential via --token-file or ASTRLINK_ACP_TOKEN")
	}
	return token, nil
}

func login(ctx context.Context, args []string, out, log io.Writer, profilePath func(string) (string, error)) error {
	if len(args) < 1 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	flags.SetOutput(log)
	name := flags.String("name", "default", "local profile name")
	file := flags.String("token-file", "", "file containing the client credential")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	path, err := profilePath(*name)
	if err != nil {
		return err
	}
	token, err := credential(*file, "acpc_")
	if err != nil {
		return err
	}
	p := profile{args[0], token}
	conn, _, answer, err := p.connect(ctx, hello{Mode: "list"})
	if err != nil {
		return err
	}
	conn.Close()
	if len(answer.Agents) != 1 {
		return errors.New("no authorized remote route")
	}
	if err := writePrivate(path, p); err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved profile %s for %s (%s)\n", *name, answer.Agents[0].ID, answer.Agents[0].Project)
	return nil
}

func connectCLI(ctx context.Context, remote, instance string, h hello, find, profilePath func(string) (string, error)) (net.Conn, *bufio.Reader, reply, error) {
	if remote != "" {
		path, err := profilePath(remote)
		if err != nil {
			return nil, nil, reply{}, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, reply{}, err
		}
		var p profile
		if json.Unmarshal(b, &p) != nil || !strings.HasPrefix(p.Token, "acpc_") {
			return nil, nil, reply{}, errors.New("invalid ACP profile")
		}
		return p.connect(ctx, h)
	}
	path, err := find(instance)
	if err != nil {
		return nil, nil, reply{}, err
	}
	if instance == "" {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			path, err = find("dev")
			if err != nil {
				return nil, nil, reply{}, err
			}
		}
	}
	return dialContext(ctx, path, h)
}

func installSkill(args []string, remote string, out, log io.Writer) error {
	if len(args) < 1 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("install-skill", flag.ContinueOnError)
	flags.SetOutput(log)
	tool := flags.String("client", "", "skill client ID")
	approval := flags.String("approval", "", "manual, caller or ask per task")
	watch := flags.Bool("pi-extension", false, "also install the optional Pi background watcher")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *tool == "" {
		return errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if *watch && (*tool != "pi" || args[0] != agentskills.Delegate) {
		return errors.New("--pi-extension requires acp-delegate --client pi")
	}
	target, err := agentskills.InstallWithPolicy(home, args[0], *tool, remote, *approval)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Installed", target)
	if *watch {
		return installWatcher(home, out)
	}
	return nil
}

func installWatcher(home string, out io.Writer) error {
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		dir = filepath.Join(home, ".pi", "agent")
	}
	launcher, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.TrimSuffix(filepath.Base(launcher), ".exe") != "astrlink-acp" {
		launcher = "astrlink-acp"
	}
	path, err := agentskills.InstallPiExtension(dir, launcher)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Installed", path, "(run /reload in Pi)")
	return nil
}
