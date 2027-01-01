package connect

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Leave space for base64 padding, the RPC envelope and all six fields.
const MaxInputValuesBytes = 47 << 10
const maxInputFields = 6

type InputRequestBody struct {
	RequestID      string    `json:"request_id"`
	KeyGen         uint64    `json:"key_gen"`
	ManifestDigest string    `json:"manifest_digest"`
	ExpiresAtMS    int64     `json:"expires_at_ms"`
	View           InputView `json:"view"`
}

// InputView contains only display data. Device identity and local session
// labels, credential selectors, grants and placeholder tokens are never sent.
type InputView struct {
	Kind          string        `json:"kind"`
	Agent         string        `json:"agent,omitempty"`
	Reason        string        `json:"reason"`
	Host          string        `json:"host"`
	Resource      string        `json:"resource"`
	Scheme        string        `json:"scheme"`
	Method        string        `json:"method,omitempty"`
	SwitchAccount bool          `json:"switch_account,omitempty"`
	Fields        []InputField  `json:"fields,omitempty"`
	BodyPreview   string        `json:"body_preview,omitempty"`
	BodyPaths     []string      `json:"body_paths,omitempty"`
	Command       *InputCommand `json:"command,omitempty"`
}

type InputField struct {
	ID        string   `json:"id,omitempty"`
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	Header    string   `json:"header,omitempty"`
	Hint      string   `json:"hint,omitempty"`
	Options   []string `json:"options,omitempty"`
	Protected bool     `json:"protected,omitempty"`
}

type InputCommand struct {
	Program        string             `json:"program"`
	Arguments      []InputArgument    `json:"arguments,omitempty"`
	StdinIDs       []string           `json:"stdin_ids,omitempty"`
	Destinations   []InputDestination `json:"destinations"`
	Prompt         *InputPrompt       `json:"prompt,omitempty"`
	PromptCount    int                `json:"prompt_count,omitempty"`
	FilteredOutput bool               `json:"filtered_output,omitempty"`
}

type InputArgument struct {
	Text    string `json:"text"`
	IsField bool   `json:"is_field"`
}

type InputDestination struct {
	Kind     string `json:"kind"`
	Position int    `json:"position"`
}

type InputPrompt struct {
	Field string `json:"field"`
	Via   string `json:"via"`
	Match string `json:"match"`
}

type InputAnswerBody struct {
	RequestID string       `json:"request_id"`
	KeyGen    uint64       `json:"key_gen"`
	Decision  string       `json:"decision"`
	Manual    *InputManual `json:"manual,omitempty"`
}

type InputManual struct {
	Username       []byte   `json:"username,omitempty"`
	Secret         []byte   `json:"secret,omitempty"`
	Values         [][]byte `json:"values,omitempty"`
	TrustProgram   bool     `json:"trust_program,omitempty"`
	FilteredOutput bool     `json:"filtered_output,omitempty"`
}

// encoding/json also accepts arrays of integers for []byte. Require the
// canonical base64 string and wipe partial output on a malformed value.
type inputBytes []byte

func (v *inputBytes) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return InvalidFrame
	}
	src := data[1 : len(data)-1]
	enc := base64.StdEncoding.Strict()
	buf := make([]byte, enc.DecodedLen(len(src)))
	n, err := enc.Decode(buf, src)
	if err != nil || enc.EncodedLen(n) != len(src) {
		clear(buf)
		return InvalidFrame
	}
	*v = buf[:n]
	return nil
}

func (m *InputManual) UnmarshalJSON(data []byte) error {
	var wire struct {
		Username       inputBytes   `json:"username"`
		Secret         inputBytes   `json:"secret"`
		Values         []inputBytes `json:"values"`
		TrustProgram   bool         `json:"trust_program"`
		FilteredOutput bool         `json:"filtered_output"`
	}
	err := DecodeStrict(data, &wire)
	m.Clear()
	*m = InputManual{Username: wire.Username, Secret: wire.Secret, TrustProgram: wire.TrustProgram, FilteredOutput: wire.FilteredOutput}
	for _, value := range wire.Values {
		m.Values = append(m.Values, value)
	}
	if err != nil {
		m.Clear()
	}
	return err
}

