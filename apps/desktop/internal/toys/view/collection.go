package view

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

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
	link := u.control("pawpin", u.tr("stamps", "count", strconv.Itoa(m.Tea.Stamps), "goal", strconv.Itoa(scene.StampsPerMug))+" · "+text, false)
	link.TestID = "toy-tea-stamps"
	link.Style.AlignSelf = core.AlignStretch
	link.Style.Padding = core.Symmetric(2, 1)
	link.Style.Gap = 8
	link.Children = []core.Node{pixelIcon(scene.MugIcon(m.Character), 24), caption, icons}
	return link
}

func (u companionPanel) book() core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	recipes := scene.TeaRecipes()
	seen, blends := 0, 0
	for _, r := range recipes {
		if t.Book.Count(r.Drink) > 0 {
			seen++
		}
		if len(r.Ingredients) > 0 && t.Book.Available(r.Drink) {
			blends++
		}
	}
	title := nativeui.SectionHeader(u.cx, p, u.tr("catalog", "count", strconv.Itoa(seen)), label(u.tr("blends", "count", strconv.Itoa(blends)), p.Font.XS, core.FontWeightMedium, p.Secondary))
	body := core.View{TestID: "toy-tea-book", Style: core.Style{Gap: 6}, Children: []core.Node{title}}
	for i := range 4 {
		row := core.View{Style: core.Style{Direction: core.Row, Gap: 5}}
		for _, r := range recipes[i*4 : i*4+4] {
			id := r.Drink
			locked := !t.Book.Available(id)
			known := t.Book.Count(id) > 0
			b := u.galleryTile(id, scene.DrinkIcon(id), id == t.Selected, locked, !known && (locked || len(r.Ingredients) == 0))
			if known {
				b.Label += " · " + u.tr("drank", "count", strconv.Itoa(t.Book.Count(id)))
			}
			if locked {
				b.Label += " · " + u.tr("locked")
			}
			if known && id != t.Selected {
				ink := p.PositiveForeground
				if m.Favorite == id {
					ink = p.Danger
				}
				b.Children = append(b.Children, core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(5), Height: core.Pt(5), Background: ink, CornerRadius: 3}})
			}
			row.Children = append(row.Children, b)
		}
		body.Children = append(body.Children, row)
	}
	id := t.Selected
	if id == "" {
		id = scene.Peach
	}
	recipe := scene.Recipe(id)
	titleText := u.tr(string(id)) + " · "
	note := u.tr("flavor." + string(id))
	if len(recipe.Ingredients) > 0 {
		note = u.shortList(recipe.Ingredients)
	}
	action := u.tr("toMenu")
	switch missing := t.Book.Missing(id); {
	case len(missing) > 0:
		titleText += u.tr("recipe", "count", strconv.Itoa(len(recipe.Ingredients)-len(missing)))
		note = u.tr("need", "items", u.shortList(missing))
		action = u.tr("collectPart")
	case t.Book.Count(id) > 0:
		titleText += u.taste(id)
		note = u.tr("drank", "count", strconv.Itoa(t.Book.Count(id))) + " · " + note
	case len(recipe.Ingredients) > 0:
		titleText += u.tr("ready")
	default:
		titleText += u.tr("untried")
		note += " · " + u.price(recipe)
	}
	body.Children = append(body.Children, u.detail(scene.DrinkIcon(id), titleText, note, scene.MenuLocate, action), nativeui.Divider(p), u.stamps())
	return body
}

func (u companionPanel) shortList(items []scene.MenuID) string {
	names := make([]string, 0, len(items))
	for len(items) > 0 {
		n := 1
		for n < len(items) && items[n] == items[0] {
			n++
		}
		name := u.tr(string(items[0]))
		if n > 1 {
			name += " × " + strconv.Itoa(n)
		}
		names = append(names, name)
		items = items[n:]
	}
	return strings.Join(names, " · ")
}

func (u companionPanel) requirement(id scene.MenuID) (string, string) {
	t := u.state.Tea
	progress := t.Book.Progress(u.state.Character, id)
	title := u.tr(string(id))
	if progress.Unlocked() {
		return title, u.tr("owned")
	}
	title += "  " + strconv.Itoa(progress.Have) + " / " + strconv.Itoa(progress.Goal)
	if id == "crown" {
		return title, u.tr("anyCups", "count", strconv.Itoa(progress.Goal-progress.Have))
	}
	if id == "pawpin" && u.state.Favorite == "" {
		return title, u.tr("findFavorite") + " · " + u.tr("clue."+string(u.state.Character))
	}
	for _, drink := range progress.Missing {
		if !t.Book.Available(drink) {
			if id == "night" {
				return title, u.tr("allBlends", "drink", u.tr(string(t.NextFor(id))))
			}
			return title, u.tr("mixFirst", "drink", u.tr(string(drink)), "items", u.shortList(t.Book.Missing(drink)))
		}
	}
	return title, u.tr("need", "items", u.shortList(progress.Missing))
}

