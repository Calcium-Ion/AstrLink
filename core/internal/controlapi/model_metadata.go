package controlapi

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/modelmeta"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

const ModelMetadataPath = "/control/v1/model-metadata"

// getModelMetadata answers what LLM Metadata says about the official model
// a gateway model reaches.
func (h *Handler) getModelMetadata(w http.ResponseWriter, r *http.Request) {
	if h.pricingStore == nil || h.serviceStore == nil {
		writeError(w, 503, "model_metadata_unavailable", "model metadata is unavailable")
		return
	}
	q := r.URL.Query()
	model := q.Get("model")
	if len(q) != 1 || len(q["model"]) != 1 || model == "" || len(model) > 256 {
		writeError(w, 400, "invalid_query", "model is required")
		return
	}
	values, err := h.officialModels(r.Context(), contract.ModelMetadataQuery{Models: []string{model}}, nil)
	value, ok := values[model]
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	if !ok {
		writeError(w, 404, "model_metadata_not_found", "LLM Metadata lists no official model for this model")
		return
	}
	writeJSON(w, 200, value)
}

// resolveModelMetadata looks up a batch with one snapshot of the price
// catalog, restricted to providers the selected token can reach.
func (h *Handler) resolveModelMetadata(w http.ResponseWriter, r *http.Request) {
	query, scope := h.readModelQuery(w, r, h.pricingStore != nil && h.modelResolver != nil)
	if scope == nil {
		return
	}
	values, err := h.officialModels(r.Context(), *query, scope)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, 200, values)
}

func (h *Handler) readModelQuery(w http.ResponseWriter, r *http.Request, available bool) (*contract.ModelMetadataQuery, *contract.AccessTokenServices) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method_not_allowed", "only POST is allowed")
		return nil, nil
	}
	var input contract.ModelMetadataQuery
	if !requireMediaType(w, r) || !decodeControlJSON(w, r, &input) {
		return nil, nil
	}
	if input.TokenID == "" || len(input.Models) == 0 || len(input.Models) > 500 {
		writeError(w, 400, "invalid_input", "a token and 1 to 500 models are required")
		return nil, nil
	}
	if (input.Protocol != "" || input.Streaming) && (!input.Protocol.IsModelFormat() || r.URL.Path != ModelMetadataPath+"/resolve") {
		writeError(w, 400, "invalid_input", "invalid model entry protocol")
		return nil, nil
	}
	for _, model := range input.Models {
		if model == "" || utf8.RuneCountInString(model) > 256 || strings.TrimSpace(model) != model || strings.IndexFunc(model, unicode.IsControl) >= 0 {
			writeError(w, 400, "invalid_input", "invalid model name")
			return nil, nil
		}
	}
	if !available || h.accessTokens == nil || h.serviceStore == nil {
		writeError(w, 503, "model_metadata_unavailable", "model metadata is unavailable")
		return nil, nil
	}
	tokens, err := h.accessTokens.List(r.Context())
	if err != nil {
		h.writeStoreError(w, err)
		return nil, nil
	}
	for _, token := range tokens {
		if token.ID == input.TokenID {
			return &input, &token.Services
		}
	}
	h.writeStoreError(w, storage.ErrNotFound)
	return nil, nil
}

func (h *Handler) modelRoutingSettings(ctx context.Context) (contract.RoutingSettings, error) {
	if h.routingSettings != nil {
		return h.routingSettings.GetRoutingSettings(ctx)
	}
	return contract.DefaultRoutingSettings(), nil
}

// Streaming belongs to the selected route, not the published catalog.
type routedModel struct {
	modelmeta.Model
	Streaming *bool `json:"streaming,omitempty"`
}

