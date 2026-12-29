package view

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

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

func (u companionPanel) tea() core.Node {
	p, m := u.theme, u.state.Tea
	wish := u.tr("wishTag." + string(m.Wish))
	tone := nativeui.TonePrimary
	if m.Matched {
		wish = u.tr("matched")
		tone = nativeui.TonePositive
	} else if m.Full() {
		wish = u.tr(string(m.Wish))
	}
	count := u.tr("fedToday", "count", strconv.Itoa(m.FedToday), "goal", strconv.Itoa(scene.DailyFeedingLimit))
	tag := nativeui.Badge(p, wish, tone)
	tag.Style.AlignSelf = core.AlignCenter
	tag.Style.FlexShrink = core.Shrink(1)
	spacer := core.View{Style: core.Style{FlexGrow: 1}}
	header := core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, MinHeight: core.Pt(20)}, Children: []core.Node{
		label(u.tr("wish"), p.Font.XS, core.FontWeightSemibold, p.Foreground), tag, spacer, label(count, p.Font.XS, core.FontWeightMedium, p.Secondary),
	}}
	groups := core.View{Style: core.Style{Direction: core.Row, Gap: 4}}
	for _, group := range scene.TeaGroups() {
		b := u.tile(group, u.tr(string(group)), m.Group == group)
		b.Style.MinHeight = core.Pt(25)
		b.Style.Padding = core.Symmetric(3, 1)
		b.Style.Background = core.Transparent
		b.Style.BorderWidth = 0
		if m.Group == group {
			b.Style.Background, b.Style.Color = p.Accent, p.AccentForeground
		}
		groups.Children = append(groups.Children, b)
	}
	body := core.View{TestID: "toy-tea-body", Style: core.Style{Gap: 6}, Children: []core.Node{header, u.teaBalance(), groups}}
	choices := scene.TeaChoices(m.Group)
	for i := range 2 {
		row := core.View{Style: core.Style{Direction: core.Row, Gap: 7}}
		for _, id := range choices[2*i : 2*i+2] {
			row.Children = append(row.Children, u.teaChoice(id))
		}
		body.Children = append(body.Children, row)
	}
	body.Children = append(body.Children, u.teaFeedback(), nativeui.Divider(p), u.rewards())
	return body
}

func (u companionPanel) teaBalance() core.Node {
	p, t := u.theme, u.state.Tea
	turns := u.teaAmount("turns", t.Balance.Turns)
	exact := turns + " · " + u.teaAmount("tokens", t.Balance.Tokens)
	name := u.tr("balance")
	if t.FedToday == 0 {
		name = u.tr("sample")
	}
	row := core.View{TestID: "toy-tea-balance", Label: name + " · " + exact, Tooltip: nativeui.Tooltip(p, exact),
		Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Background: p.Accent, CornerRadius: p.Radii.LG, Padding: core.Symmetric(5, 6)}}
	if t.Full() {
		row.Style.Background = p.PositiveWash
		row.Children = []core.Node{label(u.tr("full"), p.Font.XS, core.FontWeightMedium, p.PositiveForeground)}
		return row
	}
	amount := label(turns+" · "+u.teaTokens(t.Balance.Tokens), p.Font.XS, core.FontWeightSemibold, p.AccentForeground)
	amount.Style.FlexShrink = core.Shrink(1)
	amount.MaxLines = 1
	row.Children = []core.Node{label(name, p.Font.XS, core.FontWeightMedium, p.Secondary), amount}
	return row
}

func (u companionPanel) price(r scene.TeaRecipe) string {
	if r.UsesTokens {
		return u.teaTokens(r.Cost)
	}
	return u.teaAmount("turns", r.Cost)
}

func (u companionPanel) taste(id scene.MenuID) string {
	if id == u.state.Favorite {
		return u.tr("favorite")
	}
	if u.state.Tea.Book.Count(id) == 0 {
		return u.tr("untried")
	}
	if len(scene.Recipe(id).Ingredients) > 0 {
		return u.tr("surprise")
	}
	return u.tr("rating." + string(id))
}

