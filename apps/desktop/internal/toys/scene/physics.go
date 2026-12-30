package scene

import (
	"math"
	"time"
)

type grab struct {
	offset  Point
	samples []samplePoint
}
type samplePoint struct {
	Point
	at float64
}

func inside(r Rect, p *Point) bool {
	return p != nil && p.X >= r.X && p.X < r.X+r.W && p.Y >= r.Y && p.Y < r.Y+r.H
}

func (e *PetEngine) place() {
	g := e.geometry
	floor := g.Floor
	if g.Dock != nil {
		floor = g.Dock.Y
	}
	e.pos = Point{g.W - 200, floor - 40}
	if e.memo.HasSpot {
		e.pos = Point{g.W * e.memo.SpotX, g.H * e.memo.SpotY}
	}
	e.keepOn()
}

func (e *PetEngine) resize(g Geometry, carried bool) {
	if g.W <= 0 || g.H <= 0 {
		return
	}
	if g.Scale <= 0 {
		g.Scale = 1
	}
	if g.DPR <= 0 {
		g.DPR = 1
	}
	if g.Floor <= 0 {
		g.Floor = g.H - 2
	}
	old := e.geometry
	e.geometry = g
	if !e.placed {
		e.placed = true
		if !carried {
			e.place()
		}
		return
	}
	if !carried && e.grab == nil {
		e.pos.X *= g.W / old.W
		e.pos.Y *= g.H / old.H
		e.keepOn()
	}
}

func (e *PetEngine) carry(c Carry) {
	shift := func(p *Point) {
		if p != nil {
			p.X += c.DX
			p.Y += c.DY
		}
	}
	shift(&e.pos)
	shift(e.press)
	shift(e.pointer)
	if e.grab != nil {
		for i := range e.grab.samples {
			shift(&e.grab.samples[i].Point)
		}
	}
	for _, m := range e.crew.members {
		if m.orb != nil {
			shift(&m.orb.Point)
		}
	}
	for i := range e.hearts {
		shift(&e.hearts[i].Point)
	}
	e.hoverID = ""
	e.particles = nil
	e.bubbleHover = false
	e.bubbleBounds = Rect{}
}

func (e *PetEngine) keepOn() {
	half, tall := e.shape()
	e.pos.X = clamp(e.pos.X, half+6, e.geometry.W-half-6)
	e.pos.Y = clamp(e.pos.Y, e.geometry.Top+tall+6, e.geometry.H-6)
}

func (e *PetEngine) settle() {
	e.flying = false
	e.velocity = Point{}
	e.keepOn()
	e.memo.HasSpot = true
	e.memo.SpotX = clamp(e.pos.X/e.geometry.W, 0, 1)
	e.memo.SpotY = clamp(e.pos.Y/e.geometry.H, 0, 1)
	e.markDirty()
}

func (e *PetEngine) fly(dt float64) {
	k := math.Exp(-3.2 * dt)
	v := &e.velocity
	v.X *= k
	v.Y *= k
	e.pos.X += v.X * dt
	e.pos.Y += v.Y * dt
	before := e.pos
	e.keepOn()
	hit := 0.0
	if before.X != e.pos.X {
		hit = math.Abs(v.X)
		v.X *= -.45
	}
	if before.Y != e.pos.Y {
		hit = max(hit, math.Abs(v.Y))
		v.Y *= -.45
	}
	if hit > 0 {
		n := 8
		if hit > 700 {
			e.dizzy = 2.6
			n = 16
		}
		_, tall := e.shape()
		e.puff(EffectDust, Point{e.pos.X, e.pos.Y - tall/2}, n, "muted", "", 160, 50, .5, 4, false)
	}
	if math.Hypot(v.X, v.Y) < 40 {
		e.settle()
	}
}

func (e *PetEngine) bodyHit() Rect {
	half, tall := e.shape()
	return Rect{round(e.pos.X - half + 6), round(round(e.pos.Y) - tall - 6), round(2*half - 12), round(tall + 10)}
}

func (e *PetEngine) hit(p Point) bool {
	return !e.cfg.Pet.ClickThrough && e.pose().Contains(p)
}

func (e *PetEngine) point(p Pointer, at time.Time) {
	if !at.IsZero() && (at.Before(e.pressAt) || at.Before(e.lastPointer)) {
		return
	}
	if !at.IsZero() {
		e.lastPointer = at
	}
	if p.Lost {
		e.release(Point{}, true, at)
		e.pointer = nil
		return
	}
	if (p.Edge == EdgeDown || p.Down) && (p.Outside || !inside(e.menuBounds, &p.Local)) {
		e.closeMenu()
	}
	if p.Outside {
		e.pointer = nil
	} else {
		e.move(p.Local)
	}
	if p.Source == PointerLocal {
		switch p.Edge {
		case EdgeDown:
			e.down(p.Local, at)
		case EdgeUp:
			e.release(p.Local, false, at)
		default:
			if e.press != nil {
				e.drag(p.Local, at)
			}
		}
	} else if e.press != nil && (p.Edge == EdgeUp || !p.Down) {
		// Physical release may be observed before the panel's mouse-up event.
		// A missed release must never leave capture active.
		e.release(p.Local, p.Outside, at)
	}
}

func recent(ts []float64, after float64) []float64 {
	for len(ts) > 0 && ts[0] <= after {
		ts = ts[1:]
	}
	return ts
}

