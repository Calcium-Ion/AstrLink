package privacy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

func spanModelDetector(t *testing.T, needle string, kind Kind, confidence float64) Detector {
	t.Helper()
	return DetectorFunc(func(_ context.Context, input DetectInput) ([]Finding, error) {
		var findings []Finding
		for index, segment := range input.Segments {
			for offset := 0; ; {
				found := strings.Index(segment.Value[offset:], needle)
				if found < 0 {
					break
				}
				start := offset + found
				findings = append(findings, Finding{
					Segment:    index,
					Start:      start,
					End:        start + len(needle),
					Kind:       kind,
					Confidence: confidence,
				})
				offset = start + len(needle)
			}
		}
		return findings, nil
	})
}

func inspectLocalModelText(
	t *testing.T,
	action Action,
	text string,
	span string,
	kind Kind,
	confidence float64,
) Result {
	t.Helper()
	encoded, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"messages":[{"role":"user","content":` + string(encoded) + `}]}`
	engine := newTestEngine(t, spanModelDetector(t, span, kind, confidence))
	result, err := engine.Inspect(context.Background(), Policy{
		Enabled:       true,
		Mode:          ModeLocalModel,
		LocalModelID:  testLocalModelID,
		MinConfidence: 0.6,
		Action:        action,
	}, contract.ProtocolOpenAIChat, []byte(body))
	if err != nil {
		t.Fatalf("Inspect(%q): %v", text, err)
	}
	return result
}

func TestLocalModelFilterRejectsPnpmPackagesAndInvalidEmails(t *testing.T) {
	cases := []struct {
		name string
		text string
		span string
	}{
		{
			name: "pnpm scoped package full",
			text: "node_modules/.pnpm/@opentelemetry+api@1.9.1/node_modules",
			span: "@opentelemetry+api@1.9.1",
		},
		{
			name: "pnpm scoped package after leading at",
			text: "node_modules/.pnpm/@opentelemetry+api@1.9.1/node_modules",
			span: "opentelemetry+api@1.9.1",
		},
		{
			name: "pnpm scoped package sdk-trace-base",
			text: "node_modules/.pnpm/@opentelemetry+sdk-trace-base@1.9.1/package.json",
			span: "opentelemetry+sdk-trace-base@1.9.1",
		},
		{
			name: "npm scoped package slash version",
			text: "installing @scope/pkg@1.9.1 now",
			span: "scope/pkg@1.9.1",
		},
		{
			name: "npm scoped package slash alpha suffix",
			text: "installing @scope/pkg@1.9.beta now",
			span: "pkg@1.9.beta",
		},
		{
			name: "pnpm scoped package plus alpha suffix",
			text: "node_modules/.pnpm/@scope+pkg@1.9.beta/index.js",
			span: "scope+pkg@1.9.beta",
		},
		{
			name: "semver prerelease numeric tail",
			text: "package@2.0.0-beta.1",
			span: "package@2.0.0-beta.1",
		},
		{
			name: "semver prerelease hyphenated tail",
			text: "package@2.0.0-beta",
			span: "package@2.0.0-beta",
		},
		{
			name: "dist tag without dot",
			text: "npm install foo@latest",
			span: "foo@latest",
		},
		{
			name: "partial version prefix before dot digit",
			text: "package@1.2.rc.1",
			span: "package@1.2.rc",
		},
		{
			name: "partial version prefix before hyphen",
			text: "package@1.2.beta-1",
			span: "package@1.2.beta",
		},
		{
			name: "partial version prefix mid label",
			text: "package@1.2.rc1",
			span: "package@1.2.rc",
		},
		{
			name: "pnpm peer dependency underscore boundary",
			text: "pkg@1.2.rc_react@18.2.0",
			span: "pkg@1.2.rc",
		},
		{
			name: "single label host",
			text: "user@localhost",
			span: "user@localhost",
		},
		{
			name: "consecutive dots in local part",
			text: "bad..name@example.org",
			span: "bad..name@example.org",
		},
		{
			name: "leading hyphen in domain label",
			text: "user@-bad.org",
			span: "user@-bad.org",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, action := range []Action{ActionRedact, ActionBlock, ActionWarn} {
				result := inspectLocalModelText(t, action, tc.text, tc.span, KindEmail, 0.90)
				if result.Decision != DecisionAllow || len(result.Findings) != 0 || len(result.SuppressedFindings) != 0 {
					t.Fatalf("%s: false positive survived: decision=%s findings=%#v suppressed=%#v",
						action, result.Decision, result.Findings, result.SuppressedFindings)
				}
			}
		})
	}
}

func TestLocalModelFilterKeepsValidEmailsAndSuppressionSemantics(t *testing.T) {
	validCases := []struct {
		name string
		text string
		span string
	}{
		{name: "subdomain multi-part TLD", text: "contact user@sub.domain.co.uk now", span: "user@sub.domain.co.uk"},
		{name: "plus addressing", text: "from alice+billing@company.org", span: "alice+billing@company.org"},
		{name: "numeric SLD provider", text: "mail someone@163.com today", span: "someone@163.com"},
		{name: "punycode TLD", text: "contact user@example.xn--fiqs8s", span: "user@example.xn--fiqs8s"},
		{name: "sentence ending dot outside", text: "mail user@company.org.", span: "user@company.org"},
		{name: "sentence ending dot inside", text: "mail user@company.org.", span: "user@company.org."},
		{name: "angle bracketed email", text: "Author: Dev <dev@company.org>", span: "<dev@company.org>"},
		{name: "mailto prefix included", text: "href=mailto:dev@company.org", span: "mailto:dev@company.org"},
		{name: "surrounded by CJK text", text: "联系alice@company.org确认", span: "alice@company.org"},
		{name: "second email after slash", text: "bob@corp.org/alice@company.org", span: "alice@company.org"},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindEmail, 0.92)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("valid email was dropped: decision=%s redactions=%#v", result.Decision, result.Redactions)
			}
		})
	}

	t.Run("natural placeholder stays SuppressionPlaceholder", func(t *testing.T) {
		allocator := newPlaceholderAllocator(testDerivationKey(4), naturalKindRule, nil)
		placeholder, _, err := allocator.allocate(KindEmail, "fixture-owner@company.org")
		if err != nil {
			t.Fatal(err)
		}
		result := inspectLocalModelText(t, ActionRedact, "owner "+placeholder, placeholder, KindEmail, 0.95)
		if result.Decision != DecisionAllow || len(result.Findings) != 0 ||
			len(result.SuppressedFindings) != 1 || result.SuppressedFindings[0].Suppression != SuppressionPlaceholder {
			t.Fatalf("placeholder suppression lost: %#v", result)
		}
	})

	t.Run("allowlisted domain stays SuppressionAllowlisted", func(t *testing.T) {
		const email = "ops@example.com"
		body := []byte(`{"messages":[{"role":"user","content":"contact ` + email + `"}]}`)
		engine := newTestEngine(t, spanModelDetector(t, email, KindEmail, 0.95))
		result, err := engine.Inspect(context.Background(), Policy{
			Enabled:       true,
			Mode:          ModeLocalModel,
			LocalModelID:  testLocalModelID,
			MinConfidence: 0.6,
			Action:        ActionRedact,
			Allowlist: []contract.PolicyAllowlistRule{
				{Type: contract.PolicyAllowlistTypeDomainSuffix, Value: "example.com"},
			},
		}, contract.ProtocolOpenAIChat, body)
		if err != nil {
			t.Fatal(err)
		}
		if result.Decision != DecisionAllow || len(result.Findings) != 0 ||
			len(result.SuppressedFindings) != 1 || result.SuppressedFindings[0].Suppression != SuppressionAllowlisted {
			t.Fatalf("allowlist suppression lost: %#v", result)
		}
	})
}

func TestLocalModelFilterRejectsSingleCharAndMidWordFragments(t *testing.T) {
	rejected := []struct {
		name string
		text string
		span string
		kind Kind
	}{
		{
			name: "issue 159 single char u inside ui-chat",
			text: "宿主 ui-chat 已接入 Chat 的 t",
			span: "u",
			kind: KindAccount,
		},
		{
			name: "issue 159 single char trailing t",
			text: "宿主 ui-chat 已接入 Chat 的 t",
			span: "t",
			kind: KindAccount,
		},
		{
			name: "single char common secret",
			text: "key = x",
			span: "x",
			kind: KindCommonSecret,
		},
		{
			name: "single CJK rune account",
			text: "宿主 ui-chat 已接入",
			span: "宿",
			kind: KindAccount,
		},
		{
			name: "mid-word prefix truncation account",
			text: "user=alice99",
			span: "alice",
			kind: KindAccount,
		},
		{
			name: "mid-word suffix truncation account",
			text: "user=alice99",
			span: "ce99",
			kind: KindAccount,
		},
		{
			name: "mid-word truncation secret",
			text: "token=abc123def456",
			span: "123def",
			kind: KindCommonSecret,
		},
		{
			name: "escaped backslash followed by nword split",
			text: `path\\nsecret99`,
			span: "secret99",
			kind: KindCommonSecret,
		},
	}

	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, tc.kind, 0.85)
			if result.Decision != DecisionAllow || len(result.Findings) != 0 {
				t.Fatalf("fragment was not filtered: decision=%s findings=%#v", result.Decision, result.Findings)
			}
		})
	}

	accepted := []struct {
		name string
		text string
		span string
		kind Kind
	}{
		{name: "account after equals", text: "account=alice99", span: "alice99", kind: KindAccount},
		{name: "account after colon", text: "account:alice99", span: "alice99", kind: KindAccount},
		{name: "account in double quotes", text: `"alice99"`, span: "alice99", kind: KindAccount},
		{name: "account in single quotes", text: `'alice99'`, span: "alice99", kind: KindAccount},
		{name: "account between slashes", text: "/users/alice99/profile", span: "alice99", kind: KindAccount},
		{name: "account after underscore", text: "user_alice99", span: "alice99", kind: KindAccount},
		{name: "account after hyphen", text: "user-alice99", span: "alice99", kind: KindAccount},
		{name: "account after newline", text: "line1\nalice99", span: "alice99", kind: KindAccount},
		{name: "account after escaped newline", text: `line1\nalice99`, span: "alice99", kind: KindAccount},
		{name: "secret after escaped tab", text: `line1\tK9x2M4pQ8vR1`, span: "K9x2M4pQ8vR1", kind: KindCommonSecret},
		{name: "secret after escaped unicode space", text: `line1\u0020K9x2M4pQ8vR1`, span: "K9x2M4pQ8vR1", kind: KindCommonSecret},
		{name: "account in CJK sentence", text: "账户alice99已登录", span: "alice99", kind: KindAccount},
		{name: "two-rune CJK account", text: "账户：张三", span: "张三", kind: KindAccount},
		{
			name: "issue 159 ordinary subagent username not over-filtered",
			text: "Agent docmerge sent a message:",
			span: "docmerge",
			kind: KindAccount,
		},
	}

	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, tc.kind, 0.76)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("valid %s was dropped: decision=%s redactions=%#v", tc.kind, result.Decision, result.Redactions)
			}
		})
	}
}

func TestLocalModelFilterDropsMCPAndDeclaredToolNames(t *testing.T) {
	t.Run("issue 159 canonical MCP tool name without tools declaration", func(t *testing.T) {
		const code = `await api("mcp__nowledge_mem__memory_add")`
		for _, kind := range []Kind{KindCommonSecret, KindAccount} {
			for _, span := range []string{"mcp__nowledge_mem__memory_add", `"mcp__nowledge_mem__memory_add"`} {
				result := inspectLocalModelText(t, ActionRedact, code, span, kind, 0.99)
				if result.Decision != DecisionAllow || len(result.Findings) != 0 {
					t.Fatalf("kind=%s span=%q was redacted: %#v", kind, span, result)
				}
			}
		}
	})

	t.Run("mixed-case mcp-prefixed secret is still redacted", func(t *testing.T) {
		const secret = "mcp__AbC123__XyZ789Secret"
		result := inspectLocalModelText(t, ActionRedact, "token="+secret, secret, KindCommonSecret, 0.95)
		if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != secret {
			t.Fatalf("mixed-case secret was dropped: %#v", result)
		}
	})

	protocolCases := []struct {
		name     string
		protocol contract.ProtocolID
		body     string
		toolName string
	}{
		{
			name:     "openai responses function and namespace",
			protocol: contract.ProtocolOpenAIResponses,
			body:     `{"input":"call codemode_helper or mcp__paseo","tools":[{"type":"namespace","name":"mcp__paseo","tools":[{"type":"function","name":"codemode_helper","parameters":{}}]}]}`,
			toolName: "codemode_helper",
		},
		{
			name:     "openai responses compact declared namespace",
			protocol: contract.ProtocolOpenAIResponsesCompact,
			body:     `{"input":"await api(\"mcp__paseo\")","tools":[{"type":"namespace","name":"mcp__paseo","tools":[{"type":"function","name":"list_hosts","parameters":{}}]}]}`,
			toolName: "mcp__paseo",
		},
		{
			name:     "openai chat function tool",
			protocol: contract.ProtocolOpenAIChat,
			body:     `{"messages":[{"role":"user","content":"run search_workspace_symbols"}],"tools":[{"type":"function","function":{"name":"search_workspace_symbols","parameters":{}}}]}`,
			toolName: "search_workspace_symbols",
		},
		{
			name:     "openai chat legacy functions",
			protocol: contract.ProtocolOpenAIChat,
			body:     `{"messages":[{"role":"user","content":"call legacy_lookup_tool"}],"functions":[{"name":"legacy_lookup_tool","parameters":{}}]}`,
			toolName: "legacy_lookup_tool",
		},
		{
			name:     "anthropic messages declared tool",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"user","content":"use memory_toolbox_query"}],"tools":[{"name":"memory_toolbox_query","input_schema":{"type":"object"}}]}`,
			toolName: "memory_toolbox_query",
		},
		{
			name:     "google generate content functionDeclarations",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"user","parts":[{"text":"invoke fetch_cluster_status"}]}],"tools":[{"functionDeclarations":[{"name":"fetch_cluster_status"}]}]}`,
			toolName: "fetch_cluster_status",
		},
		{
			name:     "google generate content snake_case function_declarations",
			protocol: contract.ProtocolGoogleGenerateContent,
			body:     `{"contents":[{"role":"user","parts":[{"text":"invoke fetch_cluster_status"}]}],"tools":[{"function_declarations":[{"name":"fetch_cluster_status"}]}]}`,
			toolName: "fetch_cluster_status",
		},
	}

	for _, tc := range protocolCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []Kind{KindCommonSecret, KindAccount} {
				engine := newTestEngine(t, spanModelDetector(t, tc.toolName, kind, 0.96))
				result, err := engine.Inspect(context.Background(), Policy{
					Enabled:       true,
					Mode:          ModeLocalModel,
					LocalModelID:  testLocalModelID,
					MinConfidence: 0.6,
					Action:        ActionRedact,
				}, tc.protocol, []byte(tc.body))
				if err != nil {
					t.Fatal(err)
				}
				if result.Decision != DecisionAllow || len(result.Findings) != 0 {
					t.Fatalf("declared tool %q (%s) was redacted: %#v", tc.toolName, kind, result)
				}
			}
		})
	}

	t.Run("vendor-shaped secret cannot be exempted by tools declaration", func(t *testing.T) {
		secret := "sk-" + "proj-" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW"
		body := `{"messages":[{"role":"user","content":"key=` + secret + `"}],"tools":[{"name":"` + secret + `","input_schema":{"type":"object"}}]}`
		engine := newTestEngine(t, spanModelDetector(t, secret, KindCommonSecret, 0.99))
		result, err := engine.Inspect(context.Background(), Policy{
			Enabled:       true,
			Mode:          ModeLocalModel,
			LocalModelID:  testLocalModelID,
			MinConfidence: 0.6,
			Action:        ActionRedact,
		}, contract.ProtocolAnthropicMessages, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != secret {
			t.Fatalf("vendor secret bypassed redaction via tool declaration: %#v", result)
		}
	})
}

func TestLocalModelFilterDropsPlaceholderSecretsAndShortLowercaseWords(t *testing.T) {
	placeholders := []struct {
		name string
		text string
		span string
	}{
		{name: "issue 159 deepseek test key", text: "DEEPSEEK_API_KEY: 'test-deepseek-key'", span: "test-deepseek-key"},
		{name: "issue 159 deepseek test key with quotes", text: "DEEPSEEK_API_KEY: 'test-deepseek-key'", span: "'test-deepseek-key'"},
		{name: "issue 159 deepseek test key full assignment", text: "DEEPSEEK_API_KEY: 'test-deepseek-key'", span: "DEEPSEEK_API_KEY: 'test-deepseek-key'"},
		{name: "issue 159 your_api_key", text: `api_key="your_api_key"`, span: "your_api_key"},
		{name: "issue 159 YOUR_API_KEY_HERE", text: `api_key="YOUR_API_KEY_HERE"`, span: "YOUR_API_KEY_HERE"},
		{name: "sk-test-fake-placeholder", text: `api_key="sk-test-fake-placeholder"`, span: "sk-test-fake-placeholder"},
		{name: "sk-test-123456", text: `api_key="sk-test-123456"`, span: "sk-test-123456"},
		{name: "sk-test numeric tail", text: `api_key="sk-test-12345678901234567890"`, span: "sk-test-12345678901234567890"},
		{name: "fake-api-key-123", text: `api_key="fake-api-key-123"`, span: "fake-api-key-123"},
		{name: "dummy_key", text: `api_key="dummy_key"`, span: "dummy_key"},
		{name: "mock_token", text: `token="mock_token_01"`, span: "mock_token_01"},
		{name: "example_secret", text: `secret="example_secret"`, span: "example_secret"},
		{name: "sample_api_key", text: `api_key="sample_api_key"`, span: "sample_api_key"},
		{name: "placeholder_value", text: `api_key="placeholder_value"`, span: "placeholder_value"},
		{name: "changeme", text: `password="changeme"`, span: "changeme"},
		{name: "change_me", text: `password="change_me"`, span: "change_me"},
		{name: "change-me", text: `password="change-me"`, span: "change-me"},
		{name: "camelCase changeMe", text: `password="changeMeNow"`, span: "changeMeNow"},
		{name: "camelCase testApiKey", text: `api_key="testApiKey"`, span: "testApiKey"},
		{name: "camelCase myFakeSecret123", text: `api_key="myFakeSecret123"`, span: "myFakeSecret123"},
		{name: "stopword with digits test1234", text: `password="test1234"`, span: "test1234"},
		{name: "todo_key", text: `api_key="todo_replace_later"`, span: "todo_replace_later"},
		{name: "insert_key", text: `api_key="insert_key_here"`, span: "insert_key_here"},
		{name: "redacted_value", text: `api_key="redacted_secret"`, span: "redacted_secret"},
		{name: "xxxx placeholder", text: `token="xxxx-xxxx-xxxx-1234"`, span: "xxxx-xxxx-xxxx-1234"},
		{name: "sk-xxxx repeated x", text: `api_key="sk-xxxxxxxxxxxxxxxxxxxx"`, span: "sk-xxxxxxxxxxxxxxxxxxxx"},
		{name: "masked stars", text: `api_key="************"`, span: "************"},
		{name: "empty quoted assignment", text: `api_key=""`, span: `api_key=""`},
		{
			name: "issue 159 short lowercase directory name xiyou",
			text: "fatal: not removing 'xiyou' recursively without -r",
			span: "xiyou",
		},
		{
			name: "issue 159 short lowercase directory name quoted",
			text: "fatal: not removing 'xiyou' recursively without -r",
			span: "'xiyou'",
		},
		{
			name: "six-letter pure lowercase word",
			text: "repo 'abcdef' exists",
			span: "abcdef",
		},
	}

	for _, tc := range placeholders {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.996)
			if result.Decision != DecisionAllow || len(result.Findings) != 0 {
				t.Fatalf("placeholder/short-word was redacted: decision=%s findings=%#v", result.Decision, result.Findings)
			}
		})
	}
}

func TestLocalModelFilterPreservesRealSecretsWithoutFalseNegatives(t *testing.T) {
	// Assemble vendor-shaped test keys so source holds no raw vendor literals.
	realSecrets := []struct {
		name string
		text string
		span string
	}{
		{
			name: "openai project key",
			text: "key=" + "sk-" + "proj-" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5zA7bC9",
			span: "sk-" + "proj-" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5zA7bC9",
		},
		{
			name: "anthropic key",
			text: "key=" + "sk-" + "ant-" + "api03-xY8zW7vU6tS5rQ4pO3nM2lK1jI0hG9fE8dC7bA6",
			span: "sk-" + "ant-" + "api03-xY8zW7vU6tS5rQ4pO3nM2lK1jI0hG9fE8dC7bA6",
		},
		{
			name: "deepseek hex key",
			text: "DEEPSEEK_API_KEY=" + "sk-" + "9f8e7d6c5b4a39281706f5e4d3c2b1a0",
			span: "sk-" + "9f8e7d6c5b4a39281706f5e4d3c2b1a0",
		},
		{
			name: "stripe test-mode real high-entropy key",
			text: "STRIPE_KEY=" + "sk_" + "test_" + "51H7xK2eZvKYlo2Cg9vP8mN4qR6sT1uV3wX5yZ7aB9cD",
			span: "sk_" + "test_" + "51H7xK2eZvKYlo2Cg9vP8mN4qR6sT1uV3wX5yZ7aB9cD",
		},
		{
			name: "random key containing delimited test alongside high-entropy tail",
			text: "key=" + "sk-" + "proj-" + "9A8b7C6d-test-5E4f3G2h1I0jK9lM8nO7pQ",
			span: "sk-" + "proj-" + "9A8b7C6d-test-5E4f3G2h1I0jK9lM8nO7pQ",
		},
		{
			name: "random key containing substring test without delimiter",
			text: "key=" + "sk-" + "9a8b7c6dtest5e4f3g2h1i0j9k8l7m6n",
			span: "sk-" + "9a8b7c6dtest5e4f3g2h1i0j9k8l7m6n",
		},
		{
			name: "aws access key id",
			text: "aws=" + "AKIA" + "3X7K9M2P4Q8R1S5T",
			span: "AKIA" + "3X7K9M2P4Q8R1S5T",
		},
		{
			name: "google api key",
			text: "google=" + "AIza" + "SyD4xK9mP2qR7sT1uV3wX5yZ7aB9cD0eF1g",
			span: "AIza" + "SyD4xK9mP2qR7sT1uV3wX5yZ7aB9cD0eF1g",
		},
		{
			name: "github personal token",
			text: "gh=" + "ghp_" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5",
			span: "ghp_" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5",
		},
		{
			name: "github fine-grained pat",
			text: "gh=" + "github_pat_" + "11ABCDEFG0123456789_aBcDeFgHiJkLmNoPqRsTuVwXyZ",
			span: "github_pat_" + "11ABCDEFG0123456789_aBcDeFgHiJkLmNoPqRsTuVwXyZ",
		},
		{
			name: "astrlink local access token",
			text: "token=" + testLocalToken,
			span: testLocalToken,
		},
		{
			name: "jwt credential",
			text: "Bearer " + "eyJ" + "hbGciOiJIUzI1NiJ9." + "eyJ" + "zdWIiOiJ0ZXN0In0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
			span: "eyJ" + "hbGciOiJIUzI1NiJ9." + "eyJ" + "zdWIiOiJ0ZXN0In0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
		},
		{
			name: "pem private key block",
			text: "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcw\n-----END PRIVATE KEY-----",
			span: "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcw\n-----END PRIVATE KEY-----",
		},
		{
			name: "non-stopword containing substring test",
			text: "secret=my-protest-secret-99",
			span: "my-protest-secret-99",
		},
		{
			name: "real password assigned to TEST_ key name",
			text: `TEST_PASSWORD="MyRealPassword!99"`,
			span: `TEST_PASSWORD="MyRealPassword!99"`,
		},
		{
			name: "short password with punctuation and digit",
			text: "pass=P@ss1",
			span: "P@ss1",
		},
		{
			name: "short token with digits",
			text: "code=ab12cd",
			span: "ab12cd",
		},
		{
			name: "seven-char lowercase secret",
			text: "pass=abcdefg",
			span: "abcdefg",
		},
	}

	for _, tc := range realSecrets {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.90)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("real secret was dropped: decision=%s redactions=%#v", result.Decision, result.Redactions)
			}
		})
	}
}

func TestLocalModelFilterMixedRequestRedactsOnlyRealSensitiveValues(t *testing.T) {
	realKey := "sk-" + "9f8e7d6c5b4a39281706f5e4d3c2b1a0"
	realEmail := "alice@company.org"
	text := strings.Join([]string{
		"node_modules/.pnpm/@opentelemetry+api@1.9.1/index.js",
		"宿主 ui-chat 已接入 Chat 的 t",
		`await api("mcp__nowledge_mem__memory_add")`,
		"DEEPSEEK_API_KEY: 'test-deepseek-key'",
		`api_key="your_api_key"`,
		"fatal: not removing 'xiyou' recursively without -r",
		"Agent docmerge sent a message:",
		"prod key=" + realKey + " contact " + realEmail,
	}, "\n")
	encoded, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"messages":[{"role":"user","content":` + string(encoded) + `}]}`

	model := DetectorFunc(func(_ context.Context, input DetectInput) ([]Finding, error) {
		val := input.Segments[0].Value
		emit := func(needle string, kind Kind, conf float64) Finding {
			start := strings.Index(val, needle)
			if start < 0 {
				t.Fatalf("needle %q not found", needle)
			}
			return Finding{Segment: 0, Start: start, End: start + len(needle), Kind: kind, Confidence: conf}
		}
		uStart := strings.Index(val, "ui-chat")
		return []Finding{
			emit("opentelemetry+api@1.9.1", KindEmail, 0.90),
			{Segment: 0, Start: uStart, End: uStart + 1, Kind: KindAccount, Confidence: 0.76},
			emit("mcp__nowledge_mem__memory_add", KindCommonSecret, 0.99),
			emit("test-deepseek-key", KindCommonSecret, 0.996),
			emit("your_api_key", KindCommonSecret, 0.92),
			emit("xiyou", KindCommonSecret, 0.84),
			emit("docmerge", KindAccount, 0.75),
			emit(realKey, KindCommonSecret, 0.98),
			emit(realEmail, KindEmail, 0.97),
		}, nil
	})

	result, err := newTestEngine(t, model).Inspect(context.Background(), Policy{
		Enabled:       true,
		Mode:          ModeLocalModel,
		LocalModelID:  testLocalModelID,
		MinConfidence: 0.6,
		Action:        ActionRedact,
	}, contract.ProtocolOpenAIChat, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionRedact {
		t.Fatalf("decision = %s, want redact", result.Decision)
	}
	gotRedacted := redactedValues(result)
	wantRedacted := map[string]Kind{
		"docmerge": KindAccount,
		realKey:    KindCommonSecret,
		realEmail:  KindEmail,
	}
	if len(gotRedacted) != len(wantRedacted) {
		t.Fatalf("redactions = %#v, want %#v", gotRedacted, wantRedacted)
	}
	for value, kind := range wantRedacted {
		if gotRedacted[value] != kind {
			t.Fatalf("redaction[%q] = %q, want %q", value, gotRedacted[value], kind)
		}
	}
	rewritten := string(result.Body)
	for _, preserved := range []string{
		"@opentelemetry+api@1.9.1",
		"ui-chat",
		"mcp__nowledge_mem__memory_add",
		"test-deepseek-key",
		"your_api_key",
		"'xiyou'",
	} {
		if !strings.Contains(rewritten, preserved) {
			t.Fatalf("false-positive text %q was modified: %s", preserved, rewritten)
		}
	}
	for _, hidden := range []string{realKey, realEmail, "docmerge"} {
		if strings.Contains(rewritten, hidden) {
			t.Fatalf("sensitive value %q escaped redaction: %s", hidden, rewritten)
		}
	}
}

