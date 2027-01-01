package connectbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/internal/sync/remote"
)

func testConfig(origin string) Config {
	return Config{BaseURL: origin, MailboxID: strings.Repeat("a1", 32), ReadToken: "reader-token", WriteToken: "writer-token", AllowLoopbackHTTP: true}
}

func mustClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMailboxValidationAndIdentity(t *testing.T) {
	cfg := testConfig("wss://relay.example/")
	ctx := t.Context()
	identity := func(cfg Config) string {
		id, err := mustClient(t, cfg).Identity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := identity(cfg)
	cfg.BaseURL = "https://relay.example"
	cfg.WriteToken = ""
	if identity(cfg) != id || strings.Contains(id, cfg.ReadToken) {
		t.Fatal("identity changed with transport or credentials")
	}
	cfg.BaseURL = "https://other.example"
	if identity(cfg) == id {
		t.Fatal("identity ignored relay")
	}
	cfg.BaseURL = "https://relay.example"
	cfg.MailboxID = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xa1}, 32))
	if identity(cfg) == id {
		t.Fatal("identity ignored mailbox spelling")
	}
	for _, origin := range []string{"", "http://relay.example", "ws://relay.example", "https://user@relay.example", "https://relay.example?", "https://relay.example?q=x", "wss://relay.example/#a", "https://relay.example/path", "https://", "http://127.0.0.1"} {
		bad := testConfig(origin)
		bad.AllowLoopbackHTTP = false
		if _, err := New(bad); err == nil {
			t.Errorf("accepted %s", origin)
		}
	}
	for _, mailbox := range []string{"", strings.Repeat("B", 64), strings.Repeat("a", 63), strings.Repeat("A", 42) + "B", "../" + cfg.MailboxID} {
		bad := cfg
		bad.MailboxID = mailbox
		if _, err := New(bad); err == nil {
			t.Error("accepted invalid mailbox")
		}
	}
	for _, token := range []string{"", "a b", "a\nb", "a\x7f", strings.Repeat("x", 257), "writer-token"} {
		bad := testConfig("https://relay.example")
		bad.ReadToken = token
		if _, err := New(bad); err == nil {
			t.Error("accepted invalid tokens")
		}
	}
}

func TestMailboxWireAndLease(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/v1/box/"+cfg.MailboxID || len(r.Header.Values(tokenHeader)) != 1 {
			t.Error("invalid mailbox request")
		}
		if r.Method != "PUT" || r.Header.Get(tokenHeader) != "writer-token" || r.Header.Get("If-None-Match") != "*" ||
			r.Header.Get("If-Match") != "" || r.Header.Get(hashHeader) != "ulAFpAz1IS5KwBkBBMwSftqwEylLtxJ5qXWyeoCYLUU" {
			t.Error("bad creation headers")
		}
		if data, err := io.ReadAll(r.Body); err != nil || string(data) != "opaque" {
			t.Error("wrong payload")
		}
		w.Header().Set("ETag", `"one"`)
	}))
	defer server.Close()
	cfg.BaseURL = server.URL
	c := mustClient(t, cfg)
	lease, err := remote.Acquire(ctx, c, "owner", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Acquire(ctx, c, "other", 0, nil); !errors.Is(err, remote.ErrLocked) {
		t.Fatal(err)
	}
	if err := lease.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if tag, err := c.Write(ctx, []byte("opaque"), ""); err != nil || tag != `"one"` {
		t.Fatal(tag, err)
	}
	if err := lease.Release(ctx); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"*", `W/"tag"`, `"a","b"`, "unquoted", "\"a\nb\""} {
		if _, err := c.Write(ctx, nil, bad); err == nil {
			t.Fatal("accepted invalid tag")
		}
		if err := c.Delete(ctx, bad); err == nil {
			t.Fatal("accepted invalid delete condition")
		}
	}
}

func TestNoMailboxRedirectOrUnboundedReads(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed a redirect") }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == "" {
			http.Redirect(w, r, target.URL, 307)
			return
		}
		w.Header().Set("ETag", `"new"`)
		w.Header().Set(expiresHeader, "2030-01-01T00:00:00Z")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.(http.Flusher).Flush()
		_, _ = w.Write(make([]byte, MaxPayloadBytes+1))
	}))
	defer server.Close()
	c := mustClient(t, testConfig(server.URL))
	if _, _, _, err := c.Read(t.Context()); err == nil {
		t.Fatal("accepted redirect")
	}
	if _, _, err := c.ReadIfChanged(t.Context(), `"old"`); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

