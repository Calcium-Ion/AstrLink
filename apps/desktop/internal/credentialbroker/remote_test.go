package credentialbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const testRemoteID = "0123456789abcdef0123456789abcdef"

func remoteFixture() BrokerApproval {
	return BrokerApproval{ID: "local-only", Host: "api.example.com", Resource: "/v1/list", Agent: "test", Reason: "Check reports",
		Session: "private-session", ReusePath: "/private-reuse", AllowRemember: true, Scheme: "bearer",
		Sources: []string{"manual", "onepassword"}, Expires: time.Now().Add(time.Minute).UnixMilli()}
}

func roundTripView(t *testing.T, local BrokerApproval) (connect.InputRequestBody, BrokerApproval) {
	t.Helper()
	req, ok, err := ExportRemoteInput(local, testRemoteID, 3, strings.Repeat("a", 64))
	if !ok || err != nil {
		t.Fatal("export", err)
	}
	data, err := connect.CanonicalJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"local-only", "private-session", "private-reuse", "onepassword", "placeholder", "private-marker"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatal("leaked private metadata", private)
		}
	}
	decoded, err := (connect.Message{Version: 1, Method: connect.InputRequest, Body: data}).DecodeRequest()
	if err != nil {
		t.Fatal(err)
	}
	v, err := ImportRemoteInput(*decoded.(*connect.InputRequestBody), "verified-id", "verified-name", "primary", "verified-pin")
	if err != nil || v.Input != nil || v.ID != testRemoteID || v.Session != "" || v.AllowRemember || v.ReusePath != "" ||
		!slices.Equal(v.Sources, []string{"manual"}) || v.RemoteDeviceID != "verified-id" || v.RemoteDeviceName != "verified-name" ||
		v.RemoteDeviceRole != "primary" || v.RemoteFingerprint != "verified-pin" {
		t.Fatal("unsafe import", err)
	}
	data, err = json.Marshal(v)
	if err != nil || bytes.Contains(data, []byte("verified-")) {
		t.Fatal("host metadata escaped")
	}
	return req, v
}

func roundTripAnswer(t *testing.T, local, remote BrokerApproval, a BrokerAnswer) {
	t.Helper()
	ans, err := EncodeRemoteAnswer(remote, testRemoteID, 3, a)
	if err != nil {
		t.Fatal("encode", err)
	}
	defer ans.Manual.Clear()
	got, err := DecodeRemoteAnswer(local, ans)
	if err != nil || !reflect.DeepEqual(got, a) {
		t.Fatal("invalid answer round trip", err)
	}
}

func TestRemoteHTTP(t *testing.T) {
	for _, scheme := range []string{"basic", "bearer", "api-key", "fields"} {
		t.Run(scheme, func(t *testing.T) {
			v := remoteFixture()
			v.Scheme = scheme
			v.SwitchAccount = true
			a := BrokerAnswer{Source: "manual", Secret: "test-token"}
			if scheme == "basic" {
				a.Username = "test-user"
			}
			if scheme == "fields" {
				v.Fields = []InputField{{Label: "Team", Type: "select", Header: "X-Team", Options: []string{"a", "b"}}}
				a.Secret = ""
				a.Values = []string{"b"}
			}
			req, remote := roundTripView(t, v)
			if !remote.SwitchAccount {
				t.Fatal("lost switch")
			}
			roundTripAnswer(t, v, remote, a)
			for _, source := range []string{"deny", "dismiss"} {
				roundTripAnswer(t, v, remote, BrokerAnswer{Source: source})
			}
			for _, change := range []func(*connect.InputView){
				func(v *connect.InputView) { v.Host = "localhost" },
				func(v *connect.InputView) { v.Resource = "/v2/../settings" },
				func(v *connect.InputView) { v.Resource = "/v1?api_key=secret" },
				func(v *connect.InputView) {
					v.Fields = []connect.InputField{{Label: "Team", Header: "X-Forwarded-Host", Type: "text"}}
				},
			} {
				bad := req
				change(&bad.View)
				if _, err := ImportRemoteInput(bad, "id", "name", "primary", "pin"); err == nil {
					t.Fatal("bad HTTP preview")
				}
			}
		})
	}
}

