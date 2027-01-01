package connect

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestWireVectors(t *testing.T) {
	for _, tc := range []struct {
		method     Method
		body, wire string
	}{
		{StatusGet, "{}", "0000002d7b2276657273696f6e223a312c226d6574686f64223a227374617475732e676574222c22626f6479223a7b7d7d"},
		{SyncPush, `{"sync_revision":23}`, "0000003e7b2276657273696f6e223a312c226d6574686f64223a2273796e632e70757368222c22626f6479223a7b2273796e635f7265766973696f6e223a32337d7d"},
	} {
		var b bytes.Buffer
		if err := WriteMessage(&b, Message{ProtocolVersion, tc.method, json.RawMessage(tc.body)}); err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(b.Bytes()) != tc.wire {
			t.Fatal("wire encoding changed", tc.method)
		}
		msg, err := ReadMessage(&b)
		if err != nil || msg.Version != 1 || msg.Method != tc.method || string(msg.Body) != tc.body || b.Len() != 0 {
			t.Fatal("round trip", err)
		}
	}
}

func TestFrameLimits(t *testing.T) {
	for _, limit := range []int{MaxControlFrame, MaxSyncFrame} {
		var b bytes.Buffer
		if err := WriteFrame(&b, limit, make([]byte, limit)); err != nil {
			t.Fatal(err)
		}
		if p, err := ReadFrame(&b, limit); len(p) != limit || err != nil {
			t.Fatal(err)
		}
		for _, n := range []uint32{0, uint32(limit) + 1, ^uint32(0)} {
			if _, err := ReadFrame(bytes.NewReader(binary.BigEndian.AppendUint32(nil, n)), limit); err != InvalidFrame {
				t.Fatal(n, err)
			}
		}
		if err := WriteFrame(&b, limit, make([]byte, limit+1)); err != InvalidFrame {
			t.Fatal(err)
		}
	}
	if _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 2, 0}), MaxControlFrame); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
	for _, m := range []Method{SyncHead, SyncPush, SyncPull, GroupRekey, GroupManifestSync, StatusGet, InputRequest, InputAnswer, InputCancel} {
		body := json.RawMessage(`{"data":"` + strings.Repeat("x", MaxControlFrame) + `"}`)
		err := WriteMessage(io.Discard, Message{1, m, body})
		if (err == nil) != (m == SyncPush || m == SyncPull || m == GroupRekey || m == GroupManifestSync) {
			t.Fatal(m, err)
		}
	}
}

func TestStrictDecoder(t *testing.T) {
	for _, s := range []string{
		`{"method":"status.get","extra":1}`, `{"method":"a","Method":"b"}`,
		`{"body":{"nested":[{"a":1,"\u0061":2}]}}`, `{"body":{"a":1,"a":2}}`,
		`{"body":` + strings.Repeat("[", MaxJSONDepth) + strings.Repeat("]", MaxJSONDepth) + "}",
		`{}` + "\xff", `{}{}`, `{}#`, `null`, `[]`, `{"body":`, `{"method":3}`,
	} {
		if err := DecodeStrict([]byte(s), &Message{}); err != InvalidFrame {
			t.Fatal("accepted invalid JSON", s)
		}
	}
	if err := DecodeStrict([]byte(`{"body":[{"a":1},{"a":2}]}`), &Message{}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`{"version":2,"method":"status.get","body":{}}`, `{"version":1,"method":"control.run","body":{}}`, `{"version":1,"method":"status.get"}`} {
		var b bytes.Buffer
		if err := WriteFrame(&b, MaxControlFrame, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadMessage(&b); err == nil {
			t.Fatal(s)
		}
	}
}

func TestRolesAndScope(t *testing.T) {
	for _, role := range []Role{Primary, Follower, Restricted, "unknown"} {
		for _, m := range []Method{SessionHello, StatusGet, GroupManifestSync, SyncHead, SyncPull, GroupLeave} {
			if m.Allowed(role) != role.Valid() {
				t.Fatal(m, role)
			}
		}
		for _, m := range []Method{GroupRekey, SyncPush, UpdatePlan, UpdateStart, UpdateStatus, UpdateCancel} {
			if m.Allowed(role) != (role == Primary) {
				t.Fatal(m, role)
			}
		}
	}
	for i := 0; i < 32; i++ {
		s := SyncScope{i&1 != 0, i&2 != 0, i&4 != 0, i&8 != 0, i&16 != 0}
		if (s.Validate() != nil) != (i&1 == 0 && i&10 != 0) {
			t.Fatal(i)
		}
	}
}

type partialFrame struct{ body []byte }

func (r *partialFrame) Read(p []byte) (int, error) {
	if len(p) == 4 {
		binary.BigEndian.PutUint32(p, 16)
		return 4, nil
	}
	r.body = p
	return copy(p, "secret"), io.ErrUnexpectedEOF
}

func TestInputErrorBuffersCleared(t *testing.T) {
	reader := new(partialFrame)
	if _, err := ReadFrame(reader, MaxControlFrame); err != io.ErrUnexpectedEOF || !bytes.Equal(reader.body, make([]byte, 16)) {
		t.Fatal("retained partial frame")
	}
	var a InputAnswerBody
	data := []byte(`{"manual":{"secret":"YWJj","values":["YWJj"],"unknown":true}}`)
	if DecodeStrict(data, &a) != InvalidFrame || a.Manual == nil || !bytes.Equal(a.Manual.Secret, make([]byte, 3)) ||
		!bytes.Equal(a.Manual.Values[0], make([]byte, 3)) {
		t.Fatal("retained partial manual answer")
	}
}
