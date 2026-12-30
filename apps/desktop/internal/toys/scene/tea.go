package scene

import (
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

const (
	StampsPerMug      = 3
	DailyFeedingLimit = 2

	MenuBook    MenuID = "book"
	MenuLocate  MenuID = "locate"
	MenuFollow  MenuID = "follow"
	MenuFruit   MenuID = "fruit"
	MenuClassic MenuID = "classic"
	MenuWarm    MenuID = "warm"
	MenuSpecial MenuID = "special"

	Peach      MenuID = "peach"
	Grape      MenuID = "grape"
	Jasmine    MenuID = "jasmine"
	Soda       MenuID = "soda"
	WhitePeach MenuID = "whitePeach"
	Blueberry  MenuID = "blueberry"
	SeaSalt    MenuID = "seaSalt"
	Strawberry MenuID = "strawberry"
	BrownSugar MenuID = "brownSugar"
	Cocoa      MenuID = "cocoa"
	Latte      MenuID = "latte"
	Osmanthus  MenuID = "osmanthusTea"
	Nebula     MenuID = "nebulaFizz"
	Ocean      MenuID = "ocean"
	Sunset     MenuID = "sunset"
	Stardust   MenuID = "stardust"
)

type TeaRecipe struct {
	Drink       MenuID
	Cost        int64
	UsesTokens  bool
	Ingredients []MenuID
}

// This order is the on-disk tasting history. The menu groups can change
// independently, as can the four original inventory slots.
var recipes = [...]TeaRecipe{
	{Drink: Peach, Cost: 40},
	{Drink: Grape, Cost: 80},
	{Drink: Jasmine, Cost: 60},
	{Drink: Soda, Cost: 60_000_000, UsesTokens: true},
	{Drink: WhitePeach, Cost: 60},
	{Drink: Blueberry, Cost: 30_000_000, UsesTokens: true},
	{Drink: SeaSalt, Cost: 120},
	{Drink: Strawberry, Cost: 40},
	{Drink: BrownSugar, Cost: 40_000_000, UsesTokens: true},
	{Drink: Cocoa, Cost: 40_000_000, UsesTokens: true},
	{Drink: Latte, Cost: 100},
	{Drink: Osmanthus, Cost: 20_000_000, UsesTokens: true},
	{Drink: Nebula, Cost: 80, Ingredients: []MenuID{Soda, WhitePeach, Blueberry}},
	{Drink: Ocean, Cost: 80, Ingredients: []MenuID{Jasmine, SeaSalt, Strawberry}},
	{Drink: Sunset, Cost: 80, Ingredients: []MenuID{Peach, Grape, WhitePeach}},
	{Drink: Stardust, Cost: 80, Ingredients: []MenuID{BrownSugar, Cocoa, Latte}},
}

var drinkIndex = func() map[MenuID]int {
	m := make(map[MenuID]int, len(recipes))
	for i, r := range recipes {
		m[r.Drink] = i
	}
	return m
}()

func validDrink(id MenuID) bool { _, ok := drinkIndex[id]; return ok }

func TeaRecipes() [len(recipes)]TeaRecipe { return recipes }

func Recipe(id MenuID) TeaRecipe {
	if i, ok := drinkIndex[id]; ok {
		return recipes[i]
	}
	return TeaRecipe{}
}

func TeaGroups() [4]MenuID { return [4]MenuID{MenuFruit, MenuClassic, MenuWarm, MenuSpecial} }

func TeaChoices(group MenuID) [4]MenuID {
	switch group {
	case MenuClassic:
		return [4]MenuID{Peach, Soda, SeaSalt, Strawberry}
	case MenuWarm:
		return [4]MenuID{BrownSugar, Cocoa, Latte, Osmanthus}
	case MenuSpecial:
		return [4]MenuID{Nebula, Ocean, Sunset, Stardust}
	default:
		return [4]MenuID{WhitePeach, Grape, Jasmine, Blueberry}
	}
}

// Each pet follows the same twelve-day rotation with a different offset.
// Use civil dates so DST, restarts and switching pets cannot reroll a wish.
func dailyWish(day string, id prefs.PetCharacter) MenuID {
	cycle := [...]MenuID{Blueberry, Latte, Strawberry, Grape, Osmanthus, SeaSalt, WhitePeach, Cocoa, Jasmine, Soda, BrownSugar, Peach}
	date, _ := time.Parse(time.DateOnly, day)
	offset := drinkIndex[favorite(id)]
	// The zero date is also valid while waiting for the host clock.
	days := date.Unix()/86400 - time.Time{}.Unix()/86400
	return cycle[(max(0, days)+int64(offset))%int64(len(cycle))]
}

type TeaBook struct {
	Counts      [len(recipes)]int `json:"counts,omitzero"`
	LegacyStage int               `json:"legacyStage,omitempty"`
}

func (b *TeaBook) Count(id MenuID) int {
	if i, ok := drinkIndex[id]; ok {
		return b.Counts[i]
	}
	return 0
}

func (b *TeaBook) Missing(id MenuID) []MenuID {
	var missing []MenuID
	for _, part := range Recipe(id).Ingredients {
		if b.Count(part) == 0 {
			missing = append(missing, part)
		}
	}
	return missing
}

func (b *TeaBook) Available(id MenuID) bool {
	if !validDrink(id) {
		return false
	}
	for _, part := range Recipe(id).Ingredients {
		if b.Count(part) == 0 {
			return false
		}
	}
	return true
}

type TeaBalance struct {
	Turns  int64 `json:"turns,omitempty"`
	Tokens int64 `json:"tokens,omitempty"`
}

func (b *TeaBalance) amount(r TeaRecipe) *int64 {
	if r.UsesTokens {
		return &b.Tokens
	}
	return &b.Turns
}

// Keep the original four slots first. Older JSON arrays decode into
// these slots with zero stock in the twelve appended positions.
var stockOrder = [len(recipes)]MenuID{
	Peach, Cocoa, SeaSalt, Soda,
	Grape, Jasmine, WhitePeach, Blueberry, Strawberry, BrownSugar, Latte, Osmanthus,
	Nebula, Ocean, Sunset, Stardust,
}

type TeaStock [len(stockOrder)]int

// The whole cast shares purchases, balance and the daily serving limit.
type TeaShelf struct {
	Cups           TeaStock      `json:"cups"`
	FedToday       int           `json:"fedToday,omitempty"`
	Balance        TeaBalance    `json:"balance,omitzero"`
	LegacyProgress [4]TeaBalance `json:"progress,omitzero"`
	LegacyReplies  int           `json:"replies,omitempty"`
}

func (s *TeaShelf) normalize() {
	s.FedToday = min(DailyFeedingLimit, max(0, s.FedToday))
	s.Balance.Turns = max(0, s.Balance.Turns)
	s.Balance.Tokens = max(0, s.Balance.Tokens)
	for i, n := range s.Cups {
		s.Cups[i] = min(MaxMemoCount, max(0, n))
	}
	// Former recipe counters tracked the same usage twice. Carry forward
	// the larger remainder in each unit once, without issuing any drinks.
	for i := range s.LegacyProgress {
		r := Recipe(stockOrder[i])
		if n := *s.LegacyProgress[i].amount(r); n > 0 && n < MaxMemoCount {
			p := s.Balance.amount(r)
			*p = max(*p, n)
		}
	}
	if s.LegacyReplies > 0 && s.LegacyReplies < 5 {
		s.Balance.Turns = max(s.Balance.Turns, int64(s.LegacyReplies))
	}
	s.LegacyProgress = [4]TeaBalance{}
	s.LegacyReplies = 0
}

// A completed answer credits both balances even when the pets are full.
func (e *PetEngine) creditTea(tokens int64) {
	b := &e.memo.Companionship.Shelf.Balance
	if b.Turns < math.MaxInt64 {
		b.Turns++
	}
	b.Tokens += min(max(0, tokens), math.MaxInt64-b.Tokens)
	e.markDirty()
}

// Recheck the displayed shelf before accepting either button. A queued
// click must not repeat a purchase or consume stock after a free sample.
type TeaOffer struct {
	Day       string
	Character prefs.PetCharacter
	Group     MenuID
	FedToday  int
	Cups      *TeaStock
}

func (o TeaOffer) Stock(id MenuID) int {
	if i := slices.Index(stockOrder[:], id); i >= 0 && o.Cups != nil {
		return o.Cups[i]
	}
	return 0
}

func (e *PetEngine) orderTea(g Gesture) {
	if e.menu == nil || e.menuPage != MenuTea || !e.floating() {
		return
	}
	m := e.teaMenu()
	choices := TeaChoices(m.Group)
	if g.Offer != m.TeaOffer || !slices.Contains(choices[:], g.Item) {
		return
	}
	switch g.Kind {
	case GestureBuyTea:
		if !m.CanBuy(g.Item) {
			return
		}
		shelf := &e.memo.Companionship.Shelf
		recipe := Recipe(g.Item)
		*shelf.Balance.amount(recipe) -= recipe.Cost
		shelf.Cups[slices.Index(stockOrder[:], g.Item)]++
		e.teaTarget, e.teaBought = g.Item, true
		e.markDirty()
	case GestureServeTea:
		e.serve(g.Item)
	}
}

// Gains only live for this session. The book and daily wish survive a restart.
type TeaGain struct {
	Affinity           int
	Stamp, Fresh, Wish bool
	NewGear, NewMix    uint16
}

type TeaMenu struct {
	TeaOffer
	Balance                               TeaBalance
	Book                                  TeaBook
	Wish, Selected, Target, Track         MenuID
	Stamps                                int
	Sipping, ServedToday, Matched, Bought bool
	Gain                                  TeaGain
}

func (m TeaMenu) Full() bool { return m.FedToday >= DailyFeedingLimit }

func (m TeaMenu) CanBuy(id MenuID) bool {
	r := Recipe(id)
	return m.Book.Available(id) && m.Stock(id) < MaxMemoCount && *m.Balance.amount(r) >= r.Cost
}

func (m TeaMenu) CanServe(id MenuID) bool {
	return !m.Full() && !m.Sipping && m.Book.Available(id) && (m.FedToday == 0 || m.Stock(id) > 0)
}

// Navigation can suggest buying a missing ingredient, but never spends.
func (m TeaMenu) canObtain(id MenuID) bool {
	return m.FedToday == 0 || m.Stock(id) > 0 || m.CanBuy(id)
}

// Prefer a missing ingredient the player can serve right away.
func (m TeaMenu) NextDrink(needs []MenuID) MenuID {
	var first MenuID
	for _, id := range needs {
		choices := m.Book.Missing(id)
		if len(choices) == 0 {
			choices = []MenuID{id}
		}
		for _, k := range choices {
			if first == "" {
				first = k
			}
			if m.canObtain(k) {
				return k
			}
		}
	}
	return first
}

func (e *PetEngine) teaMenu() TeaMenu {
	c := &e.memo.Companionship
	s := &c.Shelf
	b := c.bond(e.client)
	group := e.teaGroup
	if group == "" {
		group = MenuFruit
	}
	// Keep published offers immutable. Copy stock once per change, so the
	// full shelf does not travel inline in every frame and pointer event.
	if e.teaStock == nil || *e.teaStock != s.Cups {
		stock := s.Cups
		e.teaStock = &stock
	}
	today := c.LastDay == e.memo.Date
	m := TeaMenu{
		TeaOffer: TeaOffer{Day: e.memo.Date, Character: e.client, Group: group, FedToday: s.FedToday, Cups: e.teaStock},
		Balance:  s.Balance, Book: b.Book, Stamps: b.TeaStamps, Sipping: e.drink != "",
		ServedToday: today && b.Today&sharedDrink != 0 && b.LastDrink != "",
		Matched:     today && b.Today&sharedWish != 0, Wish: dailyWish(e.memo.Date, e.client),
		Selected: e.selectedDrink, Target: e.teaTarget, Track: e.trackPiece, Gain: e.teaGains[e.client], Bought: e.teaBought && e.teaTarget != "",
	}
	if m.Selected == "" {
		m.Selected = b.LastDrink
	}
	if m.Selected == "" {
		m.Selected = Peach
	}
	return m
}

func (e *PetEngine) locateDrink(id, track MenuID) {
	if !validDrink(id) {
		return
	}
	for _, group := range TeaGroups() {
		drinks := TeaChoices(group)
		if slices.Contains(drinks[:], id) {
			e.menuPage, e.teaGroup, e.selectedDrink, e.teaTarget, e.trackPiece, e.trial = MenuTea, group, id, id, track, ""
			return
		}
	}
}

func (e *PetEngine) serve(item MenuID) {
	m := e.teaMenu()
	if !e.floating() || !m.CanServe(item) || m.Day == "" || m.Day < e.memo.Companionship.LastDay {
		return
	}
	c := &e.memo.Companionship
	s := &c.Shelf
	r := Recipe(item)
	// Serving spends only the daily sample or a cup already on the shelf.
	if s.FedToday > 0 {
		s.Cups[slices.Index(stockOrder[:], item)]--
	}
	e.teaBought = false
	s.FedToday++
	b := c.bond(e.client)
	before := *b
	gain := TeaGain{Fresh: b.Book.Count(item) == 0, Wish: !m.Matched && item == m.Wish}
	incCount(&b.Book.Counts[drinkIndex[item]])
	c.earn(m.Day, e.client, sharedDrink)
	if gain.Wish {
		c.earn(m.Day, e.client, sharedWish)
	}
	if gain.Fresh && len(r.Ingredients) > 0 {
		incCount(&b.Affinity)
	}
	if item == favorite(e.client) {
		b.FavoriteFound = true
		c.earn(m.Day, e.client, sharedFavorite)
		if b.TeaStamps < StampsPerMug {
			b.TeaStamps++
			gain.Stamp = true
		}
	}
	b.LastDrink = item
	gain.Affinity = b.Affinity - before.Affinity
	for i, recipe := range recipes {
		if len(recipe.Ingredients) > 0 && !before.Book.Available(recipe.Drink) && b.Book.Available(recipe.Drink) {
			gain.NewMix |= 1 << i
		}
	}
	gain.NewGear = b.unlock(e.client, before.Book, e.trackPiece)
	if b.Book.Owns(e.client, e.trackPiece) {
		e.trackPiece = ""
	}
	e.selectedDrink, e.teaTarget = item, ""
	e.teaGains[e.client] = gain
	e.markDirty()
	e.drink, e.sipTime = item, 0
	e.keepOn()
	e.sparkle()
	line := "care.taste." + string(item)
	switch {
	case gain.Stamp && b.TeaStamps == StampsPerMug:
		line = "care.mugReady"
	case gain.Wish:
		line = "care.wishHit"
	case before.LastDrink == item && b.level() >= 4:
		line = "care.again"
	case !m.Matched && s.FedToday < DailyFeedingLimit:
		line = "care." + m.Clue(item)
	case !m.Matched:
		line = "care.wishMiss"
	case item == favorite(e.client):
		line = "care.love." + string(e.client)
	}
	e.react(line, item)
}

// Specific near misses help narrow down the second guess.
func (m TeaMenu) Clue(last MenuID) string {
	switch m.Wish {
	case Blueberry:
		switch last {
		case WhitePeach, Grape, Jasmine, Soda, Strawberry:
			return "near." + string(last)
		}
	case Latte:
		if last == BrownSugar || last == Cocoa {
			return "near." + string(last)
		}
	case Strawberry:
		if last == WhitePeach {
			return "near.milk"
		}
	case Grape:
		if last == Blueberry {
			return "near.grapeTea"
		}
	}
	return "hint." + string(m.Wish)
}

func (e *PetEngine) enjoyedTea() bool {
	drink := e.memo.Companionship.bond(e.client).LastDrink
	return drink == favorite(e.client) || e.teaGains[e.client].Wish || len(Recipe(drink).Ingredients) > 0
}
