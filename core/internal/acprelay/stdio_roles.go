package acprelay

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/MoeForge/moego/ojson"

	"github.com/QuantumNous/astrlink/core/internal/jsonedit"
)

// Native sessions are always opened by ID. Selection, tuning and approval
// overrides belong to delegated tasks, never to a client opening a stream.
func (r *Relay) bindStdioRole(h *hello) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := h.Role
	if h.Mode != "stdio" || q == nil || h.Agent != "" || h.Session != "" || h.Task != "" || h.Project != "" || h.Approval != "" ||
		*q != (RoleRequest{ID: q.ID}) || !routeID.MatchString(q.ID) || r.roles[q.ID].IsGroup() {
		return errors.New("stdio --role requires a single local role ID without overrides")
	}
	return r.bindRole(h)
}

// The stream loop owns these maps. Keep full configuration lists only for
// setups in progress, not for the lifetime of every session on this process.
type stdioRoles struct {
	ready   map[string]*stdioRole
	pending map[string]*roleSetup // private configuration RPC ID -> held client reply
	changes map[string]string     // client setting request ID -> session
}

type stdioRole struct {
	run          RoleRun
	instructions string
	pinned       map[string]string
	mode         modeSource
}

type roleSetup struct {
	*sessionConfiguration
	role    *stdioRole
	reply   frame
	options []byte
}

func newStdioRoles() *stdioRoles {
	return &stdioRoles{ready: make(map[string]*stdioRole), pending: make(map[string]*roleSetup), changes: make(map[string]string)}
}

func roleFailure(id json.RawMessage, err error) message {
	return message{Version: "2.0", ID: id, Error: &rpcError{-32000, short(err.Error(), 512)}}
}

func (s *stdioRoles) beforeClient(c *connection, f *frame) error {
	m := f.m
	id := string(m.ID)
	switch m.Method {
	case "session/new", "session/load", "session/resume", "session/fork":
		if id == "" || len(id) > 512 || len(c.setups) >= 512 {
			return errors.New("invalid or too many pending role sessions")
		}
		if m.Method == "session/load" || m.Method == "session/resume" {
			delete(s.ready, ojson.GetBytes(m.Params, "sessionId").Str)
		}
	case "session/close":
		delete(s.ready, ojson.GetBytes(m.Params, "sessionId").Str)
	case "session/prompt":
		// Decode the session ID the same way as fromClient, including
		// rejecting ambiguous fields before recording the role receipt.
		var p struct{ SessionID string }
		if json.Unmarshal(m.Params, &p) != nil || p.SessionID != ojson.GetBytes(m.Params, "sessionId").Str {
			return errors.New("invalid role session ID")
		}
		role := s.ready[p.SessionID]
		if role == nil || id == "" || c.prompts[id] != nil || len(c.prompts) >= 64 {
			return errors.New("role session is not ready for this prompt")
		}
		c.relay.mu.Lock()
		v := c.relay.roles[role.run.ID]
		c.relay.mu.Unlock()
		if !v.Enabled || v.Executor != c.hello.Agent {
			return errors.New("role disabled, removed or moved to another executor; reconnect")
		}
		for _, changing := range s.changes {
			if changing == p.SessionID {
				return errors.New("session settings are still changing")
			}
		}
		if !role.matches() {
			return errors.New("session settings no longer match the role; reopen the session")
		}
		if role.instructions != "" {
			// Change only the outgoing prompt. The original message is used
			// for call history, attachments and local client hooks.
			body, err := jsonedit.Insert(f.raw, "params.prompt", 0, textBlock{"text", role.instructions + "\n\n"})
			if err != nil || len(body) > frameLimit {
				return errors.New("invalid or oversized role prompt")
			}
			f.raw = body
		}
	case "session/set_model", "session/set_mode", "session/set_config_option":
		session := ojson.GetBytes(m.Params, "sessionId").Str
		role := s.ready[session]
		if role == nil || id == "" || len(s.changes) >= 512 {
			return errors.New("role session is not ready for configuration")
		}
		want, value := role.run.Requested.Mode, ojson.GetBytes(m.Params, "modeId").Str
		switch m.Method {
		case "session/set_mode":
			if role.mode == effortAlias {
				want = role.run.Requested.Effort
			}
		case "session/set_model":
			want, value = role.run.Requested.Model, ojson.GetBytes(m.Params, "modelId").Str
		case "session/set_config_option":
			want, value = role.pinned[ojson.GetBytes(m.Params, "configId").Str], ojson.GetBytes(m.Params, "value").Str
		}
		if want != "" && want != value {
			return errors.New("this setting is managed by the selected role")
		}
		s.changes[id] = session
	}
	return nil
}

