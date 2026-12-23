package acprelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// Access records are private to the server edition. Inference tokens, console
// sessions and desktop credentials cannot authenticate on these sockets.
type Access struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// A worker credential has no parent. A client credential grants one
	// worker/project/agent combination, in either delegation or editor mode.
	Worker  string `json:"worker,omitempty"`
	Project string `json:"project,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Review  bool   `json:"review,omitempty"`
}

type advertisement struct {
	Projects []string `json:"projects"`
	Agents   []string `json:"agents"`
}

type WorkerView struct {
	Access
	Online bool `json:"online"`
	advertisement
}

type remoteStatus struct {
	Activity   ActivityStats `json:"activity"`
	Instance   string        `json:"instance"`
	Workers    []WorkerView  `json:"workers"`
	Grants     []Access      `json:"grants"`
	Turns      []Turn        `json:"turns"`
	Agents     []Agent       `json:"agents"`
	Candidates []Candidate   `json:"candidates"`
}

type workerLink struct {
	advertisement
	ctx  context.Context
	stop context.CancelFunc
	jobs chan job
}

type job struct {
	ID      string   `json:"id"`
	Project string   `json:"project"`
	Agent   string   `json:"agent"`
	Tag     *callTag `json:"callTag,omitempty"`
}

const workerSlots = 8

type jobTicket struct {
	ID       string `json:"id"`
	Rejected bool   `json:"rejected,omitempty"`
	Tagged   bool   `json:"tagged,omitempty"`
}

type pendingJob struct {
	link   *workerLink
	ctx    context.Context
	result chan *socketStream
}

type Hub struct {
	mu    sync.Mutex
	path  string
	relay *Relay
	// Map keys are SHA-256 hashes of independently generated secrets.
	keys     map[string]Access
	online   map[string]*workerLink
	pending  map[string]pendingJob
	active   map[*remoteSession]context.CancelFunc
	sessions map[sessionKey]time.Time
}

func OpenHub(ctx context.Context, dir string, reset bool, store storage.ACPActivityStore) (*Hub, error) {
	path := filepath.Join(dir, "acp-access.json")
	keys := map[string]Access{}
	if reset {
		if err := writePrivate(path, keys); err != nil {
			return nil, err
		}
	} else if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &keys) != nil || keys == nil {
			return nil, errors.New("invalid ACP access file")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ctx, stop := context.WithCancel(ctx)
	r := &Relay{instance: "server", ctx: ctx, stop: stop}
	if err := r.openHistory(ctx, store); err != nil {
		stop()
		return nil, err
	}
	return &Hub{path: path, keys: keys, online: map[string]*workerLink{}, pending: map[string]pendingJob{}, active: map[*remoteSession]context.CancelFunc{}, sessions: map[sessionKey]time.Time{}, relay: r}, nil
}

func (h *Hub) Close() {
	h.relay.stopWorkers()
	h.relay.wg.Wait()
}

func digest(token string) string {
	d := sha256.Sum256([]byte(token))
	return hex.EncodeToString(d[:])
}

func (h *Hub) snapshot() remoteStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.relay.mu.Lock()
	status := remoteStatus{Instance: "server", Workers: []WorkerView{}, Grants: []Access{}, Agents: []Agent{}, Candidates: []Candidate{}, Turns: h.relay.turnsLocked(), Activity: h.relay.history.stats}
	h.relay.mu.Unlock()
	for _, a := range h.keys {
		if a.Worker != "" {
			status.Grants = append(status.Grants, a)
			continue
		}
		w := WorkerView{Access: a, advertisement: advertisement{Projects: []string{}, Agents: []string{}}}
		if link := h.online[a.Name]; link != nil {
			w.Online = true
			w.advertisement = link.advertisement
		}
		status.Workers = append(status.Workers, w)
	}
	slices.SortFunc(status.Workers, func(a, b WorkerView) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(status.Grants, func(a, b Access) int { return strings.Compare(a.Name, b.Name) })
	return status
}

type manageRequest struct {
	Action string `json:"action"`
	Access
	Turn       string `json:"turn,omitempty"`
	Permission string `json:"permission,omitempty"`
	Option     string `json:"option,omitempty"`
}

func (h *Hub) change(q manageRequest) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	next := maps.Clone(h.keys)
	if q.Action == "revoke" {
		var removed Access
		for hash, key := range next {
			if key.ID == q.ID && key.ID != "" {
				removed = key
				delete(next, hash)
				break
			}
		}
		if removed.ID == "" {
			return "", errors.New("unknown credential")
		}
		if removed.Worker == "" {
			for hash, k := range next {
				if k.Worker == removed.Name {
					delete(next, hash)
				}
			}
		}
		if err := writePrivate(h.path, next); err != nil {
			return "", err
		}
		for hash, old := range h.keys {
			if _, ok := next[hash]; !ok && old.Worker != "" {
				h.relay.revokeTasks(old.ID)
			}
		}
		h.keys = next
		if removed.Worker == "" {
			if link := h.online[removed.Name]; link != nil {
				link.stop()
				delete(h.online, removed.Name)
			}
		}
		for s, cancel := range h.active {
			if s.grant.ID == removed.ID || (removed.Worker == "" && s.grant.Worker == removed.Name) {
				cancel()
			}
		}
		return "", nil
	}
	if !routeID.MatchString(q.Name) || len(next) >= 256 {
		return "", errors.New("invalid name or credential limit reached")
	}
	for _, k := range next {
		if k.Name == q.Name {
			return "", errors.New("name already in use")
		}
	}
	a := Access{ID: newID(), Name: q.Name}
	prefix := "acpw_"
	switch q.Action {
	case "worker":
	case "grant":
		link := h.online[q.Worker]
		if link == nil || !slices.Contains(link.Agents, q.Agent) || !slices.Contains(link.Projects, q.Project) {
			return "", errors.New("choose an online worker, agent and project")
		}
		if (q.Mode != "run" && q.Mode != "stdio") || (q.Mode == "stdio" && q.Review) {
			return "", errors.New("invalid review mode")
		}
		a.Worker, a.Agent, a.Project, a.Mode, a.Review = q.Worker, q.Agent, q.Project, q.Mode, q.Review
		prefix = "acpc_"
	default:
		return "", errors.New("unknown action")
	}
	secret := prefix + newID()
	next[digest(secret)] = a
	if err := writePrivate(h.path, next); err != nil {
		return "", err
	}
	h.keys = next
	return secret, nil
}

// Management is exclusively mounted behind the console's signed-in and
// anti-CSRF checks. Secrets are returned once, never in a refresh or history.
func (h *Hub) Management(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if view := r.URL.Query().Get("view"); r.Method == http.MethodGet && (view == "history" || view == "detail") {
		h.relay.serveHistory(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("view") == "pending" {
		// The navigation badge needs no task, grant or project data.
		h.relay.mu.Lock()
		pending := 0
		for _, t := range h.relay.recent {
			if p := t.currentPermission(); p != nil && !p.reviewing() && len(p.display.Options) > 0 {
				pending++
			}
		}
		h.relay.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]int{"pending": pending})
		return
	}
	var secret string
	if r.Method == http.MethodPost {
		var q manageRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(&struct{}{}) != io.EOF {
			http.Error(w, `{"error":{"code":"invalid_request"}}`, 400)
			return
		}
		var err error
		switch q.Action {
		case "permission", "cancel", "clearHistory":
			err = h.relay.Apply(Action{Action: q.Action, Turn: q.Turn, Permission: q.Permission, Option: q.Option})
		default:
			secret, err = h.change(q)
		}
		if err != nil {
			http.Error(w, `{"error":{"code":"acp_action_failed"}}`, 409)
			return
		}
	} else if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		remoteStatus
		Secret string `json:"secret,omitempty"`
	}{h.snapshot(), secret})
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path != workerPath && path != channelPath && path != clientPath {
		http.NotFound(w, r)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 53 || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" || r.Header.Get("Cookie") != "" {
		w.WriteHeader(401)
		return
	}
	hash := digest(token)
	h.mu.Lock()
	a, ok := h.keys[hash]
	h.mu.Unlock()
	if !ok || (path == clientPath) != (a.Worker != "") {
		w.WriteHeader(401)
		return
	}
	upgrade := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	ws, err := upgrade.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	socket := streamSocket(ws)
	owned := true
	defer func() {
		if owned {
			socket.Close()
		}
	}()
	_ = socket.SetDeadline(time.Now().Add(10 * time.Second))
	stop := context.AfterFunc(h.relay.ctx, func() { socket.Close() })
	defer stop()
	switch path {
	case workerPath:
		h.register(socket, a, hash)
	case channelPath:
		owned = !h.match(socket, a, hash)
	case clientPath:
		// A foreground client may still finish a turn as the hub shuts down.
		// Keep its final database update inside Close's wait.
		h.relay.mu.Lock()
		if h.relay.ctx.Err() != nil {
			h.relay.mu.Unlock()
			return
		}
		h.relay.wg.Add(1)
		h.relay.mu.Unlock()
		defer h.relay.wg.Done()
		h.serveClient(socket, a, hash)
	}
}
