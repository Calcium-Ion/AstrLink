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
}

func (u companionPanel) tr(key string, vars ...string) string {
	return prefs.T(u.locale, "desktopToys.pet.care."+key, vars...)
}

func (u companionPanel) control(id scene.MenuID, name string) base.Button {
	b := nativeui.ActionButton(u.cx, u.theme, nativeui.ActionButtonProps{TestID: "toy-menu-" + string(id), Label: name, Variant: nativeui.Ghost,
		OnPress: func() { u.view.send(scene.GestureMenuSelect, core.Point{}, id, false) }})
	b.NoFocus = true
	b.Style.Cursor = core.CursorPointer
	return b
}

func (u companionPanel) portrait(stage int, size core.Points) core.Node {
	img := u.cache.Get(scene.Pose{KitID: u.state.Character, Clip: "idle", LegLift: -1, GearStage: stage})
	return core.Canvas{Sampling: core.ImageSamplingNearest, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)},
		Draw: func(d *core.Drawing, s core.Size) {
			if img == nil {
				return
			}
			px := float32(s.Width) / 54
			d.SetImageSmoothing(false).DrawImageIn(core.ImageSource{Pixels: img, Frozen: true}, -15*px, -24*px, 84*px, 124*px)
		}}
}

func pixelIcon(img *image.RGBA, size core.Points) core.Node {
	return core.Canvas{Sampling: core.ImageSamplingNearest, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)},
		Draw: func(d *core.Drawing, s core.Size) {
			d.SetImageSmoothing(false).DrawImageIn(core.ImageSource{Pixels: img, Frozen: true}, 0, 0, float32(s.Width), float32(s.Height))
		}}
}

func (u companionPanel) header() core.Node {
	p, m := u.theme, u.state
	name := prefs.T(u.locale, "desktopToys.character."+string(m.Character))
	stage := 0
	for _, piece := range scene.Headpieces() {
		if m.Wearing == piece.ID {
			stage = piece.Stage
		}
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
		{scene.MenuPlay, lucide.HandHeart()}, {scene.MenuTea, lucide.Coffee()}, {scene.MenuWardrobe, lucide.Shirt()},
	} {
		name := u.tr(string(tab.id))
		b := u.control(tab.id, name)
		active := u.state.Page == tab.id
		b.Selected = func() bool { return active }
		s := &b.Style
		s.FlexBasis, s.FlexGrow = core.Pt(0), 1
		s.Padding = core.Symmetric(6, 2)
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
		row.Children = append(row.Children, b)
	}
	return row
}

func (u companionPanel) tile(id scene.MenuID, name string, active bool) base.Button {
	p := u.theme
	b := u.control(id, name)
	s := &b.Style
	s.Background = p.Muted
	s.FlexBasis, s.FlexGrow = core.Pt(0), 1
	s.BorderWidth = 1.5
	s.BorderColor = core.Transparent
	s.CornerRadius = p.Radii.XL
	s.Hover = &core.Style{Background: p.Accent}
	if active {
		s.Background, s.BorderColor = p.Accent, p.Ring
		b.Selected = func() bool { return true }
	}
	return b
}

func (u companionPanel) tea() core.Node {
	p, m := u.theme, u.state
	tea := m.Tea
	total := 0
	for _, count := range tea.Cups {
		total += count
	}
	titleText := u.tr("shelf", "count", strconv.Itoa(total))
	full := tea.EarnedToday >= scene.DailyTeaLimit
	switch {
	case tea.Sipping:
		titleText = u.tr("sipping", "drink", u.tr(string(m.LastDrink)))
	case total == 0 && !full:
		titleText = u.tr("empty")
	case total > 0 && m.Favorite == "":
		titleText = u.tr("clue." + string(m.Character))
	}
	key := "earnedToday"
	if full {
		key = "dailyLimit"
	}
	today := u.tr(key, "count", strconv.Itoa(tea.EarnedToday), "goal", strconv.Itoa(scene.DailyTeaLimit))
	counter := label(today, p.Font.XS, core.FontWeightMedium, p.Secondary)
	counter.Style.FlexShrink = core.Shrink(0)
	title := nativeui.SectionHeader(u.cx, p, titleText, counter)
	body := core.View{Style: core.Style{Gap: 5}, Children: []core.Node{title}}
	choices := scene.TeaRecipes()
	for i := range 2 {
		row := core.View{Style: core.Style{Direction: core.Row, Gap: 10}}
		for j := range 2 {
			idx := i*2 + j
			row.Children = append(row.Children, u.teaChoice(choices[idx], idx))
		}
		body.Children = append(body.Children, row)
	}
	body.Children = append(body.Children, nativeui.Divider(p), u.stamps(),
		label(u.tr("moreFeatures"), p.Font.Micro, core.FontWeightNormal, p.MutedForeground))
	return body
}