func TestRemoteAPI(t *testing.T) {
	api, err := parseAPI([]byte(writeSpec))
	if err != nil {
		t.Fatal(err)
	}
	v := remoteFixture()
	v.Method = api.Method
	v.Resource = api.dest.RequestURI()
	v.Fields, v.BodyPreview, v.BodyPaths = api.Fields, string(api.Body), api.paths
	v.Fields[1].Placeholder = "private-marker"
	req, remote := roundTripView(t, v)
	if !remote.IsProtected(1) || remote.Fields[1].Placeholder != "" || remote.BodyPaths[1] != api.paths[1] {
		t.Fatal("lost protected JSON binding")
	}
	a := BrokerAnswer{Source: "manual", Secret: "token", Values: []string{"org", "", "42"}}
	roundTripAnswer(t, v, remote, a)
	a.Values[1] = "override"
	if _, err := EncodeRemoteAnswer(remote, testRemoteID, 3, a); err == nil {
		t.Fatal("overrode protected field")
	}
	for _, change := range []func(*connect.InputView){
		func(v *connect.InputView) { v.BodyPaths = nil },
		func(v *connect.InputView) { v.BodyPaths = slices.Clone(v.BodyPaths); v.BodyPaths[1] = v.BodyPaths[2] },
		func(v *connect.InputView) { v.BodyPreview = `{"field":"org"}` },
		func(v *connect.InputView) { v.BodyPreview = strings.Replace(v.BodyPreview, "count", "other", 1) },
	} {
		bad := req
		change(&bad.View)
		if _, err := ImportRemoteInput(bad, "id", "peer", "primary", "pin"); err == nil {
			t.Fatal("inconsistent body binding")
		}
	}
}

