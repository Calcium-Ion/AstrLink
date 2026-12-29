package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

func frame(id string, raw []byte, step, i int) Envelope {
	part := raw[i*step : min(len(raw), (i+1)*step)]
	return Envelope{Kind: KindChunk, ID: id, Size: len(raw), Index: &i, Count: (len(raw) + step - 1) / step, Data: base64.StdEncoding.EncodeToString(part)}
}

func TestLargeRoundTrips(t *testing.T) {
	for _, mib := range []int{8, 64, 96} {
		t.Run(fmt.Sprintf("%dMiB", mib), func(t *testing.T) {
			r := NewRouter()
			handle(t, r, "echo", func(s string) string { return s })
			ep := attach(t, r, Caller{WindowID: 1})
			ep.receive(t, r, Envelope{Kind: KindReady})
			// Split a multi-byte code point across a chunk boundary.
			const header = `{"v":1,"kind":"call","document":"d","id":"1","method":"echo","args":["`
			n := mib << 20
			raw := make([]byte, 0, n+len(header)+3)
			raw = append(raw, header...)
			raw = append(raw, bytes.Repeat([]byte("x"), n)...)
			copy(raw[ChunkRawBytes-1:], "🚀")
			raw = append(raw, `"]}`...)
			for i := 0; i*ChunkRawBytes < len(raw); i++ {
				ep.receive(t, r, frame("1", raw, ChunkRawBytes, i))
				if ack := ep.next(t); ack.Kind != KindChunkAck || ack.ID != "1" || ack.Index == nil || *ack.Index != i {
					t.Fatalf("chunk %d: missing acknowledgement", i)
				}
			}
			// Check every returned byte without assembling a second giant string.
			const result = `{"v":1,"kind":"result","document":"d","id":"1","value":"`
			want := raw[len(header)-len(result) : len(raw)-1]
			copy(want, result)
			copy(want[len(want)-2:], `"}`)
			for i := 0; i*ChunkRawBytes < len(want); i++ {
				got := ep.next(t)
				if got.Kind != KindChunk || got.ID != "1" || got.Size != len(want) || got.Index == nil || *got.Index != i || got.Count != (len(want)+ChunkRawBytes-1)/ChunkRawBytes {
					t.Fatalf("bad result frame %d: kind %q, code %q, size %d", i, got.Kind, got.Code, got.Size)
				}
				part, err := base64.StdEncoding.DecodeString(got.Data)
				if err != nil || !bytes.Equal(part, want[i*ChunkRawBytes:min(len(want), (i+1)*ChunkRawBytes)]) {
					t.Fatalf("bad result data at %d", i)
				}
				ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: got.ID, Index: &i})
			}
		})
	}
}

func TestMaximumTypedReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter().(*router)
		if err := r.Bind(ordinaryReads{make(chan int, 1)}); err != nil {
			t.Fatal(err)
		}
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		ep.receive(t, r, Envelope{Kind: KindReady})
		const empty = `{"v":1,"kind":"result","document":"d","id":"1","value":[{"Text":""}]}`
		ep.receive(t, r, call("1", "ordinaryReads.Typed", fmt.Sprint(MaxEnvelopeBytes-len(empty))))
		const count = (MaxEnvelopeBytes + ChunkRawBytes - 1) / ChunkRawBytes
		for i := range count {
			part := ep.next(t)
			if part.Kind != KindChunk || part.ID != "1" || part.Index == nil || *part.Index != i ||
				part.Count != count || part.Size != MaxEnvelopeBytes {
				t.Fatalf("chunk %d: %s, size %d, code %s", i, part.Kind, part.Size, part.Code)
			}
			if i == 0 {
				synctest.Wait()
				if p.transfers.bytes != MaxEnvelopeBytes {
					t.Fatalf("charged %d bytes for a maximum reply", p.transfers.bytes)
				}
			}
			ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: part.ID, Index: part.Index})
		}
		assertIdle(t, p)
	})
}

