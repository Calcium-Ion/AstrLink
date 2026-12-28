//go:build darwin || linux

package credentialbroker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const testThread = "00000000-0000-4000-8000-000000000001"
const otherThread = "00000000-0000-4000-8000-000000000002"

func scopedRequest(owner processIdentity, thread, path string) *http.Request {
	r := httptest.NewRequest("GET", path, nil)
	r.Host = "localhost"
	r.Header.Set(threadHeader, thread)
	r.Header.Set(reasonHeader, "Check example data")
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, owner))
}

func testScope() cacheScope {
	return requestScope(scopedRequest(processIdentity{101, 42, "codex"}, testThread, "/"), "api.example.com", "bearer")
}

func TestCacheScopeEncryptionAndExpiry(t *testing.T) {
	b := &Broker{changed: func() {}}
	defer func() {
		for s := range b.grants {
			b.discardLocked(s)
		}
	}()
	scope := testScope()
	if scope.label() == "" {
		t.Fatal("session not recognized")
	}
	until := time.Now().Add(credentialLifetime)
	secret := []byte("synthetic-password")
	ref := b.remember(scope, until, "sample-name", secret)
	entry := b.grants[scope]
	if entry == nil || !refPattern.MatchString(ref) || entry.id == ref || bytes.Contains(entry.sealed, secret) || bytes.Contains(entry.sealed, []byte("sample-name")) {
		t.Fatal("cache is not sealed")
	}
	snapshot, _ := json.Marshal(b.State())
	for _, s := range []string{string(secret), "sample-name", testThread, ref} {
		if bytes.Contains(snapshot, []byte(s)) {
			t.Fatal("private data in state")
		}
	}
	for _, other := range []cacheScope{
		requestScope(scopedRequest(processIdentity{101, 42, "codex"}, otherThread, "/"), scope.host, scope.scheme),
		requestScope(scopedRequest(processIdentity{102, 42, "codex"}, testThread, "/"), scope.host, scope.scheme),
		requestScope(scopedRequest(processIdentity{101, 43, "codex"}, testThread, "/"), scope.host, scope.scheme),
		requestScope(scopedRequest(processIdentity{101, 42, "codex"}, testThread, "/"), "sub.api.example.com", scope.scheme),
		requestScope(scopedRequest(processIdentity{101, 42, "codex"}, testThread, "/"), scope.host, "api-key"),
		{},
	} {
		if _, ok := b.reuse(other, ref, func() {}); ok {
			t.Fatal("scope boundary crossed")
		}
	}
	d, ok := b.reuse(scope, ref, func() {})
	if !ok || d.username != "sample-name" || !bytes.Equal(d.secret, secret) {
		t.Fatal("credential not restored")
	}
	clear(d.secret)
	b.finishReuse(scope, 200)
	if entry.expires != until {
		t.Fatal("grant slid forward")
	}
	entry.sealed[0] ^= 1
	if _, ok := b.reuse(scope, ref, func() {}); ok || len(b.grants) != 0 {
		t.Fatal("invalid ciphertext accepted")
	}
	if entry.key != [32]byte{} || !bytes.Equal(entry.sealed, make([]byte, len(entry.sealed))) {
		t.Fatal("grant not cleared")
	}

	ref = b.remember(scope, until, "", secret)
	b.grants[scope].expires = time.Now().Add(-time.Second)
	if _, ok := b.reuse(scope, ref, func() {}); ok || len(b.grants) != 0 {
		t.Fatal("expired grant reused")
	}
	b.remember(scope, until, "", secret)
	b.finishReuse(scope, http.StatusUnauthorized)
	if len(b.grants) != 0 {
		t.Fatal("401 did not revoke")
	}
	b.remember(scope, until, "", secret)
	b.finishReuse(scope, http.StatusForbidden)
	if len(b.grants) != 0 {
		t.Fatal("403 did not revoke")
	}
}

