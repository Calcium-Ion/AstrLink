package builtintools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestExaSearchBackend(t *testing.T) {
	var address string
	var body Object
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		address = r.URL.String()
		body = decode(t, readBody(t, r))
		if r.URL.Path == "/search" {
			return Object{
				"results":  []any{Object{"title": "Source", "url": "https://example.com/fact", "highlights": []any{"Verified fact", "Second passage"}}},
				"statuses": []any{Object{"id": "https://example.com/skipped", "status": "error", "error": Object{"tag": "CRAWL_NOT_FOUND"}}},
			}
		}
		return Object{
			"results":  []any{Object{"title": "Page", "url": "https://example.com/doc", "text": "Page body with the pattern inside."}},
			"statuses": []any{Object{"id": "https://example.com/doc", "status": "success"}},
		}
	})}
	for _, tc := range []struct {
		name, baseURL, address, body, output, source string
		arguments, options                           Object
	}{
		{
			"search", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true},"numResults":5,"query":"fact","type":"auto"}`, `Verified fact\nSecond passage`, "https://example.com/fact",
			Object{"action": "search", "query": "fact"}, nil,
		},
		{
			"http base URL upgraded to https", "http://api.exa.ai/search", "https://api.exa.ai/search",
			`{"contents":{"highlights":true},"numResults":5,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"}, nil,
		},
		{
			"high context with domain filters", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true},"excludeDomains":["spam.example"],"includeDomains":["example.com"],"numResults":10,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"search_context_size": "high", "filters": Object{"allowed_domains": []string{"example.com"}, "blocked_domains": []any{"spam.example"}}},
		},
		{
			"cached search via external_web_access false", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true,"maxAgeHours":-1},"numResults":5,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"external_web_access": false},
		},
		{
			"cached search via external_web_access cached", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true,"maxAgeHours":-1},"numResults":5,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"external_web_access": "cached"},
		},
		{
			"cached search via indexed_web_access", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true,"maxAgeHours":-1},"numResults":5,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"indexed_web_access": true},
		},
		{
			"live search explicitly enabled", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true},"numResults":5,"query":"fact","type":"auto"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"external_web_access": true},
		},
		{
			"search with country user_location", "https://api.exa.ai", "https://api.exa.ai/search",
			`{"contents":{"highlights":true},"numResults":5,"query":"fact","type":"auto","userLocation":"GB"}`, "Verified fact", "https://example.com/fact",
			Object{"action": "search", "query": "fact"},
			Object{"user_location": Object{"type": "approximate", "country": "gb"}},
		},
		{
			"open", "https://api.exa.ai", "https://api.exa.ai/contents",
			`{"text":true,"urls":["https://example.com/doc"]}`, "Page body with the pattern inside.", "https://example.com/doc",
			Object{"action": "open", "url": "https://example.com/doc"}, nil,
		},
		{
			"cached open with country user_location", "https://api.exa.ai", "https://api.exa.ai/contents",
			`{"maxAgeHours":-1,"text":true,"urls":["https://example.com/doc"]}`, "Page body with the pattern inside.", "https://example.com/doc",
			Object{"action": "open", "url": "https://example.com/doc"},
			Object{"external_web_access": false, "user_location": Object{"type": "approximate", "country": "US"}},
		},
		{
			"find", "https://api.exa.ai", "https://api.exa.ai/contents",
			`{"text":true,"urls":["https://example.com/doc"]}`, "the pattern inside", "https://example.com/doc",
			Object{"action": "find", "url": "https://example.com/doc", "pattern": "PATTERN"}, nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: tc.baseURL}
			result, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: tc.arguments, Options: tc.options})
			if err != nil {
				t.Fatal(err)
			}
			if address != tc.address || Text(body) != tc.body {
				t.Fatalf("request = %s %s", address, Text(body))
			}
			if len(result.Sources) != 1 || result.Sources[0]["url"] != tc.source || !strings.Contains(result.Output, tc.output) {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestExaPageFailureNamesTheReason(t *testing.T) {
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.exa.ai"}
	for _, tc := range []struct {
		name     string
		action   string
		statuses []any
		wantErr  string
	}{
		{
			"open with error tag", "open",
			[]any{Object{"id": "https://example.com/gone", "status": "error", "error": Object{"tag": "CRAWL_NOT_FOUND", "httpStatusCode": 404}}},
			"page extraction failed: CRAWL_NOT_FOUND",
		},
		{
			"find with error status without tag", "find",
			[]any{Object{"id": "https://example.com/gone", "status": "error"}},
			"page extraction failed",
		},
		{
			"open with omitted status and error tag", "open",
			[]any{Object{"id": "https://example.com/gone", "error": Object{"tag": "CRAWL_TIMEOUT"}}},
			"page extraction failed: CRAWL_TIMEOUT",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object {
				return Object{"results": []any{}, "statuses": tc.statuses}
			})}
			args := Object{"action": tc.action, "url": "https://example.com/gone"}
			if tc.action == "find" {
				args["pattern"] = "needle"
			}
			_, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: args})
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestExternalUserLocationRejection(t *testing.T) {
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object {
		t.Fatal("backend should not be called for unsupported user_location")
		return nil
	})}
	exaConfig := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.exa.ai"}
	deepSeekConfig := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.deepseek.com"}
	for _, tc := range []struct {
		name     string
		config   contract.BuiltinTool
		location any
	}{
		{"exa city", exaConfig, Object{"type": "approximate", "country": "US", "city": "Boston"}},
		{"exa region", exaConfig, Object{"type": "approximate", "country": "US", "region": "MA"}},
		{"exa timezone", exaConfig, Object{"type": "approximate", "country": "US", "timezone": "America/New_York"}},
		{"exa invalid country length", exaConfig, Object{"type": "approximate", "country": "USA"}},
		{"exa missing country", exaConfig, Object{"type": "approximate"}},
		{"exa non-alpha country", exaConfig, Object{"type": "approximate", "country": "12"}},
		{"exa unsupported type", exaConfig, Object{"type": "exact", "country": "US"}},
		{"tavily country", toolConfig(), Object{"type": "approximate", "country": "US"}},
		{"deepseek country", deepSeekConfig, Object{"type": "approximate", "country": "US"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executor.Execute(context.Background(), tc.config, Invocation{
				Kind:      "web_search",
				Arguments: Object{"action": "search", "query": "fact"},
				Options:   Object{"user_location": tc.location},
			})
			if err == nil || !strings.Contains(err.Error(), "user_location") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestExaHostMatching(t *testing.T) {
	for base, want := range map[string]string{
		"https://api.exa.ai":        "https://api.exa.ai",
		"https://api.exa.ai/":       "https://api.exa.ai",
		"https://api.exa.ai/search": "https://api.exa.ai",
		"https://API.EXA.AI:443/v1": "https://API.EXA.AI:443",
		"https://api.eu.exa.ai":     "https://api.eu.exa.ai",
		"http://api.exa.ai":         "https://api.exa.ai",
		"http://api.exa.ai/search":  "https://api.exa.ai",
		"http://api.eu.exa.ai":      "https://api.eu.exa.ai",
	} {
		if got, ok := exaSearchRoot(base); !ok || got != want {
			t.Fatalf("%s -> %q %v", base, got, ok)
		}
	}
	for _, base := range []string{
		"https://api.exa.ai.evil.com",
		"https://xapi.exa.ai",
		"https://exa.ai",
		"https://proxy.example/api.exa.ai",
		"https://api.tavily.com",
		"ftp://api.exa.ai",
		"http://api.exa.ai:8080",
	} {
		if _, ok := exaSearchRoot(base); ok {
			t.Fatalf("%s wrongly detected", base)
		}
	}
}

func TestDeepSeekSearchBackend(t *testing.T) {
	var searchBody, fetchBody Object
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		body := decode(t, readBody(t, r))
		switch r.URL.Path {
		case "/v1/tools/search":
			searchBody = body
			return Object{"results": []any{Object{"title": "Source", "url": "https://example.com/fact", "snippet": "short", "content": "Verified fact"}}}
		case "/v1/tools/fetch":
			fetchBody = body
			return Object{"title": "Page", "content": "Page body with the pattern inside."}
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil
		}
	})}
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.deepseek.com/v1/tools"}

	result, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "search", "query": "fact"}})
	if err != nil {
		t.Fatal(err)
	}
	if searchBody["count"] != float64(5) || searchBody["need_content"] != true || searchBody["query"] != "fact" {
		t.Fatalf("search payload = %v", searchBody)
	}
	if _, ok := searchBody["max_results"]; ok {
		t.Fatal("Tavily-only parameter sent to DeepSeek")
	}
	if len(result.Sources) != 1 || !strings.Contains(result.Output, "Verified fact") {
		t.Fatalf("result = %+v", result)
	}

	result, err = executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "find", "url": "https://example.com/doc", "pattern": "pattern"}})
	if err != nil {
		t.Fatal(err)
	}
	if fetchBody["url"] != "https://example.com/doc" {
		t.Fatalf("fetch payload = %v", fetchBody)
	}
	if !strings.Contains(result.Output, "pattern") {
		t.Fatalf("output = %s", result.Output)
	}
}