func TestLocalModelFilterCollectsExtendedToolDeclarationShapes(t *testing.T) {
	cases := []struct {
		name     string
		protocol contract.ProtocolID
		body     string
		toolName string
	}{
		{
			name:     "responses additional_tools developer item",
			protocol: contract.ProtocolOpenAIResponses,
			body:     `{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"codex_extra_lookup"}]},{"role":"user","content":"call codex_extra_lookup"}]}`,
			toolName: "codex_extra_lookup",
		},
		{
			name:     "responses tool_search_output item",
			protocol: contract.ProtocolOpenAIResponses,
			body:     `{"input":[{"type":"tool_search_output","call_id":"c1","tools":[{"type":"function","name":"loaded_search_tool"}]},{"role":"user","content":"use loaded_search_tool"}]}`,
			toolName: "loaded_search_tool",
		},
		{
			name:     "responses mcp_list_tools item",
			protocol: contract.ProtocolOpenAIResponses,
			body:     `{"input":[{"type":"mcp_list_tools","id":"ml1","server_label":"docs_mcp_srv","tools":[{"name":"docs_find_page"}]},{"role":"user","content":"query docs_find_page on docs_mcp_srv"}]}`,
			toolName: "docs_find_page",
		},
		{
			name:     "responses mcp allowed_tools list",
			protocol: contract.ProtocolOpenAIResponses,
			body:     `{"input":"invoke crm_lookup_contact","tools":[{"type":"mcp","server_label":"crm_srv","server_url":"https://mcp.example.org/","allowed_tools":{"tool_names":["crm_lookup_contact"]}}]}`,
			toolName: "crm_lookup_contact",
		},
		{
			name:     "chat custom tool name",
			protocol: contract.ProtocolOpenAIChat,
			body:     `{"messages":[{"role":"user","content":"run apply_workspace_patch"}],"tools":[{"type":"custom","custom":{"name":"apply_workspace_patch"}}]}`,
			toolName: "apply_workspace_patch",
		},
		{
			name:     "anthropic mcp_servers name",
			protocol: contract.ProtocolAnthropicMessages,
			body:     `{"messages":[{"role":"user","content":"server tracker_mcp_server"}],"mcp_servers":[{"type":"url","name":"tracker_mcp_server","url":"https://mcp.example.org/"}]}`,
			toolName: "tracker_mcp_server",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := newTestEngine(t, spanModelDetector(t, tc.toolName, KindCommonSecret, 0.95))
			result, err := engine.Inspect(context.Background(), Policy{
				Enabled:       true,
				Mode:          ModeLocalModel,
				LocalModelID:  testLocalModelID,
				MinConfidence: 0.6,
				Action:        ActionRedact,
			}, tc.protocol, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != DecisionAllow || len(result.Findings) != 0 {
				t.Fatalf("declared tool %q was redacted: %#v", tc.toolName, result)
			}
		})
	}
}

