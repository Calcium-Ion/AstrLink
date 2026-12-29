package builtintools

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/contract"
)

// A non-empty pageURL means open or find. Both read the same page and
// perform any text match locally.
type externalSearchRequest struct {
	query, pageURL   string
	limit            int
	filters, options Object
}

func (executor Executor) search(ctx context.Context, config contract.BuiltinTool, call Invocation) (Result, error) {
	if err := checkOptions(call.Options, "type search_context_size filters external_web_access indexed_web_access search_content_types user_location"); err != nil {
		return Result{}, err
	}
	req := externalSearchRequest{limit: 5, options: call.Options}
	action := String(call.Arguments["action"])
	if action == "" {
		action = "search"
	}
	switch action {
	case "search":
		req.query = String(call.Arguments["query"])
		if strings.TrimSpace(req.query) == "" {
			return Result{}, fmt.Errorf("search query is required")
		}
		if call.Options["search_context_size"] == "high" {
			req.limit = 10
		}
		req.filters = Map(call.Options["filters"])
		if err := checkOptions(req.filters, "allowed_domains blocked_domains"); err != nil {
			return Result{}, err
		}
	case "open", "find":
		req.pageURL = String(call.Arguments["url"])
		if !publicURL(req.pageURL) {
			return Result{}, fmt.Errorf("a public HTTP(S) page URL is required")
		}
		if action == "find" && String(call.Arguments["pattern"]) == "" {
			return Result{}, fmt.Errorf("find pattern is required")
		}
	default:
		return Result{}, fmt.Errorf("unsupported search action")
	}
	response, err := executor.externalSearch(ctx, config.BaseURL, req)
	if err != nil {
		return Result{}, err
	}
	return externalSearchResult(action, call.Arguments, response)
}

// The URL selects a wire protocol. Other hosts, including custom base
// paths, retain the existing Tavily-compatible behavior.
func (executor Executor) externalSearch(ctx context.Context, base string, req externalSearchRequest) (Object, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid tool API URL")
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.exa.ai" || host == "api.eu.exa.ai" {
		return executor.exaSearch(ctx, httpsSearchRoot(u), req)
	}
	if req.options["user_location"] != nil {
		return nil, fmt.Errorf("external web search does not support user_location")
	}
	if host == keenableHost {
		return executor.keenableSearch(ctx, httpsSearchRoot(u), req)
	}
	if deepSeekSearchHost(host) {
		return executor.deepSeekSearch(ctx, deepSeekSearchURL(base), req)
	}
	return executor.tavilySearch(ctx, base, req)
}

// Known public APIs have fixed paths. Never fall back to HTTP or another
// region when the configured address includes a path or port.
func httpsSearchRoot(u *url.URL) string {
	if u.Scheme == "http" && u.Port() == "80" {
		return "https://" + u.Hostname()
	}
	return "https://" + u.Host
}

func (executor Executor) postSearch(ctx context.Context, base, path string, payload Object) (Object, error) {
	return executor.request(ctx, "web_search", base, path, "application/json", strings.NewReader(Text(payload)))
}

func (executor Executor) tavilySearch(ctx context.Context, base string, req externalSearchRequest) (Object, error) {
	if req.pageURL != "" {
		return executor.postSearch(ctx, base, "/extract", Object{"urls": []string{req.pageURL}, "format": "text"})
	}
	payload := Object{"query": req.query, "max_results": req.limit, "include_raw_content": true, "include_answer": false, "search_depth": "basic"}
	if req.options["search_context_size"] == "high" {
		payload["search_depth"] = "advanced"
	}
	if value := req.filters["allowed_domains"]; value != nil {
		payload["include_domains"] = value
	}
	if value := req.filters["blocked_domains"]; value != nil {
		payload["exclude_domains"] = value
	}
	return executor.postSearch(ctx, base, "/search", payload)
}

