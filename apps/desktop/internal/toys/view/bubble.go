package view

import (
	"math"
	"reflect"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

func shadow() []core.BoxShadow {
	return []core.BoxShadow{
		{Spread: .5, Color: core.RGB(0).Faded(.08)},
		{Offset: core.Point{Y: 10}, Blur: 26, Spread: -10, Color: light.Foreground.Faded(.45)},
	}
}

func label(text string, size core.Points, weight core.FontWeight, col core.Color) core.Text {
	return core.Text{Content: text, NoFontScaling: true, Style: core.Style{FontSize: size, FontWeight: weight, Color: col, TextAlign: core.TextAlignCenter}}
}

func bubbleMaxHeight(g scene.Geometry) float64 {
	return max(0, g.H-g.Top-16)
}

func bubbleRect(f scene.Frame, size core.Size) scene.Rect {
	if size.Width <= 0 || size.Height <= 0 {
		return scene.Rect{}
	}
	s := f.Speech
	top, bottom := f.Geometry.Top+8, f.Geometry.H-8
	maxH := max(0, bottom-top)
	w, h := float64(size.Width), min(float64(size.Height), maxH)
	x, y := s.Anchor.X, s.Anchor.Y
	if present(s.Bounds) {
		x = s.Bounds.X + s.Bounds.W/2
		y = s.Bounds.Y
		if !s.FlipBelow {
			y += s.Bounds.H
		}
	}
	if !s.FlipBelow {
		y -= h
	}
	y = max(top, min(y, max(top, bottom-h)))
	return scene.Rect{X: max(8, min(x-w/2, f.Geometry.W-w-8)), Y: y, W: w, H: h}
}

func careIcon(cx *core.Scope, kind scene.EffectKind) core.Node {
	return core.Canvas{Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}, Draw: func(d *core.Drawing, _ core.Size) {
		drawEffect(pixelPen{d, float64(cx.Env().PixelRatio())}, scene.Effect{Kind: kind, Position: scene.Point{X: 8, Y: 8}, Size: 2, Alpha: 1}, 1)
	}}
}

func (v *overlayView) bubble(cx *core.Scope) core.Node {
	// Movement and bobbing change only the card's position. Retain the
	// measured contents, including the chart, across those frames.
	content := core.NewMemoFunc(cx, func() scene.Speech {
		s := v.frame().Speech
		s.Bounds = scene.Rect{}
		s.Anchor = scene.Point{}
		s.FlipBelow = false
		return s
	}, func(a, b scene.Speech) bool { return a == b || reflect.DeepEqual(a, b) })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		s := content.Get()
		v.bubbleSize = core.Size{}
		if !s.Visible {
			return nil
		}
		size := core.NewSignal(cx, core.Size{})
		width := float64(290)
		gap := core.Points(1)
		style := core.Style{Position: core.Absolute, Background: light.Card, CornerRadius: 12, Shadows: shadow(),
			Padding: core.Edges{Left: 14, Right: 14, Top: 8, Bottom: 8}}
		if s.Greeting != nil {
			width = 320
			gap = 3
			style.Padding = core.Edges{Left: 16, Right: 16, Top: 10, Bottom: 11}
		}
		var title core.Node = label(s.Title, 12.5, core.FontWeightSemibold, light.Foreground)
		if s.Kind == scene.SpeechCompanion {
			p := nativeui.Theme(cx.Env().Dark())
			style.Background = p.Popover
			style.Padding = core.Symmetric(10, 14)
			caption := label(s.Title, p.Font.SM, core.FontWeightMedium, p.Foreground)
			caption.Style.FlexShrink = core.Shrink(1)
			title = caption
			if s.Icon != "" {
				title = core.View{Style: core.Style{Direction: core.Row, Gap: 7, AlignItems: core.AlignCenter}, Children: []core.Node{careIcon(cx, s.Icon), caption}}
			}
		}
		body := []core.Node{title}
		if s.Text != "" {
			body = append(body, label(s.Text, 12.5, core.FontWeightNormal, light.Secondary))
		}
		if g := s.Greeting; g != nil {
			if len(g.Lines) > 0 {
				lines := core.View{Style: core.Style{Gap: 2, Margin: core.Edges{Top: 3}, Padding: core.Edges{Top: 6}, Borders: core.Edges{Top: 1}, BorderStyle: core.BorderDashed, BorderColor: light.Border}}
				for _, line := range g.Lines {
					lines.Children = append(lines.Children, label(line, 12, core.FontWeightNormal, light.Secondary))
				}
				body = append(body, lines)
			}
			if chart := hourChart(g); chart != nil {
				body = append(body, chart)
			}
		}
		if s.Clickable && s.Action != "" {
			a := label(s.Action, 12.5, core.FontWeightMedium, light.Primary)
			a.Style.Margin.Top = 2
			body = append(body, a)
		}
		// Wrap body inside a shrinking clipped container so tall cards obey
		// MaxHeight in actual native layout while keeping the exterior tail.
		nodes := []core.Node{
			core.View{Style: core.Style{Gap: gap, FlexShrink: core.Shrink(1), Overflow: core.Hidden}, Children: body},
			core.View{TestID: "toy-tail", StyleFunc: func() core.Style {
				f := v.frame()
				r := bubbleRect(f, size.Get())
				x := max(16, min(f.Pose.Anchor.X-r.X, r.W-16))
				tail := core.Style{Position: core.Absolute, Left: pt(x - 6), Width: core.Pt(12), Height: core.Pt(12), Background: style.Background, Transform: core.Transform{Rotate: 45}}
				if f.Speech.FlipBelow {
					tail.Top = core.Pt(-6)
				} else {
					tail.Bottom = core.Pt(-6)
				}
				return tail
			}},
		}
		return core.View{TestID: "toy-bubble", PointerEvents: core.PointerEventsNone, Style: style, Children: nodes,
			StyleFunc: func() core.Style {
				f := v.frame()
				r := bubbleRect(f, size.Get())
				position := core.Style{
					Left:      pt(r.X),
					Top:       pt(r.Y),
					MaxWidth:  pt(min(width, f.Geometry.W-16)),
					MaxHeight: pt(bubbleMaxHeight(f.Geometry)),
				}
				if !present(r) {
					position.Opacity = core.Alpha(0)
				}
				return position
			},
			OnLayout: func(b core.Bounds) { size.Set(b.Size); v.measure(true, b) },
		}
	})
}