func (r *stdioRole) matches() bool {
	want, got := r.run.Requested, r.run.Reported
	return (want.Model == "" || want.Model == got.Model) && (want.Mode == "" || want.Mode == got.Mode) && (want.Effort == "" || want.Effort == got.Effort)
}

func (r *stdioRole) settings(cfg sessionConfig) {
	// A legacy mode can be reported separately from the select list.
	previous := r.run.Reported.Mode
	if r.mode == selectMode || r.mode == effortAlias && (cfg.Modes == nil || cfg.Modes.AvailableModes == nil) {
		cfg.mode = r.mode
	}
	cfg.classifyMode()
	r.mode = cfg.mode
	r.pinned = make(map[string]string, 3)
	want := r.run.Requested
	for _, o := range cfg.ConfigOptions {
		switch {
		case o.matches("model") && want.Model != "":
			r.pinned[o.ID] = want.Model
		case o.matches("mode"):
			r.pinned[o.ID] = want.Mode
		case o.matches("thought_level") && want.Effort != "":
			r.pinned[o.ID] = want.Effort
		}
	}
	r.run.Reported = cfg.capabilities().Current
	if r.mode == legacyMode && cfg.Modes == nil {
		r.run.Reported.Mode = previous
	}
}

// An inherited setting can change the options for a role-owned setting.
// Keep the receipt current and refuse a later prompt on unexpected drift.
func (r *stdioRole) changed(raw json.RawMessage) {
	var update struct {
		sessionConfig
		CurrentModeID string
	}
	if json.Unmarshal(raw, &update) != nil {
		return
	}
	if update.ConfigOptions != nil {
		r.settings(update.sessionConfig)
	}
	if update.Modes != nil {
		update.CurrentModeID = update.Modes.CurrentModeID
	}
	if r.mode == legacyMode && (update.Modes != nil || update.CurrentModeID != "") {
		r.run.Reported.Mode = update.CurrentModeID
	} else if r.mode == effortAlias && update.ConfigOptions == nil && update.CurrentModeID != "" && update.CurrentModeID != r.run.Requested.Effort {
		// A legacy update can signal drift, but only the thought_level
		// select can confirm a pinned value after it went missing.
		r.run.Reported.Effort = update.CurrentModeID
	}
}

