package traypanel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestQuotaStatesAndAppearance(t *testing.T) {
	for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
		t.Run(string(locale), func(t *testing.T) {
			var push func(*QuotaModel)
			m := QuotaModel{Locale: locale, ThemePref: prefs.ThemeSystem, UseMaterial: true}
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return MountQuota(cx, &m, QuotaActions{}, func(update func(*QuotaModel), _ func()) { push = update })
			}, nsgotest.Size(340, 720), nsgotest.Environment(env(false)), nsgotest.WallTime(fixed))
			set := func(next QuotaModel) { push(&next); app.Settle() }
			check := func(id, key string, vars ...string) {
				t.Helper()
				if !prefs.HasKey(locale, key) || app.Find("id:quota."+id).Text != prefs.T(locale, key, vars...) {
					t.Fatalf("incorrect %s for %s: %q want %q", id, key, app.Find("id:quota."+id).Text, prefs.T(locale, key, vars...))
				}
			}
			check("title", "tray.quotaTitle")
			check("unread", "tray.quotaUnread")
			if app.Exists("id:quota.empty") || app.Exists("id:quota.updated") || app.Find("id:quota.root").Style.Background != nativeui.Theme(false).Popover {
				t.Fatal("unread state or opaque fallback")
			}
			app.SetEnvironment(env(true))
			if app.Find("id:quota.root").Style.Background != nativeui.Theme(true).Popover {
				t.Fatal("system theme ignored")
			}
			empty := m
			empty.ReadAt = fixed
			empty.ThemePref = prefs.ThemeLight
			set(empty)
			check("empty", "tray.quotaEmpty")
			check("updated", "tray.updatedAgo", "ago", prefs.T(locale, "common.justNow"))
			if app.Exists("id:quota.unread") || app.Find("id:quota.root").Style.Background != nativeui.Theme(false).Popover {
				t.Fatal("empty light state")
			}
			fresh := empty
			fresh.Plans = plans(1)
			fresh.ThemePref = prefs.ThemeDark
			set(fresh)
			if app.Exists("id:quota.empty") || app.Find("id:quota.root").Style.Background != nativeui.Theme(true).Popover {
				t.Fatal("fresh dark state")
			}
			for _, remaining := range []bool{false, true} {
				next := fresh
				next.Plans = plans(1)
				next.QuotaRemainingMode = remaining
				mode, value, percent := "tray.quotaUsedColumn", "usage.usedPercent", "62"
				if remaining {
					mode, value, percent = "tray.quotaRemainingColumn", "usage.remainingPercent", "38"
					next.Plans[0].Windows[0].Percent = 38
				}
				set(next)
				if app.Find("id:quota.mode").Children[0].Text != prefs.T(locale, mode) || app.Find("id:tray.plan.s0.w0").Props.Value.Text != prefs.T(locale, value, "percent", percent) {
					t.Fatal("badge and meter disagree")
				}
			}
			app.Clock.SetWallTime(fixed.Add(10 * time.Minute))
			set(fresh)
			ago := prefs.T(locale, "common.minutesAgo", "count", "10")
			check("updated", "tray.updatedAgo", "ago", ago)
			app.Advance(31 * time.Second)
			check("updated", "tray.quotaStale", "ago", ago)
			app.Find("id:tray.plan.s0.w0")
		})
	}
}

func TestQuotaRefreshPreservesFocus(t *testing.T) {
	var push func(*QuotaModel)
	m := QuotaModel{Phase: PhaseReady, Locale: prefs.LocaleEn, ReadAt: fixed, Plans: plans(1)}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return MountQuota(cx, &m, QuotaActions{}, func(update func(*QuotaModel), _ func()) { push = update })
	}, nsgotest.Size(340, 720), nsgotest.Environment(env(false)), nsgotest.WallTime(fixed))
	for _, id := range []string{"id:quota.open", "id:quota.close", "id:quota.refresh"} {
		app.Focus(id)
		before := app.Find(id).ID
		for _, busy := range []bool{true, false} {
			next := m
			next.Refreshing = busy
			if !busy {
				next.Plans = plans(3)
				next.ReadAt = fixed.Add(time.Minute)
			}
			push(&next)
			app.Settle()
			app.Advance(31 * time.Second)
			if b := app.Find(id); b.ID != before || !b.Focused {
				t.Fatalf("%s lost focus on refresh, busy=%v", id, busy)
			}
		}
	}
}

