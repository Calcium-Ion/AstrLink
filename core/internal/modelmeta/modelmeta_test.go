package modelmeta

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestParseReadsWhatTheCatalogSays(t *testing.T) {
	got, err := Parse([]byte(`{
"openai":{"models":{
  "gpt-5.6":{"name":"GPT-5.6","reasoning":true,"reasoning_options":[{"type":"effort","values":["none","low","medium","high","xhigh","max"]}],"limit":{"context":1050000,"input":922000,"output":128000},"modalities":{"input":["text","image","pdf"],"output":["text"]},"tool_call":true},
  "o3":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]},
  "gpt-4o":{"name":"GPT-4o","reasoning":false,"limit":{"context":128000,"output":16384},"modalities":{"input":["text","image","smell"]}}}},
"anthropic":{"models":{
  "claude-haiku-5-5":{"reasoning":true,"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","medium","high","xhigh","max"]}]},
  "claude-opus-4-6":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high","max"]},{"type":"budget_tokens","min":1024}]},
  "claude-sonnet-4-5":{"reasoning":true,"reasoning_options":[{"type":"budget_tokens","min":1024}]},
  "claude-odd":{"name":7,"reasoning":true,"reasoning_options":{"type":"effort"},"limit":{"context":"big"},"tool_call":"yes"},
  "claude-odder":{"reasoning":"yes","reasoning_options":[{"type":"effort","values":[null,"high"]}]},
  "claude-oddest":"not an object"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, provider := range []string{"anthropic", "openai"} {
		for _, model := range got[provider] {
			line, err := json.Marshal(model)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(line))
		}
	}
	want := []string{
		`{"provider":"anthropic","model":"claude-haiku-5-5","name":"","reasoning":true,"reasoning_levels":["none","low","medium","high","xhigh","max"],"context_tokens":0,"output_tokens":0,"input":[],"reasoning_optional":true}`,
		`{"provider":"anthropic","model":"claude-odd","name":"","reasoning":true,"reasoning_levels":[],"context_tokens":0,"output_tokens":0,"input":[]}`,
		`{"provider":"anthropic","model":"claude-odder","name":"","reasoning":false,"reasoning_levels":[],"context_tokens":0,"output_tokens":0,"input":[]}`,
		`{"provider":"anthropic","model":"claude-oddest","name":"","reasoning":false,"reasoning_levels":[],"context_tokens":0,"output_tokens":0,"input":[]}`,
		`{"provider":"anthropic","model":"claude-opus-4-6","name":"","reasoning":true,"reasoning_levels":["none","low","medium","high","max"],"context_tokens":0,"output_tokens":0,"input":[],"reasoning_optional":true}`,
		`{"provider":"anthropic","model":"claude-sonnet-4-5","name":"","reasoning":true,"reasoning_levels":[],"context_tokens":0,"output_tokens":0,"input":[],"reasoning_optional":true}`,
		`{"provider":"openai","model":"gpt-4o","name":"GPT-4o","reasoning":false,"reasoning_levels":[],"context_tokens":128000,"output_tokens":16384,"input":["text","image"]}`,
		`{"provider":"openai","model":"gpt-5.6","name":"GPT-5.6","reasoning":true,"reasoning_levels":["none","low","medium","high","xhigh","max"],"context_tokens":1050000,"output_tokens":128000,"input_tokens":922000,"input":["text","image","pdf"],"output":["text"],"tool_call":true,"reasoning_optional":true}`,
		`{"provider":"openai","model":"o3","name":"","reasoning":true,"reasoning_levels":["low","medium","high"],"context_tokens":0,"output_tokens":0,"input":[]}`,
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("got\n%s", lines)
	}
	if _, err := Parse([]byte(`[]`)); err == nil {
		t.Fatal("accepted a catalog that is not an object")
	}
}

func TestModelFactsPreserveExplicitFalseAndZero(t *testing.T) {
	model := parseModel("provider", "id", json.RawMessage(`{
		"tool_call":false,"temperature":false,"structured_output":true,"interleaved":{"field":"reasoning_content"},
		"limit":{"input":17000,"context":"unknown","output":4096},"modalities":{"input":"bad","output":["text","audio","text",false]},
		"cost":{"input":0,"output":2.5,"cache_read":0,"cache_write":1}
	}`))
	if model.ToolCall == nil || *model.ToolCall || model.Temperature == nil || *model.Temperature ||
		model.StructuredOutput == nil || !*model.StructuredOutput || model.Interleaved != "reasoning_content" ||
		model.InputTokens != 17000 || model.ContextTokens != 0 || model.OutputTokens != 4096 || !slices.Equal(model.Output, []string{"text", "audio"}) ||
		model.Cost == nil || *model.Cost.Input != 0 || *model.Cost.Output != 2.5 || model.Cost.CacheRead == nil ||
		*model.Cost.CacheRead != 0 || model.Cost.CacheWrite == nil || *model.Cost.CacheWrite != 1 {
		t.Fatalf("facts = %+v", model)
	}
	for _, raw := range []string{
		`{}`, `{"tool_call":"false","cost":{"input":1}}`, `{"tool_call":null,"cost":{"input":1,"output":-2}}`,
		`{"cost":{"input":1,"output":2,"currency":"CNY"}}`, `{"cost":{"input":1,"output":2,"schedule":[]}}`,
	} {
		d := parseModel("provider", "id", json.RawMessage(raw))
		if d.ToolCall != nil || d.Cost != nil {
			t.Errorf("invented facts for %s: %+v", raw, d)
		}
	}
}
