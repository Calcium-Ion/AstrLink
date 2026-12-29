package scene

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestCompanionshipCountsDaysAndRealReplies(t *testing.T) {
	e := setup()
	old := finish(textCall("old", -time.Second), time.Millisecond)
	pollActivity(t, e, old)
	if e.Memo().Companionship.Days != 0 {
		t.Fatal("counted history")
	}
	advance(e, 1)
	a := finish(textCall("new", 100*time.Millisecond), 500*time.Millisecond)
	b := finish(textCall("other", 100*time.Millisecond), 800*time.Millisecond)
	b.ClientType = "gemini_cli"
	pollActivity(t, e, a, b)
	pollActivity(t, e, a, b)
	e.countReply(e.wall.UnixNano(), "codex")
	progress := e.Memo().Companionship
	if progress.Days != 1 || progress.Codex.Affinity != 1 || progress.Gemini.Affinity != 1 || progress.DeepSeek.Affinity != 0 {
		t.Fatal("wrong credit for simultaneous replies", progress)
	}
	e.Step(0, start.AddDate(0, 0, 7))
	e.countReply(start.UnixNano(), "codex")
	e.countReply(0, "codex")
	if e.memo.Companionship != progress {
		t.Fatal("late or simulated replies counted")
	}
	e.cfg.Pet.Character = prefs.PetClaudeCode
	e.countReply(e.wall.UnixNano(), "codex")
	if got := e.Memo().Companionship; got.Days != 2 || got.Claude.Affinity != 1 || got.Codex.Affinity != 1 {
		t.Fatal("fixed character did not get credit", got)
	}
	if progress.Days != 1 || progress.Claude.Affinity != 0 {
		t.Fatal("mutated published progress")
	}
}

func TestWardrobeReadOnlyByDefault(t *testing.T) {
	e := setup()
	e.menu = &Point{}
	e.memo.Companionship.Days = 3
	e.memo.Companionship.DeepSeek.Outfit = "star"
	before := e.Memo().Companionship
	selectItem := func(id MenuID) {
		e.Apply(Input{Gesture: &Gesture{Kind: GestureMenuSelect, Item: id}})
	}
	selectItem(MenuWardrobe)
	for _, id := range []MenuID{"flower", "crown", MenuPlain, MenuAuto} {
		selectItem(id)
		m := e.companionMenu()
		if e.menu == nil || m.Page != MenuWardrobe || m.WardrobeEditable || m.Trial != "" || m.Wearing != "star" || e.Memo().Companionship != before {
			t.Fatal("read-only wardrobe accepted a change", id, m)
		}
	}
	selectItem(MenuTea)
	if e.companionMenu().Page != MenuTea {
		t.Fatal("cannot leave the wardrobe")
	}
}

func TestWardrobeUsesSharedDaysAndRemembersEachPet(t *testing.T) {
	e := setup()
	WithWardrobeEditing(true)(e)
	e.menuPage = MenuWardrobe
	for day := 1; day <= 14; day++ {
		date := start.AddDate(0, 0, day*2)
		e.Step(0, date)
		e.countPat()
		e.countPat()
		f := advance(e, 0)
		want := 1
		switch {
		case day >= 14:
			want = 7
		case day >= 7:
			want = 5
		case day >= 3:
			want = 3
		}
		if got := e.Memo().Companionship; got.Days != day || got.DeepSeek.Affinity != day || f.Pose.GearStage != want {
			t.Fatalf("day %d, stage %d, progress %+v", day, f.Pose.GearStage, got)
		}
		if day == 1 {
			before := e.Memo().Companionship
			e.chooseCompanion("crown")
			if e.pose().GearStage != 7 || e.Memo().Companionship != before {
				t.Fatal("locked trial changed equipped item")
			}
			e.closeMenu()
			if e.pose().GearStage != 1 {
				t.Fatal("trial survived dismissal")
			}
		}
		if day == 3 {
			e.client = prefs.PetCodex
			if e.pose().GearStage != 3 {
				t.Fatal("unlocks not shared")
			}
			e.chooseCompanion("star")
			e.client = prefs.PetDeepseekHarness
		}
	}
	e.client = prefs.PetCodex
	e.usage(&Today{Tokens: 1e9})
	if e.pose().GearStage != 1 {
		t.Fatal("lost pinned star")
	}
	e.chooseCompanion(MenuPlain)
	if e.pose().GearStage != 0 {
		t.Fatal("headpiece not removed")
	}
	e.chooseCompanion(MenuAuto)
	if e.pose().GearStage != 7 {
		t.Fatal("automatic outfit did not resume")
	}
}

