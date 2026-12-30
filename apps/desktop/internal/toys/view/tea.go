package view

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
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
	balance := core.NewMemo(u.cx, func() scene.TeaBalance { return u.view.frame().Menu.Companion.Tea.Balance })
	row := core.Dynamic(func(*core.Scope) core.Node { return u.teaBalance(balance.Get()) })
	body := core.View{TestID: "toy-tea-body", Style: core.Style{Gap: 6}, Children: []core.Node{header, row, groups}}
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

func (u companionPanel) teaBalance(balance scene.TeaBalance) core.Node {
	p := u.theme
	turns := u.teaAmount("turns", balance.Turns)
	exact := turns + " · " + u.teaAmount("tokens", balance.Tokens)
	name := u.tr("balance")
	if u.state.Tea.FedToday == 0 {
		name = u.tr("sample")
	}
	row := core.View{TestID: "toy-tea-balance", Label: name + " · " + exact, Tooltip: nativeui.Tooltip(p, exact),
		Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Background: p.Accent, CornerRadius: p.Radii.LG, Padding: core.Symmetric(5, 6)}}
	amount := label(turns+" · "+u.teaTokens(balance.Tokens), p.Font.XS, core.FontWeightSemibold, p.AccentForeground)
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

func (u companionPanel) teaAction(id scene.MenuID, kind scene.GestureKind, text, detail string, enabled bool) base.Button {
	p, t := u.theme, u.state.Tea
	prefix, icon := "buy-", lucide.ShoppingBag
	fill, ink, hover := p.Accent, p.AccentForeground, p.Ring.Faded(.20)
	switch kind {
	case scene.GestureServeTea:
		prefix, icon = "feed-", lucide.Heart
		fill, ink, hover = p.DangerWash, p.DangerForeground, p.Danger.Faded(.16)
	case scene.GestureInspectTea:
		prefix, icon = "recipe-", lucide.BookOpen
	}
	// Keep the two actions on one line even with the longer first-cup label.
	if u.width < companionWidth || u.cx.Env().FontScale() > 1 {
		icon = nil
	}
	b := nativeui.ActionButton(u.cx, p, nativeui.ActionButtonProps{
		TestID: "toy-menu-" + prefix + string(id), Label: text, Icon: icon, Variant: nativeui.Ghost, Disabled: !enabled,
		OnPress: func() { u.view.dispatch(scene.Input{Gesture: &scene.Gesture{Kind: kind, Item: id, Offer: t.TeaOffer}}) },
	})
	b.NoFocus = true
	// Keep the full hint accessible without mounting eight extra tooltip
	// layers. Selecting the drink shows the details in the panel.
	b.Label = text + " · " + u.tr(string(id)) + " · " + detail
	b.Style.FlexBasis, b.Style.FlexGrow, b.Style.MinWidth = core.Pt(0), 1, core.Pt(0)
	b.Style.Padding = core.Symmetric(3, 1)
	b.Style.CornerRadius, b.Style.Gap = 14, 3
	if kind == scene.GestureServeTea {
		b.Style.FlexGrow = 1.4
	}
	if enabled {
		b.Style.Cursor = core.CursorPointer
		b.Style.Background, b.Style.Color = fill, ink
		b.Style.Hover.Background = hover
		b.Style.Active = &core.Style{Opacity: core.Alpha(.76)}
	} else {
		b.Style.Background, b.Style.Color = p.Muted, p.MutedForeground
		b.Style.Disabled = &core.Style{Opacity: core.Alpha(.75)}
	}
	return b
}

