package clients

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// Claude Desktop reads a third-party inference profile at startup. Give
// AstrLink its own stable entry, never edit the currently selected profile.
// https://claude.com/docs/third-party/claude-desktop/configuration-format
var ClaudeDesktop = cc.Register(claudeDesktop{})

const (
	desktopProfileID      = "1effec58-7882-41a3-823e-1153f2bb6c16"
	desktopEntry          = "entries[" + desktopProfileID + "]"
	desktopURL            = "inferenceGatewayBaseUrl"
	desktopKey            = "inferenceGatewayApiKey"
	desktopModels         = "inferenceModels"
	desktopMode           = "deploymentMode"
	desktopThirdPartyMode = "Claude-3p.deploymentMode"
	desktopStandardMode   = "Claude.deploymentMode"
	desktopConfig         = "claude_desktop_config.json"
)

type claudeDesktop struct{}

func (claudeDesktop) ID() string                   { return "claude_desktop" }
func (claudeDesktop) Protocols() []string          { return []string{"anthropic.messages"} }
func (claudeDesktop) BaseURL(origin string) string { return origin }
func (claudeDesktop) BaseURLKey() string           { return desktopURL }
func (claudeDesktop) ListsModels() bool            { return true }
func (claudeDesktop) UsesModelDetails() bool       { return false }
func (claudeDesktop) RequiresModel() bool          { return false } // Discovery via /v1/models.

// Desktop accepts HTTP only for loopback endpoints.
func (claudeDesktop) CheckOrigin(origin string) error {
	_, err := cc.LocalOrigin(origin)
	return err
}

func (claudeDesktop) Dir(home agents.Home, _ string) string {
	return home.ClaudeDesktopDir()
}

func (c claudeDesktop) Detected(home agents.Home, target string) bool {
	dir := c.Dir(home, target)
	return home.Distribution() == "" && (cc.IsDir(dir) || cc.IsDir(filepath.Join(filepath.Dir(dir), "Claude")))
}

func (c claudeDesktop) Running(home agents.Home, target string) bool {
	dir := c.Dir(home, target)
	return electronLocked(dir, home.Windows()) || electronLocked(filepath.Join(filepath.Dir(dir), "Claude"), home.Windows())
}

func (claudeDesktop) Files() []cc.File {
	return []cc.File{desktopProfile{}, desktopIndex{}, desktopModeFile("Claude-3p"), desktopModeFile("Claude")}
}

func (c claudeDesktop) ConfigPaths(home agents.Home, target string, _ *cc.Record) []string {
	dir := c.Dir(home, target)
	return []string{
		filepath.Join(dir, "configLibrary", desktopProfileID+".json"),
		filepath.Join(dir, "configLibrary", "_meta.json"),
		filepath.Join(dir, desktopConfig),
		filepath.Join(filepath.Dir(dir), "Claude", desktopConfig),
	}
}

func (claudeDesktop) ConnectionKeys() []string {
	return []string{"inferenceProvider", desktopURL, desktopKey, "inferenceGatewayAuthScheme", "inferenceCredentialKind"}
}

func (claudeDesktop) SwitchedProfile(config *cc.Config) []string {
	if id, _ := config.String("appliedId"); id != format.Encode(desktopProfileID) {
		return []string{"appliedId", desktopThirdPartyMode, desktopStandardMode}
	}
	// Desktop may clear the mode preference on launch. Only an explicit
	// first-party choice overrides an applied gateway profile.
	if mode, _ := config.String(desktopThirdPartyMode); mode == "1p" {
		return []string{desktopThirdPartyMode}
	}
	return nil
}