// Keep exact remainders visible, even one token below the next cup.
func teaNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Use the same scale on both sides. Round down so a partial cup never
// appears full. The accessible label keeps the exact token counts.
func (u companionPanel) teaTokens(n, goal int64) string {
	unit, step := int64(10_000), int64(100)
	if u.locale == prefs.LocaleEn {
		unit, step = 1_000_000, 1_000
	}
	count := strconv.FormatFloat(float64(n/step*step)/float64(unit), 'f', -1, 64)
	if n > 0 && n < step {
		count = "<" + strconv.FormatFloat(float64(step)/float64(unit), 'f', -1, 64)
	}
	return u.tr("progress.compactTokens", "count", count, "goal", strconv.FormatInt(goal/unit, 10))
}

func (u companionPanel) teaChoice(recipe scene.TeaRecipe, idx int) core.Node {
	p, m := u.theme, u.state
	count := m.Tea.Cups[idx]
	id := recipe.Drink
	name := u.tr(string(id))
	active := m.Tea.Sipping && id == m.LastDrink
	b := u.tile(id, name, active)
	b.Style.MinHeight = core.Pt(66)
	b.Style.Padding = core.Symmetric(4, 6)
	b.Style.Direction = core.Column
	b.Style.Gap = 2
	b.Style.AlignItems = core.AlignStart
	b.Label += " × " + strconv.Itoa(count)
	if count == 0 || m.Tea.Sipping {
		b.Disabled = func() bool { return true }
		b.Style.Hover, b.Style.Active = nil, nil
		b.Style.Cursor = 0
		b.Style.Disabled = nil
	}
	amount := strconv.Itoa(count)
	if count > 999 {
		amount = "999+"
	}
	detail := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{
		label("× "+amount, p.Font.XS, core.FontWeightSemibold, p.Secondary),
	}}
	if id == m.Favorite {
		b.Label += " · " + u.tr("favorite")
		if active || count > 0 {
			b.Style.Background, b.Style.BorderColor = p.PositiveWash, p.Positive
		}
		detail.Children = append(detail.Children, core.Icon{SVG: lucide.Heart(), Style: core.Style{FontSize: 12, Color: p.Danger}},
			label(u.tr("favorite"), p.Font.Micro, core.FontWeightMedium, p.PositiveForeground))
	}
	source := u.tr("progress."+recipe.Metric, "count", teaNumber(m.Tea.Progress[idx]), "goal", teaNumber(recipe.Goal))
	b.Label += " · " + source
	if recipe.Metric == "tokens" {
		source = u.teaTokens(m.Tea.Progress[idx], recipe.Goal)
	}
	title := label(name, p.Font.SM, core.FontWeightMedium, p.Foreground)
	icon := pixelIcon(scene.DrinkIcon(id), 36)
	if count == 0 && !active {
		icon = core.View{Style: core.Style{Opacity: core.Alpha(.5)}, Children: []core.Node{icon}}
		title.Style.Color = p.MutedForeground
	}
	caption := core.View{Style: core.Style{AlignItems: core.AlignStart, Gap: 2, FlexShrink: core.Shrink(1)}, Children: []core.Node{
		title, detail,
	}}
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{icon, caption}}
	progress := label(source, p.Font.Micro, core.FontWeightNormal, p.Secondary)
	progress.Style.TextAlign = core.TextAlignLeft
	b.Children = []core.Node{header, progress}
	return b
}

