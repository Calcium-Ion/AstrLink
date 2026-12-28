package ui

import (
	"os"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// Exercise the real desktop router and window services without starting Core,
// loading preferences or reading any application data.
func windowModel(t *testing.T, env core.Environment) (*nsgotest.App, *App, func(func())) {
	t.Helper()
	return windowModelWithRouter(t, env, bridge.NewRouter())
}

func windowModelWithRouter(t *testing.T, env core.Environment, router bridge.Router, options ...nsgotest.Option) (*nsgotest.App, *App, func(func())) {
	t.Helper()
	var native *shell.App
	m := nsgotest.StartApp(t, func(cx *core.Scope) {
		native = shell.New(cx, buildinfo.Current(), nil, router)
	}, append(options, nsgotest.Environment(env))...)
	if err := native.RegisterWindowMethods(); err != nil {
		t.Fatal(err)
	}
	native.Start(nil, nil)
	t.Cleanup(native.Finish)
	a := &App{h: host.New(), setDockVisible: shell.SetDockVisible, notifyApproval: shell.Notify, badges: newApprovalBadges(shell.SetBadge)}
	a.reclaim = NewReclaim(a.lookup)
	a.tray = newTray(a)
	run := func(fn func()) {
		done := make(chan struct{})
		go func() { defer close(done); fn() }()
		m.WaitUntil(time.Second, func() bool {
			select {
			case <-done:
				return true
			default:
				return false
			}
		})
	}
	return m, a, run
}

func TestHTMLCloseToTrayKeepsUnsavedEditsThroughReclaim(t *testing.T) {
	m, a, run := windowModel(t, core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop})
	timers := make(chan func(), 2)
	a.reclaim.after = func(_ time.Duration, fn func()) { timers <- fn }
	a.reclaim.Hold(host.MainLabel, true)
	a.notices.seen = map[string]bool{noticeHiddenToTray: true}
	a.h.OnMainWindowOpened(func(w *shell.Surface) {
		w.OnClosing(func() { a.hideMainToTray(w) })
		w.Show()
	})
	run(func() { a.h.OpenMainWindow() })
	main := a.h.MainWindow()
	page := m.Surface("index:0")
	page.PostMessage("id:desktop-page", `{"v":1,"kind":"ready","document":"draft"}`)
	page.PostMessage("id:desktop-page", `{"v":1,"kind":"call","document":"draft","id":"1","method":"window.control","args":[{"action":"close"}]}`)
	m.WaitUntil(time.Second, func() bool { return len(timers) == 1 })
	run(<-timers)
	if main.IsDestroyed() || a.h.MainWindow() != main || len(timers) != 1 {
		t.Fatal("reclaim released the held page")
	}
	run(a.ShowMain)
	run(<-timers)
	if a.h.MainWindow() != main || m.Quits != 0 {
		t.Fatal("show rebuilt the window containing unsaved edits")
	}
}

func TestInspectorFocusAllowsMainWindowNotifications(t *testing.T) {
	if _, ok := any((*core.Window)(nil)).(interface{ Focused() bool }); !ok {
		if os.Getenv("ASTRLINK_NSGO_PATCHED") == "1" {
			t.Fatal("patched NSGo must provide per-window native focus")
		}
		t.Skip("requires per-window native focus")
	}
	m, a, run := windowModel(t, core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop})
	a.h.OnMainWindowOpened(func(w *shell.Surface) { w.Show() })
	p := acpPermission{turn: "t1", id: "ask", title: "Run tests"}
	run(func() {
		a.h.OpenMainWindow()
		a.announceACPPermission(t.Context(), p)
	})
	if len(m.Notifications) != 0 {
		t.Fatal("focused main window received an unnecessary notification")
	}
	page := m.Surface("index:0")
	page.PostMessage("id:desktop-page", `{"v":1,"kind":"ready","document":"main"}`)
	main := a.h.MainWindow()
	ctx := bridge.ContextWithCaller(t.Context(), bridge.Caller{WindowID: main.ID, Epoch: 1, Label: main.Label})
	run(func() {
		inspector := shell.NewWindow("trajectory-inspector-1", shell.WindowOptions{Title: "inspector", Width: 420, Height: 420})
		inspector.Show()
		state, err := a.h.WindowService().WindowState(ctx)
		if err != nil || state.Focused || !inspector.IsFocused() || !main.IsVisible() || main.IsMinimized() {
			t.Errorf("wrong notification eligibility or window state: %+v, %v", state, err)
		}
		a.announceACPPermission(t.Context(), p)
	})
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
	if m.Notifications[0].ID != acpPermissionPrefix+p.turn+"/"+p.id {
		t.Fatal("inspector focus suppressed the ACP permission notification")
	}
}

