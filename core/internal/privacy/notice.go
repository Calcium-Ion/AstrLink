package privacy

import (
	"slices"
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
// placeholder skill in the catalog it renders itself. Most hosts write it into
// the system channel; DeepSeek Harness sends it as a user-role reminder, which
// only counts when the request comes from that client. Bare mentions of the
// name, quotations, and other content do not load the skill, and nothing in
// the request is modified.
func placeholderSkillListed(client contract.ClientType, protocol contract.ProtocolID, body []byte) bool {
	if client == contract.ClientDeepSeekHarness {
		return harnessCatalogListsSkill(protocol, body)
	}
	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		instructions := ojson.GetBytes(body, "instructions")
		return instructions.Type == ojson.String && skillListingNames(instructions.Str) ||
			systemMessagesListSkill(ojson.GetBytes(body, "input"))
	case contract.ProtocolAnthropicMessages:
		// Claude Code sends its catalogue as a system-role message after the
		// first user turn rather than in the top-level system prompt.
		return contentListsSkill(ojson.GetBytes(body, "system")) ||
			systemMessagesListSkill(ojson.GetBytes(body, "messages"))
	case contract.ProtocolOpenAIChat:
		return systemMessagesListSkill(ojson.GetBytes(body, "messages"))
	case contract.ProtocolGoogleGenerateContent:
		return contentListsSkill(ojson.GetBytes(body, "systemInstruction.parts"))
	default:
		return false
	}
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

// DeepSeek Harness sends its skill catalog as a durable user-role message
// instead of in the system prompt, and every later catalog replaces all the
// earlier ones, an empty one included. The host renders a fixed text:
//
//	<system-reminder>
//	<one of harnessCatalogIntros>
//
//	<available_skills>
//	- `name`: description
//	</available_skills>
//
//	<instructions>
//	</system-reminder>
//
// Names are kebab-case. Each description is collapsed onto one line with &,
// <, and > escaped, so no description can open or close a tag.
const (
	harnessCatalogOpen  = "<system-reminder>\n"
	harnessCatalogClose = "\n</system-reminder>"
	harnessSkillsOpen   = "\n<available_skills>\n"
	harnessSkillsClose  = "</available_skills>\n\n"
	harnessEmptyIntro   = "No skills could be confirmed in this discovery attempt."
)

var harnessCatalogIntros = []string{
	"A skill is a reusable set of task-specific instructions. The following skills are available in this session:",
	harnessEmptyIntro,
	"The available skill catalog changed. This complete catalog replaces every earlier available-skills list in this session:",
	"Skill discovery is incomplete. This catalog of currently available skills replaces every earlier available-skills list in this session:",
}

// harnessCatalogListsSkill reports whether the newest DeepSeek Harness catalog
// lists the placeholder skill. Only plain text a user turn carries can hold
// it; an older catalog never speaks for a newer one.
func harnessCatalogListsSkill(protocol contract.ProtocolID, body []byte) bool {
	var messages ojson.Result
	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		messages = ojson.GetBytes(body, "input")
	case contract.ProtocolAnthropicMessages, contract.ProtocolOpenAIChat:
		messages = ojson.GetBytes(body, "messages")
	case contract.ProtocolGoogleGenerateContent:
		messages = ojson.GetBytes(body, "contents")
	default:
		return false
	}
	if !messages.IsArray() {
		return false
	}
	items := messages.Array()
	for index := len(items) - 1; index >= 0; index-- {
		texts := userTextBlocks(protocol, items[index])
		for block := len(texts) - 1; block >= 0; block-- {
			if catalog, listed := harnessCatalog(texts[block]); catalog {
				return listed
			}
		}
	}
	return false
}

