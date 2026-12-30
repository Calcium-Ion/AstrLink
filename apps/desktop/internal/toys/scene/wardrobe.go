package scene

import (
	"slices"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type Headpiece struct {
	ID          MenuID
	Stage       int
	ingredients []MenuID
}

// Stage is a sprite identifier, independent of the order of the gallery.
var rack = [...]Headpiece{
	{"star", 1, nil},
	{"flower", 3, []MenuID{Peach}},
	{"cream", 9, []MenuID{SeaSalt, Strawberry, BrownSugar}},
	{"berrycap", 12, []MenuID{Soda, Blueberry}},
	{"peachpin", 8, []MenuID{Peach, WhitePeach}},
	{"sprout", 14, []MenuID{Jasmine}},
	{"bow", 5, []MenuID{Grape, Grape}},
	{"pawpin", 10, nil},
	{"osmanthus", 15, []MenuID{Jasmine, Osmanthus}},
	{"mocha", 16, []MenuID{Cocoa, Latte}},
	{"cherry", 13, []MenuID{Strawberry, Sunset}},
	{"rabbit", 17, []MenuID{Ocean}},
	{"bearphones", 18, []MenuID{Stardust}},
	{"nebula", 11, []MenuID{Nebula}},
	{"night", 19, []MenuID{Nebula, Ocean, Sunset, Stardust}},
	{"crown", 7, nil},
}

func Headpieces() [len(rack)]Headpiece { return rack }

func Piece(id MenuID) Headpiece {
	for i := range rack {
		if rack[i].ID == id {
			return rack[i]
		}
	}
	return Headpiece{}
}

func (b *Bond) normalizeTea(id prefs.PetCharacter, legacy bool, days int) {
	book := &b.Book
	for i, n := range book.Counts {
		book.Counts[i] = min(MaxMemoCount, max(n, 0))
	}
	if legacy {
		// Retain already earned wardrobe tiers once. Never infer more tastings
		// than the old favorite stamps and last known drink establish.
		for i, threshold := range [...]int{1, 3, 7, 14} {
			if days >= threshold {
				book.LegacyStage = 2*i + 1
			}
		}
		if i, ok := drinkIndex[b.LastDrink]; ok {
			book.Counts[i] = max(book.Counts[i], 1)
		}
	}
	book.LegacyStage = min(7, max(0, book.LegacyStage))
	fav := drinkIndex[favorite(id)]
	book.Counts[fav] = max(book.Counts[fav], b.TeaStamps)
	b.TeaStamps = min(StampsPerMug, book.Counts[fav])
	b.FavoriteFound = b.TeaStamps > 0
	if !book.Owns(id, b.Latest) {
		b.Latest = ""
		for _, piece := range rack {
			if piece.Stage <= book.LegacyStage && piece.Stage > Piece(b.Latest).Stage {
				b.Latest = piece.ID
			}
		}
	}
}

type PieceProgress struct {
	Have, Goal int
	Missing    []MenuID
}

func (p PieceProgress) Unlocked() bool { return p.Have == p.Goal }

func (book TeaBook) Progress(id prefs.PetCharacter, item MenuID) PieceProgress {
	piece := Piece(item)
	if piece.ID == "" {
		return PieceProgress{Goal: 1}
	}
	if piece.Stage <= book.LegacyStage {
		return PieceProgress{}
	}
	switch item {
	case "crown":
		const goal = 20
		total := 0
		for _, n := range book.Counts {
			total = min(goal, total+n)
		}
		return PieceProgress{Have: total, Goal: goal}
	case "pawpin":
		fav := favorite(id)
		piece.ingredients = []MenuID{fav, fav, fav}
	}
	p := PieceProgress{Goal: len(piece.ingredients)}
	for _, drink := range piece.ingredients {
		i := drinkIndex[drink]
		if book.Counts[i] > 0 {
			book.Counts[i]--
			p.Have++
		} else {
			p.Missing = append(p.Missing, drink)
		}
	}
	return p
}

func (book *TeaBook) Owns(id prefs.PetCharacter, item MenuID) bool {
	return item != "" && book.Progress(id, item).Unlocked()
}

func (m TeaMenu) NextFor(item MenuID) MenuID {
	if item == "crown" {
		for _, r := range recipes {
			if m.Book.Count(r.Drink) == 0 && m.Book.Available(r.Drink) && m.canObtain(r.Drink) {
				return r.Drink
			}
		}
		for _, r := range recipes {
			if m.Book.Available(r.Drink) && m.canObtain(r.Drink) {
				return r.Drink
			}
		}
		return Peach
	}
	return m.NextDrink(m.Book.Progress(m.Character, item).Missing)
}

func (b *Bond) unlock(id prefs.PetCharacter, old TeaBook, track MenuID) uint16 {
	var drops uint16
	var latest MenuID
	for i, p := range rack {
		if !old.Owns(id, p.ID) && b.Book.Owns(id, p.ID) {
			drops |= 1 << i
			if latest == "" || p.ID != "crown" {
				latest = p.ID
			}
		}
	}
	// When one drink finishes several goals, prefer the one being followed.
	if drops != 0 {
		if track != "" && !old.Owns(id, track) && b.Book.Owns(id, track) {
			latest = track
		}
		b.Latest = latest
	}
	return drops
}

func (c *Companionship) worn(id prefs.PetCharacter, trial MenuID) Headpiece {
	if trial != "" {
		return Piece(trial)
	}
	b := c.bond(id)
	picked := b.Outfit
	if picked == "" {
		picked = b.Latest
		if picked == "" && c.Days > 0 {
			picked = "star"
		}
	}
	return Piece(picked)
}

func (e *PetEngine) choosePiece(item MenuID) bool {
	piece := Piece(item)
	if piece.ID == "" && item != MenuAuto && item != MenuPlain {
		return false
	}
	if e.menuPage != MenuWardrobe {
		if piece.ID == "" || (e.menuPage != MenuTea && e.menuPage != MenuBook) {
			return true
		}
		e.openCollection(MenuWardrobe)
	}
	c := &e.memo.Companionship
	b := c.bond(e.client)
	defer e.keepOn()
	switch item {
	case MenuAuto:
		if b.Outfit == "" {
			b.Outfit = c.worn(e.client, "").ID
			if b.Outfit == "" {
				b.Outfit = MenuPlain
			}
		} else {
			b.Outfit = ""
		}
	case MenuPlain:
		b.Outfit = MenuPlain
	default:
		if !b.Book.Owns(e.client, item) {
			e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion && b.drink == "" })
			if e.trial == item {
				e.trial = ""
			} else {
				e.trial = item
				e.sparkle()
			}
			return true
		}
		b.Outfit = item
		e.trial = ""
		e.markDirty()
		e.whimFace, e.whim = "happy", 1.8
		if e.client == prefs.PetCodex {
			e.whimFace = "shy"
		}
		e.sparkle()
		e.react("care.wear."+string(item), "")
		return true
	}
	e.trial = ""
	e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion && b.drink == "" })
	e.markDirty()
	return true
}

func (p Headpiece) Uses(id prefs.PetCharacter, drink MenuID) bool {
	return slices.Contains(p.ingredients, drink) || (p.ID == "pawpin" && favorite(id) == drink)
}
