package credentialapproval

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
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
	if v.request.Input.IsSudo() {
		if v.request.Agent != "" {
			return v.request.Agent + " · " + v.t("sudoRequest")
		}
		return v.t("sudoRequest")
	}
	if v.request.IsTerminal() {
		if v.request.Agent == "" {
			return v.t("terminalRequest")
		}
		return v.t("agentTerminal", "agent", v.request.Agent)
	}
	if v.request.IsProcess() {
		if v.request.Agent == "" {
			return v.t("reviewCommand")
		}
		return v.t("agentCommand", "agent", v.request.Agent)
	}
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

func (v view) commandDetails(cx *core.Scope) core.Group {
	r, p := v.request, v.p
	entry, resolved, linked := strings.Cut(r.Host, " → ")
	program := v.text(entry)
	program.TestID, program.Style.FontWeight, program.Selectable = "credential.program", core.FontWeightSemibold, core.SelectableOn
	info := core.Group{nativeui.Divider(p), v.hint(v.t("program")), program}
	if linked {
		actual := v.hint("→ " + resolved)
		actual.TestID, actual.Selectable = "credential.resolved", core.SelectableOn
		info = append(info, actual)
	}
	if args := r.Input.PreviewArguments(); len(args) != 0 {
		line := v.text("")
		line.TestID, line.Selectable = "credential.args", core.SelectableOn
		for i, arg := range args {
			if i != 0 {
				line.Spans = append(line.Spans, core.Span{Content: " "})
			}
			span := core.Span{Content: arg.Text}
			if arg.IsField {
				span = nativeui.Mark(p, arg.Text)
			}
			line.Spans = append(line.Spans, span)
		}
		info = append(info, v.hint(v.t("arguments")), line)
	}
	if ids := r.Input.StdinIDs(); len(ids) > 0 {
		line := v.text("")
		line.TestID, line.Selectable = "credential.stdin", core.SelectableOn
		for i, id := range ids {
			if i != 0 {
				line.Spans = append(line.Spans, core.Span{Content: "\n"})
			}
			line.Spans = append(line.Spans, core.Span{Content: v.t("toStdin", "position", strconv.Itoa(i+1)) + "  ", Style: core.Style{Color: p.Secondary, FontSize: p.Font.XS}}, nativeui.Mark(p, "{"+id+"}"))
		}
		info = append(info, line)
	}
	if prompt := r.Input.Prompt; prompt != nil && !r.Input.IsSudo() {
		line := v.text("")
		line.TestID, line.Selectable = "credential.prompt", core.SelectableOn
		line.Spans = []core.Span{{Content: strconv.Quote(prompt.Match) + "  →  "}, nativeui.Mark(p, "{"+prompt.Field+"}")}
		title := v.t("promptMatch")
		if n := len(r.Input.Prompts); n > 1 {
			title = v.t("promptStep", "current", strconv.Itoa(r.Input.Destinations[0].Position), "total", strconv.Itoa(n))
		}
		info = append(info, v.hint(title), line)
	}
	if r.Input.FilteredOutput {
		info = append(info, nativeui.CheckboxRow(cx, p, nativeui.CheckboxRowProps{
			TestID: "credential.output", Title: v.t("filteredOutput"), Description: v.t("filteredOutputHint"), Checked: v.filteredOutput.Get, OnChange: v.filteredOutput.Set, Disabled: v.busy.Get,
		}))
	} else {
		info = append(info, v.hint(v.t("statusOnly")))
	}
	return info
}

// Only references in the validated plan are highlighted. User-provided
// values never participate in the preview or its copyable representation.
func (v view) destination(field credentialbroker.InputField, delivery string) core.Text {
	line := v.hint(delivery)
	if v.request.IsProcess() || v.request.Method != "" && field.ID != "" {
		line.Content = ""
		line.Spans = []core.Span{nativeui.Mark(v.p, "{"+field.ID+"}"), {Content: " · " + delivery}}
	}
	return line
}

