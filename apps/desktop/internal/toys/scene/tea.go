package scene

import "math"

const (
	StampsPerMug      = 3
	DailyFeedingLimit = 2
)

type TeaRecipe struct {
	Drink      MenuID
	Cost       int64
	UsesTokens bool
}

// The menu and the debit use the same prices. Order matches the saved cups.
func TeaRecipes() [4]TeaRecipe {
	return [4]TeaRecipe{
		{Drink: Peach, Cost: 80},
		{Drink: Cocoa, Cost: 40_000_000, UsesTokens: true},
		{Drink: SeaSalt, Cost: 120},
		{Drink: Soda, Cost: 60_000_000, UsesTokens: true},
	}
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

// The balance and redeemed drinks belong to the whole cast. Only the
// feeding count resets at midnight. Each pet keeps her own stamps.
type TeaShelf struct {
	Cups           [4]int        `json:"cups"`
	FedToday       int           `json:"fedToday,omitempty"`
	Balance        TeaBalance    `json:"balance,omitzero"`
	LegacyProgress [4]TeaBalance `json:"progress,omitzero"`
	LegacyReplies  int           `json:"replies,omitempty"`
}

func (s *TeaShelf) normalize() {
	s.FedToday = min(DailyFeedingLimit, max(0, s.FedToday))
	s.Balance.Turns = max(0, s.Balance.Turns)
	s.Balance.Tokens = max(0, s.Balance.Tokens)
	// Former recipe counters tracked the same usage twice. Carry forward
	// the larger remainder in each unit once, without issuing any drinks.
	for i, r := range TeaRecipes() {
		s.Cups[i] = min(MaxMemoCount, max(0, s.Cups[i]))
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

func (s *TeaShelf) take(drink MenuID) bool {
	if s.FedToday >= DailyFeedingLimit {
		return false
	}
	for i, r := range TeaRecipes() {
		if r.Drink == drink && s.Cups[i] > 0 {
			s.Cups[i]--
			s.FedToday++
			return true
		}
	}
	return false
}

// A completed answer credits both balances even when the pets are full.
func (e *PetEngine) creditTea(tokens int64) {
	b := &e.memo.Companionship.Shelf.Balance
	if b.Turns < math.MaxInt64 {
		b.Turns++
	}
	b.Tokens += min(max(0, tokens), math.MaxInt64-b.Tokens)
	e.dirty = true
}

func (s *TeaShelf) canRedeem(i int, r TeaRecipe) bool {
	return s.Cups[i] < MaxMemoCount && *s.Balance.amount(r) >= r.Cost
}

// Recheck the displayed stock so a second press from the old menu cannot
// spend twice. Serving a drink is a separate gesture.
func (e *PetEngine) redeemTea(g Gesture) {
	s := &e.memo.Companionship.Shelf
	if e.menu == nil || e.menuPage != MenuTea || !e.floating() {
		return
	}
	for i, r := range TeaRecipes() {
		if r.Drink != g.Item || s.Cups[i] != g.Stock || !s.canRedeem(i, r) {
			continue
		}
		*s.Balance.amount(r) -= r.Cost
		s.Cups[i]++
		e.dirty = true
		return
	}
}

type TeaMenu struct {
	Cups       [4]int
	FedToday   int
	Balance    TeaBalance
	Redeemable [4]bool
	Stamps     int
	Sipping    bool
}

func (e *PetEngine) teaMenu() TeaMenu {
	c := &e.memo.Companionship
	s := &c.Shelf
	m := TeaMenu{Cups: s.Cups, FedToday: s.FedToday, Balance: s.Balance, Stamps: c.bond(e.client).TeaStamps, Sipping: e.drink != ""}
	for i, r := range TeaRecipes() {
		m.Redeemable[i] = s.canRedeem(i, r)
	}
	return m
}
