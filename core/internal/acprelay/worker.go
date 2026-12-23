package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

type worker struct {
	profile profile
	// Absolute paths and executables are selected only on this machine.
	projects map[string]string
	agents   map[string]Launch
}

func runWorker(ctx context.Context, args []string, log io.Writer) error {
	flags := flag.NewFlagSet("worker", flag.ContinueOnError)
	flags.SetOutput(log)
	w := worker{projects: map[string]string{}, agents: map[string]Launch{}}
	flags.StringVar(&w.profile.Server, "server", "", "server HTTPS origin")
	file := flags.String("token-file", "", "file containing the worker credential (or ASTRLINK_ACP_TOKEN)")
	flags.Func("project", "repeatable project-id=/absolute/project", func(v string) error {
		id, path, _ := strings.Cut(v, "=")
		if !routeID.MatchString(id) || !filepath.IsAbs(path) || w.projects[id] != "" {
			return errors.New("expected unique project-id=/absolute/project")
		}
		path, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() || filepath.Dir(path) == path {
			return errors.New("choose an existing project directory other than a filesystem root")
		}
		w.projects[id] = path
		return nil
	})
	var agents []string
	flags.Func("agent", "repeatable catalog ID or id=/absolute/acp-program", func(v string) error { agents = append(agents, v); return nil })
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || len(agents) == 0 || len(agents) > 64 || len(w.projects) == 0 || len(w.projects) > 64 {
		return errors.New("worker needs --server, at least one --project and one --agent")
	}
	if _, err := socketURL(w.profile.Server, workerPath); err != nil {
		return err
	}
	token, err := credential(*file, "acpw_")
	if err != nil {
		return err
	}
	w.profile.Token = token
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	resolver := &Relay{locate: resolveExecutable, adapters: newAdapterStore(filepath.Join(cache, "astrlink", "acp-link"))}
	for _, v := range agents {
		id, path, custom := strings.Cut(v, "=")
		if !routeID.MatchString(id) || w.agents[id].Command != "" {
			return errors.New("invalid or duplicate agent ID")
		}
		if custom {
			if !filepath.IsAbs(path) || resolveExecutable(path) == "" {
				return errors.New("choose an absolute executable ACP program")
			}
			w.agents[id] = Launch{Command: path}
			continue
		}
		c, ok := clientcatalog.Find(id)
		if !ok || c.ACP == nil {
			return fmt.Errorf("no ACP preset for %q", id)
		}
		setup, stop := context.WithTimeout(ctx, adapterStartupTimeout)
		launch, err := resolver.prepare(setup, Route{Managed: true, ClientID: id, ID: id, Name: c.Name})
		stop()
		if err != nil {
			return fmt.Errorf("prepare %s: %w", id, err)
		}
		launch.clientID = id
		w.agents[id] = launch
	}
	for {
		err := w.serve(ctx, log)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errCredential) {
			return err
		}
		fmt.Fprintf(log, "ACP worker disconnected (%v), reconnecting in 5s\n", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
}

func (w *worker) serve(ctx context.Context, log io.Writer) error {
	socket, err := w.profile.dial(ctx, workerPath)
	if err != nil {
		return err
	}
	defer socket.Close()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	defer stop()
	var tasks sync.WaitGroup
	defer func() { cancel(); tasks.Wait() }()
	_ = socket.SetDeadline(time.Now().Add(10 * time.Second))
	ad := advertisement{slices.Sorted(maps.Keys(w.projects)), slices.Sorted(maps.Keys(w.agents))}
	if err := json.NewEncoder(socket).Encode(ad); err != nil {
		return err
	}
	in := bufio.NewReader(socket)
	var ack reply
	if err := readJSON(in, &ack, 2048); err != nil {
		return err
	}
	if ack.Error != "" {
		return errors.New(ack.Error)
	}
	fmt.Fprintln(log, "ACP worker online")
	_ = socket.SetDeadline(time.Time{})
	slots := make(chan struct{}, workerSlots)
	for {
		var j job
		if err := readJSON(in, &j, 2048); err != nil {
			return err
		}
		if len(j.ID) != 48 || w.projects[j.Project] == "" || w.agents[j.Agent].Command == "" {
			return errors.New("server requested an unknown route")
		}
		select {
		case slots <- struct{}{}:
			tasks.Go(func() {
				defer func() { <-slots }()
				if err := w.execute(ctx, j); err != nil && ctx.Err() == nil {
					fmt.Fprintf(log, "ACP worker: %v\n", err)
				}
			})
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Rewrite both the child process working directory and ACP session setup.
// Do not accept remote MCP commands, process environment or client-side tools.
func workerMessage(m message, dir string) (message, error) {
	switch m.Method {
	case "initialize":
		m.Params = json.RawMessage(`{"protocolVersion":1,"clientCapabilities":{}}`)
	case "session/new", "session/load", "session/resume":
		m.Params = setupParams(m.Params, dir)
	case "session/prompt", "session/cancel", "":
	default:
		return message{}, errors.New("unsupported remote ACP method")
	}
	return m, nil
}

// This envelope exists on the hub-to-worker hop only. The worker encodes
// the embedded ACP message alone when writing to the agent's stdin.
type workerPrompt struct {
	message
	Tag *callTag `json:"callTag"`
}

func (w *worker) execute(ctx context.Context, j job) error {
	socket, err := w.profile.dial(ctx, channelPath)
	if err != nil {
		return err
	}
	defer socket.Close()
	accepted := false
	defer func() {
		if !accepted {
			// Do not disclose the project's real path or the process environment.
			_ = json.NewEncoder(socket).Encode(jobTicket{ID: j.ID, Rejected: true})
		}
	}()
	dir := w.projects[j.Project]
	if resolved, err := filepath.EvalSymlinks(dir); err != nil || resolved != dir {
		return errors.New("project directory changed")
	}
	launch := w.agents[j.Agent]
	cmd := (Route{ClientID: j.Agent}).process(launch, dir)
	tag, hook := configureClient(cmd, launch.clientID, strings.TrimSuffix(w.profile.Server, "/"), j.Tag)
	defer hook.close()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	kill, err := startAgent(cmd)
	if err != nil {
		return fmt.Errorf("start %s: %w", j.Agent, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer func() { cancel(); kill(); socket.Close(); _ = cmd.Wait() }()
	accepted = true
	if err = json.NewEncoder(socket).Encode(jobTicket{ID: j.ID, Tagged: tag != nil || hook != nil}); err != nil {
		return err
	}
	_ = socket.SetDeadline(time.Time{})
	input, agent := frames(ctx, bufio.NewReader(socket)), frames(ctx, bufio.NewReader(stdout))
	// Closing the pipes also releases a blocked write to a stalled child.
	stop := context.AfterFunc(ctx, func() { stdin.Close(); socket.Close() })
	defer stop()
	out := json.NewEncoder(stdin)
	prompts := make(map[string]string)
	deliver := hook.bindDim(ctx, stdin, agent, func(f frame) error {
		// Never send local account status over the remote ACP channel.
		if len(f.m.ID) == 0 && (f.m.Method == "_auth/status_update" || f.m.Method == "auth/status_update") {
			return nil
		}
		if session := prompts[string(f.m.ID)]; f.m.Method == "" && session != "" {
			hook.end(session)
			delete(prompts, string(f.m.ID))
		}
		_, err := socket.Write(f.raw)
		return err
	})
	for {
		select {
		case <-ctx.Done():
			return nil
		case f, ok := <-input:
			if !ok || f.err != nil {
				if errors.Is(f.err, io.EOF) {
					_ = stdin.Close()
					defer time.AfterFunc(3*time.Second, cancel).Stop()
					input = nil
					continue
				}
				return nil
			}
			m, err := workerMessage(f.m, dir)
			if err != nil {
				return err
			}
			if hook != nil && !hook.single && m.Method == "session/prompt" {
				var headers struct {
					Tag *callTag `json:"callTag"`
				}
				var p struct{ SessionID string }
				if json.Unmarshal(f.raw, &headers) == nil && json.Unmarshal(m.Params, &p) == nil && p.SessionID != "" {
					prompts[string(m.ID)] = p.SessionID
					hook.publish(headers.Tag, p.SessionID)
				}
			}
			if err := hook.beforeSend(m); err != nil {
				return err
			}
			if err := out.Encode(m); err != nil {
				return err
			}
		case f, ok := <-agent:
			if !ok || f.err != nil {
				if errors.Is(f.err, io.EOF) {
					_ = socket.CloseWrite()
				}
				return nil
			}
			if err := deliver(f); err != nil {
				return err
			}
		}
	}
}
