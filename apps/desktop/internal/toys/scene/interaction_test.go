package scene

import (
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestThroughCancelsDragAndKeepsNotificationsVisible(t *testing.T) {
	e := setup()
	e.say(bubble{kind: SpeechReply, life: 5, client: "codex"})
	e.layout.Bubble = Rect{W: 180, H: 55}
	p := Point{e.pos.X, e.top() + 65}
	send := func(kind GestureKind, at Point) { e.Apply(Input{Gesture: &Gesture{Kind: kind, Position: at}}) }
	send(GestureDown, p)
	send(GestureMove, Point{p.X + 10, p.Y})
	send(GestureMove, Point{p.X + 36, p.Y})
	if !advance(e, 0).CarryActive {
		t.Fatal("missing drag")
	}
	cfg := e.cfg
	cfg.Pet.ClickThrough = true
	e.Apply(Input{Prefs: &cfg})
	for _, kind := range []GestureKind{GestureUp, GestureDown, GestureContextMenu, GestureBubbleClick, GestureDoubleClick} {
		send(kind, p)
	}
	e.Apply(Input{Pointer: &Pointer{Global: p, Down: true}})
	f, actions := e.Step(0, e.wall)
	if f.HoldActive || f.CarryActive || f.Pose.Flying || f.Pose.GrabEnabled || f.PointerMode != PointerNone || f.HitRects != (HitRects{}) || f.Menu.Open || e.pointer != nil {
		t.Fatal("stale interaction while passing through")
	}
	if !f.Speech.Visible || f.Speech.Clickable || len(actions) != 1 || actions[0].PointerMode != PointerNone {
		t.Fatalf("speech or pointer mode %+v %+v", f.Speech, actions)
	}
	cfg.Pet.ClickThrough = false
	e.Apply(Input{Prefs: &cfg})
	f = advance(e, 0)
	if !f.Pose.GrabEnabled || !f.Speech.Clickable || f.HitRects.Bubble.W == 0 || f.PointerMode != PointerPainted {
		t.Fatal("could not resume interaction")
	}
}

func TestOrbLayoutAtEdgesAndDuringDrag(t *testing.T) {
	for _, g := range []Geometry{{W: 1280, H: 720, Top: 24, DPR: 2}, {W: 1024, H: 600, Top: 24, DPR: 1.5}, {W: 320, H: 480, Top: 24, DPR: 2}} {
		for _, size := range []prefs.ToySize{prefs.ToySmall, prefs.ToySizeNormal, prefs.ToyLarge} {
			e := setup()
			e.cfg.Pet.Size = size
			e.cfg.Pet.Character = prefs.PetDeepseekHarness
			e.resize(g, false)
			var members []conversation
			for i := range maxOrbs {
				members = append(members, convo(strconv.Itoa(i), "codex", "bash", "mcp__github__get_pull_request"))
			}
			e.syncCrew(activity{members: members})
			for _, y := range []float64{0, g.H / 2, g.H} {
				for _, x := range []float64{0, g.W, g.W / 2, g.W/2 - 4, 121, 0} {
					e.pos = Point{x, y}
					e.keepOn()
					for i := range 4 {
						if i == 1 {
							e.crew.members[0].orb.hold = 2.6
						}
						if i == 3 {
							e.crew.members[0].orb.hold = 0
						}
						f := advance(e, .033)
						if len(f.Orbs) != maxOrbs || len(f.Chips) == 0 || f.Chips[0].Text != "github · get pull request" {
							t.Fatal("missing orbs or tool label", f.Chips)
						}
						half, _ := e.shape()
						for j, o := range f.Orbs {
							p := o.Position
							if p.X < 17 || p.X > g.W-17 || p.Y < g.Top+17 || p.Y > g.H-17 || math.Abs(p.X-e.pos.X) < half+17 {
								t.Fatalf("orb offscreen or on pet, %v %s pos %v orb %v", g, size, e.pos, p)
							}
							for _, other := range f.Orbs[:j] {
								q := other.Position
								if math.Hypot(p.X-q.X, p.Y-q.Y) < 35 {
									t.Fatalf("overlapping orbs at %v and %v on %v %s", p, q, g, size)
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestActionAnimationAndExpressions(t *testing.T) {
	for id, k := range kits {
		var cache SpriteCache
		for _, clip := range []string{"type", "read", "sketch", "think", "greet", "lens", "doze"} {
			p := Pose{KitID: id, LegLift: -1, Clip: clip, Frame: clip}
			original := cache.Get(p)
			p.Face = "blink"
			if changed := !slices.Equal(cache.Get(p).Pix, original.Pix); changed != (clip != "lens" && clip != "doze") {
				t.Fatalf("%s %s blink = %t", id, clip, changed)
			}
			if clip == "think" {
				closed := cache.Get(p)
				p.Frame = "think-glance"
				if !slices.Equal(closed.Pix, cache.Get(p).Pix) {
					t.Fatalf("%s glance painted over a blink", id)
				}
			}
			p.Face = ""
			ms, variants := 0, 0
			for _, part := range k.Clips[clip] {
				p.Frame = k.frame(clip, (float64(ms)+.5)/1000)
				if p.Frame != part.Frame || part.MS <= 0 {
					t.Fatalf("invalid timing in %s %s", id, clip)
				}
				ms += part.MS
				if p.Frame == clip {
					continue
				}
				if k.Frames[p.Frame].From != clip || slices.Equal(cache.Get(p).Pix, original.Pix) {
					t.Fatalf("unchanged or missing delta %s %s", id, p.Frame)
				}
				variants++
			}
			if variants == 0 || k.frame(clip, (float64(ms)+.5)/1000) != clip {
				t.Fatalf("missing loop for %s %s", id, clip)
			}
		}
	}
}

func TestActionClockRestartsAndCalmSkipsAutomaticHops(t *testing.T) {
	e := setup()
	advance(e, 1.72)
	e.wave = 2
	if got := advance(e, 0).Pose.Frame; got != "greet" {
		t.Fatalf("started wave on %s", got)
	}
	if got := advance(e, .15).Pose; got.Frame != "greet-ready" || got.Anchor.Y >= e.pos.Y-3 {
		t.Fatalf("missing hand movement or lift: %s %v", got.Frame, got.Anchor)
	}
	e.wave = 0
	advance(e, 0)
	e.cfg.Level = prefs.ToyCalm
	e.wave = 2
	advance(e, 0)
	if got := advance(e, .15).Pose; got.Frame != "greet" || got.Anchor.Y != e.pos.Y-e.cell() {
		t.Fatalf("calm transition: %s %v", got.Frame, got.Anchor)
	}
	e.wave = 0
	e.whimAt = 0
	e.rand = func() float64 { return .25 }
	advance(e, .1)
	if e.hop > 0 || e.whimFace != "happy" {
		t.Fatal("calm idle reaction")
	}
	e.usage(&Today{})
	e.usage(&Today{Tokens: stages[1]})
	if e.hop > 0 || e.memo.LastMilestone != stages[1] {
		t.Fatal("calm milestone reaction")
	}
}

func TestShortGesturesSettleAndKeepTheElbowStill(t *testing.T) {
	for id, k := range kits {
		for _, clip := range []string{"greet", "stretch"} {
			ms := 0
			for _, part := range k.Clips[clip] {
				ms += part.MS
			}
			// A long reply or a faster motion setting must not restart the gesture.
			for elapsed := ms; elapsed < 4800; elapsed += 50 {
				if got := k.frame(clip, float64(elapsed)/1000); got != clip {
					t.Fatalf("%s restarted %s after %d ms", id, got, elapsed)
				}
			}
		}
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "greet", Frame: "greet-in", LegLift: -1}
		raised := cache.Get(p)
		for _, frame := range []string{"greet-mid", "greet-out"} {
			p.Frame = frame
			img := cache.Get(p)
			for y := range k.H {
				for x := range k.W {
					if img.RGBAAt(x, y) == raised.RGBAAt(x, y) {
						continue
					}
					// The small wave only changes the raised hand and cuff.
					if float64(x) >= k.Anchor.X || float64(y) < k.Hand.Y-5 || float64(y) > k.Hand.Y+10 {
						t.Fatalf("%s %s changed outside the wrist at (%d,%d)", id, frame, x, y)
					}
				}
			}
		}
	}
	e := setup()
	e.greet()
	advance(e, 2)
	e.greet()
	if got := advance(e, .5).Pose.Frame; got != "greet-out" {
		t.Fatalf("second greeting stayed on %s", got)
	}
}
