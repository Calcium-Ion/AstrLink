package acprelay

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/MoeForge/moego/ojson"
)

// Dim snapshots providers/set at model selection. Keep this ACP exchange
// inside the child side of the relay, including when running on a worker.
// Only the stream loop reads or writes this state.
type dimClient struct {
	gateway, home, root, path string
	next                      *callTag
	ctx                       context.Context
	out                       *json.Encoder
	agent                     <-chan frame
	deliver                   func(frame) error
	pending                   map[string]message
	sessions                  map[string]dimSession
	late                      map[string]bool
	exchanging                bool
	err                       error
}

type dimSession struct {
	model, effort string
	tagged        bool
}

func (h *clientHook) bindDim(ctx context.Context, stdin io.Writer, agent <-chan frame, deliver func(frame) error) func(frame) error {
	if h == nil || h.dim == nil {
		return deliver
	}
	d := h.dim
	d.ctx, d.out, d.agent, d.deliver = ctx, json.NewEncoder(stdin), agent, deliver
	d.pending = make(map[string]message)
	d.sessions = make(map[string]dimSession)
	d.late = make(map[string]bool)
	return d.received
}

func (h *clientHook) beforeSend(m message) error {
	if h == nil || h.dim == nil {
		return nil
	}
	d := h.dim
	switch m.Method {
	case "initialize", "session/new", "session/load", "session/resume", "session/fork", "session/set_config_option":
		if len(m.ID) > 0 && len(m.ID) <= 512 && len(m.Params) <= 64<<10 && len(d.pending) < 512 && (m.Method == "initialize" || d.path != "") {
			if m.Method == "session/fork" && d.path != "" {
				d.beforeFork(ojson.GetBytes(m.Params, "sessionId").Str)
			}
			d.pending[string(m.ID)] = m
		}
	case "providers/set", "providers/disable":
		// The editor owns any explicit overrides. Its auth is opaque to us.
		d.path = ""
	case "session/prompt":
		tag := d.next
		d.next = nil
		session := ojson.GetBytes(m.Params, "sessionId").Str
		if tag != nil && d.path != "" && d.sessions[session].model != "" {
			d.prepare(session, tag)
		}
	}
	return d.err
}

func (d *dimClient) initialized(raw json.RawMessage) {
	var init struct {
		AgentInfo         struct{ Name, Version string }
		AgentCapabilities struct{ Providers *struct{} }
	}
	d.path = ""
	if json.Unmarshal(raw, &init) == nil && init.AgentInfo.Name == "dimcode" && init.AgentCapabilities.Providers != nil {
		d.path = d.databasePath(init.AgentInfo.Version)
	}
}

func (d *dimClient) remember(session string, raw json.RawMessage) {
	if session == "" {
		return
	}
	var cfg sessionConfig
	previous := d.sessions[session]
	delete(d.sessions, session)
	if json.Unmarshal(raw, &cfg) != nil || len(d.sessions) >= 512 {
		return
	}
	id, model, choices := cfg.get("model")
	if id != "model" || !slices.Contains(choices, model) {
		return
	}
	_, effort, _ := cfg.get("thought_level")
	d.sessions[session] = dimSession{model: model, effort: effort, tagged: previous.tagged && previous.model == model}
}

func dimError(f frame) string {
	if f.m.Error == nil {
		return ""
	}
	return ojson.GetBytes(f.raw, "error.data.nativeAppError").Str
}

func (d *dimClient) received(f frame) error {
	id := string(f.m.ID)
	if f.m.Method == "session/update" && ojson.GetBytes(f.m.Params, "update.sessionUpdate").Str == "config_option_update" {
		session := ojson.GetBytes(f.m.Params, "sessionId").Str
		d.remember(session, []byte(ojson.GetBytes(f.m.Params, "update").Raw))
	}
	if f.m.Method != "" || id == "" {
		return d.deliver(f)
	}
	if d.late[id] {
		delete(d.late, id)
		return nil
	}
	req, ok := d.pending[id]
	if !ok {
		return d.deliver(f)
	}
	delete(d.pending, id)
	session := ojson.GetBytes(req.Params, "sessionId").Str
	switch {
	case req.Method == "initialize":
		d.initialized(f.m.Result)
	case d.path == "":
	case f.m.Error == nil:
		if created := ojson.GetBytes(f.m.Result, "sessionId").Str; created != "" {
			session = created
		}
		d.remember(session, f.m.Result)
	case !d.exchanging && (req.Method == "session/resume" || req.Method == "session/load") && dimError(f) == "provider_route_unavailable":
		// A connection-scoped binding expires on disconnect. Dim allows
		// re-selecting the previous model before attaching in this case.
		// Retry only setup, at most once, retaining the editor's request ID.
		if d.recoverSession(session) {
			d.pending[id] = message{Params: req.Params}
			return d.out.Encode(req)
		}
	}
	return d.deliver(f)
}

