package acprelay

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Empty values explicitly inherit the executor's session setting. Nonempty
// values are ACP option identifiers, not translated display names.
type SessionSettings struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Mode   string `json:"mode"`
}

type Role struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Executor     string `json:"executor"`
	WhenToUse    string `json:"whenToUse"`
	Instructions string `json:"instructions"`
	SessionSettings
	Approval string `json:"approval"`
	Enabled  bool   `json:"enabled"`
	// Operator opt-in for local launcher clients. Never inferred from --caller.
	AllowTuning bool   `json:"allowTuning"`
	Revision    string `json:"revision"`
}

type RoleView struct {
	Role
	Available bool `json:"available"`
}

type RoleRequest struct {
	ID        string `json:"id"`
	Revision  string `json:"revision,omitempty"`
	Selection string `json:"selection,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// Retain a compact catalog at dispatch. A later edit must not rewrite the
// options that were available for a historical task.
type RoleCandidate struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision string `json:"revision"`
}

// Activity records keep the decision and confirmed settings, never a live
// reference to a mutable role or a copy of the operator's instructions.
type RoleRun struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Revision   string          `json:"revision"`
	Executor   string          `json:"executor"`
	Selection  string          `json:"selection"`
	Reason     string          `json:"reason,omitempty"`
	Approval   string          `json:"approval"`
	Candidates []RoleCandidate `json:"candidates,omitempty"`
	Configured SessionSettings `json:"configured"`
	Requested  SessionSettings `json:"requested"`
	Reported   SessionSettings `json:"reported"`
	State      string          `json:"state"`
	Error      string          `json:"error,omitempty"`
}

func validSetting(s string) bool {
	return len(s) <= 256 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateRoleApproval(approval string) error {
	if approval != "manual" && approval != "caller" && approval != "auto" {
		return errors.New("role approval must be manual, caller or auto")
	}
	return nil
}

func (v Role) validate() error {
	if !routeID.MatchString(v.ID) || !routeID.MatchString(v.Executor) {
		return errors.New("invalid role or executor ID")
	}
	if strings.TrimSpace(v.Name) == "" || utf8.RuneCountInString(v.Name) > 80 || strings.IndexFunc(v.Name, unicode.IsControl) >= 0 {
		return errors.New("invalid role name")
	}
	if strings.TrimSpace(v.WhenToUse) == "" || len(v.WhenToUse) > 2048 || len(v.Instructions) > 16384 || strings.ContainsRune(v.WhenToUse+v.Instructions, 0) {
		return errors.New("provide whenToUse (up to 2048 bytes) and instructions up to 16384 bytes")
	}
	if !validSetting(v.Model) || !validSetting(v.Effort) || !validSetting(v.Mode) {
		return errors.New("invalid role session settings")
	}
	return validateRoleApproval(v.Approval)
}

func (r *Relay) loadRoles() error {
	r.roles = map[string]Role{}
	data, err := os.ReadFile(r.settings + ".roles")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var file struct {
		Version int
		Sealed  []byte
	}
	if json.Unmarshal(data, &file) != nil || file.Version != 1 {
		return errors.New("invalid ACP role file")
	}
	raw, err := r.cipher.OpenACPConfig(file.Sealed)
	if err != nil {
		return err
	}
	defer clear(raw)
	if json.Unmarshal(raw, &r.roles) != nil || r.roles == nil || len(r.roles) > 128 {
		return errors.New("invalid ACP role registry")
	}
	for id, v := range r.roles {
		if id != v.ID || v.validate() != nil || v.Revision == "" {
			return errors.New("invalid stored ACP role")
		}
	}
	return nil
}

func (r *Relay) checkRole(v Role, rev string, remove bool) error {
	old, exists := r.roles[v.ID]
	if !routeID.MatchString(v.ID) || exists != (rev != "") || old.Revision != rev {
		return errors.New("role changed or already exists; refresh before saving")
	}
	if remove {
		if !exists {
			return errors.New("role not found")
		}
		return nil
	}
	if !exists && len(r.roles) >= 128 {
		return errors.New("role limit reached")
	}
	if err := v.validate(); err != nil {
		return err
	}
	if _, ok := r.routes[v.Executor]; !ok {
		return errors.New("unknown role executor")
	}
	for id, other := range r.roles {
		if id != v.ID && strings.EqualFold(strings.TrimSpace(other.Name), strings.TrimSpace(v.Name)) {
			return errors.New("role name already in use")
		}
	}
	return nil
}

// All writes (including approved CLI proposals) share one compare-and-swap
// and encrypted, atomic replacement. No persisted state is changed on error.
func (r *Relay) saveRole(v Role, rev string, remove bool) error {
	v.Name = strings.TrimSpace(v.Name)
	if err := r.checkRole(v, rev, remove); err != nil {
		return err
	}
	next := maps.Clone(r.roles)
	if next == nil {
		next = map[string]Role{}
	}
	if remove {
		delete(next, v.ID)
	} else {
		v.Revision = newID()
		next[v.ID] = v
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	defer clear(raw)
	if len(raw) > 2<<20 {
		return errors.New("role registry is too large")
	}
	sealed, err := r.cipher.SealACPConfig(raw)
	if err != nil {
		return err
	}
	if err = writePrivate(r.settings+".roles", map[string]any{"version": 1, "sealed": sealed}); err != nil {
		return err
	}
	r.roles = next
	return nil
}

func (r *Relay) roleViews(agents []Agent, withInstructions bool) []RoleView {
	ready := map[string]bool{}
	for _, a := range agents {
		ready[a.ID] = a.Enabled && a.Available
	}
	list := make([]RoleView, 0, len(r.roles))
	for _, id := range slices.Sorted(maps.Keys(r.roles)) {
		role := r.roles[id]
		if !withInstructions {
			role.Instructions = ""
		}
		list = append(list, RoleView{role, role.Enabled && ready[role.Executor]})
	}
	return list
}

func (r *Relay) bindRole(h *hello) error {
	q := h.Role
	v, ok := r.roles[q.ID]
	if !ok || !v.Enabled {
		return errors.New("role not found or disabled; refresh role list")
	}
	if q.Revision != "" && q.Revision != v.Revision {
		return errors.New("role changed; refresh role list before delegating")
	}
	if q.Selection == "" {
		q.Selection = "named"
	}
	if q.Selection != "named" && q.Selection != "auto" || len(q.Reason) > 1024 || strings.IndexFunc(q.Reason, unicode.IsControl) >= 0 {
		return errors.New("invalid role selection or reason")
	}
	if !validSetting(q.Model) || !validSetting(q.Effort) {
		return errors.New("invalid role overrides")
	}
	if q.Selection == "auto" && strings.TrimSpace(q.Reason) == "" {
		return errors.New("automatic selection requires a brief task fit reason")
	}
	route, ok := r.routes[v.Executor]
	if !ok || !route.Enabled {
		return errors.New("role executor disabled or removed")
	}
	if _, ok = route.resolve(r.locate, r.adapters); !ok {
		return errors.New("role executor unavailable")
	}
	if !route.allowsDirectory(h.Directory) {
		return errors.New("role executor unavailable in this project")
	}
	h.Agent = v.Executor
	h.boundRoute = route.Revision
	h.instructions = v.Instructions
	rr := RoleRun{ID: v.ID, Executor: v.Executor, Name: v.Name, Revision: v.Revision, Selection: q.Selection, Reason: q.Reason, Configured: v.SessionSettings, Requested: v.SessionSettings, State: "starting"}
	switch {
	case h.Approval == "manual":
		h.Approval, rr.Approval = "", "manual"
	case v.Approval == "auto":
		h.Approval, rr.Approval = "auto", "auto"
	case v.Approval == "caller" && h.Approval == "caller":
		rr.Approval = "caller"
	default:
		h.Approval, rr.Approval = "", "manual"
	}
	if q.Selection == "auto" {
		for _, other := range r.roleViews(r.catalog(), false) {
			if other.Available && r.routes[other.Executor].allowsDirectory(h.Directory) {
				rr.Candidates = append(rr.Candidates, RoleCandidate{ID: other.ID, Name: other.Name, Revision: other.Revision})
			}
		}
	}
	if q.Model != "" {
		rr.Requested.Model = q.Model
	}
	if q.Effort != "" {
		rr.Requested.Effort = q.Effort
	}
	h.bound = &rr
	return nil
}

// Role tasks are always driven inside Core, even for a foreground CLI.
func (r *Relay) startRole(h *hello) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h.Mode != "run" || h.Agent != "" || h.Role == nil {
		return errors.New("roles require run --role without a route")
	}
	return r.bindRole(h)
}

func (r *Relay) reportRole(j *asyncTask, s SessionSettings, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := *j.turn.Role
	v.Reported = s
	v.State = "verified"
	if err != nil {
		v.State = "blocked"
		v.Error = short(err.Error(), 512)
	}
	j.turn.Role = &v
	j.notify()
}

type roleChange struct {
	ChangeView
	role          *Role
	route         *RouteDraft
	routeRevision string
	local         bool
	unlockGen     uint64
	expires       time.Time
}

func (r *Relay) changeRole(a Action) error {
	if a.Role == nil {
		return errors.New("missing role")
	}
	return r.saveRole(*a.Role, a.Revision, a.Action == "deleteRole")
}
