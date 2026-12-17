package privacy

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

// The intros, instructions, and line layout follow DeepSeek Harness's
// renderCatalogMessage and renderCatalogUpdate.
const (
	harnessIntroInitial     = "A skill is a reusable set of task-specific instructions. The following skills are available in this session:"
	harnessIntroUnconfirmed = "No skills could be confirmed in this discovery attempt."
	harnessIntroChanged     = "The available skill catalog changed. This complete catalog replaces every earlier available-skills list in this session:"
	harnessIntroIncomplete  = "Skill discovery is incomplete. This catalog of currently available skills replaces every earlier available-skills list in this session:"

	harnessInitialInstructions = "If the user names a skill, or the task clearly matches a skill's description, call the `skill` tool with the exact skill name before taking task actions. Load all applicable skills, then follow their full instructions. This catalog contains summaries only; do not infer or follow a skill's instructions until it has been loaded.\n" +
		"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill."
	harnessUnconfirmedInstructions = "Wait for an updated catalog before calling the `skill` tool. Do not infer skill instructions from an empty catalog.\n" +
		"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill."
	harnessUpdateInstructions = "Use only names in this replacement catalog. If the user names a listed skill, or the task clearly matches its description, call the `skill` tool with the exact name before acting.\n" +
		"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill."
	harnessEmptiedInstructions = "No skills are currently available through the `skill` tool. Do not use names from earlier skill catalogs.\n" +
		"A user may still invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool for it."
	harnessIncompleteEmptiedInstructions = "No skills could be confirmed in this discovery attempt. Do not use names from earlier skill catalogs.\n" +
		"A user may still invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool for it."
	harnessIncompleteNotice = "Some skills could not be checked. Only confirmed skills are listed; a lower-priority definition of the same name may be selected when a preferred source is unavailable. Discovery will be retried on the next request.\n"

	harnessPlaceholderEntry = "- `redaction-placeholders`: Handle redaction placeholders in conversation, files, or tool output: markers such as &lt;PRIVATE_EMAIL_…&gt; or &lt;SECRET_…&gt;. Copy them byte for byte."
	harnessOtherEntry       = "- `other-skill`: Other &amp; unrelated."

	harnessSecret = "abcdefghijklmnop123456"
)

func harnessCatalogText(intro string, entries []string, instructions string) string {
	lines := append([]string{"<system-reminder>", intro, "", "<available_skills>"}, entries...)
	lines = append(lines, "</available_skills>", "", instructions, "</system-reminder>")
	return strings.Join(lines, "\n")
}

var (
	harnessInitialListed    = harnessCatalogText(harnessIntroInitial, []string{harnessOtherEntry, harnessPlaceholderEntry}, harnessInitialInstructions)
	harnessChangedListed    = harnessCatalogText(harnessIntroChanged, []string{harnessPlaceholderEntry}, harnessUpdateInstructions)
	harnessIncompleteListed = harnessCatalogText(harnessIntroIncomplete, []string{harnessPlaceholderEntry, harnessOtherEntry}, harnessIncompleteNotice+"\n"+harnessUpdateInstructions)
	harnessInitialOther     = harnessCatalogText(harnessIntroInitial, []string{harnessOtherEntry}, harnessInitialInstructions)
	harnessChangedOther     = harnessCatalogText(harnessIntroChanged, []string{harnessOtherEntry}, harnessUpdateInstructions)
	harnessUnconfirmed      = harnessCatalogText(harnessIntroUnconfirmed, nil, harnessIncompleteNotice+"\n"+harnessUnconfirmedInstructions)
	harnessEmptied          = harnessCatalogText(harnessIntroChanged, nil, harnessEmptiedInstructions)
	harnessIncompleteEmpty  = harnessCatalogText(harnessIntroIncomplete, nil, harnessIncompleteNotice+"\n"+harnessIncompleteEmptiedInstructions)
)

