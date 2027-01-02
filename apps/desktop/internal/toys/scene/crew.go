package scene

import (
	"slices"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// A step is only an animation. It may be merged or dropped without losing
// the outcome of a request.
type step struct {
	act, tool string
	count     int
	rate      float64
	done      bool
}

type member struct {
	step
	id, client, model, lastKey       string
	clones                           []lane
	queue                            []step
	status                           contract.RequestStatus
	entered, failed, waiting, notify bool
	shown, age, jump, slip           float64
	orb                              *orbState
}

type crew struct {
	members        []*member
	rate, entered  float64
	failovers      map[string]bool
	countedReplies map[string]int64
	waiting        int
	waveSession    string
	auto           prefs.PetCharacter
}

func (m *member) enqueue(r conversation) {
	key := r.act + ":" + r.tool
	// Don't hold a previous tool, failure or wait on screen over a new
	// request. Only pace the transitions between working poses and replies.
	if m.lastKey == "" || r.failed || m.failed || (m.waiting || m.act == "wait") && r.act != "wait" {
		m.step = step{act: r.act, tool: r.tool, count: 1, rate: r.rate}
		m.lastKey = key
		m.queue = nil
		m.shown, m.age, m.jump = 0, 0, 0
		return
	}
	if key != m.lastKey {
		m.lastKey = key
		i := len(m.queue) - 1
		last := &m.step
		if i >= 0 {
			last = &m.queue[i]
		}
		if last.act != "think" && last.act != "wait" && last.act != r.act {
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
		} else {
			m.queue = append(m.queue, step{act: r.act, tool: r.tool, count: 1})
			if len(m.queue) > 2 {
				m.queue = m.queue[1:]
			}
		}
	}
	if r.act == "write" {
		if n := len(m.queue); n > 0 {
			m.queue[n-1].rate = max(m.queue[n-1].rate, r.rate)
		} else {
			m.rate = r.rate
		}
	}
}

const maxOrbs = 6

// Only the animated cast is limited. Retain slots for returning members.
func (e *PetEngine) cast(readings []conversation) map[string]*member {
	readings = readings[:min(len(readings), maxOrbs)]
	visible := make(map[string]*member, maxOrbs)
	for _, r := range readings {
		visible[r.id] = nil
	}
	kept := e.crew.members[:0]
	for _, m := range e.crew.members {
		if _, ok := visible[m.id]; ok {
			visible[m.id] = m
			kept = append(kept, m)
		} else if m.orb != nil && e.cfg.Orb {
			e.puff(EffectParticle, m.orb.Point, 10, "muted", "", 60, 30, .5, 2, true)
		}
	}
	e.crew.members = kept
	for _, r := range readings {
		m := visible[r.id]
		if m == nil {
			m = &member{id: r.id}
			visible[r.id] = m
			e.crew.members = append(e.crew.members, m)
		}
		m.client, m.model = r.client, r.model
		m.clones = r.clones[:min(2, len(r.clones))]
		m.enqueue(r)
		m.failed, m.status, m.waiting = r.failed, r.status, r.waiting()
		if !m.waiting {
			m.notify = false
			if m.orb != nil {
				m.orb.hold = 0
			}
		}
	}
	return visible
}

// Count from the full snapshot, independent of the six visible orbs and
// animation queue. Return true only for a new answer still awaiting the user.
func (e *PetEngine) account(r conversation, next map[string]int64) bool {
	previous, known := e.crew.countedReplies[r.id]
	baseline := e.crew.countedReplies == nil
	if r.status == "" {
		// The looping demo has no timestamps. A new wait follows a working step.
		if !r.waiting() {
			return false
		}
		next[r.id] = 0
		if baseline || known {
			return false
		}
		e.countReply(0, r.client)
		return true
	}
	if !known && !e.activityAt.IsZero() {
		// Do not replay history when a session reappears after leaving the feed.
		previous = e.activityAt.UnixNano()
	}
	// Keep a zero watermark for a known pending request: its completion may
	// be committed after the poll that acquired the gateway timestamp.
	latest := previous
	for _, answer := range r.replies {
		at := answer.at
		if !baseline && at == r.completedAt && len(r.clones) > 0 {
			// Release the parent's answer once its last working child finishes.
			continue
		}
		if !baseline && at > previous {
			// A reply can arrive just before midnight and be polled just
			// after it. The cupboard is independent of the daily counters.
			e.creditTea(answer.tokens)
			e.countReply(at, r.client)
		}
		latest = max(latest, at)
	}
	next[r.id] = latest
	return !baseline && r.waiting() && r.completedAt > previous
}

func (e *PetEngine) syncCrew(a activity) {
	c := &e.crew
	c.rate, c.waiting = a.rate, 0
	c.auto = busiestClient(a.members, e.client)
	visible := e.cast(a.members)
	next := make(map[string]int64, len(a.members))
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
		m := visible[r.id]
		if r.waiting() {
			c.waiting++
		} else {
			if c.waveSession == r.id {
				c.waveSession, e.wave = "", 0
			}
			e.dropBubbles(func(b bubble) bool {
				return b.kind == SpeechReply && b.session == r.id
			})
		}
		if e.account(r, next) && !e.away() && !e.visibility().Hidden() && e.cfg.Pet.Reply {
			if m == nil {
				e.showReply(&member{id: r.id, client: r.client})
			} else {
				m.age = 0
				m.notify = true
			}
		}
		for _, key := range r.failovers {
			if c.failovers == nil || c.failovers[key] {
				continue
			}
			if m == nil {
				e.failover(&member{client: r.client, model: r.model})
				continue
			}
			if m.slip <= 0 {
				e.failover(m)
			}
			m.slip = 1.3
		}
	}
	c.countedReplies, c.failovers = next, seen
}

func (m *member) waving(window float64) bool {
	return m.entered && m.act == "wait" && m.waiting && m.age < window
}

func (e *PetEngine) pace(dt float64) {
	for _, m := range e.crew.members {
		if !m.entered {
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
		if m.notify && m.act == "wait" {
			m.notify = false
			e.showReply(m)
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

func petForClient(client string) prefs.PetCharacter {
	if client == "antigravity" {
		return prefs.PetGeminiCLI
	}
	return prefs.PetCharacter(client)
}

func busiestClient(readings []conversation, current prefs.PetCharacter) prefs.PetCharacter {
	working := slices.ContainsFunc(readings, func(r conversation) bool { return r.act != "wait" })
	counts := map[prefs.PetCharacter]int{}
	var order []prefs.PetCharacter
	for _, r := range readings {
		if working && r.act == "wait" {
			continue
		}
		id := petForClient(r.client)
		if kits[id] == nil {
			continue
		}
		if counts[id] == 0 {
			order = append(order, id)
		}
		counts[id]++
	}
	next := current
	for _, id := range order {
		if counts[id] > counts[next] {
			next = id
		}
	}
	return next
}

func (e *PetEngine) chooseClient() {
	if !e.floating() || e.menu != nil || e.drink != "" {
		return
	}
	next := e.cfg.Pet.Character
	if kits[next] == nil {
		next = e.crew.auto
	}
	if kits[next] == nil || next == e.client {
		return
	}
	e.puff(EffectBurst, Point{e.pos.X, e.top() + 80}, 30, "", string(next), 200, 120, .8, 4, false)
	e.client = next
	e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion })
	e.memo.Character = next
	e.memo.CharacterTouched = true
	e.markDirty()
	e.keepOn()
}