func (claudeDesktop) DesiredKeys(connection *cc.Connection, _ cc.Catalog) []cc.Setting {
	keys := []cc.Setting{
		{Key: "inferenceProvider", Value: "gateway"},
		{Key: desktopURL, Value: connection.Origin},
		{Key: "inferenceCredentialKind", Value: "static"},
		{Key: "inferenceGatewayAuthScheme", Value: "bearer"},
		{Key: desktopKey, Value: connection.Token},
		{Key: desktopEntry, Value: format.Encode(map[string]any{"id": desktopProfileID, "name": "AstrLink"})},
		{Key: "appliedId", Value: format.Encode(desktopProfileID)},
		{Key: desktopThirdPartyMode, Value: "3p"},
		{Key: desktopStandardMode, Value: "3p"},
	}
	// The first entry is the default, regardless of catalog order.
	var list []any
	model, ok := connection.Model("model")
	if ok {
		list = append(list, model)
	}
	for _, id := range connection.List {
		if id != model {
			list = append(list, id)
		}
	}
	if len(list) > 0 {
		keys = append(keys, cc.Setting{Key: desktopModels, Value: format.Encode(list)})
	}
	return keys
}

func (claudeDesktop) CurrentModels(config *cc.Config) cc.CurrentModels {
	var models cc.CurrentModels
	for _, entry := range configList(config, desktopModels) {
		id, ok := entry.(string)
		if !ok {
			id, _ = field(entry, "name")
		}
		if id, ok = cc.CleanModel(id); ok && !slices.Contains(models.Models, id) {
			models.Models = append(models.Models, id)
		}
	}
	if len(models.Models) > 0 {
		models.Model = cc.Some(models.Models[0])
	}
	return models
}

type desktopProfile struct{}

func (desktopProfile) Format() format.Format { return format.JSONFormat{} }
func (desktopProfile) Holds(key string) bool { return strings.HasPrefix(key, "inference") }

// Recent Desktop versions replace a plaintext API key with an opaque
// OS-protected value on launch. Leave it sealed during edits and port sync.
func (desktopProfile) SealedToken(key, value string) bool {
	return key == desktopKey && strings.HasPrefix(value, "__sealed__:v1:")
}

func (desktopProfile) Get(doc format.Document, key string) (string, bool, bool) {
	if key == desktopModels {
		return getWhole(doc.(*format.JSONDocument), key)
	}
	return doc.Get(key)
}

func (desktopProfile) Set(doc format.Document, key, value string) error {
	if key == desktopModels {
		return setWhole(doc.(*format.JSONDocument), key, value, format.NoRank)
	}
	return doc.Set(key, value)
}

type desktopIndex struct{}

func (desktopIndex) Format() format.Format { return format.JSONFormat{} }
func (desktopIndex) Holds(key string) bool { return key == desktopEntry || key == "appliedId" }

// appliedId may be JSON null when the user has no active profile.
func (desktopIndex) Get(doc format.Document, key string) (string, bool, bool) {
	if key == "appliedId" {
		return getWhole(doc.(*format.JSONDocument), key)
	}
	return doc.Get(key)
}

func (desktopIndex) Set(doc format.Document, key, value string) error {
	if key == "appliedId" {
		return setWhole(doc.(*format.JSONDocument), key, value, format.NoRank)
	}
	return doc.Set(key, value)
}

func (desktopIndex) IsEmpty(doc format.Document) bool {
	// Keep an existing empty index valid, but delete one we created.
	json := doc.(*format.JSONDocument)
	return json.IsEmpty() || json.HoldsOnly(func(p format.JSONProperty) bool {
		value, _, _ := json.GetJSON("entries")
		entries, ok := value.([]any)
		return p.Name == "entries" && ok && len(entries) == 0
	})
}

// Each data directory has its own deployment mode. Keep MCP servers,
// preferences and all other settings out of the preview and the record.
type desktopModeFile string

func (desktopModeFile) Format() format.Format   { return format.JSONFormat{} }
func (f desktopModeFile) Holds(key string) bool { return key == string(f)+"."+desktopMode }
func (desktopModeFile) Get(doc format.Document, _ string) (string, bool, bool) {
	return doc.Get(desktopMode)
}
func (desktopModeFile) Set(doc format.Document, _, value string) error {
	return doc.Set(desktopMode, value)
}
func (desktopModeFile) Remove(doc format.Document, _ string) { doc.Remove(desktopMode) }
func (desktopModeFile) Preview(text string) string {
	value, _ := format.DecodeJSON(text)
	if mode, ok := field(value, desktopMode); ok {
		return format.Encode(map[string]any{desktopMode: mode})
	}
	return ""
}
