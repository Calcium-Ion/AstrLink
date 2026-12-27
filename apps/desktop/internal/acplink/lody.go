package acplink

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
)

// Lody owns its workspace catalog. Keep its server ID as proof of what we
// added; a name collision must never turn into an update or a delete.
type lodyServer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Transport  string `json:"transport"`
	Configured *bool  `json:"configured"`
	Enabled    *bool  `json:"enabledByDefault"`
}

type lodyResult struct {
	OK          bool       `json:"ok"`
	WorkspaceID string     `json:"workspaceId"`
	Server      lodyServer `json:"server"`
	Removed     string     `json:"mcpServerId"`
	Synced      *bool      `json:"synced"`
}

func (c connection) lody(ctx context.Context) (ConnectionStatus, error) {
	r := c.request
	if r.Mode != "mcp" {
		return ConnectionStatus{State: "unsupported"}, nil
	}
	var list struct {
		Default    string          `json:"defaultWorkspaceId"`
		Workspaces []LodyWorkspace `json:"workspaces"`
	}
	raw, err := c.run(ctx, "lody", "workspace", "list", "--json")
	if errors.Is(err, exec.ErrNotFound) {
		return ConnectionStatus{State: "missingCLI"}, nil
	}
	if err != nil || json.Unmarshal(raw, &list) != nil || len(list.Workspaces) == 0 {
		return ConnectionStatus{State: "login"}, nil
	}
	status := ConnectionStatus{State: "workspace", Workspaces: list.Workspaces}
	selected := r.Workspace
	if selected == "" && r.Action == "status" {
		selected = list.Default
		if len(list.Workspaces) == 1 {
			selected = list.Workspaces[0].ID
		}
	}
	for _, ws := range list.Workspaces {
		if ws.ID == selected {
			status.Workspace = ws.ID
			break
		}
	}
	if status.Workspace == "" {
		return status, nil
	}

	run := func(args ...string) ([]byte, error) {
		return c.run(ctx, "lody", append(append([]string{"mcp"}, args...), "--workspace="+selected, "--json")...)
	}
	data, err := run("list", "--all-pages")
	var catalog struct {
		Servers []lodyServer `json:"servers"`
		Items   []lodyServer `json:"items"`
	}
	if err != nil || json.Unmarshal(data, &catalog) != nil || catalog.Servers == nil && catalog.Items == nil {
		status.State = "catalog"
		return status, nil
	}
	servers := catalog.Servers
	if servers == nil {
		servers = catalog.Items
	}
	path := c.receiptPath(selected)
	rec, err := readReceipt(path)
	if err != nil {
		return status, err
	}
	status.State = "ready"
	for _, server := range servers {
		if !strings.EqualFold(server.Name, c.name()) && (rec.ServerID == "" || server.ID != rec.ServerID) {
			continue
		}
		if rec.ServerID == "" || server.ID != rec.ServerID || server.Name != c.name() || server.Transport != "stdio" {
			status.State = "conflict"
			return status, nil
		}
		status.State = "connected"
		status.RoleID = rec.RoleID
		if server.Configured != nil && !*server.Configured || server.Enabled != nil && !*server.Enabled {
			status.Notice = "disabled"
		}
		if r.Action != "undo" || r.RoleID != rec.RoleID {
			return status, nil
		}
		data, err := run("remove", server.ID)
		var res lodyResult
		if err != nil || json.Unmarshal(data, &res) != nil || !res.OK || res.WorkspaceID != selected || res.Removed != server.ID {
			return status, errors.New("Lody could not confirm removal")
		}
		status.State = "ready"
		status.RoleID = ""
		status.Notice = ""
		if res.Synced != nil && !*res.Synced {
			status.Notice = "sync"
		}
		return status, clearReceipt(path)
	}
	if r.Action != "connect" {
		return status, nil
	}
	args := []string{"add", c.name(), "--default", "--command=" + c.launcher.Path}
	for _, value := range c.args() {
		args = append(args, "--arg="+value)
	}
	data, err = run(args...)
	var res lodyResult
	if err != nil || json.Unmarshal(data, &res) != nil || !res.OK || res.WorkspaceID != selected ||
		res.Server.ID == "" || res.Server.Name != c.name() || res.Server.Transport != "stdio" {
		return status, errors.New("Lody could not confirm setup")
	}
	if err := saveReceipt(path, receipt{RoleID: r.RoleID, ServerID: res.Server.ID}); err != nil {
		_, _ = run("remove", res.Server.ID)
		return status, err
	}
	status.State = "connected"
	status.RoleID = r.RoleID
	if res.Synced != nil && !*res.Synced {
		status.Notice = "sync"
	}
	return status, nil
}