// Use an explicit relay checkout or the repository's sibling checkout.
// The relay CLI disallows port zero. Let the child bind both ports directly
// and retry only a reported bind collision. Never release reserved listeners.
func startRelay(t *testing.T) string {
	t.Helper()
	src, explicit := os.LookupEnv("ASTRLINK_RELAY_SOURCE")
	if !explicit {
		// With -trimpath, fall back to go test's package working directory.
		src = filepath.Clean("../../../../../../astrlink-relay")
		if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
			src = filepath.Join(filepath.Dir(file), src)
		}
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			t.Skipf("no sibling checkout at %s, set ASTRLINK_RELAY_SOURCE to run", src)
		}
	}
	if src == "" {
		t.Fatalf("invalid ASTRLINK_RELAY_SOURCE %q", src)
	}
	cmdDir := filepath.Join(src, "cmd", "astrlink-relay")
	info, err := os.Stat(cmdDir)
	if err != nil {
		t.Fatalf("invalid relay checkout %q: %v", src, err)
	}
	if !info.IsDir() {
		t.Fatalf("relay command path %q is not a directory", cmdDir)
	}
	bin := filepath.Join(t.TempDir(), "astrlink-relay")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", bin, "./cmd/astrlink-relay")
	build.Dir = src
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build relay: %v %s", err, output)
	}
	ready, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	transport := &http.Transport{DisableKeepAlives: true}
	probe := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for range 8 {
		// Choose from disjoint ranges so the two CLI flags always differ.
		addr := fmt.Sprintf("127.0.0.1:%d", 20000+rand.IntN(12000))
		metrics := fmt.Sprintf("127.0.0.1:%d", 40000+rand.IntN(12000))
		ctx, cancel := context.WithCancel(t.Context())
		cmd := exec.CommandContext(ctx, bin, "-listen", addr, "-metrics", metrics, "-box-store", "memory")
		cmd.Dir = filepath.Dir(bin)
		cmd.Env = []string{"LANG=C", "HOME=" + cmd.Dir}
		if runtime.GOOS == "windows" {
			cmd.Env = append(cmd.Env, "USERPROFILE="+cmd.Dir)
			for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "PATHEXT", "COMSPEC", "ProgramData"} {
				if val, ok := os.LookupEnv(key); ok {
					cmd.Env = append(cmd.Env, key+"="+val)
				}
			}
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		done := make(chan struct{})
		var runErr error
		go func() { runErr = cmd.Wait(); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
		for {
			select {
			case <-ready.Done():
				t.Fatal(ready.Err())
			case <-done:
				cancel()
				if !strings.Contains(stderr.String(), "unable to bind") {
					t.Fatalf("relay stopped: %v", runErr)
				}
			case <-tick.C:
				req, err := http.NewRequestWithContext(ready, "GET", "http://"+addr+"/healthz", nil)
				if err != nil {
					t.Fatal(err)
				}
				res, err := probe.Do(req)
				if err != nil {
					continue
				}
				body, err := io.ReadAll(io.LimitReader(res.Body, 16))
				res.Body.Close()
				if err != nil || res.StatusCode != 200 || string(body) != "ok\n" {
					continue
				}
				select {
				case <-done:
					continue
				default:
					return "http://" + addr
				}
			}
			break
		}
	}
	t.Fatal("relay could not bind after repeated collisions")
	return ""
}

