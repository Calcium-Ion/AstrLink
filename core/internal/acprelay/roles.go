package acprelay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Executor     string   `json:"executor"`
	Members      []string `json:"members,omitempty"`
	WhenToUse    string   `json:"whenToUse"`
	Instructions string   `json:"instructions"`
	SessionSettings
	Approval string `json:"approval"`
	Enabled  bool   `json:"enabled"`
	// Operator opt-in for local launcher clients. Never inferred from --caller.
	AllowTuning bool   `json:"allowTuning"`
	Revision    string `json:"revision"`
}

func (v Role) IsGroup() bool { return len(v.Members) > 0 }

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
	GroupID    string          `json:"groupId,omitempty"`
	GroupName  string          `json:"groupName,omitempty"`
	GroupRunID string          `json:"groupRunId,omitempty"`
	Members    []RoleCandidate `json:"members,omitempty"`
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Revision   string          `json:"revision"`
	Executor   string          `json:"executor"`
	Selection  string          `json:"selection"`
	Reason     string          `json:"reason,omitempty"`
	Approval   string          `json:"approval,omitempty"`
	Candidates []RoleCandidate `json:"candidates,omitempty"`
	Configured SessionSettings `json:"configured"`
	Requested  SessionSettings `json:"requested"`
	Reported   SessionSettings `json:"reported"`
	State      string          `json:"state"`
	Error      string          `json:"error,omitempty"`
}

// Registries written before format characters were disallowed must still
// load. Edits and newly advertised settings use the stricter rule below.
func validStoredSetting(s string) bool {
	return len(s) <= 256 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validSetting(s string) bool {
	return validStoredSetting(s) && strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) < 0
}

func validateRoleApproval(approval string) error {
	if approval != "manual" && approval != "caller" && approval != "auto" {
		return errors.New("role approval must be manual, caller or auto")
	}
	return nil
}

func (v Role) validate() error {
	return v.validateWith(validSetting)
}

func (v Role) validateWith(settingValid func(string) bool) error {
	if !routeID.MatchString(v.ID) || !v.IsGroup() && !routeID.MatchString(v.Executor) {
		return errors.New("invalid role or executor ID")
	}
	if strings.TrimSpace(v.Name) == "" || utf8.RuneCountInString(v.Name) > 80 || strings.IndexFunc(v.Name, unicode.IsControl) >= 0 {
		return errors.New("invalid role name")
	}
	if strings.TrimSpace(v.WhenToUse) == "" || len(v.WhenToUse) > 2048 || len(v.Instructions) > 16384 || strings.ContainsRune(v.WhenToUse+v.Instructions, 0) {
		return errors.New("provide whenToUse (up to 2048 bytes) and instructions up to 16384 bytes")
	}
	if v.IsGroup() {
		if len(v.Members) < 2 || len(v.Members) > 8 || !validIDs(v.Members) || slices.Contains(v.Members, v.ID) {
			return errors.New("group roles require 2 to 8 distinct member roles")
		}
		if v.Executor != "" || v.SessionSettings != (SessionSettings{}) || v.AllowTuning {
			return errors.New("group roles cannot set an executor, session settings or tuning")
		}
		if v.Approval != "" && v.Approval != "manual" {
			return errors.New("group roles use each member's approval policy")
		}
		return nil
	}
	if !settingValid(v.Model) || !settingValid(v.Effort) || !settingValid(v.Mode) {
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
		if id != v.ID || v.validateWith(validStoredSetting) != nil || v.Revision == "" {
			return errors.New("invalid stored ACP role")
		}
		if err := r.checkMembers(v); err != nil {
			return err
		}
		if v.IsGroup() {
			v.Approval = "manual"
			r.roles[id] = v
		}
	}
	return nil
}

func (r *Relay) checkMembers(v Role) error {
	for _, id := range v.Members {
		if member, ok := r.roles[id]; !ok || member.IsGroup() {
			return errors.New("group members must be existing single roles")
		}
	}
	return nil
}

