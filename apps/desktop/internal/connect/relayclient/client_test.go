package relayclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/gorilla/websocket"
)

func TestCredentialsAndURLs(t *testing.T) {
	for _, raw := range []string{
		"http://server", "ws://server", "wss://user:password@server", "wss://server/other", "wss://server?", "wss://server#frag", "wss://server?k=value", "wss://server:0", "wss://[::1]", "wss://127.0.0.1", "wss://[fe80::1%25eth0]"} {
		if ValidateURL(raw) != ErrInvalid {
			t.Error("accepted invalid URL")
		}
	}
	if ValidateURL("wss://relay.example:8443") != nil {
		t.Fatal("valid relay refused")
	}
	if _, err := NewTunnelClient("ws://example.test", WithLoopbackForTest(nil)); err == nil {
		t.Fatal("non-loopback test option")
	}
	if h, err := DialTokenHash("AwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwM"); err != nil || h != "ZIqlxXn7MPOK90TZfW7IQMepEnekmaDXgPPnMU7KCQs" {
		t.Fatal("dial hash vector")
	}
	if ReadTokenHash("reader-token") != "ulAFpAz1IS5KwBkBBMwSftqwEylLtxJ5qXWyeoCYLUU" {
		t.Fatal("read hash vector")
	}
}

func tlsServer(t *testing.T, h http.HandlerFunc) (string, Option) {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	s.StartTLS()
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return "wss" + strings.TrimPrefix(s.URL, "https"), WithLoopbackForTest(roots)
}

func TestBoxHeadersBoundsAndRedaction(t *testing.T) {
	ctx := t.Context()
	id := strings.Repeat("a", 64)
	calls := atomic.Int32{}
	const write = "private-writer"
	raw, opt := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RequestURI() != "/v1/box/"+id || len(r.Header.Values("X-AstrLink-Box-Token")) != 1 || r.TLS.Version != tls.VersionTLS13 {
			t.Error("request metadata")
		}
		w.Header().Set("ETag", `"version"`)
		w.Header().Set("X-AstrLink-Box-Expires", "2030-01-01T00:00:00Z")
		switch r.Method {
		case "PUT":
			if r.Header.Get("X-AstrLink-Box-Token") != write || r.Header.Get("If-None-Match") != "*" || r.Header.Get("X-AstrLink-Read-Token-Hash") != ReadTokenHash("reader-token") {
				t.Error("wrong creation headers")
			}
			b, err := io.ReadAll(r.Body)
			if err != nil || len(b) != connect.MaxBoxBytes {
				t.Error("body truncated")
			}
		case "HEAD":
			w.Header().Set("Content-Length", "10")
		case "GET":
			switch r.Header.Get("If-None-Match") {
			case "*":
				w.WriteHeader(304)
			case `"version"`:
				w.WriteHeader(404)
			default:
				w.Header().Set("Location", "/leak")
				w.WriteHeader(302)
			}
		case "DELETE":
			if r.Header.Get("If-Match") != `"version"` {
				t.Error("missing delete condition")
			}
			w.WriteHeader(204)
		}
	})
	c, err := NewBoxClient(raw, opt)
	if err != nil {
		t.Fatal(err)
	}
	opts := PutOptions{ReadTokenHash: ReadTokenHash("reader-token")}
	if _, err := c.Put(ctx, id, write, make([]byte, connect.MaxBoxBytes+1), opts); err != ErrTooLarge {
		t.Fatal("oversize accepted")
	}
	for _, bad := range []PutOptions{{}, {IfMatch: "weak"}, {IfMatch: `"a","b"`}, {IfMatch: `"a"`, ReadTokenHash: opts.ReadTokenHash}} {
		if _, err := c.Put(ctx, id, write, nil, bad); err != ErrInvalid {
			t.Fatal("accepted invalid condition")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid requests reached network")
	}
	tag, err := c.Put(ctx, id, write, make([]byte, connect.MaxBoxBytes), opts)
	if err != nil || tag != `"version"` {
		t.Fatal("create failed", err)
	}
	meta, err := c.Head(ctx, id, "reader-token")
	if err != nil || meta.Size != 10 {
		t.Fatal("head failed", err)
	}
	for cond, want := range map[string]error{"*": ErrNotModified, tag: ErrNotFound, "": ErrUnavailable} {
		if _, err := c.Get(ctx, id, write, cond); err != want || strings.Contains(err.Error(), write) {
			t.Fatal("unsafe response")
		}
	}
	if err := c.Delete(ctx, id, write, tag); err != nil || calls.Load() != 6 {
		t.Fatal("delete or redirect", err)
	}
}

