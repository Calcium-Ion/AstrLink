package systemprompt

import (
	"bytes"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
)

func TestClaudeBillingFingerprintVectors(t *testing.T) {
	for _, test := range []struct {
		name   string
		text   string
		semver string
		want   string
	}{
		{
			name:   "short text pads out-of-bounds indices with zero",
			text:   "hi",
			semver: "2.1.332",
			want:   "18b",
		},
		{
			name:   "url prompt on 2.1.332",
			text:   "https://github.com/example/private-repo please review",
			semver: "2.1.332",
			want:   "7af",
		},
		{
			name:   "url prompt on 2.1.333",
			text:   "https://github.com/example/private-repo please review",
			semver: "2.1.333",
			want:   "60e",
		},
		{
			name: "utf-16 surrogate pair shifts subsequent indices by two",
			// 🚀 takes UTF-16 indices 0 and 1, so index 4 is 'c', 7 is 'f', 20 is 's'.
			text:   "🚀abcdefghijklmnopqrstuv",
			semver: "2.1.333",
			want:   "c04",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := claudeBillingFingerprint(test.text, test.semver); got != test.want {
				t.Fatalf("claudeBillingFingerprint(%q, %q) = %q, want %q", test.text, test.semver, got, test.want)
			}
		})
	}
}

func TestIsStandaloneClaudeAttribution(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want bool
	}{
		{"single line", "x-anthropic-billing-header: cc_version=2.1.87.123; cc_entrypoint=cli;", true},
		{"trailing blank lines", "  X-Anthropic-Billing-Header: cc_version=2.1.333.672;\n  \r\n", true},
		{"billing plus prompt", "x-anthropic-billing-header: cc_version=2.1.333.672;\nYou are Claude Code.", false},
		{"ordinary system prompt", "You are Claude Code, Anthropic's official CLI for Claude.", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := IsStandaloneClaudeAttribution(test.text); got != test.want {
				t.Fatalf("IsStandaloneClaudeAttribution(%q) = %v, want %v", test.text, got, test.want)
			}
		})
	}
}