func TestDeepSeekSearchURLCompletion(t *testing.T) {
	for _, base := range []string{"https://api.deepseek.com", "https://api.deepseek.com/", "https://api.deepseek.com/v1", "https://api.deepseek.com/v1/tools"} {
		if got := deepSeekSearchURL(base); got != "https://api.deepseek.com/v1/tools" {
			t.Fatalf("%s -> %s", base, got)
		}
	}
	if deepSeekSearchBase("https://tools.example/v1") {
		t.Fatal("non-DeepSeek backend treated as DeepSeek")
	}
}

func TestTavilyBackendUnchanged(t *testing.T) {
	var body Object
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		body = decode(t, readBody(t, r))
		if r.URL.Path != "/v1/search" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		return Object{"results": []any{Object{"title": "Source", "url": "https://example.com/fact", "raw_content": "Verified fact"}}}
	})}
	if _, err := executor.Execute(context.Background(), toolConfig(), Invocation{Kind: "web_search", Arguments: Object{"action": "search", "query": "fact"}}); err != nil {
		t.Fatal(err)
	}
	if body["max_results"] != float64(5) || body["search_depth"] != "basic" || body["include_raw_content"] != true {
		t.Fatalf("payload = %v", body)
	}
	if _, ok := body["need_content"]; ok {
		t.Fatal("DeepSeek parameter sent to Tavily")
	}
}

