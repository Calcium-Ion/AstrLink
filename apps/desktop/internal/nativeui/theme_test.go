package nativeui

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func luminance(c core.Color) float64 {
	linear := func(v byte) float64 {
		x := float64(v) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return .2126*linear(byte(c>>24)) + .7152*linear(byte(c>>16)) + .0722*linear(byte(c>>8))
}

func TestPalette(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := Theme(dark)
		for _, pair := range [][2]core.Color{
			{p.MarkForeground, p.Mark}, {p.Foreground, p.Card}, {p.Foreground, p.Popover},
			{p.MutedForeground, p.Popover}, {p.MutedForeground, p.Card},
			{p.MutedForeground, p.Background}, {p.MutedForeground, p.Muted},
			{p.Primary, p.PrimaryForeground}, {p.PrimaryFill, p.PrimaryFillForeground},
			{p.PositiveForeground, p.PositiveWash}, {p.WarningForeground, p.WarningWash}, {p.DangerForeground, p.DangerWash},
		} {
			a, b := luminance(pair[0]), luminance(pair[1])
			if ratio := (max(a, b) + .05) / (min(a, b) + .05); ratio < 4.5 {
				t.Errorf("dark=%v pair %x contrast %.2f", dark, pair, ratio)
			}
		}
		if (luminance(p.Foreground) > luminance(p.Background)) != dark {
			t.Errorf("wrong luminance order dark=%v", dark)
		}
	}
}

func TestMeter(t *testing.T) {
	for _, tc := range []struct{ percent, want float64 }{{-1, 0}, {0, 0}, {41.5, 41.5}, {120, 100}, {math.NaN(), 0}} {
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			m := MeterBar(Theme(false), tc.percent, TonePositive)
			m.TestID = "meter"
			return core.View{Style: core.Style{Width: core.Pt(200)}, Children: []core.Node{m}}
		})
		view := app.Find("id:meter")
		if view.Props.Value.Now != float32(tc.want) || view.Children[0].Children[0].Frame.Size.Width != core.Points(tc.want*2) {
			t.Errorf("meter %v: %s", tc.percent, app.Dump())
		}
	}
}

func TestButtons(t *testing.T) {
	var presses string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		p := Theme(false)
		return core.View{Children: []core.Node{
			IconButton(cx, p, IconButtonProps{TestID: "copy", Label: "Copy", Icon: lucide.Copy, OnPress: func() { presses += "c" }}),
			ActionButton(cx, p, ActionButtonProps{TestID: "disabled", Label: "Disabled", Disabled: true, OnPress: func() { presses += "!" }}),
			ActionButton(cx, p, ActionButtonProps{TestID: "save", Label: "Save", Variant: Outline, OnPress: func() { presses += "s" }}),
			IconButton(cx, p, IconButtonProps{TestID: "busy", Label: "Busy", Icon: lucide.RefreshCw, Disabled: true, OnPress: func() { presses += "!" }}),
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("role:button Copy")
	app.Focus("id:copy")
	app.Key("Space")
	app.Key("Tab")
	if !app.Find("id:save").Focused || !app.Find("id:disabled").Props.Disabled || !app.Find("id:busy").Props.Disabled {
		t.Fatal(app.Dump())
	}
	app.Key("Enter")
	app.Press("id:save")
	if presses != "ccss" {
		t.Fatalf("presses = %q", presses)
	}
}