func TestUnidentifiedClientsOnlyGetOneShot(t *testing.T) {
	for _, id := range []string{"", "not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		if requestScope(scopedRequest(processIdentity{101, 42, "codex"}, id, "/"), "a.example", "bearer").label() != "" {
			t.Fatal("invalid thread accepted")
		}
	}
	r := scopedRequest(processIdentity{101, 42, "codex"}, testThread, "/")
	r.Header.Add(threadHeader, otherThread)
	if requestScope(r, "a.example", "bearer").label() != "" {
		t.Fatal("ambiguous thread accepted")
	}
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set(threadHeader, testThread)
	if requestScope(r, "a.example", "bearer").label() != "" {
		t.Fatal("header alone is not authority")
	}
	b := &Broker{pending: &approval{view: BrokerApproval{ID: "x", Sources: []string{"manual"}}, ctx: t.Context()}}
	if b.Decide("x", BrokerAnswer{Source: "manual", Secret: "synthetic", Remember: true}) == nil {
		t.Fatal("unauthenticated grant accepted")
	}
}

func TestReuseResourceBoundary(t *testing.T) {
	for _, tc := range []struct {
		first, next string
		match       bool
	}{
		{"/v1/companies/acme/balance", "/v1/companies/acme/payments", true},
		{"/v1/companies/acme/balance", "/v1/companies/beta/payments", false},
		{"/v1/companies/acme/balance", "/v1/companies/acme2/payments", false},
		{"/v1/companies/acme", "/v1/companies/beta", false},
		{"/v1/balance", "/v1/balance/", false},
		{"/balance", "/payments", false},
		{"/v1/123", "/v1/456", false},
		{"/v1/A", "/v1/B", false},
		{"/v1/", "/v1/", true},
		{"/", "/v1/list", false},
	} {
		a, b := testScope(), testScope()
		a.bindResource(tc.first, "tenant=a")
		b.bindResource(tc.next, "tenant=a")
		if (a == b) != tc.match || bytes.Equal(a.associatedData(time.Time{}), b.associatedData(time.Time{})) != tc.match {
			t.Errorf("unexpected scope for %s and %s", tc.first, tc.next)
		}
		b.bindResource(tc.first, "tenant=b")
		if a == b {
			t.Fatal("query changed without reauthorization")
		}
	}
}

func TestReusableConsentAcrossEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		inspect  Inspect
		remember bool
		cached   bool
	}{
		{"accept", 200, pass, true, true},
		{"once", 200, pass, false, false},
		{"unauthorized", 401, pass, true, false},
		{"blocked", 200, func(context.Context, []byte) ([]byte, error) { return nil, errUnavailable }, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, upstream atomic.Int32
			b, _, prompts := setup(t, tc.inspect, providers{keychain: func(context.Context, string, string) ([]byte, error) { reads.Add(1); return []byte("demo-pass"), nil }}, func(req *http.Request) (*http.Response, error) {
				upstream.Add(1)
				if req.Header.Get(threadHeader) != "" || req.URL.Host != "api.example.com" {
					t.Error("private header or wrong destination")
				}
				if user, pw, ok := req.BasicAuth(); !ok || user != "user" || pw != "demo-pass" {
					t.Error("wrong authentication")
				}
				return response(tc.status, `{"ok":true}`), nil
			})
			invoke := func(path, ref string) <-chan *httptest.ResponseRecorder {
				done := make(chan *httptest.ResponseRecorder, 1)
				req := scopedRequest(processIdentity{101, 42, "codex"}, testThread, "/basic/api.example.com/"+path)
				if ref != "" {
					req.Header.Set(reuseHeader, ref)
				}
				go func() { w := httptest.NewRecorder(); b.serveHTTP(w, req); done <- w }()
				return done
			}
			done := invoke("v1/list", "")
			select {
			case <-prompts:
			case <-done:
				t.Fatal("no first prompt")
			case <-time.After(3 * time.Second):
				t.Fatal("no prompt")
			}
			p := b.Pending()
			if p == nil || p.Session == "" || p.ReusePath != "/v1/*" {
				t.Fatal("no session")
			}
			before := time.Now()
			if err := b.Decide(p.ID, BrokerAnswer{Source: "keychain", Username: "user", Remember: tc.remember}); err != nil {
				t.Fatal(err)
			}
			reply := <-done
			ref := reply.Header().Get(refHeader)
			grants := b.State().Grants
			if (len(grants) == 1) != tc.cached || (ref != "") != tc.cached || (tc.cached && !refPattern.MatchString(ref)) {
				t.Fatal("unexpected retention")
			}
			if !tc.cached {
				return
			}
			if grants[0].Expires < before.Add(15*time.Minute).UnixMilli() || grants[0].Expires > time.Now().Add(15*time.Minute).UnixMilli() {
				t.Fatal("wrong lifetime")
			}
			for _, path := range []string{"v1/items", "v1/balance"} {
				done = invoke(path, ref)
				select {
				case <-prompts:
					t.Fatal("asked again")
				case next := <-done:
					if next.Code != 200 || next.Header().Get(refHeader) != "" {
						t.Fatal("request failed")
					}
				case <-time.After(3 * time.Second):
					t.Fatal("stuck")
				}
			}
			state := b.State()
			if reads.Load() != 1 || len(state.Receipts) != 3 || !state.Receipts[2].Reused || state.Grants[0].Expires != grants[0].Expires {
				t.Fatal("grant not reused as promised")
			}
			for _, path := range []string{"v10/list", "v2/list", "v1/company/balance", "v1/", "v1/list?company=b", "v1/123"} {
				select {
				case <-prompts:
					t.Fatal("mismatched reference prompted", path)
				case rejected := <-invoke(path, ref):
					if rejected.Code != 403 || !strings.Contains(rejected.Body.String(), "reuse_unavailable") || upstream.Load() != 3 {
						t.Fatal("mismatched reference forwarded", path)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("stuck on mismatched reference", path)
				}
			}
			b.Revoke(grants[0].ID)
			select {
			case <-prompts:
				t.Fatal("revoked reference opened an unrelated prompt")
			case rejected := <-invoke("v1/list", ref):
				if rejected.Code != 403 || !strings.Contains(rejected.Body.String(), "reuse_unavailable") {
					t.Fatal("revoked reference accepted")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("stuck after revocation")
			}
			done = invoke("v1/list", "")
			select {
			case <-prompts:
			case <-done:
				t.Fatal("reused after revocation")
			case <-time.After(3 * time.Second):
				t.Fatal("no prompt after revoke")
			}
			if err := b.Decide(b.Pending().ID, BrokerAnswer{Source: "deny"}); err != nil {
				t.Fatal(err)
			}
			if (<-done).Code != 403 || reads.Load() != 1 {
				t.Fatal("post-revoke access")
			}
		})
	}
}

func TestAgentSessionNamespaces(t *testing.T) {
	owner, ok := agentAncestor(77, func(pid int) (string, int, int64) {
		switch pid {
		case 77:
			return "curl", 60, 555
		case 60:
			return "sh", 42, 500
		case 42:
			return "claude", 41, 400
		default:
			return "codex", 1, 300
		}
	})
	if !ok || owner != (processIdentity{42, 400, "claude"}) {
		t.Fatalf("nearest agent: %+v", owner)
	}
	if _, ok := agentAncestor(77, func(pid int) (string, int, int64) {
		if pid == 77 {
			return "node", 40, 123
		}
		return "codex", 1, 100
	}); ok {
		t.Fatal("generic runtime is not an agent")
	}
	scope := func(p processIdentity, header string, id string) cacheScope {
		r := scopedRequest(p, testThread, "/")
		r.Header.Del(threadHeader)
		r.Header.Set(header, id)
		return requestScope(r, "api.example.com", "bearer")
	}
	if scope(owner, threadHeader, testThread).label() != "" || scope(owner, sessionHeaderPrefix+"codex", testThread).label() != "" {
		t.Fatal("inherited Codex ID attributed to Claude Code")
	}
	for _, tc := range []struct{ agent, id string }{
		{"claude", testThread}, {"codex", testThread}, {"gemini", testThread}, {"pi", "pi-session-opaque-001"}, {"oi", "OI-SESSION-0123456789"}, {"opencode", "ses_0123456789abcdef"},
	} {
		peer := processIdentity{42, 400, tc.agent}
		header := sessionHeaderPrefix + tc.agent
		got := scope(peer, header, tc.id)
		if got.label() == "" || strings.Contains(got.label(), tc.id) {
			t.Fatalf("invalid session label for %s", tc.agent)
		}
		if tc.agent != "claude" && got == scope(owner, sessionHeaderPrefix+"claude", testThread) {
			t.Fatal("shared across agents")
		}
		if got == scope(peer, header, otherThread) {
			t.Fatal("shared across sessions")
		}
		if tc.agent == "codex" && got != scope(peer, threadHeader, testThread) {
			t.Fatal("legacy skill lost access to its own grant")
		}
	}
	bad := scopedRequest(processIdentity{42, 400, "codex"}, testThread, "/")
	bad.Header.Add(sessionHeaderPrefix+"codex", otherThread)
	if requestScope(bad, "api.example.com", "bearer").label() != "" {
		t.Fatal("ambiguous hints allowed")
	}
}

