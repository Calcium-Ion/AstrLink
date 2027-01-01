package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

// route is details for Pi's `pi-route` entry.
func route(details cc.ModelDetails) cc.Catalog { return cc.Catalog{"pi-route": details} }

func reasoning(levels ...string) cc.ModelDetails {
	if levels == nil {
		levels = []string{}
	}
	return cc.ModelDetails{Reasoning: levels, HasReasoning: true}
}

// piCurrent is what Pi's config holds once AstrLink wrote model alone.
func piCurrent(model string) cc.CurrentModels {
	return cc.CurrentModels{Model: some(model), Models: []string{model}, DefaultProtocol: "openai.responses"}
}

func planWriteWith(t *testing.T, client cc.Client, existing []*string, connection *cc.Connection, details cc.Catalog, previous *cc.Record) *cc.WritePlan {
	t.Helper()
	plan, err := cc.PlanWrite(client, existing, connection, details, previous)
	if err != nil {
		t.Fatalf("plan: %+v", err)
	}
	return plan
}

func piList(t *testing.T, text string) any {
	t.Helper()
	return at(decode(t, text), "providers", "astrlink", "models")
}

func TestPiEndpointsAndStartupModelAreWrittenToTwoFiles(t *testing.T) {
	plan := planWrite(t, Pi, texts(missing, missing), connection(piRoute()), nil)
	sameStrings(t, plan.Conflicts)
	sameJSON(t, plan.Contents[0], `{"providers": {"astrlink": {"name": "AstrLink", "baseUrl": "http://127.0.0.1:18317/v1", "api": "openai-responses", "apiKey": "`+token+`", "models": [{"id": "pi-route"}]}}}`)
	sameJSON(t, plan.Contents[1], `{"defaultProvider": "astrlink", "defaultModel": "pi-route"}`)
	if strings.Contains(plan.Contents[1], token) || !plan.Record.CreatedFile || plan.Record.BaseURL != "http://127.0.0.1:18317/v1" {
		t.Fatalf("%+v", plan.Record)
	}
	existing := texts(plan.Contents[0], plan.Contents[1])
	if state := inspect(Pi, existing, plan.Record, origin); state != cc.Configured {
		t.Fatal(state)
	}
	// Both created files go.
	sameRemovals(t, planRemove(t, Pi, existing, plan.Record), deleted, deleted)
}

func TestPiProviderAndModelProtocolsSurviveWriteReadAndPortSync(t *testing.T) {
	home := scratchHome(t)
	dir := mkdir(t, home.Dir(), ".pi", "agent")
	ids := []string{"inherited", "responses", "chat", "gemini", "pinned"}
	overrides := map[string]string{"responses": "openai.responses", "chat": "openai.chat", "gemini": "google.generate_content", "pinned": "anthropic.messages"}
	selection, err := cc.Select(&cc.Models{Model: some(ids[0]), Models: ids, DefaultProtocol: "anthropic.messages", ModelProtocols: overrides}, Pi)
	if err != nil {
		t.Fatal(err)
	}
	conn := selection.Connection("", "token_01", token, origin)
	files, err := cc.Snippet(Pi, home, conn, cc.Catalog{})
	if err != nil {
		t.Fatal(err)
	}
	manual := scratchHome(t)
	manualDir := mkdir(t, manual.Dir(), ".pi", "agent")
	for _, file := range files {
		writeFile(t, filepath.Join(manualDir, filepath.Base(file.Path)), file.Contents)
	}
	if status := statusOf(t, manual, Pi, origin); status.State != cc.Manual || status.Models.DefaultProtocol != "anthropic.messages" {
		t.Fatalf("pasted Pi setup: %+v", status)
	}
	if confirmation := writeAt(t, home, Pi, conn, false); confirmation != nil {
		t.Fatal(confirmation)
	}
	before, _ := readFile(t, filepath.Join(dir, "models.json"))
	if before != files[0].Contents {
		t.Fatal("manual snippet differs from the written file")
	}
	check := func(address string) {
		t.Helper()
		status := statusOf(t, home, Pi, address)
		want := cc.CurrentModels{Model: some(ids[0]), Models: ids, DefaultProtocol: "anthropic.messages", ModelProtocols: overrides}
		if status.State != cc.Configured || !reflect.DeepEqual(status.Models, want) {
			t.Fatalf("state %s, models %+v", status.State, status.Models)
		}
		text, _ := readFile(t, filepath.Join(dir, "models.json"))
		table := at(decode(t, text), "providers", "astrlink").(map[string]any)
		if table["api"] != "anthropic-messages" || table["baseUrl"] != address {
			t.Fatal("wrong provider endpoint")
		}
		wantList := decode(t, `[
			{"id":"inherited"},
			{"id":"responses","api":"openai-responses","baseUrl":"`+address+`/v1"},
			{"id":"chat","api":"openai-completions","baseUrl":"`+address+`/v1"},
			{"id":"gemini","api":"google-generative-ai","baseUrl":"`+address+`/v1beta"},
			{"id":"pinned","api":"anthropic-messages"}
		]`)
		if !reflect.DeepEqual(table["models"], wantList) {
			t.Fatalf("model entries: %v", table["models"])
		}
	}
	check(origin)
	const next = "http://127.0.0.1:9000"
	syncAt(t, home, next)
	check(next)
	removeAt(t, home, Pi)
	if _, exists := readFile(t, filepath.Join(dir, "models.json")); exists {
		t.Fatal("models.json left after removal")
	}
}

