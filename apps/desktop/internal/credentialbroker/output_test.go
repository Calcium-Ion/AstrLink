package credentialbroker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

func TestCommandTextRedactedBeforeInspection(t *testing.T) {
	const account = "demo-user"
	const password = "demo-user+test \"蓝莓&"
	values := [][]byte{[]byte(account), []byte(password)}
	quoted, _ := json.Marshal(password)
	echoes := []string{account, password, strings.ToUpper(account), string(quoted[1 : len(quoted)-1]), url.QueryEscape(password), url.PathEscape(password), base64.StdEncoding.EncodeToString(values[1]), base64.RawURLEncoding.EncodeToString(values[1]), hex.EncodeToString(values[1]), base64.StdEncoding.EncodeToString([]byte(account + ":" + password))}
	calls := 0
	b := Broker{inspect: func(_ context.Context, raw []byte) ([]byte, error) {
		calls++
		for _, v := range echoes {
			if bytes.Contains(raw, []byte(v)) {
				t.Fatal("unmasked input sent to policy inspector")
			}
		}
		if bytes.Contains(raw, []byte("蓝莓")) {
			t.Fatal("overlap leaked a suffix")
		}
		return bytes.ReplaceAll(raw, []byte("other@example.org"), []byte("[EMAIL]")), nil
	}}
	raw := agentinput.Result{ExitCode: 1, Stdout: []byte("testing " + account + "\n"), Stderr: []byte("\x1b[31mauthentication failed\x1b[0m\n" + strings.Join(echoes, "\n") + "\nother@example.org")}
	data, _ := json.Marshal(raw)
	if string(data) != `{"exit_code":1}` {
		t.Fatal("program buffers exposed by serialization")
	}
	got := b.filterProcessOutput(t.Context(), raw, values)
	if got.ExitCode != 1 || calls != 2 || got.Output != "filtered" || !strings.HasPrefix(got.Stdout, "testing <PRIVATE_CUSTOM_INPUT_") || !strings.Contains(got.Stderr, "authentication failed") || !strings.Contains(got.Stderr, "[EMAIL]") || strings.Contains(got.Stderr, "example.org") || strings.Contains(got.Stderr, "\x1b") {
		t.Fatal("diagnostic lost or bypassed policy")
	}
}

func TestCommandOutputPreservesExistingMarkers(t *testing.T) {
	const old = "<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"
	const secret = "<SECRET_0123456789abcdef>"
	const policy = "<PRIVATE_EMAIL_0123456789abcdef>"
	b := Broker{inspect: func(_ context.Context, data []byte) ([]byte, error) {
		return bytes.ReplaceAll(data, []byte("new"), []byte(policy)), nil
	}}
	for _, value := range []string{"1", "a", "secret", "input", "email"} {
		t.Run(value, func(t *testing.T) {
			raw := agentinput.Result{
				Stdout: []byte(old + value + secret + " new"),
				Stderr: []byte(value + old + old + value),
			}
			got := b.filterProcessOutput(t.Context(), raw, [][]byte{[]byte(value)})
			if got.Output != "filtered" || !strings.HasPrefix(got.Stdout, old) || !strings.HasSuffix(got.Stdout, secret+" "+policy) {
				t.Fatalf("existing or policy marker changed: %s %s", got.Output, got.Stdout)
			}
			fresh := strings.TrimSuffix(strings.TrimPrefix(got.Stdout, old), secret+" "+policy)
			if len(fresh) != len(old) || !strings.HasPrefix(fresh, "<PRIVATE_CUSTOM_INPUT_") || fresh == old || got.Stderr != fresh+old+old+fresh {
				t.Fatalf("adjacent input was not masked consistently: %s / %s", got.Stdout, got.Stderr)
			}
		})
	}
}

func TestCommandOutputRejectsEchoSplitInsideMarker(t *testing.T) {
	b := Broker{inspect: func(_ context.Context, data []byte) ([]byte, error) { return data, nil }}
	raw := agentinput.Result{Stdout: []byte("<SECRET_0"), Stderr: []byte("123456789abcdef>")}
	got := b.filterProcessOutput(t.Context(), raw, [][]byte{[]byte("01")})
	if got.Output != "blocked" || got.Stdout != "" || got.Stderr != "" {
		t.Fatal("a marker assembled across streams concealed a split input")
	}
}

func TestCommandOutputStillMasksEchoesAroundMarkers(t *testing.T) {
	const marker = "<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"
	b := Broker{inspect: func(_ context.Context, data []byte) ([]byte, error) { return data, nil }}
	for _, tc := range []struct{ name, raw, value string }{
		{"malformed suffix", "<PRIVATE_CUSTOM_INPUT_0123456789abcdeg>", "1"},
		{"unknown name", "<PRIVATE_UNKNOWN_0123456789abcdef>", "1"},
		{"wrong case", "<private_custom_input_0123456789abcdef>", "1"},
		{"missing bracket", strings.TrimSuffix(marker, ">"), "1"},
		{"crosses opening", "before" + marker, "before<PRIVATE"},
		{"crosses closing", marker + "after", "def>after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := b.filterProcessOutput(t.Context(), agentinput.Result{Stdout: []byte(tc.raw)}, [][]byte{[]byte(tc.value)})
			before, after, _ := strings.Cut(tc.raw, tc.value)
			if got.Output != "filtered" || !strings.HasPrefix(got.Stdout, before+"<PRIVATE_CUSTOM_INPUT_") || !strings.HasSuffix(got.Stdout, ">"+after) {
				t.Fatalf("input echo was not masked: %s %s", got.Output, got.Stdout)
			}
		})
	}
}

