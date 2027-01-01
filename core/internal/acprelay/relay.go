package acprelay

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

type DesktopStore interface {
	CatalogCipher
	storage.ACPActivityStore
}

type Relay struct {
	admission             *drain.Gate
	roleEditUnlockedUntil time.Time
	roleEditUnlockGen     uint64

	adapters   *adapterStore
	candidates []Candidate
	scanned    time.Time
	mu         sync.Mutex
	instance   string
	routes     map[string]Route
	roles      map[string]Role
	changes    map[string]*roleChange

	probes       map[string]*Probe
	options      map[string]Capabilities
	optionCache  map[string]*routeOptionCache
	optionProbes map[string]*Probe
	probeSlots   chan struct{}
	probing      map[string]*activeProbe

	cipher      DesktopStore
	settings    string
	path        string
	key         string
	listener    net.Listener
	ctx         context.Context
	stop        context.CancelFunc
	wg          sync.WaitGroup
	live        map[*connection]struct{}
	recent      []*turn
	history     activityHistory
	gateway     string
	activeCalls sync.Map // public call ID -> per-launch proof, only while prompting
	tasks       map[string]*asyncTask
	taskExpiry  *time.Timer
	// Tests can substitute a protocol fixture for the installed executable.
	locate func(string) string
}

type Snapshot struct {
	RoleEditUnlockedUntil *time.Time `json:"roleEditUnlockedUntil,omitempty"`

	Roles      []RoleView              `json:"roles"`
	Changes    []ChangeView            `json:"changes,omitempty"`
	Options    map[string]Capabilities `json:"sessionOptions,omitempty"`
	Activity   ActivityStats           `json:"activity"`
	Instance   string                  `json:"instance"`
	Agents     []Agent                 `json:"agents"`
	Turns      []Turn                  `json:"turns"`
	Candidates []Candidate             `json:"candidates"`
}

type Turn struct {
	Role       *RoleRun    `json:"role,omitempty"`
	ID         string      `json:"id"`
	Agent      string      `json:"agent"`
	AgentName  string      `json:"agentName"`
	Client     string      `json:"client"`
	ClientID   string      `json:"clientId,omitempty"`
	Directory  string      `json:"directory"`
	Worker     string      `json:"worker,omitempty"`
	Device     string      `json:"device,omitempty"`
	Task       string      `json:"task"`
	State      string      `json:"state"`
	Started    time.Time   `json:"started"`
	Ended      *time.Time  `json:"ended,omitempty"`
	Steps      []Step      `json:"steps"`
	Permission *Permission `json:"permission,omitempty"`
}

// Step is one tool call the agent reported while working on a turn.
type Step struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Kind   string    `json:"kind,omitempty"`
	Status string    `json:"status"`
	Time   time.Time `json:"time"`
}

// Polls and CLI status carry only the most recent steps. Call details keep every step.
const stepLimit = 32

type Permission struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Options []Option `json:"options"`
	Caller  bool     `json:"caller,omitempty"`
}

type Option struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type turn struct {
	Turn
	log      *callLog
	conn     *connection
	session  string
	promptID string
	pending  []*pendingPermission
	async    *asyncTask
}

type Action struct {
	DurationSeconds int `json:"durationSeconds,omitempty"`

	Role       *Role       `json:"role,omitempty"`
	ChangeIDs  []string    `json:"changeIds,omitempty"`
	ChangeID   string      `json:"changeId,omitempty"`
	Failure    string      `json:"failure,omitempty"`
	Model      string      `json:"model,omitempty"`
	Force      bool        `json:"force,omitempty"`
	Action     string      `json:"action"`
	Route      *RouteDraft `json:"route,omitempty"`
	Revision   string      `json:"revision,omitempty"`
	Agent      string      `json:"agent,omitempty"`
	Enabled    *bool       `json:"enabled,omitempty"`
	Turn       string      `json:"turn,omitempty"`
	Permission string      `json:"permission,omitempty"`
	Option     string      `json:"option,omitempty"`
}

// StartDesktop starts the desktop instance's local delegation endpoint. It
// has its own credential; neither control-plane credential authorizes a run.
func StartDesktop(ctx context.Context, instance, settingsDir string, cipher DesktopStore, admission *drain.Gate) (*Relay, error) {
	path, err := descriptorPath(instance)
	if err != nil {
		return nil, err
	}
	return start(ctx, instance, path, filepath.Join(settingsDir, "acp-agents.json"), cipher, resolveExecutable, admission)
}