func TestPiProtocolSelection(t *testing.T) {
	for _, tc := range []struct{ protocol, api, suffix string }{
		{"", "openai-responses", "/v1"}, {"openai.chat", "openai-completions", "/v1"},
		{"anthropic.messages", "anthropic-messages", ""}, {"google.generate_content", "google-generative-ai", "/v1beta"},
	} {
		conn := connection(piRoute())
		conn.DefaultProtocol = tc.protocol
		plan := planWrite(t, Pi, texts(missing, missing), conn, nil)
		table := at(decode(t, plan.Contents[0]), "providers", "astrlink").(map[string]any)
		if table["api"] != tc.api || table["baseUrl"] != origin+tc.suffix {
			t.Errorf("wrong endpoint for %q", tc.protocol)
		}
	}
	for _, m := range []*cc.Models{
		{Model: some("m"), DefaultProtocol: "unknown"},
		{Model: some("vendor/m"), DefaultProtocol: "google.generate_content"},
		{Model: some("m"), Models: []string{"vendor/m"}, ModelProtocols: map[string]string{"vendor/m": "google.generate_content"}},
	} {
		if _, err := cc.Select(m, Pi); err == nil {
			t.Errorf("accepted %+v", m)
		}
	}
	if _, err := cc.Select(&cc.Models{Model: some("vendor/m"), DefaultProtocol: "google.generate_content", ModelProtocols: map[string]string{"vendor/m": "openai.chat"}}, Pi); err != nil {
		t.Fatal(err)
	}
}

func TestPiDisablesStrictToolsOnlyForRejectedGeminiRoutes(t *testing.T) {
	conn := listed(piRoute(), "pi-route", "unknown", "gemini-4-neon")
	conn.DefaultProtocol = "google.generate_content"
	conn.Protocols["gemini-4-neon"] = "openai.chat"
	details := cc.Catalog{"pi-route": {GeminiValidatedRejected: true}, "gemini-4-neon": {GeminiValidatedRejected: true}}
	plan := planWriteWith(t, Pi, texts(missing, missing), conn, details, nil)
	sameJSON(t, plan.Contents[0], `{"providers":{"astrlink":{
		"name":"AstrLink","api":"google-generative-ai","baseUrl":"`+origin+`/v1beta","apiKey":"`+token+`",
		"models":[
			{"id":"pi-route","compat":{"supportsStrictMode":false}},
			{"id":"unknown"},
			{"id":"gemini-4-neon","api":"openai-completions","baseUrl":"`+origin+`/v1"}
		]
	}}}`)
	rewrite := planWriteWith(t, Pi, texts(plan.Contents...), conn, nil, plan.Record)
	sameStrings(t, rewrite.Conflicts)
	if strings.Contains(rewrite.Contents[0], "supportsStrictMode") {
		t.Fatal("rewriting a model with no rejection kept the override")
	}
}

func TestPiGeminiThinkingFormatFollowsTheRoutedModelAndEntry(t *testing.T) {
	google := reasoning("low", "medium", "high", "xhigh")
	google.OfficialProvider = "google"
	google.GeminiValidatedRejected = true
	entry := piEntry("my-alias", "google.generate_content", google)
	if got := entry["compat"]; !reflect.DeepEqual(got, map[string]any{"thinkingConfig": "level", "supportsStrictMode": false}) {
		t.Fatalf("alias lost Gemini compatibility settings: %v", got)
	}
	if got := piEntry("my-alias", "openai.chat", google)["compat"]; got != nil {
		t.Fatalf("Chat inherited Gemini settings: %v", got)
	}
	for _, details := range []cc.ModelDetails{
		{OfficialProvider: "google", HasReasoning: true}, // Token budget only.
		{OfficialProvider: "openai", HasReasoning: true, Reasoning: []string{"high"}},
	} {
		if got := piEntry("my-alias", "google.generate_content", details)["compat"]; got != nil {
			t.Fatalf("unexpected Gemini compatibility settings: %v", got)
		}
	}
}

