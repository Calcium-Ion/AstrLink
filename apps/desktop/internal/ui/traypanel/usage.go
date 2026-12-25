package traypanel

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

func (v panel) usage(cx *core.Scope, a appearance) core.Node {
	p := a.Palette
	return section(p, "tray.usage", nativeui.SectionHeader(cx, p, a.t("tray.today"), nil), core.Show{
		When: func() bool { return v.model.Get().Usage != nil },
		Then: func(cx *core.Scope) core.Node { return v.usageData(cx, a) },
		Else: func(*core.Scope) core.Node { return line(a.t("tray.loading"), p.Font.XS, p.MutedForeground) },
	})
}

func (v panel) usageData(cx *core.Scope, a appearance) core.Node {
	p := a.Palette
	usage := func() *UsageSummary { return v.model.Get().Usage }
	hours := core.NewMemoFunc(cx, func() []HourBucket {
		if u := usage(); u.HasHours && len(u.Hours) == 24 {
			return u.Hours
		}
		return nil
	}, slices.Equal[[]HourBucket])
	details := core.NewMemoFunc(cx, func() []DetailRow { return usage().Details }, slices.Equal[[]DetailRow])
	hasMetrics := func() bool {
		u := usage()
		return u.Requests != "" || u.TotalTokens != "" || u.Cost != "" || u.hasFailures()
	}
	return core.Group{
		core.Show{When: hasMetrics, Then: func(*core.Scope) core.Node { return v.metrics(a) }},
		core.Show{
			When: func() bool { return !hasMetrics() && len(details.Get()) == 0 },
			Then: func(*core.Scope) core.Node { return line(a.t("tray.noCallsToday"), p.Font.XS, p.MutedForeground) },
		},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if h := hours.Get(); h != nil {
				return v.chart(cx, a, h)
			}
			return nil
		}),
		core.Dynamic(func(*core.Scope) core.Node {
			var rows core.Group
			for _, d := range details.Get() {
				detail := nativeui.KeyValueRow(p, d.Label, d.Value, d.Tone)
				detail.TestID = "tray.detail." + d.Key
				rows = append(rows, detail)
			}
			return rows
		}),
	}
}

func (u *UsageSummary) hasFailures() bool {
	return u.FailedCount != "" && u.FailedCount != "0"
}

func (v panel) metrics(a appearance) core.Node {
	p := a.Palette
	usage := func() *UsageSummary { return v.model.Get().Usage }
	metrics := row(10)
	metrics.Style.AlignItems = core.AlignStart
	for _, metric := range []struct {
		key   string
		value func() string
	}{
		{"requests", func() string { return usage().Requests }},
		{"tokens", func() string { return usage().TotalTokens }},
		{"cost", func() string { return usage().Cost }},
	} {
		value := line("", p.Font.LG, p.Foreground)
		value.ContentFunc, value.MaxLines = metric.value, 1
		value.TestID = "tray.usage." + metric.key
		value.Style.FontWeight = core.FontWeightSemibold
		column := core.View{Style: flexible(), Tooltip: core.Dynamic(func(*core.Scope) core.Node {
			return nativeui.Tooltip(p, metric.value())
		})}
		column.Style.FlexBasis = core.Pt(0)
		column.Children = []core.Node{line(a.t("tray."+metric.key), p.Font.XS, p.MutedForeground), value}
		if metric.key == "requests" {
			column.Children = append(column.Children, v.failures(a))
		}
		metrics.Children = append(metrics.Children, core.Show{
			When: func() bool { return metric.value() != "" || metric.key == "requests" && usage().hasFailures() },
			Then: func(*core.Scope) core.Node { return column },
		})
	}
	return metrics
}

func (v panel) failures(a appearance) core.Node {
	p := a.Palette
	usage := func() *UsageSummary { return v.model.Get().Usage }
	text := func() string { return a.t("tray.failedCount", "count", usage().FailedCount) }
	detail := func() string { return a.t("tray.failedCountDetail", "count", usage().FailedCount) }
	return core.Show{
		When: func() bool { return usage().hasFailures() && usage().FailedClickable },
		Then: func(cx *core.Scope) core.Node {
			button := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
				TestID: "tray.usage.failures", LabelFunc: text, Variant: nativeui.Ghost,
				OnPress: v.actions.OpenFailures,
			})
			button.LabelFunc = detail
			button.Tooltip = core.Dynamic(func(*core.Scope) core.Node { return nativeui.Tooltip(p, detail()) })
			button.Style.Color = p.Danger
			button.Style.MinHeight = core.Pt(20)
			button.Style.Padding = core.Edges{}
			button.Style.AlignSelf = core.AlignStart
			return button
		},
		Else: func(*core.Scope) core.Node {
			return core.Show{When: func() bool { return usage().hasFailures() }, Then: func(*core.Scope) core.Node {
				label := line("", p.Font.Micro, p.Danger)
				label.ContentFunc = text
				return label
			}}
		},
	}
}

func (v panel) chart(cx *core.Scope, a appearance, hours []HourBucket) core.Node {
	buckets := make([]nativeui.Bucket, 24)
	peak := 0
	for _, b := range hours {
		if b.Hour < 0 || b.Hour >= 24 || buckets[b.Hour].TestID != "" {
			return nil
		}
		label := b.Label
		if label == "" {
			label = fmt.Sprintf("%02d:00", b.Hour)
		}
		buckets[b.Hour] = nativeui.Bucket{TestID: "tray.hour." + strconv.Itoa(b.Hour), Label: label + " · " + nativeui.FormatCompact(int64(b.Requests)), Value: b.Requests}
		peak = max(peak, b.Requests)
	}
	if peak == 0 {
		return nil
	}
	hour := core.NewMemo(cx, func() int { return v.now.Get().Hour() })
	return core.View{TestID: "tray.usage.chart", Label: a.t("tray.hourlyChart"), Role: core.RoleGroup, Children: []core.Node{
		core.Dynamic(func(*core.Scope) core.Node { return nativeui.Sparkline(a.Palette, buckets, peak, hour.Get()) }),
	}}
}
