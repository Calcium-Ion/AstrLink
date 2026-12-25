package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

func eventSize(t *testing.T, name string, value any) int {
	t.Helper()
	payload, err := encode(value)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := encode(Envelope{Version: ProtocolVersion, Kind: KindEvent, Document: "d", Name: name, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

func TestEventRoutingAndOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter()
		main := attach(t, r, Caller{WindowID: 1, Epoch: 1, Label: "main"})
		inspector := attach(t, r, Caller{WindowID: 2, Epoch: 2, Label: "inspector-1"})
		for i := range 3 {
			for _, event := range []string{EventWindowFocus, EventWindowResized} {
				if err := r.Emit(inspector.caller, event, i); err != nil {
					t.Fatal(err)
				}
			}
		}
		for i, event := range []string{"app-update-status", "tray:navigate", "plugin-approval-finished", "app-update-status"} {
			if err := r.EmitLabel("main", event, i); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Broadcast("theme-preference-changed", "dark"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(main.out)+len(inspector.out) != 0 {
			t.Fatal("events sent before ready")
		}
		main.receive(t, r, Envelope{Kind: KindReady})
		inspector.receive(t, r, Envelope{Kind: KindReady, Document: "inspector"})
		for i, want := range []string{"app-update-status", "tray:navigate", "plugin-approval-finished", "app-update-status"} {
			if got := main.next(t); got.Kind != KindEvent || got.Document != "d" || got.Name != want || string(got.Payload) != fmt.Sprint(i) {
				t.Fatalf("event %d: %+v", i, got)
			}
		}
		for _, event := range []string{EventWindowFocus, EventWindowResized} {
			if got := inspector.next(t); got.Name != event || got.Document != "inspector" || string(got.Payload) != "2" {
				t.Fatalf("coalescing: %+v", got)
			}
		}
		for _, ep := range []*testEndpoint{main, inspector} {
			if got := ep.next(t); got.Name != "theme-preference-changed" || string(got.Payload) != `"dark"` {
				t.Fatalf("broadcast: %+v", got)
			}
		}
	})
}

func TestEarlyEventCharges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96)).(*router)
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		for _, n := range []int{500, 250} {
			if err := r.Emit(ep.caller, EventWindowResized, strings.Repeat("x", n)); err != nil {
				t.Fatal(err)
			}
		}
		if p.transfers.bytes < 250 || len(p.events) != 1 {
			t.Fatal("early snapshot uncharged or duplicated")
		}
		ep.receive(t, r, Envelope{Kind: KindReady, Document: "escaped\"\u2028"})
		first := ep.next(t)
		synctest.Wait()
		if first.Kind != KindChunk || p.transfers.bytes != first.Size {
			t.Fatalf("pinned document: charged %d, sent %d", p.transfers.bytes, first.Size)
		}
		r.Detach(ep.caller)
		assertIdle(t, p)
		other := attach(t, r, Caller{WindowID: 2})
		p = r.current(other.caller)
		if err := r.Emit(other.caller, EventWindowFocus, false); err != nil {
			t.Fatal(err)
		}
		r.Detach(other.caller)
		assertIdle(t, p)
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
		names := []string{"plugin-approval-finished", "tray:navigate", "app-update-status", "tray:navigate"}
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

func TestQueuedEventBudget(t *testing.T) {
	for _, action := range []string{"complete", "detach"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(1024)).(*router)
				handle(t, r, "read", func() bool { return true })
				ep := attach(t, r, Caller{WindowID: 1, Label: "main"})
				p := r.current(ep.caller)
				q := &p.transfers
				ep.receive(t, r, Envelope{Kind: KindReady})
				names := []string{"plugin-approval-finished", "tray:navigate", "app-update-status"}
				values := []string{strings.Repeat("a", 300), strings.Repeat("b", 350), strings.Repeat("c", 400)}
				total := 0
				for i, name := range names {
					total += eventSize(t, name, values[i])
				}
				q.budget = total
				if err := r.Emit(ep.caller, names[0], values[0]); err != nil {
					t.Fatal(err)
				}
				first := ep.next(t)
				// The graph must be able to enqueue and to observe overflow
				// synchronously while the first event waits for its ack.
				if err := r.Broadcast(names[1], values[1]); err != nil {
					t.Fatal(err)
				}
				if err := r.EmitLabel("main", names[2], values[2]); err != nil {
					t.Fatal(err)
				}
				if err := r.Broadcast("overflow", true); !errors.Is(err, errBusy) {
					t.Fatalf("accepted event beyond byte limit: %v", err)
				}
				ep.receive(t, r, call("reply", "read"))
				synctest.Wait()
				if q.bytes != total || q.active != 1 || len(q.waiting) != 1 || len(p.events) != 2 || len(ep.out) != 0 {
					t.Fatalf("expected %d retained bytes, got %d, %d queued events", total, q.bytes, len(p.events))
				}
				if action == "detach" {
					r.Detach(ep.caller)
					assertIdle(t, p)
					return
				}
				// The blocked reply needs bytes held by the queued events.
				// Their prepaid transfers must still make progress in order.
				for i, name := range names {
					if i != 0 {
						first = ep.next(t)
					}
					synctest.Wait()
					if first.Size != eventSize(t, name, values[i]) || q.bytes != total || len(ep.out) != 0 {
						t.Fatalf("event %d: retained %d, want %d", i, q.bytes, total)
					}
					msg := finishTransfer(t, r, ep, first)
					if msg.Name != name || string(msg.Payload) != fmt.Sprintf("%q", values[i]) {
						t.Fatalf("event %d out of order: %s", i, msg.Name)
					}
					total -= first.Size
				}
				if got := ep.next(t); got.ID != "reply" || got.Kind != KindResult {
					t.Fatal("reply blocked after final event")
				}
				assertIdle(t, p)
			})
		})
	}
}

func TestSnapshotsUnderPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96)).(*router)
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		q := &p.transfers
		ep.receive(t, r, Envelope{Kind: KindReady})
		base := outgoingBudget - snapshotHeadroom
		var slots []*reservation
		for range maxTransfers {
			slots = append(slots, q.reserve(base/maxTransfers))
		}
		if err := r.Emit(ep.caller, "ordered", true); !errors.Is(err, errBusy) {
			t.Fatalf("used protected snapshot space: %v", err)
		}
		for _, n := range []int{300, 500, 200} {
			total := base
			for _, name := range snapshotEvents {
				value := strings.Repeat("a", n)
				if err := r.Broadcast(name, value); err != nil {
					t.Fatal(err)
				}
				total += eventSize(t, name, value)
			}
			synctest.Wait()
			if q.bytes != total || q.bytes > q.budget || len(p.events) != len(snapshotEvents) || len(ep.out) != 0 {
				t.Fatalf("replacement retained %d bytes in %d events, want %d", q.bytes, len(p.events), total)
			}
		}
		for _, s := range slots {
			s.release()
		}
		for _, name := range snapshotEvents {
			got := finishTransfer(t, r, ep, ep.next(t))
			if got.Name != name || string(got.Payload) != `"`+strings.Repeat("a", 200)+`"` {
				t.Fatalf("missed latest %s", name)
			}
		}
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
