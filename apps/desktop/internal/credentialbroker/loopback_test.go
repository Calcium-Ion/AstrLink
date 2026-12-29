package credentialbroker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoopbackBoundary(t *testing.T) {
	addr := netip.MustParseAddrPort("127.0.0.1:21345")
	var sameUser, agent bool
	var requests int
	h := loopbackHandler(addr, func(client, server netip.AddrPort) (processIdentity, bool) {
		if client.String() != "127.0.0.1:37555" || server != addr {
			t.Fatal("wrong peer")
		}
		if agent {
			return processIdentity{101, 42, "codex"}, sameUser
		}
		return processIdentity{}, sameUser
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Host != "localhost" || (requestScope(r, "api.example.com", "bearer").label() != "") != agent {
			t.Fatal("wrong agent attribution")
		}
		w.WriteHeader(204)
	}))
	run := func(want int, change func(*http.Request)) {
		t.Helper()
		r := httptest.NewRequest("GET", "/capabilities", nil)
		r.TLS = &tls.ConnectionState{}
		r.Host = addr.String()
		r.RemoteAddr = "127.0.0.1:37555"
		r.Header.Set("X-AstrLink-Client", "local-skill")
		r.Header.Set(sessionHeaderPrefix+"codex", "00000000-0000-4000-8000-000000000001")
		if change != nil {
			change(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got status %d, want %d", w.Code, want)
		}
	}
	run(403, nil)
	sameUser = true
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Host = "localhost" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.10:37555" },
		func(r *http.Request) { r.TLS = nil },
		func(r *http.Request) { r.Header.Del("X-AstrLink-Client") },
		func(r *http.Request) { r.Header.Add("X-AstrLink-Client", "local-skill") },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Set("Referer", "https://example.org") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		run(403, mutate)
	}
	run(204, nil)
	agent = true
	run(204, nil)
	if requests != 2 {
		t.Fatal("unverified request reached broker")
	}
}

func TestLoopbackDiscovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api.json")
	peer := func(netip.AddrPort, netip.AddrPort) (processIdentity, bool) { return processIdentity{}, true }
	server := &http.Server{Handler: http.NotFoundHandler()}
	l, err := listenLoopback(dir, server, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	raw, err := os.ReadFile(path)
	var d discovery
	if err != nil || json.Unmarshal(raw, &d) != nil || d.Port == 0 || len(d.Pin) != 52 {
		t.Fatal("invalid public metadata")
	}
	want, _ := json.Marshal(d)
	if !bytes.Equal(raw, want) {
		t.Fatal("unexpected discovery fields")
	}
	if another, err := listenLoopback(dir, &http.Server{}, peer); err == nil {
		another.Close()
		t.Fatal("replaced live listener")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	defer func() {
		cancel()
		server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Error("leftover discovery file")
		}
	}()
	cfg := &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(s tls.ConnectionState) error {
		sum := sha256.Sum256(s.PeerCertificates[0].RawSubjectPublicKeyInfo)
		if "sha256//"+base64.StdEncoding.EncodeToString(sum[:]) != d.Pin {
			return errors.New("wrong endpoint key")
		}
		return nil
	}}
	client := http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 5 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+l.Addr().String()+"/capabilities", nil)
	req.Header.Set("X-AstrLink-Client", "local-skill")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("pinned request did not reach handler")
	}
}

// A header-like string in upstream JSON must never become local metadata.
const helperBody = `{"notice":"X-AstrLink-Reuse-Ref: alr_ABCDEFGHIJKLMNOPQRSTUVWXYZ","ok":true}`

type localDemoAPI struct{ calls atomic.Int32 }

func (a *localDemoAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.example.com" || r.Header.Get("Authorization") != "Bearer fixture-only" || r.Header.Get("X-Company-ID") != "fixture-company" || r.Header.Get(wslHeader) != "" || r.Header.Get(wslPeerHeader) != "" || r.Header.Get("X-AstrLink-Client") != "" || r.Header.Get(reuseHeader) != "" {
		return nil, errors.New("invalid test request")
	}
	a.calls.Add(1)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(helperBody))}, nil
}

func TestPowerShellRequests(t *testing.T) {
	for _, name := range []string{"pwsh", "powershell.exe"} {
		if name == "powershell.exe" && runtime.GOOS != "windows" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skip("PowerShell unavailable")
			}
			testPowerShellRequests(t, shell)
		})
	}
}

