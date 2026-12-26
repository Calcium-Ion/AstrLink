package acprelay

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/QuantumNous/astrlink/core/internal/buildinfo"
)

// Each stdio process exposes only role delegation for one local instance and
// working directory. Neither is a model-controlled tool argument.
type roleMCP struct {
	path, dir string
	allowed   map[string]bool

	mu    sync.Mutex
	tasks map[string]*mcpHandle
}

type mcpHandle struct {
	id      string // private relay task ID, never returned to the MCP peer
	created time.Time
	cursor  string
	done    bool
}

type mcpWriter struct{ io.Writer }

func (mcpWriter) Close() error { return nil }

func runMCP(ctx context.Context, args []string, instance string, input io.Reader, output, log io.Writer, find func(string) (string, error)) error {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(log)
	b := &roleMCP{allowed: make(map[string]bool), tasks: make(map[string]*mcpHandle)}
	flags.StringVar(&b.dir, "cwd", "", "absolute working directory (defaults to the current directory)")
	flags.Func("role", "expose only this role or group (repeatable)", func(id string) error {
		if !routeID.MatchString(id) {
			return errors.New("invalid role ID")
		}
		b.allowed[id] = true
		return nil
	})
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	if b.dir == "" {
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		b.dir = dir
	}
	if stat, err := os.Stat(b.dir); !filepath.IsAbs(b.dir) || err != nil || !stat.IsDir() {
		return errors.New("MCP working directory must be an existing absolute directory")
	}
	// Pin the instance, but read its descriptor anew after a Core restart.
	if instance == "" {
		instance = "default"
	}
	path, err := find(instance)
	if err != nil {
		return err
	}
	b.path = path
	reader, ok := input.(io.ReadCloser)
	if !ok {
		reader = io.NopCloser(input)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "acp-link", Title: "ACP Link", Version: buildinfo.Version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{},
		Instructions: "Use list_roles to choose a role, then run_role once per task. For running or awaiting_user, keep the taskId and call wait_task on this connection. Ask the user to review pending permissions in ACP Link. Closing this server cancels unfinished tasks.",
	})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_roles", Annotations: readOnly,
		Description: "List enabled ACP Link roles and parallel groups available in this workspace, with their intended uses.",
	}, b.listRoles)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "run_role",
		Description: "Delegate a task to a saved role or group. Agents may use tools and change files. Returns the result or a taskId to wait on.",
	}, b.runRole)
	mcp.AddTool(server, &mcp.Tool{
		Name: "wait_task", Annotations: readOnly,
		Description: "Wait for a task started on this MCP connection. Returns current status and the final output when ready.",
	}, b.waitTask)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "cancel_task",
		Description: "Cancel a running task or group started on this MCP connection.",
	}, b.cancelTask)
	defer b.close()
	return server.Run(ctx, &mcp.IOTransport{Reader: reader, Writer: mcpWriter{output}, MaxLineLength: helloLimit})
}

func (b *roleMCP) call(ctx context.Context, h hello) (reply, error) {
	if err := ctx.Err(); err != nil {
		return reply{}, err
	}
	conn, _, answer, err := dialContext(ctx, b.path, h)
	if err != nil {
		var pathErr *os.PathError
		var netErr *net.OpError
		if errors.As(err, &pathErr) || errors.As(err, &netErr) {
			return reply{}, errors.New("ACP Link unavailable. Check that the selected desktop instance is running")
		}
		return answer, err
	}
	conn.Close()
	return answer, nil
}

type mcpRole struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	WhenToUse   string `json:"whenToUse"`
	MemberCount int    `json:"memberCount,omitempty"`
}
type mcpCatalog struct {
	Roles []mcpRole `json:"roles"`
}

func (b *roleMCP) permits(id string) bool {
	return routeID.MatchString(id) && (len(b.allowed) == 0 || b.allowed[id])
}

func (b *roleMCP) listRoles(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, mcpCatalog, error) {
	answer, err := b.call(ctx, hello{Mode: "config", Directory: b.dir, Config: &configRequest{Resource: "role", Operation: "list"}})
	if err != nil {
		return nil, mcpCatalog{}, err
	}
	var views []RoleView
	if json.Unmarshal(answer.Config, &views) != nil {
		return nil, mcpCatalog{}, errors.New("invalid role catalog")
	}
	list := mcpCatalog{Roles: []mcpRole{}}
	for _, v := range views {
		if v.Enabled && v.Available && b.permits(v.ID) {
			list.Roles = append(list.Roles, mcpRole{ID: v.ID, Name: v.Name, WhenToUse: v.WhenToUse, MemberCount: len(v.Members)})
		}
	}
	return nil, list, nil
}

