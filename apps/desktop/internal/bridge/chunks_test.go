package bridge

import (
	"bytes"
	"encoding/base64"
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
		for i := range maxTransfers {
			ep.receive(t, r, call(fmt.Sprint(i), "large"))
			if first := ep.next(t); first.Kind != KindChunk || *first.Index != 0 {
				t.Fatal("missing first chunk")
			}
		}
		ep.receive(t, r, call("extra", "large"))
		if ep.next(t).Kind != KindError {
			t.Fatal("outgoing limit ignored")
		}
		ep.receive(t, r, Envelope{Kind: KindChunkAck, ID: "1", Index: new(1)})
		ep.receive(t, r, Envelope{Kind: KindCancel, ID: "0"})
		synctest.Wait()
		if len(ep.out) != 0 {
			t.Fatal("advanced without a valid ack")
		}
		ep.receive(t, r, call("after", "large"))
		if ep.next(t).Kind != KindChunk {
			t.Fatal("cancellation did not release sender")
		}
		waitForExpiry()
	})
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
