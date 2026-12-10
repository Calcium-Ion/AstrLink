package ingress

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
)

// detectClientType only reads the inbound envelope. Explicit application names
// take precedence over User-Agent because some clients use provider SDK UAs.
// Neither raw headers nor versions are persisted, and generic SDKs stay unknown.
func detectClientType(headers http.Header) contract.ClientType {
	for _, header := range []string{"X-Title", "X-OpenRouter-Title", "X-OpenCode-Client", "X-Billing-Invoke-Origin", "Originator"} {
		if client := clientProduct(normalizedClientHeader(headers.Get(header))); client != "" {
			return client
		}
	}
	ua := normalizedClientHeader(headers.Get("User-Agent"))
	tokens := strings.FieldsFunc(ua, func(r rune) bool {
		return r == ' ' || r == '(' || r == ')' || r == ';'
	})
	for _, token := range tokens {
		product, _, _ := strings.Cut(token, "/")
		if client := clientProduct(product); client != "" {
			return client
		}
	}
	if googleBuiltGenAI(tokens) {
		return contract.ClientAntigravity
	}
	// Copilot CLI keeps its SDK's User-Agent on BYOK endpoints; this header is
	// the only GitHub Copilot trace on those requests.
	if normalizedClientHeader(headers.Get("X-Interaction-Type")) != "" {
		return contract.ClientCopilot
	}
	// Goose sends no User-Agent; its session header is the only trace, on the
	// OpenAI, Responses and Anthropic engines alike.
	if normalizedClientHeader(headers.Get("Agent-Session-Id")) != "" {
		return contract.ClientGoose
	}
	return contract.ClientUnknown
}

// googleBuiltGenAI reports a User-Agent of the Go Gemini SDK in a binary
// built with Google's internal Go toolchain, which appends its change number
// (cl/NNN) to the Go version. Antigravity calls the Gemini API that way with
// no product name of its own, e.g. "google-genai-sdk/1.79.1
// gl-go/go1.28-20261102-RC01 cl/1012564305 +298f53e483"; a public Go build
// reports only gl-go/go1.x and stays unknown.
func googleBuiltGenAI(tokens []string) bool {
	if len(tokens) < 3 || !strings.HasPrefix(tokens[0], "google-genai-sdk/") || !strings.HasPrefix(tokens[1], "gl-go/") {
		return false
	}
	change, ok := strings.CutPrefix(tokens[2], "cl/")
	return ok && change != "" && strings.Trim(change, "0123456789") == ""
}

func normalizedClientHeader(value string) string {
	if len(value) > 1024 {
		return ""
	}
	for _, r := range value {
		if r < 0x20 || r > 0x7e {
			return ""
		}
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func clientProduct(product string) contract.ClientType {
	switch product {
	case "codex", "codex-tui", "codex_cli_rs", "codex_vscode", "codex_vscode_copilot",
		"codex_app", "codex_chatgpt_desktop", "codex_atlas", "codex_exec", "codex_sdk_ts":
		return contract.ClientCodex
	case "claude-code", "claude code", "claude-cli":
		return contract.ClientClaudeCode
	case "cursor", "cursor-agent":
		return contract.ClientCursor
	case "grok-cli", "grok-shell", "xai-grok-workspace":
		return contract.ClientGrokCLI
	case "gemini-cli", "geminicli":
		return contract.ClientGeminiCLI
	case "opencode":
		return contract.ClientOpenCode
	case "openclaw":
		return contract.ClientOpenClaw
	case "cline":
		return contract.ClientCline
	case "pi", "pi-coding-agent":
		return contract.ClientPi
	case "deepseek-harness":
		return contract.ClientDeepSeekHarness
	case "codewhale", "deepseek-tui":
		return contract.ClientCodewhale
	case "reasonix":
		return contract.ClientReasonix
	case "dimagent", "dimcode", "dim":
		return contract.ClientDimAgent
	case "qwencode", "qwen code":
		return contract.ClientQwenCode
	case "kimi-code-cli", "kimi-code-vscode", "kimi-code-acp", "kimicli":
		return contract.ClientKimiCode
	case "codebuddy":
		return contract.ClientCodeBuddy
	case "factory-cli":
		return contract.ClientDroid
	case "charm-crush":
		return contract.ClientCrush
	case "kilo-code", "kilo", "kilo code":
		return contract.ClientKiloCode
	case "roocode", "roo-code", "roo code":
		return contract.ClientRooCode
	case "mistral-vibe":
		return contract.ClientMistralVibe
	case "zed":
		return contract.ClientZed
	case "cherry studio":
		return contract.ClientCherryStudio
	case "oi":
		return contract.ClientOi
	default:
		// A2A and ACP builds suffix the product, e.g. GeminiCLI-acp-zed.
		if strings.HasPrefix(product, "geminicli-") {
			return contract.ClientGeminiCLI
		}
		return ""
	}
}
