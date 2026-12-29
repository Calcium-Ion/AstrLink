package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

const privateForm = `{"reason":"填写项目名称","fields":[{"id":"project","label":"项目名称","type":"text"},{"id":"tier","label":"类别","type":"select","options":["A","B"]}],"target":{"type":"placeholder"}}`
const sortForm = `{"reason":"按字母排序","fields":[{"id":"last","label":"末项","type":"text"},{"id":"first","label":"首项","type":"text"}],"target":{"type":"process","program":"sort","stdin":[{"field":"last"},{"field":"first"}]}}`

func TestInputBoundary(t *testing.T) {
	b := &Broker{present: func(context.Context, BrokerApproval, Review) { t.Fatal("invalid request prompted") }}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { *r = *r.WithContext(t.Context()) },
		func(r *http.Request) { r.Header.Set(reuseHeader, "invalid") },
		func(r *http.Request) { r.Header.Set("Origin", "http://example.test") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Header.Del("X-AstrLink-Client") },
		func(r *http.Request) { r.Method = "GET" },
		func(r *http.Request) { r.ContentLength = 1 << 20 },
		func(r *http.Request) { r.Header.Set(wslHeader, "Unknown") },
	} {
		req := httptest.NewRequestWithContext(context.WithValue(t.Context(), localUserKey{}, true), "POST", "/v2/input", strings.NewReader(`{"request":`+privateForm+`}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AstrLink-Client", "local-skill")
		mutate(req)
		w := httptest.NewRecorder()
		b.serveHTTP(w, req)
		if w.Code != 403 || b.Pending() != nil {
			t.Fatal("accepted invalid input", w.Code)
		}
	}
}

func TestCancelledInputCannotBeApproved(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), localUserKey{}, true), 5*time.Second)
	defer cancel()
	review := make(chan Review, 1)
	b := &Broker{present: func(_ context.Context, _ BrokerApproval, r Review) { review <- r }, changed: func() {}}
	req := httptest.NewRequestWithContext(ctx, "POST", "/v2/input", strings.NewReader(`{"request":`+sortForm+`}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AstrLink-Client", "local-skill")
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		b.serveHTTP(w, req)
		done <- w.Code
	}()
	var stale Review
	select {
	case stale = <-review:
	case status := <-done:
		t.Fatalf("exited before consent: %d", status)
	case <-ctx.Done():
		t.Fatal("no review")
	}
	cancel()
	select {
	case status := <-done:
		if status != 403 || b.Pending() != nil {
			t.Fatal("cancelled request was not closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("broker did not stop")
	}
	if err := stale.Decide(BrokerAnswer{Source: "manual", TrustProgram: true, Values: []string{"a", "b"}}); err != errStale {
		t.Fatal("stale approval accepted")
	}
}

func TestInputSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"powershell.exe", "pwsh.exe"} {
			t.Run(name, func(t *testing.T) {
				if _, err := exec.LookPath(name); err != nil {
					t.Skip("shell unavailable")
				}
				exerciseInput(t, name, "")
			})
		}
		// Opt in only with the isolated, disposable distribution created by CI.
		if os.Getenv("ASTRLINK_TEST_INPUT_WSL") == "AstrLinkTest" {
			t.Run("WSL", func(t *testing.T) { exerciseInput(t, "", "AstrLinkTest") })
		}
	} else {
		t.Run("sh", func(t *testing.T) { exerciseInput(t, "/bin/sh", "") })
	}
}

