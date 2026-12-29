package nativeui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestFormatCountdown(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "0:00"}, {0, "0:00"}, {time.Nanosecond, "0:01"},
		{time.Minute - time.Millisecond, "1:00"}, {time.Hour - time.Millisecond, "1:00:00"},
		{time.Hour + 2*time.Minute + 250*time.Millisecond, "1:02:01"},
	} {
		if got := FormatCountdown(tc.d); got != tc.want {
			t.Errorf("FormatCountdown(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestFormatLocalDateTime(t *testing.T) {
	instant := time.Date(2026, 3, 4, 15, 6, 7, 0, time.Local).In(time.FixedZone("source", -10*3600))
	for locale, want := range map[prefs.Locale]string{
		prefs.LocaleEn:   "Mar 4, 2026, 3:06:07 PM",
		prefs.LocaleZhCN: "2026年3月4日 15:06:07",
		prefs.LocaleJa:   "2026/03/04 15:06:07",
	} {
		if got := FormatLocalDateTime(locale, instant); got != want {
			t.Errorf("%s local time = %q, want %q", locale, got, want)
		}
	}
}

func TestWindowScaffold(t *testing.T) {
	for _, size := range []struct{ width, height, screenW, screenH core.Points }{
		{440, 620, 1280, 720}, {460, 600, 1280, 720}, {380, 460, 1024, 600}, {380, 420, 400, 540},
	} {
		for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
			for _, dark := range []bool{false, true} {
				t.Run(fmt.Sprintf("%vx%v/%s/dark=%v", size.width, size.height, locale, dark), func(t *testing.T) {
					p := Theme(dark)
					scroll := &core.Ref{}
					display := core.Bounds{Size: core.Size{Width: size.screenW, Height: size.screenH}}
					env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop,
						Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}
					value := "<script>" + strings.Repeat("long-path/", 90)
					app := nsgotest.StartApp(t, func(cx *core.Scope) {
						desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.width, Height: size.height, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
							title := prefs.T(locale, "host.window.rawAccessApproval")
							row := func() core.Node {
								return core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{
									ActionButton(cx, p, ActionButtonProps{Label: "Once"}),
									ActionButton(cx, p, ActionButtonProps{Label: "Until lock", Variant: Outline}),
								}}
							}
							return WindowScaffold(cx, WindowScaffoldProps{
								TestID: "review.root", Label: title, Palette: p, Locale: locale, ScrollRef: scroll,
								Header: SectionHeader(cx, p, title, nil),
								Body: DetailCard(p, "details",
									KeyValueRow(p, "Path", value, "path"),
									RiskCallout(cx, p, RiskCalloutProps{Icon: lucide.Eye, Title: title, Body: strings.Repeat("Review details. ", 80), Tone: ToneDanger})),
								Footer: core.Group{row(), row()},
							})
						})
					}, nsgotest.Environment(env))
					w := app.Surface("id:review.root")
					root := w.Find("id:review.root")
					body := w.Find("id:review.scroll")
					footer := w.Find("id:review.footer").Frame
					t.Logf("body %v of %v pt, footer %v pt", body.Frame.Size.Height, size.height, footer.Size.Height)
					if root.Frame.Size != (core.Size{Width: size.width, Height: size.height}) || root.Style.Background != p.Background ||
						body.Frame.Size.Height < .6*size.height || body.Content.Height <= body.Frame.Size.Height ||
						footer.Origin.Y+footer.Size.Height != size.height || body.Frame.Origin.Y+body.Frame.Size.Height != footer.Origin.Y {
						t.Fatal(w.Dump())
					}
					path := w.Find("id:path")
					if v := path.Children[1]; v.Text != value || v.Frame.Size.Height <= 24 || v.Frame.Origin.X+v.Frame.Size.Width > path.Frame.Size.Width {
						t.Fatal("long value failed to wrap as plain text")
					}
					w.Scroll("id:review.scroll", 100)
					if body.Offset.Y <= 0 || w.Find("id:review.footer").Frame != footer {
						t.Fatal("scroll did not stay inside the body")
					}
					app.Post(func() { scroll.ScrollTo(core.Point{}, false) })
					app.Settle()
					if body.Offset.Y != 0 {
						t.Fatal("scroll ref did not reset the review")
					}
				})
			}
		}
	}
}

