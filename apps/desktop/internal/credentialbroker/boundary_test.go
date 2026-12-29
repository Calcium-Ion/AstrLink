//go:build darwin || linux

package credentialbroker

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleAndRouteBoundaries(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:443", "10.0.0.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "[fd00::1]:443", "100.64.0.1:443", "169.254.169.254:443", "192.168.1.1:443", "example.com:443", "1.1.1.1:80"} {
		if publicAddress(addr) {
			t.Errorf("accepted %q", addr)
		}
	}
	if !publicAddress("1.1.1.1:443") {
		t.Fatal("public address denied")
	}
	b := &Broker{closed: true}
	for _, path := range []string{"/services", "/bearer/api.example.com/%2E%2E", "/bearer/api.example.com/../admin", "/bearer/api.example.com//bad", "/api-key/127.0.0.1/list", "/bearer/localhost/list", "/bearer/api.example.com:443/list", "/bearer/me@api.example.com/list", "/bearer/api.example.com/a?_method=POST", "/bearer/api.example.com/list?token=test", "/capabilities?x=1", "/approve", "http://localhost/bearer/api.example.com/list"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "localhost"
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		if w.Code != 403 || b.pending != nil {
			t.Errorf("accepted %q (%d)", path, w.Code)
		}
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Method = "POST" },
		func(r *http.Request) { r.Method = "CONNECT" },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer bad") },
		func(r *http.Request) { r.Header.Set("Cookie", "bad") },
		func(r *http.Request) { r.Host = "evil.example" },
		func(r *http.Request) { r.ContentLength = 2 },
	} {
		r := httptest.NewRequest("GET", "/bearer/api.example.com/v1/pay", nil)
		r.Host = "localhost"
		change(r)
		w := httptest.NewRecorder()
		b.serveHTTP(w, r)
		if w.Code != 403 || b.pending != nil {
			t.Fatal("invalid request permitted")
		}
	}
}

func TestReadFieldUsesOnlyPipeAndExplicitReference(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "fixture-only")
	t.Setenv("OP_CONNECT_HOST", "fixture-only")
	t.Setenv("OP_SESSION_test", "fixture-only")
	exe := filepath.Join(t.TempDir(), "op")
	for _, test := range []struct {
		script string
		ok     bool
	}{
		{`[ "$#" = 4 ] && [ "$1" = read ] && [ "$2" = --cache=false ] && [ "$3" = --no-newline ] && [ "$4" = "op://Development/Stripe Test/api-key" ] || exit 22
[ -z "$OP_SERVICE_ACCOUNT_TOKEN$OP_CONNECT_HOST$OP_SESSION_test" ] || exit 23
printf 'fixture-only'`, true},
		{"echo fixture-only >&2; echo fixture-only; exit 1", false},
		{"printf '%10000s' 'fixture-only'", false},
	} {
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+test.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		out, err := commandOutput(t.Context(), maxKeyBytes, exe, "read", "--cache=false", "--no-newline", "op://Development/Stripe Test/api-key")
		if test.ok {
			if err != nil || string(out) != "fixture-only" {
				t.Fatal("failed reading fixture through pipe")
			}
		} else if err == nil || len(out) != 0 || strings.Contains(err.Error(), "fixture-only") {
			t.Fatal("private output escaped failure")
		}
	}
}
