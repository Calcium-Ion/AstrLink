// Package agentinput validates declarative forms and binds answers to reviewed
// destinations. It does not depend on the desktop, the broker or any agent.
package agentinput

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxRequest  = 16 << 10
	MaxFields   = 6
	Placeholder = "placeholder"
	Process     = "process"
	Terminal    = "terminal"
	Prompt      = "prompt"
	Askpass     = "askpass"
	Argument    = "argument"
	Stdin       = "stdin"

	sudoPath   = "/usr/bin/sudo"
	sudoPrompt = "Password:"
)

var (
	ErrInvalid = errors.New("invalid_input_request")
	ErrProgram = errors.New("program_unavailable")
	ErrRun     = errors.New("process_failed")
	identifier = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,39}$`)
	number     = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

// ID and Header belong to mutually exclusive protocols.
type Field struct {
	ID          string   `json:"id,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Header      string   `json:"header,omitempty"`
	Hint        string   `json:"hint,omitempty"`
	Options     []string `json:"options,omitempty"`
}

func Visible(s string, limit int) bool {
	if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func ValidID(s string) bool { return identifier.MatchString(s) }

func (f Field) Valid() bool {
	if !Visible(f.Label, 40) || f.Hint != "" && !Visible(f.Hint, 96) {
		return false
	}
	switch f.Type {
	case "text", "number", "secret":
		return f.Options == nil
	case "select":
		if len(f.Options) < 2 || len(f.Options) > 12 {
			return false
		}
		for i, v := range f.Options {
			if !Visible(v, 64) || slices.Contains(f.Options[:i], v) {
				return false
			}
		}
		return true
	}
	return false
}

func (f Field) Accepts(s string) bool {
	if len(s) > 8192 || !Visible(s, 8192) {
		return false
	}
	switch f.Type {
	case "number":
		return len(s) <= 64 && number.MatchString(s)
	case "select":
		return slices.Contains(f.Options, s)
	case "text":
		return len(s) <= 512
	case "secret":
		return true
	}
	return false
}

type reference struct {
	Field string `json:"field"`
}

// Envelope travels only from the local helper to the desktop.
type Envelope struct {
	Request  jsontext.Value    `json:"request"`
	Sessions map[string]string `json:"sessions"`
}

// PromptSpec describes one input request from the program itself. Match is
// a complete, literal prompt line, never a regexp or a search of the terminal.
type PromptSpec struct {
	Field string `json:"field"`
	Via   string `json:"via"`
	Match string `json:"match"`
}

type spec struct {
	Reason string  `json:"reason"`
	Fields []Field `json:"fields"`
	Target struct {
		Type    string           `json:"type"`
		Program string           `json:"program,omitempty"`
		Args    []jsontext.Value `json:"args,omitempty"`
		Stdin   jsontext.Value   `json:"stdin,omitempty"`
		Prompt  *PromptSpec      `json:"prompt,omitempty"`
		Prompts []PromptSpec     `json:"prompts,omitempty"`
		Output  string           `json:"output,omitempty"`
	} `json:"target"`
}

type Destination struct {
	Kind     string
	Position int // one-based argument or stdin line
}

type argument struct {
	literal string
	field   int // -1 for a literal
}

// Request is a validated plan. A command is an argv vector, never shell text.
// Each field has exactly one destination.
type Request struct {
	Reason         string
	Fields         []Field
	Kind           string
	Program        string
	FilteredOutput bool
	Prompt         *PromptSpec
	Prompts        []PromptSpec

	Destinations []Destination
	args         []argument
	stdin        []int
}

func (r *Request) IsSudo() bool {
	return r != nil && r.Kind == Terminal && r.Program == sudoPath
}

// ReviewStep projects the immutable plan onto exactly one live prompt.
// Immediate bindings still share one review. The desktop and host derive
// the same field from the sequence number, not from a caller-provided ID.
func (r *Request) ReviewStep(step int) *Request {
	if r.Prompt == nil && step == 0 {
		return r
	}
	if step < 0 || step >= len(r.Prompts) {
		return nil
	}
	view := *r
	view.Prompt = &r.Prompts[step]
	for i, dest := range r.Destinations {
		if dest.Position == step+1 && dest.Kind == Prompt {
			view.Fields = r.Fields[i : i+1]
			view.Destinations = r.Destinations[i : i+1]
			return &view
		}
	}
	return nil
}

// InputWindow bounds the private channel, including any successive questions.
// It does not determine how long the agent's program can run.
func (r *Request) InputWindow() time.Duration {
	return time.Duration(max(1, len(r.Prompts))) * 3 * time.Minute
}

func Parse(data []byte) (*Request, error) {
	var s spec
	if len(data) > MaxRequest || json.Unmarshal(data, &s, json.RejectUnknownMembers(true)) != nil ||
		!Visible(s.Reason, 180) || len(s.Fields) > MaxFields {
		return nil, ErrInvalid
	}
	t := s.Target
	if t.Program == "sudo" || t.Program == sudoPath {
		// sudo owns the password prompt. The request supplies only the command
		// to run, never sudo options, field labels or an alternate recipient.
		if (runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows") || t.Type != Terminal || len(t.Args) == 0 ||
			s.Fields != nil || t.Prompt != nil || t.Prompts != nil || t.Stdin != nil {
			return nil, ErrInvalid
		}
		t.Program = sudoPath
		s.Fields = []Field{{ID: "password", Label: "Password", Type: "secret"}}
		t.Prompt = &PromptSpec{Field: "password", Via: Askpass, Match: sudoPrompt}
	} else if len(s.Fields) == 0 {
		return nil, ErrInvalid
	}
	ids := map[string]int{}
	labels := map[string]bool{}
	r := &Request{Reason: s.Reason, Fields: s.Fields, Kind: t.Type, Program: t.Program, Destinations: make([]Destination, len(s.Fields))}
	for i, f := range s.Fields {
		label := strings.ToLower(f.Label)
		if !f.Valid() || !ValidID(f.ID) || f.Header != "" || labels[label] || ids[f.ID] > 0 {
			return nil, ErrInvalid
		}
		labels[label], ids[f.ID] = true, i+1
		if t.Type != Process && t.Type != Terminal && (f.Type == "secret" || f.Placeholder != "") {
			return nil, ErrInvalid
		}
		if f.Placeholder != "" && (f.Type == "secret" || !Visible(f.Placeholder, 64)) {
			return nil, ErrInvalid
		}
	}
	if t.Type == Placeholder {
		if t.Program != "" || t.Args != nil || t.Stdin != nil || t.Output != "" || t.Prompt != nil || t.Prompts != nil {
			return nil, ErrInvalid
		}
		for i := range r.Destinations {
			r.Destinations[i].Kind = Placeholder
		}
		return r, nil
	}
	if (t.Type != Process && t.Type != Terminal) || !Visible(t.Program, 512) || t.Type == Process && len(t.Args) > 32 || t.Output != "" && t.Output != "status" && t.Output != "filtered" {
		return nil, ErrInvalid
	}

	r.FilteredOutput = t.Output == "filtered" || t.Type == Terminal && t.Output == ""
	if t.Prompt != nil {
		if t.Prompts != nil {
			return nil, ErrInvalid
		}
		t.Prompts = []PromptSpec{*t.Prompt}
	}
	if t.Prompts != nil {
		if t.Type != Terminal || t.Stdin != nil || len(t.Prompts) != len(s.Fields) {
			return nil, ErrInvalid
		}
		seen := map[string]bool{}
		for step, p := range t.Prompts {
			i := ids[p.Field] - 1
			if i < 0 || r.Destinations[i].Kind != "" || (p.Via != Stdin && p.Via != Askpass) ||
				(p.Via == Askpass && s.Fields[i].Type != "secret") || !Visible(p.Match, 160) || seen[p.Match] {
				return nil, ErrInvalid
			}
			seen[p.Match] = true
			r.Destinations[i] = Destination{Kind: Prompt, Position: step + 1}
		}
		r.Prompts, r.Prompt = t.Prompts, &t.Prompts[0]
	}
	bind := func(id, kind string, pos int) int {
		i := ids[id] - 1
		if i < 0 || r.Destinations[i].Kind != "" || kind == Argument && (s.Fields[i].Type == "secret" || s.Fields[i].Placeholder != "") {
			return -1
		}
		r.Destinations[i] = Destination{kind, pos}
		return i
	}
	argLimit := 512
	if t.Type == Terminal {
		// The declaration is already bounded. Keep complete literal arguments
		// visible for review, including long paths and client options.
		argLimit = MaxRequest
	}
	for i, raw := range t.Args {
		if raw.Kind() == '"' {
			var arg string
			if json.Unmarshal(raw, &arg) != nil || !Visible(arg, argLimit) {
				return nil, ErrInvalid
			}
			// The first word is the command, never a sudo option or assignment.
			if r.IsSudo() && i == 0 && (strings.HasPrefix(arg, "-") || strings.Contains(arg, "=")) {
				return nil, ErrInvalid
			}
			r.args = append(r.args, argument{literal: arg, field: -1})
			continue
		}
		var ref reference
		if json.Unmarshal(raw, &ref, json.RejectUnknownMembers(true)) != nil {
			return nil, ErrInvalid
		}
		idx := bind(ref.Field, Argument, i+1)
		if idx < 0 {
			return nil, ErrInvalid
		}
		r.args = append(r.args, argument{field: idx})
	}
	if t.Stdin != nil {
		raw := t.Stdin
		if raw.Kind() == '{' {
			raw = append(append(jsontext.Value{'['}, raw...), ']')
		}
		var lines []reference
		if json.Unmarshal(raw, &lines, json.RejectUnknownMembers(true)) != nil || len(lines) == 0 {
			return nil, ErrInvalid
		}
		for i, ref := range lines {
			idx := bind(ref.Field, Stdin, i+1)
			if idx < 0 {
				return nil, ErrInvalid
			}
			r.stdin = append(r.stdin, idx)
		}
	}
	for _, d := range r.Destinations {
		if d.Kind == "" {
			return nil, ErrInvalid
		}
	}
	return r, nil
}

func (r *Request) UsesPlaceholder() bool {
	return slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Placeholder != "" })
}

