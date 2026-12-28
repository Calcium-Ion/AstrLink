package scene

import (
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// Device-local progress. Value fields keep snapshots detached when the graph
// publishes them to the memo writer. Only Today is reset on a new earning day.
type Companionship struct {
	Days     int      `json:"days"`
	LastDay  string   `json:"lastDay,omitempty"`
	Shelf    TeaShelf `json:"shelf,omitzero"`
	Claude   Bond     `json:"claude"`
	Codex    Bond     `json:"codex"`
	DeepSeek Bond     `json:"deepseek"`
	Gemini   Bond     `json:"gemini"`
}

type Bond struct {
	Affinity      int    `json:"affinity"`
	Today         uint8  `json:"today,omitempty"`
	LastDrink     MenuID `json:"lastDrink,omitempty"`
	FavoriteFound bool   `json:"favoriteFound,omitempty"`
	TeaStamps     int    `json:"teaStamps,omitempty"`
	// Empty follows new unlocks. Plain and a particular item are explicit choices.
	Outfit MenuID `json:"outfit,omitempty"`
}

const (
	sharedWork uint8 = 1 << iota
	sharedPat
	sharedDrink
	sharedFavorite
)

// Repeating a gesture still plays the reaction. Each kind of interaction
// earns at most one point per local day per character.
func (c *Companionship) earn(day string, id prefs.PetCharacter, activity uint8) {
	if day == "" || day < c.LastDay {
		return
	}
	if day > c.LastDay {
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
	Peach        MenuID = "peach"
	Cocoa        MenuID = "cocoa"
	SeaSalt      MenuID = "seaSalt"
	Soda         MenuID = "soda"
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

type Headpiece struct {
	ID          MenuID
	Days, Stage int
}

// Stage identifies the fitted layer in the shared sprite kits. It is
// independent of the token counter used for confetti and daily summaries.
func Headpieces() [4]Headpiece {
	return [4]Headpiece{{"star", 1, 1}, {"flower", 3, 3}, {"bow", 7, 5}, {"crown", 14, 7}}
}

func (c *Companionship) Normalize() {
	_, err := time.Parse(time.DateOnly, c.LastDay)
	if (c.Days > 0 && err != nil) || c.Days < 0 || c.Days > MaxMemoCount || (c.Days == 0 && c.LastDay != "") {
		*c = Companionship{}
		return
	}
	c.Shelf.normalize()
	for id := range kits {
		b := c.bond(id)
		b.Affinity = min(MaxMemoCount, max(0, b.Affinity))
		b.TeaStamps = min(StampsPerMug, max(0, b.TeaStamps))
		if b.FavoriteFound {
			// Older memos only recorded the discovery, not the number of cups.
			b.TeaStamps = max(1, b.TeaStamps)
		}
		b.FavoriteFound = b.TeaStamps > 0
		b.Today &= sharedWork | sharedPat | sharedDrink | sharedFavorite
		if !validDrink(b.LastDrink) {
			b.LastDrink = ""
		}
		if b.Outfit != "" && b.Outfit != MenuPlain && c.worn(id, "").ID != b.Outfit {
			b.Outfit = ""
		}
	}
}

func validDrink(item MenuID) bool {
	_, ok := beverages[item]
	return ok
}

func (c *Companionship) worn(id prefs.PetCharacter, trial MenuID) Headpiece {
	picked := c.bond(id).Outfit
	var equipped Headpiece
	for _, piece := range Headpieces() {
		if trial == piece.ID {
			return piece
		}
		if piece.Days <= c.Days && (picked == "" || picked == piece.ID) {
			equipped = piece
		}
	}
	return equipped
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
	WardrobeEditable      bool
}

func (e *PetEngine) companionMenu() CompanionMenu {
	c := &e.memo.Companionship
	b := c.bond(e.client)
	m := CompanionMenu{Page: e.menuPage, Character: e.client, Days: c.Days, Level: b.level(), Affinity: b.Affinity, LastDrink: b.LastDrink,
		Wearing: c.worn(e.client, "").ID, Trial: e.trial, Auto: b.Outfit == "", WardrobeEditable: e.wardrobeEditable}
	if b.FavoriteFound {
		m.Favorite = favorite(e.client)
	}
	if e.menuPage == MenuTea {
		m.Tea = e.teaMenu()
	}
	return m
}

func (e *PetEngine) closeMenu() {
	e.menu = nil
	e.menuBounds = Rect{}
	e.trial = ""
}

func (e *PetEngine) chooseCompanion(item MenuID) bool {
	switch item {
	case MenuPlay, MenuTea, MenuWardrobe:
		e.menuPage = item
		e.trial = ""
		return true
	}
	if e.menuPage == MenuTea && validDrink(item) {
		e.serve(item)
		return true
	}
	if e.menuPage != MenuWardrobe {
		return false
	}
	if !e.wardrobeEditable {
		return true
	}
	c := &e.memo.Companionship
	b := c.bond(e.client)
	switch item {
	case MenuAuto:
		b.Outfit = ""
	case MenuPlain:
		b.Outfit = MenuPlain
	default:
		for _, piece := range Headpieces() {
			if item != piece.ID {
				continue
			}
			if c.Days < piece.Days {
				e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion && b.drink == "" })
				if e.trial == item {
					e.trial = ""
				} else {
					e.trial = item
				}
				return true
			}
			b.Outfit = item
			e.trial = ""
			e.dirty = true
			e.whimFace, e.whim = "happy", 1.8
			if e.client == prefs.PetCodex {
				e.whimFace = "shy"
			}
			if e.motion().fx > 0 {
				half, tall := e.shape()
				e.puff(EffectSpark, Point{e.pos.X - half, e.top() + .34*tall}, 1, "yellow", "", 38, 55, 1.5, 3, false)
				e.puff(EffectSpark, Point{e.pos.X + half, e.top() + .17*tall}, 1, "yellow", "", 38, 55, 1.5, 2, false)
			}
			e.react("care.wear."+string(item), "")
			return true
		}
		return false
	}
	e.trial = ""
	e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion })
	e.dirty = true
	return true
}

func (e *PetEngine) react(key string, drink MenuID) {
	e.sleeping = false
	e.movedAt = e.t
	e.dropBubbles(func(b bubble) bool { return b.kind == SpeechCompanion })
	e.say(bubble{kind: SpeechCompanion, life: 3.6, client: string(e.client), line: key, drink: drink})
}

func (e *PetEngine) serve(item MenuID) {
	c := &e.memo.Companionship
	// The animation can outlive the menu. Guard the actual inventory,
	// including against double presses delivered before the next render.
	if e.drink != "" || !e.floating() || !c.Shelf.take(item) {
		return
	}
	b := c.bond(e.client)
	c.earn(e.memo.Date, e.client, sharedDrink)
	line := "care.thanks." + string(e.client)
	if b.LastDrink == item && b.level() >= 4 {
		line = "care.again"
	}
	if item == favorite(e.client) {
		b.FavoriteFound = true
		c.earn(e.memo.Date, e.client, sharedFavorite)
		if line != "care.again" {
			line = "care.love." + string(e.client)
		}
		if b.TeaStamps < StampsPerMug {
			b.TeaStamps++
			if b.TeaStamps == StampsPerMug {
				line = "care.mugReady"
			}
		}
	}
	b.LastDrink = item
	e.dirty = true
	e.drink, e.sipTime = item, 0
	e.react(line, item)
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
	if e.memo.Companionship.bond(e.client).LastDrink == favorite(e.client) {
		e.whimFace = "sparkle"
	}
}