func TestTeaAndPersonalReactions(t *testing.T) {
	for id, want := range map[prefs.PetCharacter]MenuID{
		prefs.PetClaudeCode: Peach, prefs.PetCodex: Cocoa, prefs.PetDeepseekHarness: SeaSalt, prefs.PetGeminiCLI: Soda,
	} {
		t.Run(string(id), func(t *testing.T) {
			e := setup()
			e.client = id
			e.menuPage = MenuTea
			e.memo.Companionship.Shelf.Cups = [4]int{1, 1, 1, 1}
			for _, recipe := range TeaRecipes() {
				drink := recipe.Drink
				if drink == want {
					continue
				}
				if e.teaMenu().FedToday == DailyFeedingLimit {
					e.Step(0, start.AddDate(0, 0, 1))
				}
				e.chooseCompanion(drink)
				m := e.companionMenu()
				if m.Favorite != "" || m.LastDrink != drink || m.Affinity != m.Days {
					t.Fatal("early favorite or farmed points", m)
				}
				advance(e, 4.1)
			}
			e.chooseCompanion(want)
			e.chooseCompanion(want)
			m := e.companionMenu()
			if m.Favorite != want || m.LastDrink != want || m.Affinity != 3 || m.Days != 2 {
				t.Fatal("favorite was not remembered", m)
			}
			for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleJa, prefs.LocaleZhCN} {
				e.cfg.Locale = locale
				s := e.frame().Speech
				if s.Kind != SpeechCompanion || s.Clickable || s.Title == "" || strings.Contains(s.Title, "{{") || strings.Contains(s.Title, "desktopToys.") {
					t.Fatal(locale, s)
				}
			}
			for _, step := range []struct {
				duration float64
				frame    string
			}{{0, "coffee"}, {2.3, "coffee-lift"}, {.4, "coffee-sip"}} {
				f := advance(e, step.duration)
				if f.Pose.Drink != want || f.Pose.Frame != step.frame {
					t.Fatal(f.Pose)
				}
				old := f.Pose
				old.Drink = ""
				if bytes.Equal(e.sprites.Get(old).Pix, f.Pose.Pixels.Pix) {
					t.Fatal("missing cup in", step.frame)
				}
				if step.frame == "coffee-sip" && !hasEffect(f, EffectHeart) {
					t.Fatal("missing hearts")
				}
			}
			if f := advance(e, 1.4); f.Pose.Drink != "" || f.Pose.Clip != "idle" || f.Pose.Face != "sparkle" {
				t.Fatal("did not finish tea", f.Pose)
			}
			e.selectItem(MenuPat)
			if e.companionMenu().Level != 2 || !strings.HasPrefix(e.bubbles[0].line, "care.pat.") {
				t.Fatal("missing familiar reaction")
			}
		})
	}
}

func TestTeaDoesNotLoseWorkOrSwitchCharacterMidSip(t *testing.T) {
	e := setup()
	e.memo.Companionship.Shelf.Cups = [4]int{1, 1, 1, 1}
	e.menu = &e.pos
	e.crew.auto = prefs.PetGeminiCLI
	e.crew.members = []*member{{step: step{act: "write"}}}
	e.chooseCompanion(MenuTea)
	e.chooseCompanion(SeaSalt)
	e.closeMenu()
	e.showReply(&member{id: "r", client: "codex"})
	if f := advance(e, 1); f.Pose.KitID != prefs.PetDeepseekHarness || f.Speech.Kind != SpeechReply || !f.Speech.Clickable {
		t.Fatal(f.Pose, f.Speech)
	}
	e.serve(SeaSalt)
	if f := advance(e, .1); f.Speech.Kind != SpeechReply {
		t.Fatal("lost reply during drink", f.Speech)
	}
	if f := advance(e, 4); f.Pose.KitID != prefs.PetGeminiCLI || f.Pose.Clip != "type" || f.Pose.Drink != "" {
		t.Fatal("did not resume work", f.Pose)
	}
	e.quiet(true)
	e.serve(Soda)
	if f := advance(e, .1); f.Speech.Visible || f.Pose.Drink != Soda {
		t.Fatal("quiet mode", f.Speech, f.Pose)
	}
}

func TestCompanionPanelPlacement(t *testing.T) {
	for _, g := range []Geometry{
		{W: 1280, H: 720, Top: 24, DPR: 2},
		{W: 1024, H: 600, Top: 24, DPR: 2},
		{W: 320, H: 600, Top: 24, DPR: 2},
	} {
		for _, x := range []float64{0, g.W / 2, g.W} {
			for _, y := range []float64{0, g.H} {
				e := setup()
				e.Apply(Input{Geometry: &g})
				e.pos = Point{x, y}
				e.keepOn()
				e.menu = &e.pos
				e.layout.Menu = Rect{W: min(356, g.W-12), H: 332}
				before := e.menuRect()
				e.showReply(&member{id: "one", client: "codex"})
				e.layout.Bubble = Rect{W: 290, H: 56}
				f := advance(e, 0)
				r := f.HitRects.Menu
				if r != before || r.X < 0 || r.X+r.W > g.W || r.Y < g.Top || r.Y+r.H > g.H {
					t.Fatal("unstable or clipped panel", g, r)
				}
				for _, other := range []Rect{f.Pose.Body, f.HitRects.Bubble} {
					if r.X < other.X+other.W && r.X+r.W > other.X && r.Y < other.Y+other.H && r.Y+r.H > other.Y {
						t.Fatal("panel covers pet or work alert", g, r, other)
					}
				}
			}
		}
	}
}

func TestAffinityReactionsAcrossLevels(t *testing.T) {
	for id, kit := range kits {
		e := setup()
		e.client = id
		b := e.memo.Companionship.bond(id)
		b.Affinity = 7
		e.selectItem(MenuPat)
		f := advance(e, .9)
		if b.level() != 3 || f.Pose.Frame == "" || len(kit.Frames[f.Pose.Frame].Rows) == 0 {
			t.Fatal("missing pet-specific pat frame", id, f.Pose.Frame)
		}
		b.Affinity = 15
		e.memo.Companionship.Shelf.Cups = [4]int{2, 2, 2, 2}
		e.serve(favorite(id))
		advance(e, 4.1)
		e.serve(favorite(id))
		if b.level() != 4 || e.bubbles[0].line != "care.again" || strings.Contains(e.frame().Speech.Title, "{{") {
			t.Fatal("missing favorite recognition", id, e.bubbles)
		}
		advance(e, 5)
		b.Affinity = 30
		e.selectItem(MenuPat)
		if b.level() != 5 || e.bubbles[0].line != "care.best."+string(id) {
			t.Fatal("missing best friend reaction", id, e.bubbles)
		}
	}
}
