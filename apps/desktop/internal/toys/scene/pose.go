package scene

import (
	"encoding/json"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	petart "github.com/QuantumNous/astrlink/desktop/src/toys/pet-art"
)

type kit struct {
	Anchor, Hand Point
	Crown        float64
	OwnFace      []string
	Clips        map[string][]struct {
		Frame string
		MS    int
	}
	W, H                int
	Palette             map[string]string
	Faces, Frames, Gear map[string]patch
	Legs                []area
	colors              [256]color.NRGBA
	icons               map[string]*image.RGBA
	Curl                *area
	Base                []string
	half                float64
}

func loadKit(name string) *kit {
	data, err := petart.FS.ReadFile(name + ".json")
	if err != nil {
		panic(err)
	}
	var k kit
	if err = json.Unmarshal(data, &k); err != nil {
		panic(err)
	}
	for _, row := range k.Base {
		for i, c := range row {
			if c != '.' {
				k.half = max(k.half, k.Anchor.X-float64(i), float64(i+1)-k.Anchor.X)
			}
		}
	}
	k.colors = palette(k.Palette)
	k.fitHeadpieces(name)
	return &k
}

var kits = map[prefs.PetCharacter]*kit{
	prefs.PetClaudeCode: loadKit("claude"), prefs.PetCodex: loadKit("codex"),
	prefs.PetDeepseekHarness: loadKit("deepseek"), prefs.PetGeminiCLI: loadKit("gemini"),
}

func (k *kit) frame(clip string, t float64) string {
	frames := k.Clips[clip]
	total := 0
	for _, f := range frames {
		total += f.MS
	}
	ms := int(t * 1000)
	// A reply can stay on screen after the gesture has settled.
	if clip == "greet" || clip == "stretch" {
		ms = min(ms, total-1)
	} else {
		ms %= total
	}
	for _, f := range frames {
		if ms < f.MS {
			return f.Frame
		}
		ms -= f.MS
	}
	return ""
}

// A small hop stays on the idle pose. Its optional artwork follows the
// same 1-to-0 clock as the lift, even when the motion level changes.
func (k *kit) idleFrame(t float64, face string, hop float64) string {
	if face == "happy" && hop > 0 && len(k.Clips["hop"]) > 0 {
		return k.frame("hop", 1-hop)
	}
	// Other reactions paint their own ears.
	if face != "" && face != "blink" && face != "happy" {
		return ""
	}
	return k.frame("idle", t)
}

// Work poses leave the idle details free. Reactions and gestures have
// their own silhouettes, including folded ears and a tucked tail.
func (k *kit) workDetail(clip string, t float64) string {
	switch clip {
	case "type", "read", "sketch", "think", "lens", "coffee":
		return k.frame("idle", t)
	}
	return ""
}

func (e *PetEngine) cell() float64 {
	// Only the anchor needs snapping. Rounding each cell to whole device
	// pixels merges small and normal at 100%, normal and large at 125%.
	switch e.cfg.Pet.Size {
	case prefs.ToySmall:
		return 1
	case prefs.ToyLarge:
		return 2
	default:
		return 1.5
	}
}

func (e *PetEngine) shape() (half, tall float64) {
	k := kits[e.client]
	cell := e.cell()
	crown := k.Crown
	if item := e.memo.Companionship.worn(e.client, e.trial).ID; item != "" {
		crown = min(crown, float64(k.Gear[string(item)].Y))
	}
	return k.half * cell, (k.Anchor.Y - crown) * cell
}

func (e *PetEngine) top() float64 { _, tall := e.shape(); return round(e.pos.Y) - tall }

func (e *PetEngine) work() string {
	if lead := e.lead(); lead != nil && e.floating() && !e.busyFace() {
		return lead.act
	}
	return ""
}

func (e *PetEngine) clip(act string) string {
	switch {
	case !e.floating():
		return "held"
	case e.drink != "":
		return "coffee"
	case e.stretch > 0:
		return "stretch"
	case e.hop > 0 && e.hopBig:
		return "glad"
	case e.wave > 0:
		return "greet"
	case e.sleeping:
		return "doze"
	}
	switch act {
	case "write", "bash":
		return "type"
	case "read", "think":
		return act
	case "edit":
		return "sketch"
	case "search":
		return "lens"
	case "wait":
		if int(e.t/9)%3 == 1 {
			return "coffee"
		}
	}
	return "idle"
}

func (e *PetEngine) mood(hover bool) string {
	switch {
	case e.dizzy > 0 || !e.floating():
		return "wince"
	case e.pout > 0:
		return "pout"
	case e.bang > 0 || e.sweat > 0:
		return "wow"
	case e.sleeping:
		return "blink"
	case e.pat > 0:
		if e.client == prefs.PetClaudeCode {
			return "happy"
		}
		return "shy"
	case e.wave > 0:
		return "happy"
	case e.whim > 0:
		return e.whimFace
	case e.blink > 0:
		return "blink"
	case hover:
		return "happy"
	}
	return ""
}

// Only expose the eyelids on unobstructed faces. Keep the magnifier,
// sleeping eyes and held expression intact.
func canBlink(clip, frame string) bool {
	// The raised greeting poses already have a closed-eye smile.
	return clip == "type" || clip == "read" || clip == "sketch" || clip == "think" || frame == "greet"
}

