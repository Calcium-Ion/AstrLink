package view

import (
	"math"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

const (
	boxWidth  = 640
	boxHeight = 600
)

func snap(x, dpr float64) float64 { return math.Floor(x*dpr+.5) / dpr }

func boxAt(p scene.Pose, dpr float64) scene.Rect {
	return scene.Rect{X: snap(p.Anchor.X-boxWidth/2, dpr), Y: snap(p.Anchor.Y-34*5.25-300, dpr), W: boxWidth, H: boxHeight}
}

// A single local canvas keeps both layers in one transparent backing store.
// Its position and the drawing translation use exactly the same snapped origin.
func canvas(cx *core.Scope, frame func() scene.Frame) core.Node {

	ratio := func() float64 { return max(1, float64(cx.Env().PixelRatio())) }
	return core.View{TestID: "toy-art", PointerEvents: core.PointerEventsNone,
		StyleFunc: func() core.Style { return absolute(boxAt(frame().Pose, ratio())) },
		Children: []core.Node{core.Canvas{TestID: "toy-canvas", Sampling: core.ImageSamplingNearest,
			Style: core.Style{Width: core.Pt(boxWidth), Height: core.Pt(boxHeight)},
			Draw: func(d *core.Drawing, _ core.Size) {
				f := frame()
				dpr := ratio()
				pen := pixelPen{d, dpr}
				box := boxAt(f.Pose, dpr)
				d.Save().Translate(-float32(box.X), -float32(box.Y))
				drawSprite(d, f.Pose)
				for _, c := range f.Chips {
					drawChip(pen, c, box, f.Geometry.W)
				}
				for _, e := range f.Effects {
					if !e.OrbLayer {
						drawEffect(pen, e, f.Pose.Facing)
					}
				}
				for _, o := range f.Orbs {
					drawOrb(pen, o)
				}
				for _, e := range f.Effects {
					if e.OrbLayer {
						drawEffect(pen, e, f.Pose.Facing)
					}
				}
				d.Restore()
			}}}}
}

func drawSprite(d *core.Drawing, p scene.Pose) {
	if p.Pixels == nil || p.CellSize <= 0 {
		return
	}
	r := p.SpriteBounds()
	x, y, u := float32(r.X), float32(r.Y), float32(p.CellSize)
	d.SetImageSmoothing(false).DrawImageIn(core.ImageSource{Pixels: p.Pixels, Frozen: true}, x, y, float32(r.W), float32(r.H))
	// The shy face has its own cheek art. Fade in the residual tint during
	// the transition back to idle and when picked up.
	if p.Blush > 0 && p.Face != "shy" {
		d.Save().SetAlpha(float32(p.Blush) * .55).SetFillColor(core.RGB(0xff8fa3))
		for _, col := range []float32{32, 48} {
			d.FillRect(x+col*u, y+65*u, 5*u, 2*u)
		}
		d.Restore()
	}
}

var inks = map[string]core.Color{
	"ink": core.RGB(0x1a2a3d), "muted": core.RGB(0x6b788c), "navy": core.RGB(0x1d4d87), "line": core.RGB(0xc9d6e9),
	"yellow": core.RGB(0xeda100), "orange": core.RGB(0xeb6834), "red": core.RGB(0xe34948), "blue": core.RGB(0x2a78d6),
	"green": core.RGB(0x1baf7a), "pink": core.RGB(0xe87ba4), "violet": core.RGB(0x6250d6), "gold": core.RGB(0xf2d27c),
	"cloud": core.RGB(0xffffff), "slate": core.RGB(0x6d7f99), "shine": core.RGB(0xdbe6f6),
}

func effectInk(e scene.Effect, fallback core.Color) core.Color {
	if c := inks[e.Ink]; c != 0 {
		return c
	}
	if len(e.Ink) == 7 && e.Ink[0] == '#' {
		if n, err := strconv.ParseUint(e.Ink[1:], 16, 24); err == nil {
			return core.RGB(uint32(n))
		}
	}
	if e.Client != "" {
		return tint(e.Client)
	}
	return fallback
}

// Snap both ends of every run independently. Fractional DPRs distribute
// the extra device pixels across cells without seams or antialiased edges.
type pixelPen struct {
	*core.Drawing
	dpr float64
}

func (p pixelPen) align(n float32) float32 { return float32(snap(float64(n), p.dpr)) }
func (p pixelPen) rect(x, y, w, h float32) {
	x0, y0 := p.align(x), p.align(y)
	p.FillRect(x0, y0, p.align(x+w)-x0, p.align(y+h)-y0)
}

func pixels(d pixelPen, rows []string, x, y, u float32, colors map[byte]core.Color) {
	x -= float32(len(rows[0])) * u / 2
	y -= float32(len(rows)) * u / 2
	for i, row := range rows {
		for j := 0; j < len(row); {
			end := j + 1
			for end < len(row) && row[end] == row[j] {
				end++
			}
			if c := colors[row[j]]; c != 0 {
				d.SetFillColor(c)
				d.rect(x+float32(j)*u, y+float32(i)*u, float32(end-j)*u, u)
			}
			j = end
		}
	}
}

func drawEffect(d pixelPen, e scene.Effect, facing int) {
	if e.Alpha <= 0 {
		return
	}
	x, y, u := float32(e.Position.X), float32(e.Position.Y), float32(e.Size)
	if u <= 0 {
		u = 3
	}
	d.Save().SetAlpha(float32(e.Alpha))
	switch e.Kind {
	case scene.EffectHeart:
		pixels(d, []string{".XX.XX.", "XWLXLLX", "XLLLLLX", ".XLLLX.", "..XLX..", "...X..."}, x, y, u, map[byte]core.Color{
			'X': effectInk(e, core.RGB(0xdf5078)), 'L': core.RGB(0xff90af), 'W': core.RGB(0xffdfed),
		})
	case scene.EffectSweat:
		pixels(d, []string{"..B..", ".BBB.", "BBWBB", "BBBBB", ".BBB."}, x, y, u, map[byte]core.Color{'B': core.RGB(0x5aa9ff), 'W': core.RGB(0xe8f4ff)})
	case scene.EffectAnger:
		pixels(d, []string{".R.R.", "RR.RR", ".....", "RR.RR", ".R.R."}, x, y, u, map[byte]core.Color{'R': core.RGB(0xe5484d)})
	case scene.EffectSpark:
		pixels(d, []string{"...X...", "...L...", "..LWL..", "XLWWWLX", "..LWL..", "...L...", "...X..."}, x, y, u, map[byte]core.Color{
			'X': effectInk(e, inks["yellow"]), 'L': core.RGB(0xffc65a), 'W': core.RGB(0xfffee3),
		})
	case scene.EffectDizzyStar:
		d.SetFillColor(effectInk(e, inks["yellow"]))
		d.rect(x-u/2, y-u*1.5, u, u*3)
		d.rect(x-u*1.5, y-u/2, u*3, u)
	case scene.EffectThought:
		drawThought(d, d.align(x), d.align(y), facing, e.LitDots)
	case scene.EffectZ, scene.EffectBang:
		text, color := "Z", inks["muted"]
		if e.Kind == scene.EffectBang {
			text, color = "!", inks["orange"]
		}
		d.SetFillColor(effectInk(e, color)).SetTextAlign(core.TextAlignCenter).SetTextBaseline(core.BaselineMiddle).
			FillText(text, x, y, core.Font{Size: core.Points(u), Weight: 800})
	case scene.EffectParticle, scene.EffectBurst, scene.EffectDust, scene.EffectConfetti:
		if e.Kind != scene.EffectParticle {
			x -= u / 2
			y -= u / 2
		}
		d.SetFillColor(effectInk(e, inks["muted"]))
		d.rect(x, y, u, u)
	}
	d.Restore()
}

func drawThought(d pixelPen, x, y float32, facing, lit int) {
	line, cloud := inks["line"], inks["cloud"]
	d.SetFillColor(cloud).FillRect(x-24, y-16, 48, 32).FillRect(x-28, y-12, 56, 24)
	d.SetFillColor(line).FillRect(x-24, y-20, 48, 4).FillRect(x-24, y+16, 48, 4).
		FillRect(x-32, y-12, 4, 24).FillRect(x+28, y-12, 4, 24)
	for _, dx := range []float32{-28, 24} {
		d.FillRect(x+dx, y-16, 4, 4).FillRect(x+dx, y+12, 4, 4)
	}
	for i := 0; i < 3; i++ {
		color := line
		if i < lit {
			color = inks["ink"]
		}
		d.SetFillColor(color).FillRect(x+float32(i)*12-16, y-4, 8, 8)
	}
	d.SetFillColor(cloud).FillRect(x-float32(facing)*28, y+24, 8, 8)
	d.SetFillColor(line).FillRect(x-float32(facing)*36, y+36, 4, 4)
}

func drawChip(d pixelPen, c scene.Chip, box scene.Rect, width float64) {
	font := core.Font{Size: 11, Weight: core.FontWeightSemibold}
	left, right := max(6, float32(box.X)+3), min(float32(width)-6, float32(box.X+box.W)-3)
	maxText := min(236, right-left-14)
	if maxText < 12 {
		return
	}
	text := c.Text
	if d.MeasureText(text, font) > maxText {
		runes := []rune(text)
		lo, hi := 0, len(runes)
		for lo+1 < hi {
			mid := (lo + hi) / 2
			if d.MeasureText(string(runes[:mid])+"…", font) <= maxText {
				lo = mid
			} else {
				hi = mid
			}
		}
		text = string(runes[:lo]) + "…"
	}
	w := d.align(d.MeasureText(text, font) + 14)
	x := d.align(max(left, min(right-w, float32(c.Anchor.X)-w/2)))
	y := d.align(float32(c.Anchor.Y) - 9)
	col := tint(c.Client)
	d.Save().SetFillColor(light.Card).FillRect(x, y, w, 18)
	d.SetFillColor(col.Faded(.6)).FillRect(x, y-2, w, 2).FillRect(x, y+18, w, 2).FillRect(x-2, y, 2, 18).FillRect(x+w, y, 2, 18)
	d.SetFillColor(col).SetTextAlign(core.TextAlignCenter).FillText(text, x+w/2, y+13, font).Restore()
}

func drawOrb(d pixelPen, o scene.Orb) {
	if o.Alpha <= 0 {
		return
	}
	x, y, s := float32(o.Position.X), float32(o.Position.Y), float32(o.Scale)
	if s <= 0 {
		s = 1.5
	}
	vendor := vendorOf(o.Vendor, o.Model)
	d.Save().SetAlpha(float32(o.Alpha))
	if o.RingProgress > 0 {
		color := ringColors[vendor]
		if color == 0 {
			color = tint(o.Client)
		}
		end := float32((min(o.RingProgress, 1)*2 - .5) * math.Pi)
		d.SetStrokeColor(color).SetLineWidth(2*s).BeginPath().Arc(x, y, 10*s, -math.Pi/2, end, false).Stroke()
	}
	pixels(d, []string{"..KKKKK..", ".KWWWWWK.", "KWhWWWWWK", "KWWWWWWWK", "KWWWWWWWK", "KWWWWWWWK", "KWWWWWWWK", ".KWWWWWK.", "..KKKKK.."}, x, y, 2*s, map[byte]core.Color{'K': inks["slate"], 'h': inks["shine"], 'W': inks["cloud"]})
	d.SetFillColor(light.Foreground).DrawSVGIn(icons()[vendor], x-6*s, y-6*s, 12*s, 12*s).Restore()
}
