package view

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

func menuRect(f scene.Frame, size core.Size) scene.Rect {
	if size.Width <= 0 || size.Height <= 0 {
		return scene.Rect{}
	}
	r := f.HitRects.Menu
	if !present(r) {
		r.X, r.Y = f.Menu.Anchor.X, f.Menu.Anchor.Y
	}
	r.W, r.H = float64(size.Width), float64(size.Height)
	return r
}

func (v *overlayView) menu(cx *core.Scope) core.Node {
	cx.Cleanup(func() { v.menuSize = core.Size{} })
	items := core.NewMemoFunc(cx, func() []scene.MenuItem { return v.frame().Menu.Items }, slices.Equal[[]scene.MenuItem])
	ready := core.NewMemo(cx, func() bool { return present(v.frame().HitRects.Menu) })
	return core.Dynamic(func(*core.Scope) core.Node {
		active := ready.Get()
		return menuContainer(v, items.Get(), active)
	})
}

func menuContainer(v *overlayView, items []scene.MenuItem, active bool) core.Node {
	panel := core.View{TestID: "toy-menu", Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0),
		MinWidth: core.Pt(208), Padding: core.All(4), Background: light.Popover, CornerRadius: light.Radii.LG, BorderWidth: 1, BorderColor: light.Border},
		OnLayout: func(b core.Bounds) {
			if v.frame().Menu.Open && b.Size.Width > 0 && b.Size.Height > 0 {
				v.measure(false, b)
			}
		}}
	for _, item := range items {
		if item.SeparatorBefore {
			divider := nativeui.Divider(light)
			divider.Style.Margin = core.Edges{Top: 4, Bottom: 4}
			panel.Children = append(panel.Children, divider)
		}
		row := core.View{TestID: "toy-menu-" + string(item.ID), Label: item.Label, Role: core.RoleMenuItem, NoFocus: true,
			Disabled: func() bool { return item.Disabled },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: light.Radii.SM, Gap: 6,
				Padding: core.Edges{Left: 8, Right: 10, Top: 6, Bottom: 6}, MinHeight: core.Pt(30),
				Hover: &core.Style{Background: light.Accent}, Disabled: &core.Style{Opacity: core.Alpha(.5)}},
			OnPress: func(e core.PressEvent) {
				if !item.Disabled {
					v.send(scene.GestureMenuSelect, e.PagePosition, item.ID, false)
				}
			},
		}
		check := core.View{Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}
		if item.ID == scene.MenuQuiet {
			row.Role = core.RoleMenuItemCheckbox
			row.Checked = func() bool { return item.Checked }
			if item.Checked {
				check.Children = []core.Node{core.Icon{SVG: lucide.Check(), Style: core.Style{FontSize: 14, Color: light.Foreground}}}
			}
		}
		row.Children = []core.Node{check, label(item.Label, light.Font.SM, core.FontWeightNormal, light.Foreground)}
		panel.Children = append(panel.Children, row)
	}
	// Measure at intrinsic size even before the engine publishes a hit rect.
	// The real menu clips all descendants to that exact input region.
	if !active {
		panel.PointerEvents = core.PointerEventsNone
		panel.Style.Opacity = core.Alpha(0)
		return panel
	}
	return core.View{TestID: "toy-hit-menu", Role: core.RoleMenu,
		StyleFunc: func() core.Style {
			s := absolute(v.frame().HitRects.Menu)
			s.Overflow = core.Hidden
			s.Background = light.Popover
			s.CornerRadius = light.Radii.LG
			s.Shadows = shadow()
			return s
		},
		OnContextMenu: func(e core.ContextMenuEvent) { v.dismiss(e.PagePosition) },
		OnMouseMove:   func(e core.MouseEvent) { v.send(scene.GestureMove, e.PagePosition, "", false) },
		Children:      []core.Node{panel}}
}
