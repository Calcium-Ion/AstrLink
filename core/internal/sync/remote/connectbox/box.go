// Package connectbox stores an opaque, already encrypted Connect package in
// one relay v1 mailbox. The host owns signing, sealing and rollback checks.
package connectbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/internal/sync/remote"
)

const (
	MaxPayloadBytes = 2 << 20
	tokenHeader     = "X-AstrLink-Box-Token"
	hashHeader      = "X-AstrLink-Read-Token-Hash"
	expiresHeader   = "X-AstrLink-Box-Expires"
)

var (
	ErrTooLarge        = errors.New("mailbox payload exceeds 2 MiB")
	ErrInvalidResponse = errors.New("invalid relay mailbox response")
	hexID              = regexp.MustCompile(`^[a-f0-9]{64}$`)
	tokenPattern       = regexp.MustCompile(`^[!-~]{1,256}$`)
)

type Config struct {
	BaseURL    string
	MailboxID  string
	ReadToken  string
	WriteToken string
	// AllowLoopbackHTTP is for tests using a literal loopback address.
	AllowLoopbackHTTP bool
	// Transport replaces the default HTTPS transport. Custom round trippers
	// must enforce the relay's TLS requirements and keep credentials local.
	Transport http.RoundTripper
	// Proxy overrides the default transport's environment proxy selection.
	Proxy func(*http.Request) (*url.URL, error)
}

type Client struct {
	http                  *http.Client
	endpoint              string
	identity              string
	readToken, writeToken string
	mu                    sync.Mutex
	lock                  remote.Lock
	lockTag               string
}

var _ remote.Remote = (*Client)(nil)

func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(cfg.BaseURL, "?#") ||
		(u.Path != "/" && u.Path != "") || u.RawPath != "" || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid relay origin")
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "https"
	case "http":
		if !cfg.AllowLoopbackHTTP || !net.ParseIP(u.Hostname()).IsLoopback() {
			return nil, errors.New("HTTP requires explicit loopback testing")
		}
	default:
		return nil, errors.New("relay requires HTTPS or WSS")
	}
	if !hexID.MatchString(cfg.MailboxID) {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(cfg.MailboxID)
		if err != nil || len(cfg.MailboxID) != 43 || len(decoded) != 32 {
			return nil, errors.New("invalid mailbox ID")
		}
	}
	if !tokenPattern.MatchString(cfg.ReadToken) || (cfg.WriteToken != "" &&
		(!tokenPattern.MatchString(cfg.WriteToken) || cfg.WriteToken == cfg.ReadToken)) {
		return nil, errors.New("invalid mailbox tokens")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = "/v1/box/" + cfg.MailboxID
	identity := sha256.Sum256([]byte(u.String()))
	transport := cfg.Transport
	if transport == nil {
		proxy := cfg.Proxy
		if proxy == nil {
			proxy = http.ProxyFromEnvironment
		}
		transport = &http.Transport{
			Proxy:               proxy,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS13},
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     90 * time.Second,
			DisableCompression:  true,
			ForceAttemptHTTP2:   true,
		}
	} else if cfg.Proxy != nil {
		return nil, errors.New("set the proxy on the custom transport")
	}
	return &Client{
		http: &http.Client{
			Transport: transport, Timeout: time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		endpoint: u.String(), identity: "connectbox:" + hex.EncodeToString(identity[:]),
		readToken: cfg.ReadToken, writeToken: cfg.WriteToken,
	}, nil
}

func (c *Client) Identity(context.Context) (string, error) { return c.identity, nil }
func (c *Client) Describe() string                         { return "Connect mailbox" }
func (c *Client) CloseIdleConnections()                    { c.http.CloseIdleConnections() }

// Metadata distinguishes a missing mailbox from a conditional cache hit.
// Size is available for a 200 response only.
type Metadata struct {
	Exists      bool
	NotModified bool
	ETag        string
	Size        int64
	ExpiresAt   time.Time
}

func strongTag(tag string) bool {
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for i := 1; i < len(tag)-1; i++ {
		if tag[i] < 0x21 || tag[i] == '"' || tag[i] == 0x7f {
			return false
		}
	}
	return true
}

func (c *Client) request(ctx context.Context, method, condition string, payload []byte) (*http.Response, error) {
	writing := method == http.MethodPut || method == http.MethodDelete
	if writing && c.writeToken == "" {
		return nil, remote.ErrUnauthorized
	}
	if len(payload) > MaxPayloadBytes {
		return nil, ErrTooLarge
	}
	if condition != "" && !strongTag(condition) && (writing || condition != "*") {
		return nil, errors.New("expected a single strong mailbox ETag")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if writing {
		req.Header.Set(tokenHeader, c.writeToken)
		if condition != "" {
			req.Header.Set("If-Match", condition)
		}
		if method == http.MethodPut {
			req.Header.Set("Content-Type", "application/octet-stream")
			if condition == "" {
				hash := sha256.Sum256([]byte(c.readToken))
				req.Header.Set("If-None-Match", "*")
				req.Header.Set(hashHeader, base64.RawURLEncoding.EncodeToString(hash[:]))
			}
		}
	} else {
		req.Header.Set(tokenHeader, c.readToken)
		if condition != "" {
			req.Header.Set("If-None-Match", condition)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, remote.ErrUnreachable
	}
	return res, nil
}

func responseError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return remote.ErrUnauthorized
	case http.StatusPreconditionFailed:
		return remote.ErrPrecondition
	case http.StatusRequestEntityTooLarge:
		return ErrTooLarge
	default:
		return fmt.Errorf("relay mailbox returned HTTP %d", status)
	}
}

