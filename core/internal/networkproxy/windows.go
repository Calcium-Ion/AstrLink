package networkproxy

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wpadCacheTTL = 5 * time.Second

type windowsIEConfig struct {
	autoDetect bool
	pac        string
	proxy      string
	bypass     string
}

type windowsAutoResult struct {
	ok     bool
	direct bool
	proxy  string
	bypass string
}

type windowsAutoFunc func(target *url.URL, detect bool, pac string) windowsAutoResult

// wpadState coalesces WPAD probes and briefly caches negative results so
// Windows' default "Automatically detect settings" toggle does not stall every
// host when no WPAD server exists on the network.
type wpadState struct {
	mu             sync.Mutex
	probing        bool
	probeDone      chan struct{}
	failedUntil    time.Time
	confirmedUntil time.Time
}

func (w *wpadState) resolve(target *url.URL, evalAuto windowsAutoFunc, now func() time.Time) (windowsAutoResult, bool) {
	if w == nil {
		res := evalAuto(target, true, "")
		return res, res.ok
	}
	for {
		w.mu.Lock()
		t := now()
		if t.Before(w.failedUntil) {
			w.mu.Unlock()
			return windowsAutoResult{}, false
		}
		if t.Before(w.confirmedUntil) {
			w.mu.Unlock()
			res := evalAuto(target, true, "")
			if !res.ok {
				w.mu.Lock()
				w.confirmedUntil = time.Time{}
				w.failedUntil = now().Add(wpadCacheTTL)
				w.mu.Unlock()
			}
			return res, res.ok
		}
		if w.probing {
			done := w.probeDone
			w.mu.Unlock()
			<-done
			continue
		}
		done := make(chan struct{})
		w.probing = true
		w.probeDone = done
		w.mu.Unlock()
		return w.runProbe(target, evalAuto, now, done)
	}
}

func (w *wpadState) runProbe(target *url.URL, evalAuto windowsAutoFunc, now func() time.Time, done chan struct{}) (windowsAutoResult, bool) {
	completed := false
	defer func() {
		if !completed {
			w.mu.Lock()
			w.probing = false
			close(done)
			w.mu.Unlock()
		}
	}()

	res := evalAuto(target, true, "")
	w.mu.Lock()
	if res.ok {
		w.failedUntil = time.Time{}
		w.confirmedUntil = now().Add(wpadCacheTTL)
	} else {
		w.confirmedUntil = time.Time{}
		w.failedUntil = now().Add(wpadCacheTTL)
	}
	w.probing = false
	close(done)
	completed = true
	w.mu.Unlock()
	return res, res.ok
}

// resolveWindowsProxy follows Windows/browser proxy precedence: explicit PAC
// URL first, then WPAD auto-detection, then the manual proxy and its bypass
// list (or direct when none applies).
func resolveWindowsProxy(target *url.URL, cfg windowsIEConfig, evalAuto windowsAutoFunc, wpad *wpadState, now func() time.Time) (*url.URL, error) {
	if evalAuto != nil {
		if cfg.pac != "" {
			if res := evalAuto(target, false, cfg.pac); res.ok {
				if res.direct {
					return nil, nil
				}
				return selectWindowsProxyList(res.proxy, res.bypass, target), nil
			}
		}
		if cfg.autoDetect {
			if res, ok := wpad.resolve(target, evalAuto, now); ok {
				if res.direct {
					return nil, nil
				}
				return selectWindowsProxyList(res.proxy, res.bypass, target), nil
			}
		}
	}
	return resolveWindowsManual(cfg, target)
}

func resolveWindowsManual(cfg windowsIEConfig, target *url.URL) (*url.URL, error) {
	if strings.TrimSpace(cfg.proxy) == "" {
		return nil, nil
	}
	parsed, err := parseWindowsSettings(true, cfg.proxy, cfg.bypass)
	if err != nil {
		return nil, err
	}
	if winBypassed(cfg.bypass, target.Hostname()) {
		return nil, nil
	}
	return fromSettings(parsed)(&http.Request{URL: target})
}

