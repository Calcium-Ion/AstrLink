package credentialapproval

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type view struct {
	*form
	p      nativeui.Palette
	locale prefs.Locale
}

// Mount keeps the form alive across appearance changes. Changes to input
// values update only their own controls, preserving focus while typing.
func Mount(cx *core.Scope, request credentialbroker.BrokerApproval, review credentialbroker.Review, initial prefs.Preferences, bind func(func(prefs.Preferences))) core.Node {
	f := newForm(cx, request, review)
	locale, theme := core.NewSignal(cx, initial.Locale), core.NewSignal(cx, initial.Theme)
	if bind != nil {
		bind(func(next prefs.Preferences) {
			locale.Set(next.Locale)
			theme.Set(next.Theme)
		})
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		dark := theme.Get() == prefs.ThemeDark || theme.Get() != prefs.ThemeLight && cx.Env().Dark()
		v := view{f, nativeui.Theme(dark), locale.Get()}
		return nativeui.WindowScaffold(cx, nativeui.WindowScaffoldProps{
			TestID: "credential.root", Label: prefs.T(v.locale, "host.window.credentialApproval"),
			Palette: v.p, Locale: v.locale, Body: v.body(cx), Footer: v.footer(cx),
		})
	})
}

func (v view) t(key string, args ...string) string {
	return prefs.T(v.locale, "broker."+key, args...)
}

func (v view) text(s string) core.Text {
	return core.Text{Content: s, Style: core.Style{FontSize: v.p.Font.SM, LineHeightMultiple: 1.35}}
}

func (v view) hint(s string) core.Text {
	return core.Text{Content: s, Style: core.Style{FontSize: v.p.Font.XS, Color: v.p.Secondary, LineHeightMultiple: 1.35}}
}

func (v view) heading() string {
	if v.request.Agent != "" {
		return v.t("agentRequest", "agent", v.request.Agent)
	}
	switch v.request.Scheme {
	case "fields":
		return v.t("needsFields")
	case "basic":
		return v.t("needsPassword")
	default:
		return v.t("needsKey")
	}
}

func (v view) body(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	heading := v.text(v.heading())
	heading.Role, heading.Style.FontWeight = core.RoleHeader, core.FontWeightSemibold
	host := v.text("https://" + r.Host)
	host.Style.FontWeight = core.FontWeightSemibold
	resource, reason := v.hint("GET "+r.Resource), v.text(r.Reason)
	host.Selectable, resource.Selectable, reason.Selectable = core.SelectableOn, core.SelectableOn, core.SelectableOn
	header := map[string]string{"bearer": "Authorization · Bearer", "basic": "Authorization · Basic", "api-key": "X-API-Key"}[r.Scheme]
	if header == "" {
		header = v.t("customFields")
	}
	body := core.Group{
		heading,
		nativeui.DetailCard(p, "credential.request",
			host, resource, nativeui.Badge(p, header, nativeui.ToneNeutral),
			nativeui.Divider(p), v.hint(v.t("reason")), reason),
		nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "credential.warning", Body: v.t("warning")}),
	}
	if r.SwitchAccount && r.Session != "" {
		body = append(body, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "credential.switchAccount", Body: v.t("switchAccount"), Tone: nativeui.ToneDanger}))
	}

	// A manager shortcut focuses the built-in secret or, on a fields-only
	// request, the first masked field. Opening the review never focuses it.
	var target *core.Ref
	if r.Scheme != "fields" {
		target = new(core.Ref)
	}
	for i, field := range r.Fields {
		var ref *core.Ref
		if field.Type == "secret" && target == nil {
			target = new(core.Ref)
			ref = target
		}
		control := v.input(cx, "credential.field."+strconv.Itoa(i), field, v.values[i], ref)
		body = append(body, control)
	}
	body = append(body, v.sources(cx, target))
	if r.Session != "" {
		path, _, _ := strings.Cut(r.Resource, "?")
		if r.ReusePath != "" {
			path = r.ReusePath
		}
		key := "exactScope"
		if strings.HasSuffix(path, "/*") {
			key = "scope"
		}
		body = append(body, nativeui.CheckboxRow(cx, p, nativeui.CheckboxRowProps{
			TestID: "credential.remember", Title: v.t("remember"),
			Description: r.Session + "\n" + v.t(key, "path", path),
			Checked:     v.remember.Get, Disabled: v.busy.Get, OnChange: v.remember.Set,
		}), core.Show{When: v.remember.Get, Then: func(cx *core.Scope) core.Node {
			return nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "credential.rememberWarning", Body: v.t("rememberWarning")})
		}})
	}
	return body
}