func (u companionPanel) wardrobe() core.Node {
	p, m := u.theme, u.state
	parts := scene.Headpieces()
	owned := 0
	for _, piece := range parts {
		if m.Tea.Book.Owns(m.Character, piece.ID) {
			owned++
		}
	}
	auto := u.control(scene.MenuAuto, u.tr("auto"), false)
	if m.Auto {
		auto.Style.Background, auto.Style.Color = p.Accent, p.AccentForeground
		auto.Selected = func() bool { return true }
	}
	plain := u.control(scene.MenuPlain, u.tr("plain"), false)
	if m.Trial != "" {
		plain = u.control(m.Trial, u.tr("endTrial"), false)
		plain.TestID = "toy-menu-endTrial"
	}
	options := core.View{Style: core.Style{Direction: core.Row, Gap: 3}, Children: []core.Node{auto, plain}}
	title := nativeui.SectionHeader(u.cx, p, u.tr("collection", "count", strconv.Itoa(owned)), options)
	body := core.View{TestID: "toy-tea-wardrobe", Style: core.Style{Gap: 7}, Children: []core.Node{title}}
	active := m.Wearing
	if m.Trial != "" {
		active = m.Trial
	}
	for i := range 4 {
		row := core.View{Style: core.Style{Direction: core.Row, Gap: 5}}
		for _, piece := range parts[i*4 : i*4+4] {
			id := piece.ID
			locked := !m.Tea.Book.Owns(m.Character, id)
			b := u.galleryTile(id, scene.HeadpieceIcon(m.Character, id), active == id, locked, locked)
			if locked {
				b.Label = u.tr("try", "item", u.tr(string(id)))
			}
			row.Children = append(row.Children, b)
		}
		body.Children = append(body.Children, row)
	}
	head, note := u.tr("noGear"), u.tr("tryHint")
	action, caption := scene.MenuID(""), ""
	if active != "" {
		head, note = u.requirement(active)
		if m.Trial != "" {
			head = u.tr("try", "item", head)
			action, caption = scene.MenuFollow, u.tr("goFeed")
		} else {
			head = u.tr("worn", "item", head)
			note = u.tr("tryHint")
			if m.Auto {
				note = u.tr("autoHint")
			}
			if owned == len(parts) {
				note = u.tr("all")
			}
		}
	}
	body.Children = append(body.Children, nativeui.Divider(p), u.detail(scene.HeadpieceIcon(m.Character, active), head, note, action, caption))
	return body
}

func (u companionPanel) rewards() core.Node {
	p, m := u.theme, u.state
	t := m.Tea
	if t.Target == "" && (t.Gain.NewGear != 0 || t.Gain.NewMix != 0) {
		column := core.View{Style: core.Style{Gap: 4}}
		for i, piece := range scene.Headpieces() {
			if t.Gain.NewGear&(1<<i) == 0 {
				continue
			}
			name := u.tr(string(piece.ID))
			action := u.tr("wearNow")
			if m.Wearing == piece.ID {
				action = u.tr("wearing")
			}
			b := u.control(piece.ID, action, false)
			if m.Wearing == piece.ID {
				b.OnPress = func(core.PressEvent) { u.view.send(scene.GestureMenuSelect, core.Point{}, scene.MenuWardrobe, false) }
			}
			b.Style.Background, b.Style.Color = p.Accent, p.AccentForeground
			header := nativeui.SectionHeader(u.cx, p, u.tr("newPiece", "item", name), b)
			header.Style.FlexGrow = 1
			column.Children = append(column.Children, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{pixelIcon(scene.HeadpieceIcon(m.Character, piece.ID), 29), header}})
		}
		for i, r := range scene.TeaRecipes() {
			if t.Gain.NewMix&(1<<i) == 0 {
				continue
			}
			b := u.control(r.Drink, u.tr("inspect"), false)
			b.TestID = "toy-menu-unlock-" + string(r.Drink)
			b.OnPress = func(core.PressEvent) { u.view.send(scene.GestureInspectTea, core.Point{}, r.Drink, false) }
			header := nativeui.SectionHeader(u.cx, p, u.tr("newMix", "item", u.tr(string(r.Drink))), b)
			header.Style.FlexGrow = 1
			column.Children = append(column.Children, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{pixelIcon(scene.DrinkIcon(r.Drink), 27), header}})
		}
		return column
	}
	if t.Target != "" && (t.Bought || t.Track == "" || !t.Book.Available(t.Target)) {
		return u.teaDetail(t)
	}
	if t.Track != "" {
		title, note := u.requirement(t.Track)
		if t.Target == "" && !t.Full() {
			return u.detail(scene.HeadpieceIcon(m.Character, t.Track), title, note, scene.MenuFollow, u.tr("goFeed"))
		}
		return u.detail(scene.HeadpieceIcon(m.Character, t.Track), title, note, t.Track, u.tr("preview"))
	}
	if t.ServedToday && t.Target == "" {
		for _, piece := range scene.Headpieces() {
			if t.Book.Owns(m.Character, piece.ID) {
				continue
			}
			if piece.Uses(m.Character, m.LastDrink) {
				head, note := u.requirement(piece.ID)
				return u.detail(scene.HeadpieceIcon(m.Character, piece.ID), head, note, piece.ID, u.tr("preview"))
			}
		}
	}
	all := u.control(scene.MenuWardrobe, u.tr("viewAll"), false)
	all.TestID = "toy-menu-allHeadwear"
	all.Style.MinHeight = core.Pt(20)
	all.Style.Padding = core.Symmetric(1, 4)
	all.Style.Color = p.AccentForeground
	row := core.View{Style: core.Style{Direction: core.Row, Gap: 5}}
	for _, id := range []scene.MenuID{"berrycap", "rabbit", "bearphones", "night"} {
		b := u.galleryTile(id, scene.HeadpieceIcon(m.Character, id), false, false, false)
		row.Children = append(row.Children, b)
	}
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{nativeui.SectionHeader(u.cx, p, u.tr("tryOn"), all), row}}
}
