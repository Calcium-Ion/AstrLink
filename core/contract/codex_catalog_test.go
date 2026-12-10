package contract

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestCodexCatalogInputModalities(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native string
		input  []string
		want   string
	}{
		{"explicit text", `{"input_modalities":["text"]}`, []string{"text", "image"}, `["text"]`},
		{"explicit empty", `{"input_modalities":[]}`, []string{"text", "image"}, `[]`},
		{"explicit newer modality", `{"input_modalities":["audio","text"]}`, nil, `["audio","text"]`},
		{"null with metadata", `{"input_modalities":null}`, []string{"text", "image"}, `["text","image"]`},
		{"null without metadata", `{"input_modalities":null}`, nil, `["text"]`},
		{"partial declaration", `{"supported_reasoning_levels":[]}`, []string{"text", "pdf", "image", "image"}, `["text","image"]`},
		{"image only", "", []string{"image"}, `["image"]`},
		{"audio only", "", []string{"audio"}, `[]`},
		{"unsupported metadata", "", []string{"video", "pdf"}, `[]`},
		{"unknown", "", nil, `["text"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := CodexCatalogEntry("model", json.RawMessage(tc.native), nil, 0, tc.input...)
			if err != nil {
				t.Fatal(err)
			}
			var model struct {
				Input json.RawMessage `json:"input_modalities"`
			}
			if err := json.Unmarshal(raw, &model); err != nil || string(model.Input) != tc.want {
				t.Fatalf("input_modalities = %s, want %s (%v)", model.Input, tc.want, err)
			}
		})
	}
}

func TestCodexReasoningUsesOnlyTheModelsDeclaredChoices(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		want   []string
		chosen string
	}{
		{"", []string{"low", "max"}, ""},
		{`{"supported_reasoning_levels":[],"default_reasoning_level":"low"}`, []string{}, ""},
		{`{"supported_reasoning_levels":[{"effort":"high"},{"effort":"high"},{"effort":"turbo"}],"default_reasoning_level":"high"}`, []string{"high"}, "high"},
		{`{"default_reasoning_level":"medium"}`, []string{"low", "max"}, ""},
	} {
		got := ModelReasoning(json.RawMessage(tc.raw), []string{"low", "turbo", "max", "low"})
		var levels []string
		for _, level := range got.Supported {
			levels = append(levels, level.Effort)
		}
		if got.Supported == nil || !slices.Equal(levels, tc.want) || tc.chosen == "" && got.Default != nil || tc.chosen != "" && (got.Default == nil || *got.Default != tc.chosen) {
			t.Errorf("reasoning for %s = %+v", tc.raw, got)
		}
	}
}
