package view

import (
	"image"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

type companionPanel struct {
	view   *overlayView
	cx     *core.Scope
	theme  nativeui.Palette
	locale prefs.Locale
	state  scene.CompanionMenu
	cache  *scene.SpriteCache
	width  float64
}

func (u companionPanel) tr(key string, vars ...string) string {
	return prefs.T(u.locale, "desktopToys.pet.care."+key, vars...)
}

func (u companionPanel) control(id scene.MenuID, name string, disabled bool) base.Button {
	b := nativeui.ActionButton(u.cx, u.theme, nativeui.ActionButtonProps{TestID: "toy-menu-" + string(id), Label: name, Variant: nativeui.Ghost, Disabled: disabled,
		OnPress: func() { u.view.send(scene.GestureMenuSelect, core.Point{}, id, false) }})
	b.NoFocus = true
	if !disabled {
		b.Style.Cursor = core.CursorPointer
	}
	return b
}

func (u companionPanel) portrait(stage int, size core.Points) core.Node {
	img := u.cache.Get(scene.Pose{KitID: u.state.Character, Clip: "idle", LegLift: -1, GearStage: stage})
	return core.Canvas{Sampling: core.ImageSamplingNearest, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)},
		Draw: func(d *core.Drawing, s core.Size) {
			if img == nil {
				return
			}
			px := float32(s.Width) / 62
			d.SetImageSmoothing(false).DrawImageIn(core.ImageSource{Pixels: img, Frozen: true}, -11*px, -15*px, 84*px, 124*px)
		}}
}

func pixelIcon(img *image.RGBA, size core.Points) core.Node {
	return core.Canvas{Sampling: core.ImageSamplingNearest, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)},
		Draw: func(d *core.Drawing, s core.Size) {
			if img == nil {
				return
			}
			w, h := float32(img.Rect.Dx()), float32(img.Rect.Dy())
			scale := float32(s.Width) / max(w, h)
			d.SetImageSmoothing(false).DrawImageIn(core.ImageSource{Pixels: img, Frozen: true}, (float32(s.Width)-w*scale)/2, (float32(s.Height)-h*scale)/2, w*scale, h*scale)
		}}
}

func (u companionPanel) header() core.Node {
	p, m := u.theme, u.state
	name := prefs.T(u.locale, "desktopToys.character."+string(m.Character))
	stage := scene.Piece(m.Wearing).Stage
	if m.Trial != "" {
		stage = scene.Piece(m.Trial).Stage
	}
	portrait := core.View{Style: core.Style{CornerRadius: 20, Overflow: core.Hidden, Background: p.Accent}, Children: []core.Node{u.portrait(stage, 40)}}
	title := label(name, p.Font.LG, core.FontWeightSemibold, p.Foreground)
	level := label(u.tr("bond", "level", u.tr("bond"+strconv.Itoa(m.Level)), "count", strconv.Itoa(m.Affinity)), p.Font.XS, core.FontWeightMedium, p.Secondary)
	detail := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), AlignItems: core.AlignStart, Gap: 1}, Children: []core.Node{title, level}}
	key := "days_other"
	if m.Days == 1 {
		key = "days_one"
	}
	count := label(u.tr(key, "count", strconv.Itoa(m.Days)), p.Font.SM, core.FontWeightMedium, p.DangerForeground)
	badge := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, Background: p.DangerWash, CornerRadius: 14, Padding: core.Symmetric(5, 9)},
		Children: []core.Node{core.Icon{SVG: lucide.Heart(), Style: core.Style{Color: p.Danger, FontSize: 15}}, count}}
	close := nativeui.IconButton(u.cx, p, nativeui.IconButtonProps{TestID: "toy-menu-close", Label: u.tr("close"), Icon: lucide.X, OnPress: func() { u.view.dismiss(core.Point{}) }})
	close.NoFocus = true
	close.Tooltip = nil
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9}, Children: []core.Node{portrait, detail, badge, close}}
}

