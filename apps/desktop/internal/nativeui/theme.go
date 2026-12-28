// Package nativeui contains AstrLink's shared NSGo controls and design tokens.
package nativeui

import "github.com/nsgo-dev/nsgo/core"

type Tone string

const (
	ToneNeutral  Tone = "neutral"
	TonePositive Tone = "positive"
	ToneWarning  Tone = "warning"
	ToneDanger   Tone = "danger"
	TonePrimary  Tone = "primary"
)

type Radii struct{ SM, MD, LG, XL core.Points }
type FontSizes struct{ Micro, XS, SM, Base, LG, XL, XXL core.Points }

type Palette struct {
	Background, Card, Popover, CardTranslucent, Muted, Border                    core.Color
	Foreground, MutedForeground, Secondary, Ring                                 core.Color
	Primary, PrimaryForeground, PrimaryFill, PrimaryFillForeground, PrimaryHover core.Color
	Accent, AccentForeground                                                     core.Color
	Positive, PositiveForeground, PositiveWash                                   core.Color
	Mark, MarkForeground                                                         core.Color
	Warning, WarningForeground, WarningWash                                      core.Color
	Danger, DangerForeground, DangerWash, DangerFill, DangerFillForeground       core.Color
	ChartBar, ChartBarMuted                                                      core.Color
	Radii                                                                        Radii
	Font                                                                         FontSizes
}

// Theme mirrors src/styles/globals.css at the default 16pt rem. NSGo scales
// fonts with the system. Only material-backed panels use the translucent tint.
func Theme(dark bool) Palette {
	rgb := core.RGB
	p := Palette{
		Background: rgb(0xffffff), Card: rgb(0xffffff), Popover: rgb(0xffffff),
		Foreground: rgb(0x1a2a3d), Secondary: rgb(0x45566d), Muted: rgb(0xf4f5fa), MutedForeground: rgb(0x5e6b7f), Border: rgb(0xe5e7f0), Ring: rgb(0x3b82f6),
		Primary: rgb(0x1d4d87), PrimaryForeground: rgb(0xffffff), PrimaryHover: rgb(0x16345c),
		PrimaryFill: rgb(0x1d4d87), PrimaryFillForeground: rgb(0xffffff),
		Accent: rgb(0xe8f1fb), AccentForeground: rgb(0x2456a0),
		Positive: rgb(0x1f9d6b), PositiveForeground: rgb(0x14724f), PositiveWash: rgb(0xe9f7f1),
		Mark: rgb(0xffe785), MarkForeground: rgb(0x503800),
		Warning: rgb(0xd2911a), WarningForeground: rgb(0x8a6013), WarningWash: rgb(0xfcf4e4),
		Danger: rgb(0xc2384f), DangerForeground: rgb(0xa52c43), DangerWash: rgb(0xfdeef1),
		DangerFill: rgb(0xc2384f), DangerFillForeground: rgb(0xffffff),
	}
	if dark {
		p = Palette{
			Background: rgb(0x1a1c20), Card: rgb(0x202328), Popover: rgb(0x292d33),
			Foreground: rgb(0xcbd0d8), Secondary: rgb(0xadb5c0), Muted: rgb(0x262a30), MutedForeground: rgb(0x969eaa), Border: rgb(0x363c45), Ring: rgb(0x799bc4),
			Primary: rgb(0x91afd4), PrimaryForeground: rgb(0x1b2330), PrimaryHover: rgb(0x486c98),
			PrimaryFill: rgb(0x3d5f8a), PrimaryFillForeground: rgb(0xe4ebf4),
			Accent: rgb(0x2b3849), AccentForeground: rgb(0xaac0dc),
			Positive: rgb(0x78aa94), PositiveForeground: rgb(0x99bfac), PositiveWash: rgb(0x26362f),
			Mark: rgb(0x69500e), MarkForeground: rgb(0xffec9f),
			Warning: rgb(0xbfa16e), WarningForeground: rgb(0xcfb58d), WarningWash: rgb(0x373127),
			Danger: rgb(0xcd8c96), DangerForeground: rgb(0xd5a0a8), DangerWash: rgb(0x38292e),
			DangerFill: rgb(0x884453), DangerFillForeground: rgb(0xf3e5e8),
		}
	}
	p.Radii = Radii{4, 6, 8, 8}
	p.Font = FontSizes{11, 12, 13, 14, 17, 22, 28}
	p.CardTranslucent = p.Popover.Faded(.76)
	p.ChartBar, p.ChartBarMuted = p.Primary, p.MutedForeground.Faded(.35)
	return p
}

func (p Palette) Ink(t Tone) core.Color {
	switch t {
	case TonePositive:
		return p.PositiveForeground
	case ToneWarning:
		return p.WarningForeground
	case ToneDanger:
		return p.DangerForeground
	case TonePrimary:
		return p.Primary
	case ToneNeutral:
		return p.MutedForeground
	default:
		return p.Foreground
	}
}

func (p Palette) fill(t Tone) core.Color {
	switch t {
	case TonePositive:
		return p.Positive
	case ToneWarning:
		return p.Warning
	case ToneDanger:
		return p.Danger
	case TonePrimary:
		return p.Primary
	default:
		return p.MutedForeground
	}
}

func (p Palette) wash(t Tone) core.Color {
	switch t {
	case TonePositive:
		return p.PositiveWash
	case ToneWarning:
		return p.WarningWash
	case ToneDanger:
		return p.DangerWash
	case TonePrimary:
		return p.Accent
	default:
		return p.Muted
	}
}
