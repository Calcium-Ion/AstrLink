package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

// Check the resolved address at connect time, not in a separate DNS lookup.
// No system proxy, redirects, cookie jar, transport retries or shared pools.
func directTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, ControlContext: func(_ context.Context, _, addr string, _ syscall.RawConn) error {
		if !publicAddress(addr) {
			return errors.New("non-public destination")
		}
		return nil
	}}
	return &http.Transport{
		DialContext: dialer.DialContext, DisableKeepAlives: true, DisableCompression: true,
		TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 32 << 10,
	}
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func publicAddress(addr string) bool {
	ep, err := netip.ParseAddrPort(addr)
	if err != nil || ep.Port() != 443 {
		return false
	}
	ip := ep.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, r := range reserved {
		if r.Contains(ip) {
			return false
		}
	}
	return true
}

var (
	hostPattern    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	segmentPattern = regexp.MustCompile(`^[a-zA-Z0-9._~-]+$`)
	bearerPattern  = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

func validSecret(scheme string, key []byte) bool {
	if len(key) == 0 || len(key) > maxKeyBytes || bytes.ContainsAny(key, "\r\n\x00") {
		return false
	}
	switch scheme {
	case "bearer":
		return bearerPattern.Match(key)
	case "basic":
		return true
	case "api-key":
		for _, c := range key {
			if c < 33 || c > 126 {
				return false
			}
		}
		return true
	}
	return false
}

// Parse the exact URL that will be displayed, then send that same URL.
// Every upstream request is rebuilt. Client headers never cross the boundary.
func target(r *http.Request) (string, *url.URL) {
	path, ok := strings.CutPrefix(r.URL.Path, "/")
	if !ok || strings.Contains(path, "//") {
		return "", nil
	}
	// The current helper uses /v2/ so an older broker cannot silently
	// interpret an explicit selection as permission to use the last account.
	// The original paths still work and default to requesting approval.
	path = strings.TrimPrefix(path, "v2/")
	scheme, rest, ok := strings.Cut(path, "/")
	if !ok || (scheme != "basic" && scheme != "api-key" && scheme != "bearer" && scheme != "fields") {
		return "", nil
	}
	host, suffix, _ := strings.Cut(rest, "/")
	if len(host) > 253 || !hostPattern.MatchString(host) || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return "", nil
	}
	for part := range strings.SplitSeq(strings.TrimSuffix(suffix, "/"), "/") {
		if part == "." || part == ".." || part != "" && !segmentPattern.MatchString(part) {
			return "", nil
		}
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", nil
	}
	for key := range query {
		switch strings.ToLower(key) {
		case "_method", "method", "x-http-method-override", "authorization", "access_token", "api_key", "apikey", "api-key", "token", "password", "secret":
			return "", nil
		}
	}
	return scheme, &url.URL{Scheme: "https", Host: host, Path: "/" + suffix, RawQuery: query.Encode()}
}

func (b *Broker) capabilities() map[string]any {
	// Preserve the original GET metadata for installed clients. The structured
	// API and terminal are separate, explicitly discoverable contracts.
	caps := map[string]any{
		"method": "GET", "protocol": "https", "authentication": []string{"bearer", "api-key", "basic", "fields"},
		"reason_required": true, "field_types": []string{"text", "secret", "number", "select"},
		"field_target": "header", "max_fields": agentinput.MaxFields, "approval": "each_request",
		"optional_session_seconds": int(credentialLifetime.Seconds()), "switch_account": true,
		"reuse": "explicit_ref", "reuse_scope": "same_path_or_sibling_endpoint_and_same_query",
		"api": map[string]any{
			"path": "/api", "methods": []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
			"body": "json", "approval": "once", "reuse": false,
		},
		"input": map[string]any{
			"path": "/input", "targets": []string{"placeholder", "process"},
			"bindings": []string{"placeholder", "argument", "stdin"}, "process_output": []string{"status", "filtered"},
			"output_limit_per_stream": agentinput.MaxOutput, "placeholder_lifetime_seconds": int(credentialLifetime.Seconds()),
			"placeholder_use": "same_session_once_approved_stdin", "placeholder_targets": []string{"stdin", "prompt", "header", "json"},
			"secrets": "stdin_only", "reuse": false,
		},
	}
	if b.terminalHost() != nil {
		terminal := map[string]any{
			"path": "/terminal", "target": "terminal", "prompt": []string{"askpass", "stdin"},
			"match": "exact_line_once", "max_prompts": agentinput.MaxFields, "output": "filtered",
		}
		if agentinput.HasNativeSudo() {
			terminal["sudo_askpass"] = true
		} else if runtime.GOOS == "windows" {
			terminal["wsl_sudo_askpass"] = true
		}
		caps["terminal"] = terminal
	}
	return caps
}

