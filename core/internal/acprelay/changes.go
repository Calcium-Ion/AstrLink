package acprelay

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// A change handle authorizes querying and submitting exactly one proposal.
// Only Management (operator control plane) can approve it. Caller labels
// are untrusted presentation metadata, not access-control identities.
type ChangeView struct {
	ID            string         `json:"changeId"`
	Resource      string         `json:"resource"`
	Operation     string         `json:"operation"`
	Target        string         `json:"target"`
	Client        string         `json:"client"`
	Status        string         `json:"status"`
	Created       time.Time      `json:"created"`
	Revision      string         `json:"revision,omitempty"`
	AutoApproval  bool           `json:"autoApproval,omitempty"`
	NeedsApproval bool           `json:"needsApproval"`
	Before        map[string]any `json:"before,omitempty"`
	After         map[string]any `json:"after,omitempty"`
	Affected      []string       `json:"affected,omitempty"`
	ActiveTasks   int            `json:"activeTasks,omitempty"`
	Error         string         `json:"error,omitempty"`
}

func (r *Relay) serveConfig(socket net.Conn, h hello) {
	var response reply
	if h.Config != nil && h.Config.Operation == "probe" {
		_ = socket.SetDeadline(time.Now().Add(adapterStartupTimeout + 5*time.Second))
	}
	result, err := r.configuration(h.Config, h.Client, h.Directory)
	if err == nil {
		response.Config, err = json.Marshal(result)
	}
	if err != nil {
		response.Error = err.Error()
	}
	_ = json.NewEncoder(socket).Encode(response)
}

func (r *Relay) configuration(q *configRequest, client, directory string) (any, error) {
	if err := q.validate(); err != nil {
		return nil, err
	}
	if q.Operation == "probe" {
		return r.inspectOptions(q)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return nil, errors.New("relay stopping")
	}
	r.expireChanges()
	if q.Resource == "change" {
		c := r.changes[q.ID]
		if c == nil {
			return nil, errors.New("unknown or expired change")
		}
		if q.Operation == "apply" && c.Status == "planned" {
			// Only the same unlock can authorize both planning and applying.
			// A later unlock cannot revive a plan or upgrade a pending one.
			if c.unlockGen != 0 && (c.unlockGen != r.roleEditUnlockGen || !r.roleEditUnlockedUntil.After(time.Now())) {
				c.NeedsApproval = true
			}
			if err := r.fresh(c); err != nil {
				c.Status = "conflict"
				c.Error = err.Error()
			} else if c.NeedsApproval {
				c.Status = "pending_approval"
			} else if err = r.commit(c); err != nil {
				return nil, err
			}
		}
		return c.ChangeView, nil
	}
	if !q.Plan {
		if q.Resource == "access" {
			return r.accessRead(q.ID)
		}
		roles := r.roleViews(r.catalog(), q.Operation == "show")
		for i := range roles {
			role := &roles[i]
			if role.Available {
				role.Available = r.routes[role.Executor].allowsDirectory(directory)
			}
		}
		if q.Operation == "list" {
			return roles, nil
		}
		for _, v := range roles {
			if v.ID == q.ID {
				return v, nil
			}
		}
		return nil, errors.New("role not found")
	}
	if len(r.changes) >= 128 {
		return nil, errors.New("too many recent configuration changes")
	}
	now := time.Now().UTC()
	c := &roleChange{ChangeView: ChangeView{ID: newID(), Client: short(client, 64), Target: q.ID, Resource: q.Resource, Operation: q.Operation, Status: "planned", Created: now, NeedsApproval: true, Before: map[string]any{}, After: map[string]any{}}, expires: now.Add(15 * time.Minute)}
	var err error
	if q.Resource == "role" {
		err = r.planRole(c, q)
	} else {
		err = r.planAccess(c, q)
	}
	if err != nil {
		return nil, err
	}
	if q.Revision != "" && q.Revision != c.Revision {
		return nil, errors.New("revision conflict; read the current configuration again")
	}
	if r.changes == nil {
		r.changes = map[string]*roleChange{}
	}
	r.changes[c.ID] = c
	return c.ChangeView, nil
}

func (r *Relay) planRole(c *roleChange, q *configRequest) error {
	old, exists := r.roles[q.ID]
	if exists == (q.Operation == "create") {
		return errors.New("role already exists or not found")
	}
	next := old
	c.Revision = old.Revision
	if !exists {
		next = Role{ID: q.ID, Enabled: true, Approval: "manual"}
	}
	tune := false
	switch q.Operation {
	case "enable", "disable":
		next.Enabled = q.Operation == "enable"
		c.Before["enabled"], c.After["enabled"] = old.Enabled, next.Enabled
	case "delete":
		c.Before["name"] = old.Name
	default:
		fields := map[string]*string{"name": &next.Name, "whenToUse": &next.WhenToUse, "instructions": &next.Instructions, "model": &next.Model, "effort": &next.Effort, "mode": &next.Mode, "executor": &next.Executor, "approval": &next.Approval}
		tune = exists && old.Enabled && old.AllowTuning
		for key := range q.Patch {
			v := q.field(key)
			if key == "name" {
				v = strings.TrimSpace(v)
			}
			if exists {
				c.Before[key] = *fields[key]
			}
			*fields[key] = v
			c.After[key] = v
			if key != "model" && key != "effort" || v == "" {
				tune = false
			}
		}
		if !exists {
			c.After["approval"] = next.Approval
			c.After["enabled"] = true
		}
	}
	touchesAuto := (q.Operation == "create" || q.Operation == "update" || q.Operation == "enable") && next.Approval == "auto"
	c.AutoApproval = touchesAuto && !tune
	if !tune && !touchesAuto && r.roleEditUnlockedUntil.After(time.Now()) {
		c.unlockGen = r.roleEditUnlockGen
	}
	c.NeedsApproval = !tune && c.unlockGen == 0
	if err := r.checkRole(next, old.Revision, q.Operation == "delete"); err != nil {
		return err
	}
	for _, task := range r.tasks {
		if task.finished.IsZero() && task.turn != nil && task.turn.Role != nil && task.turn.Role.ID == q.ID {
			c.ActiveTasks++
		}
	}
	c.role = &next
	c.routeRevision = r.routes[next.Executor].Revision
	return nil
}

