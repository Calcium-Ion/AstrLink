package endpoint

import (
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

// rateLimits holds cooldowns for upstream rate limits and explicit overloads.
// Each covers only the exact service, upstream protocol, model, and plan that
// was refused; unrelated routes on the same provider remain available.
type rateLimits struct {
	mu        sync.Mutex
	deadlines map[string]time.Time
}

// until returns when candidate's cooldown ends, or the zero time when it may
// be attempted now.
func (limits *rateLimits) until(candidate Resolved, now time.Time) time.Time {
	if limits == nil {
		return time.Time{}
	}
	limits.mu.Lock()
	defer limits.mu.Unlock()
	deadline := limits.deadlines[rateLimitKey(candidate)]
	if !now.Before(deadline) {
		return time.Time{}
	}
	return deadline
}

func (limits *rateLimits) limit(candidate Resolved, duration time.Duration, now time.Time) {
	if limits == nil || duration <= 0 {
		return
	}
	limits.mu.Lock()
	defer limits.mu.Unlock()
	if limits.deadlines == nil {
		limits.deadlines = make(map[string]time.Time)
	}
	for key, deadline := range limits.deadlines {
		if !now.Before(deadline) {
			delete(limits.deadlines, key)
		}
	}
	key := rateLimitKey(candidate)
	if deadline := now.Add(duration); deadline.After(limits.deadlines[key]) {
		limits.deadlines[key] = deadline
	}
}

func (limits *rateLimits) release(serviceID contract.ServiceID) {
	if limits == nil {
		return
	}
	limits.mu.Lock()
	defer limits.mu.Unlock()
	prefix := string(serviceID) + "\x00"
	for key := range limits.deadlines {
		if strings.HasPrefix(key, prefix) {
			delete(limits.deadlines, key)
		}
	}
}

func (limits *rateLimits) releaseKey(serviceID contract.ServiceID, keyID string) {
	if limits == nil || serviceID == "" || keyID == "" {
		return
	}
	limits.mu.Lock()
	defer limits.mu.Unlock()
	prefix := string(serviceID) + "\x00" + keyID + "\x00"
	for key := range limits.deadlines {
		if strings.HasPrefix(key, prefix) {
			delete(limits.deadlines, key)
		}
	}
}

func (limits *rateLimits) serviceKeyCooldowns(serviceID contract.ServiceID, now time.Time) map[string]time.Time {
	if limits == nil || serviceID == "" {
		return nil
	}
	limits.mu.Lock()
	defer limits.mu.Unlock()
	prefix := string(serviceID) + "\x00"
	var result map[string]time.Time
	for key, deadline := range limits.deadlines {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if !now.Before(deadline) {
			delete(limits.deadlines, key)
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		keyID, _, ok := strings.Cut(rest, "\x00")
		if !ok || keyID == "" {
			continue
		}
		if result == nil {
			result = make(map[string]time.Time)
		}
		if deadline.After(result[keyID]) {
			result[keyID] = deadline
		}
	}
	return result
}

func rateLimitKey(candidate Resolved) string {
	model := candidate.UpstreamModel
	if model == "" {
		model = candidate.RequestedModel
	}
	plan := candidate.PlanType
	if plan == "" {
		plan = contract.PlanTypeNative
		if candidate.Mode == contract.CapabilityModeDelegated {
			plan = contract.PlanTypeDelegated
		}
	}
	return string(candidate.CanonicalService().ID) + "\x00" + candidate.KeyID + "\x00" + string(candidate.UpstreamProtocol) + "\x00" + model + "\x00" + string(plan)
}

// ReleaseRateLimits drops all route cooldowns and in-memory key pool state
// (suspensions, round-robin counter, sticky bindings) for a service after an
// operator restores its scheduling or deletes it.
func (resolver *StoreResolver) ReleaseRateLimits(serviceID contract.ServiceID) {
	if resolver != nil {
		resolver.limits.release(serviceID)
		resolver.keyPool.clearService(serviceID, resolver.now())
	}
}

// ReleaseKeyRateLimits drops all route cooldowns and any in-memory suspension
// mark for one key inside a multi-key HTTP service.
func (resolver *StoreResolver) ReleaseKeyRateLimits(serviceID contract.ServiceID, keyID string) {
	if resolver != nil {
		resolver.limits.releaseKey(serviceID, keyID)
		resolver.keyPool.clearSuspended(serviceID, keyID, resolver.now())
	}
}

// ServiceKeyCooldowns returns active cooldown deadlines keyed by key ID for
// one multi-key service.
func (resolver *StoreResolver) ServiceKeyCooldowns(serviceID contract.ServiceID) map[string]time.Time {
	if resolver == nil {
		return nil
	}
	return resolver.limits.serviceKeyCooldowns(serviceID, resolver.now())
}

// MarkKeySuspended immediately marks one pooled key unavailable in memory so
// concurrent requests skip it before persisted risk becomes visible. An
// optional attemptStartedAt prevents stale observations from re-suspending a
// key that was already rotated or cleared.
func (resolver *StoreResolver) MarkKeySuspended(serviceID contract.ServiceID, keyID string, attemptStartedAt ...time.Time) {
	if resolver != nil {
		var startedAt time.Time
		if len(attemptStartedAt) > 0 {
			startedAt = attemptStartedAt[0]
		}
		resolver.keyPool.markSuspended(serviceID, keyID, startedAt, resolver.now())
	}
}

// ClearStaleKeySuspension removes an optimistic in-memory suspension mark if
// its timestamp is no newer than attemptStartedAt (e.g. when async persistence
// rejected the observation as stale).
func (resolver *StoreResolver) ClearStaleKeySuspension(serviceID contract.ServiceID, keyID string, attemptStartedAt time.Time) {
	if resolver != nil {
		resolver.keyPool.clearStaleSuspended(serviceID, keyID, attemptStartedAt)
	}
}

// RecordKeySuccess binds (serviceID, sessionID) -> keyID in the sticky LRU.
func (resolver *StoreResolver) RecordKeySuccess(serviceID contract.ServiceID, sessionID, keyID string) {
	if resolver != nil {
		resolver.keyPool.recordSuccess(serviceID, sessionID, keyID)
	}
}

func (resolver *StoreResolver) RecordRateLimit(candidate Resolved, duration time.Duration) {
	if resolver != nil {
		resolver.limits.limit(candidate, duration, resolver.now())
	}
}
