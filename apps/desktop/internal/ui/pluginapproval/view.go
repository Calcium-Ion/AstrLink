package pluginapproval

import (
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type Actions struct {
	Close          func()
	Decide         func(id string, approve bool, kept *[]string)
	OpenRepository func(url string)
}

type view struct {
	model     *core.Signal[*Model]
	unchecked *core.Signal[map[string]bool]
	busy      *core.Signal[bool]
	actions   Actions
}

type appearance struct {
	nativeui.Palette
	locale prefs.Locale
}

func (p appearance) t(key string, args ...string) string {
	return prefs.T(p.locale, "plugins."+key, args...)
}

func (p appearance) lookup(prefix, name, fallback string, args ...string) string {
	key := prefix + "." + name
	if s := p.t(key, args...); s != "plugins."+key {
		return s
	}
	return fallback
}

// Bound plugin-authored prose before handing it to text layout.
func plain(s string) string {
	const limit = 8192
	if len(s) > limit {
		n := limit
		for !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return '�'
		}
		return r
	}, s)
}

func (p appearance) text(s string) core.Text {
	return core.Text{Content: plain(s), Style: core.Style{FontSize: p.Font.SM, LineHeightMultiple: 1.35}}
}

func (p appearance) group(cx *core.Scope, id, title string, body ...core.Node) core.Node {
	return nativeui.DetailCard(p.Palette, id, append([]core.Node{nativeui.SectionHeader(cx, p.Palette, title, nil)}, body...)...)
}

func (p appearance) risk(cx *core.Scope, id string, risks ...string) core.Node {
	return nativeui.RiskCallout(cx, p.Palette, nativeui.RiskCalloutProps{TestID: id, Title: p.t("install.groups.risks"), Body: strings.Join(risks, "\n"), Tone: nativeui.ToneDanger})
}

func (p appearance) avatar(m *Model) core.Node {
	if m == nil || m.Approval == nil {
		return nil
	}
	if m.icon != nil {
		return core.Image{Source: core.ImageSource{Pixels: m.icon}, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), FlexShrink: core.Shrink(0), Background: nativeui.Theme(false).Card, CornerRadius: p.Radii.SM}}
	}
	label := strings.TrimSpace(m.Approval.Name)
	if r := m.Approval.Install; r != nil && r.Task != nil {
		if name, ok := strings.CutPrefix(r.Task.Icon, "text:"); ok && strings.TrimSpace(name) != "" {
			label = strings.TrimSpace(name)
		}
	}
	letters := []rune(plain(label))
	return nativeui.Badge(p.Palette, strings.ToUpper(string(letters[:min(2, len(letters))])), nativeui.TonePrimary)
}

func idOf(m *Model) string {
	if m == nil {
		return ""
	}
	return m.ID
}