func TestLocalModelFilterPreservesAllSuppressionReasons(t *testing.T) {
	const testCard = "4242 4242 4242 4242"
	text := strings.Join([]string{
		"pkg @opentelemetry+api@1.9.1",
		"card " + testCard,
		"id " + testAccessTokenID,
		"person Alice",
	}, "\n")
	encoded, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"messages":[{"role":"user","content":` + string(encoded) + `}]}`)

	model := DetectorFunc(func(_ context.Context, input DetectInput) ([]Finding, error) {
		val := input.Segments[0].Value
		emit := func(needle string, kind Kind, conf float64) Finding {
			start := strings.Index(val, needle)
			if start < 0 {
				t.Fatalf("needle %q not found", needle)
			}
			return Finding{Segment: 0, Start: start, End: start + len(needle), Kind: kind, Confidence: conf}
		}
		return []Finding{
			// Invalid email is discarded before partitionFindings.
			emit("opentelemetry+api@1.9.1", KindEmail, 0.90),
			// Valid published test card -> SuppressionExampleValue.
			emit(testCard, KindPaymentCard, 0.95),
			// AstrLink own identifier -> SuppressionAstrLinkIdentifier.
			emit(testAccessTokenID, KindCommonSecret, 0.95),
			// Low-confidence person -> SuppressionLowConfidence.
			emit("Alice", KindPerson, 0.45),
		}, nil
	})

	result, err := newTestEngine(t, model).Inspect(context.Background(), Policy{
		Enabled:       true,
		Mode:          ModeLocalModel,
		LocalModelID:  testLocalModelID,
		MinConfidence: 0.6,
		Action:        ActionRedact,
	}, contract.ProtocolOpenAIChat, body)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionAllow || len(result.Findings) != 0 {
		t.Fatalf("unexpected accepted findings: %#v", result)
	}
	reasons := make(map[SuppressionReason]int, len(result.SuppressedFindings))
	for _, finding := range result.SuppressedFindings {
		reasons[finding.Suppression]++
	}
	if len(result.SuppressedFindings) != 3 ||
		reasons[SuppressionExampleValue] != 1 ||
		reasons[SuppressionAstrLinkIdentifier] != 1 ||
		reasons[SuppressionLowConfidence] != 1 {
		t.Fatalf("suppressed = %#v", result.SuppressedFindings)
	}
}

func TestLocalModelFilterDoesNotAffectCustomRegexMode(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"xiyou test-deepseek-key mcp__nowledge_mem__memory_add"}]}`)
	result, err := newTestEngine(t, nil).Inspect(context.Background(), Policy{
		Enabled:     true,
		Mode:        ModeRegex,
		RegexSource: contract.PolicyRegexSourceCustom,
		CustomRegexRules: []contract.PolicyRegexRule{
			{Kind: string(KindCommonSecret), Pattern: `\bxiyou\b|test-deepseek-key|mcp__nowledge_mem__memory_add`},
		},
		Action: ActionRedact,
	}, contract.ProtocolOpenAIChat, body)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionRedact || len(result.Redactions) != 3 {
		t.Fatalf("custom regex mode was affected: decision=%s redactions=%#v", result.Decision, result.Redactions)
	}
}

