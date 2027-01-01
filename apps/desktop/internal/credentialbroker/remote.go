package credentialbroker

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

// RemoteCommandPreview is display data only. It has no runtime, executable
// request, local placeholder, or authority to resolve or launch a program.
type RemoteCommandPreview struct {
	Kind string
	connect.InputCommand
}

func (c *RemoteCommandPreview) IsSudo() bool {
	return c != nil && c.Kind == agentinput.Terminal && c.Program == "/usr/bin/sudo"
}

// CommandPreview projects the local plan into the same display-only shape
// used on a peer. Never construct an executable request from a preview.
func (v BrokerApproval) CommandPreview() *RemoteCommandPreview {
	if v.Input == nil {
		return v.RemoteCommand
	}
	r := v.Input
	c := connect.InputCommand{Program: r.Program, StdinIDs: r.StdinIDs(), PromptCount: len(r.Prompts), FilteredOutput: r.FilteredOutput}
	for _, arg := range r.PreviewArguments() {
		c.Arguments = append(c.Arguments, connect.InputArgument(arg))
	}
	for _, dest := range r.Destinations {
		c.Destinations = append(c.Destinations, connect.InputDestination(dest))
	}
	if r.Prompt != nil {
		p := connect.InputPrompt(*r.Prompt)
		c.Prompt = &p
	}
	return &RemoteCommandPreview{Kind: r.Kind, InputCommand: c}
}

func ExportRemoteInput(view BrokerApproval, requestID string, keyGen uint64, manifestDigest string) (connect.InputRequestBody, bool, error) {
	var empty connect.InputRequestBody
	if view.RemoteDeviceID != "" || view.RemoteCommand != nil || view.Input != nil && view.Input.Kind == agentinput.Placeholder {
		return empty, false, nil
	}
	v := connect.InputView{Kind: "get", Agent: view.Agent, Reason: view.Reason, Host: view.Host, Resource: view.Resource,
		Scheme: view.Scheme, Method: view.Method, SwitchAccount: view.SwitchAccount, BodyPreview: view.BodyPreview, BodyPaths: slices.Clone(view.BodyPaths)}
	if view.Method != "" {
		v.Kind = "api"
	}
	if r := view.Input; r != nil {
		v.Kind = r.Kind
		// Resource on the local window may include a private session label.
		v.Resource = view.RemoteResource
		if v.Resource == "" && view.Session == "" && !strings.Contains(view.Resource, " · ") {
			v.Resource = view.Resource
		}
		v.Command = &view.CommandPreview().InputCommand
	}
	for _, f := range view.Fields {
		v.Fields = append(v.Fields, connect.InputField{ID: f.ID, Label: f.Label, Type: f.Type, Header: f.Header,
			Hint: f.Hint, Options: slices.Clone(f.Options), Protected: f.Placeholder != ""})
	}
	req := connect.InputRequestBody{RequestID: requestID, KeyGen: keyGen, ManifestDigest: manifestDigest, ExpiresAtMS: view.Expires, View: v}
	if _, err := remoteView(req); err != nil {
		if !req.FitsControlFrame() {
			return empty, false, nil
		}
		return empty, false, err
	}
	return req, true, nil
}

func ImportRemoteInput(req connect.InputRequestBody, deviceID, deviceName, deviceRole, fingerprint string) (BrokerApproval, error) {
	if deviceID == "" || deviceName == "" || fingerprint == "" || deviceRole != string(connect.Primary) && deviceRole != string(connect.Follower) {
		return BrokerApproval{}, connect.InvalidFrame
	}
	view, err := remoteView(req)
	if err != nil {
		return BrokerApproval{}, err
	}
	view.RemoteDeviceID, view.RemoteDeviceName = deviceID, deviceName
	view.RemoteDeviceRole, view.RemoteFingerprint = deviceRole, fingerprint
	return view, nil
}

func remoteView(req connect.InputRequestBody) (BrokerApproval, error) {
	if err := req.Validate(); err != nil {
		return BrokerApproval{}, err
	}
	v := req.View
	view := BrokerApproval{ID: req.RequestID, Agent: v.Agent, Reason: v.Reason, Host: v.Host, Resource: v.Resource, RemoteResource: v.Resource,
		Scheme: v.Scheme, Method: v.Method, SwitchAccount: v.SwitchAccount, BodyPreview: v.BodyPreview, BodyPaths: slices.Clone(v.BodyPaths),
		Sources: []string{"manual"}, Expires: req.ExpiresAtMS}
	for _, f := range v.Fields {
		field := InputField{ID: f.ID, Label: f.Label, Type: f.Type, Header: f.Header, Hint: f.Hint, Options: slices.Clone(f.Options)}
		if !field.Valid() || f.ID != "" && !agentinput.ValidID(f.ID) ||
			f.Header != "" && (http.CanonicalHeaderKey(f.Header) != f.Header || !serviceHeader(f.Header)) {
			return BrokerApproval{}, connect.InvalidFrame
		}
		view.Fields = append(view.Fields, field)
		view.Protected = append(view.Protected, f.Protected)
	}
	if v.Command != nil {
		// Validate checks the complete binding graph, including the one
		// active prompt's position in a multi-step terminal review.
		c := *v.Command
		c.Arguments = slices.Clone(c.Arguments)
		c.StdinIDs = slices.Clone(c.StdinIDs)
		c.Destinations = slices.Clone(c.Destinations)
		if c.Prompt != nil {
			p := *c.Prompt
			c.Prompt = &p
		}
		view.RemoteCommand = &RemoteCommandPreview{Kind: v.Kind, InputCommand: c}
	} else if !view.validRemoteHTTP() {
		return BrokerApproval{}, connect.InvalidFrame
	}
	return view, nil
}