func (u companionPanel) teaChoice(id scene.MenuID) core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	r := scene.Recipe(id)
	name, cost := u.tr(string(id)), u.price(r)
	missing := t.Book.Missing(id)
	selected := id == t.Target || t.Target == "" && t.ServedToday && id == m.LastDrink
	card := core.View{Style: core.Style{FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.Symmetric(5, 6), Gap: 5, Background: p.Card, BorderColor: p.Border, BorderWidth: 1, CornerRadius: p.Radii.LG}}
	if selected {
		card.Style.BorderColor = p.Ring
	}
	icon := pixelIcon(scene.DrinkIcon(id), 31)
	if len(missing) > 0 {
		icon = core.View{Style: core.Style{Opacity: core.Alpha(.55)}, Children: []core.Node{icon}}
	} else if id == m.Favorite {
		heart := core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(-2), Left: core.Pt(-2)}, Children: []core.Node{careIcon(u.cx, scene.EffectHeart)}}
		icon = core.View{Children: []core.Node{icon, heart}}
	}
	count := strconv.Itoa(t.Stock(id))
	stock := u.tr("stock", "count", count)
	if t.Stock(id) > 999 {
		count = "999+"
	}
	qty := label("×"+count, p.Font.Micro, core.FontWeightSemibold, p.Secondary)
	if t.Stock(id) > 0 {
		qty.Style.Color = p.PositiveForeground
	}
	pic := core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 1}, Children: []core.Node{icon, qty}}
	title := label(name, p.Font.XS, core.FontWeightSemibold, p.Foreground)
	flavor := label(u.tr("flavor."+string(id)), p.Font.Micro, core.FontWeightNormal, p.Secondary)
	price := label(cost, p.Font.Micro, core.FontWeightMedium, p.AccentForeground)
	for _, line := range []*core.Text{&title, &flavor, &price} {
		line.Style.TextAlign = core.TextAlignLeft
		line.MaxLines = 1
	}
	caption := core.View{Style: core.Style{Gap: 1, FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{title, flavor, price}}
	info := u.control(id, name+" · "+cost+" · "+stock, false)
	info.Style.AlignSelf, info.Style.Padding, info.Style.Height = core.AlignStretch, core.All(0), core.Pt(46)
	info.Style.Hover.Background = p.Accent
	info.Children = []core.Node{pic, caption}
	actions := core.View{Style: core.Style{Direction: core.Row, Gap: 5}}
	if len(missing) > 0 {
		caption := u.tr("viewRecipe", "count", strconv.Itoa(len(r.Ingredients)-len(missing)))
		actions.Children = []core.Node{u.teaAction(id, scene.GestureInspectTea, caption, u.tr("need", "items", u.shortList(missing)), true)}
	} else {
		buyDetail := cost
		if t.Stock(id) >= scene.MaxMemoCount {
			buyDetail = u.tr("shelfFull")
		} else if !t.CanBuy(id) {
			buyDetail = u.tr("shortBalance", "cost", cost)
		}
		feed, feedDetail := u.tr("feed"), stock
		switch {
		case t.Full():
			feedDetail = u.tr("full")
		case t.FedToday == 0:
			feed, feedDetail = u.tr("freeFeed"), u.tr("freeHint")
		case t.Stock(id) == 0 && !t.Sipping:
			feedDetail = u.tr("buyFirst")
		}
		actions.Children = []core.Node{
			u.teaAction(id, scene.GestureBuyTea, u.tr("buy"), buyDetail, t.CanBuy(id)),
			u.teaAction(id, scene.GestureServeTea, feed, feedDetail, t.CanServe(id)),
		}
	}
	card.Children = []core.Node{info, actions}
	return card
}

func (u companionPanel) teaFeedback() core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	status := core.View{TestID: "toy-tea-feedback", Role: core.RoleStatus, Style: core.Style{Gap: 3, MinHeight: core.Pt(21), JustifyContent: core.JustifyCenter}}
	row := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 5}}
	if !t.ServedToday {
		text := u.tr("wishLine." + string(t.Wish))
		if t.Full() {
			text = u.tr("full")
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
		gains.Children = append(gains.Children, nativeui.Badge(p, u.tr("favorite")+" ♥ +1", nativeui.ToneDanger))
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

// Tapping the illustration is safe even when the pet is full or the
// player cannot afford a drink. Only the explicit recipe link changes tabs.
func (u companionPanel) teaDetail(t scene.TeaMenu) core.Node {
	id := t.Target
	name := u.tr(string(id))
	stock := u.tr("stock", "count", strconv.Itoa(t.Stock(id)))
	head, note := name+" · "+stock, u.tr("useStock")
	switch {
	case t.Bought:
		head = u.tr("purchased", "drink", name)
		note = stock + " · " + u.tr("saved")
	case !t.Book.Available(id):
		head = name + " · " + u.tr("locked")
		note = u.tr("need", "items", u.shortList(t.Book.Missing(id)))
	case t.Full():
		note = u.tr("saveForLater")
	case t.FedToday == 0:
		note = u.tr("freeHint")
	case t.Stock(id) == 0 && !t.CanBuy(id):
		head = u.tr("shortBalance", "cost", u.price(scene.Recipe(id)))
		note = u.tr("empty")
	case t.Stock(id) == 0:
		note = u.tr("buyFirst")
	}
	return u.detail(scene.DrinkIcon(id), head, note, "", "")
}
