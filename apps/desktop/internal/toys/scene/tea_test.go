package scene

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestTeaStockIsSharedAndExhaustible(t *testing.T) {
	e := setup()
	e.menuPage = MenuTea
	e.memo.Companionship.Shelf.Cups = [4]int{0, 0, 1, 1}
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
	e.serve(Soda)
	if e.drink != Soda || e.teaMenu().FedToday != 2 {
		t.Fatal("an empty serving or double press used a slot", e.teaMenu())
	}
	advance(e, 4.1)
	empty := e.Memo()
	if empty.Companionship.Shelf.Cups != [4]int{} || empty.Companionship.Gemini.Affinity != 2 || empty.Companionship.DeepSeek.Affinity != 2 {
		t.Fatal(empty)
	}
	next := setup()
	next.Apply(Input{Memo: &empty})
	next.Step(0, start.AddDate(0, 0, 1))
	next.serve(Soda)
	empty.Companionship.Shelf.FedToday = 0
	if next.drink != "" || next.teaMenu().Cups != [4]int{} || next.Memo().Companionship != empty.Companionship {
		t.Fatal("restart or midnight reset empty stock")
	}
}

func TestTeaCreditsOnlyFinalAIAnswers(t *testing.T) {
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
	if got.FedToday != 0 || got.Cups != [4]int{} || got.Balance != (TeaBalance{Turns: 23, Tokens: 16_150_007}) || got.Redeemable != [4]bool{} {
		t.Fatal("incorrect or duplicate credit", got)
	}
	if e.Memo().Companionship.Codex.Affinity != beforeWork+1 {
		t.Fatal("replies should still earn one daily work point")
	}
}

func TestTeaReplyPolledAcrossMidnight(t *testing.T) {
	e := setup()
	before := time.Date(2026, 11, 16, 23, 59, 59, 0, local)
	e.Step(0, before)
	e.memo.Companionship.Shelf = TeaShelf{Balance: TeaBalance{Turns: 79, Tokens: 39_999_900}, FedToday: 2}
	c := textCall("midnight", before.Sub(start))
	pollActivity(t, e, c)
	c = finish(c, 900*time.Millisecond)
	c.TotalTokens = 125
	e.Step(0, before.Add(1100*time.Millisecond))
	pollActivity(t, e, c)
	pollActivity(t, e, c)
	if got := e.teaMenu(); got.Cups != [4]int{} || got.Balance != (TeaBalance{Turns: 80, Tokens: 40_000_025}) || got.FedToday != 0 || e.Memo().Replies != 0 {
		t.Fatal("yesterday's final reply should credit the balance once without changing today's count", got, e.Memo().Replies)
	}
}

func TestTeaPricesStayFixedAcrossPreferenceChanges(t *testing.T) {
	e := setup()
	m := e.Memo()
	m.Companionship.Shelf.Balance = TeaBalance{Turns: 79, Tokens: 39_999_999}
	cfg := e.cfg
	// A saved rule from the old editor cannot change redemption prices.
	raw := []byte(`{"pet":{"size":"large"},"tea":{"peach":{"metric":"turns","goal":1},"cocoa":{"metric":"tokens","goal":1}}}`)
	if err := json.Unmarshal(raw, &cfg.DesktopToysPreferences); err != nil {
		t.Fatal(err)
	}
	e.Apply(Input{At: start.AddDate(0, 0, 1), Prefs: &cfg, Memo: &m})
	e.Apply(Input{Prefs: &cfg})
	if got := e.teaMenu(); got.Redeemable != [4]bool{} || got.Balance != m.Companionship.Shelf.Balance {
		t.Fatal("preferences changed prices or balance", got)
	}
	e.creditTea(1)
	if got := e.teaMenu(); got.Cups != [4]int{} || got.Redeemable != [4]bool{true, true, false, false} {
		t.Fatal("eligible drinks should wait for manual redemption", got)
	}
}

func redeem(e *PetEngine, id MenuID) {
	g := Gesture{Kind: GestureRedeemTea, Item: id}
	for i, r := range TeaRecipes() {
		if r.Drink == id {
			g.Stock = e.teaMenu().Cups[i]
		}
	}
	e.Apply(Input{Gesture: &g})
}

func TestTeaRedemptionSpendsSharedBalancesOnlyOnChoice(t *testing.T) {
	e := setup()
	s := &e.memo.Companionship.Shelf
	s.Balance = TeaBalance{Turns: 119, Tokens: 59_999_999}
	before := *s
	redeem(e, Peach) // closed
	e.menu = &Point{}
	e.menuPage = MenuWardrobe
	redeem(e, Peach)
	e.menuPage = MenuTea
	redeem(e, MenuPat)
	redeem(e, SeaSalt)
	redeem(e, Soda)
	if *s != before {
		t.Fatal("invalid or unaffordable choice spent currency", *s)
	}
	e.creditTea(1)
	if got := e.teaMenu(); got.Redeemable != [4]bool{true, true, true, true} || got.FedToday != 0 || got.Cups != [4]int{} {
		t.Fatal("crossing all prices should allow any choice", got)
	}
	redeem(e, SeaSalt)
	if got := e.teaMenu(); got.Redeemable != [4]bool{false, true, false, true} || got.Balance != (TeaBalance{Tokens: 60_000_000}) || got.Cups != [4]int{0, 0, 1, 0} || got.FedToday != 0 {
		t.Fatal("sea salt must spend only turns", got)
	}
	redeem(e, Soda)
	if *s != (TeaShelf{Cups: [4]int{0, 0, 1, 1}}) || e.drink != "" || e.memo.Companionship.DeepSeek != (Bond{}) {
		t.Fatal("redeeming must not feed, give affinity or a stamp", e.memo.Companionship)
	}
}

