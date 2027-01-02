package scene

import (
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestHideMenuDurations(t *testing.T) {
	for i, minutes := range []int{5, 15, 30, 60, 120, 240} {
		e := setup()
		e.cfg.Locale = prefs.LocaleZhCN
		at := Point{e.pos.X, e.pos.Y - 20}
		selectItem := func(id MenuID) {
			e.Apply(Input{Gesture: &Gesture{Kind: GestureMenuSelect, Item: id}})
		}
		e.Apply(Input{Gesture: &Gesture{Kind: GestureContextMenu, Position: at}})
		selectItem(MenuHide)
		menu := advance(e, 0).Menu
		if !menu.Open || len(menu.Items) != 6 || menu.Items[i].Label != []string{"5 分钟", "15 分钟", "30 分钟", "1 小时", "2 小时", "4 小时"}[i] {
			t.Fatalf("missing choice for %d minutes: %+v", minutes, menu)
		}
		e.greet()
		selectItem(menu.Items[i].ID)
		until := start.Add(time.Duration(minutes) * time.Minute)
		f := advance(e, 0)
		if f.Visibility.HiddenUntil != until.UnixMilli() || f.Menu.Open || f.PointerMode != PointerNone || f.HitRects != (HitRects{}) || f.Speech.Visible || f.Pose.Pixels != nil {
			t.Fatalf("pet still active during %d minute hide: %+v", minutes, f)
		}
		e.Apply(Input{Gesture: &Gesture{Kind: GestureContextMenu, Position: at}})
		e.Apply(Input{Gesture: &Gesture{Kind: GestureDown, Position: at}})
		if e.menu != nil || e.press != nil {
			t.Fatal("hidden pet took input")
		}
		f, _ = e.Step(0, until.Add(-time.Millisecond))
		if !f.Visibility.Hidden() {
			t.Fatal("returned early")
		}
		f, _ = e.Step(0, until)
		if f.Visibility.Hidden() || f.Speech.Visible || f.PointerMode != PointerPainted || f.Pose.Pixels == nil || e.Memo().HiddenUntil != 0 {
			t.Fatal("did not resume after clock jump", f.Visibility)
		}
	}
}

func TestFullscreenAndTimerAreIndependent(t *testing.T) {
	e := setup()
	m := e.Memo()
	m.HiddenUntil = start.Add(time.Hour).UnixMilli()
	g := e.geometry
	g.Fullscreen = true
	e.Apply(Input{Memo: &m, Geometry: &g})
	if v := advance(e, 0).Visibility; !v.Fullscreen || v.HiddenUntil != m.HiddenUntil {
		t.Fatal(v)
	}
	g.Fullscreen = false
	e.Apply(Input{Geometry: &g})
	if v := advance(e, 0).Visibility; v.Fullscreen || v.HiddenUntil != m.HiddenUntil {
		t.Fatal("left fullscreen before timer ended", v)
	}
	g.Fullscreen = true
	e.Apply(Input{Geometry: &g, Resume: true})
	if v := advance(e, 0).Visibility; !v.Fullscreen || v.HiddenUntil != 0 {
		t.Fatal("manual resume overrode fullscreen", v)
	}
	e.Apply(Input{Memo: &m})
	f, _ := e.Step(0, start.Add(time.Hour))
	if !f.Visibility.Fullscreen || f.Visibility.HiddenUntil != 0 {
		t.Fatal("timer expiry overrode fullscreen", f.Visibility)
	}
	cfg := e.cfg
	cfg.Pet.HideOnFullscreen, cfg.Pet.ClickThrough = false, true
	e.Apply(Input{Prefs: &cfg})
	if f := advance(e, 0); f.Visibility.Hidden() || f.PointerMode != PointerNone || f.Pose.Pixels == nil {
		t.Fatal("opting out should restore the click-through pet")
	}
}

func TestHiddenPetAccountsForRepliesWithoutReplayingBubbles(t *testing.T) {
	e := setup()
	g := e.geometry
	g.Fullscreen = true
	e.Apply(Input{Geometry: &g})
	e.readActivity(activity{at: start, members: []conversation{{id: "work", status: "pending", client: "codex"}}})
	end := start.Add(time.Second)
	e.readActivity(activity{at: end, members: []conversation{{id: "work", status: "succeeded", client: "codex", act: "wait", completedAt: end.UnixNano(), replies: []reply{{at: end.UnixNano(), tokens: 123}}}}})
	advance(e, 5)
	m := e.Memo()
	if m.Replies != 1 || m.Companionship.Shelf.Balance.Tokens != 123 || m.Companionship.Days != 1 {
		t.Fatal("hidden activity did not count", m)
	}
	g.Fullscreen = false
	e.Apply(Input{Geometry: &g})
	if f := advance(e, 0); f.Visibility.Hidden() || f.Speech.Visible {
		t.Fatal("old bubble on return", f.Speech)
	}
}