// harnessJSON encodes text as a JSON string. Go escapes <, >, and & by
// default, so both encodings check that the catalog is read after decoding.
func harnessJSON(t *testing.T, text string, escapeHTML bool) string {
	t.Helper()
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(escapeHTML)
	if err := encoder.Encode(text); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

func harnessPolicy(client contract.ClientType) Policy {
	policy := tokenPolicy()
	policy.PlaceholderNotice = true
	policy.ClientType = client
	return policy
}

type harnessCase struct {
	name     string
	protocol contract.ProtocolID
	body     string
}

// harnessBody fills __CATALOG__ and __SECRET__ in a request template.
func harnessBody(t *testing.T, template, catalog string, escapeHTML bool) []byte {
	t.Helper()
	body := strings.ReplaceAll(template, "__CATALOG__", harnessJSON(t, catalog, escapeHTML))
	return []byte(strings.ReplaceAll(body, "__SECRET__", harnessJSON(t, "api_key="+harnessSecret, escapeHTML)))
}

func inspectHarness(t *testing.T, policy Policy, protocol contract.ProtocolID, body []byte) Result {
	t.Helper()
	result, err := mustTestEngine(t).Inspect(t.Context(), policy, protocol, body)
	if err != nil || result.Decision != DecisionRedact || len(result.Redactions) == 0 {
		t.Fatalf("inspect: %#v %v", result, err)
	}
	if strings.Contains(string(result.Body), harnessSecret) {
		t.Fatalf("secret forwarded: %s", result.Body)
	}
	return result
}

// harnessListedCases carries the catalog wherever DeepSeek Harness's
// providers put a user-role text message.
var harnessListedCases = []harnessCase{
	{"responses string", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":__CATALOG__},{"role":"user","content":__SECRET__}]}`},
	{"responses input_text", contract.ProtocolOpenAIResponses, `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":__CATALOG__}]},{"type":"message","role":"user","content":[{"type":"input_text","text":__SECRET__}]}]}`},
	{"responses text block", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":[{"type":"text","text":__CATALOG__}]},{"role":"user","content":__SECRET__}]}`},
	{"compact", contract.ProtocolOpenAIResponsesCompact, `{"input":[{"role":"user","content":[{"type":"input_text","text":__CATALOG__}]},{"role":"user","content":__SECRET__}]}`},
	{"chat string", contract.ProtocolOpenAIChat, `{"messages":[{"role":"system","content":"be brief"},{"role":"user","content":__CATALOG__},{"role":"user","content":__SECRET__}]}`},
	{"chat blocks", contract.ProtocolOpenAIChat, `{"messages":[{"role":"user","content":[{"type":"text","text":__SECRET__}]},{"role":"user","content":[{"type":"text","text":__CATALOG__}]}]}`},
	{"anthropic string", contract.ProtocolAnthropicMessages, `{"system":"be brief","messages":[{"role":"user","content":__CATALOG__},{"role":"user","content":__SECRET__}]}`},
	{"anthropic blocks", contract.ProtocolAnthropicMessages, `{"messages":[{"role":"user","content":[{"type":"text","text":__SECRET__},{"type":"text","text":__CATALOG__,"cache_control":{"type":"ephemeral"}}]}]}`},
	{"anthropic beside a tool result", contract.ProtocolAnthropicMessages, `{"messages":[{"role":"user","content":__SECRET__},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"done"},{"type":"text","text":__CATALOG__}]}]}`},
	{"gemini", contract.ProtocolGoogleGenerateContent, `{"systemInstruction":{"parts":[{"text":"be brief"}]},"contents":[{"role":"user","parts":[{"text":__CATALOG__}]},{"role":"user","parts":[{"text":__SECRET__}]}]}`},
}

// TestHarnessCatalogReplacesTheNotice covers every catalog intro that can list
// a skill on every protocol DeepSeek Harness speaks. Values are still redacted;
// only the convention note is left out.
func TestHarnessCatalogReplacesTheNotice(t *testing.T) {
	for catalogName, catalog := range map[string]string{
		"initial":    harnessInitialListed,
		"changed":    harnessChangedListed,
		"incomplete": harnessIncompleteListed,
	} {
		for _, test := range harnessListedCases {
			for _, escapeHTML := range []bool{true, false} {
				name := catalogName + "/" + test.name
				if escapeHTML {
					name += "/escaped"
				}
				t.Run(name, func(t *testing.T) {
					body := harnessBody(t, test.body, catalog, escapeHTML)
					result := inspectHarness(t, harnessPolicy(contract.ClientDeepSeekHarness), test.protocol, body)
					if !result.SkillListed || result.NoticeInjected || noticeAlreadyPresent(string(result.Body)) {
						t.Fatalf("skill=%t notice=%t body=%s", result.SkillListed, result.NoticeInjected, result.Body)
					}
					if !strings.Contains(string(result.Body), harnessJSON(t, catalog, escapeHTML)) {
						t.Fatalf("catalog was modified: %s", result.Body)
					}
				})
			}
		}
	}
}

// The catalog is a user message, which any client could send. It counts only
// when the gateway recognized DeepSeek Harness, and DeepSeek Harness never
// renders a catalog into its system prompt.
func TestHarnessCatalogNeedsTheHarnessClient(t *testing.T) {
	for _, client := range []contract.ClientType{"", contract.ClientCodex, contract.ClientClaudeCode, contract.ClientPi} {
		for _, test := range harnessListedCases {
			t.Run(string(client)+"/"+test.name, func(t *testing.T) {
				body := harnessBody(t, test.body, harnessInitialListed, true)
				result := inspectHarness(t, harnessPolicy(client), test.protocol, body)
				if result.SkillListed || !result.NoticeInjected {
					t.Fatalf("skill=%t notice=%t body=%s", result.SkillListed, result.NoticeInjected, result.Body)
				}
			})
		}
	}
	system, err := json.Marshal(piSkillListing)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"messages":[{"role":"system","content":` + string(system) + `},{"role":"user","content":"api_key=` + harnessSecret + `"}]}`
	result := inspectHarness(t, harnessPolicy(contract.ClientDeepSeekHarness), contract.ProtocolOpenAIChat, []byte(body))
	if result.SkillListed || !result.NoticeInjected {
		t.Fatalf("system listing counted for the harness: skill=%t notice=%t", result.SkillListed, result.NoticeInjected)
	}
}

// Each catalog replaces all the earlier ones, so only the newest one decides:
// a replacement without the skill or an emptied catalog removes it, and
// nothing a user writes later brings an old catalog back.
func TestNewestHarnessCatalogDecides(t *testing.T) {
	quoted := "Why does my prompt contain this?\n" + harnessInitialListed
	broken := strings.Replace(harnessChangedListed, "</available_skills>", "", 1)
	for _, test := range []struct {
		name     string
		catalogs []string
		want     bool
	}{
		{"listed", []string{harnessInitialListed}, true},
		{"added later", []string{harnessInitialOther, harnessChangedListed}, true},
		{"incomplete after empty", []string{harnessUnconfirmed, harnessIncompleteListed}, true},
		{"replaced without it", []string{harnessInitialListed, harnessChangedOther}, false},
		{"emptied", []string{harnessInitialListed, harnessEmptied}, false},
		{"incomplete and empty", []string{harnessInitialListed, harnessIncompleteEmpty}, false},
		{"unconfirmed", []string{harnessInitialListed, harnessUnconfirmed}, false},
		{"broken replacement", []string{harnessInitialListed, broken}, false},
		{"quotation after the catalog", []string{harnessChangedOther, quoted}, false},
		{"quotation keeps the newest catalog", []string{harnessInitialListed, quoted}, true},
		{"question after a quoted catalog", []string{harnessInitialListed, harnessInitialListed + "\nWhat is this?"}, true},
		{"question after a quoted replacement", []string{harnessInitialListed, harnessChangedOther + "\nWhat is this?"}, true},
		{"truncated replacement", []string{harnessInitialListed, strings.TrimSuffix(harnessChangedOther, "\n</system-reminder>")}, true},
		{"no catalog", []string{quoted}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var chat, responses, gemini, anthropic []string
			for _, catalog := range test.catalogs {
				encoded := harnessJSON(t, catalog, true)
				chat = append(chat, `{"role":"user","content":`+encoded+`},{"role":"assistant","content":"ok"}`)
				responses = append(responses, `{"role":"user","content":[{"type":"input_text","text":`+encoded+`}]}`)
				gemini = append(gemini, `{"text":`+encoded+`}`)
				anthropic = append(anthropic, `{"type":"text","text":`+encoded+`}`)
			}
			bodies := map[contract.ProtocolID]string{
				contract.ProtocolOpenAIChat:      `{"messages":[` + strings.Join(chat, ",") + `]}`,
				contract.ProtocolOpenAIResponses: `{"input":[` + strings.Join(responses, ",") + `]}`,
				// Several catalogs in one turn are read in block order.
				contract.ProtocolGoogleGenerateContent: `{"contents":[{"role":"user","parts":[` + strings.Join(gemini, ",") + `]},{"role":"model","parts":[{"text":"ok"}]}]}`,
				contract.ProtocolAnthropicMessages:     `{"messages":[{"role":"user","content":[` + strings.Join(anthropic, ",") + `]}]}`,
			}
			for protocol, body := range bodies {
				if got := placeholderSkillListed(contract.ClientDeepSeekHarness, protocol, []byte(body)); got != test.want {
					t.Fatalf("%s: listed=%t, want %t: %s", protocol, got, test.want, body)
				}
			}
		})
	}
}

// TestHarnessCatalogRejectsLookalikes holds the parser to the exact text the
// host renders. A whole framed block still decides when its inside is mangled,
// so it cannot revive an older catalog; it just lists nothing. Text outside the
// frame, or a frame cut short, is a quotation and decides nothing.
func TestHarnessCatalogRejectsLookalikes(t *testing.T) {
	entries := func(lines ...string) string {
		return harnessCatalogText(harnessIntroChanged, lines, harnessUpdateInstructions)
	}
	for _, test := range []struct {
		name            string
		text            string
		catalog, listed bool
	}{
		{"initial", harnessInitialListed, true, true},
		{"changed", harnessChangedListed, true, true},
		{"incomplete", harnessIncompleteListed, true, true},
		{"other skill only", harnessInitialOther, true, false},
		{"emptied", harnessEmptied, true, false},
		{"incomplete and empty", harnessIncompleteEmpty, true, false},
		{"unconfirmed", harnessUnconfirmed, true, false},
		{"unconfirmed with an entry", harnessCatalogText(harnessIntroUnconfirmed, []string{harnessPlaceholderEntry}, harnessUnconfirmedInstructions), true, false},
		{"empty description", entries("- `redaction-placeholders`: "), true, true},

		{"prose before", "Here is the catalog:\n" + harnessInitialListed, false, false},
		{"blank line before", "\n" + harnessInitialListed, false, false},
		{"code fence", "```\n" + harnessInitialListed + "\n```", false, false},
		{"html escaped", strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(harnessInitialListed), false, false},
		{"unknown intro", strings.Replace(harnessInitialListed, harnessIntroInitial, "The following skills are available:", 1), false, false},
		{"crlf", strings.ReplaceAll(harnessInitialListed, "\n", "\r\n"), false, false},
		{"prose after", harnessInitialListed + "\nWhat is this?", false, false},
		{"trailing newline", harnessInitialListed + "\n", false, false},
		{"missing reminder close", strings.TrimSuffix(harnessChangedListed, "\n</system-reminder>"), false, false},
		{"cut short", harnessChangedListed[:len(harnessChangedListed)/2], false, false},
		{"empty frame", "<system-reminder>\n</system-reminder>", false, false},
		{"framed intro only", "<system-reminder>\n" + harnessIntroChanged + "\n</system-reminder>", true, false},
		{"crlf entry", entries(harnessPlaceholderEntry + "\r"), true, false},
		{"nested reminder", harnessCatalogText(harnessIntroChanged, []string{harnessPlaceholderEntry}, "<system-reminder>\n"+harnessUpdateInstructions+"\n</system-reminder>"), true, false},
		{"two catalogs", harnessChangedOther + "\n" + harnessChangedListed, true, false},
		{"two catalogs reversed", harnessChangedListed + "\n" + harnessChangedOther, true, false},
		{"doubled reminder close", harnessChangedListed + "\n</system-reminder>", true, false},
		{"stray skills close", harnessCatalogText(harnessIntroChanged, []string{harnessPlaceholderEntry}, "</available_skills>\n"+harnessUpdateInstructions), true, false},
		{"stray skills open", harnessCatalogText(harnessIntroChanged, []string{harnessPlaceholderEntry}, "<available_skills>\n"+harnessUpdateInstructions), true, false},
		{"stray reminder open", harnessCatalogText(harnessIntroChanged, []string{harnessPlaceholderEntry}, "<system-reminder>\n"+harnessUpdateInstructions), true, false},
		{"second skills block", harnessCatalogText(harnessIntroChanged, []string{harnessOtherEntry}, "<available_skills>\n"+harnessPlaceholderEntry+"\n</available_skills>"), true, false},
		{"nested skills block", entries("<available_skills>", harnessPlaceholderEntry, "</available_skills>"), true, false},
		{"missing skills close", strings.Replace(harnessChangedListed, "</available_skills>\n", "", 1), true, false},
		{"no blank line before skills", strings.Replace(harnessChangedListed, "\n\n<available_skills>", "\n<available_skills>", 1), true, false},
		{"no instructions", "<system-reminder>\n" + harnessIntroChanged + "\n\n<available_skills>\n" + harnessPlaceholderEntry + "\n</available_skills>\n\n</system-reminder>", true, false},
		{"blank line among entries", entries(harnessOtherEntry, "", harnessPlaceholderEntry), true, false},
		{"entry without backticks", entries("- redaction-placeholders: Handle placeholders."), true, false},
		{"entry with an asterisk", entries("* `redaction-placeholders`: Handle placeholders."), true, false},
		{"indented entry", entries("  - `redaction-placeholders`: Handle placeholders."), true, false},
		{"capitalized name", entries("- `Redaction-Placeholders`: Handle placeholders."), true, false},
		{"name in another description", entries("- `other-skill`: Pairs with - `redaction-placeholders`: when loaded."), true, false},
		{"unescaped description", entries(harnessPlaceholderEntry + " <b>"), true, false},
		{"tab in description", entries("- `redaction-placeholders`: Handle\tplaceholders."), true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog, listed := harnessCatalog(test.text)
			if catalog != test.catalog || listed != test.listed {
				t.Fatalf("catalog=%t listed=%t, want %t %t: %q", catalog, listed, test.catalog, test.listed, test.text)
			}
		})
	}
}

// Only plain text in a user turn can be the host's catalog. Replies, tool
// output, and thoughts may repeat it without the skill being offered.
func TestHarnessCatalogOnlyCountsUserText(t *testing.T) {
	for _, test := range []harnessCase{
		{"chat system", contract.ProtocolOpenAIChat, `{"messages":[{"role":"system","content":__CATALOG__},{"role":"user","content":__SECRET__}]}`},
		{"chat assistant", contract.ProtocolOpenAIChat, `{"messages":[{"role":"user","content":__SECRET__},{"role":"assistant","content":__CATALOG__}]}`},
		{"chat tool", contract.ProtocolOpenAIChat, `{"messages":[{"role":"user","content":__SECRET__},{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":__CATALOG__}]}`},
		{"chat input_text block", contract.ProtocolOpenAIChat, `{"messages":[{"role":"user","content":[{"type":"input_text","text":__CATALOG__}]},{"role":"user","content":__SECRET__}]}`},
		{"chat user without a role", contract.ProtocolOpenAIChat, `{"messages":[{"content":__CATALOG__},{"role":"user","content":__SECRET__}]}`},
		{"anthropic system", contract.ProtocolAnthropicMessages, `{"system":__CATALOG__,"messages":[{"role":"user","content":__SECRET__}]}`},
		{"anthropic assistant", contract.ProtocolAnthropicMessages, `{"messages":[{"role":"user","content":__SECRET__},{"role":"assistant","content":[{"type":"text","text":__CATALOG__}]}]}`},
		{"anthropic tool result string", contract.ProtocolAnthropicMessages, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":__CATALOG__},{"type":"text","text":__SECRET__}]}]}`},
		{"anthropic tool result blocks", contract.ProtocolAnthropicMessages, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":__CATALOG__}]},{"type":"text","text":__SECRET__}]}]}`},
		{"responses developer", contract.ProtocolOpenAIResponses, `{"input":[{"role":"developer","content":[{"type":"input_text","text":__CATALOG__}]},{"role":"user","content":__SECRET__}]}`},
		{"responses instructions", contract.ProtocolOpenAIResponses, `{"instructions":__CATALOG__,"input":[{"role":"user","content":__SECRET__}]}`},
		{"responses assistant", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":__SECRET__},{"type":"message","role":"assistant","content":[{"type":"output_text","text":__CATALOG__}]}]}`},
		{"responses output_text from a user", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":[{"type":"output_text","text":__CATALOG__}]},{"role":"user","content":__SECRET__}]}`},
		{"responses function output", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":__SECRET__},{"type":"function_call","call_id":"c1","name":"read","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":__CATALOG__}]}`},
		{"responses function output with a role", contract.ProtocolOpenAIResponses, `{"input":[{"role":"user","content":__SECRET__},{"type":"function_call_output","role":"user","call_id":"c1","output":__CATALOG__,"content":__CATALOG__}]}`},
		{"gemini system", contract.ProtocolGoogleGenerateContent, `{"systemInstruction":{"parts":[{"text":__CATALOG__}]},"contents":[{"role":"user","parts":[{"text":__SECRET__}]}]}`},
		{"gemini model", contract.ProtocolGoogleGenerateContent, `{"contents":[{"role":"user","parts":[{"text":__SECRET__}]},{"role":"model","parts":[{"text":__CATALOG__}]}]}`},
		{"gemini thought", contract.ProtocolGoogleGenerateContent, `{"contents":[{"role":"user","parts":[{"text":__CATALOG__,"thought":true},{"text":__SECRET__}]}]}`},
		{"gemini function response", contract.ProtocolGoogleGenerateContent, `{"contents":[{"role":"user","parts":[{"text":__SECRET__}]},{"role":"model","parts":[{"functionCall":{"name":"read","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"read","response":{"content":__CATALOG__}}}]}]}`},
		{"gemini text beside a function response", contract.ProtocolGoogleGenerateContent, `{"contents":[{"role":"user","parts":[{"text":__SECRET__}]},{"role":"user","parts":[{"text":__CATALOG__,"functionResponse":{"name":"read","response":{}}}]}]}`},
		{"gemini text beside a snake case function response", contract.ProtocolGoogleGenerateContent, `{"contents":[{"role":"user","parts":[{"text":__SECRET__}]},{"role":"user","parts":[{"text":__CATALOG__,"function_response":{"name":"read","response":{}}}]}]}`},
		{"gemini contents without a role", contract.ProtocolGoogleGenerateContent, `{"contents":[{"parts":[{"text":__CATALOG__}]},{"role":"user","parts":[{"text":__SECRET__}]}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := harnessBody(t, test.body, harnessInitialListed, true)
			result := inspectHarness(t, harnessPolicy(contract.ClientDeepSeekHarness), test.protocol, body)
			if result.SkillListed || !result.NoticeInjected {
				t.Fatalf("skill=%t notice=%t body=%s", result.SkillListed, result.NoticeInjected, result.Body)
			}
		})
	}
}
