package nativeui

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

type WindowScaffoldProps struct {
	TestID, Label        string
	Palette              Palette
	Locale               prefs.Locale
	Header, Body, Footer core.Node
	CompactBody          bool
	ScrollRef            *core.Ref
}

// WindowScaffold keeps decisions visible while details scroll. Pass a root
// TestID such as "raw.root" for raw.header, raw.scroll and raw.footer.
func WindowScaffold(cx *core.Scope, props WindowScaffoldProps) core.Node {
	p := props.Palette
	prefix := strings.TrimSuffix(props.TestID, ".root")
	id := func(part string) string {
		if prefix == "" {
			return ""
		}
		return prefix + "." + part
	}
	// Block default Enter activation across the window without FocusWithin:
	// FocusWithin outranks descendant controls (such as base.Select) that
	// bind their own Enter without FocusWithin.
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() {})
	root := core.View{
		TestID: props.TestID, Role: core.RoleRegion, Label: props.Label,
		Style: core.Style{
			Width: core.Pct(100), Height: core.Pct(100), Overflow: core.Hidden,
			Background: p.Background, Color: p.Foreground, Language: string(props.Locale),
		},
	}
	fixed := core.Style{FlexShrink: core.Shrink(0), Padding: core.Symmetric(10, 16), Gap: 6}
	if props.Header != nil {
		root.Children = append(root.Children, core.View{TestID: id("header"), Style: fixed, Children: []core.Node{props.Header}})
	}
	body := core.Style{Padding: core.Symmetric(10, 16), Gap: 10, MinWidth: core.Pt(0)}
	if props.CompactBody {
		body.Padding, body.Gap = core.Symmetric(4, 16), 5
	}
	root.Children = append(root.Children, core.Scroll{
		TestID: id("scroll"), Ref: props.ScrollRef, AnchorContent: true,
		Style:    core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{core.View{Style: body, Children: []core.Node{props.Body}}},
	})
	if props.Footer != nil {
		fixed.Borders, fixed.BorderColor = core.Edges{Top: 1}, p.Border
		root.Children = append(root.Children, core.View{TestID: id("footer"), Style: fixed, Children: []core.Node{props.Footer}})
	}
	return root
}

// BlockEnterKey returns the ref to attach to the guarded region. Space and
// pointer presses remain explicit actions. Other regions retain their bindings.
func BlockEnterKey(cx *core.Scope) *core.Ref {
	ref := &core.Ref{}
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways, FocusWithin: ref, Repeat: true}, func() {})
	return ref
}

// GuardNoDefaultEnter guards controls outside a WindowScaffold.
func GuardNoDefaultEnter(node core.Node) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		return core.View{Ref: BlockEnterKey(cx), Children: []core.Node{node}}
	})
}

func DetailCard(p Palette, testID string, children ...core.Node) core.View {
	return core.View{TestID: testID, Style: core.Style{
		MinWidth: core.Pt(0), Background: p.Card, BorderWidth: 1, BorderColor: p.Border,
		CornerRadius: p.Radii.LG, Padding: core.Symmetric(10, 12), Gap: 8,
	}, Children: children}
}

type RiskCalloutProps struct {
	Compact             bool
	TestID, Title, Body string
	Tone                Tone
	Icon                func() *core.SVG
}

