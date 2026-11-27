package accountauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHubVersionRefresh(t *testing.T) {
	var cache hubVersionCache
	fallback := hubRelease{"2.35.2", "1029311855"}
	previous := hubRelease{"2.32.2", "1022991777"}
	for _, tc := range []struct {
		name     string
		status   int
		manifest string
		want     hubRelease
		wantErr  bool
	}{
		{"first lookup fails", 503, "", fallback, true},
		{"known manifest release", 200, "files:\n  - url: Hub.zip\nversion: '2.32.2'\n", previous, false},
		{"outage keeps last release", 502, "", previous, true},
		{"malformed YAML", 200, "version: [", previous, true},
		{"malformed version", 200, "version: 2.35", previous, true},
		{"unknown newer release", 200, "version: 2.100.0", fallback, false},
		{"unknown older release", 200, "version: 2.22.0", fallback, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.UserAgent() != "electron-builder" || r.Header.Get("Cache-Control") != "no-cache" {
					t.Errorf("manifest headers = %v", r.Header)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.manifest)
			}))
			defer server.Close()
			if err := cache.refresh(t.Context(), server.Client(), server.URL); (err != nil) != tc.wantErr {
				t.Fatalf("refresh error = %v", err)
			}
			if got := cache.release(); got != tc.want {
				t.Fatalf("release = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestHubUpdaterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	defer cancel()
	var cache hubVersionCache
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.run(ctx, server.Client(), server.URL, t.Logf)
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("updater exited before lookup")
	case <-time.After(2 * time.Second):
		t.Fatal("updater did not begin lookup")
	}
	if got := cache.release().userAgent(); got != "antigravity/hub/2.35.2 (aidev_client; os_type=darwin; arch=arm64; cl=1029311855)" {
		t.Errorf("user agent during lookup = %q", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("updater did not cancel its lookup")
	}
}

func TestUnmappedHubVersionUsesHighestMappedRelease(t *testing.T) {
	builds := hubChangelists{antigravityFallbackVersion: "10", "2.100.1": "20", "2.101.0": ""}
	if got := builds.resolve("2.101.1"); got != (hubRelease{"2.100.1", "20"}) {
		t.Errorf("unmapped version resolved to %+v", got)
	}
}
