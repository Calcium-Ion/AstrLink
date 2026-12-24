//go:build darwin

package networkproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

const testPACScript = `
function FindProxyForURL(url, host) {
	if (host == "proxied.example") return "PROXY 127.0.0.1:6152";
	if (host == "socks.example") return "SOCKS 127.0.0.1:6153";
	if (host == "socks5-and-socks.example") return "SOCKS5 127.0.0.1:6153; SOCKS 127.0.0.1:6153";
	if (host == "fallback.example") return "PROXY 127.0.0.1:6152; DIRECT";
	if (host == "directfirst.example") return "DIRECT; PROXY 127.0.0.1:6152";
	return "DIRECT";
}
`

func TestDarwinCFNetworkPACURLAndScript(t *testing.T) {
	pacServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
		io.WriteString(w, testPACScript)
	}))
	defer pacServer.Close()

	pacURL, err := url.Parse(pacServer.URL + "/proxy.pac")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		target string
		want   string
	}{
		{"https://proxied.example/", "http://127.0.0.1:6152"},
		{"http://proxied.example/", "http://127.0.0.1:6152"},
		{"https://socks.example/", "socks5://127.0.0.1:6153"},
		{"https://socks5-and-socks.example/", "socks5://127.0.0.1:6153"},
		{"https://fallback.example/", "http://127.0.0.1:6152"},
		{"https://directfirst.example/", ""},
		{"https://direct.example/", ""},
	}
	for _, tc := range cases {
		t.Run("url/"+tc.target, func(t *testing.T) {
			target, _ := url.Parse(tc.target)
			got, err := evalMacPACURL(pacURL, target)
			if err != nil {
				t.Fatal(err)
			}
			actual := ""
			if got != nil {
				actual = got.String()
			}
			if actual != tc.want {
				t.Fatalf("got %q; want %q", actual, tc.want)
			}
		})
		t.Run("script/"+tc.target, func(t *testing.T) {
			target, _ := url.Parse(tc.target)
			got, err := evalMacPACScript(testPACScript, target)
			if err != nil {
				t.Fatal(err)
			}
			actual := ""
			if got != nil {
				actual = got.String()
			}
			if actual != tc.want {
				t.Fatalf("got %q; want %q", actual, tc.want)
			}
		})
	}
}

func TestDarwinCFNetworkPACTimeoutReturnsDirect(t *testing.T) {
	release := make(chan struct{})
	pacServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer pacServer.Close()
	// Close release before pacServer.Close() runs so the blocked handler exits at once.
	defer close(release)

	previous := pacTimeout
	pacTimeout = 100 * time.Millisecond
	defer func() { pacTimeout = previous }()

	pacURL, _ := url.Parse(pacServer.URL + "/slow.pac")
	target, _ := url.Parse("https://proxied.example/")
	got, err := evalMacPACURL(pacURL, target)
	if err != nil || got != nil {
		t.Fatalf("timed-out PAC = %v, %v; want nil, nil", got, err)
	}
}

func TestDarwinResolveSystemProxyLive(t *testing.T) {
	target, _ := url.Parse("https://example.com/")
	if _, err := resolveSystemProxy(target); err != nil {
		t.Fatalf("resolveSystemProxy failed: %v", err)
	}
}