func (b *Broker) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	reject := func(status int, code string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	if r.Host != "localhost" || r.URL.IsAbs() || r.URL.Host != "" ||
		len(r.TransferEncoding) > 0 || r.URL.RawPath != "" || len(r.RequestURI) > 4096 ||
		r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Cookie") != "" {
		reject(403, "request_not_allowed")
		return
	}
	if r.Method == http.MethodPost && (r.RequestURI == "/v2/input" || r.RequestURI == terminalPath || r.RequestURI == apiPath) {
		b.serveInput(w, r, reject)
		return
	}
	if r.Method != "GET" || r.ContentLength != 0 {
		reject(403, "request_not_allowed")
		return
	}
	if r.URL.Path == "/capabilities" && r.URL.RawQuery == "" {
		_ = json.NewEncoder(w).Encode(b.capabilities())
		return
	}
	scheme, dest := target(r)
	if dest == nil {
		reject(403, "request_not_allowed")
		return
	}
	form, problem := parseForm(r.Header, scheme)
	if problem != "" {
		reject(400, problem)
		return
	}
	if !b.beginRequest() {
		reject(429, "request_busy")
		return
	}
	defer b.endRequest()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if len(r.Header.Values(wslHeader)) > 0 || len(r.Header.Values(wslPeerHeader)) > 0 {
		var ok bool
		ctx, ok = b.wslContext(ctx, r)
		if !ok {
			reject(403, "request_not_allowed")
			return
		}
		r = r.WithContext(ctx)
	}
	scope := requestScope(r, dest.Host, scheme)
	bindings, fingerprint := form.bindings()
	scope.form = fingerprint
	form.reusePath = scope.bindResource(dest.Path, dest.RawQuery)
	agent := agentName(ctx)
	var d decision
	reused := form.reuseRef != ""
	if reused {
		var ok bool
		d, ok = b.reuse(scope, form.reuseRef, cancel)
		if !ok {
			// An invalid selector must never fall back to a different grant or to
			// a prompt that could be mistaken for the requested account.
			b.record(agent, dest.Host, dest.Path, 403, "reuse_unavailable", false)
			reject(403, "reuse_unavailable")
			return
		}
	} else {
		var ok bool
		d, ok = b.authorize(ctx, dest.Host, dest.RequestURI(), scheme, scope, form)
		if !ok {
			b.record(agent, dest.Host, dest.Path, 403, "denied", false)
			reject(403, "denied")
			return
		}
		b.forgetAccount(scope, form.switchAccount)
		// Keep the form in the requested order for review. Cache and send each
		// value under its approved header even when later forms reorder fields.
		values := make([][]byte, len(bindings))
		for i, binding := range bindings {
			values[i] = d.values[binding.input]
		}
		d.values = values
	}
	d.fields = bindings
	status, body, result := b.forward(ctx, dest, scheme, d, w.Header())
	if reused {
		b.finishReuse(scope, status)
	}
	b.record(agent, dest.Host, dest.Path, status, result, reused)
	if body == nil {
		reject(status, result)
		return
	}
	if ctx.Err() != nil {
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (b *Broker) forward(ctx context.Context, dest *url.URL, scheme string, d decision, reply http.Header) (int, []byte, string) {
	key := d.secret
	defer d.clearInputs()
	if ctx.Err() != nil {
		return 403, nil, "denied"
	}
	var err error
	switch d.source {
	case "manual", "cached":
	case "onepassword":
		key, err = b.sources.op(ctx, d.reference)
		defer clear(key)
	case "keychain":
		key, err = b.sources.keychain(ctx, dest.Host, d.username)
		defer clear(key)
	default:
		return 403, nil, "denied"
	}
	if err != nil || len(d.fields) != len(d.values) || (scheme != "fields" && !validSecret(scheme, key)) || scheme == "fields" && len(d.fields) == 0 {
		return 503, nil, "source_unavailable"
	}
	if ctx.Err() != nil {
		return 403, nil, "denied"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	method := http.MethodGet
	var payload io.Reader
	if d.api != nil {
		method = d.api.Method
		if d.api.Body != nil {
			raw, err := d.api.render(d.values)
			if err != nil {
				return 400, nil, "invalid_input"
			}
			defer clear(raw)
			payload = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, dest.String(), payload)
	if err != nil {
		return 502, nil, "upstream_failed"
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch scheme {
	case "basic":
		req.SetBasicAuth(d.username, string(key))
	case "api-key":
		req.Header.Set("X-Api-Key", string(key))
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+string(key))
	}
	for i, field := range d.fields {
		if field.Header != "" {
			req.Header.Set(field.Header, string(d.values[i]))
		}
	}
	resp, err := b.transport.RoundTrip(req)
	if err != nil {
		return 502, nil, "upstream_failed"
	}
	defer resp.Body.Close()
	// Invalidate an expired/rotated credential even if the upstream returns
	// an HTML sign-in page or an empty response instead of JSON.
	if d.source == "cached" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		return resp.StatusCode, nil, "auth_failed"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 600 || resp.StatusCode/100 == 3 || resp.Header.Get("Content-Encoding") != "" {
		return 502, nil, "response_blocked"
	}
	const limit = contract.MaxPolicyDryRunSampleBytes
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(raw)
	if err != nil || len(raw) > limit {
		return 502, nil, "invalid_response"
	}
	if ctx.Err() != nil {
		return 403, nil, "denied"
	}
	if d.api != nil && len(raw) == 0 {
		return resp.StatusCode, []byte("null"), "forwarded"
	}
	// Block reflected credentials before even local policy inspection. Normalize
	// escapes and check the transmitted Basic value as well as the password.
	body := jsontext.Value(bytes.Clone(raw))
	reflected := func(data []byte) bool {
		for _, value := range d.values {
			if containsInput(data, value) {
				return true
			}
		}
		if containsInput(data, key) || containsInput(data, []byte(d.username)) {
			return true
		}
		if scheme == "basic" {
			encoded := strings.TrimPrefix(req.Header.Get("Authorization"), "Basic ")
			if bytes.Contains(data, []byte(encoded)) {
				return true
			}
		}
		return false
	}
	if body.Format() != nil || reflected(body) {
		return 502, nil, "response_blocked"
	}
	if b.inspect == nil {
		return 502, nil, "privacy_blocked"
	}
	filtered, err := b.inspect(ctx, body)
	if err != nil || !jsontext.Value(filtered).IsValid() || reflected(filtered) {
		return 502, nil, "privacy_blocked"
	}
	if ctx.Err() != nil {
		return 403, nil, "denied"
	}
	if d.api == nil && !d.until.IsZero() && resp.StatusCode/100 == 2 {
		if ref := b.rememberPath(d.scope, d.reusePath, d.until, d.username, key, d.values...); ref != "" {
			// Local metadata is never read from the upstream response.
			reply.Set(refHeader, ref)
		}
	}
	if !bytes.Equal(body, filtered) {
		return resp.StatusCode, filtered, "redacted"
	}
	return resp.StatusCode, filtered, "forwarded"
}
