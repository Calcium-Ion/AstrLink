package credentialapproval

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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
func Mount(cx *core.Scope, request credentialbroker.BrokerApproval, review credentialbroker.Review, initial prefs.Preferences, bind func(apply func(prefs.Preferences), fail func(error))) core.Node {
	f := newForm(cx, request, review)
	locale, theme := core.NewSignal(cx, initial.Locale), core.NewSignal(cx, initial.Theme)
	if bind != nil {
		bind(func(next prefs.Preferences) {
			locale.Set(next.Locale)
			theme.Set(next.Theme)
		}, f.fail)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		dark := theme.Get() == prefs.ThemeDark || theme.Get() != prefs.ThemeLight && cx.Env().Dark()
		v := view{f, nativeui.Theme(dark), locale.Get()}
		return nativeui.WindowScaffold(cx, nativeui.WindowScaffoldProps{
			TestID: "credential.root", Label: prefs.T(v.locale, "host.window.credentialApproval"),
			Palette: v.p, Locale: v.locale, Header: v.remoteHeader(), Body: v.body(cx), Footer: v.footer(cx),
			CompactBody: request.RemoteCommand != nil,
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

// Keep the manifest identity outside the scrollable, peer-authored content.
func (v view) remoteHeader() core.Node {
	r, p := v.request, v.p
	if r.RemoteDeviceName == "" {
		return nil
	}
	title := core.Text{
		Content: v.t("remoteFrom", "device", r.RemoteDeviceName), MaxLines: 1, Selectable: core.SelectableOn,
		Style: core.Style{
			FontSize: p.Font.SM, FontWeight: core.FontWeightSemibold, Color: p.WarningForeground,
			FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(100), MinWidth: core.Pt(0),
		},
	}
	role := core.View{
		Style: core.Style{Padding: core.Symmetric(1, 4), CornerRadius: p.Radii.SM, Background: p.Warning.Faded(0.14)},
		Children: []core.Node{core.Text{
			Content: prefs.T(v.locale, "connect.role."+r.RemoteDeviceRole),
			Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium, Color: p.WarningForeground},
		}},
	}
	metadata := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Wrap: core.Wrap},
		Children: []core.Node{role},
	}
	if fp := r.RemoteFingerprint; fp != "" {
		// Two complete groups from IdentityPublicKey.Fingerprint.
		short := fp[:min(len(fp), 17)]
		metadata.Children = append(metadata.Children, core.Text{
			Content: v.t("remoteFingerprintShort", "fingerprint", short),
			Style:   core.Style{FontSize: p.Font.Micro, Color: p.WarningForeground},
		})
	}
	// Reserve room for the name. On narrow windows the metadata moves
	// below it as a unit, leaving the icon alongside the title.
	identity := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, RowGap: 2, Wrap: core.Wrap, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{title, metadata},
	}
	summary := core.Text{
		Content: v.t("remoteSummary"),
		StyleFunc: func() core.Style {
			size := p.Font.XS
			if v.cx.Env().Window().Width < 440 {
				size = p.Font.Micro
			}
			return core.Style{FontSize: size, Color: p.WarningForeground, LineHeightMultiple: 1.25}
		},
	}
	return core.View{
		TestID: "credential.remote",
		Style: core.Style{
			Gap:        2,
			Background: p.WarningWash, BorderWidth: 1, BorderColor: p.Warning.Faded(0.25),
			CornerRadius: p.Radii.LG, Padding: core.Symmetric(5, 8),
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 8},
				Children: []core.Node{
					core.Icon{SVGFunc: lucide.Monitor, Style: core.Style{
						Width: core.Pt(15), Height: core.Pt(15), Color: p.WarningForeground, FlexShrink: core.Shrink(0),
					}},
					identity,
				},
			},
			summary,
		},
	}
}

func (v view) heading() string {
	if v.command.IsSudo() {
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
	if v.request.RemoteDeviceName != "" {
		if v.request.Agent != "" {
			return v.t("agentRequest", "agent", v.request.Agent)
		}
		return prefs.T(v.locale, "host.window.credentialApproval")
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

func (v view) callerGlyph() string {
	if v.request.Agent == "" {
		return "!"
	}
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(v.request.Agent))
	if r == utf8.RuneError || r == 0 {
		return "A"
	}
	return strings.ToUpper(string(r))
}

func (v view) schemeLabel() string {
	if label, ok := map[string]string{
		"bearer":  "Authorization · Bearer",
		"basic":   "Authorization · Basic",
		"api-key": "X-API-Key",
	}[v.request.Scheme]; ok {
		return label
	}
	return v.t("customFields")
}

func (v view) reusePathAndKey() (string, string) {
	path, _, _ := strings.Cut(v.request.Resource, "?")
	if v.request.ReusePath != "" {
		path = v.request.ReusePath
	}
	if strings.HasSuffix(path, "/*") {
		return path, "scope"
	}
	return path, "exactScope"
}

func (v view) splitSources() (providers []string, managers []string) {
	if v.request.RemoteDeviceName != "" {
		return []string{"manual"}, nil
	}
	for _, name := range v.request.Sources {
		switch name {
		case "manual", "onepassword", "keychain":
			providers = append(providers, name)
		default:
			managers = append(managers, name)
		}
	}
	return providers, managers
}

func (v view) isRoutineAPIGet() bool {
	return v.command == nil && (v.request.Method == "" || v.request.Method == "GET")
}

func (v view) inlineStdin() bool {
	return v.request.IsProcess() && len(v.command.StdinIDs) == 1 && v.command.Prompt == nil
}

func (v view) stdinLine() core.Text {
	line := v.text("")
	line.TestID, line.Selectable = "credential.stdin", core.SelectableOn
	for i, id := range v.command.StdinIDs {
		if i != 0 {
			line.Spans = append(line.Spans, core.Span{Content: "\n"})
		}
		line.Spans = append(line.Spans, core.Span{
			Content: v.t("toStdin", "position", strconv.Itoa(i+1)) + "  ",
			Style:   core.Style{Color: v.p.Secondary, FontSize: v.p.Font.XS},
		}, nativeui.Mark(v.p, "{"+id+"}"))
	}
	return line
}

func (v view) commandHeader() core.Node {
	r := v.request
	kind := v.t(v.command.Kind)
	if r.RemoteCommand != nil && !r.IsTerminal() {
		kind = v.t("program")
	}
	badge := nativeui.Badge(v.p, kind+" · "+r.Resource, nativeui.ToneNeutral)
	if !v.inlineStdin() {
		return badge
	}
	badge.Style.AlignSelf = core.AlignCenter
	return core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Wrap: core.Wrap, Gap: 8},
		Children: []core.Node{badge, v.stdinLine()},
	}
}

