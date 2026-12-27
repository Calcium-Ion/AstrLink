package scene

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestTeaStockIsSharedAndExhaustible(t *testing.T) {
	e := setup()
	e.menuPage = MenuTea
	e.memo.Companionship.Shelf.Cups = [4]int{1, 1, 1, 1}
	e.serve(SeaSalt)
	advance(e, 1)
	before := e.Memo().Companionship
	e.chooseCompanion(Cocoa)
	e.chooseCompanion(SeaSalt)
	if e.Memo().Companionship != before || e.drink != SeaSalt || e.sipTime < .99 {
		t.Fatal("double press spent an extra cup or restarted animation")
	}
	advance(e, 3.2)
	before = e.Memo().Companionship
	e.client = prefs.PetGeminiCLI
	e.serve(SeaSalt)
	if e.Memo().Companionship != before || e.drink != "" {
		t.Fatal("character switch refilled an empty slot")
	}
	for _, d := range []MenuID{Soda, Peach, Cocoa} {
		e.serve(d)
		if e.drink != d {
			t.Fatal("a stocked cup should be available on the same day", d)
		}
		advance(e, 4.1)
	}
	empty := e.Memo()
	if empty.Companionship.Shelf.Cups != [4]int{} || empty.Companionship.Gemini.Affinity != 2 || empty.Companionship.DeepSeek.Affinity != 2 {
		t.Fatal(empty)
	}
	next := setup()
	next.Apply(Input{Memo: &empty})
	next.Step(0, start.AddDate(0, 0, 1))
	next.serve(Soda)
	if next.drink != "" || next.teaMenu().Cups != [4]int{} || next.Memo().Companionship != empty.Companionship {
		t.Fatal("restart or midnight reset empty stock")
	}
}

func TestTeaAwardsOnlyFinalAIAnswers(t *testing.T) {
	e := setup()
	old := finish(textCall("old", -time.Second), time.Millisecond)
	old.TotalTokens = 1_000_000
	pollActivity(t, e, old)
	e.selectItem(MenuPat)
	e.usage(&Today{Tokens: 9_000_000})
	e.readIdle(Idle{Available: true, IdleDuration: time.Hour})
	e.readIdle(Idle{Available: true})
	advance(e, 2)
	var calls []call
	for _, kind := range []string{"tool", "helper", "reasoning", "failed", "cancelled", "blocked", "pending", "child"} {
		c := finish(textCall(kind, time.Second), time.Millisecond)
		c.TotalTokens = 1_000_000
		switch kind {
		case "helper":
			c.Side = true
		case "tool", "reasoning":
			c.Output.Kind = contract.OutputKind(kind)
			c.Output.Tools = []string{"Read", "Write"}
		case "child":
			root := contract.SessionID("old")
			c.ParentSessionID = &root
		case "pending":
			c.CompletedAt = nil
			c.Status = contract.RequestStatusPending
		default:
			c.Status = contract.RequestStatus(kind)
		}
		calls = append(calls, c)
	}
	calls = append(calls, old)
	pollActivity(t, e, calls...)
	if e.Memo().Companionship.Shelf != (TeaShelf{}) {
		t.Fatal("history, interaction, total usage summary or non-answer earned tea", e.teaMenu())
	}
	advance(e, 2)
	beforeWork := e.Memo().Companionship.Codex.Affinity
	for i := range 23 {
		c := finish(textCall("real", 3*time.Second+time.Duration(i)*time.Millisecond), time.Millisecond)
		if i == 0 {
			c.TotalTokens = 16_150_007
			c.OutputTokens = 8
		}
		calls = append(calls, c)
	}
	pollActivity(t, e, calls...)
	pollActivity(t, e, calls...)
	got := e.teaMenu()
	if got.EarnedToday != 1 || got.Cups != [4]int{0, 1, 0, 0} || got.Progress != [4]int64{23, 1_150_007, 23, 16_150_007} {
		t.Fatal("wrong cup counts, missing carry or duplicate credit", got)
	}
	if e.Memo().Companionship.Codex.Affinity != beforeWork+1 {
		t.Fatal("replies should still earn one daily work point")
	}
}