func TestBoundedTransfers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(512))
		handle(t, r, "large", func() string { return strings.Repeat("a", 300) })
		handle(t, r, "huge", func() string { return strings.Repeat("a", 512) })
		ep := attach(t, r, Caller{WindowID: 1})
		ep.receive(t, r, Envelope{Kind: KindReady})
		raw := bytes.Repeat([]byte("x"), 200)
		for i := range maxTransfers {
			ep.receive(t, r, frame(fmt.Sprint(i), raw, 96, 0))
			if ep.next(t).Kind != KindChunkAck {
				t.Fatal("missing ack")
			}
		}
		ep.receive(t, r, frame("overflow", raw, 96, 0))
		if ep.next(t).Kind != KindError {
			t.Fatal("too many incomplete requests")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "0"})
		ep.receive(t, r, frame("reused", raw, 96, 0))
		if ep.next(t).Kind != KindChunkAck {
			t.Fatal("canceled transfer still active")
		}
		// Waiting for delivery lets synctest advance directly to expiry.
		waitForExpiry := func() {
			t.Helper()
			for range maxTransfers {
				msg, err := decode(<-ep.out)
				if err != nil || msg.Code != ErrCodeCanceled {
					t.Fatal("missing transfer timeout")
				}
			}
		}
		waitForExpiry()
		for _, msg := range []Envelope{frame("1", raw, 96, 1), {Kind: KindChunk, ID: "1", Index: new(0), Size: 200, Count: 3, Data: "!!!"}, frame("1", raw, 32, 0)} {
			ep.receive(t, r, msg)
			if ep.next(t).Code != ErrCodeInvalidEnvelope {
				t.Fatal("malformed frame accepted")
			}
		}
		for _, msg := range []Envelope{frame("1", make([]byte, 513), 96, 0), call("2", "huge")} {
			ep.receive(t, r, msg)
			if ep.next(t).Code != ErrCodeTooLarge {
				t.Fatal("accepted oversized envelope")
			}
		}
		// The oversized reply can arrive before the worker releases request ID 2.
		assertIdle(t, r.(*router).current(ep.caller))
		for i := range maxTransfers {
			ep.receive(t, r, call(fmt.Sprint(i), "large"))
			if first := ep.next(t); first.Kind != KindChunk || *first.Index != 0 {
				t.Fatal("missing first chunk")
			}
		}
		ep.receive(t, r, call("extra", "large"))
		ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: "1", Index: new(1)})
		synctest.Wait()
		if len(ep.out) != 0 {
			t.Fatal("exceeded the transfer limit or advanced without a valid ack")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "0"})
		if next := ep.next(t); next.Kind != KindChunk || next.ID != "extra" || *next.Index != 0 {
			t.Fatal("cancellation did not admit the waiting sender")
		}
		waitForExpiry()
		assertIdle(t, r.(*router).current(ep.caller))
	})
}

func TestControlsBypassFullBudgetAndRequestTable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const limit = 1024
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(limit)).(*router)
		header, err := encode(Envelope{Version: ProtocolVersion, Document: "d", ID: "full", Kind: KindResult, Value: json.RawMessage(`""`)})
		if err != nil {
			t.Fatal(err)
		}
		handle(t, r, "large", func() string { return strings.Repeat("a", limit-len(header)) })
		handle(t, r, "void", func() { t.Error("waiting command ran") })
		for _, name := range []string{MethodWindowControl, MethodWindowDragRegions} {
			handle(t, r, name, func() bool { return true })
		}
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		q := &p.transfers
		q.budget = limit
		ep.receive(t, r, Envelope{Kind: KindReady})
		ep.receive(t, r, call("full", "large"))
		first := ep.next(t)
		if first.Kind != KindChunk || first.Size != limit {
			t.Fatalf("maximum envelope: %s, %d bytes", first.Kind, first.Size)
		}
		for i := range 255 {
			ep.receive(t, r, call(fmt.Sprint(i), "void"))
		}
		synctest.Wait()
		if q.bytes != limit || len(q.waiting) != 255 || len(ep.out) != 0 {
			t.Fatalf("not saturated: %d bytes, %d waiting", q.bytes, len(q.waiting))
		}
		for _, name := range []string{MethodWindowControl, MethodWindowDragRegions} {
			ep.receive(t, r, call("window", name))
			synctest.Wait()
			if msg := ep.next(t); msg.ID != "window" || string(msg.Value) != "true" {
				t.Fatalf("%s blocked: %+v", name, msg)
			}
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "0"})
		ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: first.ID, Index: first.Index})
		synctest.Wait()
		if next := ep.next(t); next.ID != first.ID || next.Index == nil || *next.Index != 1 ||
			len(q.waiting) != 254 || p.active["0"] != nil || q.bytes != limit {
			t.Fatal("cancellation or acknowledgement blocked by queue")
		}
		r.Detach(ep.caller)
		assertIdle(t, p)
	})
}