func TestCheckboxRow(t *testing.T) {
	var checked, disabled *core.Signal[bool]
	var updates *core.Signal[string]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		p := Theme(false)
		checked, disabled = core.NewSignal(cx, false), core.NewSignal(cx, false)
		updates = core.NewSignal(cx, "one")
		return core.View{Children: []core.Node{
			core.Text{ContentFunc: updates.Get},
			CheckboxRow(cx, p, CheckboxRowProps{
				TestID: "cap", Title: "Network", Description: "Allow requests", Badge: Badge(p, "HTTP", ToneWarning),
				Checked: checked.Get, Disabled: disabled.Get, OnChange: func(v bool) { checked.Set(v) },
			}),
			ActionButton(cx, p, ActionButtonProps{TestID: "next", Label: "Next"}),
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Press("role:checkbox Network")
	view := app.Find("id:cap")
	if !view.Props.Checked {
		t.Fatal("press did not check the row")
	}
	app.Focus("id:cap")
	app.Post(func() { updates.Set("two") })
	app.Settle()
	if !view.Focused || app.Find("id:cap").ID != view.ID {
		t.Fatal("unrelated update lost checkbox focus")
	}
	app.Key("Space")
	if view.Props.Checked {
		t.Fatal("Space did not uncheck the row")
	}
	app.Focus("id:next")
	app.Post(func() { disabled.Set(true) })
	app.Settle()
	app.Key("Tab")
	if !view.Props.Disabled || view.Focused || view.Props.Checked {
		t.Fatal("disabled checkbox was still interactive")
	}
}

func TestPasswordInput(t *testing.T) {
	var password *core.Signal[string]
	var disabled *core.Signal[bool]
	var change string
	p := Theme(true)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		password, disabled = core.NewSignal(cx, ""), core.NewSignal(cx, false)
		return PasswordInput(cx, p, PasswordInputProps{
			TestID: "password", Label: "Password", Placeholder: "Enter password", Value: password.Get,
			OnChange: func(v string) { change = v; password.Set(v) }, Disabled: disabled.Get,
			Invalid: func() bool { return len([]rune(password.Get())) > 128 },
		})
	})
	field := app.Find("id:password")
	if !field.Input.Masked || !field.Input.NoAutoCorrect || field.Input.MaxLength != 0 || field.Props.Label != "Password" ||
		field.Input.Placeholder != "Enter password" || field.Focused {
		t.Fatal("wrong password input configuration")
	}
	value := " " + strings.Repeat("🔑", 128)
	app.Type("id:password", value)
	if change != value || field.Text != value || !field.Props.Invalid || field.Style.BorderColor != p.Danger {
		t.Fatal("overlength input was truncated or not marked invalid")
	}
	app.KeyPress("id:password", "Enter")
	if field.Text != value {
		t.Fatal("Enter changed the password")
	}
	app.Post(func() { password.Set(""); disabled.Set(true) })
	app.Settle()
	if field.Text != "" || !field.Input.Disabled || field.Props.Invalid {
		t.Fatal("controlled input did not clear and disable")
	}
}