func parseWindowsSettings(enabled bool, server, bypass string) (settings, error) {
	config := settings{}
	var exceptions []string
	for _, host := range splitWindowsList(bypass) {
		if strings.EqualFold(host, "<local>") {
			config.excludeSimple = true
		} else if host != "" {
			exceptions = append(exceptions, host)
		}
	}
	config.bypass = strings.Join(exceptions, ",")
	if !enabled {
		return config, nil
	}
	if strings.TrimSpace(server) == "" {
		return settings{}, fmt.Errorf("enabled system proxy has no server")
	}
	for _, entry := range splitWindowsList(server) {
		protocol, address, specific := strings.Cut(entry, "=")
		if !specific {
			address, protocol = protocol, ""
		} else {
			protocol = strings.ToLower(strings.TrimSpace(protocol))
		}
		scheme := "http"
		if protocol == "socks" {
			scheme = "socks5"
		}
		if !strings.Contains(address, "://") {
			address = scheme + "://" + address
		}
		parsed, err := url.Parse(address)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
			return settings{}, fmt.Errorf("invalid system proxy server")
		}
		parsedScheme := strings.ToLower(parsed.Scheme)
		if parsedScheme == "socks" || parsedScheme == "socks5h" {
			parsedScheme = "socks5"
		}
		port := parsed.Port()
		if port == "" {
			port = defaultProxyPort(parsedScheme)
		}
		address, err = proxyAddress(parsedScheme, parsed.Hostname(), port)
		if err != nil {
			return settings{}, err
		}
		switch protocol {
		case "":
			if config.http == "" {
				config.http = address
			}
			if config.https == "" {
				config.https = address
			}
		case "http":
			if config.http == "" {
				config.http = address
			}
		case "https":
			if config.https == "" {
				config.https = address
			}
		case "socks":
			if config.socks == "" {
				config.socks = address
			}
		}
	}
	return config, nil
}

// selectWindowsProxyList chooses the first supported proxy from a WinHTTP
// proxy list ("host:port;host2:port" or "http=...;https=...;socks=...").
func selectWindowsProxyList(proxyList, bypassList string, target *url.URL) *url.URL {
	if strings.TrimSpace(proxyList) == "" || winBypassed(bypassList, target.Hostname()) {
		return nil
	}
	scheme := strings.ToLower(target.Scheme)
	var all, socks *url.URL
	for _, entry := range splitWindowsList(proxyList) {
		protocol, address, specific := strings.Cut(entry, "=")
		if !specific {
			if all == nil {
				all = parseWindowsAutoEntry(entry, "http")
			}
			continue
		}
		switch strings.ToLower(strings.TrimSpace(protocol)) {
		case scheme:
			if p := parseWindowsAutoEntry(address, "http"); p != nil {
				return p
			}
		case "socks":
			if socks == nil {
				socks = parseWindowsAutoEntry(address, "socks5")
			}
		}
	}
	if all != nil {
		return all
	}
	return socks
}

func parseWindowsAutoEntry(raw, defaultScheme string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = defaultScheme + "://" + raw
	}
	parsed, _ := parseProxyChoice(raw)
	return parsed
}

// winBypassed matches Windows ProxyOverride rules, including <local>, CIDR
// prefixes, leading-dot domains, and wildcard globs such as 10.* or 192.168.*.
func winBypassed(list, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	ipHost, _, _ := strings.Cut(host, "%")
	ip, ipErr := netip.ParseAddr(ipHost)
	for _, entry := range splitWindowsList(strings.ToLower(list)) {
		if _, rest, ok := strings.Cut(entry, "://"); ok {
			entry = rest
		}
		switch {
		case entry == "<local>":
			if ipErr != nil && !strings.Contains(host, ".") {
				return true
			}
		case strings.HasPrefix(entry, "<"):
			// e.g. <-loopback>; loopback hosts are already bypassed by localBypass.
		case strings.Contains(entry, "/"):
			if prefix, err := netip.ParsePrefix(entry); err == nil && ipErr == nil && prefix.Contains(ip.Unmap()) {
				return true
			}
		default:
			if h, _, err := net.SplitHostPort(entry); err == nil {
				entry = h
			}
			entry = strings.Trim(entry, "[]")
			if strings.HasPrefix(entry, ".") {
				entry = "*" + entry
			}
			if matchGlob(entry, host) {
				return true
			}
		}
	}
	return false
}

func matchGlob(pattern, s string) bool {
	p, i := 0, 0
	star, match := -1, 0
	for i < len(s) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star = p
			match = i
			p++
		case p < len(pattern) && pattern[p] == s[i]:
			p++
			i++
		case star != -1:
			p = star + 1
			match++
			i = match
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

func splitWindowsList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
}
