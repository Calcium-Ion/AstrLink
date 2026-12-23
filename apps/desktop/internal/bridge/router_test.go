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

type observingEndpoint struct {
	*testEndpoint
	ready func(string)
}

func (ep observingEndpoint) OnReady(document string) { ep.ready(document) }

func TestStrictReadyObserver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		caller := Caller{WindowID: 1}
		var documents []string
		ep := observingEndpoint{
			testEndpoint: &testEndpoint{caller: caller, ctx: t.Context(), out: make(chan []byte, 1)},
			ready: func(document string) {
				documents = append(documents, document)
				// The native observer may immediately emit initial window state.
				if err := r.Emit(caller, EventWindowFocus, true); err != nil {
					t.Fatal(err)
				}
			},
		}
		r.Attach(ep)
		defer r.Detach(caller)
		for _, raw := range []string{
			`{"v":1,"kind":"ready","document":"d","extra":true}`,
			`{"v":1,"kind":"ready","document":"d","id":"request"}`,
			`{"v":1,"kind":"ready","document":"` + strings.Repeat("x", 129) + `"}`,
			`{"v":2,"kind":"ready","document":"d"}`,
			`{"v":1,"kind":"ready","document":""}`,
			`{"v":1,"kind":"ready","document":"d","method":"window.control"}`,
			`{"v":1,"kind":"ready","document":"d","args":[]}`,
			`{"v":1,"kind":"ready","document":"d","document":"d"}`,
			`{"v":1,"kind":"ready","document":"d"`,
		} {
			r.Receive(ep, raw)
			if len(documents) != 0 {
				t.Fatalf("observed invalid handshake %s", raw)
			}
		}
		doc := strings.Repeat("x", 128)
		for _, name := range []string{doc, doc, "replacement"} {
			r.Receive(ep, `{"v":1,"kind":"ready","document":"`+name+`"}`)
		}
		if len(documents) != 1 || documents[0] != doc {
			t.Fatalf("observed documents %q", documents)
		}
		if msg := ep.next(t); msg.Name != EventWindowFocus || msg.Document != doc {
			t.Fatalf("observer ran before pinning: %+v", msg)
		}
	})
}

type Records struct{ started chan int }

func (s Records) GetRequestAuditContent(n int) json.RawMessage {
	s.started <- n
	return json.RawMessage(`"` + strings.Repeat("a", n) + `"`)
}

func (s Records) GetRequestRecord(n int) json.RawMessage {
	s.started <- n
	return json.RawMessage(strings.Repeat("!", n))
}

func TestOrdinaryReadWaitsBeforeInvocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithMaxEnvelopeBytes(1024), WithInlineLimitBytes(128)).(*router)
		started := make(chan int, 1)
		if err := r.Bind(Records{started}); err != nil {
			t.Fatal(err)
		}
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		ep.receive(t, r, Envelope{Kind: KindReady})
		blocker := p.transfers.reserve(outgoingBudget - snapshotHeadroom)
		// Even the handler producing the invalid JSON must wait. Its
		// eventual encoding failure must return the entire reservation.
		ep.receive(t, r, call("record", "Records.GetRequestRecord", "512"))
		synctest.Wait()
		if len(started) != 0 || len(p.transfers.waiting) != 1 || len(ep.out) != 0 {
			t.Fatal("ordinary handler bypassed admission")
		}
		blocker.release()
		if msg := ep.next(t); msg.Code != ErrCodeInternal || msg.ID != "record" {
			t.Fatal("missing encoding failure after grant")
		}
		assertIdle(t, p)
	})
}

type ordinaryReads struct{ started chan int }

type recordData struct {
	Text string
}

func (s ordinaryReads) Raw(n int) json.RawMessage {
	s.started <- n
	return json.RawMessage(`[{"Text":"` + strings.Repeat("r", n) + `"}]`)
}

func (s ordinaryReads) Typed(n int) []recordData {
	s.started <- n
	return []recordData{{Text: strings.Repeat("t", n)}}
}

func TestOrdinaryReadsUnderPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Scale down the envelope and page together. Two replies fit, but
		// a third reservation cannot fit even though two slots are free.
		const count = 50
		r := NewRouter(WithMaxEnvelopeBytes(1024), WithInlineLimitBytes(128), WithChunkRawBytes(96)).(*router)
		started := make(chan int, count+1)
		if err := r.Bind(Records{started}, ordinaryReads{started}); err != nil {
			t.Fatal(err)
		}
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		q := &p.transfers
		q.budget = 1536
		ep.receive(t, r, Envelope{Kind: KindReady})
		ep.receive(t, r, call("audit", "Records.GetRequestAuditContent", "400"))
		audit := ep.next(t)
		for i := range count {
			method := []string{"ordinaryReads.Raw", "ordinaryReads.Typed"}[i%2]
			ep.receive(t, r, call(fmt.Sprint(i), method, "512"))
		}
		first := ep.next(t)
		synctest.Wait()
		if len(started) != 2 || q.active != 2 || len(q.waiting) != count-1 ||
			q.bytes != audit.Size+first.Size || q.bytes > q.budget || len(ep.out) != 0 {
			t.Fatalf("withheld ack: %d handlers, %d active, %d waiting, %d bytes", len(started), q.active, len(q.waiting), q.bytes)
		}
		finishTransfer(t, r, ep, audit)
		for i := range count {
			if i > 0 {
				first = ep.next(t)
			}
			synctest.Wait()
			if first.ID != fmt.Sprint(i) || q.bytes != first.Size || q.bytes > q.budget ||
				len(started) != i+2 || len(q.waiting) != count-i-1 {
				t.Fatalf("reply %d: got %s, %d handlers, %d waiting, %d bytes", i, first.ID, len(started), len(q.waiting), q.bytes)
			}
			got := finishTransfer(t, r, ep, first)
			var records []recordData
			want := []string{"r", "t"}[i%2]
			if got.Kind != KindResult || json.Unmarshal(got.Value, &records) != nil ||
				len(records) != 1 || records[0].Text != strings.Repeat(want, 512) {
				t.Fatalf("corrupt reply %d", i)
			}
		}
		assertIdle(t, p)
	})
}

func TestLargeReadsReserveBeforeDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithMaxEnvelopeBytes(1024), WithInlineLimitBytes(128), WithChunkRawBytes(96)).(*router)
		started := make(chan int, 5)
		if err := r.Bind(Records{started}); err != nil {
			t.Fatal(err)
		}
		handle(t, r, MethodWindowControl, func() bool { return true })
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		p.transfers.budget = 1536
		ep.receive(t, r, Envelope{Kind: KindReady})
		ep.receive(t, r, call("0", "Records.GetRequestAuditContent", "400"))
		first := ep.next(t)
		for i, size := range []int{750, 800, 850} {
			ep.receive(t, r, call(fmt.Sprint(i+1), "Records.GetRequestAuditContent", fmt.Sprint(size)))
		}
		second := ep.next(t)
		synctest.Wait()
		if len(started) != 2 || <-started != 400 || <-started != 750 || len(ep.out) != 0 ||
			p.transfers.bytes != first.Size+second.Size || p.transfers.active != 2 {
			t.Fatal("reads did not reserve before fetching and shrink to encoded size")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "2"})
		synctest.Wait()
		if len(p.transfers.waiting) != 1 || p.active["2"] != nil || len(started) != 0 {
			t.Fatal("cancel did not remove the queued call while both replies were stalled")
		}
		ep.receive(t, r, call("control", MethodWindowControl))
		if msg := ep.next(t); msg.ID != "control" || msg.Kind != KindResult {
			t.Fatal("window control blocked by transfer queue")
		}
		if got := finishTransfer(t, r, ep, first); got.ID != "0" || len(got.Value) != 402 {
			t.Fatal("bad first audit reply")
		}
		synctest.Wait()
		if len(started) != 0 || len(ep.out) != 0 || p.transfers.bytes != second.Size || len(p.transfers.waiting) != 1 {
			t.Fatal("started a canceled read or exceeded remaining budget")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: second.ID})
		next := ep.next(t)
		if next.ID != "3" || len(started) != 1 || <-started != 850 {
			t.Fatal("cancel did not unblock next live read")
		}
		finishTransfer(t, r, ep, next)
		assertIdle(t, p)
	})
}

func TestOutgoingQueueTeardown(t *testing.T) {
	for _, action := range []string{"detach", "reload", "endpoint cancellation"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(512)).(*router)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ep := &testEndpoint{caller: Caller{WindowID: 1, Epoch: 1}, ctx: ctx, out: make(chan []byte, 8)}
				r.Attach(ep)
				p := r.current(ep.caller)
				started := make(chan struct{}, maxTransfers+2)
				handle(t, r, "large", func() string { started <- struct{}{}; return strings.Repeat("a", 400) })
				ep.receive(t, r, Envelope{Kind: KindReady})
				for i := range maxTransfers + 2 {
					ep.receive(t, r, call(fmt.Sprint(i), "large"))
					if i < maxTransfers {
						if first := ep.next(t); first.Kind != KindChunk || first.ID != fmt.Sprint(i) {
							t.Fatal("missing initial transfer")
						}
					}
				}
				if err := r.Emit(ep.caller, "app-update-status", strings.Repeat("x", 250)); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(p.transfers.waiting) != 3 || len(started) != maxTransfers {
					t.Fatal("expected two queued calls and one pending event")
				}
				switch action {
				case "detach":
					r.Detach(ep.caller)
				case "reload":
					next := attach(t, r, Caller{WindowID: 1, Epoch: 2})
					next.receive(t, r, Envelope{Kind: KindReady, Document: "new"})
					synctest.Wait()
					if len(next.out) != 0 {
						t.Fatal("old transfer crossed reload")
					}
				case "endpoint cancellation":
					cancel()
				}
				assertIdle(t, p)
				if len(ep.out) != 0 || len(started) != maxTransfers {
					t.Fatal("teardown dispatched stale calls or frames")
				}
			})
		})
	}
}