// Exercise the bundled helper and a real curl over a temporary socket.
// Only the OS-reported agent owner and the remote API are fixtures.
func TestAgentSkillCurl(t *testing.T) {
	for _, agent := range []struct{ id, env string }{
		{"claude", "CLAUDE_CODE_SESSION_ID"},
		{"codex", "CODEX_THREAD_ID"},
		{"pi", "PI_SESSION_ID"},
		{"oi", "OI_SESSION_ID"},
		{"gemini", "GEMINI_SESSION_ID"},
		{"opencode", "OPENCODE_SESSION_ID"},
	} {
		t.Run(agent.id, func(t *testing.T) { testAgentCurl(t, agent.id, agent.env) })
	}
}

func testAgentCurl(t *testing.T, agent, env string) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	home, err := os.MkdirTemp("/tmp", "skill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	dir := filepath.Join(home, ".astrlink", "requests")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "api.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	b, _, prompts := setup(t, pass, providers{}, func(r *http.Request) (*http.Response, error) {
		account := "company-a"
		if calls.Add(1) > 3 {
			account = "company-b"
		}
		if len(r.Header) != 3 || r.Header.Get("X-Company-ID") != account || r.Header.Get("Authorization") != "Bearer synthetic-"+account {
			t.Error("unexpected account or upstream headers")
		}
		reply := response(200, helperBody)
		// An API response cannot choose the reference emitted by the helper.
		reply.Header.Set(refHeader, "upstream-value")
		return reply, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	srv := &http.Server{Handler: http.HandlerFunc(b.serveHTTP), BaseContext: func(net.Listener) context.Context {
		return context.WithValue(context.WithValue(ctx, localUserKey{}, true), peerKey{}, processIdentity{42, 400, agent})
	}}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(l) }()
	defer func() { cancel(); srv.Close(); <-stopped }()
	type outcome struct {
		body, ref string
		err       error
	}
	run := func(id, path, reason string, prompt, allow bool, flags ...string) string {
		t.Helper()
		args := append([]string{"../agents/bundle/astrlink-private-input/scripts/request.sh"}, flags...)
		args = append(args, "/bearer/api.example.com/v1/"+path, reason, `[{"label":"公司编号","type":"text","header":"X-Company-ID"}]`)
		cmd := exec.CommandContext(ctx, "sh", args...)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), env + "=" + id}
		if agent != "codex" {
			cmd.Env = append(cmd.Env, "CODEX_THREAD_ID="+testThread)
		}
		var metadata bytes.Buffer
		cmd.Stderr = &metadata
		pending := make(chan outcome, 1)
		go func() {
			out, err := cmd.Output()
			pending <- outcome{strings.TrimSpace(string(out)), strings.TrimSpace(metadata.String()), err}
		}()
		var got outcome
		select {
		case <-prompts:
			if !prompt {
				t.Fatal("unexpected prompt")
			}
			p := b.Pending()
			if (id != "") != (p.Session != "") || strings.Contains(p.Session, testThread) || (agent == "claude" && p.Agent != "Claude Code") || (id != "" && !strings.HasPrefix(p.Session, p.Agent+" · ")) {
				t.Fatal("unexpected session label")
			}
			if p.Reason != reason || p.SwitchAccount != (len(flags) > 0 && flags[0] == "--switch-account") || len(p.Fields) != 1 || p.Fields[0].Label != "公司编号" {
				t.Fatal("missing approval details")
			}
			answer := BrokerAnswer{Source: "deny"}
			if allow {
				account := "company-a"
				if p.SwitchAccount {
					account = "company-b"
				}
				answer = BrokerAnswer{Source: "manual", Secret: "synthetic-" + account, Values: []string{account}, Remember: true}
			}
			if err := b.Decide(p.ID, answer); err != nil {
				t.Fatal(err)
			}
			got = <-pending
		case got = <-pending:
			if prompt {
				t.Fatalf("missing approval for %s: %v", path, got.err)
			}
		case <-ctx.Done():
			t.Fatal("request stalled")
		}
		want := helperBody
		if !allow {
			if prompt {
				want = `{"error":"denied"}`
			} else {
				want = `{"error":"reuse_unavailable"}`
			}
		}
		if got.err != nil || got.body != want {
			t.Fatalf("unexpected response for %s: %v", path, got.err)
		}
		if prompt && allow {
			if !refPattern.MatchString(got.ref) {
				t.Fatal("helper did not return a grant reference on stderr")
			}
		} else if got.ref != "" {
			t.Fatal("unexpected reference or diagnostic")
		}
		return got.ref
	}
	ref := run(testThread, "balance", "查询可用余额", true, true)
	run(testThread, "payments", "获取最近两笔付款", false, true, "--reuse", ref)
	run(testThread, "balance", "未指定授权，重新确认", true, false)
	run(testThread, "payments", "切换公司账户", true, false, "--switch-account")
	run(testThread, "balance", "继续查询原公司", false, true, "--reuse", ref)
	run(otherThread, "payments", "获取付款记录", false, false, "--reuse", ref)
	run("", "payments", "查询付款", false, false, "--reuse", ref)
	run(otherThread, "payments", "获取付款记录", true, false)
	run("", "payments", "查询付款", true, false)
	next := run(testThread, "balance", "切换到新账号", true, true, "--switch-account")
	if next == ref {
		t.Fatal("reference carried over to a different account")
	}
	run(testThread, "payments", "旧编号应失效", false, false, "--reuse", ref)
	run(testThread, "payments", "核对新账号付款记录", false, true, "--reuse", next)
	if calls.Load() != 5 {
		t.Fatal("unexpected number of forwarded requests")
	}
	checkPrivateSkill(t, b, prompts, func(ctx context.Context, spec string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "sh", "../agents/bundle/astrlink-private-input/scripts/request.sh", "/input", spec)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), env + "=" + testThread}
		if agent != "codex" {
			cmd.Env = append(cmd.Env, "CODEX_THREAD_ID="+otherThread)
		}
		return cmd
	})
	t.Log("A balance approved, A payments explicitly reused, missing selection prompted, B switch approved, stale A blocked, B payments explicitly reused")
}

