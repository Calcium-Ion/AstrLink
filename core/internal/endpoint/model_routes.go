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

// CodexModelRoutes resolves a fresh streaming Responses turn for each public
// name. The persistent resolver reads and orders the services once per catalog.
func CodexModelRoutes(ctx context.Context, resolver Resolver, models []string, pinned contract.ServiceID, settings contract.RoutingSettings) (map[string]ModelRoute, error) {
	routes := make(map[string]ModelRoute, len(models))
	scope := AccessTokenServicesFrom(ctx)
	if len(models) == 0 || (pinned != "" && !scope.Allows(pinned)) {
		return routes, nil
	}
	resolve := resolver.Resolve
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
		resolve = func(_ context.Context, req ResolveRequest) (Resolved, error) {
			now := store.now()
			for _, s := range indexed {
				model, format, ok := s.model(req.Model)
				if !ok {
					continue
				}
				candidate, skip := planModel(s.service, req, model, format, store.runtime)
				if skip == "" && store.limits.until(candidate, now).IsZero() {
					return candidate, nil
				}
			}
			return Resolved{}, ErrNoEndpoint
		}
	}
	req := ResolveRequest{Protocol: contract.ProtocolOpenAIResponses, Streaming: true, Service: pinned}
	for _, id := range models {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req.Model = id
		if rule, ok := contract.ResolveModelRedirect(settings.ModelRedirects, id); ok {
			req.Model = rule.To
		}
		target, err := resolve(ctx, req)
		if err != nil {
			continue
		}
		service := target.CanonicalService().ID
		if service == "" || !scope.Allows(service) || (pinned != "" && service != pinned) {
			continue
		}
		upstream := target.UpstreamModel
		if upstream == "" {
			upstream = req.Model
		}
		routes[id] = ModelRoute{Service: service, Model: upstream}
	}
	return routes, ctx.Err()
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
	candidate, skip := planModel(service, req, model, format, runtime)
	if skip != "" {
		return "", false
	}
	upstream, _ := ConversionTarget(service, req.Protocol, candidate.Mode, model, format, path, relays)
	if upstream == "" {
		return req.Protocol, true
	}
	return upstream, supportsModelConversion(runtime, req.Protocol, upstream, req.Streaming)
}
