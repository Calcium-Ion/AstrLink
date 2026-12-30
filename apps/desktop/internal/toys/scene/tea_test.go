package scene

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func buyCup(t *testing.T, e *PetEngine, id MenuID) {
	t.Helper()
	e.menu = &Point{}
	e.locateDrink(id, "")
	before := e.teaMenu()
	e.Apply(Input{Gesture: &Gesture{Kind: GestureBuyTea, Item: id, Offer: before.TeaOffer}})
	after := e.teaMenu()
	if after.Stock(id) != before.Stock(id)+1 || after.FedToday != before.FedToday || after.Book != before.Book || after.Gain != before.Gain {
		t.Fatal("purchase must add one cup without feeding", id, before, after)
	}
}

func TestTeaStockIsSharedAndExhaustible(t *testing.T) {
	e := setup()
	e.menuPage = MenuTea
	e.memo.Companionship.Shelf.Cups = TeaStock{0, 0, 0, 1}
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
	if empty.Companionship.Shelf.Cups != (TeaStock{}) || empty.Companionship.Gemini.Affinity != 2 || empty.Companionship.DeepSeek.Affinity != 2 {
		t.Fatal(empty)
	}
	next := setup()
	next.Apply(Input{Memo: &empty})
	next.Step(0, start.AddDate(0, 0, 1))
	empty.Companionship.Shelf.FedToday = 0
	if next.drink != "" || *next.teaMenu().Cups != (TeaStock{}) || next.Memo().Companionship != empty.Companionship {
		t.Fatal("restart or midnight reset empty stock")
	}
}

