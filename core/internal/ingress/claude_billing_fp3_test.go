package ingress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

func testClaudeBillingFP3(text, semver string) string {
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

func TestIngressPrivacyRedactionRefreshesClaudeBillingFP3(t *testing.T) {
	origPrompt := "https://internal.corp.example/org/service please review this repository"
	origFP := testClaudeBillingFP3(origPrompt, "2.1.333")
	payload := `{"model":"claude-opus-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.` + origFP + `; cc_entrypoint=sdk-cli;"},{"type":"text","text":"You are a Claude agent, built on Anthropic's Claude Agent SDK.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nattribution\n</system-reminder>\n"},{"type":"text","text":"` + origPrompt + `"}]}],"max_tokens":1024}`

	policy := privacy.Policy{
		Enabled: true,
		Mode:    privacy.ModeRegex,
		Action:  privacy.ActionRedact,
		KindRules: map[privacy.Kind]privacy.KindRule{
			privacy.KindURL: {Enabled: true, Style: contract.PlaceholderStyleToken},
		},
	}
	filter := testPrivacyEngine(t, policy, nil)
	upstream := validEndpoint(contract.ProtocolAnthropicMessages, false)

	var forwarded []byte
	handler := NewWithDependencies(Dependencies{
		Resolver: resolverFunc(func(_ context.Context, _ endpoint.ResolveRequest) (endpoint.Resolved, error) {
			return endpoint.Resolved{Endpoint: upstream}, nil
		}),
		PrivacyFilter: filter,
		Forwarder: forwarderFunc(func(writer http.ResponseWriter, request *http.Request, _ transport.Target) error {
			var err error
			forwarded, err = io.ReadAll(request.Body)
			if err != nil {
				return err
			}
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(writer, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`)
			return nil
		}),
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("User-Agent", "claude-cli/2.1.333 (external, sdk-cli)")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	redactedPrompt := ojson.GetBytes(forwarded, "messages.0.content.1.text").Str
	if !strings.HasPrefix(redactedPrompt, "<PRIVATE_URL_") {
		t.Fatalf("expected URL redacted in forwarded body, got %q", redactedPrompt)
	}
	wantFP := testClaudeBillingFP3(redactedPrompt, "2.1.333")
	if wantFP == origFP {
		t.Fatalf("expected fp3 to change after URL redaction, stayed %s", wantFP)
	}
	gotBilling := ojson.GetBytes(forwarded, "system.0.text").Str
	wantBilling := "x-anthropic-billing-header: cc_version=2.1.333." + wantFP + "; cc_entrypoint=sdk-cli;"
	if gotBilling != wantBilling {
		t.Fatalf("forwarded system.0.text = %q, want %q", gotBilling, wantBilling)
	}
}