func (v view) input(cx *core.Scope, id string, field credentialbroker.InputField, value *core.Signal[string], ref *core.Ref) core.Node {
	change := func(s string) {
		if !v.busy.Get() {
			value.Set(s)
			if v.errorKey.Get() == "errors.invalid_input" {
				v.errorKey.Set("")
			}
		}
	}
	var control core.Node
	switch field.Type {
	case "select":
		items := make([]base.SelectItem, len(field.Options))
		for i, s := range field.Options {
			items[i] = base.SelectItem{Value: s, Title: s}
		}
		control = nativeui.Select(cx, v.p, nativeui.SelectProps{
			TestID: id, Label: field.Label, Placeholder: v.t("select"), Items: items,
			Value: value.Get, OnChange: change, Disabled: v.busy.Get,
		})
	case "secret":
		control = nativeui.PasswordInput(cx, v.p, nativeui.PasswordInputProps{
			Ref: ref, TestID: id, Label: field.Label, Placeholder: v.t("enter"),
			Value: value.Get, OnChange: change, Disabled: v.busy.Get,
		})
	default:
		input := core.Input{TestID: id, Label: field.Label, Value: value.Get, OnChange: change, Disabled: v.busy.Get}
		if field.Type == "number" {
			input.KeyboardType = core.KeyboardDecimal
		}
		control = nativeui.TextInput(cx, v.p, input)
	}
	label := v.text(field.Label)
	label.Style.FontWeight = core.FontWeightMedium
	row := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}, Children: []core.Node{label}}
	if field.Header != "" {
		row.Children = append(row.Children, nativeui.Badge(v.p, field.Header, nativeui.ToneNeutral))
	}
	group := core.View{Style: core.Style{Gap: 4, MinWidth: core.Pt(0)}, Children: []core.Node{row}}
	if field.Hint != "" {
		group.Children = append(group.Children, v.hint(field.Hint))
	}
	group.Children = append(group.Children, control)
	return group
}

func (v view) footer(cx *core.Scope) core.Node {
	message := core.Show{When: func() bool { return v.errorKey.Get() != "" }, Then: func(*core.Scope) core.Node {
		line := v.hint("")
		line.TestID, line.Style.Color, line.Role = "credential.error", v.p.DangerForeground, core.RoleAlert
		line.ContentFunc = func() string { return v.t(v.errorKey.Get()) }
		return line
	}}
	deny := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{
		TestID: "credential.deny", Label: v.t("deny"), Variant: nativeui.Outline, OnPress: func() { v.submit(false) },
	})
	deny.Disabled = v.busy.Get
	allow := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{
		TestID: "credential.allow", OnPress: func() { v.submit(true) },
		LabelFunc: func() string {
			if v.remember.Get() {
				return v.t("allow15")
			}
			return v.t("allow")
		},
	})
	allow.Disabled, allow.Busy = v.cannotApprove, v.busy.Get
	return core.Group{message, core.View{Style: core.Style{Direction: core.Row, Gap: 8, JustifyContent: core.JustifyEnd}, Children: []core.Node{deny, allow}}}
}

func (v view) managerName(name string) string {
	if name == "Passwords" {
		return v.t("passwords")
	}
	return name
}

