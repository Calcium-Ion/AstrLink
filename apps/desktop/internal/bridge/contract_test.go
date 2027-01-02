package bridge

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/project"
)

type desktopContract struct {
	Services []string `json:"services"`
	Methods  []string `json:"methods"`
	Commands []string `json:"commands"`
	Events   []string `json:"events"`
}

func TestDesktopContract(t *testing.T) {
	var frozen desktopContract
	if err := json.Unmarshal(readSource(t, "testdata/desktop-contract.json"), &frozen); err != nil {
		t.Fatal(err)
	}

	client := readSource(t, "../../src/native-host/bindings.ts")
	services := names(client, `(?m)^export const ([A-Z]\w*)\s*=\s*\{`)
	methods := names(client, `\bcall\(\s*["']([^"']+)["']`)
	checkNames(t, "service groups", 32, frozen.Services, services)
	checkNames(t, "RPC methods", 188, frozen.Methods, methods)
	groups := make(map[string]bool)
	for _, name := range frozen.Methods {
		service, method, ok := strings.Cut(name, ".")
		if !ok || method == "" || !slices.Contains(frozen.Services, service) {
			t.Errorf("invalid service method %q", name)
		}
		groups[service] = true
	}
	if len(groups) != len(frozen.Services) {
		t.Error("some service groups have no methods")
	}

	checkNames(t, "commands", 185, frozen.Commands, commandNames(t))

	host := readSource(t, "../host/events.go")
	checkNames(t, "host events", 17, frozen.Events, names(host, `(?m)^\s*\w+\s*=\s*[^"\n]*"([^"]+)"`))
	checkNames(t, "frontend events", 17, frozen.Events, frontendEvents(t, client, frozen.Events))
}

func frontendEvents(t *testing.T, client []byte, frozen []string) []string {
	t.Helper()
	bindings := make(map[string]string)
	var bound []string
	binding := regexp.MustCompile(`(?m)^\s*(\w+):\s*event(?:<.+?>)?\(\s*["']([^"']+)["']`)
	for _, match := range binding.FindAllSubmatch(client, -1) {
		bindings[string(match[1])] = string(match[2])
		bound = append(bound, string(match[2]))
	}
	checkNames(t, "client events", 17, frozen, bound)

	// Only 16 events are public. The window adapter subscribes directly to
	// window:resized, which must still be bound to the right wire name.
	table := readSource(t, "../../src/native-host/events.ts")
	events := names(table, tableKey)
	entry := regexp.MustCompile(`(?m)^\s*["']([^"']+)["']\s*:\s*events\.(\w+)`)
	for _, match := range entry.FindAllSubmatch(table, -1) {
		if name := bindings[string(match[2])]; name != string(match[1]) {
			t.Errorf("frontend event %q bound to %q", match[1], name)
		}
	}
	window := readSource(t, "../../src/native-host/window.ts")
	if !strings.Contains(string(window), "events.windowResized.on(") ||
		bindings["windowResized"] != EventWindowResized {
		t.Error("window adapter lost its window:resized binding")
	}
	return append(events, EventWindowResized)
}

func readSource(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func names(source []byte, pattern string) []string {
	var result []string
	for _, match := range regexp.MustCompile(pattern).FindAllSubmatch(source, -1) {
		result = append(result, string(match[1]))
	}
	return result
}

// The formatted TypeScript tables indent top-level keys by two spaces.
// Nested argument types also contain property declarations.
const tableKey = `(?m)^  ["']?([\w:-]+)["']?\s*:\s*`

func commandNames(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob("../../src/native-host/commands-*.ts")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`(?ms)^export const (\w+Commands)\s*=\s*\{(.*?)^\}`)
	var commands, tables []string
	for _, path := range paths {
		match := table.FindSubmatch(readSource(t, path))
		if match == nil {
			t.Fatalf("missing command table in %s", path)
		}
		tables = append(tables, string(match[1]))
		commands = append(commands, names(match[2], tableKey)...)
	}
	core := readSource(t, "../../src/native-host/core.ts")
	public := regexp.MustCompile(`(?ms)^export const commandTable[^=]*=\s*\{(.*?)^\}`).Find(core)
	checkNames(t, "command tables", 7, tables, names(public, `\.\.\.(\w+Commands)\b`))
	return append(commands, names(public, tableKey)...)
}

