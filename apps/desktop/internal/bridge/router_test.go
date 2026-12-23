package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type testEndpoint struct {
	caller Caller
	ctx    context.Context
	out    chan []byte
}

func (ep *testEndpoint) Context() context.Context { return ep.ctx }
func (ep *testEndpoint) Caller() Caller           { return ep.caller }
func (ep *testEndpoint) Send(data []byte) error {
	select {
	case ep.out <- data:
		return nil
	case <-ep.ctx.Done():
		return ep.ctx.Err()
	}
}

func attach(t *testing.T, r Router, c Caller) *testEndpoint {
	ep := &testEndpoint{caller: c, ctx: t.Context(), out: make(chan []byte, 16)}
	r.Attach(ep)
	t.Cleanup(func() { r.Detach(c) })
	return ep
}

func (ep *testEndpoint) receive(t *testing.T, r Router, msg Envelope) {
	t.Helper()
	msg.Version = 1
	if msg.Document == "" {
		msg.Document = "d"
	}
	raw, err := encode(msg)
	if err != nil {
		t.Fatal(err)
	}
	r.Receive(ep, string(raw))
}

func (ep *testEndpoint) next(t *testing.T) Envelope {
	t.Helper()
	select {
	case data := <-ep.out:
		msg, err := decode(data)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	case <-t.Context().Done():
		t.Fatal("test canceled")
	case <-time.After(10 * time.Second):
		t.Fatal("missing reply")
	}
	return Envelope{}
}

func call(id, name string, args ...string) Envelope {
	values := make([]json.RawMessage, len(args))
	for i, arg := range args {
		values[i] = json.RawMessage(arg)
	}
	return Envelope{Kind: KindCall, ID: id, Method: name, Args: values}
}

func handle(t *testing.T, r Router, name string, fn any) {
	t.Helper()
	if err := r.HandleFunc(name, fn); err != nil {
		t.Fatal(err)
	}
}

func TestRouterDispatchAndIsolation(t *testing.T) {
	var logs strings.Builder
	r := NewRouter(WithErrorLogger(func(format string, a ...any) { fmt.Fprintf(&logs, format, a...) }))
	if err := r.Bind(pluginService{}); err != nil {
		t.Fatal(err)
	}
	handle(t, r, "panic", func() { panic("secret") })
	handle(t, r, "failure", func() error { return errors.New("the command failed") })
	handle(t, r, "badResult", func() any { return make(chan int) })
	handle(t, r, "void", func() {})
	ep := attach(t, r, Caller{WindowID: 1, Label: "main", Epoch: 1})
	r.Receive(ep, `{"secret":1}`)
	ep.receive(t, r, Envelope{Kind: KindReady})
	for i, tc := range []struct{ method, args, code, text string }{
		{"missing", "", "unknown_method", ""},
		{"panic", "", "internal", ""},
		{"badResult", "", "internal", ""},
		{"failure", "", "command_failed", "the command failed"},
		{MethodPluginAsset, `"secret"`, "invalid_args", ""},
		{"void", "1", "invalid_args", ""},
		{"void", "", "", "null"},
		{MethodPluginAsset, `{"key":"notes"}`, "", `{"content":"notes","mimeType":""}`},
	} {
		msg := call(fmt.Sprint(i), tc.method)
		if tc.args != "" {
			msg.Args = append(msg.Args, json.RawMessage(tc.args))
		}
		ep.receive(t, r, msg)
		got := ep.next(t)
		if got.Document != "d" || got.ID != msg.ID || got.Code != tc.code || strings.Contains(got.Message, "secret") ||
			tc.code == "" && (got.Kind != KindResult || string(got.Value) != tc.text) ||
			tc.code != "" && (got.Kind != KindError || tc.text != "" && got.Message != tc.text) {
			t.Fatalf("%s: %+v", tc.method, got)
		}
	}
	if logs.Len() == 0 || strings.Contains(logs.String(), "secret") {
		t.Errorf("unsafe diagnostic %q", logs.String())
	}
}

func TestNativeCallerAndDocumentIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		if err := r.Bind(pluginService{}); err != nil {
			t.Fatal(err)
		}
		main := attach(t, r, Caller{WindowID: 1, Label: "main", Epoch: 1})
		tray := attach(t, r, Caller{WindowID: 2, Label: "tray", Epoch: 1})
		msg := call("1", MethodPluginAsset, `{"key":"notes","label":"main"}`)
		main.receive(t, r, msg)
		main.receive(t, r, Envelope{Kind: KindReady})
		main.receive(t, r, Envelope{Kind: KindReady, Document: "forged"})
		stale := msg
		stale.Document = "forged"
		main.receive(t, r, stale)
		synctest.Wait()
		if len(main.out) != 0 {
			t.Fatal("unready or stale call dispatched")
		}
		tray.receive(t, r, Envelope{Kind: KindReady})
		tray.receive(t, r, msg)
		main.receive(t, r, msg)
		if got := tray.next(t); got.Code != ErrCodeUnauthorized {
			t.Fatalf("forged label: %+v", got)
		}
		if got := main.next(t); got.Kind != KindResult {
			t.Fatalf("main: %+v", got)
		}
	})
}

func TestDuplicateCancellationAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		started := make(chan context.Context, 2)
		handle(t, r, "block", func(ctx context.Context) string { started <- ctx; <-ctx.Done(); return "late" })
		caller := Caller{WindowID: 7, Label: "main", Epoch: 1}
		ep := attach(t, r, caller)
		ep.receive(t, r, Envelope{Kind: KindReady})
		var cancelEndpoint context.CancelFunc
		for i, action := range []string{"cancel", "replace", "detach", "context"} {
			id := fmt.Sprint(i)
			msg := call(id, "block")
			ep.receive(t, r, msg)
			var startedCtx context.Context
			select {
			case startedCtx = <-started:
			case raw := <-ep.out:
				t.Fatalf("unexpected response %s", raw)
			}
			if got, ok := CallerFromContext(startedCtx); !ok || got != ep.caller {
				t.Fatalf("caller = %v", got)
			}
			old := ep
			switch action {
			case "cancel":
				ep.receive(t, r, msg)
				if got := ep.next(t); got.Code != ErrCodeInvalidEnvelope {
					t.Fatalf("duplicate: %+v", got)
				}
				ep.receive(t, r, Envelope{Kind: KindCancel, ID: id})
			case "replace":
				caller.Epoch++
				ep = attach(t, r, caller)
				r.Detach(old.caller)
				r.Attach(old)
				old.receive(t, r, call("stale", "block"))
				ep.receive(t, r, Envelope{Kind: KindReady})
			case "detach":
				r.Detach(ep.caller)
				caller.Epoch++
				ctx, cancel := context.WithCancel(t.Context())
				cancelEndpoint = cancel
				defer cancel()
				ep = &testEndpoint{caller: caller, ctx: ctx, out: make(chan []byte, 1)}
				r.Attach(ep)
				ep.receive(t, r, Envelope{Kind: KindReady})
			case "context":
				// The native owner can also tear down solely by canceling its context.
				cancelEndpoint()
			}
			synctest.Wait()
			if startedCtx.Err() == nil || len(started) > 0 || len(old.out)+len(ep.out) != 0 {
				t.Fatalf("%s did not isolate pending work", action)
			}
		}
	})
}

func TestIncompatibleEnvelopeFields(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		handle(t, r, "check", func() { t.Error("invalid call executed") })
		ep := attach(t, r, Caller{WindowID: 1})
		ep.receive(t, r, Envelope{Kind: KindReady, Method: "check"})
		ep.receive(t, r, call("1", "check"))
		synctest.Wait()
		if len(ep.out) != 0 {
			t.Fatal("accepted mixed ready frame")
		}
		ep.receive(t, r, Envelope{Kind: KindReady})
		msg := call("2", "check")
		msg.Index = new(0)
		ep.receive(t, r, msg)
		if got := ep.next(t); got.Code != ErrCodeInvalidEnvelope {
			t.Fatalf("mixed call frame: %+v", got)
		}
	})
}