// Only ASCII casing is safe to hide in the path preview. Unicode folds
// such as the Kelvin sign and K must remain visibly distinct.
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	lower := func(c byte) byte {
		if 'A' <= c && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}
	for i := 0; i < len(a); i++ {
		if lower(a[i]) != lower(b[i]) {
			return false
		}
	}
	return true
}

// Keep command values selectable and unabridged. In short windows put
// their labels alongside them to leave space for consent and entry.
func (v view) commandDetail(label string, value core.Node, compact bool) core.Node {
	hint := v.hint(label)
	if !compact {
		return core.Group{hint, value}
	}
	hint.Style.MaxWidth = core.Pct(55)
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)},
		Children: []core.Node{hint, core.View{
			Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)},
			Children: []core.Node{value},
		}},
	}
}

func (v view) commandDetails(compact bool) core.Group {
	r, p := v.request, v.p
	hostEntry, hostResolved, hostLinked := strings.Cut(r.Host, " → ")
	entry, resolved, linked := hostEntry, hostResolved, hostLinked
	if r.RemoteCommand != nil {
		entry = r.RemoteCommand.Program
		switch {
		case hostLinked && entry == hostEntry:
			resolved = hostResolved
		case !hostLinked:
			resolved = hostEntry
		default:
			// Preserve both host paths when the declared program differs.
			resolved = r.Host
		}
		linked = resolved != "" && resolved != entry
	}
	windows := r.Resource == "Windows" || strings.HasPrefix(r.Resource, "Windows · ")
	if windows && linked && !strings.Contains(resolved, " → ") && asciiEqualFold(entry, resolved) {
		linked = false
	}
	program := v.text(entry)
	program.TestID, program.Style.FontWeight, program.Selectable = "credential.program", core.FontWeightSemibold, core.SelectableOn
	info := core.Group{nativeui.Divider(p), v.commandDetail(v.t("program"), program, compact)}
	if linked {
		actual := v.hint("→ " + resolved)
		actual.TestID, actual.Selectable = "credential.resolved", core.SelectableOn
		info = append(info, actual)
	}
	if args := v.command.Arguments; len(args) != 0 {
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
		info = append(info, v.commandDetail(v.t("arguments"), core.View{
			Style:    core.Style{Background: p.Muted, CornerRadius: p.Radii.SM, Padding: core.Symmetric(5, 8)},
			Children: []core.Node{line},
		}, compact))
	}
	if len(v.command.StdinIDs) > 0 && !v.inlineStdin() {
		info = append(info, v.stdinLine())
	}
	if prompt := v.command.Prompt; prompt != nil && (r.RemoteCommand != nil || !v.command.IsSudo()) {
		line := v.text("")
		line.TestID, line.Selectable = "credential.prompt", core.SelectableOn
		line.Spans = []core.Span{{Content: strconv.Quote(prompt.Match) + "  →  "}, nativeui.Mark(p, "{"+prompt.Field+"}")}
		title := v.t("promptMatch")
		if n := v.command.PromptCount; n > 1 {
			title = v.t("promptStep", "current", strconv.Itoa(v.command.Destinations[0].Position), "total", strconv.Itoa(n))
		}
		info = append(info, v.commandDetail(title, line, compact))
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

func (v view) callerHeader(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	unknown := r.Agent == ""
	badgeBg, badgeInk := p.Accent, p.AccentForeground
	if unknown {
		badgeBg, badgeInk = p.DangerWash, p.DangerForeground
	}
	avatar := core.View{
		Style: core.Style{
			Width: core.Pt(22), Height: core.Pt(22), CornerRadius: p.Radii.SM,
			Background: badgeBg, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			FlexShrink: core.Shrink(0),
		},
		Children: []core.Node{core.Text{
			Content: v.callerGlyph(),
			Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightBold, Color: badgeInk},
		}},
	}
	heading := v.text(v.heading())
	heading.Role = core.RoleHeader
	heading.Style.FontWeight = core.FontWeightSemibold
	heading.Style.FlexGrow = 1
	heading.Style.FlexShrink = core.Shrink(1)
	heading.Style.MinWidth = core.Pt(0)
	if unknown && v.isRoutineAPIGet() {
		heading.Style.Color = p.DangerForeground
	}

	row := core.View{
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0),
		},
		Children: []core.Node{avatar, heading},
	}

	if r.Expires > 0 {
		timer := core.View{
			TestID: "credential.timer",
			StyleFunc: func() core.Style {
				bg := p.Muted
				if v.remaining() <= 30*time.Second {
					bg = p.WarningWash
				}
				return core.Style{
					Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4,
					Padding: core.Symmetric(2, 7), CornerRadius: p.Radii.SM,
					Background: bg, FlexShrink: core.Shrink(0),
				}
			},
			Children: []core.Node{
				core.Icon{SVGFunc: lucide.Clock, StyleFunc: func() core.Style {
					c := p.MutedForeground
					if v.remaining() <= 30*time.Second {
						c = p.WarningForeground
					}
					return core.Style{Width: core.Pt(11), Height: core.Pt(11), Color: c}
				}},
				core.Text{
					ContentFunc: func() string { return nativeui.FormatCountdown(v.remaining()) },
					StyleFunc: func() core.Style {
						c := p.MutedForeground
						if v.remaining() <= 30*time.Second {
							c = p.WarningForeground
						}
						return core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium, Color: c}
					},
				},
			},
		}
		row.Children = append(row.Children, timer)
	}

	guidance := []core.Node{
		core.Text{Content: v.t("helpLabel"), Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightSemibold, Color: p.Foreground}},
	}
	if r.RemoteDeviceName != "" {
		// Always expose the full name even when the pinned title is ellipsized.
		device := v.text(v.t("remoteFrom", "device", r.RemoteDeviceName))
		device.Selectable = core.SelectableOn
		guidance = append(guidance, device, v.hint(v.t("remoteWarning")))
	} else {
		guidance = append(guidance, v.hint(v.t("warning")))
	}
	help := nativeui.HelpPopover(cx, p, nativeui.HelpPopoverProps{
		TestID: "credential.help", Label: v.t("helpLabel"), Content: guidance,
	})
	row.Children = append(row.Children, help)
	return row
}

