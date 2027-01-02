package endpoint

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

type serviceReader interface {
	ListServices(context.Context, storage.ServiceListOptions) (storage.ServicePage, error)
}

type singleServiceReader interface {
	GetService(context.Context, contract.ServiceID) (storage.ServiceRecord, error)
}

type endpointReader interface {
	ListEndpoints(context.Context, storage.EndpointListOptions) (storage.EndpointPage, error)
}

type endpointReaderAdapter struct {
	legacy endpointReader
}

func (adapter endpointReaderAdapter) ListServices(
	ctx context.Context,
	options storage.ServiceListOptions,
) (storage.ServicePage, error) {
	legacyOptions := storage.EndpointListOptions{
		Limit: options.Limit, Cursor: options.Cursor, Enabled: options.Enabled,
	}
	if options.Kind != nil && options.Kind.IsHTTP() {
		kind := contract.EndpointKind(*options.Kind)
		legacyOptions.Kind = &kind
	}
	page, err := adapter.legacy.ListEndpoints(ctx, legacyOptions)
	if err != nil {
		return storage.ServicePage{}, err
	}
	items := make([]storage.ServiceRecord, 0, len(page.Items))
	for _, record := range page.Items {
		items = append(items, storage.ServiceRecord{
			Service: contract.ServiceFromEndpoint(record.Endpoint), ETag: record.ETag,
		})
	}
	return storage.ServicePage{Items: items, NextCursor: page.NextCursor}, nil
}

// StoreResolver orders eligible services by persisted priority.
type StoreResolver struct {
	routingSettings     storage.RoutingSettingsStore
	reader              serviceReader
	limits              rateLimits
	keyPool             keyPoolState
	clock               func() time.Time
	runtime             contract.RuntimeProfile
	subscriptionBaseURL string
	usage               UsageCache
}

// WithRuntimeProfile enables candidates backed by optional local runtimes.
func (resolver *StoreResolver) WithRuntimeProfile(profile contract.RuntimeProfile) *StoreResolver {
	if resolver != nil {
		resolver.runtime = profile
	}
	return resolver
}

func (resolver *StoreResolver) WithSubscriptionBaseURL(baseURL string) *StoreResolver {
	if resolver != nil && baseURL != "" {
		resolver.subscriptionBaseURL = baseURL
	}
	return resolver
}

func NewStoreResolver(source any) (*StoreResolver, error) {
	var reader serviceReader
	switch candidate := source.(type) {
	case serviceReader:
		reader = candidate
	case endpointReader:
		reader = endpointReaderAdapter{legacy: candidate}
	default:
		return nil, fmt.Errorf("service reader is required")
	}
	if reader == nil {
		return nil, fmt.Errorf("service reader is required")
	}
	routingSettings, _ := source.(storage.RoutingSettingsStore)
	return &StoreResolver{
		reader:              reader,
		routingSettings:     routingSettings,
		subscriptionBaseURL: accountauth.DefaultCodexAPIBaseURL,
	}, nil
}

// Resolve preserves the original single-candidate seam.
func (resolver *StoreResolver) Resolve(ctx context.Context, request ResolveRequest) (Resolved, error) {
	candidates, err := resolver.ResolveCandidates(ctx, request)
	if err != nil {
		return Resolved{}, err
	}
	return candidates[0], nil
}

// ResolveCandidates returns the complete stable fallback sequence.
func (resolver *StoreResolver) ResolveCandidates(ctx context.Context, request ResolveRequest) ([]Resolved, error) {
	candidates, _, err := resolver.ResolveRankedCandidates(ctx, request)
	return candidates, err
}

