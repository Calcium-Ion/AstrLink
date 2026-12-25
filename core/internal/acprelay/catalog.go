package acprelay

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// A route has a stable client-facing ID independent of its executable.
// Only an authenticated desktop operator can change a launch definition.
type Route struct {
	Projects []string          `json:"projects,omitempty"`
	Managed  bool              `json:"managed,omitempty"`
	ClientID string            `json:"clientId,omitempty"`
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Command  string            `json:"command"`
	Args     []string          `json:"args"`
	Env      map[string]string `json:"env,omitempty"`
	Enabled  bool              `json:"enabled"`
	Revision string            `json:"revision"`
}

type RouteDraft struct {
	Projects []string `json:"projects,omitempty"`
	ClientID string   `json:"clientId,omitempty"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Command  string   `json:"command"`
	Args     []string `json:"args"`
	// Missing entries retain their values. A null value removes one override.
	Env map[string]*string `json:"env,omitempty"`
}

// Agent is the desktop view. Environment values stay in Core.
type Agent struct {
	Projects    []string `json:"projects,omitempty"`
	Managed     bool     `json:"managed,omitempty"`
	ClientID    string   `json:"clientId,omitempty"`
	Probe       *Probe   `json:"probe,omitempty"`
	OptionProbe *Probe   `json:"optionProbe,omitempty"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	EnvKeys     []string `json:"envKeys"`
	Path        string   `json:"path"`
	Available   bool     `json:"available"`
	Enabled     bool     `json:"enabled"`
	Revision    string   `json:"revision"`
}

type Destination struct {
	Mode         string `json:"mode,omitempty"`
	CallerReview bool   `json:"callerReview,omitempty"`
	Project      string `json:"project,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Available    bool   `json:"available"`
	Enabled      bool   `json:"enabled"`
}

var routeID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")
var variableName = regexp.MustCompile("^[A-Za-z_][A-Za-z_0-9]*$")

func resolveExecutable(command string) string {
	return clientcatalog.FindExecutable(command, clientcatalog.ExecutableDirectories())
}

func (route Route) validate() error {
	if route.ClientID != "" && !routeID.MatchString(route.ClientID) {
		return errors.New("invalid built-in client ID")
	}
	if !routeID.MatchString(route.ID) {
		return errors.New("route ID must contain 1–64 lowercase letters, numbers, dashes or underscores")
	}
	if route.Name == "" || utf8.RuneCountInString(route.Name) > 100 || strings.IndexFunc(route.Name, unicode.IsControl) >= 0 {
		return errors.New("invalid route name")
	}
	if route.Command == "" || len(route.Command) > 4096 || strings.IndexFunc(route.Command, unicode.IsControl) >= 0 {
		return errors.New("invalid executable")
	}
	if strings.ContainsAny(route.Command, `/\`) && !filepath.IsAbs(route.Command) && !strings.HasPrefix(route.Command, "~/") && !strings.HasPrefix(route.Command, `~\`) {
		return errors.New("use a program on PATH or an absolute executable path")
	}
	if len(route.Projects) > 64 {
		return errors.New("too many project roots")
	}
	for _, root := range route.Projects {
		if !filepath.IsAbs(root) || len(root) > 4096 || strings.IndexFunc(root, unicode.IsControl) >= 0 {
			return errors.New("use absolute project roots")
		}
	}
	if len(route.Args) > 128 || len(route.Env) > 128 {
		return errors.New("too many arguments or environment entries")
	}
	size := 0
	for _, arg := range route.Args {
		if strings.IndexByte(arg, 0) >= 0 {
			return errors.New("argument contains NUL")
		}
		size += len(arg)
	}
	for k, v := range route.Env {
		if !variableName.MatchString(k) || strings.IndexByte(v, 0) >= 0 {
			return errors.New("invalid environment entry")
		}
		size += len(k) + len(v)
	}
	if size > 64<<10 {
		return errors.New("launch configuration is too large")
	}
	return nil
}

func (route Route) view(locate func(string) string, adapters *adapterStore) Agent {
	launch, available := route.resolve(locate, adapters)
	keys := slices.Sorted(maps.Keys(route.Env))
	return Agent{Projects: route.Projects, Managed: route.Managed, ClientID: route.ClientID, ID: route.ID, Name: route.Name, Command: route.Command, Args: append([]string{}, route.Args...), EnvKeys: append([]string{}, keys...), Path: launch.Command, Available: available, Enabled: route.Enabled, Revision: route.Revision}
}

// CatalogCipher binds the configuration to this device's encrypted store.
// Command arguments can carry secrets too, so the whole catalog is sealed.
type CatalogCipher interface {
	SealACPConfig([]byte) ([]byte, error)
	OpenACPConfig([]byte) ([]byte, error)
}

func loadCatalog(path string, cipher CatalogCipher) (map[string]Route, error) {
	routes := map[string]Route{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return routes, nil
	}
	if err != nil {
		return nil, err
	}
	var file struct {
		Version int    `json:"version"`
		Sealed  []byte `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	if file.Version == 0 {
		// Read enable flags written by early desktop builds.
		var old map[string]bool
		if err := json.Unmarshal(raw, &old); err != nil || old == nil {
			return nil, errors.New("invalid ACP Link settings")
		}
		// Only these two routes existed in the legacy flag file.
		for _, id := range []string{"oi", "antigravity"} {
			if enabled, ok := old[id]; ok {
				if c, found := clientcatalog.Find(id); found && c.ACP != nil {
					routes[id] = Route{ID: id, ClientID: id, Name: c.Name, Command: c.Command, Args: slices.Clone(c.ACP.Args), Enabled: enabled, Revision: newID()}
				}
			}
		}
		return routes, nil
	}
	if file.Version != 1 {
		return nil, errors.New("unknown ACP Link settings version")
	}
	plain, err := cipher.OpenACPConfig(file.Sealed)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &routes); err != nil || routes == nil {
		return nil, errors.New("invalid ACP route registry")
	}
	for id, route := range routes {
		if id != route.ID || route.validate() != nil {
			return nil, errors.New("invalid stored ACP route")
		}
	}
	return routes, nil
}