func TestHelperRejectsAmbiguousReuse(t *testing.T) {
	const helper = "../agents/bundle/astrlink-private-input/scripts/request.sh"
	const ref = "alr_ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for _, flags := range [][]string{
		{"--reuse"}, {"--reuse", ""}, {"--reuse", "true"}, {"--reuse", ref + "\ninvalid"},
		{"--reuse", ref, "--switch-account"}, {"--switch-account", "--reuse", ref}, {"--reuse", ref, "--reuse", ref},
	} {
		args := append([]string{helper}, flags...)
		cmd := exec.CommandContext(t.Context(), "sh", append(args, "/bearer/api.example.com/balance", "Check balance")...)
		cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
		if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 {
			t.Fatalf("invalid flags not rejected: %v", flags)
		}
	}
}

func TestCodexCurlSession(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	b, socket, prompts := setup(t, pass, providers{}, func(req *http.Request) (*http.Response, error) {
		if len(req.Header) != 2 || req.Header.Get("Authorization") != "Bearer synthetic" || req.Header.Get(threadHeader) != "" {
			t.Error("wrong headers")
		}
		return response(200, `{"ok":true}`), nil
	})
	send := func(thread, path, ref string) <-chan string {
		done := make(chan string, 1)
		go func() {
			cmd := exec.CommandContext(ctx, "curl", "-q", "-sS", "--noproxy", "*", "--header", "@-", "--include", "--unix-socket", socket, "http://localhost/bearer/api.example.com/v1/"+path)
			headers := "X-AstrLink-Reason: Check " + path + "\n" + threadHeader + ": " + thread + "\n"
			if ref != "" {
				headers += reuseHeader + ": " + ref + "\n"
			}
			cmd.Stdin = strings.NewReader(headers)
			data, err := cmd.Output()
			if err != nil {
				done <- "disconnected"
				return
			}
			res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(data)), nil)
			if err != nil {
				done <- "invalid local response"
				return
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				done <- "incomplete local response"
				return
			}
			done <- string(body) + res.Header.Get(refHeader)
		}()
		return done
	}
	first := send(testThread, "payments", "")
	select {
	case <-prompts:
	case got := <-first:
		t.Fatal("unexpected response", got)
	case <-ctx.Done():
		t.Fatal("missing first prompt")
	}
	p := b.Pending()
	if p.Session == "" {
		if err := b.Decide(p.ID, BrokerAnswer{Source: "deny"}); err != nil {
			t.Fatal(err)
		}
		<-first
		t.Log("No Codex ancestor here. Confirmed one-shot fallback.")
		return
	}
	if err := b.Decide(p.ID, BrokerAnswer{Source: "manual", Secret: "synthetic", Remember: true}); err != nil {
		t.Fatal(err)
	}
	ref, ok := strings.CutPrefix(<-first, `{"ok":true}`)
	if !ok || !refPattern.MatchString(ref) {
		t.Fatal("initial request failed")
	}
	t.Log("First curl /payments approved with 15 minute reuse")
	second := send(testThread, "balance", ref)
	select {
	case <-prompts:
		t.Fatal("asked twice")
	case got := <-second:
		if got != `{"ok":true}` {
			t.Fatal("no response")
		}
	case <-ctx.Done():
		t.Fatal("missing response")
	}
	t.Log("Second curl /balance succeeded without prompting")
	third := send(otherThread, "balance", "")
	select {
	case <-prompts:
	case <-third:
		t.Fatal("shared across threads")
	case <-ctx.Done():
		t.Fatal("missing separate prompt")
	}
	if err := b.Decide(b.Pending().ID, BrokerAnswer{Source: "deny"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(<-third, "denied") {
		t.Fatal("no denial")
	}
	t.Log("Different thread prompted separately and was denied")
	b.Close()
	if len(b.State().Grants) != 0 {
		t.Fatal("retained grant after shutdown")
	}
}

func TestGrantExpiresAndCancelsAtFixedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		updates := make(chan struct{}, 1)
		b := &Broker{changed: func() { updates <- struct{}{} }}
		scope := testScope()
		deadline := time.Now().Add(15 * time.Minute)
		ref := b.remember(scope, deadline, "", []byte("fixture"))
		entry := b.grants[scope]
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		<-time.After(14*time.Minute + 59*time.Second)
		d, ok := b.reuse(scope, ref, cancel)
		if !ok {
			t.Fatal("expired too early")
		}
		clear(d.secret)
		<-time.After(time.Second)
		synctest.Wait()
		select {
		case <-updates:
		default:
			t.Fatal("did not notify on expiry")
		}
		if ctx.Err() == nil || len(b.grants) != 0 || entry.key != [32]byte{} {
			t.Fatal("grant or in-flight request survived expiry")
		}
	})
}

func TestRejectNonJSONAndForgetCachedPassword(t *testing.T) {
	b, _, _ := setup(t, pass, providers{}, func(*http.Request) (*http.Response, error) { return response(401, "please log in"), nil })
	scope := testScope()
	scope.bindResource("/details", "")
	ref := b.remember(scope, time.Now().Add(credentialLifetime), "", []byte("synthetic"))
	r := scopedRequest(scope.process, testThread, "/bearer/api.example.com/details")
	r.Header.Set(reuseHeader, ref)
	w := httptest.NewRecorder()
	b.serveHTTP(w, r)
	if w.Code != 401 || len(b.State().Grants) != 0 || strings.Contains(w.Body.String(), "please log in") {
		t.Fatal("failed authentication retained the grant or raw response")
	}
}
