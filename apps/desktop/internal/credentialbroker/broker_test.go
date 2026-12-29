//go:build darwin || linux

package credentialbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"https://elsewhere.example/"}, "Set-Cookie": {"private"}}}
}

func pass(_ context.Context, body []byte) ([]byte, error) { return body, nil }

type testPrompt struct {
	BrokerApproval
	Review
}

func setup(t *testing.T, inspect Inspect, sources providers, transport roundTrip) (*Broker, string, <-chan testPrompt) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "agent-api-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	prompts := make(chan testPrompt, 4)
	b, err := openWith(dir, inspect, sources, transport, func(_ context.Context, p BrokerApproval, review Review) {
		prompts <- testPrompt{p, review}
	}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, filepath.Join(dir, "api.sock"), prompts
}

func curl(ctx context.Context, socket, path string) string {
	cmd := exec.CommandContext(ctx, "curl", "-q", "-sS", "--noproxy", "*", "-H", "X-AstrLink-Reason: Check example data", "--unix-socket", socket, "-w", " %{http_code}", "http://localhost"+path)
	out, err := cmd.Output()
	if err != nil {
		return "disconnected"
	}
	return string(out)
}
func ask(t *testing.T, b *Broker, socket string, prompts <-chan testPrompt, path string) (testPrompt, <-chan string, context.CancelFunc) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	done := make(chan string, 1)
	go func() { done <- curl(ctx, socket, path) }()
	var prompt testPrompt
	select {
	case prompt = <-prompts:
	case got := <-done:
		t.Fatal("request finished before approval", got)
	case <-ctx.Done():
		t.Fatal("missing approval")
	}
	view := b.Pending()
	if view == nil || view.ID != prompt.ID {
		t.Fatal("missing prompt")
	}
	return prompt, done, cancel
}

func TestCurlAsksForManualOrManagedCredential(t *testing.T) {
	var reads atomic.Int32
	listCalls := atomic.Int32{}
	source := providers{
		list: func(context.Context) ([]byte, error) {
			listCalls.Add(1)
			return []byte(`[
 {"id":"abcdefghijklmnopqrstuvwxyz","title":"Demo","category":"API_CREDENTIAL","vault":{"id":"abcdefghijklmnopqrstuvwxyz","name":"Work"},"urls":[{"href":"https://api.example.com"}]},
 {"id":"abcdefghijklmnopqrstuvwxyy","title":"Other","category":"API_CREDENTIAL","vault":{"id":"abcdefghijklmnopqrstuvwxyz"},"urls":[{"href":"https://other.example.com"}]}]`), nil
		},
		op: func(_ context.Context, ref string) ([]byte, error) {
			if ref != "op://abcdefghijklmnopqrstuvwxyz/abcdefghijklmnopqrstuvwxyz/credential" {
				t.Error("bad reference")
			}
			return fmt.Appendf(nil, "fixture-%d", reads.Add(1)), nil
		},
		keychain: func(_ context.Context, host, user string) ([]byte, error) {
			if host != "api.example.com" || user != "alice" {
				t.Error("unexpected keychain selector")
			}
			reads.Add(1)
			return []byte("fake-password"), nil
		},
	}
	sent := make(chan *http.Request, 6)
	b, socket, prompts := setup(t, func(_ context.Context, data []byte) ([]byte, error) {
		return []byte(strings.ReplaceAll(string(data), "demo@example.org", "[EMAIL]")), nil
	}, source, func(req *http.Request) (*http.Response, error) {
		sent <- req
		return response(200, `{"email":"demo@example.org","id":7}`), nil
	})
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listing := curl(ctx, socket, "/capabilities")
	if !strings.Contains(listing, `"approval":"each_request"`) || strings.Contains(listing, "Demo") || len(prompts) != 0 || reads.Load() != 0 || listCalls.Load() != 0 {
		t.Fatal("unsafe discovery")
	}
	t.Log("curl /capabilities", listing)
	var previous Review
	for _, tc := range []struct {
		scheme string
		answer BrokerAnswer
		want   string
	}{
		{"bearer", BrokerAnswer{Source: "manual", Secret: "manual-example"}, "Bearer manual-example"},
		{"api-key", BrokerAnswer{Source: "manual", Secret: "test_key"}, "test_key"},
		{"bearer", BrokerAnswer{Source: "onepassword"}, "Bearer fixture-1"},
		{"bearer", BrokerAnswer{Source: "onepassword"}, "Bearer fixture-2"},
		{"basic", BrokerAnswer{Source: "keychain", Username: "alice"}, "fake-password"},
		{"basic", BrokerAnswer{Source: "manual", Username: "alice", Secret: "test-password"}, "test-password"},
	} {
		before := reads.Load()
		p, done, _ := ask(t, b, socket, prompts, "/"+tc.scheme+"/api.example.com/v1/list?limit=2")
		if p.Scheme != tc.scheme || p.Host != "api.example.com" || p.Resource != "/v1/list?limit=2" {
			t.Fatal("wrong destination displayed")
		}
		if previous.Dismiss != nil {
			previous.Dismiss()
			if !errors.Is(previous.Decide(BrokerAnswer{Source: "deny"}), errStale) {
				t.Fatal("old decision reached a replacement")
			}
			if _, err := previous.Choices(); !errors.Is(err, errStale) {
				t.Fatal("old prompt listed new choices")
			}
		}
		previous = p.Review
		if b.Decide("wrong", tc.answer) == nil {
			t.Fatal("wrong prompt accepted")
		}
		if tc.answer.Source == "onepassword" {
			if p.Decide(BrokerAnswer{Source: "onepassword", Choice: "op://vault/item/key"}) == nil {
				t.Fatal("arbitrary reference accepted")
			}
			choices, err := p.Choices()
			if err != nil || len(choices) != 1 || !choices[0].Matched || choices[0].Title != "Demo" {
				t.Fatal("wrong choices", err)
			}
			tc.answer.Choice = choices[0].ID
		}
		if reads.Load() != before {
			t.Fatal("premature read")
		}
		if err := p.Decide(tc.answer); err != nil {
			t.Fatal(err)
		}
		if p.Decide(tc.answer) == nil {
			t.Fatal("replayed decision")
		}
		if out := <-done; out != `{"email":"[EMAIL]","id":7} 200` {
			t.Fatal(out)
		} else {
			t.Log("curl", tc.scheme, tc.answer.Source, "=>", out)
		}
		select {
		case req := <-sent:
			if req.URL.String() != "https://api.example.com/v1/list?limit=2" || req.Method != "GET" || len(req.Header) != 2 {
				t.Fatal("bad final request")
			}
			switch tc.scheme {
			case "basic":
				name, pw, ok := req.BasicAuth()
				if !ok || name != "alice" || pw != tc.want {
					t.Fatal("basic auth incorrect")
				}
			case "api-key":
				if req.Header.Get("X-Api-Key") != tc.want {
					t.Fatal("api key missing")
				}
			default:
				if req.Header.Get("Authorization") != tc.want {
					t.Fatal("bearer incorrect")
				}
			}
		default:
			t.Fatal("no request sent")
		}
	}
	if reads.Load() != 3 || listCalls.Load() != 2 || b.Pending() != nil {
		t.Fatal("wrong number of reads")
	}
	data, _ := json.Marshal(b.State())
	for _, private := range []string{"Demo", "op://", "limit=", "alice", "fixture-", "manual-example", "test-password", "test_key"} {
		if strings.Contains(string(data), private) {
			t.Fatal("private state retained")
		}
	}
	files, err := os.ReadDir(filepath.Dir(socket))
	if err != nil || len(files) != 1 || files[0].Name() != "api.sock" {
		t.Fatal("unexpected persistent state")
	}
}

