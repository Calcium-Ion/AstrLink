// Package acplink adds the agents ACP Link shares to the editors that start
// ACP agents from their own settings: Zed's settings.json and the
// ~/.jetbrains/acp.json JetBrains IDEs read. Each entry starts the stdio
// launcher for one route, so the editor talks to the agent through AstrLink.
package acplink

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/clients"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// EditorID is an editor whose agent_servers settings ACP Link writes.
type EditorID string

const (
	Zed       EditorID = "zed"
	JetBrains EditorID = "jetbrains"
)

// Editors are every editor, in the order the page lists them.
var Editors = []EditorID{Zed, JetBrains}

const (
	servers      = "agent_servers"
	launcherName = "astrlink-acp"
	// BackupSuffix names the copy of a settings file taken before a write.
	BackupSuffix = ".astrlink.bak"
)

// Route is an agent ACP Link shares: the call name the launcher takes and
// the name the editor shows.
type Route struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StdioLauncher is how an entry starts its route: the installed launcher
// and the desktop instance ("default" or "dev") it reaches.
type StdioLauncher struct {
	Path     string `json:"path"`
	Instance string `json:"instance"`
}

// EditorEntry is an agent_servers entry that starts a route of this
// instance.
type EditorEntry struct {
	Name  string `json:"name"`
	Route string `json:"route"`
	// Stale is true when the entry starts a launcher that is not the
	// installed one, so writing again repairs it.
	Stale bool `json:"stale"`
}

// EditorStatus is what an editor's settings hold for this instance.
type EditorStatus struct {
	Editor EditorID `json:"editor"`
	Path   string   `json:"path"`
	// Detected is whether the editor is installed for this user.
	Detected bool `json:"detected"`
	// Invalid is why the file cannot be edited.
	Invalid string        `json:"invalid,omitempty"`
	Entries []EditorEntry `json:"entries"`
}

// EditorLine is an agent_servers entry as a change shows it: "context"
// for one that is not this instance's, then "keep", "update", "add" or
// "remove".
type EditorLine struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Route string `json:"route,omitempty"`
}

// EditorChange is what Apply did, or would do.
type EditorChange struct {
	Path string `json:"path"`
	// Launcher is what the added and updated entries start.
	Launcher StdioLauncher `json:"launcher"`
	Lines    []EditorLine  `json:"lines"`
	Changed  bool          `json:"changed"`
	// Backup is the copy of the replaced file; empty when none was taken.
	Backup string `json:"backup,omitempty"`
}

// Valid reports whether editor is one Apply writes.
func Valid(editor EditorID) bool { return slices.Contains(Editors, editor) }

// SettingsPath is the file editor reads its agents from.
func SettingsPath(home string, editor EditorID) string {
	if editor == Zed {
		return filepath.Join(clients.Zed.Dir(agents.Local(home), ""), "settings.json")
	}
	return filepath.Join(home, ".jetbrains", "acp.json")
}

func detected(home string, editor EditorID) bool {
	if editor == Zed {
		return clients.Zed.Detected(agents.Local(home), "")
	}
	config := filepath.Join(home, ".config", "JetBrains")
	switch runtime.GOOS {
	case "darwin":
		config = filepath.Join(home, "Library", "Application Support", "JetBrains")
	case "windows":
		config = filepath.Join(home, "AppData", "Roaming", "JetBrains")
	}
	return cc.IsDir(config) || cc.IsDir(filepath.Dir(SettingsPath(home, editor)))
}

// Zed keeps comments and trailing commas when it edits the file itself.
func settingsFormat(editor EditorID) format.JSONFormat {
	f := format.JSONFormat{Objects: []string{servers}}
	if editor == Zed {
		f.Syntax = &format.JSONCTrailing
	}
	return f
}

func open(home string, editor EditorID) (path, text string, exists bool, doc *format.JSONDocument, err error) {
	path = SettingsPath(home, editor)
	text, exists, err = agents.ReadOptional(path)
	if err != nil {
		return path, "", false, nil, err
	}
	doc, err = format.ParseJSON(text, settingsFormat(editor))
	if err != nil {
		return path, text, exists, nil, fmt.Errorf("%s %w", path, err)
	}
	return path, text, exists, doc, nil
}

