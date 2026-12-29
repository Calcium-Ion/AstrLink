package credentialbroker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

// Only this type crosses the Skill boundary. Never serialize the captured
// streams or an inspector error, even on a failed command.
type processReply struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

var ansiColor = regexp.MustCompile("\x1b" + `\[[0-9;:]*m`)

func printableOutput(raw []byte) bool {
	return utf8.Valid(raw) && bytes.IndexFunc(raw, func(r rune) bool {
		return r != '\n' && r != '\t' && r != '\r' && !unicode.IsPrint(r)
	}) < 0
}

type echoPattern struct {
	text   []byte
	marker string
}

// The locally generated replacements have no grant behind them. Even text
// and select fields are private, regardless of the current detector policy.
func outputPatterns(values [][]byte) []echoPattern {
	var patterns []echoPattern
	add := func(raw []byte, marker string) {
		if len(raw) == 0 {
			return
		}
		for _, p := range patterns {
			if bytes.Equal(p.text, raw) {
				return
			}
		}
		patterns = append(patterns, echoPattern{bytes.Clone(raw), marker})
	}
	addBase64 := func(value []byte, marker string) {
		for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			encoded := enc.AppendEncode(nil, value)
			add(encoded, marker)
			clear(encoded)
		}
	}
	for i, v := range values {
		if len(v) == 0 {
			continue
		}
		marker := newInputMarker()
		add(v, marker)
		add([]byte(url.QueryEscape(string(v))), marker)
		add([]byte(url.PathEscape(string(v))), marker)
		add([]byte(html.EscapeString(string(v))), marker)
		quoted, _ := jsontext.AppendQuote(nil, string(v))
		add(quoted[1:len(quoted)-1], marker)
		clear(quoted)
		escaped, _ := json.Marshal(string(v))
		add(escaped[1:len(escaped)-1], marker)
		clear(escaped)
		encoded := hex.AppendEncode(nil, v)
		add(encoded, marker)
		clear(encoded)
		addBase64(v, marker)
		// A common combined echo is the HTTP Basic representation of two fields.
		for j, w := range values {
			if i == j || len(w) == 0 {
				continue
			}
			pair := make([]byte, 0, len(v)+1+len(w))
			pair = append(append(append(pair, v...), ':'), w...)
			addBase64(pair, marker)
			clear(pair)
		}
	}
	return patterns
}

func foldASCII(b []byte) []byte {
	folded := bytes.Clone(b)
	for i, c := range folded {
		if c >= 'A' && c <= 'Z' {
			folded[i] = c + 'a' - 'A'
		}
	}
	return folded
}

// Find all spans before replacing any. A short value can be part of another
// input (or overlap it), and a replacement must never mask just its prefix.
func maskEchoes(data []byte, patterns []echoPattern) ([]byte, bool) {
	folded := foldASCII(data)
	defer clear(folded)
	type span struct {
		end    int
		marker string
	}
	hits := make([]span, len(data))
	for _, p := range patterns {
		for start := 0; start < len(data); {
			i := bytes.Index(folded[start:], p.text)
			if i < 0 {
				break
			}
			at := start + i
			if end := at + len(p.text); end > hits[at].end {
				hits[at] = span{end, p.marker}
			}
			start = at + 1
		}
	}
	var out bytes.Buffer
	for i := 0; i < len(data); {
		hit := hits[i]
		if hit.end == 0 {
			out.WriteByte(data[i])
			i++
		} else {
			out.WriteString(hit.marker)
			for i++; i < hit.end; i++ {
				hit.end = max(hit.end, hits[i].end)
			}
		}
		if out.Len() > agentinput.MaxOutput {
			clear(out.Bytes())
			return nil, false
		}
	}
	return out.Bytes(), true
}

func (b *Broker) filterProcessOutput(ctx context.Context, result agentinput.Result, values [][]byte) processReply {
	reply := processReply{ExitCode: result.ExitCode, Output: "blocked"}
	if result.Overflow {
		reply.Output = "too_large"
		return reply
	}
	if b.inspect == nil || ctx.Err() != nil {
		return reply
	}
	patterns := outputPatterns(values)
	for i, p := range patterns {
		patterns[i].text = foldASCII(p.text)
		clear(p.text)
		defer clear(patterns[i].text)
	}
	var outputs [2]string
	for i, raw := range [][]byte{result.Stdout, result.Stderr} {
		if len(raw) == 0 {
			continue
		}
		clean := ansiColor.ReplaceAll(raw, nil)
		defer clear(clean)
		if !printableOutput(clean) {
			reply.Output = "unsupported"
			return reply
		}
		masked, ok := maskEchoes(clean, patterns)
		if !ok {
			reply.Output = "too_large"
			return reply
		}
		defer clear(masked)
		checked, err := b.inspect(ctx, masked)
		defer clear(checked)
		if err != nil || ctx.Err() != nil || len(checked) == 0 || len(checked) > agentinput.MaxOutput || !printableOutput(checked) {
			return reply
		}
		outputs[i] = string(checked)
	}
	// Inspect both channels again after policy processing. Fail closed if the
	// policy produced an input or a match straddles the stream boundary.
	joined := foldASCII([]byte(strings.Join(outputs[:], "")))
	defer clear(joined)
	// Check user content, not random digits or letters in our own markers.
	// A NUL is impossible in a validated field or the printable result.
	var previous string
	for _, p := range patterns {
		if p.marker == previous {
			continue
		}
		previous = p.marker
		token := []byte(strings.ToLower(p.marker))
		for pos := bytes.Index(joined, token); pos >= 0; pos = bytes.Index(joined, token) {
			clear(joined[pos : pos+len(token)])
		}
	}
	for _, p := range patterns {
		if bytes.Contains(joined, p.text) {
			return reply
		}
	}
	reply.Output, reply.Stdout, reply.Stderr = "filtered", outputs[0], outputs[1]
	return reply
}