func testPowerShellRequests(t *testing.T, shell string) {
	home := t.TempDir()
	if runtime.GOOS != "windows" {
		curl, err := exec.LookPath("curl")
		if err != nil {
			t.Skip("curl unavailable")
		}
		if err = os.Mkdir(filepath.Join(home, "System32"), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(curl, filepath.Join(home, "System32", "curl.exe")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SystemRoot", home)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_THREAD_ID", "00000000-0000-4000-8000-000000000001")
	t.Setenv("POWERSHELL_TELEMETRY_OPTOUT", "1")
	t.Setenv("POWERSHELL_UPDATECHECK", "Off")
	ctx, api, prompts, l, b := testLocalBroker(t, home, nil)
	run := func(path, reason, ref string, approve bool, want string) string {
		t.Helper()
		cmdCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		args := []string{"-NoProfile", "-NonInteractive", "-File", "../agents/bundle/astrlink-private-input/scripts/request.ps1", path, reason, `[{"label":"公司编号","type":"text","header":"X-Company-ID"}]`}
		if ref != "" {
			args = append(args, "-Reuse", ref)
		}
		cmd := exec.CommandContext(cmdCtx, shell, args...)
		cmd.WaitDelay = 2 * time.Second
		var out, meta bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &meta
		result := make(chan error, 1)
		go func() { result <- cmd.Run() }()
		for {
			select {
			case p := <-prompts:
				if !approve || p.Session == "" || p.Reason != reason || len(p.Fields) != 1 || p.Fields[0].Label != "公司编号" {
					t.Fatal("unexpected native prompt")
				}
				approve = false
				if err := b.Decide(p.ID, BrokerAnswer{Source: "manual", Secret: "fixture-only", Values: []string{"fixture-company"}, Remember: true}); err != nil {
					t.Fatal(err)
				}
			case err := <-result:
				if cmdCtx.Err() != nil {
					t.Fatalf("PowerShell request timed out for %s: %v (stderr: %q)", path, cmdCtx.Err(), strings.TrimSpace(meta.String()))
				}
				if err != nil || approve || strings.TrimSpace(out.String()) != want {
					t.Fatalf("unexpected PowerShell result %v for %s (stdout=%q, stderr=%q)", err, path, strings.TrimSpace(out.String()), strings.TrimSpace(meta.String()))
				}
				return strings.TrimSpace(meta.String())
			case <-cmdCtx.Done():
				<-result
				t.Fatalf("PowerShell request stalled for %s: %v (stderr: %q)", path, cmdCtx.Err(), strings.TrimSpace(meta.String()))
			}
		}
	}
	ref := run("/bearer/api.example.com/v1/balance", "查询公司余额", "", true, helperBody)
	if !refPattern.MatchString(ref) {
		t.Fatal("missing approval reference")
	}
	if extra := run("/bearer/api.example.com/v1/payments", "查询付款记录", ref, false, helperBody); extra != "" {
		t.Fatal("unexpected reference in reused response")
	}
	run("/bearer/api.example.com/v2/payments", "查询另一版本", ref, false, `{"error":"reuse_unavailable"}`)
	checkPrivateSkill(t, b, prompts, func(ctx context.Context, spec string) *exec.Cmd {
		return exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-File", "../agents/bundle/astrlink-private-input/scripts/request.ps1", "/input", spec)
	})
	dev := filepath.Join(home, ".astrlink", "requests-dev")
	if err := os.Mkdir(dev, 0700); err != nil {
		t.Fatal(err)
	}
	wrong, _ := json.Marshal(discovery{Port: l.Addr().(*net.TCPAddr).AddrPort().Port(), Pin: "sha256//" + strings.Repeat("A", 43) + "="})
	if err := os.WriteFile(filepath.Join(dev, "api.json"), wrong, 0600); err != nil {
		t.Fatal(err)
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, 25*time.Second)
	defer cancelCheck()
	check := exec.CommandContext(checkCtx, shell, "-NoProfile", "-NonInteractive", "-File", "../agents/bundle/astrlink-private-input/scripts/request.ps1", "/capabilities", "-Dev")
	check.WaitDelay = 2 * time.Second
	var checkOut, checkErr bytes.Buffer
	check.Stdout, check.Stderr = &checkOut, &checkErr
	err := check.Run()
	if checkCtx.Err() != nil {
		t.Fatalf("PowerShell mismatched endpoint check timed out: %v (stderr: %q)", checkCtx.Err(), strings.TrimSpace(checkErr.String()))
	}
	if err == nil || checkOut.Len() != 0 {
		t.Fatalf("PowerShell accepted a mismatched endpoint (err=%v, stdout=%q, stderr=%q)", err, strings.TrimSpace(checkOut.String()), strings.TrimSpace(checkErr.String()))
	}
	if api.calls.Load() != 2 {
		t.Fatal("wrong number of forwarded requests")
	}
}

func testLocalBroker(t *testing.T, home string, support *wslSupport) (context.Context, *localDemoAPI, <-chan BrokerApproval, net.Listener, *Broker) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	prompts := make(chan BrokerApproval, 1)
	api := &localDemoAPI{}
	b := &Broker{changed: func() {}, transport: api, inspect: func(_ context.Context, body []byte) ([]byte, error) { return body, nil },
		present: func(_ context.Context, p BrokerApproval, _ Review) { prompts <- p },
		cancel:  cancel, done: make(chan struct{})}
	b.server = &http.Server{Handler: http.HandlerFunc(b.serveHTTP), BaseContext: func(net.Listener) context.Context { return ctx }}
	l, err := listenLoopback(filepath.Join(home, ".astrlink", "requests"), b.server, func(netip.AddrPort, netip.AddrPort) (processIdentity, bool) {
		return processIdentity{101, 42, "codex"}, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if support != nil {
		b.wsl = *support
	}
	go func() { defer close(b.done); _ = b.server.Serve(l) }()
	t.Cleanup(b.Close)

	return ctx, api, prompts, l, b
}
