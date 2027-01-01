package clients

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// Pi reads its `astrlink` provider and model list from `models.json` (with
// line comments and trailing commas) and the model it starts with from
// `settings.json`, both in its agent directory.

var Pi = cc.Register(pi{})

const (
	PiProvider       = "astrlink"
	piProviderPrefix = "providers.astrlink."
	// piModelsKey is Pi's model list for the provider, written as
	// `[{"id": <model>}]` plus each model's reasoning levels, image input, and
	// limits when the official catalog lists them.
	piModelsKey = "providers.astrlink.models"
)

// piStartupKeys are the model Pi starts with, which its `/model` picker
// can save over.
var piStartupKeys = []string{"defaultProvider", "defaultModel"}

type piFormat struct {
	protocol, api, path string
}

// Pi appends /v1/messages itself. Its Gemini adapter expects the API
// version in baseUrl, and its OpenAI adapters append to /v1.
var piFormats = []piFormat{
	{"openai.responses", "openai-responses", "/v1"},
	{"openai.chat", "openai-completions", "/v1"},
	{"anthropic.messages", "anthropic-messages", ""},
	{"google.generate_content", "google-generative-ai", "/v1beta"},
}

func piFormatFor(protocol string) piFormat {
	for _, f := range piFormats {
		if f.protocol == protocol {
			return f
		}
	}
	return piFormats[0]
}

// PiProtocol returns the gateway protocol that speaks Pi's API format.
func PiProtocol(api string) (string, bool) {
	for _, f := range piFormats {
		if f.api == api {
			return f.protocol, true
		}
	}
	return "", false
}

type pi struct{}

// piModels is `models.json`: Pi's endpoints.
type piModels struct{}

// piSettings is `settings.json`: Pi's preferences, including the model it
// starts with.
type piSettings struct{}

// piListValue is a model list's value. A list of one entry keeps the form
// configs from released builds were recorded with: the id alone for
// `[{"id": <model>}]`, else the entry.
func piListValue(value any) string {
	if list, ok := value.([]any); ok && len(list) == 1 {
		if fields, ok := list[0].(map[string]any); ok && len(fields) == 1 {
			if id, ok := fields["id"].(string); ok {
				return id
			}
		}
		return format.Encode(list[0])
	}
	return format.Encode(value)
}

// piListJSON is the JSON a model list's value stands for.
func piListJSON(value string) []any {
	parsed, err := format.DecodeJSON(value)
	if err == nil {
		switch parsed := parsed.(type) {
		case []any:
			if strings.HasPrefix(value, "[") {
				return parsed
			}
		case map[string]any:
			if strings.HasPrefix(value, "{") {
				return []any{parsed}
			}
		}
	}
	return []any{map[string]any{"id": value}}
}

// piEntry is Pi's entry for a model, its levels in Pi's order.
func piEntry(id, protocol string, details cc.ModelDetails) map[string]any {
	entry := map[string]any{"id": id}
	if details.HasReasoning {
		entry["reasoning"] = true
		if len(details.Reasoning) > 0 {
			levels := map[string]any{}
			for _, level := range cc.PiThinkingLevels {
				effort := level
				if level == "off" {
					effort = "none"
				}
				levels[level] = nil
				if slices.Contains(details.Reasoning, effort) {
					levels[level] = effort
				}
			}
			entry["thinkingLevelMap"] = levels
		}
	}
	if details.Cost != nil {
		cost := tokenCost(details.Cost.ModelRates, "cacheRead", "cacheWrite")
		// Pi requires all four rates when a custom cost is supplied.
		for _, key := range []string{"cacheRead", "cacheWrite"} {
			if cost[key] == nil {
				cost[key] = number(0)
			}
		}
		entry["cost"] = cost
	}
	compat := map[string]any{}
	switch protocol {
	case "openai.chat":
		if details.ReasoningKnown {
			compat["supportsReasoningEffort"] = len(details.Reasoning) > 0
		}
	case "anthropic.messages":
		if details.Temperature != nil {
			compat["supportsTemperature"] = *details.Temperature
		}
	case "google.generate_content":
		// Pi guesses a token budget for IDs without a version, including
		// gemini-helium and aliases. Google lists discrete efforts only for
		// models that take thinkingLevel.
		if details.OfficialProvider == "google" && len(details.Reasoning) > 0 {
			compat["thinkingConfig"] = "level"
		}
		if details.GeminiValidatedRejected {
			compat["supportsStrictMode"] = false
		}
	}
	if len(compat) > 0 {
		entry["compat"] = compat
	}
	// Pi defaults omitted `input` to `["text"]` and accepts only `"text"` and
	// `"image"` in its models.json schema.
	if slices.Contains(details.Input, "image") {
		entry["input"] = []any{"text", "image"}
	}
	if details.ContextWindow != nil {
		entry["contextWindow"] = number(*details.ContextWindow)
	}
	if details.MaxTokens != nil {
		entry["maxTokens"] = number(*details.MaxTokens)
	}
	return entry
}

