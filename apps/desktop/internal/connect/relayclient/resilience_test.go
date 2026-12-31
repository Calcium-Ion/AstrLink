package relayclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestInvalidCustomHosts(t *testing.T) {
	for _, h := range []string{"[::ffff:127.0.0.1]", "[::]", "0.0.0.0", "[fe80::ff]", "[fd00:ec2::254]", "169.254.169.254", "169.254.0.2", "100.100.100.200", "224.1.2.3", "[ff02::1]", "localhost.", "my.localhost", "relay.test ", "rel\tay.test", "rel\u00a0ay.test", "relay.test\u007f"} {
		if ValidateURL("wss://"+h) != ErrInvalid {
			t.Errorf("invalid host %q", h)
		}
	}
}

func TestCancelStalledHTTPUpgrade(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	raw, opt := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	defer close(release)
	client, err := NewTunnelClient(raw, opt)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.Join(ctx, "123456"); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("upgrade missing")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled upgrade ignored cancellation")
	}
}

func TestIdleTunnelPumpsControlsAndRegisterRefreshes(t *testing.T) {
	for _, register := range []bool{false, true} {
		t.Run(fmt.Sprint(register), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			pong := make(chan struct{}, 1)
			incoming := make(chan struct{}, 1)
			token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
			raw, opt := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
				up := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
				ws, err := up.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer ws.Close()
				if _, _, err = ws.ReadMessage(); err != nil {
					return
				}
				state := "bridged"
				if register {
					state = "registered"
				}
				_ = ws.WriteJSON(map[string]any{"v": 1, "ok": true, "state": state})
				if register {
					_ = ws.WriteJSON(map[string]any{"v": 1, "op": "incoming", "session_id": token})
				} else {
					for range 2 {
						_ = ws.WriteMessage(websocket.BinaryMessage, make([]byte, frameLimit))
					}
				}
				ws.SetPongHandler(func(string) error { pong <- struct{}{}; return nil })
				_ = ws.WriteControl(websocket.PingMessage, []byte("keepalive"), time.Now().Add(time.Second))
				_, _, _ = ws.ReadMessage()
			})
			client, err := NewTunnelClient(raw, opt)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			if register {
				go func() { done <- client.Register(ctx, token, token, token, func(string) { incoming <- struct{}{} }) }()
				select {
				case <-incoming:
				case err := <-done:
					t.Fatal(err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			} else {
				conn, err := client.Join(ctx, "123456")
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
			}
			select {
			case <-pong:
			case err := <-done:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal("control traffic blocked")
			}
			cancel()
			if register {
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("registration did not stop")
				}
			}
		})
	}
}

func TestExpiredDeadlineWinsOverFrame(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &deadlineConn{Conn: a}
	if err := c.setUser(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := c.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("test")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("stale deadline overwrote user deadline")
	}
	if networkError(t.Context(), fmt.Errorf("wrapped: %w", &net.OpError{Err: os.ErrDeadlineExceeded})) != context.DeadlineExceeded || networkError(t.Context(), io.EOF) != ErrUnavailable {
		t.Fatal("network error classification")
	}
}

func TestExpiredIdleWriteDeadlineStillPongs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	expired := make(chan struct{})
	pong := make(chan string, 1)
	done := make(chan error, 1)
	raw, opt := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			done <- err
			return
		}
		defer ws.Close()
		if _, _, err = ws.ReadMessage(); err != nil {
			done <- err
			return
		}
		if err = ws.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"bridged"}`)); err != nil {
			done <- err
			return
		}
		select {
		case <-expired:
		case <-ctx.Done():
			return
		}
		ws.SetPongHandler(func(s string) error { pong <- s; return nil })
		if err := ws.WriteControl(websocket.PingMessage, []byte("idle"), time.Now().Add(time.Second)); err != nil {
			done <- err
			return
		}
		kind, data, err := ws.ReadMessage()
		if err == nil && (kind != websocket.BinaryMessage || string(data) != "resumed") {
			err = ErrProtocol
		}
		if err == nil {
			_, _, err = ws.ReadMessage()
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				err = nil
			}
		}
		done <- err
	})
	client, err := NewTunnelClient(raw, opt)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Join(ctx, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	close(expired)
	select {
	case v := <-pong:
		if v != "idle" {
			t.Fatal("unexpected Pong")
		}
	case err := <-done:
		t.Fatal("tunnel closed before Pong", err)
	case <-ctx.Done():
		t.Fatal("expired application deadline blocked Pong")
	}
	if err := c.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("resumed")); err != nil {
		t.Fatal(err)
	}
	if err := c.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("relay did not receive Close")
	}
}
