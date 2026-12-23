package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
)

// ACP v1 select options can be grouped. Ignore other option types, including
// booleans, instead of rejecting the entire session configuration.
type configChoice struct {
	Value   string         `json:"value"`
	Options []configChoice `json:"options"`
}
type sessionOption struct {
	ID           string
	Category     string
	Type         string
	CurrentValue json.RawMessage
	Options      []configChoice
}
type sessionConfig struct{ ConfigOptions []sessionOption }
type Capabilities struct {
	Current SessionSettings `json:"current"`
	Models  []string        `json:"models"`
	Efforts []string        `json:"efforts"`
	Modes   []string        `json:"modes"`
}

func (c sessionConfig) get(category string) (string, string, []string) {
	for _, o := range c.ConfigOptions {
		if o.Type != "select" || o.ID == "" || !(o.Category == category || o.Category == "" && (o.ID == category || category == "thought_level" && (o.ID == "reasoning_effort" || o.ID == "effort"))) {
			continue
		}
		var current string
		if json.Unmarshal(o.CurrentValue, &current) != nil || !validSetting(current) {
			continue
		}
		choices := []string{}
		add := func(s string) {
			if s != "" && validSetting(s) && len(choices) < 512 {
				choices = append(choices, s)
			}
		}
		for _, v := range o.Options {
			add(v.Value)
			for _, item := range v.Options {
				add(item.Value)
			}
		}
		return o.ID, current, choices
	}
	return "", "", []string{}
}

func (c sessionConfig) capabilities() Capabilities {
	var result Capabilities
	_, result.Current.Model, result.Models = c.get("model")
	_, result.Current.Effort, result.Efforts = c.get("thought_level")
	_, result.Current.Mode, result.Modes = c.get("mode")
	return result
}

func (d *delegate) configure(session string, initial json.RawMessage, want SessionSettings) (Capabilities, error) {
	var cfg sessionConfig
	if json.Unmarshal(initial, &cfg) != nil {
		return Capabilities{}, errors.New("invalid session configuration")
	}
	// Changing model can replace the mode and thinking level choices. Each
	// set returns the full new list. Check all requirements again at the end.
	requirements := []struct{ k, v string }{{"model", want.Model}, {"mode", want.Mode}, {"thought_level", want.Effort}}
	for _, q := range requirements {
		if q.v == "" {
			continue
		}
		id, current, values := cfg.get(q.k)
		if id == "" {
			return cfg.capabilities(), fmt.Errorf("executor did not report %s; task not sent", q.k)
		}
		if current == q.v {
			continue
		}
		if !slices.Contains(values, q.v) {
			return cfg.capabilities(), fmt.Errorf("unsupported %s %q; task not sent", q.k, q.v)
		}
		data, err := d.call("session/set_config_option", map[string]string{"sessionId": session, "configId": id, "value": q.v})
		if err != nil {
			return cfg.capabilities(), err
		}
		var next sessionConfig
		if json.Unmarshal(data, &next) != nil {
			return Capabilities{}, errors.New("invalid updated session configuration; task not sent")
		}
		cfg = next
		if _, actual, _ := cfg.get(q.k); actual != q.v {
			return cfg.capabilities(), fmt.Errorf("%s requested %q, reported %q; task not sent", q.k, q.v, actual)
		}
	}
	for _, q := range requirements {
		if _, actual, _ := cfg.get(q.k); q.v != "" && q.v != actual {
			return cfg.capabilities(), fmt.Errorf("%s changed during configuration; task not sent", q.k)
		}
	}
	return cfg.capabilities(), nil
}

