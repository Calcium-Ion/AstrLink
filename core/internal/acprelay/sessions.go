package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

func validIDs(values []string) bool {
	if len(values) == 0 || len(values) > 64 {
		return false
	}
	for i, id := range values {
		if !routeID.MatchString(id) || slices.Contains(values[:i], id) {
			return false
		}
	}
	return true
}

func (h *Hub) register(socket *socketStream, a Access, hash string) {
	in := bufio.NewReader(socket)
	var ad advertisement
	if readJSON(in, &ad, 16384) != nil || !validIDs(ad.Projects) || !validIDs(ad.Agents) {
		return
	}
	ctx, cancel := context.WithCancel(h.relay.ctx)
	defer cancel()
	link := &workerLink{ad, ctx, cancel, make(chan job)}
	h.mu.Lock()
	if h.keys[hash] != a || h.online[a.Name] != nil {
		h.mu.Unlock()
		_ = json.NewEncoder(socket).Encode(reply{Error: "worker already connected or revoked"})
		return
	}
	h.online[a.Name] = link
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.online[a.Name] == link {
			delete(h.online, a.Name)
		}
		h.mu.Unlock()
	}()
	if json.NewEncoder(socket).Encode(reply{}) != nil {
		return
	}
	_ = socket.SetDeadline(time.Time{})
	go func() { _, _ = in.ReadByte(); cancel() }()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-link.jobs:
			if json.NewEncoder(socket).Encode(j) != nil {
				return
			}
		}
	}
}

// A dedicated socket per call preserves ACP backpressure. Only the worker
// that received the single-use offer can claim this stream.
func (h *Hub) match(socket *socketStream, a Access, hash string) bool {
	var ticket jobTicket
	if readJSON(bufio.NewReader(socket), &ticket, 512) != nil {
		return false
	}
	h.mu.Lock()
	p, ok := h.pending[ticket.ID]
	if !ok || h.keys[hash] != a || h.online[a.Name] != p.link {
		h.mu.Unlock()
		return false
	}
	delete(h.pending, ticket.ID)
	h.mu.Unlock()
	_ = socket.SetDeadline(time.Time{})
	if ticket.Rejected {
		close(p.result)
		return false
	}
	socket.tagged = ticket.Tagged
	select {
	case p.result <- socket:
		return true
	case <-p.ctx.Done():
		return false
	}
}

type sessionKey struct{ grant, id string }
type remoteSession struct {
	perPrompt   bool
	hub         *Hub
	grant       Access
	initID      string
	initialized bool
}

func (h *Hub) serveClient(socket *socketStream, a Access, hash string) {
	in := bufio.NewReader(socket)
	out := json.NewEncoder(socket)
	fail := func(msg string) { _ = out.Encode(reply{Error: msg}) }
	var req hello
	if readJSON(in, &req, helloLimit) != nil {
		return
	}
	h.mu.Lock()
	link := h.online[a.Worker]
	valid := h.keys[hash] == a
	h.mu.Unlock()
	if !valid {
		return
	}
	req.Token = ""
	if req.Role != nil || req.Config != nil {
		fail("role and configuration operations require a local desktop instance")
		return
	}
	if taskCommand(req.Mode) {
		h.relay.handleTask(socket, req, a.ID)
		return
	}
	async := req.Mode == "start"
	if async {
		req.Mode = "run"
	}
	target := a.Worker + "/" + a.Agent
	online := link != nil && slices.Contains(link.Projects, a.Project) && slices.Contains(link.Agents, a.Agent)
	if req.Mode == "list" {
		_ = out.Encode(reply{Agents: []Destination{{ID: target, Name: clientcatalog.Name(a.Agent), Enabled: true, Available: online, Project: a.Project, Mode: a.Mode, CallerReview: a.Review}}})
		return
	}
	if req.Mode == "permit" && a.Review {
		if err := h.relay.permitFor(req.Ticket, req.Decision, a.ID); err != nil {
			fail(err.Error())
		} else {
			_ = out.Encode(reply{})
		}
		return
	}
	if req.Mode == "run" && req.Approval == "manual" {
		req.Approval = ""
	}
	if req.Mode != a.Mode || req.Project != a.Project || req.Agent != target || (req.Approval != "" && (req.Approval != "caller" || !a.Review)) {
		fail("credential does not allow this project, agent or review mode")
		return
	}
	if !online {
		fail("worker or route offline")
		return
	}
	if req.Client == "" {
		req.Client = "CLI"
	}
	if async {
		activity := newTurn(req.Client, a.Agent, clientcatalog.Name(a.Agent), a.Project, req.Task)
		activity.Worker, activity.Device = a.Worker, a.Name
		h.relay.startTask(socket, req, a.ID, activity, func(ctx context.Context, conn net.Conn, task *asyncTask) {
			h.runRemote(ctx, conn, bufio.NewReader(conn), req, a, hash, link, task)
		})
		return
	}
	h.runRemote(link.ctx, socket, in, req, a, hash, link, nil)
}

