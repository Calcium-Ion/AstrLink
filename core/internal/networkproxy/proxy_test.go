package networkproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resolveFromSettings(config settings) targetResolver {
	fn := fromSettings(config)
	return func(target *url.URL) (*url.URL, error) {
		return fn(&http.Request{URL: target})
	}
}

func TestSystemProxySelectionAndBypass(t *testing.T) {
	config := settings{
		http:          "http://127.0.0.1:6152",
		https:         "http://127.0.0.1:6152",
		socks:         "socks5://127.0.0.1:6153",
		bypass:        "*.internal.example,10.0.0.0/8",
		excludeSimple: true,
	}
	// System selection must not accidentally inherit terminal proxy overrides.
	t.Setenv("HTTPS_PROXY", "http://wrong.example:1234")
	proxy := fromSettings(config)
	for _, test := range []struct{ target, want string }{
		{"https://chatgpt.com/backend-api/wham/usage", "http://127.0.0.1:6152"},
		{"http://upstream.example/v1", "http://127.0.0.1:6152"},
		{"wss://realtime.example/v1", "http://127.0.0.1:6152"},
		{"ws://realtime.example/v1", "http://127.0.0.1:6152"},
		{"http://localhost:8317", ""},
		{"https://LOCALHOST.:8317", ""},
		{"https://api.localhost:8317", ""},
		{"http://127.0.0.2:8317", ""},
		{"http://[::1]:8317", ""},
		{"http://[::ffff:127.0.0.1]:8317", ""},
		{"http://printer", ""},
		{"https://10.1.2.3", ""},
		{"https://api.internal.example", ""},
	} {
		t.Run(test.target, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, test.target, nil)
			actual, err := proxy(req)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if actual != nil {
				got = actual.String()
			}
			if got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestDirectSkipsSystemDiscoveryAndEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	proxy, err := selectProxy("direct", func(*url.URL) (*url.URL, error) {
		t.Fatal("disabled proxy must not query system settings")
		return nil, nil
	})
	if err != nil || proxy != nil {
		t.Fatalf("direct proxy = %v, err = %v", proxy, err)
	}
	if _, err := New("invalid"); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

func TestDiscoveryFailureKeepsLoopbackReachable(t *testing.T) {
	failed, _ := selectProxy("system", func(*url.URL) (*url.URL, error) {
		return nil, errors.New("query failed")
	})
	req, _ := http.NewRequest(http.MethodGet, "https://chatgpt.com", nil)
	if _, err := failed(req); err == nil {
		t.Fatal("failed discovery silently fell back to direct")
	}
	req, _ = http.NewRequest(http.MethodGet, "http://localhost:8317", nil)
	if got, err := failed(req); got != nil || err != nil {
		t.Fatalf("loopback blocked: %v %v", got, err)
	}
}

func TestSystemProxyRefresh(t *testing.T) {
	now := time.Unix(100, 0)
	var config settings
	var readErr error
	reads := 0
	proxy := refreshingSystemProxy(func(target *url.URL) (*url.URL, error) {
		reads++
		if readErr != nil {
			return nil, readErr
		}
		return resolveFromSettings(config)(target)
	}, func() time.Time { return now })
	req, _ := http.NewRequest(http.MethodGet, "https://upstream.example/v1", nil)
	queryErr := errors.New("query failed")
	first := settings{https: "http://127.0.0.1:1082"}
	second := settings{https: "http://127.0.0.1:1083"}
	for _, test := range []struct {
		name    string
		after   time.Duration
		config  settings
		readErr error
		want    string
		wantErr bool
		reads   int
	}{
		{name: "initial failure", readErr: queryErr, wantErr: true, reads: 1},
		{name: "cached failure", after: time.Second - time.Nanosecond, config: first, wantErr: true, reads: 1},
		{name: "initial recovery", after: time.Nanosecond, config: first, want: first.https, reads: 2},
		{name: "cached port", after: time.Second - time.Nanosecond, config: second, want: first.https, reads: 2},
		{name: "changed port", after: time.Nanosecond, config: second, want: second.https, reads: 3},
		{name: "disabled", after: time.Second, reads: 4},
		{name: "enabled SOCKS", after: time.Second, config: settings{socks: "socks5://127.0.0.1:1084"}, want: "socks5://127.0.0.1:1084", reads: 5},
		{name: "refresh failure", after: time.Second, readErr: queryErr, wantErr: true, reads: 6},
		{name: "recovered proxy", after: time.Second, config: first, want: first.https, reads: 7},
		{name: "changed bypass", after: time.Second, config: settings{https: first.https, bypass: "upstream.example"}, reads: 8},
		{name: "recovered direct", after: time.Second, reads: 9},
		{name: "failure after direct", after: time.Second, readErr: queryErr, wantErr: true, reads: 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			now = now.Add(test.after)
			config, readErr = test.config, test.readErr
			got, err := proxy(req)
			if (err != nil) != test.wantErr {
				t.Fatalf("proxy = %v, err = %v", got, err)
			}
			if test.readErr != nil && !errors.Is(err, queryErr) {
				t.Fatalf("discovery error not preserved: %v", err)
			}
			actual := ""
			if got != nil {
				actual = got.String()
			}
			if actual != test.want || reads != test.reads {
				t.Fatalf("proxy = %q, reads = %d; want %q, %d", actual, reads, test.want, test.reads)
			}
		})
	}
}

func TestSystemProxyPerHostRoutingAndPathStripping(t *testing.T) {
	now := time.Unix(100, 0)
	var seenTargets []string
	proxy := refreshingSystemProxy(func(target *url.URL) (*url.URL, error) {
		seenTargets = append(seenTargets, target.String())
		if target.Hostname() == "proxied.example" {
			return url.Parse("http://127.0.0.1:7890")
		}
		return nil, nil
	}, func() time.Time { return now })

	reqA1, _ := http.NewRequest(http.MethodGet, "https://Proxied.Example/v1/secret?api_key=abc", nil)
	reqA2, _ := http.NewRequest(http.MethodGet, "https://proxied.example/v2/other", nil)
	reqB, _ := http.NewRequest(http.MethodGet, "https://direct.example/index.json", nil)

	got, err := proxy(reqA1)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("proxied host = %v, %v", got, err)
	}
	// Same host with a different path must hit the per-origin cache.
	got, err = proxy(reqA2)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("cached proxied host = %v, %v", got, err)
	}
	got, err = proxy(reqB)
	if err != nil || got != nil {
		t.Fatalf("direct host = %v, %v", got, err)
	}
	if len(seenTargets) != 2 || seenTargets[0] != "https://proxied.example/" || seenTargets[1] != "https://direct.example/" {
		t.Fatalf("resolved targets = %v; want sanitized origins only", seenTargets)
	}
}

