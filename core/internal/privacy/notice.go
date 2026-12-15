package privacy

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/systemprompt"
)

// The placeholder notices explain the token placeholder convention to the model.
//
// They are only needed for token-shaped placeholders. A natural stand-in is
// already a well-formed value of its type, so a model copies it verbatim
// without being told; an opaque marker is out-of-distribution text that models
// otherwise paraphrase, reformat, or refuse.
//
// Each variant states what actually happens to a marker written into a tool
// call, because a model told to report hidden values as unavailable refuses
// tasks the restore path would have completed. The restored variant also keeps
// secret markers out of replies: response restore would print the secret into
// the user's chat, where repeating it serves nothing. The notes deliberately
// carry no mapping: sending the originals alongside the placeholders would
// defeat the redaction entirely.
const placeholderNoticePrefix = "Some values in this conversation were replaced by " +
	"redaction markers of the form <PRIVATE_KIND_hex> or <SECRET_hex>. Treat each " +
	"marker as an opaque literal: copy it character for character when you need to " +
	"refer to it, never alter or invent one, and never guess the value behind it. "

const placeholderNoticeRestored = placeholderNoticePrefix +
	"Markers in tool-call arguments are replaced with the original values before the " +
	"tool runs, so write the marker exactly where the value belongs and perform any " +
	"encoding, hashing, or other transformation inside the tool. Replies are restored " +
	"the same way, so a <SECRET_hex> marker in a reply prints the secret: keep secret " +
	"markers out of replies unless the user asks for the literal value, and name the " +
	"secret instead."

const placeholderNoticeUnrestored = placeholderNoticePrefix +
	"Markers in tool-call arguments are not replaced with the original values, so " +
	"do not write a marker into a file, command, or request that needs the real " +
	"value; say that the value is hidden by local privacy settings instead."

// placeholderNoticeText selects the variant matching the effective tool
// argument restore setting.
func placeholderNoticeText(restoreToolArguments bool) string {
	if restoreToolArguments {
		return placeholderNoticeRestored
	}
	return placeholderNoticeUnrestored
}

// injectPlaceholderNotice prepends the convention note to the protocol's system
// instruction channel, after any official client identity that opens it. It
// reports whether the document was modified.
func injectPlaceholderNotice(document *jsonDocument, protocol contract.ProtocolID, notice string) (bool, error) {
	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		// A client may replay the notice in input after converting protocols.
		if messagesContainNotice(ojson.GetBytes(document.body, "input")) ||
			contentContainsNotice(ojson.GetBytes(document.body, "instructions")) {
			return false, nil
		}
	case contract.ProtocolAnthropicMessages:
		if contentContainsNotice(ojson.GetBytes(document.body, "system")) {
			return false, nil
		}
	case contract.ProtocolOpenAIChat:
		if messagesContainNotice(ojson.GetBytes(document.body, "messages")) {
			return false, nil
		}
	case contract.ProtocolGoogleGenerateContent:
		if contentContainsNotice(ojson.GetBytes(document.body, "systemInstruction.parts")) ||
			contentContainsNotice(ojson.GetBytes(document.body, "system_instruction.parts")) {
			return false, nil
		}
	default:
		// A raw completion has no system channel, and prefixing the prompt would
		// change what the model is asked to continue.
		return false, nil
	}
	updated, changed, err := systemprompt.Prepend(protocol, document.body, notice)
	if err != nil {
		return false, err
	}
	document.body = updated
	return changed, nil
}

// placeholderSkillName is the agent skill that teaches the same convention in
// more depth. A host that already lists it does not need the notice.
const placeholderSkillName = "redaction-placeholders"

// placeholderSkillListed reports whether the host already offers the
// placeholder skill. Most clients only use system/developer channels; DeepSeek
// Harness emits its skill catalog as a standalone user-role <system-reminder>.
func placeholderSkillListed(client contract.ClientType, protocol contract.ProtocolID, body []byte) bool {
	dsh := client == contract.ClientDeepSeekHarness
	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		if instructions := ojson.GetBytes(body, "instructions"); instructions.Type == ojson.String && skillListingNames(instructions.Str) {
			return true
		}
		input := ojson.GetBytes(body, "input")
		return systemMessagesListSkill(input) || dsh && dshMessagesListSkill(body, input, "content", true)
	case contract.ProtocolAnthropicMessages:
		// Claude Code sends its catalogue as a system-role message after the
		// first user turn rather than in the top-level system prompt.
		if contentListsSkill(ojson.GetBytes(body, "system")) {
			return true
		}
		messages := ojson.GetBytes(body, "messages")
		return systemMessagesListSkill(messages) || dsh && dshMessagesListSkill(body, messages, "content", false)
	case contract.ProtocolOpenAIChat:
		messages := ojson.GetBytes(body, "messages")
		return systemMessagesListSkill(messages) || dsh && dshMessagesListSkill(body, messages, "content", false)
	case contract.ProtocolGoogleGenerateContent:
		return contentListsSkill(ojson.GetBytes(body, "systemInstruction.parts")) ||
			dsh && dshMessagesListSkill(body, ojson.GetBytes(body, "contents"), "parts", false)
	default:
		return false
	}
}

var dshSkillCatalogIntros = []string{
	"A skill is a reusable set of task-specific instructions. The following skills are available in this session:",
	"No skills could be confirmed in this discovery attempt.",
	"The available skill catalog changed. This complete catalog replaces every earlier available-skills list in this session:",
	"Skill discovery is incomplete. This catalog of currently available skills replaces every earlier available-skills list in this session:",
}

