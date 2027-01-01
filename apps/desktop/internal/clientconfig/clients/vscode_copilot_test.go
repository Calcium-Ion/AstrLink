package clients

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

func vscodeFile(home agents.Home) string {
	return filepath.Join(VSCodeCopilot.Dir(home, "stable"), "chatLanguageModels.json")
}

func vscodeRead(t *testing.T, home agents.Home) any {
	t.Helper()
	text, _ := readFile(t, vscodeFile(home))
	return vscodeJSON(t, text)
}

func vscodeJSON(t *testing.T, text string) any {
	t.Helper()
	value, err := cc.ReadJSON(VSCodeCopilot.Files()[0], text)
	if err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return value
}

func TestVSCodeWritesOneGroupWithTheDefaultFirst(t *testing.T) {
	home := scratchHome(t)
	stable := targeted(t, VSCodeCopilot, "stable")
	mkdir(t, VSCodeCopilot.Dir(home, "stable"))
	if VSCodeCopilot.Detected(home, "insiders") {
		t.Fatal("insiders detected")
	}
	chosen := listed(models("model", "gpt-5.5"), "claude-sonnet-5", "gpt-5.5", "deepseek-v4")
	chosen.Target = "stable"
	chosen.Protocols = map[string]string{"gpt-5.5": "openai.responses", "claude-sonnet-5": "anthropic.messages"}
	details := cc.Catalog{"gpt-5.5": {
		Reasoning: []string{"none", "low", "medium", "high"}, HasReasoning: true,
		ContextWindow: cc.Some(uint64(400_000)), MaxTokens: cc.Some(uint64(128_000)),
	}}
	if asked := writePlace(t, home, stable, chosen, details, false); asked != nil {
		t.Fatalf("%+v", asked)
	}
	bearer := "Bearer " + token
	want := []any{map[string]any{
		"name":   "AstrLink",
		"vendor": "customendpoint",
		"models": []any{
			map[string]any{"id": "gpt-5.5", "name": "gpt-5.5", "url": origin + "/v1/responses",
				"apiType": "responses", "toolCalling": true, "vision": false,
				"maxInputTokens": number(272_000), "maxOutputTokens": number(128_000), "thinking": true,
				"supportsReasoningEffort": []any{"low", "medium", "high"}, "statefulResponses": false,
				"requestHeaders": map[string]any{"Authorization": bearer}},
			map[string]any{"id": "claude-sonnet-5", "name": "claude-sonnet-5", "url": origin + "/v1/messages",
				"apiType": "messages", "toolCalling": true, "vision": false,
				"maxInputTokens": number(128_000), "maxOutputTokens": number(16_000),
				"requestHeaders": map[string]any{"x-api-key": token}},
			map[string]any{"id": "deepseek-v4", "name": "deepseek-v4", "url": origin + "/v1/chat/completions",
				"apiType": "chat-completions", "toolCalling": true, "vision": false,
				"maxInputTokens": number(128_000), "maxOutputTokens": number(16_000),
				"requestHeaders": map[string]any{"Authorization": bearer}},
		},
	}}
	if got := vscodeRead(t, home); !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	statuses, err := cc.StatusOf(home, []cc.Client{VSCodeCopilot}, origin, tokens())
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.Target != nil && *status.Target == "stable" && (status.State != cc.Configured || *status.Models.Model != "gpt-5.5") {
			t.Fatalf("%+v", status)
		}
	}

	// VS Code keeps a per-model option in the group; it stays.
	text, _ := readFile(t, vscodeFile(home))
	groups := vscodeRead(t, home).([]any)
	groups[0].(map[string]any)["settings"] = map[string]any{"gpt-5.5": map[string]any{"reasoningEffort": "high"}}
	writeFile(t, vscodeFile(home), format.EncodePretty(groups))
	syncAt(t, home, "http://127.0.0.1:9000/")
	synced := vscodeRead(t, home).([]any)
	if at(synced[0], "models").([]any)[1].(map[string]any)["url"] != "http://127.0.0.1:9000/v1/messages" ||
		at(synced[0], "settings", "gpt-5.5", "reasoningEffort") != "high" {
		t.Fatalf("%v", synced)
	}
	statuses, err = cc.StatusOf(home, []cc.Client{VSCodeCopilot}, "http://127.0.0.1:9000", tokens())
	if err != nil || statuses[0].State != cc.Configured {
		t.Fatalf("%+v %v", statuses, err)
	}
	if now, _ := readFile(t, vscodeFile(home)); now == text {
		t.Fatal("sync changed nothing")
	}

	removePlace(t, home, stable)
	if _, exists := readFile(t, vscodeFile(home)); exists {
		t.Fatal("file left")
	}
}