func (v view) reasonBand() core.View {
	p := v.p
	reasonLabel := core.Text{
		Content: v.t("reason"),
		Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightSemibold, Color: p.MutedForeground, FlexShrink: core.Shrink(0)},
	}
	reasonText := v.text(v.request.Reason)
	reasonText.Selectable = core.SelectableOn
	reasonText.Style.Color = p.Secondary
	reasonText.Style.FlexGrow = 1
	reasonText.Style.FlexShrink = core.Shrink(1)
	reasonText.Style.MinWidth = core.Pt(0)
	return core.View{
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignStart, Gap: 8,
			Padding: core.Symmetric(8, 12), Background: p.Muted,
			Borders: core.Edges{Top: 1}, BorderColor: p.Border, MinWidth: core.Pt(0),
		},
		Children: []core.Node{reasonLabel, reasonText},
	}
}

func (v view) commandCard(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	compact := r.RemoteCommand != nil && cx.Env().Window().Height < 620
	topChildren := core.Group{v.commandHeader()}
	warning := "placeholderWarning"
	if r.IsProcess() {
		topChildren = append(topChildren, v.commandDetails(compact)...)
		warning = "processWarning"
		if r.IsTerminal() {
			warning = "terminalWarning"
			if v.command.IsSudo() {
				warning = "sudoWarning"
				if r.RemoteDeviceName != "" {
					warning = "remoteSudoWarning"
				}
			} else if v.command.Prompt != nil {
				warning = "promptWarning"
			}
		}
	}
	details := core.Style{Padding: core.Symmetric(10, 12), Gap: 7, MinWidth: core.Pt(0)}
	if compact {
		details.Padding, details.Gap = core.Symmetric(6, 12), 4
	}
	card := core.View{
		TestID: "credential.request",
		Style: core.Style{
			MinWidth: core.Pt(0), Background: p.Card, BorderWidth: 1, BorderColor: p.Border,
			CornerRadius: p.Radii.LG, Overflow: core.Hidden,
		},
		Children: []core.Node{
			core.View{Style: details, Children: topChildren},
			v.reasonBand(),
		},
	}
	return core.Group{card, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{
		TestID: "credential.warning", Icon: lucide.TriangleAlert, Body: v.t(warning, "device", r.RemoteDeviceName),
		Tone: nativeui.ToneDanger, Compact: compact,
	})}
}

func (v view) requestDetails(cx *core.Scope) core.Group {
	r, p := v.request, v.p
	nodes := core.Group{v.callerHeader(cx)}
	if v.command != nil {
		// Reflow only the read-only card on resize, preserving field focus.
		return append(nodes, core.Dynamic(v.commandCard))
	}

	// API requests: surface high-risk alerts only when warranted (unknown local
	// process on GET, or non-GET write method) to avoid banner blindness.
	method := r.Method
	if method == "" {
		method = "GET"
	}
	if method == "GET" && r.Agent == "" && r.RemoteDeviceName == "" {
		nodes = append(nodes, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{
			TestID: "credential.unknownAgent", Icon: lucide.TriangleAlert,
			Body: v.t("unknownCallerWarning"), Tone: nativeui.ToneDanger,
		}))
	}

	lockBg, lockInk := p.PositiveWash, p.PositiveForeground
	borderColor := p.Border
	if method != "GET" || r.Agent == "" {
		lockBg, lockInk = p.WarningWash, p.WarningForeground
		if r.Agent == "" && method == "GET" {
			borderColor = p.Danger
		}
	}
	lockBadge := core.View{
		Style: core.Style{
			Width: core.Pt(20), Height: core.Pt(20), CornerRadius: p.Radii.SM,
			Background: lockBg, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			FlexShrink: core.Shrink(0),
		},
		Children: []core.Node{core.Icon{SVGFunc: lucide.Lock, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: lockInk}}},
	}
	host := core.Text{
		Content:    "https://" + r.Host,
		Selectable: core.SelectableOn,
		Style: core.Style{
			FontSize: p.Font.Base, FontWeight: core.FontWeightSemibold, Color: p.Foreground,
			FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
		},
	}
	schemeTone := nativeui.TonePrimary
	if r.Scheme == "fields" {
		schemeTone = nativeui.ToneNeutral
	}
	destination := core.View{
		Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 6},
		Children: []core.Node{nativeui.Badge(p, v.schemeLabel(), schemeTone)},
	}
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
	hostRow := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 7, MinWidth: core.Pt(0)},
		Children: []core.Node{lockBadge, host, destination},
	}
	resource := v.hint(method + " " + r.Resource)
	resource.TestID = "credential.resource"
	resource.Selectable = core.SelectableOn
	resource.Style.Padding = core.Edges{Left: 27}

	topChildren := core.Group{hostRow, resource}
	if r.BodyPreview != "" {
		body := v.text(r.BodyPreview)
		body.TestID, body.Selectable = "credential.body", core.SelectableOn
		topChildren = append(topChildren, nativeui.Divider(p), v.hint(v.t("jsonBody")), body)
	}
	card := core.View{
		TestID: "credential.request",
		Style: core.Style{
			MinWidth: core.Pt(0), Background: p.Card, BorderWidth: 1, BorderColor: borderColor,
			CornerRadius: p.Radii.LG, Overflow: core.Hidden,
		},
		Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(10, 12), Gap: 5, MinWidth: core.Pt(0)}, Children: topChildren},
			v.reasonBand(),
		},
	}
	nodes = append(nodes, card)
	if method != "GET" {
		nodes = append(nodes, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{
			TestID: "credential.warning", Icon: lucide.TriangleAlert,
			Body: v.t("writeWarning", "method", method), Tone: nativeui.ToneDanger,
		}))
	}
	return nodes
}