// dshMessagesListSkill scans DeepSeek Harness user text blocks in history order
// so later replacement catalogs (including empty ones) supersede earlier ones.
func dshMessagesListSkill(body []byte, messages ojson.Result, field string, responses bool) bool {
	if !bytes.Contains(body, []byte("available_skills")) || !messages.IsArray() {
		return false
	}
	listed := false
	for _, item := range messages.Array() {
		if item.Get("role").Str != "user" {
			continue
		}
		if responses {
			if itemType := item.Get("type").Str; itemType != "" && itemType != "message" {
				continue
			}
		}
		content := item.Get(field)
		if field == "content" && content.Type == ojson.String {
			if hasSkill, ok := dshSkillCatalogListsSkill(content.Str); ok {
				listed = hasSkill
			}
			continue
		}
		if !content.IsArray() {
			continue
		}
		for _, block := range content.Array() {
			if field == "parts" {
				if block.Get("thought").Bool() || block.Get("functionResponse").Exists() || block.Get("function_response").Exists() {
					continue
				}
			} else if t := block.Get("type").Str; t != "text" && (!responses || t != "input_text") {
				continue
			}
			if text := block.Get("text"); text.Type == ojson.String {
				if hasSkill, ok := dshSkillCatalogListsSkill(text.Str); ok {
					listed = hasSkill
				}
			}
		}
	}
	return listed
}

func dshSkillCatalogListsSkill(text string) (listed bool, ok bool) {
	const openTag, closeTag = "<system-reminder>\n", "\n</system-reminder>"
	inner, ok := strings.CutPrefix(text, openTag)
	if !ok {
		return false, false
	}
	inner, ok = strings.CutSuffix(inner, closeTag)
	if !ok {
		return false, false
	}
	if strings.Contains(inner, "<system-reminder>") || strings.Contains(inner, "</system-reminder>") {
		return false, false
	}
	rest := ""
	for _, intro := range dshSkillCatalogIntros {
		if after, matched := strings.CutPrefix(inner, intro+"\n\n<available_skills>\n"); matched {
			rest = after
			break
		}
	}
	if rest == "" {
		return false, false
	}
	entries, after, found := strings.Cut(rest, "</available_skills>\n\n")
	if !found || after == "" || (entries != "" && !strings.HasSuffix(entries, "\n")) ||
		strings.Contains(entries, "<available_skills>") || strings.Contains(entries, "</available_skills>") ||
		strings.Contains(after, "<available_skills>") || strings.Contains(after, "</available_skills>") {
		return false, false
	}
	for line := range strings.Lines(entries) {
		if strings.HasPrefix(line, "- `"+placeholderSkillName+"`:") {
			return true, true
		}
	}
	return false, true
}

func systemMessagesListSkill(messages ojson.Result) bool {
	if messages.IsArray() {
		for _, message := range messages.Array() {
			role := message.Get("role").Str
			if (role == "system" || role == "developer") && contentListsSkill(message.Get("content")) {
				return true
			}
		}
	}
	return false
}

func contentListsSkill(content ojson.Result) bool {
	if content.Type == ojson.String {
		return skillListingNames(content.Str)
	}
	if content.IsArray() {
		for _, block := range content.Array() {
			if text := block.Get("text"); text.Type == ojson.String && skillListingNames(text.Str) {
				return true
			}
		}
	}
	return false
}

// skillListingNames matches the skill catalogue a host renders into its system
// prompt, not a bare mention of the name:
//   - Pi renders an <available_skills> block with one <name> element per skill.
//   - Codex renders a <skills_instructions> block with one "- name: …" line per
//     skill.
//   - Claude Code renders "- name: …" lines after a fixed heading, ending at a
//     blank line.
func skillListingNames(text string) bool {
	return anyTaggedBlock(text, "<available_skills>", "</available_skills>", func(block string) bool {
		return strings.Contains(block, "<name>"+placeholderSkillName+"</name>")
	}) || anyTaggedBlock(text, "<skills_instructions>", "</skills_instructions>", bulletListsSkill) ||
		anyTaggedBlock(text, "The following skills are available for use with the Skill tool:\n\n", "\n\n", bulletListsSkill)
}

// anyTaggedBlock reports whether match accepts any block between open and the
// next close. A block without its close runs to the end of the text.
func anyTaggedBlock(text, open, close string, match func(string) bool) bool {
	for {
		start := strings.Index(text, open)
		if start < 0 {
			return false
		}
		text = text[start+len(open):]
		end := strings.Index(text, close)
		if end < 0 {
			return match(text)
		}
		if match(text[:end]) {
			return true
		}
		text = text[end+len(close):]
	}
}

func bulletListsSkill(block string) bool {
	for line := range strings.Lines(block) {
		if strings.HasPrefix(line, "- "+placeholderSkillName+":") {
			return true
		}
	}
	return false
}

func noticeAlreadyPresent(value string) bool {
	return strings.Contains(value, "redaction markers of the form")
}

// Scan every system/developer message before choosing where to insert. Clients
// may add a new prefix ahead of an already annotated message on the next turn.
// User or assistant quotations do not count as system-channel instructions.
func messagesContainNotice(messages ojson.Result) bool {
	if messages.IsArray() {
		for _, message := range messages.Array() {
			role := message.Get("role").Str
			if (role == "system" || role == "developer") && contentContainsNotice(message.Get("content")) {
				return true
			}
		}
	}
	return false
}

func contentContainsNotice(content ojson.Result) bool {
	if content.Type == ojson.String {
		return noticeAlreadyPresent(content.Str)
	}
	if content.IsArray() {
		for _, block := range content.Array() {
			if text := block.Get("text"); text.Type == ojson.String && noticeAlreadyPresent(text.Str) {
				return true
			}
		}
	}
	return false
}