func (r *Relay) saveRoutes(next map[string]Route) error {
	plain, err := json.Marshal(next)
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := r.cipher.SealACPConfig(plain)
	if err != nil {
		return err
	}
	if err := writePrivate(r.settings, map[string]any{"version": 1, "sealed": sealed}); err != nil {
		return err
	}
	r.routes = next
	return nil
}

// addLocal binds a route to the catalog client. Repeated clicks reuse the
// same route, including when a custom route already owns its preferred ID.
func (r *Relay) addLocal(id string) error {
	client, ok := clientcatalog.Find(id)
	if !ok || client.ACP == nil {
		return errors.New("unknown local ACP client")
	}
	for _, existing := range r.routes {
		if existing.Managed && existing.ClientID == id {
			return nil
		}
	}
	if len(r.routes) >= 128 {
		return errors.New("route limit reached")
	}
	c := localCandidate(client, r.locate, r.adapters)
	if !c.Available {
		return errors.New("local ACP client is unavailable; rescan after installing it")
	}
	routeID := id
	for n := 2; r.routes[routeID].ID != ""; n++ {
		routeID = id + "-" + strconv.Itoa(n)
	}
	route := Route{Managed: true, ClientID: id, ID: routeID, Name: c.Name, Command: c.Command, Args: c.Args, Enabled: true, Revision: newID()}
	next := maps.Clone(r.routes)
	next[routeID] = route
	if err := r.saveRoutes(next); err != nil {
		return err
	}
	if err := r.beginProbe(routeID); err != nil {
		r.probes[routeID] = &Probe{State: "failed", Detail: err.Error()}
	}
	return nil
}

func (r *Relay) changeRoute(a Action) error {
	return r.updateRoute(a, false)
}