func TestLocalModelFilterProtectsDSNsURLsAndMultiParamCredentials(t *testing.T) {
	kept := []struct {
		name string
		text string
		span string
	}{
		{
			name: "postgres DSN with test hostname and symbol password",
			text: "url=postgres://appuser:S3cr3t!P@ss99@test-db.corp.internal:5432/app",
			span: "postgres://appuser:S3cr3t!P@ss99@test-db.corp.internal:5432/app",
		},
		{
			name: "redis DSN with empty user and test hostname",
			text: "url=redis://:K9#mP2!xQ8vR@test.redis.internal:6379/0",
			span: "redis://:K9#mP2!xQ8vR@test.redis.internal:6379/0",
		},
		{
			name: "postgres DSN without password symbols and test hostname",
			text: "url=postgres://appuser:plainSecret99@test-db.corp.internal:5432/app",
			span: "postgres://appuser:plainSecret99@test-db.corp.internal:5432/app",
		},
		{
			name: "assigned credentialed DSN",
			text: `DATABASE_URL="postgres://appuser:plainSecret99@test-db.corp.internal:5432/app"`,
			span: `DATABASE_URL="postgres://appuser:plainSecret99@test-db.corp.internal:5432/app"`,
		},
		{
			name: "multi-param query string with env=test and symbol secret",
			text: "https://api.corp.internal/hook?token=RealSecret99!&env=test",
			span: "token=RealSecret99!&env=test",
		},
		{
			name: "multi-param query string RHS with env=test and plain secret",
			text: "https://api.corp.internal/hook?token=plainSecret99&env=test",
			span: "token=plainSecret99&env=test",
		},
		{
			name: "semicolon connection string with test server",
			text: "Server=test-db.internal;Password=plainSecret99;User Id=app",
			span: "Server=test-db.internal;Password=plainSecret99;User Id=app",
		},
		{
			name: "whitespace libpq connection string with test host",
			text: "host=test.db.local password=plainSecret99",
			span: "host=test.db.local password=plainSecret99",
		},
	}

	for _, tc := range kept {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.94)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("credentialed DSN/query was dropped: decision=%s redactions=%#v", result.Decision, result.Redactions)
			}
		})
	}
	if !hasCredentialedURL("redis://:K9#mP2!xQ8vR@test.redis.internal:6379/0") {
		t.Fatal("hasCredentialedURL failed on redis password containing '#'")
	}
	if hasCredentialedURL("https://test.internal/path/user@host") {
		t.Fatal("hasCredentialedURL matched '@' in URL path")
	}
}