func TestPiFilesKeepCommentsOtherProvidersAndPreferences(t *testing.T) {
	models := "{\n  // local servers\n  \"providers\": {\n    \"ollama\": {\"baseUrl\": \"http://localhost:11434/v1\", \"apiKey\": \"sk-other\"},\n  },\n}\n"
	settings := "{\n  \"theme\": \"dark\",\n  \"defaultProvider\": \"ollama\",\n  \"defaultModel\": \"qwen\"\n}\n"
	plan := planWrite(t, Pi, texts(models, settings), connection(piRoute()), nil)
	sameStrings(t, plan.Conflicts, "defaultProvider", "defaultModel")
	if !strings.HasPrefix(plan.Contents[0], "{\n  // local servers\n") || !strings.Contains(plan.Contents[0], `"apiKey": "sk-other"`) {
		t.Fatal(plan.Contents[0])
	}
	sameJSON(t, plan.Contents[1], `{"theme": "dark", "defaultProvider": "astrlink", "defaultModel": "pi-route"}`)
	if plan.Record.CreatedFile {
		t.Fatal("created")
	}
	removals := planRemove(t, Pi, texts(plan.Contents[0], plan.Contents[1]), plan.Record)
	if len(removals) != 2 || removals[0].Kind != cc.RemovalWrite || removals[1].Kind != cc.RemovalWrite {
		t.Fatalf("%+v", removals)
	}
	left := removals[0].Contents
	if !strings.Contains(left, "// local servers") || !strings.Contains(left, "ollama") || strings.Contains(left, "astrlink") {
		t.Fatal(left)
	}
	// The replaced settings come back.
	sameJSON(t, removals[1].Contents, settings)
}

func TestPiModelChoicesAndEditedModelListsBelongToTheUser(t *testing.T) {
	plan := planWrite(t, Pi, texts(missing, missing), connection(piRoute()), nil)
	// Saving another model in Pi's picker is not a connection change.
	picked := strings.ReplaceAll(plan.Contents[1], "astrlink", "anthropic")
	edited := strings.Replace(plan.Contents[0], `"id": "pi-route"`, `"id": "pi-route", "reasoning": true`, 1)
	if edited == plan.Contents[0] {
		t.Fatal(plan.Contents[0])
	}
	existing := texts(edited, picked)
	if state := inspect(Pi, existing, plan.Record, origin); state != cc.Configured {
		t.Fatal(state)
	}
	synced, record := planSync(t, Pi, existing, plan.Record, "http://127.0.0.1:9000")
	sameStrings(t, synced, strings.ReplaceAll(edited, "127.0.0.1:18317", "127.0.0.1:9000"), picked)
	if record.BaseURL != "http://127.0.0.1:9000/v1" {
		t.Fatal(record.BaseURL)
	}
	rewrite := planWrite(t, Pi, texts(synced...), connection(piRoute()), record)
	sameStrings(t, rewrite.Conflicts, "providers.astrlink.models", "defaultProvider")
	removals := planRemove(t, Pi, texts(synced...), record)
	if len(removals) != 2 || removals[0].Kind != cc.RemovalWrite || removals[1].Kind != cc.RemovalWrite {
		t.Fatalf("%+v", removals)
	}
	sameJSON(t, removals[0].Contents, `{"providers": {"astrlink": {"models": [{"id": "pi-route", "reasoning": true}]}}}`)
	sameJSON(t, removals[1].Contents, `{"defaultProvider": "anthropic"}`)
}

func TestPiConfirmationDescribesModelChangesWithoutExposingEntries(t *testing.T) {
	home := scratchHome(t)
	dir := mkdir(t, home.Dir(), ".pi", "agent")
	conn := listed(piRoute(), "pi-route", "new", "unchanged")
	if asked := writeAt(t, home, Pi, conn, false); asked != nil {
		t.Fatal("unexpected confirmation on first write")
	}
	path := filepath.Join(dir, "models.json")
	original, _ := readFile(t, path)
	edited := strings.NewReplacer(
		`"id": "new"`, `"id": "old"`,
		`"id": "pi-route"`, `"id": "pi-route", "maxTokens": 123, "headers": {"Authorization": "private-value"}`,
	).Replace(original)
	writeFile(t, path, edited)
	asked := writeAt(t, home, Pi, conn, false)
	if asked == nil {
		t.Fatal("expected a confirmation for the edited list")
	}
	sameStrings(t, askedKeys(asked), piModelsKey)
	raw, err := json.Marshal(asked.Keys[0])
	if err != nil || strings.Contains(string(raw), "private-value") || strings.Contains(string(raw), token) {
		t.Fatalf("unsafe confirmation or encoding error: %v", err)
	}
	sameJSON(t, string(raw), `{"key":"providers.astrlink.models","path":`+format.Encode(path)+`,
		"current":null,"next":null,"removed":false,
		"models":{"current":3,"next":3,"added":["new"],"removed":["old"],"updated":["pi-route"]}}`)
	if text, _ := readFile(t, path); text != edited {
		t.Fatal("confirmation changed the config")
	}
	writeAt(t, home, Pi, conn, true)
	if asked := writeAt(t, home, Pi, conn, false); asked != nil {
		t.Fatal("unchanged config requested another confirmation")
	}
	removeAt(t, home, Pi)
	restored, _ := readFile(t, path)
	if !reflect.DeepEqual(piList(t, restored), piList(t, edited)) {
		t.Fatal("removal did not restore the original entries")
	}
}

