package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// Cold npm launches may need to fetch the adapter and its runtime.
const adapterStartupTimeout = 2 * time.Minute

type Probe struct {
	State  string `json:"state"`
	Model  string `json:"model,omitempty"`
	Detail string `json:"detail,omitempty"`
	cancel context.CancelFunc
}

func (r *Relay) beginProbe(id string) error {
	route, ok := r.routes[id]
	if !ok {
		return errors.New("route not found")
	}
	if status := r.probes[id]; status != nil && (status.State == "checking" || status.State == "preparing") {
		return errors.New("a handshake is already in progress")
	}
	launch, ok := route.resolve(r.locate, r.adapters)
	if !ok {
		return errors.New("ACP program or required client not found")
	}
	probeCtx, cancel := context.WithCancel(r.ctx)
	running := &Probe{State: "checking", cancel: cancel}
	if launch.Command == "" {
		running.State = "preparing"
	}
	r.probes[id] = running
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		timeout := 12 * time.Second
		if launch.Command == "" {
			timeout = adapterStartupTimeout
		}
		if client, known := clientcatalog.Find(route.ClientID); known && client.ACP != nil && client.ACP.Package != "" {
			args := launch.Args
			if len(args) >= 2 && args[len(args)-2] == "--yes" && args[len(args)-1] == client.ACP.Package {
				timeout = adapterStartupTimeout
			}
		}
		ctx, stop := context.WithTimeout(probeCtx, timeout)
		defer stop()
		prepared, err := r.prepare(ctx, route)
		preparationFailed := err != nil && launch.Command == ""
		var info string
		if err == nil {
			info, err = probeAgent(ctx, route, prepared)
		}
		result := &Probe{State: "ok", Detail: info}
		if err != nil {
			result = &Probe{State: "failed", Detail: err.Error()}
			if preparationFailed {
				result.State = "prepareFailed"
			}
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.probes[id] == running {
			r.probes[id] = result
			r.candidates = nil
		}
	}()
	return nil
}

// initialize exercises the configured command and ACP transport without
// authenticating, opening a project or sending an inference request.
func probeAgent(ctx context.Context, route Route, launch Launch) (string, error) {
	dir, err := os.MkdirTemp("", "acp-handshake-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd := route.process(launch, dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return "", err
	}
	kill, err := startAgent(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		return "", err
	}
	closeIO := sync.OnceFunc(func() { kill(); stdin.Close(); stdout.Close() })
	stop := context.AfterFunc(ctx, closeIO)
	defer func() { stop(); closeIO(); _ = cmd.Wait() }()
	in := bufio.NewReader(stdout)
	if err = json.NewEncoder(stdin).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}}); err != nil {
		return "", err
	}
	for {
		var reply message
		if readJSON(in, &reply, frameLimit) != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("the program exited or returned invalid ACP data")
		}
		if reply.Version != "2.0" {
			return "", errors.New("invalid JSON-RPC version")
		}
		if string(reply.ID) != "1" || reply.Method != "" {
			continue
		}
		var result struct {
			ProtocolVersion int
			AgentInfo       struct{ Name, Version string }
		}
		if reply.Error != nil || json.Unmarshal(reply.Result, &result) != nil || result.ProtocolVersion != 1 {
			return "", errors.New("ACP v1 initialization was not accepted")
		}
		info := short(result.AgentInfo.Name+" "+result.AgentInfo.Version, 120)
		return info, nil
	}
}
