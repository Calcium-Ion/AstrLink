package endpoint

import (
	"context"

	"github.com/QuantumNous/astrlink/core/contract"
)

// ModelRoute identifies the provider and model that supply a public model's capabilities.
type ModelRoute struct {
	Service contract.ServiceID
	Model   string
}

// ModelRouteDetails keeps capabilities of the selected path separate from
// the identity used to index native Codex declarations.
type ModelRouteDetails struct {
	ModelRoute
	Streaming bool
}

// CodexModelRoutes resolves a fresh streaming Responses turn for each public
// name. The persistent resolver reads and orders the services once per catalog.
func CodexModelRoutes(ctx context.Context, resolver Resolver, models []string, pinned contract.ServiceID, settings contract.RoutingSettings) (map[string]ModelRoute, error) {
	planned, err := ModelRoutes(ctx, resolver, models, ResolveRequest{Protocol: contract.ProtocolOpenAIResponses, Streaming: true, Service: pinned}, settings, nil)
	if err != nil {
		return nil, err
	}
	routes := make(map[string]ModelRoute, len(planned))
	for id, route := range planned {
		routes[id] = route.ModelRoute
	}
	return routes, nil
}

// ModelRoutes plans a new turn for every public ID without advancing any
// key pool's round-robin position. The caller sets the token scope on ctx.
func ModelRoutes(ctx context.Context, resolver Resolver, models []string, req ResolveRequest, settings contract.RoutingSettings, relays RelayProtocols) (map[string]ModelRouteDetails, error) {
	pinned := req.Service
	routes := make(map[string]ModelRouteDetails, len(models))
	scope := AccessTokenServicesFrom(ctx)
	if len(models) == 0 || (pinned != "" && !scope.Allows(pinned)) {
		return routes, nil
	}
	resolve := func(ctx context.Context, req ResolveRequest, _ string) (Resolved, error) {
		return resolver.Resolve(ctx, req)
	}
	if store, ok := resolver.(*StoreResolver); ok {
		services, _, err := store.readServices(ctx, "", pinned, &settings)
		if err != nil {
			return nil, err
		}
		if pinned != "" {
			services, _ = onlyService(services, nil, pinned)
		}
		services, _ = limitToAccessTokenScope(services, nil, scope)
		type indexedService struct {
			service contract.Service
			model   func(string) (string, contract.ProtocolID, bool)
		}
		indexed := make([]indexedService, len(services))
		for i, service := range services {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			indexed[i] = indexedService{service, service.IndexModels()}
		}
		resolve = func(_ context.Context, req ResolveRequest, path string) (Resolved, error) {
			now := store.now()
			for _, s := range indexed {
				model, format, ok := s.model(req.Model)
				if !ok {
					continue
				}
				candidate, _, eligible := modelRouteCandidate(s.service, req, model, format, path, store.runtime, relays)
				if !eligible {
					continue
				}
				if !s.service.HasKeyPool() {
					if store.limits.until(candidate, now).IsZero() {
						return candidate, nil
					}
					continue
				}
				for _, key := range store.eligiblePoolKeys(s.service) {
					candidate.KeyID = key.ID
					if store.limits.until(candidate, now).IsZero() {
						return candidate, nil
					}
				}
			}
			return Resolved{}, ErrNoEndpoint
		}
	}
	for _, id := range models {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req.Model = id
		if rule, ok := contract.ResolveModelRedirect(settings.ModelRedirects, id); ok {
			req.Model = rule.To
		}
		target, err := resolve(ctx, req, modelEntryPath(req, id))
		if err != nil {
			continue
		}
		selected := target.CanonicalService()
		service := selected.ID
		if service == "" || !scope.Allows(service) || (pinned != "" && service != pinned) {
			continue
		}
		upstream := target.UpstreamModel
		if upstream == "" {
			upstream = req.Model
		}
		streaming := req.Streaming
		if !streaming {
			// Check this same provider, not a fallback that happens to stream.
			if store, ok := resolver.(*StoreResolver); ok {
				streamReq := req
				streamReq.Streaming = true
				_, streaming = ModelRouteProtocol(selected, streamReq, upstream, selected.ModelProtocol(upstream), modelEntryPath(streamReq, id), store.runtime, relays)
			} else {
				streaming = supportsProtocol(selected, req.Protocol, true, target.Mode)
			}
		}
		routes[id] = ModelRouteDetails{ModelRoute: ModelRoute{Service: service, Model: upstream}, Streaming: streaming}
	}
	return routes, ctx.Err()
}

// Relay plugins select the wire protocol by the incoming client path.
func modelEntryPath(req ResolveRequest, publicID string) string {
	switch req.Protocol {
	case contract.ProtocolOpenAIChat:
		return "/v1/chat/completions"
	case contract.ProtocolOpenAIResponses:
		return "/v1/responses"
	case contract.ProtocolAnthropicMessages:
		return "/v1/messages"
	case contract.ProtocolGoogleGenerateContent:
		if req.Streaming {
			return "/v1beta/models/" + publicID + ":streamGenerateContent"
		}
		return "/v1beta/models/" + publicID + ":generateContent"
	}
	return ""
}

// RelayProtocols resolves a plugin route's on-wire protocol for the client path and model.
type RelayProtocols interface {
	RelayUpstreamProtocol(contract.Service, string, string) (contract.ProtocolID, bool)
}

// ConversionTarget applies the model format, plugin route or entry capability
// used by ingress, in that order. An empty protocol keeps the ingress protocol.
func ConversionTarget(service contract.Service, input contract.ProtocolID, mode contract.CapabilityMode, model string, format contract.ProtocolID, path string, relays RelayProtocols) (contract.ProtocolID, bool) {
	if format != "" && input.IsModelFormat() {
		if format == input {
			return "", false
		}
		return format, false
	}
	if relays != nil {
		if upstream, ok := relays.RelayUpstreamProtocol(service, path, model); ok {
			if upstream == input {
				return "", true
			}
			return upstream, true
		}
	}
	for _, row := range service.Capabilities {
		if row.Protocol == input && row.Mode == mode && row.ConvertTo != "" {
			return row.ConvertTo, false
		}
	}
	return "", false
}

// ModelRouteProtocol reports whether this service can serve the resolved model
// and which protocol it receives, independently of temporary cooldowns.
func ModelRouteProtocol(service contract.Service, req ResolveRequest, model string, format contract.ProtocolID, path string, runtime contract.RuntimeProfile, relays RelayProtocols) (contract.ProtocolID, bool) {
	_, protocol, eligible := modelRouteCandidate(service, req, model, format, path, runtime, relays)
	return protocol, eligible
}

// A capability row may require conversion even without a model-specific
// pin. Match ingress before accepting a candidate for metadata.
func modelRouteCandidate(service contract.Service, req ResolveRequest, model string, format contract.ProtocolID, path string, runtime contract.RuntimeProfile, relays RelayProtocols) (Resolved, contract.ProtocolID, bool) {
	candidate, skip := planModel(service, req, model, format, runtime)
	if skip != "" {
		return Resolved{}, "", false
	}
	upstream, _ := ConversionTarget(service, req.Protocol, candidate.Mode, model, format, path, relays)
	if upstream == "" {
		return candidate, req.Protocol, true
	}
	return candidate, upstream, supportsModelConversion(runtime, req.Protocol, upstream, req.Streaming)
}
