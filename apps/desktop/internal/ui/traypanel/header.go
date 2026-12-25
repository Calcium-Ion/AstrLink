package traypanel

import (
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

func (v panel) header(cx *core.Scope) core.Node {
	statusState := core.NewMemoFunc(cx, v.model.Get, func(a, b *Model) bool {
		return a.Phase == b.Phase && a.StatusText == b.StatusText && a.StatusTone == b.StatusTone
	})
	refreshing := core.NewMemo(cx, func() bool { m := v.model.Get(); return m.Refreshing || m.Phase != PhaseReady })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a := v.look.Get()
		p := a.Palette
		title := line("AstrLink", p.Font.Base, p.Foreground)
		title.Style = title.Style.Merge(flexible())
		title.Style.FontWeight = core.FontWeightSemibold
		title.MaxLines = 1
		refresh := nativeui.IconButton(cx, p, nativeui.IconButtonProps{
			TestID: "tray.refresh", Label: a.t("tray.refresh"),
			Icon: lucide.RefreshCw, OnPress: v.actions.Refresh,
		})
		refresh.Disabled = refreshing.Get
		toolbar := row(2, title,
			nativeui.IconButton(cx, p, nativeui.IconButtonProps{
				TestID: "tray.open", Label: a.t("tray.open"),
				Icon:    lucide.ArrowUpRight,
				OnPress: v.actions.OpenMain,
			}),
			nativeui.IconButton(cx, p, nativeui.IconButtonProps{
				TestID: "tray.settings", Label: a.t("tray.settings"),
				Icon:    lucide.Settings,
				OnPress: v.actions.OpenSettings,
			}),
			nativeui.IconButton(cx, p, nativeui.IconButtonProps{
				TestID: "tray.quotas", Label: a.t("tray.toggleQuotas"),
				Icon: lucide.Gauge, OnPress: v.actions.ToggleQuotaPanel,
			}),
			refresh,
			nativeui.IconButton(cx, p, nativeui.IconButtonProps{TestID: "tray.close", Label: a.t("common.close"), Icon: lucide.X, OnPress: v.actions.Close}))
		return core.View{TestID: "tray.header", Style: core.Style{Padding: core.Symmetric(9, 16), Gap: 2, FlexShrink: core.Shrink(0)},
			Children: []core.Node{toolbar, core.Dynamic(func(*core.Scope) core.Node {
				m := statusState.Get()
				text, tone := m.StatusText, m.StatusTone
				key := "unavailable"
				inferred := ToneNeutral
				switch m.Phase {
				case PhaseReady:
					key, inferred = "ready", TonePositive
				case PhaseStarting, PhaseStopping:
					key, inferred = string(m.Phase), ToneWarning
				case PhaseStopped:
					key = "stopped"
				case PhaseError, PhaseExited:
					key, inferred = "failed", ToneDanger
				}
				if text == "" {
					text = a.t("tray.status." + key)
				}
				if tone == "" {
					tone = inferred
				}
				dot := nativeui.StatusDot(p, tone)
				dot.TestID = "tray.status.dot"
				status := line(text, p.Font.SM, p.Foreground)
				status.TestID = "tray.status"
				status.Style.FontWeight = core.FontWeightMedium
				status.Style.FlexShrink = core.Shrink(1)
				status.MaxLines = 1
				result := row(8, dot, status)
				result.Tooltip = nativeui.Tooltip(p, text)
				return result
			})}}
	})
}

