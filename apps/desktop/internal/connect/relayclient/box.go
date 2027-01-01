package relayclient

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

type BoxClient struct {
	base string
	cfg  config
	mu   sync.Mutex
	pool *boxPool
}

type Metadata struct {
	ETag    string
	Size    int64
	Expires time.Time
}

type Object struct {
	Metadata
	Body []byte
}

// Supply ReadTokenHash on create or IfMatch on replacement.
type PutOptions struct {
	ReadTokenHash string
	IfMatch       string
}

func NewBoxClient(raw string, opts ...Option) (*BoxClient, error) {
	cfg, err := endpoint(raw, opts)
	if err != nil {
		return nil, err
	}
	return &BoxClient{base: "http" + strings.TrimPrefix(cfg.origin, "ws") + "/v1/box/", cfg: cfg}, nil
}

// Each relay lifetime owns its own transport. An HTTP/2 stream can continue
// writing cancellation frames after Client.Do has returned to its caller.
type boxPool struct {
	client  *http.Client
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	dialing sync.WaitGroup
	conns   map[*boxConn]struct{}
}

type boxConn struct {
	net.Conn
	pool *boxPool
}

func (c *boxConn) Close() error {
	c.pool.mu.Lock()
	defer c.pool.mu.Unlock()
	delete(c.pool.conns, c)
	return c.Conn.Close()
}

func (p *boxPool) dial(ctx context.Context, network, address string) (net.Conn, error) {
	p.mu.Lock()
	if p.ctx.Err() != nil {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	p.dialing.Add(1)
	p.mu.Unlock()
	defer p.dialing.Done()
	// net/http can detach a pooled dial from its initiating request.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	raw, err := new(net.Dialer).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		raw.Close()
		return nil, context.Canceled
	}
	conn := &boxConn{Conn: raw, pool: p}
	p.conns[conn] = struct{}{}
	return conn, nil
}

func (c *BoxClient) httpClient() *http.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pool != nil {
		return c.pool.client
	}
	p := &boxPool{conns: make(map[*boxConn]struct{})}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	tr := &http.Transport{
		Proxy: c.cfg.proxy, DialContext: p.dial, TLSClientConfig: c.cfg.tls.Clone(), DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		ForceAttemptHTTP2: true, MaxIdleConns: 4, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute,
	}
	p.client = &http.Client{
		Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	c.pool = p
	return p.client
}

// CloseIdleConnections is a relay shutdown barrier. Retire active sockets too,
// including those still owned by the HTTP/2 stream cleanup goroutine.
func (c *BoxClient) CloseIdleConnections() {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pool
	if p == nil {
		return
	}
	c.pool = nil
	p.mu.Lock()
	p.cancel()
	conns := p.conns
	p.conns = nil
	p.mu.Unlock()
	for conn := range conns {
		conn.Close()
	}
	p.dialing.Wait()
	p.client.CloseIdleConnections()
}

func (c *BoxClient) Head(ctx context.Context, id, token string) (Metadata, error) {
	o, err := c.request(ctx, http.MethodHead, id, token, nil, PutOptions{}, "")
	return o.Metadata, err
}

func (c *BoxClient) Get(ctx context.Context, id, token, ifNoneMatch string) (Object, error) {
	return c.request(ctx, http.MethodGet, id, token, nil, PutOptions{}, ifNoneMatch)
}

func (c *BoxClient) Put(ctx context.Context, id, token string, body []byte, opts PutOptions) (string, error) {
	if len(body) > connect.MaxBoxBytes {
		return "", ErrTooLarge
	}
	if (opts.IfMatch == "") == (opts.ReadTokenHash == "") || opts.ReadTokenHash != "" && (!canonical(opts.ReadTokenHash) || opts.ReadTokenHash == ReadTokenHash(token)) {
		return "", ErrInvalid
	}
	o, err := c.request(ctx, http.MethodPut, id, token, body, opts, "")
	return o.ETag, err
}

func (c *BoxClient) Delete(ctx context.Context, id, token, ifMatch string) error {
	_, err := c.request(ctx, http.MethodDelete, id, token, nil, PutOptions{IfMatch: ifMatch}, "")
	return err
}

func visible(s string) bool {
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func tag(s string) bool {
	return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' && !strings.ContainsAny(s[1:len(s)-1], "\",") && visible(s)
}

func mailbox(id string) bool {
	if canonical(id) {
		return true
	}
	if len(id) != 64 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (c *BoxClient) request(ctx context.Context, method, id, token string, body []byte, opts PutOptions, none string) (Object, error) {
	var empty Object
	if !mailbox(id) || len(token) < 1 || len(token) > 256 || !visible(token) || opts.IfMatch != "" && !tag(opts.IfMatch) || none != "" && none != "*" && !tag(none) {
		return empty, ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+id, bytes.NewReader(body))
	if err != nil {
		return empty, ErrInvalid
	}
	req.Header.Set("X-AstrLink-Box-Token", token)
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if opts.ReadTokenHash != "" {
		none = "*"
		req.Header.Set("X-AstrLink-Read-Token-Hash", opts.ReadTokenHash)
	}
	if opts.IfMatch != "" {
		req.Header.Set("If-Match", opts.IfMatch)
	}
	if none != "" {
		req.Header.Set("If-None-Match", none)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return empty, networkError(ctx, err)
	}
	defer resp.Body.Close()
	// Consume small status bodies (e.g. a missing box or a CAS conflict)
	// so HTTP/1.1 can also reuse the connection. Bound untrusted responses.
	if method != http.MethodGet || resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	}
	switch resp.StatusCode {
	case 304:
		return empty, ErrNotModified
	case 404:
		return empty, ErrNotFound
	case 412:
		return empty, ErrConflict
	case 413:
		return empty, ErrTooLarge
	case 429:
		return empty, ErrRateLimited
	case 400, 428:
		return empty, ErrInvalid
	case 204:
		if method == http.MethodDelete {
			return empty, nil
		}
		return empty, ErrProtocol
	case 200:
	default:
		return empty, ErrUnavailable
	}
	o := Object{Metadata: Metadata{ETag: resp.Header.Get("ETag"), Size: resp.ContentLength}}
	if method == http.MethodDelete || len(resp.Header.Values("ETag")) != 1 || !tag(o.ETag) {
		return empty, ErrProtocol
	}
	if method == http.MethodPut {
		return o, nil
	}
	if o.Size > connect.MaxBoxBytes {
		return empty, ErrTooLarge
	}
	o.Expires, err = time.Parse(time.RFC3339, resp.Header.Get("X-AstrLink-Box-Expires"))
	if err != nil || o.Size < 0 {
		return empty, ErrProtocol
	}
	if method == http.MethodGet {
		o.Body, err = io.ReadAll(io.LimitReader(resp.Body, connect.MaxBoxBytes+1))
		if len(o.Body) > connect.MaxBoxBytes {
			return empty, ErrTooLarge
		}
		if err != nil || int64(len(o.Body)) != o.Size {
			return empty, ErrProtocol
		}
	}
	return o, nil
}
