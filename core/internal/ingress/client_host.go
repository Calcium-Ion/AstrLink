package ingress

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/clientcatalog"
	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	t3OrchestrationHeading  = "## T3 Code orchestration"
	t3InstructionsOpen      = "<t3_code_instructions>"
	t3InstructionsClose     = "</t3_code_instructions>"
	t3OrchInstructionsOpen  = "<t3_code_orchestration_instructions>"
	t3OrchInstructionsClose = "</t3_code_orchestration_instructions>"
	t3UserRequestOpen       = "<user_request>"
	t3UserRequestClose      = "</user_request>"
)

// detectClientHost identifies the host orchestrator from
// inbound HTTP headers, injected orchestration instructions, MCP tool catalogs,
// and protocol envelopes. It reads local request metadata only and never alters
// outbound requests.
func detectClientHost(header http.Header, protocol contract.ProtocolID, fields map[string]json.RawMessage) contract.ClientHost {
	if host := clientcatalog.DetectRequestHost(header); host != "" {
		return host
	}
	if len(fields) == 0 {
		return ""
	}
	if hasT3Instructions(protocol, fields) {
		return contract.ClientHostT3Code
	}
	if host := detectClientHostFromTools(fields["tools"]); host != "" {
		return host
	}
	if hasLodyEnvelope(protocol, fields) {
		return contract.ClientHostLody
	}
	if hasPaseoEnvelope(protocol, fields) {
		return contract.ClientHostPaseo
	}
	return ""
}

func isT3MCPServer(server string) bool {
	return server == "t3-code" || server == "t3-code-direct" || server == "t3_code" || server == "t3_code_direct" || isT3OpenCodeServer(server)
}