func TestDenialDisconnectAndStop(t *testing.T) {
	for _, action := range []string{"deny", "disconnect", "stop"} {
		t.Run(action, func(t *testing.T) {
			var reads atomic.Int32
			b, socket, prompts := setup(t, pass, providers{keychain: func(context.Context, string, string) ([]byte, error) { reads.Add(1); return nil, errUnavailable }}, nil)
			p, done, cancel := ask(t, b, socket, prompts, "/basic/api.example.com/v1/items")
			if err := b.Decide(p.ID, BrokerAnswer{Source: "keychain"}); err == nil {
				t.Fatal("missing username accepted")
			}
			switch action {
			case "deny":
				if err := b.Decide(p.ID, BrokerAnswer{Source: "deny"}); err != nil {
					t.Fatal(err)
				}
			case "disconnect":
				cancel()
			case "stop":
				b.Close()
			}
			if got := <-done; action == "deny" && !strings.Contains(got, "403") {
				t.Fatal(got)
			}
			b.Close()
			if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("socket survived")
			}
			if b.Decide(p.ID, BrokerAnswer{Source: "manual", Secret: "fixture"}) == nil || reads.Load() != 0 {
				t.Fatal("read without approval")
			}
		})
	}
}

func TestStopDuringRead(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	b, socket, prompts := setup(t, pass, providers{keychain: func(ctx context.Context, _, _ string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return []byte("fixture"), nil
	}}, func(*http.Request) (*http.Response, error) { calls.Add(1); return response(200, "{}"), nil })
	p, done, _ := ask(t, b, socket, prompts, "/basic/api.example.com/items")
	if err := b.Decide(p.ID, BrokerAnswer{Source: "keychain", Username: "alice"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case got := <-done:
		t.Fatal(got)
	case <-time.After(5 * time.Second):
		t.Fatal("read did not start")
	}
	b.Close()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("read not canceled")
	}
	<-done
	if calls.Load() != 0 {
		t.Fatal("forwarded after revoke")
	}
}

func TestResponseBoundary(t *testing.T) {
	dest, _ := url.Parse("https://api.example.com/v1")
	for _, test := range []struct {
		name, body string
		status     int
		fail       bool
	}{
		{"reflected", `{"data":"Bearer fake-key"}`, 200, false},
		{"escaped", `{"data":"fake\u002dkey"}`, 200, false},
		{"duplicate", `{"data":0,"data":1}`, 200, false},
		{"oversize", strings.Repeat(" ", 256*1024) + "{}", 200, false},
		{"redirect", "{}", 302, false},
		{"text", "html", 200, false},
		{"privacy", "{}", 200, true},
		{"transport", "", 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := Broker{
				transport: roundTrip(func(*http.Request) (*http.Response, error) {
					if test.status == 0 {
						return nil, errors.New("fake-key")
					}
					return response(test.status, test.body), nil
				}), inspect: func(context.Context, []byte) ([]byte, error) {
					if !test.fail {
						t.Fatal("unsafe response reached privacy inspection")
					}
					return nil, errors.New("fake-key")
				}}
			status, data, result := b.forward(t.Context(), dest, "bearer", decision{source: "manual", secret: []byte("fake-key")}, make(http.Header))
			if status != 502 || data != nil || strings.Contains(result, "fake-key") {
				t.Fatal("unsafe response forwarded")
			}
		})
	}
}
