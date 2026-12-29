package scene

import "math"

type heart struct {
	Point
	age float64
}
type particle struct {
	Effect
	vx, vy, age, life, scale float64
}

func (e *PetEngine) sparkle() {
	if e.motion().fx == 0 {
		return
	}
	half, tall := e.shape()
	e.puff(EffectSpark, Point{e.pos.X - half, e.top() + .34*tall}, 1, "yellow", "", 38, 55, 1.5, 3, false)
	e.puff(EffectSpark, Point{e.pos.X + half, e.top() + .17*tall}, 1, "yellow", "", 38, 55, 1.5, 2, false)
}

func (e *PetEngine) stepHearts(dt float64) {
	target := 0.0
	if e.pat > 0 {
		target = 1
	} else if e.grab != nil {
		target = .45
	}
	e.blush += (target - e.blush) * min(dt*5, 1)
	if math.Abs(e.blush-target) < .001 {
		e.blush = target
	}
	e.heartAt -= dt
	enjoying := e.drink != "" && e.enjoyedTea() && e.sipTime >= 2.26 && e.sipTime < 3.5 && e.motion().fx > 0
	if (e.pat > 0 || enjoying) && e.heartAt <= 0 {
		e.heartAt = .32
		x, y := e.pos.X, e.top()+10
		if enjoying {
			half, tall := e.shape()
			side := 1.0
			if len(e.hearts) > 0 && e.hearts[len(e.hearts)-1].X > x {
				side = -1
			}
			x += side * half * (.9 + e.rand()*.2)
			y = e.top() + tall*(.15+e.rand()*.18)
		} else {
			x += (e.rand() - .5) * 80
		}
		e.hearts = append(e.hearts, heart{Point: Point{x, y}})
	}
	kept := e.hearts[:0]
	for _, h := range e.hearts {
		h.age += dt
		h.Y -= 34 * dt
		if h.age < 1.4 {
			kept = append(kept, h)
		}
	}
	e.hearts = kept
}

// Match spawn then scaleFx, including random draws for thinned particles.
func (e *PetEngine) puff(kind EffectKind, at Point, n int, ink, client string, spread, up, life, size float64, orb bool) {
	scale := 1.0
	if orb {
		scale = orbScale
	}
	batch := make([]particle, n)
	for i := range batch {
		batch[i] = particle{Effect: Effect{Kind: kind, Position: at, Size: size * scale, Ink: ink, Client: client, OrbLayer: orb},
			vx: (e.rand() - .5) * spread, vy: -e.rand()*up - 8, life: life * (.6 + e.rand()*.6), scale: scale}
	}
	fx := e.motion().fx
	if fx == 1 {
		e.particles = append(e.particles, batch...)
		return
	}
	for _, p := range batch {
		count := int(fx)
		if e.rand() < fx-float64(count) {
			count++
		}
		for i := range count {
			if i > 0 {
				p.vx = p.vx*(.6+e.rand()*.8) + (e.rand()-.5)*40
				p.vy *= .6 + e.rand()*.8
			}
			e.particles = append(e.particles, p)
		}
	}
}

func (e *PetEngine) stepParticles(dt float64) {
	kept := e.particles[:0]
	for _, p := range e.particles {
		p.age += dt
		if p.age >= p.life {
			continue
		}
		p.Position.X += p.vx * dt * p.scale
		p.Position.Y += p.vy * dt * p.scale
		p.vy += 60 * dt
		kept = append(kept, p)
	}
	e.particles = kept
}

func (e *PetEngine) effects(p Pose) []Effect {
	var out []Effect
	x, top, half, face := p.Anchor.X, p.Body.Y, p.Body.W/2, float64(p.Facing)
	if e.cfg.Status {
		if e.work() == "think" {
			out = append(out, Effect{Kind: EffectThought, Position: Point{x + face*(half+14), top + 4}, Size: 4, Alpha: 1, LitDots: int(e.t*3) % 4})
		}
		if e.sleeping {
			for i := range 3 {
				ph := math.Mod(e.t*.45+float64(i)/3, 1)
				out = append(out, Effect{Kind: EffectZ, Position: Point{x - face*(half+8) - ph*22, top + 60 - ph*40}, Size: round(14 + ph*10), Alpha: 1 - ph, Ink: "muted"})
			}
		}
	}
	if e.dizzy > 0 {
		for i := range 3 {
			a := e.t*6 + float64(i)*2.1
			out = append(out, Effect{Kind: EffectDizzyStar, Position: Point{x + math.Cos(a)*44, top + 6 + math.Sin(a)*9}, Size: 3, Alpha: 1, Ink: "yellow"})
		}
	}
	if e.pout > 0 {
		out = append(out, Effect{Kind: EffectAnger, Position: Point{x - face*half + 7.5, top + 21.5}, Size: 3, Alpha: 1})
	}
	if e.sweat > 0 {
		out = append(out, Effect{Kind: EffectSweat, Position: Point{x + face*(half-4) + 7.5, top + 41.5 + math.Mod(e.sweat, 1)*8}, Size: 3, Alpha: 1})
	}
	if e.bang > 0 {
		out = append(out, Effect{Kind: EffectBang, Position: Point{x + face*(half-6), top + 18 - (.7-e.bang)*24}, Size: 30, Alpha: 1, Ink: "orange"})
	}
	for _, h := range e.hearts {
		out = append(out, Effect{Kind: EffectHeart, Position: Point{h.X + .5, h.Y + 9}, Size: 3, Alpha: 1 - h.age/1.4})
	}
	for _, part := range e.particles {
		mark := part.Effect
		mark.Alpha = round(clamp(1.2-part.age/part.life, 0, 1)*16) / 16
		grid := 2 * part.scale
		mark.Position = Point{round(mark.Position.X/grid) * grid, round(mark.Position.Y/grid) * grid}
		if mark.Kind != EffectParticle {
			mark.Position.X += mark.Size / 2
			mark.Position.Y += mark.Size / 2
		}
		out = append(out, mark)
	}
	return out
}