func TestSystemProxyConcurrentRefreshKeepsLoopbackReachable(t *testing.T) {
	now := time.Unix(100, 0)
	var reads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	proxy := refreshingSystemProxy(func(target *url.URL) (*url.URL, error) {
		if reads.Add(1) == 1 {
			close(started)
			<-release
		}
		return resolveFromSettings(settings{https: "http://127.0.0.1:1082"})(target)
	}, func() time.Time { return now })
	req, _ := http.NewRequest(http.MethodGet, "https://upstream.example/v1", nil)
	var wg sync.WaitGroup
	fetch := func() {
		defer wg.Done()
		got, err := proxy(req)
		if err != nil || got == nil || got.String() != "http://127.0.0.1:1082" {
			t.Errorf("concurrent proxy = %v, err = %v", got, err)
		}
	}
	wg.Add(1)
	go fetch()
	<-started
	localDone := make(chan struct{})
	go func() {
		defer close(localDone)
		for _, target := range []string{"http://localhost:8317", "https://LOCALHOST.:8317", "http://api.localhost", "http://127.0.0.2", "http://[::1]", "http://[::ffff:127.0.0.1]"} {
			local, _ := http.NewRequest(http.MethodGet, target, nil)
			if got, err := proxy(local); got != nil || err != nil {
				t.Errorf("loopback %s blocked: %v %v", target, got, err)
			}
		}
	}()
	// A loopback lookup that waits for discovery hangs until go test -timeout.
	<-localDone
	unblock.Do(func() { close(release) })
	wg.Wait()
	for round := 0; round < 2; round++ {
		now = now.Add(time.Second)
		for i := 0; i < 32; i++ {
			wg.Add(1)
			go fetch()
		}
		wg.Wait()
		if got := reads.Load(); got != int32(round+2) {
			t.Fatalf("concurrent requests triggered %d reads; want %d", got, round+2)
		}
	}
}

