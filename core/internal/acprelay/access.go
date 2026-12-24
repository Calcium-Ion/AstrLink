package acprelay

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/agentskills"
	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// Only the operator sees launch commands, arguments and environment keys.
// Caller is the presence of the delegation Skill, not an authentication flag.
type accessInfo struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	SkillID   string        `json:"skillId,omitempty"`
	Shared    []string      `json:"sharedWith,omitempty"`
	Caller    bool          `json:"caller"`
	Executor  bool          `json:"executor"`
	Available bool          `json:"available"`
	Managed   bool          `json:"managed"`
	Projects  []string      `json:"projects,omitempty"`
	Roles     []string      `json:"roles"`
	Revision  string        `json:"revision"`
	Options   *Capabilities `json:"sessionOptions,omitempty"`
}

// Match desktop installation roots, including moved per-tool directories.
// Shared Skill clients always use the single shared directory.
func callerFile(skill *clientcatalog.Skill) (string, os.FileInfo) {
	home, err := os.UserHomeDir()
	if err != nil || skill == nil {
		return "", nil
	}
	base := skill.BaseDir(home)
	if !skill.Shared && (skill.ID == "claude" || skill.ID == "grok" || skill.ID == "gemini") {
		dirs := clientcatalog.ConfigDirs(home)
		moved := map[string]string{"claude": dirs.Claude, "grok": dirs.Grok, "gemini": dirs.Gemini}[skill.ID]
		if moved != "" && !strings.HasPrefix(moved, `\\`) {
			base = moved
		}
	}
	path := filepath.Join(base, "skills", agentskills.Delegate, "SKILL.md")
	info, _ := os.Stat(path)
	return path, info
}