func TestTeaFeedbackFollowsThePetAndDay(t *testing.T) {
	e := setup()
	e.memo.Companionship.Shelf.Cups = TeaStock{1, 0, 0, 1}
	e.quiet(true)
	e.serve(Peach)
	if f := advance(e, 0); f.Speech.Visible || !hasEffect(f, EffectSpark) || hasEffect(f, EffectHeart) {
		t.Fatal("quiet mode should keep the ordinary drink's visual reaction", f.Speech, f.Effects)
	}
	e.serve(Soda)
	advance(e, 4.1)
	first := e.teaMenu()
	if !first.ServedToday || first.Sipping || first.Gain.Affinity != 1 || !first.Gain.Fresh || first.Gain.NewGear == 0 {
		t.Fatal("lost the last successful feed", first)
	}
	e.client = prefs.PetGeminiCLI
	if m := e.teaMenu(); m.ServedToday || m.Gain != (TeaGain{}) {
		t.Fatal("another pet inherited the result", m)
	}
	e.cfg.Level = prefs.ToyCalm
	e.serve(Soda)
	if f := advance(e, 0); hasEffect(f, EffectSpark) {
		t.Fatal("calm mode should suppress sparks", f.Effects)
	}
	if m := e.teaMenu(); !m.ServedToday || m.Gain != (TeaGain{Affinity: 2, Stamp: true, Fresh: true}) {
		t.Fatal("first favorite should earn both points and a stamp", m)
	}
	advance(e, 4.1)
	memo := e.Memo()
	e.client = prefs.PetDeepseekHarness
	if m := e.teaMenu(); !m.ServedToday || m.Gain != first.Gain {
		t.Fatal("lost the first pet's result", m)
	}
	e.Step(0, start.AddDate(0, 0, 1))
	if m := e.teaMenu(); m.ServedToday || m.Gain != (TeaGain{}) {
		t.Fatal("yesterday's feedback survived midnight", m)
	}
	restored := setup()
	restored.Apply(Input{Memo: &memo})
	if m := restored.teaMenu(); !m.ServedToday || m.Gain != (TeaGain{}) {
		t.Fatal("a restored menu should show the drink without replaying rewards", m)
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
	if got.FedToday != 0 || *got.Cups != (TeaStock{}) || got.Balance != (TeaBalance{Turns: 23, Tokens: 16_150_007}) {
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
	if got := e.teaMenu(); *got.Cups != (TeaStock{}) || got.Balance != (TeaBalance{Turns: 80, Tokens: 40_000_025}) || got.FedToday != 0 || e.Memo().Replies != 0 {
		t.Fatal("yesterday's final reply should credit the balance once without changing today's count", got, e.Memo().Replies)
	}
}

func TestTeaPricesStayFixedAcrossPreferenceChanges(t *testing.T) {
	e := setup()
	m := e.Memo()
	m.Companionship.Shelf.Balance = TeaBalance{Turns: 39, Tokens: 39_999_999}
	cfg := e.cfg
	// A saved rule from the old editor cannot change redemption prices.
	raw := []byte(`{"pet":{"size":"large"},"tea":{"peach":{"metric":"turns","goal":1},"cocoa":{"metric":"tokens","goal":1}}}`)
	if err := json.Unmarshal(raw, &cfg.DesktopToysPreferences); err != nil {
		t.Fatal(err)
	}
	e.Apply(Input{At: start.AddDate(0, 0, 1), Prefs: &cfg, Memo: &m})
	e.Apply(Input{Prefs: &cfg})
	e.serve(Grape)
	advance(e, 4.1)
	if got := e.teaMenu(); got.CanBuy(Peach) || got.CanBuy(Cocoa) || got.Balance != m.Companionship.Shelf.Balance {
		t.Fatal("preferences changed prices or balance", got)
	}
	e.creditTea(1)
	if got := e.teaMenu(); *got.Cups != (TeaStock{}) || !got.CanBuy(Peach) || !got.CanBuy(Cocoa) || got.CanBuy(SeaSalt) || got.CanBuy(Soda) {
		t.Fatal("separate prices changed or generated inventory", got)
	}
}

func TestTeaOrderValidatesDisplayedTerms(t *testing.T) {
	e := setup()
	s := &e.memo.Companionship.Shelf
	s.Balance = TeaBalance{Turns: 120, Tokens: 60_000_000}
	before := e.Memo().Companionship
	press := func(id MenuID, o TeaOffer) {
		e.Apply(Input{Gesture: &Gesture{Kind: GestureServeTea, Item: id, Offer: o}})
	}
	old := e.teaMenu().TeaOffer
	press(WhitePeach, old)
	e.menu = &Point{}
	e.menuPage = MenuWardrobe
	press(WhitePeach, old)
	e.menuPage = MenuTea
	press(Soda, old)
	press(MenuPat, old)
	e.client = prefs.PetGeminiCLI
	press(WhitePeach, old)
	e.client = prefs.PetDeepseekHarness
	e.chooseCompanion(MenuSpecial)
	press(WhitePeach, old)
	press(Ocean, e.teaMenu().TeaOffer)
	if before != e.Memo().Companionship {
		t.Fatal("invalid order changed progress")
	}
	e.chooseCompanion(MenuFruit)
	press(WhitePeach, old)
	press(WhitePeach, old)
	advance(e, 4.2)
	press(WhitePeach, old)
	if s.Balance != before.Shelf.Balance || s.FedToday != 1 || e.drink != "" {
		t.Fatal("duplicate or stale free order spent balance", s)
	}
	e.chooseCompanion(MenuClassic)
	empty := e.teaMenu().TeaOffer
	press(SeaSalt, empty)
	if s.Balance != before.Shelf.Balance || s.FedToday != 1 {
		t.Fatal("feed with no stock spent balance", s)
	}
	buyCup(t, e, SeaSalt)
	press(SeaSalt, empty)
	if s.Balance != (TeaBalance{Tokens: 60_000_000}) || s.FedToday != 1 || e.teaMenu().Stock(SeaSalt) != 1 {
		t.Fatal("purchase or queued tap consumed a serving", s)
	}
	press(SeaSalt, e.teaMenu().TeaOffer)
	if s.Balance != (TeaBalance{Tokens: 60_000_000}) || s.FedToday != 2 || e.teaMenu().Stock(SeaSalt) != 0 {
		t.Fatal("feed did not use stored cup", s)
	}
	advance(e, 4.1)
	press(Soda, e.teaMenu().TeaOffer)
	if s.Balance.Tokens != 60_000_000 {
		t.Fatal("full pet charged again")
	}
	e.Step(0, start.AddDate(0, 0, 1))
	e.chooseCompanion(MenuFruit)
	press(WhitePeach, old)
	if s.FedToday != 0 {
		t.Fatal("yesterday’s button still worked")
	}
}

func TestTeaDailyFeedingLimitSharedAcrossPetsAndRestarts(t *testing.T) {
	e := setup()
	s := &e.memo.Companionship.Shelf
	s.Balance = TeaBalance{Turns: 40, Tokens: 60_000_000}
	s.Cups = TeaStock{1, 0, 0, 1}
	e.serve(Peach)
	if s.Cups != (TeaStock{1, 0, 0, 1}) {
		t.Fatal("free sample used stored tea")
	}
	advance(e, 4.1)
	e.client = prefs.PetGeminiCLI
	e.serve(Soda)
	advance(e, 4.1)
	before := e.Memo()
	if s.Cups != (TeaStock{1, 0, 0, 0}) || s.Balance.Tokens != 60_000_000 || s.FedToday != 2 {
		t.Fatal("inventory did not precede debit", s)
	}
	next := setup()
	next.Apply(Input{Memo: &before})
	next.serve(Peach)
	if next.Memo().Companionship != before.Companionship || next.drink != "" {
		t.Fatal("reload reopened a feeding slot")
	}
	next.creditTea(1)
	next.Step(0, start.AddDate(0, 0, 1))
	next.serve(Soda)
	advance(next, 4.1)
	buyCup(t, next, Soda)
	next.serve(Soda)
	if got := next.teaMenu(); got.Balance != (TeaBalance{Turns: 41, Tokens: 1}) || got.Stamps != 3 || got.FedToday != 2 || got.Stock(Peach) != 1 {
		t.Fatal("wrong daily reset, credit or token debit", got)
	}
}

func TestTeaLargeBalancesAndFullShelf(t *testing.T) {
	e := setup()
	s := &e.memo.Companionship.Shelf
	s.Cups[1] = MaxMemoCount
	s.Balance = TeaBalance{Turns: math.MaxInt64, Tokens: 99}
	e.creditTea(-1)
	if s.Balance.Tokens != 99 {
		t.Fatal("negative credit reduced balance")
	}
	e.creditTea(math.MaxInt64)
	e.serve(Cocoa)
	if s.Balance != (TeaBalance{Turns: math.MaxInt64, Tokens: math.MaxInt64}) || s.Cups[1] != MaxMemoCount || s.FedToday != 1 {
		t.Fatal("overflow or debit for a free sample", s)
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
			e.memo.Companionship.Shelf = TeaShelf{Cups: TeaStock{4, 4, 4, 4}}
			for i := 1; i <= StampsPerMug+1; i++ {
				if e.teaMenu().FedToday == DailyFeedingLimit {
					e.Step(0, start.AddDate(0, 0, 1))
				}
				e.serve(favorite(id))
				want := TeaGain{Stamp: i <= StampsPerMug}
				if i == 1 || i == 3 {
					want.Affinity = 2
				}
				if got := e.teaMenu().Gain; got.Stamp != want.Stamp || got.Affinity != want.Affinity || got.Fresh != (i == 1) || (i == 3 && got.NewGear == 0) {
					t.Fatalf("cup %d: gain %+v, want %+v", i, got, want)
				}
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

func TestAllTastingsAndUnlocksAcrossRestarts(t *testing.T) {
	for id := range kits {
		t.Run(string(id), func(t *testing.T) {
			e := setup()
			e.client = id
			e.memo.Companionship.Shelf.Balance = TeaBalance{Turns: 10_000, Tokens: 1_000_000_000}
			drinks := []MenuID{Peach, Grape, Jasmine, Soda, WhitePeach, Blueberry, SeaSalt, Strawberry, BrownSugar, Cocoa, Latte, Osmanthus, Nebula, Ocean, Sunset, Stardust, Grape, favorite(id), favorite(id), Peach}
			for i, drink := range drinks {
				if i > 0 && i%2 == 0 {
					e.Step(0, start.AddDate(0, 0, i/2))
				}
				e.menu = &Point{}
				e.locateDrink(drink, "")
				m := e.teaMenu()
				if i == 0 {
					e.serve(Nebula)
					if e.drink != "" || e.teaMenu() != m {
						t.Fatal("locked drink consumed sample")
					}
				}
				if !m.Book.Available(drink) {
					t.Fatal("missing recipe", drink, m.Book)
				}
				before := e.Memo()
				if m.FedToday > 0 {
					buyCup(t, e, drink)
				}
				e.orderTea(Gesture{Kind: GestureServeTea, Item: drink, Offer: e.teaMenu().TeaOffer})
				got := e.teaMenu()
				if got.Book.Count(drink) != m.Book.Count(drink)+1 || got.Gain.Fresh != (m.Book.Count(drink) == 0) || e.pose().Drink != drink {
					t.Fatal("wrong tasting", drink, got)
				}
				if before.Companionship.bond(id).Book != m.Book {
					t.Fatal("snapshot changed")
				}
				if i == 5 || i == 7 || i == 4 || i == 10 {
					if got.Gain.NewMix == 0 {
						t.Fatal("missing recipe unlock", drink)
					}
				} else if got.Gain.NewMix != 0 {
					t.Fatal("unexpected new recipe", drink)
				}
				if len(Recipe(drink).Ingredients) > 0 && got.Gain.Affinity != 1+(1-i%2) {
					t.Fatal("missing first special bonus", drink, got.Gain)
				}
				if i == 15 && !got.Book.Owns(id, "night") {
					t.Fatal("missing final special reward")
				}
				if i == 18 && got.Book.Owns(id, "crown") {
					t.Fatal("crown before 20 cups")
				}
				memo := e.Memo()
				memo.Companionship.Normalize()
				next := setup()
				next.Apply(Input{At: e.wall, Memo: &memo})
				restored := next.teaMenu()
				if restored.Book != got.Book || restored.FedToday != got.FedToday || restored.Gain != (TeaGain{}) || restored.Matched != got.Matched || next.pose().GearStage != e.pose().GearStage {
					t.Fatal("lost progress after reload", drink, got, restored)
				}
				e = next
			}
			book := e.teaMenu().Book
			for _, item := range Headpieces() {
				if !book.Owns(id, item.ID) {
					t.Fatal("missing reward", item)
				}
			}
			if e.pose().GearStage != Piece("crown").Stage {
				t.Fatal("latest should be crown")
			}
		})
	}
}

func TestWishesProvideSecondCluesAndOnlyOneBonus(t *testing.T) {
	for id := range kits {
		seen := map[MenuID]bool{}
		for d := range 12 {
			e := setup()
			e.client = id
			e.Step(0, start.AddDate(0, 0, d))
			wish := e.teaMenu().Wish
			if seen[wish] || len(Recipe(wish).Ingredients) != 0 {
				t.Fatal("repeated or locked wish", id, wish)
			}
			seen[wish] = true
			wrong := WhitePeach
			if wish == wrong {
				wrong = Grape
			}
			e.serve(wrong)
			m := e.teaMenu()
			if m.Matched || m.Gain.Wish || m.Gain.Affinity != 1 || len(e.bubbles) != 1 || e.bubbles[0].line != "care."+m.Clue(wrong) {
				t.Fatal("missing second clue", id, m)
			}
			for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
				e.cfg.Locale = locale
				title := e.frame().Speech.Title
				if title == "" || strings.Contains(title, "desktopToys.") {
					t.Fatal("missing clue", wish, locale, title)
				}
			}
			advance(e, 4.1)
			e.memo.Companionship.Shelf.Balance = TeaBalance{Turns: 120, Tokens: 60_000_000}
			buyCup(t, e, wish)
			e.serve(wish)
			hit := e.teaMenu()
			points := 1
			if wish == favorite(id) {
				points++
			}
			if !hit.Gain.Wish || hit.Gain.Affinity != points || !hit.Matched || hit.FedToday != 2 || e.bubbles[0].line != "care.wishHit" {
				t.Fatal("incorrect bonus", id, hit)
			}
			e.Step(0, start.AddDate(0, 0, d+1))
			if next := e.teaMenu(); next.Wish == wish || next.Matched || next.FedToday != 0 || next.Book != hit.Book || len(e.bubbles) != 0 {
				t.Fatal("daily reset", next)
			}
		}
	}
}

func TestTrackedRewardAndRecipeCanUnlockTogether(t *testing.T) {
	e := setup()
	b := e.memo.Companionship.bond(e.client)
	for _, drink := range []MenuID{Soda, Blueberry, Peach, Grape} {
		b.Book.Counts[drinkIndex[drink]] = 1
	}
	e.chooseCompanion(MenuWardrobe)
	e.chooseCompanion("peachpin")
	e.chooseCompanion(MenuFollow)
	if e.teaTarget != WhitePeach || e.trial != "" {
		t.Fatal("wrong drink suggested", e.teaTarget)
	}
	e.serve(WhitePeach)
	m := e.teaMenu()
	if m.Gain.NewGear == 0 || m.Gain.NewMix != 1<<drinkIndex[Nebula]|1<<drinkIndex[Sunset] || e.companionMenu().Wearing != "peachpin" || m.Track != "" {
		t.Fatal(m)
	}
	e.chooseCompanion(MenuBook)
	if got := e.teaMenu().Gain; got.NewMix != 0 || got.NewGear == 0 {
		t.Fatal("reading book should only dismiss new recipes", got)
	}
	e.chooseCompanion(MenuWardrobe)
	if e.teaMenu().Gain.NewGear != 0 {
		t.Fatal("gear notification never cleared")
	}
}

func TestTeaPurchaseIsIndependentAndRejectsStaleOrders(t *testing.T) {
	e := setup()
	shelf := &e.memo.Companionship.Shelf
	shelf.Balance = TeaBalance{Turns: 240, Tokens: 60_000_000}
	e.menuPage = MenuTea
	initial := e.Memo().Companionship
	buy := func(id MenuID, offer TeaOffer) {
		e.Apply(Input{Gesture: &Gesture{Kind: GestureBuyTea, Item: id, Offer: offer}})
	}
	offer := e.teaMenu().TeaOffer
	buy(WhitePeach, offer)
	e.menu = &Point{}
	e.chooseCompanion(MenuBook)
	buy(WhitePeach, offer)
	e.chooseCompanion(MenuTea)
	buy(Cocoa, offer)
	e.client = prefs.PetGeminiCLI
	buy(WhitePeach, offer)
	e.client = prefs.PetDeepseekHarness
	e.chooseCompanion(MenuSpecial)
	buy(Nebula, e.teaMenu().TeaOffer)
	if e.Memo().Companionship != initial {
		t.Fatal("invalid purchase changed progress")
	}
	e.chooseCompanion(MenuFruit)
	buy(WhitePeach, offer)
	buy(WhitePeach, offer)
	if offer.Stock(WhitePeach) != 0 {
		t.Fatal("purchase mutated the displayed offer")
	}
	if got := e.teaMenu(); got.Stock(WhitePeach) != 1 || got.Balance.Turns != 180 || got.FedToday != 0 || !got.Bought || e.drink != "" || e.memo.Companionship.DeepSeek != initial.DeepSeek {
		t.Fatal("purchase charged twice or spent trial", got)
	}
	e.serve(WhitePeach)
	if e.teaMenu().Stock(WhitePeach) != 1 {
		t.Fatal("free first cup consumed paid inventory")
	}
	buyCup(t, e, Blueberry)
	advance(e, 4.1)
	e.serve(Blueberry)
	if e.teaMenu().Stock(Blueberry) != 0 || shelf.Balance.Tokens != 30_000_000 || shelf.FedToday != 2 {
		t.Fatal("token drink debited twice", shelf)
	}
	advance(e, 4.1)
	buyCup(t, e, Grape)
	if !e.teaMenu().Full() || e.teaMenu().CanServe(Grape) {
		t.Fatal("purchase reset daily limit")
	}
	saved := e.Memo()
	stale := e.teaMenu().TeaOffer
	e.Step(0, start.AddDate(0, 0, 1))
	buy(Grape, stale)
	if shelf.Balance != saved.Companionship.Shelf.Balance || e.teaMenu().Stock(Grape) != 1 {
		t.Fatal("stale purchase spent funds after rollover")
	}
}

func TestEveryDrinkCanBeStockedAndConsumed(t *testing.T) {
	for _, r := range TeaRecipes() {
		t.Run(string(r.Drink), func(t *testing.T) {
			e := setup()
			s := &e.memo.Companionship.Shelf
			s.FedToday = 1
			b := &e.memo.Companionship.DeepSeek
			for _, part := range r.Ingredients {
				b.Book.Counts[drinkIndex[part]] = 1
			}
			*s.Balance.amount(r) = r.Cost
			buyCup(t, e, r.Drink)
			if s.Balance != (TeaBalance{}) || e.teaMenu().CanBuy(r.Drink) || !e.teaMenu().CanServe(r.Drink) {
				t.Fatal("availability after purchase", r, s)
			}
			e.serve(r.Drink)
			if s.Cups != (TeaStock{}) || s.FedToday != 2 || e.drink != r.Drink || b.Book.Count(r.Drink) != 1 {
				t.Fatal("incorrect serving", r, s)
			}
		})
	}
}