func TestCommandOutputBlockedAsAUnit(t *testing.T) {
	value := []byte("hidden-fixture")
	for _, tc := range []struct{ mode, want string }{
		{"binary", "unsupported"}, {"unprintable", "unsupported"}, {"overflow", "too_large"}, {"unavailable", "blocked"}, {"second blocked", "blocked"}, {"reintroduced", "blocked"}, {"split", "blocked"}, {"cancelled", "blocked"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			raw := agentinput.Result{ExitCode: 1, Stdout: []byte("completed"), Stderr: []byte("diagnostic")}
			b := Broker{inspect: func(_ context.Context, data []byte) ([]byte, error) {
				if string(data) == "diagnostic" {
					switch tc.mode {
					case "second blocked":
						return nil, errors.New("private policy message")
					case "reintroduced":
						return bytes.Clone(value), nil
					case "cancelled":
						cancel()
					}
				}
				return data, nil
			}}
			switch tc.mode {
			case "binary":
				raw.Stderr = []byte{0xff}
			case "unprintable":
				raw.Stderr = []byte("a\x00b")
			case "overflow":
				raw.Overflow = true
			case "unavailable":
				b.inspect = nil
			case "split":
				raw.Stdout = []byte("hidden-")
				raw.Stderr = []byte("fixture")
			}
			got := b.filterProcessOutput(ctx, raw, [][]byte{value})
			if got.Output != tc.want || got.ExitCode != 1 || got.Stdout != "" || got.Stderr != "" {
				t.Fatal("partial or unchecked command output returned")
			}
		})
	}
}

func TestCommandMaskOverlaps(t *testing.T) {
	b := Broker{inspect: func(_ context.Context, data []byte) ([]byte, error) { return data, nil }}
	const marker = "<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"
	for _, tc := range []struct {
		raw    string
		fields []string
	}{
		{"abcbcd", []string{"abc", "cbcd"}}, {"abababa", []string{"aba"}}, {"a", []string{"a"}},
		{marker, []string{marker}},
		{marker, []string{"0123456789abcdef"}},
		{marker, []string{"1234"}},
		{"<PRIVATE_CUSTOM_TEAM_0123456789abcdef>", []string{"team"}},
		{marker + "tail", []string{marker + "tail", "1234"}},
	} {
		var values [][]byte
		for _, value := range tc.fields {
			values = append(values, []byte(value))
		}
		got := b.filterProcessOutput(t.Context(), agentinput.Result{Stdout: []byte(tc.raw)}, values)
		if got.Output != "filtered" || got.Stdout == tc.raw || !strings.HasPrefix(got.Stdout, "<PRIVATE_CUSTOM_INPUT_") || !strings.HasSuffix(got.Stdout, ">") || strings.Count(got.Stdout, ">") != 1 {
			t.Fatal("overlap or short input was not masked")
		}
	}
}

func TestReviewedCommandOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix grep and cat")
	}
	for _, tc := range []struct {
		name, program, args string
		allow               bool
		exit                int
	}{
		{"text", "cat", "", true, 0},
		{"stderr", "grep", `"args":["--invalid-fixture-option"],`, true, 2},
		{"withheld", "cat", "", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "only-in-window"
			const prefix = `{"request":{"reason":"Test filtered output","fields":[{"id":"key","type":"secret","label":"Key"}],"target":{"type":"process","program":"`
			body := prefix + tc.program + `",` + tc.args + `"stdin":{"field":"key"},"output":"filtered"}}}`
			inspectCalls := 0
			b := &Broker{changed: func() {}, inspect: func(_ context.Context, data []byte) ([]byte, error) {
				inspectCalls++
				if bytes.Contains(data, []byte(secret)) {
					t.Fatal("secret reached inspector")
				}
				return data, nil
			}, present: func(_ context.Context, p BrokerApproval, r Review) {
				if !p.Input.FilteredOutput {
					t.Fatal("no disclosure of requested output")
				}
				go func() {
					_ = r.Decide(BrokerAnswer{Source: "manual", Values: []string{secret}, TrustProgram: true, FilteredOutput: tc.allow})
				}()
			}}
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), localUserKey{}, true), 5*time.Second)
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "POST", "/v2/input", strings.NewReader(body))
			req.Host = "localhost"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-AstrLink-Client", "local-skill")
			w := httptest.NewRecorder()
			b.serveHTTP(w, req)
			var out processReply
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ExitCode != tc.exit || strings.Contains(w.Body.String(), secret) {
				t.Fatal("unsafe command response or wrong status")
			}
			if !tc.allow {
				if inspectCalls != 0 || out.Output != "withheld" || out.Stdout != "" || out.Stderr != "" {
					t.Fatal("user opt-out ignored")
				}
				return
			}
			if inspectCalls != 1 || out.Output != "filtered" {
				t.Fatal("expected checked output")
			}
			if tc.exit == 0 && !strings.HasPrefix(out.Stdout, "<PRIVATE_CUSTOM_INPUT_") || tc.exit != 0 && !strings.Contains(out.Stderr, "grep") {
				t.Fatal("status or diagnostic missing")
			}
			snapshot, _ := json.Marshal(b.State())
			if bytes.Contains(snapshot, []byte(secret)) || bytes.Contains(snapshot, []byte("grep")) || bytes.Contains(snapshot, []byte("PRIVATE_CUSTOM_INPUT")) {
				t.Fatal("activity retained private output")
			}
		})
	}
}