func (r *Relay) accessRevision(id, op string) string {
	parts := []string{id, op, r.routes[id].Revision}
	if op == "editor" {
		for _, k := range slices.Sorted(maps.Keys(r.routes)) {
			parts = append(parts, k, r.routes[k].Revision)
		}
	} else {
		if client, ok := clientcatalog.Find(id); ok && client.Skill != nil {
			path, info := callerFile(client.Skill)
			parts = append(parts, path)
			if info != nil {
				parts = append(parts, info.ModTime().String(), fmt.Sprint(info.Size()))
			}
		}
		for _, k := range slices.Sorted(maps.Keys(r.roles)) {
			if v := r.roles[k]; v.Executor == id {
				parts = append(parts, v.Revision)
			}
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

func (r *Relay) accessItem(id string) (accessInfo, bool) {
	var options map[string]Capabilities
	if opts, ok := r.options[id]; ok {
		options = boundedOptions(map[string]Capabilities{id: opts})
	}
	return r.accessItemWithOptions(id, options)
}

func (r *Relay) accessItemWithOptions(id string, options map[string]Capabilities) (accessInfo, bool) {
	a, has := r.routes[id]
	c, known := clientcatalog.Find(id)
	v := accessInfo{ID: id, Roles: []string{}, Revision: r.accessRevision(id, "set")}
	if known && c.Skill != nil {
		v.SkillID = c.Skill.ID
		_, info := callerFile(c.Skill)
		v.Caller = info != nil && info.Mode().IsRegular()
		if c.Skill.Shared {
			for _, other := range clientcatalog.SkillClients() {
				if other.ID != id && other.Skill.Shared {
					v.Shared = append(v.Shared, other.ID)
				}
			}
		}
	}
	switch {
	case has:
		v.Name = a.Name
		v.Executor = a.Enabled
		v.Managed = a.Managed
		v.Projects = a.Projects
		_, v.Available = a.resolve(r.locate, r.adapters)
	case known && (c.ACP != nil || c.Skill != nil):
		v.Name = c.Name
		if c.ACP != nil {
			v.Available = localCandidate(c, r.locate, r.adapters).Available
			v.Managed = true
		}
	default:
		return v, false
	}
	for _, id := range slices.Sorted(maps.Keys(r.roles)) {
		if r.roles[id].Executor == v.ID {
			v.Roles = append(v.Roles, id)
		}
	}
	if opts, ok := options[id]; ok {
		v.Options = &opts
	}
	return v, true
}

func (r *Relay) accessRead(id string) (any, error) {
	if id != "" {
		if v, ok := r.accessItem(id); ok {
			return v, nil
		}
		return nil, errors.New("unknown access ID")
	}
	ids := map[string]bool{}
	for c := range clientcatalog.All() {
		if c.ACP != nil || c.Skill != nil {
			ids[c.ID] = true
		}
	}
	for k := range r.routes {
		ids[k] = true
	}
	options := r.sessionOptions()
	out := []accessInfo{}
	for _, k := range slices.Sorted(maps.Keys(ids)) {
		v, _ := r.accessItemWithOptions(k, options)
		out = append(out, v)
	}
	return out, nil
}

func (r *Relay) planAccess(c *roleChange, q *configRequest) error {
	c.Revision = r.accessRevision(q.ID, q.Operation)
	if q.Operation == "editor" {
		var ids []string
		if q.ID != "zed" && q.ID != "jetbrains" || json.Unmarshal(q.Patch["routes"], &ids) != nil || len(ids) > 0 && !validIDs(ids) {
			return errors.New("expected editor zed or jetbrains and --routes id,id")
		}
		for _, id := range ids {
			if !r.routes[id].Enabled || len(r.routes[id].Projects) > 0 {
				return errors.New("editor route must be enabled and allow native stdio")
			}
		}
		c.local = true
		c.After["routes"] = ids
		return nil
	}
	info, found := r.accessItemWithOptions(q.ID, nil)
	if _, ok := q.Patch["caller"]; ok {
		if !found || info.SkillID == "" || len(q.Patch) > 1 && (len(q.Patch) != 2 || q.Patch["approval"] == nil) {
			return errors.New("change a supported caller separately from an executor")
		}
		enabled, err := toggleValue(q.field("caller"))
		if err != nil {
			return err
		}
		policy := q.field("approval")
		if !agentskills.ValidApproval(policy) || !enabled && policy != "" {
			return errors.New("invalid caller approval")
		}
		c.local = true
		c.Before["caller"] = info.Caller
		c.After["caller"], c.After["skillId"] = enabled, info.SkillID
		if enabled && policy == "" && !info.Caller {
			policy = "manual"
		}
		if policy != "" {
			c.After["approval"] = policy
		}
		c.Affected = info.Shared
		return nil
	}
	if q.Patch["approval"] != nil {
		return errors.New("approval requires --caller on")
	}
	c.Affected = info.Roles
	c.ActiveTasks = r.activeTaskCount(func(role *RoleRun, agent string) bool { return agent == q.ID })
	route, exists := r.routes[q.ID]
	enabled := route.Enabled
	if _, ok := q.Patch["executor"]; ok {
		var err error
		if enabled, err = toggleValue(q.field("executor")); err != nil {
			return err
		}
	}
	c.Before["executor"] = route.Enabled
	c.After["executor"] = enabled
	if len(q.Patch) == 1 && q.Patch["executor"] != nil {
		if !exists {
			if !enabled || !found || !info.Managed || !info.Available {
				return errors.New("executor unavailable or not registered")
			}
			for _, a := range r.routes {
				if a.Managed && a.ClientID == q.ID {
					return errors.New("use the existing managed route ID")
				}
			}
		} else if enabled && !info.Available {
			return errors.New("executor unavailable")
		}
		return nil
	}
	draft := RouteDraft{ID: q.ID, Name: route.Name, ClientID: route.ClientID, Command: route.Command, Args: slices.Clone(route.Args), Projects: slices.Clone(route.Projects)}
	if !exists && found {
		return errors.New("enable a built-in executor first, or use a different custom ID")
	}
	for key, raw := range q.Patch {
		switch key {
		case "name":
			draft.Name = strings.TrimSpace(q.field(key))
			c.Before[key] = route.Name
			c.After[key] = draft.Name
		case "command":
			draft.Command = strings.TrimSpace(q.field(key))
			c.After[key] = draft.Command
		case "args":
			if err := json.Unmarshal(raw, &draft.Args); err != nil {
				return err
			}
			c.After[key] = draft.Args
		case "projects":
			if err := json.Unmarshal(raw, &draft.Projects); err != nil {
				return err
			}
			c.Before[key] = route.Projects
			c.After[key] = draft.Projects
		}
	}
	if exists && len(route.Env) > 0 && (draft.Command != route.Command || !slices.Equal(route.Args, draft.Args)) {
		return errors.New("edit launchers with saved environment variables in the desktop to protect credentials")
	}
	if exists && draft.Command != route.Command && len(route.Args) > 0 && q.Patch["args"] == nil {
		return errors.New("provide replacement args when changing the executable")
	}
	if route.Managed && (q.Patch["command"] != nil || q.Patch["args"] != nil) {
		return errors.New("managed launchers cannot be edited; create a custom route")
	}
	if err := (Route{ID: draft.ID, Name: draft.Name, Command: draft.Command, Args: draft.Args, Projects: draft.Projects}).validate(); err != nil {
		return err
	}
	c.route = &draft
	return nil
}

func (r *Relay) commitAccess(c *roleChange) error {
	id := c.Target
	v, exists := r.routes[id]
	enabled := c.After["executor"].(bool)
	if c.route == nil && !exists {
		return r.addLocal(id)
	}
	op := "enable"
	if c.route != nil {
		op = "update"
		if !exists {
			op = "add"
		}
	}
	return r.updateRoute(Action{Agent: id, Action: op, Revision: v.Revision, Route: c.route, Enabled: &enabled}, !enabled)
}

// Optional working-directory scope for delegated tasks. Native stdio routes
// must not bypass this limit by opening arbitrary projects.
func (r Route) allowsDirectory(dir string) bool {
	if len(r.Projects) == 0 {
		return true
	}
	actual, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for _, root := range r.Projects {
		parent, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(parent, actual)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}