func (v view) body(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	providers, managers := v.splitSources()
	hasOnePasswordCLI := slices.Contains(providers, "onepassword")

	body := v.requestDetails(cx)
	if r.SwitchAccount && (r.Session != "" || r.RemoteDeviceName != "") {
		warning := v.t("switchAccount")
		if r.RemoteDeviceName != "" {
			warning = v.t("remoteSwitchAccount", "device", r.RemoteDeviceName)
		}
		body = append(body, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{
			TestID: "credential.switchAccount", Icon: lucide.TriangleAlert,
			Body: warning, Tone: nativeui.ToneWarning,
		}))
	}

	// Show what the agent will receive before the first editable field.
	if r.OffersFilteredOutput() {
		body = append(body, nativeui.CheckboxRow(cx, p, nativeui.CheckboxRowProps{
			TestID: "credential.output", Title: v.t("filteredOutput"), Description: v.t("filteredOutputHint"),
			Checked: v.filteredOutput.Get, OnChange: v.filteredOutput.Set, Disabled: v.busy.Get,
		}))
	} else if r.IsProcess() {
		body = append(body, v.hint(v.t("statusOnly")))
	}
	if r.Scheme != "fields" {
		body = append(body, v.authSection(cx, providers, managers, hasOnePasswordCLI))
	}
	if len(r.Fields) > 0 {
		body = append(body, v.fieldsSection(cx, managers, hasOnePasswordCLI))
	}
	if r.IsProcess() && !r.IsTerminal() {
		body = append(body, nativeui.CheckboxRow(cx, p, nativeui.CheckboxRowProps{
			TestID: "credential.trust", Title: v.t("trustProgram"),
			Checked: v.trustProgram.Get, Disabled: v.busy.Get, OnChange: v.trustProgram.Set,
		}))
	}
	return body
}

func (v view) sourceSwitcher(cx *core.Scope, providers []string) core.Node {
	if len(providers) <= 1 {
		return nil
	}
	opts := make([]nativeui.SegmentedOption, 0, len(providers))
	for _, name := range providers {
		label := v.t(name)
		if name == "onepassword" {
			label = v.t("onepasswordShort")
		}
		opts = append(opts, nativeui.SegmentedOption{
			Value: name, Label: label, TestID: "credential.source." + name,
		})
	}
	return nativeui.SegmentedControl(cx, v.p, nativeui.SegmentedControlProps{
		TestID: "credential.sources", Label: v.t("source"),
		Options: opts, Value: v.source.Get, Disabled: v.working, OnChange: v.choose,
	})
}

func (v view) authSection(cx *core.Scope, providers, managers []string, hasOnePasswordCLI bool) core.Node {
	var nodes core.Group
	switcher := v.sourceSwitcher(cx, providers)

	if v.request.Scheme == "basic" {
		userHead := core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8, MinWidth: core.Pt(0)},
			Children: []core.Node{core.Text{
				Content: v.t("username"),
				Style:   core.Style{FontSize: v.p.Font.SM, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			}},
		}
		if switcher != nil {
			userHead.Children = append(userHead.Children, switcher)
			switcher = nil
		}
		userInput := nativeui.TextInput(cx, v.p, core.Input{
			Ref: v.usernameRef, TestID: "credential.username", Label: v.t("username"),
			Value: v.username.Get, Disabled: v.busy.Get,
			Invalid: func() bool { return v.usernameIssue() != credentialbroker.IssueNone },
			OnChange: func(s string) {
				if !v.busy.Get() {
					v.username.Set(s)
					if v.errorKey.Get() == "errors.invalid_input" || v.errorKey.Get() == "remoteAnswerTooLarge" {
						v.errorKey.Set("")
					}
				}
			},
			OnSubmit: func(string) {
				if v.source.Get() == "manual" {
					v.secretRef.Focus()
				} else if next := v.nextFieldRef(-1); next != nil {
					next.Focus()
				}
			},
		})
		nodes = append(nodes, core.View{
			Style: core.Style{Gap: 5, MinWidth: core.Pt(0)},
			Children: []core.Node{
				userHead, userInput,
				v.issueBar(cx, "credential.username", v.usernameIssue, true, nil),
			},
		})
	}

	nodes = append(nodes, core.Dynamic(func(cx *core.Scope) core.Node {
		switch v.source.Get() {
		case "onepassword":
			return v.vaultSection(cx, switcher)
		case "keychain":
			return v.keychainSection(cx, switcher)
		default:
			return v.manualSecretSection(cx, switcher, managers, hasOnePasswordCLI)
		}
	}))
	return nodes
}

