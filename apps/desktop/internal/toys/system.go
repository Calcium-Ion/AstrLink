package toys

import (
	"context"
	"math"
	"runtime"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// desktopSystem adapts NSGo surface points to the toy runtime.
type desktopSystem struct{}

func (desktopSystem) available() bool { return platformAvailable() && shell.CanNativeOverlay() }

func rectOf(r shell.Rectangle) rect {
	return rect{float64(r.X), float64(r.Y), float64(r.Width), float64(r.Height)}
}

func rectangle(r rect) shell.Rectangle {
	return shell.Rectangle{X: int(math.Round(r.x)), Y: int(math.Round(r.y)), Width: int(math.Round(r.w)), Height: int(math.Round(r.h))}
}

func (desktopSystem) geometry(checkFullscreen bool) (geometry, bool) {
	displays := shell.Displays()
	if len(displays) == 0 {
		return geometry{}, false
	}
	g := geometry{dock: dockRect()}
	monitors := transforms(displays, runtime.GOOS)
	if checkFullscreen {
		markFullscreen(monitors)
	}
	for _, d := range monitors {
		screen := screenOf(d.pixels(d.bounds), d.pixels(d.work))
		screen.scale = d.scale
		screen.fullscreen = d.fullscreen
		g.screens = append(g.screens, screen)
	}

	return g, true
}

// desktopProbe reads the mouse through NSGo and the button, the idle time from the system.
type desktopProbe struct {
	ctx    context.Context
	os     osProbe
	ticker *time.Ticker
}

func (desktopSystem) openProbe(ctx context.Context) (probe, <-chan time.Time) {
	t := time.NewTicker(tick)
	return desktopProbe{ctx, openOSProbe(), t}, t.C
}

func (p desktopProbe) pointer() (point, bool, bool) {
	at, ok := shell.Cursor(p.ctx)
	if !ok {
		return point{}, false, false
	}
	cursor := point{float64(at.X), float64(at.Y)}
	if runtime.GOOS != "darwin" {
		for _, d := range transforms(shell.Displays(), runtime.GOOS) {
			if d.bounds.holds(cursor) {
				r := d.pixels(rect{x: cursor.x, y: cursor.y})
				cursor = point{r.x, r.y}
				break
			}
		}
	}
	return cursor, true, p.os.buttonDown()
}

// idleSeconds is the system's own reading, else NSGo's, which is 0 where
// the system does not tell: never away.
func (p desktopProbe) idleSeconds() (float64, bool) {
	if seconds, ok := p.os.idleSeconds(); ok {
		return seconds, true
	}
	return shell.IdleTime(p.ctx)
}

func (p desktopProbe) close() { p.ticker.Stop(); p.os.close() }

// NSGo's Windows virtual desktop divides monitor origins by the smallest
// display scale. Distances within each monitor use that monitor's own scale.
// X11 uses the GTK display scale. AppKit already reports global points.
type transform struct {
	bounds, work rect
	origin       point
	scale        float64
	fullscreen   bool
	occupied     bool
}

// Inspect windows in front-to-back order on each display. An editor in
// front of a full-screen player should bring the pet back, while status
// bars and small corner overlays should not change the result.
func (d *transform) observeWindow(window rect, windowed bool) {
	if d.occupied || !window.holds(d.pixels(d.bounds).middle()) {
		return
	}
	d.occupied = true
	d.fullscreen = !windowed && d.coveredBy(window)
}

// Compare the entire display, not the work area (which a maximized window
// fills). Converting rounded desktop points back to pixels can lose a pixel.
func (d transform) coveredBy(window rect) bool {
	b := d.pixels(d.bounds)
	eps := math.Ceil(d.scale) - 1
	return window.x <= b.x+eps && window.y <= b.y+eps &&
		window.x+window.w >= b.x+b.w-eps && window.y+window.h >= b.y+b.h-eps
}

func transforms(displays []shell.Display, goos string) []transform {
	least := math.Inf(1)
	for _, d := range displays {
		if d.ScaleFactor > 0 {
			least = math.Min(least, d.ScaleFactor)
		}
	}
	var out []transform
	for _, d := range displays {
		b := rectOf(d.Bounds)
		scale := d.ScaleFactor
		if goos == "darwin" || scale <= 0 {
			scale = 1
		}
		originScale := scale
		if goos == "windows" && !math.IsInf(least, 0) {
			originScale = least
		}
		out = append(out, transform{bounds: b, work: rectOf(d.WorkArea), origin: point{b.x * originScale, b.y * originScale}, scale: scale})
	}
	return out
}
func (d transform) pixels(b rect) rect {
	return rect{d.origin.x + (b.x-d.bounds.x)*d.scale, d.origin.y + (b.y-d.bounds.y)*d.scale, b.w * d.scale, b.h * d.scale}
}
func (d transform) points(b rect) rect {
	return rect{d.bounds.x + (b.x-d.origin.x)/d.scale, d.bounds.y + (b.y-d.origin.y)/d.scale, b.w / d.scale, b.h / d.scale}
}
func windowFrame(b rect) shell.Rectangle {
	for _, d := range transforms(shell.Displays(), runtime.GOOS) {
		if d.pixels(d.bounds).holds(b.middle()) {
			r := d.points(b)
			// Keep the one-pixel work-area inset after rounding to whole points.
			r.h = math.Floor(r.h)
			return rectangle(r)
		}
	}
	return rectangle(b)
}