// PreviewArgument keeps the difference between a literal (including literal
// braces) and a field reference all the way to the native renderer.
type PreviewArgument struct {
	Text    string
	IsField bool
}

func (r *Request) PreviewArguments() []PreviewArgument {
	parts := make([]PreviewArgument, len(r.args))
	for i, a := range r.args {
		if a.field < 0 {
			parts[i].Text = strconv.Quote(a.literal)
		} else {
			parts[i] = PreviewArgument{Text: "{" + r.Fields[a.field].ID + "}", IsField: true}
		}
	}
	return parts
}

// StdinIDs returns the lines in delivery order, independent of form order.
func (r *Request) StdinIDs() []string {
	ids := make([]string, len(r.stdin))
	for i, index := range r.stdin {
		ids[i] = r.Fields[index].ID
	}
	return ids
}

func (r *Request) Preview() string {
	var b strings.Builder
	for i, part := range r.PreviewArguments() {
		if i != 0 {
			b.WriteByte(' ')
		}
		b.WriteString(part.Text)
	}
	return b.String()
}

func (r *Request) Accepts(i int, s string) bool {
	if i < 0 || i >= len(r.Fields) || i >= len(r.Destinations) {
		return false
	}
	field := r.Fields[i]
	switch r.Destinations[i].Kind {
	case Argument:
		// A user answer may not turn into another option.
		return field.Placeholder == "" && field.Type != "secret" && (field.Type == "number" || !strings.HasPrefix(s, "-")) && field.Accepts(s)
	case Stdin, Prompt:
		if field.Type == "secret" {
			// Preserve leading and trailing spaces in single-line passwords.
			return len(s) > 0 && len(s) <= 8192 && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
		}
	case Placeholder:
		if field.Type == "secret" {
			return false
		}
	default:
		return false
	}
	return field.Accepts(s)
}

func (r *Request) validAnswers(values [][]byte) bool {
	if len(values) != len(r.Fields) {
		return false
	}
	for i, s := range values {
		if !r.Accepts(i, string(s)) {
			return false
		}
	}
	return true
}

func (r *Request) bind(values [][]byte) ([]string, []byte, error) {
	if (r.Kind != Process && r.Kind != Terminal) || !r.validAnswers(values) {
		return nil, nil, ErrInvalid
	}
	args := make([]string, len(r.args))
	for i, a := range r.args {
		if a.field < 0 {
			args[i] = a.literal
			continue
		}
		args[i] = string(values[a.field])
	}
	size := len(r.stdin)
	for _, i := range r.stdin {
		size += len(values[i])
	}
	input := make([]byte, 0, size)
	for _, i := range r.stdin {
		input = append(input, values[i]...)
		input = append(input, '\n')
	}
	return args, input, nil
}