func start(ctx context.Context, instance, path, settings string, cipher DesktopStore, locate func(string) string, admission ...*drain.Gate) (*Relay, error) {
	routes, err := loadCatalog(settings, cipher)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	key := newID()
	if err := writePrivate(path, descriptor{ln.Addr().String(), key}); err != nil {
		ln.Close()
		return nil, err
	}
	ctx, stop := context.WithCancel(ctx)
	r := &Relay{instance: instance, routes: routes, cipher: cipher, probes: map[string]*Probe{}, settings: settings, path: path, key: key, listener: ln, ctx: ctx, stop: stop, live: map[*connection]struct{}{}, locate: locate}
	if len(admission) != 0 {
		r.admission = admission[0]
	}
	if err := r.loadRoles(); err != nil {
		r.Close()
		return nil, err
	}
	if err := r.openHistory(ctx, cipher); err != nil {
		r.Close()
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err == nil {
		cache = filepath.Join(cache, "astrlink", "acp-link")
	}
	r.adapters = newAdapterStore(cache)
	r.wg.Add(1)
	go r.accept()
	return r, nil
}

// Prevent new probes or tasks from racing with the final wait.
func (r *Relay) stopWorkers() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop()
	r.checkpointLocked()
	if r.taskExpiry != nil {
		r.taskExpiry.Stop()
	}
	r.tasks = nil
}

func (r *Relay) Close() {
	r.stopWorkers()
	_ = r.listener.Close()
	r.wg.Wait()
	// A restarting instance may have already published its own descriptor.
	if raw, err := os.ReadFile(r.path); err == nil {
		var d descriptor
		if json.Unmarshal(raw, &d) == nil && d.Token == r.key {
			_ = os.Remove(r.path)
		}
	}
}

func (r *Relay) accept() {
	defer r.wg.Done()
	// Allow one long poll per background job alongside the foreground clients.
	slots := make(chan struct{}, 32+maxActiveTasks)
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			r.wg.Add(1)
			go func() {
				defer r.wg.Done()
				defer func() { <-slots }()
				defer conn.Close()
				stop := context.AfterFunc(r.ctx, func() { _ = conn.Close() })
				defer stop()
				r.connect(conn)
			}()
		default:
			_ = conn.Close()
		}
	}
}

func (r *Relay) connect(socket net.Conn) {
	_ = socket.SetDeadline(time.Now().Add(5 * time.Second))
	in := bufio.NewReader(socket)
	var h hello
	if readJSON(in, &h, helloLimit) != nil || subtle.ConstantTimeCompare([]byte(h.Token), []byte(r.key)) != 1 {
		return
	}
	h.Token = ""
	out := json.NewEncoder(socket)
	switch h.Mode {
	case "stdio", "start", "run", "config", "permit", "cancel", "approve", "deny", "ask":
		if !r.admission.Begin() {
			_ = out.Encode(reply{Error: "gateway_draining"})
			return
		}
		defer r.admission.End()
	}
	if h.Mode == "config" {
		r.serveConfig(socket, h)
		return
	}
	if taskCommand(h.Mode) {
		r.handleTask(socket, h, "")
		return
	}
	async := h.Mode == "start"
	if async {
		h.Mode = "run"
	}
	if h.Mode == "list" {
		_ = out.Encode(reply{Agents: r.destinations()})
		return
	}
	if h.Mode == "permit" {
		var response reply
		if err := r.permit(h.Ticket, h.Decision); err != nil {
			response.Error = err.Error()
		}
		_ = out.Encode(response)
		return
	}
	// Validate the wire value before startRole. Only a saved role can grant auto.
	if h.Approval != "" && (h.Mode != "run" || h.Approval != "caller" && h.Approval != "manual") {
		_ = out.Encode(reply{Error: "invalid approval mode"})
		return
	}
	dir, err := os.Stat(h.Directory)
	if !filepath.IsAbs(h.Directory) || err != nil || !dir.IsDir() {
		_ = out.Encode(reply{Error: "working directory must be an existing absolute directory"})
		return
	}
	if h.Role != nil && h.Mode == "stdio" {
		if err := r.bindStdioRole(&h); err != nil {
			_ = out.Encode(reply{Error: err.Error()})
			return
		}
	} else if h.Role != nil {
		if !async {
			_ = out.Encode(reply{Error: "roles require a relay task"})
			return
		}
		group, err := r.startRole(&h)
		if err != nil {
			_ = out.Encode(reply{Error: err.Error()})
			return
		}
		if group != nil {
			if out.Encode(reply{Task: group}) != nil {
				r.mu.Lock()
				if parent := r.tasks[group.ID]; parent != nil {
					_ = parent.cancelTask()
				}
				r.mu.Unlock()
			}
			return
		}
	} else if h.Approval == "manual" {
		h.Approval = ""
	}
	if h.Mode != "stdio" && h.Mode != "run" || !routeID.MatchString(h.Agent) {
		_ = out.Encode(reply{Error: "unknown ACP agent or mode"})
		return
	}
	if async {
		r.mu.Lock()
		route := r.routes[h.Agent]
		r.mu.Unlock()
		if !route.Enabled {
			_ = out.Encode(reply{Error: "route not found or disabled in ACP Link"})
			return
		}
		activity := newTurn(h.Client, h.Agent, route.Name, h.Directory, h.Task)
		activity.Role = h.bound
		r.startTask(socket, h, "", activity, r.localRunner(h))
		return
	}
	r.runLocal(r.ctx, socket, in, h, nil)
}

