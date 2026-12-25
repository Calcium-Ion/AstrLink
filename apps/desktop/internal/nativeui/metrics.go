package nativeui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// FormatCountdown rounds remaining time up to the next whole second.
func FormatCountdown(d time.Duration) string {
	sec := int(math.Ceil(max(0, d.Seconds())))
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// FormatLocalDateTime displays an instant in the operator's local time zone.
func FormatLocalDateTime(locale prefs.Locale, t time.Time) string {
	layout := "Jan 2, 2006, 3:04:05 PM"
	switch locale {
	case prefs.LocaleZhCN:
		layout = "2006年1月2日 15:04:05"
	case prefs.LocaleJa:
		layout = "2006/01/02 15:04:05"
	}
	return t.Local().Format(layout)
}

// FormatOneDecimal formats n to one decimal place, matching JavaScript
// Number.prototype.toFixed(1) at exact .25 half-ties where Go rounds to even.
func FormatOneDecimal(n float64) string {
	if n-math.Floor(n) == 0.25 {
		n = math.Nextafter(n, math.Inf(1))
	}
	return strconv.FormatFloat(n, 'f', 1, 64)
}

// FormatCompact formats non-negative counts consistently across menu bar,
// native tray totals, and chart tooltips (e.g. 1250 -> "1.3K").
func FormatCompact(n int64) string {
	if n <= 0 {
		return "0"
	}
	value := float64(n)
	for _, scale := range []struct {
		divisor float64
		suffix  string
	}{{1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if value >= scale.divisor {
			scaled := value / scale.divisor
			if scaled >= 100 {
				return strconv.FormatInt(int64(math.Round(scaled)), 10) + scale.suffix
			}
			return strings.TrimSuffix(FormatOneDecimal(scaled), ".0") + scale.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

func MeterBar(p Palette, percent float64, tone Tone) base.Progress {
	if math.IsNaN(percent) {
		percent = 0
	}
	return base.Progress{
		Value:          func() float32 { return float32(min(100, max(0, percent))) },
		Style:          core.Style{FlexGrow: 1, MinWidth: core.Pt(0)},
		TrackStyle:     core.Style{Height: core.Pt(6), Background: p.Muted, CornerRadius: 3, Overflow: core.Hidden},
		IndicatorStyle: core.Style{Height: core.Pt(6), Background: p.fill(tone), CornerRadius: 3},
	}
}

type Bucket struct {
	Value         int
	Label, TestID string
}

// Sparkline keeps the whole column hoverable, including a zero's hairline.
func Sparkline(p Palette, buckets []Bucket, maxVal, activeIdx int) core.Node {
	if maxVal <= 0 || len(buckets) == 0 {
		return nil
	}
	return core.Func(func(cx *core.Scope) core.Node {
		hovered := core.NewSignal(cx, -1)
		chart := core.View{Style: core.Style{Height: core.Pt(32), Direction: core.Row, Gap: 1}}
		for i, b := range buckets {
			height, fill := core.Points(1), p.Border
			if b.Value > 0 {
				height = 32 * core.Points(min(1, max(.14, float64(b.Value)/float64(maxVal))))
				fill = p.ChartBarMuted
				if i == activeIdx {
					fill = p.ChartBar
				}
			}
			chart.Children = append(chart.Children, core.View{
				TestID: b.TestID, Label: b.Label, Role: core.RoleImage, Tooltip: Tooltip(p, b.Label),
				Style:        core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), JustifyContent: core.JustifyEnd},
				OnMouseEnter: func(core.MouseEvent) { hovered.Set(i) },
				OnMouseLeave: func(core.MouseEvent) {
					if hovered.Get() == i {
						hovered.Set(-1)
					}
				},
				Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(height), Background: fill, CornerRadius: min(2, height/2)},
					StyleFunc: func() core.Style {
						if j := hovered.Get(); j >= 0 && j != i {
							return core.Style{Opacity: core.Alpha(.6)}
						}
						return core.Style{}
					}}},
			})
		}
		return chart
	})
}
