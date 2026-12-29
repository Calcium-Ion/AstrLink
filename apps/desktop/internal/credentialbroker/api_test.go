package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

type apiTransport func(*http.Request) (*http.Response, error)

func (f apiTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const writeSpec = `{"method":"POST","path":"/bearer/api.example.com/v1/projects?active=true","reason":"Create a project","fields":[{"id":"org","type":"text","label":"Tenant","header":"X-Company-ID"},{"id":"name","type":"text","label":"Project"},{"id":"count","type":"number","label":"Copies"}],"body":{"active":true,"items":[{"name":{"field":"name"},"count":{"field":"count"}}]}}`

func apiFixture(t *testing.T, b *Broker) (cacheScope, func(string, string, *http.Header) *httptest.ResponseRecorder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	peer := processIdentity{42, 1122, "claude"}
	ctx = context.WithValue(context.WithValue(ctx, localUserKey{}, true), peerKey{}, peer)
	b.changed = func() {}
	b.inspect = func(_ context.Context, body []byte) ([]byte, error) {
		return bytes.ReplaceAll(body, []byte("sensitive"), []byte("hidden")), nil
	}
	t.Cleanup(func() {
		for _, grant := range b.State().Grants {
			b.Revoke(grant.ID)
		}
	})
	send := func(spec, session string, extra *http.Header) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, "POST", apiPath, strings.NewReader(`{"request":`+spec+`,"sessions":{"claude":"`+session+`"}}`))
		r.Host = "localhost"
		r.Header.Set("X-AstrLink-Client", "local-skill")
		r.Header.Set("Content-Type", "application/json")
		if extra != nil {
			for k, v := range *extra {
				r.Header[k] = v
			}
		}
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		return w
	}
	req := httptest.NewRequestWithContext(ctx, "POST", apiPath, nil)
	return requestScopeWithHints(req, "", agentinput.Placeholder, map[string]string{"claude": inputSession}), send
}

func TestAPIWrite(t *testing.T) {
	b := &Broker{}
	_, send := apiFixture(t, b)
	var method string
	var calls, reviews int
	const name = "sample\"},\"extra\":true"
	b.present = func(_ context.Context, p BrokerApproval, review Review) {
		reviews++
		if p.Method != method || p.Host != "api.example.com" || p.Resource != "/v1/projects?active=true" || p.Session != "" || p.BodyPaths[1] != `$["items"][0]["name"]` || !strings.Contains(p.BodyPreview, `"field":"name"`) {
			t.Fatal("incomplete write review")
		}
		a := BrokerAnswer{Source: "manual", Secret: "test-token", Values: []string{"tenant-id", name, "23"}, Remember: true}
		if p.ValidInput(a) {
			t.Fatal("write can grant reuse")
		}
		a.Remember = false
		go func() { _ = review.Decide(a) }()
	}
	b.transport = apiTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != method || r.URL.String() != "https://api.example.com/v1/projects?active=true" || r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-Company-Id") != "tenant-id" || r.Header.Get("Content-Type") != "application/json" || len(r.Header) != 4 {
			t.Fatal("method, URL or headers changed")
		}
		var payload struct {
			Active bool
			Items  []struct {
				Name  string
				Count int
				Extra bool
			}
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || !payload.Active || len(payload.Items) != 1 || payload.Items[0].Name != name || payload.Items[0].Count != 23 || payload.Items[0].Extra {
			t.Fatal("JSON injection or type changed")
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"value":"sensitive"}`))}, nil
	})
	for _, method = range []string{"POST", "PUT", "PATCH", "DELETE"} {
		spec := strings.Replace(writeSpec, "POST", method, 1)
		w := send(spec, inputSession, nil)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":201,"body":{"value":"hidden"}}` || w.Header().Get(refHeader) != "" || len(b.State().Grants) != 0 {
			t.Fatalf("invalid reply %s (%d) %s", method, w.Code, w.Body.String())
		}
		for _, k := range []string{reuseHeader, switchHeader, "Origin", "X-HTTP-Method-Override"} {
			h := http.Header{}
			h.Set(k, "test")
			if send(spec, inputSession, &h).Code != 403 {
				t.Fatal("accepted", k)
			}
		}
	}
	if calls != 4 || reviews != 4 {
		t.Fatal("expected one review and one call per write")
	}
}

func TestAPIKeepsPolicyMarkersLiteralInToolOutput(t *testing.T) {
	b := &Broker{}
	_, send := apiFixture(t, b)
	b.present = func(_ context.Context, _ BrokerApproval, review Review) {
		go func() { _ = review.Decide(BrokerAnswer{Source: "manual", Secret: "test-token"}) }()
	}
	b.transport = apiTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"value":"sensitive"}`))}, nil
	})
	const marker = "<SECRET_0123456789abcdef>"
	b.inspect = func(_ context.Context, body []byte) ([]byte, error) {
		return bytes.ReplaceAll(body, []byte("sensitive"), []byte(marker)), nil
	}
	w := send(`{"method":"GET","path":"/bearer/api.example.com/v1/report","reason":"Check report"}`, inputSession, nil)
	// The agent forwards the actual tool output as text, without decoding the inner JSON.
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":200,"body":{"value":"`+marker+`"}}` {
		t.Fatalf("policy marker changed in the tool result: %d %s", w.Code, w.Body.String())
	}
}