func (v view) manualSecretSection(cx *core.Scope, switcher core.Node, managers []string, hasOnePasswordCLI bool) core.Node {
	label := v.t("key")
	if v.request.Scheme == "basic" {
		label = v.t("password")
	}
	head := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8, MinWidth: core.Pt(0)},
		Children: []core.Node{core.Text{
			Content: label,
			Style:   core.Style{FontSize: v.p.Font.SM, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		}},
	}
	if switcher != nil {
		head.Children = append(head.Children, switcher)
	} else if v.request.RemoteDeviceName != "" {
		head.Style.JustifyContent = core.JustifyEnd
		head.Children = append(head.Children, v.hint(v.t("remoteOneTimeEntry")))
	}
	input := nativeui.PasswordInput(cx, v.p, nativeui.PasswordInputProps{
		Ref: v.secretRef, TestID: "credential.secret", Label: label, Placeholder: v.t("enter"),
		Value: v.secret.Get, Disabled: v.busy.Get,
		Invalid: func() bool { return v.secretIssue() != credentialbroker.IssueNone },
		OnChange: func(s string) {
			if !v.busy.Get() {
				v.secret.Set(s)
				if v.errorKey.Get() == "errors.invalid_input" || v.errorKey.Get() == "remoteAnswerTooLarge" {
					v.errorKey.Set("")
				}
			}
		},
		OnSubmit: func(string) {
			if next := v.nextFieldRef(-1); next != nil {
				next.Focus()
			}
		},
		Revealable:   true,
		RevealTestID: "credential.secret.reveal",
		RevealLabel:  v.t("showValue"),
		HideLabel:    v.t("hideValue"),
	})
	group := core.View{
		Style: core.Style{Gap: 5, MinWidth: core.Pt(0)},
		Children: []core.Node{
			head, input,
			v.issueBar(cx, "credential.secret", v.secretIssue, false, v.cleanSecret),
		},
	}
	if strip := v.managerStrip(cx, managers, v.secretRef, hasOnePasswordCLI); strip != nil {
		group.Children = append(group.Children, strip)
	}
	return group
}

func (v view) keychainSection(cx *core.Scope, switcher core.Node) core.Node {
	var group core.Group
	if switcher != nil {
		group = append(group, core.View{
			Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd},
			Children: []core.Node{switcher},
		})
	}
	return append(group, nativeui.RiskCallout(cx, v.p, nativeui.RiskCalloutProps{
		TestID: "credential.keychainHint", Icon: lucide.Key,
		Body: v.t("keychainHint"), Tone: nativeui.TonePrimary,
	}))
}

func (v view) vaultSection(cx *core.Scope, switcher core.Node) core.Node {
	p := v.p
	head := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8, MinWidth: core.Pt(0)},
		Children: []core.Node{core.Text{
			Content: v.t("item"),
			Style:   core.Style{FontSize: p.Font.SM, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		}},
	}
	if switcher != nil {
		head.Children = append(head.Children, switcher)
	}
	children := []core.Node{head}

	children = append(children, core.Dynamic(func(cx *core.Scope) core.Node {
		if v.loading.Get() {
			fallback := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
				TestID: "credential.vault.fallback", Label: v.t("useManual"), Variant: nativeui.Outline,
				OnPress: func() { v.source.Set("manual"); v.loading.Set(false) },
			})
			return core.View{
				Style: core.Style{
					Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8,
					Padding: core.Symmetric(10, 12), CornerRadius: p.Radii.MD,
					Background: p.Muted, BorderWidth: 1, BorderColor: p.Border,
				},
				Children: []core.Node{
					core.Text{
						Content: v.t("onepasswordLoading"),
						Style:   core.Style{FontSize: p.Font.XS, Color: p.Secondary, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					},
					fallback,
				},
			}
		}
		all := v.choices.Get()
		if len(all) == 0 {
			return nil
		}
		box := core.View{
			TestID: "credential.choice",
			Style: core.Style{
				MinWidth: core.Pt(0), Background: p.Card, BorderWidth: 1, BorderColor: p.Border,
				CornerRadius: p.Radii.LG, Overflow: core.Hidden,
			},
		}
		if len(all) > 1 {
			search := core.View{
				Style: core.Style{
					Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6,
					Padding: core.Symmetric(5, 9), Background: p.Muted,
					Borders: core.Edges{Bottom: 1}, BorderColor: p.Border,
				},
				Children: []core.Node{
					core.Icon{SVGFunc: lucide.Search, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: p.MutedForeground}},
					core.Input{
						TestID: "credential.choice.search", Role: core.RoleSearchField,
						Label: v.t("searchItems"), Placeholder: v.t("searchItems"),
						NoAutoCorrect: true, Value: v.filter.Get, Disabled: v.busy.Get,
						OnChange: func(s string) {
							if !v.busy.Get() {
								v.filter.Set(s)
							}
						},
						Style: core.Style{
							FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
							FontSize: p.Font.XS, Color: p.Foreground, Background: core.Transparent,
						},
					},
				},
			}
			box.Children = append(box.Children, search)
		}
		list := core.Dynamic(func(cx *core.Scope) core.Node {
			matched, unlinked := v.filteredChoices()
			if len(matched) == 0 && len(unlinked) == 0 {
				return core.View{
					Style:    core.Style{Padding: core.Symmetric(10, 12)},
					Children: []core.Node{v.hint(v.t("noFilterMatches"))},
				}
			}
			content := core.View{Style: core.Style{Padding: core.All(5), Gap: 3, MinWidth: core.Pt(0)}}
			idx := 0
			addRow := func(c credentialbroker.BrokerChoice) {
				id, pos := c.ID, idx
				idx++
				selected := func() bool { return v.choice.Get() == id }
				sub := c.Vault + " · " + v.t("unlinked")
				if c.Matched {
					sub = c.Vault + " · " + v.t("match")
				}
				label := c.Title + " · " + sub
				row := base.Button{
					TestID:   "credential.choice." + strconv.Itoa(pos),
					Role:     core.RoleOption,
					Label:    label,
					Selected: selected,
					Disabled: v.busy.Get,
					OnPress:  func(core.PressEvent) { v.selectChoice(id) },
					StyleFunc: func() core.Style {
						s := core.Style{
							Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8,
							Padding: core.Symmetric(6, 8), CornerRadius: p.Radii.SM, MinWidth: core.Pt(0),
							Hover:        &core.Style{Background: p.Muted},
							FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
						}
						if selected() {
							if c.Matched {
								s.Background = p.Accent
							} else {
								s.Background = p.WarningWash
							}
						}
						return s
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 1},
							Children: []core.Node{
								core.Text{
									Content: c.Title,
									StyleFunc: func() core.Style {
										color := p.Foreground
										weight := core.FontWeightMedium
										if selected() {
											weight = core.FontWeightSemibold
											if c.Matched {
												color = p.AccentForeground
											} else {
												color = p.WarningForeground
											}
										}
										return core.Style{FontSize: p.Font.XS, FontWeight: weight, Color: color}
									},
								},
								core.Text{
									Content: sub,
									Style:   core.Style{FontSize: p.Font.Micro, Color: p.MutedForeground},
								},
							},
						},
						core.Show{
							When: selected,
							Then: func(*core.Scope) core.Node {
								tone := nativeui.TonePositive
								if !c.Matched {
									tone = nativeui.ToneWarning
								}
								return nativeui.Badge(p, v.t("selected"), tone)
							},
						},
					},
				}
				content.Children = append(content.Children, row)
			}
			if len(matched) > 0 {
				content.Children = append(content.Children, core.Text{
					Content: v.t("matchedGroup", "host", v.request.Host),
					Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightSemibold, Color: p.PositiveForeground, Padding: core.Symmetric(2, 6)},
				})
				for _, c := range matched {
					addRow(c)
				}
			}
			if len(matched) > 0 && len(unlinked) > 0 {
				content.Children = append(content.Children, nativeui.Divider(p))
			}
			if len(unlinked) > 0 {
				content.Children = append(content.Children, core.Text{
					Content: v.t("unlinkedGroup"),
					Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightSemibold, Color: p.MutedForeground, Padding: core.Symmetric(2, 6)},
				})
				for _, c := range unlinked {
					addRow(c)
				}
			}
			return core.Scroll{
				Style:    core.Style{MaxHeight: core.Pt(188), MinWidth: core.Pt(0)},
				Children: []core.Node{content},
			}
		})
		box.Children = append(box.Children, list)

		unlinkedWarn := core.Show{
			When: func() bool {
				c := v.selectedChoice()
				return c != nil && !c.Matched
			},
			Then: func(cx *core.Scope) core.Node {
				return nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{
					TestID: "credential.unlinkedWarning", Icon: lucide.TriangleAlert,
					Body: v.t("unlinkedWarning", "host", v.request.Host), Tone: nativeui.ToneWarning,
				})
			},
		}
		return core.Group{box, unlinkedWarn, v.hint(v.t("itemHint"))}
	}))

	return core.View{Style: core.Style{Gap: 6, MinWidth: core.Pt(0)}, Children: children}
}

