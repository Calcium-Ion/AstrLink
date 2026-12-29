package nativeui

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type IconButtonProps struct {
	TestID, Label    string
	Icon             func() *core.SVG
	Disabled, Active bool
	Tone             Tone
	OnPress          func()
}

type Variant uint8

const (
	Primary Variant = iota
	Outline
	Ghost
	Destructive
)

type ActionButtonProps struct {
	LabelFunc           func() string
	TestID, Label       string
	Icon                func() *core.SVG
	Variant             Variant
	Disabled, FullWidth bool
	OnPress             func()
}

func Tooltip(p Palette, text string) core.Node {
	return core.View{Style: core.Style{Background: p.Foreground, CornerRadius: p.Radii.MD, Padding: core.Symmetric(5, 8), MaxWidth: core.Pt(280)},
		Children: []core.Node{core.Text{Content: text, Style: core.Style{FontSize: p.Font.XS, Color: p.Card}}}}
}

func button(p Palette, id, label string, disabled bool, press func()) base.Button {
	return base.Button{
		TestID: id, Label: label, Disabled: func() bool { return disabled },
		OnPress: func(core.PressEvent) {
			if !disabled && press != nil {
				press()
			}
		},
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			CornerRadius: p.Radii.MD, Gap: 5, MinHeight: core.Pt(28),
			Hover: &core.Style{Background: p.Muted}, Active: &core.Style{Background: p.Accent},
			Disabled:     &core.Style{Opacity: core.Alpha(.45)},
			FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
		},
	}
}

func IconButton(_ *core.Scope, p Palette, a IconButtonProps) base.Button {
	b := button(p, a.TestID, a.Label, a.Disabled, a.OnPress)
	b.Style.Width = core.Pt(28)
	b.Style.Height = core.Pt(28)
	b.Style.FlexShrink = core.Shrink(0)
	b.Style.Color = p.Secondary
	if a.Tone != "" {
		b.Style.Color = p.Ink(a.Tone)
		b.Style.Hover.Background = p.wash(a.Tone)
	}
	if a.Active {
		b.Selected = func() bool { return true }
		b.Style.Background = p.Accent
		b.Style.Color = p.Primary
	}
	b.Tooltip = Tooltip(p, a.Label)
	b.Children = []core.Node{core.Icon{SVGFunc: a.Icon, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}}}
	return b
}

func ActionButton(_ *core.Scope, p Palette, a ActionButtonProps) base.Button {
	b := button(p, a.TestID, a.Label, a.Disabled, a.OnPress)
	b.LabelFunc = a.LabelFunc
	s := &b.Style
	s.Color = p.Foreground
	s.Padding = core.Symmetric(4, 9)
	if a.FullWidth {
		s.Width = core.Pct(100)
	} else {
		s.AlignSelf = core.AlignCenter
	}
	switch a.Variant {
	case Primary:
		s.Background, s.Color = p.PrimaryFill, p.PrimaryFillForeground
		s.Hover.Background = p.PrimaryHover
	case Destructive:
		s.Background, s.Color = p.DangerFill, p.DangerFillForeground
		s.Hover = &core.Style{Opacity: core.Alpha(.90)}
	case Outline:
		s.BorderWidth, s.BorderColor = 1, p.Border
	case Ghost:
		s.Color = p.Secondary
	}
	if a.Variant == Primary || a.Variant == Destructive {
		s.Active = &core.Style{Opacity: core.Alpha(.84)}
	}
	if a.Icon != nil {
		b.Children = append(b.Children, core.Icon{SVGFunc: a.Icon, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}})
	}
	b.Children = append(b.Children, core.Text{Content: a.Label, ContentFunc: a.LabelFunc, Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightMedium, FlexShrink: core.Shrink(1)}})
	return b
}

func StatusDot(p Palette, tone Tone) core.View {
	return core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, Background: p.fill(tone), FlexShrink: core.Shrink(0)}}
}

// Mark highlights a run in selectable text without changing copied content.
func Mark(p Palette, content string) core.Span {
	return core.Span{Content: content, Style: core.Style{
		Background: p.Mark, Color: p.MarkForeground, FontWeight: core.FontWeightSemibold,
		Padding: core.Symmetric(0, 4), CornerRadius: p.Radii.SM,
	}}
}

