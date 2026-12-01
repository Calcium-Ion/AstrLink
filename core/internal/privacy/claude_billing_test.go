package privacy

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
)

func testClaudeFP3(text, semver string) string {
	units := utf16.Encode([]rune(text))
	var b strings.Builder
	b.WriteString("59cf53e54c78")
	for _, index := range [3]int{4, 7, 20} {
		if index < len(units) {
			b.WriteRune(rune(units[index]))
		} else {
			b.WriteByte('0')
		}
	}
	b.WriteString(semver)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:2])[:3]
}

func TestAnthropicRedactRefreshesClaudeBillingFP3(t *testing.T) {
	origPrompt := "https://internal.corp.example/org/service please review this repository"
	origFP := testClaudeFP3(origPrompt, "2.1.333")
	body := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=sdk-cli;"},{"type":"text","text":"You are a Claude agent, built on Anthropic's Claude Agent SDK."}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nattribution\n</system-reminder>\n"},{"type":"text","text":"` + origPrompt + `"}]}]}`)

	engine := mustTestEngine(t)
	result, err := engine.Inspect(t.Context(), tokenPolicy(), contract.ProtocolAnthropicMessages, body)
	if err != nil {
		t.Fatalf("Inspect error: %v", err)
	}
	if result.Decision != DecisionRedact {
		t.Fatalf("Decision = %s, want redact", result.Decision)
	}

	redactedPrompt := ojson.GetBytes(result.Body, "messages.0.content.1.text").Str
	if !strings.HasPrefix(redactedPrompt, "<PRIVATE_URL_") {
		t.Fatalf("expected URL to be redacted, got %q", redactedPrompt)
	}
	wantFP := testClaudeFP3(redactedPrompt, "2.1.333")
	gotBilling := ojson.GetBytes(result.Body, "system.0.text").Str
	wantBilling := "x-anthropic-billing-header: cc_version=2.1.333." + wantFP + "; cc_entrypoint=sdk-cli;"
	if gotBilling != wantBilling {
		t.Fatalf("system.0.text = %q, want %q", gotBilling, wantBilling)
	}
}

func TestAnthropicStandaloneBillingHeaderNotRedactedAsIPv4(t *testing.T) {
	// cc_version=2.1.87.123 has four numeric octets <= 255 and would match an
	// IPv4 rule if the protocol attribution block were extracted as user text.
	body := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.87.123; cc_entrypoint=cli;"},{"type":"text","text":"You are Claude Code."}],"messages":[{"role":"user","content":"hello world"}]}`)

	engine := mustTestEngine(t)
	result, err := engine.Inspect(t.Context(), tokenPolicy(), contract.ProtocolAnthropicMessages, body)
	if err != nil {
		t.Fatalf("Inspect error: %v", err)
	}
	if result.Decision != DecisionAllow {
		t.Fatalf("Decision = %s (findings=%#v), want allow", result.Decision, result.Findings)
	}
}