func TestQuotaFittedViewportAndClock(t *testing.T) {
	for _, size := range []core.Size{{Width: 1280, Height: 720}, {Width: 1024, Height: 600}, {Width: 300, Height: 320}} {
		for _, scale := range []float32{1, 1.25} {
			t.Run(fmt.Sprintf("%gx%g/%g", size.Width, size.Height, scale), func(t *testing.T) {
				var w *desktop.Window
				var reset func()
				e := env(false)
				e.FontScale = scale
				bounds := core.Bounds{Size: size}
				e.Displays = []core.DisplayInfo{{ID: "main", Main: true, Frame: bounds, VisibleFrame: bounds, Scale: 1}}
				m := QuotaModel{Locale: prefs.LocaleEn, ReadAt: fixed, Plans: plans(48)}
				m.Plans[0].Name = strings.Repeat("Enterprise 订阅プラン ", 30)
				at := fixed.Add(80 * time.Second)
				m.Plans[0].Windows[0].ResetAt = &at
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					cx.SetMainView(func(*core.Scope) core.Node { return core.View{} })
					w = desktop.OpenPanel(cx, desktop.PanelOptions{Width: 1080, Height: 2880, FitContent: true}, func(cx *core.Scope) core.Node {
						return MountQuota(cx, &m, QuotaActions{}, func(_ func(*QuotaModel), r func()) { reset = r })
					})
				}, nsgotest.Environment(e), nsgotest.WallTime(fixed))
				app.Post(w.Show)
				app.Settle()
				s := app.Surface("index:1")
				root := s.Find("id:quota.root").Bounds().Size
				scroll := s.Find("id:quota.scroll")
				h := scroll.Bounds().Size.Height
				t.Logf("panel %v, scroll height %g, content %g", root, h, scroll.Content.Height)
				if root.Width != min(size.Width-16, 340*core.Points(scale)) || root.Height != size.Height-16 || h < root.Height*.6 || scroll.Content.Height <= h {
					t.Fatal("viewport did not fit")
				}
				if s.Find("id:quota.header").Props.WindowDrag != core.WindowDragOn || s.Find("id:quota.close").Bounds().Origin.X+28 > root.Width {
					t.Fatal("header controls clipped or not draggable")
				}
				s.FindMounted("id:tray.plan.s7.w5")
				if s.Exists("id:tray.plans.toggle") || s.Exists("id:tray.status") {
					t.Fatal("tray content leaked")
				}
				s.Scroll("id:quota.scroll", 500)
				if s.Find("id:quota.scroll").Offset.Y <= 0 {
					t.Fatal("scroll failed")
				}
				reset()
				app.Settle()
				const countdown = "id:tray.plan.s0.w0.reset"
				if s.Find(countdown).Text != "in 1m" {
					t.Fatal("initial countdown")
				}
				app.Post(w.Hide)
				app.Settle()
				app.Advance(2 * time.Minute)
				if s.FindMounted("id:quota.updated").Text != "Updated just now" || s.FindMounted(countdown).Text != "in 1m" {
					t.Fatal("hidden clock advanced")
				}
				app.Post(w.Show)
				app.Settle()
				if s.Find("id:quota.updated").Text != "Updated 2 min ago" || s.Find(countdown).Text != "Soon" {
					t.Fatal("clock failed to resume")
				}
			})
		}
	}
}

func TestQuotaDisplayAndMaterialChanges(t *testing.T) {
	e := env(false)
	e.OS = core.OSMacOS
	e.WindowMaterial = desktop.WindowMaterialPopover
	e.DisplayID = "large"
	e.Displays = []core.DisplayInfo{
		{ID: "large", Main: true, VisibleFrame: core.Bounds{Size: core.Size{Width: 1280, Height: 720}}},
		{ID: "small", VisibleFrame: core.Bounds{Size: core.Size{Width: 320, Height: 400}}},
	}
	q := QuotaModel{Locale: prefs.LocaleJa, ReadAt: fixed, Plans: plans(48), UseMaterial: true}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return MountQuota(cx, &q, QuotaActions{}, nil)
	}, nsgotest.Size(480, 720), nsgotest.Environment(e), nsgotest.WallTime(fixed))
	p := nativeui.Theme(false)
	if r := app.Find("id:quota.root"); r.Style.Background != p.CardTranslucent || r.Bounds().Size.Width != 340 {
		t.Fatal("material or default width")
	}
	e.DisplayID = "small"
	e.WindowMaterial = desktop.WindowMaterialNone
	app.SetEnvironment(e)
	if r := app.Find("id:quota.root"); r.Style.Background != p.Popover || r.Bounds().Size != (core.Size{Width: 304, Height: 384}) {
		t.Fatalf("display change did not refit: %v", r.Bounds())
	}
}