func TestBlockEnterKey(t *testing.T) {
	var presses string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		p := Theme(false)
		button := func(label string) core.Node {
			return ActionButton(cx, p, ActionButtonProps{TestID: label, Label: label, OnPress: func() { presses += label }})
		}
		return core.View{Children: []core.Node{
			GuardNoDefaultEnter(button("approve")), button("outside"),
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Focus("id:approve")
	app.Key("Enter")
	if presses != "" {
		t.Fatal("Enter activated a guarded button")
	}
	app.Key("Space")
	app.Press("id:approve")
	app.Focus("id:outside")
	app.Key("Enter")
	if presses != "approveapproveoutside" {
		t.Fatalf("unexpected button presses %q", presses)
	}
}

func TestRevealablePasswordInputAndSegmentedControl(t *testing.T) {
	var secret, mode *core.Signal[string]
	p := Theme(false)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		secret = core.NewSignal(cx, "")
		mode = core.NewSignal(cx, "manual")
		return core.View{Children: []core.Node{
			SegmentedControl(cx, p, SegmentedControlProps{
				TestID: "seg", Label: "Mode", Value: mode.Get, OnChange: mode.Set,
				Options: []SegmentedOption{
					{Value: "manual", Label: "Manual", TestID: "seg.manual"},
					{Value: "vault", Label: "Vault", TestID: "seg.vault"},
				},
			}),
			PasswordInput(cx, p, PasswordInputProps{
				TestID: "secret", Label: "Secret", Value: secret.Get, OnChange: secret.Set,
				Revealable: true, RevealTestID: "secret.reveal", RevealLabel: "Show", HideLabel: "Hide",
			}),
		}}
	})
	if !app.Find("id:secret").Input.Masked || !app.Find("id:seg.manual").Props.Selected {
		t.Fatal("unexpected initial state")
	}
	app.Type("id:secret", "s3cr3t")
	app.Press("id:secret.reveal")
	if app.Find("id:secret").Input.Masked {
		t.Fatal("reveal button did not show password")
	}
	app.Post(func() { secret.Set("") })
	app.Settle()
	if !app.Find("id:secret").Input.Masked {
		t.Fatal("clearing value did not re-mask password")
	}
	app.Press("id:seg.vault")
	if !app.Find("id:seg.vault").Props.Selected || app.Find("id:seg.manual").Props.Selected {
		t.Fatal("segmented control did not switch selection")
	}
}

func TestWindowScaffoldSelectAllowsEnterWhileBlockingDecisions(t *testing.T) {
	var approved, checked bool
	var chosen, secret string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		p := Theme(false)
		value := core.NewSignal(cx, "")
		remember := core.NewSignal(cx, false)
		password := core.NewSignal(cx, "")
		return WindowScaffold(cx, WindowScaffoldProps{
			TestID: "review.root", Label: "Review", Palette: p, Locale: prefs.LocaleEn,
			Body: core.Group{
				Select(cx, p, SelectProps{
					TestID: "region", Label: "Region", Placeholder: "Select",
					Items: []base.SelectItem{{Value: "eu", Title: "eu"}, {Value: "us", Title: "us"}},
					Value: value.Get, OnChange: func(v string) { chosen = v; value.Set(v) },
				}),
				PasswordInput(cx, p, PasswordInputProps{
					TestID: "secret", Label: "Secret", Value: password.Get,
					OnChange: func(v string) { secret = v; password.Set(v) },
				}),
				CheckboxRow(cx, p, CheckboxRowProps{
					TestID: "remember", Title: "Remember",
					Checked: remember.Get, OnChange: func(v bool) { checked = v; remember.Set(v) },
				}),
			},
			Footer: ActionButton(cx, p, ActionButtonProps{
				TestID: "approve", Label: "Approve", OnPress: func() { approved = true },
			}),
		})
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))

	app.Focus("id:region")
	app.Key("Enter")
	if !app.Exists("role:option eu") {
		t.Fatal("Enter did not open Select inside WindowScaffold")
	}
	app.Key("Down")
	app.Key("Enter")
	if app.Exists("role:option eu") || chosen != "us" {
		t.Fatalf("Enter did not confirm Select option: open=%v chosen=%q", app.Exists("role:option eu"), chosen)
	}

	app.Type("id:secret", "token")
	app.Key("Enter")
	app.Focus("id:remember")
	app.Key("Enter")
	app.Focus("id:approve")
	app.Key("Enter")
	if approved || checked || secret != "token" {
		t.Fatalf("Enter activated a guarded control: approved=%v checked=%v secret=%q", approved, checked, secret)
	}
}
