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
	maxCachedModels        = 8
	maxSessionProbes       = 4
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

type modeSource uint8

const (
	legacyMode modeSource = iota
	effortAlias
	selectMode
)

type sessionConfig struct {
	ConfigOptions []sessionOption
	Modes         *sessionModes
	mode          modeSource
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

// A mode select stays authoritative even if a subsequent update removes it.
// pi-acp also publishes its thought_level select as legacy modes. Remember
// that alias across model changes, which may replace only configOptions.
func (c *sessionConfig) classifyMode() {
	if c.mode == selectMode || slices.ContainsFunc(c.ConfigOptions, func(o sessionOption) bool { return o.matches("mode") }) {
		c.mode = selectMode
	} else if c.modesMirrorEffort() {
		c.mode = effortAlias
	}
}

// Check the whole selector, not a list of known levels or a shared ID.
func (c sessionConfig) modesMirrorEffort() bool {
	if c.mode == effortAlias {
		return true
	}
	if c.Modes == nil || len(c.Modes.AvailableModes) == 0 {
		return false
	}
	_, current, efforts := c.selection("thought_level")
	if current == "" || current != c.Modes.CurrentModeID || len(efforts) != len(c.Modes.AvailableModes) {
		return false
	}
	byID := make(map[string]SelectOption, len(efforts))
	for _, effort := range efforts {
		byID[effort.Value] = effort
	}
	for _, m := range c.Modes.AvailableModes {
		effort, ok := byID[m.ID]
		if !ok || effort.Name != optionText(m.Name, optionNameBytes) || effort.Description != optionText(m.Description, optionDescriptionBytes) {
			return false
		}
		delete(byID, m.ID)
	}
	return true
}

func (c sessionConfig) selection(category string) (string, string, []SelectOption) {
	// The legacy list cannot supply labels for an independent mode select
	// either, even if some of their IDs coincide.
	if category == "mode" && c.modesMirrorEffort() {
		c.Modes = nil
	}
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
	if category == "mode" && c.mode == legacyMode && c.Modes != nil && validSetting(c.Modes.CurrentModeID) {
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

// A model change can replace the other choices. Advance one confirmed
// setting at a time, so a native connection can continue to service unrelated
// ACP requests while a set_config_option or set_mode call is in flight.
type sessionConfiguration struct {
	session        string
	want           SessionSettings
	cfg            sessionConfig
	step           int
	legacy         bool
	reportedMode   string
	optionsUpdated bool
}

func newConfiguration(session string, initial json.RawMessage, want SessionSettings) (*sessionConfiguration, error) {
	c := &sessionConfiguration{session: session, want: want}
	if json.Unmarshal(initial, &c.cfg) != nil {
		return nil, errors.New("invalid session configuration")
	}
	c.cfg.classifyMode()
	return c, nil
}

func (c *sessionConfiguration) next() (string, map[string]string, error) {
	requirements := [...]struct{ k, v string }{{"model", c.want.Model}, {"mode", c.want.Mode}, {"thought_level", c.want.Effort}}
	if c.step > 0 {
		q := requirements[c.step-1]
		if _, actual, _ := c.cfg.get(q.k); actual != q.v {
			return "", nil, fmt.Errorf("%s requested %q, reported %q; task not sent", q.k, q.v, actual)
		}
	}
	for c.step < len(requirements) {
		q := requirements[c.step]
		c.step++
		if q.v == "" {
			continue
		}
		id, current, values := c.cfg.get(q.k)
		c.legacy = q.k == "mode" && id == "" && c.cfg.mode == legacyMode && c.cfg.Modes != nil
		if id == "" && !c.legacy {
			return "", nil, fmt.Errorf("executor did not report %s; task not sent", q.k)
		}
		if current == q.v {
			continue
		}
		if !slices.Contains(values, q.v) {
			return "", nil, fmt.Errorf("unsupported %s %q; task not sent", q.k, q.v)
		}
		c.reportedMode, c.optionsUpdated = "", false
		if c.legacy {
			return "session/set_mode", map[string]string{"sessionId": c.session, "modeId": q.v}, nil
		}
		return "session/set_config_option", map[string]string{"sessionId": c.session, "configId": id, "value": q.v}, nil
	}
	for _, q := range requirements {
		if _, actual, _ := c.cfg.get(q.k); q.v != "" && q.v != actual {
			return "", nil, fmt.Errorf("%s changed during configuration; task not sent", q.k)
		}
	}
	return "", nil, nil
}

// Legacy adapters may confirm set_mode via a current_mode_update before
// returning an empty result. Never infer the reported mode from the request.
func (c *sessionConfiguration) observe(raw json.RawMessage) {
	var p struct {
		SessionID string
		Update    struct {
			SessionUpdate, CurrentModeID string
			ConfigOptions                []sessionOption
		}
	}
	if json.Unmarshal(raw, &p) != nil || p.SessionID != c.session {
		return
	}
	switch p.Update.SessionUpdate {
	case "current_mode_update":
		c.reportedMode = p.Update.CurrentModeID
	case "config_option_update":
		c.cfg.ConfigOptions = p.Update.ConfigOptions
		c.cfg.classifyMode()
		c.optionsUpdated = true
	}
}

func (c *sessionConfiguration) apply(data json.RawMessage) error {
	var result struct {
		sessionConfig
		CurrentModeID string
	}
	if json.Unmarshal(data, &result) != nil {
		return errors.New("invalid updated session configuration; task not sent")
	}
	// A config change replaces the entire select list. Legacy modes are
	// independent and can also change via notifications during that call.
	cfg := &c.cfg
	if result.ConfigOptions != nil || !c.legacy && !c.optionsUpdated {
		cfg.ConfigOptions = result.ConfigOptions
	}
	if result.Modes != nil {
		if result.Modes.AvailableModes == nil && cfg.Modes != nil {
			result.Modes.AvailableModes = cfg.Modes.AvailableModes
		} else if cfg.mode == effortAlias {
			cfg.mode = legacyMode
		}
		cfg.Modes = result.Modes
	} else if cfg.Modes != nil {
		if result.CurrentModeID != "" {
			c.reportedMode = result.CurrentModeID
		}
		if c.legacy || c.reportedMode != "" {
			cfg.Modes.CurrentModeID = c.reportedMode
		}
	}
	cfg.classifyMode()
	return nil
}

func (d *delegate) configure(session string, initial json.RawMessage, want SessionSettings) (Capabilities, error) {
	c, err := newConfiguration(session, initial, want)
	if err != nil {
		return Capabilities{}, err
	}
	for {
		method, params, err := c.next()
		if err != nil || method == "" {
			return c.cfg.capabilities(), err
		}
		data, err := d.callWithUpdates(method, params, c.observe)
		if err == nil {
			err = c.apply(data)
		}
		if err != nil {
			return c.cfg.capabilities(), err
		}
	}
}

// Session probes use a temporary workspace and never send a prompt.
// The ordinary handshake remains initialize-only.
func (r *Relay) sessionProbe(parent context.Context, route Route, model string) (Capabilities, error) {
	var empty Capabilities
	ctx, cancel := context.WithTimeout(parent, adapterStartupTimeout)
	defer cancel()
	launch, err := r.prepare(ctx, route)
	if err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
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

type routeOptionCache struct {
	revision string
	entries  []Capabilities // oldest first, keyed by RequestedModel
}

func (c *routeOptionCache) lookup(revision, model string) (Capabilities, bool) {
	if c == nil || c.revision != revision {
		return Capabilities{}, false
	}
	var fallback Capabilities
	for _, opts := range c.entries {
		if opts.RequestedModel == model {
			return opts, true
		}
		// An explicit selection may reuse the reported default, but never
		// infer the default from a probe that selected a specific model.
		if opts.RequestedModel == "" && opts.Current.Model == model {
			fallback = opts
		}
	}
	return fallback, fallback.Current.Model != ""
}

func (r *Relay) cacheOptions(route Route, opts Capabilities) {
	if r.options == nil {
		r.options = map[string]Capabilities{}
	}
	r.options[route.ID] = opts
	if r.optionCache == nil {
		r.optionCache = map[string]*routeOptionCache{}
	}
	c := r.optionCache[route.ID]
	if c == nil || c.revision != route.Revision {
		c = &routeOptionCache{revision: route.Revision}
		r.optionCache[route.ID] = c
	}
	c.entries = slices.DeleteFunc(c.entries, func(old Capabilities) bool {
		return old.RequestedModel == opts.RequestedModel
	})
	if len(c.entries) == maxCachedModels {
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, opts)
}

type activeProbe struct {
	ctx         context.Context
	cancel      context.CancelFunc
	model       string
	optionProbe bool // only operator probes may preempt one another
}

// Called with r.mu held. A nil reservation without an error means the
// operator's request was satisfied by the cache or a matching active probe.
func (r *Relay) reserveProbe(id, model string, optionProbe, force bool) (Route, *activeProbe, error) {
	route, ok := r.routes[id]
	if r.ctx.Err() != nil || !ok || !route.Enabled || !validSetting(model) {
		return Route{}, nil, errors.New("session probing requires an enabled executor and valid model")
	}
	prev := r.probing[id]
	if p := r.probes[id]; p != nil && (p.State == "checking" || p.State == "preparing") {
		return Route{}, nil, errors.New("a handshake is already in progress")
	}
	if prev != nil {
		if !optionProbe || !prev.optionProbe {
			return Route{}, nil, errors.New("a probe is already running or probe capacity reached")
		}
		if !force && prev.model == model {
			return route, nil, nil
		}
		prev.cancel()
		delete(r.probing, id)
	}
	if optionProbe && r.optionProbes == nil {
		r.optionProbes = map[string]*Probe{}
	}
	if optionProbe && !force {
		if opts, ok := r.optionCache[id].lookup(route.Revision, model); ok {
			r.options[id] = opts
			r.optionProbes[id] = &Probe{State: "ok", Model: model}
			return route, nil, nil
		}
	}
	if prev == nil && len(r.probing) >= maxSessionProbes {
		return Route{}, nil, errors.New("a probe is already running or probe capacity reached")
	}
	if r.probing == nil {
		r.probing = map[string]*activeProbe{}
	}
	if r.probeSlots == nil {
		r.probeSlots = make(chan struct{}, maxSessionProbes)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	active := &activeProbe{ctx: ctx, cancel: cancel, model: model, optionProbe: optionProbe}
	r.probing[id] = active
	return route, active, nil
}

// A superseded probe holds its worker slot until its subprocess exits,
// even though the replacement already owns the route reservation.
func (r *Relay) runSessionProbe(route Route, active *activeProbe) (Capabilities, error) {
	select {
	case r.probeSlots <- struct{}{}:
		defer func() { <-r.probeSlots }()
	case <-active.ctx.Done():
		return Capabilities{}, active.ctx.Err()
	}
	// Both cases can be ready when a queued probe is superseded.
	if err := active.ctx.Err(); err != nil {
		return Capabilities{}, err
	}
	return r.sessionProbe(active.ctx, route, active.model)
}

func (r *Relay) finishProbe(route Route, active *activeProbe, checking *Probe) (Capabilities, error) {
	defer active.cancel()
	opts, err := r.runSessionProbe(route, active)
	opts.RequestedModel = active.model
	r.mu.Lock()
	defer r.mu.Unlock()
	id := route.ID
	current := r.probing[id] == active
	if current {
		delete(r.probing, id)
	}
	if r.routes[id].Revision != route.Revision {
		return Capabilities{}, errors.New("route changed during probe")
	}
	if !current || checking != nil && r.optionProbes[id] != checking {
		return Capabilities{}, context.Canceled
	}
	if checking != nil {
		result := &Probe{State: "ok", Model: active.model}
		if err != nil {
			result.State = "failed"
			result.Detail = short(err.Error(), 384)
		}
		r.optionProbes[id] = result
	}
	if err == nil {
		r.cacheOptions(route, opts)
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
	route, active, err := r.reserveProbe(q.ID, q.field("model"), false, false)
	r.mu.Unlock()
	if err != nil {
		return Capabilities{}, err
	}
	return r.finishProbe(route, active, nil)
}

func (r *Relay) probeOptions(id, model string, force bool) error {
	route, active, err := r.reserveProbe(id, model, true, force)
	if err != nil || active == nil {
		return err
	}
	checking := &Probe{State: "checking", Model: model}
	r.optionProbes[id] = checking
	r.wg.Go(func() {
		_, _ = r.finishProbe(route, active, checking)
	})
	return nil
}