func (c *Client) Head(ctx context.Context, ifNoneMatch string) (Metadata, error) {
	_, meta, err := c.read(ctx, http.MethodHead, ifNoneMatch)
	return meta, err
}

func (c *Client) Read(ctx context.Context) ([]byte, string, bool, error) {
	payload, meta, err := c.ReadIfChanged(ctx, "")
	return payload, meta.ETag, meta.Exists, err
}

func (c *Client) ReadIfChanged(ctx context.Context, ifNoneMatch string) ([]byte, Metadata, error) {
	return c.read(ctx, http.MethodGet, ifNoneMatch)
}

func (c *Client) read(ctx context.Context, method, condition string) ([]byte, Metadata, error) {
	res, err := c.request(ctx, method, condition, nil)
	if err != nil {
		return nil, Metadata{}, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound:
		return nil, Metadata{}, nil
	case http.StatusNotModified, http.StatusOK:
	default:
		return nil, Metadata{}, responseError(res.StatusCode)
	}
	tag := res.Header.Get("ETag")
	expiry := res.Header.Get(expiresHeader)
	expires, err := time.Parse(time.RFC3339, expiry)
	if !strongTag(tag) || len(res.Header.Values("ETag")) != 1 || len(res.Header.Values(expiresHeader)) != 1 || err != nil || !strings.HasSuffix(expiry, "Z") {
		return nil, Metadata{}, ErrInvalidResponse
	}
	meta := Metadata{Exists: true, ETag: tag, ExpiresAt: expires}
	if res.StatusCode == http.StatusNotModified {
		if condition != "*" && condition != tag {
			return nil, Metadata{}, ErrInvalidResponse
		}
		meta.NotModified = true
		return nil, meta, nil
	}
	if res.ContentLength > MaxPayloadBytes {
		return nil, Metadata{}, ErrTooLarge
	}
	meta.Size = res.ContentLength
	if method == http.MethodHead {
		if meta.Size < 0 {
			return nil, Metadata{}, ErrInvalidResponse
		}
		return nil, meta, nil
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != "application/octet-stream" || len(res.Header.Values("Content-Type")) != 1 {
		return nil, Metadata{}, ErrInvalidResponse
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxPayloadBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, Metadata{}, ctx.Err()
		}
		return nil, Metadata{}, remote.ErrUnreachable
	}
	if len(data) > MaxPayloadBytes {
		return nil, Metadata{}, ErrTooLarge
	}
	meta.Size = int64(len(data))
	return data, meta, nil
}

// Write maps the relay's ambiguous 404 (absent, expired or unauthorized)
// to ErrUnauthorized. A failed update must never silently recreate a box.
func (c *Client) Write(ctx context.Context, payload []byte, expectedETag string) (string, error) {
	res, err := c.request(ctx, http.MethodPut, expectedETag, payload)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", responseError(res.StatusCode)
	}
	tag := res.Header.Get("ETag")
	if !strongTag(tag) || len(res.Header.Values("ETag")) != 1 || tag == expectedETag {
		return "", ErrInvalidResponse
	}
	return tag, nil
}

// Delete reports ErrUnauthorized for 404, which also covers missing or
// expired mailboxes. The relay intentionally does not distinguish them.
func (c *Client) Delete(ctx context.Context, expectedETag string) error {
	res, err := c.request(ctx, http.MethodDelete, expectedETag, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return responseError(res.StatusCode)
	}
	return nil
}

// The relay has no lock object. Serialize leases on this client only. Across
// devices the mailbox PUT precondition is the sole authority on every write.
func (c *Client) ReadLock(ctx context.Context) (remote.Lock, string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lock, c.lockTag, c.lockTag != "", ctx.Err()
}

func (c *Client) WriteLock(ctx context.Context, lock remote.Lock, expectedETag string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.writeToken == "" {
		return "", remote.ErrUnauthorized
	}
	if c.lockTag != expectedETag {
		return "", remote.ErrPrecondition
	}
	c.lock, c.lockTag = lock, rand.Text()
	return c.lockTag, nil
}

func (c *Client) DeleteLock(ctx context.Context, expectedETag string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.lockTag == "" || c.lockTag != expectedETag {
		return remote.ErrPrecondition
	}
	c.lock, c.lockTag = remote.Lock{}, ""
	return nil
}