func TestSystemProxyRefreshChangesTransportRoute(t *testing.T) {
	for _, mode := range []struct {
		name    string
		http2   bool
		inherit bool
	}{
		{name: "http1"},
		{name: "http2", http2: true},
		{name: "inherited_http1", inherit: true},
		{name: "inherited_http2", http2: true, inherit: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			var hits, directDials atomic.Int32
			upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if mode.http2 && r.ProtoMajor != 2 {
					t.Errorf("expected HTTP/2, got %s", r.Proto)
				}
				io.WriteString(w, "ok")
			}))
			upstream.EnableHTTP2 = mode.http2
			upstream.StartTLS()
			defer upstream.Close()
			newProxy := func(connects *atomic.Int32) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodConnect || r.Host != "example.com:443" {
						t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					connects.Add(1)
					target, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), time.Second)
					if err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					defer target.Close()
					conn, buffered, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
					go func() { io.Copy(target, buffered); target.Close() }()
					io.Copy(conn, target)
				}))
			}
			var firstConnects, secondConnects atomic.Int32
			first, second := newProxy(&firstConnects), newProxy(&secondConnects)
			defer first.Close()
			defer second.Close()
			now := time.Unix(100, 0)
			var config settings
			var readErr error
			transport := upstream.Client().Transport.(*http.Transport).Clone()
			transport.Proxy = refreshingSystemProxy(func(target *url.URL) (*url.URL, error) {
				if readErr != nil {
					return nil, readErr
				}
				return resolveFromSettings(config)(target)
			}, func() time.Time { return now })
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if address == "example.com:443" {
					directDials.Add(1)
					address = upstream.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			previous := http.DefaultTransport
			http.DefaultTransport = WrapTransport(transport)
			defer func() { http.DefaultTransport = previous }()
			client := &http.Client{Timeout: 3 * time.Second}
			defer client.CloseIdleConnections()
			ctx := context.Background()
			if mode.inherit {
				var err error
				ctx, err = BindConfig(ctx, "service_refresh", nil, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			queryErr := errors.New("query failed")
			for _, test := range []struct {
				name                  string
				config                settings
				err                   error
				first, second, direct int32
				hits                  int32
			}{
				{name: "initial port", config: settings{https: first.URL}, first: 1, hits: 1},
				{name: "new port", config: settings{https: second.URL}, first: 1, second: 1, hits: 2},
				{name: "disabled", first: 1, second: 1, direct: 1, hits: 3},
				{name: "failed discovery", err: queryErr, first: 1, second: 1, direct: 1, hits: 3},
				{name: "recovered", config: settings{https: second.URL}, first: 1, second: 2, direct: 1, hits: 4},
			} {
				t.Run(test.name, func(t *testing.T) {
					now = now.Add(time.Second)
					config, readErr = test.config, test.err
					req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/v1", nil)
					response, err := client.Do(req)
					if response != nil {
						io.Copy(io.Discard, response.Body)
						response.Body.Close()
					}
					if !errors.Is(err, test.err) {
						t.Fatalf("request error = %v; want %v", err, test.err)
					}
					if firstConnects.Load() != test.first || secondConnects.Load() != test.second || directDials.Load() != test.direct || hits.Load() != test.hits {
						t.Fatalf("proxy connections = %d, %d; direct = %d; requests = %d; want %d, %d, %d, %d",
							firstConnects.Load(), secondConnects.Load(), directDials.Load(), hits.Load(), test.first, test.second, test.direct, test.hits)
					}
				})
			}
		})
	}
}