func (v view) requestDetails(cx *core.Scope) core.Group {
	r, p := v.request, v.p
	heading := v.text(v.heading())
	heading.Role, heading.Style.FontWeight = core.RoleHeader, core.FontWeightSemibold
	if r.Input != nil {
		reason := v.text(r.Reason)
		reason.Selectable = core.SelectableOn
		info := core.Group{nativeui.Badge(p, v.t(r.Input.Kind)+" · "+r.Resource, nativeui.ToneNeutral), v.hint(v.t("reason")), reason}
		warning := "placeholderWarning"
		if r.IsProcess() {
			info = append(info, v.commandDetails(cx)...)
			warning = "processWarning"
			if r.IsTerminal() {
				warning = "terminalWarning"
				if r.Input.IsSudo() {
					warning = "sudoWarning"
				} else if r.Input.Prompt != nil {
					warning = "promptWarning"
				}
			}
		}
		return core.Group{heading, nativeui.DetailCard(p, "credential.request", info...),
			nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "credential.warning", Body: v.t(warning), Tone: nativeui.ToneDanger})}
	}
	host := v.text("https://" + r.Host)
	host.Style.FontWeight = core.FontWeightSemibold
	method := r.Method
	if method == "" {
		method = "GET"
	}
	resource, reason := v.hint(method+" "+r.Resource), v.text(r.Reason)
	resource.TestID = "credential.resource"
	host.Selectable, resource.Selectable, reason.Selectable = core.SelectableOn, core.SelectableOn, core.SelectableOn
	header := map[string]string{"bearer": "Authorization · Bearer", "basic": "Authorization · Basic", "api-key": "X-API-Key"}[r.Scheme]
	if header == "" {
		header = v.t("customFields")
	}
	destination := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 6},
		Children: []core.Node{nativeui.Badge(p, header, nativeui.ToneNeutral)}}
	var ids []string
	switch r.Scheme {
	case "bearer", "api-key":
		ids = []string{"api_key"}
	case "basic":
		ids = []string{"username", "password"}
	}
	for _, id := range ids {
		token := v.hint("")
		token.TestID = "credential.header." + id
		token.Spans = []core.Span{nativeui.Mark(p, "{"+id+"}")}
		destination.Children = append(destination.Children, token)
	}
	info := core.Group{host, resource, destination, nativeui.Divider(p), v.hint(v.t("reason")), reason}
	if r.BodyPreview != "" {
		body := v.text(r.BodyPreview)
		body.TestID, body.Selectable = "credential.body", core.SelectableOn
		info = append(info, nativeui.Divider(p), v.hint(v.t("jsonBody")), body)
	}
	warn := nativeui.RiskCalloutProps{TestID: "credential.warning", Body: v.t("warning")}
	if method != "GET" {
		warn.Body = v.t("writeWarning", "method", method)
		warn.Tone = nativeui.ToneDanger
	}
	return core.Group{heading, nativeui.DetailCard(p, "credential.request", info...), nativeui.RiskCallout(cx, p, warn)}
}

func (v view) body(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	body := v.requestDetails(cx)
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
		delivery := field.Header
		if i < len(r.BodyPaths) && r.BodyPaths[i] != "" {
			delivery = "JSON · " + r.BodyPaths[i]
		}
		if r.Input != nil {
			dest := r.Input.Destinations[i]
			delivery = v.t("toPlaceholder")
			switch dest.Kind {
			case agentinput.Argument:
				delivery = v.t("toArgument", "position", strconv.Itoa(dest.Position))
			case agentinput.Stdin:
				delivery = v.t("toStdin", "position", strconv.Itoa(dest.Position))
			case agentinput.Prompt:
				delivery = v.t("toPrompt")
				if r.Input.IsSudo() {
					field.Label = v.t("password")
				}
				if r.Input.Prompt.Via == agentinput.Askpass {
					delivery = v.t("toAskpass")
				}
			}
			if !r.IsProcess() {
				delivery = field.ID + " · " + delivery
			}
		}
		if field.Placeholder != "" {
			body = append(body, nativeui.DetailCard(p, "credential.protected."+strconv.Itoa(i),
				v.text(field.Label), v.destination(field, delivery), v.hint(v.t("protectedSource"))))
			continue
		}
		control := v.input(cx, "credential.field."+strconv.Itoa(i), field, v.values[i], ref, delivery)
		body = append(body, control)
	}
	body = append(body, v.sources(cx, target))
	if r.IsProcess() && !r.IsTerminal() {
		body = append(body, nativeui.CheckboxRow(cx, p, nativeui.CheckboxRowProps{
			TestID: "credential.trust", Title: v.t("trustProgram"), Checked: v.trustProgram.Get, Disabled: v.busy.Get, OnChange: v.trustProgram.Set,
		}))
	}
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

func (v view) input(cx *core.Scope, id string, field credentialbroker.InputField, value *core.Signal[string], ref *core.Ref, delivery string) core.Node {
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
	if v.request.IsProcess() || v.request.Method != "" && field.ID != "" {
		row.Children = append(row.Children, v.destination(field, delivery))
	} else if delivery != "" {
		row.Children = append(row.Children, nativeui.Badge(v.p, delivery, nativeui.ToneNeutral))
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
			if v.request.Method != "" {
				return v.t("sendOnce", "method", v.request.Method)
			}
			if v.request.IsTerminal() {
				if v.request.Input.Prompt != nil {
					return v.t("fillOnce")
				}
				return v.t("fillAndRun")
			}
			if v.request.IsProcess() {
				return v.t("runOnce")
			}
			if v.request.Input != nil {
				return v.t("createPlaceholder")
			}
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
		nodes = append(nodes, v.input(cx, "credential.username", credentialbroker.InputField{Type: "text", Label: v.t("username")}, v.username, nil, ""))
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
		nodes = append(nodes, v.input(cx, "credential.secret", credentialbroker.InputField{Type: "secret", Label: label}, v.secret, target, ""))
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