type mcpRunInput struct {
	RoleID      string `json:"roleId" jsonschema:"Role or group ID from list_roles"`
	Task        string `json:"task" jsonschema:"Complete task for the selected role in this workspace"`
	WaitSeconds *int   `json:"waitSeconds,omitempty" jsonschema:"Seconds to wait (0 to 30, default 20). Use 0 to start in the background."`
}
type mcpWaitInput struct {
	TaskID      string `json:"taskId" jsonschema:"Task ID returned by run_role on this connection"`
	WaitSeconds *int   `json:"waitSeconds,omitempty" jsonschema:"Seconds to wait (0 to 30, default 20). Use 0 for an immediate status check."`
}
type mcpCancelInput struct {
	TaskID string `json:"taskId" jsonschema:"Task ID returned by run_role on this connection"`
}

type mcpTaskResult struct {
	TaskID  string            `json:"taskId"`
	Status  string            `json:"status"`
	RoleID  string            `json:"roleId"`
	Output  *string           `json:"output,omitempty"`
	Error   string            `json:"error,omitempty"`
	Message string            `json:"message,omitempty"`
	Members []mcpMemberResult `json:"members,omitempty"`
}
type mcpMemberResult struct {
	RoleID string  `json:"roleId"`
	Status string  `json:"status"`
	Output *string `json:"output,omitempty"`
	Error  string  `json:"error,omitempty"`
}

func mcpWait(seconds *int) (int, error) {
	if seconds == nil {
		return 20, nil
	}
	if *seconds < 0 || *seconds > 30 {
		return 0, errors.New("waitSeconds must be between 0 and 30")
	}
	return *seconds, nil
}

func (b *roleMCP) runRole(ctx context.Context, request *mcp.CallToolRequest, in mcpRunInput) (*mcp.CallToolResult, mcpTaskResult, error) {
	seconds, err := mcpWait(in.WaitSeconds)
	if err != nil {
		return nil, mcpTaskResult{}, err
	}
	if !b.permits(in.RoleID) {
		return nil, mcpTaskResult{}, errors.New("role unavailable on this MCP server")
	}
	if strings.TrimSpace(in.Task) == "" {
		return nil, mcpTaskResult{}, errors.New("task is required")
	}
	client := "MCP"
	if info := request.ClientInfo(); info != nil {
		if name := optionText(info.Name, 56); name != "" {
			client = name + " · MCP"
		}
	}
	// No caller approval channel. Only the operator's saved automatic
	// policy can allow a tool without review in the desktop.
	h := hello{Mode: "start", Client: client, Role: &RoleRequest{ID: in.RoleID}, Directory: b.dir, Task: in.Task}
	if data, err := json.Marshal(h); err != nil || len(data)+64 > helloLimit {
		return nil, mcpTaskResult{}, errors.New("task exceeds the relay request limit")
	}
	key, err := b.reserve(ctx)
	if err != nil {
		return nil, mcpTaskResult{}, err
	}
	// Finish the short admission exchange even on cancellation. Otherwise
	// a task may be admitted without us ever learning its handle.
	answer, err := b.call(context.WithoutCancel(ctx), h)
	if err == nil && (answer.Task == nil || !validHandle(answer.Task.ID)) {
		err = errors.New("relay did not return a task")
	}
	b.mu.Lock()
	if err != nil {
		delete(b.tasks, key)
		b.mu.Unlock()
		return nil, mcpTaskResult{}, err
	}
	b.tasks[key].id = answer.Task.ID
	b.mu.Unlock()
	result, out, err := b.query(ctx, key, "wait", seconds)
	if err != nil || ctx.Err() != nil {
		// The caller has no handle to resume this task if the first poll
		// failed or the initial tool call was cancelled.
		b.stop(answer.Task.ID)
		b.mu.Lock()
		delete(b.tasks, key)
		b.mu.Unlock()
	}
	return result, out, err
}

func (b *roleMCP) waitTask(ctx context.Context, _ *mcp.CallToolRequest, in mcpWaitInput) (*mcp.CallToolResult, mcpTaskResult, error) {
	seconds, err := mcpWait(in.WaitSeconds)
	if err != nil {
		return nil, mcpTaskResult{}, err
	}
	return b.query(ctx, in.TaskID, "wait", seconds)
}