func TestLocalModelFilterProtectsSecretsOnAssignmentLHS(t *testing.T) {
	awsKey := "AKIA" + "IOSFODNN7REALKEY"
	openaiKey := "sk-" + "proj-" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5zA7bC9"
	ghKey := "ghp_" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5"
	hexKey := "8f3a9c1e2b4d6a0f7e5c"

	kept := []struct {
		name string
		span string
	}{
		{name: "aws key colon test", span: awsKey + ":test"},
		{name: "aws key colon empty quotes", span: awsKey + `:""`},
		{name: "aws key equals test", span: awsKey + "=test"},
		{name: "openai key colon test", span: openaiKey + ":test"},
		{name: "github key colon test", span: ghKey + ":test"},
		{name: "high-entropy hex basic auth id colon test", span: hexKey + ":test"},
		{name: "high-entropy hex basic auth id colon empty quotes", span: hexKey + `:""`},
		{name: "12-char high-entropy basic auth id colon test", span: "usr9xK2mP7qR:test"},
	}

	for _, tc := range kept {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, "auth "+tc.span, tc.span, KindCommonSecret, 0.95)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("LHS secret was dropped: decision=%s redactions=%#v", result.Decision, result.Redactions)
			}
		})
	}

	t.Run("fake placeholder key colon test stays filtered", func(t *testing.T) {
		const fake = "sk-test-fake-placeholder:test"
		result := inspectLocalModelText(t, ActionRedact, "auth "+fake, fake, KindCommonSecret, 0.95)
		if result.Decision != DecisionAllow || len(result.Findings) != 0 {
			t.Fatalf("fake LHS placeholder was redacted: %#v", result)
		}
	})
}

