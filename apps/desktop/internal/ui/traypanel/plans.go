package traypanel

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

const foldLimit = 10

type quotaRow struct {
	service, provider, id string
	first                 bool
	PlanWindow
}

type quotaColumns struct {
	label, value, reset core.Points
	remaining           bool
}

func plansEqual(a, b *Model) bool {
	if a.ShowPlans != b.ShowPlans || a.QuotaRemainingMode != b.QuotaRemainingMode || a.MaxWidth != b.MaxWidth {
		return false
	}
	return slices.EqualFunc(a.Plans, b.Plans, func(x, y PlanService) bool {
		if x.ID != y.ID || x.Name != y.Name || x.Provider != y.Provider {
			return false
		}
		return slices.EqualFunc(x.Windows, y.Windows, func(w, z PlanWindow) bool {
			resetEqual := timePtrEqual(w.ResetAt, z.ResetAt)
			w.ResetAt, z.ResetAt = nil, nil
			return resetEqual && w == z
		})
	})
}

func (v panel) plans(cx *core.Scope, standalone bool) core.Node {
	state := core.NewMemoFunc(cx, v.model.Get, plansEqual)
	count := core.NewMemo(cx, func() int {
		m := state.Get()
		if !m.ShowPlans {
			return 0
		}
		total := 0
		for _, s := range m.Plans {
			total += len(s.Windows)
		}
		return total
	})
	visible := func() []quotaRow {
		var rows []quotaRow
		for i, s := range state.Get().Plans {
			for j, w := range s.Windows {
				if !standalone && len(rows) == foldLimit && !v.expanded.Get() {
					return rows
				}
				sid, wid := s.ID, w.ID
				if sid == "" {
					sid = strconv.Itoa(i)
				}
				if wid == "" {
					wid = strconv.Itoa(j)
				}
				rows = append(rows, quotaRow{service: s.Name, provider: s.Provider, first: j == 0, id: "tray.plan." + sid + "." + wid, PlanWindow: w})
			}
		}
		return rows
	}
	shown := core.NewMemo(cx, func() bool { return count.Get() > 0 })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !shown.Get() {
			return nil
		}
		a := v.look.Get()
		p := a.Palette
		columns := core.NewMemo(cx, func() quotaColumns {
			c := quotaColumns{remaining: state.Get().QuotaRemainingMode}
			scale := core.Points(max(1, cx.Env().FontScale()))
			measure := func(text string) core.Points {
				return core.Points(math.Ceil(float64(cx.MeasureText(text, core.Font{Size: p.Font.XS * scale}).Width))) + 2
			}
			c.value = max(measure(a.mode(c.remaining)), measure("100%")+14)
			for _, r := range visible() {
				c.label = max(c.label, measure(r.Label))
				if r.ResetAt != nil || r.ResetShort != "" || r.ResetFull != "" {
					c.reset = max(c.reset, measure(a.t("tray.quotaResetColumn")), measure(a.t("usage.resetInMinutesShort", "count", "59")), measure(r.ResetShort))
				}
			}
			c.label = min(c.label, 80)
			// Keep room for the meter after row padding, gaps and captions.
			c.reset = min(c.reset, 76)
			available := state.Get().width(cx) - 34 - 20 - 18
			c.label = min(c.label, max(24, available-c.value-c.reset-48))
			return c
		})
		title := core.Dynamic(func(cx *core.Scope) core.Node {
			c := columns.Get()
			trailing := row(6, a.caption(a.mode(c.remaining), c.value))
			if c.reset > 0 {
				trailing.Children = append(trailing.Children, a.caption(a.t("tray.quotaResetColumn"), c.reset))
			}
			return nativeui.SectionHeader(cx, p, a.t("tray.subscriptions"), trailing)
		})
		rows := core.Each(visible, func(r quotaRow) string { return r.id }, func(cx *core.Scope, get func() quotaRow, _ func() int) core.Node {
			return core.Dynamic(func(*core.Scope) core.Node {
				r := get()
				meter := v.meter(a, columns.Get(), r)
				if !r.first {
					return meter
				}
				name := line(r.service, p.Font.XS, p.Foreground)
				name.MaxLines = 1
				name.Style.FontWeight = core.FontWeightMedium
				name.Style.FlexShrink = core.Shrink(1)
				h := row(6, a.serviceMark(r.provider), name)
				h.Tooltip = nativeui.Tooltip(p, r.service)
				h.Style.Margin.Top = 4
				return core.Group{h, meter}
			})
		})
		if standalone {
			return core.View{TestID: "quota.plans", Style: core.Style{Gap: 4}, Children: []core.Node{rows}}
		}
		toggle := core.Show{When: func() bool { return count.Get() > foldLimit }, Then: func(cx *core.Scope) core.Node {
			b := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
				TestID: "tray.plans.toggle", Variant: nativeui.Ghost,
				LabelFunc: func() string {
					if v.expanded.Get() {
						return a.t("tray.showLessSubscriptions")
					}
					return a.t("tray.showMoreSubscriptions", "count", strconv.Itoa(count.Get()-foldLimit))
				},
				OnPress: func() { v.expanded.Set(!v.expanded.Get()) },
			})
			b.Expanded = v.expanded.Get
			b.Style.AlignSelf = core.AlignStart
			return b
		}}
		s := section(p, "tray.plans", title, rows, toggle)
		s.Style.Gap = 4
		return s
	})
}

