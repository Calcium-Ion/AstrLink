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
	"unicode"
	"unicode/utf8"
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
type InputField struct {
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Header  string   `json:"header"`
	Hint    string   `json:"hint,omitempty"`
	Options []string `json:"options,omitempty"`
}

type requestForm struct {
	switchAccount bool
	reuseRef      string
	reusePath     string
	reason        string
	fields        []InputField
}

func visibleText(s string, limit int) bool {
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
	if len(raw) != 1 || len(raw[0]) > 4096 || json.Unmarshal([]byte(raw[0]), &form.fields, json.RejectUnknownMembers(true)) != nil || len(form.fields) == 0 || len(form.fields) > 6 {
		return requestForm{}, "invalid_fields"
	}
	headers := map[string]bool{}
	labels := map[string]bool{}
	for i := range form.fields {
		f := &form.fields[i]
		f.Header = http.CanonicalHeaderKey(f.Header)
		label := strings.ToLower(f.Label)
		if !visibleText(f.Label, 40) || f.Hint != "" && !visibleText(f.Hint, 96) || !serviceHeader(f.Header) || headers[f.Header] || labels[label] {
			return requestForm{}, "invalid_fields"
		}
		headers[f.Header], labels[label] = true, true
		switch f.Type {
		case "text", "secret", "number":
			if f.Options != nil {
				return requestForm{}, "invalid_fields"
			}
		case "select":
			if len(f.Options) < 2 || len(f.Options) > 12 {
				return requestForm{}, "invalid_fields"
			}
			for j, value := range f.Options {
				if !visibleText(value, 64) || slices.Contains(f.Options[:j], value) {
					return requestForm{}, "invalid_fields"
				}
			}
		default:
			return requestForm{}, "invalid_fields"
		}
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

func (f InputField) accepts(value string) bool {
	if len(value) > maxKeyBytes || !visibleText(value, maxKeyBytes) {
		return false
	}
	switch f.Type {
	case "number":
		return len(value) <= 64 && numberValue.MatchString(value)
	case "select":
		return slices.Contains(f.Options, value)
	case "text":
		return len(value) <= 512
	case "secret":
		return true
	}
	return false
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
