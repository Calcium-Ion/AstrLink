package ingress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

// harnessSkillCatalog is the catalog DeepSeek Harness sends as a user message
// when the placeholder skill is installed.
const harnessSkillCatalog = "<system-reminder>\n" +
	"A skill is a reusable set of task-specific instructions. The following skills are available in this session:\n\n" +
	"<available_skills>\n" +
	"- `redaction-placeholders`: Handle redaction placeholders such as &lt;SECRET_…&gt;. Copy them byte for byte.\n" +
	"</available_skills>\n\n" +
	"If the user names a skill, or the task clearly matches a skill's description, call the `skill` tool with the exact skill name before taking task actions. Load all applicable skills, then follow their full instructions. This catalog contains summaries only; do not infer or follow a skill's instructions until it has been loaded.\n" +
	"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill.\n" +
	"</system-reminder>"

const harnessSkillSecret = "abcdefghijklmnop123456"

func harnessSkillRequestBody(t *testing.T) string {
	t.Helper()
	catalog, err := json.Marshal(harnessSkillCatalog)
	if err != nil {
		t.Fatal(err)
	}
	return `{"model":"gpt-5","messages":[{"role":"system","content":"be brief"},` +
		`{"role":"user","content":` + string(catalog) + `},` +
		`{"role":"user","content":"api_key=` + harnessSkillSecret + `"}]}`
}

func harnessSkillPolicy() privacy.Policy {
	return privacy.Policy{
		Enabled: true, Mode: privacy.ModeRegex, Action: privacy.ActionRedact, PlaceholderNotice: true,
	}
}

// TestPrivacyHarnessSkillCatalogReplacesTheNotice sends the same body from
// DeepSeek Harness and from other clients. Only the client that renders the
// catalog skips the notice; every request is redacted.
func TestPrivacyHarnessSkillCatalogReplacesTheNotice(t *testing.T) {
	filter := testPrivacyEngine(t, harnessSkillPolicy(), nil)
	for _, test := range []struct {
		name      string
		userAgent string
		notice    bool
	}{
		{"deepseek harness", "deepseek-harness/0.2.1 (darwin; arm64)", false},
		{"other client", "OpenAI/Python 1.99.0", true},
		{"codex", "codex_cli_rs/0.80.0 (Mac OS 26.0.0; arm64) iTerm.app/3.6.0", true},
		{"no user agent", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &memoryRequestRecordStore{}
			var forwarded []byte
			handler := NewWithDependencies(Dependencies{
				Resolver: resolverFunc(func(context.Context, endpoint.ResolveRequest) (endpoint.Resolved, error) {
					return endpoint.Resolved{Endpoint: validEndpoint(contract.ProtocolOpenAIChat, false)}, nil
				}),
				PrivacyFilter:  filter,
				RequestRecords: records,
				Forwarder: transport.New(roundTripFunc(func(request *http.Request) (*http.Response, error) {
					body, err := io.ReadAll(request.Body)
					if err != nil {
						return nil, err
					}
					forwarded = body
					return jsonResponse(http.StatusOK, `{"choices":[{"message":{"content":"ok"}}]}`), nil
				})),
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(harnessSkillRequestBody(t)))
			request.Header.Set("Content-Type", "application/json")
			if test.userAgent != "" {
				request.Header.Set("User-Agent", test.userAgent)
			} else {
				request.Header.Del("User-Agent")
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK || forwarded == nil {
				t.Fatalf("status=%d forwarded=%s body=%s", response.Code, forwarded, response.Body)
			}
			if strings.Contains(string(forwarded), harnessSkillSecret) {
				t.Fatalf("secret forwarded: %s", forwarded)
			}
			notices, want := 0, "redact · 1 · skill"
			if test.notice {
				notices, want = 1, "redact · 1 · notice"
			}
			if got := strings.Count(string(forwarded), "redaction markers of the form"); got != notices {
				t.Fatalf("notices=%d, want %d: %s", got, notices, forwarded)
			}
			if !strings.Contains(string(forwarded), "`redaction-placeholders`") {
				t.Fatalf("catalog was not forwarded: %s", forwarded)
			}
			if len(records.records) != 1 {
				t.Fatalf("records=%d", len(records.records))
			}
			events := privacyEvents(records.records[0].Events)
			if len(events) != 1 || events[0].Summary != want {
				t.Fatalf("privacy events=%#v, want %q", events, want)
			}
		})
	}
}

// A plugin that is not trusted sees the body as the upstream would, so the
// catalog of the client that sent it decides the notice there too.
func TestPluginBodyViewReadsTheHarnessSkillCatalog(t *testing.T) {
	handler := NewWithDependencies(Dependencies{PrivacyFilter: testPrivacyEngine(t, harnessSkillPolicy(), nil)})
	for client, notice := range map[contract.ClientType]bool{
		contract.ClientDeepSeekHarness: false,
		contract.ClientCodex:           true,
		"":                             true,
	} {
		t.Run(string(client), func(t *testing.T) {
			session := &recordSession{clientType: client, sessionID: "session"}
			view := handler.pluginBodyView(session, Request{Protocol: contract.ProtocolOpenAIChat, Model: "gpt-5"}, "")
			if view == nil {
				t.Fatal("no body view")
			}
			got, err := view(t.Context(), contract.ProtocolOpenAIChat, []byte(harnessSkillRequestBody(t)))
			if err != nil || got.Blocked || got.Restore == nil {
				t.Fatalf("view=%#v err=%v", got, err)
			}
			if strings.Contains(string(got.Body), harnessSkillSecret) {
				t.Fatalf("plugin saw the secret: %s", got.Body)
			}
			if has := strings.Contains(string(got.Body), "redaction markers of the form"); has != notice {
				t.Fatalf("notice=%t, want %t: %s", has, notice, got.Body)
			}
		})
	}
}