func TestStaleTeaRedemptionCannotSpendTwice(t *testing.T) {
	e := setup()
	e.menu = &Point{}
	e.menuPage = MenuTea
	e.memo.Companionship.Shelf.Balance.Turns = 160
	press := Input{Gesture: &Gesture{Kind: GestureRedeemTea, Item: Peach, Stock: 0}}
	e.Apply(press)
	e.Apply(press)
	if got := e.teaMenu(); got.Cups[0] != 1 || got.Balance.Turns != 80 || !got.Redeemable[0] {
		t.Fatal("stale click spent twice or blocked a new redemption", got)
	}
}

func TestTeaDailyFeedingLimitSharedAcrossPetsAndRestarts(t *testing.T) {
	e := setup()
	e.menu = &Point{}
	e.menuPage = MenuTea
	e.memo.Companionship.Shelf.Balance = TeaBalance{Turns: 200, Tokens: 160_000_000}
	redeem(e, Peach)
	redeem(e, Cocoa)
	redeem(e, Soda)
	redeem(e, SeaSalt)
	if got := e.teaMenu(); got.Cups != [4]int{1, 1, 1, 1} || got.Balance != (TeaBalance{Tokens: 60_000_000}) || got.FedToday != 0 {
		t.Fatal("redemption should be limited only by balance", got)
	}
	e.serve(Peach)
	advance(e, 4.1)
	e.client = prefs.PetGeminiCLI
	e.serve(Cocoa)
	advance(e, 4.1)
	before := e.Memo()
	e.serve(Soda)
	if e.Memo().Companionship != before.Companionship || e.drink != "" || e.teaMenu().FedToday != 2 {
		t.Fatal("a third feeding changed the shelf, animation or bond", e.teaMenu())
	}

	next := setup()
	next.Apply(Input{Memo: &before})
	next.menu = &Point{}
	next.menuPage = MenuTea
	next.serve(SeaSalt)
	if next.Memo().Companionship != before.Companionship || next.drink != "" {
		t.Fatal("reload reopened a feeding slot")
	}
	next.creditTea(100_000_000)
	redeem(next, Soda)
	redeem(next, Soda)
	want := TeaShelf{FedToday: 2, Cups: [4]int{0, 0, 1, 3}, Balance: TeaBalance{Turns: 1, Tokens: 40_000_000}}
	if got := next.Memo().Companionship.Shelf; got != want {
		t.Fatal("full pets should still allow earning and redemption", got)
	}
	next.Step(0, start.AddDate(0, 0, 1))
	want.FedToday = 0
	if got := next.Memo().Companionship.Shelf; got != want {
		t.Fatal("midnight should reset only the feeding count", got)
	}
	next.serve(Soda)
	if got := next.teaMenu(); got.FedToday != 1 || got.Cups[3] != 2 || got.Stamps != 1 || !got.Sipping {
		t.Fatal("stored tea should be available the next day", got)
	}
}

func TestTeaLargeBalancesAndFullShelf(t *testing.T) {
	e := setup()
	e.menu = &Point{}
	e.menuPage = MenuTea
	s := &e.memo.Companionship.Shelf
	s.Cups[1] = MaxMemoCount
	s.Balance = TeaBalance{Turns: math.MaxInt64, Tokens: 99}
	e.creditTea(-1)
	if s.Balance.Tokens != 99 {
		t.Fatal("negative credit reduced balance")
	}
	e.creditTea(math.MaxInt64)
	redeem(e, Cocoa)
	if s.Balance != (TeaBalance{Turns: math.MaxInt64, Tokens: math.MaxInt64}) || s.Cups[1] != MaxMemoCount || s.FedToday != 0 || e.teaMenu().Redeemable[1] {
		t.Fatal("overflow or debit for a full shelf", *s)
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
				if e.teaMenu().FedToday == DailyFeedingLimit {
					e.Step(0, start.AddDate(0, 0, 1))
				}
				e.serve(favorite(id))
				if got := e.teaMenu().Stamps; got != min(i, StampsPerMug) || e.pose().Mug != (i >= StampsPerMug) {
					t.Fatal("incorrect mug unlock", i, got)
				}
				if i == StampsPerMug && (len(e.bubbles) == 0 || e.bubbles[0].line != "care.mugReady") {
					t.Fatal("no unlock reaction")
				}
				advance(e, 4.1)
			}
			if got := e.companionMenu(); got.Affinity != 4 || got.Days != 2 {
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
