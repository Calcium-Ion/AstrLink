// Package endpoint owns the boundary between protocol routing and configured
// upstream Endpoints. Persistent desktop composition uses StoreResolver;
// incomplete/headless composition retains a fail-closed fallback.
package endpoint

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

var (
	ErrNoEndpoint = errors.New("no endpoint provides the requested capability")
	// ErrNoHealthyEndpoint means every candidate is still cooling down after
	// its upstream reported a rate limit or explicit overload.
	ErrNoHealthyEndpoint = errors.New("every candidate is cooling down after an upstream rate limit or overload")
	ErrUnavailable       = errors.New("endpoint resolver is unavailable")
)

// CapabilityUnavailableError identifies the protocol, accepted Alpha modes,
// and streaming requirement that no enabled candidate can satisfy. It unwraps
// to ErrNoEndpoint for compatibility with the original resolver seam.
type CapabilityUnavailableError struct {
	Protocol  contract.ProtocolID
	Model     string
	Modes     []contract.CapabilityMode
	Streaming bool
}

func (err *CapabilityUnavailableError) Error() string {
	modes := make([]string, 0, len(err.Modes))
	for _, mode := range err.Modes {
		modes = append(modes, string(mode))
	}
	return fmt.Sprintf(
		"%s: protocol=%q model=%q modes=%q streaming=%t",
		ErrNoEndpoint,
		err.Protocol,
		err.Model,
		strings.Join(modes, ","),
		err.Streaming,
	)
}

func (err *CapabilityUnavailableError) Unwrap() error {
	return ErrNoEndpoint
}

// PinnedServiceError says why the API provider a request named cannot serve
// it. Name is empty when no provider has the ID.
type PinnedServiceError struct {
	Service contract.ServiceID
	Name    string
	Reason  contract.RoutingSkipReason
}

func (err *PinnedServiceError) Error() string {
	if err.Name == "" {
		return fmt.Sprintf("API provider %q does not exist", err.Service)
	}
	return fmt.Sprintf("API provider %q cannot serve the request: %s", err.Name, err.Reason)
}

// RateLimitedCandidatesError lists the cooldowns that left no candidate to
// attempt. It unwraps to ErrNoHealthyEndpoint.
type RateLimitedCandidatesError struct {
	Limits []RateLimitedCandidate
}

// RateLimitedCandidate is one route its upstream asked to wait for.
type RateLimitedCandidate struct {
	Service     contract.ServiceID
	ServiceName string
	Model       string
	Until       time.Time
}

func (err *RateLimitedCandidatesError) Error() string {
	return ErrNoHealthyEndpoint.Error()
}

func (err *RateLimitedCandidatesError) Unwrap() error {
	return ErrNoHealthyEndpoint
}

// RetryAt is when the earliest cooldown ends, or the zero time when none is known.
func (err *RateLimitedCandidatesError) RetryAt() time.Time {
	var earliest time.Time
	for _, limit := range err.Limits {
		if earliest.IsZero() || limit.Until.Before(earliest) {
			earliest = limit.Until
		}
	}
	return earliest
}

type ResolveRequest struct {
	// AllCandidates defers the failover limit until ingress applies session and transport constraints.
	AllCandidates bool
	Protocol      contract.ProtocolID
	Model         string
	Streaming     bool
	// Continuation keeps eligible targets available for exact affinity binding.
	// Ingress must bind the response ID before attempting any target.
	Continuation bool
	// Service limits routing to the one API provider the client named. No
	// other provider serves the request or takes over when it fails.
	Service contract.ServiceID
	// SessionID identifies the logical conversation for sticky multi-key
	// selection. Empty falls back to round-robin on sticky pools.
	SessionID string
	// PreferredKeyID asks a multi-key pool to try this key first when eligible
	// (for example, previous_response_id continuation affinity).
	PreferredKeyID string
}

type Resolved struct {
	FailurePolicy *contract.FailurePolicy
	Failover      *contract.FailoverPolicy
	Service       contract.Service
	Endpoint      contract.Endpoint // compatibility view for legacy callers
	BaseURL       string
	Mode          contract.CapabilityMode
	// PlanType is explicit for converted candidates. An empty value retains the
	// Mode-derived native/delegated behavior.
	PlanType contract.PlanType
	// UpstreamProtocol is the protocol the selected endpoint receives. Empty
	// retains the ingress protocol.
	UpstreamProtocol contract.ProtocolID
	// UpstreamModel is the model id sent upstream. Ingress rewrites the
	// request's model only when it differs from the client's; empty keeps the
	// routing model.
	UpstreamModel  string
	RequestedModel string
	// KeyID, KeyLabel, KeyHint, and KeyCredentialRef identify the chosen key
	// slot when the candidate comes from a multi-key HTTP service pool. All are
	// empty for single-key and subscription services.
	KeyID            string
	KeyLabel         string
	KeyHint          string
	KeyCredentialRef string
}

