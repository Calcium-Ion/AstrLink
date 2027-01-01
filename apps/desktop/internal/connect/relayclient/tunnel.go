package relayclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/gorilla/websocket"
)

const Subprotocol = "astrlink-relay.v1"
const frameLimit = 64 << 10

// TunnelAttemptTimeout covers the entire relay connection attempt, including
// the WebSocket upgrade and the authenticated group handshake.
const TunnelAttemptTimeout = 6 * time.Second

var roomPattern = regexp.MustCompile("^(?:[0-9]{6,12}|[A-Z2-7]{6,12})$")

type TunnelClient struct{ cfg config }

func NewTunnelClient(raw string, opts ...Option) (*TunnelClient, error) {
	cfg, err := endpoint(raw, opts)
	if err != nil {
		return nil, err
	}
	return &TunnelClient{cfg}, nil
}

type control struct {
	V        int    `json:"v"`
	Op       string `json:"op"`
	Room     string `json:"room,omitempty"`
	TTL      int    `json:"ttl_sec,omitempty"`
	Route    string `json:"route_id,omitempty"`
	Register string `json:"register_token,omitempty"`
	Hash     string `json:"dial_token_hash,omitempty"`
	Dial     string `json:"dial_token,omitempty"`
	Session  string `json:"session_id,omitempty"`
}

type socket struct {
	*websocket.Conn
	ctx       context.Context
	stop      func() bool
	raw       *deadlineConn
	once      sync.Once
	expiresIn time.Duration
}

func (s *socket) Close() error {
	s.once.Do(func() {
		if s.stop() && s.ctx.Err() == nil {
			_ = s.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(100*time.Millisecond))
		}
		_ = s.raw.Close()
	})
	return nil
}

func (c *TunnelClient) open(ctx context.Context, op control, state string) (*socket, error) {
	op.V = 1
	data, err := json.Marshal(op)
	defer clear(data)
	if err != nil || len(data) > 4096 {
		return nil, ErrInvalid
	}
	d := websocket.Dialer{TLSClientConfig: c.cfg.tls, Subprotocols: []string{Subprotocol}, HandshakeTimeout: 5 * time.Second, WriteBufferSize: frameLimit}
	if op.Op == "dial" || op.Op == "accept" {
		d.HandshakeTimeout = TunnelAttemptTimeout
	}
	// Gorilla implements HTTP CONNECT, including proxy authentication. For
	// an HTTPS proxy, give that same CONNECT implementation a TLS transport.
	// The inner relay handshake still uses the original validated endpoint.
	var proxyTLS *tls.Config
	if c.cfg.proxy != nil {
		d.Proxy = func(req *http.Request) (*url.URL, error) {
			proxy, err := c.cfg.proxy(req)
			if err != nil || proxy == nil || proxy.Scheme != "https" {
				return proxy, err
			}
			host := proxy.Hostname()
			if host == "" {
				return nil, ErrInvalid
			}
			proxyTLS = &tls.Config{ServerName: host, RootCAs: c.cfg.tls.RootCAs, MinVersion: tls.VersionTLS12}
			tunnel := *proxy
			tunnel.Scheme = "http"
			if proxy.Port() == "" {
				tunnel.Host = net.JoinHostPort(host, "443")
			}
			return &tunnel, nil
		}
	}
	// Gorilla reads the HTTP upgrade directly on the socket. Its context
	// alone cannot interrupt that read once TCP has connected.
	var raw *deadlineConn
	var stop func() bool
	d.NetDialContext = func(dial context.Context, network, address string) (net.Conn, error) {
		dialContext := new(net.Dialer).DialContext
		if proxyTLS != nil {
			dialContext = (&tls.Dialer{Config: proxyTLS}).DialContext
		}
		conn, err := dialContext(dial, network, address)
		if err != nil {
			return nil, err
		}
		raw = &deadlineConn{Conn: conn}
		stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
		return raw, nil
	}
	ws, resp, err := d.DialContext(ctx, c.cfg.origin+"/v1/tunnel", nil)
	if err != nil {
		if stop != nil {
			stop()
			raw.Close()
		}
		if resp != nil {
			resp.Body.Close()
			if resp.StatusCode == 429 {
				return nil, ErrRateLimited
			}
		}
		return nil, networkError(ctx, err)
	}
	s := &socket{Conn: ws, ctx: ctx, raw: raw, stop: stop}
	timeout := 10 * time.Second
	if op.Op == "dial" {
		timeout = 35 * time.Second
	}
	until := time.Now().Add(timeout)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	_ = ws.SetReadDeadline(until)
	ws.SetReadLimit(4096)
	if ws.Subprotocol() != Subprotocol {
		s.Close()
		return nil, ErrProtocol
	}
	_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := ws.WriteMessage(websocket.TextMessage, data); err != nil {
		s.Close()
		return nil, networkError(ctx, err)
	}
	_ = ws.SetWriteDeadline(time.Time{})
	if err := s.expect(state); err != nil {
		s.Close()
		return nil, err
	}
	_ = ws.SetReadDeadline(time.Time{})
	return s, nil
}

