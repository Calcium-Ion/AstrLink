package privacy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestSignedAnthropicTurnProtectsSiblingTextAndKeepsToolUse(t *testing.T) {
	const (
		modelEmail = "model.note@acme.org"
		toolEmail  = "tool.param@acme.org"
		codeIdent  = "danmaku_ddl"
	)

	variants := []struct {
		name  string
		block string
	}{
		{
			name:  "signed thinking block",
			block: `{"type":"thinking","thinking":"internal plan","signature":"sig_turn_1"}`,
		},
		{
			name:  "redacted_thinking block",
			block: `{"type":"redacted_thinking","data":"opaque_redacted_bytes"}`,
		},
	}

	for _, variant := range variants {
		for _, mode := range []Mode{ModeRegex, ModeLocalModel} {
			t.Run(variant.name+"/"+string(mode), func(t *testing.T) {
				body := `{"messages":[` +
					`{"role":"user","content":"inspect schema.mbt"},` +
					`{"role":"assistant","content":[` +
					variant.block + `,` +
					`{"type":"thinking","thinking":"unsigned sibling mentions ` + modelEmail + `"},` +
					`{"type":"text","text":"checked ` + "`" + codeIdent + "`" + ` and ` + modelEmail + `"},` +
					`{"type":"tool_use","id":"call_1","name":"lookup","input":{"email":"` + toolEmail + `"}}` +
					`]},` +
					`{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"ok"}]}` +
					`]}`

				model := DetectorFunc(func(ctx context.Context, input DetectInput) ([]Finding, error) {
					for _, seg := range input.Segments {
						if strings.HasPrefix(seg.Path, "/messages/1/content/0/") ||
							strings.HasPrefix(seg.Path, "/messages/1/content/1/") ||
							seg.Path == "/messages/1/content/2/text" {
							t.Fatalf("sealed segment reached local_model detector: %s", seg.Path)
						}
					}
					// Simulate an aggressive local model that would flag danmaku_ddl
					// and every email if it ever saw them.
					findings, err := NewRegexDetector().Detect(ctx, input)
					if err != nil {
						return nil, err
					}
					for index, seg := range input.Segments {
						if pos := strings.Index(seg.Value, codeIdent); pos >= 0 {
							findings = append(findings, Finding{
								Segment:    index,
								Start:      pos,
								End:        pos + len(codeIdent),
								Kind:       KindCommonSecret,
								Confidence: 0.96,
							})
						}
					}
					return findings, nil
				})

				policy := Policy{
					Enabled:       true,
					Mode:          mode,
					LocalModelID:  testLocalModelID,
					MinConfidence: 0.6,
					Action:        ActionRedact,
				}
				result, err := newTestEngine(t, model).Inspect(t.Context(), policy, contract.ProtocolAnthropicMessages, []byte(body))
				if err != nil {
					t.Fatalf("Inspect failed: %v", err)
				}
				if result.Decision != DecisionRedact {
					t.Fatalf("decision = %s, want redact", result.Decision)
				}
				if len(result.Redactions) != 1 || result.Redactions[0].Value != toolEmail {
					t.Fatalf("redactions = %#v, want only %q", result.Redactions, toolEmail)
				}
				rewritten := string(result.Body)
				if strings.Contains(rewritten, toolEmail) {
					t.Fatalf("tool_use.input escaped redaction: %s", rewritten)
				}
				if !strings.Contains(rewritten, "`"+codeIdent+"` and "+modelEmail) {
					t.Fatalf("sealed sibling text was modified: %s", rewritten)
				}
				if !strings.Contains(rewritten, "unsigned sibling mentions "+modelEmail) {
					t.Fatalf("unsigned sibling thinking inside signed turn was modified: %s", rewritten)
				}
			})
		}
	}
}