// All writers in these tests run in a synctest bubble. Wait for the worker
// awakened by the last ack (or cancellation) to finish its deferred cleanup.
func assertIdle(t *testing.T, p *page) {
	t.Helper()
	synctest.Wait()
	q := &p.transfers
	if len(p.active) != 0 || len(p.outgoing) != 0 || q.active != 0 || q.bytes != 0 ||
		len(q.waiting) != 0 || q.headroom != snapshotHeadroom || p.draining || len(p.events) != 0 {
		t.Fatalf("page not idle: requests %d, transfers %d/%d, bytes %d, queued %d, headroom %d, draining %v, events %d",
			len(p.active), len(p.outgoing), q.active, q.bytes, len(q.waiting), q.headroom, p.draining, len(p.events))
	}
}

// Other transfers are stalled at their first ack. Complete just this one.
func finishTransfer(t *testing.T, r Router, ep *testEndpoint, first Envelope) Envelope {
	t.Helper()
	var data []byte
	for i, part := 0, first; ; i, part = i+1, ep.next(t) {
		if part.Kind != KindChunk || part.ID != first.ID || part.Index == nil || *part.Index != i ||
			part.Count != first.Count || part.Size != first.Size {
			t.Fatalf("expected chunk %d of %s, got %s for %s", i, first.ID, part.Kind, part.ID)
		}
		chunk, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, chunk...)
		ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: first.ID, Index: part.Index})
		if i+1 == first.Count {
			break
		}
	}
	msg, err := decode(data)
	if err != nil || len(data) != first.Size {
		t.Fatalf("invalid assembled response of %d bytes: %v", len(data), err)
	}
	return msg
}

type largePlugins struct{ started chan string }

func (s largePlugins) PluginAsset(_ context.Context, req PluginAssetRequest) (PluginAssetResponse, error) {
	s.started <- req.Key
	return PluginAssetResponse{Content: strings.Repeat(req.Key, 2<<20)}, nil
}

func TestConcurrentPluginReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter().(*router)
		keys := []string{"a", "b", "c", "d", "e", "f"}
		started := make(chan string, len(keys))
		if err := r.Bind(largePlugins{started}); err != nil {
			t.Fatal(err)
		}
		ep := attach(t, r, Caller{WindowID: 1, Label: "main"})
		ep.receive(t, r, Envelope{Kind: KindReady})
		for _, key := range keys {
			ep.receive(t, r, call(key, MethodPluginAsset, fmt.Sprintf(`{"key":%q,"file":"client.js"}`, key)))
		}
		synctest.Wait()
		if len(started) != maxTransfers || len(ep.out) != maxTransfers {
			t.Fatalf("before acks: %d handlers ran, %d frames sent", len(started), len(ep.out))
		}
		first := make(map[string]Envelope)
		for range maxTransfers {
			part := ep.next(t)
			first[part.ID] = part
		}
		for i, key := range keys {
			reply := finishTransfer(t, r, ep, first[key])
			var asset PluginAssetResponse
			if reply.Kind != KindResult || reply.ID != key || json.Unmarshal(reply.Value, &asset) != nil ||
				asset.Content != strings.Repeat(key, 2<<20) {
				t.Fatalf("missing or corrupted bundle %s: %s %s", key, reply.Kind, reply.Code)
			}
			if next := i + maxTransfers; next < len(keys) {
				part := ep.next(t)
				if part.ID != keys[next] {
					t.Fatalf("admitted %q ahead of %q", part.ID, keys[next])
				}
				first[part.ID] = part
			}
		}
		assertIdle(t, r.current(ep.caller))
	})
}