func TestTunnelBinaryPingCloseAndCancellation(t *testing.T) {
	for _, cancelTest := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		pong := make(chan struct{})
		done := make(chan struct{})
		raw, opt := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
			defer close(done)
			if r.URL.RequestURI() != "/v1/tunnel" || r.Header.Get("Sec-WebSocket-Protocol") != Subprotocol || strings.Contains(r.Header.Get("Authorization"), "234567") {
				t.Error("tunnel metadata")
			}
			u := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
			ws, err := u.Upgrade(w, r, nil)
			if err != nil {
				t.Error("upgrade failed")
				return
			}
			defer ws.Close()
			typ, b, err := ws.ReadMessage()
			if err != nil || typ != websocket.TextMessage || string(b) != `{"v":1,"op":"join","room":"234567"}` {
				t.Error("control wire")
				return
			}
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"bridged"}`))
			ws.SetPongHandler(func(s string) error {
				if s == "ping" {
					close(pong)
				}
				return nil
			})
			_ = ws.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(time.Second))
			for _, size := range []int{frameLimit, frameLimit, 7} {
				typ, b, err := ws.ReadMessage()
				if cancelTest {
					return
				}
				if err != nil || typ != websocket.BinaryMessage || len(b) != size {
					t.Error("bad chunk")
					return
				}
				_ = ws.WriteMessage(websocket.BinaryMessage, b)
			}
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""), time.Now().Add(time.Second))
		})
		c, err := NewTunnelClient(raw, opt)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := c.Join(ctx, "234567")
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-pong:
		case <-ctx.Done():
			t.Fatal("idle pong missing")
		}
		if cancelTest {
			cancel()
			if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
				t.Fatal("cancel", err)
			}
		} else {
			data := bytes.Repeat([]byte{7}, 2*frameLimit+7)
			if n, err := stream.Write(data); n != len(data) || err != nil {
				t.Fatal("stream write", err)
			}
			got, err := io.ReadAll(stream)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("bad stream", err)
			}
		}
		stream.Close()
		cancel()
		<-done
	}
}

func TestControlsRejectedLocally(t *testing.T) {
	c, _ := NewTunnelClient("wss://relay.example")
	ctx := t.Context()
	for _, r := range []string{"12345", "lowercase", "ABCDE1", "1234567890123"} {
		if _, err := c.Reserve(ctx, r, 300); err != ErrInvalid {
			t.Fatal("wrong room accepted")
		}
	}
	if _, err := c.Reserve(ctx, "ABCDEF", 301); err != ErrInvalid {
		t.Fatal("wrong lifetime accepted")
	}
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	hash, _ := DialTokenHash(token)
	if err := c.Register(ctx, token, token, hash, func(string) {}); err != ErrInvalid {
		t.Fatal("identical credentials accepted")
	}
	if _, err := c.Dial(ctx, token, "secret"); err != ErrInvalid {
		t.Fatal("noncanonical dial")
	}
	if _, err := c.Accept(ctx, token, token, token[:42]+"B"); err != ErrInvalid {
		t.Fatal("noncanonical claim")
	}
}

func TestBoxConnectionReuseAndClose(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proto int
	}{{"HTTP1", 1}, {"HTTP2", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != tc.proto {
					t.Errorf("expected HTTP/%d, got %s", tc.proto, r.Proto)
				}
				http.Error(w, "empty", http.StatusNotFound)
			}))
			server.EnableHTTP2 = tc.proto == 2
			server.StartTLS()
			defer server.Close()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			c, err := NewBoxClient("wss"+strings.TrimPrefix(server.URL, "https"), WithLoopbackForTest(roots))
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseIdleConnections()
			var reused atomic.Bool
			ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) },
			})
			for i, want := range []bool{false, true, false} {
				if i == 2 {
					c.CloseIdleConnections()
				}
				_, err := c.Get(ctx, strings.Repeat("a", 64), "test", "")
				if err != ErrNotFound || reused.Load() != want {
					t.Fatalf("request %d reused=%t, want %t, err=%v", i, reused.Load(), want, err)
				}
			}
		})
	}
}

func TestProxyRoutesMailboxAndTunnel(t *testing.T) {
	t.Run("http", func(t *testing.T) { testProxyRoutes(t, false) })
	t.Run("https", func(t *testing.T) { testProxyRoutes(t, true) })
}

func testProxyRoutes(t *testing.T, secure bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	raw, loopback := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/tunnel" {
			up := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			var op map[string]any
			if err := conn.ReadJSON(&op); err != nil || op["op"] != "reserve" || op["ttl_sec"] != nil {
				t.Error("reserve did not request server default")
				return
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"waiting","expires_in":120}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	target, _ := url.Parse(raw)
	var calls atomic.Int32
	newProxy := httptest.NewServer
	if secure {
		newProxy = httptest.NewTLSServer
	}
	proxy := newProxy(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.TLS != nil) != secure || r.Method != "CONNECT" || r.Host != target.Host || r.Header.Get("X-AstrLink-Box-Token") != "" {
			t.Error("invalid proxy request")
			return
		}
		upstream, err := new(net.Dialer).DialContext(ctx, "tcp", target.Host)
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		local, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer local.Close()
		calls.Add(1)
		_, _ = io.WriteString(local, "HTTP/1.1 200 OK\r\n\r\n")
		done := make(chan struct{})
		go func() { defer close(done); _, _ = io.Copy(upstream, local) }()
		_, _ = io.Copy(local, upstream)
		local.Close()
		<-done
	}))
	defer proxy.Close()
	addr, _ := url.Parse(proxy.URL)
	option := WithProxy(http.ProxyURL(addr))
	if _, err := NewTunnelClient(raw, option); err != ErrInvalid {
		t.Fatal("proxy bypassed loopback validation")
	}
	if _, err := NewBoxClient(raw, option); err != ErrInvalid {
		t.Fatal("proxy bypassed mailbox validation")
	}
	box, err := NewBoxClient(raw, loopback, option)
	if err != nil {
		t.Fatal(err)
	}
	defer box.CloseIdleConnections()
	if _, err := box.Head(ctx, strings.Repeat("a", 64), "reader-token"); err != ErrNotFound {
		t.Fatal(err)
	}
	tunnel, err := NewTunnelClient(raw, loopback, option)
	if err != nil {
		t.Fatal(err)
	}
	room, err := tunnel.Reserve(ctx, "ABCDEF", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	if addr.Scheme != strings.Split(proxy.URL, ":")[0] || room.ExpiresIn() != 120*time.Second || calls.Load() != 2 {
		t.Fatal("missing proxied requests or reservation lifetime")
	}
}