func exerciseInput(t *testing.T, shell, distro string) {
	t.Helper()
	dir := ""
	if runtime.GOOS != "windows" {
		dir = "/tmp"
	}
	home, err := os.MkdirTemp(dir, "ask-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	profile := agents.Local(home)
	install := &agents.InstallContext{Home: home}
	target := agents.AgentToolTarget{ID: agents.ToolCodex}
	if distro != "" {
		shell, err = wsl.Program()
		if err != nil {
			t.Fatal(err)
		}
		guest := agents.WSLHome{Home: wsl.Home{Distribution: distro, Share: filepath.Join(wsl.ShareRoot(distro), "root", "ci-home"), MountRoot: "/mnt"}}
		install.WSL = []agents.WSLHome{guest}
		target.WSL = &distro
		profile = agents.InWSL(home, &guest)
	}
	if err = os.MkdirAll(profile.CodexDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = agents.Install(install, []agents.AgentSkillID{agents.SkillPrivateInput}, []agents.AgentToolTarget{target}); err != nil {
		t.Fatal(err)
	}
	skill := profile.Join(".agents", "skills", "astrlink-private-input", "scripts")
	prompts := make(chan BrokerApproval, 1)
	service := apiTransport(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.String() != "https://api.example.com/new" || r.Header.Get("X-Tenant") != "fixture-org" || string(data) != `{"name":"fixture-project"}` {
			t.Error("incorrect upstream request")
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"created":true}`))}, nil
	})
	b, err := openWith(filepath.Join(home, ".astrlink", "requests"), func(_ context.Context, b []byte) ([]byte, error) {
		return bytes.ReplaceAll(b, []byte("Zulu"), []byte("Filtered")), nil
	}, providers{}, service, func(_ context.Context, p BrokerApproval, _ Review) { prompts <- p }, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.SetWSL(agents.RecordedAuthorizationWSL(home))
	run := func(name, route, spec string, values []string, process bool) string {
		t.Helper()
		args := []string{filepath.Join(skill, "request.sh"), route, spec}
		switch {
		case distro != "":
			path, ok := profile.Seen(filepath.Join(skill, "request.sh"))
			if !ok {
				t.Fatal("missing WSL path")
			}
			args = []string{"--distribution", distro, "--exec", "/bin/sh", path, route, spec}
		case runtime.GOOS == "windows":
			args = []string{"-NoProfile", "-NonInteractive", "-File", filepath.Join(skill, "request.ps1"), route, spec}
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		cmd := exec.CommandContext(ctx, shell, args...)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "WSL_UTF8=1", "POWERSHELL_TELEMETRY_OPTOUT=1")
		cmd.WaitDelay = time.Second
		var out, meta bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &meta
		done := make(chan struct{})
		var runErr error
		go func() {
			runErr = cmd.Run()
			close(done)
		}()
		defer func() {
			cancel()
			<-done
		}()
		decided := false
		for {
			select {
			case p := <-prompts:
				if decided || p.Session != "" || (route == "/api" && p.Method != "POST") || (route == "/input" && (p.Input == nil || p.IsProcess() != process || distro != "" && p.Resource != "WSL · "+distro)) {
					t.Fatal("unexpected review", p.Resource)
				}
				a := BrokerAnswer{Source: "manual", Values: values}
				if values == nil {
					a.Source = "deny"
				} else {
					if process && (p.Host == "" || b.Decide(p.ID, a) == nil) {
						t.Fatal("missing executable or trust confirmation")
					}
					a.TrustProgram = process
					a.FilteredOutput = process && p.Input.FilteredOutput
					a.Remember = true
					if b.Decide(p.ID, a) == nil {
						t.Fatal("allowed grant")
					}
					a.Remember = false
				}
				if err := b.Decide(p.ID, a); err != nil {
					t.Fatal(err)
				}
				decided = true
				t.Logf("%s: review completed after %v", name, time.Since(start))
			case <-done:
				if !decided || runErr != nil || meta.Len() != 0 {
					t.Fatalf("%s: helper exited after %v: %v (reviewed=%t, stdout %d bytes, stderr %d bytes)", name, time.Since(start), runErr, decided, out.Len(), meta.Len())
				}
				return strings.TrimSpace(out.String())
			case <-ctx.Done():
				if !decided {
					t.Fatalf("%s: waiting for review: %v", name, ctx.Err())
				}
				t.Fatalf("%s: waiting for helper exit: %v", name, ctx.Err())
			}
		}
	}
	if got := run("deny", "/input", sortForm, nil, true); got != `{"error":"denied"}` {
		t.Fatalf("denied %q", got)
	}
	if got := run("sort", "/input", sortForm, []string{"Zulu", "Alpha"}, true); got != `{"exit_code":0}` {
		t.Fatal("ordinary input returned more than status")
	}
	filteredForm := strings.Replace(sortForm, `"program":"sort"`, `"program":"sort","output":"filtered"`, 1)
	var filtered processReply
	got := run("filtered sort", "/input", filteredForm, []string{"Zulu", "Alpha"}, true)
	if json.Unmarshal([]byte(got), &filtered) != nil || filtered.Output != "filtered" || filtered.ExitCode != 0 || strings.Count(filtered.Stdout, "<PRIVATE_CUSTOM_INPUT_") != 2 || strings.Contains(got, "Zulu") || strings.Contains(got, "Alpha") || strings.Contains(got, "Filtered") {
		t.Fatal("installed Skill did not mask echoes before inspection")
	}
	matcher := "grep"
	if runtime.GOOS == "windows" && distro == "" {
		matcher = "findstr"
	}
	spec := `{"reason":"检查示例输入","fields":[{"id":"pattern","label":"查找项","type":"text"},{"id":"value","label":"私密输入","type":"secret"}],"target":{"type":"process","program":"` + matcher + `","args":[{"field":"pattern"}],"stdin":{"field":"value"}}}`
	if got := run("match", "/input", spec, []string{"fixture", "fixture-hidden"}, true); got != `{"exit_code":0}` {
		t.Fatalf("matching status %q", got)
	}
	if got := run("no match", "/input", spec, []string{"absent", "fixture-hidden"}, true); got != `{"exit_code":1}` {
		t.Fatalf("non-matching status %q", got)
	}
	write := `{"method":"POST","path":"/fields/api.example.com/new","reason":"Create a project","fields":[{"id":"tenant","type":"text","label":"Tenant","header":"X-Tenant"},{"id":"project","type":"text","label":"Project"}],"body":{"name":{"field":"project"}}}`
	if got := run("API", "/api", write, []string{"fixture-org", "fixture-project"}, false); got != `{"status":201,"body":{"created":true}}` {
		t.Fatalf("API through installed Skill: %s", got)
	}
	state := b.State()
	data, _ := json.Marshal(state)
	if len(state.Grants) != 0 || len(state.Receipts) != 6 || bytes.Contains(data, []byte("fixture")) || bytes.Contains(data, []byte("Zulu")) {
		t.Fatal("inputs retained in state")
	}
	t.Log("Installed Skill: denied launch, status-only and masked command output, argv and private stdin, nonzero exit, no grants")
}

// Exercise both helpers end to end with the same peer fixtures as the API
// session tests. The credential window is the only source of the test input.
func checkPrivateSkill[T any](t *testing.T, b *Broker, prompts <-chan T, command func(context.Context, string) *exec.Cmd) {
	t.Helper()
	run := func(spec string, values []string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		cmd := command(ctx, spec)
		cmd.WaitDelay = time.Second
		var out, meta bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &meta
		done := make(chan error, 1)
		go func() { done <- cmd.Run() }()
		waiting := values != nil
		for {
			select {
			case <-prompts:
				p := b.Pending()
				if !waiting || p == nil || p.Input == nil || p.IsProcess() != (len(values) == 1) {
					t.Fatal("unrequested review")
				}
				if err := b.Decide(p.ID, BrokerAnswer{Source: "manual", TrustProgram: p.IsProcess(), Values: values}); err != nil {
					t.Fatal(err)
				}
				waiting = false
			case err := <-done:
				if err != nil || waiting || meta.Len() != 0 || strings.Contains(out.String(), inputFixture) {
					t.Fatalf("invalid private skill response, error %v", err)
				}
				return strings.TrimSpace(out.String())
			case <-ctx.Done():
				<-done
				t.Fatal("protected request timed out")
			}
		}
	}
	markers := parseMarkers(t, run(privateForm, []string{inputFixture, "B"}))
	spec := consumeProject(markers["project"])
	if run(spec, []string{""}) != `{"exit_code":0}` || run(spec, nil) != `{"error":"placeholder_unavailable"}` {
		t.Fatal("marker was not single-use with status-only output")
	}
	t.Log("Skill returned only placeholders, approved program consumed one on stdin, replay refused")
}