func (b *roleMCP) cancelTask(ctx context.Context, _ *mcp.CallToolRequest, in mcpCancelInput) (*mcp.CallToolResult, mcpTaskResult, error) {
	return b.query(ctx, in.TaskID, "cancel", 0)
}

func (b *roleMCP) query(ctx context.Context, key, mode string, seconds int) (*mcp.CallToolResult, mcpTaskResult, error) {
	b.mu.Lock()
	handle := b.tasks[key]
	if handle == nil || handle.id == "" {
		b.mu.Unlock()
		return nil, mcpTaskResult{}, errors.New("unknown task on this MCP connection")
	}
	h := hello{Mode: mode, TaskID: handle.id, Timeout: seconds, After: handle.cursor}
	b.mu.Unlock()
	if mode == "wait" && seconds == 0 {
		h.Mode = "status"
	}
	answer, err := b.call(ctx, h)
	if err == nil && answer.Task != nil && answer.Task.Status == "completed" {
		answer, err = b.call(ctx, hello{Mode: "result", TaskID: h.TaskID})
	}
	if err != nil {
		return nil, mcpTaskResult{}, err
	}
	v := answer.Task
	if v == nil || v.Role == nil {
		return nil, mcpTaskResult{}, errors.New("missing role task response")
	}
	b.mu.Lock()
	handle.cursor = v.Cursor
	if terminalMCPStatus(v.Status) {
		handle.done = true
	}
	b.mu.Unlock()

	// Project only the public result. Never forward the relay's task ID,
	// approval details, session ID, or execution settings.
	out := mcpTaskResult{TaskID: key, RoleID: v.Role.ID, Status: v.Status, Error: v.Failure}
	switch v.Status {
	case "awaiting_user":
		out.Message = "Ask the user to review the tool request in ACP Link → Tasks, then call wait_task."
	case "running":
		out.Message = "Call wait_task with this taskId to continue."
	}
	if len(v.Members) == 0 {
		out.Output = v.Output
	}
	for _, m := range v.Members {
		member := mcpMemberResult{RoleID: m.RoleID, Status: m.Status, Output: m.Output, Error: m.Failure}
		if m.Oversized {
			member.Error = "Output exceeds 1 MiB. See ACP Link task details."
		}
		out.Members = append(out.Members, member)
	}
	if v.Status == "failed" {
		// The SDK skips its normal output encoding for tool errors.
		body, err := json.Marshal(out)
		if err != nil {
			return nil, mcpTaskResult{}, err
		}
		return &mcp.CallToolResult{
			IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(body)}},
			StructuredContent: out,
		}, out, nil
	}
	return nil, out, nil
}

// Reserve a handle before launching. An older background task may still be
// running while many newer ones have finished without a follow-up wait.
func (b *roleMCP) reserve(ctx context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tasks) >= maxStoredTasks {
		var oldest string
		for key, task := range b.tasks {
			if task.done && (oldest == "" || task.created.Before(b.tasks[oldest].created)) {
				oldest = key
			}
		}
		if oldest == "" {
			// Only a completed or expired handle may be reclaimed. A lost
			// connection to Core is not evidence that a task has finished.
			for key, task := range maps.Clone(b.tasks) {
				if task.id == "" {
					continue
				}
				// Keep wait and cancel responsive during a relay round trip.
				b.mu.Unlock()
				status, err := b.call(ctx, hello{Mode: "status", TaskID: task.id})
				b.mu.Lock()
				if len(b.tasks) < maxStoredTasks {
					break
				}
				if b.tasks[key] != task {
					continue
				}
				if err != nil && status.Error == "" {
					return "", err
				}
				if status.Error != "" || status.Task != nil && terminalMCPStatus(status.Task.Status) {
					oldest = key
					break
				}
			}
		}
		if oldest != "" {
			delete(b.tasks, oldest)
		} else if len(b.tasks) >= maxStoredTasks {
			return "", errors.New("too many active MCP tasks")
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := newID()
	b.tasks[key] = &mcpHandle{created: time.Now()}
	return key, nil
}

func terminalMCPStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

func (b *roleMCP) stop(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = b.call(ctx, hello{Mode: "cancel", TaskID: id})
}

func (b *roleMCP) close() {
	var wg sync.WaitGroup
	b.mu.Lock()
	for _, task := range b.tasks {
		if !task.done && task.id != "" {
			wg.Go(func() { b.stop(task.id) })
		}
	}
	b.mu.Unlock()
	wg.Wait()
}
