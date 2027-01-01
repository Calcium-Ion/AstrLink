package connect

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const inputRequestID = "0123456789abcdef0123456789abcdef"

func inputRequest() InputRequestBody {
	return InputRequestBody{RequestID: inputRequestID, KeyGen: 1, ManifestDigest: strings.Repeat("a", 64), ExpiresAtMS: 1,
		View: InputView{Kind: "get", Host: "api.example", Resource: "/v1", Scheme: "basic", Reason: "Read balance"}}
}

func TestInputRequestSchema(t *testing.T) {
	for _, change := range []func(*InputRequestBody){
		func(r *InputRequestBody) { r.RequestID = strings.ToUpper(r.RequestID) },
		func(r *InputRequestBody) { r.KeyGen = 0 },
		func(r *InputRequestBody) { r.ManifestDigest = strings.Repeat("A", 64) },
		func(r *InputRequestBody) { r.ExpiresAtMS = 0 },
		func(r *InputRequestBody) { r.View.Kind = "placeholder" },
		func(r *InputRequestBody) { r.View.Scheme = "password" },
		func(r *InputRequestBody) { r.View.Method = "POST" },
		func(r *InputRequestBody) { r.View.Kind = "api"; r.View.Method = "TRACE" },
		func(r *InputRequestBody) { r.View.Reason = "bad\nline" },
		func(r *InputRequestBody) {
			r.View.Fields = []InputField{{Header: "X-Test", Type: "select", Label: "Select", Options: []string{"a", "a"}}}
		},
		func(r *InputRequestBody) {
			r.View.Fields = []InputField{{Header: "X-Test", Type: "secret", Label: "Key", Protected: true}}
		},
		func(r *InputRequestBody) { r.View.Kind = "terminal"; r.View.Command = &InputCommand{} },
	} {
		r := inputRequest()
		change(&r)
		if _, err := (Message{1, InputRequest, mustJSON(t, r)}).DecodeRequest(); err != InvalidFrame {
			t.Fatal("accepted malformed input request")
		}
	}
	r := inputRequest()
	r.View.Kind = "process"
	r.View.Scheme = "fields"
	r.View.Fields = []InputField{{ID: "owner", Label: "Owner", Type: "text"}}
	r.View.Command = &InputCommand{Program: "tool", Arguments: []InputArgument{{Text: "{owner}", IsField: true}}, Destinations: []InputDestination{{Kind: "argument", Position: 1}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, pos := range []int{-1, 0, 2} {
		r.View.Command.Destinations[0].Position = pos
		if r.Validate() == nil {
			t.Fatal("out-of-range destination")
		}
	}
	r.View.Command.Destinations[0].Position = 1
	r.View.Fields[0].Type = "secret"
	if r.Validate() == nil {
		t.Fatal("secret argument")
	}
	r.View.Fields[0].Type = "text"
	r.View.Kind = "terminal"
	for range 4 {
		r.View.Command.Arguments = append(r.View.Command.Arguments, InputArgument{Text: `"` + strings.Repeat("a", 16<<10) + `"`})
	}
	if r.Validate() != InvalidFrame {
		t.Fatal("oversized canonical envelope")
	}
}

func TestInputManualBoundAndRedaction(t *testing.T) {
	m := &InputManual{Username: []byte("username"), Secret: []byte("sensitive"), Values: [][]byte{[]byte("value"), {}, {}, {}, {}, {}}}
	m.Values[5] = bytes.Repeat([]byte("x"), MaxInputValuesBytes-len(m.Username)-len(m.Secret)-len(m.Values[0]))
	a := InputAnswerBody{RequestID: inputRequestID, KeyGen: 9, Decision: "allow", Manual: m}
	for _, v := range []any{m, *m, a, &a} {
		if fmt.Sprintf("%v %+v %#v", v, v, v) != "[redacted] [redacted] [redacted]" {
			t.Fatal("sensitive formatter")
		}
	}
	message := Message{1, InputAnswer, mustJSON(t, a)}
	if len(mustJSON(t, message)) > MaxControlFrame {
		t.Fatal("base64 overflow")
	}
	v, err := message.DecodeRequest()
	if err != nil {
		t.Fatal(err)
	}
	v.(*InputAnswerBody).Manual.Clear()
	m.Secret = append(m.Secret, 'x')
	if a.Validate() != InvalidFrame {
		t.Fatal("accepted over 47 KiB")
	}
	m.Clear()
	for _, b := range append(m.Values, m.Secret, m.Username) {
		if !bytes.Equal(b, make([]byte, len(b))) {
			t.Fatal("uncleared answer")
		}
	}
	for _, d := range []string{"allow", "deny", "dismiss", "unknown"} {
		for _, manual := range []*InputManual{nil, {}} {
			a.Decision = d
			a.Manual = manual
			ok := d == "allow" && manual != nil || (d == "deny" || d == "dismiss") && manual == nil
			if (a.Validate() == nil) != ok {
				t.Fatal("decision mismatch", d)
			}
		}
	}
}

func TestInputCapabilityAndRoles(t *testing.T) {
	for _, role := range []Role{Primary, Follower, Restricted, "other"} {
		if InputRequest.Allowed(role) != (role == Primary || role == Follower) || InputCancel.Allowed(role) != InputRequest.Allowed(role) ||
			InputAnswer.Allowed(role) != (role == Primary) {
			t.Fatal(role)
		}
	}
	r := StatusGetRequest{AcceptsRemoteInput: true}
	if r.Validate() == nil {
		t.Fatal("missing capability")
	}
	r.Capabilities = []string{CapInputV1}
	if r.Validate() != nil {
		t.Fatal("missing input_v1 support")
	}
	r.Capabilities = append(r.Capabilities, CapInputV1)
	if r.Validate() == nil {
		t.Fatal("duplicate capability")
	}
}

func TestInputManualRequiresBase64(t *testing.T) {
	for _, raw := range []string{`{"username":[65]}`, `{"secret":"YWJjZB=="}`, `{"values":[[98]]}`, `{"secret":null}`, `{"values":[null]}`} {
		if DecodeStrict([]byte(raw), &InputManual{}) != InvalidFrame {
			t.Fatal("accepted noncanonical bytes")
		}
	}
}
