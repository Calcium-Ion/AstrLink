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
		b := u.control(tab.id, name, false)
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

func (u companionPanel) wardrobeTile(id scene.MenuID, name string, active bool) base.Button {
	p := u.theme
	b := u.control(id, name, !u.state.WardrobeEditable)
	s := &b.Style
	s.Background = p.Muted
	s.FlexBasis, s.FlexGrow = core.Pt(0), 1
	s.BorderWidth = 1.5
	s.BorderColor = core.Transparent
	s.CornerRadius = p.Radii.XL
	if u.state.WardrobeEditable {
		s.Hover = &core.Style{Background: p.Accent}
	} else {
		// Keep the collection legible while the controls are read-only.
		s.Disabled, s.Hover, s.Active = nil, nil, nil
	}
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
	full := tea.FedToday >= scene.DailyFeedingLimit
	switch {
	case tea.Sipping:
		titleText = u.tr("sipping", "drink", u.tr(string(m.LastDrink)))
	case total == 0 && !full:
		titleText = u.tr("empty")
	case total > 0 && !full && m.Favorite == "":
		titleText = u.tr("clue." + string(m.Character))
	}
	key := "fedToday"
	if full {
		key = "dailyLimit"
	}
	today := u.tr(key, "count", strconv.Itoa(tea.FedToday), "goal", strconv.Itoa(scene.DailyFeedingLimit))
	counter := label(today, p.Font.XS, core.FontWeightMedium, p.Secondary)
	counter.Style.FlexShrink = core.Shrink(0)
	title := nativeui.SectionHeader(u.cx, p, titleText, counter)
	body := core.View{Style: core.Style{Gap: 5}, Children: []core.Node{title, u.teaBalance()}}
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

func teaNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (u companionPanel) teaAmount(unit string, n int64) string {
	key := unit + "_other"
	if n == 1 {
		key = unit + "_one"
	}
	return u.tr(key, "count", teaNumber(n))
}

// Round down so a partial balance never looks sufficient for a cup.
func (u companionPanel) teaTokens(n int64) string {
	unit, step := int64(10_000), int64(100)
	if u.locale == prefs.LocaleEn {
		unit, step = 1_000_000, 1_000
	}
	if n < unit {
		return u.teaAmount("tokens", n)
	}
	count := strconv.FormatFloat(float64(n/step*step)/float64(unit), 'f', -1, 64)
	return u.tr("compactTokens", "count", count)
}

func (u companionPanel) teaBalance() core.Node {
	p, balance := u.theme, u.state.Tea.Balance
	turns := u.teaAmount("turns", balance.Turns)
	exact := turns + " · " + u.teaAmount("tokens", balance.Tokens)
	tokens := label(u.teaTokens(balance.Tokens), p.Font.XS, core.FontWeightSemibold, p.AccentForeground)
	tokens.Style.FlexShrink = core.Shrink(1)
	return core.View{
		TestID: "toy-tea-balance", Label: u.tr("balance") + " · " + exact, Tooltip: nativeui.Tooltip(p, exact),
		Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Background: p.Accent, CornerRadius: p.Radii.LG, Padding: core.Symmetric(5, 6)},
		Children: []core.Node{
			label(u.tr("balance"), p.Font.XS, core.FontWeightMedium, p.Secondary),
			label(turns, p.Font.XS, core.FontWeightSemibold, p.AccentForeground),
			label("·", p.Font.XS, core.FontWeightMedium, p.Secondary),
			tokens,
		},
	}
}

func (u companionPanel) teaButton(props nativeui.ActionButtonProps, detail string) base.Button {
	if props.Disabled {
		props.Variant = nativeui.Outline
	}
	b := nativeui.ActionButton(u.cx, u.theme, props)
	b.Label += " · " + detail
	b.NoFocus = true
	b.Style.FlexBasis, b.Style.FlexGrow = core.Pt(0), 1
	b.Style.Padding = core.Symmetric(3, 2)
	b.Style.MinHeight = core.Pt(25)
	if !props.Disabled {
		b.Style.Cursor = core.CursorPointer
		if props.Variant == nativeui.Outline {
			b.Style.Background = u.theme.Popover
			b.Style.Color = u.theme.AccentForeground
			b.Style.Hover.Background = u.theme.Accent
		}
	}
	return b
}

func (u companionPanel) teaChoice(recipe scene.TeaRecipe, idx int) core.Node {
	p, m := u.theme, u.state
	tea, id := m.Tea, recipe.Drink
	count := tea.Cups[idx]
	name := u.tr(string(id))
	cost := u.teaAmount("turns", recipe.Cost)
	if recipe.UsesTokens {
		cost = u.teaTokens(recipe.Cost)
	}
	stock := strconv.Itoa(count)
	if count > 999 {
		stock = "999+"
	}
	card := core.View{Style: core.Style{
		FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.Symmetric(6, 7),
		Gap: 5, Background: p.Muted, CornerRadius: p.Radii.XL,
	}}
	drink := label(name, p.Font.XS, core.FontWeightSemibold, p.Foreground)
	drink.Style.TextAlign, drink.Style.FlexShrink = core.TextAlignLeft, core.Shrink(1)
	title := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{
		drink, label("×"+stock, p.Font.XS, core.FontWeightMedium, p.Secondary),
	}}
	if id == m.Favorite {
		name += " · " + u.tr("favorite")
		card.Style.Background = p.PositiveWash
		title.Children = append(title.Children, core.Icon{SVG: lucide.Heart(), Style: core.Style{FontSize: 12, Color: p.Danger}})
	}
	price := label(cost, p.Font.Micro, core.FontWeightNormal, p.Secondary)
	price.Style.TextAlign = core.TextAlignLeft
	caption := core.View{Style: core.Style{Gap: 2, FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
		title, price,
	}}
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, FlexGrow: 1}, Children: []core.Node{pixelIcon(scene.DrinkIcon(id), 32), caption}}
	redeem := u.teaButton(nativeui.ActionButtonProps{
		TestID: "toy-menu-redeem-" + string(id), Label: u.tr("redeem"), Variant: nativeui.Primary, Disabled: !tea.Redeemable[idx],
		OnPress: func() {
			u.view.dispatch(scene.Input{Gesture: &scene.Gesture{Kind: scene.GestureRedeemTea, Item: id, Stock: count}})
		},
	}, name+" · "+u.tr("price", "cost", cost))
	serve := u.teaButton(nativeui.ActionButtonProps{
		TestID: "toy-menu-" + string(id), Label: u.tr("serve"), Variant: nativeui.Outline, Disabled: count == 0 || tea.Sipping || tea.FedToday >= scene.DailyFeedingLimit,
		OnPress: func() { u.view.send(scene.GestureMenuSelect, core.Point{}, id, false) },
	}, name+" × "+strconv.Itoa(count))
	buttons := core.View{Style: core.Style{Direction: core.Row, Gap: 5}, Children: []core.Node{redeem, serve}}
	card.Children = []core.Node{header, buttons}
	return card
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
		b := u.wardrobeTile(piece.ID, name, active)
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
				if m.WardrobeEditable {
					b.Label = u.tr("try", "item", name, "count", strconv.Itoa(piece.Days))
				}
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
		toggle := u.control(id, u.tr(string(id)), !m.WardrobeEditable)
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
	body := core.View{Style: core.Style{Gap: 12}, Children: []core.Node{title, row, detail, progress}}
	if !m.WardrobeEditable {
		body.Children = append(body.Children, label(u.tr("wardrobePreview"), p.Font.XS, core.FontWeightNormal, p.MutedForeground))
	}
	return body
}
