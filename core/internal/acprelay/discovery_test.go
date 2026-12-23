package acprelay

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDetectClientAndACPLauncherIndependently(t *testing.T) {
	store := newAdapterStore(t.TempDir())
	available := map[string]string{"codex": "/cli/codex", "claude-agent-acp": "/bin/claude-agent-acp", "pi-acp": "/bin/pi-acp", "oi": "/bin/oi"}
	available["agy"] = "/cli/agy"
	available["dim"] = "/cli/dim"
	available["dsh"] = "/cli/dsh"
	locate := func(name string) string { return available[name] }
	scan := func() map[string]Candidate {
		result := map[string]Candidate{}
		for _, c := range discover(locate, store) {
			result[c.ID] = c
		}
		return result
	}
	found := scan()
	if c := found["codex"]; !c.Available || !c.NeedsAdapter || c.Path != "" || c.ClientPath != "/cli/codex" {
		t.Fatalf("plain Codex CLI: %+v", c)
	}
	if c := found["claude"]; !c.Available || c.ClientPath != "" || c.NeedsAdapter {
		t.Fatalf("standalone Claude adapter: %+v", c)
	}
	if c := found["pi"]; c.Available || c.Path == "" || !c.RequiresClient {
		t.Fatalf("Pi missing its underlying CLI: %+v", c)
	}
	if c := found["oi"]; !c.Available || c.NeedsAdapter || !slices.Equal(c.Args, []string{"rpc"}) {
		t.Fatalf("native oi: %+v", c)
	}
	if c := found["antigravity"]; !c.Available || c.NeedsAdapter || c.Path != available["agy"] || !slices.Equal(c.Args, []string{"acp"}) {
		t.Fatalf("native agy: %+v", c)
	}
	if c := found["dimagent"]; !c.Available || c.NeedsAdapter || c.Path != available["dim"] || !slices.Equal(c.Args, []string{"acp"}) {
		t.Fatalf("native DimAgent: %+v", c)
	}
	if c := found["deepseek_harness"]; !c.Available || c.NeedsAdapter || c.Path != available["dsh"] || !slices.Equal(c.Args, []string{"--profile", "acp"}) {
		t.Fatalf("native DeepSeek Harness: %+v", c)
	}
	available["pi"] = "/cli/pi"
	available["codex-acp"] = "/bin/codex-acp"
	found = scan()
	for _, id := range []string{"codex", "pi"} {
		if c := found[id]; !c.Available || c.NeedsAdapter {
			t.Fatalf("installed %s: %+v", id, c)
		}
	}
	route := Route{Managed: true, ClientID: "codex", Command: "codex-acp"}
	launch, ok := route.resolve(locate, store)
	if !ok || launch.env["CODEX_PATH"] != "/cli/codex" {
		t.Fatalf("local binding: %+v", launch)
	}
	delete(available, "pi-acp")
	if c := scan()["pi"]; !c.Available || !c.NeedsAdapter || c.ClientPath == "" {
		t.Fatalf("Pi with no package manager: %+v", c)
	}
	if files, err := os.ReadDir(store.root); err != nil || len(files) != 0 {
		t.Fatalf("scanning wrote to cache: %v %v", files, err)
	}
}

func TestRescanDetectsNewProgramsWithoutPublishing(t *testing.T) {
	r := emptyRelay(t)
	installed := false
	path := filepath.Join(t.TempDir(), "codex-acp")
	r.locate = func(cmd string) string {
		if installed && cmd == "codex-acp" {
			return path
		}
		return ""
	}
	ready := func() bool {
		for _, c := range r.Snapshot().Candidates {
			if c.ID == "codex" {
				return c.Available
			}
		}
		t.Fatal("missing preset")
		return false
	}
	if ready() {
		t.Fatal("unexpected launcher")
	}
	installed = true
	if err := r.Apply(Action{Action: "rescan"}); err != nil {
		t.Fatal(err)
	}
	if !ready() || len(r.destinations()) != 0 {
		t.Fatal("rescan should discover without publishing")
	}
}

func TestRetiredClientKeepsPublishedRoutesUsable(t *testing.T) {
	r := emptyRelay(t)
	old := Route{ID: "review", ClientID: "retired", Name: "Review", Command: os.Args[0], Args: []string{"one arg"}, Enabled: true}
	if err := r.saveRoutes(map[string]Route{old.ID: old}); err != nil {
		t.Fatal(err)
	}
	stored, err := loadCatalog(r.settings, r.cipher)
	if err != nil {
		t.Fatal(err)
	}
	launch, ok := stored[old.ID].launch(r.locate)
	if !ok || launch.Command != old.Command || !slices.Equal(launch.Args, old.Args) {
		t.Fatalf("stored launch: %+v, %t", launch, ok)
	}
	draft := &RouteDraft{ID: old.ID, ClientID: old.ClientID, Name: "Renamed", Command: old.Command, Args: old.Args}
	if err := r.Apply(Action{Action: "update", Agent: draft.ID, Route: draft}); err != nil {
		t.Fatal(err)
	}
	draft.ID = "new"
	if err := r.Apply(Action{Action: "add", Agent: draft.ID, Route: draft}); err == nil {
		t.Fatal("new route accepted an unknown client")
	}
}

func TestNpmShimLaunchPreservesWindowsPackageArguments(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "node_modules", "@agentclientprotocol", "codex-acp")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(root, "entry with spaces.js")
	if err := os.WriteFile(entry, []byte(""), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"bin":{"codex-acp":"entry with spaces.js"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(dir, "node.exe")
	cmd, ok := npmShimLaunch(filepath.Join(dir, "codex-acp.cmd"), "codex-acp", "@agentclientprotocol/codex-acp@2.13.0", []string{"one argument"}, func(name string) string {
		if name == "node" {
			return node
		}
		return ""
	})
	if !ok || cmd.Command != node || !slices.Equal(cmd.Args, []string{entry, "one argument"}) {
		t.Fatalf("%+v, %t", cmd, ok)
	}
	// A native ACP command may also come from an extensionless npm bin.
	entry = filepath.Join(root, "entry")
	if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"bin":"entry"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, ok = npmShimLaunch(filepath.Join(dir, "codex-acp.cmd"), "codex-acp", "@agentclientprotocol/codex-acp", nil, func(string) string { return node })
	if !ok || cmd.Command != node || !slices.Equal(cmd.Args, []string{entry}) {
		t.Fatalf("extensionless bin: %+v, %t", cmd, ok)
	}
}
