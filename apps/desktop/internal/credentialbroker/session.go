package credentialbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// The session hint alone is never authority. Bind it to the nearest recognized
// agent process and its start time. Never inspect argv, environments or files.
type processIdentity struct {
	pid     int
	started int64
	agent   string
}
type peerKey struct{}

func agentAncestor(pid int, info func(int) (string, int, int64)) (processIdentity, bool) {
	for depth := 0; pid > 1 && depth < 12; depth++ {
		name, parent, started := info(pid)
		if name == "" || started <= 0 {
			break
		}
		if client, ok := clientcatalog.Identify(name); ok && client.Command == name {
			return processIdentity{pid, started, client.ID}, true
		}
		// A generic runtime could be a nested agent, not the outer
		// client that launched it. Never attribute its calls to that client.
		switch name {
		case "node", "bun", "deno":
			return processIdentity{}, false
		}
		if parent == pid {
			break
		}
		pid = parent
	}
	return processIdentity{}, false
}

const (
	// Existing 0.2 clients sent the Codex thread under this header.
	threadHeader        = "X-AstrLink-Thread"
	sessionHeaderPrefix = "X-AstrLink-Session-"
)

var (
	uuidPattern    = regexp.MustCompile(`^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$`)
	sessionPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{15,127}$`)
)

type cacheScope struct {
	process                 processIdentity
	session, form, resource [32]byte
	host, scheme            string
}

// Compute the scope from the validated upstream URL, never from a prefix
// supplied by the agent. Keep the query out of the cache and the activity log.
// '*' cannot occur in a validated path and stands for exactly one endpoint.
func (s *cacheScope) bindResource(path, query string) string {
	pattern := path
	if i := strings.LastIndexByte(path, '/'); i > 0 && namedEndpoint.MatchString(path[i+1:]) {
		parent := path[:i]
		collection := parent[strings.LastIndexByte(parent, '/')+1:]
		switch strings.ToLower(collection) {
		case "accounts", "companies", "orgs", "organizations", "projects", "tenants", "users", "workspaces":
			// A direct child is likely an identifier. Require an exact match.
		default:
			pattern = parent + "/*"
		}
	}
	s.resource = sha256.Sum256([]byte(pattern + "\x00" + query))
	return pattern
}

// Root paths, directory URLs, numeric IDs and opaque IDs default to exact match.
var namedEndpoint = regexp.MustCompile(`^[a-z][a-z_-]+$`)

// Identifying an agent for display does not make the request eligible for reuse.
func agentName(ctx context.Context) string {
	owner, ok := ctx.Value(peerKey{}).(processIdentity)
	if !ok || owner.pid <= 1 {
		return ""
	}
	name := clientcatalog.Name(owner.agent)
	if source, ok := ctx.Value(wslKey{}).(wslSource); ok {
		return name + " · WSL · " + source.name
	}
	return name
}

func requestScope(r *http.Request, host, scheme string) cacheScope {
	return requestScopeWithHints(r, host, scheme, nil)
}

func requestScopeWithHints(r *http.Request, host, scheme string, hints map[string]string) cacheScope {
	peer, ok := r.Context().Value(peerKey{}).(processIdentity)
	if !ok || peer.pid <= 1 || peer.started <= 0 {
		return cacheScope{}
	}
	client, ok := clientcatalog.Find(peer.agent)
	if !ok || client.Command == "" {
		return cacheScope{}
	}
	// A nested agent can inherit the outer agent's environment. Only consult
	// the hint for the process identified by the local socket, never another
	// agent's ID, a terminal ID, the workspace, or the PID on its own.
	ids := r.Header.Values(sessionHeaderPrefix + client.Command)
	if hint, ok := hints[client.Command]; ok {
		ids = append(ids, hint)
	}
	if peer.agent == "codex" {
		ids = append(ids, r.Header.Values(threadHeader)...)
	}
	if len(ids) != 1 || !sessionPattern.MatchString(ids[0]) || ids[0] == "00000000-0000-0000-0000-000000000000" {
		return cacheScope{}
	}
	id := ids[0]
	if peer.agent == "codex" || peer.agent == "claude" {
		if !uuidPattern.MatchString(id) {
			return cacheScope{}
		}
		id = strings.ToLower(id)
	}
	if source, ok := r.Context().Value(wslKey{}).(wslSource); ok {
		id = "wsl\x00" + source.name + "\x00" + source.boot + "\x00" + id
	}
	return cacheScope{process: peer, session: sha256.Sum256([]byte(id)), host: host, scheme: scheme}
}

func (s cacheScope) label() string {
	if s.process.pid == 0 {
		return ""
	}
	return clientcatalog.Name(s.process.agent) + " · " + hex.EncodeToString(s.session[:4])
}