func Badge(p Palette, text string, tone Tone) core.View {
	return badge(p, text, nil, tone)
}

func BadgeFunc(p Palette, text func() string, tone Tone) core.View {
	return badge(p, "", text, tone)
}

func badge(p Palette, text string, content func() string, tone Tone) core.View {
	return core.View{Style: core.Style{AlignSelf: core.AlignStart, Padding: core.Symmetric(2, 6), CornerRadius: p.Radii.SM, Background: p.wash(tone)},
		Children: []core.Node{core.Text{Content: text, ContentFunc: content, Style: core.Style{Color: p.Ink(tone), FlexShrink: core.Shrink(1), FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium}}}}
}

type NoticeProps struct {
	TestID                    string
	Tone                      Tone
	ToneFunc                  func() Tone
	Text, ActionLabel         string
	TextFunc, ActionLabelFunc func() string
	OnAction                  func()
}

// NoticeRow makes the entire notice actionable when its text is the link.
// Keep a single button even if a refresh adds or removes a distinct label.
func NoticeRow(cx *core.Scope, p Palette, n NoticeProps) core.Node {
	style := func() core.Style {
		tone := n.Tone
		if n.ToneFunc != nil {
			tone = n.ToneFunc()
		}
		return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(6, 8),
			Background: p.wash(tone), Color: p.Ink(tone), CornerRadius: p.Radii.MD}
	}
	text := core.Text{Content: n.Text, ContentFunc: n.TextFunc, Style: core.Style{FontSize: p.Font.XS, FlexGrow: 1, FlexShrink: core.Shrink(1)}}
	if n.OnAction == nil {
		return core.View{TestID: n.TestID, StyleFunc: style, Children: []core.Node{text}}
	}
	content := n.TextFunc
	if content == nil {
		content = func() string { return n.Text }
	}
	label := n.ActionLabelFunc
	if label == nil {
		label = func() string { return n.ActionLabel }
	}
	separate := core.NewMemo(cx, func() bool { return label() != "" && label() != content() })
	b := ActionButton(cx, p, ActionButtonProps{TestID: n.TestID, LabelFunc: label, Variant: Outline, OnPress: n.OnAction})
	outline, caption := b.Style, b.Children
	full := button(p, n.TestID, "", false, n.OnAction).Style
	full.Hover = &core.Style{Opacity: core.Alpha(.8)}
	b.Style = core.Style{}
	b.StyleFunc = func() core.Style {
		if separate.Get() {
			return outline
		}
		return full.Merge(style())
	}
	b.LabelFunc = func() string {
		if separate.Get() {
			return label()
		}
		return content()
	}
	b.Children = []core.Node{core.Show{
		When: separate.Get,
		Then: func(*core.Scope) core.Node { return core.Group(caption) },
		Else: func(*core.Scope) core.Node {
			return core.Group{text, core.Icon{SVG: lucide.ArrowUpRight(), Style: core.Style{FontSize: 14}}}
		},
	}}
	return core.View{StyleFunc: func() core.Style {
		if separate.Get() {
			return style()
		}
		return core.Style{}
	}, Children: []core.Node{core.Show{When: separate.Get, Then: func(*core.Scope) core.Node { return text }}, b}}
}

func SectionHeader(_ *core.Scope, p Palette, title string, trailing core.Node) core.View {
	children := []core.Node{core.Text{Role: core.RoleHeader, Content: title, Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightSemibold, Color: p.Secondary, FlexGrow: 1, FlexShrink: core.Shrink(1)}}}
	if trailing != nil {
		children = append(children, trailing)
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinHeight: core.Pt(20)}, Children: children}
}