// Only consume our own random RPC IDs. Progress, permissions and unrelated
// responses continue down their normal path during the short control exchange.
func (d *dimClient) call(ctx context.Context, method string, params any) frame {
	if ctx.Err() != nil || d.err != nil {
		return frame{}
	}
	id := strconv.Quote(newID())
	raw, err := json.Marshal(params)
	if err != nil {
		return frame{}
	}
	d.err = d.out.Encode(message{Version: "2.0", ID: json.RawMessage(id), Method: method, Params: raw})
	d.exchanging = true
	defer func() { d.exchanging = false }()
	for d.err == nil {
		select {
		case <-ctx.Done():
			d.late[id] = true
			d.path = ""
			return frame{}
		case f, ok := <-d.agent:
			if !ok || f.err != nil {
				d.err = io.EOF
				return frame{}
			}
			if f.m.Method == "" && string(f.m.ID) == id {
				return f
			}
			d.err = d.received(f)
		}
	}
	return frame{}
}

func (d *dimClient) current(ctx context.Context, session string, recoverExpired bool) (dimRoute, string) {
	f := d.call(ctx, "providers/list", struct{}{})
	var list struct{ Providers []dimProvider }
	if json.Unmarshal(f.m.Result, &list) != nil {
		return dimRoute{}, ""
	}
	return d.route(ctx, session, list.Providers, recoverExpired)
}

func (d *dimClient) selectOption(ctx context.Context, session, key, value string) frame {
	params := map[string]string{"sessionId": session, "configId": key, "value": value}
	for attempt := 1; ; attempt++ {
		f := d.call(ctx, "session/set_config_option", params)
		// A completed prompt can briefly hold the model route while Dim
		// commits it. Retry only this explicit conflict, never a prompt.
		if dimError(f) != "provider_route_conflict" || attempt >= 8 {
			return f
		}
		select {
		case <-ctx.Done():
			return frame{}
		case <-time.After(time.Duration(attempt) * 10 * time.Millisecond):
		}
	}
}

func (d *dimClient) recoverSession(session string) bool {
	ctx, cancel := context.WithTimeout(d.ctx, 2*time.Second)
	defer cancel()
	_, model := d.current(ctx, session, true)
	return model != "" && len(d.selectOption(ctx, session, "model", model).m.Result) > 0
}

func (d *dimClient) prepare(session string, tag *callTag) {
	ctx, cancel := context.WithTimeout(d.ctx, 2*time.Second)
	defer cancel()
	route, model := d.current(ctx, session, false)
	original := d.sessions[session]
	if model == "" || model != original.model {
		return
	}
	plain := route
	route.Headers = maps.Clone(plain.Headers)
	maps.Copy(route.Headers, tag.headers())
	set := d.call(ctx, "providers/set", route)
	if set.m.Error != nil {
		return
	}
	if len(set.m.Result) > 0 {
		d.adopt(ctx, session, original, true)
	}
	// Existing sessions have independent snapshots. New sessions opened
	// on this same connection must not inherit another prompt's ID. Send
	// the reset even if the first reply or model selection timed out.
	reset, stop := context.WithTimeout(d.ctx, time.Second)
	defer stop()
	if len(d.call(reset, "providers/set", plain).m.Result) == 0 {
		d.path = ""
	}
}

// Forking checks the source snapshot against the connection default, down
// to the individual headers. Re-adopt that default before the fork.
func (d *dimClient) beforeFork(session string) {
	original := d.sessions[session]
	if !original.tagged {
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, 2*time.Second)
	defer cancel()
	d.adopt(ctx, session, original, false)
}

func (d *dimClient) adopt(ctx context.Context, session string, original dimSession, tagged bool) {
	selected := d.selectOption(ctx, session, "model", original.model)
	if len(selected.m.Result) == 0 {
		return
	}
	d.remember(session, selected.m.Result)
	now := d.sessions[session]
	if now.model != original.model {
		return
	}
	now.tagged = tagged
	d.sessions[session] = now
	if original.effort != "" && now.effort != original.effort {
		f := d.selectOption(ctx, session, "effort", original.effort)
		if len(f.m.Result) > 0 {
			d.remember(session, f.m.Result)
		}
	}
}
