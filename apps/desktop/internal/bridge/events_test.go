package bridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

func TestEventRoutingAndOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		main := attach(t, r, Caller{WindowID: 1, Epoch: 1, Label: "main"})
		toy := attach(t, r, Caller{WindowID: 2, Epoch: 2, Label: "toy-1"})
		for i := range 3 {
			for _, event := range []string{"toys:pointer", "toys:frames", EventWindowResized} {
				if err := r.Emit(toy.caller, event, i); err != nil {
					t.Fatal(err)
				}
			}
		}
		for i, event := range []string{"app-update-status", "tray:navigate", "plugin-approval-changed", "app-update-status"} {
			if err := r.EmitLabel("main", event, i); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Broadcast("theme-preference-changed", "dark"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(main.out)+len(toy.out) != 0 {
			t.Fatal("events sent before ready")
		}
		main.receive(t, r, Envelope{Kind: KindReady})
		toy.receive(t, r, Envelope{Kind: KindReady, Document: "toy"})
		for i, want := range []string{"app-update-status", "tray:navigate", "plugin-approval-changed", "app-update-status"} {
			if got := main.next(t); got.Kind != KindEvent || got.Document != "d" || got.Name != want || string(got.Payload) != fmt.Sprint(i) {
				t.Fatalf("event %d: %+v", i, got)
			}
		}
		for _, event := range []string{"toys:pointer", "toys:frames", EventWindowResized} {
			if got := toy.next(t); got.Name != event || got.Document != "toy" || string(got.Payload) != "2" {
				t.Fatalf("coalescing: %+v", got)
			}
		}
		for _, ep := range []*testEndpoint{main, toy} {
			if got := ep.next(t); got.Name != "theme-preference-changed" || string(got.Payload) != `"dark"` {
				t.Fatalf("broadcast: %+v", got)
			}
		}
	})
}

func TestLargeEventsWaitInOrderBehindReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(1024),
			WithErrorLogger(t.Errorf)).(*router)
		handle(t, r, "large", func() string { return strings.Repeat("a", 320) })
		ep := attach(t, r, Caller{WindowID: 1})
		ep.receive(t, r, Envelope{Kind: KindReady})
		for i := range maxTransfers {
			ep.receive(t, r, call(fmt.Sprint(i), "large"))
			if first := ep.next(t); first.Kind != KindChunk || *first.Index != 0 {
				t.Fatal("failed to occupy all transfers")
			}
		}
		names := []string{"plugin-approval-changed", "tray:navigate", "app-update-status", "tray:navigate"}
		values := []string{strings.Repeat("a", 250), "overview", strings.Repeat("b", 420), strings.Repeat("c", 350)}
		for i, name := range names {
			if err := r.Emit(ep.caller, name, values[i]); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if len(ep.out) != 0 {
			t.Fatal("event overtook the first blocked event")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "0"})
		for i, name := range names {
			msg := ep.next(t)
			if len(values[i]) > 128 {
				synctest.Wait()
				if len(ep.out) != 0 {
					t.Fatal("next event arrived before final acknowledgement")
				}
				msg = finishTransfer(t, r, ep, msg)
			}
			var value string
			if msg.Kind != KindEvent || msg.Name != name || json.Unmarshal(msg.Payload, &value) != nil || value != values[i] {
				t.Fatalf("event %d missing or out of order: %s %s", i, msg.Kind, msg.Name)
			}
		}
		for i := 1; i < maxTransfers; i++ {
			ep.receive(t, r, Envelope{Kind: KindCancel, ID: fmt.Sprint(i)})
		}
		assertIdle(t, r.current(ep.caller))
	})
}

func TestEventFitsBesideLargeReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(1024)).(*router)
		handle(t, r, "large", func() string { return strings.Repeat("x", 720) })
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		p.transfers.budget = 1200
		ep.receive(t, r, Envelope{Kind: KindReady})
		ep.receive(t, r, call("1", "large"))
		reply := ep.next(t)
		// Both the event name and payload require JSON escaping.
		name, value := "update\"status", strings.Repeat("\u2028", 40)
		if err := r.Emit(ep.caller, name, value); err != nil {
			t.Fatal(err)
		}
		event := ep.next(t)
		synctest.Wait()
		if p.transfers.active != 2 || p.transfers.bytes != reply.Size+event.Size || p.transfers.bytes > p.transfers.budget {
			t.Fatalf("incorrect charge for two simultaneous transfers: %d", p.transfers.bytes)
		}
		got := finishTransfer(t, r, ep, event)
		var payload string
		if got.Name != name || json.Unmarshal(got.Payload, &payload) != nil || payload != value {
			t.Fatal("incorrect event envelope")
		}
		finishTransfer(t, r, ep, reply)
		assertIdle(t, p)
	})
}

func TestEventsDoNotCrossReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96))
		ep := attach(t, r, Caller{WindowID: 1, Epoch: 1})
		ep.receive(t, r, Envelope{Kind: KindReady})
		if err := r.Emit(ep.caller, "large", strings.Repeat("x", 350)); err != nil {
			t.Fatal(err)
		}
		first := ep.next(t)
		if first.Kind != KindChunk {
			t.Fatal("expected chunked event")
		}
		if err := r.Emit(ep.caller, "old", 0); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(ep.out) != 0 {
			t.Fatal("event overtook a pending transfer")
		}
		next := attach(t, r, Caller{WindowID: 1, Epoch: 2})
		if err := r.Emit(ep.caller, "stale", nil); err == nil {
			t.Fatal("stale event accepted")
		}
		ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: first.ID, Index: first.Index})
		next.receive(t, r, Envelope{Kind: KindReady, Document: "new"})
		if err := r.Emit(next.caller, EventWindowFocus, false); err != nil {
			t.Fatal(err)
		}
		if got := next.next(t); got.Document != "new" || got.Name != EventWindowFocus || string(got.Payload) != "false" {
			t.Fatalf("new page: %+v", got)
		}
		synctest.Wait()
		if len(ep.out)+len(next.out) != 0 {
			t.Fatal("delivered stale events")
		}
	})
}
