package systemprompt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf16"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/jsonedit"
)

// claudeFingerprintSalt is the fixed salt Claude Code prepends before sampling
// UTF-16 code units at indices 4, 7, and 20 of the first user message text and
// the client semver to form the 3-hex fp3 suffix on cc_version.
const claudeFingerprintSalt = "59cf53e54c78"

// IsStandaloneClaudeAttribution reports whether text holds only Claude Code's
// protocol billing attribution line (with optional surrounding blank lines),
// carrying no user or system instructions.
func IsStandaloneClaudeAttribution(text string) bool {
	trimmed := strings.TrimLeft(text, " \t")
	if len(trimmed) < len(ClaudeCodeAttributionPrefix) ||
		!strings.EqualFold(trimmed[:len(ClaudeCodeAttributionPrefix)], ClaudeCodeAttributionPrefix) {
		return false
	}
	if end := strings.IndexAny(trimmed, "\r\n"); end >= 0 {
		return strings.TrimSpace(trimmed[end:]) == ""
	}
	return true
}

// RefreshClaudeBillingFingerprint updates the 3-hex fp3 suffix of
// cc_version=<semver>.<fp3> in an Anthropic Messages system billing header
// when a body rewrite (such as privacy redaction or a request plugin) altered
// the user text that originally produced fp3.
//
// It leaves after untouched unless:
//   - protocol is ProtocolAnthropicMessages,
//   - the opening system text carries x-anthropic-billing-header with
//     cc_version=<semver>.<3hex>,
//   - that original fp3 matches a user text in before, and
//   - the corresponding user text in after changed and produces a new fp3.
//
// Requiring a match against before keeps unmodified turns byte-for-byte
// identical and never synthesizes a valid fingerprint for requests whose
// original fp3 did not verify.
func RefreshClaudeBillingFingerprint(protocol contract.ProtocolID, before, after []byte) ([]byte, bool, error) {
	if protocol != contract.ProtocolAnthropicMessages ||
		len(before) == 0 || len(after) == 0 || bytes.Equal(before, after) {
		return after, false, nil
	}
	target, ok := locateClaudeBillingVersion(after)
	if !ok {
		return after, false, nil
	}
	beforeMessages := ojson.GetBytes(before, "messages")
	afterMessages := ojson.GetBytes(after, "messages")
	if !beforeMessages.IsArray() || !afterMessages.IsArray() {
		return after, false, nil
	}
	matched, ok := matchClaudeFingerprintSource(beforeMessages.Array(), target.semver, target.fp3)
	if !ok {
		return after, false, nil
	}
	afterText, ok := readUserTextAt(afterMessages.Array(), matched.msgIndex, matched.blockIndex)
	if !ok {
		return after, false, nil
	}
	if matched.stripped {
		afterText = stripLeadingSystemReminders(afterText)
	}
	if afterText == matched.beforeText {
		return after, false, nil
	}
	nextFP3 := claudeBillingFingerprint(afterText, target.semver)
	if nextFP3 == target.fp3 {
		return after, false, nil
	}
	updatedText := target.text[:target.fpStart] + nextFP3 + target.text[target.fpEnd:]
	updated, err := jsonedit.Set(after, target.path, updatedText)
	if err != nil {
		return nil, false, err
	}
	return updated, true, nil
}

type billingVersionLocation struct {
	path    string
	text    string
	semver  string
	fp3     string
	fpStart int
	fpEnd   int
}

