package view

import (
	"image"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

// WindowPointerPainted uses native view bounds (including on X11).
// Merge identical horizontal runs on adjacent rows, keeping holes clear.
// All coordinates are local to the immutable, unscaled sprite.
func opaqueRuns(img *image.RGBA) []image.Rectangle {
	if img == nil {
		return nil
	}
	var runs []image.Rectangle
	previous := make([]int, img.Rect.Dx())
	for y := 0; y < img.Rect.Dy(); y++ {
		for x := 0; x < len(previous); {
			if img.RGBAAt(x, y).A == 0 {
				x++
				continue
			}
			left := x
			for x < len(previous) && img.RGBAAt(x, y).A != 0 {
				x++
			}
			if i := previous[left] - 1; i >= 0 && runs[i].Max.X == x && runs[i].Max.Y == y {
				runs[i].Max.Y++
				continue
			}
			runs = append(runs, image.Rect(left, y, x, y+1))
			previous[left] = len(runs)
		}
	}
	return runs
}

func (v *overlayView) body(cx *core.Scope) core.View {
	// Reposition the group on movement, and diff its runs only when the mask
	// changes. Keep the original press target mounted throughout capture.
	var held *image.RGBA
	pixels := core.NewMemo(cx, func() *image.RGBA {
		f := v.frame()
		if !present(f.HitRects.Body) {
			held = nil
		} else if !f.HoldActive || held == nil {
			held = f.Pose.Pixels
		}
		return held
	})
	runs := core.NewMemoFunc(cx, func() []image.Rectangle { return opaqueRuns(pixels.Get()) }, slices.Equal[[]image.Rectangle])
	size := core.NewMemo(cx, func() float64 { return v.frame().Pose.CellSize })
	group := core.View{PointerEvents: core.PointerEventsBoxNone, StyleFunc: func() core.Style {
		f := v.frame()
		r := f.Pose.SpriteBounds()
		r.X -= f.HitRects.Body.X
		r.Y -= f.HitRects.Body.Y
		return absolute(r)
	}}
	group.Children = []core.Node{core.Each(runs.Get, func(r image.Rectangle) image.Point { return r.Min }, func(_ *core.Scope, get func() image.Rectangle, _ func() int) core.Node {
		hit := v.bodyEvents()
		hit.TestID = "toy-ink"
		hit.StyleFunc = func() core.Style {
			r, cell := get(), size.Get()
			return absolute(scene.Rect{X: float64(r.Min.X) * cell, Y: float64(r.Min.Y) * cell, W: float64(r.Dx()) * cell, H: float64(r.Dy()) * cell})
		}
		return hit
	})}
	body := core.View{TestID: "toy-hit-body", StyleFunc: func() core.Style {
		f := v.frame()
		s := absolute(f.HitRects.Body)
		if f.Pose.Held {
			s.Cursor = core.CursorGrabbing
		} else if f.Pose.GrabEnabled {
			s.Cursor = core.CursorGrab
		}
		return s
	}}
	body.PointerEvents = core.PointerEventsBoxNone
	body.OnContextMenu = v.bodyEvents().OnContextMenu
	body.Children = []core.Node{group}
	return body
}