func TestAPIPlaceholders(t *testing.T) {
	b := &Broker{}
	scope, send := apiFixture(t, b)
	fields := []InputField{{ID: "org", Type: "text", Label: "Tenant"}, {ID: "name", Type: "text", Label: "Project"}}
	markers, ok := b.protectInputs(scope, fields, [][]byte{[]byte("private-org"), []byte("private-project")})
	if !ok {
		t.Fatal("no markers")
	}
	spec := strings.NewReplacer(`"id":"org"`, `"id":"org","placeholder":"`+markers["org"]+`"`, `"id":"name"`, `"id":"name","placeholder":"`+markers["name"]+`"`).Replace(writeSpec)
	var permit bool
	reviews, calls := 0, 0
	b.present = func(_ context.Context, p BrokerApproval, review Review) {
		reviews++
		a := BrokerAnswer{Source: "manual", Secret: "test-token", Values: []string{"override", "", "42"}}
		if p.ValidInput(a) || strings.Contains(p.BodyPreview, "private-") {
			t.Fatal("placeholder override or decryption before review")
		}
		a.Values[0] = ""
		if !permit {
			a = BrokerAnswer{Source: "deny"}
		}
		go func() { _ = review.Decide(a) }()
	}
	b.transport = apiTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("X-Company-ID") != "private-org" || !bytes.Contains(data, []byte("private-project")) || bytes.Contains(data, []byte("<PRIVATE")) {
			t.Fatal("missing reviewed input")
		}
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})
	if send(spec, "22345678-5555-4111-8111-123456789abc", nil).Code != 403 || send(strings.Replace(spec, "Tenant", "Other", 1), inputSession, nil).Code != 403 || reviews != 0 {
		t.Fatal("cross-session or changed descriptor")
	}
	if send(spec, inputSession, nil).Code != 403 || calls != 0 || len(b.State().Grants) != 2 {
		t.Fatal("denial must not consume markers")
	}
	permit = true
	w := send(spec, inputSession, nil)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":204,"body":null}` || len(b.State().Grants) != 0 {
		t.Fatal("failed to consume once", w.Code, w.Body.String())
	}
	if send(spec, inputSession, nil).Code != 403 || reviews != 2 || calls != 1 {
		t.Fatal("input replay")
	}
}

func TestAPIRejectUnsafePlans(t *testing.T) {
	for _, change := range [][2]string{
		{"POST", "GET"}, {"POST", "CONNECT"}, {"api.example.com", "127.0.0.1"}, {"api.example.com", "foo.local"},
		{"active=true", "token=test"}, {"active=true", "_method=DELETE"}, {"v1/projects", "../admin"},
		{"X-Company-ID", "Authorization"}, {"X-Company-ID", "X-AstrLink-Session"},
		{`"field":"count"`, `"field":"name"`}, {`"field":"name"`, `"field":"org"`},
		{`"field":"count"`, `"field":"unknown"`}, {`"active":true`, `"active":true,"active":false`},
		{`"active":true`, `"_method":"DELETE"`}, {`"active":true`, `"x":"<PRIVATE_CUSTOM_INPUT_test>"`},
		{`"reason":`, `"reuse":"invalid","reason":`}, {`"body":`, `"headers":{},"body":`},
	} {
		if _, err := parseAPI([]byte(strings.Replace(writeSpec, change[0], change[1], 1))); err == nil {
			t.Error("accepted", change[1])
		}
	}
}

func TestAPIProtectedHeader(t *testing.T) {
	for _, mode := range []string{"ok", "echo", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			b := &Broker{}
			scope, send := apiFixture(t, b)
			const value = "private-org"
			markers, ok := b.protectInputs(scope, []InputField{{ID: "tenant", Label: "Tenant", Type: "text"}}, [][]byte{[]byte(value)})
			if !ok {
				t.Fatal("no marker")
			}
			spec := `{"method":"GET","path":"/fields/api.example.com/v1/report","reason":"Read the requested report","fields":[{"id":"tenant","type":"text","label":"Tenant","placeholder":"` + markers["tenant"] + `","header":"X-Company-ID"}]}`
			b.present = func(_ context.Context, p BrokerApproval, r Review) {
				if p.Session != "" || p.Method != "GET" || p.BodyPreview != "" || len(p.Fields) != 1 || p.Fields[0].Header != "X-Company-Id" {
					t.Fatal("wrong read review")
				}
				if mode == "revoked" {
					b.Revoke(b.State().Grants[0].ID)
				}
				go func() { _ = r.Decide(BrokerAnswer{Source: "manual", Values: []string{""}}) }()
			}
			calls := 0
			b.transport = apiTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.Body != nil || r.Header.Get("X-Company-ID") != value || r.Header.Get("Content-Type") != "" {
					t.Fatal("wrong GET binding")
				}
				body := `{"ok":true}`
				if mode == "echo" {
					body = `{"copy":"private-org"}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			w := send(spec, inputSession, nil)
			if (mode == "revoked") != (calls == 0) || w.Code != map[string]int{"ok": 200, "revoked": 403, "echo": 502}[mode] || strings.Contains(w.Body.String(), value) || len(b.State().Grants) > 0 {
				t.Fatal("incorrect read, reflection, or marker lifetime", w.Code, calls)
			}
		})
	}
}