// Compare names as sets while detecting duplicates on either side. A rename
// must fail even when the count is unchanged.
func checkNames(t *testing.T, label string, count int, frozen, actual []string) {
	t.Helper()
	if len(frozen) != count || len(actual) != count {
		t.Errorf("%s: %d frozen, %d in source, want %d each", label, len(frozen), len(actual), count)
	}
	missing := make(map[string]bool, len(frozen))
	for _, name := range frozen {
		if strings.TrimSpace(name) == "" || missing[name] {
			t.Errorf("%s: empty or duplicate frozen name %q", label, name)
		}
		missing[name] = true
	}
	for _, name := range actual {
		if !missing[name] {
			t.Errorf("%s: unexpected or duplicate name %q", label, name)
		}
		delete(missing, name)
	}
	for name := range missing {
		t.Errorf("%s: missing %q", label, name)
	}
}

func TestNSGoProject(t *testing.T) {
	cfg, err := project.Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "AstrLink" || cfg.ID != "com.astrlink.desktop" || cfg.Package != "astrlink" || cfg.Version != "0.1.0-dev.1" ||
		cfg.SingleInstance != "strict" || !slices.Equal(cfg.URLSchemes, []string{"astrlink"}) {
		t.Errorf("unexpected project identity: %s %s %s %s %s %v", cfg.Name, cfg.ID, cfg.Package, cfg.Version, cfg.SingleInstance, cfg.URLSchemes)
	}
	if cfg.Icon.PNG != cfg.Resolve("icons/icon.png") || cfg.Apple.Info["LSMinimumSystemVersion"] != "13.4" ||
		cfg.Apple.Info["NSAppleEventsUsageDescription"] != "AstrLink opens a Terminal or iTerm2 window for the API provider you choose." {
		t.Errorf("unexpected icon or Apple metadata: %s %v", cfg.Icon.PNG, cfg.Apple.Info)
	}
	build := cfg.Build
	if build.Output != cfg.Resolve("build/nsgo") || build.Open == nil || *build.Open ||
		build.Installers == nil || *build.Installers {
		t.Errorf("unexpected build settings: %+v", build)
	}
	if cfg.Updates.Channel != project.ChannelNone {
		t.Errorf("updates.channel = %q, want none", cfg.Updates.Channel)
	}
	wantAllow := []string{
		"github.com/QuantumNous/astrlink/core",
		"github.com/QuantumNous/astrlink/contracts",
	}
	if !slices.Equal(cfg.Licenses.Allow, wantAllow) || cfg.Licenses.Unknown == "warn" {
		t.Errorf("unexpected license policy: %+v", cfg.Licenses)
	}
}

func TestCallerContext(t *testing.T) {
	ctx := t.Context()
	if _, ok := CallerFromContext(ctx); ok || CallerLabel(ctx) != "" {
		t.Fatal("unexpected caller on a context without an endpoint")
	}
	want := Caller{WindowID: 17, Label: "plugin-approval", Epoch: 4}
	parent, cancel := context.WithCancel(ctx)
	call := ContextWithCaller(parent, want)
	cancel()
	if got, ok := CallerFromContext(call); !ok || got != want || CallerLabel(call) != want.Label {
		t.Fatalf("caller = %+v, %v, want %+v", got, ok, want)
	}
	if !errors.Is(call.Err(), context.Canceled) {
		t.Fatal("caller context lost endpoint cancellation")
	}
}