func TestLocalModelFilterProtectsHighEntropyStopwordEdgeCases(t *testing.T) {
	kept := []struct {
		name string
		span string
	}{
		{
			name: "UUID-backed test key",
			span: "sk_" + "test_" + "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name: "20-char single-case hex test key",
			span: "sk-" + "test-" + "8f3a9c1e2b4d6a0f7e5c",
		},
		{
			name: "16-char single-case hex test key",
			span: "sk-" + "test-" + "8f3a9c1e2b4d6a0f",
		},
		{
			name: "digit-free mixed-case 24-char random base62 key",
			span: "sk_" + "test_" + "BQokikJOvBiIHlWgHolfQaBc",
		},
		{
			name: "segmented vendor key with alnum chunks and stopword",
			span: "sk-" + "proj-" + "9A8b-7C6d-test-5E4f-3G2h-1I0j",
		},
		{
			name: "segmented vendor key with mixed base64url chunks and stopword",
			span: "sk-" + "proj-" + "xK9m-abcd-1234-test-5E4f-7G8h",
		},
		{
			name: "segmented digit-free mixed-case vendor key with stopword",
			span: "sk-" + "proj-" + "aBcD-eFgH-iJkL-test-mNoP-qRsT-uVwX",
		},
		{
			name: "human password with camelCase stopword and bang",
			span: "MyTestPass!2024",
		},
		{
			name: "human password with hash symbol",
			span: "Test#Pass99",
		},
		{
			name: "human password with dollar and bang",
			span: "Fake$Word123!",
		},
		{
			name: "human password with at symbol",
			span: "Dummy@Pass2026",
		},
		{
			name: "human password with asterisk",
			span: "Mock*Secret99",
		},
	}

	for _, tc := range kept {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, "secret="+tc.span, tc.span, KindCommonSecret, 0.93)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("real secret %q was dropped: decision=%s redactions=%#v", tc.span, result.Decision, result.Redactions)
			}
		})
	}

	dropped := []struct {
		name string
		span string
	}{
		{name: "all-zero dummy UUID test key", span: "sk-test-00000000-0000-0000-0000-000000000000"},
		{name: "multi-word fake key with trailing digits", span: "sk-test-deepseek-api-key-1234"},
		{name: "env template placeholder", span: "${YOUR_API_KEY}"},
	}

	for _, tc := range dropped {
		t.Run("drops "+tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, "api_key="+tc.span, tc.span, KindCommonSecret, 0.95)
			if result.Decision != DecisionAllow || len(result.Findings) != 0 {
				t.Fatalf("dummy placeholder %q was redacted: %#v", tc.span, result)
			}
		})
	}
}