func (u companionPanel) teaChoice(id scene.MenuID) core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	name := u.tr(string(id))
	r := scene.Recipe(id)
	cost := u.price(r)
	missing := t.Book.Missing(id)
	selected := id == t.Target || t.Target == "" && t.ServedToday && id == m.LastDrink
	b := u.tile(id, name, selected)
	b.Style.Height = core.Pt(78)
	b.Style.Gap = 4
	b.Style.Padding = core.Symmetric(5, 6)
	icon := pixelIcon(scene.DrinkIcon(id), 37)
	ink := p.Foreground
	if len(missing) > 0 {
		icon = core.View{Style: core.Style{Opacity: core.Alpha(.55)}, Children: []core.Node{icon}}
		ink = p.Secondary
	}
	title := label(name, p.Font.XS, core.FontWeightSemibold, ink)
	flavor := label(u.tr("flavor."+string(id)), p.Font.Micro, core.FontWeightNormal, p.Secondary)
	title.Style.TextAlign, flavor.Style.TextAlign = core.TextAlignLeft, core.TextAlignLeft
	title.MaxLines, flavor.MaxLines = 1, 1
	caption := core.View{Style: core.Style{Gap: 2, FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{title, flavor}}
	header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, AlignSelf: core.AlignStretch}, Children: []core.Node{icon, caption}}
	if id == m.Favorite {
		heart := core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0)}, Children: []core.Node{careIcon(u.cx, scene.EffectHeart)}}
		header.Children = append(header.Children, heart)
	}
	text := u.tr("feedPrice", "cost", cost)
	color, fill := p.AccentForeground, p.Popover
	glyph := lucide.Coffee()
	switch {
	case len(missing) > 0:
		text = u.tr("recipe", "count", strconv.Itoa(len(r.Ingredients)-len(missing)))
		glyph, color = lucide.LockKeyhole(), p.Secondary
	case t.Sipping:
		if id == m.LastDrink {
			text = u.tr("sippingButton")
		} else {
			text = cost
		}
		b.Disabled = func() bool { return true }
		b.Style.Disabled, b.Style.Hover, b.Style.Active = nil, nil, nil
		b.Style.Cursor = core.CursorDefault
		color = p.Secondary
	case t.Full():
		text = u.taste(id)
		glyph = lucide.BookOpen()
	case !t.CanPay(id):
		text = u.tr("later")
		glyph, color = lucide.Clock(), p.Secondary
		b.Tooltip = nativeui.Tooltip(p, u.tr("shortBalance", "cost", cost))
	default:
		if t.FedToday == 0 {
			text = u.tr("free")
		} else if n := t.Stock(id); n > 0 {
			text = u.tr("stock", "count", strconv.Itoa(n))
		}
		if t.FedToday > 0 {
			glyph = nil
		}
		if selected {
			color, fill = p.PrimaryFillForeground, p.PrimaryFill
		}
		b.OnPress = func(core.PressEvent) {
			u.view.dispatch(scene.Input{Gesture: &scene.Gesture{Kind: scene.GestureServeTea, Item: id, Offer: t.TeaOffer}})
		}
	}
	b.Label = name + " · " + text
	if !t.Full() && t.FedToday > 0 && !t.CanPay(id) {
		b.Label += " · " + cost
	}
	action := label(text, p.Font.Micro, core.FontWeightSemibold, color)
	action.MaxLines = 1
	action.Style.FlexShrink = core.Shrink(1)
	ribbon := core.View{Style: core.Style{Direction: core.Row, Gap: 4, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
		CornerRadius: p.Radii.MD, Background: fill, AlignSelf: core.AlignStretch, MinHeight: core.Pt(22)},
		Children: []core.Node{action}}
	if glyph != nil {
		ribbon.Children = []core.Node{core.Icon{SVG: glyph, Style: core.Style{FontSize: 13, Color: color}}, action}
	}
	b.Children = []core.Node{header, ribbon}
	return b
}

func (u companionPanel) teaFeedback() core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	status := core.View{TestID: "toy-tea-feedback", Role: core.RoleStatus, Style: core.Style{Gap: 3, MinHeight: core.Pt(21), JustifyContent: core.JustifyCenter}}
	row := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 5}}
	if !t.ServedToday {
		text := u.tr("wishLine." + string(t.Wish))
		if t.Full() {
			text = u.tr("browse")
		}
		status.Children = []core.Node{label(text, p.Font.Micro, core.FontWeightMedium, p.Secondary)}
		return status
	}
	text, ink := u.taste(m.LastDrink), p.Secondary
	switch {
	case t.Gain.Stamp && t.Stamps == scene.StampsPerMug:
		text = u.tr("mugReady")
	case t.Matched && m.LastDrink == t.Wish:
		text, ink = u.tr("matched"), p.PositiveForeground
	case !t.Matched && !t.Full():
		text = u.tr(t.Clue(m.LastDrink))
	default:
		text = u.tr(string(m.LastDrink)) + " · " + text
	}
	msg := label(text, p.Font.Micro, core.FontWeightMedium, ink)
	msg.Style.FlexShrink = core.Shrink(1)
	row.Children = []core.Node{pixelIcon(scene.DrinkIcon(m.LastDrink), 18), msg}
	status.Children = []core.Node{row}
	// A long second clue needs the full width, especially when the first
	// cup also earns a stamp, a book entry and affinity.
	gains := core.View{Style: row.Style}
	if t.Gain.Stamp {
		row.Children = append(row.Children, nativeui.Badge(p, u.tr("favorite")+" ♥ +1", nativeui.ToneDanger))
	}
	if t.Gain.Fresh {
		gains.Children = append(gains.Children, nativeui.Badge(p, u.tr("bookGain"), nativeui.TonePrimary))
	}
	if t.Gain.Affinity > 0 {
		gains.Children = append(gains.Children, nativeui.Badge(p, u.tr("bondGain", "count", strconv.Itoa(t.Gain.Affinity)), nativeui.TonePositive))
	}
	if len(gains.Children) > 0 {
		status.Children = append(status.Children, gains)
	}
	return status
}