func TestPiModelChangesDescribeSingleEntriesAndReordering(t *testing.T) {
	updated := piModelChanges(`{"id":"main","input":["text","image"]}`, "main")
	if updated == nil || updated.Current != 1 || updated.Next != 1 {
		t.Fatalf("single model: %+v", updated)
	}
	sameStrings(t, updated.Updated, "main")
	reordered := piModelChanges(`[{"id":"a"},{"id":"b"}]`, `[{"id":"b"},{"id":"a"}]`)
	if reordered == nil || len(reordered.Added)+len(reordered.Removed)+len(reordered.Updated) != 0 {
		t.Fatalf("order alone: %+v", reordered)
	}
	for _, current := range []string{
		`[{"id":"a"},{"id":"a"}]`, `[{"name":"a"}]`,
		`{"id":"https://me:secret@example.org/"}`, `{"id":"` + token + `"}`,
	} {
		if piModelChanges(current, "main") != nil {
			t.Fatal("ambiguous or private list should use the generic confirmation")
		}
	}
}

func TestPiSyncChangesOnlyManagedModelURLsInAnEditedList(t *testing.T) {
	conn := listed(models("model", "main"), "main", "managed.v2", "custom")
	conn.Protocols = map[string]string{"managed.v2": "anthropic.messages", "custom": "google.generate_content"}
	plan := planWrite(t, Pi, texts(missing, missing), conn, nil)
	// Include a new model using the old gateway and move another to a custom URL.
	const modelsFile = `{"providers":{"astrlink":{"name":"AstrLink","api":"openai-responses","apiKey":"` + token + `","baseUrl":"%GATEWAY%/v1","models":[
		{"id":"custom","api":"google-generative-ai","baseUrl":"http://localhost:1234/v1beta"},
		{"id":"new","api":"anthropic-messages","baseUrl":"` + origin + `"},
		{"id":"managed.v2", /* keep this comment */ "api":"anthropic-messages","baseUrl":"%GATEWAY%"},
		{"id":"main","maxTokens":1234}
	]}}}`
	contents := []string{strings.ReplaceAll(modelsFile, "%GATEWAY%", origin), plan.Contents[1]}
	record := plan.Record
	for _, address := range []string{"http://127.0.0.1:9000", "http://127.0.0.1:9010"} {
		contents, record = planSync(t, Pi, texts(contents...), record, address)
		if contents[0] != strings.ReplaceAll(modelsFile, "%GATEWAY%", address) {
			t.Fatal(contents[0])
		}
		if state := inspect(Pi, texts(contents...), record, address); state != cc.Configured {
			t.Fatal(state)
		}
	}
	removal := planRemove(t, Pi, texts(contents...), record)[0]
	if removal.Kind != cc.RemovalWrite || !strings.Contains(removal.Contents, "keep this comment") ||
		!strings.Contains(removal.Contents, `"maxTokens":1234`) || !strings.Contains(removal.Contents, "http://localhost:1234/v1beta") {
		t.Fatalf("removing the provider lost user edits: %+v", removal)
	}
}

func TestPiLegacyPortSyncRequiresOwnershipOfTheList(t *testing.T) {
	conn := listed(models("model", "main"), "main", "pinned")
	conn.Protocols["pinned"] = "anthropic.messages"
	plan := planWrite(t, Pi, texts(missing, missing), conn, nil)
	delete(plan.Record.Keys, piModelURLKey("pinned"))
	const next = "http://127.0.0.1:9000"
	synced, migrated := planSync(t, Pi, texts(plan.Contents...), plan.Record, next)
	if !cc.WrittenByUs(migrated, piModelURLKey("pinned"), next, true) || !strings.Contains(synced[0], next) {
		t.Fatal("did not migrate the intact list")
	}
	edited := strings.Replace(plan.Contents[0], `"id": "main"`, `"id": "main", "maxTokens": 1234`, 1)
	existing := texts(edited, plan.Contents[1])
	if contents, record := planSync(t, Pi, existing, plan.Record, next); contents != nil || record != nil || inspect(Pi, existing, plan.Record, next) != cc.Outdated {
		t.Fatal("marked an ambiguous legacy endpoint as synced")
	}
}

