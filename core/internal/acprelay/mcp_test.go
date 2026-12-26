package acprelay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpTestClient struct {
	*mcp.ClientSession
	t     *testing.T
	close func()
}

func openRoleMCP(t *testing.T, r *Relay, args ...string) *mcpTestClient {
	t.Helper()
	server, client := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- runCLI(ctx, append([]string{"--instance", "dev", "mcp"}, args...), server, server, io.Discard, func(instance string) (string, error) {
			if instance != "dev" {
				return "", errors.New("wrong instance")
			}
			return r.path, nil
		})
	}()
	c := &mcpTestClient{t: t}
	c.close = sync.OnceFunc(func() {
		client.Close()
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("MCP server did not stop")
		}
		if c.ClientSession != nil {
			c.ClientSession.Close()
		}
	})
	t.Cleanup(c.close)
	peer := mcp.NewClient(&mcp.Implementation{Name: "Paseo", Version: "test"}, nil)
	_ = client.SetDeadline(time.Now().Add(8 * time.Second))
	s, err := peer.Connect(ctx, &mcp.IOTransport{Reader: client, Writer: mcpWriter{client}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.ClientSession = s
	return c
}

func (c *mcpTestClient) call(name string, args map[string]any, wantError bool) string {
	c.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := c.CallTool(c.t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.t.Fatal(err)
	}
	if res.IsError != wantError || len(res.Content) != 1 {
		c.t.Fatalf("%s: %+v", name, res)
	}
	body := res.Content[0].(*mcp.TextContent).Text
	if !wantError && res.StructuredContent == nil {
		c.t.Fatalf("missing structured result: %s", body)
	}
	return body
}

func (c *mcpTestClient) task(name string, args map[string]any) mcpTaskResult {
	c.t.Helper()
	var v mcpTaskResult
	body := c.call(name, args, false)
	if err := json.Unmarshal([]byte(body), &v); err != nil || !validHandle(v.TaskID) {
		c.t.Fatal(body, err)
	}
	return v
}

func TestMCPRoleCatalogAndExecution(t *testing.T) {
	r, path := roleRelay(t)
	dir := t.TempDir()
	c := openRoleMCP(t, r, "--cwd", dir)
	tools, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"cancel_task", "list_roles", "run_role", "wait_task"}) {
		t.Fatal(names)
	}
	get := func() []mcpRole {
		t.Helper()
		body := c.call("list_roles", nil, false)
		var list mcpCatalog
		if json.Unmarshal([]byte(body), &list) != nil || strings.Contains(body, "instruction") || strings.Contains(body, "revision") {
			t.Fatalf("unexpected catalog %s", body)
		}
		return list.Roles
	}
	if v := get(); len(v) != 1 || v[0].ID != "review" || v[0].WhenToUse != "look for regressions" {
		t.Fatal(v)
	}
	v := c.task("run_role", map[string]any{"roleId": "review", "task": "Check parser"})
	if v.Status != "completed" || v.Output == nil || *v.Output != "review complete" || v.RoleID != "review" {
		t.Fatalf("got %+v", v)
	}
	if got := c.task("wait_task", map[string]any{"taskId": v.TaskID, "waitSeconds": 0}); got.Output == nil || *got.Output != *v.Output {
		t.Fatal(got)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "private role instruction") {
		t.Fatal(err, string(raw))
	}
	turn := r.Snapshot().Turns[0]
	if turn.Client != "Paseo · MCP" || turn.Directory != dir || turn.Task != "Check parser" || turn.Role.Reported.Model != "large" || turn.Role.Reported.Effort != "high" || turn.Role.Reported.Mode != "read-only" {
		t.Fatal(turn)
	}
	role := r.Snapshot().Roles[0].Role
	role.Enabled = false
	saveTestRole(t, r, role)
	if v := get(); len(v) != 0 {
		t.Fatal(v)
	}
	c.call("run_role", map[string]any{"roleId": "review", "task": "blocked"}, true)
	if len(r.Snapshot().Turns) != 1 {
		t.Fatal("disabled role started")
	}
}

func TestMCPRoleGroupsAndScope(t *testing.T) {
	r, _ := roleRelay(t)
	saveTestRole(t, r, Role{ID: "other", Name: "Other", Executor: "oi", Enabled: true, Approval: "manual", WhenToUse: "another opinion"})
	saveTestRole(t, r, Role{ID: "pair", Name: "Pair", Members: []string{"review", "other"}, Enabled: true, WhenToUse: "both"})
	c := openRoleMCP(t, r, "--role", "pair")
	body := c.call("list_roles", nil, false)
	if !strings.Contains(body, `"memberCount":2`) || strings.Contains(body, "review") || strings.Contains(body, "other") {
		t.Fatal(body)
	}
	c.call("run_role", map[string]any{"roleId": "review", "task": "restricted"}, true)
	c.call("run_role", map[string]any{"roleId": "pair", "task": "invalid", "waitSeconds": 31}, true)
	c.call("run_role", map[string]any{"roleId": "pair", "task": "   "}, true)
	if len(r.Snapshot().Turns) != 0 {
		t.Fatal("invalid request started work")
	}
	v := c.task("run_role", map[string]any{"roleId": "pair", "task": "two opinions"})
	if v.Status != "completed" || v.Output != nil || len(v.Members) != 2 {
		t.Fatalf("members: %+v", v)
	}
	for i, m := range v.Members {
		if m.RoleID != []string{"review", "other"}[i] || m.Output == nil || *m.Output != "review complete" {
			t.Fatal(m)
		}
	}
}

