// Package syncfixture supplies synthetic documents for Connect wire and Mesh tests.
package syncfixture

import (
	"encoding/json"
	"fmt"
	"testing"
)

// HeavyDocument models 30 providers with 30 distinct models, protocol pins
// and redirects each. Use stable IDs and timestamps for reproducible sizes.
func HeavyDocument(t testing.TB) []byte {
	t.Helper()
	const stamp = "2026-01-01T00:00:00Z"
	services := make(map[string]any)
	var order []string
	for i := range 30 {
		id := fmt.Sprintf("service_%024x", i+1)
		order = append(order, id)
		var models []string
		var protocols, redirects []map[string]any
		for j := range 30 {
			model := fmt.Sprintf("provider-%02d/chat-model-%02d-%08x", i, j, uint32(i*30+j)*2654435761)
			models = append(models, model)
			protocols = append(protocols, map[string]any{"model": model, "protocol": "openai.responses"})
			redirects = append(redirects, map[string]any{"from": fmt.Sprintf("provider-%02d/chat-%02d-latest", i, j), "to": model, "enabled": true})
		}
		services[id] = map[string]any{
			"revision": 1, "updated_at": stamp, "deleted": false,
			"document": map[string]any{
				"id": id, "kind": "openai", "name": fmt.Sprintf("Provider %02d", i), "enabled": true,
				"models": models, "model_protocols": protocols, "model_redirects": redirects,
				"http":         map[string]any{"base_url": fmt.Sprintf("https://api-%02d.example.invalid/v1", i), "auth": map[string]string{"scheme": "bearer"}},
				"capabilities": []any{map[string]any{"protocol": "openai.responses", "mode": "native", "streaming": true}},
			},
		}
	}
	doc, err := json.Marshal(map[string]any{
		"version": 3, "device_id": "primary", "revision": 17, "generated_at": stamp,
		"entities": map[string]any{"service": services}, "order": order,
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}