// Pausing delegation from a CLI plan allows existing tasks to finish. Close
// native stdio sessions so they cannot open new turns on a paused executor.
func (r *Relay) updateRoute(a Action, drain bool) error {
	existing, exists := r.routes[a.Agent]
	next := maps.Clone(r.routes)
	if a.Action != "add" && !exists {
		return errors.New("route not found")
	}
	if a.Revision != "" && a.Revision != existing.Revision {
		return errors.New("route changed; reopen it before saving")
	}
	switch a.Action {
	case "add", "update":
		if a.Route == nil || a.Route.ID != a.Agent {
			return errors.New("invalid route definition")
		}
		if a.Action == "add" && (exists || len(next) >= 128) {
			return errors.New("duplicate route ID or route limit reached")
		}
		d := a.Route
		if existing.Managed && (d.ClientID != existing.ClientID || d.Command != existing.Command || !slices.Equal(d.Args, existing.Args) || len(d.Env) != 0) {
			return errors.New("use a custom route to change the launch command")
		}
		// Saved routes keep their launch definition if a preset is retired.
		if d.ClientID != "" && d.ClientID != existing.ClientID {
			if client, known := clientcatalog.Find(d.ClientID); !known || client.ACP == nil {
				return errors.New("unknown built-in ACP client")
			}
		}
		env := maps.Clone(existing.Env)
		if env == nil {
			env = map[string]string{}
		}
		for key, value := range d.Env {
			if value == nil {
				delete(env, key)
			} else {
				env[key] = *value
			}
		}
		projects := d.Projects
		if projects == nil {
			projects = existing.Projects
		}
		route := Route{Projects: slices.Clone(projects), Managed: existing.Managed, ClientID: d.ClientID, ID: d.ID, Name: strings.TrimSpace(d.Name), Command: strings.TrimSpace(d.Command), Args: slices.Clone(d.Args), Env: env, Enabled: existing.Enabled, Revision: newID()}
		if err := route.validate(); err != nil {
			return err
		}
		if a.Enabled != nil {
			route.Enabled = *a.Enabled
		}
		if _, ok := route.resolve(r.locate, r.adapters); route.Enabled && !ok {
			return errors.New("ACP program or required client not found; save disabled or choose an installed program")
		}
		next[route.ID] = route
	case "enable":
		if a.Enabled == nil {
			return errors.New("enabled setting is required")
		}
		if _, ok := existing.resolve(r.locate, r.adapters); *a.Enabled && !ok {
			return errors.New("ACP program or required client not found")
		}
		existing.Enabled = *a.Enabled
		existing.Revision = newID()
		next[a.Agent] = existing
	case "remove":
		for _, role := range r.roles {
			if role.Executor == a.Agent {
				return errors.New("move or delete linked roles before removing this executor")
			}
		}
		delete(next, a.Agent)
	default:
		return errors.New("unknown route action")
	}
	if err := r.saveRoutes(next); err != nil {
		return err
	}
	delete(r.options, a.Agent)
	delete(r.optionCache, a.Agent)
	delete(r.optionProbes, a.Agent)
	if active := r.probing[a.Agent]; active != nil {
		active.cancel()
		delete(r.probing, a.Agent)
	}
	if !next[a.Agent].Enabled || (a.Action == "update" && !existing.Managed) {
		if probe := r.probes[a.Agent]; probe != nil && probe.cancel != nil {
			probe.cancel()
		}
		delete(r.probes, a.Agent)
	}
	if !next[a.Agent].Enabled {
		for c := range r.live {
			if c.hello.Agent == a.Agent && (!drain || c.hello.Mode == "stdio") {
				c.cancel()
			}
		}
	}
	return nil
}

func (r *Relay) catalog() []Agent {
	agents := make([]Agent, 0, len(r.routes))
	for _, id := range slices.Sorted(maps.Keys(r.routes)) {
		a := r.routes[id].view(r.locate, r.adapters)
		a.Probe = r.probes[id]
		a.OptionProbe = r.optionProbes[id]
		agents = append(agents, a)
	}
	return agents
}

func (r *Relay) destinations() []Destination {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := make([]Destination, 0, len(r.routes))
	for _, a := range r.catalog() {
		list = append(list, Destination{ID: a.ID, Name: a.Name, Available: a.Available, Enabled: a.Enabled})
	}
	return list
}

func (route Route) process(launch Launch, dir string) *exec.Cmd {
	cmd := exec.Command(launch.Command, launch.Args...)
	cmd.Dir = dir
	// A local agent inherits normal user settings, not the gateway's own
	// runtime environment (data paths, key files and provider overrides).
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		return strings.HasPrefix(strings.ToUpper(entry), "ASTRLINK_")
	})
	if route.ClientID != "" {
		// npm launchers commonly use /usr/bin/env node. Let them and their
		// child clients see the same command locations as the detector.
		dirs := clientcatalog.ExecutableDirectories()
		dirs = append([]string{filepath.Dir(launch.Command)}, dirs...)
		cmd.Env = append(cmd.Env, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
	}
	for key, value := range launch.env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	for key, value := range route.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return cmd
}
