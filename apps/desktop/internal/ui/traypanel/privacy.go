package traypanel

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

func (v panel) privacy(cx *core.Scope, a appearance) core.Node {
	p := a.Palette
	data := func() *PrivacySummary { return v.model.Get().Privacy }
	status := core.NewMemo(cx, func() string {
		d := data()
		if d.ModeLabel == "" && d.Clean {
			return a.t("tray.privacyClean")
		}
		return d.ModeLabel
	})
	off := func() bool { return status.Get() == a.t("tray.privacyOff") }
	title := a.t("tray.privacy")
	inline := core.NewMemo(cx, func() bool {
		font := core.Font{Size: p.Font.XS * core.Points(max(1, cx.Env().FontScale()))}
		width := cx.MeasureText(title+status.Get(), font).Width
		return core.Points(width)+80 <= v.model.Get().width(cx)
	})
	label := func(inHeader bool) core.Node {
		return core.Show{
			When: func() bool { return status.Get() != "" && inline.Get() == inHeader },
			Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: status.Get, StyleFunc: func() core.Style {
					color := p.Secondary
					if off() {
						color = p.WarningForeground
					}
					return core.Style{FontSize: p.Font.XS, Color: color, LineHeightMultiple: 1.45}
				}}
			},
		}
	}
	open := nativeui.IconButton(cx, p, nativeui.IconButtonProps{
		TestID: "tray.privacy.open", Label: a.t("tray.privacyOpen"),
		Icon:    lucide.ArrowUpRight,
		OnPress: v.actions.OpenPrivacy,
	})
	details := core.NewMemoFunc(cx, data, func(x, y *PrivacySummary) bool {
		return x == y || x.ProtectedCount == y.ProtectedCount && x.BlockedCount == y.BlockedCount &&
			x.FlaggedCount == y.FlaggedCount && x.FailOpenCount == y.FailOpenCount &&
			x.MoreKinds == y.MoreKinds && slices.Equal(x.Kinds, y.Kinds)
	})
	header := nativeui.SectionHeader(cx, p, title, row(4, label(true), open))
	s := section(p, "tray.privacy", header, label(false), core.Dynamic(func(*core.Scope) core.Node {
		if off() {
			return nil
		}
		return privacyDetails(a, details.Get())
	}))
	s.Style.Gap = 4
	return s
}

func privacyDetails(a appearance, d *PrivacySummary) core.Node {
	p := a.Palette
	var rows core.Group
	var counts []string
	if d.ProtectedCount > 0 {
		counts = append(counts, a.t("tray.privacyReplacedCount", "value", nativeui.FormatCompact(int64(d.ProtectedCount))))
	}
	if d.BlockedCount > 0 {
		counts = append(counts, a.t("tray.privacyBlockedCount", "value", nativeui.FormatCompact(int64(d.BlockedCount))))
	}
	if len(counts) == 0 && d.FlaggedCount > 0 {
		counts = append(counts, a.plural("privacyStats.tooltipFlagged", d.FlaggedCount))
	}
	if len(counts) > 0 {
		rows = append(rows, line(strings.Join(counts, " · "), p.Font.XS, p.Foreground))
	}
	if len(d.Kinds) > 0 {
		kinds := slices.Clone(d.Kinds)
		slices.SortStableFunc(kinds, func(x, y KindCount) int { return y.Count - x.Count })
		var labels []string
		for _, k := range kinds[:min(3, len(kinds))] {
			labels = append(labels, k.Label+" "+nativeui.FormatCompact(int64(k.Count)))
		}
		if more := d.MoreKinds + max(0, len(kinds)-3); more > 0 {
			labels = append(labels, a.t("tray.privacyMoreKinds", "count", strconv.Itoa(more)))
		}
		text := line(strings.Join(labels, " · "), p.Font.XS, p.MutedForeground)
		text.TestID = "tray.privacy.kinds"
		text.MaxLines = 1
		rows = append(rows, core.View{Tooltip: nativeui.Tooltip(p, text.Content), Children: []core.Node{text}})
	}
	if d.FailOpenCount > 0 {
		rows = append(rows, line(a.plural("tray.privacyFailOpen", d.FailOpenCount), p.Font.XS, p.WarningForeground))
	}
	return rows
}
