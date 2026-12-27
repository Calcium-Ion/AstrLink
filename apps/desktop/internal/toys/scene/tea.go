package scene

import "slices"

const (
	StampsPerMug  = 3
	DailyTeaLimit = 2
	teaTurns      = "turns"
	teaTokens     = "tokens"
)

type TeaRecipe struct {
	Drink  MenuID
	Metric string
	Goal   int64
}

// TeaRecipes is the single source for both earning cups and displaying progress.
// Slots follow the saved cupboard order. Callers get a copy.
func TeaRecipes() [4]TeaRecipe {
	return [4]TeaRecipe{
		{Peach, teaTurns, 30},
		{Cocoa, teaTokens, 15_000_000},
		{SeaSalt, teaTurns, 60},
		{Soda, teaTokens, 30_000_000},
	}
}

// Keep units distinct when reading progress from older shelves.
type TeaProgress struct {
	Turns  int64 `json:"turns,omitempty"`
	Tokens int64 `json:"tokens,omitempty"`
}

func (p *TeaProgress) balance(recipe TeaRecipe) *int64 {
	if recipe.Metric == teaTokens {
		return &p.Tokens
	}
	return &p.Turns
}

// All characters share the stock, but each keeps her own stamps.
type TeaShelf struct {
	Cups          [4]int         `json:"cups"`
	EarnedToday   int            `json:"earnedToday,omitempty"`
	Progress      [4]TeaProgress `json:"progress,omitzero"`
	LegacyReplies int            `json:"replies,omitempty"`
}

func (s *TeaShelf) normalize() {
	s.EarnedToday = min(DailyTeaLimit, max(0, s.EarnedToday))
	for i, recipe := range TeaRecipes() {
		s.Cups[i] = min(MaxMemoCount, max(0, s.Cups[i]))
		amount := *s.Progress[i].balance(recipe)
		if amount < 0 || amount >= MaxMemoCount {
			amount = 0
		}
		// The first shelf shared a five-reply counter. Only unspent
		// replies transfer, never idle time or progress in a different unit.
		if recipe.Metric == teaTurns && s.LegacyReplies > 0 && s.LegacyReplies < 5 {
			amount = max(amount, int64(s.LegacyReplies))
		}
		s.Progress[i] = TeaProgress{}
		// Loading a saved balance must never mint cups.
		*s.Progress[i].balance(recipe) = amount % recipe.Goal
	}
	s.LegacyReplies = 0
}

func (s *TeaShelf) take(drink MenuID) bool {
	for i, recipe := range TeaRecipes() {
		if recipe.Drink == drink && s.Cups[i] > 0 {
			s.Cups[i]--
			return true
		}
	}
	return false
}

// All four drinks share a daily earning limit. Spending stock never reopens
// a slot. Pause after the last qualifying reply, keeping partial progress.
func (e *PetEngine) advanceTea(turns, tokens int64) {
	s := &e.memo.Companionship.Shelf
	if s.EarnedToday >= DailyTeaLimit {
		return
	}
	// On simultaneous crossings the rarer drinks get first choice. If a
	// drink misses the last slot, leave its existing progress untouched.
	recipes := TeaRecipes()
	for i, recipe := range slices.Backward(recipes[:]) {
		amount := turns
		if recipe.Metric == teaTokens {
			amount = tokens
		}
		if amount <= 0 {
			continue
		}
		p := s.Progress[i].balance(recipe)
		// Split before addition to keep even very large usage values safe.
		total := *p + amount%recipe.Goal
		cups := amount/recipe.Goal + total/recipe.Goal
		if cups > 0 {
			grant := min(int64(DailyTeaLimit-s.EarnedToday), int64(MaxMemoCount-s.Cups[i]), cups)
			if grant == 0 {
				continue
			}
			s.Cups[i] += int(grant)
			s.EarnedToday += int(grant)
		}
		*p = total % recipe.Goal
		e.dirty = true
	}
}

type TeaMenu struct {
	Cups        [4]int
	EarnedToday int
	Progress    [4]int64
	Stamps      int
	Sipping     bool
}

func (e *PetEngine) teaMenu() TeaMenu {
	c := &e.memo.Companionship
	m := TeaMenu{Cups: c.Shelf.Cups, EarnedToday: c.Shelf.EarnedToday, Stamps: c.bond(e.client).TeaStamps, Sipping: e.drink != ""}
	for i, recipe := range TeaRecipes() {
		m.Progress[i] = *c.Shelf.Progress[i].balance(recipe)
	}
	return m
}