func TestWireValues(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{Envelope{Version: ProtocolVersion, Kind: KindReady, Document: "d"},
			`{"v":1,"kind":"ready","document":"d"}`},
		{Envelope{Version: 1, Kind: KindCall, Document: "d", ID: "1", Method: "Core.CoreStatus", Args: []json.RawMessage{}},
			`{"v":1,"kind":"call","document":"d","id":"1","method":"Core.CoreStatus","args":[]}`},
		{Envelope{Version: 1, Kind: KindResult, Document: "d", ID: "1", Value: json.RawMessage("null")},
			`{"v":1,"kind":"result","document":"d","id":"1","value":null}`},
		{Envelope{Version: 1, Kind: KindError, Document: "d", ID: "1", Code: ErrCodeCommandFailed, Message: "failed"},
			`{"v":1,"kind":"error","document":"d","id":"1","code":"command_failed","message":"failed"}`},
		{Envelope{Version: 1, Kind: KindEvent, Document: "d", Name: EventWindowFocus, Payload: json.RawMessage("false")},
			`{"v":1,"kind":"event","document":"d","name":"window:focus","payload":false}`},
		{Envelope{Version: 1, Kind: KindCancel, Document: "d", ID: "1"},
			`{"v":1,"kind":"cancel","document":"d","id":"1"}`},
		{Envelope{Version: 1, Kind: KindChunk, Document: "d", ID: "1", Index: new(0), Count: 2, Size: 2, Data: "ew=="},
			`{"v":1,"kind":"chunk","document":"d","id":"1","index":0,"count":2,"size":2,"data":"ew=="}`},
		{Envelope{Version: 1, Kind: KindChunkAck, Document: "d", ID: "1", Index: new(0)},
			`{"v":1,"kind":"chunk_ack","document":"d","id":"1","index":0}`},
		{WindowControlRequest{Action: WindowControlIsFullscreen}, `{"action":"isFullscreen"}`},
		{WindowControlResponse{Bool: new(false)}, `{"bool":false}`},
		{WindowControlResponse{}, `{}`},
		{DragRegionsRequest{Regions: []DragRegion{{X: 1, Y: 2, Width: 3, Height: 4}}, ViewportWidth: 800, ViewportHeight: 600, DevicePixelRatio: 1.5},
			`{"regions":[{"x":1,"y":2,"width":3,"height":4}],"viewportWidth":800,"viewportHeight":600,"devicePixelRatio":1.5}`},
		{PluginAssetRequest{Key: "notes", File: "client.js", Version: "v1"},
			`{"key":"notes","file":"client.js","version":"v1"}`},
		{PluginAssetResponse{Content: "source", MIMEType: "text/javascript"},
			`{"content":"source","mimeType":"text/javascript"}`},
	} {
		got, err := jsonv2.Marshal(tc.value)
		if err != nil || canonicalJSON(t, got) != canonicalJSON(t, []byte(tc.want)) {
			t.Errorf("%T encoded as %s (%v), want %s", tc.value, got, err, tc.want)
		}
	}
}

func canonicalJSON(t *testing.T, raw jsontext.Value) string {
	t.Helper()
	if err := raw.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	return raw.String()
}

func TestRouterOptions(t *testing.T) {
	defaults := newRouterOptions()
	if defaults.inlineLimitBytes != 256*1024 || defaults.chunkRawBytes != 192*1024 || defaults.maxEnvelopeBytes != 128*1024*1024 {
		t.Fatalf("unexpected transport limits: %+v", defaults)
	}
	opts := newRouterOptions(WithInlineLimitBytes(64), WithChunkRawBytes(48), WithMaxEnvelopeBytes(1024),
		WithErrorLogger(t.Logf))
	if opts.inlineLimitBytes != 64 || opts.chunkRawBytes != 48 || opts.maxEnvelopeBytes != 1024 || opts.errorLogger == nil {
		t.Fatalf("router options were not applied: %+v", opts)
	}
}
