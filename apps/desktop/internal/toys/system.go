package toys

import (
	"log"
	"math"
	"runtime"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// desktopSystem adapts NSGo surface points to the toy runtime.
type desktopSystem struct {
	// preload is the script the pet's page runs first.
	preload func(label string) string
	// closed is told when a toy window closes on its own.
	closed   func(label string)
	detached func(bridge.Caller)
}

func (desktopSystem) available() bool { return platformAvailable() && shell.CanOverlay() }

func (desktopSystem) minTop() float64 { return platformMinTop }

func rectOf(r shell.Rectangle) rect {
	return rect{float64(r.X), float64(r.Y), float64(r.Width), float64(r.Height)}
}

func rectangle(r rect) shell.Rectangle {
	return shell.Rectangle{X: int(math.Round(r.x)), Y: int(math.Round(r.y)), Width: int(math.Round(r.w)), Height: int(math.Round(r.h))}
}

func (desktopSystem) geometry() (geometry, bool) {
	displays := shell.Displays()
	if len(displays) == 0 {
		return geometry{}, false
	}
	g := geometry{dock: dockRect()}
	for _, d := range transforms(displays, runtime.GOOS) {
		screen := screenOf(d.pixels(d.bounds), d.pixels(d.work))
		screen.scale = d.scale
		g.screens = append(g.screens, screen)
	}
	g.main = g.screens[0].frame
	return g, true
}

// desktopWindow is a toy window and its label.
type desktopWindow struct {
	w     *shell.Surface
	label string
}

var events = map[string]*host.Event[any]{
	FeedEvent:    host.ToysFeed,
	PrefsEvent:   host.ToysPrefs,
	PointerEvent: host.ToysPointer,
	FramesEvent:  host.ToysFrames,
	IdleEvent:    host.ToysIdle,
	ScreenEvent:  host.ToysScreen,
}

func (m desktopWindow) ID() uint64 { return m.w.ID }

func (m desktopWindow) IsDestroyed() bool { return m.w.IsDestroyed() }

func (m desktopWindow) SetIgnoreMouseEvents(caller bridge.Caller, ignore bool) {
	m.w.SetIgnoreMouseEvents(caller, ignore)
}

func (m desktopWindow) Emit(event string, payload any) {
	if e := events[event]; e != nil && !m.w.IsDestroyed() {
		if err := e.Emit(m.w, payload); err != nil {
			log.Printf("astrlink: unable to update the desktop toy %s: %v", m.label, err)
		}
	}
}

func (m desktopWindow) Destroy() { m.w.Destroy() }

// build opens the pet's window: hidden, the mouse let through, on her
// screen and shown without focus once her page is ready.
func (s desktopSystem) build(label string, _ geometry, frame rect) (window, bool) {
	if !s.available() {
		// A see-through window needs a compositor; without one she would
		// be a black sheet over the screen.
		log.Printf("astrlink: desktop toys: transparent overlays unavailable; the pet stays in")
		return nil, false
	}
	preload := ""
	if s.preload != nil {
		preload = s.preload(label)
	}
	b := windowFrame(frame)
	options := petWindowOptions(b, preload)
	options.OnDetach = s.detached
	w := shell.NewWindow(label, options)
	if w == nil {
		return nil, false
	}
	w.OnClosed(func() {
		if s.closed != nil && shell.Lookup(label) == nil {
			s.closed(label)
		}
	})
	w.OnReadyToShow(func() {
		// Keep the placement when the panel maps for the first time.
		w.SetBounds(b)
		preventActivation(w)
		w.ShowInactive()
		styleWindow(w)
		frontRegardless(w)
	})
	return desktopWindow{w, label}, true
}

func petWindowOptions(b shell.Rectangle, preload string) shell.WindowOptions {
	return shell.WindowOptions{Title: "AstrLink", Preload: preload, X: b.X, Y: b.Y, Width: b.Width, Height: b.Height,
		Positioned: true, Panel: true, NoActivate: true, Transparent: true, AlwaysOnTop: true}
}

func (desktopSystem) setFrame(w window, frame rect) {
	if m, ok := w.(desktopWindow); ok && !m.w.IsDestroyed() {
		m.w.SetBounds(windowFrame(frame))
	}
}

func (desktopSystem) origin(w window) (rect, float64, bool) {
	m, ok := w.(desktopWindow)
	if !ok || m.w.IsDestroyed() {
		return rect{}, 0, false
	}
	b := rectOf(m.w.Bounds())
	for _, d := range transforms(shell.Displays(), runtime.GOOS) {
		if d.bounds.holds(b.middle()) {
			return d.pixels(b), d.scale, true
		}
	}
	return rect{}, 0, false
}

// desktopProbe reads the mouse through NSGo and the button, the idle time
// and the other windows from the system.
type desktopProbe struct{ os osProbe }

func (desktopSystem) openProbe() probe { return desktopProbe{openOSProbe()} }

func (p desktopProbe) pointer() (point, bool, bool) {
	at, ok := shell.Cursor()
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
	return shell.IdleTime()
}

func (p desktopProbe) otherWindows() []otherWindow { return p.os.otherWindows() }

func (p desktopProbe) close() { p.os.close() }

// NSGo's Windows virtual desktop divides monitor origins by the smallest
// display scale. Distances within each monitor use that monitor's own scale.
// X11 uses the GTK display scale. AppKit already reports global points.
type transform struct {
	bounds, work rect
	origin       point
	scale        float64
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
		out = append(out, transform{b, rectOf(d.WorkArea), point{b.x * originScale, b.y * originScale}, scale})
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
