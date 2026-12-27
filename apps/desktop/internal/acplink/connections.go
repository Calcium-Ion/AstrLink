package acplink

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
)

// ConnectionRequest selects one named role. Paths to user settings, commands
// and arguments are always determined by the native host.
type ConnectionRequest struct {
	Client    string `json:"client"`
	Action    string `json:"action"`
	Mode      string `json:"mode"`
	RoleID    string `json:"roleId,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Project   string `json:"project,omitempty"`
	Provider  string `json:"provider,omitempty"`
}

type LodyWorkspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ConnectionStatus describes saved settings, not a live agent session.
type ConnectionStatus struct {
	State      string          `json:"state"`
	RoleID     string          `json:"roleId,omitempty"`
	Workspace  string          `json:"workspace,omitempty"`
	Workspaces []LodyWorkspace `json:"workspaces,omitempty"`
	Notice     string          `json:"notice,omitempty"`
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var errUnavailable = errors.New("ACP Link role unavailable")

// ResolveRole rechecks Core's current catalog at the time of installation.
// Never send saved instructions, the executor command or its environment to a client.
func (r ConnectionRequest) ResolveRole(raw json.RawMessage) (string, error) {
	var catalog struct {
		Roles []struct {
			ID, Name, Executor string
			Enabled, Available bool
			Members            []string
		}
		Agents []struct {
			ID                 string
			Enabled, Available bool
			Projects           []string
			Probe              *struct{ State string }
		}
	}
	if !validID.MatchString(r.RoleID) || json.Unmarshal(raw, &catalog) != nil {
		return "", errUnavailable
	}
	for _, role := range catalog.Roles {
		if role.ID != r.RoleID || !role.Enabled || !role.Available {
			continue
		}
		if r.Mode == "mcp" {
			return role.Name, nil
		}
		if len(role.Members) > 0 {
			break
		}
		for _, agent := range catalog.Agents {
			if agent.ID == role.Executor && agent.Enabled && agent.Available && len(agent.Projects) == 0 && (agent.Probe == nil || agent.Probe.State == "ok") {
				return role.Name, nil
			}
		}
	}
	return "", errUnavailable
}

func (r ConnectionRequest) Validate() error {
	if !slices.Contains([]string{"status", "connect", "undo"}, r.Action) ||
		!slices.Contains([]string{"lody", "t3_code", "paseo"}, r.Client) ||
		!slices.Contains([]string{"acp", "mcp"}, r.Mode) ||
		(r.Action != "status" && !validID.MatchString(r.RoleID)) {
		return errors.New("invalid ACP Link connection request")
	}
	if r.Client == "lody" && r.Mode == "acp" && r.Action != "status" {
		return errors.New("Lody does not accept a custom ACP command through its CLI")
	}
	if r.Client == "paseo" && r.Mode == "mcp" {
		if (r.Provider != "codex" && r.Provider != "claude") || (r.Project == "" && r.Action != "status") ||
			(r.Project != "" && !filepath.IsAbs(r.Project)) {
			return errors.New("invalid Paseo project or provider")
		}
	} else if r.Project != "" || r.Provider != "" {
		return errors.New("unexpected ACP Link project")
	}
	if r.Workspace != "" && r.Client != "lody" {
		return errors.New("unexpected workspace")
	}
	return nil
}

type connection struct {
	home     string
	launcher StdioLauncher
	request  ConnectionRequest
	roleName string
	run      func(context.Context, string, ...string) ([]byte, error)
}

func (c connection) name() string {
	if c.launcher.Instance == "dev" {
		return "acp-link-dev"
	}
	return "acp-link"
}

func (c connection) args() []string {
	mode := "mcp"
	if c.request.Mode == "acp" {
		mode = "stdio"
	}
	args := []string{"--instance", c.launcher.Instance, mode, "--role", c.request.RoleID}
	if c.request.Project != "" {
		args = append(args, "--cwd", c.request.Project)
	}
	return args
}

// All receipts stay in the operator's home, including backups of project
// settings. No backup containing someone else's keys enters a repository.
type receipt struct {
	RoleID   string `json:"roleId"`
	ServerID string `json:"serverId,omitempty"`
	Entry    string `json:"entry,omitempty"`
	Original string `json:"original,omitempty"`
	Created  bool   `json:"created,omitempty"`
	Written  string `json:"written,omitempty"`
}

func digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func (c connection) receiptPath(scope string) string {
	key := c.launcher.Instance + "\x00" + c.request.Client + "\x00" + c.request.Mode + "\x00" + scope
	return filepath.Join(agents.AstrlinkHome(c.home), "acp", "connections", digest(key)+".json")
}

func readReceipt(path string) (receipt, error) {
	var rec receipt
	raw, exists, err := agents.ReadOptional(path)
	if err != nil || !exists {
		return rec, err
	}
	if json.Unmarshal([]byte(raw), &rec) != nil || !validID.MatchString(rec.RoleID) {
		return receipt{}, errors.New("invalid ACP Link connection record")
	}
	return rec, nil
}

func saveReceipt(path string, rec receipt) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return agents.WriteText(path, string(data), agents.WriteOptions{Secret: true})
}

func clearReceipt(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

var changes sync.Mutex

// WithoutClient allows inspection and undo of a saved connection after an
// uninstall, without creating settings or trying to reload the missing app.
func (r ConnectionRequest) WithoutClient(home string, launcher StdioLauncher) (ConnectionStatus, error) {
	missing := ConnectionStatus{State: "missing"}
	if r.Action == "connect" || r.Client == "lody" || (r.Client == "paseo" && r.Mode == "mcp" && r.Project == "") {
		return missing, nil
	}
	c := connection{home: home, launcher: launcher, request: r}
	e, err := c.fileEntry()
	if err != nil || !isFile(c.receiptPath(e.path)) || !isFile(e.path) {
		return missing, nil
	}
	status, _, err := c.editFile()
	if err == nil && status.State == "ready" {
		return missing, nil
	}
	return status, err
}

// Configure connects or undoes a single client. Reading status never installs
// the launcher, creates files, or reloads any application.
func Configure(ctx context.Context, home string, launcher StdioLauncher, r ConnectionRequest, roleName string) (ConnectionStatus, error) {
	if err := r.Validate(); err != nil {
		return ConnectionStatus{}, err
	}
	c := connection{home: home, launcher: launcher, request: r, roleName: roleName, run: agents.ClientOutput}
	return c.configure(ctx)
}

func (c connection) configure(ctx context.Context) (ConnectionStatus, error) {
	if c.request.Action != "status" {
		changes.Lock()
		defer changes.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return ConnectionStatus{}, err
	}
	if c.request.Client == "lody" {
		return c.lody(ctx)
	}
	if c.request.Client == "paseo" && c.request.Mode == "mcp" && c.request.Project == "" {
		return ConnectionStatus{State: "project"}, nil
	}
	status, changed, err := c.editFile()
	if err == nil && changed && c.request.Client == "paseo" && c.request.Mode == "acp" {
		if _, err := c.run(ctx, "paseo", "reload"); err != nil {
			status.Notice = "restart"
		}
	}
	return status, err
}