// ResolveRankedCandidates is ResolveCandidates plus the ranking of every
// configured provider, including disabled ones.
func (resolver *StoreResolver) ResolveRankedCandidates(ctx context.Context, request ResolveRequest) ([]Resolved, []RankedService, error) {
	if resolver == nil || resolver.reader == nil {
		return nil, nil, ErrUnavailable
	}
	if err := request.Protocol.Validate(); err != nil {
		return nil, nil, fmt.Errorf("resolve protocol: %w", err)
	}

	model := request.Model
	if request.Protocol.IsModelDiscovery() {
		model = ""
	}
	settings := contract.DefaultRoutingSettings()
	if resolver.routingSettings != nil && !request.Protocol.IsModelDiscovery() {
		var err error
		settings, err = resolver.routingSettings.GetRoutingSettings(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("read routing settings: %w", err)
		}
	}
	// Model discovery merges every candidate, so it keeps the stored order.
	packages := &settings
	if request.Protocol.IsModelDiscovery() {
		packages = nil
	}
	scope := AccessTokenServicesFrom(ctx)
	if request.Service != "" && !scope.Allows(request.Service) {
		return nil, nil, &AccessTokenScopeError{Service: request.Service}
	}
	endpoints, ranking, err := resolver.readServices(ctx, model, request.Service, packages)
	if err != nil {
		return nil, nil, err
	}
	if request.Service != "" {
		endpoints, ranking = onlyService(endpoints, ranking, request.Service)
	}
	endpoints, outOfScope := limitToAccessTokenScope(endpoints, ranking, scope)
	applyDefaults := func(candidates []Resolved) []Resolved {
		for index := range candidates {
			if candidates[index].FailurePolicy == nil && candidates[index].CanonicalService().FailurePolicy == nil {
				policy := settings.DefaultFailurePolicy
				candidates[index].FailurePolicy = &policy
			}
		}
		return candidates
	}
	candidates := rankCandidates(endpoints, request, resolver.subscriptionBaseURL, resolver.runtime, ranking)
	if !request.Protocol.IsModelDiscovery() {
		policy := settings.FailoverPolicy()
		for index := range candidates {
			candidates[index].Failover = &policy
		}
	}
	if len(candidates) == 0 {
		if request.Service != "" {
			return nil, ranking, resolver.pinnedServiceError(ctx, request.Service, ranking)
		}
		// Blame the scope only when a provider outside it could have served the
		// request; otherwise the token gets the error any token would.
		if len(rankCandidates(outOfScope, request, resolver.subscriptionBaseURL, resolver.runtime, nil)) > 0 {
			return nil, ranking, &AccessTokenScopeError{Model: request.Model}
		}
		return nil, ranking, &CapabilityUnavailableError{
			Protocol: request.Protocol,
			Model:    request.Model,
			Modes: []contract.CapabilityMode{
				contract.CapabilityModeNative,
				contract.CapabilityModeDelegated,
			},
			Streaming: request.Streaming,
		}
	}
	candidates, err = resolver.availableCandidates(applyDefaults(candidates), request, ranking)
	if err != nil {
		return nil, ranking, err
	}
	if !request.Protocol.IsModelDiscovery() && !request.Continuation && !request.AllCandidates && !settings.AllowUnmatchedFailover {
		candidates = KeepFirstServiceCandidates(candidates)
	}
	return candidates, ranking, nil
}

// KeepFirstServiceCandidates retains the first candidate together with any
// consecutive key-pool candidates belonging to the same service, dropping later
// services when cross-provider failover is disabled.
func KeepFirstServiceCandidates(candidates []Resolved) []Resolved {
	if len(candidates) <= 1 {
		return candidates
	}
	firstID := candidates[0].CanonicalService().ID
	end := 1
	for end < len(candidates) && candidates[end].CanonicalService().ID == firstID {
		end++
	}
	return candidates[:end]
}

// HasResponsesWebSocketCandidate reports whether at least one schedulable
// provider visible to ctx (and matching pinned, when non-empty) can serve at
// least one model over native Responses WebSocket. It is read-only: it never
// selects credentials, advances key-pool rotation, or dials upstream.
func (resolver *StoreResolver) HasResponsesWebSocketCandidate(ctx context.Context, pinned contract.ServiceID) (bool, error) {
	if resolver == nil || resolver.reader == nil {
		return false, ErrUnavailable
	}
	scope := AccessTokenServicesFrom(ctx)
	if pinned != "" && !scope.Allows(pinned) {
		return false, &AccessTokenScopeError{Service: pinned}
	}
	services, ranking, err := resolver.readServices(ctx, "", pinned, nil)
	if err != nil {
		return false, err
	}
	if pinned != "" {
		services, ranking = onlyService(services, ranking, pinned)
	}
	services, _ = limitToAccessTokenScope(services, ranking, scope)
	if len(services) == 0 {
		if pinned != "" {
			return false, resolver.pinnedServiceError(ctx, pinned, ranking)
		}
		return false, nil
	}
	for _, service := range services {
		if serviceSupportsNativeResponsesWebSocket(service) {
			return true, nil
		}
	}
	return false, nil
}

