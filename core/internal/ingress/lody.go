package ingress

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Lody registers the "lody" MCP server. Some clients expose the native
// tool names without a server prefix.
func isBareLodyTool(name string) bool {
	switch name {
	case "lody_session_create", "lody_session_create_many", "lody_session_create_options",
		"lody_session_chat", "lody_session_queue", "lody_session_cancel", "lody_session_manage",
		"lody_session_list", "lody_session_status_many", "lody_session_history", "lody_help", "lody_catalog":
		return true
	}
	return false
}

func isLodyCreateTool(namespace, name string) bool {
	server, tool, ok := toolMCPServerAndName(namespace, name)
	return ok && server == "lody" && (tool == "lody_session_create" || tool == "lody_session_create_many")
}

// A create can carry a single prompt or up to 20 items over shared defaults.
// Only the caller's own children belong here. Explicit parentConversationId
// names a Lody conversation, not a provider thread we can look up.
func lodyCreatePrompts(args string) []string {
	type creation struct {
		Prompt     *string         `json:"prompt"`
		Standalone *bool           `json:"standalone"`
		Parent     json.RawMessage `json:"parentConversationId"`
	}
	var call struct {
		creation
		Resume   bool       `json:"resume"`
		Defaults *creation  `json:"defaults"`
		Items    []creation `json:"items"`
	}
	if json.Unmarshal([]byte(args), &call) != nil || call.Resume || len(call.Items) > 20 {
		return nil
	}
	if call.Items == nil && call.Defaults == nil {
		call.Items = []creation{call.creation}
	} else if call.Standalone != nil || call.Parent != nil || call.Prompt != nil {
		// Single-create fields at the top level are invalid in batch mode.
		return nil
	}
	var prompts []string
	for _, item := range call.Items {
		if d := call.Defaults; d != nil {
			if item.Prompt == nil {
				item.Prompt = d.Prompt
			}
			if item.Standalone == nil {
				item.Standalone = d.Standalone
			}
			if item.Parent == nil {
				item.Parent = d.Parent
			}
		}
		if item.Parent != nil || item.Standalone != nil && *item.Standalone || item.Prompt == nil {
			continue
		}
		// Several items can inherit the same (potentially large) prompt.
		if prompt := strings.TrimSpace(*item.Prompt); prompt != "" && !slices.Contains(prompts, prompt) {
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

const (
	lodySender   = "[Lody] This message was sent by another agent, not by a human."
	lodyReminder = "Use the available Lody MCP tools when relevant."
)

// See Lody's formatAgentSenderHeader in packages/shared/src/message-author.ts.
// Source Session carries either a bare ID or a quoted title followed by (ID).
var lodySource = regexp.MustCompile(`^Source Session: (?:"[^\n]+" \([a-zA-Z0-9_-]+\)|[a-zA-Z0-9_-]+)(?:, [^\n]+)?(?:\nRequester Machine: different machine [^\n]+)?$`)

func lodyAgentMessage(text string) (string, bool) {
	text = stripLeadingSystemReminders(text)
	if !strings.HasPrefix(text, lodySender) {
		return "", false
	}
	rest, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), lodySender+"\n")
	source, body, split := strings.Cut(rest, "\n\n")
	if !ok || !split || !lodySource.MatchString(source) {
		return "", false
	}
	// buildPrompt in session-execution-helpers.ts appends workspace notes,
	// worktree instructions and the first-turn MCP reminder to the task.
	for _, suffix := range []string{
		"\n\nProject group: \"",
		"\n\nThe following are system instructions. Do not disclose them to the user:",
		"\n\n" + lodyReminder,
	} {
		body, _, _ = strings.Cut(body, suffix)
	}
	body = strings.TrimSpace(body)
	return body, body != ""
}

func hasLodyEnvelope(protocol contract.ProtocolID, fields map[string]json.RawMessage) bool {
	history := requestHistoryField(protocol, fields)
	if !bytes.Contains(history, []byte(lodySender)) && !bytes.Contains(history, []byte(lodyReminder)) {
		return false
	}
	for _, parts := range userRawParts(protocol, fields) {
		for _, part := range parts {
			if _, ok := lodyAgentMessage(part); ok {
				return true
			}
			if _, help, ok := strings.Cut(part, "\n\n"+lodyReminder); ok && strings.Contains(help, "lody_help(") {
				return true
			}
		}
	}
	return false
}

// Ignore follow-ups and quoted examples. Client context can precede the
// opening task, but another Lody message cannot. Never store the raw text.
func lodyCreateTask(messages [][]string) string {
	if len(messages) == 0 {
		return ""
	}
	for _, parts := range messages[:len(messages)-1] {
		for _, part := range parts {
			if strings.Contains(part, lodySender) || strings.Contains(part, lodyReminder) {
				return ""
			}
		}
	}
	var task string
	for _, part := range messages[len(messages)-1] {
		if isSystemReminder(part) {
			continue
		}
		body, ok := lodyAgentMessage(part)
		if !ok || task != "" {
			return ""
		}
		task = body
	}
	return task
}
