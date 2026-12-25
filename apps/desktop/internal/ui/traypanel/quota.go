package traypanel

import (
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// QuotaModel describes the last successful read. A zero ReadAt means no
// result yet, distinct from an authoritative empty service list.
type QuotaModel struct {
	Phase              Phase
	Locale             prefs.Locale
	ThemePref          prefs.ThemePreference
	QuotaRemainingMode bool
	Plans              []PlanService
	ReadAt             time.Time
	Refreshing         bool
	UseMaterial        bool
}

type QuotaActions struct {
	Close, Refresh, OpenMain func()
}

func (q *QuotaModel) fitted(cx *core.Scope) *Model {
	if q == nil {
		q = &QuotaModel{}
	}
	scale := min(3, max(1, float64(cx.Env().FontScale())))
	m := &Model{
		Locale: q.Locale, ThemePref: q.ThemePref, QuotaRemainingMode: q.QuotaRemainingMode,
		Phase: q.Phase, Refreshing: q.Refreshing, MaxWidth: 340 * scale, MaxHeight: 720 * scale,
		UseMaterial: q.UseMaterial && cx.Env().OS() != core.OSLinux && cx.Env().WindowMaterial() != desktop.WindowMaterialNone,
	}
	if !q.ReadAt.IsZero() {
		m.DigestAt = &q.ReadAt
		m.Plans, m.ShowPlans = q.Plans, len(q.Plans) > 0
	}
	display := cx.Env().Display()
	if display.ID == "" {
		for _, d := range cx.Env().Displays() {
			if d.Main || display.ID == "" {
				display = d
			}
		}
	}
	work := display.VisibleFrame.Size
	if work.Width <= 0 || work.Height <= 0 {
		work = display.Frame.Size
	}
	if work.Width > 0 {
		m.MaxWidth = min(m.MaxWidth, max(1, float64(work.Width)-16))
	}
	if work.Height > 0 {
		m.MaxHeight = min(m.MaxHeight, max(1, float64(work.Height)-16))
	}
	return m
}

// MountQuota shares the tray's visible-only clock and plan rendering. Its
// scroll position and controls survive data updates.
func MountQuota(cx *core.Scope, initial *QuotaModel, actions QuotaActions, bind func(update func(*QuotaModel), reset func())) core.View {
	source := core.NewSignal(cx, initial)
	v := newPanel(cx, initial.fitted(cx), Actions{Close: actions.Close, Refresh: actions.Refresh, OpenMain: actions.OpenMain})
	cx.Effect(func() { v.model.Set(source.Get().fitted(cx)) })
	scroll := &core.Ref{}
	if bind != nil {
		bind(func(m *QuotaModel) {
			cx.Post(func() { source.Set(m); v.syncNow(cx) })
		}, func() {
			cx.Post(func() { v.syncNow(cx); scroll.ScrollTo(core.Point{}, false) })
		})
	}
	return core.View{
		TestID: "quota.root", Role: core.RoleRegion, LabelFunc: func() string { return v.look.Get().t("tray.quotaTitle") },
		StyleFunc: v.cardStyle(cx),
		Children: []core.Node{
			v.quotaHeader(cx),
			core.Scroll{TestID: "quota.scroll", Ref: scroll, AnchorContent: true,
				Style: core.Style{MinHeight: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)},
				Children: []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(10, 16), Gap: 4, MinHeight: core.Pt(80)},
					Children: []core.Node{v.quotaStatus(), v.plans(cx, true)}}}},
		},
	}
}