// Mount owns all interaction state. Worker updates enter through the scope,
// which drops queued work on disposal.
func Mount(cx *core.Scope, initial *Model, actions Actions, bind func(update func(*Model), reset func())) core.Node {
	v := view{
		model:     core.NewSignal(cx, initial),
		busy:      core.NewSignal(cx, false),
		unchecked: core.NewSignalFunc(cx, map[string]bool{}, maps.Equal[map[string]bool, map[string]bool]),
		actions:   actions,
	}
	scroll := &core.Ref{}
	cx.OnBackPress(func() bool {
		if actions.Close != nil {
			actions.Close()
		}
		return true
	})
	if bind != nil {
		bind(func(next *Model) {
			cx.Post(func() {
				previous := v.model.Get()
				if idOf(next) != idOf(previous) {
					v.unchecked.Set(map[string]bool{})
					v.busy.Set(false)
					scroll.ScrollTo(core.Point{}, false)
				} else if next != nil && previous != nil && next.Failures > previous.Failures {
					v.busy.Set(false)
				}
				v.model.Set(next)
			})
		}, func() { cx.Post(func() { scroll.ScrollTo(core.Point{}, false) }) })
	}
	// Detail enrichment must not remount the focused decision or checkbox.
	frame := core.NewMemo(cx, func() Model {
		if m := v.model.Get(); m != nil {
			snapshot := *m
			snapshot.detail = nil
			snapshot.icon = nil
			return snapshot
		}
		return Model{}
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		m := frame.Get()
		locale := m.Locale
		if locale == "" {
			locale = prefs.LocaleEn
		}
		p := appearance{nativeui.Theme(m.ThemePref == prefs.ThemeDark || m.ThemePref != prefs.ThemeLight && cx.Env().Dark()), locale}
		props := nativeui.WindowScaffoldProps{TestID: "plugin.root", Label: prefs.T(locale, "host.window.pluginApproval"), Palette: p.Palette, Locale: locale, ScrollRef: scroll}
		switch {
		case m.Approval == nil && m.ID == "":
			props.Body = core.Dynamic(func(*core.Scope) core.Node {
				if v.model.Get() == nil {
					return p.text(p.t("approval.loading"))
				}
				return p.text(p.t("approval.nothing"))
			})
		case m.Approval == nil:
			props.Body = p.risk(cx, "plugin.invalid", p.t("detailFailed"))
			props.Footer = v.footer(cx, p, m, p.t("approval.confirm"))
		default:
			title, confirm := p.labels(m)
			heading := p.text(title)
			heading.Role = core.RoleHeader
			heading.MaxLines = 2
			heading.Style.FontWeight = core.FontWeightSemibold
			heading.Style.FlexShrink = core.Shrink(1)
			header := core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}}
			if m.Approval.Install == nil {
				header.Children = append(header.Children, core.Dynamic(func(*core.Scope) core.Node { return p.avatar(v.model.Get()) }))
				props.Body = v.summary(cx, p, m)
			} else {
				props.Body = v.install(cx, p, m)
			}
			header.Children = append(header.Children, heading)
			props.Header = header
			props.Footer = v.footer(cx, p, m, confirm)
		}
		return nativeui.WindowScaffold(cx, props)
	})
}

func (v view) footer(cx *core.Scope, p appearance, m Model, confirm string) core.Node {
	button := func(id, label string, variant nativeui.Variant, approve bool) core.Node {
		disabled := func() bool { return v.busy.Get() || approve && m.Approval == nil }
		b := nativeui.ActionButton(cx, p.Palette, nativeui.ActionButtonProps{TestID: id, Label: label, Variant: variant, OnPress: func() {
			if disabled() || v.actions.Decide == nil || idOf(v.model.Get()) != m.ID {
				return
			}
			var grants *[]string
			if approve && m.Approval.Install == nil {
				kept := []string{}
				for _, cap := range m.Approval.AddedCapabilities {
					if !v.unchecked.Get()[cap] {
						kept = append(kept, cap)
					}
				}
				grants = &kept
			}
			v.busy.Set(true)
			v.actions.Decide(m.ID, approve, grants)
		}})
		b.Disabled = disabled
		return b
	}
	var nodes core.Group
	if m.Failures > 0 {
		nodes = append(nodes, nativeui.NoticeRow(cx, p.Palette, nativeui.NoticeProps{TestID: "plugin.error", Tone: nativeui.ToneDanger, Text: p.t("saveFailed")}))
	}
	return append(nodes, core.View{Style: core.Style{Direction: core.Row, Gap: 8, JustifyContent: core.JustifyEnd}, Children: []core.Node{
		button("plugin.deny", p.t("approval.deny"), nativeui.Outline, false),
		button("plugin.confirm", confirm, nativeui.Primary, true),
	}})
}

func isUpdate(m Model) bool {
	r := m.Approval.Install
	return r != nil && r.Replaces != nil && r.Replaces.Origin == "source" && r.Replaces.Repository == r.Source.Repository
}

func (p appearance) labels(m Model) (string, string) {
	a := m.Approval
	title, action := "approval.grantTitle", "approval.confirm"
	switch {
	case a.Rollback:
		title, action = "install.rollbackTitle", "install.rollbackTo"
	case isUpdate(m):
		title, action = "install.updateTitle", "install.update"
	case a.Install != nil:
		title, action = "install.installTitle", "install.install"
	case a.Enable:
		title, action = "approval.enableTitle", "approval.confirmEnable"
	}
	return p.t(title, "name", plain(a.Name)), p.t(action)
}
