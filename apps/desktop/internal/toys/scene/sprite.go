package scene

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type patch struct {
	X, Y int
	Rows []string
	From string // Optional action pose under a small animation delta.
}
type area struct{ X, Y, W, H int }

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

// Spaces preserve the underlying pose. Dots clear it, including the curl
// behind the cutouts of a bow or crown.
func (k *kit) overlay(img *image.NRGBA, p patch) {
	for y, row := range p.Rows {
		for x := 0; x < len(row); x++ {
			c := row[x]
			if c == ' ' {
				continue
			}
			img.SetNRGBA(p.X+x, p.Y+y, k.colors[c])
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
	kit                             prefs.PetCharacter
	drink                           MenuID
	mug                             bool
	clip, frame, detail, face, gear string
	leg, curl                       int
}

func (k *kit) compose(key spriteKey) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, k.W, k.H))
	k.overlay(img, patch{Rows: k.Base})
	own := slices.Contains(k.OwnFace, key.clip)
	blink := key.face == "blink" && canBlink(key.clip, key.frame)
	if !own {
		k.overlay(img, k.Faces[key.face])
	}
	for _, name := range [...]string{key.detail, key.frame} {
		if name == "" {
			continue
		}
		frame := k.Frames[name]
		if frame.From != "" {
			k.overlay(img, k.Frames[frame.From])
		}
		// A glance only moves the irises. Don't draw it across a blink or smile.
		if frame.From != "think" || key.face == "" || (own && !blink) {
			k.overlay(img, frame)
		}
	}
	if own && blink {
		k.overlay(img, k.Faces["blink"])
	}
	if key.drink != "" || key.mug {
		drawCup(img, key)
	}
	if key.leg >= 0 && key.leg < len(k.Legs) {
		lift(img, k.Legs[key.leg])
	}
	if key.curl != 0 && k.Curl != nil {
		sway(img, *k.Curl, key.curl)
	}
	if key.gear != "" {
		k.overlay(img, k.Gear[key.gear])
	}
	return img
}

const maxSprites = 256

// FIFO owned by a single graph. Eviction drops references, never reuses
// pixels that a recording on the platform thread might still be drawing.
type SpriteCache struct {
	frames map[spriteKey]*image.RGBA
	order  [maxSprites]spriteKey
	next   int
}

func (c *SpriteCache) Get(p Pose) *image.RGBA {
	k := kits[p.KitID]
	if k == nil {
		return nil
	}
	key := spriteKey{kit: p.KitID, clip: p.Clip, frame: p.Frame, detail: p.Detail, face: p.Face, leg: p.LegLift, curl: p.CurlSway, drink: p.Drink, mug: p.Mug}
	for _, piece := range Headpieces() {
		if piece.Stage > p.GearStage {
			break
		}
		key.gear = string(piece.ID)
	}
	if key.gear == "bow" || key.gear == "crown" {
		key.curl = 0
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

// SpriteBounds maps the original transparent grid, including its margins,
// to the same point coordinates as the painted overlay.
func (p Pose) SpriteBounds() Rect {
	k := kits[p.KitID]
	if k == nil {
		return Rect{}
	}
	return Rect{p.Anchor.X - k.Anchor.X*p.CellSize, p.Anchor.Y - k.Anchor.Y*p.CellSize, float64(k.W) * p.CellSize, float64(k.H) * p.CellSize}
}

func (p Pose) Contains(pt Point) bool {
	r := p.SpriteBounds()
	if p.Pixels == nil || !inside(r, &pt) {
		return false
	}
	x, y := int((pt.X-r.X)/p.CellSize), int((pt.Y-r.Y)/p.CellSize)
	return p.Pixels.RGBAAt(x, y).A != 0
}