func (v panel) quotaHeader(cx *core.Scope) core.Node {
	heading := core.Dynamic(func(*core.Scope) core.Node {
		a := v.look.Get()
		title := line(a.t("tray.quotaTitle"), a.Font.Base, a.Foreground)
		title.TestID = "quota.title"
		title.Style.FontWeight = core.FontWeightSemibold
		title.Style.FlexShrink = core.Shrink(1)
		title.MaxLines = 1
		badge := nativeui.BadgeFunc(a.Palette, func() string {
			return a.mode(v.model.Get().QuotaRemainingMode)
		}, TonePrimary)
		badge.Style.AlignSelf = core.AlignCenter
		badge.TestID = "quota.mode"
		r := row(6, title, badge)
		r.Style = r.Style.Merge(flexible())
		return r
	})

	// Keep the keyboard stops mounted while their palette and labels change.
	button := func(key string, build func(nativeui.Palette) base.Button) base.Button {
		b := build(v.look.Get().Palette)
		b.Style = core.Style{}
		b.StyleFunc = func() core.Style { return build(v.look.Get().Palette).Style }
		b.LabelFunc = func() string { return v.look.Get().t(key) }
		b.Tooltip = core.Dynamic(func(*core.Scope) core.Node {
			a := v.look.Get()
			return nativeui.Tooltip(a.Palette, a.t(key))
		})
		return b
	}
	refresh := button("tray.refresh", func(p nativeui.Palette) base.Button {
		return nativeui.IconButton(cx, p, nativeui.IconButtonProps{
			TestID: "quota.refresh", Icon: lucide.RefreshCw, OnPress: v.actions.Refresh,
		})
	})
	refresh.Disabled = func() bool {
		m := v.model.Get()
		return m.Refreshing || m.Phase != PhaseReady
	}
	open := button("tray.open", func(p nativeui.Palette) base.Button {
		return nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
			TestID: "quota.open", LabelFunc: func() string { return v.look.Get().t("tray.quotaOpen") },
			Variant: nativeui.Ghost, Icon: lucide.ArrowUpRight, OnPress: v.actions.OpenMain,
		})
	})
	closeButton := button("common.close", func(p nativeui.Palette) base.Button {
		return nativeui.IconButton(cx, p, nativeui.IconButtonProps{
			TestID: "quota.close", Icon: lucide.X, OnPress: v.actions.Close,
		})
	})
	buttons := row(2, refresh, open, closeButton)
	buttons.Desktop.WindowDrag = core.WindowDragOff
	header := row(4, heading, buttons)
	header.TestID = "quota.header"
	header.Desktop.WindowDrag = core.WindowDragOn
	header.Style = header.Style.Merge(core.Style{
		Padding: core.Edges{Top: 7, Bottom: 7, Left: 16, Right: 8},
		Borders: core.Edges{Bottom: 1}, FlexShrink: core.Shrink(0),
	})
	header.StyleFunc = func() core.Style { return core.Style{BorderColor: v.look.Get().Border} }
	return header
}

func (v panel) quotaStatus() core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		a, m := v.look.Get(), v.model.Get()
		at := m.DigestAt
		if at == nil {
			message := line(a.t("tray.quotaUnread"), a.Font.XS, a.MutedForeground)
			message.TestID = "quota.unread"
			return message
		}
		age := v.now.Get().Sub(*at)
		key, color := "tray.updatedAgo", a.MutedForeground
		if age > 10*time.Minute {
			key, color = "tray.quotaStale", a.WarningForeground
		}
		label := line(a.t(key, "ago", a.ago(age)), a.Font.XS, color)
		label.TestID = "quota.updated"
		label.Style = label.Style.Merge(flexible())
		status := row(4, label)
		status.Tooltip = nativeui.Tooltip(a.Palette, nativeui.FormatLocalDateTime(a.locale, *at))
		if !m.ShowPlans {
			empty := line(a.t("tray.quotaEmpty"), a.Font.SM, a.Foreground)
			empty.TestID = "quota.empty"
			return core.Group{status, empty}
		}
		for _, plan := range m.Plans {
			for _, window := range plan.Windows {
				if window.ResetAt != nil {
					status.Children = append(status.Children, line(a.t("tray.quotaResetColumn"), a.Font.Micro, a.MutedForeground))
					return status
				}
			}
		}
		return status
	})
}
