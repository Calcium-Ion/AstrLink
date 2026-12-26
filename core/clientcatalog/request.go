package clientcatalog

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
)

// DetectRequest only reads the inbound envelope. Explicit application names
// take precedence over User-Agent because some clients use provider SDK UAs.
// Neither raw headers nor versions are persisted, and generic SDKs stay unknown.
func DetectRequest(headers http.Header) contract.ClientType {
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
	// T3 Code overrides Codex's originator and app-server clientInfo to "T3 Code",
	// replacing codex_cli_rs in both Originator and User-Agent.
	if isT3CodeCodexRequest(headers, ua) {
		return contract.ClientCodex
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

// DetectRequestHost identifies the host application or orchestrator that
// launched the inbound client from request headers alone, when those headers
// carry an explicit launcher identity.
func DetectRequestHost(headers http.Header) contract.ClientHost {
	switch normalizedClientHeader(headers.Get("Originator")) {
	case "lody", "lody:session":
		return contract.ClientHostLody
	case "t3 code":
		return contract.ClientHostT3Code
	}
	ua := normalizedClientHeader(headers.Get("User-Agent"))
	entrypoint := claudeCLIEntrypoint(ua)
	if strings.HasPrefix(ua, "lody/") || strings.HasPrefix(ua, "lody:session/") || entrypoint == "lody" {
		return contract.ClientHostLody
	}
	if strings.HasPrefix(ua, "t3 code/") || entrypoint == "t3-code" {
		return contract.ClientHostT3Code
	}
	return ""
}

func isT3CodeCodexRequest(headers http.Header, ua string) bool {
	if normalizedClientHeader(headers.Get("Originator")) == "t3 code" {
		return true
	}
	if !strings.HasPrefix(ua, "t3 code/") {
		return false
	}
	for name := range headers {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-codex-") {
			return true
		}
	}
	return false
}

// claudeCLIEntrypoint reads the entrypoint token from a Claude Code User-Agent,
// e.g. "claude-cli/2.1.346 (external, t3-code)" -> "t3-code".
func claudeCLIEntrypoint(ua string) string {
	if !strings.HasPrefix(ua, "claude-cli/") {
		return ""
	}
	_, rest, ok := strings.Cut(ua, "(")
	if !ok {
		return ""
	}
	inside, _, ok := strings.Cut(rest, ")")
	if !ok {
		return ""
	}
	parts := strings.Split(inside, ",")
	if len(parts) < 2 {
		return ""
	}
	return strings.TrimSpace(parts[1])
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
	if client, ok := byProduct[product]; ok {
		return client
	}
	// A2A and ACP builds can suffix the product, e.g. GeminiCLI-acp-zed.
	for prefix, client := range productPrefixes {
		if strings.HasPrefix(product, prefix) {
			return client
		}
	}
	return ""
}