func (e *PetEngine) pose() Pose {
	k := kits[e.client]
	act := e.work()
	p := Pose{KitID: e.client, Clip: e.clip(act), LegLift: -1, Facing: -1, GearStage: e.memo.Companionship.worn(e.client, e.trial).Stage, CellSize: e.cell(), Blush: e.blush,
		GrabEnabled: e.cfg.Pet.Grab && !e.cfg.Pet.ClickThrough, Held: e.grab != nil, Flying: e.flying, Sleeping: e.sleeping}
	elapsed := max(0, e.t-e.clipStart)
	swing := e.motion().swing
	tempo := 1.0
	if swing == 0 {
		tempo = .65
	} else if swing > 1 {
		tempo = 1.2
	}
	if p.Clip == "coffee" {
		p.Mug = e.memo.Companionship.bond(e.client).TeaStamps >= StampsPerMug
	}
	if p.Clip == "coffee" && e.drink != "" {
		p.Drink = e.drink
		p.Frame = k.frame("coffee", e.sipTime)
	} else if p.Clip != "idle" {
		p.Frame = k.frame(p.Clip, elapsed*tempo)
	}
	own := slices.Contains(k.OwnFace, p.Clip)
	if !own {
		p.Face = e.mood(false)
	} else if e.blink > 0 && canBlink(p.Clip, p.Frame) {
		p.Face = "blink"
	}
	if e.wave > 0 {
		if k.Hand.X >= k.Anchor.X {
			p.Facing = 1
		}
	} else if pt := e.pointer; pt != nil {
		if e.pout > 0 {
			if pt.X <= e.pos.X {
				p.Facing = 1
			}
		} else if act == "" && e.floating() && pt.X > e.pos.X {
			p.Facing = 1
		}
	}
	if act == "think" && e.pos.X-p.CellSize*k.half < 50 {
		p.Facing = 1
	}
	if swing > 0 && e.dizzy == 0 {
		// Keep the same phase across task changes, even when a tool is brief.
		if p.Clip == "idle" {
			p.Frame = k.idleFrame(e.t*tempo, p.Face, e.hop)
			if e.pat > 0 && e.memo.Companionship.bond(e.client).level() >= 3 {
				// Move only the hair, fins or ears, leaving the pat expression intact.
				p.Frame = patDetail(e.client, e.pat)
			}
			p.LegLift = [4]int{0, -1, 1, -1}[int(e.t*swing)%4]
			if k.Curl != nil {
				p.CurlSway = [4]int{0, 1, 0, -1}[int(e.t/.45)%4]
			}
		} else {
			p.Detail = k.workDetail(p.Clip, e.t*tempo)
		}
	}
	lift := 0.0
	if e.floating() {
		lift = [4]float64{0, 1, 2, 1}[int(e.t/.6)%4] * p.CellSize
		if e.transition && elapsed < .24 && swing > 0 && e.hop == 0 {
			lift += round(2*math.Sin(math.Pi*elapsed/.24)) * p.CellSize
		}
	}
	if e.hop > 0 {
		height := 6.0
		if e.hopBig {
			height = 10
		}
		lift += math.Sin(e.hop*math.Pi) * height * max(1, swing)
	}
	dpr := e.geometry.DPR
	lift = min(lift, max(0, e.top()-e.geometry.Top-3))
	p.Anchor = Point{round(e.pos.X*dpr) / dpr, round((round(e.pos.Y)-lift)*dpr) / dpr}
	p.Hand = Point{p.Anchor.X + (k.Hand.X-k.Anchor.X)*p.CellSize, p.Anchor.Y + (k.Hand.Y-k.Anchor.Y)*p.CellSize}
	half, tall := e.shape()
	p.Body = Rect{p.Anchor.X - half, p.Anchor.Y - tall, 2 * half, tall}
	p.Pixels = e.sprites.Get(p)
	if e.pointer != nil && p.Contains(*e.pointer) {
		p.Hovered = true
		if p.Face == "" && !own {
			p.Face = e.mood(true)
			p.Pixels = e.sprites.Get(p)
		}
	}
	return p
}

func chipY(p Pose) float64 {
	// All headpieces fit within the silhouette's original top row.
	return p.Body.Y - 16
}

func (e *PetEngine) chips(p Pose) []Chip {
	lead, act := e.lead(), e.work()
	client := string(e.client)
	if lead != nil {
		client = lead.client
	}
	var chips []Chip
	if e.cfg.Status && lead != nil && lead.tool != "" && act != "" && act != "wait" && act != "think" && act != "write" {
		text := lead.tool
		if name, ok := strings.CutPrefix(text, "mcp__"); ok {
			if server, action, found := strings.Cut(name, "__"); found && action != "" {
				text = strings.ReplaceAll(server+" · "+action, "_", " ")
			}
		}
		if lead.count > 1 {
			text += " ×" + strconv.Itoa(lead.count)
		}
		chips = append(chips, Chip{Text: text, Client: client})
	}
	rate := int(round(e.crew.rate))
	if e.cfg.Pet.Rate && (rate > 0 || lead != nil && lead.act != "wait") {
		chips = append(chips, Chip{Text: strconv.Itoa(rate) + " tok/s", Client: client})
	}
	const chipPad, gap = 12, 26
	top, bottom := e.geometry.Top+chipPad, e.geometry.H-chipPad
	span := gap * float64(len(chips)-1)
	y := chipY(p) - span
	if y < top {
		y = p.Anchor.Y + 16
	}
	y = clamp(y, top, max(top, bottom-span))
	for i := range chips {
		chips[i].Anchor = Point{p.Anchor.X, min(bottom, y+gap*float64(i))}
	}
	return chips
}
