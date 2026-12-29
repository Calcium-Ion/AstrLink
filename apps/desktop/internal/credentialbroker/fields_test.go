//go:build darwin || linux

package credentialbroker

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const testFields = `[{"label":"公司编号","type":"text","header":"X-Company-ID","hint":"选择账单所属公司"},{"label":"校验码","type":"secret","header":"X-Check"},{"label":"月份","type":"number","header":"X-Month"},{"label":"地区","type":"select","header":"X-Region","options":["eu","us"]}]`

func TestRequestFormFailsClosed(t *testing.T) {
	for _, tc := range []struct{ reason, fields string }{
		{"", testFields}, {"   ", testFields}, {"show\u202eexample", testFields}, {strings.Repeat("a", 181), testFields},
		{"review", ""}, {"review", "[]"}, {"review", "null"}, {"review", `[{"label":"A","type":"text","header":"Authorization"}]`},
		{"review", strings.Replace(testFields, "X-Check", "X-AstrLink-Reason", 1)},
		{"review", strings.Replace(testFields, "X-Check", "X-HTTP-Method-Override", 1)},
		{"review", strings.Replace(testFields, "X-Check", "X-Forwarded-Host", 1)},
		{"review", strings.Replace(testFields, "X-Check", "x-company-id", 1)},
		{"review", strings.Replace(testFields, "X-Check", "X-Api-Key", 1)},
		{"review", strings.Replace(testFields, "X-Check", "X-Key\\r\\nExtra", 1)},
		{"review", strings.Replace(testFields, `"hint"`, `"value"`, 1)},
		{"review", strings.Replace(testFields, `"secret"`, `"script"`, 1)},
		{"review", strings.Replace(testFields, `"us"`, `"eu"`, 1)},
		{"review", strings.Replace(testFields, `"地区"`, `"月份"`, 1)},
	} {
		r := httptest.NewRequest("GET", "/fields/api.example.com/invoices", nil)
		r.Host = "localhost"
		r.Header.Set(reasonHeader, tc.reason)
		if tc.fields != "" {
			r.Header.Set(fieldsHeader, tc.fields)
		}
		w := httptest.NewRecorder()
		new(Broker).serveHTTP(w, r)
		if w.Code != 400 || strings.Contains(w.Body.String(), "公司编号") {
			t.Fatalf("unsafe descriptor allowed or echoed, status %d", w.Code)
		}
	}
	for _, header := range []string{reasonHeader, fieldsHeader} {
		h := http.Header{}
		h.Set(reasonHeader, "Check invoices")
		h.Set(fieldsHeader, testFields)
		h.Add(header, h.Get(header))
		if _, code := parseForm(h, "fields"); code == "" {
			t.Fatal("duplicate header accepted")
		}
	}
}