func TestPACMultiHostTransportPoolReusesConnectionsWithoutThrashing(t *testing.T) {
	var hits, proxyConnects, directDials atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, "ok")
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()

	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "proxied.example:443" {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		proxyConnects.Add(1)
		target, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer target.Close()
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { io.Copy(target, buffered); target.Close() }()
		io.Copy(conn, target)
	}))
	defer proxyServer.Close()

	transport := upstream.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com"
	transport.Proxy = refreshingSystemProxy(func(target *url.URL) (*url.URL, error) {
		if target.Hostname() == "proxied.example" {
			return url.Parse(proxyServer.URL)
		}
		return nil, nil
	}, time.Now)
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "direct.example:443" {
			directDials.Add(1)
			address = upstream.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	client := WrapClient(&http.Client{Transport: transport, Timeout: 3 * time.Second})
	defer client.CloseIdleConnections()

	for i := 0; i < 3; i++ {
		for _, target := range []string{"https://proxied.example/v1", "https://direct.example/v1"} {
			resp, err := client.Get(target)
			if err != nil {
				t.Fatalf("%s: %v", target, err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	if hits.Load() != 6 || proxyConnects.Load() != 1 || directDials.Load() != 1 {
		t.Fatalf("hits=%d proxyConnects=%d directDials=%d; want 6, 1, 1",
			hits.Load(), proxyConnects.Load(), directDials.Load())
	}
}

func TestSOCKSOnlyAndEmptySettings(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://chatgpt.com", nil)
	got, err := fromSettings(settings{socks: "socks5://127.0.0.1:6153"})(req)
	if err != nil || got == nil || got.String() != "socks5://127.0.0.1:6153" {
		t.Fatalf("SOCKS-only proxy = %v, %v", got, err)
	}
	if got, err = fromSettings(settings{})(req); got != nil || err != nil {
		t.Fatalf("empty system settings must connect directly: %v %v", got, err)
	}
}

func TestWindowsProtocolsAndExceptions(t *testing.T) {
	config, err := parseWindowsSettings(true, "http=127.0.0.1:6152;https=127.0.0.1:6154;socks=127.0.0.1:6153", "<local>;*.internal.example;10.0.0.0/8")
	if err != nil || config.http != "http://127.0.0.1:6152" || config.https != "http://127.0.0.1:6154" || config.socks != "socks5://127.0.0.1:6153" || !config.excludeSimple || config.bypass != "*.internal.example,10.0.0.0/8" {
		t.Fatalf("Windows configuration: %+v, %v", config, err)
	}
	config, err = parseWindowsSettings(true, "127.0.0.1:6152", "")
	if err != nil || config.http != config.https || config.http == "" {
		t.Fatalf("shared proxy: %+v %v", config, err)
	}
	config, err = parseWindowsSettings(true, "127.0.0.1:6152 127.0.0.1:6159", "")
	if err != nil || config.http != "http://127.0.0.1:6152" || config.https != "http://127.0.0.1:6152" {
		t.Fatalf("first proxy must win: %+v %v", config, err)
	}
	if _, err := parseWindowsSettings(true, "", ""); err == nil {
		t.Fatal("empty enabled proxy accepted")
	}
	config, err = parseWindowsSettings(false, "invalid old setting", "")
	if err != nil || config.http != "" || config.https != "" {
		t.Fatalf("disabled system proxy: %+v %v", config, err)
	}
	config, err = parseWindowsSettings(true, "https=proxy.example;", "")
	if err != nil || config.https != "http://proxy.example:80" {
		t.Fatalf("default CONNECT port: %+v %v", config, err)
	}
	for _, server := range []string{"https=ftp://proxy.example:21", "https=http://user:secret@proxy.example:80", "https=http://proxy.example:80/path"} {
		if _, err := parseWindowsSettings(true, server, ""); err == nil {
			t.Fatal("invalid proxy accepted")
		}
	}
	for _, tc := range []struct {
		bypass, host string
		want         bool
	}{
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "192.168.1.10", true},
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "10.2.3.4", true},
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "110.2.3.4", false},
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "box.local", true},
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "intranet", true},
		{"localhost;127.*;10.*;192.168.*;*.local;<local>", "api.openai.com", false},
		{".internal.example;10.0.0.0/8;<-loopback>", "sub.internal.example", true},
		{".internal.example;10.0.0.0/8;<-loopback>", "10.255.0.1", true},
		{"https://bypass.example:8443", "bypass.example", true},
	} {
		if got := winBypassed(tc.bypass, tc.host); got != tc.want {
			t.Errorf("winBypassed(%q, %q) = %v; want %v", tc.bypass, tc.host, got, tc.want)
		}
	}
}