func RiskCallout(_ *core.Scope, p Palette, props RiskCalloutProps) core.Node {
	tone := props.Tone
	if tone == "" {
		tone = ToneWarning
	}
	padding, gap, leading := core.Symmetric(8, 10), core.Points(4), float32(1.4)
	if props.Compact {
		padding, gap, leading = core.Symmetric(3, 8), 2, 1.2
	}
	box := core.View{TestID: props.TestID, Style: core.Style{
		Direction: core.Row, Gap: 8, Padding: padding, CornerRadius: p.Radii.MD,
		Background: p.wash(tone), Color: p.Ink(tone),
	}}
	if props.Icon != nil {
		box.Children = append(box.Children, core.Icon{SVGFunc: props.Icon, Style: core.Style{
			Width: core.Pt(16), Height: core.Pt(16), AlignSelf: core.AlignStart,
			Margin: core.Edges{Top: 1}, FlexShrink: core.Shrink(0),
		}})
	}
	content := core.View{Style: core.Style{Gap: gap, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}
	if props.Title != "" {
		content.Children = append(content.Children, core.Text{Content: props.Title, Style: core.Style{FontSize: p.Font.SM, FontWeight: core.FontWeightSemibold}})
	}
	if props.Body != "" {
		content.Children = append(content.Children, core.Text{Content: props.Body, Style: core.Style{FontSize: p.Font.XS, LineHeightMultiple: leading}})
	}
	box.Children = append(box.Children, content)
	return box
}

type CheckboxRowProps struct {
	TestID, Title, Description string
	Badge                      core.Node
	Checked, Disabled          func() bool
	OnChange                   func(bool)
}

func CheckboxRow(_ *core.Scope, p Palette, props CheckboxRowProps) core.Node {
	text := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 3},
		Children: []core.Node{core.Text{Content: props.Title, Style: core.Style{Color: p.Foreground, FontSize: p.Font.SM, FontWeight: core.FontWeightMedium}}}}
	if props.Description != "" {
		text.Children = append(text.Children, core.Text{Content: props.Description, Style: core.Style{Color: p.MutedForeground, FontSize: p.Font.XS}})
	}
	row := base.Checkbox{
		TestID: props.TestID, Label: props.Title, Hint: props.Description,
		Checked: props.Checked, Disabled: props.Disabled, OnChange: props.OnChange,
		Style: core.Style{
			Direction: core.Row, AlignItems: core.AlignStart, Gap: 8, Padding: core.Symmetric(6, 4), CornerRadius: p.Radii.MD,
			Hover: &core.Style{Background: p.Muted}, Disabled: &core.Style{Opacity: core.Alpha(.45)},
			FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
		},
		IndicatorStyle: core.Style{
			Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0), CornerRadius: p.Radii.SM,
			AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, BorderWidth: 1, BorderColor: p.Secondary,
			Checked: &core.Style{Background: p.PrimaryFill, BorderColor: p.PrimaryFill},
		},
		Indicator: core.Show{When: props.Checked, Then: func(*core.Scope) core.Node {
			return core.Icon{SVGFunc: lucide.Check, Style: core.Style{Color: p.PrimaryFillForeground, FontSize: p.Font.SM}}
		}},
		Children: []core.Node{text},
	}
	if props.Badge != nil {
		row.Children = append(row.Children, props.Badge)
	}
	return row
}

type PasswordInputProps struct {
	Ref                    *core.Ref
	TestID, Label          string
	Placeholder            string
	Value                  func() string
	OnChange               func(string)
	OnSubmit               func(string)
	Disabled, Invalid      func() bool
	Revealable             bool
	RevealTestID           string
	RevealLabel, HideLabel string
	Revealed               *core.Signal[bool]
}

// PasswordInput leaves Unicode length validation and clearing to its caller.
// NSGo's MaxLength counts UTF-16 units and would silently truncate passwords.
func PasswordInput(cx *core.Scope, p Palette, props PasswordInputProps) core.Node {
	if !props.Revealable {
		return TextInput(cx, p, core.Input{
			Ref: props.Ref, TestID: props.TestID, Label: props.Label, Placeholder: props.Placeholder,
			Masked: true, Value: props.Value, OnChange: props.OnChange, OnSubmit: props.OnSubmit,
			Disabled: props.Disabled, Invalid: props.Invalid,
		})
	}
	revealed := props.Revealed
	if revealed == nil {
		revealed = core.NewSignal(cx, false)
	}
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		disabled := props.Disabled != nil && props.Disabled()
		empty := props.Value != nil && props.Value() == ""
		background := cx.Env().Lifecycle() == core.LifecycleBackground
		if (disabled || empty || background) && revealed.Get() {
			revealed.Set(false)
		}
	})
	ref := props.Ref
	if ref == nil {
		ref = &core.Ref{}
	}
	toggle := base.Button{
		TestID:   props.RevealTestID,
		Disabled: props.Disabled,
		Selected: revealed.Get,
		LabelFunc: func() string {
			if revealed.Get() {
				return props.HideLabel
			}
			return props.RevealLabel
		},
		OnPress: func(core.PressEvent) {
			if props.Disabled != nil && props.Disabled() {
				return
			}
			revealed.Set(!revealed.Get())
		},
		StyleFunc: func() core.Style {
			s := core.Style{
				Width: core.Pt(26), Height: core.Pt(26), FlexShrink: core.Shrink(0),
				Margin: core.Edges{Right: 4}, CornerRadius: p.Radii.SM,
				AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
				Color:        p.MutedForeground,
				Hover:        &core.Style{Background: p.Muted, Color: p.Foreground},
				FocusVisible: &core.Style{OutlineColor: p.Ring, OutlineWidth: 2, OutlineOffset: -2},
				Disabled:     &core.Style{Opacity: core.Alpha(.45)},
			}
			if revealed.Get() {
				s.Background = p.Accent
				s.Color = p.AccentForeground
			}
			return s
		},
		Children: []core.Node{core.Show{
			When: revealed.Get,
			Then: func(*core.Scope) core.Node {
				return core.Icon{SVGFunc: lucide.EyeOff, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}
			},
			Else: func(*core.Scope) core.Node {
				return core.Icon{SVGFunc: lucide.Eye, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}
			},
		}},
	}
	field := core.Dynamic(func(*core.Scope) core.Node {
		return core.Input{
			Ref: ref, TestID: props.TestID, Label: props.Label, Placeholder: props.Placeholder,
			Masked: !revealed.Get(), NoAutoCorrect: true,
			Value: props.Value, OnChange: props.OnChange, OnSubmit: props.OnSubmit,
			Disabled: props.Disabled, Invalid: props.Invalid,
			OnFocus: func() { focused.Set(true) },
			OnBlur:  func() { focused.Set(false) },
			Style: core.Style{
				FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
				MinHeight: core.Pt(32), Padding: core.Edges{Top: 6, Bottom: 6, Left: 10, Right: 4},
				FontSize: p.Font.SM, Color: p.Foreground, Background: core.Transparent,
			},
		}
	})
	return core.View{
		StyleFunc: func() core.Style {
			border := p.Border
			if props.Invalid != nil && props.Invalid() {
				border = p.Danger
			} else if focused.Get() {
				border = p.Ring
			}
			s := core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, MinWidth: core.Pt(0), MinHeight: core.Pt(34),
				CornerRadius: p.Radii.MD, BorderWidth: 1, BorderColor: border, Background: p.Card,
			}
			if props.Disabled != nil && props.Disabled() {
				s.Opacity = core.Alpha(.45)
			}
			return s
		},
		Children: []core.Node{field, toggle},
	}
}

