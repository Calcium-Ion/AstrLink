package ingress

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/jsonedit"
)

// Older built-in searches could emit URL citations with a non-string title.
// Clients replay those messages even on turns that no longer offer web search.
func repairReplayedCitationTitles(classified Request, source *requestBodySource) {
	if classified.Protocol != contract.ProtocolOpenAIResponses && classified.Protocol != contract.ProtocolOpenAIResponsesCompact {
		return
	}
	raw := classified.body
	// An ASCII character in the type name may be a JSON Unicode escape.
	if !bytes.Contains(raw, []byte(`"url_citation"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return
	}
	input := ojson.GetBytesNoCopy(raw, "input")
	if !input.IsArray() {
		return
	}
	var fixed bytes.Buffer
	last := 0
	for _, item := range input.Array() {
		content := item.Get("content")
		if item.Get("role").Str != "assistant" || !content.IsArray() {
			continue
		}
		if kind := item.Get("type"); kind.Exists() && kind.Str != "message" {
			continue
		}
		for _, part := range content.Array() {
			annotations := part.Get("annotations")
			if part.Get("type").Str != "output_text" || !annotations.IsArray() {
				continue
			}
			for _, annotation := range annotations.Array() {
				address := annotation.Get("url")
				if annotation.Get("type").Str != "url_citation" || annotation.Get("title").Type == ojson.String ||
					address.Type != ojson.String || strings.TrimSpace(address.Str) == "" {
					continue
				}
				// Splice each repaired annotation once, preserving all other
				// request bytes even when the history contains several citations.
				repaired, err := jsonedit.SetRaw([]byte(annotation.Raw), "title", []byte(address.Raw))
				if err != nil {
					return
				}
				fixed.Write(raw[last:annotation.Index])
				fixed.Write(repaired)
				last = annotation.Index + len(annotation.Raw)
			}
		}
	}
	if last == 0 {
		return
	}
	// Valid histories never need another body read. Apply the edits only
	// to the same bytes whose annotation offsets we inspected.
	current, err := source.bytes()
	if err == nil && bytes.Equal(current, raw) {
		fixed.Write(current[last:])
		source.rewrite(fixed.Bytes())
	}
}