func TestTransferQueueFairness(t *testing.T) {
	q := transferQueue{budget: 10}
	first := q.reserve(6)
	blocked := q.reserve(7)
	small := q.reserve(3)
	if q.active != 1 || q.bytes != 6 {
		t.Fatal("smaller sender skipped the queue")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if blocked.wait(ctx) != context.Canceled {
		t.Fatal("queued wait ignored cancellation")
	}
	blocked.release()
	if q.active != 2 || q.bytes != 9 {
		t.Fatal("canceling head did not admit the next waiter")
	}
	oversized := q.reserve(12)
	last := q.reserve(1)
	first.release()
	if q.active != 1 || q.bytes != 3 {
		t.Fatal("oversized transfer must wait for idle")
	}
	small.release()
	if q.active != 1 || q.bytes != 12 {
		t.Fatal("oversized transfer should run alone")
	}
	oversized.release()
	if q.active != 1 || q.bytes != 1 {
		t.Fatal("last sender not admitted")
	}
	last.release()
}

func TestCancelWaitersBeforeReleasingSlot(t *testing.T) {
	q := transferQueue{budget: 10}
	running := q.reserveCall("1", 8)
	head := q.reserveCall("2", 7)
	next := q.reserveCall("3", 1)
	live := q.reserveCall("4", 2)

	// Removing the head alone would allow both following calls to run.
	// Simulate the running call unwinding before either queued worker wakes.
	q.cancelWaiters(map[string]struct{}{"1": {}, "2": {}, "3": {}})
	if len(q.waiting) != 0 || q.bytes != 10 || q.active != 2 {
		t.Fatal("batch removal should admit only the unrelated waiter")
	}
	running.release()
	for _, r := range []*reservation{head, next} {
		select {
		case <-r.ready:
			t.Fatalf("canceled waiter %s was granted a slot", r.callID)
		default:
		}
		r.release()
	}
	live.release()
	if q.bytes != 0 || q.active != 0 {
		t.Fatal("canceled waiters corrupted transfer accounting")
	}
}

func TestBatchCancelChunkedTransfers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRouter(WithInlineLimitBytes(128), WithChunkRawBytes(96), WithMaxEnvelopeBytes(512)).(*router)
		handle(t, r, "large", func() string { return strings.Repeat("a", 300) })
		ep := attach(t, r, Caller{WindowID: 1})
		p := r.current(ep.caller)
		ep.receive(t, r, Envelope{Kind: KindReady})
		ep.receive(t, r, frame("in", make([]byte, 200), 96, 0))
		if ep.next(t).Kind != KindChunkAck {
			t.Fatal("missing ack for partial call")
		}
		ep.receive(t, r, call("out", "large"))
		if ep.next(t).Kind != KindChunk {
			t.Fatal("missing first reply chunk")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, Document: "old", IDs: []string{"in", "out"}})
		synctest.Wait()
		if p.incoming != 1 || len(p.outgoing) != 1 {
			t.Fatal("stale page canceled live transfers")
		}
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "in", IDs: []string{"out", "out", "unknown"}})
		assertIdle(t, p)
		if p.incoming != 0 || len(ep.out) != 0 {
			t.Fatal("batch left a partial call or sent a late reply")
		}
	})
}

func TestReplyReservationGrowth(t *testing.T) {
	q := transferQueue{budget: outgoingBudget, headroom: snapshotHeadroom}
	reply := q.reserve(serviceReplyBytes("ordinary"))
	audit := q.reserve(serviceReplyBytes("Records.GetRequestAuditContent"))
	before := q.bytes
	if reply.resize(MaxEnvelopeBytes) || q.bytes != before || q.bytes > q.budget {
		t.Fatal("overcommitted a growing response")
	}
	audit.release()
	if !reply.resize(MaxEnvelopeBytes) || q.bytes != MaxEnvelopeBytes {
		t.Fatal("a single 128 MiB envelope should fit")
	}
	reply.release()
	if q.active != 0 || q.bytes != 0 {
		t.Fatal("leaked a resized reservation")
	}
}

func TestChunkCannotChangeDocumentOrID(t *testing.T) {
	r := NewRouter(WithInlineLimitBytes(64), WithChunkRawBytes(48))
	ep := attach(t, r, Caller{WindowID: 1})
	ep.receive(t, r, Envelope{Kind: KindReady})
	for i, doc := range []string{"other", "d"} {
		id := fmt.Sprint(i)
		raw := []byte(fmt.Sprintf(`{"v":1,"kind":"call","document":"%s","id":"0","method":"test","args":[]}`, doc))
		for j := 0; j*48 < len(raw); j++ {
			ep.receive(t, r, frame(id, raw, 48, j))
			if ep.next(t).Kind != KindChunkAck {
				t.Fatal("missing ack")
			}
		}
		if got := ep.next(t); got.Code != ErrCodeInvalidEnvelope || got.ID != id {
			t.Fatalf("accepted conflicting envelope: %+v", got)
		}
	}
}