func TestMCPReviewAndTaskIsolation(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	role := saveTestRole(t, r, Role{ID: "check", Name: "Check", Enabled: true, Executor: "oi", Approval: "caller", WhenToUse: "test"})
	c := openRoleMCP(t, r)
	other := openRoleMCP(t, r)
	start := func() mcpTaskResult {
		t.Helper()
		v := c.task("run_role", map[string]any{"roleId": role.ID, "task": "read file"})
		if v.Status != "awaiting_user" || v.Message == "" {
			t.Fatal(v)
		}
		return v
	}
	v := start()
	turn := r.Snapshot().Turns[0]
	if turn.Permission == nil || len(turn.Permission.Options) != 2 {
		t.Fatal(turn)
	}
	args := map[string]any{"taskId": v.TaskID}
	other.call("wait_task", args, true)
	other.call("cancel_task", args, true)
	c.call("cancel_task", map[string]any{"taskId": turn.ID}, true)
	if err := r.Apply(Action{Action: "permission", Turn: turn.ID, Permission: turn.Permission.ID, Option: "deny-1"}); err != nil {
		t.Fatal(err)
	}
	if got := c.task("wait_task", args); got.Status != "completed" || got.Output == nil || *got.Output != "deny-1" {
		t.Fatal(got)
	}
	v = start()
	if got := c.task("cancel_task", map[string]any{"taskId": v.TaskID}); got.Status != "cancelled" {
		t.Fatal(got)
	}
	start()
	c.close()
	if got := r.Snapshot().Turns[0]; got.State != "cancelled" {
		t.Fatal("orphaned task", got)
	}
}

func TestMCPRoleProjectAndFailure(t *testing.T) {
	r, marker := roleRelay(t)
	dir := t.TempDir()
	r.mu.Lock()
	route := r.routes["oi"]
	route.Projects = []string{dir}
	r.routes["oi"] = route
	r.mu.Unlock()
	blocked := openRoleMCP(t, r, "--cwd", t.TempDir())
	if body := blocked.call("list_roles", nil, false); strings.Contains(body, "review") {
		t.Fatal(body)
	}
	args := map[string]any{"roleId": "review", "task": "do not deliver"}
	blocked.call("run_role", args, true)
	t.Setenv("ROLE_MISMATCH", "yes")
	c := openRoleMCP(t, r, "--cwd", dir)
	if got := c.call("run_role", args, true); !strings.Contains(got, "thought_level") {
		t.Fatal(got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unverified prompt delivered", err)
	}
}

func TestMCPRequiresLocalScope(t *testing.T) {
	for _, args := range [][]string{
		{"--remote", "work", "mcp"}, {"mcp", "--role", "../x"}, {"mcp", "--cwd", "."}, {"mcp", "--approval", "auto"}, {"mcp", "oi"},
	} {
		if err := runCLI(t.Context(), args, strings.NewReader(""), io.Discard, io.Discard, func(string) (string, error) { t.Fatalf("unexpected connection: %q", args); return "", nil }); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestMCPRespectsSavedApprovalAndRejectsOverrides(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	saveTestRole(t, r, Role{ID: "check", Name: "Check", Enabled: true, Executor: "oi", Approval: "auto", WhenToUse: "test"})
	c := openRoleMCP(t, r, "--role", "check", "--role", "second")
	// No caller-supplied policy, workspace or command belongs in the tool schema.
	for _, key := range []string{"approval", "cwd", "agent", "command", "model"} {
		result, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_role", Arguments: map[string]any{"roleId": "check", "task": "override", key: "auto"}})
		if err == nil && !result.IsError {
			t.Fatal("accepted override", key)
		}
	}
	if len(r.Snapshot().Turns) != 0 {
		t.Fatal("unexpected tasks")
	}
	v := c.task("run_role", map[string]any{"roleId": "check", "task": "background", "waitSeconds": 0})
	v = c.task("wait_task", map[string]any{"taskId": v.TaskID})
	if v.Status != "completed" || v.Output == nil || *v.Output != "allow-1" {
		t.Fatalf("automatic approval %+v", v)
	}
}

func TestMCPReclaimsOnlyFinishedOrExpiredHandles(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	saveTestRole(t, r, Role{ID: "check", Name: "Check", Enabled: true, Executor: "oi", Approval: "manual", WhenToUse: "test"})
	c := openRoleMCP(t, r)
	v := c.task("run_role", map[string]any{"roleId": "check", "task": "awaiting review"})
	if v.Status != "awaiting_user" {
		t.Fatal(v)
	}
	r.mu.Lock()
	var live string
	for id := range r.tasks {
		live = id
	}
	r.mu.Unlock()
	b := &roleMCP{path: r.path, tasks: map[string]*mcpHandle{v.TaskID: {id: live}}}
	for len(b.tasks) < maxStoredTasks {
		b.tasks[newID()] = &mcpHandle{id: newID(), created: time.Now()}
	}
	key, err := b.reserve(t.Context())
	if err != nil || b.tasks[key] == nil || len(b.tasks) != maxStoredTasks || b.tasks[v.TaskID] == nil {
		t.Fatal("lost live task or failed to reclaim stale handle", err)
	}
}
