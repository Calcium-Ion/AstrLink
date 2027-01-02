package scene

import (
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// Device-local progress. Value fields keep snapshots detached when the graph
// publishes them to the memo writer. Only Today is reset on a new earning day.
type Companionship struct {
	Days       int      `json:"days"`
	TeaVersion int      `json:"teaVersion,omitempty"`
	LastDay    string   `json:"lastDay,omitempty"`
	Shelf      TeaShelf `json:"shelf,omitzero"`
	Claude     Bond     `json:"claude"`
	Codex      Bond     `json:"codex"`
	DeepSeek   Bond     `json:"deepseek"`
	Gemini     Bond     `json:"gemini"`
}

type Bond struct {
	Affinity      int     `json:"affinity"`
	Today         uint8   `json:"today,omitempty"`
	LastDrink     MenuID  `json:"lastDrink,omitempty"`
	FavoriteFound bool    `json:"favoriteFound,omitempty"`
	TeaStamps     int     `json:"teaStamps,omitempty"`
	Book          TeaBook `json:"book,omitzero"`
	Latest        MenuID  `json:"latest,omitempty"`
	// Empty follows new unlocks. Plain and a particular item are explicit choices.
	Outfit MenuID `json:"outfit,omitempty"`
}

const (
	sharedWork uint8 = 1 << iota
	sharedPat
	sharedDrink
	sharedFavorite
	sharedWish
)

// Repeating a gesture still plays the reaction. Each kind of interaction
// earns at most one point per local day per character.
func (c *Companionship) earn(day string, id prefs.PetCharacter, activity uint8) {
	if day == "" || day < c.LastDay {
		return
	}
	if day > c.LastDay {
		c.TeaVersion = 1
		incCount(&c.Days)
		c.LastDay = day
		c.Claude.Today, c.Codex.Today, c.DeepSeek.Today, c.Gemini.Today = 0, 0, 0, 0
	}
	b := c.bond(id)
	if b.Today&activity == 0 {
		b.Today |= activity
		incCount(&b.Affinity)
	}
}

func (c *Companionship) bond(id prefs.PetCharacter) *Bond {
	switch id {
	case prefs.PetClaudeCode:
		return &c.Claude
	case prefs.PetCodex:
		return &c.Codex
	case prefs.PetGeminiCLI:
		return &c.Gemini
	default:
		return &c.DeepSeek
	}
}

func (b Bond) level() int {
	for i, limit := range [...]int{3, 8, 16, 30} {
		if b.Affinity < limit {
			return i + 1
		}
	}
	return 5
}

const (
	MenuPlay     MenuID = "play"
	MenuTea      MenuID = "tea"
	MenuWardrobe MenuID = "wardrobe"
	MenuPlain    MenuID = "plain"
	MenuAuto     MenuID = "auto"
)

func favorite(id prefs.PetCharacter) MenuID {
	switch id {
	case prefs.PetClaudeCode:
		return Peach
	case prefs.PetCodex:
		return Cocoa
	case prefs.PetGeminiCLI:
		return Soda
	default:
		return SeaSalt
	}
}

func (c *Companionship) Normalize() {
	_, err := time.Parse(time.DateOnly, c.LastDay)
	if (c.Days > 0 && err != nil) || c.Days < 0 || c.Days > MaxMemoCount || (c.Days == 0 && c.LastDay != "") {
		*c = Companionship{}
		return
	}
	c.Shelf.normalize()
	legacy := c.TeaVersion == 0 && c.Days > 0
	if legacy {
		c.TeaVersion = 1
	}
	for id := range kits {
		b := c.bond(id)
		b.Affinity = min(MaxMemoCount, max(0, b.Affinity))
		b.TeaStamps = min(StampsPerMug, max(0, b.TeaStamps))
		if b.FavoriteFound {
			// Older memos only recorded the discovery, not the number of cups.
			b.TeaStamps = max(1, b.TeaStamps)
		}
		b.Today &= sharedWork | sharedPat | sharedDrink | sharedFavorite | sharedWish
		if !validDrink(b.LastDrink) {
			b.LastDrink = ""
		}
		b.normalizeTea(id, legacy, c.Days)
		if b.Outfit != "" && b.Outfit != MenuPlain && !b.Book.Owns(id, b.Outfit) {
			b.Outfit = ""
		}
	}
}

// CompanionMenu carries just the current character's visible choices.
type CompanionMenu struct {
	Page                  MenuID
	Character             prefs.PetCharacter
	Days, Level, Affinity int
	LastDrink, Favorite   MenuID
	Tea                   TeaMenu
	Wearing, Trial        MenuID
	Auto                  bool
}

func (e *PetEngine) companionMenu() CompanionMenu {
	c := &e.memo.Companionship
	b := c.bond(e.client)
	m := CompanionMenu{Page: e.menuPage, Character: e.client, Days: c.Days, Level: b.level(), Affinity: b.Affinity, LastDrink: b.LastDrink,
		Wearing: c.worn(e.client, "").ID, Trial: e.trial, Auto: b.Outfit == ""}
	if b.FavoriteFound {
		m.Favorite = favorite(e.client)
	}
	if e.menuPage != MenuPlay && e.menuPage != MenuHide {
		m.Tea = e.teaMenu()
	}
	return m
}

func (e *PetEngine) closeMenu() {
	e.menu = nil
	e.menuBounds = Rect{}
	e.trial, e.teaGroup, e.selectedDrink, e.teaTarget, e.trackPiece = "", "", "", "", ""
}

func (e *PetEngine) openCollection(page MenuID) {
	e.menuPage, e.trial, e.teaTarget, e.trackPiece = page, "", "", ""
	gain := e.teaGains[e.client]
	switch page {
	case MenuWardrobe:
		gain.NewGear = 0
	case MenuBook:
		gain.NewMix = 0
	default:
		return
	}
	e.teaGains[e.client] = gain
}

func (e *PetEngine) chooseCompanion(item MenuID) bool {
	e.teaBought = false
	switch item {
	case MenuHide:
		if e.menuPage == MenuPlay {
			e.openCollection(MenuHide)
		}
		return true
	case MenuPlay, MenuTea, MenuBook, MenuWardrobe:
		e.openCollection(item)
		if item == MenuTea {
			m := e.teaMenu()
			if !m.ServedToday && !m.Full() && !m.Sipping {
				e.react("care.wishLine."+string(m.Wish), "")
			}
		}
		return true
	case MenuFruit, MenuClassic, MenuWarm, MenuSpecial:
		if e.menuPage == MenuTea {
			e.teaGroup, e.teaTarget = item, ""
		}
		return true
	case MenuLocate:
		if e.menuPage == MenuBook {
			m := e.teaMenu()
			e.locateDrink(m.NextDrink([]MenuID{m.Selected}), "")
		}
		return true
	case MenuFollow:
		if e.menuPage == MenuWardrobe && e.trial != "" {
			e.locateDrink(e.teaMenu().NextFor(e.trial), e.trial)
		} else if e.menuPage == MenuTea && e.trackPiece != "" {
			e.locateDrink(e.teaMenu().NextFor(e.trackPiece), e.trackPiece)
		}
		return true
	}
	if e.menuPage == MenuHide {
		for _, option := range hideOptions {
			if item == option.id {
				e.closeMenu()
				e.setHiddenUntil(e.wall.Add(option.duration).UnixMilli())
				break
			}
		}
		return true
	}
	if validDrink(item) {
		// A card tap only selects the drink on the current page.
		switch e.menuPage {
		case MenuTea:
			if e.teaTarget == item {
				e.teaTarget = ""
			} else {
				e.teaTarget = item
			}
		case MenuBook:
			e.selectedDrink = item
			m := e.teaMenu()
			if m.Book.Count(item) > 0 && !m.Sipping {
				e.react("care.taste."+string(item), "")
			}
		}
		return true
	}
	return e.choosePiece(item)
}

func (e *PetEngine) react(key string, drink MenuID) {
	e.sleeping = false
	e.movedAt = e.t
	e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion })
	e.say(bubble{kind: SpeechCompanion, life: 3.6, client: string(e.client), line: key, drink: drink})
}

func patDetail(id prefs.PetCharacter, remaining float64) string {
	var steps [4]string
	switch id {
	case prefs.PetClaudeCode:
		steps = [4]string{"curl-fall", "curl-right", "curl-open", "curl-left"}
	case prefs.PetCodex:
		steps = [4]string{"", "hair-right", "hair-breeze", "hair-left"}
	case prefs.PetDeepseekHarness:
		steps = [4]string{"fin-fall", "fin-high", "fin-open", "fin-lift"}
	case prefs.PetGeminiCLI:
		steps = [4]string{"ears-ease", "ears-alert", "ear-perk", "ear-twitch"}
	}
	return steps[min(int(remaining*3), 3)]
}

func (e *PetEngine) stepDrink(dt float64) {
	if e.drink == "" {
		return
	}
	e.sipTime += dt
	if e.sipTime < 4 {
		return
	}
	e.drink = ""
	e.whimFace, e.whim = "happy", 1.2
	if e.enjoyedTea() {
		e.whimFace = "sparkle"
	}
}