func (r *Relay) localRunner(h hello) taskRunner {
	return func(ctx context.Context, conn net.Conn, job *asyncTask) {
		r.runLocal(ctx, conn, bufio.NewReader(conn), h, job)
	}
}

func (r *Relay) runLocal(parent context.Context, socket net.Conn, in *bufio.Reader, h hello, job *asyncTask) {
	out := json.NewEncoder(socket)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	c := &connection{async: job, relay: r, hello: h, cancel: cancel, actions: make(chan decision, 16), prompts: map[string]*turn{}, permissions: map[string]*pendingPermission{}, directories: map[string]string{}, setups: map[string]sessionSetup{}}
	r.mu.Lock()
	route := r.routes[h.Agent]
	gateway := r.gateway
	if len(route.Projects) > 0 && (h.Mode == "stdio" || !route.allowsDirectory(h.Directory)) {
		r.mu.Unlock()
		_ = out.Encode(reply{Error: "route restricted to delegated tasks in allowed projects"})
		return
	}
	if h.bound != nil && route.Revision != h.boundRoute {
		r.mu.Unlock()
		_ = out.Encode(reply{Error: "role executor changed before launch"})
		return
	}
	if route.Enabled {
		c.name = route.Name
		r.live[c] = struct{}{}
	}
	r.mu.Unlock()
	if !route.Enabled {
		_ = out.Encode(reply{Error: "route not found or disabled in ACP Link"})
		return
	}
	defer func() { r.mu.Lock(); delete(r.live, c); r.mu.Unlock() }()
	_ = socket.SetDeadline(time.Now().Add(adapterStartupTimeout + 5*time.Second))
	setup, finishSetup := context.WithTimeout(ctx, adapterStartupTimeout)
	launch, err := r.prepare(setup, route)
	finishSetup()
	if err != nil {
		_ = out.Encode(reply{Error: err.Error()})
		return
	}
	if ctx.Err() != nil {
		return
	}
	cmd := route.process(launch, h.Directory)
	c.tag, c.hook = configureClient(cmd, route.ClientID, gateway, launchTag(h.Mode, job))
	defer c.hook.close()
	c.run(ctx, in, socket, cmd)
}

func (r *Relay) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.candidates == nil || time.Since(r.scanned) >= 30*time.Second {
		r.candidates = discover(r.locate, r.adapters)
		r.scanned = time.Now()
	}
	agents := r.catalog()
	view := Snapshot{Roles: r.roleViews(agents, true), Changes: r.changeViews(), Options: r.sessionOptions(), Instance: r.instance, Agents: agents, Turns: r.turnsLocked(), Activity: r.history.stats, Candidates: r.candidates}
	if r.roleEditUnlockedUntil.After(time.Now()) {
		until := r.roleEditUnlockedUntil.UTC()
		view.RoleEditUnlockedUntil = &until
	}
	return view
}

func (r *Relay) turns() []Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turnsLocked()
}

func (r *Relay) turnsLocked() []Turn {
	result := []Turn{}

	for _, t := range slices.Backward(r.recent) {
		turn := t.Turn
		if p := t.currentPermission(); p != nil {
			display := p.display
			if p.reviewing() {
				display.Options = []Option{}
				display.Caller = true
			}
			turn.Permission = &display
			turn.State = "permission"
		}
		// The snapshot is encoded after the lock is released.
		turn.Steps = append([]Step{}, t.Steps...)
		result = append(result, turn)
	}
	return result
}