func isT3OpenCodeServer(server string) bool {
	const prefix = "t3-code-"
	if len(server) != len(prefix)+16 || !strings.HasPrefix(server, prefix) {
		return false
	}
	for i := len(prefix); i < len(server); i++ {
		c := server[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isPaseoMCPServer(server string) bool {
	return server == "paseo" || strings.HasPrefix(server, "paseo_")
}

// toolMCPServerAndName extracts the MCP server and bare tool name from tool
// declarations and tool calls across Claude Code, Codex, OpenCode, Pi, and ACP.
func toolMCPServerAndName(namespace, name string) (server, leaf string, ok bool) {
	if namespace != "" {
		if parsed, matched := mcpServer(namespace); matched {
			return parsed, name, true
		}
		return namespace, name, true
	}
	if rest, matched := strings.CutPrefix(name, "mcp__"); matched && rest != "" {
		server, leaf, _ = strings.Cut(rest, "__")
		server = strings.TrimSuffix(server, "_")
		return server, leaf, server != ""
	}
	if rest, matched := strings.CutPrefix(name, "mcp_"); matched && rest != "" {
		if candidate, tool, has := strings.Cut(rest, "_"); has && (isT3MCPServer(candidate) || candidate == "lody") {
			return candidate, tool, true
		}
	}
	if candidate, tool, has := strings.Cut(name, "."); has && candidate != "" && tool != "" {
		return candidate, tool, true
	}
	if candidate, tool, has := strings.Cut(name, "_"); has && tool != "" {
		if isT3OpenCodeServer(candidate) || candidate == "lody" && strings.HasPrefix(tool, "lody_") {
			return candidate, tool, true
		}
	}
	if isBareLodyTool(name) {
		return "lody", name, true
	}
	return "", "", false
}

func detectClientHostFromTools(raw json.RawMessage) contract.ClientHost {
	if len(raw) == 0 {
		return ""
	}
	if !bytes.Contains(raw, []byte("t3-code")) && !bytes.Contains(raw, []byte("t3_code")) &&
		!bytes.Contains(raw, []byte("paseo")) && !bytes.Contains(raw, []byte("lody")) {
		return ""
	}
	var host contract.ClientHost
	checkName := func(name string) {
		if name == "" {
			return
		}
		server, _, ok := toolMCPServerAndName("", name)
		if !ok {
			return
		}
		switch {
		case isT3MCPServer(server):
			host = contract.ClientHostT3Code
		case isPaseoMCPServer(server):
			host = contract.ClientHostPaseo
		case server == "lody" && host == "":
			host = contract.ClientHostLody
		}
	}
	ojson.ParseBytes(raw).ForEach(func(_, tool ojson.Result) bool {
		if name := tool.Get("name").Str; name != "" {
			checkName(name)
		} else if name := tool.Get("function.name").Str; name != "" {
			checkName(name)
		} else {
			decls := tool.Get("functionDeclarations")
			if !decls.Exists() {
				decls = tool.Get("function_declarations")
			}
			decls.ForEach(func(_, decl ojson.Result) bool {
				checkName(decl.Get("name").Str)
				return host != contract.ClientHostT3Code
			})
		}
		return host != contract.ClientHostT3Code
	})
	return host
}

func hasT3Instructions(protocol contract.ProtocolID, fields map[string]json.RawMessage) bool {
	if hasT3SystemInstruction(protocol, fields) {
		return true
	}
	history := requestHistoryField(protocol, fields)
	if !bytes.Contains(history, []byte("<t3_code_")) {
		return false
	}
	for _, parts := range userRawParts(protocol, fields) {
		for _, part := range parts {
			if _, ok := unwrapT3Prompt(part); ok {
				return true
			}
		}
	}
	return false
}

func hasT3SystemInstruction(protocol contract.ProtocolID, fields map[string]json.RawMessage) bool {
	needle := []byte(t3OrchestrationHeading)
	switch protocol {
	case contract.ProtocolAnthropicMessages:
		raw := fields["system"]
		return bytes.Contains(raw, needle) && strings.Contains(partsText(ojson.ParseBytes(raw)), t3OrchestrationHeading)
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		if raw := fields["instructions"]; bytes.Contains(raw, needle) {
			if strings.Contains(partsText(ojson.ParseBytes(raw)), t3OrchestrationHeading) {
				return true
			}
		}
		raw := fields["input"]
		if !bytes.Contains(raw, needle) {
			return false
		}
		found := false
		ojson.ParseBytes(raw).ForEach(func(_, item ojson.Result) bool {
			role := item.Get("role").String()
			if role == "developer" || role == "system" {
				if strings.Contains(partsText(item.Get("content")), t3OrchestrationHeading) {
					found = true
					return false
				}
			}
			return true
		})
		return found
	case contract.ProtocolOpenAIChat:
		raw := fields["messages"]
		if !bytes.Contains(raw, needle) {
			return false
		}
		found := false
		ojson.ParseBytes(raw).ForEach(func(_, msg ojson.Result) bool {
			role := msg.Get("role").String()
			if role == "developer" || role == "system" {
				if strings.Contains(partsText(msg.Get("content")), t3OrchestrationHeading) {
					found = true
					return false
				}
			}
			return true
		})
		return found
	case contract.ProtocolGoogleGenerateContent:
		for _, key := range []string{"systemInstruction", "system_instruction"} {
			raw := fields[key]
			if bytes.Contains(raw, needle) && strings.Contains(geminiPartsText(ojson.ParseBytes(raw).Get("parts")), t3OrchestrationHeading) {
				return true
			}
		}
	}
	return false
}

func hasPaseoEnvelope(protocol contract.ProtocolID, fields map[string]json.RawMessage) bool {
	history := requestHistoryField(protocol, fields)
	if !bytes.Contains(history, []byte("paseo-system")) {
		return false
	}
	for _, parts := range userRawParts(protocol, fields) {
		for _, part := range parts {
			if _, ok := paseoAgentMessage(part); ok {
				return true
			}
		}
	}
	return false
}

func requestHistoryField(protocol contract.ProtocolID, fields map[string]json.RawMessage) json.RawMessage {
	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		return fields["input"]
	case contract.ProtocolGoogleGenerateContent:
		return fields["contents"]
	default:
		return fields["messages"]
	}
}

func geminiPartsText(parts ojson.Result) string {
	var text strings.Builder
	parts.ForEach(func(_, part ojson.Result) bool {
		if value := part.Get("text"); value.Type == ojson.String {
			text.WriteString(value.Str)
		}
		return true
	})
	return text.String()
}

// unwrapT3Prompt unwraps a T3 Code ACP/Cursor instruction-wrapped prompt:
// `<t3_code_instructions>...</t3_code_instructions>\n\n<user_request>\n...\n</user_request>`
// or `<t3_code_orchestration_instructions>...</t3_code_orchestration_instructions>\n\n<user_request>\n...\n</user_request>`.
func unwrapT3Prompt(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	var closeTag string
	switch {
	case strings.HasPrefix(trimmed, t3InstructionsOpen):
		closeTag = t3InstructionsClose
	case strings.HasPrefix(trimmed, t3OrchInstructionsOpen):
		closeTag = t3OrchInstructionsClose
	default:
		return "", false
	}
	_, afterClose, ok := strings.Cut(trimmed, closeTag)
	if !ok {
		return "", false
	}
	afterClose = strings.TrimSpace(afterClose)
	if !strings.HasPrefix(afterClose, t3UserRequestOpen) || !strings.HasSuffix(afterClose, t3UserRequestClose) {
		return "", false
	}
	inner := strings.TrimPrefix(afterClose, t3UserRequestOpen)
	inner = strings.TrimSuffix(inner, t3UserRequestClose)
	return strings.TrimSpace(inner), true
}