func (h *Hub) runRemote(parent context.Context, socket net.Conn, in *bufio.Reader, req hello, a Access, hash string, link *workerLink, task *asyncTask) {
	fail := func(msg string) { _ = json.NewEncoder(socket).Encode(reply{Error: msg}) }
	session := &remoteSession{hub: h, grant: a}
	ctx, cancel := context.WithCancel(parent)
	stopLink := context.AfterFunc(link.ctx, cancel)
	defer stopLink()
	defer cancel()
	j := job{ID: newID(), Project: a.Project, Agent: a.Agent, Tag: launchTag(req.Mode, task)}
	wait, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	p := pendingJob{link, wait, make(chan *socketStream)}
	h.mu.Lock()
	workerCalls := 0
	for active := range h.active {
		if active.grant.Worker == a.Worker {
			workerCalls++
		}
	}
	if h.keys[hash] != a || workerCalls >= workerSlots || len(h.active) >= 32 || h.online[a.Worker] != link {
		h.mu.Unlock()
		fail("worker unavailable or at capacity")
		return
	}
	h.active[session] = cancel
	h.pending[j.ID] = p
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.active, session); delete(h.pending, j.ID); h.mu.Unlock() }()
	select {
	case link.jobs <- j:
	case <-wait.Done():
		fail("worker unavailable")
		return
	}
	var agent *socketStream
	select {
	case agent = <-p.result:
		if agent == nil {
			fail("worker could not start the agent; check the worker log")
			return
		}
	case <-wait.Done():
		fail("worker did not accept the call")
		return
	}
	defer agent.Close()
	stop()
	req.Token, req.Agent, req.Directory = "", a.Agent, a.Project
	c := &connection{async: task, relay: h.relay, hello: req, remote: session, name: clientcatalog.Name(a.Agent), cancel: cancel, actions: make(chan decision, 16), prompts: map[string]*turn{}, permissions: map[string]*pendingPermission{}, directories: map[string]string{}, setups: map[string]sessionSetup{}}
	if agent.tagged {
		c.tag = j.Tag
		session.perPrompt = j.Tag == nil
	}
	c.stream(ctx, in, socket, agent, agent, func() {})
}

func setupParams(raw json.RawMessage, dir string) json.RawMessage {
	var p struct {
		SessionID string   `json:"sessionId,omitempty"`
		Cwd       string   `json:"cwd"`
		Servers   []string `json:"mcpServers"`
	}
	var supplied struct{ SessionID string }
	_ = json.Unmarshal(raw, &supplied)
	p.SessionID = supplied.SessionID
	p.Cwd, p.Servers = dir, []string{}
	data, _ := json.Marshal(p)
	return data
}

// A session can only be reloaded with its originating grant. The index is
// bounded, memory-only and never authorizes a new call by itself.
func (s *remoteSession) remember(id string) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sessions) >= 1024 {
		var oldest sessionKey
		var first time.Time
		for k, at := range h.sessions {
			if first.IsZero() || at.Before(first) {
				first, oldest = at, k
			}
		}
		delete(h.sessions, oldest)
	}
	h.sessions[sessionKey{s.grant.ID, id}] = time.Now()
}

func validRPCID(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 512 {
		return false
	}
	if raw[0] == '"' {
		return true
	}
	_, err := strconv.ParseInt(string(raw), 10, 64)
	return err == nil
}

func (s *remoteSession) acceptClient(c *connection, m *message) bool {
	id := string(m.ID)
	if m.Method == "" {
		return c.hello.Mode == "stdio" && c.permissions[id] != nil && len(m.Params) == 0
	}
	if m.Error != nil || m.Result != nil {
		return false
	}
	if m.Method != "session/cancel" {
		if _, used := c.setups[id]; !validRPCID(m.ID) || used || c.prompts[id] != nil || id == s.initID {
			return false
		}
	}
	if m.Method == "initialize" {
		if s.initialized || s.initID != "" {
			return false
		}
		s.initID = id
		return true
	}
	var p struct {
		SessionID string          `json:"sessionId"`
		Prompt    json.RawMessage `json:"prompt,omitempty"`
	}
	if !s.initialized || json.Unmarshal(m.Params, &p) != nil || len(p.SessionID) > 512 {
		return false
	}
	switch m.Method {
	case "session/new", "session/load", "session/resume":
		if len(c.setups)+len(c.directories) >= 512 {
			return false
		}
		if m.Method == "session/new" {
			if p.SessionID != "" {
				return false
			}
		} else {
			s.hub.mu.Lock()
			_, ok := s.hub.sessions[sessionKey{s.grant.ID, p.SessionID}]
			s.hub.mu.Unlock()
			if !ok {
				return false
			}
		}
		// Keep only the authorized project alias in the hub.
		m.Params = setupParams(m.Params, s.grant.Project)
	case "session/prompt", "session/cancel":
		if _, ok := c.directories[p.SessionID]; !ok {
			return false
		}
		if m.Method == "session/prompt" {
			var blocks []textBlock
			if len(c.prompts) >= 64 || json.Unmarshal(p.Prompt, &blocks) != nil || len(blocks) == 0 {
				return false
			}
			for _, turn := range c.prompts {
				if turn.session == p.SessionID {
					return false
				}
			}
		} else if id != "" {
			return false
		} else {
			p.Prompt = nil
		}
		// Re-encode the checked session ID. Never pass ambiguous keys or
		// extension parameters through to a different JSON implementation.
		m.Params, _ = json.Marshal(p)
	default:
		return false
	}
	return true
}

func (s *remoteSession) acceptAgent(c *connection, m message) bool {
	switch m.Method {
	case "":
		id := string(m.ID)
		if id != "" && id == s.initID {
			s.initialized = m.Error == nil
			s.initID = ""
			return true
		}
		_, setup := c.setups[id]
		return setup || c.prompts[id] != nil
	case "session/update":
		return len(m.ID) == 0
	case "session/request_permission":
		return validRPCID(m.ID) && c.permissions[string(m.ID)] == nil
	default:
		return false
	}
}