// routeOf reads which route of instance an entry starts, and the launcher
// it starts it with. An entry without --instance reaches the regular
// desktop.
func routeOf(value any, instance string) (route, command string, ok bool) {
	object, _ := value.(map[string]any)
	command, _ = object["command"].(string)
	base := strings.TrimSuffix(filepath.Base(strings.ReplaceAll(command, `\`, "/")), ".exe")
	if base != launcherName {
		return "", "", false
	}
	args, _ := object["args"].([]any)
	reaches := "default"
	for i := 0; i+1 < len(args); i++ {
		arg, _ := args[i].(string)
		next, _ := args[i+1].(string)
		switch arg {
		case "--instance":
			reaches = next
			i++
		case "stdio":
			return next, command, next != "" && reaches == instance
		}
	}
	return "", "", false
}

// Read reports what every editor holds for the routes of launcher's
// instance. A file that cannot be read is Invalid, not an error.
func Read(home string, launcher StdioLauncher) []EditorStatus {
	statuses := make([]EditorStatus, 0, len(Editors))
	for _, editor := range Editors {
		status := EditorStatus{Editor: editor, Path: SettingsPath(home, editor), Detected: detected(home, editor), Entries: []EditorEntry{}}
		_, _, _, doc, err := open(home, editor)
		if err != nil {
			status.Invalid = err.Error()
			statuses = append(statuses, status)
			continue
		}
		for _, name := range doc.ObjectNames(servers) {
			value, _, _ := doc.Member([]string{servers}, name)
			if route, command, ok := routeOf(value, launcher.Instance); ok {
				stale := command != launcher.Path || !isFile(command)
				status.Entries = append(status.Entries, EditorEntry{Name: name, Route: route, Stale: stale})
			}
		}
		statuses = append(statuses, status)
	}
	return statuses
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func entryRank(name string) int {
	if i := slices.Index([]string{"type", "command", "args", "env"}, name); i >= 0 {
		return i
	}
	return 4
}

// entry is what an entry for route holds: current, the entry already
// there, keeps every setting the launcher does not decide.
func entry(editor EditorID, launcher StdioLauncher, route string, current any) map[string]any {
	object := map[string]any{}
	if existing, ok := current.(map[string]any); ok {
		for key, value := range existing {
			object[key] = value
		}
	}
	object["command"] = launcher.Path
	object["args"] = []any{"--instance", launcher.Instance, "stdio", route}
	if editor == Zed {
		object["type"] = "custom"
	}
	return object
}

// entryName is the name a new entry gets: the agent's, marked as
// AstrLink's, and as the development instance's there.
func entryName(route Route, instance string, taken func(string) bool) string {
	name := route.Name
	if name == "" {
		name = route.ID
	}
	suffix := " · AstrLink"
	if instance != "default" {
		suffix += " Dev"
	}
	candidate := name + suffix
	for n := 2; taken(candidate); n++ {
		candidate = fmt.Sprintf("%s %d%s", name, n, suffix)
	}
	return candidate
}

// Apply makes the editor's entries for launcher's instance start exactly
// routes, keeping every other setting, comment and entry. An entry keeps
// the name the user gave it. With write false it only previews; otherwise
// it copies the file it replaces beside it first.
func Apply(home string, editor EditorID, launcher StdioLauncher, routes []Route, write bool) (EditorChange, error) {
	if !Valid(editor) {
		return EditorChange{}, errors.New("unknown ACP editor")
	}
	defer agents.LockHostFiles()()
	path, text, exists, doc, err := open(home, editor)
	if err != nil {
		return EditorChange{}, err
	}
	change := EditorChange{Path: path, Launcher: launcher, Lines: []EditorLine{}}
	parents := []string{servers}
	names := doc.ObjectNames(servers)
	wanted := map[string]Route{}
	for _, route := range routes {
		wanted[route.ID] = route
	}
	placed := map[string]bool{}
	removed := false
	for _, name := range names {
		value, _, _ := doc.Member(parents, name)
		route, _, ours := routeOf(value, launcher.Instance)
		switch {
		case !ours:
			change.Lines = append(change.Lines, EditorLine{Kind: "context", Name: name})
		case wanted[route].ID == "" || placed[route]:
			doc.RemoveMember(parents, name)
			removed = true
			change.Lines = append(change.Lines, EditorLine{Kind: "remove", Name: name, Route: route})
		default:
			placed[route] = true
			next := entry(editor, launcher, route, value)
			if reflect.DeepEqual(next, value) {
				change.Lines = append(change.Lines, EditorLine{Kind: "keep", Name: name, Route: route})
				continue
			}
			if err := doc.SetMember(parents, name, next, entryRank); err != nil {
				return EditorChange{}, fmt.Errorf("%s %w", path, err)
			}
			change.Lines = append(change.Lines, EditorLine{Kind: "update", Name: name, Route: route})
		}
	}
	taken := func(name string) bool { _, _, present := doc.Member(parents, name); return present }
	for _, route := range routes {
		if placed[route.ID] {
			continue
		}
		placed[route.ID] = true
		name := entryName(route, launcher.Instance, taken)
		if err := doc.SetMember(parents, name, entry(editor, launcher, route.ID, nil), entryRank); err != nil {
			return EditorChange{}, fmt.Errorf("%s %w", path, err)
		}
		change.Lines = append(change.Lines, EditorLine{Kind: "add", Name: name, Route: route.ID})
	}
	if removed && len(doc.ObjectNames(servers)) == 0 {
		doc.DropEmpty([]string{servers})
	}
	rendered := doc.Render()
	change.Changed = rendered != text && (exists || !doc.IsEmpty())
	if !write || !change.Changed {
		return change, nil
	}
	if exists {
		change.Backup = path + BackupSuffix
		if err := agents.WriteText(change.Backup, text, agents.WriteOptions{}); err != nil {
			return EditorChange{}, err
		}
	}
	if err := agents.WriteText(path, rendered, agents.WriteOptions{Expected: agents.ExpectText(text, exists)}); err != nil {
		return EditorChange{}, err
	}
	return change, nil
}
