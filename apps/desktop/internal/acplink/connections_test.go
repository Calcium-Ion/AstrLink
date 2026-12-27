package acplink

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func connectionFixture(t *testing.T, client, mode string) connection {
	t.Helper()
	home := filepath.Join(t.TempDir(), "User Home")
	t.Setenv("T3CODE_HOME", "")
	t.Setenv("PASEO_HOME", "")
	t.Setenv("CODEX_HOME", "")
	return connection{home: home, launcher: testLauncher(t, home), roleName: "Review", request: ConnectionRequest{Client: client, Mode: mode, RoleID: "review", Action: "connect"},
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "paseo" || !slices.Equal(args, []string{"reload"}) {
				t.Fatalf("unexpected client command %s %v", name, args)
			}
			return nil, nil
		}}
}

func applyConnection(t *testing.T, c connection, action, state string) ConnectionStatus {
	t.Helper()
	c.request.Action = action
	if err := c.request.Validate(); err != nil {
		t.Fatal(err)
	}
	got, err := c.configure(t.Context())
	if err != nil || got.State != state {
		t.Fatalf("%s got %+v, %v, want %s", action, got, err, state)
	}
	return got
}

func configText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeClientFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionSettingsAndUndo(t *testing.T) {
	for _, tc := range []struct {
		client, mode, provider, original string
	}{
		{"t3_code", "mcp", "", "{\"mcpServers\":{\"other\":{\"command\":\"hello\"}},\"theme\":\"dark\"}\n"},
		{"t3_code", "acp", "", "{\"providerInstances\":{\"other\":{\"driver\":\"codex\"}}}"},
		{"paseo", "acp", "", "{\"agents\":{\"providers\":{\"other\":{\"extends\":\"acp\"}}}}"},
		{"paseo", "mcp", "codex", "# keep me\n[mcp_servers.other]\ncommand = 'hello'\n"},
		{"paseo", "mcp", "claude", "{\"mcpServers\":{\"other\":{\"command\":\"hello\"}}}"},
	} {
		t.Run(tc.client+"-"+tc.mode+tc.provider, func(t *testing.T) {
			c := connectionFixture(t, tc.client, tc.mode)
			if tc.provider != "" {
				c.request.Provider = tc.provider
				applyConnection(t, c, "status", "project")
				c.request.Project = filepath.Join(c.home, "Project A")
				if err := os.Mkdir(c.request.Project, 0700); err != nil {
					t.Fatal(err)
				}
			}
			entry, err := c.fileEntry()
			if err != nil {
				t.Fatal(err)
			}
			writeClientFile(t, entry.path, tc.original)
			applyConnection(t, c, "status", "ready")
			if _, err := os.Stat(c.receiptPath(entry.path)); !os.IsNotExist(err) {
				t.Fatal("status wrote a receipt")
			}
			applyConnection(t, c, "connect", "connected")
			installed := configText(t, entry.path)
			if !strings.Contains(installed, "other") {
				t.Fatalf("lost prior settings: %s", installed)
			}
			var doc map[string]any
			if tc.provider == "codex" {
				if !strings.Contains(installed, "# keep me") {
					t.Fatal("removed existing comment")
				}
				err = toml.Unmarshal([]byte(installed), &doc)
			} else {
				err = json.Unmarshal([]byte(installed), &doc)
			}
			if err != nil {
				t.Fatalf("%s: %v", installed, err)
			}
			args := []any{"--instance", "default", "mcp", "--role", "review"}
			if tc.mode == "acp" {
				args[2] = "stdio"
			}
			if tc.provider != "" {
				args = append(args, "--cwd", c.request.Project)
			}
			get := func(parent string) map[string]any { return doc[parent].(map[string]any)["acp-link"].(map[string]any) }
			var got any
			switch {
			case tc.mode == "acp" && tc.client == "t3_code":
				v := get("providerInstances")
				cfg := v["config"].(map[string]any)
				if v["driver"] != "acpRegistry" || v["enabled"] != true || cfg["source"] != "local" || cfg["commandPath"] != c.launcher.Path {
					t.Fatal(v)
				}
				got = cfg["commandArgs"]
			case tc.mode == "acp":
				doc = doc["agents"].(map[string]any)
				v := get("providers")
				if v["extends"] != "acp" {
					t.Fatal(v)
				}
				got = v["command"]
				args = append([]any{c.launcher.Path}, args...)
			default:
				v := get(entry.parent)
				if v["command"] != c.launcher.Path || tc.provider == "claude" && v["type"] != "stdio" {
					t.Fatal(v)
				}
				got = v["args"]
			}
			if !reflect.DeepEqual(got, args) {
				t.Fatalf("unexpected args: %#v vs %#v", got, args)
			}
			if got := applyConnection(t, c, "status", "connected"); got.RoleID != "review" {
				t.Fatal(got)
			}
			applyConnection(t, c, "connect", "connected")
			if again := configText(t, entry.path); again != installed {
				t.Fatal("duplicate install changed config")
			}
			c.request.RoleID = "another"
			applyConnection(t, c, "undo", "connected")
			c.request.RoleID = "review"
			applyConnection(t, c, "undo", "ready")
			if got := configText(t, entry.path); got != tc.original {
				t.Fatalf("inexact restore %q", got)
			}
			applyConnection(t, c, "connect", "connected")
			writeClientFile(t, entry.path, strings.Replace(installed, "other", "later", 1))
			applyConnection(t, c, "undo", "ready")
			if got := configText(t, entry.path); !strings.Contains(got, "later") || strings.Contains(got, "acp-link") {
				t.Fatalf("clobbered edits: %s", got)
			}
		})
	}
}