// Apply is only called with the operator's authority.
func (r *Relay) Apply(a Action) error {
	if a.Action == "clearHistory" {
		return r.clearHistory(r.ctx)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return errors.New("ACP Link is stopping")
	}
	switch a.Action {
	case "unlockRoleEdits":
		if a.DurationSeconds < 0 || a.DurationSeconds > 900 {
			return errors.New("role edit unlock duration must be between 0 and 900 seconds")
		}
		if a.DurationSeconds == 0 {
			a.DurationSeconds = 900
		}
		r.roleEditUnlockGen++
		r.roleEditUnlockedUntil = time.Now().UTC().Add(time.Duration(a.DurationSeconds) * time.Second)
		return nil
	case "lockRoleEdits":
		r.roleEditUnlockGen++
		r.roleEditUnlockedUntil = time.Time{}
		return nil
	case "approveAllChanges":
		return r.approveAllChanges(a.ChangeIDs)
	case "saveRole", "deleteRole":
		return r.changeRole(a)
	case "approveChange", "rejectChange", "completeChange":
		return r.operatorChange(a)
	case "probeOptions":
		return r.probeOptions(a.Agent, a.Model, a.Force)
	case "addLocal":
		return r.addLocal(a.Agent)
	case "rescan":
		r.candidates = nil
		return nil
	case "probe":
		return r.beginProbe(a.Agent)
	case "add", "update", "remove", "enable":
		return r.changeRoute(a)
	}
	for _, t := range r.recent {
		if t.ID != a.Turn {
			continue
		}
		if a.Action == "cancel" && t.async != nil {
			return t.async.cancelTask()
		}
		if t.conn == nil {
			continue
		}
		d := decision{turn: t, action: a.Action}
		switch a.Action {
		case "cancel":
			if t.conn.hello.Mode == "run" || t.conn.remote != nil {
				t.State = "cancelled"
				r.activeCalls.Delete(t.ID)
				t.conn.cancel()
				return nil
			}
		case "permission":
			p := t.currentPermission()
			if p == nil || p.reviewing() || p.display.ID != a.Permission || !slices.ContainsFunc(p.display.Options, func(o Option) bool { return o.ID == a.Option }) {
				return errors.New("permission request is no longer available")
			}
			return p.answer(a.Option)
		default:
			return errors.New("unknown ACP Link action")
		}
		select {
		case t.conn.actions <- d:
			return nil
		default:
			return errors.New("connection is busy; retry")
		}
	}
	return errors.New("turn is no longer active")
}

func newTurn(client, agent, name, directory, task string) *turn {
	client = short(client, 64)
	return &turn{log: &callLog{task: task}, Turn: Turn{
		ID: newID(), Agent: agent, AgentName: name,
		Client: client, ClientID: clientcatalog.ReportedID(client), Directory: short(directory, 4096),
		Task: short(task, 180), State: "running", Started: time.Now().UTC(),
		Steps: []Step{},
	}}
}

func (r *Relay) addTurn(c *connection, prompt, session, directory, task string, attachments ...json.RawMessage) *turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	var t *turn
	if c.async != nil {
		// A background task already has a row, even during agent setup.
		t = c.async.turn
	} else {
		t = newTurn(c.hello.Client, c.hello.Agent, c.name, directory, task)
		if c.tag != nil {
			t.ID = c.tag.ID
		}
		t.log.taskAttachments = attachments
		if c.roles != nil {
			role := c.roles.ready[session].run
			t.Role = &role
		}
		if c.remote != nil {
			t.Worker = c.remote.grant.Worker
			t.Device = c.remote.grant.Name
		}
		r.recordLocked(t)
	}
	t.conn, t.session, t.promptID = c, session, prompt
	// A static launch header is valid only for the first prompt of run.
	tag := c.tag
	c.tag = nil
	if t.State != "cancelled" {
		if c.hook != nil && !c.hook.single {
			tag = c.hook.prompt(t.ID, session)
		}
		if tag != nil {
			r.activeCalls.Store(t.ID, tag.Proof)
		}
	}
	return t
}

func (r *Relay) finish(t *turn, state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked(t, state)
}

// PendingWork covers background runs between calls, including turns
// awaiting tool permission, and changes awaiting operator confirmation.
func (r *Relay) PendingWork() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireChanges()
	n := 0
	for _, t := range r.recent {
		if t.Ended == nil {
			n++
		}
	}
	for _, c := range r.changes {
		if c.Status == "pending_approval" || c.Status == "applying" {
			n++
		}
	}
	return n
}

func (r *Relay) finishLocked(t *turn, state string) {
	r.admission.Activity()
	if t.State != "cancelled" {
		t.State = state
	}
	ended := time.Now().UTC()
	t.Ended = &ended
	r.activeCalls.Delete(t.ID)
	if t.conn != nil && t.conn.hook != nil {
		t.conn.hook.end(t.session)
	}
	t.conn = nil
	t.pending = nil
	t.async.notify()
	t.async = nil // Activity history must not retain the private result.
	if t.State == "failed" {
		r.history.stats.Failed++
	}
	r.queueHistoryLocked(t)
	t.log = nil
	// Only the poll cache is bounded. All calls remain in SQLite.
	finished := 0
	for index, previous := range slices.Backward(r.recent) {
		if previous.Ended != nil {
			finished++
			if finished > activityPageSize {
				r.recent = slices.Delete(r.recent, index, index+1)
				break
			}
		}
	}
}

func agentError(reason string) error { return fmt.Errorf("ACP agent: %s", reason) }
