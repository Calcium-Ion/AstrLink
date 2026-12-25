// Package view renders immutable desktop pet frames in a transparent NSGo panel.
package view

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

var light = nativeui.Theme(false)

type overlayView struct {
	frame                func() scene.Frame
	dispatch             func(scene.Input)
	bubbleSize, menuSize core.Size
}

// Mount keeps the body and the drawing surface mounted across animation ticks.
// The host owns pointer mode changes and global samples outside the hit views.
func Mount(cx *core.Scope, frame func() scene.Frame, dispatch func(scene.Input)) core.Node {
	visible := core.NewMemoFunc(cx, frame, func(a, b scene.Frame) bool { return a.RenderKey == b.RenderKey })
	v := &overlayView{frame: visible.Get, dispatch: dispatch}
	return core.View{TestID: "toy-root", PointerEvents: core.PointerEventsBoxNone,
		Style: core.Style{FlexGrow: 1, Background: core.Transparent},
		Children: []core.Node{
			canvas(cx, v.frame), v.bubble(cx), v.hoverCard(cx), v.body(),
			core.Show{When: func() bool {
				f := v.frame()
				return f.Speech.Visible && f.Speech.Clickable && present(f.HitRects.Bubble)
			}, Then: v.bubbleHit},
			core.Show{When: func() bool { return v.frame().Menu.Open }, Then: v.menu},
			core.Show{When: func() bool { return v.frame().HoldActive }, Then: v.capture},
		}}
}

func present(r scene.Rect) bool { return r.W > 0 && r.H > 0 }
func pt(x float64) core.Length  { return core.Pt(core.Points(x)) }
func absolute(r scene.Rect) core.Style {
	return core.Style{Position: core.Absolute, Left: pt(r.X), Top: pt(r.Y), Width: pt(r.W), Height: pt(r.H)}
}

func (v *overlayView) send(kind scene.GestureKind, p core.Point, id scene.MenuID, hovered bool) {
	v.dispatch(scene.Input{Gesture: &scene.Gesture{Kind: kind, Position: scene.Point{X: float64(p.X), Y: float64(p.Y)}, Item: id, Hovered: hovered}})
}

func (v *overlayView) dismiss(p core.Point) {
	if v.frame().Menu.Open {
		v.send(scene.GestureMenuDismiss, p, "", false)
	}
}

func (v *overlayView) body() core.View {
	return core.View{TestID: "toy-hit-body",
		StyleFunc: func() core.Style {
			f := v.frame()
			s := absolute(f.HitRects.Body)
			if f.Pose.Held {
				s.Cursor = core.CursorGrabbing
			} else if f.Pose.GrabEnabled {
				s.Cursor = core.CursorGrab
			}
			return s
		},
		OnMouseDown: func(e core.MouseButtonEvent) {
			if e.Button != core.MouseButtonLeft {
				return
			}
			v.dismiss(e.PagePosition)
			kind := scene.GestureDown
			switch e.Clicks {
			case 0:
				kind = scene.GestureCancel
			case 2:
				kind = scene.GestureDoubleClick
			}
			v.send(kind, e.PagePosition, "", false)
		},
		// MouseDown/Up alone do not count for WindowPointerPainted.
		OnMouseMove:   v.mouseMove,
		OnMouseUp:     v.mouseUp,
		OnContextMenu: func(e core.ContextMenuEvent) { v.send(scene.GestureContextMenu, e.PagePosition, "", false) },
	}
}

// WindowPointerAuto admits events across the panel, but NSGo only
// delivers moves over a listening view. Keep this above all hit targets.
func (v *overlayView) capture(*core.Scope) core.Node {
	return core.View{TestID: "toy-capture", NoFocus: true,
		Style: core.Style{Position: core.Absolute, Left: pt(0), Top: pt(0), Width: core.Pct(100), Height: core.Pct(100),
			Background: core.Transparent, Cursor: core.CursorGrabbing},
		OnMouseMove: v.mouseMove, OnMouseUp: v.mouseUp}
}

func (v *overlayView) mouseMove(e core.MouseEvent) {
	if e.PressedButton == core.MouseButtonNone || e.PressedButton == core.MouseButtonLeft {
		v.send(scene.GestureMove, e.PagePosition, "", false)
	}
}

func (v *overlayView) mouseUp(e core.MouseButtonEvent) {
	if e.Button != core.MouseButtonLeft {
		return
	}
	kind := scene.GestureUp
	if e.Clicks == 0 {
		kind = scene.GestureCancel
	}
	v.send(kind, e.PagePosition, "", false)
}

func (v *overlayView) bubbleHit(*core.Scope) core.Node {
	return core.View{TestID: "toy-hit-bubble", NoFocus: true, Role: core.RoleLink,
		StyleFunc:    func() core.Style { s := absolute(v.frame().HitRects.Bubble); s.Cursor = core.CursorPointer; return s },
		OnMouseDown:  func(e core.MouseButtonEvent) { v.dismiss(e.PagePosition) },
		OnMouseEnter: func(e core.MouseEvent) { v.send(scene.GestureHover, e.PagePosition, "", true) },
		OnMouseLeave: func(e core.MouseEvent) { v.send(scene.GestureHover, e.PagePosition, "", false) },
		OnPress:      func(e core.PressEvent) { v.send(scene.GestureBubbleClick, e.PagePosition, "", false) },
	}
}

// Report both measurements together so one layer's layout never resets the
// other. A reopened menu needs a fresh hit rect even at the same size.
func (v *overlayView) measure(bubble bool, b core.Bounds) {
	f := v.frame()
	size := &v.menuSize
	if bubble {
		size = &v.bubbleSize
	}
	if *size == b.Size && (bubble || present(f.HitRects.Menu)) {
		return
	}
	*size = b.Size
	l := scene.Layout{RenderKey: f.RenderKey}
	if f.Speech.Visible {
		l.Bubble = bubbleRect(f, v.bubbleSize)
	}
	if f.Menu.Open {
		l.Menu = menuRect(f, v.menuSize)
	}
	v.dispatch(scene.Input{Layout: &l})
}
