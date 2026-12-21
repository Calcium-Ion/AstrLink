package ingress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

// fakeAnthropicGenAIBridge emulates anthropic-genai-bridge signing an
// assistant turn's thinking + sibling text Part layout into thinking.signature
// and rejecting any subsequent turn where the byte length or content of a
// signed turn's thinking or text block was altered.
type fakeAnthropicGenAIBridge struct {
	attempts    int
	seenBodies  []string
	partLayouts map[string]string
}

func newFakeAnthropicGenAIBridge() *fakeAnthropicGenAIBridge {
	return &fakeAnthropicGenAIBridge{
		partLayouts: make(map[string]string),
	}
}

func (bridge *fakeAnthropicGenAIBridge) sign(thinking, text string) string {
	layout := fmt.Sprintf("thinking:%d:%s|text:%d:%s", len(thinking), thinking, len(text), text)
	sum := sha256.Sum256([]byte(layout))
	sig := "genai_sig_" + hex.EncodeToString(sum[:8])
	bridge.partLayouts[sig] = layout
	return sig
}

func (bridge *fakeAnthropicGenAIBridge) verifySignedHistory(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return ""
	}
	for _, msg := range req.Messages {
		if msg.Role != "assistant" {
			continue
		}
		var blocks []struct {
			Type      string `json:"type"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
			Text      string `json:"text"`
		}
		if json.Unmarshal(msg.Content, &blocks) != nil {
			continue
		}
		var sig, thinking, text string
		for _, block := range blocks {
			switch block.Type {
			case "thinking":
				if block.Signature != "" {
					sig = block.Signature
					thinking = block.Thinking
				}
			case "text":
				text += block.Text
			}
		}
		if sig == "" {
			continue
		}
		expected, ok := bridge.partLayouts[sig]
		if !ok {
			return "Error handling request Signed GenAI history contains content outside its Part layout"
		}
		actual := fmt.Sprintf("thinking:%d:%s|text:%d:%s", len(thinking), thinking, len(text), text)
		if actual != expected {
			return "Error handling request Signed GenAI history no longer matches its text Part boundaries"
		}
	}
	return ""
}

func TestPrivacyMultiTurnSignedAnthropicGenAIBridgePreservesPartLayout(t *testing.T) {
	const (
		turn1Email = "alice@acme.org"
		modelEmail = "assistant-note@acme.org"
		turn2Email = "carol@acme.org"
		codeIdent  = "danmaku_ddl"
	)

	bridge := newFakeAnthropicGenAIBridge()
	regexDetector := privacy.NewRegexDetector()
	// Simulate local_model: flags everything regex finds PLUS aggressively flags
	// danmaku_ddl with high confidence if any segment containing it reaches the
	// detector.
	aggressiveModel := privacy.DetectorFunc(func(ctx context.Context, input privacy.DetectInput) ([]privacy.Finding, error) {
		findings, err := regexDetector.Detect(ctx, input)
		if err != nil {
			return nil, err
		}
		for idx, seg := range input.Segments {
			if pos := strings.Index(seg.Value, codeIdent); pos >= 0 {
				findings = append(findings, privacy.Finding{
					Segment:    idx,
					Start:      pos,
					End:        pos + len(codeIdent),
					Kind:       privacy.KindCommonSecret,
					Confidence: 0.96,
				})
			}
		}
		return findings, nil
	})

	policy := contract.DefaultFailurePolicy()
	policy.InitialDelayMS = 0
	policy.MaxRetries = 2
	privacyPolicy := privacy.Policy{
		Enabled:         true,
		Mode:            privacy.ModeLocalModel,
		LocalModelID:    "model_00000000000000000000000000000001",
		MinConfidence:   0.6,
		Action:          privacy.ActionRedact,
		ResponseRestore: true,
		KindRules: map[privacy.Kind]privacy.KindRule{
			privacy.KindEmail:        {Enabled: true, Style: contract.PlaceholderStyleNatural},
			privacy.KindCommonSecret: {Enabled: true, Style: contract.PlaceholderStyleToken},
		},
	}

	var turn1WirePlaceholder string
	handler := NewWithDependencies(Dependencies{
		Resolver:      candidateResolver{candidates: thinkingCandidates(policy, 6, "gemini-2.5-pro", "gemini-2.5-pro")},
		PrivacyFilter: testPrivacyEngine(t, privacyPolicy, aggressiveModel),
		Forwarder: transport.New(roundTripFunc(func(request *http.Request) (*http.Response, error) {
			bridge.attempts++
			data, err := io.ReadAll(request.Body)
			if err != nil {
				t.Fatal(err)
			}
			bridge.seenBodies = append(bridge.seenBodies, string(data))

			if msg := bridge.verifySignedHistory(data); msg != "" {
				errPayload, _ := json.Marshal(map[string]any{
					"type": "error",
					"error": map[string]any{
						"type":    "bad_response_status_code",
						"message": msg,
					},
				})
				return jsonResponse(http.StatusInternalServerError, string(errPayload)), nil
			}

			// Extract the natural email placeholder sent by AstrLink on turn 1.
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				t.Fatal(err)
			}
			if len(req.Messages) == 1 {
				userText, _ := req.Messages[0].Content.(string)
				if strings.Contains(userText, turn1Email) {
					t.Fatalf("turn 1 plaintext email leaked to upstream: %s", userText)
				}
				fields := strings.Fields(userText)
				for _, field := range fields {
					if strings.HasSuffix(field, "@private.invalid") {
						turn1WirePlaceholder = field
					}
				}
				if turn1WirePlaceholder == "" {
					t.Fatalf("expected natural placeholder in turn 1: %s", userText)
				}
				thinking := "Planning response for " + turn1WirePlaceholder + " and `" + codeIdent + "`"
				text := "Checked `" + codeIdent + "` for " + turn1WirePlaceholder + " (cc " + modelEmail + ")."
				sig := bridge.sign(thinking, text)
				reply, _ := json.Marshal(map[string]any{
					"id":   "msg_turn_1",
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{
						{"type": "thinking", "thinking": thinking, "signature": sig},
						{"type": "text", "text": text},
					},
				})
				return jsonResponse(http.StatusOK, string(reply)), nil
			}

			// Turn 2 succeeded signature verification!
			if strings.Contains(string(data), turn1Email) || strings.Contains(string(data), turn2Email) {
				t.Fatalf("plaintext user email leaked on turn 2: %s", data)
			}
			return jsonResponse(http.StatusOK, `{"id":"msg_turn_2","type":"message","role":"assistant","content":[{"type":"text","text":"turn 2 ok"}]}`), nil
		})),
	})

	// Turn 1: user sends a request with turn1Email.
	turn1Body := `{"model":"public","max_tokens":1024,"messages":[{"role":"user","content":"please inspect ` + turn1Email + ` and ` + "`" + codeIdent + "`" + `"}]}`
	req1 := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(turn1Body))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("turn 1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	// Verify ResponseRestore restored turn1Email in text while keeping thinking untouched.
	var turn1Resp struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &turn1Resp); err != nil {
		t.Fatal(err)
	}
	if len(turn1Resp.Content) != 2 {
		t.Fatalf("unexpected turn 1 content: %#v", turn1Resp.Content)
	}
	restoredText, _ := turn1Resp.Content[1]["text"].(string)
	if !strings.Contains(restoredText, turn1Email) {
		t.Fatalf("turn 1 text was not restored for client: %q", restoredText)
	}
	thinkingText, _ := turn1Resp.Content[0]["thinking"].(string)
	if !strings.Contains(thinkingText, turn1WirePlaceholder) {
		t.Fatalf("turn 1 thinking should keep wire placeholder: %q", thinkingText)
	}

	// Turn 2: client echoes turn 1 assistant message verbatim (with restored text!)
	// and adds a new user turn containing turn2Email.
	turn2Payload, _ := json.Marshal(map[string]any{
		"model":      "public",
		"max_tokens": 1024,
		"messages": []map[string]any{
			{"role": "user", "content": "please inspect " + turn1Email + " and `" + codeIdent + "`"},
			{"role": "assistant", "content": turn1Resp.Content},
			{"role": "user", "content": "now also check " + turn2Email},
		},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(turn2Payload))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "turn 2 ok") {
		t.Fatalf("turn 2 failed signed layout verification: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if bridge.attempts != 2 {
		t.Fatalf("bridge attempts = %d, want 2 (1 per turn, 0 retries)", bridge.attempts)
	}

	// Turn 3 (negative test): client tampers with the signed assistant text so
	// the bridge returns HTTP 500 Signed GenAI history mismatch -> ingress must
	// stop immediately on attempt 1 with 0 retries / 0 failovers.
	tampered := make([]map[string]any, len(turn1Resp.Content))
	for i, blk := range turn1Resp.Content {
		copyBlk := make(map[string]any, len(blk))
		for k, v := range blk {
			copyBlk[k] = v
		}
		tampered[i] = copyBlk
	}
	tampered[1]["text"] = restoredText + " tampered"
	turn3Payload, _ := json.Marshal(map[string]any{
		"model":      "public",
		"max_tokens": 1024,
		"messages": []map[string]any{
			{"role": "user", "content": "please inspect " + turn1Email + " and `" + codeIdent + "`"},
			{"role": "assistant", "content": tampered},
			{"role": "user", "content": "continue"},
		},
	})
	attemptsBefore := bridge.attempts
	req3 := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(turn3Payload))
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusInternalServerError {
		t.Fatalf("tampered turn status = %d, want 500 (body=%s)", rec3.Code, rec3.Body.String())
	}
	if bridge.attempts-attemptsBefore != 1 {
		t.Fatalf("tampered turn made %d upstream attempts, want 1 (no retry/failover)", bridge.attempts-attemptsBefore)
	}
	if !strings.Contains(rec3.Body.String(), "Signed GenAI history") {
		t.Fatalf("tampered turn body = %s, want Signed GenAI history error", rec3.Body.String())
	}
}