// userTextBlocks returns the plain text blocks of a user turn in order. Tool
// results, function responses, and thoughts hold what a tool or the model
// wrote, never the host's catalog.
func userTextBlocks(protocol contract.ProtocolID, message ojson.Result) []string {
	if role := message.Get("role"); role.Type != ojson.String || role.Str != "user" {
		return nil
	}
	var texts []string
	if protocol == contract.ProtocolGoogleGenerateContent {
		parts := message.Get("parts")
		if !parts.IsArray() {
			return nil
		}
		for _, part := range parts.Array() {
			text := part.Get("text")
			if text.Type == ojson.String && !part.Get("thought").Bool() &&
				!part.Get("functionResponse").Exists() && !part.Get("function_response").Exists() {
				texts = append(texts, text.Str)
			}
		}
		return texts
	}
	responses := protocol == contract.ProtocolOpenAIResponses || protocol == contract.ProtocolOpenAIResponsesCompact
	if kind := message.Get("type"); responses && kind.Exists() && (kind.Type != ojson.String || kind.Str != "message") {
		return nil
	}
	content := message.Get("content")
	if content.Type == ojson.String {
		return []string{content.Str}
	}
	if !content.IsArray() {
		return nil
	}
	for _, block := range content.Array() {
		kind, text := block.Get("type"), block.Get("text")
		if kind.Type != ojson.String || text.Type != ojson.String {
			continue
		}
		if kind.Str == "text" || responses && kind.Str == "input_text" {
			texts = append(texts, text.Str)
		}
	}
	return texts
}

// harnessCatalog reports whether text claims to be a DeepSeek Harness catalog
// and, if so, whether it lists the placeholder skill. Only a whole framed block
// claims it: the text must open with the reminder tag and a known intro line
// and end with the closing tag. Text before or after the frame, or a frame cut
// short, makes it a quotation that decides nothing, so the earlier catalog
// still holds. A framed block decides even when its inside is malformed: it
// lists nothing, and an older catalog is not consulted in its place. Nested or
// repeated tags and CRLF line ends never list the skill.
func harnessCatalog(text string) (catalog, listed bool) {
	rest, found := strings.CutPrefix(text, harnessCatalogOpen)
	if !found {
		return false, false
	}
	rest, found = strings.CutSuffix(rest, harnessCatalogClose)
	if !found {
		return false, false
	}
	intro, rest, _ := strings.Cut(rest, "\n")
	if !slices.Contains(harnessCatalogIntros, intro) {
		return false, false
	}
	if intro == harnessEmptyIntro || strings.ContainsRune(rest, '\r') {
		return true, false
	}
	rest, found = strings.CutPrefix(rest, harnessSkillsOpen)
	if !found {
		return true, false
	}
	entries, instructions, found := strings.Cut(rest, harnessSkillsClose)
	if !found || instructions == "" || strings.Contains(instructions, "<system-reminder>") ||
		strings.Contains(instructions, "</system-reminder>") ||
		strings.Contains(instructions, "<available_skills>") ||
		strings.Contains(instructions, "</available_skills>") {
		return true, false
	}
	for line := range strings.Lines(entries) {
		name, valid := harnessCatalogEntry(line)
		if !valid {
			return true, false
		}
		listed = listed || name == placeholderSkillName
	}
	return true, listed
}

// harnessCatalogEntry parses one "- `name`: description\n" line.
func harnessCatalogEntry(line string) (string, bool) {
	line, found := strings.CutSuffix(line, "\n")
	if !found {
		return "", false
	}
	line, found = strings.CutPrefix(line, "- `")
	if !found {
		return "", false
	}
	name, description, found := strings.Cut(line, "`: ")
	if !found || !harnessSkillName(name) || strings.ContainsAny(description, "<>\t\v\f") {
		return "", false
	}
	return name, true
}

// harnessSkillName matches the host's skill name grammar,
// ^[a-z0-9]+(?:-[a-z0-9]+)*$.
func harnessSkillName(name string) bool {
	if name == "" || name[0] == '-' || name[len(name)-1] == '-' || strings.Contains(name, "--") {
		return false
	}
	for index := 0; index < len(name); index++ {
		if character := name[index]; character != '-' &&
			(character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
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