// KeyValueRow wraps detail values for review. Passing a Tone retains the
// tray's compact, single-line row with the full value in its tooltip.
func KeyValueRow[T string | Tone](p Palette, label, value string, idOrTone T) core.View {
	if id, ok := any(idOrTone).(string); ok {
		return core.View{TestID: id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 12, MinWidth: core.Pt(0)},
			Children: []core.Node{
				core.Text{Content: label, Style: core.Style{FontSize: p.Font.XS, Color: p.MutedForeground, MaxWidth: core.Pct(40)}},
				core.Text{Content: value, Style: core.Style{FontSize: p.Font.XS, Color: p.Foreground, FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
			}}
	}
	tone := Tone(idOrTone)
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12}, Tooltip: Tooltip(p, value),
		Children: []core.Node{
			core.Text{Content: label, Style: core.Style{FontSize: p.Font.XS, Color: p.MutedForeground}},
			core.Text{Content: value, MaxLines: 1, Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightMedium, Color: p.Ink(tone), TextAlign: core.TextAlignEnd, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
		}}
}

func Divider(p Palette) core.View {
	return core.View{Style: core.Style{Background: p.Border, Height: core.Pt(1), FlexShrink: core.Shrink(0)}}
}

type SegmentedOption struct {
	Value, Label, TestID string
}

type SegmentedControlProps struct {
	TestID, Label string
	Options       []SegmentedOption
	Value         func() string
	Disabled      func() bool
	OnChange      func(string)
}

// SegmentedControl renders a compact single-choice pill bar for switching
// between mutually exclusive input modes without crowding the form.
func SegmentedControl(_ *core.Scope, p Palette, props SegmentedControlProps) core.View {
	children := make([]core.Node, 0, len(props.Options))
	for _, opt := range props.Options {
		value := opt.Value
		selected := func() bool { return props.Value != nil && props.Value() == value }
		b := base.Button{
			TestID:   opt.TestID,
			Label:    opt.Label,
			Disabled: props.Disabled,
			Selected: selected,
			OnPress: func(core.PressEvent) {
				if props.Disabled != nil && props.Disabled() {
					return
				}
				if props.OnChange != nil {
					props.OnChange(value)
				}
			},
			StyleFunc: func() core.Style {
				s := core.Style{
					Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
					CornerRadius: p.Radii.SM, Padding: core.Symmetric(3, 8), MinHeight: core.Pt(22),
					Color:        p.MutedForeground,
					Hover:        &core.Style{Color: p.Foreground},
					Disabled:     &core.Style{Opacity: core.Alpha(.45)},
					FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
				}
				if selected() {
					s.Background = p.Card
					s.Color = p.Foreground
					s.BorderWidth = 1
					s.BorderColor = p.Border
				}
				return s
			},
			Children: []core.Node{core.Text{
				Content: opt.Label,
				Style:   core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium},
			}},
		}
		children = append(children, b)
	}
	return core.View{
		TestID: props.TestID, Role: core.RoleGroup, Label: props.Label,
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, Padding: core.All(2),
			CornerRadius: p.Radii.MD, Background: p.Muted, BorderWidth: 1, BorderColor: p.Border,
			FlexShrink: core.Shrink(0),
		},
		Children: children,
	}
}

type HelpPopoverProps struct {
	TestID, Label string
	Icon          func() *core.SVG
	Placement     core.Placement
	Content       []core.Node
}

// HelpPopover shows supporting guidance on demand so routine windows stay quiet.
func HelpPopover(_ *core.Scope, p Palette, props HelpPopoverProps) core.Node {
	icon := props.Icon
	if icon == nil {
		icon = lucide.CircleQuestionMark
	}
	placement := props.Placement
	if placement == 0 {
		placement = core.PlaceBottom
	}
	return base.Popover{
		TestID: props.TestID, Label: props.Label, Placement: placement, Margin: 8, Offset: 4,
		Tooltip: Tooltip(p, props.Label),
		Style: core.Style{
			Width: core.Pt(24), Height: core.Pt(24), FlexShrink: core.Shrink(0),
			CornerRadius: p.Radii.SM, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Color:        p.MutedForeground,
			Hover:        &core.Style{Background: p.Muted, Color: p.Foreground},
			FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
		},
		PopupStyle: core.Style{
			Background: p.Popover, Color: p.Foreground, CornerRadius: p.Radii.LG,
			BorderWidth: 1, BorderColor: p.Border, Padding: core.Symmetric(10, 12),
			Gap: 6, MaxWidth: core.Pt(300),
		},
		Trigger:  core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}},
		Children: props.Content,
	}
}