func (v panel) gateway(cx *core.Scope) core.Node {
	// Digest refreshes must leave the focused gateway action mounted.
	state := core.NewMemoFunc(cx, v.model.Get, func(x, y *Model) bool {
		return x.Phase == y.Phase && x.Busy == y.Busy && x.CanStart == y.CanStart && x.CanStop == y.CanStop &&
			x.ShowControls == y.ShowControls && x.ShowCopy == y.ShowCopy && x.Address == y.Address && x.FullURL == y.FullURL
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a, m := v.look.Get(), state.Get()
		p := a.Palette
		var nodes []core.Node
		if m.Address != "" || m.ShowCopy {
			address := line(m.Address, p.Font.XS, p.Secondary)
			address.TestID = "tray.address"
			address.MaxLines = 1
			address.Style = address.Style.Merge(flexible())
			address.Style.FontFamily = core.FontMonospace
			r := row(6, address)
			if m.FullURL != "" {
				r.Tooltip = nativeui.Tooltip(p, m.FullURL)
			}
			r.Children = append(r.Children, core.Dynamic(func(*core.Scope) core.Node {
				m := v.model.Get()
				if m.CopyFeedback == "" && m.CopyError == "" {
					return nil
				}
				feedback := line(m.CopyFeedback, p.Font.Micro, p.PositiveForeground)
				if m.CopyError != "" {
					feedback.Content = m.CopyError
					feedback.Style.Color = p.DangerForeground
				}
				feedback.TestID = "tray.copy.feedback"
				feedback.Style.FlexShrink = core.Shrink(1)
				return feedback
			}))
			if m.ShowCopy {
				r.Children = append(r.Children, nativeui.IconButton(cx, p, nativeui.IconButtonProps{
					TestID: "tray.copy", Label: a.t("tray.copyAddress"),
					Icon:     lucide.Copy,
					Disabled: m.Address == "",
					OnPress:  v.actions.CopyURL,
				}))
			}
			if m.ShowControls && m.Phase == PhaseReady {
				r.Children = append(r.Children, v.runningControls(cx, a, m))
			}
			nodes = append(nodes, r)
		} else if m.ShowControls && m.Phase == PhaseReady {
			nodes = append(nodes, v.runningControls(cx, a, m))
		}
		if m.Phase != PhaseReady {
			hint := line(a.t("tray.notReadyHint"), p.Font.XS, p.MutedForeground)
			hint.Style = hint.Style.Merge(flexible())
			r := row(8, hint)
			if m.ShowControls {
				op, action := "restart", v.actions.RestartCore
				if m.CanStart {
					op, action = "start", v.actions.StartCore
				}
				r.Children = append(r.Children, nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
					TestID: "tray.core." + op, Label: a.t("tray.core." + op),
					Disabled: m.Busy || m.Phase == PhaseStarting || m.Phase == PhaseStopping,
					OnPress:  action,
				}))
			}
			nodes = append(nodes, r)
		}
		if len(nodes) == 0 {
			return nil
		}
		return core.View{Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Bottom: 10}, Gap: 6}, Children: nodes}
	})
}

func (v panel) runningControls(cx *core.Scope, a appearance, m *Model) core.View {
	r := row(2,
		nativeui.IconButton(cx, a.Palette, nativeui.IconButtonProps{
			TestID: "tray.core.restart", Label: a.t("tray.core.restart"),
			Icon:     lucide.RotateCcw,
			Disabled: m.Busy,
			OnPress:  v.actions.RestartCore,
		}),
		nativeui.IconButton(cx, a.Palette, nativeui.IconButtonProps{
			TestID: "tray.core.stop", Label: a.t("tray.core.stop"),
			Icon: lucide.Ban, Tone: ToneDanger,
			Disabled: m.Busy || !m.CanStop,
			OnPress:  v.actions.StopCore,
		}))
	r.Label, r.Role = a.t("tray.gatewayControls"), core.RoleGroup
	return r
}

func (v panel) footer(cx *core.Scope) core.Node {
	digest := core.NewMemoFunc(cx, func() *time.Time {
		if m := v.model.Get(); m.Phase == PhaseReady {
			return m.DigestAt
		}
		return nil
	}, timePtrEqual)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a := v.look.Get()
		p := a.Palette
		age := line("", p.Font.Micro, p.MutedForeground)
		age.TestID = "tray.updated"
		age.MaxLines = 1
		age.Style = age.Style.Merge(flexible())
		age.ContentFunc = func() string {
			at := digest.Get()
			if at == nil {
				return ""
			}
			return a.t("tray.updatedAgo", "ago", a.ago(v.now.Get().Sub(*at)))
		}
		r := row(6, age, nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
			TestID: "tray.quit", Label: a.t("tray.quit"), Variant: nativeui.Ghost,
			OnPress: v.actions.Quit,
		}))
		r.TestID = "tray.footer"
		r.Style = r.Style.Merge(core.Style{Borders: core.Edges{Top: 1}, BorderColor: p.Border, Background: p.Muted.Faded(.4), Padding: core.Symmetric(7, 16), FlexShrink: core.Shrink(0)})
		return r
	})
}

func (a appearance) ago(age time.Duration) string {
	switch {
	case age < time.Minute:
		return a.t("common.justNow")
	case age < time.Hour:
		return a.t("common.minutesAgo", "count", strconv.Itoa(int(age/time.Minute)))
	case age < 24*time.Hour:
		return a.t("common.hoursAgo", "count", strconv.Itoa(int(age/time.Hour)))
	default:
		return a.t("common.daysAgo", "count", strconv.Itoa(int(age/(24*time.Hour))))
	}
}
