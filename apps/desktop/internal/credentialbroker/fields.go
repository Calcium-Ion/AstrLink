package credentialbroker

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const (
	reasonHeader = "X-AstrLink-Reason"
	fieldsHeader = "X-AstrLink-Fields"
	switchHeader = "X-AstrLink-Switch-Account"
	reuseHeader  = "X-AstrLink-Reuse"
	refHeader    = "X-AstrLink-Reuse-Ref"
)

// Descriptors are untrusted display text plus a constrained destination.
// They never carry defaults, executable content, vault selectors or answers.
type InputField = agentinput.Field

type requestForm struct {
	switchAccount bool
	reuseRef      string
	reusePath     string
	reason        string
	fields        []InputField
}

func visibleText(s string, limit int) bool { return agentinput.Visible(s, limit) }

var (
	refPattern  = regexp.MustCompile(`^alr_[A-Z2-7]{26,64}$`)
	headerName  = regexp.MustCompile(`^X-[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)
	numberValue = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

// Keep the local namespace, HTTP control, routing, client identity and
// authentication headers under native control. Custom values go in service
// headers only, never in a URL or a caller-selected request body.
func serviceHeader(name string) bool {
	switch name {
	case "Stripe-Account", "Openai-Organization", "Openai-Project":
		return true
	}
	if len(name) > 64 || !headerName.MatchString(name) {
		return false
	}
	for _, prefix := range []string{"X-Astrlink", "X-Forward", "X-Original", "X-Rewrite", "X-Proxy", "X-Real", "X-Client-Ip", "X-Remote", "X-Envoy", "X-Http", "X-Method", "X-Override", "X-Host", "X-Url", "X-Route", "X-Accel", "X-User-Agent", "X-Powered-By", "X-Via", "X-Requested-With", "X-Request-Id", "X-Authorization", "X-Cookie"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return !strings.Contains(name, "-Override") && name != "X-Api-Key"
}

func parseForm(h http.Header, scheme string) (requestForm, string) {
	reason := h.Get(reasonHeader)
	if len(h.Values(reasonHeader)) != 1 || !visibleText(reason, 180) {
		return requestForm{}, "reason_required"
	}
	switches := h.Values(switchHeader)
	if len(switches) > 1 || len(switches) == 1 && switches[0] != "true" {
		return requestForm{}, "invalid_account_switch"
	}
	form := requestForm{reason: reason, switchAccount: len(switches) == 1}
	if refs := h.Values(reuseHeader); len(refs) != 0 {
		if len(refs) != 1 || form.switchAccount || !refPattern.MatchString(refs[0]) {
			return requestForm{}, "invalid_reuse"
		}
		form.reuseRef = refs[0]
	}
	raw := h.Values(fieldsHeader)
	if len(raw) == 0 && scheme != "fields" {
		return form, ""
	}
	if len(raw) != 1 || len(raw[0]) > 4096 || json.Unmarshal([]byte(raw[0]), &form.fields, json.RejectUnknownMembers(true)) != nil || len(form.fields) == 0 || len(form.fields) > agentinput.MaxFields {
		return requestForm{}, "invalid_fields"
	}
	headers := map[string]bool{}
	labels := map[string]bool{}
	for i := range form.fields {
		f := &form.fields[i]
		f.Header = http.CanonicalHeaderKey(f.Header)
		label := strings.ToLower(f.Label)
		if !f.Valid() || f.ID != "" || f.Placeholder != "" || !serviceHeader(f.Header) || headers[f.Header] || labels[label] {
			return requestForm{}, "invalid_fields"
		}
		headers[f.Header], labels[label] = true, true
	}
	return form, ""
}

// A binding identifies where an answer goes and how it was validated.
// The original input index only maps the window's order to the cache's
// canonical header order. It is deliberately excluded from the digest.
type fieldBinding struct {
	Header  string
	Type    string
	Options []string
	input   int
}

func (f requestForm) bindings() ([]fieldBinding, [32]byte) {
	if len(f.fields) == 0 {
		return nil, [32]byte{}
	}
	bindings := make([]fieldBinding, len(f.fields))
	for i, field := range f.fields {
		options := slices.Clone(field.Options)
		slices.Sort(options)
		bindings[i] = fieldBinding{Header: field.Header, Type: field.Type, Options: options, input: i}
	}
	slices.SortFunc(bindings, func(a, b fieldBinding) int { return strings.Compare(a.Header, b.Header) })
	// All strings have passed parseForm's UTF-8 and schema checks. Neither
	// the reason nor the labels/hints are authority to access a credential.
	schema, _ := json.Marshal(bindings)
	return bindings, sha256.Sum256(schema)
}

func (d decision) clearInputs() {
	clear(d.secret)
	for _, value := range d.values {
		clear(value)
	}
}

func containsInput(data, value []byte) bool {
	if len(value) == 0 {
		return false
	}
	if bytes.Contains(data, value) {
		return true
	}
	quoted, _ := jsontext.AppendQuote(nil, string(value))
	defer clear(quoted)
	return bytes.Contains(data, quoted[1:len(quoted)-1])
}

// InputIssue identifies a concrete validation issue on a prompt field so the
// native form can highlight the exact input and offer one-click whitespace or
// prefix cleanup without silently mutating user secrets.
type InputIssue string

const (
	IssueNone                      InputIssue = ""
	IssueEmpty                     InputIssue = "empty"
	IssueWhitespace                InputIssue = "whitespace"
	IssueBearerPrefix              InputIssue = "bearer_prefix"
	IssueBearerPrefixAndWhitespace InputIssue = "bearer_prefix_whitespace"
	IssueLeadingDash               InputIssue = "leading_dash"
	IssueInvalidChars              InputIssue = "invalid_chars"
	IssueInvalidNumber             InputIssue = "invalid_number"
	IssueInvalidOption             InputIssue = "invalid_option"
	IssueTooLong                   InputIssue = "too_long"
)

// CanFix reports whether explicit one-click cleanup can normalize the issue.
func (i InputIssue) CanFix() bool {
	return i == IssueWhitespace || i == IssueBearerPrefix || i == IssueBearerPrefixAndWhitespace
}

func hasBearerPrefix(trimmed string) bool {
	return len(trimmed) > 7 && strings.EqualFold(trimmed[:6], "bearer") && (trimmed[6] == ' ' || trimmed[6] == '\t')
}

// DiagnoseUsername validates a Basic authentication username.
func DiagnoseUsername(value string) InputIssue {
	if value == "" {
		return IssueEmpty
	}
	if len(value) > 512 {
		return IssueTooLong
	}
	if strings.ContainsAny(value, ":\r\n\x00") {
		return IssueInvalidChars
	}
	return IssueNone
}

// DiagnoseSecret validates a bearer, api-key or basic password value.
func DiagnoseSecret(scheme, value string) InputIssue {
	if value == "" {
		return IssueEmpty
	}
	if len(value) > maxKeyBytes {
		return IssueTooLong
	}
	switch scheme {
	case "bearer":
		hasWS := strings.ContainsAny(value, "\r\n") || strings.TrimSpace(value) != value
		trimmed := strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(value))
		hasPrefix := hasBearerPrefix(trimmed)
		if hasPrefix && hasWS {
			return IssueBearerPrefixAndWhitespace
		}
		if hasPrefix {
			return IssueBearerPrefix
		}
		if hasWS {
			return IssueWhitespace
		}
		if !validSecret(scheme, []byte(value)) {
			return IssueInvalidChars
		}
	case "api-key":
		if strings.ContainsAny(value, "\r\n") || strings.TrimSpace(value) != value {
			return IssueWhitespace
		}
		if !validSecret(scheme, []byte(value)) {
			return IssueInvalidChars
		}
	case "basic":
		if strings.ContainsAny(value, "\r\n") {
			return IssueWhitespace
		}
		if !validSecret(scheme, []byte(value)) {
			return IssueInvalidChars
		}
	}
	return IssueNone
}

func validCommandSecret(value string) bool {
	return len(value) > 0 && len(value) <= maxKeyBytes && utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\r\n")
}

func (v BrokerApproval) destinationKind(index int) string {
	if v.RemoteCommand != nil && index >= 0 && index < len(v.RemoteCommand.Destinations) {
		return v.RemoteCommand.Destinations[index].Kind
	}
	if v.Input != nil && index >= 0 && index < len(v.Input.Destinations) {
		return v.Input.Destinations[index].Kind
	}
	return ""
}

// DiagnoseField applies the same destination rules to local and remote input.
func (v BrokerApproval) DiagnoseField(index int, value string) InputIssue {
	if v.IsProtected(index) {
		return IssueNone
	}
	return diagnoseField(v.destinationKind(index), v.Fields[index], value)
}

func DiagnoseField(input *agentinput.Request, index int, field InputField, value string) InputIssue {
	return diagnoseField(BrokerApproval{Input: input}.destinationKind(index), field, value)
}

func diagnoseField(dest string, field InputField, value string) InputIssue {
	if field.Placeholder != "" {
		return IssueNone
	}
	if value == "" {
		return IssueEmpty
	}
	if field.Type == "select" {
		if !slices.Contains(field.Options, value) {
			return IssueInvalidOption
		}
		return IssueNone
	}
	if dest != "" {
		if (dest == agentinput.Stdin || dest == agentinput.Prompt) && field.Type == "secret" {
			// Single-line passwords preserve leading/trailing spaces.
			if len(value) > maxKeyBytes {
				return IssueTooLong
			}
			if strings.ContainsAny(value, "\r\n") {
				return IssueWhitespace
			}
			if !validCommandSecret(value) {
				return IssueInvalidChars
			}
			return IssueNone
		}
		if dest == agentinput.Argument && field.Type != "number" && strings.HasPrefix(value, "-") {
			return IssueLeadingDash
		}
	}
	if strings.ContainsAny(value, "\r\n") || strings.TrimSpace(value) != value {
		return IssueWhitespace
	}
	limit := maxKeyBytes
	switch field.Type {
	case "number":
		limit = 64
	case "text":
		limit = 512
	}
	if len(value) > limit {
		return IssueTooLong
	}
	if !visibleText(value, maxKeyBytes) {
		return IssueInvalidChars
	}
	if field.Type == "number" && !numberValue.MatchString(value) {
		return IssueInvalidNumber
	}
	return IssueNone
}

// CleanSecret strips line breaks and, for token schemes, surrounding whitespace
// and a redundant "Bearer " prefix. Only call on explicit user action.
func CleanSecret(scheme, value string) string {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(value)
	if scheme == "basic" {
		return cleaned
	}
	cleaned = strings.TrimSpace(cleaned)
	if scheme == "bearer" && hasBearerPrefix(cleaned) {
		cleaned = strings.TrimSpace(cleaned[6:])
	}
	return cleaned
}

// CleanFieldValue strips line breaks and, unless the destination preserves
// password spaces, surrounding whitespace on explicit user action.
func (v BrokerApproval) CleanFieldValue(index int, value string) string {
	return cleanFieldValue(v.destinationKind(index), v.Fields[index], value)
}

func CleanFieldValue(input *agentinput.Request, index int, field InputField, value string) string {
	return cleanFieldValue(BrokerApproval{Input: input}.destinationKind(index), field, value)
}

func cleanFieldValue(dest string, field InputField, value string) string {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(value)
	if (dest == agentinput.Stdin || dest == agentinput.Prompt) && field.Type == "secret" {
		return cleaned
	}
	return strings.TrimSpace(cleaned)
}