func (pi) ID() string { return "pi" }
func (pi) Protocols() []string {
	protocols := make([]string, len(piFormats))
	for i, f := range piFormats {
		protocols[i] = f.protocol
	}
	return protocols
}
func (pi) ListsModels() bool { return true }
func (pi) TakesLimits() bool { return true }

// Dir is its moved agent directory, or `~/.pi`.
func (pi) Dir(home agents.Home, _ string) string { return home.PiDir() }

func (pi) Detected(home agents.Home, _ string) bool { return home.PiDetected() }

func (pi) Files() []cc.File { return []cc.File{piModels{}, piSettings{}} }

func (pi) ConfigPaths(home agents.Home, _ string, _ *cc.Record) []string {
	agent := home.PiAgentDir()
	return []string{filepath.Join(agent, "models.json"), filepath.Join(agent, "settings.json")}
}

func (pi) ConnectionKeys() []string {
	return []string{"providers.astrlink.baseUrl", "providers.astrlink.api", "providers.astrlink.apiKey"}
}

// CurrentModels is the model Pi starts with on AstrLink, else the first
// AstrLink's list offers.
func (pi) CurrentModels(config *cc.Config) cc.CurrentModels {
	var entries []cc.ModelEntry
	if value, ok := config.String(piModelsKey); ok {
		entries = cc.ModelEntries(piListJSON(value))
	}
	var model *string
	if provider, _ := config.String("defaultProvider"); provider == PiProvider {
		if m, ok := config.Model("defaultModel"); ok {
			model = &m
		}
	}
	if model == nil && len(entries) > 0 {
		model = cc.Some(entries[0].ID)
	}
	limit := func(field string) *uint64 {
		if model == nil {
			return nil
		}
		i := slices.IndexFunc(entries, func(entry cc.ModelEntry) bool { return entry.ID == *model })
		if i < 0 {
			return nil
		}
		object, _ := entries[i].Entry.(map[string]any)
		n, ok := object[field].(format.Number)
		if !ok {
			return nil
		}
		tokens, err := strconv.ParseUint(string(n), 10, 64)
		if err != nil || tokens < 1 || tokens > cc.MaxPiLimit {
			return nil
		}
		return &tokens
	}
	api, _ := config.String(piProviderPrefix + "api")
	protocol, _ := PiProtocol(api)
	current := cc.CurrentModels{
		DefaultProtocol: protocol,
		Model:           model,
		Models:          cc.ModelIDs(entries),
		ContextWindow:   limit("contextWindow"),
		MaxTokens:       limit("maxTokens"),
	}
	for _, entry := range entries {
		object, _ := entry.Entry.(map[string]any)
		api, _ := object["api"].(string)
		if protocol, ok := PiProtocol(api); ok {
			if current.ModelProtocols == nil {
				current.ModelProtocols = make(map[string]string)
			}
			current.ModelProtocols[entry.ID] = protocol
		}
	}
	return current
}