func TestFieldsOnlyConsentAndReuse(t *testing.T) {
	const purpose = "查询本月余额"
	values := []string{"company-demo", "secret-fixture", "12", "eu"}
	b, _, prompts := setup(t, pass, providers{}, func(req *http.Request) (*http.Response, error) {
		if len(req.Header) != 5 || req.Header.Get("Authorization") != "" || req.URL.RawQuery != "" || req.Header.Get(reasonHeader) != "" || req.Header.Get(fieldsHeader) != "" {
			t.Error("unexpected upstream metadata")
		}
		for i, name := range []string{"X-Company-ID", "X-Check", "X-Month", "X-Region"} {
			if req.Header.Get(name) != values[i] {
				t.Error("input not sent to reviewed header")
			}
		}
		return response(200, `{"ok":true}`), nil
	})
	ref := ""
	run := func(path, reason, fields string, wantPrompt, allow bool) {
		t.Helper()
		r := scopedRequest(testScope().process, testThread, "/fields/api.example.com/v1/"+path)
		r.Header.Set(reasonHeader, reason)
		r.Header.Set(fieldsHeader, fields)
		if !wantPrompt {
			r.Header.Set(reuseHeader, ref)
		}
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { defer close(done); b.serveHTTP(w, r) }()
		select {
		case <-prompts:
			if !wantPrompt {
				t.Fatal("unexpected prompt")
			}
			p := b.Pending()
			if p.Reason != reason || len(p.Fields) != 4 || p.Fields[0].Header != "X-Company-Id" {
				t.Fatal("incomplete window")
			}
			answer := BrokerAnswer{Source: "deny"}
			if allow {
				for _, invalid := range [][]string{values[:2], {"a\nb", "test", "12", "eu"}, {"demo", "test", "12", "other"}, {"demo", "test", "x", "eu"}} {
					if b.Decide(p.ID, BrokerAnswer{Source: "manual", Values: invalid}) == nil {
						t.Fatal("invalid answer accepted")
					}
				}
				answer = BrokerAnswer{Source: "manual", Values: values, Remember: true}
			}
			if err := b.Decide(p.ID, answer); err != nil {
				t.Fatal(err)
			}
			<-done
		case <-done:
			if wantPrompt {
				t.Fatal("missing prompt")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("request stalled")
		}
		if wantPrompt && allow {
			ref = w.Header().Get(refHeader)
			if !refPattern.MatchString(ref) {
				t.Fatal("missing reference")
			}
		} else if w.Header().Get(refHeader) != "" {
			t.Fatal("unexpected reference")
		}
		if !wantPrompt && !allow && !strings.Contains(w.Body.String(), "reuse_unavailable") {
			t.Fatal("mismatched reference not rejected")
		}
		if allow && (w.Code != 200 || w.Body.String() != `{"ok":true}`) || !allow && w.Code != 403 {
			t.Fatal("unexpected result", w.Code)
		}
	}
	run("balance", purpose, testFields, true, true)
	run("payments", "查询最近两笔付款", testFields, false, true)
	run("payments", purpose, strings.NewReplacer("校验码", "其他代码", "选择账单所属公司", "定位公司", "X-Company-ID", "x-company-id").Replace(testFields), false, true)
	run("payments", "核对付款记录", `[{"label":"区域","type":"select","header":"X-Region","options":["us","eu"]},{"label":"月份","type":"number","header":"X-Month"},{"label":"公司","type":"text","header":"X-Company-Id"},{"label":"验证码","type":"secret","header":"X-Check"}]`, false, true)
	run("payments", purpose, strings.Replace(testFields, "X-Region", "X-Other", 1), false, false)
	run("payments", purpose, strings.Replace(testFields, `"secret"`, `"text"`, 1), false, false)
	run("payments", purpose, strings.Replace(testFields, `"us"`, `"jp"`, 1), false, false)
	state := b.State()
	if len(state.Grants) != 1 || len(state.Receipts) != 7 || !state.Receipts[1].Reused || !state.Receipts[2].Reused || !state.Receipts[3].Reused {
		t.Fatal("wrong grant scope")
	}
	snapshot, _ := json.Marshal(state)
	for _, data := range []string{ref, purpose, "查询最近两笔付款", "公司编号", values[0], values[1]} {
		if bytes.Contains(snapshot, []byte(data)) {
			t.Fatal("inputs or form metadata persisted in state")
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, g := range b.grants {
		if bytes.Contains(g.sealed, []byte(values[1])) || bytes.Contains(g.sealed, []byte(values[0])) {
			t.Fatal("fields not encrypted")
		}
	}
}

func TestExplicitAccountSwitch(t *testing.T) {
	b, _, prompts := setup(t, pass, providers{}, func(req *http.Request) (*http.Response, error) {
		if len(req.Header) != 2 || req.Header.Get("Authorization") != "Bearer new-account" {
			t.Error("wrong account or local metadata sent upstream")
		}
		return response(200, `{"ok":true}`), nil
	})
	original := testScope()
	original.bindResource("/payments", "")
	sibling, otherHost, otherSession := original, original, original
	sibling.scheme = "api-key"
	otherHost.host = "other.example.com"
	otherSession.session[0] ^= 1
	for _, scope := range []cacheScope{original, sibling, otherHost, otherSession} {
		b.remember(scope, time.Now().Add(credentialLifetime), "", []byte("old-account"))
	}
	const path = "/bearer/api.example.com/payments"
	// Validate each request even when a grant already exists.
	for _, bad := range []string{"reason", "switch", "duplicate", "empty-ref", "invalid-ref", "conflict", "duplicate-ref"} {
		r := scopedRequest(original.process, testThread, path)
		switch bad {
		case "empty-ref":
			r.Header.Set(reuseHeader, "")
		case "invalid-ref":
			r.Header.Set(reuseHeader, "true")
		case "conflict":
			r.Header.Set(reuseHeader, b.grants[original].ref)
			r.Header.Set(switchHeader, "true")
		case "duplicate-ref":
			r.Header.Add(reuseHeader, b.grants[original].ref)
			r.Header.Add(reuseHeader, b.grants[original].ref)
		case "reason":
			r.Header.Set(reuseHeader, b.grants[original].ref)
			r.Header.Del(reasonHeader)
		case "switch":
			r.Header.Set(switchHeader, "false")
		case "duplicate":
			r.Header.Add(switchHeader, "true")
			r.Header.Add(switchHeader, "true")
		}
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		if w.Code != 400 || len(b.State().Grants) != 4 {
			t.Fatal("invalid request used or altered an existing grant")
		}
	}
	r := scopedRequest(original.process, testThread, path)
	r.Header.Set(switchHeader, "true")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); b.serveHTTP(w, r) }()
	select {
	case <-prompts:
		p := b.Pending()
		if !p.SwitchAccount || len(b.State().Grants) != 4 {
			t.Fatal("switch occurred before approval")
		}
		if err := b.Decide(p.ID, BrokerAnswer{Source: "manual", Secret: "new-account"}); err != nil {
			t.Fatal(err)
		}
	case <-done:
		t.Fatal("account switch reused an old grant")
	case <-time.After(5 * time.Second):
		t.Fatal("missing prompt")
	}
	<-done
	if w.Code != 200 {
		t.Fatal("new account not accepted")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.grants) != 2 || b.grants[otherHost] == nil || b.grants[otherSession] == nil {
		t.Fatal("wrong grants cleared after approving a single-use account switch")
	}
}

func TestFieldReflection(t *testing.T) {
	for _, raw := range []string{`{"data":"my-value"}`, `{"data":"my\u002dvalue"}`, `{"data":"prefix my-value suffix"}`} {
		b, _, _ := setup(t, pass, providers{}, func(*http.Request) (*http.Response, error) { return response(200, raw), nil })
		_, dest := target(httptest.NewRequest("GET", "/fields/api.example.com/data", nil))
		value := []byte("my-value")
		status, body, result := b.forward(t.Context(), dest, "fields", decision{source: "manual", fields: []fieldBinding{{Header: "X-Example", Type: "secret"}}, values: [][]byte{value}}, make(http.Header))
		if status != 502 || body != nil || result != "response_blocked" || !bytes.Equal(value, make([]byte, len(value))) {
			t.Fatal("reflected or retained custom input")
		}
	}
}

func TestInputDiagnosticsAndCleanup(t *testing.T) {
	if got := DiagnoseSecret("bearer", "Bearer sk_test_123 "); got != IssueBearerPrefixAndWhitespace || !got.CanFix() {
		t.Fatalf("DiagnoseSecret(bearer prefix+ws) = %q", got)
	}
	if got := CleanSecret("bearer", "Bearer sk_test_123 \n"); got != "sk_test_123" || DiagnoseSecret("bearer", got) != IssueNone {
		t.Fatalf("CleanSecret(bearer) = %q", got)
	}
	if got := DiagnoseSecret("api-key", " key_123\n"); got != IssueWhitespace || CleanSecret("api-key", " key_123\n") != "key_123" {
		t.Fatalf("api-key whitespace diagnosis failed: %q", got)
	}
	if got := DiagnoseUsername("bad:user"); got != IssueInvalidChars {
		t.Fatalf("DiagnoseUsername(colon) = %q", got)
	}
	num := InputField{Label: "Amount", Type: "number", Header: "X-Amount"}
	if got := DiagnoseField(nil, 0, num, "1,200"); got != IssueInvalidNumber || got.CanFix() {
		t.Fatalf("DiagnoseField(bad number) = %q", got)
	}
	if got := DiagnoseField(nil, 0, num, " 42.5 "); got != IssueWhitespace || CleanFieldValue(nil, 0, num, " 42.5 ") != "42.5" {
		t.Fatalf("DiagnoseField(ws number) = %q", got)
	}
	req, err := agentinput.Parse([]byte(`{"reason":"Run","fields":[{"id":"arg","label":"Arg","type":"text"},{"id":"pw","label":"Password","type":"secret"}],"target":{"type":"process","program":"example","args":[{"field":"arg"}],"stdin":{"field":"pw"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := DiagnoseField(req, 0, req.Fields[0], "--flag"); got != IssueLeadingDash {
		t.Fatalf("DiagnoseField(leading dash arg) = %q", got)
	}
	// Stdin secrets preserve surrounding spaces as valid password characters.
	if got := DiagnoseField(req, 1, req.Fields[1], " pass "); got != IssueNone {
		t.Fatalf("DiagnoseField(stdin secret spaces) = %q", got)
	}
	if got := DiagnoseField(req, 1, req.Fields[1], " pass \n"); got != IssueWhitespace || CleanFieldValue(req, 1, req.Fields[1], " pass \n") != " pass " {
		t.Fatalf("DiagnoseField(stdin secret newline) = %q", got)
	}
}
