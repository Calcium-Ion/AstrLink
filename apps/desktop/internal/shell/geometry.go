package shell

import (
	"errors"
	"math"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

type Point struct{ X, Y int }
type Size struct{ Width, Height int }
type Rectangle struct{ X, Y, Width, Height int }
type Display struct {
	Bounds, WorkArea Rectangle
	ScaleFactor      float64
}

func points(v core.Points) int { return int(math.Round(float64(v))) }

func rectangle(b core.Bounds) Rectangle {
	return Rectangle{points(b.Origin.X), points(b.Origin.Y), points(b.Size.Width), points(b.Size.Height)}
}

func (r Rectangle) frame(move bool) desktop.WindowFrame {
	return desktop.WindowFrame{X: core.Points(r.X), Y: core.Points(r.Y), Width: core.Points(r.Width), Height: core.Points(r.Height), Move: move}
}

func displays(monitors []core.DisplayInfo) []Display {
	out := make([]Display, 0, len(monitors))
	for _, m := range monitors {
		d := Display{rectangle(m.Frame), rectangle(m.VisibleFrame), float64(m.Scale)}
		if d.Bounds.Width <= 0 || d.Bounds.Height <= 0 {
			continue
		}
		if d.WorkArea.Width <= 0 || d.WorkArea.Height <= 0 {
			d.WorkArea = d.Bounds
		}
		if d.ScaleFactor <= 0 {
			d.ScaleFactor = 1
		}
		out = append(out, d)
		if m.Main {
			out[0], out[len(out)-1] = out[len(out)-1], out[0]
		}
	}
	return out
}

func Displays() []Display {
	a := Current()
	if a == nil {
		return nil
	}
	var result []Display
	_ = a.Do(a.ctx, func() error { result = displays(desktop.Monitors(a.scope)); return nil })
	return result
}

// FrontmostFullscreen reads the native presentation state, which is
// independent of whether the application's window is maximized.
func FrontmostFullscreen() bool {
	var full bool
	if a := Current(); a != nil {
		_ = a.Do(a.ctx, func() error { full = desktop.FrontmostApp(a.scope).FullScreen; return nil })
	}
	return full
}

func Matching(all []Display, r Rectangle) Display {
	best := -1
	var chosen Display
	for _, d := range all {
		b := d.Bounds
		area := max(0, min(b.X+b.Width, r.X+r.Width)-max(b.X, r.X)) * max(0, min(b.Y+b.Height, r.Y+r.Height)-max(b.Y, r.Y))
		if area > best {
			chosen, best = d, area
		}
	}
	return chosen
}

// WindowDisplay runs on the window graph, without dispatching back to it.
func WindowDisplay(cx *core.Scope, frame core.WindowFrame) Display {
	return Matching(displays(desktop.Monitors(cx)), Rectangle{
		X: points(frame.X), Y: points(frame.Y), Width: points(frame.Width), Height: points(frame.Height),
	})
}

func DisplayMatching(r Rectangle) Display { return Matching(Displays(), r) }

func PrimaryDisplay() Display { return DisplayMatching(Rectangle{}) }

// Convert CSS pixels to surface points using the actual view bounds. The
// viewport ratio includes text scaling and zoom, so multiplying by DPR again
// would expand the drag region over adjacent buttons.
func dragRegions(req bridge.DragRegionsRequest, b core.Bounds) ([]core.Bounds, error) {
	if len(req.Regions) == 0 {
		return nil, nil
	}
	valid := func(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
	width, height := req.ViewportWidth, req.ViewportHeight
	if len(req.Regions) > 128 || !valid(width) || !valid(height) || width <= 0 || height <= 0 ||
		!valid(req.DevicePixelRatio) || req.DevicePixelRatio <= 0 || b.Size.Width <= 0 || b.Size.Height <= 0 {
		return nil, errors.New("invalid drag viewport")
	}
	var out []core.Bounds
	for _, r := range req.Regions {
		if !valid(r.X) || !valid(r.Y) || !valid(r.Width) || !valid(r.Height) || r.Width < 0 || r.Height < 0 {
			return nil, errors.New("invalid drag rectangle")
		}
		x, y := max(r.X, 0), max(r.Y, 0)
		right, bottom := min(width, r.X+r.Width), min(height, r.Y+r.Height)
		if right <= x || bottom <= y {
			continue
		}
		out = append(out, core.Bounds{
			Origin: core.Point{X: b.Origin.X + core.Points(x/width)*b.Size.Width, Y: b.Origin.Y + core.Points(y/height)*b.Size.Height},
			Size:   core.Size{Width: core.Points((right-x)/width) * b.Size.Width, Height: core.Points((bottom-y)/height) * b.Size.Height},
		})
	}
	return out, nil
}
