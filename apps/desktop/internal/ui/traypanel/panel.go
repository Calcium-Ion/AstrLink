package traypanel

import (
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type appearance struct {
	nativeui.Palette
	locale prefs.Locale
}

func (a appearance) t(key string, vars ...string) string {
	return prefs.T(a.locale, key, vars...)
}

func (a appearance) plural(key string, count int) string {
	if count == 1 && a.locale == prefs.LocaleEn {
		key += "_one"
	} else {
		key += "_other"
	}
	return a.t(key, "count", strconv.Itoa(count))
}

type panel struct {
	model    *core.Signal[*Model]
	look     *core.Memo[appearance]
	expanded *core.Signal[bool]
	now      *core.Signal[time.Time]
	actions  Actions
}

func snapshot(m *Model) *Model {
	if m == nil {
		return &Model{Phase: PhaseUnavailable}
	}
	return m
}

func newPanel(cx *core.Scope, initial *Model, actions Actions) panel {
	v := panel{model: core.NewSignal(cx, snapshot(initial)), expanded: core.NewSignal(cx, false), now: core.NewSignal(cx, cx.WallTime()), actions: actions}
	v.look = core.NewMemo(cx, func() appearance {
		m := v.model.Get()
		dark := m.ThemePref == prefs.ThemeDark || (m.ThemePref != prefs.ThemeLight && cx.Env().Dark())
		locale := m.Locale
		if locale == "" {
			locale = prefs.LocaleEn
		}
		return appearance{nativeui.Theme(dark), locale}
	})
	v.clock(cx)
	cx.OnBackPress(func() bool {
		if actions.Close != nil {
			actions.Close()
		}
		return true
	})
	return v
}

// Mount binds goroutine-safe submitters. Posted work and timers belong to the
// surface scope, so late updates after the surface closes have no effect.
func Mount(cx *core.Scope, initial *Model, actions Actions, bind func(update func(*Model), reset func())) core.Node {
	v := newPanel(cx, initial, actions)
	scroll := &core.Ref{}
	if bind != nil {
		bind(func(m *Model) { cx.Post(func() { v.model.Set(snapshot(m)); v.syncNow(cx) }) },
			func() {
				cx.Post(func() { v.expanded.Set(false); v.syncNow(cx); scroll.ScrollTo(core.Point{}, false) })
			})
	}
	body := core.View{TestID: "tray.body", Children: []core.Node{
		v.gateway(cx), v.region(hasNotices, v.notices), v.grants(cx),
		core.Show{When: func() bool { return v.model.Get().Phase == PhaseReady }, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				v.region(func(m *Model) bool { return m.ShowUsage }, v.usage),
				v.region(func(m *Model) bool { return m.ShowPrivacy && m.Privacy != nil }, v.privacy),
				v.plans(cx, false),
			}
		}},
	}}
	return core.View{
		TestID: "tray.root", Role: core.RoleRegion, LabelFunc: func() string { return v.look.Get().t("tray.panelLabel") },
		StyleFunc: v.cardStyle(cx),
		Children: []core.Node{
			v.header(cx),
			core.Scroll{Ref: scroll, TestID: "tray.scroll", AnchorContent: true,
				Style:    core.Style{MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				Children: []core.Node{body}},
			v.footer(cx),
		},
	}
}

func (v panel) cardStyle(cx *core.Scope) func() core.Style {
	return func() core.Style {
		p, m := v.look.Get(), v.model.Get()
		height := m.MaxHeight
		if height <= 0 {
			height = 720
		}
		bg := p.Popover
		if m.UseMaterial {
			bg = p.CardTranslucent
		}
		return core.Style{
			Width: core.Pt(m.width(cx)), MaxHeight: core.Pt(core.Points(height)),
			Background: bg, Color: p.Foreground, Language: string(p.locale),
			BorderColor: p.Border, BorderWidth: 1, CornerRadius: p.Radii.XL, Overflow: core.Hidden,
		}
	}
}

// Only visibility and appearance replace a section. Bind changing data
// inside it so refreshes keep the currently focused button mounted.
func (v panel) region(visible func(*Model) bool, build func(*core.Scope, appearance) core.Node) core.Node {
	return core.Show{
		When: func() bool { return visible(v.model.Get()) },
		Then: func(*core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node { return build(cx, v.look.Get()) })
		},
	}
}

func timePtrEqual(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

func (m *Model) width(cx *core.Scope) core.Points {
	if m.MaxWidth <= 0 {
		return 360
	}
	scale := min(3, max(1, cx.Env().FontScale()))
	return min(core.Points(m.MaxWidth), 360*core.Points(scale))
}

func clockRunning(cx *core.Scope) bool {
	window := cx.CurrentWindow()
	return (window == nil || window.Visible()) && cx.Env().Lifecycle() != core.LifecycleBackground
}

// Model updates may arrive while a retained panel is hidden or backgrounded.
func (v panel) syncNow(cx *core.Scope) {
	if clockRunning(cx) {
		v.now.Set(cx.WallTime())
	}
}

// Each run owns its timer. Hiding a retained panel disposes that run, and
// showing it seeds a fresh time before scheduling the next tick.
func (v panel) clock(cx *core.Scope) {
	running := core.NewMemo(cx, func() bool { return clockRunning(cx) })
	cx.Effect(func() {
		if running.Get() {
			v.now.Set(cx.WallTime())
		}
	})
	cx.Effect(func() {
		if !running.Get() {
			return
		}
		now := v.now.Get()
		m := v.model.Get()
		interval := 30 * time.Second
		if p := m.PendingCredential; p != nil && p.ExpiresAt != nil && p.ExpiresAt.After(now) {
			interval = min(interval, time.Second, p.ExpiresAt.Sub(now))
		}
		for _, g := range m.RawGrants {
			if g.ExpiresAt != nil && g.ExpiresAt.After(now) {
				interval = min(interval, time.Second, g.ExpiresAt.Sub(now))
			}
		}
		if interval > time.Second && m.DigestAt == nil && !m.ShowPlans && !m.ShowUsage && m.PendingCredential == nil {
			return
		}
		cx.AfterFunc(interval, func() { v.syncNow(cx) })
	})
}

func section(p nativeui.Palette, id string, nodes ...core.Node) core.View {
	return core.View{TestID: id, Style: core.Style{Borders: core.Edges{Top: 1}, BorderColor: p.Border, Gap: 8, Padding: core.Symmetric(12, 16)}, Children: nodes}
}

func row(gap core.Points, nodes ...core.Node) core.View {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: gap}, Children: nodes}
}

func line(text string, size core.Points, color core.Color) core.Text {
	return core.Text{Content: text, Style: core.Style{FontSize: size, Color: color, LineHeightMultiple: 1.45}}
}

func flexible() core.Style {
	return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
}