func (InputManual) String() string       { return "[redacted]" }
func (InputManual) GoString() string     { return "[redacted]" }
func (InputAnswerBody) String() string   { return "[redacted]" }
func (InputAnswerBody) GoString() string { return "[redacted]" }

func (m *InputManual) Clear() {
	if m == nil {
		return
	}
	clear(m.Username)
	clear(m.Secret)
	for _, value := range m.Values {
		clear(value)
	}
}

type InputCancelBody struct {
	RequestID string `json:"request_id"`
	KeyGen    uint64 `json:"key_gen"`
}
type InputAck struct {
	Accepted bool `json:"accepted"`
}

func (InputAck) Validate() error { return nil }
func (v InputCancelBody) Validate() error {
	return valid(ValidOperationID(v.RequestID) && v.KeyGen > 0)
}

// Check the complete canonical message even when a caller supplies a DTO
// directly, or a peer used a shorter representation on the stream.
func inputFits(method Method, value any) bool {
	body, err := CanonicalJSON(value)
	defer clear(body)
	if err != nil || len(body) > MaxControlFrame {
		return false
	}
	frame, err := CanonicalJSON(Message{Version: ProtocolVersion, Method: method, Body: body})
	defer clear(frame)
	return err == nil && len(frame) <= MaxControlFrame
}

func (v InputAnswerBody) Validate() error {
	if !ValidOperationID(v.RequestID) || v.KeyGen == 0 {
		return InvalidFrame
	}
	m := v.Manual
	switch v.Decision {
	case "dismiss", "deny":
		return valid(m == nil)
	case "allow":
		if m == nil || len(m.Values) > maxInputFields {
			return InvalidFrame
		}
		size := len(m.Username) + len(m.Secret)
		for _, value := range m.Values {
			if value == nil {
				return InvalidFrame
			}
			size += len(value)
		}
		return valid(size <= MaxInputValuesBytes && inputFits(InputAnswer, v))
	}
	return InvalidFrame
}

func (v InputRequestBody) FitsControlFrame() bool { return inputFits(InputRequest, v) }

func (v InputRequestBody) Validate() error {
	return valid(ValidOperationID(v.RequestID) && v.KeyGen > 0 && validHex(v.ManifestDigest, 64) &&
		v.ExpiresAtMS > 0 && v.View.valid() && v.FitsControlFrame())
}