func locateClaudeBillingVersion(body []byte) (billingVersionLocation, bool) {
	system := ojson.GetBytes(body, "system")
	var path, text string
	switch {
	case system.Type == ojson.String:
		path = "system"
		text = system.Str
	case system.IsArray():
		elements := system.Array()
		if len(elements) == 0 {
			return billingVersionLocation{}, false
		}
		first := elements[0]
		switch {
		case first.Type == ojson.String:
			path = "system.0"
			text = first.Str
		case first.IsObject():
			if kind := first.Get("type"); kind.Exists() && kind.Str != "text" {
				return billingVersionLocation{}, false
			}
			field := first.Get("text")
			if field.Type != ojson.String {
				return billingVersionLocation{}, false
			}
			path = "system.0.text"
			text = field.Str
		default:
			return billingVersionLocation{}, false
		}
	default:
		return billingVersionLocation{}, false
	}

	lineEnd := strings.IndexAny(text, "\r\n")
	if lineEnd < 0 {
		lineEnd = len(text)
	}
	firstLine := text[:lineEnd]
	trimmed := strings.TrimLeft(firstLine, " \t")
	if len(trimmed) < len(ClaudeCodeAttributionPrefix) ||
		!strings.EqualFold(trimmed[:len(ClaudeCodeAttributionPrefix)], ClaudeCodeAttributionPrefix) {
		return billingVersionLocation{}, false
	}
	semver, fp3, fpStart, fpEnd, ok := parseBillingCCVersion(firstLine)
	if !ok {
		return billingVersionLocation{}, false
	}
	return billingVersionLocation{
		path:    path,
		text:    text,
		semver:  semver,
		fp3:     fp3,
		fpStart: fpStart,
		fpEnd:   fpEnd,
	}, true
}

// parseBillingCCVersion finds cc_version=<major>.<minor>.<patch>.<3hex> in a
// billing attribution line and returns the semver, fp3, and the byte span of
// fp3 within line.
func parseBillingCCVersion(line string) (semver, fp3 string, fpStart, fpEnd int, ok bool) {
	const key = "cc_version="
	lower := strings.ToLower(line)
	offset := 0
	for {
		idx := strings.Index(lower[offset:], key)
		if idx < 0 {
			return "", "", 0, 0, false
		}
		pos := offset + idx
		if pos > 0 {
			prev := line[pos-1]
			if prev != ' ' && prev != '\t' && prev != ';' && prev != ':' {
				offset = pos + len(key)
				continue
			}
		}
		valStart := pos + len(key)
		valEnd := valStart
		for valEnd < len(line) && line[valEnd] != ';' && line[valEnd] != ' ' && line[valEnd] != '\t' {
			valEnd++
		}
		val := line[valStart:valEnd]
		dot := strings.LastIndexByte(val, '.')
		if dot <= 0 {
			return "", "", 0, 0, false
		}
		ver := val[:dot]
		fp := val[dot+1:]
		if !isThreePartSemver(ver) || !isLowerHex3(fp) {
			return "", "", 0, 0, false
		}
		return ver, fp, valStart + dot + 1, valEnd, true
	}
}

func isThreePartSemver(value string) bool {
	parts := 0
	digits := 0
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= '0' && c <= '9' {
			digits++
			continue
		}
		if c == '.' && digits > 0 {
			parts++
			digits = 0
			continue
		}
		return false
	}
	return parts == 2 && digits > 0
}

