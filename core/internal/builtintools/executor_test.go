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
			"unsafe error text", "open",
			[]any{Object{"status": "error", "error": Object{"tag": "error with private details"}}},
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
	if deepSeekSearchHost("tools.example") {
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
	for _, base := range []string{"https://api.deepseek.com", "https://API.DEEPSEEK.COM/v1", "https://api.deepseek.com:443/v1/tools", "https://eu.api.deepseek.com"} {
		t.Run(base, func(t *testing.T) {
			executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
				if r.URL.Path != "/v1/tools/search" || decode(t, readBody(t, r))["need_content"] != true {
					t.Fatalf("unexpected DeepSeek request %s", r.URL)
				}
				return Object{"results": []any{}}
			})}
			_, err := executor.Execute(t.Context(), contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: base}, Invocation{Kind: "web_search", Arguments: Object{"query": "fact"}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExaFinalRequest(t *testing.T) {
	for _, tc := range []struct{ base, want string }{
		{"https://API.EXA.AI:443/v1", "https://API.EXA.AI:443/search"},
		{"https://api.exa.ai/", "https://api.exa.ai/search"},
		{"http://api.eu.exa.ai", "https://api.eu.exa.ai/search"},
		{"http://api.exa.ai:80/v1", "https://api.exa.ai/search"},
		{"http://api.eu.exa.ai:443/contents", "https://api.eu.exa.ai:443/search"},
		{"http://api.exa.ai:8080", "https://api.exa.ai:8080/search"},
		{"https://api.eu.exa.ai/search", "https://api.eu.exa.ai/search"},
	} {
		t.Run(tc.base, func(t *testing.T) {
			executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
				body := decode(t, readBody(t, r))
				if r.Method != http.MethodPost || r.URL.String() != tc.want || body["type"] != "auto" || r.Header.Get("X-API-Key") != "" {
					t.Fatalf("unexpected Exa request %s %s %v", r.Method, r.URL, body)
				}
				return Object{"results": []any{}}
			})}
			_, err := executor.Execute(t.Context(), contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: tc.base}, Invocation{Kind: "web_search", Arguments: Object{"query": "fact"}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCustomSearchURLsKeepTavilyProtocol(t *testing.T) {
	for _, base := range []string{"https://api.keenable.ai.example", "https://proxy.example/api.keenable.ai", "https://api.deepseek.com.example", "https://xapi.deepseek.com", "https://api.exa.ai.example", "https://xapi.exa.ai", "https://exa.ai", "https://proxy.example/api.exa.ai", "https://api.tavily.com"} {
		t.Run(base, func(t *testing.T) {
			executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
				body := decode(t, readBody(t, r))
				if r.URL.String() != base+"/search" || body["search_depth"] != "basic" || r.Header.Get("X-API-Key") != "" {
					t.Fatalf("unexpected Tavily request %s %v", r.URL, body)
				}
				return Object{"results": []any{}}
			})}
			_, err := executor.Execute(t.Context(), contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: base}, Invocation{Kind: "web_search", Arguments: Object{"query": "fact"}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFindInPagePreservesLiteralAndUnicodeContext(t *testing.T) {
	content := strings.Repeat("K", 400) + "Proof[0]." + strings.Repeat("文", 300)
	got, err := findInPage(content, "proof[0].")
	if err != nil || !strings.Contains(got, "Proof[0].") || !strings.Contains(content, got) || strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("excerpt %q: %v", got, err)
	}
}

func TestExaPageRequiresText(t *testing.T) {
	config := contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://api.exa.ai"}
	for _, action := range []string{"open", "find"} {
		t.Run(action, func(t *testing.T) {
			executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object {
				return Object{"results": []any{Object{"url": "https://example.com/page", "text": "  ", "highlights": []any{"snippet only"}}}}
			})}
			_, err := executor.Execute(t.Context(), config, Invocation{Kind: "web_search", Arguments: Object{"action": action, "url": "https://example.com/page", "pattern": "fact"}})
			if err == nil || !strings.Contains(err.Error(), "no usable content") {
				t.Fatalf("empty page: %v", err)
			}
		})
	}
}

func TestExternalSearchValidatesFindBeforeFetching(t *testing.T) {
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object {
		t.Fatal("unexpected fetch with no pattern")
		return nil
	})}
	_, err := executor.Execute(t.Context(), toolConfig(), Invocation{Kind: "web_search", Arguments: Object{"action": "find", "url": "https://example.com/page"}})
	if err == nil || !strings.Contains(err.Error(), "pattern") {
		t.Fatalf("missing pattern: %v", err)
	}
}

type profileSecrets struct{ testSecrets }

func (profileSecrets) Get(_ context.Context, ref secretstore.Ref) ([]byte, error) {
	return []byte(strings.TrimPrefix(string(ref), "local://builtin-tool/")), nil
}

func TestToolProfileSelectionUsesOnlyItsOwnEndpointAndKey(t *testing.T) {
	profiles := func(tool string) contract.BuiltinTool {
		cfg := contract.BuiltinTool{Enabled: true, ProfileID: "one"}
		for _, id := range []string{"one", "two"} {
			cfg.Profiles = append(cfg.Profiles, contract.BuiltinToolProfile{ID: id, Name: id, Backend: "external", BaseURL: "https://" + tool + "-" + id + ".example", Model: "model-" + id})
		}
		return cfg
	}
	settings := contract.BuiltinTools{WebSearch: profiles("search"), ImageGeneration: profiles("image")}
	encoded := pngData(t)
	var observed string
	executor := Executor{Secrets: profileSecrets{}, Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := readBody(t, r)
		observed = r.URL.Host + " " + r.Header.Get("Authorization")
		if strings.Contains(strings.ToLower(body+Text(r.Header)), "astrlink") || strings.Contains(body, "profile_id") {
			t.Fatal("local metadata forwarded")
		}
		response := Object{"results": []any{Object{"title": "Example", "url": "https://example.com", "content": "fact"}}}
		if strings.HasPrefix(r.URL.Host, "image-") {
			observed += " " + String(decode(t, body)["model"])
			response = Object{"data": []any{Object{"b64_json": encoded}}}
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(Text(response)))}, nil
	})}}
	for _, pair := range [][2]string{{"one", "one"}, {"two", "one"}, {"two", "two"}, {"one", "two"}} {
		settings.WebSearch.ProfileID, settings.ImageGeneration.ProfileID = pair[0], pair[1]
		if err := settings.Validate(); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			kind string
			args Object
			want string
		}{
			{"web_search", Object{"query": "fact"}, "search-" + pair[0] + ".example Bearer web_search/" + pair[0]},
			{"image_generation", Object{"prompt": "circle"}, "image-" + pair[1] + ".example Bearer image_generation/" + pair[1] + " model-" + pair[1]},
		} {
			observed = ""
			if _, err := executor.Execute(t.Context(), settings.For(step.kind), Invocation{Kind: step.kind, Arguments: step.args}); err != nil {
				t.Fatal(err)
			}
			if observed != step.want {
				t.Fatalf("got %q, want %q", observed, step.want)
			}
		}
	}
}