func (pi) DesiredKeys(connection *cc.Connection, details cc.Catalog) []cc.Setting {
	var keys []cc.Setting
	provider := piFormatFor(connection.DefaultProtocol)
	// The display name is local UI in Pi's model picker.
	for _, kv := range [][2]string{
		{"name", "AstrLink"},
		{"baseUrl", connection.Origin + provider.path},
		{"api", provider.api},
		{"apiKey", connection.Token},
	} {
		keys = append(keys, cc.Setting{Key: piProviderPrefix + kv[0], Value: kv[1]})
	}
	if model, ok := connection.Model("model"); ok {
		entries := []any{}
		var endpoints []cc.Setting
		for _, id := range connection.ModelList() {
			entry := piEntry(id, connection.Protocol(Pi, id), details[id])
			if protocol, pinned := connection.Protocols[id]; pinned {
				override := piFormatFor(protocol)
				entry["api"] = override.api
				if override.path != provider.path {
					url := connection.Origin + override.path
					entry["baseUrl"] = url
					endpoints = append(endpoints, cc.Setting{Key: piModelURLKey(id), Value: url})
				}
			}
			entries = append(entries, entry)
		}
		keys = append(keys,
			cc.Setting{Key: piModelsKey, Value: piListValue(entries)},
			cc.Setting{Key: "defaultProvider", Value: PiProvider},
			cc.Setting{Key: "defaultModel", Value: model})
		keys = append(keys, endpoints...)
	}
	return keys
}

func (pi) BaseURLKey() string { return "providers.astrlink.baseUrl" }

func piModelURLKey(id string) string { return piModelsKey + "[" + id + "].baseUrl" }

func piModelURLItem(key string) (string, bool) {
	item, ok := strings.CutSuffix(key, ".baseUrl")
	return item, ok && strings.HasPrefix(item, piModelsKey+"[") && strings.HasSuffix(item, "]")
}

func (pi) SyncedKeys(config *cc.Config, record *cc.Record, origin string) []cc.Setting {
	api, _ := config.String(piProviderPrefix + "api")
	protocol, _ := PiProtocol(api)
	keys := []cc.Setting{{Key: Pi.BaseURLKey(), Value: origin + piFormatFor(protocol).path}}
	value, ok := config.String(piModelsKey)
	if !ok {
		return keys
	}
	ownsList := cc.WrittenByUs(record, piModelsKey, value, true)
	tracksURLs := false
	for key := range record.Keys {
		if _, nested := piModelURLItem(key); nested {
			tracksURLs = true
			break
		}
	}
	oldOrigin := strings.TrimSuffix(record.BaseURL, "/v1")
	list := piListJSON(value)
	for _, item := range list {
		model, _ := item.(map[string]any)
		id, _ := model["id"].(string)
		url, hasURL := model["baseUrl"].(string)
		api, _ := model["api"].(string)
		protocol, known := PiProtocol(api)
		if id == "" || !hasURL || !known {
			continue
		}
		path := piFormatFor(protocol).path
		if url != oldOrigin+path {
			continue
		}
		key := piModelURLKey(id)
		if !ownsList && !cc.WrittenByUs(record, key, url, true) {
			// An edited list from an older write cannot prove who set this URL.
			// Leave the place outdated so the user can review a new write.
			if !tracksURLs {
				return nil
			}
			continue
		}
		next := origin + path
		model["baseUrl"] = next
		keys = append(keys, cc.Setting{Key: key, Value: next})
	}
	// Only advance the whole-list fingerprint while it still belongs to us.
	if ownsList && len(keys) > 1 {
		keys = append(keys, cc.Setting{Key: piModelsKey, Value: piListValue(list)})
	}
	return keys
}

// Format is JSON with line comments and trailing commas, which Pi strips.
func (piModels) Format() format.Format {
	return format.JSONFormat{Syntax: &format.JSONCTrailing, Objects: []string{"providers"}}
}

func (piModels) Holds(key string) bool { return !slices.Contains(piStartupKeys, key) }

func (p piModels) Group(document format.Document) []format.KeyValue {
	var keys []format.KeyValue
	if json, ok := document.(*format.JSONDocument); ok {
		json.ObjectKeys(piProviderPrefix, nil, func(path string) (string, bool) {
			value, ok, _ := p.Get(document, path)
			return value, ok
		}, &keys)
	}
	return keys
}

