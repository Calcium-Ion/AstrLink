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
