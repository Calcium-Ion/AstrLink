package acprelay

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// A caller gets the tool input only on its own live run. Neither the input nor
// the one-use ticket belongs in the desktop snapshot or the activity history.
type reviewTool struct {
	Title     string          `json:"title"`
	Kind      string          `json:"kind,omitempty"`
	Locations json.RawMessage `json:"locations,omitempty"`
	RawInput  json.RawMessage `json:"rawInput,omitempty"`
}

type reviewNotice struct {
	Ticket  string     `json:"ticket"`
	Tool    reviewTool `json:"tool"`
	Choices []string   `json:"choices"`
	Expires time.Time  `json:"expires"`
}

// Caller and automatic decisions can only select an unambiguous one-time option.
func (p *pendingPermission) option(choice string) string {
	if choice != "allow" && choice != "deny" {
		return ""
	}
	kind := "allow_once"
	if choice == "deny" {
		kind = "reject_once"
	}
	id := ""
	for _, o := range p.display.Options {
		if o.Kind == kind {
			if id != "" {
				return ""
			}
			id = o.ID
		}
	}
	return id
}

func (p *pendingPermission) selection(option string) message {
	return rpcResult(p.request, map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": option}})
}

func (c *connection) registerPermission(p *pendingPermission, tool reviewTool) *message {
	if c.remote != nil {
		p.expires = time.Now().Add(5 * time.Minute)
	}
	var notice *message
	if c.hello.Mode == "run" {
		notice = &message{Version: "2.0", Method: "_relay/permission"}
		if c.hello.Approval == "caller" {
			var choices []string
			for _, choice := range []string{"allow", "deny"} {
				if p.option(choice) != "" {
					choices = append(choices, choice)
				}
			}
			// Route oversized requests to the desktop rather than asking
			// the caller to judge a truncated command.
			if len(choices) > 0 && len(tool.Title)+len(tool.RawInput)+len(tool.Locations)+len(tool.Kind) <= 32<<10 {
				if c.async != nil {
					p.tool = &tool
				}
				p.ticket = newID()
				p.until = time.Now().UTC().Add(time.Minute)
				notice.Params, _ = json.Marshal(reviewNotice{p.ticket, tool, append(choices, "ask"), p.until})
			}
		}
	}
	c.relay.mu.Lock()
	p.turn.pending = append(p.turn.pending, p)
	p.turn.async.notify()
	c.relay.mu.Unlock()
	return notice
}

func (r *Relay) clearPending(p *pendingPermission) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p.turn.pending = slices.DeleteFunc(p.turn.pending, func(item *pendingPermission) bool { return item == p })
	p.turn.async.notify()
}

// All reads and changes after registration are under Relay.mu. Expiring a
// ticket gives control to the desktop even if no caller ever responds.
func (p *pendingPermission) reviewing() bool {
	return p.ticket != "" && time.Now().Before(p.until)
}

func (t *turn) currentPermission() *pendingPermission {
	if t.conn == nil || t.State == "cancelled" {
		return nil
	}
	var reviewing *pendingPermission
	for _, p := range t.pending {
		if p.answered {
			continue
		}
		if !p.reviewing() {
			return p
		}
		reviewing = p
	}
	return reviewing
}

func (p *pendingPermission) answer(option string) error {
	select {
	case p.turn.conn.actions <- decision{turn: p.turn, permission: p, option: option, action: "permission"}:
		p.answered = true
		p.turn.async.notify()
		return nil
	default:
		return errors.New("connection is busy; retry")
	}
}

func (r *Relay) permit(ticket, choice string) error {
	return r.permitFor(ticket, choice, "")
}

func (r *Relay) permitFor(ticket, choice, grant string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return errors.New("ACP Link is stopping")
	}
	for _, t := range r.recent {
		if t.conn == nil || t.State == "cancelled" {
			continue
		}
		if grant != "" && (t.conn.remote == nil || t.conn.remote.grant.ID != grant) {
			continue
		}
		for _, p := range t.pending {
			if p.answered || !p.reviewing() || p.ticket != ticket {
				continue
			}
			return p.decide(choice)
		}
	}
	return errors.New("invalid or expired approval ticket")
}

func (p *pendingPermission) decide(choice string) error {
	if choice == "ask" {
		p.ticket = ""
		p.tool = nil
		p.turn.async.notify()
		return nil
	}
	if option := p.option(choice); option != "" {
		return p.answer(option)
	}
	return errors.New("that one-time decision is not available")
}

func (c *connection) reviewExpired(now time.Time) bool {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	for _, p := range c.permissions {
		if !p.answered && !p.expires.IsZero() && !now.Before(p.expires) {
			return true
		}
	}
	return false
}