func (v view) sources(cx *core.Scope, target *core.Ref) core.Node {
	var nodes core.Group
	var managers []string
	buttons := core.View{Role: core.RoleGroup, Label: v.t("source"), Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}}
	for _, name := range v.request.Sources {
		switch name {
		case "manual", "onepassword", "keychain":
			b := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{
				TestID: "credential.source." + name, Label: v.t(name), Variant: nativeui.Outline, OnPress: func() { v.choose(name) },
			})
			b.Disabled = v.working
			b.Selected = func() bool { return v.source.Get() == name }
			b.Style.Selected = &core.Style{Background: v.p.Accent, Color: v.p.AccentForeground, BorderColor: v.p.Primary}
			buttons.Children = append(buttons.Children, b)
		default:
			managers = append(managers, name)
		}
	}
	if len(buttons.Children) > 1 {
		nodes = append(nodes, buttons)
	}
	if v.request.Scheme == "basic" {
		nodes = append(nodes, v.input(cx, "credential.username", credentialbroker.InputField{Type: "text", Label: v.t("username")}, v.username, nil))
	}
	return append(nodes, core.Dynamic(func(cx *core.Scope) core.Node {
		switch v.source.Get() {
		case "onepassword":
			return v.vault(cx)
		case "keychain":
			return v.hint(v.t("keychainHint"))
		default:
			return v.manual(cx, target, managers)
		}
	}))
}

func (v view) manual(cx *core.Scope, target *core.Ref, managers []string) core.Node {
	var nodes core.Group
	if v.request.Scheme != "fields" {
		label := v.t("key")
		if v.request.Scheme == "basic" {
			label = v.t("password")
		}
		nodes = append(nodes, v.input(cx, "credential.secret", credentialbroker.InputField{Type: "secret", Label: label}, v.secret, target))
	}
	if len(managers) == 0 || target == nil {
		return nodes
	}
	row := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6, AlignItems: core.AlignCenter}, Children: []core.Node{v.hint(v.t("open"))}}
	for i, name := range managers {
		b := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{
			TestID: "credential.manager." + strconv.Itoa(i), Label: v.managerName(name), Variant: nativeui.Outline,
			Icon: lucide.ArrowUpRight, OnPress: func() { v.openManager(name, target) },
		})
		b.Disabled = v.working
		row.Children = append(row.Children, b)
	}
	return append(nodes, row, core.Dynamic(func(*core.Scope) core.Node {
		if v.loading.Get() {
			return v.hint(prefs.T(v.locale, "common.loading"))
		}
		if name := v.opened.Get(); name != "" {
			return v.hint(v.t("opened", "name", v.managerName(name)))
		}
		return nil
	}))
}

func (v view) vault(cx *core.Scope) core.Node {
	if v.loading.Get() {
		return v.hint(prefs.T(v.locale, "common.loading"))
	}
	choices := v.choices.Get()
	if len(choices) == 0 {
		return nil
	}
	items := make([]base.SelectItem, len(choices))
	for i, c := range choices {
		match := v.t("unlinked")
		if c.Matched {
			match = v.t("match")
		}
		items[i] = base.SelectItem{Title: c.Title + " · " + c.Vault + " · " + match, Value: c.ID}
	}
	return core.Group{
		nativeui.SectionHeader(cx, v.p, v.t("item"), nil),
		nativeui.Select(cx, v.p, nativeui.SelectProps{
			TestID: "credential.choice", Label: v.t("item"), Placeholder: v.t("choose"),
			Items: items, Value: v.choice.Get, Disabled: v.busy.Get,
			OnChange: func(s string) {
				if !v.busy.Get() {
					v.choice.Set(s)
					if v.errorKey.Get() == "errors.invalid_input" {
						v.errorKey.Set("")
					}
				}
			},
		}),
		v.hint(v.t("itemHint")),
	}
}