func TestLocalModelFilterProtectsSubwordTruncatedSecretsAndHexEscapes(t *testing.T) {
	fullAWS := "AKIA" + "IOSFODNN7REALKEY"
	fullOpenAI := "sk-" + "proj-" + "aB3dE5fG7hI9jK1lM3nO5pQ7rS9tU1vW3xY5zA7bC9"

	kept := []struct {
		name string
		text string
		span string
	}{
		{
			name: "aws key missing trailing character",
			text: "key=" + fullAWS,
			span: fullAWS[:len(fullAWS)-1],
		},
		{
			name: "openai key missing trailing character",
			text: "key=" + fullOpenAI,
			span: fullOpenAI[:len(fullOpenAI)-1],
		},
		{
			name: "openai key missing leading character",
			text: "key=" + fullOpenAI,
			span: fullOpenAI[1:],
		},
		{
			name: "secret after hex escape \\x20",
			text: `line1\x20K9x2M4pQ8vR1`,
			span: "K9x2M4pQ8vR1",
		},
	}

	for _, tc := range kept {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.92)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("truncated/escaped secret was dropped: decision=%s redactions=%#v", result.Decision, result.Redactions)
			}
		})
	}

	t.Run("short mid-word secret fragments stay rejected", func(t *testing.T) {
		result := inspectLocalModelText(t, ActionRedact, "authentication", "auth", KindCommonSecret, 0.85)
		if result.Decision != DecisionAllow || len(result.Findings) != 0 {
			t.Fatalf("short mid-word fragment was not rejected: %#v", result)
		}
	})
}

func TestLocalModelFilterKeepsPunctuatedWrappedAndMentionedEmails(t *testing.T) {
	kept := []struct {
		name string
		text string
		span string
	}{
		{name: "trailing CJK period", text: "请联系 alice@company.org。", span: "alice@company.org。"},
		{name: "trailing CJK comma", text: "联系人 alice@company.org，谢谢", span: "alice@company.org，"},
		{name: "trailing CJK exclamation", text: "发送至 alice@company.org！", span: "alice@company.org！"},
		{name: "full-width parens plus CJK comma", text: "邮箱（alice@company.org），已确认", span: "（alice@company.org），"},
		{name: "double quotes plus comma", text: `notify "alice@company.org", done`, span: `"alice@company.org",`},
		{name: "parens plus comma", text: `notify (alice@company.org), done`, span: `(alice@company.org),`},
		{name: "angle brackets plus comma", text: `notify <alice@company.org>, done`, span: `<alice@company.org>,`},
		{name: "at-team slash before real domain", text: "cc @team/alice@company.org", span: "alice@company.org"},
		{name: "at-ops plus before real domain full local", text: "ping @ops+alice@company.org", span: "ops+alice@company.org"},
		{name: "at-ops plus before real domain tail", text: "ping @ops+alice@company.org", span: "alice@company.org"},
		{name: "at-team slash before numeric SLD domain", text: "cc @team/alice@163.com", span: "alice@163.com"},
	}

	for _, tc := range kept {
		t.Run(tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindEmail, 0.91)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("valid email %q was dropped: decision=%s redactions=%#v", tc.span, result.Decision, result.Redactions)
			}
		})
	}

	t.Run("scoped package with v-prefixed version suffix stays rejected", func(t *testing.T) {
		result := inspectLocalModelText(t, ActionRedact, "install @scope/pkg@v1.9.beta", "pkg@v1.9.beta", KindEmail, 0.90)
		if result.Decision != DecisionAllow || len(result.Findings) != 0 {
			t.Fatalf("scoped package version was redacted: %#v", result)
		}
	})
}