func TestSignedAnthropicTurnRemasksPriorTurnValuesOnly(t *testing.T) {
	const (
		systemEmail = "sys.owner@acme.org"
		priorEmail  = "alice@acme.org"
		priorIP     = "10.0.0.1"
		modelEmail  = "model.own@acme.org"
		codeIdent   = "danmaku_ddl"
	)

	for _, style := range []contract.PlaceholderStyle{
		contract.PlaceholderStyleToken,
		contract.PlaceholderStyleNatural,
	} {
		t.Run(string(style), func(t *testing.T) {
			body := `{"system":[{"type":"text","text":"owner is ` + systemEmail + `"}],` +
				`"messages":[` +
				`{"role":"user","content":"check ` + priorEmail + ` and host ` + priorIP + `"},` +
				`{"role":"assistant","content":[` +
				`{"type":"thinking","thinking":"thinking keeps ` + priorEmail + ` untouched","signature":"sig_1"},` +
				`{"type":"text","text":"联系` + priorEmail + `确认 ` + systemEmail + `，查看 ` + "`" + codeIdent + "`" + `，` + modelEmail + `，主节点 ` + priorIP + ` 和 10.0.0.10。"}` +
				`]},` +
				`{"role":"user","content":"thanks"}` +
				`]}`

			policy := Policy{
				Enabled: true,
				Mode:    ModeRegex,
				Action:  ActionRedact,
				KindRules: map[Kind]KindRule{
					KindEmail:     {Enabled: true, Style: style},
					KindIPAddress: {Enabled: true, Style: style},
				},
			}
			result, err := newTestEngine(t, nil).Inspect(t.Context(), policy, contract.ProtocolAnthropicMessages, []byte(body))
			if err != nil {
				t.Fatalf("Inspect failed: %v", err)
			}
			if result.Decision != DecisionRedact {
				t.Fatalf("decision = %s, want redact", result.Decision)
			}

			placeholderByValue := make(map[string]string, len(result.Redactions))
			for _, r := range result.Redactions {
				placeholderByValue[r.Value] = r.Placeholder
			}
			for _, wantVal := range []string{systemEmail, priorEmail, priorIP} {
				if placeholderByValue[wantVal] == "" {
					t.Fatalf("missing redaction for %q: %#v", wantVal, result.Redactions)
				}
			}
			if _, leaked := placeholderByValue[modelEmail]; leaked {
				t.Fatalf("model-only email in sealed text should not be redacted: %#v", result.Redactions)
			}

			var doc struct {
				Messages []struct {
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(result.Body, &doc); err != nil {
				t.Fatal(err)
			}
			var assistantBlocks []struct {
				Type     string `json:"type"`
				Thinking string `json:"thinking"`
				Text     string `json:"text"`
			}
			if err := json.Unmarshal(doc.Messages[1].Content, &assistantBlocks); err != nil {
				t.Fatal(err)
			}

			// Signed thinking block stays completely untouched.
			if got := assistantBlocks[0].Thinking; got != "thinking keeps "+priorEmail+" untouched" {
				t.Fatalf("signed thinking changed: %q", got)
			}

			// Sealed sibling text re-masks ONLY prior/system values, leaves model's
			// own values and longer IP 10.0.0.10 verbatim.
			wantText := "联系" + placeholderByValue[priorEmail] +
				"确认 " + placeholderByValue[systemEmail] +
				"，查看 `" + codeIdent + "`，" + modelEmail +
				"，主节点 " + placeholderByValue[priorIP] + " 和 10.0.0.10。"
			if got := assistantBlocks[1].Text; got != wantText {
				t.Fatalf("sealed text mismatch:\ngot =%q\nwant=%q", got, wantText)
			}
		})
	}
}

func TestSignedAnthropicTurnDoesNotContaminateFromLaterOrSameTurn(t *testing.T) {
	const (
		laterEmail    = "carol@acme.org"
		sameTurnEmail = "same.turn@acme.org"
	)

	body := `{"messages":[` +
		`{"role":"user","content":"start"},` +
		`{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"plan","signature":"sig_1"},` +
		`{"type":"text","text":"mentioning ` + laterEmail + ` and ` + sameTurnEmail + `"},` +
		`{"type":"tool_use","id":"call_1","name":"lookup","input":{"email":"` + sameTurnEmail + `"}}` +
		`]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"found ` + laterEmail + `"}]}` +
		`]}`

	policy := Policy{Enabled: true, Mode: ModeRegex, Action: ActionRedact}
	result, err := newTestEngine(t, nil).Inspect(t.Context(), policy, contract.ProtocolAnthropicMessages, []byte(body))
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if result.Decision != DecisionRedact {
		t.Fatalf("decision = %s, want redact", result.Decision)
	}

	var doc struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(result.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var turn1Blocks, turn2Blocks []map[string]any
	if err := json.Unmarshal(doc.Messages[1].Content, &turn1Blocks); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(doc.Messages[2].Content, &turn2Blocks); err != nil {
		t.Fatal(err)
	}

	// Sealed turn 1 text must NOT be retroactively rewritten by same-turn tool_use
	// or by later turn 2 tool_result.
	gotText, _ := turn1Blocks[1]["text"].(string)
	wantText := "mentioning " + laterEmail + " and " + sameTurnEmail
	if gotText != wantText {
		t.Fatalf("sealed text suffered forward/same-turn contamination:\ngot =%q\nwant=%q", gotText, wantText)
	}

	// Same-turn tool_use.input and later-turn tool_result MUST still be redacted.
	toolInput, _ := turn1Blocks[2]["input"].(map[string]any)
	if email, _ := toolInput["email"].(string); email == sameTurnEmail || !strings.HasPrefix(email, "<PRIVATE_EMAIL_") {
		t.Fatalf("same-turn tool_use.input was not redacted: %#v", toolInput)
	}
	toolResult, _ := turn2Blocks[0]["content"].(string)
	if strings.Contains(toolResult, laterEmail) || !strings.Contains(toolResult, "<PRIVATE_EMAIL_") {
		t.Fatalf("later-turn tool_result was not redacted: %q", toolResult)
	}
}

func TestSignedTurnRemaskingDoesNotCorruptExistingPlaceholders(t *testing.T) {
	// Custom regex rule matching a short word "private" in turn 0 must not
	// rewrite inside an already-present natural placeholder in sealed turn 1.
	body := `{"messages":[` +
		`{"role":"user","content":"word private and alice@acme.org"},` +
		`{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"plan","signature":"sig_1"},` +
		`{"type":"text","text":"keep redacted-1234567890ab@private.invalid and <PRIVATE_EMAIL_0123456789abcdef> and word private"}` +
		`]}]}`

	policy := Policy{
		Enabled:     true,
		Mode:        ModeRegex,
		RegexSource: contract.PolicyRegexSourceCustom,
		CustomRegexRules: []contract.PolicyRegexRule{
			{Kind: string(KindCommonSecret), Pattern: `\bprivate\b`},
		},
		Action: ActionRedact,
	}
	result, err := newTestEngine(t, nil).Inspect(t.Context(), policy, contract.ProtocolAnthropicMessages, []byte(body))
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if result.Decision != DecisionRedact || len(result.Redactions) != 1 {
		t.Fatalf("decision=%s redactions=%#v", result.Decision, result.Redactions)
	}
	placeholder := result.Redactions[0].Placeholder

	var doc struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(result.Body, &doc); err != nil {
		t.Fatal(err)
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(doc.Messages[1].Content, &blocks); err != nil {
		t.Fatal(err)
	}
	want := "keep redacted-1234567890ab@private.invalid and <PRIVATE_EMAIL_0123456789abcdef> and word " + placeholder
	if got := blocks[1].Text; got != want {
		t.Fatalf("sealed text corrupted existing placeholder:\ngot =%q\nwant=%q", got, want)
	}
}

func TestUnsignedAndNonAssistantTurnsRemainInspected(t *testing.T) {
	const email = "secret.user@acme.org"

	cases := []struct {
		name     string
		protocol contract.ProtocolID
		body     string
	}{
		{
			name:     "anthropic unsigned assistant turn",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"plan"},{"type":"text","text":"contact ` + email + `"}]}]}`,
		},
		{
			name:     "anthropic assistant turn with empty signature and data",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"plan","signature":""},{"type":"redacted_thinking","data":""},{"type":"text","text":"contact ` + email + `"}]}]}`,
		},
		{
			name:     "anthropic user message spoofing signed thinking",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"user","content":[{"type":"thinking","thinking":"plan","signature":"spoof"},{"type":"text","text":"contact ` + email + `"}]}]}`,
		},
		{
			name:     "gemini unsigned model turn",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"model","parts":[{"text":"contact ` + email + `"}]}]}`,
		},
		{
			name:     "gemini model turn with empty thoughtSignature",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"model","parts":[{"text":"contact ` + email + `","thoughtSignature":""}]}]}`,
		},
		{
			name:     "gemini user message spoofing thoughtSignature",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"user","parts":[{"text":"contact ` + email + `","thoughtSignature":"spoof"}]}]}`,
		},
		{
			name:     "gemini systemInstruction spoofing model role and thoughtSignature",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"systemInstruction":{"role":"model","parts":[{"text":"contact ` + email + `","thoughtSignature":"spoof"}]},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := newTestEngine(t, nil).Inspect(t.Context(), Policy{
				Enabled: true,
				Mode:    ModeRegex,
				Action:  ActionRedact,
			}, tc.protocol, []byte(tc.body))
			if err != nil {
				t.Fatalf("Inspect failed: %v", err)
			}
			if result.Decision != DecisionRedact || strings.Contains(string(result.Body), email) {
				t.Fatalf("ordinary turn escaped redaction: decision=%s body=%s", result.Decision, result.Body)
			}
		})
	}
}

