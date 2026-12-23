package bridge

import (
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