func TestQuotaHeaderRetainsFocusAcrossAppearanceChanges(t *testing.T) {
	for _, id := range []string{"id:quota.open", "id:quota.close", "id:quota.refresh"} {
		t.Run(id, func(t *testing.T) {
			var push func(*QuotaModel)
			q := QuotaModel{Phase: PhaseReady, Locale: prefs.LocaleEn, ThemePref: prefs.ThemeSystem}
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return MountQuota(cx, &q, QuotaActions{}, func(update func(*QuotaModel), _ func()) { push = update })
			}, nsgotest.Size(340, 720), nsgotest.Environment(env(false)))
			app.Focus(id)
			before := app.Find(id).ID
			check := func() {
				t.Helper()
				if b := app.Find(id); b.ID != before || !b.Focused {
					t.Fatalf("%s lost focus or remounted", id)
				}
			}
			app.SetEnvironment(env(true))
			check()
			if app.Find("id:quota.header").Style.BorderColors.Bottom != nativeui.Theme(true).Border {
				t.Fatal("control did not follow system theme")
			}
			left := q
			left.QuotaRemainingMode = true
			push(&left)
			app.Settle()
			check()
			if app.Find("id:quota.mode").Children[0].Text != prefs.T(q.Locale, "tray.quotaRemainingColumn") {
				t.Fatal("mode badge did not update")
			}
			light := left
			light.ThemePref, light.Locale = prefs.ThemeLight, prefs.LocaleJa
			push(&light)
			app.Settle()
			check()
			if app.Find("id:quota.header").Style.BorderColors.Bottom != nativeui.Theme(false).Border ||
				app.Find("id:quota.open").Props.Label != prefs.T(light.Locale, "tray.open") {
				t.Fatal("stale header palette or accessible label")
			}
		})
	}
}

func TestQuotaRefreshRequiresReadyCore(t *testing.T) {
	var push func(*QuotaModel)
	presses := 0
	q := QuotaModel{Phase: PhaseReady, Locale: prefs.LocaleEn}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return MountQuota(cx, &q, QuotaActions{Refresh: func() { presses++ }},
			func(update func(*QuotaModel), _ func()) { push = update })
	}, nsgotest.Size(340, 720), nsgotest.Environment(env(false)))
	const id = "id:quota.refresh"
	app.Focus(id)
	for _, state := range []struct {
		phase Phase
		busy  bool
		want  int
	}{{PhaseReady, true, 0}, {PhaseReady, false, 1}, {PhaseStopping, false, 1}, {PhaseStopped, false, 1}} {
		next := q
		next.Phase, next.Refreshing = state.phase, state.busy
		push(&next)
		app.Settle()
		props := app.Find(id).Props
		if props.Disabled != (state.phase != PhaseReady) || props.Busy != state.busy {
			t.Fatalf("incorrect refresh state for %+v", state)
		}
		if state.phase == PhaseReady && !app.Find(id).Focused {
			t.Fatal("refresh dropped keyboard focus")
		}
		app.Key("Enter")
		if presses != state.want {
			t.Fatalf("unexpected presses %d for %+v", presses, state)
		}
	}
}

func TestQuotaClockLifecycle(t *testing.T) {
	for _, kind := range []string{"quota", "tray"} {
		t.Run(kind, func(t *testing.T) {
			e := env(false)
			q := QuotaModel{Locale: prefs.LocaleEn, Phase: PhaseReady, ReadAt: fixed}
			m := ready()
			var update func()
			var w *desktop.Window
			app := nsgotest.StartApp(t, func(cx *core.Scope) {
				cx.SetMainView(func(*core.Scope) core.Node { return core.View{} })
				w = desktop.OpenPanel(cx, desktop.PanelOptions{Width: 360, Height: 720}, func(cx *core.Scope) core.Node {
					if kind == "quota" {
						return MountQuota(cx, &q, QuotaActions{}, func(push func(*QuotaModel), _ func()) {
							update = func() { push(&q) }
						})
					}
					return Mount(cx, &m, Actions{}, func(push func(*Model), _ func()) {
						update = func() { push(&m) }
					})
				})
			}, nsgotest.Environment(e), nsgotest.WallTime(fixed))
			app.Post(w.Show)
			app.Settle()
			s := app.Surface("index:1")
			check := func(want string) {
				t.Helper()
				if got := s.FindMounted("id:" + kind + ".updated").Text; got != want {
					t.Fatalf("clock in lifecycle %v: got %q want %q", e.Lifecycle, got, want)
				}
			}
			check("Updated just now")
			e.Lifecycle = core.LifecycleBackground
			app.SetEnvironment(e)
			app.Advance(2 * time.Minute)
			check("Updated just now")
			update()
			app.Settle()
			check("Updated just now")
			e.Lifecycle = core.LifecycleInactive
			app.SetEnvironment(e)
			check("Updated 2 min ago")
			app.Advance(61 * time.Second)
			check("Updated 3 min ago")
			e.Lifecycle = core.LifecycleActive
			app.SetEnvironment(e)
			app.Advance(61 * time.Second)
			check("Updated 4 min ago")
		})
	}
}
