package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

const inputSession = "12345678-5555-4111-8111-123456789abc"
const inputFixture = "fixture-ordinary-private"

type protectedResponse struct {
	Placeholders map[string]string `json:"placeholders"`
}

func parseMarkers(t *testing.T, body string) map[string]string {
	t.Helper()
	var decoded protectedResponse
	if json.Unmarshal([]byte(body), &decoded) != nil || len(decoded.Placeholders) != 2 || strings.Contains(body, inputFixture) || strings.Contains(body, `"B"`) || strings.Contains(body, `"answers"`) {
		t.Fatal("response must contain only two markers")
	}
	markers := decoded.Placeholders
	pattern := regexp.MustCompile(`^<PRIVATE_CUSTOM_INPUT_[a-f0-9]{16}>$`)
	if !pattern.MatchString(markers["project"]) || !pattern.MatchString(markers["tier"]) || markers["project"] == markers["tier"] || !strings.Contains(body, markers["project"]) {
		t.Fatal("expected distinct verbatim token placeholders")
	}
	return markers
}

func consumeProject(marker string) string {
	program := "grep"
	if runtime.GOOS == "windows" {
		program = "findstr"
	}
	return `{"reason":"核对测试项目","fields":[{"id":"project","label":"项目名称","type":"text","placeholder":"` + marker + `"}],"target":{"type":"process","program":"` + program + `","args":["fixture"],"stdin":{"field":"project"}}}`
}

func TestPrivateInputs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := processIdentity{42, 1122, "claude"}
	verified := context.WithValue(context.WithValue(ctx, localUserKey{}, true), peerKey{}, owner)
	b := &Broker{changed: func() {}}
	defer func() {
		for _, g := range b.State().Grants {
			b.Revoke(g.ID)
		}
	}()
	var reviews int
	var allow bool
	var revokeDuringReview string
	b.present = func(_ context.Context, p BrokerApproval, r Review) {
		reviews++
		a := BrokerAnswer{Source: "manual", Values: []string{inputFixture, "B"}}
		if p.IsProcess() {
			if p.ValidInput(BrokerAnswer{Source: "manual", TrustProgram: true, Values: []string{"override"}}) || p.ValidInput(BrokerAnswer{Source: "manual", Values: []string{""}}) {
				t.Fatal("marker bypassed required review")
			}
			if revokeDuringReview != "" {
				b.Revoke(revokeDuringReview)
			}
			a.Values = []string{""}
			a.TrustProgram = true
			if !allow {
				a = BrokerAnswer{Source: "deny"}
			}
		}
		if !p.ValidInput(a) {
			t.Fatal("unexpected review")
		}
		go func() { _ = r.Decide(a) }()
	}
	send := func(c context.Context, id, spec string, status int, prompt bool) string {
		t.Helper()
		body := `{"request":` + spec + `,"sessions":{"claude":"` + id + `"}}`
		r := httptest.NewRequestWithContext(c, "POST", "/v2/input", strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("X-AstrLink-Client", "local-skill")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		want := reviews
		if prompt {
			want++
		}
		b.serveHTTP(w, r)
		if w.Code != status || reviews != want || strings.Contains(w.Body.String(), inputFixture) || b.Pending() != nil {
			t.Fatalf("got status %d, reviews %d, want status %d, reviews %d", w.Code, reviews, status, want)
		}
		return strings.TrimSpace(w.Body.String())
	}
	send(verified, inputSession, strings.Replace(privateForm, `"placeholder"`, `"answer"`, 1), 400, false)
	send(verified, inputSession, strings.Replace(sortForm, `"process"`, `"process","output":"stdout"`, 1), 400, false)
	send(verified, "", privateForm, 403, false)
	send(context.WithValue(ctx, localUserKey{}, true), inputSession, privateForm, 403, false)
	markers := parseMarkers(t, send(verified, inputSession, privateForm, 200, true))
	state := b.State()
	raw, _ := json.Marshal(state)
	if len(state.Grants) != 2 || len(state.Receipts) != 1 || state.Receipts[0].Result != "protected" || bytes.Contains(raw, []byte(inputFixture)) || bytes.Contains(raw, []byte("PRIVATE_CUSTOM_INPUT")) || bytes.Contains(raw, []byte(inputSession)) {
		t.Fatal("desktop state should only expose revocation metadata")
	}
	for _, g := range state.Grants {
		if g.Scheme != "placeholder" || g.Expires <= time.Now().Add(14*time.Minute).UnixMilli() || g.Expires > time.Now().Add(credentialLifetime).UnixMilli() {
			t.Fatal("wrong lifetime")
		}
		if g.Host == "类别" {
			b.Revoke(g.ID)
		}
	}
	spec := consumeProject(markers["project"])
	send(verified, inputSession, strings.Replace(spec, "项目名称", "其他项目", 1), 403, false)
	send(verified, inputSession, strings.Replace(spec, markers["project"], markers["tier"], 1), 403, false)
	send(verified, fixtureBoot, spec, 403, false)
	send(context.WithValue(verified, peerKey{}, processIdentity{42, 1123, "claude"}), inputSession, spec, 403, false)
	send(context.WithValue(verified, wslKey{}, wslSource{name: "Ubuntu", boot: fixtureBoot}), inputSession, spec, 403, false)
	send(verified, inputSession, spec, 403, true)
	if len(b.State().Grants) != 1 {
		t.Fatal("denial consumed an input")
	}
	allow = true
	if result := send(verified, inputSession, spec, 200, true); result != `{"exit_code":0}` {
		t.Fatal("approved stdin did not match or output was returned")
	}
	if len(b.State().Grants) != 0 {
		t.Fatal("single-use marker retained")
	}
	send(verified, inputSession, spec, 403, false)
	fresh := parseMarkers(t, send(verified, inputSession, privateForm, 200, true))
	if fresh["project"] == markers["project"] {
		t.Fatal("placeholder derived from input")
	}
	for _, g := range b.State().Grants {
		if g.Host == "项目名称" {
			revokeDuringReview = g.ID
		}
	}
	send(verified, inputSession, consumeProject(fresh["project"]), 403, true)
	tier := strings.Replace(strings.Replace(consumeProject(fresh["tier"]), `"project"`, `"tier"`, -1), `"label":"项目名称","type":"text"`, `"label":"类别","type":"select","options":["A","B"]`, 1)
	b.mu.Lock()
	for _, g := range b.grants {
		g.expires = time.Now().Add(-time.Second)
	}
	b.mu.Unlock()
	send(verified, inputSession, tier, 403, false)
	if len(b.State().Grants) != 0 {
		t.Fatal("expired grant retained")
	}
}

func TestNoDirectInputProtocol(t *testing.T) {
	b := &Broker{}
	r := httptest.NewRequest("GET", "/capabilities", nil)
	r.Host = "localhost"
	w := httptest.NewRecorder()
	b.serveHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"placeholder"`) || strings.Contains(w.Body.String(), "answer") || strings.Contains(w.Body.String(), "stdout") {
		t.Fatal("unexpected discovery response")
	}
	r = httptest.NewRequest("POST", "/v1/input", nil)
	r.Host = "localhost"
	w = httptest.NewRecorder()
	b.serveHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal("accepted obsolete form endpoint")
	}
}
