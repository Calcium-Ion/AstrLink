package contract

import (
	"strings"

	"github.com/QuantumNous/astrlink/core/droidcatalog"
)

// BuiltinModelProtocol supplies the wire format when Service.ModelProtocol
// has no explicit entry. It does not grant access to a model. Keep in step
// with serviceBuiltinModelProtocol in apps/desktop/src/service-model.ts.
func (kind ServiceKind) BuiltinModelProtocol(model string) ProtocolID {
	if kind == ServiceKindCopilotSubscription {
		return copilotModelProtocol(strings.ToLower(model))
	}
	if kind == ServiceKindDroidSubscription {
		return ProtocolID(droidcatalog.Resolve(model).Protocol)
	}
	if kind != ServiceKindOpenCodeGo && kind != ServiceKindOpenCodeZen {
		return ""
	}
	model = strings.ToLower(model)
	if strings.HasPrefix(model, "gemini-") {
		return ProtocolGoogleGenerateContent
	}
	if strings.HasPrefix(model, "gpt-") || strings.HasPrefix(model, "grok-") || strings.HasPrefix(model, "muse-spark-") {
		return ProtocolOpenAIResponses
	}
	if strings.HasPrefix(model, "claude-") || strings.HasPrefix(model, "qwen") || model == "union-alpha" ||
		(kind == ServiceKindOpenCodeGo && strings.HasPrefix(model, "minimax-")) {
		return ProtocolAnthropicMessages
	}
	return ProtocolOpenAIChat
}

// copilotModelProtocol mirrors OpenCode's choice among the endpoints a Copilot
// model lists: Messages when offered (Claude), then Responses (GPT-5, o-series
// and Codex models), otherwise Chat Completions.
func copilotModelProtocol(model string) ProtocolID {
	switch {
	case strings.HasPrefix(model, "claude-"):
		return ProtocolAnthropicMessages
	case strings.HasPrefix(model, "gpt-5"), strings.Contains(model, "codex"),
		strings.HasPrefix(model, "o1"), strings.HasPrefix(model, "o3"), strings.HasPrefix(model, "o4"):
		return ProtocolOpenAIResponses
	default:
		return ProtocolOpenAIChat
	}
}