func serviceSupportsNativeResponsesWebSocket(service contract.Service) bool {
	if !service.Enabled || !service.ResponsesWebSocket() || len(service.Models) == 0 {
		return false
	}
	hasNative, hasAny := false, false
	for _, capability := range service.Capabilities {
		if capability.Protocol != contract.ProtocolOpenAIResponses || !capability.Streaming || capability.ConvertTo != "" {
			continue
		}
		hasAny = true
		if capability.Mode == contract.CapabilityModeNative {
			hasNative = true
			break
		}
	}
	if !hasAny {
		return false
	}
	for _, model := range service.Models {
		switch format := service.ModelProtocol(model); format {
		case "":
			return true
		case contract.ProtocolOpenAIResponses:
			if hasNative {
				return true
			}
		}
	}
	return false
}

// ResolveService returns an enabled HTTP service without consulting
// capabilities or rate-limit cooldowns; the caller owns the single attempt.
func (resolver *StoreResolver) ResolveService(ctx context.Context, id contract.ServiceID) (Resolved, error) {
	if resolver == nil || resolver.reader == nil {
		return Resolved{}, ErrUnavailable
	}
	if !AccessTokenServicesFrom(ctx).Allows(id) {
		return Resolved{}, &AccessTokenScopeError{Service: id}
	}
	services, _, err := resolver.readServices(ctx, "", id, nil)
	if err != nil {
		return Resolved{}, err
	}
	for _, service := range services {
		if service.ID != id || (service.Kind.IsHTTP() && service.HTTP == nil) {
			continue
		}
		resolved := Resolved{Service: service, BaseURL: baseURLForService(service, resolver.subscriptionBaseURL), Mode: contract.CapabilityModeNative}
		if service.HasKeyPool() {
			eligible := resolver.eligiblePoolKeys(service)
			if len(eligible) == 0 {
				return Resolved{}, ErrNoEndpoint
			}
			ordered := resolver.keyPool.orderKeys(service.ID, service.HTTP.EffectiveKeyStrategy(), "", "", eligible, true)
			key := ordered[0]
			resolved.KeyID = key.ID
			resolved.KeyLabel = key.Label
			resolved.KeyCredentialRef = key.CredentialRef
			resolved.Endpoint, _ = service.EndpointView()
			resolved.Endpoint.CredentialRef = key.CredentialRef
		}
		return resolved, nil
	}
	return Resolved{}, ErrNoEndpoint
}

func (resolver *StoreResolver) eligiblePoolKeys(service contract.Service) []contract.ServiceKey {
	if !service.HasKeyPool() {
		return nil
	}
	withRef := make([]contract.ServiceKey, 0, len(service.HTTP.Keys))
	withoutRef := make([]contract.ServiceKey, 0)
	for _, key := range service.HTTP.Keys {
		if !key.Enabled || key.Risk.Blocks() || resolver.keyPool.isSuspended(service.ID, key.ID) {
			continue
		}
		if key.CredentialRef != "" {
			withRef = append(withRef, key)
		} else {
			withoutRef = append(withoutRef, key)
		}
	}
	if len(withRef) > 0 {
		return withRef
	}
	if len(withoutRef) > 0 {
		// Preserve one candidate when every eligible key lacks a local secret
		// (e.g. synced without credentials) so Authorizer reports credential_unavailable.
		return withoutRef[:1]
	}
	return nil
}