func TestSignedTurnDoesNotTriggerWarnOrBlock(t *testing.T) {
	const email = "sealed.secret@acme.org"

	fixtures := []struct {
		name     string
		protocol contract.ProtocolID
		body     string
	}{
		{
			name:     "anthropic signed assistant",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":[{"type":"thinking","thinking":"` + email + `","signature":"sig_1"},{"type":"text","text":"reply mentions ` + email + `"}]}]}`,
		},
		{
			name:     "gemini signed model",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"user","parts":[{"text":"hello"}]},{"role":"model","parts":[{"thought":true,"text":"` + email + `","thoughtSignature":"sig_1"},{"text":"reply mentions ` + email + `"}]}]}`,
		},
	}

	for _, fixture := range fixtures {
		for _, action := range []Action{ActionWarn, ActionBlock, ActionRedact} {
			t.Run(fixture.name+"/"+string(action), func(t *testing.T) {
				result, err := newTestEngine(t, nil).Inspect(t.Context(), Policy{
					Enabled: true,
					Mode:    ModeRegex,
					Action:  action,
				}, fixture.protocol, []byte(fixture.body))
				if err != nil {
					t.Fatalf("Inspect failed: %v", err)
				}
				if result.Decision != DecisionAllow || len(result.Findings) != 0 || result.Body != nil {
					t.Fatalf("sealed turn triggered %s: decision=%s findings=%#v", action, result.Decision, result.Findings)
				}
			})
		}
	}
}

func TestSignedGeminiTurnProtectsThoughtsAndTextRemasksPriorTurnAndRedactsFunctionCall(t *testing.T) {
	const (
		priorEmail = "alice@acme.org"
		modelEmail = "model.own@acme.org"
		laterEmail = "later@acme.org"
		toolEmail  = "tool.arg@acme.org"
	)

	for _, sigField := range []string{"thoughtSignature", "thought_signature"} {
		t.Run(sigField, func(t *testing.T) {
			body := `{"contents":[` +
				`{"role":"user","parts":[{"text":"help ` + priorEmail + `"}]},` +
				`{"role":"model","parts":[` +
				`{"thought":true,"text":"thought mentions ` + priorEmail + ` and ` + modelEmail + `","` + sigField + `":"sig_gemini_1"},` +
				`{"text":"echo ` + priorEmail + `, own ` + modelEmail + `, later ` + laterEmail + `, tool ` + toolEmail + `"},` +
				`{"functionCall":{"name":"lookup","args":{"email":"` + toolEmail + `"}}}` +
				`]},` +
				`{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"result":"` + laterEmail + `"}}}]}]` +
				`}`

			model := DetectorFunc(func(ctx context.Context, input DetectInput) ([]Finding, error) {
				for _, seg := range input.Segments {
					if seg.Path == "/contents/1/parts/0/text" || seg.Path == "/contents/1/parts/1/text" {
						t.Fatalf("sealed gemini part reached detector: %s", seg.Path)
					}
				}
				return NewRegexDetector().Detect(ctx, input)
			})

			result, err := newTestEngine(t, model).Inspect(t.Context(), Policy{
				Enabled:       true,
				Mode:          ModeLocalModel,
				LocalModelID:  testLocalModelID,
				MinConfidence: 0.6,
				Action:        ActionRedact,
			}, contract.ProtocolGoogleGenerateContent, []byte(body))
			if err != nil {
				t.Fatalf("Inspect failed: %v", err)
			}
			if result.Decision != DecisionRedact {
				t.Fatalf("decision = %s, want redact", result.Decision)
			}

			placeholderByValue := make(map[string]string, len(result.Redactions))
			for _, r := range result.Redactions {
				placeholderByValue[r.Value] = r.Placeholder
			}
			if placeholderByValue[priorEmail] == "" || placeholderByValue[toolEmail] == "" || placeholderByValue[laterEmail] == "" {
				t.Fatalf("missing expected redactions: %#v", result.Redactions)
			}
			if placeholderByValue[modelEmail] != "" {
				t.Fatalf("model-only email in sealed part was redacted: %#v", result.Redactions)
			}

			var doc struct {
				Contents []struct {
					Parts []map[string]any `json:"parts"`
				} `json:"contents"`
			}
			if err := json.Unmarshal(result.Body, &doc); err != nil {
				t.Fatal(err)
			}

			// Thought part keeps exact bytes (never restored by ResponseRestore).
			if got, _ := doc.Contents[1].Parts[0]["text"].(string); got != "thought mentions "+priorEmail+" and "+modelEmail {
				t.Fatalf("gemini thought part modified: %q", got)
			}

			// Sibling text part re-masks ONLY priorEmail; modelEmail, laterEmail, and
			// same-turn toolEmail stay verbatim.
			wantText := "echo " + placeholderByValue[priorEmail] +
				", own " + modelEmail +
				", later " + laterEmail +
				", tool " + toolEmail
			if got, _ := doc.Contents[1].Parts[1]["text"].(string); got != wantText {
				t.Fatalf("gemini sealed text mismatch:\ngot =%q\nwant=%q", got, wantText)
			}

			// functionCall.args in the same signed turn IS still redacted.
			fnCall, _ := doc.Contents[1].Parts[2]["functionCall"].(map[string]any)
			args, _ := fnCall["args"].(map[string]any)
			if got, _ := args["email"].(string); got != placeholderByValue[toolEmail] {
				t.Fatalf("gemini functionCall.args not redacted: %#v", args)
			}
		})
	}

	t.Run("non-thought text part carrying thoughtSignature directly is sealed and re-masks prior turn", func(t *testing.T) {
		body := `{"contents":[` +
			`{"role":"user","parts":[{"text":"help ` + priorEmail + `"}]},` +
			`{"role":"model","parts":[{"text":"echo ` + priorEmail + ` and own ` + modelEmail + `","thoughtSignature":"sig_direct_text"}]}]}`

		model := DetectorFunc(func(ctx context.Context, input DetectInput) ([]Finding, error) {
			for _, seg := range input.Segments {
				if seg.Path == "/contents/1/parts/0/text" {
					t.Fatalf("directly signed non-thought text reached detector: %s", seg.Path)
				}
			}
			return NewRegexDetector().Detect(ctx, input)
		})

		result, err := newTestEngine(t, model).Inspect(t.Context(), Policy{
			Enabled:       true,
			Mode:          ModeLocalModel,
			LocalModelID:  testLocalModelID,
			MinConfidence: 0.6,
			Action:        ActionRedact,
		}, contract.ProtocolGoogleGenerateContent, []byte(body))
		if err != nil {
			t.Fatalf("Inspect failed: %v", err)
		}
		if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != priorEmail {
			t.Fatalf("unexpected redactions: decision=%s redactions=%#v", result.Decision, result.Redactions)
		}
		var doc struct {
			Contents []struct {
				Parts []map[string]any `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(result.Body, &doc); err != nil {
			t.Fatal(err)
		}
		wantText := "echo " + result.Redactions[0].Placeholder + " and own " + modelEmail
		if got, _ := doc.Contents[1].Parts[0]["text"].(string); got != wantText {
			t.Fatalf("directly signed text mismatch:\ngot =%q\nwant=%q", got, wantText)
		}
	})
}
