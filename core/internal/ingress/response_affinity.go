package ingress

import (
	"context"
	"fmt"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"sync"
	"time"
)

type affinityEntry struct {
	binding storage.ResponseAffinity
	at      time.Time
}
type affinityKey struct {
	principal  string
	responseID string
}
type responseAffinities struct {
	mu      sync.Mutex
	entries map[affinityKey]affinityEntry
}

func (handler *Handler) rememberResponseAffinity(ctx context.Context, session *recordSession, candidate endpoint.Resolved, plan contract.ExecutionPlan) {
	if session == nil || session.classified.Protocol != contract.ProtocolOpenAIResponses {
		return
	}
	session.captureOutputID()
	if session.outputResponseID == "" {
		return
	}
	principal, _ := AccessTokenIDFromContext(ctx)
	model := candidate.UpstreamModel
	if model == "" {
		model = session.classified.routingModel()
	}
	binding := storage.ResponseAffinity{
		ServiceID:        candidate.CanonicalService().ID,
		KeyID:            candidate.KeyID,
		UpstreamModel:    model,
		UpstreamProtocol: plan.UpstreamProtocol,
		PlanType:         plan.Type,
	}
	key := affinityKey{string(principal), session.outputResponseID}
	handler.affinities.mu.Lock()
	if handler.affinities.entries == nil {
		handler.affinities.entries = make(map[affinityKey]affinityEntry)
	}
	for len(handler.affinities.entries) >= 10000 {
		var oldest affinityKey
		var at time.Time
		for key, entry := range handler.affinities.entries {
			if at.IsZero() || entry.at.Before(at) {
				oldest, at = key, entry.at
			}
		}
		delete(handler.affinities.entries, oldest)
	}
	handler.affinities.entries[key] = affinityEntry{binding: binding, at: time.Now()}
	handler.affinities.mu.Unlock()
	if store, ok := handler.requestRecords.(storage.ResponseAffinityStore); ok {
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
		defer cancel()
		if err := store.PutResponseAffinity(persistCtx, key.principal, key.responseID, binding); err != nil {
			handler.recordLogger("response affinity persistence failed: %v", err)
		}
	}
}

func (handler *Handler) lookupResponseAffinity(ctx context.Context, request Request) (storage.ResponseAffinity, bool, error) {
	if request.PreviousResponseID == "" || (request.Protocol != contract.ProtocolOpenAIResponses && request.Protocol != contract.ProtocolOpenAIResponsesCompact) {
		return storage.ResponseAffinity{}, false, nil
	}
	principal, _ := AccessTokenIDFromContext(ctx)
	key := affinityKey{string(principal), request.PreviousResponseID}
	handler.affinities.mu.Lock()
	entry, found := handler.affinities.entries[key]
	if found && time.Since(entry.at) >= 24*time.Hour {
		delete(handler.affinities.entries, key)
		found = false
	}
	handler.affinities.mu.Unlock()
	binding := entry.binding
	if !found {
		if store, ok := handler.requestRecords.(storage.ResponseAffinityStore); ok {
			lookupCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()
			var err error
			binding, found, err = store.GetResponseAffinity(lookupCtx, key.principal, key.responseID)
			if err != nil {
				return storage.ResponseAffinity{}, false, fmt.Errorf("response affinity could not be loaded")
			}
		}
	}
	return binding, found, nil
}

func (handler *Handler) bindResponseAffinity(ctx context.Context, request Request, candidates []endpoint.Resolved) ([]endpoint.Resolved, error) {
	if request.PreviousResponseID == "" || (request.Protocol != contract.ProtocolOpenAIResponses && request.Protocol != contract.ProtocolOpenAIResponsesCompact) {
		return candidates, nil
	}
	binding, found, err := handler.lookupResponseAffinity(ctx, request)
	if err != nil {
		return nil, err
	}
	var matched []endpoint.Resolved
	if found {
		for _, candidate := range candidates {
			model := candidate.UpstreamModel
			if model == "" {
				model = request.routingModel()
			}
			protocol := candidate.UpstreamProtocol
			if protocol == "" {
				protocol = request.Protocol
			}
			planType := candidate.PlanType
			if planType == "" {
				planType = contract.PlanTypeNative
				if candidate.Mode == contract.CapabilityModeDelegated {
					planType = contract.PlanTypeDelegated
				}
			}
			compatibleProtocol := protocol == binding.UpstreamProtocol || (protocol == contract.ProtocolOpenAIResponsesCompact && binding.UpstreamProtocol == contract.ProtocolOpenAIResponses)
			if candidate.CanonicalService().ID == binding.ServiceID && model == binding.UpstreamModel && compatibleProtocol && planType == binding.PlanType {
				matched = append(matched, candidate)
			}
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("the previous response belongs to an unavailable or unknown API provider; use its original API provider or start a new conversation")
	}
	// Prefer the exact key that produced previous_response_id when present.
	if binding.KeyID != "" {
		for index, candidate := range matched {
			if candidate.KeyID == binding.KeyID {
				if index > 0 {
					copy(matched[1:index+1], matched[:index])
					matched[0] = candidate
				}
				break
			}
		}
	}
	// If multiple candidates belong to the same pooled service, keep sibling
	// keys only if the original key was unavailable or fails; cross-provider
	// failover remains disabled.
	for index := range matched {
		policy := contract.DefaultFailoverPolicy()
		if matched[index].Failover != nil {
			policy = *matched[index].Failover
		}
		policy.Enabled = false
		matched[index].Failover = &policy
	}
	recordSessionFromContext(ctx).noteRoutingPin(contract.RoutingSelectionResponseAffinity, matched[0].CanonicalService().ID)
	if matched[0].KeyID == "" {
		return matched[:1], nil
	}
	return matched, nil
}