func commandView(t *testing.T, spec string, step int) BrokerApproval {
	t.Helper()
	r, err := agentinput.Parse([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	r = r.ReviewStep(step)
	v := remoteFixture()
	v.Input = r
	v.Host = "/usr/bin/" + r.Program
	if r.IsSudo() {
		v.Host = r.Program
	}
	v.Resource = "Linux · private-session"
	v.RemoteResource = "Linux"
	v.Scheme = "fields"
	v.Fields = r.Fields
	return v
}

func TestRemoteCommandPreview(t *testing.T) {
	for _, tc := range []struct {
		name, spec string
		step       int
		values     []string
	}{
		{"process", `{"reason":"Read","fields":[{"id":"name","label":"Name","type":"text"},{"id":"pw","label":"Password","type":"secret"}],"target":{"type":"process","program":"tool","args":["{name}",{"field":"name"}],"stdin":{"field":"pw"},"output":"filtered"}}`, 0, []string{"abc", " password "}},
		{"protected", `{"reason":"Read","fields":[{"id":"name","label":"Name","type":"text","placeholder":"private-marker"}],"target":{"type":"process","program":"tool","stdin":{"field":"name"}}}`, 0, []string{""}},
		{"terminal", `{"reason":"Read","fields":[{"id":"x","label":"Tenant","type":"text"},{"id":"pw","label":"Password","type":"secret"}],"target":{"type":"terminal","program":"tool","prompts":[{"field":"x","via":"stdin","match":"Tenant:"},{"field":"pw","via":"askpass","match":"Password:"}]}}`, 1, []string{" password "}},
		{"sudo", `{"reason":"Read","target":{"type":"terminal","program":"sudo","args":["id","-u"]}}`, 0, []string{" password "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := commandView(t, tc.spec, tc.step)
			req, remote := roundTripView(t, v)
			c := remote.RemoteCommand
			if c == nil || !remote.IsProcess() || remote.IsTerminal() != v.IsTerminal() || c.IsSudo() != v.Input.IsSudo() ||
				c.PromptCount != len(v.Input.Prompts) || c.Destinations[0].Position != v.Input.Destinations[0].Position || remote.Resource != "Linux" {
				t.Fatal("lost preview")
			}
			a := BrokerAnswer{Source: "manual", TrustProgram: true, Values: tc.values, FilteredOutput: c.FilteredOutput}
			roundTripAnswer(t, v, remote, a)
			a.TrustProgram = false
			if _, err := EncodeRemoteAnswer(remote, testRemoteID, 3, a); err == nil {
				t.Fatal("missing program consent")
			}
			reject := func(bad connect.InputRequestBody) {
				t.Helper()
				if _, err := ImportRemoteInput(bad, "id", "name", "primary", "pin"); err == nil {
					t.Fatal("accepted forged command")
				}
			}
			cmd := req.View.Command
			switch tc.name {
			case "sudo":
				cmd.Prompt.Match = "Alternate"
				reject(req)
				cmd.Prompt.Match = "Password:"
				cmd.Arguments[0].Text = `"-S"`
				reject(req)
			case "process":
				if !c.Arguments[1].IsField || c.Arguments[0].IsField {
					t.Fatal("literal confused with field")
				}
				req.View.Fields[0].Protected = true
				reject(req)
				req.View.Fields[0].Protected = false
				req.View.Fields[0].Type = "secret"
				reject(req)
			case "terminal":
				cmd.PromptCount = 1
				reject(req)
			case "protected":
				cmd.StdinIDs[0] = "other"
				reject(req)
			}
			cmd.Destinations[0].Position = 999
			reject(req)
			cmd.Destinations = nil
			reject(req)
		})
	}
}

func TestRemoteLocalOnlyAndAnswerLimits(t *testing.T) {
	v := commandView(t, `{"reason":"Read","fields":[{"id":"x","label":"X","type":"text"}],"target":{"type":"placeholder"}}`, 0)
	checkSkip := func(v BrokerApproval) {
		if _, ok, err := ExportRemoteInput(v, testRemoteID, 1, strings.Repeat("a", 64)); err != nil || ok {
			t.Fatal("expected local-only fallback", err)
		}
	}
	checkSkip(v)
	v = remoteFixture()
	v.Reason = strings.Repeat("x", connect.MaxControlFrame)
	checkSkip(v)
	v = remoteFixture()
	for _, bad := range []BrokerAnswer{
		{Source: "deny", Secret: "stray"}, {Source: "deny", Values: []string{"x"}}, {Source: "deny", Username: "x"},
		{Source: "dismiss", Choice: "stray"}, {Source: "onepassword", Choice: "x"},
		{Source: "manual", Remember: true, Secret: "x"}, {Source: "manual", Choice: "x", Secret: "x"},
		{Source: "manual", Secret: "x", TrustProgram: true},
	} {
		if _, err := EncodeRemoteAnswer(v, testRemoteID, 1, bad); err == nil {
			t.Fatal("accepted unsafe answer")
		}
	}
	v.Scheme = "fields"
	a := BrokerAnswer{Source: "manual"}
	for i := range 6 {
		label := string(rune('A' + i))
		v.Fields = append(v.Fields, InputField{Type: "secret", Label: label, Header: "X-" + label})
		a.Values = append(a.Values, strings.Repeat("x", 8192))
	}
	if !v.ValidInput(a) {
		t.Fatal("test fixture should fit locally")
	}
	if _, err := EncodeRemoteAnswer(v, testRemoteID, 1, a); err == nil {
		t.Fatal("oversized answer")
	}
	m := &connect.InputManual{Secret: []byte("bad")}
	if _, err := DecodeRemoteAnswer(v, connect.InputAnswerBody{RequestID: testRemoteID, KeyGen: 1, Decision: "allow", Manual: m}); err == nil || !bytes.Equal(m.Secret, make([]byte, 3)) {
		t.Fatal("uncleared invalid answer")
	}
}

func TestAtomicRemoteDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	b := new(Broker)
	var stale Review
	v := remoteFixture()
	b.present = func(live context.Context, p BrokerApproval, r Review) {
		if p.Expires != deadline.UnixMilli() || !p.AllowRemember {
			t.Fatal("review policy")
		}
		stale = r
		if err := r.DecideRemote(BrokerAnswer{Source: "deny", Secret: "stray"}); err == nil {
			t.Fatal("accepted malformed denial")
		}
		if err := r.DecideRemote(BrokerAnswer{Source: "manual", Remember: true, Secret: "test"}); err == nil {
			t.Fatal("remote grant")
		}
		if err := r.Decide(BrokerAnswer{Source: "manual", Secret: "local"}); err != nil || live.Err() == nil {
			t.Fatal("synchronous decision", err)
		}
	}
	d, ok := b.review(ctx, cacheScope{}, v)
	if !ok || string(d.secret) != "local" {
		t.Fatal("lost decision")
	}
	d.clearInputs()
	for range 20 {
		b.present = func(live context.Context, p BrokerApproval, r Review) {
			stale.Dismiss()
			if live.Err() != nil {
				t.Fatal("stale window dismissed new review")
			}
			results := make(chan error, 2)
			go func() { results <- r.DecideRemote(BrokerAnswer{Source: "manual", Secret: "remote"}) }()
			go func() { results <- r.Decide(BrokerAnswer{Source: "manual", Secret: "local"}) }()
			first, second := <-results, <-results
			if (first == nil) == (second == nil) {
				t.Fatal("expected exactly one winner")
			}
		}
		d, ok = b.review(ctx, cacheScope{}, v)
		if !ok || !slices.Contains([]string{"remote", "local"}, string(d.secret)) {
			t.Fatal("missing winner")
		}
		d.clearInputs()
	}
	b.present = func(_ context.Context, _ BrokerApproval, r Review) { r.Dismiss() }
	if _, ok = b.review(ctx, cacheScope{}, v); ok {
		t.Fatal("dismiss committed")
	}
}