func TestConnectionRefusesConflictsAndInvalidFiles(t *testing.T) {
	c := connectionFixture(t, "t3_code", "mcp")
	c.launcher.Instance = "dev"
	t.Setenv("T3CODE_HOME", filepath.Join(c.home, "custom"))
	path := filepath.Join(c.home, "custom", "userdata", "settings.json")
	applyConnection(t, c, "connect", "connected")
	if !strings.Contains(configText(t, path), "acp-link-dev") {
		t.Fatal("missing dev entry")
	}
	applyConnection(t, c, "undo", "ready")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("did not undo new file")
	}
	original := "{\"mcpServers\":{\"acp-link-dev\":{\"command\":\"other\"}}}"
	writeClientFile(t, path, original)
	for _, action := range []string{"status", "connect", "undo"} {
		applyConnection(t, c, action, "conflict")
	}
	if configText(t, path) != original {
		t.Fatal("overwrote unmanaged entry")
	}
	for _, bad := range []string{"[", `{"mcpServers":42}`} {
		writeClientFile(t, path, bad)
		applyConnection(t, c, "connect", "invalid")
		if configText(t, path) != bad {
			t.Fatal("overwrote invalid config")
		}
	}
	writeClientFile(t, path, "{}")
	applyConnection(t, c, "connect", "connected")
	changed := strings.Replace(configText(t, path), "review", "changed", 1)
	writeClientFile(t, path, changed)
	applyConnection(t, c, "undo", "conflict")
	if configText(t, path) != changed {
		t.Fatal("overwrote modified settings")
	}
}

func TestConnectionPaseoReloadAndProjectGuard(t *testing.T) {
	c := connectionFixture(t, "paseo", "acp")
	c.run = func(context.Context, string, ...string) ([]byte, error) { return nil, exec.ErrNotFound }
	if got := applyConnection(t, c, "connect", "connected"); got.Notice != "restart" {
		t.Fatal(got)
	}
	c.request.Mode = "mcp"
	c.request.Provider = "codex"
	c.request.Project = c.home
	if _, err := c.configure(t.Context()); err == nil {
		t.Fatal("global Codex settings selected as project")
	}
	c.request.Project = t.TempDir()
	if err := os.Symlink(c.home, filepath.Join(c.request.Project, ".codex")); err != nil {
		t.Skip(err)
	}
	if _, err := c.configure(t.Context()); err == nil {
		t.Fatal("followed project symlink")
	}
}

func TestConnectionResolution(t *testing.T) {
	catalog := json.RawMessage(`{"agents":[{"id":"local","enabled":true,"available":true},{"id":"scoped","enabled":true,"available":true,"projects":["/only"]}],"roles":[{"id":"review","name":"Reviewer","executor":"local","enabled":true,"available":true},{"id":"team","name":"Group","members":["review","second"],"enabled":true,"available":true},{"id":"private","name":"Scoped","executor":"scoped","enabled":true,"available":true},{"id":"off","enabled":false,"available":true}]}`)
	r := ConnectionRequest{Mode: "acp", Client: "t3_code", Action: "connect", RoleID: "review"}
	if name, err := r.ResolveRole(catalog); err != nil || name != "Reviewer" {
		t.Fatal(name, err)
	}
	for _, id := range []string{"", "missing", "off", "team", "private", "--arg"} {
		r.RoleID = id
		if _, err := r.ResolveRole(catalog); !errors.Is(err, errUnavailable) {
			t.Fatal(id)
		}
	}
	r.RoleID = "team"
	r.Mode = "mcp"
	if name, err := r.ResolveRole(catalog); err != nil || name != "Group" {
		t.Fatal(name, err)
	}
	r.Client = "paseo"
	r.Project = "relative"
	r.Provider = "codex"
	if r.Validate() == nil {
		t.Fatal("relative project accepted")
	}
}