func (resolved Resolved) CanonicalService() contract.Service {
	if resolved.Service.ID != "" {
		return resolved.Service
	}
	if resolved.Endpoint.ID != "" {
		return contract.ServiceFromEndpoint(resolved.Endpoint)
	}
	return contract.Service{}
}

func (resolved Resolved) EffectiveBaseURL() string {
	if resolved.BaseURL != "" {
		return resolved.BaseURL
	}
	if resolved.Endpoint.BaseURL != "" {
		return resolved.Endpoint.BaseURL
	}
	service := resolved.CanonicalService()
	if service.HTTP != nil {
		return service.HTTP.BaseURL
	}
	return ""
}

func (resolved Resolved) AuthorizationEndpoint() (contract.Endpoint, error) {
	service := resolved.CanonicalService()
	if service.ID == "" {
		return contract.Endpoint{}, fmt.Errorf("resolved service is empty")
	}
	if service.Kind.IsHTTP() {
		endpointView, err := service.EndpointView()
		if err != nil {
			return contract.Endpoint{}, err
		}
		if resolved.KeyCredentialRef != "" {
			endpointView.CredentialRef = resolved.KeyCredentialRef
			if err := endpointView.Validate(); err != nil {
				return contract.Endpoint{}, err
			}
		}
		return endpointView, nil
	}
	if service.Subscription == nil {
		return contract.Endpoint{}, fmt.Errorf("subscription service %q has no connection", service.ID)
	}
	return contract.Endpoint{
		ID: service.ID, Name: service.Name, Kind: service.Kind, BaseURL: resolved.BaseURL,
		Auth:          contract.EndpointAuth{Scheme: contract.AuthSchemeBearer},
		CredentialRef: service.Subscription.CredentialRef, Enabled: service.Enabled,
		Capabilities: append([]contract.Capability(nil), service.Capabilities...),
	}, nil
}

type Resolver interface {
	Resolve(context.Context, ResolveRequest) (Resolved, error)
}

// CandidateResolver exposes the complete deterministic fallback sequence.
// Resolver remains the compatibility seam for single-attempt callers.
type CandidateResolver interface {
	ResolveCandidates(context.Context, ResolveRequest) ([]Resolved, error)
}

// ServiceResolver looks up one schedulable service by ID for gateway-owned
// requests outside protocol routing, such as built-in tool Images API calls
// and Codex's own tool requests for a turn a subscription served. A disabled,
// disconnected or risk-paused service is not found. It never selects a
// different provider.
type ServiceResolver interface {
	ResolveService(context.Context, contract.ServiceID) (Resolved, error)
}

// RankedService is one configured provider in routing priority order. Skip is
// empty when the provider was eligible for the request.
type RankedService struct {
	ServiceID contract.ServiceID
	Skip      contract.RoutingSkipReason
}

// RankingResolver also reports every configured provider in priority order and
// why routing excluded it, so request records can explain the choice. The
// ranking accompanies resolution errors too.
type RankingResolver interface {
	ResolveRankedCandidates(context.Context, ResolveRequest) ([]Resolved, []RankedService, error)
}

// ResponsesWebSocketChecker reports whether at least one schedulable provider
// visible to the request can serve native Responses WebSocket. Implementations
// must stay read-only and never advance key rotation or dial upstream.
type ResponsesWebSocketChecker interface {
	HasResponsesWebSocketCandidate(ctx context.Context, pinned contract.ServiceID) (bool, error)
}

// UnavailableResolver is the fail-closed fallback for composition without a
// persistent Endpoint reader.
type UnavailableResolver struct{}

func (UnavailableResolver) Resolve(context.Context, ResolveRequest) (Resolved, error) {
	return Resolved{}, ErrUnavailable
}

// RateLimitController applies cooldowns for upstream rate limits and explicit
// overloads. RateLimitedUntil is checked immediately before each attempt,
// when the candidate carries its final upstream protocol and model.
type RateLimitController interface {
	RecordRateLimit(Resolved, time.Duration)
	RateLimitedUntil(Resolved) time.Time
}

// KeyPoolController exposes live per-key pool controls for multi-key HTTP
// services: releasing cooldowns/suspensions, reading active cooldown deadlines,
// marking immediate in-memory suspensions, and recording sticky session hits.
type KeyPoolController interface {
	ReleaseKeyRateLimits(contract.ServiceID, string)
	ServiceKeyCooldowns(contract.ServiceID) map[string]time.Time
	MarkKeySuspended(contract.ServiceID, string, ...time.Time)
	ClearStaleKeySuspension(contract.ServiceID, string, time.Time)
	RecordKeySuccess(contract.ServiceID, string, string)
}
