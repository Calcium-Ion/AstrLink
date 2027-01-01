// Package relayclient implements the v1 relay's tunnel and opaque mailbox.
// Errors are deliberately independent of URLs, headers and peer diagnostics.
package relayclient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

var (
	ErrInvalid     = errors.New("invalid relay request")
	ErrProtocol    = errors.New("invalid relay response")
	ErrUnavailable = errors.New("relay unavailable")
	ErrRoomTaken   = errors.New("relay room taken")
	ErrRateLimited = errors.New("relay rate limited")
	ErrNotFound    = errors.New("mailbox not found")
	ErrNotModified = errors.New("mailbox not modified")
	ErrConflict    = errors.New("mailbox conflict")
	ErrTooLarge    = errors.New("mailbox object too large")
)

type config struct {
	proxy  func(*http.Request) (*url.URL, error)
	origin string
	tls    *tls.Config
}

type Option func(*options)

// WithProxy selects a proxy only after the relay endpoint has passed validation.
func WithProxy(fn func(*http.Request) (*url.URL, error)) Option {
	return func(o *options) { o.proxy = fn }
}

type options struct {
	proxy    func(*http.Request) (*url.URL, error)
	loopback bool
	roots    *x509.CertPool
}

// WithLoopbackForTest is restricted to literal loopback endpoints.
func WithLoopbackForTest(roots *x509.CertPool) Option {
	return func(o *options) { o.loopback = true; o.roots = roots }
}

func endpoint(raw string, opts []Option) (config, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return config{}, ErrInvalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "?#%") || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return config{}, ErrInvalid
	}
	if u.Port() != "" {
		p, e := strconv.ParseUint(u.Port(), 10, 16)
		if e != nil || p == 0 {
			return config{}, ErrInvalid
		}
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	ip, _ := netip.ParseAddr(host)
	ip = ip.Unmap()
	if o.loopback && !ip.IsLoopback() || u.Scheme != "wss" && !(o.loopback && u.Scheme == "ws") {
		return config{}, ErrInvalid
	}
	if !o.loopback && (host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip == netip.MustParseAddr("100.100.100.200") || ip == netip.MustParseAddr("fd00:ec2::254")) {
		return config{}, ErrInvalid
	}
	return config{proxy: o.proxy, origin: u.Scheme + "://" + u.Host, tls: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: o.roots}}, nil
}

func ValidateURL(raw string) error { _, err := endpoint(raw, nil); return err }

func networkError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var e net.Error
	if errors.As(err, &e) && e.Timeout() {
		return context.DeadlineExceeded
	}
	return ErrUnavailable
}

func canonical(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, e := base64.RawURLEncoding.Strict().DecodeString(s)
	defer clear(b)
	return e == nil && len(b) == 32
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func DialTokenHash(token string) (string, error) {
	if !canonical(token) {
		return "", ErrInvalid
	}
	b, _ := base64.RawURLEncoding.DecodeString(token)
	defer clear(b)
	return hash(b), nil
}

func ReadTokenHash(token string) string { return hash([]byte(token)) }
