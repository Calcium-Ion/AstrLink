package scene

import "slices"

type bubble struct {
	kind             SpeechKind
	life             float64
	client, model    string
	session          string
	tokens           int64
	seconds          float64
	replies, waiting int
	day              Greeting
	line             string
	drink            MenuID
}

func (b bubble) clickable() bool {
	return b.kind == SpeechReply || b.kind == SpeechFailover || b.kind == SpeechBack && b.waiting > 0
}

func (e *PetEngine) clearSpeech() {
	e.bubbles = nil
	e.layout.Bubble = Rect{}
	e.bubbleAge = 0
	e.bubbleHover = false
	e.bubbleBounds = Rect{}
}

func (e *PetEngine) dismiss() {
	e.bubbles = e.bubbles[1:]
	if len(e.bubbles) == 0 {
		e.clearSpeech()
		return
	}
	e.bubbleAge = 0
	e.bubbleHover = false
	e.bubbleBounds = Rect{}
}

// dropDayBubbles discards queued or active greetings and milestones from a
// prior local day so yesterday's usage cannot surface after midnight.
func (e *PetEngine) dropDayBubbles() {
	e.dropBubbles(func(b bubble) bool {
		return b.kind == SpeechGreet || b.kind == SpeechMilestone || b.kind == SpeechCompanion
	})
}

func (e *PetEngine) dropBubbles(drop func(bubble) bool) {
	if len(e.bubbles) == 0 {
		return
	}
	headChanged := drop(e.bubbles[0])
	e.bubbles = slices.DeleteFunc(e.bubbles, drop)
	if len(e.bubbles) == 0 {
		e.clearSpeech()
		return
	}
	if headChanged {
		e.layout.Bubble = Rect{}
		e.bubbleAge = 0
		e.bubbleHover = false
		e.bubbleBounds = Rect{}
	}
}

func (e *PetEngine) say(b bubble) {
	if e.memo.Quiet || e.away() || e.visibility().Hidden() {
		return
	}
	// Personal lines never displace an alert or linger behind one.
	if b.kind == SpeechCompanion {
		if len(e.bubbles) > 0 {
			return
		}
	} else {
		e.dropBubbles(func(other bubble) bool { return other.kind == SpeechCompanion })
	}
	priority := b.kind == SpeechPoked
	same := func(other bubble) bool { return other.kind == b.kind && other.client == b.client }
	if priority || len(e.bubbles) > 0 && same(e.bubbles[0]) {
		e.bubbleAge = 0
	}
	e.bubbles = slices.DeleteFunc(e.bubbles, same)
	if priority {
		e.bubbles = slices.Insert(e.bubbles, 0, b)
		e.bubbles = e.bubbles[:min(3, len(e.bubbles))]
	} else {
		e.bubbles = append(e.bubbles, b)
		if len(e.bubbles) > 3 {
			e.bubbles = slices.Delete(e.bubbles, 1, 2)
		}
	}
}

func (e *PetEngine) quiet(on bool) {
	if e.memo.Quiet != on {
		e.memo.QuietTouched = true
		e.markDirty()
	}
	e.cfg.Quiet, e.memo.Quiet = on, on
	if on {
		e.clearSpeech()
	}
}

func (e *PetEngine) greet() {
	if e.clipName == "greet" {
		// A second explicit greeting can arrive while the first smile is held.
		e.clipStart = e.t
	}
	e.hop, e.bang, e.wave = 0, 0, 2.4
	e.crew.waveSession = ""
	e.pokes = nil
	e.whim, e.whimFace = 2.4, "happy"
	e.say(bubble{kind: SpeechGreet, life: 9, day: Greeting{Replies: e.memo.Replies, Pats: e.memo.Pats, Today: e.today, Milestones: slices.Clone(e.memo.Milestones), Hour: e.wall.Hour()}})
}

func (e *PetEngine) selectItem(item MenuID) {
	switch item {
	case MenuPat:
		e.drink = ""
		e.pat = 1.8
		e.countPat()
	case MenuGreet:
		e.drink = ""
		e.greet()
	case MenuQuiet:
		e.quiet(!e.memo.Quiet)
		e.actions = append(e.actions, Action{Kind: ActionSetQuiet, Quiet: e.memo.Quiet})
	case MenuOpen:
		e.actions = append(e.actions, Action{Kind: ActionOpenMain})
	case MenuSettings:
		e.actions = append(e.actions, Action{Kind: ActionOpenSettings})
	}
}