func TestRefreshClaudeBillingFingerprint(t *testing.T) {
	t.Run("redacted first user block refreshes fp3 and preserves raw json", func(t *testing.T) {
		origText := "https://github.com/example/private-repo please clone this repo"
		redactedText := "<PRIVATE_URL_8e7dc2a73c30f656> please clone this repo"
		origFP := claudeBillingFingerprint(origText, "2.1.333")
		wantFP := claudeBillingFingerprint(redactedText, "2.1.333")
		if origFP == wantFP {
			t.Fatalf("test fixture collision: origFP == wantFP == %s", origFP)
		}

		before := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=sdk-cli;"},{"type":"text","text":"You are Claude Code","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nctx\n</system-reminder>\n"},{"type":"text","text":"` + origText + `"}]}],"max_tokens":16000}`)
		after := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=sdk-cli;"},{"type":"text","text":"You are Claude Code","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nctx\n</system-reminder>\n"},{"type":"text","text":"` + redactedText + `"}]}],"max_tokens":16000}`)

		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil {
			t.Fatalf("RefreshClaudeBillingFingerprint error: %v", err)
		}
		if !changed {
			t.Fatal("expected fp3 to be refreshed")
		}
		gotHeader := ojson.GetBytes(updated, "system.0.text").Str
		wantHeader := "x-anthropic-billing-header: cc_version=2.1.333." + wantFP + "; cc_entrypoint=sdk-cli;"
		if gotHeader != wantHeader {
			t.Fatalf("system.0.text = %q, want %q", gotHeader, wantHeader)
		}
		// Other fields and order must remain untouched.
		if got := ojson.GetBytes(updated, "system.1.cache_control.type").Str; got != "ephemeral" {
			t.Fatalf("cache_control lost: %s", updated)
		}
		if !bytes.HasSuffix(updated, []byte(`,"max_tokens":16000}`)) {
			t.Fatalf("trailing JSON structure altered: %s", updated)
		}
	})

	t.Run("string user content and string system", func(t *testing.T) {
		origText := "Check https://internal.example.org/app/settings please"
		redactedText := "Check <PRIVATE_URL_1122334455667788> please"
		origFP := claudeBillingFingerprint(origText, "2.1.332")
		wantFP := claudeBillingFingerprint(redactedText, "2.1.332")

		before := []byte(`{"system":"x-anthropic-billing-header: cc_version=2.1.332.` + origFP + `; cc_entrypoint=cli;\nYou are Claude Code.","messages":[{"role":"user","content":"` + origText + `"}]}`)
		after := []byte(`{"system":"x-anthropic-billing-header: cc_version=2.1.332.` + origFP + `; cc_entrypoint=cli;\nYou are Claude Code.","messages":[{"role":"user","content":"` + redactedText + `"}]}`)

		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil || !changed {
			t.Fatalf("RefreshClaudeBillingFingerprint = changed:%v err:%v", changed, err)
		}
		want := "x-anthropic-billing-header: cc_version=2.1.332." + wantFP + "; cc_entrypoint=cli;\nYou are Claude Code."
		if got := ojson.GetBytes(updated, "system").Str; got != want {
			t.Fatalf("system = %q, want %q", got, want)
		}
	})

	t.Run("inline leading system-reminder stripped before hashing", func(t *testing.T) {
		userPart := "Open https://secret.example.com/repo and explain it"
		redactedPart := "Open <PRIVATE_URL_aabbccddeeff0011> and explain it"
		origFP := claudeBillingFingerprint(userPart, "2.1.333")
		wantFP := claudeBillingFingerprint(redactedPart, "2.1.333")

		before := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"<system-reminder>git status</system-reminder>\n` + userPart + `"}]}`)
		after := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"<system-reminder>git status</system-reminder>\n` + redactedPart + `"}]}`)

		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil || !changed {
			t.Fatalf("RefreshClaudeBillingFingerprint = changed:%v err:%v", changed, err)
		}
		want := "x-anthropic-billing-header: cc_version=2.1.333." + wantFP + "; cc_entrypoint=cli;"
		if got := ojson.GetBytes(updated, "system.0.text").Str; got != want {
			t.Fatalf("system.0.text = %q, want %q", got, want)
		}
	})

	t.Run("skips local-command-caveat and tracks actual hashed block", func(t *testing.T) {
		// Position 20 lands inside the URL so redacting it changes fp3.
		cmdBlock := "<command-name>/open https://corp.example.com</command-name>"
		redactedCmd := "<command-name>/open <PRIVATE_URL_1111222233334444></command-name>"
		origFP := claudeBillingFingerprint(cmdBlock, "2.1.332")
		wantFP := claudeBillingFingerprint(redactedCmd, "2.1.332")
		if origFP == wantFP {
			t.Fatalf("test fixture collision: origFP == wantFP == %s", origFP)
		}

		before := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.332.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>note</system-reminder>"},{"type":"text","text":"<local-command-caveat>caveat</local-command-caveat>"},{"type":"text","text":"` + cmdBlock + `"}]}]}`)
		after := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.332.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>note</system-reminder>"},{"type":"text","text":"<local-command-caveat>caveat</local-command-caveat>"},{"type":"text","text":"` + redactedCmd + `"}]}]}`)

		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil || !changed {
			t.Fatalf("RefreshClaudeBillingFingerprint = changed:%v err:%v", changed, err)
		}
		want := "x-anthropic-billing-header: cc_version=2.1.332." + wantFP + "; cc_entrypoint=cli;"
		if got := ojson.GetBytes(updated, "system.0.text").Str; got != want {
			t.Fatalf("system.0.text = %q, want %q", got, want)
		}
	})

	t.Run("later turn edit leaves fp3 untouched", func(t *testing.T) {
		first := "Summarize the architecture of this codebase"
		origFP := claudeBillingFingerprint(first, "2.1.333")
		before := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"` + first + `"},{"role":"assistant","content":"Sure."},{"role":"user","content":"Check https://internal.example.com/a"}]}`)
		after := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"` + first + `"},{"role":"assistant","content":"Sure."},{"role":"user","content":"Check <PRIVATE_URL_deadbeef00112233>"}]}`)

		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil || changed || !bytes.Equal(updated, after) {
			t.Fatalf("expected no-op when first user text is unchanged: changed=%v err=%v", changed, err)
		}
	})

	t.Run("does not forge fp3 when original fp3 did not match", func(t *testing.T) {
		before := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.abc; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"https://internal.example.com/secret"}]}`)
		after := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.abc; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"<PRIVATE_URL_deadbeef00112233>"}]}`)

		// Guard against the 1/4096 chance "abc" accidentally equals the real hash.
		if claudeBillingFingerprint("https://internal.example.com/secret", "2.1.333") == "abc" {
			t.Fatal("fixture collision")
		}
		updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after)
		if err != nil || changed || !bytes.Equal(updated, after) {
			t.Fatalf("must not synthesize fp3 for non-matching input: changed=%v err=%v body=%s", changed, err, updated)
		}
	})

	t.Run("version without fp3 suffix or non-anthropic protocol is a no-op", func(t *testing.T) {
		before := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"https://a.example.com"}]}`)
		after := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333; cc_entrypoint=cli;"}],"messages":[{"role":"user","content":"<PRIVATE_URL_1234567890abcdef>"}]}`)
		if updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolAnthropicMessages, before, after); err != nil || changed || !bytes.Equal(updated, after) {
			t.Fatalf("expected no-op without fp3 suffix: changed=%v err=%v", changed, err)
		}
		if updated, changed, err := RefreshClaudeBillingFingerprint(contract.ProtocolOpenAIChat, before, after); err != nil || changed || !bytes.Equal(updated, after) {
			t.Fatalf("expected no-op for non-anthropic protocol: changed=%v err=%v", changed, err)
		}
	})
}