func (e *PetEngine) move(p Point) {
	was := e.pointer
	if was != nil && *was == p {
		return
	}
	e.pointer = &p
	e.movedAt = e.t
	if e.away() {
		e.back()
	} else {
		e.sleeping = false
	}
	_, tall := e.shape()
	if was == nil || !e.floating() || !e.hit(p) || p.Y >= e.top()+.42*tall {
		return
	}
	dx := p.X - was.X
	if math.Abs(dx) >= 2 {
		d := math.Copysign(1, dx)
		if e.direction != 0 && d != e.direction {
			e.turns = append(e.turns, e.t)
		}
		e.direction = d
	}
	e.turns = recent(e.turns, e.t-1.2)
	if len(e.turns) >= 3 && e.pout == 0 {
		e.pat = 1.4
		if !e.patCounted {
			e.countPat()
		}
	}
}

func (e *PetEngine) countPat() {
	incCount(&e.memo.Pats)
	c := &e.memo.Companionship
	c.earn(e.memo.Date, e.client, sharedPat)
	level := c.bond(e.client).level()
	if level >= 2 && !e.patCounted {
		line := "care.pat."
		if level == 5 {
			line = "care.best."
		}
		e.react(line+string(e.client), "")
	}
	e.patCounted = true
	e.markDirty()
}

func (e *PetEngine) down(p Point, at time.Time) {
	if e.menu != nil && inside(e.menuBounds, &p) {
		return
	}
	e.closeMenu()
	if e.press != nil || !e.hit(p) {
		return
	}
	e.press = &p
	e.pressAt = at
	e.actions = append(e.actions, Action{Kind: ActionSetPointerMode, PointerMode: PointerAuto})
}

func (e *PetEngine) sampleTime(at time.Time) float64 {
	if !at.IsZero() && !e.pressAt.IsZero() {
		return at.Sub(e.pressAt).Seconds()
	}
	return e.t
}

func (e *PetEngine) drag(p Point, at time.Time) {
	if e.press == nil || !at.IsZero() && at.Before(e.pressAt) {
		return
	}
	e.pointer = &p
	if e.grab == nil {
		if !e.cfg.Pet.Grab || math.Hypot(p.X-e.press.X, p.Y-e.press.Y) <= 5 {
			return
		}
		e.pos.Y = round(e.pos.Y)
		e.grab = &grab{offset: Point{e.pos.X - p.X, e.pos.Y - p.Y}}
		e.flying, e.sleeping = false, false
		e.drink = ""
		e.back()
	}
	g := e.grab
	t := e.sampleTime(at)
	g.trim(t)
	g.samples = append(g.samples, samplePoint{p, t})
	e.pos = Point{p.X + g.offset.X, p.Y + g.offset.Y}
	e.keepOn()
}

func (g *grab) trim(t float64) {
	for len(g.samples) > 0 && t-g.samples[0].at >= .08 {
		g.samples = g.samples[1:]
	}
}

func (e *PetEngine) release(p Point, cancel bool, at time.Time) {
	if e.press == nil || !at.IsZero() && at.Before(e.pressAt) {
		return
	}
	e.press = nil
	e.actions = append(e.actions, Action{Kind: ActionSetPointerMode, PointerMode: PointerPainted})
	e.movedAt = e.t
	if g := e.grab; g != nil {
		e.grab = nil
		g.trim(e.sampleTime(at))
		if cancel || len(g.samples) < 2 {
			e.settle()
			return
		}
		first, last := g.samples[0], g.samples[len(g.samples)-1]
		dt := max(.016, last.at-first.at)
		e.velocity = Point{clamp((last.X-first.X)/dt, -1600, 1600), clamp((last.Y-first.Y)/dt, -1600, 1600)}
		if math.Hypot(e.velocity.X, e.velocity.Y) < 80 {
			e.settle()
		} else {
			e.flying = true
		}
	} else if !cancel && e.hit(p) {
		switch {
		case e.away():
			e.back()
		case e.sleeping:
			e.sleeping = false
			e.stretch = 1.2
		case e.pout <= 0:
			e.pokes = append(recent(e.pokes, e.t-3), e.t)
			if len(e.pokes) >= 5 {
				e.pokes = nil
				e.pout = 3.2
				e.say(bubble{kind: SpeechPoked, life: 2.4})
			} else {
				e.hop, e.hopBig, e.bang = 1, false, .7
			}
		}
	}
}

func (e *PetEngine) gesture(g Gesture, at time.Time) {
	p := g.Position
	switch g.Kind {
	case GestureDown:
		e.down(p, at)
	case GestureMove:
		if e.press != nil {
			e.drag(p, at)
		} else {
			e.move(p)
		}
	case GestureUp:
		e.release(p, false, at)
	case GestureCancel:
		e.release(p, true, at)
	case GestureDoubleClick:
		if e.hit(p) {
			e.release(p, true, at)
			e.greet()
		}
	case GestureContextMenu:
		if e.hit(p) {
			e.back()
			e.sleeping = false
			e.menuPage = MenuPlay
			e.trial = ""
			e.menu = &p
			e.menuBounds = e.menuRect()
		}
	case GestureMenuDismiss:
		e.closeMenu()
	case GestureInspectTea:
		if e.menu != nil && e.menuPage == MenuTea && validDrink(g.Item) {
			e.openCollection(MenuBook)
			e.selectedDrink = g.Item
		}
	case GestureBuyTea, GestureServeTea:
		e.orderTea(g)
	case GestureMenuSelect:
		if e.menu != nil && !e.chooseCompanion(g.Item) {
			e.closeMenu()
			e.selectItem(g.Item)
		}
	case GestureHover:
		e.bubbleHover = g.Hovered
	case GestureBubbleClick:
		if len(e.bubbles) > 0 && e.bubbles[0].clickable() {
			e.dismiss()
			e.actions = append(e.actions, Action{Kind: ActionOpenRecords})
		}
	}
}