var inputID = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,39}$`)

func inputText(s string, limit int) bool {
	return utf8.ValidString(s) && validText(s) && utf8.RuneCountInString(s) <= limit &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 && !strings.Contains(s, "<PRIVATE_")
}

func (f InputField) valid() bool {
	if !inputText(f.Label, 40) || f.Hint != "" && !inputText(f.Hint, 96) ||
		f.Header != "" && !inputText(f.Header, 64) || f.Protected && f.Type == "secret" {
		return false
	}
	switch f.Type {
	case "number", "text", "secret":
		return f.Options == nil
	case "select":
		if len(f.Options) < 2 || len(f.Options) > 12 {
			return false
		}
		for i, option := range f.Options {
			if !inputText(option, 64) || slices.Contains(f.Options[:i], option) {
				return false
			}
		}
		return true
	}
	return false
}

func (v InputView) valid() bool {
	if !inputText(v.Reason, 180) || v.Agent != "" && !inputText(v.Agent, 256) ||
		!inputText(v.Host, 4096) || !inputText(v.Resource, 4096) || len(v.Fields) > maxInputFields {
		return false
	}
	switch v.Scheme {
	case "fields":
		if len(v.Fields) == 0 {
			return false
		}
	case "basic", "bearer", "api-key":
	default:
		return false
	}
	for i, f := range v.Fields {
		if !f.valid() || v.Kind == "get" && (f.ID != "" || f.Header == "" || f.Protected) ||
			v.Kind != "get" && !inputID.MatchString(f.ID) {
			return false
		}
		for _, prev := range v.Fields[:i] {
			if strings.EqualFold(prev.Label, f.Label) || f.ID != "" && prev.ID == f.ID ||
				f.Header != "" && strings.EqualFold(prev.Header, f.Header) {
				return false
			}
		}
	}
	if v.Kind != "api" && (v.Method != "" || v.BodyPreview != "" || len(v.BodyPaths) != 0) || v.Kind != "get" && v.SwitchAccount {
		return false
	}
	switch v.Kind {
	case "get":
		return v.Command == nil
	case "api":
		if v.Command != nil || len(v.BodyPaths) != len(v.Fields) || len(v.BodyPreview) > 16<<10 ||
			!utf8.ValidString(v.BodyPreview) || strings.Contains(v.BodyPreview, "<PRIVATE_") {
			return false
		}
		for i, p := range v.BodyPaths {
			if (p == "") != (v.Fields[i].Header != "") || p != "" && (v.BodyPreview == "" || len(p) > 512 || !strings.HasPrefix(p, "$[") || !inputText(p, 512)) {
				return false
			}
		}
		switch v.Method {
		case "GET":
			return v.BodyPreview == ""
		case "POST", "PUT", "PATCH", "DELETE":
			return true
		}
	case "process", "terminal":
		return v.Scheme == "fields" && v.Command != nil && (v.Command.Program == "/usr/bin/sudo") == (v.Host == "/usr/bin/sudo") &&
			v.Command.valid(v.Kind, v.Fields)
	}
	return false
}

// Destinations are one-based. Match both representations so a preview can
// never display a field at a different position than its declared binding.
func (c InputCommand) valid(kind string, fields []InputField) bool {
	if !inputText(c.Program, 512) || c.Program == "sudo" || len(c.Destinations) != len(fields) ||
		len(c.StdinIDs) > len(fields) || len(c.Arguments) > 4096 || c.PromptCount < 0 || c.PromptCount > maxInputFields {
		return false
	}
	limit := 16 << 10
	if kind == "process" {
		limit = 512
		if len(c.Arguments) > 32 || c.Prompt != nil {
			return false
		}
	}
	refs := 0
	for _, arg := range c.Arguments {
		if arg.IsField {
			refs++
			continue
		}
		literal, err := strconv.Unquote(arg.Text)
		if err != nil || strconv.Quote(literal) != arg.Text || !inputText(literal, limit) {
			return false
		}
	}
	if c.Prompt != nil {
		p := c.Prompt
		if len(fields) != 1 || refs != 0 || len(c.StdinIDs) != 0 || c.PromptCount == 0 || p.Field != fields[0].ID ||
			!inputText(p.Match, 160) || p.Via != "stdin" && (p.Via != "askpass" || fields[0].Type != "secret") {
			return false
		}
	} else if c.PromptCount != 0 || refs+len(c.StdinIDs) != len(fields) {
		return false
	}
	for i, d := range c.Destinations {
		f := fields[i]
		if f.Header != "" || d.Position <= 0 {
			return false
		}
		switch d.Kind {
		case "argument":
			if d.Position > len(c.Arguments) || f.Type == "secret" || f.Protected ||
				c.Arguments[d.Position-1] != (InputArgument{Text: "{" + f.ID + "}", IsField: true}) {
				return false
			}
		case "stdin":
			if d.Position > len(c.StdinIDs) || c.StdinIDs[d.Position-1] != f.ID {
				return false
			}
		case "prompt":
			if c.Prompt == nil || d.Position > c.PromptCount {
				return false
			}
		default:
			return false
		}
	}
	if c.Program == "/usr/bin/sudo" {
		if c.Prompt == nil || c.PromptCount != 1 || c.Prompt.Via != "askpass" || c.Prompt.Match != "Password:" ||
			fields[0].ID != "password" || fields[0].Label != "Password" || fields[0].Hint != "" || len(c.Arguments) == 0 {
			return false
		}
		first, _ := strconv.Unquote(c.Arguments[0].Text)
		return !strings.HasPrefix(first, "-") && !strings.Contains(first, "=")
	}
	return true
}
