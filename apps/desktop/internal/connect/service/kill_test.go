package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/gorilla/websocket"
)

func TestRelayOffBarrier(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var traffic atomic.Int32
	registered, closed := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traffic.Add(1)
		if strings.HasPrefix(r.URL.Path, "/v1/box/") {
			w.WriteHeader(404)
			return
		}
		up := websocket.Upgrader{Subprotocols: []string{relayclient.Subprotocol}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req map[string]any
		if conn.ReadJSON(&req) != nil || req["op"] != "register" {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"ok":true,"state":"registered"}`))
		close(registered)
		_, _, _ = conn.ReadMessage()
		close(closed)
	}))
	defer server.Close()
	raw := "ws" + strings.TrimPrefix(server.URL, "http")
	tunnel, err := relayclient.NewTunnelClient(raw, relayclient.WithLoopbackForTest(nil))
	must(t, err)
	box, err := relayclient.NewBoxClient(raw, relayclient.WithLoopbackForTest(nil))
	must(t, err)
	a, b := joined(t, Config{Tunnel: tunnel, Box: box}, connect.Follower)
	if traffic.Load() != 0 {
		t.Fatal("pre-enable traffic")
	}
	a.enable(t, "relay")
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-registered:
	}
	_, err = a.UpdateSettings(ctx, ConnectSettingsPatch{Relay: new(false)})
	must(t, err)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-closed:
	}
	before := traffic.Load()
	if a.s.net.tunnel != nil || a.s.net.box != nil {
		t.Fatal("relay clients retained")
	}
	_, _ = a.SyncNow(ctx, b.id)
	_, _ = a.StartBatchUpdate(ctx, "per_device", []string{b.id}, true)
	_, _ = a.ManualRekey(ctx)
	_, _ = a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
	if traffic.Load() != before {
		t.Fatal("relay traffic after direct-only barrier")
	}
}

func TestRelayShutdownClosesIdleBoxConnection(t *testing.T) {
	t.Run("HTTP2 in flight", testHTTP2BoxShutdown)
	for _, action := range []string{"direct_only", "disable", "close", "set_relay_off"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			states := make(chan http.ConnState, 4)
			server := httptest.NewUnstartedServer(http.NotFoundHandler())
			server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateIdle || state == http.StateClosed {
					select {
					case states <- state:
					case <-ctx.Done():
					}
				}
			}
			server.Start()
			defer server.Close()
			box, err := relayclient.NewBoxClient("ws"+strings.TrimPrefix(server.URL, "http"), relayclient.WithLoopbackForTest(nil))
			must(t, err)
			_, b := joined(t, offlineRelayConfig(t, box), connect.Follower)
			b.enable(t, "relay")
			waitFor := func(want http.ConnState) {
				t.Helper()
				select {
				case got := <-states:
					if got != want {
						t.Fatalf("mailbox connection %v, want %v", got, want)
					}
				case <-ctx.Done():
					t.Fatalf("mailbox connection never became %v", want)
				}
			}
			waitFor(http.StateIdle)
			switch action {
			case "direct_only":
				b.enable(t, "direct_only")
			case "disable":
				_, err = b.Disable(ctx, false)
				must(t, err)
			case "close":
				b.s.Close()
			case "set_relay_off":
				b.s.net.manager.SetRelay(false)
			}
			waitFor(http.StateClosed)
		})
	}
}

func testHTTP2BoxShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, closed := make(chan struct{}), make(chan struct{}, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "*" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.ProtoMajor != 2 {
			t.Error("expected an HTTP/2 request")
		}
		close(entered)
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	box, err := relayclient.NewBoxClient("wss"+strings.TrimPrefix(server.URL, "https"), relayclient.WithLoopbackForTest(roots))
	must(t, err)
	_, b := joined(t, offlineRelayConfig(t, box), connect.Follower)
	b.enable(t, "relay")
	manager := b.s.net.manager
	raw := make(chan net.Conn, 1)
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		select {
		case raw <- info.Conn.(*tls.Conn).NetConn():
		default:
		}
	}}
	done := make(chan error, 1)
	go func() {
		done <- manager.RelayWork(httptrace.WithClientTrace(ctx, trace), func(ctx context.Context) error {
			_, err := box.Get(ctx, strings.Repeat("a", 64), "test", "*")
			return err
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("request ended before shutdown", err)
	case <-ctx.Done():
		t.Fatal("request did not reach the server")
	}
	manager.SetRelay(false)
	// Check the actual client socket synchronously, before waiting for EOF
	// at the server. HTTP/2 cleanup cannot send a reset or ping after this.
	select {
	case conn := <-raw:
		if err := conn.SetWriteDeadline(time.Time{}); !errors.Is(err, net.ErrClosed) {
			t.Fatal("HTTP/2 socket still writable after relay shutdown", err)
		}
	default:
		t.Fatal("missing traced socket")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("expected canceled mailbox request", err)
		}
	case <-ctx.Done():
		t.Fatal("mailbox request not joined")
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("HTTP/2 server never observed socket closure")
	}
}