func (resolver *StoreResolver) availableCandidates(candidates []Resolved, request ResolveRequest, ranking []RankedService) ([]Resolved, error) {
	available := make([]Resolved, 0, len(candidates))
	limited := make([]RateLimitedCandidate, 0)
	now := resolver.now()
	advanceRR := !request.Protocol.IsModelDiscovery()
	for _, candidate := range candidates {
		service := candidate.CanonicalService()
		if !service.HasKeyPool() {
			if until := resolver.limits.until(candidate, now); !until.IsZero() {
				MarkSkipped(ranking, service.ID, contract.RoutingSkipRateLimited)
				limited = append(limited, RateLimitedCandidate{
					Service:     service.ID,
					ServiceName: service.Name,
					Model:       candidate.UpstreamModel,
					Until:       until,
				})
				continue
			}
			available = append(available, candidate)
			continue
		}

		eligible := resolver.eligiblePoolKeys(service)
		if len(eligible) == 0 {
			MarkSkipped(ranking, service.ID, contract.RoutingSkipRiskPaused)
			continue
		}
		readyKeys := make([]contract.ServiceKey, 0, len(eligible))
		var serviceLimited []RateLimitedCandidate
		for _, key := range eligible {
			keyCandidate := candidate
			keyCandidate.KeyID = key.ID
			keyCandidate.KeyLabel = key.Label
			keyCandidate.KeyCredentialRef = key.CredentialRef
			if until := resolver.limits.until(keyCandidate, now); !until.IsZero() {
				serviceLimited = append(serviceLimited, RateLimitedCandidate{
					Service:     service.ID,
					ServiceName: service.Name,
					Model:       candidate.UpstreamModel,
					Until:       until,
				})
				continue
			}
			readyKeys = append(readyKeys, key)
		}
		if len(readyKeys) == 0 {
			if len(serviceLimited) > 0 {
				MarkSkipped(ranking, service.ID, contract.RoutingSkipRateLimited)
				limited = append(limited, serviceLimited...)
			}
			continue
		}
		ordered := resolver.keyPool.orderKeys(
			service.ID,
			service.HTTP.EffectiveKeyStrategy(),
			request.SessionID,
			request.PreferredKeyID,
			readyKeys,
			advanceRR,
		)
		for _, key := range ordered {
			expanded := candidate
			expanded.KeyID = key.ID
			expanded.KeyLabel = key.Label
			expanded.KeyCredentialRef = key.CredentialRef
			expanded.Endpoint.CredentialRef = key.CredentialRef
			available = append(available, expanded)
		}
	}
	if len(available) == 0 {
		if len(limited) > 0 {
			return nil, &RateLimitedCandidatesError{Limits: limited}
		}
		return nil, &CapabilityUnavailableError{
			Protocol:  request.Protocol,
			Model:     request.Model,
			Modes:     []contract.CapabilityMode{contract.CapabilityModeNative, contract.CapabilityModeDelegated},
			Streaming: request.Streaming,
		}
	}
	return available, nil
}