func TestPiModelLimitIncludesTheDefaultAfterDeduplication(t *testing.T) {
	list := make([]string, cc.MaxListedModels)
	for i := range list {
		list[i] = "chat-" + strconv.Itoa(i)
	}
	m := &cc.Models{Model: some("default"), Models: list, DefaultProtocol: "openai.chat", ModelProtocols: map[string]string{"default": "openai.responses"}}
	if _, err := cc.Select(m, Pi); err == nil {
		t.Fatal("accepted a 501st model")
	}
	m.Model = some(list[0])
	m.Models = append(m.Models, list[0])
	selection, err := cc.Select(m, Pi)
	if err != nil || len(selection.List) != cc.MaxListedModels {
		t.Fatalf("500 unique models: %v", err)
	}
}

func TestPiEntriesNameTheOfficialThinkingLevels(t *testing.T) {
	gpt := reasoning("none", "low", "medium", "high", "xhigh", "max")
	plan := planWriteWith(t, Pi, texts(missing, missing), connection(piRoute()), route(gpt), nil)
	sameStrings(t, plan.Conflicts)
	want := decode(t, `[{"id": "pi-route", "reasoning": true, "thinkingLevelMap": {"off": "none", "minimal": null, "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"}}]`)
	if got := piList(t, plan.Contents[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	// Written in Pi's order, recorded with sorted keys.
	text := plan.Contents[0]
	if !(strings.Index(text, `"reasoning"`) < strings.Index(text, `"thinkingLevelMap"`) && strings.Index(text, `"off"`) < strings.Index(text, `"max"`)) {
		t.Fatal(text)
	}
	if plan.Record.Keys[piModelsKey] != cc.SHA256Hex(`{"id":"pi-route","reasoning":true,"thinkingLevelMap":{"high":"high","low":"low","max":"max","medium":"medium","minimal":null,"off":"none","xhigh":"xhigh"}}`) {
		t.Fatal("fingerprint")
	}
	existing := texts(plan.Contents[0], plan.Contents[1])
	if state := inspect(Pi, existing, plan.Record, origin); state != cc.Configured {
		t.Fatal(state)
	}
	if current := cc.CurrentModelsOf(Pi, []*string{existing[0], nil}); !reflect.DeepEqual(current, piCurrent("pi-route")) {
		t.Fatalf("%+v", current)
	}
	if removal := planRemove(t, Pi, existing, plan.Record)[0]; removal != deleted {
		t.Fatalf("%+v", removal)
	}

	// A model that cannot answer without reasoning has no off level.
	opus := reasoning("low", "medium", "high", "xhigh", "max")
	plan = planWriteWith(t, Pi, texts(missing, missing), connection(piRoute()), route(opus), nil)
	levels := piList(t, plan.Contents[0]).([]any)[0].(map[string]any)["thinkingLevelMap"]
	if !reflect.DeepEqual(levels, decode(t, `{"off": null, "minimal": null, "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"}`)) {
		t.Fatalf("%v", levels)
	}
	// One that reasons with no strength to choose keeps Pi's range.
	plan = planWriteWith(t, Pi, texts(missing, missing), connection(piRoute()), route(reasoning()), nil)
	if got := piList(t, plan.Contents[0]); !reflect.DeepEqual(got, decode(t, `[{"id": "pi-route", "reasoning": true}]`)) {
		t.Fatalf("%v", got)
	}
}

func TestPiThinkingLevelsReachReleasedConfigsAndEditsStayTheUsers(t *testing.T) {
	released := planWrite(t, Pi, texts(missing, missing), connection(piRoute()), nil)
	gpt := reasoning("none", "low", "medium", "high", "xhigh", "max")
	plan := planWriteWith(t, Pi, texts(released.Contents...), connection(piRoute()), route(gpt), released.Record)
	sameStrings(t, plan.Conflicts)
	if !strings.Contains(plan.Contents[0], `"thinkingLevelMap"`) {
		t.Fatal(plan.Contents[0])
	}
	// Reformatting the entry keeps it AstrLink's.
	compact := format.Encode(decode(t, plan.Contents[0]))
	if removal := planRemove(t, Pi, texts(compact, plan.Contents[1]), plan.Record)[0]; removal != deleted {
		t.Fatalf("%+v", removal)
	}
	// A level the user changed is theirs.
	edited := strings.Replace(plan.Contents[0], `"max": "max"`, `"max": null`, 1)
	if edited == plan.Contents[0] {
		t.Fatal(plan.Contents[0])
	}
	existing := texts(edited, plan.Contents[1])
	rewrite := planWriteWith(t, Pi, existing, connection(piRoute()), route(gpt), plan.Record)
	sameStrings(t, rewrite.Conflicts, "providers.astrlink.models")
	if current := cc.CurrentModelsOf(Pi, []*string{existing[0], nil}); !reflect.DeepEqual(current, piCurrent("pi-route")) {
		t.Fatalf("%+v", current)
	}
	removals := planRemove(t, Pi, existing, plan.Record)
	if removals[0].Kind != cc.RemovalWrite {
		t.Fatal("expected the edited list to stay")
	}
	entry := piList(t, removals[0].Contents).([]any)[0].(map[string]any)
	if levels := entry["thinkingLevelMap"].(map[string]any); levels["max"] != nil {
		t.Fatal(levels)
	}
}

func TestPiEntriesCarryTheLimitsTheUserSet(t *testing.T) {
	details := route(cc.ModelDetails{Reasoning: []string{"none", "high"}, HasReasoning: true, ContextWindow: cc.Some(uint64(400_000)), MaxTokens: cc.Some(uint64(64_000))})
	plan := planWriteWith(t, Pi, texts(missing, missing), connection(piRoute()), details, nil)
	entry := piList(t, plan.Contents[0]).([]any)[0].(map[string]any)
	if entry["contextWindow"] != format.Number("400000") || entry["maxTokens"] != format.Number("64000") {
		t.Fatal(entry)
	}
	existing := texts(plan.Contents...)
	want := piCurrent("pi-route")
	want.ContextWindow, want.MaxTokens = cc.Some(uint64(400_000)), cc.Some(uint64(64_000))
	if current := cc.CurrentModelsOf(Pi, existing); !reflect.DeepEqual(current, want) {
		t.Fatalf("%+v", current)
	}
	// Writing the same entry again changes nothing and asks nothing.
	again := planWriteWith(t, Pi, existing, connection(piRoute()), details, plan.Record)
	sameStrings(t, again.Conflicts)
	sameStrings(t, again.Contents, plan.Contents...)
	// Clearing the limits gives Pi its defaults back.
	cleared := planWriteWith(t, Pi, existing, connection(piRoute()), route(cc.ModelDetails{}), plan.Record)
	sameStrings(t, cleared.Conflicts)
	if got := piList(t, cleared.Contents[0]); !reflect.DeepEqual(got, decode(t, `[{"id": "pi-route"}]`)) {
		t.Fatalf("%v", got)
	}
	if removal := planRemove(t, Pi, existing, plan.Record)[0]; removal != deleted {
		t.Fatalf("%+v", removal)
	}
	limits := func(contextWindow, maxTokens *uint64) *cc.Models {
		return &cc.Models{Model: some("m"), ContextWindow: contextWindow, MaxTokens: maxTokens}
	}
	if selection, err := cc.Select(limits(cc.Some(uint64(1)), cc.Some(uint64(cc.MaxPiLimit))), Pi); err != nil ||
		*selection.Limits.ContextWindow != 1 || *selection.Limits.MaxTokens != cc.MaxPiLimit {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		models *cc.Models
		client cc.Client
	}{
		{limits(cc.Some(uint64(0)), nil), Pi},
		{limits(nil, cc.Some(uint64(cc.MaxPiLimit+1))), Pi},
		{limits(cc.Some(uint64(1)), nil), Codex},
	} {
		if _, err := cc.Select(tc.models, tc.client); err == nil {
			t.Errorf("%s took %+v", tc.client, tc.models)
		}
	}
}

func TestPiFilesPiCannotReadAreLeftAlone(t *testing.T) {
	for _, tc := range []struct {
		models, settings string
		file             int
	}{
		{`{"providers": []}`, "{}", 0},
		{"{providers: {}}", "{}", 0},
		{"[]", "{}", 0},
		{"{}", "{\n  // note\n}", 1},
		{"{}", `{"a": 1,}`, 1},
	} {
		existing := texts(tc.models, tc.settings)
		_, err := cc.PlanWrite(Pi, existing, connection(piRoute()), cc.Catalog{}, nil)
		if err == nil || err.File != tc.file || strings.Contains(err.Message, token) {
			t.Fatalf("%+v: %+v", tc, err)
		}
		if state := inspect(Pi, existing, nil, origin); state != cc.Invalid {
			t.Fatal(state)
		}
	}
	plan := planWrite(t, Pi, texts(`{"providers": {"astrlink": "broken"}}`, missing), connection(piRoute()), nil)
	sameStrings(t, plan.Conflicts, "providers.astrlink")
	if !strings.Contains(plan.Contents[0], token) {
		t.Fatal(plan.Contents[0])
	}
}

func TestPiApplyWritesBothFilesAndRemovesOnlyWhatItWrote(t *testing.T) {
	home := scratchHome(t)
	agent := mkdir(t, home.Dir(), ".pi", "agent")
	settings := filepath.Join(agent, "settings.json")
	writeFile(t, settings, "{\n  \"theme\": \"dark\"\n}\n")
	if confirmation := writeAt(t, home, Pi, connection(piRoute()), false); confirmation != nil {
		t.Fatalf("%+v", confirmation)
	}
	models := filepath.Join(agent, "models.json")
	if text, _ := readFile(t, models); !strings.Contains(text, token) {
		t.Fatal(text)
	}
	if text, _ := readFile(t, settings); !strings.Contains(text, `"defaultModel": "pi-route"`) {
		t.Fatal(text)
	}
	status := statusOf(t, home, Pi, "http://127.0.0.1:9000/")
	if status.State != cc.Outdated || !reflect.DeepEqual(status.Paths, []string{models, settings}) {
		t.Fatalf("%+v", status)
	}
	syncAt(t, home, "http://127.0.0.1:9000/")
	if text, _ := readFile(t, models); !strings.Contains(text, "http://127.0.0.1:9000/v1") {
		t.Fatal(text)
	}
	removeAt(t, home, Pi)
	if _, exists := readFile(t, models); exists {
		t.Fatal("models left")
	}
	text, _ := readFile(t, settings)
	sameJSON(t, text, `{"theme": "dark"}`)
	if _, exists := readFile(t, cc.RecordsPath(home)); exists {
		t.Fatal("records left")
	}
}

func TestAFailedPiWritePutsBackTheFilesAlreadyWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	home := scratchHome(t)
	agent := mkdir(t, home.Dir(), ".pi", "agent")
	// A dangling link reads as missing but cannot be written.
	if err := os.Symlink(filepath.Join(home.Dir(), "missing", "settings.json"), filepath.Join(agent, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cc.WriteWith(home, place(Pi), connection(piRoute()), cc.Catalog{}, tokens(), false); err == nil {
		t.Fatal("wrote")
	}
	for _, path := range []string{filepath.Join(agent, "models.json"), cc.RecordsPath(home)} {
		if _, exists := readFile(t, path); exists {
			t.Fatal(path)
		}
	}
}

func TestPiEntriesWriteImageInputFromModelMetadata(t *testing.T) {
	conn := listed(models("model", "gemini-4-neon"), "gemini-4-neon", "image-only", "audio-only", "text-only", "unknown")
	conn.DefaultProtocol = "google.generate_content"
	details := cc.Catalog{
		"gemini-4-neon": {
			HasReasoning:  true,
			Reasoning:     []string{"low", "medium", "high", "xhigh"},
			Input:         []string{"text", "image", "video", "audio", "pdf"},
			ContextWindow: cc.Some(uint64(1_048_576)),
			MaxTokens:     cc.Some(uint64(65_536)),
		},
		"image-only": {Input: []string{"image"}},
		"audio-only": {Input: []string{"audio"}},
		"text-only":  {Input: []string{"text"}},
	}
	plan := planWriteWith(t, Pi, texts(missing, missing), conn, details, nil)
	sameStrings(t, plan.Conflicts)
	want := decode(t, `[
		{
			"id": "gemini-4-neon",
			"reasoning": true,
			"thinkingLevelMap": {"off": null, "minimal": null, "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": null},
			"input": ["text", "image"],
			"contextWindow": 1048576,
			"maxTokens": 65536
		},
		{"id": "image-only", "input": ["text", "image"]},
		{"id": "audio-only"},
		{"id": "text-only"},
		{"id": "unknown"}
	]`)
	if got := piList(t, plan.Contents[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	text := plan.Contents[0]
	if !(strings.Index(text, `"thinkingLevelMap"`) < strings.Index(text, `"input"`) &&
		strings.Index(text, `"input"`) < strings.Index(text, `"contextWindow"`)) {
		t.Fatalf("wrong property order: %s", text)
	}
	// Rewriting an earlier config that lacked `input` upgrades cleanly without conflicts.
	legacy := planWriteWith(t, Pi, texts(missing, missing), connection(piRoute()), route(reasoning("low", "high")), nil)
	withImage := reasoning("low", "high")
	withImage.Input = []string{"text", "image", "pdf"}
	upgraded := planWriteWith(t, Pi, texts(legacy.Contents...), connection(piRoute()), route(withImage), legacy.Record)
	sameStrings(t, upgraded.Conflicts)
	entry := piList(t, upgraded.Contents[0]).([]any)[0].(map[string]any)
	if !reflect.DeepEqual(entry["input"], []any{"text", "image"}) {
		t.Fatalf("upgraded input = %v, want [text image]", entry["input"])
	}
	// Rewriting back to text-only drops `input` cleanly.
	downgraded := planWriteWith(t, Pi, texts(upgraded.Contents...), connection(piRoute()), route(cc.ModelDetails{Input: []string{"text"}}), upgraded.Record)
	sameStrings(t, downgraded.Conflicts)
	if got := piList(t, downgraded.Contents[0]); !reflect.DeepEqual(got, decode(t, `[{"id": "pi-route"}]`)) {
		t.Fatalf("downgraded models = %v", got)
	}
	// User edits to `input` count as conflicts and survive removal.
	edited := strings.Replace(upgraded.Contents[0], `"image"`, `"text"`, 1)
	if edited == upgraded.Contents[0] {
		t.Fatal(upgraded.Contents[0])
	}
	existing := texts(edited, upgraded.Contents[1])
	rewrite := planWriteWith(t, Pi, existing, connection(piRoute()), route(withImage), upgraded.Record)
	sameStrings(t, rewrite.Conflicts, piModelsKey)
	if removal := planRemove(t, Pi, existing, upgraded.Record)[0]; removal.Kind != cc.RemovalWrite {
		t.Fatalf("expected user-edited list to stay: %+v", removal)
	}
}

func TestPiResolvesGeminiMetadataIntoImageInputAndThinkingLevels(t *testing.T) {
	caller := &metadataControlCaller{
		t: t,
		responses: map[string]json.RawMessage{
			"gemini-4-argon": json.RawMessage(`{
					"provider":"google",
					"model":"gemini-4-argon",
					"reasoning":true,
					"reasoning_levels":["low","medium","high"]
				}`),
			"gemini-helium": json.RawMessage(`{
					"provider":"google",
					"model":"gemini-helium",
					"reasoning":true,
					"reasoning_levels":["minimal","low","medium","high","xhigh"]
				}`),
			"gemini-4-neon": json.RawMessage(`{
					"provider":"google",
					"model":"gemini-4-neon",
					"reasoning":true,
					"reasoning_levels":["low","medium","high","xhigh"],
					"context_tokens":1048576,
					"output_tokens":65536,
					"input":["text","image","video","audio","pdf"]
				}`),
			"deepseek-chat": json.RawMessage(`{
					"provider":"deepseek",
					"model":"deepseek-chat",
					"reasoning":false,
					"reasoning_levels":[],
					"context_tokens":128000,
					"output_tokens":8192,
					"input":["text"]
				}`),
		},
	}
	gateway := metadataSnippetGateway{
		inferenceURL: origin,
		pricing:      control.Pricing{API: &control.API{Caller: caller}},
	}
	selection := &cc.Models{
		Model:           cc.Some("gemini-4-neon"),
		Models:          []string{"gemini-4-neon", "gemini-4-argon", "gemini-helium", "deepseek-chat"},
		DefaultProtocol: "google.generate_content",
		ModelProtocols:  map[string]string{"deepseek-chat": "openai.chat"},
	}
	files, err := cc.SnippetFiles(t.Context(), gateway, t.TempDir(), "token_01", Pi, selection, origin, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d snippet files, want 2", len(files))
	}
	want := []contract.ModelMetadataQuery{
		{TokenID: "token_01", Protocol: "openai.chat", Streaming: true, Models: []string{"deepseek-chat"}},
		{TokenID: "token_01", Protocol: "google.generate_content", Streaming: true, Models: []string{"gemini-4-neon", "gemini-4-argon", "gemini-helium"}},
	}
	if !reflect.DeepEqual(caller.queries, want) {
		t.Fatalf("wrong Pi routes: %+v", caller.queries)
	}
	entries := piList(t, files[0].Contents).([]any)
	byID := map[string]map[string]any{}
	for _, item := range entries {
		entry := item.(map[string]any)
		byID[entry["id"].(string)] = entry
	}
	if got := byID["gemini-4-neon"]["input"]; !reflect.DeepEqual(got, []any{"text", "image"}) {
		t.Fatalf("gemini-4-neon input = %v, want [text image]", got)
	}
	if _, hasInput := byID["deepseek-chat"]["input"]; hasInput {
		t.Fatalf("deepseek-chat unexpectedly set input: %v", byID["deepseek-chat"]["input"])
	}
	for id, want := range map[string]string{
		"gemini-4-argon": `{"off":null,"minimal":null,"low":"low","medium":"medium","high":"high","xhigh":null,"max":null}`,
		"gemini-4-neon":  `{"off":null,"minimal":null,"low":"low","medium":"medium","high":"high","xhigh":"xhigh","max":null}`,
		"gemini-helium":  `{"off":null,"minimal":"minimal","low":"low","medium":"medium","high":"high","xhigh":"xhigh","max":null}`,
	} {
		if got := byID[id]["thinkingLevelMap"]; !reflect.DeepEqual(got, decode(t, want)) {
			t.Errorf("%s thinking levels = %v, want %s", id, got, want)
		}
		if got := byID[id]["compat"]; !reflect.DeepEqual(got, map[string]any{"thinkingConfig": "level"}) {
			t.Errorf("%s compat = %v, want thinking levels", id, got)
		}
	}
}
