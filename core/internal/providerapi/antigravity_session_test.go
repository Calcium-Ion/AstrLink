package providerapi

import (
	"container/list"
	"strconv"
	"testing"
)

func TestAgentSessionCache(t *testing.T) {
	cache := agentSessionCache{sessions: make(map[agentSessionKey]*list.Element)}
	a := agentSessionKey{"account", "active"}
	b := agentSessionKey{"account", "oldest"}
	initial := cache.next(a, 100)
	oldest := cache.next(b, 100)
	for i := 2; i < maxAgentSessions; i++ {
		cache.next(agentSessionKey{"account", strconv.Itoa(i)}, 100)
	}

	// Concurrent sends of the same history all fall in the same clock tick.
	const sends = 32
	done := make(chan agentSession, sends)
	for range sends {
		go func() { done <- cache.next(a, 100) }()
	}
	stamps := map[int64]bool{}
	for range sends {
		got := <-done
		if got.cascade != initial.cascade || got.trajectory != initial.trajectory ||
			got.millis <= initial.millis || got.millis > initial.millis+sends || stamps[got.millis] {
			t.Fatalf("unexpected concurrent session snapshot: %+v", got)
		}
		stamps[got.millis] = true
	}
	cache.next(agentSessionKey{"account", "new"}, 100)
	if len(cache.sessions) != maxAgentSessions || cache.sessions[b] != nil || cache.sessions[a] == nil {
		t.Fatal("cache did not evict the least recently used session")
	}
	if again := cache.next(b, 100); again.cascade == oldest.cascade || again.trajectory == oldest.trajectory {
		t.Fatal("evicted session reused its old IDs")
	}
}