func (s *stdioRoles) receive(c *connection, stdin io.Writer, f *frame) (bool, error) {
	m := f.m
	id := string(m.ID)
	if m.Method == "session/update" {
		update := ojson.GetBytes(m.Params, "update")
		switch update.Get("sessionUpdate").Str {
		case "config_option_update", "current_mode_update":
			session := ojson.GetBytes(m.Params, "sessionId").Str
			for _, p := range s.pending {
				if p.session == session {
					p.observe(m.Params)
					p.rememberOptions([]byte(update.Raw))
				}
			}
			if role := s.ready[session]; role != nil {
				role.changed([]byte(update.Raw))
			}
		}
	}
	if m.Method != "" || id == "" {
		return false, nil
	}
	if session, ok := s.changes[id]; ok {
		delete(s.changes, id)
		if role := s.ready[session]; role != nil && m.Error == nil {
			role.changed(m.Result)
		}
		return false, nil
	}
	var err error
	p := s.pending[id]
	if p != nil {
		delete(s.pending, id)
		*f = p.reply
		if m.Error != nil {
			err = agentError(m.Error.Message)
		} else {
			err = p.apply(m.Result)
			p.rememberOptions(m.Result)
		}
	} else if setup, ok := c.setups[id]; ok && m.Error == nil {
		p, err = s.begin(c, *f, setup)
	} else {
		return false, nil
	}
	if err == nil {
		var method string
		var params map[string]string
		method, params, err = p.next()
		if err == nil && method != "" {
			// Use a private JSON-RPC ID, leaving callbacks, updates and
			// other sessions on the normal bidirectional delivery path.
			key := strconv.Quote(newID())
			raw, _ := json.Marshal(params)
			req := message{Version: "2.0", ID: json.RawMessage(key), Method: method, Params: raw}
			if err := c.hook.beforeSend(req); err != nil {
				return true, err
			}
			s.pending[key] = p
			return true, json.NewEncoder(stdin).Encode(req)
		}
		if err == nil {
			err = p.finish(f)
		}
	}
	if err != nil {
		f.m = roleFailure(f.m.ID, err)
		f.raw, _ = json.Marshal(f.m)
		f.raw = append(f.raw, '\n')
	} else {
		s.ready[p.session] = p.role
	}
	return false, nil
}

func (s *stdioRoles) begin(c *connection, f frame, setup sessionSetup) (*roleSetup, error) {
	session := ojson.GetBytes(f.m.Result, "sessionId").Str
	if session == "" {
		session = setup.session
	}
	if session == "" || len(session) > 512 || len(s.pending) >= 8 || len(s.ready) >= 512 {
		return nil, errors.New("invalid or too many role sessions")
	}
	for _, other := range s.pending {
		if other.session == session {
			return nil, errors.New("role session already being configured")
		}
	}
	delete(s.ready, session)
	// A client may keep the same process across many sessions. Re-read
	// the role for each setup, but never switch that process's executor.
	h := hello{Mode: "stdio", Directory: c.hello.Directory, Role: &RoleRequest{ID: c.hello.bound.ID}}
	if err := c.relay.bindStdioRole(&h); err != nil {
		return nil, err
	}
	if h.Agent != c.hello.Agent || h.boundRoute != c.hello.boundRoute {
		return nil, errors.New("role executor changed; reconnect")
	}
	cfg, err := newConfiguration(session, f.m.Result, h.bound.Requested)
	if err != nil {
		return nil, err
	}
	return &roleSetup{sessionConfiguration: cfg, reply: f, role: &stdioRole{run: *h.bound, instructions: h.instructions}}, nil
}

func (p *roleSetup) rememberOptions(raw []byte) {
	if options := ojson.GetBytes(raw, "configOptions"); options.IsArray() {
		p.options = []byte(options.Raw)
	}
}

// Retain the agent's labels, extensions, IDs and original response envelope.
func (p *roleSetup) finish(f *frame) error {
	p.role.settings(p.cfg)
	p.role.run.State = "verified"
	var err error
	if p.options != nil {
		f.raw, err = jsonedit.SetRaw(f.raw, "result.configOptions", p.options)
	}
	modeID := p.role.run.Reported.Mode
	if p.role.mode == effortAlias {
		modeID = p.role.run.Reported.Effort
	}
	if err == nil && p.cfg.Modes != nil && modeID != "" {
		f.raw, err = jsonedit.Set(f.raw, "result.modes.currentModeId", modeID)
	}
	if err == nil && p.role.run.Reported.Model != "" && ojson.GetBytes(f.m.Result, "models.currentModelId").Exists() {
		f.raw, err = jsonedit.Set(f.raw, "result.models.currentModelId", p.role.run.Reported.Model)
	}
	if err != nil || len(f.raw) > frameLimit {
		return errors.New("invalid or oversized role session response")
	}
	return nil
}
