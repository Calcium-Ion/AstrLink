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

func (e *PetEngine) slot(i int) Point {
	half, _ := e.shape()
	side := float64((i%2)*2 - 1)
	row := float64(i / 2)
	reach := half + 58 + row*14
	x, y := e.pos.X+side*reach, e.top()+52-row*50
	if x < 24 || x > e.geometry.W-24 {
		x = e.pos.X - side*reach
		y += 50
	}
	return Point{x, max(e.geometry.Top+24, y)}
}

func (e *PetEngine) stepOrbs(dt float64) {
	hover := ""
	for i, m := range e.crew.members {
		to := e.slot(i)
		if m.orb == nil {
			m.orb = &orbState{Point: Point{to.X, to.Y - 120}}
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
			to = Point{e.pos.X + float64(p.Facing)*(p.Body.W/2+22), p.Hand.Y - 8}
			speed = 7
		}
		o.X += (to.X - o.X) * min(1, dt*speed)
		o.Y += (to.Y - o.Y) * min(1, dt*speed)
		if p := e.pointer; p != nil && e.grab == nil && e.cfg.Orb && math.Hypot(p.X-o.X, p.Y-o.Y) < 24 {
			hover = m.id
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