func (r *Relay) fresh(c *roleChange) error {
	if c.role != nil {
		if r.roles[c.Target].Revision != c.Revision || r.routes[c.role.Executor].Revision != c.routeRevision {
			return errors.New("role or executor changed; create a new plan")
		}
	} else if r.accessRevision(c.Target, c.Operation) != c.Revision {
		return errors.New("access changed; create a new plan")
	}
	return nil
}

func (r *Relay) commit(c *roleChange) error {
	var err error
	switch {
	case c.role != nil:
		err = r.saveRole(*c.role, c.Revision, c.Operation == "delete")
	case c.local:
		c.Status = "applying"
		return nil
	default:
		err = r.commitAccess(c)
	}
	if err != nil {
		c.Error = err.Error()
		c.Status = "failed"
		return err
	}
	c.Status = "applied"
	if c.role != nil {
		c.Revision = r.roles[c.Target].Revision
	} else {
		c.Revision = r.accessRevision(c.Target, c.Operation)
	}
	return nil
}

func (r *Relay) operatorChange(a Action) error {
	r.expireChanges()
	c := r.changes[a.ChangeID]
	if c == nil {
		return errors.New("unknown or expired change")
	}
	if a.Action == "completeChange" && c.Status == "applying" && c.local {
		if a.Failure != "" {
			c.Status = "failed"
			c.Error = "desktop could not apply this change"
		} else {
			c.Status = "applied"
			c.Revision = r.accessRevision(c.Target, c.Operation)
		}
		return nil
	}
	if c.Status != "pending_approval" {
		return errors.New("change is no longer awaiting approval")
	}
	if a.Action == "rejectChange" {
		c.Status = "rejected"
		return nil
	}
	if a.Action != "approveChange" {
		return errors.New("invalid change action")
	}
	return r.approveChange(c)
}

func (r *Relay) approveAllChanges(ids []string) error {
	r.expireChanges()
	if len(ids) == 0 {
		return errors.New("no pending changes to approve")
	}
	// Validate the entire reviewed selection before making any decisions.
	seen := make(map[string]bool)
	var pending []*roleChange
	for _, id := range ids {
		c := r.changes[id]
		if seen[id] || c == nil || c.Status != "pending_approval" {
			return errors.New("pending changes changed; refresh and review again")
		}
		if c.Resource == "access" && c.Operation == "editor" {
			return errors.New("editor changes must be reviewed and approved individually")
		}
		seen[id] = true
		pending = append(pending, c)
	}
	slices.SortFunc(pending, func(a, b *roleChange) int {
		if order := a.Created.Compare(b.Created); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, c := range pending {
		// Individual failures are recorded on each change for the snapshot.
		_ = r.approveChange(c)
	}
	return nil
}

func (c *roleChange) localResource() string {
	if c.Operation == "editor" {
		return "editor:" + c.Target
	}
	if client, ok := clientcatalog.FindSkill(c.Target); ok && client.Skill.Shared {
		return "shared-skill"
	}
	return "caller:" + c.Target
}

func (r *Relay) approveChange(c *roleChange) error {
	// Under Relay.mu this includes desktop writes started before the batch
	// and all earlier approvals in it. Individual approvals share this guard.
	if c.local {
		key := c.localResource()
		for _, other := range r.changes {
			if other.local && other.Status == "applying" && other.localResource() == key {
				c.Status = "conflict"
				c.Error = "another change to this tool or shared skill directory is already applying"
				return errors.New(c.Error)
			}
		}
	}
	if err := r.fresh(c); err != nil {
		c.Status = "conflict"
		c.Error = err.Error()
		return err
	}
	return r.commit(c)
}

func (r *Relay) expireChanges() {
	now := time.Now()
	maps.DeleteFunc(r.changes, func(_ string, c *roleChange) bool { return now.After(c.expires) })
}
func (r *Relay) changeViews() []ChangeView {
	r.expireChanges()
	var out []ChangeView
	for _, c := range r.changes {
		if c.Status != "planned" {
			out = append(out, c.ChangeView)
		}
	}
	slices.SortFunc(out, func(a, b ChangeView) int { return b.Created.Compare(a.Created) })
	return out
}

func toggleValue(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("expected on or off, got %q", v)
}