func TestLodyWorkspaceAddAndOwnedUndo(t *testing.T) {
	c := connectionFixture(t, "lody", "mcp")
	var servers []lodyServer
	var changes []string
	c.run = func(_ context.Context, client string, args ...string) ([]byte, error) {
		if client != "lody" || !slices.Contains(args, "--json") {
			t.Fatal(client, args)
		}
		if args[0] == "workspace" {
			return []byte(`{"defaultWorkspaceId":"private","workspaces":[{"id":"team","name":"Team"},{"id":"private","name":"Private"}]}`), nil
		}
		if args[0] != "mcp" || !slices.Contains(args, "--workspace=private") {
			t.Fatal(args)
		}
		switch args[1] {
		case "list":
			return json.Marshal(map[string]any{"servers": append([]lodyServer{}, servers...)})
		case "add":
			if !slices.Equal(args, []string{"mcp", "add", "acp-link", "--default", "--command=" + c.launcher.Path, "--arg=--instance", "--arg=default", "--arg=mcp", "--arg=--role", "--arg=review", "--workspace=private", "--json"}) {
				t.Fatal(args)
			}
			changes = append(changes, "add")
			servers = []lodyServer{{ID: "managed", Name: "acp-link", Transport: "stdio"}}
			return []byte(`{"ok":true,"workspaceId":"private","server":{"id":"managed","name":"acp-link","transport":"stdio"},"synced":false}`), nil
		case "remove":
			if args[2] != "managed" {
				t.Fatal(args)
			}
			servers = nil
			changes = append(changes, "remove")
			return []byte(`{"ok":true,"workspaceId":"private","mcpServerId":"managed","synced":true}`), nil
		}
		t.Fatal(args)
		return nil, nil
	}
	got := applyConnection(t, c, "status", "ready")
	if got.Workspace != "private" || len(got.Workspaces) != 2 {
		t.Fatal(got)
	}
	c.request.Workspace = "unknown"
	applyConnection(t, c, "connect", "workspace")
	c.request.Workspace = got.Workspace
	if got := applyConnection(t, c, "connect", "connected"); got.Notice != "sync" {
		t.Fatal(got)
	}
	applyConnection(t, c, "connect", "connected")
	applyConnection(t, c, "status", "connected")
	servers[0].ID = "somebody-else"
	applyConnection(t, c, "undo", "conflict")
	servers[0].ID = "managed"
	applyConnection(t, c, "undo", "ready")
	applyConnection(t, c, "status", "ready")
	if !slices.Equal(changes, []string{"add", "remove"}) {
		t.Fatal(changes)
	}
}

func TestUndetectedClients(t *testing.T) {
	for _, client := range []string{"lody", "t3_code", "paseo"} {
		for _, mode := range []string{"mcp", "acp"} {
			t.Run(client+"-"+mode, func(t *testing.T) {
				c := connectionFixture(t, client, mode)
				check := func(action, want string) {
					t.Helper()
					r := c.request
					r.Action = action
					if err := r.Validate(); err != nil {
						t.Fatal(err)
					}
					got, err := r.WithoutClient(c.home, c.launcher)
					if err != nil || got.State != want || got.Notice != "" {
						t.Fatalf("%s got %+v, %v, want %s", action, got, err, want)
					}
				}
				if client == "paseo" && mode == "mcp" {
					c.request.Provider = "codex"
					check("status", "missing")
					c.request.Project = t.TempDir()
				}
				check("status", "missing")
				if client == "lody" {
					return
				}
				check("connect", "missing")
				entry, err := c.fileEntry()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(entry.path); !os.IsNotExist(err) {
					t.Fatal("created settings without a client")
				}
				applyConnection(t, c, "connect", "connected")
				check("status", "connected")
				check("undo", "missing")
				check("status", "missing")
				if _, err := os.Stat(entry.path); !os.IsNotExist(err) {
					t.Fatal("undo did not remove managed settings")
				}
			})
		}
	}
}

func TestLodyMissingOrUnavailable(t *testing.T) {
	c := connectionFixture(t, "lody", "mcp")
	c.run = func(context.Context, string, ...string) ([]byte, error) { return nil, exec.ErrNotFound }
	applyConnection(t, c, "status", "missingCLI")
	c.run = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("private account details")
	}
	applyConnection(t, c, "status", "login")
	c.request.Mode = "acp"
	if c.request.Validate() == nil {
		t.Fatal("unsupported write accepted")
	}
	applyConnection(t, c, "status", "unsupported")
}