func TestWindowsAutomaticProxyResolutionAndWPADFallback(t *testing.T) {
	target, _ := url.Parse("https://api.openai.com/")
	bypassed, _ := url.Parse("https://192.168.1.20/")

	t.Run("default autoDetect without WPAD connects direct", func(t *testing.T) {
		var probes atomic.Int32
		now := time.Unix(100, 0)
		wpad := &wpadState{}
		cfg := windowsIEConfig{autoDetect: true}
		eval := func(_ *url.URL, detect bool, pac string) windowsAutoResult {
			if !detect || pac != "" {
				t.Errorf("unexpected evalAuto(detect=%v, pac=%q)", detect, pac)
			}
			probes.Add(1)
			return windowsAutoResult{ok: false}
		}
		got, err := resolveWindowsProxy(target, cfg, eval, wpad, func() time.Time { return now })
		if err != nil || got != nil {
			t.Fatalf("got %v, %v; want direct", got, err)
		}
		// Another host within the WPAD negative cache TTL must skip WPAD.
		other, _ := url.Parse("https://github.com/")
		got, err = resolveWindowsProxy(other, cfg, eval, wpad, func() time.Time { return now.Add(time.Second) })
		if err != nil || got != nil || probes.Load() != 1 {
			t.Fatalf("second host got %v, %v, probes=%d; want direct, 1", got, err, probes.Load())
		}
		// After TTL expiry, WPAD is probed again.
		got, err = resolveWindowsProxy(other, cfg, eval, wpad, func() time.Time { return now.Add(wpadCacheTTL) })
		if err != nil || got != nil || probes.Load() != 2 {
			t.Fatalf("after TTL got %v, %v, probes=%d; want direct, 2", got, err, probes.Load())
		}
	})

	t.Run("default autoDetect with manual proxy falls back to manual and honors bypass", func(t *testing.T) {
		wpad := &wpadState{}
		cfg := windowsIEConfig{
			autoDetect: true,
			proxy:      "127.0.0.1:7890",
			bypass:     "localhost;127.*;192.168.*;<local>",
		}
		eval := func(*url.URL, bool, string) windowsAutoResult { return windowsAutoResult{ok: false} }
		got, err := resolveWindowsProxy(target, cfg, eval, wpad, time.Now)
		if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("manual fallback = %v, %v", got, err)
		}
		got, err = resolveWindowsProxy(bypassed, cfg, eval, wpad, time.Now)
		if err != nil || got != nil {
			t.Fatalf("bypassed host = %v, %v; want direct", got, err)
		}
	})

	t.Run("explicit PAC runs before WPAD and supports proxy, socks, direct, and fallback", func(t *testing.T) {
		wpad := &wpadState{}
		cfg := windowsIEConfig{
			autoDetect: true,
			pac:        "http://127.0.0.1:7890/proxy.pac",
			proxy:      "127.0.0.1:9999",
		}
		eval := func(u *url.URL, detect bool, pac string) windowsAutoResult {
			if detect {
				t.Errorf("WPAD should not run when explicit PAC succeeds")
			}
			if pac != cfg.pac {
				t.Errorf("pac = %q; want %q", pac, cfg.pac)
			}
			switch u.Hostname() {
			case "api.openai.com":
				return windowsAutoResult{ok: true, proxy: "socks4://127.0.0.1:1080;127.0.0.1:7890;127.0.0.1:7891"}
			case "socks.example":
				return windowsAutoResult{ok: true, proxy: "socks=127.0.0.1:7891"}
			case "direct.example":
				return windowsAutoResult{ok: true, direct: true}
			default:
				return windowsAutoResult{ok: false}
			}
		}
		got, err := resolveWindowsProxy(target, cfg, eval, wpad, time.Now)
		if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("PAC HTTP proxy = %v, %v", got, err)
		}
		socksTarget, _ := url.Parse("https://socks.example/")
		got, err = resolveWindowsProxy(socksTarget, cfg, eval, wpad, time.Now)
		if err != nil || got == nil || got.String() != "socks5://127.0.0.1:7891" {
			t.Fatalf("PAC SOCKS proxy = %v, %v", got, err)
		}
		directTarget, _ := url.Parse("https://direct.example/")
		got, err = resolveWindowsProxy(directTarget, cfg, eval, wpad, time.Now)
		if err != nil || got != nil {
			t.Fatalf("PAC DIRECT must not fall back to manual proxy: %v, %v", got, err)
		}
	})

	t.Run("broken explicit PAC falls back to manual proxy", func(t *testing.T) {
		wpad := &wpadState{}
		cfg := windowsIEConfig{
			autoDetect: true,
			pac:        "http://127.0.0.1:1/broken.pac",
			proxy:      "127.0.0.1:7890",
		}
		eval := func(*url.URL, bool, string) windowsAutoResult { return windowsAutoResult{ok: false} }
		got, err := resolveWindowsProxy(target, cfg, eval, wpad, time.Now)
		if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("fallback proxy = %v, %v", got, err)
		}
	})

	t.Run("WPAD probe coalesces concurrent requests across hosts", func(t *testing.T) {
		var probes atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		var unblock sync.Once
		defer unblock.Do(func() { close(release) })
		wpad := &wpadState{}
		cfg := windowsIEConfig{autoDetect: true, proxy: "127.0.0.1:7890"}
		eval := func(*url.URL, bool, string) windowsAutoResult {
			if probes.Add(1) == 1 {
				close(started)
				<-release
			}
			return windowsAutoResult{ok: false}
		}
		hosts := []string{"https://a.example/", "https://b.example/", "https://c.example/", "https://d.example/"}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, _ := url.Parse(hosts[0])
			got, err := resolveWindowsProxy(u, cfg, eval, wpad, time.Now)
			if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
				t.Errorf("first host = %v, %v", got, err)
			}
		}()
		<-started
		for _, h := range hosts[1:] {
			wg.Add(1)
			go func(raw string) {
				defer wg.Done()
				u, _ := url.Parse(raw)
				got, err := resolveWindowsProxy(u, cfg, eval, wpad, time.Now)
				if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
					t.Errorf("%s = %v, %v", raw, got, err)
				}
			}(h)
		}
		unblock.Do(func() { close(release) })
		wg.Wait()
		if got := probes.Load(); got != 1 {
			t.Fatalf("concurrent hosts ran %d WPAD probes; want 1", got)
		}
	})

	t.Run("working WPAD serves per-host proxies", func(t *testing.T) {
		wpad := &wpadState{}
		cfg := windowsIEConfig{autoDetect: true}
		eval := func(u *url.URL, detect bool, pac string) windowsAutoResult {
			if !detect || pac != "" {
				t.Errorf("unexpected evalAuto(detect=%v, pac=%q)", detect, pac)
			}
			if u.Hostname() == "corp.example" {
				return windowsAutoResult{ok: true, direct: true}
			}
			return windowsAutoResult{ok: true, proxy: "https://proxy.corp.example:443"}
		}
		got, err := resolveWindowsProxy(target, cfg, eval, wpad, time.Now)
		if err != nil || got == nil || got.String() != "https://proxy.corp.example:443" {
			t.Fatalf("WPAD external = %v, %v", got, err)
		}
		corp, _ := url.Parse("https://corp.example/")
		got, err = resolveWindowsProxy(corp, cfg, eval, wpad, time.Now)
		if err != nil || got != nil {
			t.Fatalf("WPAD corp direct = %v, %v", got, err)
		}
	})
}

