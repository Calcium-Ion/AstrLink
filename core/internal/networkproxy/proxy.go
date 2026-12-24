// Package networkproxy selects the global outbound proxy and isolates per-instance overrides.
// It does not alter TLS verification or the isolated local/media transports.
package networkproxy

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
)

type ProxyFunc func(*http.Request) (*url.URL, error)

type targetResolver func(target *url.URL) (*url.URL, error)

type settings struct {
	http, https, socks string
	bypass             string
	excludeSimple      bool
}

// New selects the outbound proxy policy. System settings are resolved on demand
// with a one-second cache, including native PAC/WPAD on macOS and Windows. The
// CLI keeps its existing environment behavior by default; the desktop explicitly
// selects system or direct, ignoring environment overrides on macOS/Windows in
// system mode.
func New(mode string) (ProxyFunc, error) {
	return selectProxy(mode, resolveSystemProxy)
}

func selectProxy(mode string, resolve targetResolver) (ProxyFunc, error) {
	switch mode {
	case "direct":
		return nil, nil
	case "environment":
		return localBypass(http.ProxyFromEnvironment), nil
	case "system":
		return refreshingSystemProxy(resolve, time.Now), nil
	default:
		return nil, fmt.Errorf("outbound-proxy must be environment, system, or direct")
	}
}

type cachedRoute struct {
	proxy       *url.URL
	err         error
	nextRefresh time.Time
}

type inflightRoute struct {
	done  chan struct{}
	entry cachedRoute
}

func refreshingSystemProxy(resolve targetResolver, now func() time.Time) ProxyFunc {
	var mu sync.Mutex
	entries := map[string]cachedRoute{}
	inflight := map[string]*inflightRoute{}
	// Bypass before discovery so even a slow or failed system query cannot
	// block local gateway traffic. No background polling goroutine is needed.
	return localBypass(func(request *http.Request) (*url.URL, error) {
		target, key := normalizeTarget(request.URL)
		mu.Lock()
		if entry, ok := entries[key]; ok && now().Before(entry.nextRefresh) {
			mu.Unlock()
			return cloneURL(entry.proxy), entry.err
		}
		if call, ok := inflight[key]; ok {
			mu.Unlock()
			<-call.done
			return cloneURL(call.entry.proxy), call.entry.err
		}
		call := &inflightRoute{done: make(chan struct{})}
		inflight[key] = call
		mu.Unlock()

		var entry cachedRoute
		completed := false
		defer func() {
			if !completed {
				mu.Lock()
				delete(inflight, key)
				close(call.done)
				mu.Unlock()
			}
		}()

		selected, err := resolve(target)
		if err != nil {
			// Cache failures too, but retry after expiry. Never silently
			// send external traffic directly when discovery fails.
			entry = cachedRoute{err: fmt.Errorf("read system proxy settings: %w", err)}
		} else {
			entry = cachedRoute{proxy: cloneURL(selected)}
		}
		// Start the cache lifetime after the potentially slow system query.
		entry.nextRefresh = now().Add(time.Second)

		mu.Lock()
		if len(entries) >= 256 {
			t := now()
			for k, v := range entries {
				if !t.Before(v.nextRefresh) {
					delete(entries, k)
				}
			}
			if len(entries) >= 256 {
				clear(entries)
			}
		}
		entries[key] = entry
		call.entry = entry
		delete(inflight, key)
		close(call.done)
		completed = true
		mu.Unlock()

		return cloneURL(entry.proxy), entry.err
	})
}

func normalizeTarget(u *url.URL) (*url.URL, string) {
	if u == nil {
		return &url.URL{Scheme: "http", Path: "/"}, "http://"
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	case "":
		scheme = "http"
	}
	host := strings.ToLower(u.Host)
	return &url.URL{Scheme: scheme, Host: host, Path: "/"}, scheme + "://" + host
}

func cloneURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	copied := *u
	if u.User != nil {
		user := *u.User
		copied.User = &user
	}
	return &copied
}

func fromSettings(config settings) ProxyFunc {
	if config.http == "" {
		config.http = config.socks
	}
	if config.https == "" {
		config.https = config.socks
	}
	proxy := (&httpproxy.Config{
		HTTPProxy: config.http, HTTPSProxy: config.https, NoProxy: config.bypass,
	}).ProxyFunc()
	return localBypass(func(request *http.Request) (*url.URL, error) {
		target, _ := normalizeTarget(request.URL)
		if config.excludeSimple && !strings.Contains(target.Hostname(), ".") && net.ParseIP(target.Hostname()) == nil {
			return nil, nil
		}
		return proxy(target)
	})
}

func localBypass(proxy ProxyFunc) ProxyFunc {
	return func(request *http.Request) (*url.URL, error) {
		host := strings.ToLower(strings.TrimSuffix(request.URL.Hostname(), "."))
		ipHost, _, _ := strings.Cut(host, "%") // IPv6 zone, if present
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(ipHost).IsLoopback() {
			return nil, nil
		}
		return proxy(request)
	}
}

// firstSupported picks the first proxy in list that Go's HTTP and WebSocket
// transports can speak to, or nil when DIRECT comes first or none applies.
func firstSupported(list []string) *url.URL {
	for _, entry := range list {
		if parsed, direct := parseProxyChoice(entry); direct {
			return nil
		} else if parsed != nil {
			return parsed
		}
	}
	return nil
}

func parseProxyChoice(raw string) (*url.URL, bool) {
	raw = strings.TrimSpace(raw)
	if strings.EqualFold(raw, "direct://") || strings.EqualFold(raw, "direct") {
		return nil, true
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "socks5":
	case "socks", "socks5h":
		scheme = "socks5"
	default:
		return nil, false
	}
	port := parsed.Port()
	if port == "" {
		port = defaultProxyPort(scheme)
	}
	address, err := proxyAddress(scheme, parsed.Hostname(), port)
	if err != nil {
		return nil, false
	}
	cleaned, err := url.Parse(address)
	if err != nil {
		return nil, false
	}
	if parsed.User != nil {
		user := *parsed.User
		cleaned.User = &user
	}
	return cleaned, false
}

func defaultProxyPort(scheme string) string {
	switch scheme {
	case "https":
		return "443"
	case "socks5":
		return "1080"
	default:
		return "80"
	}
}

func proxyAddress(scheme, host, port string) (string, error) {
	if scheme != "http" && scheme != "https" && scheme != "socks5" {
		return "", fmt.Errorf("unsupported system proxy scheme")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strings.TrimSpace(host) == "" || strings.ContainsAny(host, "/@?# \t\r\n") {
		return "", fmt.Errorf("invalid system proxy host or port")
	}
	return scheme + "://" + net.JoinHostPort(strings.Trim(host, "[]"), port), nil
}

func environmentSettings() settings {
	first := func(names ...string) string {
		for _, name := range names {
			if value := os.Getenv(name); value != "" {
				return value
			}
		}
		return ""
	}
	return settings{
		http: first("HTTP_PROXY", "http_proxy"), https: first("HTTPS_PROXY", "https_proxy"),
		socks: first("ALL_PROXY", "all_proxy"), bypass: first("NO_PROXY", "no_proxy"),
	}
}
