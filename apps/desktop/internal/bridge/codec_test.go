package bridge

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDesktopCodec(t *testing.T) {
	raw, err := encode([]any{time.Millisecond, []int(nil), map[string]string(nil), json.RawMessage(`{"a":[null,{},[]]}`), (*string)(nil), "笔记 🚀\u2028\u2029<>"})
	if err != nil || string(raw) != `[1000000,[],{},{"a":[null,{},[]]},null,"笔记 🚀\u2028\u2029<>"]` {
		t.Fatalf("%s: %v", raw, err)
	}
	var r registry
	if err := r.HandleFunc("raw", func(d time.Duration, v json.RawMessage, n json.RawMessage) bool {
		return d == time.Second && string(v) == `{"x":"中文"}` && string(n) == "null"
	}); err != nil {
		t.Fatal(err)
	}
	msg, err := decode([]byte(`{"v":1,"kind":"call","id":"1","document":"d","method":"raw","args":[1000000000,{"x":"中文"},null]}`))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.lookup("raw").invoke(t.Context(), msg.Args); err != nil || ok != true {
		t.Errorf("raw args = %v, %v", ok, err)
	}
}

func TestMalformedFrames(t *testing.T) {
	for _, raw := range []string{"", "null", `{"v":1,"kind":"ready"}`, `{"v":2,"document":"d"}`, `{"v":1,"document":"d","document":"old"}`, `{"v":1,"document":"d","label":"main"}`, `{"v":1,"document":"` + strings.Repeat("d", 129) + `"}`} {
		if _, err := decode([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestCancelFrames(t *testing.T) {
	for _, raw := range []string{
		`{"v":1,"kind":"cancel","document":"d","id":"1"}`,
		`{"v":1,"kind":"cancel","document":"d","ids":["1","2","3"]}`,
		`{"v":1,"kind":"cancel","document":"d","id":"1","ids":["1","2"]}`,
	} {
		msg, err := decode([]byte(raw))
		if err != nil || !validInbound(msg) {
			t.Fatalf("rejected %s: %v", raw, err)
		}
		if data, err := encode(msg); err != nil || string(data) != raw {
			t.Fatalf("encoded %s as %s: %v", raw, data, err)
		}
	}
	ids := make([]string, maxActiveCalls)
	for i := range ids {
		ids[i] = "1"
	}
	if !validInbound(Envelope{Kind: KindCancel, IDs: ids}) {
		t.Fatal("rejected maximum batch")
	}
	for _, msg := range []Envelope{
		{Kind: KindCancel},
		{Kind: KindCancel, IDs: []string{}},
		{Kind: KindCancel, ID: "1", IDs: []string{"2", ""}},
		{Kind: KindCancel, IDs: []string{strings.Repeat("x", 129)}},
		{Kind: KindCancel, IDs: append(ids, "2")},
		{Kind: KindReady, IDs: []string{"1"}},
		{Kind: KindCall, Method: "method", Args: []json.RawMessage{}, ID: "1", IDs: []string{"2"}},
	} {
		if validInbound(msg) {
			t.Errorf("accepted invalid %s with %d IDs", msg.Kind, len(msg.IDs))
		}
	}
}
