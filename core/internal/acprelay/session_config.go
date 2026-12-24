package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxSelectOptions       = 512
	optionNameBytes        = 80
	optionDescriptionBytes = 200
	sessionOptionsBudget   = 512 << 10
)

type SelectOption struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

func optionText(s string, limit int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ACP v1 select options can be grouped. Ignore other option types, including
// booleans, instead of rejecting the entire session configuration.
type configChoice struct {
	SelectOption
	Options []configChoice `json:"options"`
}
type sessionOption struct {
	ID           string
	Category     string
	Type         string
	CurrentValue json.RawMessage
	Options      []configChoice
}
type sessionModes struct {
	CurrentModeID  string
	AvailableModes []struct{ ID, Name, Description string }
}
type sessionConfig struct {
	ConfigOptions []sessionOption
	Modes         *sessionModes
	modernMode    bool
}
type Capabilities struct {
	RequestedModel string          `json:"requestedModel,omitempty"`
	Current        SessionSettings `json:"current"`
	Models         []string        `json:"models"`
	Efforts        []string        `json:"efforts"`
	Modes          []string        `json:"modes"`
	ModelOptions   []SelectOption  `json:"modelOptions,omitempty"`
	EffortOptions  []SelectOption  `json:"effortOptions,omitempty"`
	ModeOptions    []SelectOption  `json:"modeOptions,omitempty"`
}

func (c sessionConfig) get(category string) (string, string, []string) {
	id, current, options := c.selection(category)
	return id, current, optionValues(options)
}

func optionValues(options []SelectOption) []string {
	values := make([]string, len(options))
	for i, o := range options {
		values[i] = o.Value
	}
	return values
}

func (o sessionOption) matches(category string) bool {
	if o.Type != "select" || o.ID == "" {
		return false
	}
	if o.Category != "" {
		return o.Category == category
	}
	return o.ID == category || category == "thought_level" && (o.ID == "reasoning_effort" || o.ID == "effort")
}

// Once a select owns the mode, removal must invalidate it. The companion
// modes list may still describe an older configuration.
func (c *sessionConfig) replaceOptions(options []sessionOption) {
	c.ConfigOptions = options
	c.modernMode = c.modernMode || slices.ContainsFunc(options, func(o sessionOption) bool { return o.matches("mode") })
}

func (c sessionConfig) selection(category string) (string, string, []SelectOption) {
	var choices []SelectOption
	seen := make(map[string]bool)
	add := func(o SelectOption) {
		if len(choices) < maxSelectOptions && o.Value != "" && validSetting(o.Value) && !seen[o.Value] {
			seen[o.Value] = true
			o.Name = optionText(o.Name, optionNameBytes)
			o.Description = optionText(o.Description, optionDescriptionBytes)
			choices = append(choices, o)
		}
	}
	for _, o := range c.ConfigOptions {
		if !o.matches(category) {
			continue
		}
		var current string
		if json.Unmarshal(o.CurrentValue, &current) != nil || !validSetting(current) {
			continue
		}
		for _, v := range o.Options {
			add(v.SelectOption)
			for _, item := range v.Options {
				add(item.SelectOption)
			}
		}
		if category == "mode" && c.Modes != nil {
			c.Modes.enrich(choices)
		}
		return o.ID, current, choices
	}
	if category == "mode" && !c.modernMode && c.Modes != nil && validSetting(c.Modes.CurrentModeID) {
		for _, m := range c.Modes.AvailableModes {
			add(SelectOption{Value: m.ID, Name: m.Name, Description: m.Description})
		}
		return "", c.Modes.CurrentModeID, choices
	}
	return "", "", nil
}

// A companion mode list may describe the select choices, but must not
// override their identifiers, order, current value or supplied labels.
func (m *sessionModes) enrich(choices []SelectOption) {
	byID := make(map[string]SelectOption)
	for _, mode := range m.AvailableModes {
		if len(byID) >= maxSelectOptions {
			break
		}
		if mode.ID != "" && validSetting(mode.ID) && byID[mode.ID].Value == "" {
			byID[mode.ID] = SelectOption{Value: mode.ID, Name: mode.Name, Description: mode.Description}
		}
	}
	for i, o := range choices {
		fallback := byID[o.Value]
		if o.Name == "" {
			choices[i].Name = optionText(fallback.Name, optionNameBytes)
		}
		if o.Description == "" {
			choices[i].Description = optionText(fallback.Description, optionDescriptionBytes)
		}
	}
}

func (c sessionConfig) capabilities() Capabilities {
	var result Capabilities
	_, result.Current.Model, result.ModelOptions = c.selection("model")
	_, result.Current.Effort, result.EffortOptions = c.selection("thought_level")
	_, result.Current.Mode, result.ModeOptions = c.selection("mode")
	result.Models = optionValues(result.ModelOptions)
	result.Efforts = optionValues(result.EffortOptions)
	result.Modes = optionValues(result.ModeOptions)
	return result
}

// Legacy adapters may confirm set_mode via a current_mode_update before
// returning an empty result. Never infer the reported mode from the request.
func (d *delegate) setOption(session, id, value string, cfg *sessionConfig) error {
	method := "session/set_config_option"
	params := map[string]string{"sessionId": session, "configId": id, "value": value}
	if id == "" {
		method = "session/set_mode"
		params = map[string]string{"sessionId": session, "modeId": value}
	}
	var reported string
	optionsUpdated := false
	data, err := d.callWithUpdates(method, params, func(raw json.RawMessage) {
		var p struct {
			SessionID string
			Update    struct {
				SessionUpdate, CurrentModeID string
				ConfigOptions                []sessionOption
			}
		}
		if json.Unmarshal(raw, &p) != nil || p.SessionID != session {
			return
		}
		switch p.Update.SessionUpdate {
		case "current_mode_update":
			reported = p.Update.CurrentModeID
		case "config_option_update":
			cfg.replaceOptions(p.Update.ConfigOptions)
			optionsUpdated = true
		}
	})
	if err != nil {
		return err
	}
	var result struct {
		sessionConfig
		CurrentModeID string
	}
	if json.Unmarshal(data, &result) != nil {
		return errors.New("invalid updated session configuration; task not sent")
	}
	// A config change replaces the entire select list. Legacy modes are
	// independent and can also change via notifications during that call.
	if result.ConfigOptions != nil || id != "" && !optionsUpdated {
		cfg.replaceOptions(result.ConfigOptions)
	}
	if result.Modes != nil {
		if result.Modes.AvailableModes == nil && cfg.Modes != nil {
			result.Modes.AvailableModes = cfg.Modes.AvailableModes
		}
		cfg.Modes = result.Modes
	} else if cfg.Modes != nil {
		if result.CurrentModeID != "" {
			reported = result.CurrentModeID
		}
		if id == "" || reported != "" {
			cfg.Modes.CurrentModeID = reported
		}
	}
	return nil
}

func (d *delegate) configure(session string, initial json.RawMessage, want SessionSettings) (Capabilities, error) {
	var cfg sessionConfig
	if json.Unmarshal(initial, &cfg) != nil {
		return Capabilities{}, errors.New("invalid session configuration")
	}
	cfg.replaceOptions(cfg.ConfigOptions)
	// Changing model can replace the mode and thinking level choices. Each
	// set returns the full new list. Check all requirements again at the end.
	requirements := []struct{ k, v string }{{"model", want.Model}, {"mode", want.Mode}, {"thought_level", want.Effort}}
	for _, q := range requirements {
		if q.v == "" {
			continue
		}
		id, current, values := cfg.get(q.k)
		legacyMode := q.k == "mode" && id == "" && !cfg.modernMode && cfg.Modes != nil
		if id == "" && !legacyMode {
			return cfg.capabilities(), fmt.Errorf("executor did not report %s; task not sent", q.k)
		}
		if current == q.v {
			continue
		}
		if !slices.Contains(values, q.v) {
			return cfg.capabilities(), fmt.Errorf("unsupported %s %q; task not sent", q.k, q.v)
		}
		if err := d.setOption(session, id, q.v, &cfg); err != nil {
			return cfg.capabilities(), err
		}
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

type optionDetail int

const (
	plainIDs optionDetail = iota
	valuesOnly
	withNames
	withDescriptions
)

func (r *Relay) sessionOptions() map[string]Capabilities {
	return boundedOptions(r.options)
}

// Bound snapshots and access responses without narrowing runtime validation.
// Remove descriptions first, then names, then redundant copies of the IDs.
func boundedOptions(options map[string]Capabilities) map[string]Capabilities {
	ids := slices.Sorted(maps.Keys(options))
	out := make(map[string]Capabilities, len(ids))
	for detail := withDescriptions; detail >= plainIDs; detail-- {
		clear(out)
		size := 2 // braces
		for _, id := range ids {
			v := options[id]
			if detail < withDescriptions {
				v.ModelOptions = compactOptions(v.ModelOptions, detail)
				v.EffortOptions = compactOptions(v.EffortOptions, detail)
				v.ModeOptions = compactOptions(v.ModeOptions, detail)
			}
			key, _ := json.Marshal(id)
			data, _ := json.Marshal(v)
			n := len(key) + 1 + len(data)
			if len(out) > 0 {
				n++ // comma
			}
			if size+n > sessionOptionsBudget {
				if detail > plainIDs {
					break
				}
				// Even the plain ID lists can exceed the budget. Omit whole
				// routes in stable order rather than advertising partial lists.
				continue
			}
			out[id] = v
			size += n
		}
		if len(out) == len(ids) {
			break
		}
	}
	return out
}

func compactOptions(options []SelectOption, detail optionDetail) []SelectOption {
	if detail == plainIDs {
		return nil
	}
	out := slices.Clone(options)
	for i := range out {
		out[i].Description = ""
		if detail == valuesOnly {
			out[i].Name = ""
		}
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
	opts.RequestedModel = model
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
