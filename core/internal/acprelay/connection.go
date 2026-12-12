package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"time"
)

// One native stdio connection stays pinned to one backend process. JSON-RPC
// IDs, extension messages and session IDs pass through unchanged.
type connection struct {
	async       *asyncTask
	name        string
	remote      *remoteSession
	relay       *Relay
	hello       hello
	cancel      context.CancelFunc
	actions     chan decision
	prompts     map[string]*turn
	permissions map[string]*pendingPermission
	directories map[string]string
	setups      map[string]sessionSetup
}

type sessionSetup struct {
	cwd, session string
}

type decision struct {
	turn           *turn
	action, option string
	permission     *pendingPermission
}

type pendingPermission struct {
	tool     *reviewTool
	turn     *turn
	request  json.RawMessage
	display  Permission
	ticket   string
	until    time.Time
	answered bool
	expires  time.Time
}

type frame struct {
	raw []byte
	m   message
	err error
}

func frames(ctx context.Context, r *bufio.Reader) <-chan frame {
	out := make(chan frame)
	go func() {
		defer close(out)
		err := pump(r, func(line []byte, m message) error {
			select {
			case out <- frame{raw: line, m: m}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		select {
		case out <- frame{err: err}:
		case <-ctx.Done():
		}
	}()
	return out
}

func (c *connection) run(ctx context.Context, input *bufio.Reader, socket net.Conn, cmd *exec.Cmd) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = json.NewEncoder(socket).Encode(reply{Error: err.Error()})
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		_ = json.NewEncoder(socket).Encode(reply{Error: err.Error()})
		return
	}
	kill, err := startAgent(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		_ = json.NewEncoder(socket).Encode(reply{Error: "could not start ACP agent: " + err.Error()})
		return
	}
	c.stream(ctx, input, socket, stdin, stdout, kill)
	_ = cmd.Wait()
}

func (c *connection) stream(ctx context.Context, input *bufio.Reader, socket net.Conn, stdin io.WriteCloser, stdout io.ReadCloser, kill func()) {
	ctx, stop := context.WithCancel(ctx)
	closed := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
		kill()
		_ = socket.Close()
		_ = stdin.Close()
		_ = stdout.Close()
		close(closed)
	})
	ending := "failed"
	defer func() {
		if ctx.Err() != nil {
			ending = "cancelled"
		}
		stop()
		if !stopIO() {
			<-closed
		} else {
			kill()
			_ = socket.Close()
			_ = stdin.Close()
			_ = stdout.Close()
		}
		for _, t := range c.prompts {
			c.relay.finish(t, ending)
		}
	}()
	if json.NewEncoder(socket).Encode(reply{}) != nil {
		return
	}
	_ = socket.SetDeadline(time.Time{})
	client, agent := frames(ctx, input), frames(ctx, bufio.NewReader(stdout))
	var reviewClock <-chan time.Time
	if c.remote != nil {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		reviewClock = ticker.C
	}
	var drain <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			ending = "cancelled"
			return
		case <-reviewClock:
			if c.reviewExpired(time.Now()) {
				ending = "cancelled"
				return
			}
		case <-drain:
			ending = "cancelled"
			return
		case f, ok := <-client:
			if !ok {
				return
			}
			if f.err != nil {
				if !errors.Is(f.err, io.EOF) {
					return
				}
				client = nil
				if stream, ok := stdin.(*socketStream); ok {
					_ = stream.CloseWrite()
				} else {
					_ = stdin.Close()
				}
				drain = time.After(3 * time.Second)
				continue
			}
			if c.remote != nil {
				if !c.remote.acceptClient(c, &f.m) {
					// Editors probe optional methods such as session/list. Report
					// unsupported calls locally without leaking the agent's history.
					if f.m.Method == "" || len(f.m.ID) == 0 || len(f.m.ID) > 512 {
						return
					}
					refused := message{Version: "2.0", ID: f.m.ID, Error: &rpcError{-32601, "method or session unavailable on this route"}}
					if json.NewEncoder(socket).Encode(refused) != nil {
						return
					}
					continue
				}
				f.raw, _ = json.Marshal(f.m)
				f.raw = append(f.raw, '\n')
			}
			c.fromClient(f.m)
			if _, err := stdin.Write(f.raw); err != nil {
				return
			}
		case f, ok := <-agent:
			if !ok || f.err != nil {
				if stream, remote := socket.(*socketStream); remote && errors.Is(f.err, io.EOF) {
					_ = stream.CloseWrite()
				}
				return
			}
			if c.remote != nil && !c.remote.acceptAgent(c, f.m) {
				return
			}
			if c.hello.Mode == "run" && f.m.Method == "_relay/permission" {
				// Only Core can issue a caller review ticket.
				continue
			}
			if notice := c.fromAgent(f.m); notice != nil {
				_ = socket.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if json.NewEncoder(socket).Encode(notice) != nil {
					return
				}
				continue
			}
			_ = socket.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := socket.Write(f.raw); err != nil {
				return
			}
		case d := <-c.actions:
			if c.prompts[d.turn.promptID] != d.turn {
				continue
			}
			if d.action == "cancel" {
				if err := json.NewEncoder(stdin).Encode(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": d.turn.session}}); err != nil {
					return
				}
				continue
			}
			p := d.permission
			if p == nil || c.permissions[string(p.request)] != p || p.turn != d.turn {
				continue
			}
			answer := rpcResult(p.request, map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": d.option}})
			if err := json.NewEncoder(stdin).Encode(answer); err != nil {
				return
			}
			c.clearPermission(string(p.request))
		}
	}
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (c *connection) fromClient(m message) {
	id := string(m.ID)
	switch m.Method {
	case "initialize":
		if c.hello.Mode == "stdio" {
			var p struct{ ClientInfo struct{ Name string } }
			if json.Unmarshal(m.Params, &p) == nil && p.ClientInfo.Name != "" {
				c.hello.Client = short(p.ClientInfo.Name, 64)
			}
		}
	case "session/new", "session/load", "session/resume":
		var p struct{ Cwd, SessionID string }
		if json.Unmarshal(m.Params, &p) == nil {
			if len(c.setups) < 512 {
				c.setups[id] = sessionSetup{p.Cwd, p.SessionID}
			}
		}
	case "session/prompt":
		var p struct {
			SessionID string
			Prompt    []textBlock
		}
		if json.Unmarshal(m.Params, &p) != nil || p.SessionID == "" || id == "" || c.prompts[id] != nil || len(c.prompts) >= 64 {
			return
		}
		var task string
		for _, b := range p.Prompt {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				task = b.Text
				break
			}
		}
		dir := c.directories[p.SessionID]
		if dir == "" {
			dir = c.hello.Directory
		}
		c.prompts[id] = c.relay.addTurn(c, id, p.SessionID, dir, task)
	case "":
		if c.hello.Mode == "stdio" {
			c.clearPermission(id)
		}
	}
}