func TestTeaReplyPolledAcrossMidnight(t *testing.T) {
	e := setup()
	before := time.Date(2026, 11, 16, 23, 59, 59, 0, local)
	e.Step(0, before)
	e.advanceTea(29, 14_999_900)
	c := textCall("midnight", before.Sub(start))
	pollActivity(t, e, c)
	c = finish(c, 900*time.Millisecond)
	c.TotalTokens = 125
	e.Step(0, before.Add(1100*time.Millisecond))
	pollActivity(t, e, c)
	pollActivity(t, e, c)
	if got := e.teaMenu(); got.Cups != [4]int{1, 1, 0, 0} || got.Progress != [4]int64{0, 25, 30, 15_000_025} || got.EarnedToday != 2 || e.Memo().Replies != 0 {
		t.Fatal("yesterday's final reply should earn tea once without changing today's count", got, e.Memo().Replies)
	}
}

func TestTeaRewardsStayFixedAcrossPreferenceChanges(t *testing.T) {
	e := setup()
	e.advanceTea(29, 14_999_999)
	m := e.Memo()
	next := setup()
	cfg := next.cfg
	// An old saved editor value must not let one reply buy a cup.
	raw := []byte(`{"pet":{"size":"large"},"tea":{"peach":{"metric":"turns","goal":1},"cocoa":{"metric":"tokens","goal":1}}}`)
	if err := json.Unmarshal(raw, &cfg.DesktopToysPreferences); err != nil {
		t.Fatal(err)
	}
	next.Apply(Input{At: start.AddDate(0, 0, 1), Prefs: &cfg, Memo: &m})
	next.Apply(Input{Prefs: &cfg})
	if got := next.teaMenu(); got.Cups != [4]int{} || got.Progress != [4]int64{29, 14_999_999, 29, 14_999_999} {
		t.Fatal("preferences changed tea progress", got)
	}
	next.advanceTea(1, 1)
	if got := next.teaMenu(); got.Cups != [4]int{1, 1, 0, 0} || got.Progress != [4]int64{0, 0, 30, 15_000_000} {
		t.Fatal("first thresholds", got)
	}
}

func TestTeaDailyLimitSharedAcrossPetsAndRestarts(t *testing.T) {
	e := setup()
	e.advanceTea(30, 15_000_000)
	if got := e.teaMenu(); got.Cups != [4]int{1, 1, 0, 0} || got.EarnedToday != 2 {
		t.Fatal(got)
	}
	e.serve(Peach)
	advance(e, 4.1)
	e.client = prefs.PetGeminiCLI
	e.serve(Cocoa)
	advance(e, 4.1)
	m := e.Memo()
	if m.Companionship.Shelf.Cups != [4]int{} {
		t.Fatal("could not spend today's cups")
	}
	next := setup()
	next.Apply(Input{Memo: &m})
	next.advanceTea(100, 100_000_000)
	if next.Memo().Companionship.Shelf != m.Companionship.Shelf {
		t.Fatal("drinking, switching or reloading reopened a slot or banked excess", next.teaMenu())
	}
	next.Step(0, start.AddDate(0, 0, 1))
	if got := next.teaMenu(); got.EarnedToday != 0 || got.Cups != [4]int{} || got.Progress != [4]int64{0, 0, 30, 15_000_000} {
		t.Fatal("midnight should only reopen the two slots", got)
	}
	next.advanceTea(29, 14_999_999)
	next.advanceTea(1, 1)
	if got := next.teaMenu(); got.EarnedToday != 2 || got.Cups != [4]int{0, 0, 1, 1} || got.Progress != [4]int64{29, 14_999_999, 0, 0} {
		t.Fatal("simultaneous thresholds should preserve the other two balances", got)
	}
	next.Step(0, start.AddDate(0, 0, 2))
	next.advanceTea(1, 1)
	if got := next.teaMenu(); got.EarnedToday != 2 || got.Cups != [4]int{1, 1, 1, 1} || got.Progress != [4]int64{0, 0, 1, 1} {
		t.Fatal("saved progress should finish on the next day", got)
	}
}