func (a appearance) mode(remaining bool) string {
	if remaining {
		return a.t("tray.quotaRemainingColumn")
	}
	return a.t("tray.quotaUsedColumn")
}

func (a appearance) caption(s string, width core.Points) core.Text {
	t := line(s, a.Font.Micro, a.MutedForeground)
	t.Style.Width = core.Pt(width)
	t.Style.TextAlign = core.TextAlignEnd
	t.MaxLines = 1
	return t
}

func (v panel) meter(a appearance, c quotaColumns, r quotaRow) core.Node {
	p := a.Palette
	if r.Tone == "" {
		used := r.Percent
		if c.remaining {
			used = 100 - used
		}
		switch {
		case used >= 100:
			r.Tone = ToneDanger
		case used >= 80:
			r.Tone = ToneWarning
		default:
			r.Tone = TonePositive
		}
	}
	meter := nativeui.MeterBar(p, r.Percent, r.Tone)
	meter.TestID = r.id
	meter.Label = r.service + " · " + r.Label
	percent := strconv.Itoa(int(math.Round(float64(meter.Value()))))
	key := "usage.usedPercent"
	if c.remaining {
		key = "usage.remainingPercent"
	}
	detail := a.t(key, "percent", percent)
	if r.Tone == ToneDanger {
		detail += " · " + a.t("usage.limitReached")
	}
	description := func() string {
		if full := v.resetLabel(a, r.PlanWindow, false); full != "" {
			return detail + " · " + full
		}
		return detail
	}
	meter.ValueText = func(float32) string { return description() }
	label := line(r.Label, p.Font.XS, p.Secondary)
	label.Style.Width = core.Pt(c.label)
	label.Style.FlexShrink = core.Shrink(1)
	label.MaxLines = 1
	value := r.UsedText
	if value == "" {
		value = percent + "%"
	}
	number := line(value, p.Font.XS, p.Ink(r.Tone))
	number.MaxLines = 1
	cell := row(2)
	cell.Style.Width = core.Pt(c.value)
	cell.Style.JustifyContent = core.JustifyEnd
	if r.Tone == ToneDanger {
		cell.Children = append(cell.Children, core.Icon{SVG: lucide.TriangleAlert(), Style: core.Style{FontSize: 12, Color: p.Danger}})
	}
	cell.Children = append(cell.Children, number)
	result := row(6, label, meter, cell)
	result.Style.Padding.Left = 20
	result.Tooltip = core.Dynamic(func(*core.Scope) core.Node { return nativeui.Tooltip(p, meter.Label+" · "+description()) })
	if c.reset > 0 {
		reset := a.caption("", c.reset)
		reset.TestID = r.id + ".reset"
		reset.ContentFunc = func() string {
			if s := v.resetLabel(a, r.PlanWindow, true); s != "" {
				return s
			}
			return "—"
		}
		result.Children = append(result.Children, reset)
	}
	return result
}

func (v panel) resetLabel(a appearance, w PlanWindow, short bool) string {
	if w.ResetAt == nil {
		if short {
			return w.ResetShort
		}
		return w.ResetFull
	}
	d := w.ResetAt.Sub(v.now.Get())
	key, count := "usage.resetSoon", 0
	switch {
	case d >= 24*time.Hour:
		key, count = "usage.resetInDays", (int(d/time.Hour)+12)/24
	case d >= time.Hour:
		key, count = "usage.resetInHours", int(d/time.Hour)
	case d >= time.Minute:
		key, count = "usage.resetInMinutes", int(d/time.Minute)
	}
	if short {
		key += "Short"
	}
	return a.t(key, "count", strconv.Itoa(count))
}
