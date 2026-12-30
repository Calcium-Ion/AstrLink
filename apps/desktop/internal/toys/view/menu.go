package view

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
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

const companionWidth = 382

// The balance row subscribes to the exact amounts. A completed reply only
// needs to rebuild the cards and reward hints if it changes what can be bought.
func sameMenuContent(a, b scene.CompanionMenu) bool {
	if a.Page == scene.MenuTea && a.Tea.Balance != b.Tea.Balance {
		for _, r := range scene.TeaRecipes() {
			if a.Tea.CanBuy(r.Drink) != b.Tea.CanBuy(r.Drink) {
				return false
			}
		}
		a.Tea.Balance = b.Tea.Balance
	}
	return a == b
}

func (v *overlayView) menu(cx *core.Scope) core.Node {
	cx.Cleanup(func() { v.menuSize = core.Size{} })
	items := core.NewMemoFunc(cx, func() []scene.MenuItem { return v.frame().Menu.Items }, slices.Equal[[]scene.MenuItem])
	state := core.NewMemo(cx, func() scene.CompanionMenu { return v.frame().Menu.Companion })
	content := core.NewMemoFunc(cx, state.Get, sameMenuContent)
	locale := core.NewMemo(cx, func() prefs.Locale { return v.frame().Locale })
	width := core.NewMemo(cx, func() float64 { return min(companionWidth, v.frame().Geometry.W-12) })
	var cache scene.SpriteCache
	ready := core.NewMemo(cx, func() bool { return present(v.frame().HitRects.Menu) })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		ui := companionPanel{v, cx, nativeui.Theme(cx.Env().Dark()), locale.Get(), content.Get(), &cache, width.Get()}
		return ui.menuContainer(items.Get(), ready.Get())
	})
}

func (ui companionPanel) menuContainer(items []scene.MenuItem, active bool) core.Node {
	v, p := ui.view, ui.theme
	// Keep the tabs still near the bottom edge when switching to the taller
	// tea page. A second click must not land on a drink that costs a cup.
	panel := core.View{TestID: "toy-menu", Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0),
		Width: pt(ui.width), MinHeight: core.Pt(332), Padding: core.All(12), Gap: 9, Background: p.Popover, CornerRadius: 2 * p.Radii.XL, BorderWidth: 1, BorderColor: p.Border},
		OnLayout: func(b core.Bounds) {
			if v.frame().Menu.Open && b.Size.Width > 0 && b.Size.Height > 0 {
				v.measure(false, b)
			}
		}}
	if ui.state.Page != scene.MenuPlay {
		panel.Style.MinHeight = core.Pt(scene.CompanionHeight)
	}
	panel.Children = []core.Node{ui.header(), ui.tabs()}
	switch ui.state.Page {
	case scene.MenuTea:
		panel.Children = append(panel.Children, ui.tea())
	case scene.MenuBook:
		panel.Children = append(panel.Children, ui.book())
	case scene.MenuWardrobe:
		panel.Children = append(panel.Children, ui.wardrobe())
	default:
		panel.Children = append(panel.Children, v.playMenu(items, p))
	}
	// Measure at intrinsic size even before the engine publishes a hit rect.
	// The real menu clips all descendants to that exact input region.
	if !active {
		panel.PointerEvents = core.PointerEventsNone
		panel.Style.Opacity = core.Alpha(0)
		return panel
	}
	bounds := core.NewMemo(ui.cx, func() scene.Rect { return v.frame().HitRects.Menu })
	return core.View{TestID: "toy-hit-menu", Role: core.RoleMenu,
		StyleFunc: func() core.Style {
			s := absolute(bounds.Get())
			s.Overflow = core.Hidden
			s.Background = p.Popover
			s.CornerRadius = panel.Style.CornerRadius
			s.Shadows = shadow()
			return s
		},
		OnContextMenu: func(e core.ContextMenuEvent) { v.dismiss(e.PagePosition) },
		OnMouseMove:   func(e core.MouseEvent) { v.send(scene.GestureMove, e.PagePosition, "", false) },
		Children:      []core.Node{panel}}
}

func (v *overlayView) playMenu(items []scene.MenuItem, p nativeui.Palette) core.Node {
	panel := core.View{}
	for _, item := range items {
		if item.SeparatorBefore {
			divider := nativeui.Divider(p)
			divider.Style.Margin = core.Edges{Top: 4, Bottom: 4}
			panel.Children = append(panel.Children, divider)
		}
		row := core.View{TestID: "toy-menu-" + string(item.ID), Label: item.Label, Role: core.RoleMenuItem, NoFocus: true,
			Disabled: func() bool { return item.Disabled },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: p.Radii.SM, Gap: 6,
				Padding: core.Edges{Left: 8, Right: 10, Top: 6, Bottom: 6}, MinHeight: core.Pt(36),
				Hover: &core.Style{Background: p.Accent}, Disabled: &core.Style{Opacity: core.Alpha(.5)}},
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
				check.Children = []core.Node{core.Icon{SVG: lucide.Check(), Style: core.Style{FontSize: 14, Color: p.Foreground}}}
			}
		}
		row.Children = []core.Node{check, label(item.Label, p.Font.SM, core.FontWeightNormal, p.Foreground)}
		panel.Children = append(panel.Children, row)
	}
	return panel
}