const vscodeUser = "[\n\t{\n\t\t\"name\": \"My vLLM\",\n\t\t\"vendor\": \"customendpoint\",\n\t\t\"apiKey\": \"${input:chat.lm.secret.5f2a91c0}\",\n\t\t\"models\": []\n\t}\n]"

func TestVSCodeAddsItsGroupAfterTheUsersAndTakesItOutAgain(t *testing.T) {
	home := scratchHome(t)
	stable := targeted(t, VSCodeCopilot, "stable")
	writeFile(t, vscodeFile(home), vscodeUser)
	chosen := connection(models("model", "deepseek-v4"))
	chosen.Target = "stable"
	if asked := writePlace(t, home, stable, chosen, cc.Catalog{}, false); asked != nil {
		t.Fatalf("%+v", asked)
	}
	written := vscodeRead(t, home).([]any)
	if at(written[0], "name") != "My vLLM" || at(written[1], "name") != "AstrLink" {
		t.Fatalf("%v", written)
	}

	removePlace(t, home, stable)
	if got := vscodeRead(t, home); !reflect.DeepEqual(got, vscodeJSON(t, vscodeUser)) {
		t.Fatalf("%v", got)
	}
}

func TestVSCodePartialLimitsAndUnadjustableThinking(t *testing.T) {
	c := connection(models("model", "m"))
	for _, tc := range []struct {
		d             cc.ModelDetails
		input, output uint64
	}{
		{cc.ModelDetails{ContextWindow: cc.Some(uint64(8192))}, 4096, 4096},
		{cc.ModelDetails{MaxTokens: cc.Some(uint64(4096))}, 128000, 4096},
		{cc.ModelDetails{InputTokens: cc.Some(uint64(23000)), ContextWindow: cc.Some(uint64(32000)), MaxTokens: cc.Some(uint64(4000))}, 23000, 4000},
	} {
		tc.d.HasReasoning = true
		entry := vscodeModelEntry("m", "openai.chat", c, cc.Catalog{"m": tc.d})
		if entry["maxInputTokens"] != number(tc.input) || entry["maxOutputTokens"] != number(tc.output) ||
			entry["thinking"] != true || entry["supportsReasoningEffort"] != nil {
			t.Fatalf("partial limits: %v", entry)
		}
	}
}

func TestVSCodeDerivesVisionFromModelInput(t *testing.T) {
	home := scratchHome(t)
	stable := targeted(t, VSCodeCopilot, "stable")
	mkdir(t, VSCodeCopilot.Dir(home, "stable"))
	chosen := listed(
		models("model", "auto/claude-sonnet-5"),
		"auto/claude-sonnet-5", "auto/gpt-5.5", "text-only", "unknown-model",
	)
	chosen.Target = "stable"
	chosen.Protocols = map[string]string{
		"auto/claude-sonnet-5": "anthropic.messages",
		"auto/gpt-5.5":         "openai.responses",
	}
	details := cc.Catalog{
		"auto/claude-sonnet-5": {
			Input:         []string{"text", "image"},
			ContextWindow: cc.Some(uint64(200_000)),
			MaxTokens:     cc.Some(uint64(64_000)),
		},
		"auto/gpt-5.5": {
			Input:         []string{"text", "image", "pdf"},
			ContextWindow: cc.Some(uint64(400_000)),
			MaxTokens:     cc.Some(uint64(128_000)),
		},
		"text-only": {
			Input:         []string{"text"},
			ContextWindow: cc.Some(uint64(128_000)),
			MaxTokens:     cc.Some(uint64(8_192)),
		},
	}
	if asked := writePlace(t, home, stable, chosen, details, false); asked != nil {
		t.Fatalf("%+v", asked)
	}
	groups := vscodeRead(t, home).([]any)
	entries := at(groups[0], "models").([]any)
	gotVision := map[string]any{}
	for _, item := range entries {
		entry := item.(map[string]any)
		gotVision[entry["id"].(string)] = entry["vision"]
	}
	wantVision := map[string]any{
		"auto/claude-sonnet-5": true,
		"auto/gpt-5.5":         true,
		"text-only":            false,
		"unknown-model":        false,
	}
	if !reflect.DeepEqual(gotVision, wantVision) {
		t.Fatalf("vision flags = %v, want %v", gotVision, wantVision)
	}
}

