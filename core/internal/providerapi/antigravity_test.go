package providerapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"

	"github.com/QuantumNous/astrlink/core/internal/providerapi"
)

func TestAntigravityCatalogOmitsNonChatModels(t *testing.T) {
	var catalog providerapi.AntigravityCatalog
	if err := json.Unmarshal([]byte(`{"models":{
		"":{},"   ":{},"chat_20706":{},"chat_future":{},
		"tab_flash_lite_preview":{},"tab_future":{},
		"gemini-2.5-flash-thinking":{},"gemini-2.5-pro":{},
		"gemini-2.5-flash":{},"gemini-3-flash":{},
		"claude-sonnet-4-6":{},"gpt-oss-120b-medium":{},"future-chat-model":{}
	}}`), &catalog); err != nil {
		t.Fatal(err)
	}
	want := []string{"claude-sonnet-4-6", "future-chat-model", "gemini-2.5-flash", "gemini-2.5-flash-thinking", "gemini-2.5-pro", "gemini-3-flash", "gpt-oss-120b-medium"}
	if got := catalog.IDs(); !slices.Equal(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
}

func TestAntigravityAgentEnvelope(t *testing.T) {
	const first = `{"role":"user","parts":[{"text":"hello"}]}`
	const history = first + `,
    {"role":"model","parts":[{"text":"running"},{"functionCall":{"name":"weather"}}]},
    {"role":"model","parts":[{"functionResponse":{}},{"function_response":{}}]},
    {"role":"model","parts":[{"text":"done"},{"functionResponse":{}}]}`
	for _, session := range []string{"", "explicit"} {
		send := func(account, contents string) ojson.Result {
			body := fmt.Sprintf(`{"contents":[%s],"sessionId":%q,"labels":{"custom":"keep"},
                "safetySettings":[{}],"generationConfig":{"maxOutputTokens":42},
                "tools":[{"functionDeclarations":[{"name":"weather"}]}],
                "toolConfig":{"functionCallingConfig":{"mode":"AUTO","allowedFunctionNames":["weather"]}}}`, contents, session)
			return antigravityBody(t, account, "claude-sonnet", body)
		}
		initial := send("a", first)
		second := send("a", history)
		other := send("b", history)
		var previous int64
		uuid := `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`
		pattern := regexp.MustCompile(`^agent/(` + uuid + `)/([0-9]{13,})/(` + uuid + `)/([0-9]+)$`)
		for i, doc := range []ojson.Result{initial, second, other} {
			parts := pattern.FindStringSubmatch(doc.Get("requestId").String())
			if parts == nil {
				t.Fatalf("invalid agent request id %s", doc.Get("requestId").Raw)
			}
			stamp, err := strconv.ParseInt(parts[2], 10, 64)
			if err != nil || (i == 1 && stamp <= previous) {
				t.Fatalf("timestamps %d -> %d: %v", previous, stamp, err)
			}
			previous = stamp
			turns, step := 2, 5
			if i == 0 {
				turns, step = 0, 0
			}
			if parts[4] != strconv.Itoa(step+1) {
				t.Errorf("next step = %s, expected %d", parts[4], step+1)
			}
			for path, want := range map[string]string{
				"requestType": "agent", "userAgent": "antigravity",
				"request.labels.custom":     "keep",
				"request.labels.cascade_id": parts[1], "request.labels.root_cascade_id": parts[1],
				"request.labels.trajectory_id": parts[3], "request.labels.request_id": parts[3] + "-" + strconv.Itoa(turns),
				"request.labels.last_step_index": strconv.Itoa(step), "request.labels.used_claude": "true",
				"request.labels.used_claude_conservative": "false", "request.labels.used_non_gemini_model": "true",
				"request.toolConfig.functionCallingConfig.mode":                   "VALIDATED",
				"request.toolConfig.functionCallingConfig.allowedFunctionNames.0": "weather",
			} {
				if got := doc.Get(path); got.Type != ojson.String || got.Str != want {
					t.Errorf("%s = %s, want %q", path, got.Raw, want)
				}
			}
			if doc.Get("request.safetySettings").Exists() || doc.Get("toolConfig").Exists() || doc.Get("request.generationConfig.maxOutputTokens").Int() != 42 {
				t.Fatalf("invalid envelope fields: %s", doc.Raw)
			}
		}
		for _, path := range []string{"request.sessionId", "request.labels.cascade_id", "request.labels.trajectory_id"} {
			a, b, c := initial.Get(path).String(), second.Get(path).String(), other.Get(path).String()
			if a == "" || a != b || a == c {
				t.Errorf("account/session isolation for %s: %q %q %q", path, a, b, c)
			}
		}
	}
}

func TestAntigravityImageAndGeminiEnvelopes(t *testing.T) {
	const body = `{"contents":[{"role":"user","parts":[{"text":"draw"}]}],
        "generationConfig":{"maxOutputTokens":123,"temperature":0.5},"safetySettings":[{}]}`
	image := antigravityBody(t, "a", "gemini-Image", body)
	if image.Get("requestType").String() != "image_gen" ||
		!regexp.MustCompile(`^image_gen/[0-9]{13,}/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}/12$`).MatchString(image.Get("requestId").String()) ||
		image.Get("request.labels").Exists() || image.Get("request.sessionId").Exists() {
		t.Fatalf("image envelope = %s", image.Raw)
	}
	gemini := antigravityBody(t, "a", "gemini-test", body)
	for _, doc := range []ojson.Result{image, gemini} {
		if doc.Get("request.safetySettings").Exists() || doc.Get("request.generationConfig.maxOutputTokens").Exists() || doc.Get("request.generationConfig.temperature").Float() != 0.5 {
			t.Errorf("generation config = %s", doc.Raw)
		}
	}
	for _, field := range []string{"used_claude", "used_non_gemini_model"} {
		if got := gemini.Get("request.labels." + field); got.Type != ojson.String || got.Str != "false" {
			t.Errorf("%s = %s", field, got.Raw)
		}
	}
}

func antigravityBody(t *testing.T, account, model, body string) ojson.Result {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(body))
	auth := make(http.Header)
	auth.Set(providerapi.AntigravityProjectHeader, "shared-project")
	auth.Set(providerapi.AntigravityAccountHeader, account)
	if _, err := providerapi.AntigravityRequest(req, auth, "service"); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	return ojson.ParseBytes(raw)
}

func TestAntigravityClaudeToolMode(t *testing.T) {
	for _, tc := range []struct{ config, path, want string }{
		{`"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`, "toolConfig.functionCallingConfig.mode", "NONE"},
		{`"tool_config":{"function_calling_config":{"mode":" none "}}`, "tool_config.function_calling_config.mode", "NONE"},
		{`"tool_config":{"otherSetting":true}`, "tool_config.functionCallingConfig.mode", "VALIDATED"},
	} {
		doc := antigravityBody(t, "a", "claude-sonnet", `{"contents":[],"tools":[{}],`+tc.config+`}`)
		if got := doc.Get("request." + tc.path).String(); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.path, got, tc.want)
		}
		if strings.HasPrefix(tc.path, "tool_config") && doc.Get("request.toolConfig").Exists() {
			t.Errorf("added duplicate toolConfig: %s", doc.Raw)
		}
	}
}