// Reserve the expanded height when positioning the shorter play menu.
// Switching tabs at the bottom of the screen must not put a paid drink
// under the pointer that opened the tea panel.
const CompanionHeight = 526

func (e *PetEngine) menuRect() Rect {
	g, r := e.geometry, e.layout.Menu
	if e.menu == nil || r.W <= 0 || r.H <= 0 {
		return Rect{}
	}
	// Leave space for a reply on the pet's side even at the screen edge.
	// Reserve it before a bubble arrives so the menu doesn't move mid-click.
	const gap = 154 // half a 290 pt reply plus room for its shadow
	half, tall := e.shape()
	x := max(e.pos.X, gap) + gap
	if e.pos.X > g.W/2 {
		x = min(e.pos.X, g.W-gap) - gap - r.W
	}
	r.X = clamp(round(x), 4, g.W-r.W-4)
	height := max(r.H, CompanionHeight)
	y := e.pos.Y - (tall+height)/2
	if r.X < e.pos.X+half+8 && r.X+r.W > e.pos.X-half-8 {
		// A narrow screen may only have room above or below the pet.
		height = r.H
		y = e.pos.Y + 12 + 62 + 8
		if e.top()-g.Top > g.H-e.pos.Y {
			y = e.top() - 34 - 62 - 8 - r.H
		}
	}
	r.Y = clamp(round(y), g.Top+4, max(g.Top+4, g.H-height-4))
	return r
}

// Layout supplies measured dimensions. Resolve the origin every frame so
// the view and the painted regions follow the very same snapped pose.
func (e *PetEngine) overlays(f *Frame) {
	g := f.Geometry
	e.menuBounds, e.bubbleBounds = Rect{}, Rect{}
	if e.menu != nil {
		f.Menu = Menu{Open: true, Anchor: *e.menu, Companion: e.companionMenu()}
		switch e.menuPage {
		case MenuPlay:
			for _, id := range []MenuID{MenuPat, MenuGreet, MenuQuiet, MenuHide, MenuOpen, MenuSettings} {
				f.Menu.Items = append(f.Menu.Items, MenuItem{ID: id, Label: e.tr("pet.menu." + string(id)), Checked: id == MenuQuiet && e.memo.Quiet, SeparatorBefore: id == MenuOpen || id == MenuQuiet})
			}
		case MenuHide:
			for _, option := range hideOptions {
				f.Menu.Items = append(f.Menu.Items, MenuItem{ID: option.id, Label: e.duration(option.duration.Seconds())})
			}
		}
		e.menuBounds = e.menuRect()
		f.HitRects.Menu = e.menuBounds
	}
	if len(e.bubbles) == 0 {
		return
	}
	s := e.words(e.bubbles[0])
	const margin = 8
	top, bottom := g.Top+margin, g.H-margin
	above, below := chipY(f.Pose)-18, f.Pose.Anchor.Y+12
	if n := len(f.Chips); n > 0 {
		if f.Chips[0].Anchor.Y < f.Pose.Body.Y {
			above = f.Chips[0].Anchor.Y - 18
		} else {
			below = f.Chips[n-1].Anchor.Y + 18
		}
	}
	r := e.layout.Bubble
	height := max(62, r.H)
	spaceAbove, spaceBelow := above-top, min(g.Floor, bottom)-below
	s.FlipBelow = spaceAbove < height && spaceBelow > spaceAbove
	half := max(150, r.W/2+margin)
	s.Anchor = Point{clamp(f.Pose.Anchor.X, half, g.W-half), above}
	if s.FlipBelow {
		s.Anchor.Y = below
	}
	if r.W > 0 && r.H > 0 {
		r.X = max(margin, min(s.Anchor.X-r.W/2, g.W-r.W-margin))
		r.H = min(r.H, max(0, bottom-top))
		r.Y = above - r.H
		if s.FlipBelow {
			r.Y = below
		}
		r.Y = clamp(r.Y, top, max(top, bottom-r.H))
		s.Anchor.Y = r.Y
		if !s.FlipBelow {
			s.Anchor.Y += r.H
		}
		s.Bounds, e.bubbleBounds = r, r
		if s.Clickable {
			f.HitRects.Bubble = r
		}
	}
	f.Speech = s
}
