package endpoint

import (
	"container/list"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	maxStickyKeyBindings  = 4096
	keyReleaseStampWindow = 10 * time.Minute
)

type stickyKeyBinding struct {
	serviceID contract.ServiceID
	sessionID string
}

type stickyEntry struct {
	binding stickyKeyBinding
	keyID   string
}

type suspendedServiceKey struct {
	serviceID contract.ServiceID
	keyID     string
}

// keyPoolState tracks runtime selection state for multi-key HTTP providers:
// per-service round-robin counters, a bounded concurrency-safe LRU map for
// sticky session bindings, and immediate in-memory suspension marks.
type keyPoolState struct {
	mu                sync.Mutex
	rr                map[contract.ServiceID]uint64
	stickyIndex       map[stickyKeyBinding]*list.Element
	stickyOrder       *list.List
	suspended         map[suspendedServiceKey]time.Time
	releasedAt        map[suspendedServiceKey]time.Time
	serviceReleasedAt map[contract.ServiceID]time.Time
	stickyCap         int // defaults to maxStickyKeyBindings when 0
}

func (state *keyPoolState) capacity() int {
	if state.stickyCap > 0 {
		return state.stickyCap
	}
	return maxStickyKeyBindings
}

func (state *keyPoolState) pruneReleaseStampsLocked(now time.Time) {
	cutoff := now.Add(-keyReleaseStampWindow)
	for entry, at := range state.releasedAt {
		if at.Before(cutoff) {
			delete(state.releasedAt, entry)
		}
	}
	for id, at := range state.serviceReleasedAt {
		if at.Before(cutoff) {
			delete(state.serviceReleasedAt, id)
		}
	}
}

func (state *keyPoolState) markSuspended(serviceID contract.ServiceID, keyID string, attemptStartedAt, now time.Time) {
	if state == nil || serviceID == "" || keyID == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	key := suspendedServiceKey{serviceID: serviceID, keyID: keyID}
	if !attemptStartedAt.IsZero() {
		if at, ok := state.releasedAt[key]; ok && at.After(attemptStartedAt) {
			return
		}
		if at, ok := state.serviceReleasedAt[serviceID]; ok && at.After(attemptStartedAt) {
			return
		}
	}
	if state.suspended == nil {
		state.suspended = make(map[suspendedServiceKey]time.Time)
	}
	stamp := attemptStartedAt
	if stamp.IsZero() {
		stamp = now
	}
	if existing, ok := state.suspended[key]; !ok || stamp.After(existing) {
		state.suspended[key] = stamp
	}
}

func (state *keyPoolState) clearStaleSuspended(serviceID contract.ServiceID, keyID string, attemptStartedAt time.Time) {
	if state == nil || serviceID == "" || keyID == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	key := suspendedServiceKey{serviceID: serviceID, keyID: keyID}
	existing, ok := state.suspended[key]
	if !ok {
		return
	}
	if attemptStartedAt.IsZero() || !existing.After(attemptStartedAt) {
		delete(state.suspended, key)
	}
}