type metadataControlCaller struct {
	t         *testing.T
	responses map[string]json.RawMessage
	queries   []contract.ModelMetadataQuery
}

func (c *metadataControlCaller) Call(_ context.Context, req control.Request) (control.Response, error) {
	query, ok := req.Body.(contract.ModelMetadataQuery)
	if !ok || req.Method != http.MethodPost || req.Path != "/control/v1/model-metadata/resolve" || query.TokenID != "token_01" || !query.Protocol.IsModelFormat() {
		c.t.Fatalf("unexpected metadata request: %+v", req)
	}
	c.queries = append(c.queries, query)
	entries := map[string]json.RawMessage{}
	for _, id := range query.Models {
		if body, ok := c.responses[id]; ok {
			entries[id] = body
		}
	}
	body, err := json.Marshal(entries)
	return control.Response{Status: http.StatusOK, Body: body}, err
}

type metadataSnippetGateway struct {
	inferenceURL string
	pricing      control.Pricing
}

func (g metadataSnippetGateway) Session() (string, string, bool) {
	return g.inferenceURL, "session", true
}

func (metadataSnippetGateway) ListAccessTokens(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"items":[{"id":"token_01","name":"Laptop","hint":"astr_…AAA0"}]}`), nil
}

func (metadataSnippetGateway) RevealAccessToken(context.Context, string) (string, error) {
	return token, nil
}

func (g metadataSnippetGateway) ResolveModels(ctx context.Context, query contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	return control.ResolveModels(ctx, g.pricing.API, query)
}

func (metadataSnippetGateway) GeminiValidatedRejections(context.Context, string, []string) ([]string, error) {
	return nil, nil
}

func (metadataSnippetGateway) CodexModels(context.Context, string, string, []string) (cc.Catalog, error) {
	return cc.Catalog{}, nil
}

func TestVSCodeResolvesGroupedModelMetadataIntoVision(t *testing.T) {
	caller := &metadataControlCaller{
		t: t,
		responses: map[string]json.RawMessage{
			"auto/claude-sonnet-5": json.RawMessage(`{
					"provider":"anthropic",
					"model":"claude-sonnet-5",
					"reasoning":true,
					"reasoning_levels":["none","low","high"],
					"context_tokens":200000,
					"output_tokens":64000,
					"input":["text","image"]
				}`),
			"auto/deepseek-chat": json.RawMessage(`{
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
		Model:          cc.Some("auto/claude-sonnet-5"),
		Models:         []string{"auto/claude-sonnet-5", "auto/deepseek-chat", "auto/unknown"},
		ModelProtocols: map[string]string{"auto/claude-sonnet-5": "anthropic.messages"},
	}
	files, err := cc.SnippetFiles(t.Context(), gateway, t.TempDir(), "token_01", VSCodeCopilot, selection, origin, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d snippet files, want 1", len(files))
	}
	groups := vscodeJSON(t, files[0].Contents).([]any)
	entries := at(groups[0], "models").([]any)
	byID := map[string]map[string]any{}
	for _, item := range entries {
		entry := item.(map[string]any)
		byID[entry["id"].(string)] = entry
	}
	if got := byID["auto/claude-sonnet-5"]["vision"]; got != true {
		t.Fatalf("auto/claude-sonnet-5 vision = %v, want true (entry=%v)", got, byID["auto/claude-sonnet-5"])
	}
	if got := byID["auto/claude-sonnet-5"]["maxInputTokens"]; got != number(136_000) {
		t.Fatalf("auto/claude-sonnet-5 maxInputTokens = %v, want 136000", got)
	}
	if got := byID["auto/claude-sonnet-5"]["maxOutputTokens"]; got != number(64_000) {
		t.Fatalf("auto/claude-sonnet-5 maxOutputTokens = %v, want 64000", got)
	}
	if got := byID["auto/deepseek-chat"]["vision"]; got != false {
		t.Fatalf("auto/deepseek-chat vision = %v, want false", got)
	}
	if got := byID["auto/unknown"]["vision"]; got != false {
		t.Fatalf("auto/unknown vision = %v, want false", got)
	}
	want := []contract.ModelMetadataQuery{
		{TokenID: "token_01", Protocol: "openai.chat", Models: []string{"auto/deepseek-chat", "auto/unknown"}},
		{TokenID: "token_01", Protocol: "anthropic.messages", Models: []string{"auto/claude-sonnet-5"}},
	}
	if !reflect.DeepEqual(caller.queries, want) {
		t.Fatalf("metadata requests = %v, want %v", caller.queries, want)
	}
}