// Reuse the exact HTTP destination policy and JSON binder that produced the
// local review. The peer cannot independently choose a displayed body path.
func (v BrokerApproval) validRemoteHTTP() bool {
	path := "/" + v.Scheme + "/" + v.Host + v.Resource
	u, err := url.ParseRequestURI(path)
	if err != nil || u.RawPath != "" || !strings.HasPrefix(v.Resource, "/") || len(path) > 4096 {
		return false
	}
	query, err := url.QueryUnescape(u.RawQuery)
	if err != nil || strings.Contains(query, "<PRIVATE_") {
		return false
	}
	scheme, dest := target(&http.Request{URL: u})
	if dest == nil || scheme != v.Scheme || dest.Host != v.Host || dest.RequestURI() != v.Resource {
		return false
	}
	if v.Method == "" {
		return true
	}
	a := apiRequest{Method: v.Method, Path: path, Reason: v.Reason, Fields: v.Fields}
	if v.BodyPreview != "" {
		a.Body = []byte(v.BodyPreview)
	}
	raw, err := connect.CanonicalJSON(a)
	if err != nil {
		return false
	}
	parsed, err := parseAPI(raw)
	return err == nil && string(parsed.Body) == v.BodyPreview && slices.Equal(parsed.paths, v.BodyPaths)
}

func (v BrokerApproval) acceptsRemoteField(i int, value string) bool {
	if i >= len(v.RemoteCommand.Destinations) {
		return false
	}
	f := v.Fields[i]
	switch v.RemoteCommand.Destinations[i].Kind {
	case agentinput.Argument:
		return f.Type != "secret" && (f.Type == "number" || !strings.HasPrefix(value, "-")) && f.Accepts(value)
	case agentinput.Stdin, agentinput.Prompt:
		if f.Type == "secret" {
			return validCommandSecret(value)
		}
		return f.Accepts(value)
	}
	return false
}

func (a BrokerAnswer) FitsRemoteInput() bool {
	size := len(a.Username) + len(a.Secret)
	for _, value := range a.Values {
		size += len(value)
	}
	return size <= connect.MaxInputValuesBytes
}

func validRemoteAnswer(v BrokerApproval, a BrokerAnswer) bool {
	if a.Remember || a.Choice != "" || v.Input != nil && v.Input.Kind == agentinput.Placeholder {
		return false
	}
	switch a.Source {
	case "deny":
		return a.Username == "" && a.Secret == "" && len(a.Values) == 0 && !a.TrustProgram && !a.FilteredOutput
	case "manual":
		if a.TrustProgram != v.IsProcess() || len(a.Values) != len(v.Fields) {
			return false
		}
		return a.FitsRemoteInput()
	}
	return false
}

// EncodeRemoteAnswer transfers ownership of Manual to the caller. Dismiss is
// a response to this peer only and never reaches Broker.decide.
func EncodeRemoteAnswer(view BrokerApproval, requestID string, keyGen uint64, a BrokerAnswer) (connect.InputAnswerBody, error) {
	var empty connect.InputAnswerBody
	ans := connect.InputAnswerBody{RequestID: requestID, KeyGen: keyGen, Decision: a.Source}
	if a.Source == "dismiss" {
		a.Source = "deny"
	}
	if !validRemoteAnswer(view, a) || !view.ValidInput(a) {
		return empty, connect.InvalidFrame
	}
	if a.Source == "manual" {
		ans.Decision = "allow"
		m := &connect.InputManual{Username: []byte(a.Username), Secret: []byte(a.Secret), TrustProgram: a.TrustProgram, FilteredOutput: a.FilteredOutput}
		for _, value := range a.Values {
			m.Values = append(m.Values, []byte(value))
		}
		ans.Manual = m
	}
	if err := ans.Validate(); err != nil {
		ans.Manual.Clear()
		return empty, err
	}
	return ans, nil
}

// DecodeRemoteAnswer consumes the wire buffers. The requesting broker checks
// the original local view again at the atomic decision point.
func DecodeRemoteAnswer(view BrokerApproval, ans connect.InputAnswerBody) (BrokerAnswer, error) {
	defer ans.Manual.Clear()
	return view.remoteAnswer(ans)
}

// ValidateRemoteAnswer checks a native callback before transmission.
// Ownership of the wire buffers stays with the caller.
func (v BrokerApproval) ValidateRemoteAnswer(ans connect.InputAnswerBody) error {
	if ans.RequestID != v.ID || v.RemoteDeviceID == "" {
		return connect.InvalidFrame
	}
	_, err := v.remoteAnswer(ans)
	return err
}

func (view BrokerApproval) remoteAnswer(ans connect.InputAnswerBody) (BrokerAnswer, error) {
	if err := ans.Validate(); err != nil {
		return BrokerAnswer{}, err
	}
	if ans.Decision == "dismiss" {
		return BrokerAnswer{Source: "dismiss"}, nil
	}
	a := BrokerAnswer{Source: "deny"}
	if m := ans.Manual; m != nil {
		a = BrokerAnswer{Source: "manual", Username: string(m.Username), Secret: string(m.Secret), TrustProgram: m.TrustProgram, FilteredOutput: m.FilteredOutput}
		for _, value := range m.Values {
			a.Values = append(a.Values, string(value))
		}
	}
	if !validRemoteAnswer(view, a) || !view.ValidInput(a) {
		return BrokerAnswer{}, connect.InvalidFrame
	}
	return a, nil
}
