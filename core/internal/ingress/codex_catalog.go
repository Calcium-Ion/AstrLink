package ingress

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
	"github.com/QuantumNous/astrlink/core/internal/subscription"
)

// Codex's models endpoint shares the OpenAI path but uses a capability catalog,
// not data[].id. Match the original request before upstream identity overlays.
func wantsCodexModelCatalog(request *http.Request, protocol contract.ProtocolID) bool {
	return protocol == contract.ProtocolOpenAIModels &&
		(strings.TrimSpace(request.URL.Query().Get("client_version")) != "" ||
			detectClientType(request.Header) == contract.ClientCodex)
}

func codexCatalogDiscoveryEntries(list subscription.ModelList) ([]discoveryEntry, error) {
	entries := make([]discoveryEntry, 0, len(list.Data))
	for _, model := range list.Data {
		raw, err := json.Marshal(struct {
			ID string `json:"id"`
		}{ID: model.ID})
		if err != nil {
			return nil, err
		}
		entries = append(entries, discoveryEntry{id: model.ID, raw: raw, codexCatalog: model.CodexCatalog})
	}
	return entries, nil
}

func encodeCodexModelCatalog(entries []discoveryEntry, routes map[string]discoveryEntry) ([]byte, error) {
	models := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		target := routes[entry.id]
		model, err := contract.CodexCatalogEntry(entry.id, target.codexCatalog, nil, 0, target.metadataInput...)
		if err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return json.Marshal(struct {
		Models []json.RawMessage `json:"models"`
	}{Models: models})
}

// Discovery supplies the public names and upstream declarations. A Responses
// turn can select a different provider, including one without a models endpoint.
func (handler *Handler) routedCodexCatalog(request *http.Request, listed []discoveryEntry, results []discoveryResult, candidates []endpoint.Resolved, settings contract.RoutingSettings, upstreamOnly bool) ([]byte, error) {
	ids := make(map[string]struct{}, len(listed))
	for _, entry := range listed {
		ids[entry.id] = struct{}{}
	}
	addAliases := func(rules []contract.ModelRedirect) {
		for _, rule := range rules {
			if rule.Enabled && rule.From != "" && rule.From != contract.AstrLinkAutoModelID {
				ids[rule.From] = struct{}{}
			}
		}
	}
	declarations := make(map[endpoint.ModelRoute]json.RawMessage)
	for i, result := range results {
		if result.outcome != discoveryOutcomeFetched {
			continue
		}
		service := candidates[i].CanonicalService()
		for _, entry := range result.entries {
			target := endpoint.ModelRoute{Service: service.ID, Model: entry.id}
			if _, seen := declarations[target]; !seen {
				declarations[target] = entry.codexCatalog
			}
		}
		if upstreamOnly {
			addAliases(service.EffectiveModelRedirects())
		}
	}
	if upstreamOnly {
		addAliases(settings.ModelRedirects)
	}
	pinned, _ := requestedService(request)
	routes, err := endpoint.CodexModelRoutes(request.Context(), handler.resolver, slices.Collect(maps.Keys(ids)), pinned, settings)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]discoveryEntry, len(routes))
	missing := make(map[string]endpoint.ModelRoute)
	for id, target := range routes {
		raw := declarations[target]
		selected[id] = discoveryEntry{codexCatalog: raw}
		if !upstreamOnly && contract.CodexDeclaredInputs(json.RawMessage(ojson.GetBytes(raw, "input_modalities").Raw)) == nil {
			missing[id] = target
		}
	}
	if upstreamOnly {
		return encodeUpstreamCodexCatalog(selected)
	}
	if len(missing) > 0 && handler.modelMetadata != nil {
		if lookup, err := pricing.ReadModelMetadata(request.Context(), handler.modelMetadata); err == nil {
			for id, target := range missing {
				if model, ok, _ := lookup(target.Service, target.Model); ok {
					entry := selected[id]
					entry.metadataInput = model.Input
					selected[id] = entry
				}
			}
		}
	}
	return encodeCodexModelCatalog(listed, selected)
}

// Only the original declarations are returned to the desktop. Missing fields
// can then be filled from official metadata without overriding an empty list.
func encodeUpstreamCodexCatalog(entries map[string]discoveryEntry) ([]byte, error) {
	models := map[string]json.RawMessage{}
	for id, entry := range entries {
		if len(entry.codexCatalog) > 0 {
			models[id] = entry.codexCatalog
		}
	}
	return json.Marshal(models)
}