func (state *keyPoolState) isSuspended(serviceID contract.ServiceID, keyID string) bool {
	if state == nil || serviceID == "" || keyID == "" {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	_, ok := state.suspended[suspendedServiceKey{serviceID: serviceID, keyID: keyID}]
	return ok
}

func (state *keyPoolState) clearSuspended(serviceID contract.ServiceID, keyID string, now time.Time) {
	if state == nil || serviceID == "" || keyID == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	key := suspendedServiceKey{serviceID: serviceID, keyID: keyID}
	delete(state.suspended, key)
	if state.releasedAt == nil {
		state.releasedAt = make(map[suspendedServiceKey]time.Time)
	}
	state.pruneReleaseStampsLocked(now)
	state.releasedAt[key] = now
}

func (state *keyPoolState) clearService(serviceID contract.ServiceID, now time.Time) {
	if state == nil || serviceID == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	for entry := range state.suspended {
		if entry.serviceID == serviceID {
			delete(state.suspended, entry)
		}
	}
	delete(state.rr, serviceID)
	for binding, element := range state.stickyIndex {
		if binding.serviceID == serviceID {
			if state.stickyOrder != nil {
				state.stickyOrder.Remove(element)
			}
			delete(state.stickyIndex, binding)
		}
	}
	if state.serviceReleasedAt == nil {
		state.serviceReleasedAt = make(map[contract.ServiceID]time.Time)
	}
	state.pruneReleaseStampsLocked(now)
	state.serviceReleasedAt[serviceID] = now
}

func (state *keyPoolState) recordSuccess(serviceID contract.ServiceID, sessionID, keyID string) {
	if state == nil || serviceID == "" || sessionID == "" || keyID == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.stickyIndex == nil {
		state.stickyIndex = make(map[stickyKeyBinding]*list.Element)
		state.stickyOrder = list.New()
	}
	binding := stickyKeyBinding{serviceID: serviceID, sessionID: sessionID}
	if element, exists := state.stickyIndex[binding]; exists {
		element.Value.(*stickyEntry).keyID = keyID
		state.stickyOrder.MoveToFront(element)
		return
	}
	element := state.stickyOrder.PushFront(&stickyEntry{binding: binding, keyID: keyID})
	state.stickyIndex[binding] = element
	for state.stickyOrder.Len() > state.capacity() {
		oldest := state.stickyOrder.Back()
		if oldest == nil {
			break
		}
		state.stickyOrder.Remove(oldest)
		delete(state.stickyIndex, oldest.Value.(*stickyEntry).binding)
	}
}

func (state *keyPoolState) stickyKeyLocked(serviceID contract.ServiceID, sessionID string) (string, bool) {
	if sessionID == "" || state.stickyIndex == nil {
		return "", false
	}
	element, ok := state.stickyIndex[stickyKeyBinding{serviceID: serviceID, sessionID: sessionID}]
	if !ok {
		return "", false
	}
	state.stickyOrder.MoveToFront(element)
	return element.Value.(*stickyEntry).keyID, true
}

func (state *keyPoolState) nextRoundRobinIndexLocked(serviceID contract.ServiceID, count int) int {
	if count <= 1 {
		return 0
	}
	if state.rr == nil {
		state.rr = make(map[contract.ServiceID]uint64)
	}
	index := int(state.rr[serviceID] % uint64(count))
	state.rr[serviceID]++
	return index
}

// orderKeys orders the eligible, non-cooled keys of a multi-key pool according
// to strategy, session affinity, and preferredKeyID.
func (state *keyPoolState) orderKeys(
	serviceID contract.ServiceID,
	strategy contract.KeyRotationStrategy,
	sessionID string,
	preferredKeyID string,
	keys []contract.ServiceKey,
	advanceRR bool,
) []contract.ServiceKey {
	if len(keys) <= 1 {
		return slices.Clone(keys)
	}
	ordered := slices.Clone(keys)
	switch strategy.Effective() {
	case contract.KeyStrategyRoundRobin:
		if advanceRR {
			state.mu.Lock()
			start := state.nextRoundRobinIndexLocked(serviceID, len(ordered))
			state.mu.Unlock()
			ordered = rotateServiceKeys(ordered, start)
		}
	case contract.KeyStrategySticky:
		state.mu.Lock()
		boundID, hasBound := state.stickyKeyLocked(serviceID, sessionID)
		boundIndex := -1
		if hasBound {
			for index, key := range ordered {
				if key.ID == boundID {
					boundIndex = index
					break
				}
			}
		}
		if boundIndex >= 0 {
			state.mu.Unlock()
			ordered = promoteServiceKey(ordered, boundIndex)
		} else {
			start := 0
			if advanceRR {
				start = state.nextRoundRobinIndexLocked(serviceID, len(ordered))
			}
			state.mu.Unlock()
			ordered = rotateServiceKeys(ordered, start)
		}
	default:
		// KeyStrategyPriority preserves configured order.
	}
	if preferredKeyID != "" {
		for index, key := range ordered {
			if key.ID == preferredKeyID {
				ordered = promoteServiceKey(ordered, index)
				break
			}
		}
	}
	return ordered
}

func rotateServiceKeys(keys []contract.ServiceKey, start int) []contract.ServiceKey {
	if len(keys) <= 1 || start <= 0 || start >= len(keys) {
		return keys
	}
	rotated := make([]contract.ServiceKey, 0, len(keys))
	rotated = append(rotated, keys[start:]...)
	rotated = append(rotated, keys[:start]...)
	return rotated
}

func promoteServiceKey(keys []contract.ServiceKey, index int) []contract.ServiceKey {
	if index <= 0 || index >= len(keys) {
		return keys
	}
	promoted := make([]contract.ServiceKey, 0, len(keys))
	promoted = append(promoted, keys[index])
	promoted = append(promoted, keys[:index]...)
	promoted = append(promoted, keys[index+1:]...)
	return promoted
}