func TestTeaConcurrentThresholdsAndLargeAnswers(t *testing.T) {
	e := setup()
	s := &e.memo.Companionship.Shelf
	s.EarnedToday = 1
	s.Progress = [4]TeaProgress{{Turns: 29}, {Tokens: 14_999_999}, {Turns: 59}, {Tokens: 29_999_999}}
	e.advanceTea(1, 1)
	if got := e.teaMenu(); got.Cups != [4]int{0, 0, 0, 1} || got.EarnedToday != 2 || got.Progress != [4]int64{29, 14_999_999, 59, 0} {
		t.Fatal("the last slot should go to a rare drink without losing other balances", got)
	}
	e.Step(0, start.AddDate(0, 0, 1))
	e.advanceTea(1, 1)
	if got := e.teaMenu(); got.Cups != [4]int{0, 1, 1, 1} || got.EarnedToday != 2 {
		t.Fatal(got)
	}
	e = setup()
	e.advanceTea(1, 100_000_000)
	got := e.teaMenu()
	if got.EarnedToday != 2 || got.Cups[1]+got.Cups[3] != 2 {
		t.Fatal("one large reply exceeded the daily limit", got)
	}
}

func TestTeaNoPassiveOrDemoRefills(t *testing.T) {
	e := setup()
	e.Apply(Input{Reading: &Reading{Sample: true}})
	e.t = 10000
	advance(e, 60)
	e.readIdle(Idle{Available: true, IdleDuration: time.Hour})
	e.Step(0, e.wall)
	e.readIdle(Idle{Available: true})
	e.countPat()
	e.greet()
	if e.Memo().Companionship.Shelf != (TeaShelf{}) {
		t.Fatal(e.teaMenu())
	}
}

func TestFavoriteMugIsEarnedAndReused(t *testing.T) {
	for id := range kits {
		t.Run(string(id), func(t *testing.T) {
			e := setup()
			e.client = id
			e.memo.Companionship.Shelf = TeaShelf{Cups: [4]int{4, 4, 4, 4}}
			for i := 1; i <= StampsPerMug+1; i++ {
				e.serve(favorite(id))
				if got := e.teaMenu().Stamps; got != min(i, StampsPerMug) || e.pose().Mug != (i >= StampsPerMug) {
					t.Fatal("incorrect mug unlock", i, got)
				}
				if i == StampsPerMug && (len(e.bubbles) == 0 || e.bubbles[0].line != "care.mugReady") {
					t.Fatal("no unlock reaction")
				}
				advance(e, 4.1)
			}
			if got := e.companionMenu(); got.Affinity != 2 || got.Days != 1 {
				t.Fatal("same-day stamp farming also awarded affinity", got)
			}
			e.t = 10
			e.crew.members = []*member{{step: step{act: "wait"}}}
			before := e.Memo().Companionship
			pose := e.pose()
			if !pose.Mug || pose.Clip != "coffee" || pose.Drink != "" {
				t.Fatal("missing permanent mug in wait animation", pose)
			}
			for _, frame := range []string{"coffee", "coffee-lift", "coffee-sip"} {
				pose.Frame = frame
				pose.Mug = false
				plain := e.sprites.Get(pose)
				pose.Mug = true
				if bytes.Equal(plain.Pix, e.sprites.Get(pose).Pix) {
					t.Fatal("sprite cache hid mug", frame)
				}
			}
			if e.Memo().Companionship != before {
				t.Fatal("idle animation consumed a drink")
			}
		})
	}
}