func hourChart(g *scene.Greeting) core.Node {
	if g.Today == nil || len(g.Today.Hours) != 24 {
		return nil
	}
	hours := g.Today.Hours
	peak := slices.Max(hours)
	if peak <= 0 {
		return nil
	}
	chart := core.View{TestID: "toy-hours", Role: core.RoleImage, Label: g.ChartLabel, Style: core.Style{
		Direction: core.Row, AlignItems: core.AlignEnd, MinWidth: core.Pt(200), Height: core.Pt(22), Gap: 1, Margin: core.Edges{Top: 4, Bottom: 5}}}
	for i, n := range hours {
		height, color := float64(2), light.Border
		if n > 0 {
			height = max(3, math.Round(float64(n)/float64(peak)*22))
			color = light.Primary.Faded(.4)
			if i == g.PeakHour {
				color = light.Primary
			}
		}
		bar := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Height: pt(height), CornerRadius: 1, Background: color, AlignItems: core.AlignCenter}}
		if i == g.Hour {
			bar.Children = []core.Node{core.View{TestID: "toy-now", Style: core.Style{Position: core.Absolute, Bottom: core.Pt(-5), Width: core.Pt(3), Height: core.Pt(3), CornerRadius: 1.5, Background: light.Primary}}}
		}
		chart.Children = append(chart.Children, bar)
	}
	return chart
}

func (v *overlayView) hoverCard(cx *core.Scope) core.Node {
	card := core.NewMemo(cx, func() scene.HoverCard {
		for _, o := range v.frame().Orbs {
			if o.Card != nil {
				return *o.Card
			}
		}
		return scene.HoverCard{}
	})
	return core.Show{When: func() bool { return card.Get() != (scene.HoverCard{}) }, Then: func(cx *core.Scope) core.Node {
		size := core.NewSignal(cx, core.Size{})
		row := func(get func() string, font core.Points, weight core.FontWeight, color core.Color) core.Text {
			t := label("", font, weight, color)
			t.Style.TextAlign = core.TextAlignLeft
			t.ContentFunc = get
			t.MaxLines = 1
			return t
		}
		return core.View{TestID: "toy-hover", PointerEvents: core.PointerEventsNone,
			Style: core.Style{Position: core.Absolute, CornerRadius: 10, Background: light.Card, Gap: 2, Shadows: shadow(), Padding: core.Edges{Left: 12, Right: 12, Top: 8, Bottom: 8}},
			StyleFunc: func() core.Style {
				a, g := card.Get().Anchor, v.frame().Geometry
				w, h := float64(size.Get().Width), float64(size.Get().Height)
				y := a.Y - h
				if y < g.Top+8 {
					y = min(a.Y+52, g.H-h-8)
				}
				position := core.Style{Left: pt(max(8, min(a.X-w/2, g.W-w-8))), Top: pt(max(g.Top+8, y)), MaxWidth: pt(min(320, g.W-16))}
				if w <= 0 {
					position.Opacity = core.Alpha(0)
				}
				return position
			},
			OnLayout: func(b core.Bounds) { size.Set(b.Size) },
			Children: []core.Node{
				row(func() string { return card.Get().Name }, 12, core.FontWeightSemibold, light.Foreground),
				row(func() string { return card.Get().Action }, 12, core.FontWeightNormal, light.Secondary),
				row(func() string { return card.Get().Model }, 11, core.FontWeightNormal, light.MutedForeground),
			}}
	}}
}