// readServices returns the schedulable services in priority order and the
// ranking of every service, with the reason unschedulable ones are left out.
// An unschedulable service that does not list model is ranked as such: it
// could not have served the request in any state. With packages, services are
// grouped into service packages ordered by those settings' strategies;
// without, and for a pinned service, they keep the stored order.
func (resolver *StoreResolver) readServices(ctx context.Context, model string, pinned contract.ServiceID, packages *contract.RoutingSettings) ([]contract.Service, []RankedService, error) {
	all := make(map[contract.ServiceID]contract.Service)
	byID := make(map[contract.ServiceID]contract.Service)
	excluded := make(map[contract.ServiceID]contract.RoutingSkipReason)
	err := resolver.eachServiceFor(ctx, pinned, func(candidate contract.Service) error {
		if err := candidate.Validate(); err != nil {
			return fmt.Errorf("persisted endpoint failed validation: %w", err)
		}
		all[candidate.ID] = candidate
		if reason := resolver.unschedulableReason(candidate); reason != "" {
			if _, served := candidate.UpstreamModelFor(model); model != "" && !served {
				reason = contract.RoutingSkipModelNotListed
			}
			excluded[candidate.ID] = reason
			return nil
		}
		if _, duplicate := byID[candidate.ID]; duplicate {
			return fmt.Errorf("persisted endpoint %q is duplicated", candidate.ID)
		}
		byID[candidate.ID] = candidate
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	endpoints := make([]contract.Service, 0, len(byID))
	for _, candidate := range byID {
		endpoints = append(endpoints, candidate)
	}
	before, err := resolver.storedOrder(ctx, pinned)
	if err != nil {
		return nil, nil, err
	}
	if packages != nil && pinned == "" {
		before = resolver.packageOrder(all, before, *packages)
	}
	sort.Slice(endpoints, func(left, right int) bool {
		return before(endpoints[left].ID, endpoints[right].ID)
	})
	ranking := make([]RankedService, 0, len(byID)+len(excluded))
	for _, candidate := range endpoints {
		ranking = append(ranking, RankedService{ServiceID: candidate.ID})
	}
	for id, reason := range excluded {
		ranking = append(ranking, RankedService{ServiceID: id, Skip: reason})
	}
	sort.SliceStable(ranking, func(left, right int) bool {
		return before(ranking[left].ServiceID, ranking[right].ServiceID)
	})
	return endpoints, ranking, nil
}

// storedOrder compares services by their stored priority, then by ID.
// Services missing from the stored order, and every service of a pinned read,
// sort after the stored ones.
func (resolver *StoreResolver) storedOrder(ctx context.Context, pinned contract.ServiceID) (func(a, b contract.ServiceID) bool, error) {
	positions := map[contract.ServiceID]int{}
	if ordered, ok := resolver.reader.(storage.ServiceOrderStore); ok && pinned == "" {
		record, err := ordered.GetServiceOrder(ctx)
		if err != nil {
			return nil, fmt.Errorf("read service order: %w", err)
		}
		for index, id := range record.Order.ServiceIDs {
			positions[id] = index + 1
		}
	}
	return func(a, b contract.ServiceID) bool {
		left, right := positions[a], positions[b]
		if left == 0 {
			left = len(positions) + 1
		}
		if right == 0 {
			right = len(positions) + 1
		}
		if left != right {
			return left < right
		}
		return a < b
	}, nil
}

// Named routes do not need to decode and validate unrelated providers. Older
// readers keep the paginated path and are filtered by the caller as before.
func (resolver *StoreResolver) eachServiceFor(ctx context.Context, id contract.ServiceID, visit func(contract.Service) error) error {
	if reader, ok := resolver.reader.(singleServiceReader); ok && id != "" {
		record, err := reader.GetService(ctx, id)
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read persisted endpoint: %w", err)
		}
		return visit(record.Service)
	}
	return resolver.eachService(ctx, visit)
}

// eachService visits every persisted service, page by page.
func (resolver *StoreResolver) eachService(ctx context.Context, visit func(contract.Service) error) error {
	options := storage.ServiceListOptions{Limit: 200}
	seenCursors := make(map[string]struct{})
	for {
		page, err := resolver.reader.ListServices(ctx, options)
		if err != nil {
			return fmt.Errorf("read persisted endpoints: %w", err)
		}
		for _, record := range page.Items {
			if err := visit(record.Service); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if page.NextCursor == options.Cursor {
			return fmt.Errorf("persisted endpoint pagination did not advance")
		}
		if _, duplicate := seenCursors[page.NextCursor]; duplicate {
			return fmt.Errorf("persisted endpoint pagination repeated a cursor")
		}
		seenCursors[page.NextCursor] = struct{}{}
		options.Cursor = page.NextCursor
	}
}

// onlyService keeps the provider a request named, so routing neither picks
// nor reports any other.
func onlyService(services []contract.Service, ranking []RankedService, id contract.ServiceID) ([]contract.Service, []RankedService) {
	services = slices.DeleteFunc(services, func(service contract.Service) bool { return service.ID != id })
	ranking = slices.DeleteFunc(ranking, func(ranked RankedService) bool { return ranked.ServiceID != id })
	return services, ranking
}

// pinnedServiceError explains why the provider a request named left no
// candidate. The ranking holds that provider only, or nothing when no
// provider has the ID.
func (resolver *StoreResolver) pinnedServiceError(ctx context.Context, id contract.ServiceID, ranking []RankedService) error {
	pinned := &PinnedServiceError{Service: id}
	if len(ranking) == 0 {
		return pinned
	}
	pinned.Reason = ranking[0].Skip
	err := resolver.eachServiceFor(ctx, id, func(service contract.Service) error {
		if service.ID == id {
			pinned.Name = service.Name
		}
		return nil
	})
	if err != nil {
		return err
	}
	return pinned
}

// unschedulableReason says why candidate is left out of scheduling whatever
// the request, or is empty when it can be scheduled.
func (resolver *StoreResolver) unschedulableReason(candidate contract.Service) contract.RoutingSkipReason {
	switch {
	case !candidate.Enabled:
		return contract.RoutingSkipDisabled
	case candidate.Kind.IsSubscription() &&
		(candidate.Subscription == nil || candidate.Subscription.Status != contract.SubscriptionStatusConnected):
		return contract.RoutingSkipNotConnected
	// Accounts paused by an upstream risk signal stay out of scheduling until
	// the pause expires or the user restores them.
	case candidate.Kind.IsSubscription() && candidate.Subscription.Risk.Blocks(resolver.now()):
		return contract.RoutingSkipRiskPaused
	case candidate.HasKeyPool():
		hasEnabled := false
		for _, key := range candidate.HTTP.Keys {
			if !key.Enabled {
				continue
			}
			hasEnabled = true
			if !key.Risk.Blocks() && !resolver.keyPool.isSuspended(candidate.ID, key.ID) {
				return ""
			}
		}
		if !hasEnabled {
			return contract.RoutingSkipDisabled
		}
		return contract.RoutingSkipRiskPaused
	default:
		return ""
	}
}

// MarkSkipped records why routing excluded a ranked provider that was still
// eligible; the first recorded reason wins.
func MarkSkipped(ranking []RankedService, id contract.ServiceID, reason contract.RoutingSkipReason) {
	for index := range ranking {
		if ranking[index].ServiceID == id {
			if ranking[index].Skip == "" {
				ranking[index].Skip = reason
			}
			return
		}
	}
}

func defaultCandidates(endpoints []contract.Service, request ResolveRequest, subscriptionBaseURL string, runtimes ...contract.RuntimeProfile) []Resolved {
	var runtime contract.RuntimeProfile
	if len(runtimes) > 0 {
		runtime = runtimes[0]
	}
	return rankCandidates(endpoints, request, subscriptionBaseURL, runtime, nil)
}

// rankCandidates plans request on each service in order and marks the ranked
// services that cannot serve it.
func rankCandidates(endpoints []contract.Service, request ResolveRequest, subscriptionBaseURL string, runtime contract.RuntimeProfile, ranking []RankedService) []Resolved {
	result := make([]Resolved, 0, len(endpoints))
	added := make(map[contract.ServiceID]struct{}, len(endpoints))
	for _, candidate := range endpoints {
		if _, duplicate := added[candidate.ID]; duplicate {
			continue
		}
		resolved, skip := planService(candidate, request, subscriptionBaseURL, runtime)
		if skip != "" {
			MarkSkipped(ranking, candidate.ID, skip)
			continue
		}
		added[candidate.ID] = struct{}{}
		result = append(result, resolved)
	}
	return result
}

// planService plans request on the first capability mode of service that can
// serve it, or reports the furthest check every mode failed.
func planService(candidate contract.Service, request ResolveRequest, subscriptionBaseURL string, runtime contract.RuntimeProfile) (Resolved, contract.RoutingSkipReason) {
	// The service's own redirects pick the model it serves; every check below
	// applies to that model, and only the upstream request carries it.
	model := request.Model
	if !request.Protocol.IsModelDiscovery() {
		served, ok := candidate.UpstreamModelFor(request.Model)
		if !ok {
			return Resolved{}, contract.RoutingSkipModelNotListed
		}
		model = served
	}
	resolved, skip := planModel(candidate, request, model, candidate.ModelProtocol(model), runtime)
	if skip == "" {
		resolved.Endpoint, _ = candidate.EndpointView()
		resolved.BaseURL = baseURLForService(candidate, subscriptionBaseURL)
	}
	return resolved, skip
}

// planModel chooses a capability for an already resolved upstream model.
func planModel(candidate contract.Service, request ResolveRequest, model string, format contract.ProtocolID, runtime contract.RuntimeProfile) (Resolved, contract.RoutingSkipReason) {
	skip := contract.RoutingSkipProtocolUnsupported
	narrow := func(reason contract.RoutingSkipReason) {
		if reason == contract.RoutingSkipConversionUnavailable || skip == contract.RoutingSkipProtocolUnsupported {
			skip = reason
		}
	}
	for _, mode := range []contract.CapabilityMode{contract.CapabilityModeNative, contract.CapabilityModeDelegated} {
		if !supportsProtocol(candidate, request.Protocol, request.Streaming, mode) {
			if request.Streaming && supportsProtocol(candidate, request.Protocol, false, mode) {
				narrow(contract.RoutingSkipStreamingUnsupported)
			}
			continue
		}
		upstreamProtocol, planType := request.Protocol, contract.PlanType("")
		if format != "" && request.Protocol.IsModelFormat() {
			// The model's format decides how the provider is called; enabled
			// protocols only choose which clients may enter.
			if mode != contract.CapabilityModeNative {
				continue
			}
			upstreamProtocol = format
			if format != request.Protocol {
				if !supportsModelConversion(runtime, request.Protocol, format, request.Streaming) {
					narrow(contract.RoutingSkipConversionUnavailable)
					continue
				}
				planType = contract.PlanTypeRelayKit
			}
		}
		return Resolved{
			Service: candidate, Mode: mode,
			UpstreamModel: model, UpstreamProtocol: upstreamProtocol, PlanType: planType,
		}, ""
	}
	return Resolved{}, skip
}

func supportsModelConversion(runtime contract.RuntimeProfile, from, to contract.ProtocolID, streaming bool) bool {
	if !runtime.RelayKitAvailable {
		return false
	}
	for _, edge := range runtime.Edges {
		if edge.From == from && edge.To == to && (!streaming || edge.Streaming) {
			return true
		}
	}
	return false
}

func baseURLForService(service contract.Service, subscriptionBaseURL string) string {
	if service.Kind == contract.ServiceKindAntigravitySubscription {
		return accountauth.DefaultAntigravityAPIBaseURL
	}
	if service.Kind == contract.ServiceKindClaudeSubscription {
		return accountauth.DefaultClaudeAPIBaseURL
	}
	if service.Kind == contract.ServiceKindGrokSubscription {
		return accountauth.DefaultGrokAPIBaseURL
	}
	if service.Kind == contract.ServiceKindCopilotSubscription {
		return accountauth.DefaultCopilotAPIBaseURL
	}
	if service.Kind == contract.ServiceKindDroidSubscription {
		return accountauth.DefaultDroidAPIBaseURL
	}
	if service.Kind.IsSubscription() {
		return subscriptionBaseURL
	}
	if service.HTTP == nil {
		return ""
	}
	return service.HTTP.BaseURL
}

func supportsProtocol(
	endpoint contract.Service,
	protocol contract.ProtocolID,
	streaming bool,
	mode contract.CapabilityMode,
) bool {
	for _, capability := range endpoint.Capabilities {
		if capability.Protocol != protocol || capability.Mode != mode {
			continue
		}
		if streaming && !capability.Streaming {
			continue
		}
		return true
	}
	return false
}

// RateLimitedUntil returns when candidate's upstream cooldown ends, or the
// zero time when it may be attempted now.
func (resolver *StoreResolver) RateLimitedUntil(candidate Resolved) time.Time {
	if resolver == nil {
		return time.Time{}
	}
	return resolver.limits.until(candidate, resolver.now())
}

func (resolver *StoreResolver) now() time.Time {
	if resolver.clock != nil {
		return resolver.clock()
	}
	return time.Now()
}

var (
	_ Resolver                  = (*StoreResolver)(nil)
	_ CandidateResolver         = (*StoreResolver)(nil)
	_ RankingResolver           = (*StoreResolver)(nil)
	_ ResponsesWebSocketChecker = (*StoreResolver)(nil)
	_ RateLimitController       = (*StoreResolver)(nil)
	_ KeyPoolController         = (*StoreResolver)(nil)
)