// Explicit, opt-in session probe. The ordinary automatic handshake remains
// initialize-only. Never send a prompt or open the caller's workspace.
func (r *Relay) sessionProbe(parent context.Context, route Route, model string) (Capabilities, error) {
	var empty Capabilities
	ctx, cancel := context.WithTimeout(parent, adapterStartupTimeout)
	defer cancel()
	launch, err := r.prepare(ctx, route)
	if err != nil {
		return empty, err
	}
	dir, err := os.MkdirTemp("", "acp-options-*")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(dir)
	cmd := route.process(launch, dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return empty, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return empty, err
	}
	defer stdout.Close()
	kill, err := startAgent(cmd)
	if err != nil {
		return empty, err
	}
	closeIO := sync.OnceFunc(func() { kill(); stdin.Close(); stdout.Close() })
	stop := context.AfterFunc(ctx, closeIO)
	defer func() { stop(); closeIO(); _ = cmd.Wait() }()
	d := delegate{in: bufio.NewReader(stdout), out: json.NewEncoder(stdin), text: io.Discard, log: io.Discard}
	if err = d.initialize(); err != nil {
		return empty, err
	}
	result, err := d.call("session/new", map[string]any{"cwd": dir, "mcpServers": []any{}})
	if err != nil {
		return empty, err
	}
	var s struct{ SessionID string }
	if json.Unmarshal(result, &s) != nil || s.SessionID == "" {
		return empty, errors.New("missing probe session ID")
	}
	return d.configure(s.SessionID, result, SessionSettings{Model: model})
}
func (r *Relay) sessionOptions() map[string]Capabilities {
	out := make(map[string]Capabilities, len(r.options))
	for k, v := range r.options {
		out[k] = v
	}
	return out
}

func (r *Relay) reserveProbe(id, model string) (Route, error) {
	route, ok := r.routes[id]
	if r.ctx.Err() != nil || !ok || !route.Enabled || !validSetting(model) {
		return Route{}, errors.New("session probing requires an enabled executor and valid model")
	}
	if p := r.probes[id]; p != nil && (p.State == "checking" || p.State == "preparing") {
		return Route{}, errors.New("a handshake is already in progress")
	}
	if r.probing[id] || len(r.probing) >= 4 {
		return Route{}, errors.New("a probe is already running or probe capacity reached")
	}
	if r.probing == nil {
		r.probing = map[string]bool{}
	}
	r.probing[id] = true
	return route, nil
}

func (r *Relay) finishProbe(route Route, model string) (Capabilities, error) {
	opts, err := r.sessionProbe(r.ctx, route, model)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.probing, route.ID)
	if r.routes[route.ID].Revision != route.Revision {
		return Capabilities{}, errors.New("route changed during probe")
	}
	if err == nil {
		if r.options == nil {
			r.options = map[string]Capabilities{}
		}
		r.options[route.ID] = opts
	}
	return opts, err
}

func (r *Relay) inspectOptions(q *configRequest) (any, error) {
	side := q.field("as")
	if side != "" && side != "executor" && side != "caller" {
		return nil, errors.New("expected --as executor or caller")
	}
	r.mu.Lock()
	// Discovery must never launch a disabled executor. For an unregistered
	// tool or the caller side, report installation and readiness only.
	if side == "caller" || !r.routes[q.ID].Enabled {
		defer r.mu.Unlock()
		item, found := r.accessItem(q.ID)
		if !found || side == "caller" && item.SkillID == "" {
			return nil, errors.New("unknown tool or unsupported caller")
		}
		if q.field("model") != "" {
			return nil, errors.New("model probing requires an enabled executor")
		}
		return item, nil
	}
	route, err := r.reserveProbe(q.ID, q.field("model"))
	r.mu.Unlock()
	if err != nil {
		return Capabilities{}, err
	}
	return r.finishProbe(route, q.field("model"))
}

func (r *Relay) probeOptions(id, model string) error {
	route, err := r.reserveProbe(id, model)
	if err != nil {
		return err
	}
	checking := &Probe{State: "checking"}
	r.probes[id] = checking
	r.wg.Go(func() {
		_, err := r.finishProbe(route, model)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.probes[id] != checking {
			return
		}
		result := &Probe{State: "ok"}
		if err != nil {
			result.State = "failed"
			result.Detail = short(err.Error(), 384)
		}
		r.probes[id] = result
	})
	return nil
}