func (v view) fieldsSection(cx *core.Scope, managers []string, hasOnePasswordCLI bool) core.Node {
	r, p := v.request, v.p
	var group core.Group
	if r.Scheme != "fields" {
		group = append(group, core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Edges{Top: 2}},
			Children: []core.Node{
				core.Text{
					Content: v.t("additionalFields", "count", strconv.Itoa(len(r.Fields))),
					Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightSemibold, Color: p.MutedForeground, FlexShrink: core.Shrink(0)},
				},
				core.View{Style: core.Style{FlexGrow: 1, Height: core.Pt(1), Background: p.Border}},
			},
		})
	}
	for i, field := range r.Fields {
		delivery := field.Header
		if i < len(r.BodyPaths) && r.BodyPaths[i] != "" {
			delivery = "JSON · " + r.BodyPaths[i]
		}
		if v.command != nil {
			dest := v.command.Destinations[i]
			delivery = v.t("toPlaceholder")
			switch dest.Kind {
			case agentinput.Argument:
				delivery = v.t("toArgument", "position", strconv.Itoa(dest.Position))
			case agentinput.Stdin:
				delivery = v.t("toStdin", "position", strconv.Itoa(dest.Position))
			case agentinput.Prompt:
				delivery = v.t("toPrompt")
				if v.command.IsSudo() {
					field.Label = v.t("password")
				}
				if v.command.Prompt.Via == agentinput.Askpass {
					delivery = v.t("toAskpass")
				}
			}
			if !r.IsProcess() {
				delivery = field.ID + " · " + delivery
			}
		}
		if r.IsProtected(i) {
			source := v.t("protectedSource")
			if r.RemoteDeviceName != "" {
				source = v.t("remoteProtectedSource", "device", r.RemoteDeviceName)
			}
			group = append(group, nativeui.DetailCard(p, "credential.protected."+strconv.Itoa(i),
				v.text(field.Label), v.destination(field, delivery), v.hint(source)))
			continue
		}
		group = append(group, v.fieldInput(cx, i, field, delivery))
	}
	if r.Scheme == "fields" {
		if target := v.firstSecretFieldRef(); target != nil {
			if strip := v.managerStrip(cx, managers, target, hasOnePasswordCLI); strip != nil {
				group = append(group, strip)
			}
		}
	}
	return group
}

