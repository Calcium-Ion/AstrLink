package scene

import (
	"cmp"
	"slices"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type step struct {
	act, tool string
	count     int
	rate      float64
	done      bool
	failed    bool
	completed bool
	replyAt   int64
}

type member struct {
	step
	id, client, model, lastKey string
	clones                     []lane
	queue                      []step
	entered, failed            bool
	shown, age, jump, slip     float64
	orb                        *orbState
}

type crew struct {
	members        []*member
	rate, entered  float64
	failovers      map[string]bool
	countedReplies map[string]int64
}

func (m *member) enqueue(r conversation) {
	key := r.act + ":" + r.tool
	if key != m.lastKey {
		m.lastKey = key
		i := len(m.queue) - 1
		last := &m.step
		if i >= 0 {
			last = &m.queue[i]
		}
		if !r.failed && last.act != "think" && last.act != "wait" && last.act != r.act {
			last.done = true
		}
		// An unseen think between two identical actions doesn't break a run.
		if i >= 0 && last.act == "think" && r.act != "think" {
			i--
		}
		prev := &m.step
		if i >= 0 {
			prev = &m.queue[i]
		}
		if prev.act == r.act {
			m.queue = m.queue[:i+1]
			prev.count++
			prev.tool = r.tool
			prev.failed = r.failed
		} else {
			m.queue = append(m.queue, step{act: r.act, tool: r.tool, count: 1, failed: r.failed})
			if len(m.queue) > 2 {
				m.queue = m.queue[1:]
			}
		}
	}
	// Keep the completion and failure state with its queued step even if a
	// subsequent retry clears member-level failure before the queue drains.
	last := &m.step
	if n := len(m.queue); n > 0 {
		last = &m.queue[n-1]
	}
	last.failed = r.failed
	switch r.act {
	case "wait":
		if r.failed || r.synthetic {
			last.completed = false
			last.replyAt = 0
		} else {
			last.completed = true
			last.replyAt = cmp.Or(r.completedAt, r.since)
		}
	case "write":
		if last == &m.step {
			last.rate = r.rate
		} else {
			last.rate = max(last.rate, r.rate)
		}
	}
}

func (e *PetEngine) syncCrew(a activity) {
	c := &e.crew
	c.rate = a.rate
	readings := make(map[string]conversation, len(a.members))
	for _, r := range a.members {
		readings[r.id] = r
	}
	kept := c.members[:0]
	for _, m := range c.members {
		if _, ok := readings[m.id]; ok {
			kept = append(kept, m)
			continue
		}
		delete(c.countedReplies, m.id)
		if m.orb != nil {
			e.puff(EffectParticle, m.orb.Point, 10, "muted", "", 60, 30, .5, 2, true)
		}
	}
	c.members = kept
	for _, r := range a.members {
		if len(c.members) == 6 {
			break
		}
		if !slices.ContainsFunc(c.members, func(m *member) bool { return m.id == r.id }) {
			c.members = append(c.members, &member{id: r.id, step: step{act: "wait", count: 1}, shown: 1})
		}
	}
	for _, m := range c.members {
		r := readings[m.id]
		m.client, m.model, m.failed = r.client, r.model, r.failed
		m.clones = r.clones[:min(2, len(r.clones))]
		m.enqueue(r)
	}
	seen := a.failovers
	if seen == nil {
		// Scripted samples have a short history and no prepared index.
		seen = make(map[string]bool)
		for _, r := range a.members {
			for _, key := range r.failovers {
				seen[key] = true
			}
		}
	}
	for _, r := range a.members {
		for _, key := range r.failovers {
			if c.failovers == nil || c.failovers[key] {
				continue
			}
			for _, m := range c.members {
				if m.id == r.id {
					if m.slip <= 0 {
						e.failover(m)
					}
					m.slip = 1.3
				}
			}
		}
	}
	c.failovers = seen
}

func (m *member) waving(window float64) bool {
	return m.entered && m.act == "wait" && m.step.completed && !m.failed && !m.step.failed && len(m.clones) == 0 && m.age < window
}

func (e *PetEngine) pace(dt float64) {
	for _, m := range e.crew.members {
		first := !m.entered
		if first {
			if e.t-e.crew.entered < 1-1e-9 {
				continue
			}
			e.crew.entered = e.t
			m.entered = true
		}
		m.age += dt
		m.slip = max(0, m.slip-dt)
		m.jump = max(0, m.jump-dt*1.6)
		still := m.slip == 0 && m.jump == 0
		if still {
			m.shown += dt
		}
		hold := 3.0
		if m.act == "wait" {
			hold = 1
		}
		if m.shown >= hold-1e-9 {
			if len(m.queue) > 0 && still {
				if m.done {
					m.jump = 1
				}
				m.step, m.queue = m.queue[0], m.queue[1:]
				m.age, m.shown = 0, 0
			} else if len(m.queue) == 0 && m.done && m.act != "wait" {
				m.done = false
				m.jump = 1
			}
		}
		if e.sample != nil && m.act != "wait" {
			// The repeating sample has no completion timestamps.
			delete(e.crew.countedReplies, m.id)
		}
		if m.act != "wait" || !m.step.completed || m.failed || m.step.failed || len(m.clones) != 0 {
			continue
		}
		// A completed conversation already present on entry is a baseline.
		// The wave window affects only how long the label stays visible.
		if at, ok := e.crew.countedReplies[m.id]; !ok || at != m.replyAt {
			e.crew.countedReplies[m.id] = m.replyAt
			if !first {
				e.reply(m)
			}
		}
	}
}

var priority = map[string]int{"write": 0, "bash": 1, "edit": 2, "read": 3, "search": 4, "think": 5, "wait": 6}

func (e *PetEngine) lead() *member {
	var best *member
	for _, m := range e.crew.members {
		if best == nil || priority[m.act] < priority[best.act] {
			best = m
		}
	}
	return best
}

func (e *PetEngine) chooseClient() {
	if !e.floating() {
		return
	}
	next := e.cfg.Pet.Character
	if kits[next] == nil {
		counts := map[prefs.PetCharacter]int{}
		var order []prefs.PetCharacter
		for _, m := range e.crew.members {
			id := prefs.PetCharacter(m.client)
			if id == "antigravity" {
				id = prefs.PetGeminiCLI
			}
			if kits[id] == nil {
				continue
			}
			if counts[id] == 0 {
				order = append(order, id)
			}
			counts[id]++
		}
		next = e.client
		for _, id := range order {
			if counts[id] > counts[next] {
				next = id
			}
		}
	}
	if next == e.client {
		return
	}
	e.puff(EffectBurst, Point{e.pos.X, e.top() + 80}, 30, "", string(next), 200, 120, .8, 4, false)
	e.client = next
	e.memo.Character = next
	e.memo.CharacterTouched = true
	e.dirty = true
	e.keepOn()
}
