package acprelay

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// Candidate describes a local client and how soon its route can be used.
type Candidate struct {
	Agent
	ClientCommand  string `json:"clientCommand"`
	ClientPath     string `json:"clientPath"`
	NeedsAdapter   bool   `json:"needsAdapter,omitempty"`
	RequiresClient bool   `json:"requiresClient,omitempty"`
}

type Launch struct {
	Command  string   `json:"command"`
	Args     []string `json:"args"`
	env      map[string]string
	clientID string // Set by a worker only for an explicitly selected catalog preset.
}

func discover(locate func(string) string, adapters *adapterStore) []Candidate {
	found := map[string]string{}
	lookup := func(name string) string {
		path, ok := found[name]
		if !ok {
			path = locate(name)
			found[name] = path
		}
		return path
	}
	var candidates []Candidate
	for c := range clientcatalog.All() {
		if c.ACP == nil {
			continue
		}
		candidates = append(candidates, localCandidate(c, lookup, adapters))
	}
	return candidates
}

func localCandidate(c clientcatalog.Client, locate func(string) string, adapters *adapterStore) Candidate {
	if c.ID == "dimagent" {
		c.Command = dimCommand(locate)
	}
	program := c.ACP.Command
	if program == "" {
		program = c.Command
	}
	route := Route{Managed: true, ClientID: c.ID, ID: c.ID, Name: c.Name, Command: program, Args: c.ACP.Args}
	agent := route.view(locate, adapters)
	return Candidate{Agent: agent, ClientCommand: c.Command, ClientPath: locate(c.Command), RequiresClient: c.ACP.RequiresClient, NeedsAdapter: agent.Available && agent.Path == ""}
}

// Rust beta shares the standard command. Alpha and nightly can be installed
// separately. Keep an existing default install ahead of preview channels.
var dimCommands = []string{"dim", "dimcode", "dima", "dim-nightly", "dimn"}

func dimCommand(locate func(string) string) string {
	for _, name := range dimCommands {
		if locate(name) != "" {
			return name
		}
	}
	return dimCommands[0]
}

func shellShim(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cmd" || ext == ".bat"
}

// Windows npm globals expose .cmd shims. Launch the package's declared
// entry point directly, preserving argument boundaries without a shell.
func localLaunch(path, command, pkg string, args []string, locate func(string) string) (Launch, bool) {
	if path == "" {
		return Launch{}, false
	}
	launch := Launch{Command: path, Args: append([]string{}, args...)}
	if runtime.GOOS != "windows" || !shellShim(path) {
		return launch, true
	}
	return npmShimLaunch(path, command, pkg, args, locate)
}

func npmShimLaunch(path, command, pkg string, args []string, locate func(string) string) (Launch, bool) {
	if pkg == "" {
		return Launch{}, false
	}
	if index := strings.LastIndex(pkg, "@"); index > 0 {
		pkg = pkg[:index]
	}
	root := filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(pkg))
	target, ok := packageBin(root, command)
	if !ok {
		return Launch{}, false
	}
	return scriptLaunch(target, args, locate("node"))
}

func packageBin(root, command string) (string, bool) {
	f, err := os.Open(filepath.Join(root, "package.json"))
	if err != nil {
		return "", false
	}
	defer f.Close()
	var manifest struct{ Bin json.RawMessage }
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&manifest) != nil {
		return "", false
	}
	var entry string
	if err := json.Unmarshal(manifest.Bin, &entry); err != nil {
		var bins map[string]string
		if json.Unmarshal(manifest.Bin, &bins) != nil {
			return "", false
		}
		entry = bins[command]
	}
	if !filepath.IsLocal(entry) {
		return "", false
	}
	target := filepath.Join(root, filepath.FromSlash(entry))
	info, err := os.Stat(target)
	return target, err == nil && info.Mode().IsRegular()
}

func scriptLaunch(target string, args []string, runtimePath string) (Launch, bool) {
	switch strings.ToLower(filepath.Ext(target)) {
	case ".exe":
		return Launch{Command: target, Args: append([]string{}, args...)}, true
	case ".js", ".mjs", ".cjs":
	case "":
		// Some npm CLIs declare an extensionless Node script as their bin.
		script, err := os.Open(target)
		if err != nil {
			return Launch{}, false
		}
		defer script.Close()
		line, _ := bufio.NewReader(io.LimitReader(script, 256)).ReadString('\n')
		switch strings.TrimSpace(line) {
		case "#!/usr/bin/env node", "#!/usr/bin/node":
		default:
			return Launch{}, false
		}
	default:
		return Launch{}, false
	}
	if runtimePath == "" || shellShim(runtimePath) {
		return Launch{}, false
	}
	return Launch{Command: runtimePath, Args: append([]string{target}, args...)}, true
}

// A published preset can have a separate local client. Custom launch
// definitions remain independent, even when their route ID matches one.
func (route Route) launch(locate func(string) string) (Launch, bool) {
	path := locate(route.Command)
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	client, known := clientcatalog.Find(route.ClientID)
	var pkg string
	switch {
	case name == "npx":
		pkg = "npm"
	case route.ClientID == "dimagent" && name == "dima":
		pkg = "dimcode-alpha"
	case route.ClientID == "dimagent" && name == "dimcode":
		pkg = "dimcode"
	case known && client.ACP != nil && name == client.ACP.Command:
		pkg = client.ACP.Package
	case known && name == client.Command:
		pkg = client.Npm
	}
	launch, ok := localLaunch(path, name, pkg, route.Args, locate)
	if !ok || !known || client.ACP == nil {
		return launch, ok
	}
	acp := client.ACP
	if pinned := route.Env[acp.ClientEnv]; acp.ClientEnv != "" && pinned != "" {
		return launch, locate(pinned) != ""
	}
	if !acp.RequiresClient {
		return launch, true
	}
	if custom, ok := route.Env["PATH"]; ok {
		return launch, clientcatalog.FindExecutable(client.Command, filepath.SplitList(custom)) != ""
	}
	return launch, locate(client.Command) != ""
}
