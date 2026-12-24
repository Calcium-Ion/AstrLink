//go:build !darwin && !windows

package networkproxy

import (
	"net/http"
	"net/url"
)

// Linux has no universal desktop proxy store. Use the standard process proxy
// environment, including ALL_PROXY for SOCKS. This also supports headless use.
func resolveSystemProxy(target *url.URL) (*url.URL, error) {
	return fromSettings(environmentSettings())(&http.Request{URL: target})
}