func (v view) fieldInput(cx *core.Scope, index int, field credentialbroker.InputField, delivery string) core.Node {
	id := "credential.field." + strconv.Itoa(index)
	value := v.values[index]
	ref := v.fieldRefs[index]
	change := func(s string) {
		if !v.busy.Get() {
			value.Set(s)
			if v.errorKey.Get() == "errors.invalid_input" || v.errorKey.Get() == "remoteAnswerTooLarge" {
				v.errorKey.Set("")
			}
		}
	}
	advance := func(string) {
		if next := v.nextFieldRef(index); next != nil {
			next.Focus()
		}
	}
	invalid := func() bool { return v.fieldIssue(index) != credentialbroker.IssueNone }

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
			Value: value.Get, OnChange: change, OnSubmit: advance, Disabled: v.busy.Get, Invalid: invalid,
			Revealable: true, RevealTestID: id + ".reveal",
			RevealLabel: v.t("showValue"), HideLabel: v.t("hideValue"),
		})
	default:
		input := core.Input{
			Ref: ref, TestID: id, Label: field.Label, Value: value.Get,
			OnChange: change, OnSubmit: advance, Disabled: v.busy.Get, Invalid: invalid,
		}
		if field.Type == "number" {
			input.KeyboardType = core.KeyboardDecimal
		}
		control = nativeui.TextInput(cx, v.p, input)
	}

	r := v.request
	label := v.text(field.Label)
	label.Style.FontWeight = core.FontWeightMedium
	head := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 6, MinWidth: core.Pt(0)},
	}
	var detail core.Node
	switch {
	case r.RemoteDeviceName != "" && len(r.Fields) == 1 && v.inlineStdin():
		// The card already shows the only field's exact stdin position.
		label.Content = ""
		label.Spans = []core.Span{{Content: field.Label + "  "}, nativeui.Mark(v.p, "{"+field.ID+"}")}
		label.Style.FlexGrow, label.Style.FlexShrink = 1, core.Shrink(1)
		head.Style.JustifyContent = core.JustifyEnd
		detail = v.hint(v.t("remoteOneTimeEntry"))
	case r.IsProcess() || r.Method != "" && field.ID != "":
		detail = v.destination(field, delivery)
	case delivery != "":
		detail = nativeui.Badge(v.p, delivery, nativeui.ToneNeutral)
	}
	head.Children = []core.Node{label}
	if detail != nil {
		head.Children = append(head.Children, detail)
	}
	children := []core.Node{head}
	if field.Hint != "" {
		children = append(children, v.hint(field.Hint))
	}
	children = append(children, control)
	children = append(children, v.issueBar(cx, id, func() credentialbroker.InputIssue { return v.fieldIssue(index) }, false, func() { v.cleanField(index) }))
	return core.View{Style: core.Style{Gap: 4, MinWidth: core.Pt(0)}, Children: children}
}

func (v view) issueText(issue credentialbroker.InputIssue, isUsername bool) string {
	if isUsername && issue == credentialbroker.IssueInvalidChars {
		return v.t("issues.username_chars")
	}
	return v.t("issues." + string(issue))
}

func (v view) issueBar(cx *core.Scope, id string, get func() credentialbroker.InputIssue, isUsername bool, fix func()) core.Node {
	p := v.p
	return core.Dynamic(func(cx *core.Scope) core.Node {
		issue := get()
		if issue == credentialbroker.IssueNone {
			return nil
		}
		fixable := fix != nil && issue.CanFix()
		bg, ink, icon := p.DangerWash, p.DangerForeground, lucide.CircleX
		if fixable {
			bg, ink, icon = p.WarningWash, p.WarningForeground, lucide.TriangleAlert
		}
		row := core.View{
			TestID: id + ".issue", Role: core.RoleAlert,
			Style: core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6,
				Padding: core.Symmetric(5, 8), CornerRadius: p.Radii.SM, Background: bg, MinWidth: core.Pt(0),
			},
			Children: []core.Node{
				core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: ink, FlexShrink: core.Shrink(0)}},
				core.Text{
					Content: v.issueText(issue, isUsername),
					Style:   core.Style{FontSize: p.Font.Micro, Color: ink, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				},
			},
		}
		if fixable {
			btn := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
				TestID: id + ".fix", Label: v.t("cleanAction"), Variant: nativeui.Outline, OnPress: fix,
			})
			btn.Disabled = v.busy.Get
			btn.Style.MinHeight = core.Pt(22)
			btn.Style.Padding = core.Symmetric(2, 7)
			row.Children = append(row.Children, btn)
		}
		return row
	})
}

func (v view) managerName(name string, hasOnePasswordCLI bool) string {
	if name == "Passwords" {
		return v.t("passwords")
	}
	if name == "1Password" && hasOnePasswordCLI {
		return v.t("onepasswordApp")
	}
	return name
}

func (v view) managerStrip(cx *core.Scope, managers []string, target *core.Ref, hasOnePasswordCLI bool) core.Node {
	if len(managers) == 0 || target == nil {
		return nil
	}
	row := core.View{
		Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6, AlignItems: core.AlignCenter},
		Children: []core.Node{v.hint(v.t("open"))},
	}
	for i, name := range managers {
		appName := name
		b := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{
			TestID: "credential.manager." + strconv.Itoa(i), Label: v.managerName(appName, hasOnePasswordCLI),
			Variant: nativeui.Outline, Icon: lucide.ArrowUpRight,
			OnPress: func() { v.openManager(appName, target) },
		})
		b.Disabled = v.working
		b.Style.MinHeight = core.Pt(24)
		b.Style.Padding = core.Symmetric(2, 7)
		row.Children = append(row.Children, b)
	}
	status := core.Dynamic(func(*core.Scope) core.Node {
		if v.loading.Get() {
			return v.hint(prefs.T(v.locale, "common.loading"))
		}
		if name := v.opened.Get(); name != "" {
			return v.hint(v.t("opened", "name", v.managerName(name, hasOnePasswordCLI)))
		}
		return nil
	})
	return core.Group{row, status}
}