func (u companionPanel) tabs() core.Node {
	p := u.theme
	row := core.View{Style: core.Style{Direction: core.Row, Gap: 3, Padding: core.All(3), Background: p.Muted, CornerRadius: p.Radii.LG}}
	for _, tab := range []struct {
		id   scene.MenuID
		icon *core.SVG
	}{
		{scene.MenuPlay, lucide.HandHeart()}, {scene.MenuTea, lucide.Coffee()}, {scene.MenuBook, lucide.BookOpen()}, {scene.MenuWardrobe, lucide.Crown()},
	} {
		name := u.tr(string(tab.id))
		b := u.control(tab.id, name, false)
		active := u.state.Page == tab.id || u.state.Page == scene.MenuHide && tab.id == scene.MenuPlay
		b.Selected = func() bool { return active }
		s := &b.Style
		s.FlexBasis, s.FlexGrow = core.Pt(0), 1
		s.Padding = core.Symmetric(5, 1)
		s.Gap = 4
		if active {
			s.Background = p.Popover
			s.Color = p.AccentForeground
			if u.cx.Env().Dark() {
				s.Background, s.Color = p.PrimaryFill, p.PrimaryFillForeground
			}
			s.Hover = nil
			s.Shadows = []core.BoxShadow{{Offset: core.Point{Y: 1}, Blur: 3, Color: core.RGB(0).Faded(.12)}}
		}
		b.Children = []core.Node{core.Icon{SVG: tab.icon, Style: core.Style{FontSize: 16, Color: s.Color}}, label(name, p.Font.SM, core.FontWeightMedium, s.Color)}
		if (tab.id == scene.MenuWardrobe && u.state.Tea.Gain.NewGear != 0 || tab.id == scene.MenuBook && u.state.Tea.Gain.NewMix != 0) && !active {
			b.Children = append(b.Children, core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(2), Right: core.Pt(2), Width: core.Pt(5), Height: core.Pt(5), CornerRadius: 3, Background: p.Danger}})
		}
		row.Children = append(row.Children, b)
	}
	return row
}

// The tea menu, book and headwear grid share the same button geometry.
func (u companionPanel) tile(id scene.MenuID, name string, selected bool) base.Button {
	p := u.theme
	b := u.control(id, name, false)
	s := &b.Style
	s.FlexBasis, s.FlexGrow, s.MinWidth = core.Pt(0), 1, core.Pt(0)
	s.Direction, s.Gap, s.Padding = core.Column, 2, core.Symmetric(3, 1)
	s.Background, s.BorderColor, s.BorderWidth = p.Muted, core.Transparent, 1
	s.CornerRadius = p.Radii.LG
	s.Hover = &core.Style{Background: p.Accent}
	if selected {
		s.Background, s.BorderColor = p.Accent, p.Ring
		b.Selected = func() bool { return true }
	}
	return b
}

func (u companionPanel) galleryTile(id scene.MenuID, icon *image.RGBA, active, locked, dim bool) base.Button {
	p := u.theme
	name := u.tr(string(id))
	b := u.tile(id, name, active)
	b.Style.Height = core.Pt(57)
	ink := p.Foreground
	pic := pixelIcon(icon, 31)
	if dim && !active {
		ink = p.MutedForeground
		pic = core.View{Style: core.Style{Opacity: core.Alpha(.60)}, Children: []core.Node{pic}}
	}
	text := label(name, p.Font.Micro, core.FontWeightMedium, ink)
	text.MaxLines = 1
	b.Children = []core.Node{pic, text}
	if locked || active {
		glyph, col := lucide.Check(), p.Primary
		if locked {
			glyph, col = lucide.LockKeyhole(), p.Secondary
		}
		b.Children = append(b.Children, core.Icon{SVG: glyph, Style: core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(4), FontSize: 11, Color: col}})
	}
	return b
}

func (u companionPanel) detail(icon *image.RGBA, title, note string, action scene.MenuID, caption string) core.Node {
	p := u.theme
	head := label(title, p.Font.XS, core.FontWeightSemibold, p.Foreground)
	sub := label(note, p.Font.Micro, core.FontWeightNormal, p.Secondary)
	head.Style.TextAlign, sub.Style.TextAlign = core.TextAlignLeft, core.TextAlignLeft
	text := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{head, sub}}
	row := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Background: p.Accent, CornerRadius: p.Radii.LG, Padding: core.Symmetric(6, 8), Gap: 7, MinHeight: core.Pt(50)}}
	if icon != nil {
		row.Children = append(row.Children, pixelIcon(icon, 32))
	}
	row.Children = append(row.Children, text)
	if action != "" {
		b := u.control(action, caption, false)
		b.Style.Background, b.Style.Color = p.Popover, p.AccentForeground
		b.Style.Padding = core.Symmetric(4, 7)
		row.Children = append(row.Children, b)
	}
	return row
}