func TestLiveRelayMailbox(t *testing.T) {
	cfg := testConfig(startRelay(t))
	ctx := t.Context()
	writer := mustClient(t, cfg)
	cfg.WriteToken = ""
	reader := mustClient(t, cfg)
	if _, _, exists, err := reader.Read(ctx); err != nil || exists {
		t.Fatal("expected absent box", err)
	}
	payload := bytes.Repeat([]byte{0x0, 0xff}, MaxPayloadBytes/2)
	tag, err := writer.Write(ctx, payload, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(ctx, nil, ""); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("create twice: %v", err)
	}
	if meta, err := reader.Head(ctx, ""); err != nil || !meta.Exists || meta.Size != MaxPayloadBytes || meta.ETag != tag || meta.ExpiresAt.IsZero() {
		t.Fatal(meta, err)
	}
	if data, etag, ok, err := reader.Read(ctx); err != nil || !ok || etag != tag || !bytes.Equal(data, payload) {
		t.Fatal("bad read", err)
	}
	if data, meta, err := reader.ReadIfChanged(ctx, tag); err != nil || !meta.NotModified || data != nil {
		t.Fatal(meta, err)
	}
	if meta, err := reader.Head(ctx, "*"); err != nil || !meta.NotModified {
		t.Fatal(meta, err)
	}
	if _, err := reader.Write(ctx, nil, tag); !errors.Is(err, remote.ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := reader.Delete(ctx, tag); !errors.Is(err, remote.ErrUnauthorized) {
		t.Fatal(err)
	}
	// Verify relay enforcement as well as the read-only client's local guard.
	wrong := cfg
	wrong.ReadToken, wrong.WriteToken = "different-reader", cfg.ReadToken
	denied := mustClient(t, wrong)
	if _, err := denied.Write(ctx, nil, tag); !errors.Is(err, remote.ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := denied.Delete(ctx, tag); !errors.Is(err, remote.ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := writer.Write(ctx, make([]byte, MaxPayloadBytes+1), tag); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	// Also exercise the relay's own limit, independently of the client.
	req, err := http.NewRequestWithContext(ctx, "PUT", writer.endpoint, bytes.NewReader(make([]byte, MaxPayloadBytes+1)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(tokenHeader, writer.writeToken)
	req.Header.Set("If-Match", tag)
	req.Header.Set("Expect", "100-continue")
	res, err := writer.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatal("relay accepted oversized object", res.StatusCode)
	}
	type result struct {
		tag string
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			next, err := writer.Write(ctx, []byte("next"), tag)
			results <- result{next, err}
		}()
	}
	close(start)
	won, lost := <-results, <-results
	if won.err != nil {
		won, lost = lost, won
	}
	if won.err != nil || won.tag == tag || !errors.Is(lost.err, remote.ErrPrecondition) {
		t.Fatal(won, lost)
	}
	if err := writer.Delete(ctx, tag); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatal(err)
	}
	if err := writer.Delete(ctx, won.tag); err != nil {
		t.Fatal(err)
	}
	if meta, err := reader.Head(ctx, ""); err != nil || meta.Exists {
		t.Fatal(meta, err)
	}
	if _, err := writer.Write(ctx, []byte("new"), ""); err != nil {
		t.Fatal(err)
	}
	if err := writer.Delete(ctx, ""); err != nil {
		t.Fatal(err)
	}
}

type responseTransport struct {
	response *http.Response
	closed   bool
}

func (tr *responseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return tr.response, nil
}
func (tr *responseTransport) CloseIdleConnections() { tr.closed = true }

type failedBody struct{ cancel context.CancelFunc }

func (b failedBody) Read([]byte) (int, error) {
	if b.cancel != nil {
		b.cancel()
	}
	return 0, io.ErrUnexpectedEOF
}
func (failedBody) Close() error { return nil }

func TestStrictMailboxResponsesAndLifecycle(t *testing.T) {
	for _, bad := range []string{"head length", "expiry duplicate", "expiry offset", "media", "read error", "cancel"} {
		t.Run(bad, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
			res.Header.Set("ETag", `"one"`)
			res.Header.Set(expiresHeader, "2030-01-01T00:00:00Z")
			res.Header.Set("Content-Type", "application/octet-stream")
			want := ErrInvalidResponse
			switch bad {
			case "head length":
				res.ContentLength = -1
			case "expiry duplicate":
				res.Header.Add(expiresHeader, "2030-01-01T00:00:00Z")
			case "expiry offset":
				res.Header.Set(expiresHeader, "2030-01-01T01:00:00+01:00")
			case "media":
				res.Header.Set("Content-Type", "text/plain")
			case "read error":
				res.Body = failedBody{}
				want = remote.ErrUnreachable
			case "cancel":
				res.Body = failedBody{cancel}
				want = context.Canceled
			}
			transport := &responseTransport{response: res}
			cfg := testConfig("https://relay.example")
			cfg.Transport = transport
			c := mustClient(t, cfg)
			var err error
			if bad == "head length" {
				_, err = c.Head(ctx, "")
			} else {
				_, _, _, err = c.Read(ctx)
			}
			if !errors.Is(err, want) {
				t.Fatalf("got %v want %v", err, want)
			}
			c.CloseIdleConnections()
			if !transport.closed {
				t.Fatal("transport not closed")
			}
		})
	}
	cfg := testConfig("https://relay.example")
	invoked := false
	cfg.Proxy = func(*http.Request) (*url.URL, error) { invoked = true; return nil, errors.New("test proxy") }
	c := mustClient(t, cfg)
	defer c.CloseIdleConnections()
	if _, _, _, err := c.Read(t.Context()); !invoked || !errors.Is(err, remote.ErrUnreachable) {
		t.Fatal("ignored proxy", err)
	}
}