func TestLinuxEnvironmentIncludesSOCKSFallback(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:6153")
	t.Setenv("NO_PROXY", "*.internal.example")
	config := environmentSettings()
	req, _ := http.NewRequest(http.MethodGet, "https://chatgpt.com", nil)
	got, err := fromSettings(config)(req)
	if err != nil || got.String() != "socks5://127.0.0.1:6153" {
		t.Fatalf("environment fallback = %v %v", got, err)
	}
}

// Exercise a real CONNECT tunnel with TLS verification enabled, then the same
// destination in direct mode. No external network or account tokens are used.
func TestHTTPSUsesProxyAndDirectModeDisablesIt(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.URL.Path != "/backend-api/wham/usage" {
			t.Errorf("unexpected upstream request: %s %s", r.Host, r.URL.Path)
		}
		io.WriteString(w, `{"allowed":true}`)
	}))
	defer upstream.Close()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "example.com:443" {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		connects.Add(1)
		target, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer target.Close()
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { io.Copy(target, buffered); target.Close() }()
		io.Copy(conn, target)
	}))
	defer proxy.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	for _, mode := range []string{"system", "direct"} {
		selector, err := selectProxy(mode, resolveFromSettings(settings{https: proxy.URL}))
		if err != nil {
			t.Fatal(err)
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = selector
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
		if mode == "direct" {
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
			}
		}
		client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
		response, err := client.Get("https://example.com/backend-api/wham/usage")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		transport.CloseIdleConnections()
		if err != nil || string(body) != `{"allowed":true}` {
			t.Fatalf("%s response: %s %v", mode, body, err)
		}
	}
	if connects.Load() != 1 {
		t.Fatalf("expected only system mode to proxy, CONNECT count = %d", connects.Load())
	}
}
