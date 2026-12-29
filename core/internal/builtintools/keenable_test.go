package builtintools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

func TestKeenableSearch(t *testing.T) {
	const page = "https://example.org/doc"
	for _, tc := range []struct {
		name, base                  string
		args, options               Object
		path, body, content, action string
	}{
		{"search", "https://api.keenable.ai", Object{"query": "fact"}, nil,
			"/v1/search", `{"max_results":5,"query":"fact"}`, "result snippet", "search"},
		{"one site", "https://api.keenable.ai/v1/", Object{"query": "fact"}, Object{"filters": Object{"allowed_domains": []string{"example.org"}}},
			"/v1/search", `{"max_results":5,"query":"fact","site":"example.org"}`, "result snippet", "search"},
		{"multiple sites", "http://API.KEENABLE.AI:80/v1/search", Object{"action": "search", "query": "fact"}, Object{"search_context_size": "high", "filters": Object{"allowed_domains": []any{"example.org", "example.net"}, "blocked_domains": []any{"news.example.org"}}},
			"/v1/search", `{"exclude_domains":["news.example.org"],"max_results":10,"query":"fact site:example.org OR site:example.net"}`, "result snippet", "search"},
		{"open", "https://api.keenable.ai/v1/search", Object{"action": "open", "url": page}, nil,
			"/v1/fetch", `{"urls":["https://example.org/doc"]}`, "full page", "open_page"},
		{"cached find", "https://api.keenable.ai/v1", Object{"action": "find", "url": page, "pattern": "DETAILS"}, Object{"external_web_access": false},
			"/v1/fetch", `{"retrieval":{"max_age_hours":-1},"urls":["https://example.org/doc"]}`, "details", "find_in_page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.Scheme != "https" || !strings.EqualFold(r.URL.Host, "api.keenable.ai") || r.URL.Path != tc.path || r.URL.RawQuery != "" {
					t.Fatalf("request %s %s", r.Method, r.URL)
				}
				if r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Authorization") != "" ||
					r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Keenable-Title") != "" ||
					strings.Contains(strings.ToLower(Text(r.Header)), "astrlink") {
					t.Fatal("unexpected upstream headers")
				}
				if body := readBody(t, r); body != tc.body {
					t.Fatalf("got %s, want %s", body, tc.body)
				}
				item := Object{"url": page, "title": "A result", "snippet": "result snippet"}
				if tc.path == "/v1/fetch" {
					item = Object{"url": page, "title": "A result", "status": "ok", "content": "full page with details"}
				}
				body := Text(Object{"results": []any{item}, "usage": Object{"count": 1}})
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			executor := Executor{Secrets: testSecrets{}, Client: client}
			result, err := executor.Execute(t.Context(), contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: tc.base}, Invocation{Kind: "web_search", Arguments: tc.args, Options: tc.options})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || len(result.Items) != 1 || Map(result.Items[0]["action"])["type"] != tc.action ||
				len(result.Sources) != 1 || result.Sources[0]["url"] != page || result.Sources[0]["title"] != "A result" ||
				!strings.Contains(result.Output, tc.content) || result.Usage["count"] != float64(1) {
				t.Fatalf("calls %d, result %+v", calls, result)
			}
		})
	}
}

type emptySearchSecrets struct{ testSecrets }

func (emptySearchSecrets) Get(context.Context, secretstore.Ref) ([]byte, error) {
	return []byte("  "), nil
}

func TestKeenableRequiresKeyAndSupportedOptions(t *testing.T) {
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.keenable.ai"}
	for _, tc := range []struct {
		name    string
		secrets secretstore.SecretStore
		options Object
		want    string
	}{
		{"missing store", nil, nil, "credential"},
		{"blank key", emptySearchSecrets{}, nil, "API key"},
		{"unsupported location", testSecrets{}, Object{"user_location": Object{"country": "US"}}, "user_location"},
		{"invalid sites", testSecrets{}, Object{"filters": Object{"allowed_domains": []any{"example.org", 123}}}, "allowed_domains"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor := Executor{Secrets: tc.secrets, Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				t.Fatal("unexpected API request")
				return nil, nil
			})}}
			_, err := executor.Execute(t.Context(), config, Invocation{Kind: "web_search", Arguments: Object{"query": "fact"}, Options: tc.options})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %s", err, tc.want)
			}
		})
	}
}

func TestKeenablePageFailure(t *testing.T) {
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.keenable.ai"}
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		body := `{"results":[{"url":"https://example.org/doc","status":"failed","error":{"code":"fetch_failed","message":"private details"}}]}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	executor := Executor{Secrets: testSecrets{}, Client: client}
	_, err := executor.Execute(t.Context(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "open", "url": "https://example.org/doc"}})
	if err == nil || err.Error() != "page extraction failed: fetch_failed" {
		t.Fatalf("err %v", err)
	}
}