func (c *connection) clearPermission(id string) {
	p, ok := c.permissions[id]
	if !ok {
		return
	}
	delete(c.permissions, id)
	c.relay.clearPending(p)
}

func validOptions(options []Option) bool {
	if len(options) == 0 || len(options) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, option := range options {
		if option.ID == "" || len(option.ID) > 256 || len(option.Name) > 1024 || len(option.Kind) > 128 {
			return false
		}
		if seen[option.ID] {
			return false
		}
		seen[option.ID] = true
	}
	return true
}

type toolCall struct {
	ID, Title, Kind, Status string
}

// toolCallOf reads a tool call, or an update to one, from session/update.
func toolCallOf(params json.RawMessage) (session string, call toolCall, ok bool) {
	var p struct {
		SessionID string
		Update    struct {
			SessionUpdate, ToolCallID, Title, Kind, Status string
		}
	}
	if json.Unmarshal(params, &p) != nil || p.Update.ToolCallID == "" || len(p.Update.ToolCallID) > 256 {
		return "", toolCall{}, false
	}
	if p.Update.SessionUpdate != "tool_call" && p.Update.SessionUpdate != "tool_call_update" {
		return "", toolCall{}, false
	}
	return p.SessionID, toolCall{p.Update.ToolCallID, short(p.Update.Title, 300), short(p.Update.Kind, 32), short(p.Update.Status, 32)}, true
}

// Delegated calls get a relay notice in place of the agent's permission RPC.
// Editor requests pass through unchanged.
func (c *connection) fromAgent(m message) *message {
	id := string(m.ID)
	if m.Method == "session/update" && id == "" {
		if session, call, ok := toolCallOf(m.Params); ok {
			for _, t := range c.prompts {
				if t.session == session {
					c.relay.step(t, call)
					break
				}
			}
		}
		return nil
	}
	if m.Method == "session/request_permission" && id != "" {
		var p struct {
			SessionID string
			ToolCall  reviewTool
			Options   []Option
		}
		if json.Unmarshal(m.Params, &p) == nil && len(id) <= 512 && validOptions(p.Options) && len(c.permissions) < 128 && c.permissions[id] == nil {
			for _, t := range c.prompts {
				if p.SessionID != t.session {
					continue
				}
				display := Permission{ID: id, Title: short(p.ToolCall.Title, 300), Options: p.Options}
				if c.hello.Mode == "stdio" {
					display.Options = []Option{}
				} else {
					// An agent may reuse an RPC ID after a response. A previous
					// desktop action must never be valid for the new request.
					display.ID = newID()
				}
				request := &pendingPermission{turn: t, request: m.ID, display: display}
				c.permissions[id] = request
				return c.registerPermission(request, p.ToolCall)
			}
		}
	}
	if m.Method != "" || id == "" {
		return nil
	}
	if setup, ok := c.setups[id]; ok {
		delete(c.setups, id)
		// Load/resume may return an empty result. Only a successful setup
		// makes the session usable for prompts on this connection.
		var s struct{ SessionID string }
		if m.Error == nil && json.Unmarshal(m.Result, &s) == nil && len(c.directories) < 512 {
			if s.SessionID == "" {
				s.SessionID = setup.session
			}
			if s.SessionID != "" && len(s.SessionID) <= 512 {
				c.directories[s.SessionID] = setup.cwd
				if c.remote != nil {
					c.remote.remember(s.SessionID)
				}
			}
		}
	}
	if t := c.prompts[id]; t != nil {
		state := "completed"
		var result struct{ StopReason string }
		if m.Error != nil || json.Unmarshal(m.Result, &result) != nil {
			state = "failed"
		} else if result.StopReason == "cancelled" {
			state = "cancelled"
		}
		c.relay.finish(t, state)
		delete(c.prompts, id)
		for key, p := range c.permissions {
			if p.turn == t {
				delete(c.permissions, key)
			}
		}
	}
	return nil
}
