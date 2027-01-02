package scene

import (
	"encoding/json"
	"hash/fnv"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

var _ Engine = (*PetEngine)(nil)

// Option configures an engine before the first host update.
type Option func(*PetEngine)

// WithSeed replaces the default TypeScript seed of 5.
func WithSeed(seed uint32) Option { return func(e *PetEngine) { e.rand = seededRandom(seed) } }

// WithLocation sets the local clock used by greetings and daily counts.
func WithLocation(location *time.Location) Option {
	return func(e *PetEngine) {
		if location != nil {
			e.location = location
		}
	}
}

// Mulberry32, including JS Math.imul's 32-bit overflow.
func seededRandom(a uint32) func() float64 {
	return func() float64 {
		a += 0x6d2b79f5
		t := (a ^ (a >> 15)) * (1 | a)
		t = (t + (t^(t>>7))*(61|t)) ^ t
		return float64(t^(t>>14)) / 4294967296
	}
}

type motion struct{ swing, fx, wave float64 }

func (e *PetEngine) motion() motion {
	switch e.cfg.Level {
	case prefs.ToyCalm:
		return motion{0, 0, 3}
	case prefs.ToyLively:
		return motion{1.5, 1.8, 9}
	default:
		return motion{1, 1, 7}
	}
}

// PetEngine owns a single panel’s simulation and ordered input stream.
type PetEngine struct {
	cfg                 Prefs
	generation          uint64
	location            *time.Location
	wall                time.Time
	rand                func() float64
	t                   float64
	actions             []Action
	key                 uint64
	memo                Memo
	dirty               bool
	snapshotPending     bool
	savedAt             float64
	client              prefs.PetCharacter
	crew                crew
	sprites             SpriteCache
	clipName            string
	clipKit             prefs.PetCharacter
	clipStart           float64
	transition          bool
	sample              *sample
	today               *Today
	activityAt, lastEnd time.Time
	receivedAt          time.Time
	running             bool

	geometry                                                 Geometry
	placed                                                   bool
	pos, velocity                                            Point
	flying                                                   bool
	pointer, press                                           *Point
	pressAt, lastPointer                                     time.Time
	grab                                                     *grab
	movedAt                                                  float64
	turns, pokes                                             []float64
	direction                                                float64
	patCounted, hopBig                                       bool
	pat, bang, pout, dizzy, wave, stretch, sweat, hop, blush float64
	blinkAt, blink, whimAt, whim, heartAt                    float64
	whimFace                                                 string
	hearts                                                   []heart
	particles                                                []particle
	hoverID                                                  string
	hoverAt                                                  float64

	sleeping    bool
	idle        Idle
	idleAt      float64
	awaySince   time.Time
	awayReplies int
	awayToday   *Today

	bubbles                                        []bubble
	bubbleAge                                      float64
	bubbleHover                                    bool
	menu                                           *Point
	menuPage, trial, drink                         MenuID
	teaGroup, selectedDrink, teaTarget, trackPiece MenuID
	teaBought                                      bool
	teaStock                                       *TeaStock
	sipTime                                        float64
	teaGains                                       map[prefs.PetCharacter]TeaGain
	layout                                         Layout
	bubbleBounds, menuBounds                       Rect
}

// NewEngine starts with default preferences until the host supplies a snapshot.
func NewEngine(opts ...Option) *PetEngine {
	e := &PetEngine{
		cfg:      Prefs{DesktopToysPreferences: prefs.DefaultDesktopToys(), Locale: prefs.LocaleEn},
		location: time.Local, rand: seededRandom(5),
		client: prefs.PetDeepseekHarness, crew: crew{entered: -1},
		teaGains: make(map[prefs.PetCharacter]TeaGain),
		geometry: Geometry{W: 1024, H: 768, Top: 24, Floor: 766, DPR: 1, Scale: 1},
		blinkAt:  2.5, whimAt: 9,
	}
	for _, opt := range opts {
		opt(e)
	}
	e.place()
	return e
}

// Memo returns a detached snapshot for shutdown, including unsaved changes.
func (e *PetEngine) Memo() Memo {
	m := e.memo
	m.Character = e.client
	m.Milestones = slices.Clone(m.Milestones)
	return m
}

func (e *PetEngine) markDirty() {
	e.dirty = true
	e.snapshotPending = true
}

// TakeMemoSnapshot hands the overlay an immutable shutdown snapshot only
// when progress changes. Publishing it is independent of the disk debounce.
func (e *PetEngine) TakeMemoSnapshot() *Memo {
	if !e.snapshotPending {
		return nil
	}
	e.snapshotPending = false
	m := e.Memo()
	return &m
}

// MaxMemoCount bounds each daily counter in memory and on disk.
const MaxMemoCount = 1_000_000_000

func incCount(n *int) {
	if *n < MaxMemoCount {
		*n++
	}
}

// ResetDay clears daily usage without losing companionship or placement.
func ResetDay(m Memo, day string) Memo {
	if m.Date != day {
		m.Date = day
		m.Replies, m.Pats = 0, 0
		m.Companionship.Shelf.FedToday = 0
		m.Milestones = nil
		m.LastMilestone, m.LastMilestoneAt = 0, 0
	}
	return m
}

// ActivityStale is the lifetime of the last good snapshot while the gateway
// is unavailable. Measure elapsed time on the host, including suspension.
const ActivityStale = time.Minute

func (e *PetEngine) clock(at time.Time) {
	if at.IsZero() {
		return
	}
	e.wall = at.In(e.location)
	if e.memo.HiddenUntil != 0 && e.memo.HiddenUntil <= e.wall.UnixMilli() {
		e.setHiddenUntil(0)
	}
	if !e.receivedAt.IsZero() && e.wall.Sub(e.receivedAt) >= ActivityStale {
		// Keep the last gateway timestamp so a cached or delayed reading
		// cannot bring expired work back.
		e.resetActivity()
	}
	day := e.wall.Format(time.DateOnly)
	if e.memo.Date == "" {
		e.memo.Date = day
		e.snapshotPending = true
		return
	}
	if e.memo.Date != day {
		e.memo = ResetDay(e.memo, day)
		clear(e.teaGains)
		e.teaGroup, e.selectedDrink, e.teaTarget, e.trackPiece = "", "", "", ""
		e.today, e.awayToday = nil, nil
		e.dropDayBubbles()
		e.markDirty()
	}
}

func (e *PetEngine) resetActivity() {
	if e.crew.waveSession != "" {
		e.wave = 0
	}
	e.crew = crew{entered: -1}
	e.receivedAt, e.lastEnd = time.Time{}, time.Time{}
	e.running = false
	e.hoverID = ""
	e.sweat = 0
	e.dropBubbles(func(b bubble) bool {
		return b.kind == SpeechReply || b.kind == SpeechFailover || b.kind == SpeechBack
	})
}

func (e *PetEngine) Apply(in Input) {
	if in.Generation != 0 {
		if e.generation != 0 && e.generation != in.Generation {
			return
		}
		e.generation = in.Generation
	}
	if in.Memo != nil {
		prevDate := e.memo.Date
		e.memo = *in.Memo
		e.snapshotPending = true
		clear(e.teaGains)
		e.teaGroup, e.selectedDrink, e.teaTarget, e.trackPiece = "", "", "", ""
		e.memo.Milestones = slices.Clone(in.Memo.Milestones)
		if prevDate != "" && e.memo.Date != "" && e.memo.Date != prevDate {
			e.today, e.awayToday = nil, nil
			e.dropDayBubbles()
		}
		if kits[e.memo.Character] != nil {
			e.client = e.memo.Character
		}
		e.quiet(e.memo.Quiet)
		if e.floating() {
			e.place()
		}
	}
	// Queued probes may predate a more recent frame. Never roll a memo
	// back to yesterday when processing an old sample.
	if !in.At.IsZero() && !in.At.Before(e.wall) {
		e.clock(in.At)
	} else if in.Memo != nil {
		e.clock(e.wall)
	}
	if in.Prefs != nil {
		locale := e.cfg.Locale
		through := e.cfg.Pet.ClickThrough
		if in.Prefs.Pet.Character != e.cfg.Pet.Character {
			e.closeMenu()
			e.drink = ""
		}
		e.cfg = *in.Prefs
		if through != e.cfg.Pet.ClickThrough {
			mode := PointerPainted
			if e.cfg.Pet.ClickThrough {
				mode = PointerNone
				if e.grab != nil {
					e.grab = nil
					e.settle()
				}
				e.closeMenu()
				e.press, e.pointer = nil, nil
				e.bubbleHover = false
				e.hoverID = ""
				e.turns, e.pokes = nil, nil
			}
			e.actions = append(e.actions, Action{Kind: ActionSetPointerMode, PointerMode: mode})
		}
		switch e.cfg.Locale {
		case prefs.LocaleEn, prefs.LocaleJa, prefs.LocaleZhCN:
		default:
			e.cfg.Locale = prefs.LocaleEn
		}
		if e.cfg.Locale != locale {
			e.layout.Menu = Rect{}
		}
		e.quiet(e.cfg.Quiet)
		if kits[e.cfg.Pet.Character] != nil && !e.memo.CharacterTouched {
			// An explicit choice can match the default, even before the first tick.
			e.memo.CharacterTouched = true
			e.markDirty()
		}
	}
	if in.Carry != nil {
		e.carry(*in.Carry)
	}
	if in.Geometry != nil {
		e.resize(*in.Geometry, in.Carry != nil)
	} else if in.Prefs != nil && e.placed && e.floating() {
		e.keepOn()
	}
	if in.Layout != nil && in.Layout.RenderKey == e.key {
		e.layout.Bubble = in.Layout.Bubble
		// A closed menu has no layout. Retain its measurement for the
		// next opening with the same localized items.
		if r := in.Layout.Menu; r.W > 0 && r.H > 0 {
			e.layout.Menu = r
		}
	}
	if r := in.Reading; r != nil {
		if r.Sample {
			if e.sample == nil {
				e.resetActivity()
				e.sample = newSample()
			}
		} else {
			if e.sample != nil {
				e.resetActivity()
				e.sample = nil
			}
			prepared := r.Prepared
			if prepared == nil {
				prepared = PrepareActivity(r.Activity)
			}
			if prepared.valid {
				e.readActivity(prepared.activity)
			}
			e.usage(r.Today)
		}
	}
	if in.Resume {
		e.setHiddenUntil(0)
	}
	if e.visibility().Hidden() {
		return
	}
	if in.Idle != nil {
		e.readIdle(*in.Idle)
	}
	if in.Pointer != nil && !e.cfg.Pet.ClickThrough {
		e.point(*in.Pointer, in.At)
	}
	if in.Gesture != nil && !e.cfg.Pet.ClickThrough {
		e.gesture(*in.Gesture, in.At)
	}
}

func (e *PetEngine) readActivity(a activity) {
	if e.wall.IsZero() {
		e.clock(a.at)
	}
	// An equal timestamp can include a late completion, but it cannot
	// extend the lifetime of the feed or revive an expired snapshot.
	if a.at.After(e.activityAt) {
		e.receivedAt = e.wall
	} else if a.at.Before(e.activityAt) || e.receivedAt.IsZero() {
		return
	}
	e.syncCrew(a)
	e.activityAt, e.lastEnd, e.running = a.at, a.lastEnd, a.running
}

func (e *PetEngine) Step(dt time.Duration, now time.Time) (Frame, []Action) {
	e.clock(now)
	remaining := min(max(dt, 0), 200*time.Millisecond).Seconds()
	for {
		d := min(remaining, 1.0/30)
		e.tick(d)
		remaining -= d
		if remaining < 1e-10 {
			break
		}
	}
	f := e.frame()
	if e.dirty && e.t-e.savedAt >= 2-1e-9 {
		m := e.Memo()
		e.actions = append(e.actions, Action{Kind: ActionSaveMemo, Memo: &m})
		e.savedAt, e.dirty = e.t, false
	}
	actions := e.actions
	e.actions = nil
	return f, actions
}

func (e *PetEngine) tick(dt float64) {
	e.t += dt
	if e.sample != nil {
		e.playSample(dt)
	}
	e.pace(dt)
	e.stepDrink(dt)
	e.chooseClient()
	for _, v := range []*float64{&e.pat, &e.bang, &e.pout, &e.dizzy, &e.wave, &e.stretch, &e.sweat} {
		*v = max(0, *v-dt)
	}
	if e.pat == 0 {
		e.patCounted = false
	}
	decay := 2.2
	if e.hopBig {
		decay = 1.1
	}
	e.hop = max(0, e.hop-dt*decay)
	e.blinkAt -= dt
	if e.blinkAt <= 0 {
		e.blink = .13
		e.blinkAt = 2.5 + e.rand()*3.5
	}
	e.blink = max(0, e.blink-dt)
	lead := e.lead()
	idle := lead == nil || lead.act == "wait"
	if e.whim > 0 {
		e.whim = max(0, e.whim-dt)
	} else if idle && e.floating() && !e.busyFace() && e.hop == 0 {
		e.whimAt -= dt
		if e.whimAt <= 0 {
			e.whimAt = 8 + e.rand()*8
			if e.rand() < .5 {
				e.whimFace, e.whim = "happy", 1.4
				if e.cfg.Level != prefs.ToyCalm {
					e.hop, e.hopBig = 1, false
				}
			} else {
				e.whimFace, e.whim = "sparkle", 1.6
			}
		}
	}
	e.stepHearts(dt)
	still := e.t - e.movedAt
	if e.idle.Available {
		still = min(still, e.idle.IdleDuration.Seconds()+e.t-e.idleAt)
	}
	if idle && e.floating() && !e.busyFace() && still > 30 && e.menu == nil {
		e.sleeping = true
	}
	if e.sleeping && !idle && !e.away() {
		e.sleeping = false
		e.stretch = 1.2
	}
	if e.flying {
		e.fly(dt)
	}
	// Start each action on its first frame, including when switching kits.
	if clip := e.clip(e.work()); clip != e.clipName || e.client != e.clipKit {
		e.transition = e.clipName != ""
		e.clipName, e.clipKit, e.clipStart = clip, e.client, e.t
	}
	e.stepOrbs(dt)
	e.stepParticles(dt)
	if len(e.bubbles) > 0 {
		e.bubbleAge += dt
		if e.bubbleAge > e.bubbles[0].life && !e.bubbleHover && !inside(e.bubbleBounds, e.pointer) {
			e.dismiss()
		}
	}
}

func (e *PetEngine) floating() bool { return e.grab == nil && !e.flying }

func (e *PetEngine) busyFace() bool {
	return e.drink != "" || e.sleeping || e.dizzy > 0 || e.pout > 0 || e.pat > 0 || e.wave > 0 || e.stretch > 0
}

func (e *PetEngine) delay() time.Duration {
	busy := e.whim > 0 || !e.floating() || e.hop > 0 || e.bang > 0 || e.pat > 0 || e.wave > 0 || e.stretch > 0 || e.dizzy > 0 || len(e.hearts) > 0 || len(e.particles) > 0
	for _, m := range e.crew.members {
		if o := m.orb; o != nil && (o.fade < 1 || o.hold > 0) {
			busy = true
		}
	}
	if busy {
		return time.Second / 30
	}
	if e.sleeping {
		return time.Second / 6
	}
	return time.Second / 15
}

func (e *PetEngine) frame() Frame {
	if v := e.visibility(); v.Hidden() {
		// Keep accounting for replies, but do not paint or accept pointer
		// input. Check wall time on wake even when the machine was asleep.
		e.closeMenu()
		e.clearSpeech()
		e.pointer, e.turns, e.pokes = nil, nil, nil
		e.hoverID = ""
		e.key = 0
		return Frame{Geometry: e.geometry, Locale: e.cfg.Locale, Visibility: v, NextDelay: 200 * time.Millisecond}
	}
	f := Frame{Geometry: e.geometry, Locale: e.cfg.Locale, PointerMode: PointerPainted, HoldActive: e.press != nil, CarryActive: e.grab != nil}
	if f.HoldActive {
		f.PointerMode = PointerAuto
	}
	f.Pose = e.pose()
	if e.cfg.Pet.ClickThrough {
		f.PointerMode = PointerNone
	} else {
		f.HitRects.Body = e.bodyHit()
	}
	f.Orbs = e.orbs()
	f.Chips = e.chips(f.Pose)
	f.Effects = e.effects(f.Pose)
	e.overlays(&f)
	// Hash the resolved snapshot, excluding scheduler and event state. The
	// same visible frame must have the same key across engines and restarts.
	// Encode by pointer to avoid a second copy of the entire menu and book.
	h := fnv.New64a()
	if err := json.NewEncoder(h).Encode(&f); err == nil {
		e.key = h.Sum64()
	} else {
		e.key++
	}
	f.RenderKey = e.key
	f.NextDelay = e.delay()
	return f
}

func (e *PetEngine) away() bool { return !e.awaySince.IsZero() }

func (e *PetEngine) readIdle(i Idle) {
	e.idle, e.idleAt = i, e.t
	if !i.Available {
		return
	}
	if e.away() {
		if i.IdleDuration < 2*time.Second {
			e.back()
		}
		return
	}
	if i.IdleDuration < time.Second {
		e.sleeping = false
	}
	threshold := i.AwayAfter
	if threshold == 0 {
		threshold = 10 * time.Minute
		if !e.activityAt.IsZero() && e.wall.Sub(e.activityAt) < ActivityStale && (e.running || !e.lastEnd.IsZero() && e.wall.Sub(e.lastEnd) < threshold) {
			threshold = 30 * time.Minute
		}
	}
	if i.IdleDuration >= max(threshold, 5*time.Second) && e.floating() {
		e.closeMenu()
		e.drink = ""
		e.awaySince = e.wall.Add(-i.IdleDuration)
		e.awayReplies, e.awayToday = 0, e.today
		e.sleeping = true
		e.stretch, e.wave, e.hop, e.bang, e.whim = 0, 0, 0, 0, 0
		e.clearSpeech()
	}
}

func (e *PetEngine) back() {
	if !e.away() {
		return
	}
	b := bubble{kind: SpeechBack, life: 7, seconds: e.wall.Sub(e.awaySince).Seconds(), replies: e.awayReplies, tokens: -1}
	e.awaySince = time.Time{}
	e.sleeping, e.stretch = false, 1.2
	e.movedAt = e.t
	if e.today != nil && e.awayToday != nil && e.today.Tokens >= e.awayToday.Tokens {
		b.tokens = e.today.Tokens - e.awayToday.Tokens
	}
	b.waiting = e.crew.waiting
	e.say(b)
}

var stages = [...]int64{0, 100000, 500000, 2000000, 10000000, 50000000, 200000000, 1000000000}

// Stage returns the number of milestones earned by a token total.
func Stage(tokens int64) int {
	i := 0
	for i+1 < len(stages) && tokens >= stages[i+1] {
		i++
	}
	return i
}

func (e *PetEngine) stage() int {
	if e.today == nil {
		return 0
	}
	return Stage(e.today.Tokens)
}

func (e *PetEngine) usage(t *Today) {
	if t == nil || t.Tokens < 0 || slices.ContainsFunc(t.Hours, func(v int64) bool { return v < 0 }) {
		return
	}
	before := e.stage()
	baseline := e.today == nil
	if len(t.Hours) != 24 && len(t.Hours) > 0 {
		copy := *t
		copy.Hours = nil
		t = &copy
	}
	e.today = t
	stage := e.stage()
	if baseline || stage <= before || !e.cfg.Milestone {
		return
	}
	tokens := stages[stage]
	at := e.wall.Hour()*60 + e.wall.Minute()
	m := &e.memo
	for len(m.Milestones) > 0 && m.Milestones[len(m.Milestones)-1].Tokens >= tokens {
		m.Milestones = m.Milestones[:len(m.Milestones)-1]
	}
	m.Milestones = append(m.Milestones, Milestone{Tokens: tokens, At: at})
	m.LastMilestone, m.LastMilestoneAt = tokens, at
	e.markDirty()
	if e.away() {
		return
	}
	if e.cfg.Level != prefs.ToyCalm {
		e.hop, e.hopBig = 1, true
	}
	for _, ink := range []string{"blue", "orange", "green", "yellow", "pink", "violet"} {
		e.puff(EffectConfetti, Point{e.pos.X, e.top() + 10}, 8, ink, "", 300, 260, 1.6, 4, false)
	}
	e.say(bubble{kind: SpeechMilestone, life: 5, tokens: tokens})
}

func (e *PetEngine) countReply(at int64, client string) {
	// A poll just after midnight can contain yesterday's last reply. It
	// still belongs in a summary of an absence that spans both days.
	if at == 0 || time.Unix(0, at).In(e.location).Format(time.DateOnly) == e.memo.Date {
		incCount(&e.memo.Replies)
		if at != 0 {
			id := e.cfg.Pet.Character
			if kits[id] == nil {
				id = petForClient(client)
				if kits[id] == nil {
					id = e.client
				}
			}
			e.memo.Companionship.earn(e.memo.Date, id, sharedWork)
		}
		e.markDirty()
	}
	if e.away() {
		incCount(&e.awayReplies)
	}
}

func (e *PetEngine) showReply(m *member) {
	if e.away() || !e.cfg.Pet.Reply {
		return
	}
	for _, other := range e.crew.members {
		if other.orb != nil {
			other.orb.hold = 0
		}
	}
	if m.orb != nil {
		m.orb.hold = 2.6
	}
	e.wave = min(4, e.motion().wave)
	e.crew.waveSession = m.id
	e.say(bubble{kind: SpeechReply, client: m.client, session: m.id, life: 5})
}

func (e *PetEngine) failover(m *member) {
	if !e.cfg.Pet.Failover || e.away() {
		return
	}
	e.sweat = 3
	if o := m.orb; o != nil {
		e.puff(EffectBurst, o.Point, 14, "", m.client, 90, 50, .6, 2, true)
		o.swap(m.model)
	}
	e.say(bubble{kind: SpeechFailover, client: m.client, model: m.model, life: 5})
}

func round(v float64) float64 { return math.Floor(v + .5) }

func clamp(v, lo, hi float64) float64 { return min(hi, max(lo, v)) }
