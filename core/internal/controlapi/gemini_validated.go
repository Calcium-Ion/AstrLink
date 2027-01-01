package controlapi

import (
	"context"
	"maps"
	"net/http"
	"slices"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
)

func (h *Handler) resolveGeminiValidatedRejections(w http.ResponseWriter, r *http.Request) {
	query, scope := h.readModelQuery(w, r, h.requestRecords != nil)
	if scope == nil {
		return
	}
	rejected, err := h.geminiValidatedRejections(r.Context(), query.Models, scope)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, 200, rejected)
}

func (h *Handler) geminiValidatedRejections(ctx context.Context, models []string, scope *contract.AccessTokenServices) ([]string, error) {
	settings, err := h.modelRoutingSettings(ctx)
	if err != nil {
		return nil, err
	}
	services, err := h.modelServices(ctx, scope)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(models))
	for _, id := range models {
		names[id] = id
		if redirect, ok := contract.ResolveModelRedirect(settings.ModelRedirects, id); ok {
			names[id] = redirect.To
		}
	}
	// Pi has one entry per public model. Include fallbacks and temporarily
	// cooled providers because a later turn can use any of them.
	allRejected := map[string]bool{}
	runtime := contract.RuntimeProfile{RelayKitAvailable: h.capabilities.ConversionEngine.Available, Edges: h.capabilities.ConversionEngine.Edges}
	relays, _ := h.pluginHost.(endpoint.RelayProtocols)
	req := endpoint.ResolveRequest{Protocol: contract.ProtocolGoogleGenerateContent, Streaming: true}
	for _, service := range services {
		resolve := service.IndexModels()
		upstream := map[string]string{}
		for id, name := range names {
			model, protocol, ok := resolve(name)
			if !ok {
				continue
			}
			path := "/v1beta/models/" + id + ":streamGenerateContent"
			protocol, eligible := endpoint.ModelRouteProtocol(service, req, model, protocol, path, runtime, relays)
			if !eligible {
				continue
			}
			if protocol != req.Protocol {
				allRejected[id] = false
				continue
			}
			upstream[id] = model
		}
		if len(upstream) == 0 {
			continue
		}
		rejected, err := h.requestRecords.GeminiValidatedRejections(ctx, service.ID, service.UpstreamRevision, slices.Collect(maps.Values(upstream)))
		if err != nil {
			return nil, err
		}
		for id, model := range upstream {
			if _, seen := allRejected[id]; !seen || !rejected[model] {
				allRejected[id] = rejected[model]
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(models), func(id string) bool { return !allRejected[id] }), nil
}