func (executor Executor) deepSeekSearch(ctx context.Context, base string, req externalSearchRequest) (Object, error) {
	if req.pageURL == "" {
		query := deepSeekDomainQuery(req.query, req.filters)
		return executor.postSearch(ctx, base, "/search", Object{"query": query, "count": req.limit, "need_content": true})
	}
	page, err := executor.postSearch(ctx, base, "/fetch", Object{"url": req.pageURL})
	if err != nil {
		return nil, err
	}
	// DeepSeek returns a single page without its URL.
	page["url"] = req.pageURL
	return Object{"results": []any{page}}, nil
}

func deepSeekSearchHost(host string) bool {
	return host == "api.deepseek.com" || strings.HasSuffix(host, ".api.deepseek.com")
}

// deepSeekDomainQuery folds domain filters into query using site: syntax,
// which is the only form DeepSeek honours.
func deepSeekDomainQuery(query string, filters Object) string {
	add := func(raw any) {
		if domain := strings.TrimSpace(String(raw)); domain != "" {
			query += " " + domain
		}
	}
	if allowed := Array(filters["allowed_domains"]); len(allowed) > 0 {
		sites := make([]string, 0, len(allowed))
		for _, raw := range allowed {
			if domain := strings.TrimSpace(String(raw)); domain != "" {
				sites = append(sites, "site:"+domain)
			}
		}
		if len(sites) > 0 {
			add(strings.Join(sites, " OR "))
		}
	}
	for _, raw := range Array(filters["blocked_domains"]) {
		if domain := strings.TrimSpace(String(raw)); domain != "" {
			add("-site:" + domain)
		}
	}
	return query
}

// deepSeekSearchURL completes an API or version root with /v1/tools.
func deepSeekSearchURL(base string) string {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return base
	}
	switch strings.TrimRight(u.Path, "/") {
	case "", "/v1":
		u.Path = "/v1/tools"
	default:
		return base
	}
	return u.String()
}

func (executor Executor) exaSearch(ctx context.Context, base string, req externalSearchRequest) (Object, error) {
	var country string
	if raw := req.options["user_location"]; raw != nil {
		var ok bool
		country, ok = exaUserLocation(raw)
		if !ok {
			return nil, fmt.Errorf("Exa user_location requires a country code only")
		}
	}
	contents := Object{}
	if cachedSearchOnly(req.options) {
		contents["maxAgeHours"] = -1
	}
	path := "/search"
	var payload Object
	if req.pageURL != "" {
		path = "/contents"
		contents["urls"] = []string{req.pageURL}
		contents["text"] = true
		payload = contents
	} else {
		contents["highlights"] = true
		payload = Object{"query": req.query, "type": "auto", "numResults": req.limit, "contents": contents}
		if country != "" {
			payload["userLocation"] = country
		}
		if value := req.filters["allowed_domains"]; value != nil {
			payload["includeDomains"] = value
		}
		if value := req.filters["blocked_domains"]; value != nil {
			payload["excludeDomains"] = value
		}
	}
	response, err := executor.postSearch(ctx, base, path, payload)
	if err != nil {
		return nil, err
	}
	if req.pageURL != "" {
		// /contents can return HTTP 200 even when the requested page failed.
		for _, raw := range Array(response["statuses"]) {
			status := Map(raw)
			tag := String(Map(status["error"])["tag"])
			if status["status"] == "error" || tag != "" {
				return nil, pageReadError(tag)
			}
		}
	}
	for _, raw := range Array(response["results"]) {
		if item := Map(raw); item != nil {
			item["content"] = exaContent(item, req.pageURL == "")
		}
	}
	return response, nil
}

// cachedSearchOnly reports whether the caller requested cached/indexed results only.
func cachedSearchOnly(options Object) bool {
	if options["external_web_access"] == false || options["external_web_access"] == "cached" {
		return true
	}
	return options["indexed_web_access"] == true
}