func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDeepSeekDomainFilters(t *testing.T) {
	var body Object
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		body = decode(t, readBody(t, r))
		return Object{"results": []any{}}
	})}
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.deepseek.com"}
	options := Object{"filters": Object{
		"allowed_domains": []any{"github.com", "linux.do"},
		"blocked_domains": []any{"spam.example"},
	}}
	if _, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "search", "query": "AstrLink"}, Options: options}); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["include_domains"]; ok {
		t.Fatal("Tavily domain field sent to DeepSeek")
	}
	if _, ok := body["exclude_domains"]; ok {
		t.Fatal("Tavily exclusion field sent to DeepSeek")
	}
	query, _ := body["query"].(string)
	if !strings.Contains(query, "site:github.com OR site:linux.do") || !strings.Contains(query, "-site:spam.example") {
		t.Fatalf("query = %q", query)
	}
}

func TestDeepSeekHostMatching(t *testing.T) {
	for _, base := range []string{"https://api.deepseek.com", "https://API.DEEPSEEK.COM/v1", "https://api.deepseek.com:443/v1/tools"} {
		if !deepSeekSearchBase(base) {
			t.Fatalf("%s not detected", base)
		}
	}
	for _, base := range []string{"https://api.deepseek.com.evil.com", "https://xapi.deepseek.com", "https://api.tavily.com"} {
		if deepSeekSearchBase(base) {
			t.Fatalf("%s wrongly detected", base)
		}
	}
}
