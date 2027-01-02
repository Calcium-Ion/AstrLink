package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestResponsesSocketCloseClearsConnectedAndRejectsReuse(t *testing.T) {
	upgrader := websocket.Upgrader{}
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_1", "status": "completed"}})
		<-release
	}))
	defer upstream.Close()
	defer close(release)

	socket := &ResponsesSocket{}
	req := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
	target := Target{BaseURL: mustParseURL(t, upstream.URL)}
	if err := socket.Forward(httptest.NewRecorder(), req, target, "binding", nil); err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if !socket.Connected() || socket.Closed() {
		t.Fatalf("Connected=%t Closed=%t, want true/false", socket.Connected(), socket.Closed())
	}

	socket.Close()
	if socket.Connected() || !socket.Closed() {
		t.Fatalf("after Close: Connected=%t Closed=%t, want false/true", socket.Connected(), socket.Closed())
	}

	req2 := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"again"}`))
	err := socket.Forward(httptest.NewRecorder(), req2, target, "binding", nil)
	if !errors.Is(err, ErrResponsesSocketClosed) {
		t.Fatalf("second Forward err = %v, want ErrResponsesSocketClosed", err)
	}
}

func TestResponsesSocketNotifiesOnIdleUpstreamCloseAndPreservesTerminalBeforeEOF(t *testing.T) {
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_fast_close", "status": "completed"}})
		// Immediately close the upstream connection right after the terminal event.
	}))
	defer upstream.Close()

	closed := make(chan struct{})
	socket := &ResponsesSocket{
		OnClose: func() { close(closed) },
	}
	defer socket.Close()

	writer := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
	if err := socket.Forward(writer, req, Target{BaseURL: mustParseURL(t, upstream.URL)}, "binding", nil); err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if !strings.Contains(writer.Body.String(), `"response.completed"`) {
		t.Fatalf("terminal event lost: %q", writer.Body.String())
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("OnClose did not fire after upstream closed")
	}
	if socket.Connected() || !socket.Closed() {
		t.Fatalf("after upstream close: Connected=%t Closed=%t, want false/true", socket.Connected(), socket.Closed())
	}
}

func TestResponsesSocketSilentUpstreamHonorsResponseStartDeadline(t *testing.T) {
	upgrader := websocket.Upgrader{}
	received := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		close(received)
		<-release
	}))
	defer upstream.Close()
	defer close(release)

	var dispatched atomic.Bool
	var handleCalled atomic.Bool
	socket := &ResponsesSocket{
		OnDispatch: func() { dispatched.Store(true) },
	}
	defer socket.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`)).WithContext(ctx)
	target := Target{
		BaseURL: mustParseURL(t, upstream.URL),
		HandleResponse: func(response *http.Response) error {
			handleCalled.Store(true)
			_ = response.Body.Close()
			return nil
		},
	}
	err := socket.Forward(httptest.NewRecorder(), req, target, "binding", nil)
	<-received
	if !dispatched.Load() {
		t.Fatal("OnDispatch was not called before write")
	}
	if handleCalled.Load() {
		t.Fatal("HandleResponse ran before any upstream WebSocket event arrived")
	}
	var respErr *ResponseError
	if !errors.As(err, &respErr) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Forward err = %v, want ResponseError(DeadlineExceeded)", err)
	}
}

func TestResponsesSocketRejectsNonUpgradeSuccessHandshakeAsUpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html>not a websocket</html>")
	}))
	defer upstream.Close()

	socket := &ResponsesSocket{}
	defer socket.Close()
	var handleCalled atomic.Bool
	req := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
	err := socket.Forward(httptest.NewRecorder(), req, Target{
		BaseURL: mustParseURL(t, upstream.URL),
		HandleResponse: func(response *http.Response) error {
			handleCalled.Store(true)
			_ = response.Body.Close()
			return nil
		},
	}, "binding", nil)
	if handleCalled.Load() {
		t.Fatal("200 HTML handshake rejection should not reach HandleResponse")
	}
	var upstreamErr *UpstreamError
	if !errors.As(err, &upstreamErr) {
		t.Fatalf("Forward err = %v, want UpstreamError", err)
	}
}

func TestResponsesSocketTerminalNonCompletedEventsFinishCleanly(t *testing.T) {
	for _, kind := range []string{"response.incomplete", "response.cancelled", "response.failed", "response.done", "error"} {
		t.Run(kind, func(t *testing.T) {
			upgrader := websocket.Upgrader{}
			release := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				_ = conn.WriteJSON(map[string]any{"type": kind, "response": map[string]any{"id": "resp_term"}})
				<-release
			}))
			defer upstream.Close()
			defer close(release)

			socket := &ResponsesSocket{}
			defer socket.Close()
			writer := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "http://gateway.example/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
			if err := socket.Forward(writer, req, Target{BaseURL: mustParseURL(t, upstream.URL)}, "binding", nil); err != nil {
				t.Fatalf("Forward(%s) = %v, want nil", kind, err)
			}
			if !strings.Contains(writer.Body.String(), kind) {
				t.Fatalf("body = %q, want %s", writer.Body.String(), kind)
			}
			if !socket.Connected() {
				t.Fatalf("healthy upstream closed unexpectedly after %s", kind)
			}
		})
	}
}