// exaUserLocation returns a two-letter ISO country code when user_location
// specifies only a country (no city, region, or timezone).
func exaUserLocation(raw any) (string, bool) {
	loc := Map(raw)
	if loc == nil {
		return "", false
	}
	if err := checkOptions(loc, "type country city region timezone"); err != nil {
		return "", false
	}
	if kind := loc["type"]; kind != nil {
		if text, ok := kind.(string); !ok || (text != "" && text != "approximate") {
			return "", false
		}
	}
	for _, key := range []string{"city", "region", "timezone"} {
		if value := loc[key]; value != nil {
			if text, ok := value.(string); !ok || strings.TrimSpace(text) != "" {
				return "", false
			}
		}
	}
	country := strings.TrimSpace(String(loc["country"]))
	if len(country) != 2 {
		return "", false
	}
	for i := range 2 {
		c := country[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return "", false
		}
	}
	return strings.ToUpper(country), true
}

// Only search can use highlights. Open and find require the page text.
func exaContent(item Object, search bool) string {
	if text := String(item["text"]); !search || strings.TrimSpace(text) != "" {
		return text
	}
	highlights := []string{}
	for _, raw := range Array(item["highlights"]) {
		highlights = append(highlights, String(raw))
	}
	return strings.Join(highlights, "\n")
}

// Errors are returned to the model and logged. Keep only a short error code.
var pageErrorCode = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

func pageReadError(code string) error {
	if pageErrorCode.MatchString(code) {
		return fmt.Errorf("page extraction failed: %s", code)
	}
	return fmt.Errorf("page extraction failed")
}

func externalSearchResult(action string, args, response Object) (Result, error) {
	if _, ok := response["results"].([]any); !ok {
		return Result{}, fmt.Errorf("search backend returned invalid results")
	}
	sources := []Object{}
	records := []Object{}
	for _, raw := range Array(response["results"]) {
		item := Map(raw)
		address := String(item["url"])
		if !publicURL(address) {
			continue
		}
		content := String(item["raw_content"])
		if content == "" {
			content = String(item["content"])
		}

		if action != "search" && strings.TrimSpace(content) == "" {
			continue
		}
		if action == "find" {
			excerpt, err := findInPage(content, String(args["pattern"]))
			if err != nil {
				return Result{}, err
			}
			content = excerpt
		}
		if len(content) > 32000 {
			// At most four bytes per rune, so the prefix contains 8,000 runes.
			content = string([]rune(content[:32000])[:8000])
		}
		sources = append(sources, Object{"type": "url", "url": address, "title": String(item["title"])})
		records = append(records, Object{"url": address, "title": String(item["title"]), "content": content})
	}
	if action != "search" && len(records) == 0 {
		return Result{}, fmt.Errorf("page extraction returned no usable content")
	}
	wireAction := Object{"type": "search", "query": args["query"], "sources": sources}
	if action == "open" {
		wireAction = Object{"type": "open_page", "url": args["url"]}
	}
	if action == "find" {
		wireAction = Object{"type": "find_in_page", "url": args["url"], "pattern": args["pattern"]}
	}
	item := Object{"id": ID("ws_"), "type": "web_search_call", "status": "completed", "action": wireAction}
	return Result{Items: []Object{item}, Output: Text(Object{"results": records, "citation_instruction": "Cite sources using their exact URL in Markdown links."}), Sources: sources, Usage: Map(response["usage"])}, nil
}

func findInPage(content, pattern string) (string, error) {
	// Case conversion can change byte offsets. Match the literal directly in
	// the original text and keep both ends of the excerpt on rune boundaries.
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(pattern))
	if err != nil {
		return "", fmt.Errorf("invalid find pattern")
	}
	match := re.FindStringIndex(content)
	if match == nil {
		return "Pattern not found in retrieved page.", nil
	}
	start, end := max(0, match[0]-250), min(len(content), match[1]+500)
	for start > 0 && !utf8.RuneStart(content[start]) {
		start--
	}
	for end < len(content) && !utf8.RuneStart(content[end]) {
		end++
	}
	return content[start:end], nil
}