func (r *Relay) roleRevision(v Role) string {
	if v.Revision == "" {
		return ""
	}
	h := sha256.New()
	write := func(s string) {
		_, _ = io.WriteString(h, s)
		_, _ = h.Write([]byte{0})
	}
	write(v.Revision)
	if v.IsGroup() {
		for _, id := range v.Members {
			member := r.roles[id]
			write(id)
			write(member.Revision)
			write(member.Executor)
			write(r.routes[member.Executor].Revision)
		}
	} else {
		routeRev := r.routes[v.Executor].Revision
		if routeRev == "" {
			return v.Revision
		}
		write(v.Executor)
		write(routeRev)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return hex.EncodeToString(sum[:24])
}

func (r *Relay) checkRole(v Role, rev string, remove bool) error {
	old, exists := r.roles[v.ID]
	if !routeID.MatchString(v.ID) || exists != (rev != "") || r.roleRevision(old) != rev {
		return errors.New("role changed or already exists; refresh before saving")
	}
	if remove || v.IsGroup() {
		for _, group := range r.roles {
			if slices.Contains(group.Members, v.ID) {
				return fmt.Errorf("role is used by group role %q; remove it from the group first", group.ID)
			}
		}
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
	if v.IsGroup() {
		if err := r.checkMembers(v); err != nil {
			return err
		}
	} else if _, ok := r.routes[v.Executor]; !ok {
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
	if v.IsGroup() {
		v.Members = slices.Clone(v.Members)
		if v.Approval == "" {
			v.Approval = "manual"
		}
	}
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
	return r.saveRolesLocked(next)
}

func (r *Relay) saveRolesLocked(next map[string]Role) error {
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
	available := func(v Role) bool {
		return r.roleExecutorsReady(v, func(id string) bool { return ready[id] })
	}
	list := make([]RoleView, 0, len(r.roles))
	for _, id := range slices.Sorted(maps.Keys(r.roles)) {
		role := r.roles[id]
		if !withInstructions {
			role.Instructions = ""
		}
		role.Members = slices.Clone(role.Members)
		role.Revision = r.roleRevision(role)
		list = append(list, RoleView{role, available(role)})
	}
	return list
}

func (r *Relay) roleExecutorsReady(v Role, ready func(string) bool) bool {
	if !v.Enabled {
		return false
	}
	if !v.IsGroup() {
		return ready(v.Executor)
	}
	for _, id := range v.Members {
		member := r.roles[id]
		if !member.Enabled || member.IsGroup() || !ready(member.Executor) {
			return false
		}
	}
	return true
}

func (r *Relay) roleAllowsDirectory(v Role, directory string) bool {
	return r.roleExecutorsReady(v, func(id string) bool { return r.routes[id].allowsDirectory(directory) })
}

func (v Role) validateRun(q *RoleRequest, currentRevision string) error {
	if !v.Enabled {
		return errors.New("role not found or disabled; refresh role list")
	}
	if q.Revision != "" && q.Revision != currentRevision {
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
	return nil
}

func (r *Relay) bindRole(h *hello) error {
	q := h.Role
	v := r.roles[q.ID]
	currentRev := r.roleRevision(v)
	if err := v.validateRun(q, currentRev); err != nil {
		return err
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
	rr := RoleRun{ID: v.ID, Executor: v.Executor, Name: v.Name, Revision: currentRev, Selection: q.Selection, Reason: q.Reason, Configured: v.SessionSettings, Requested: v.SessionSettings, State: "starting"}
	switch {
	case h.Mode == "stdio":
		// The native client always owns permission requests.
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
			if other.Available && r.roleAllowsDirectory(other.Role, h.Directory) {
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
func (r *Relay) startRole(h *hello) (*taskView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h.Mode != "run" || h.Agent != "" || h.Role == nil {
		return nil, errors.New("roles require run --role without a route")
	}
	if v := r.roles[h.Role.ID]; v.IsGroup() {
		return r.startGroupLocked(*h, v)
	}
	return nil, r.bindRole(h)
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
	role              *Role
	route             *RouteDraft
	routeRevision     string
	affectedGroupRevs map[string]string
	memberRevisions   map[string]string
	routeRevisions    map[string]string
	local             bool
	unlockGen         uint64
	expires           time.Time
}

func (r *Relay) changeRole(a Action) error {
	if a.Role == nil {
		return errors.New("missing role")
	}
	return r.saveRole(*a.Role, a.Revision, a.Action == "deleteRole")
}