func (piModels) Get(document format.Document, key string) (string, bool, bool) {
	// A model URL is fingerprinted separately for port changes. Replacement,
	// backup and removal all belong to the enclosing list.
	if _, nested := piModelURLItem(key); nested {
		return "", false, false
	}
	if json, ok := document.(*format.JSONDocument); ok && key == piModelsKey {
		value, ok, present := json.GetJSON(key)
		if !ok {
			return "", false, present
		}
		return piListValue(value), true, true
	}
	return document.Get(key)
}

// ModelChanges compares the same list values used for backup, including
// Pi's single-model forms. Never show an entry's headers or other options.
func (piModels) ModelChanges(key, current, next string) (*cc.ModelListChange, bool) {
	if key != piModelsKey {
		return nil, false
	}
	return piModelChanges(current, next), true
}

var piPrivateModelID = regexp.MustCompile(`://|astr_[A-Za-z0-9_-]{43}`)

func piModelChanges(current, next string) *cc.ModelListChange {
	before, after := piListJSON(current), piListJSON(next)
	if len(before) > cc.MaxListedModels+1 || len(after) > cc.MaxListedModels {
		return nil
	}
	old, planned := cc.ModelEntries(before), cc.ModelEntries(after)
	// Don't summarize ambiguous lists or expose credentials embedded in IDs.
	unsafe := func(model cc.ModelEntry) bool {
		return piPrivateModelID.MatchString(model.ID)
	}
	if len(old) != len(before) || len(planned) != len(after) ||
		slices.ContainsFunc(old, unsafe) || slices.ContainsFunc(planned, unsafe) {
		return nil
	}
	changes := &cc.ModelListChange{
		Current: len(old), Next: len(planned),
		Added: []string{}, Removed: []string{}, Updated: []string{},
	}
	previous := make(map[string]any, len(old))
	for _, model := range old {
		previous[model.ID] = model.Entry
	}
	for _, model := range planned {
		entry, found := previous[model.ID]
		if !found {
			changes.Added = append(changes.Added, model.ID)
		} else if format.Encode(entry) != format.Encode(model.Entry) {
			changes.Updated = append(changes.Updated, model.ID)
		}
		delete(previous, model.ID)
	}
	for _, model := range old {
		if _, removed := previous[model.ID]; removed {
			changes.Removed = append(changes.Removed, model.ID)
		}
	}
	return changes
}

func (piModels) Set(document format.Document, key, value string) error {
	if json, ok := document.(*format.JSONDocument); ok {
		if item, nested := piModelURLItem(key); nested {
			return json.SetEntryString(item, "baseUrl", value)
		}
		if key == piModelsKey {
			current, _, _ := json.GetJSON(key)
			if list, ok := current.([]any); ok && piListValue(list) == value {
				return nil
			}
			return json.SetJSON(key, piListJSON(value), cc.EntryRank)
		}
	}
	return document.Set(key, value)
}

// Emptied keeps an emptied `providers`, which Pi requires.
func (piModels) Emptied() []string { return []string{"providers.astrlink"} }

// IsEmpty lets an emptied `providers` stay until the file goes.
func (piModels) IsEmpty(document format.Document) bool {
	if json, ok := document.(*format.JSONDocument); ok {
		return json.HoldsOnly(func(p format.JSONProperty) bool {
			return p.HasName && p.Name == "providers" && p.IsEmptyObject()
		})
	}
	return document.IsEmpty()
}

func (piSettings) Format() format.Format { return format.JSONFormat{} }

func (piSettings) Holds(key string) bool { return slices.Contains(piStartupKeys, key) }

// Group is the startup model alone, the only part AstrLink takes over.
func (s piSettings) Group(document format.Document) []format.KeyValue {
	var keys []format.KeyValue
	for _, key := range piStartupKeys {
		cc.PushPresent(&keys, s, document, key)
	}
	return keys
}

// ReadPiModels reads Pi's models.json as Pi does, for importing the
// providers it configures.
func ReadPiModels(text string) (any, error) { return cc.ReadJSON(piModels{}, text) }