func (v view) footer(cx *core.Scope) core.Node {
	r, p := v.request, v.p
	var rows core.Group

	if v.canRemember() {
		path, key := v.reusePathAndKey()
		scopeDesc := v.t(key, "path", path)
		scopeBadge := core.View{
			Tooltip: nativeui.Tooltip(p, "GET "+path),
			Style: core.Style{
				AlignSelf: core.AlignCenter, Padding: core.Symmetric(2, 6), CornerRadius: p.Radii.SM,
				Background: p.Card, BorderWidth: 1, BorderColor: p.Border,
				FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pt(180),
			},
			Children: []core.Node{core.Text{
				Content: "GET " + path, MaxLines: 1,
				Style: core.Style{Color: p.MutedForeground, FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			}},
		}
		chk := base.Checkbox{
			TestID: "credential.remember", Label: v.t("reuseShort"), Hint: r.Session + "\n" + scopeDesc,
			Checked: v.remember.Get, Disabled: v.busy.Get, OnChange: v.remember.Set,
			Style: core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, Gap: 7,
				FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
				CornerRadius: p.Radii.SM,
				Disabled:     &core.Style{Opacity: core.Alpha(.45)},
				FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
			},
			IndicatorStyle: core.Style{
				Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.Shrink(0), CornerRadius: p.Radii.SM,
				AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, BorderWidth: 1, BorderColor: p.Secondary,
				Checked: &core.Style{Background: p.PrimaryFill, BorderColor: p.PrimaryFill},
			},
			Indicator: core.Show{When: v.remember.Get, Then: func(*core.Scope) core.Node {
				return core.Icon{SVGFunc: lucide.Check, Style: core.Style{Color: p.PrimaryFillForeground, FontSize: p.Font.XS}}
			}},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						core.Text{Content: v.t("reuseShort"), MaxLines: 1, Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightMedium, Color: p.Foreground, FlexShrink: core.Shrink(0)}},
						scopeBadge,
					},
				},
			},
		}
		scopePopover := nativeui.HelpPopover(cx, p, nativeui.HelpPopoverProps{
			TestID: "credential.scopeInfo", Label: v.t("scopeInfoLabel"), Icon: lucide.Info, Placement: core.PlaceTop,
			Content: []core.Node{
				core.Text{Content: r.Session, Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightSemibold, Color: p.Foreground}},
				v.hint(scopeDesc),
				v.hint(v.t("rememberWarning")),
			},
		})
		reuseBar := core.View{
			Style: core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6,
				Padding: core.Symmetric(6, 8), CornerRadius: p.Radii.MD, Background: p.Muted, MinWidth: core.Pt(0),
			},
			Children: []core.Node{chk, scopePopover},
		}
		rows = append(rows, reuseBar, core.Show{
			When: v.remember.Get,
			Then: func(*core.Scope) core.Node {
				return core.Text{
					TestID:  "credential.rememberWarning",
					Content: v.t("reuseCompactNote"),
					Style:   core.Style{FontSize: p.Font.Micro, Color: p.MutedForeground, LineHeightMultiple: 1.35},
				}
			},
		})
	}

	message := core.Show{When: func() bool { return v.errorKey.Get() != "" }, Then: func(*core.Scope) core.Node {
		line := v.hint("")
		line.TestID, line.Style.Color, line.Role = "credential.error", p.DangerForeground, core.RoleAlert
		line.ContentFunc = func() string { return v.t(v.errorKey.Get()) }
		return line
	}}
	rows = append(rows, message)

	pledge := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5, FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{
			core.Icon{SVGFunc: lucide.ShieldCheck, StyleFunc: func() core.Style {
				c := p.MutedForeground
				if r.Expires > 0 && v.remaining() <= 30*time.Second {
					c = p.WarningForeground
				}
				return core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: c, FlexShrink: core.Shrink(0)}
			}},
			core.Text{
				MaxLines: 2,
				ContentFunc: func() string {
					if r.Expires > 0 {
						if rem := v.remaining(); rem <= 30*time.Second {
							return v.t("expiringSoon", "time", nativeui.FormatCountdown(rem))
						}
					}
					if r.Input != nil {
						return v.t("pledgeLocal")
					}
					return v.t("pledge", "host", r.Host)
				},
				StyleFunc: func() core.Style {
					c := p.MutedForeground
					if r.Expires > 0 && v.remaining() <= 30*time.Second {
						c = p.WarningForeground
					}
					return core.Style{FontSize: p.Font.Micro, Color: c, FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
				},
			},
		},
	}

	deny := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
		TestID: "credential.deny", Label: v.t("deny"), Variant: nativeui.Outline, OnPress: func() { v.submit(false) },
	})
	deny.Disabled = v.busy.Get
	allow := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
		TestID: "credential.allow", Variant: nativeui.Primary, OnPress: func() { v.submit(true) },
		LabelFunc: func() string {
			if r.Method != "" {
				return v.t("sendOnce", "method", r.Method)
			}
			if r.IsTerminal() {
				if v.command.Prompt != nil {
					return v.t("fillOnce")
				}
				return v.t("fillAndRun")
			}
			if r.IsProcess() {
				return v.t("runOnce")
			}
			if r.Input != nil {
				return v.t("createPlaceholder")
			}
			if v.remember.Get() {
				return v.t("allow15")
			}
			if v.source.Get() == "onepassword" {
				return v.t("allowVault")
			}
			return v.t("allow")
		},
	})
	allow.Disabled, allow.Busy = v.cannotApprove, v.busy.Get

	actions := core.View{
		Style:    core.Style{Direction: core.Row, Gap: 8, FlexShrink: core.Shrink(0)},
		Children: []core.Node{deny, allow},
	}
	if r.RemoteDeviceName != "" {
		dismiss := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
			TestID: "credential.dismiss", Label: v.t("remoteDismiss"), Variant: nativeui.Ghost,
			OnPress: v.dismiss,
		})
		dismiss.Disabled = v.busy.Get
		actions.Style.FlexGrow, actions.Style.JustifyContent = 1, core.JustifyEnd
		return append(rows, core.View{
			Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8},
			Children: []core.Node{dismiss, actions},
		})
	}
	rows = append(rows, core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, MinWidth: core.Pt(0)},
		Children: []core.Node{pledge, actions},
	})
	return rows
}