func inputStyle(p Palette) core.Style {
	return core.Style{
		MinWidth: core.Pt(0), MinHeight: core.Pt(34), Padding: core.Symmetric(6, 10),
		CornerRadius: p.Radii.MD, BorderWidth: 1, BorderColor: p.Border,
		FontSize: p.Font.SM, Color: p.Foreground, Background: p.Card,
		Focus: &core.Style{BorderColor: p.Ring}, AriaInvalid: &core.Style{BorderColor: p.Danger},
		Disabled: &core.Style{Opacity: core.Alpha(.45)},
	}
}

func TextInput(_ *core.Scope, p Palette, input core.Input) core.Input {
	input.NoAutoCorrect = true
	input.Style = inputStyle(p)
	return input
}

type SelectProps struct {
	TestID, Label, Placeholder string
	Items                      []base.SelectItem
	Value                      func() string
	OnChange                   func(string)
	Disabled                   func() bool
}

// Select keeps the display title separate from the chosen value. An empty
// value is the placeholder, never an implicit selection of the first item.
func Select(_ *core.Scope, p Palette, props SelectProps) core.Node {
	style := inputStyle(p)
	style.Direction, style.AlignItems, style.Gap = core.Row, core.AlignCenter, 6
	style.FocusVisible = &core.Style{BorderColor: p.Ring}
	title := func() string {
		value := props.Value()
		for _, item := range props.Items {
			if item.Value == value {
				return item.Title
			}
		}
		return props.Placeholder
	}
	return base.Select{
		TestID: props.TestID, Label: props.Label, Disabled: props.Disabled,
		Items: func() []base.SelectItem { return props.Items },
		Value: func() *string {
			v := props.Value()
			if v == "" {
				return nil
			}
			return &v
		},
		OnChange: func(v *string) {
			if v != nil {
				props.OnChange(*v)
			}
		},
		Style: style, Presentation: base.PresentPopup, Margin: 8,
		Trigger: core.Group{
			core.Text{ContentFunc: title, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
			core.Icon{SVGFunc: lucide.ChevronDown, Style: core.Style{FontSize: p.Font.SM, Color: p.Secondary}},
		},
		PopupStyle: core.Style{Background: p.Popover, Color: p.Foreground, CornerRadius: p.Radii.MD, BorderWidth: 1, BorderColor: p.Border, Padding: core.All(4)},
		ListStyle:  core.Style{MaxHeight: core.Pt(240)},
		ItemStyle: core.Style{Padding: core.Symmetric(6, 8), MinHeight: core.Pt(28), CornerRadius: p.Radii.SM, FontSize: p.Font.SM,
			Selected: &core.Style{Background: p.Accent, Color: p.AccentForeground},
			Focus:    &core.Style{Background: p.Muted}, Hover: &core.Style{Background: p.Muted}},
	}
}