func isLowerHex3(value string) bool {
	if len(value) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

type userTextCandidate struct {
	msgIndex   int
	blockIndex int // -1 when message content is a bare string
	beforeText string
	stripped   bool
}

func matchClaudeFingerprintSource(messages []ojson.Result, semver, wantFP3 string) (userTextCandidate, bool) {
	var firstPrimary, firstFallback, laterPrimary, laterFallback []userTextCandidate
	firstUserMsg := -1

	appendCandidate := func(dst *[]userTextCandidate, msgIndex, blockIndex int, text string) {
		*dst = append(*dst, userTextCandidate{
			msgIndex:   msgIndex,
			blockIndex: blockIndex,
			beforeText: text,
		})
		if stripped := stripLeadingSystemReminders(text); stripped != text {
			*dst = append(*dst, userTextCandidate{
				msgIndex:   msgIndex,
				blockIndex: blockIndex,
				beforeText: stripped,
				stripped:   true,
			})
		}
	}

	for msgIndex, message := range messages {
		if !message.IsObject() || message.Get("role").Str != "user" {
			continue
		}
		if firstUserMsg < 0 {
			firstUserMsg = msgIndex
		}
		isFirst := msgIndex == firstUserMsg
		primary := &laterPrimary
		fallback := &laterFallback
		if isFirst {
			primary = &firstPrimary
			fallback = &firstFallback
		}
		content := message.Get("content")
		switch {
		case content.Type == ojson.String:
			if isSyntheticWrapperOnly(content.Str) {
				appendCandidate(fallback, msgIndex, -1, content.Str)
			} else {
				appendCandidate(primary, msgIndex, -1, content.Str)
			}
		case content.IsArray():
			for blockIndex, block := range content.Array() {
				text, ok := userBlockText(block)
				if !ok || text == "" {
					continue
				}
				if isSyntheticWrapperOnly(text) {
					appendCandidate(fallback, msgIndex, blockIndex, text)
				} else {
					appendCandidate(primary, msgIndex, blockIndex, text)
				}
			}
		}
	}

	for _, group := range [4][]userTextCandidate{firstPrimary, firstFallback, laterPrimary, laterFallback} {
		for _, candidate := range group {
			if claudeBillingFingerprint(candidate.beforeText, semver) == wantFP3 {
				return candidate, true
			}
		}
	}
	return userTextCandidate{}, false
}

func readUserTextAt(messages []ojson.Result, msgIndex, blockIndex int) (string, bool) {
	if msgIndex < 0 || msgIndex >= len(messages) {
		return "", false
	}
	message := messages[msgIndex]
	if !message.IsObject() || message.Get("role").Str != "user" {
		return "", false
	}
	content := message.Get("content")
	if blockIndex < 0 {
		return content.Str, content.Type == ojson.String
	}
	if !content.IsArray() {
		return "", false
	}
	blocks := content.Array()
	if blockIndex >= len(blocks) {
		return "", false
	}
	return userBlockText(blocks[blockIndex])
}

func userBlockText(block ojson.Result) (string, bool) {
	if block.Type == ojson.String {
		return block.Str, true
	}
	if !block.IsObject() {
		return "", false
	}
	if block.Get("type").Str != "text" {
		return "", false
	}
	text := block.Get("text")
	return text.Str, text.Type == ojson.String
}

// isSyntheticWrapperOnly reports whether text contains only Claude Code
// wrapper blocks (<system-reminder> or <local-command-caveat>) that Claude
// Code skips when selecting the first user text for fp3.
func isSyntheticWrapperOnly(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	rest := stripTaggedBlocks(trimmed, "<system-reminder>", "</system-reminder>")
	rest = stripTaggedBlocks(rest, "<local-command-caveat>", "</local-command-caveat>")
	return strings.TrimSpace(rest) == ""
}

func stripLeadingSystemReminders(text string) string {
	rest := text
	for {
		trimmed := strings.TrimLeft(rest, " \t\r\n")
		if len(trimmed) < len("<system-reminder>") ||
			!strings.EqualFold(trimmed[:len("<system-reminder>")], "<system-reminder>") {
			if rest == text {
				return text
			}
			return trimmed
		}
		lower := strings.ToLower(trimmed)
		closeIdx := strings.Index(lower, "</system-reminder>")
		if closeIdx < 0 {
			if rest == text {
				return text
			}
			return trimmed
		}
		rest = trimmed[closeIdx+len("</system-reminder>"):]
	}
}

func stripTaggedBlocks(text, openTag, closeTag string) string {
	var b strings.Builder
	remaining := text
	for {
		lower := strings.ToLower(remaining)
		start := strings.Index(lower, openTag)
		if start < 0 {
			b.WriteString(remaining)
			return b.String()
		}
		end := strings.Index(lower[start+len(openTag):], closeTag)
		if end < 0 {
			b.WriteString(remaining)
			return b.String()
		}
		b.WriteString(remaining[:start])
		remaining = remaining[start+len(openTag)+end+len(closeTag):]
	}
}

// claudeBillingFingerprint computes Claude Code's 3-hex SHA-256 fingerprint
// using UTF-16 code-unit indexing (indices 4, 7, 20; '0' when out of bounds).
func claudeBillingFingerprint(text, semver string) string {
	units := utf16.Encode([]rune(text))
	var b strings.Builder
	b.Grow(len(claudeFingerprintSalt) + 9 + len(semver))
	b.WriteString(claudeFingerprintSalt)
	for _, index := range [3]int{4, 7, 20} {
		if index < len(units) {
			b.WriteRune(rune(units[index]))
		} else {
			b.WriteByte('0')
		}
	}
	b.WriteString(semver)
	sum := sha256.Sum256([]byte(b.String()))
	var out [4]byte
	hex.Encode(out[:], sum[:2])
	return string(out[:3])
}