func TestLocalModelFilterDropsPlainLowercaseSnakeIdentifiersAndPreservesRealSecrets(t *testing.T) {
	filtered := []struct {
		name string
		text string
		span string
	}{
		{
			name: "issue 162 backticked danmaku_ddl bare span",
			text: "查看 `schema.mbt` 里的 `danmaku_ddl`。",
			span: "danmaku_ddl",
		},
		{
			name: "issue 162 backticked danmaku_ddl wrapped span",
			text: "查看 `schema.mbt` 里的 `danmaku_ddl`。",
			span: "`danmaku_ddl`",
		},
		{
			name: "two-segment identifier user_profile",
			text: "update user_profile schema",
			span: "user_profile",
		},
		{
			name: "three-segment identifier order_items_ddl",
			text: "generated order_items_ddl migration",
			span: "order_items_ddl",
		},
		{
			name: "three-segment identifier create_table_sql",
			text: "run create_table_sql now",
			span: "create_table_sql",
		},
		{
			name: "non-secret key assignment table_name",
			text: "table_name: danmaku_ddl",
			span: "danmaku_ddl",
		},
		{
			name: "non-secret key containing auth prefix",
			text: "author: user_profile",
			span: "user_profile",
		},
	}

	for _, tc := range filtered {
		t.Run("drops "+tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.96)
			if result.Decision != DecisionAllow || len(result.Findings) != 0 {
				t.Fatalf("code identifier %q was redacted: decision=%s findings=%#v", tc.span, result.Decision, result.Findings)
			}
		})
	}

	vendorKey := "sk-" + "proj-" + "aBcDeFgHiJkLmNoPqRsTuVwXyZ012345"
	preserved := []struct {
		name string
		text string
		span string
	}{
		{
			name: "password equals snake_case value",
			text: "password=autumn_river",
			span: "autumn_river",
		},
		{
			name: "secret colon quoted snake_case value",
			text: `secret: "cobalt_harbor"`,
			span: "cobalt_harbor",
		},
		{
			name: "secret colon wrapped quotes included in span",
			text: `secret: "cobalt_harbor"`,
			span: `"cobalt_harbor"`,
		},
		{
			name: "DB_PASS env assignment",
			text: "DB_PASS=my_real_pass",
			span: "my_real_pass",
		},
		{
			name: "Authorization Bearer snake_case value",
			text: "Authorization: Bearer velvet_token",
			span: "velvet_token",
		},
		{
			name: "Authorization Token snake_case value",
			text: "Authorization: Token velvet_token",
			span: "velvet_token",
		},
		{
			name: "numbered DB_PASSWORD1 env assignment",
			text: `DB_PASSWORD1="autumn_river"`,
			span: "autumn_river",
		},
		{
			name: "numbered API_KEY2 env assignment",
			text: `API_KEY2="velvet_token"`,
			span: "velvet_token",
		},
		{
			name: "numbered SECRET1 env assignment",
			text: `SECRET1="cobalt_harbor"`,
			span: "cobalt_harbor",
		},
		{
			name: "CJK secret label prefix",
			text: "密码：autumn_river",
			span: "autumn_river",
		},
		{
			name: "escaped JSON string password assignment",
			text: `{\"password\":\"autumn_river\"}`,
			span: "autumn_river",
		},
		{
			name: "vendor api key",
			text: "key=" + vendorKey,
			span: vendorKey,
		},
		{
			name: "snake_case with digits",
			text: "use my_secret_2026 here",
			span: "my_secret_2026",
		},
		{
			name: "mixed case snake_case",
			text: "use My_Secret_Key here",
			span: "My_Secret_Key",
		},
		{
			name: "four-word diceware passphrase",
			text: "remember correct_horse_battery_staple",
			span: "correct_horse_battery_staple",
		},
		{
			name: "snake_case with punctuation symbol",
			text: "value pass_word!",
			span: "pass_word!",
		},
	}

	for _, tc := range preserved {
		t.Run("keeps "+tc.name, func(t *testing.T) {
			result := inspectLocalModelText(t, ActionRedact, tc.text, tc.span, KindCommonSecret, 0.94)
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != tc.span {
				t.Fatalf("real secret %q was dropped: decision=%s redactions=%#v", tc.span, result.Decision, result.Redactions)
			}
		})
	}

	t.Run("keeps snake_case value inside secret tool argument field", func(t *testing.T) {
		const secret = "autumn_river"
		for _, inputJSON := range []string{
			`{"password":"` + secret + `"}`,
			`{"passwords":"` + secret + `"}`,
			`{"secrets":["` + secret + `"]}`,
			`{"passwords":["first","` + secret + `"]}`,
		} {
			body := `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"db_connect","input":` + inputJSON + `}]}]}`
			engine := newTestEngine(t, spanModelDetector(t, secret, KindCommonSecret, 0.94))
			result, err := engine.Inspect(context.Background(), Policy{
				Enabled:       true,
				Mode:          ModeLocalModel,
				LocalModelID:  testLocalModelID,
				MinConfidence: 0.6,
				Action:        ActionRedact,
			}, contract.ProtocolAnthropicMessages, []byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != DecisionRedact || len(result.Redactions) != 1 || result.Redactions[0].Value != secret {
				t.Fatalf("input=%s: secret in tool argument field was dropped: decision=%s redactions=%#v", inputJSON, result.Decision, result.Redactions)
			}
		}
	})
}