func TestWaylandRawApprovalUsesOneLocalizedActionableNotification(t *testing.T) {
	m, a, run := windowModel(t, core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop})
	run(func() { a.presentRawApproval(t.Context(), false) })
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
	if len(m.Opened) != 0 || len(m.Notifications) != 1 {
		t.Fatalf("windows %d, notices %d", len(m.Opened), len(m.Notifications))
	}
	n := m.Notifications[0]
	if len(n.Actions) != 1 || n.Actions[0].ID != "open" || n.Actions[0].Title != prefs.T(a.locale(), "host.notification.review") ||
		n.ID != ApprovalLabel || n.Title != prefs.T(a.locale(), "host.rawAccess.notificationTitle") ||
		n.Body == "" || n.Body != prefs.T(a.locale(), "host.rawAccess.notificationBody") {
		t.Fatalf("wrong approval notification: %+v", n)
	}
}

func TestTrayPopoverTransparencyFollowsCompositor(t *testing.T) {
	for _, os := range []core.OS{core.OSLinux, core.OSMacOS, core.OSWindows} {
		for _, supported := range []bool{false, true} {
			t.Run("panel", func(t *testing.T) {
				env := core.Environment{OS: os, Idiom: core.IdiomDesktop}
				env.WindowCapabilities.Transparent = supported
				m, a, run := windowModel(t, env)
				run(func() { a.tray.buildPopover(&shell.Tray{}) })
				want := desktop.WindowMaterialPopover
				if os == core.OSLinux {
					want = desktop.WindowMaterialNone
				}
				if len(m.Opened) != 1 {
					t.Fatalf("panel count %d", len(m.Opened))
				}
				panel := m.Surface("index:0")
				if c := panel.Config(); c.Kind != nsgotest.SurfacePanel || c.Transparent || !c.HideOnBlur || c.Material != want || len(panel.QueryMounted("id:desktop-page")) != 0 || len(panel.QueryMounted("id:tray.root")) != 1 {
					t.Fatalf("native panel on %v (transparent support %v): %+v", os, supported, c)
				}
			})
		}
	}
}

func TestRawReviewRequiresNativeTrayAction(t *testing.T) {
	f := reviewTest(t, true)
	action := TrayAction{Kind: TrayRawAccess}
	if err := (Tray{f.a}).TrayAction(action); err != bridge.ErrUnauthorized {
		t.Fatalf("bound raw review returned %v", err)
	}
	if len(f.m.Opened) != 0 || f.r.reads.Load() != 0 {
		t.Fatal("bound tray action opened raw review")
	}
	f.run(func() {
		if err := f.a.tray.perform(action); err != nil {
			t.Error(err)
		}
	})
	assertNativeApproval(t, f.m, f.router, "id:raw.root")
}

func TestOnlyMainCanReopenPluginReview(t *testing.T) {
	f := newPluginFixture(t, false)
	f.p.Owner = host.CallerLabel
	id := f.hold(t, "notes")
	for _, label := range []string{"trajectory-inspector-1", ApprovalLabel, control.PluginApprovalLabel, host.MainLabel} {
		ctx := bridge.ContextWithCaller(t.Context(), bridge.Caller{WindowID: 1, Epoch: 1, Label: label})
		f.run(func() {
			ok, err := f.p.OpenPluginApproval(ctx)
			if label == host.MainLabel {
				if !ok || err != nil {
					t.Errorf("main reopen: %v, %v", ok, err)
				}
			} else if ok || err != bridge.ErrUnauthorized {
				t.Errorf("%s reopen: %v, %v", label, ok, err)
			}
		})
		if label != host.MainLabel && len(f.m.Opened) != 0 {
			t.Fatalf("%s opened plugin review", label)
		}
	}
	assertNativeApproval(t, f.m, f.router.trayRouter, "id:plugin.root")
	if pending := f.p.Approvals.Current(); pending == nil || pending.ID != id {
		t.Fatal("reopening decided the plugin change")
	}
}

func assertNativeApproval(t *testing.T, m *nsgotest.App, router *trayRouter, root string) {
	t.Helper()
	m.Settle()
	w := m.Surface(root)
	c := w.Config()
	if len(m.Opened) != 1 || c.Kind != nsgotest.SurfaceWindow || c.TitleBar != desktop.TitleBarDefault ||
		c.Main || c.HideOnBlur || c.NoActivate || !ordered(w) || len(w.QueryMounted(root)) != 1 ||
		len(w.QueryMounted("id:desktop-page")) != 0 || router.attached.Load() != 0 {
		t.Fatalf("expected a focused native approval window, got %+v, attachments %d", c, router.attached.Load())
	}
}
