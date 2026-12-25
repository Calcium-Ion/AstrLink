package view

import (
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
	petart "github.com/QuantumNous/astrlink/desktop/src/toys/pet-art"
)

type patch struct {
	X, Y int
	Rows []string
}
type area struct{ X, Y, W, H int }
type kit struct {
	W, H, Head, Crown int
	Anchor            image.Point
	Base              []string
	Palette           map[string]string
	Faces, Frames     map[string]patch
	OwnFace           []string
	Legs              []area
	Curl              *area
	colors            [256]color.NRGBA
}

func hexRGB(s string) uint32 {
	n, err := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 24)
	if err != nil {
		panic(err)
	}
	return uint32(n)
}

func palette(entries map[string]string) (p [256]color.NRGBA) {
	for c, v := range entries {
		n := hexRGB(v)
		p[c[0]] = color.NRGBA{R: byte(n >> 16), G: byte(n >> 8), B: byte(n), A: 255}
	}
	return
}

// Only the immutable source kits are shared across overlays.
var kits = sync.OnceValue(func() map[prefs.PetCharacter]*kit {
	result := make(map[prefs.PetCharacter]*kit)
	for id, name := range map[prefs.PetCharacter]string{
		prefs.PetClaudeCode: "claude", prefs.PetCodex: "codex", prefs.PetDeepseekHarness: "deepseek", prefs.PetGeminiCLI: "gemini",
	} {
		data, err := petart.FS.ReadFile(name + ".json")
		if err != nil {
			panic(err)
		}
		k := new(kit)
		if err = json.Unmarshal(data, k); err != nil {
			panic(err)
		}
		k.colors = palette(k.Palette)
		if k.Head == 0 {
			k.Head = k.Crown
		}
		result[id] = k
	}
	return result
})

var badgeColors = palette(map[string]string{
	"Y": "#f4c95d", "y": "#c99a2e", "w": "#fffaf0", "P": "#ff8fa3", "p": "#d9607a", "R": "#e5484d", "r": "#a3262b", "B": "#5aa9ff",
})

var badges = []struct {
	stage, x, y int
	rows        []string
}{
	{1, -8, 7, []string{"..Y..", ".YYY.", "YYwYY", ".YyY.", ".y.y."}},
	{3, -15, 16, []string{".P.P.", "PPPPP", ".PYP.", "PPPPP", ".p.p."}},
	{5, 2, -1, []string{"RR.....RR", "RRR...RRR", "RRRRrRRRR", "RRr...rRR", "Rr.....rR"}},
	{7, 2, -2, []string{"Y.....Y.....Y", "YY...YYY...YY", "YYY.YYYYY.YYY", "YYYYYYYYYYYYY", "YYYYwYYYwYYYY", "yyRyyyByyyRyy"}},
}

func overlay(img *image.NRGBA, p patch, colors *[256]color.NRGBA, clearDots bool) {
	for y, row := range p.Rows {
		for x := 0; x < len(row); x++ {
			c := row[x]
			if c == ' ' || c == '.' && !clearDots {
				continue
			}
			img.SetNRGBA(p.X+x, p.Y+y, colors[c])
		}
	}
}

func lift(img *image.NRGBA, r area) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			if c := img.NRGBAAt(x, y); c.A != 0 {
				img.SetNRGBA(x, y-1, c)
				img.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
}

func sway(img *image.NRGBA, r area, dx int) {
	// Traverse away from the destination to avoid overwriting unread pixels.
	for y := r.Y; y < r.Y+(r.H*3+4)/5; y++ {
		for i := 0; i < r.W; i++ {
			x := r.X + i
			if dx > 0 {
				x = r.X + r.W - 1 - i
			}
			if c := img.NRGBAAt(x, y); c.A != 0 {
				img.SetNRGBA(x, y, color.NRGBA{})
				img.SetNRGBA(x+dx, y, c)
			}
		}
	}
}

type spriteKey struct {
	kit               prefs.PetCharacter
	clip, frame, face string
	leg, curl, gear   int
}

func (k *kit) compose(key spriteKey) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, k.W, k.H))
	overlay(img, patch{Rows: k.Base}, &k.colors, true)
	if !slices.Contains(k.OwnFace, key.frame) {
		overlay(img, k.Faces[key.face], &k.colors, true)
	}
	overlay(img, k.Frames[key.frame], &k.colors, true)
	if key.leg >= 0 && key.leg < len(k.Legs) {
		lift(img, k.Legs[key.leg])
	}
	if key.curl != 0 && k.Curl != nil {
		sway(img, *k.Curl, key.curl)
	}
	for _, b := range badges {
		if key.gear < b.stage || b.stage == 5 && key.gear >= 7 {
			continue
		}
		// Integer division matches JS round(center - width/2) on odd widths.
		overlay(img, patch{k.Anchor.X + b.x - len(b.rows[0])/2, k.Head + b.y - len(b.rows)/2, b.rows}, &badgeColors, false)
	}
	return img
}

const maxSprites = 256

// FIFO owned by a single graph. Eviction drops references, never reuses
// pixels that a recording on the platform thread might still be drawing.
type spriteCache struct {
	frames map[spriteKey]*image.RGBA
	order  [maxSprites]spriteKey
	next   int
}

func (c *spriteCache) get(p scene.Pose) *image.RGBA {
	k := kits()[p.KitID]
	if k == nil {
		return nil
	}
	key := spriteKey{p.KitID, p.Clip, p.Frame, p.Face, p.LegLift, p.CurlSway, p.GearStage}
	if key.gear > 0 {
		key.gear = (key.gear - 1) | 1
	}
	if img := c.frames[key]; img != nil {
		return img
	}
	if c.frames == nil {
		c.frames = make(map[spriteKey]*image.RGBA)
	}
	if len(c.frames) == maxSprites {
		delete(c.frames, c.order[c.next])
	}
	// NSGo requires premultiplied RGBA. Kit cells are fully opaque or
	// transparent black, so the immutable NRGBA storage already matches.
	raw := k.compose(key)
	img := &image.RGBA{Pix: raw.Pix, Stride: raw.Stride, Rect: raw.Rect}
	c.frames[key] = img
	c.order[c.next] = key
	c.next = (c.next + 1) % maxSprites
	return img
}