func (s *socket) read(dst any) error {
	typ, b, err := s.ReadMessage()
	if err != nil {
		return networkError(s.ctx, err)
	}
	if typ != websocket.TextMessage || connect.DecodeStrict(b, dst) != nil {
		return ErrProtocol
	}
	return nil
}

func (s *socket) expect(state string) error {
	var r struct {
		V       int    `json:"v"`
		OK      *bool  `json:"ok"`
		State   string `json:"state"`
		Code    string `json:"code"`
		Expires int    `json:"expires_in"`
	}
	if err := s.read(&r); err != nil {
		return err
	}
	if r.V != 1 || r.OK == nil {
		return ErrProtocol
	}
	if !*r.OK {
		switch r.Code {
		case "INVALID":
			return ErrInvalid
		case "UNAVAILABLE":
			return ErrUnavailable
		case "ROOM_TAKEN":
			return ErrRoomTaken
		case "RATE_LIMITED":
			return ErrRateLimited
		default:
			return ErrProtocol
		}
	}
	if r.State != state || r.Code != "" || state == "waiting" && (r.Expires < 1 || r.Expires > 300) {
		return ErrProtocol
	}
	if state == "waiting" {
		s.expiresIn = time.Duration(r.Expires) * time.Second
	}
	return nil
}

type Reservation struct{ s *socket }

func (r *Reservation) ExpiresIn() time.Duration { return r.s.expiresIn }

func (r *Reservation) Close() error { return r.s.Close() }

// Wait transfers ownership to the bridged connection. Call it once.
func (r *Reservation) Wait() (net.Conn, error) {
	if err := r.s.expect("bridged"); err != nil {
		r.Close()
		return nil, err
	}
	return r.s.bridge(), nil
}

func (c *TunnelClient) Reserve(ctx context.Context, room string, ttlSec int) (*Reservation, error) {
	if !roomPattern.MatchString(room) || ttlSec < 0 || ttlSec > 300 {
		return nil, ErrInvalid
	}
	s, err := c.open(ctx, control{Op: "reserve", Room: room, TTL: ttlSec}, "waiting")
	if err != nil {
		return nil, err
	}
	return &Reservation{s}, nil
}

func (c *TunnelClient) bridge(ctx context.Context, op control) (net.Conn, error) {
	s, err := c.open(ctx, op, "bridged")
	if err != nil {
		return nil, err
	}
	return s.bridge(), nil
}

func (c *TunnelClient) Join(ctx context.Context, room string) (net.Conn, error) {
	if !roomPattern.MatchString(room) {
		return nil, ErrInvalid
	}
	return c.bridge(ctx, control{Op: "join", Room: room})
}

func (c *TunnelClient) Dial(ctx context.Context, routeID, dialToken string) (net.Conn, error) {
	if !canonical(routeID) || !canonical(dialToken) {
		return nil, ErrInvalid
	}
	return c.bridge(ctx, control{Op: "dial", Route: routeID, Dial: dialToken})
}

func (c *TunnelClient) Accept(ctx context.Context, routeID, registerToken, sessionID string) (net.Conn, error) {
	if !canonical(routeID) || !canonical(registerToken) || !canonical(sessionID) {
		return nil, ErrInvalid
	}
	return c.bridge(ctx, control{Op: "accept", Route: routeID, Register: registerToken, Session: sessionID})
}

// Register serves incoming notifications until disconnected or canceled.
// onIncoming should hand off each acceptance to a separate worker.
func (c *TunnelClient) Register(ctx context.Context, routeID, registerToken, dialTokenHash string, onIncoming func(string)) error {
	return c.RegisterWithReady(ctx, routeID, registerToken, dialTokenHash, nil, onIncoming)
}

// RegisterWithReady signals only after the relay has accepted the route.
func (c *TunnelClient) RegisterWithReady(ctx context.Context, routeID, registerToken, dialTokenHash string, ready func(), onIncoming func(string)) error {
	h, err := DialTokenHash(registerToken)
	if err != nil || !canonical(routeID) || !canonical(dialTokenHash) || h == dialTokenHash || onIncoming == nil {
		return ErrInvalid
	}
	s, err := c.open(ctx, control{Op: "register", Route: routeID, Register: registerToken, Hash: dialTokenHash}, "registered")
	if err != nil {
		return err
	}
	defer s.Close()
	refresh := func() error { return s.SetReadDeadline(time.Now().Add(95 * time.Second)) }
	if refresh() != nil {
		return ErrUnavailable
	}
	s.SetPingHandler(func(data string) error {
		if err := s.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(100*time.Millisecond)); err != nil {
			return err
		}
		return refresh()
	})
	if ready != nil {
		ready()
	}
	for {
		var r struct {
			V       int    `json:"v"`
			Op      string `json:"op"`
			Session string `json:"session_id"`
		}
		if err := s.read(&r); err != nil {
			return err
		}
		if r.V != 1 || r.Op != "incoming" || !canonical(r.Session) {
			return ErrProtocol
		}
		if refresh() != nil {
			return ErrUnavailable
		}
		onIncoming(r.Session)
	}
}