func (h *Handler) officialModels(ctx context.Context, query contract.ModelMetadataQuery, scope *contract.AccessTokenServices) (map[string]routedModel, error) {
	models := query.Models
	lookup, err := pricing.ReadModelMetadata(ctx, h.pricingStore)
	if err != nil {
		return nil, err
	}
	settings, err := h.modelRoutingSettings(ctx)
	if err != nil {
		return nil, err
	}
	found := make(map[string]routedModel)
	if scope != nil {
		req := endpoint.ResolveRequest{Protocol: query.Protocol, Streaming: query.Streaming}
		if req.Protocol == "" {
			req.Protocol, req.Streaming = contract.ProtocolOpenAIResponses, true
		}
		relays, _ := h.pluginHost.(endpoint.RelayProtocols)
		routes, err := endpoint.ModelRoutes(endpoint.WithAccessTokenServices(ctx, *scope), h.modelResolver, models, req, settings, relays)
		if err != nil {
			return nil, err
		}
		var unrouted []string
		for _, id := range models {
			target, ok := routes[id]
			if !ok {
				unrouted = append(unrouted, id)
				continue
			}
			entry, ok, err := lookup(target.Service, target.Model)
			if err != nil {
				return nil, err
			}
			if ok {
				found[id] = routedModel{Model: entry, Streaming: &target.Streaming}
			}
		}
		// Explicit routes never borrow facts from another service, even
		// when the selected route is unavailable or has no catalog entry.
		if query.Protocol != "" || len(unrouted) == 0 {
			return found, nil
		}
		// The setup dialog can preview reasoning and limits before enabling
		// a Responses conversion. Input capabilities require an active route.
		models = unrouted
	}
	services, err := h.modelServices(ctx, scope)
	if err != nil {
		return nil, err
	}
	if scope != nil {
		// Prefer an existing Responses entry, then a provider for which the
		// setup dialog can enable a conversion. Ties follow routing order.
		rank := map[contract.ServiceID]int{}
		if store, ok := h.serviceStore.(storage.ServiceOrderStore); ok {
			order, err := store.GetServiceOrder(ctx)
			if err != nil {
				return nil, err
			}
			for i, id := range order.Order.ServiceIDs {
				rank[id] = i + 1
			}
		}
		priority := func(s contract.Service) int {
			value := rank[s.ID]
			if value == 0 {
				value = len(rank) + 1
			}
			for _, row := range s.Capabilities {
				if row.Protocol == contract.ProtocolOpenAIResponses {
					return value
				}
			}
			return value + len(rank) + 1
		}
		slices.SortStableFunc(services, func(a, b contract.Service) int { return cmp.Compare(priority(a), priority(b)) })
	}
	for _, id := range models {
		model := id
		if redirect, ok := contract.ResolveModelRedirect(settings.ModelRedirects, id); ok && redirect.To != "" {
			model = redirect.To
		}
		for _, service := range services {
			upstream, served := service.UpstreamModelFor(model)
			if !served {
				continue
			}
			entry, ok, err := lookup(service.ID, upstream)
			if err != nil {
				return nil, err
			}
			if ok {
				if scope != nil {
					entry.Input = []string{}
				}
				found[id] = routedModel{Model: entry}
				break
			}
			// For the scoped Codex picker, another service's pricing binding
			// cannot describe what the first route serves.
			if scope != nil {
				break
			}
		}
		if scope == nil {
			if _, ok := found[id]; !ok {
				if entry, ok, _ := lookup("", model); ok {
					found[id] = routedModel{Model: entry}
				}
			}
		}
	}
	return found, nil
}

func (h *Handler) modelServices(ctx context.Context, scope *contract.AccessTokenServices) ([]contract.Service, error) {
	var services []contract.Service
	options := storage.ServiceListOptions{Limit: 200}
	for {
		page, err := h.serviceStore.ListServices(ctx, options)
		if err != nil {
			return nil, err
		}
		for _, record := range page.Items {
			service := record.Service
			if service.Enabled && (scope == nil || scope.Allows(service.ID) && (service.Subscription == nil || service.Subscription.Status == contract.SubscriptionStatusConnected)) {
				services = append(services, service)
			}
		}
		if page.NextCursor == "" || page.NextCursor == options.Cursor {
			return services, nil
		}
		options.Cursor = page.NextCursor
	}
}