func (u companionPanel) stamps() core.Node {
	p, m := u.theme, u.state
	mug := u.tr("mug." + string(m.Character))
	text := u.tr("collect", "count", strconv.Itoa(scene.StampsPerMug), "mug", mug)
	if m.Tea.Stamps >= scene.StampsPerMug {
		text = u.tr("earned", "mug", mug)
	} else if m.Tea.Stamps > 0 {
		text = u.tr("remaining", "count", strconv.Itoa(scene.StampsPerMug-m.Tea.Stamps), "drink", u.tr(string(m.Favorite)), "mug", mug)
	}
	icons := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.Shrink(0)}}
	for i := range scene.StampsPerMug {
		var mark core.Node = core.Icon{SVG: lucide.Heart(), Style: core.Style{Color: p.MutedForeground, FontSize: 16}}
		if i < m.Tea.Stamps {
			mark = careIcon(u.cx, scene.EffectHeart)
		}
		icons.Children = append(icons.Children, mark)
	}
	caption := label(text, p.Font.XS, core.FontWeightMedium, p.Secondary)
	caption.Style.FlexShrink = core.Shrink(1)
	caption.Style.FlexGrow = 1
	caption.Style.TextAlign = core.TextAlignLeft
	return core.View{TestID: "toy-tea-stamps", Label: u.tr("stamps", "count", strconv.Itoa(m.Tea.Stamps), "goal", strconv.Itoa(scene.StampsPerMug)), Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
		Children: []core.Node{pixelIcon(scene.MugIcon(m.Character), 22), caption, icons}}
}

func (u companionPanel) wardrobe() core.Node {
	p, m := u.theme, u.state
	parts := scene.Headpieces()
	row := core.View{Style: core.Style{Direction: core.Row, Gap: 6}}
	collected := 0
	hint := u.tr("all")
	goal := parts[len(parts)-1].Days
	for _, piece := range parts {
		name := u.tr(string(piece.ID))
		locked := piece.Days > m.Days
		if !locked {
			collected++
		}
		try := m.Trial == piece.ID
		active := try || m.Trial == "" && piece.ID == m.Wearing
		b := u.tile(piece.ID, name, active)
		b.Style.Direction = core.Column
		b.Style.Padding = core.Symmetric(7, 1)
		b.Style.Gap = 4
		b.Style.MinHeight = core.Pt(104)
		portrait, ink := u.portrait(piece.Stage, 54), p.Foreground
		if locked && !try {
			portrait = core.View{Style: core.Style{Opacity: core.Alpha(.55)}, Children: []core.Node{portrait}}
			ink = p.MutedForeground
		}
		b.Children = []core.Node{portrait, label(name, p.Font.XS, core.FontWeightMedium, ink)}
		if locked || active {
			icon, col := lucide.Check(), p.Primary
			if locked {
				icon, col = lucide.Lock(), p.Secondary
				b.Label = u.tr("try", "item", name, "count", strconv.Itoa(piece.Days))
				if try {
					hint = b.Label
					goal = piece.Days
				}
			}
			b.Children = append(b.Children, core.Icon{SVG: icon, Style: core.Style{Position: core.Absolute, Top: core.Pt(3), Right: core.Pt(3), FontSize: 13, Color: col}})
		}
		row.Children = append(row.Children, b)
	}
	if collected < len(parts) && m.Trial == "" {
		next := parts[collected]
		goal = next.Days
		key := "next"
		if goal-m.Days == 1 {
			key = "nextOne"
		}
		hint = u.tr(key, "count", strconv.Itoa(goal-m.Days), "item", u.tr(string(next.ID)))
	}
	options := core.View{Style: core.Style{Direction: core.Row, Gap: 3}}
	for _, id := range []scene.MenuID{scene.MenuPlain, scene.MenuAuto} {
		toggle := u.control(id, u.tr(string(id)))
		if id == scene.MenuAuto && m.Auto || id == scene.MenuPlain && !m.Auto && m.Wearing == "" {
			toggle.Style.Background = p.Accent
			toggle.Selected = func() bool { return true }
		}
		options.Children = append(options.Children, toggle)
	}
	title := nativeui.SectionHeader(u.cx, p, u.tr("collection", "count", strconv.Itoa(collected)), options)
	progress := core.View{Style: core.Style{Direction: core.Row, Gap: 3}}
	for i := range goal {
		col := p.Border
		if i < m.Days {
			col = p.Ring
		}
		progress.Children = append(progress.Children, core.View{Style: core.Style{Background: col, Height: core.Pt(5), FlexGrow: 1, CornerRadius: 3}})
	}
	detail := nativeui.SectionHeader(u.cx, p, hint, label(strconv.Itoa(min(m.Days, goal))+" / "+strconv.Itoa(goal), p.Font.XS, core.FontWeightMedium, p.Secondary))
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{title, row, detail, progress}}
}
