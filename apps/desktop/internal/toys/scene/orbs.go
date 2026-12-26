package scene

import (
	"math"
	"regexp"
)

const orbScale = 1.5

type orbState struct {
	Point
	model, vendor string
	fade, hold    float64
}

func (o *orbState) swap(model string) {
	o.model, o.vendor, o.fade = model, ModelVendor(model), 0
}

// ModelBrandIcon's first match wins. Client-only icons are not model IDs.
var modelBrands = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"openai", regexp.MustCompile(`(?i)gpt-[345]|sora|gpt-oss|o[134]-|(^|/)o[134]|dall-?e|text-embedding-|tts-|whisper-|codex|davinci|babbage|omni-moderation|text-moderation|text-ad[ab]|computer-use|(^|/)gpt-|openai`)},
	{"zhipu", regexp.MustCompile(`(?i)(^|/|-)glm-|/glm\d|chatglm`)},
	{"claude", regexp.MustCompile(`(?i)claude`)},
	{"anthropic", regexp.MustCompile(`(?i)anthropic`)},
	{"meta", regexp.MustCompile(`(?i)llama|/l3`)},
	{"gemini", regexp.MustCompile(`(?i)gemini`)},
	{"gemma", regexp.MustCompile(`(?i)gemma`)},
	{"kimi", regexp.MustCompile(`(?i)kimi|moonshot`)},
	{"qwen", regexp.MustCompile(`(?i)qwen|qwq|qvq|wanx|wan\d/|wan\d\.\d-|tongyi|gte-rerank`)},
	{"minimax", regexp.MustCompile(`(?i)minimax|abab|^image-`)},
	{"mistral", regexp.MustCompile(`(?i)mistral|mixtral|codestral|mathstral|/mn-|pixtral|ministral|magistral|devstral|voxtral`)},
	{"stepfun", regexp.MustCompile(`(?i)step`)},
	{"wenxin", regexp.MustCompile(`(?i)ernie|irag`)},
	{"doubao", regexp.MustCompile(`(?i)^ep-|doubao-`)},
	{"hunyuan", regexp.MustCompile(`(?i)hunyuan|hy3`)},
	{"bytedance", regexp.MustCompile(`(?i)skylark|seed-|bytedance`)},
	{"grok", regexp.MustCompile(`(?i)(^|/)grok-`)},
	{"deepseek", regexp.MustCompile(`(?i)deepseek`)},
	{"xiaomi", regexp.MustCompile(`(?i)(^|/)mimo-`)},
}

// ModelVendor is the mark key for a model, including the generic fallback.
func ModelVendor(model string) string {
	for _, v := range modelBrands {
		if v.pattern.MatchString(model) {
			return v.name
		}
	}
	return "brain"
}

// Move the whole pair of columns inward at an edge. Flipping individual
// slots can put two models in the same place, especially in corners.
func (e *PetEngine) slot(i int) Point {
	half, tall := e.shape()
	g := e.geometry
	const margin = 24
	rows := (len(e.crew.members) + 1) / 2
	gap := clamp((tall-24)/2, 40, 48)
	span := float64(rows-1) * gap
	y := clamp(e.top()+tall*.5-span/2, g.Top+margin, g.H-margin-span)
	reach := half + 70
	left, right := max(margin, e.pos.X-reach), min(g.W-margin, e.pos.X+reach)
	if e.pos.X-left < half+24 {
		left = min(right, g.W-margin-48)
		right = left + 48
	} else if right-e.pos.X < half+24 {
		right = max(left, margin+48)
		left = right - 48
	}
	x := left
	if i%2 != 0 {
		x = right
	}
	return Point{x, y + float64(i/2)*gap}
}

func (e *PetEngine) stepOrbs(dt float64) {
	if len(e.crew.members) == 0 {
		e.hoverID = ""
		return
	}
	var targets [maxOrbs]Point
	var next [maxOrbs]Point
	g := e.geometry
	half, _ := e.shape()
	snap := false
	for i, m := range e.crew.members {
		to := e.slot(i)
		if m.orb == nil {
			m.orb = &orbState{Point: to}
			m.orb.swap(m.model)
		}
		o := m.orb
		if m.model != o.model && m.slip <= 0 {
			o.swap(m.model)
		}
		o.fade = min(1, o.fade+dt*1.4)
		o.hold = max(0, o.hold-dt)
		speed := 5.0
		if o.hold > 0 {
			p := e.pose()
			side := float64(p.Facing)
			x := e.pos.X + side*(half+22)
			if x < 24 || x > g.W-24 {
				x = e.pos.X - side*(half+22)
			}
			hand := Point{x, clamp(p.Hand.Y-8, g.Top+24, g.H-24)}
			clear := x >= 24 && x <= g.W-24
			for j := range e.crew.members {
				slot := e.slot(j)
				if i != j && math.Hypot(hand.X-slot.X, hand.Y-slot.Y) < 40 {
					clear = false
				}
			}
			if clear {
				to = hand
			}
			speed = 7
		}
		targets[i] = to
		k := min(1, dt*speed)
		q := Point{o.X + (to.X-o.X)*k, o.Y + (to.Y-o.Y)*k}
		next[i] = q
		// Fast drags and monitor changes may move a column across the pet.
		// Reflow together instead of flying through the face or another icon.
		offscreen := q.X < 20 || q.X > g.W-20 || q.Y < g.Top+20 || q.Y > g.H-20
		crossing := math.Abs(q.X-e.pos.X) < half+18 || (q.X-e.pos.X)*(to.X-e.pos.X) < 0
		if offscreen || crossing || math.Hypot(q.X-to.X, q.Y-to.Y) > 96 {
			snap = true
		}
		for _, other := range next[:i] {
			if math.Hypot(q.X-other.X, q.Y-other.Y) < 38 {
				snap = true
			}
		}
	}
	hover := ""
	nearest := 24.0
	for i, m := range e.crew.members {
		o := m.orb
		o.Point = next[i]
		if snap {
			o.Point = targets[i]
		}
		if p := e.pointer; p != nil && e.grab == nil && e.cfg.Orb {
			if d := math.Hypot(p.X-o.X, p.Y-o.Y); d < nearest {
				hover, nearest = m.id, d
			}
		}
	}
	if hover != e.hoverID {
		e.hoverID, e.hoverAt = hover, e.t-dt
	}
}

func (e *PetEngine) orbs() []Orb {
	if !e.cfg.Orb {
		return nil
	}
	var out []Orb
	for _, m := range e.crew.members {
		o := m.orb
		v := Orb{ID: m.id, Client: m.client, Vendor: o.vendor, Model: o.model, Position: Point{round(o.X/orbScale) * orbScale, round(o.Y/orbScale) * orbScale}, Alpha: o.fade, Scale: orbScale, Held: o.hold > 0}
		if m.act != "wait" {
			v.RingProgress = 1
		} else if !v.Held {
			v.Alpha *= .55
		}
		if e.hoverID == m.id && e.t-e.hoverAt >= .8-1e-9 {
			v.Card = &HoverCard{Anchor: Point{clamp(o.X, 110, e.geometry.W-110), o.Y - 26}, Name: e.name(m.client), Action: e.label(m), Model: m.model}
		}
		out = append(out, v)
	}
	return out
}
