package ui

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

type credentialFixture struct {
	m      *nsgotest.App
	a      *App
	run    func(func())
	router *trayRouter
}

func newCredentialFixture(t *testing.T) *credentialFixture {
	t.Helper()
	router := &trayRouter{Router: bridge.NewRouter()}
	m, a, run := windowModelWithRouter(t, core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop}, router)
	shell.Current().OnLaunch(a.ShowMain, a.secondInstance, a.openURL, a.notificationPressed)
	shell.Current().OnNotificationAction(func(e shell.NotificationActionEvent) { a.notificationAction(a.h, e) })
	a.newCredentialWindow = shell.NewNativeWindow
	return &credentialFixture{m, a, run, router}
}

func credentialRequest(id string) credentialbroker.BrokerApproval {
	return credentialbroker.BrokerApproval{
		ID: id, Host: "api.example.org", Resource: "/v1/list?limit=3", Reason: "Check invoices",
		Agent: "Claude Code", Session: "Claude Code · b0a826fb", AllowRemember: true, ReusePath: "/v1/*",
		Scheme: "bearer", Sources: []string{"manual"},
	}
}

func (f *credentialFixture) present(t *testing.T, id string, inactive bool) (context.Context, context.CancelFunc, <-chan credentialbroker.BrokerAnswer) {
	t.Helper()
	return f.presentRequest(t, credentialRequest(id), inactive)
}

func (f *credentialFixture) presentRequest(t *testing.T, request credentialbroker.BrokerApproval, inactive bool) (context.Context, context.CancelFunc, <-chan credentialbroker.BrokerAnswer) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	answers := make(chan credentialbroker.BrokerAnswer, 2)
	review := credentialbroker.Review{Dismiss: cancel, Decide: func(answer credentialbroker.BrokerAnswer) error {
		answers <- answer
		cancel()
		return nil
	}}
	f.a.presentCredentialApproval(ctx, request, review, inactive)
	f.m.WaitUntil(time.Second, func() bool {
		return f.m.Badge == 1 && len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == CredentialApprovalPrefix+request.ID
	})
	return ctx, cancel, answers
}

func (f *credentialFixture) cleared(t *testing.T) {
	t.Helper()
	f.m.WaitUntil(time.Second, func() bool {
		return f.m.Badge == 0 && len(f.m.Notifications) == 0 && len(f.m.Surfaces()) == 0
	})
	if f.router.attached.Load() != 0 || f.a.h.MainWindow() != nil || f.m.Quits != 0 ||
		len(f.a.approvalSubscribers()) != 0 || f.a.badges.total() != 0 {
		t.Fatal("review leaked a subscription, used a WebView or affected main window lifetime")
	}
}

// The published NSGo model predates the macOS window option. Development
// and release builds must both record it in the patched surface config.
func checkCredentialPanel(t *testing.T, w *nsgotest.Surface, want bool) {
	t.Helper()
	panel := reflect.ValueOf(w.Config()).FieldByName("NonactivatingPanel")
	if !panel.IsValid() && os.Getenv("ASTRLINK_NSGO_PATCHED") != "1" {
		return
	}
	if !panel.IsValid() || panel.Bool() != want {
		t.Fatalf("expected NonactivatingPanel=%t, got %+v", want, w.Config())
	}
}

func TestCredentialApprovalNativeWindow(t *testing.T) {
	f := newCredentialFixture(t)
	m, a := f.m, f.a
	_, _, answers := f.present(t, "first", true)
	w := m.Surface("id:credential.root")
	checkCredentialPanel(t, w, false)
	cfg := w.Config()
	r := credentialRequest("first")
	wantW, wantH := credentialBaseSize(r)
	if cfg.Kind != nsgotest.SurfaceWindow || cfg.TitleBar != desktop.TitleBarDefault || cfg.Main || cfg.NoActivate ||
		cfg.HideOnBlur || ordered(w) || len(w.QueryMounted("id:desktop-page")) != 0 || f.router.attached.Load() != 0 ||
		cfg.Width != core.Points(wantW) || cfg.Height != core.Points(wantH) || cfg.Constraints != (desktop.WindowConstraints{MinWidth: 380, MinHeight: 360}) ||
		!slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool {
			return r.Action == nsgotest.WindowSetLevel && r.Level == desktop.WindowLevelFloating
		}) {
		t.Fatal("expected an independent, floating native window without automatic focus")
	}
	if _, patched := any((*desktop.Window)(nil)).(interface{ ShowInactive() }); patched &&
		!slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowShow }) {
		t.Fatal("no inactive show requested")
	}
	n := m.Notifications[0]
	if m.Surface("title:"+prefs.T(a.locale(), "host.window.credentialApproval")) != w ||
		n.Title != prefs.T(a.locale(), "host.credentialApproval.notificationTitle") ||
		n.Body != prefs.T(a.locale(), "host.credentialApproval.notificationBody") ||
		len(n.Actions) != 1 || n.Actions[0].ID != "open" || n.Actions[0].Title != reviewAction(a.locale()).Title {
		t.Fatal("missing localized window title or review action")
	}
	for _, sensitive := range []string{"example.org", "/v1/", "Claude", "b0a826fb", "invoices"} {
		if strings.Contains(n.Title+n.Body+n.ID, sensitive) {
			t.Fatal("sensitive metadata in notification")
		}
	}
	if !w.Exists("id:credential.scopeInfo") || !w.Exists("text:GET "+r.ReusePath) ||
		!w.Exists("text:"+prefs.T(a.locale(), "broker.agentRequest", "agent", r.Agent)) ||
		w.Find("id:credential.remember").Props.Checked || w.Find("id:credential.secret").Focused ||
		!w.Find("id:credential.secret").Input.Masked || !w.Exists("text:GET /v1/list?limit=3") || !w.Exists("text:https://api.example.org") {
		t.Fatal("unsafe defaults or missing destination")
	}
	m.PressNotification(n.ID)
	m.WaitUntil(time.Second, func() bool { return ordered(w) })
	assertNativeApproval(t, m, f.router, "id:credential.root")
	f.run(func() {
		s := windowByLabel(n.ID)
		if !s.IsNative() || !s.IsFocused() {
			t.Error("explicit press failed to focus the original request")
		}
	})
	w.Type("id:credential.secret", "test-key")
	w.KeyPress("id:credential.secret", "Enter")
	w.Focus("id:credential.allow")
	w.Key("Enter")
	if len(answers) != 0 || m.Badge != 1 || w.Find("id:credential.allow").Props.Disabled {
		t.Fatal("Enter activated a decision")
	}
	w.Press("id:credential.remember")
	for _, sub := range a.approvalSubscribers() {
		sub.preferences(prefs.Preferences{Locale: prefs.LocaleJa, Theme: prefs.ThemeDark})
	}
	m.Settle()
	if w.Find("id:credential.root").Style.Background != nativeui.Theme(true).Background ||
		m.Surface("title:"+prefs.T(prefs.LocaleJa, "host.window.credentialApproval")) != w ||
		w.Find("id:credential.allow").Props.Label != prefs.T(prefs.LocaleJa, "broker.allow15") ||
		w.FindMounted("id:credential.secret").Text != "test-key" || !w.FindMounted("id:credential.remember").Props.Checked ||
		len(w.QueryMounted("id:credential.rememberWarning")) != 1 {
		t.Fatal("locale or theme update lost the review state")
	}
	w.Press("id:credential.allow")
	f.cleared(t)
	if len(answers) != 1 {
		t.Fatal("missing or duplicate decision")
	}
	if got := <-answers; got.Source != "manual" || !got.Remember || got.Secret != "test-key" {
		t.Fatal("incorrect approval")
	}
}

func TestCredentialApprovalKeepsMainWindowBehind(t *testing.T) {
	input, err := agentinput.Parse([]byte(`{
		"reason":"Check backup",
		"fields":[{"id":"user","label":"User","type":"text"},{"id":"key","label":"Key","type":"secret"}],
		"target":{"type":"process","program":"backupctl","args":[{"field":"user"}],"stdin":{"field":"key"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	request := credentialbroker.BrokerApproval{
		ID: "panel", Scheme: "fields", Input: input, Fields: input.Fields, Reason: input.Reason,
		Resource: "macOS", Host: "/usr/bin/backupctl", Sources: []string{"manual"},
	}
	for _, via := range []string{"click", "tray", "notification"} {
		t.Run(via, func(t *testing.T) {
			f := newCredentialFixture(t)
			m := f.m
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, CanReadFrontmostApp: true}
			env.FrontmostApp.PID = os.Getpid()
			m.SetEnvironment(env)
			f.a.h.OnMainWindowOpened(func(w *shell.Surface) { w.Show() })
			f.run(func() { f.a.h.OpenMainWindow() })
			main := f.a.h.MainWindow()
			page := m.Surface("index:0")
			checkCredentialPanel(t, page, false)
			before := len(page.Window())

			// Leave the main window open and unminimized behind another app.
			env.Lifecycle, env.FrontmostApp.PID = core.LifecycleInactive, os.Getpid()+1
			m.SetEnvironment(env)
			_, _, answers := f.presentRequest(t, request, true)
			w := m.Surface("id:credential.root")
			checkCredentialPanel(t, w, true)
			if ordered(w) || w.Config().NoActivate {
				t.Fatal("the prompt must wait for the user but accept keyboard input")
			}
			// Changing apps while the prompt is pending invalidates the old
			// handoff target. Input must still leave the current app in front.
			if via != "click" {
				env.FrontmostApp.PID++
				m.SetEnvironment(env)
			}
			switch via {
			case "tray":
				f.a.FocusCredentialApproval("panel")
			case "notification":
				m.PressNotification(CredentialApprovalPrefix + "panel")
			}
			if via != "click" {
				m.WaitUntil(time.Second, func() bool { return ordered(w) })
			}
			w.Type("id:credential.field.0", "tester")
			w.Type("id:credential.field.1", "test-key")
			w.Press("id:credential.trust")
			w.Press("id:credential.allow")
			m.WaitUntil(time.Second, func() bool { return len(m.Surfaces()) == 1 })
			if len(answers) != 1 || !slices.Equal((<-answers).Values, []string{"tester", "test-key"}) || main != f.a.h.MainWindow() {
				t.Fatal("input did not complete independently of the main window")
			}
			f.run(func() {
				if !main.IsVisible() || main.IsMinimized() || main.IsFocused() {
					t.Error("the main window should stay open in the background")
				}
			})
			if slices.ContainsFunc(page.Window()[before:], func(r nsgotest.WindowRequest) bool {
				return r.Action == nsgotest.WindowShow || r.Action == nsgotest.WindowOrderFront ||
					r.Action == nsgotest.WindowHide || r.Action == nsgotest.WindowMinimize
			}) {
				t.Fatal("the prompt changed the main window's visibility or ordering")
			}
		})
	}
}

func TestCredentialApprovalReturnsForeground(t *testing.T) {
	for _, action := range []string{"allow", "deny", "close", "escape", "timeout"} {
		t.Run(action, func(t *testing.T) {
			f := newCredentialFixture(t)
			m := f.m
			f.a.h.OnMainWindowOpened(func(w *shell.Surface) { w.Show() })
			f.run(func() { f.a.h.OpenMainWindow() })
			main := f.a.h.MainWindow()
			page := m.Surface("index:0")
			before := len(page.Window())

			// The main window remains open behind the operator's app.
			other := os.Getpid() + 1
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, CanReadFrontmostApp: true, Lifecycle: core.LifecycleInactive}
			env.FrontmostApp.PID = other
			m.SetEnvironment(env)
			attempts := make(chan int, 2)
			f.a.returnForeground = func(w *shell.Surface, pid int) bool {
				if w.Label != CredentialApprovalPrefix+"focus" || w.IsDestroyed() {
					t.Error("foreground handoff must precede closing this review")
				}
				attempts <- pid
				return true
			}
			ctx, _, answers := f.present(t, "focus", true)
			w := m.Surface("id:credential.root")
			if ordered(w) {
				t.Fatal("automatic presentation took focus")
			}

			// Simulate a click making the review key or an explicit notification press.
			env.Lifecycle, env.FrontmostApp.PID = core.LifecycleActive, os.Getpid()
			m.SetEnvironment(env)
			if action == "allow" {
				f.run(func() { windowByLabel(CredentialApprovalPrefix + "focus").Focus() })
			} else {
				m.PressNotification(CredentialApprovalPrefix + "focus")
				m.WaitUntil(time.Second, func() bool { return ordered(w) })
			}
			switch action {
			case "deny":
				w.Press("id:credential.deny")
			case "escape":
				w.Key("Escape")
			case "close":
				if w.Close() || ctx.Err() == nil {
					t.Fatal("the title bar should cancel immediately and defer window disposal")
				}
			default:
				w.Type("id:credential.secret", "test-key")
				w.Press("id:credential.allow")
			}

			m.WaitUntil(time.Second, func() bool { return len(attempts) != 0 || len(m.Surfaces()) != 2 })
			// Wait until the ordered worker has armed the blur listener.
			done := make(chan struct{})
			shell.Enqueue(func() { close(done) })
			f.run(func() { <-done })
			if len(attempts) != 1 || <-attempts != other || len(m.Surfaces()) != 2 {
				t.Fatal("closed the key window before returning the foreground to the previous app")
			}
			if action == "timeout" {
				m.Advance(popoverHandoffTimeout)
			} else {
				env.Lifecycle, env.FrontmostApp.PID = core.LifecycleInactive, other
				m.SetEnvironment(env)
			}
			if len(m.Surfaces()) != 1 || main != f.a.h.MainWindow() || m.Badge != 0 || len(m.Notifications) != 0 {
				t.Fatal("review did not close independently")
			}
			if slices.ContainsFunc(page.Window()[before:], func(r nsgotest.WindowRequest) bool {
				return r.Action == nsgotest.WindowShow || r.Action == nsgotest.WindowOrderFront || r.Action == nsgotest.WindowHide
			}) {
				t.Fatal("review changed main window visibility or ordering")
			}
			if action == "close" || action == "escape" {
				if len(answers) != 0 {
					t.Fatal("dismissal submitted an answer")
				}
			} else if len(answers) != 1 {
				t.Fatal("expected one decision")
			}
		})
	}
}

func TestCredentialApprovalClosesWithoutHandoff(t *testing.T) {
	for _, scenario := range []string{"already-active", "background", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			f := newCredentialFixture(t)
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, CanReadFrontmostApp: true}
			env.FrontmostApp.PID = os.Getpid() + 1
			if scenario == "already-active" {
				env.FrontmostApp.PID = os.Getpid()
			}
			f.m.SetEnvironment(env)
			attempts := make(chan int, 2)
			f.a.returnForeground = func(_ *shell.Surface, pid int) bool { attempts <- pid; return false }
			_, cancel, _ := f.present(t, "focus", true)
			f.run(func() { windowByLabel(CredentialApprovalPrefix + "focus").Focus() })
			if scenario == "background" {
				env.Lifecycle = core.LifecycleInactive
				f.m.SetEnvironment(env)
			}
			cancel()
			f.cleared(t)
			want := 0
			if scenario == "unavailable" {
				want = 1
			}
			if len(attempts) != want {
				t.Fatalf("foreground requests = %d, want %d", len(attempts), want)
			}
		})
	}
}

func TestCredentialApprovalDoesNotReturnAfterSwitch(t *testing.T) {
	for _, scenario := range []string{"before-focus", "after-focus", "back-to-origin", "lost-tracking"} {
		t.Run(scenario, func(t *testing.T) {
			f := newCredentialFixture(t)
			const id = "switch"
			origin := os.Getpid() + 1
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, CanReadFrontmostApp: true, Lifecycle: core.LifecycleInactive}
			env.FrontmostApp.PID = origin
			f.m.SetEnvironment(env)
			attempts := make(chan int, 2)
			f.a.returnForeground = func(_ *shell.Surface, pid int) bool { attempts <- pid; return false }
			_, _, answers := f.present(t, id, true)
			focus := func() {
				env.CanReadFrontmostApp = true
				env.Lifecycle, env.FrontmostApp.PID = core.LifecycleActive, os.Getpid()
				f.m.SetEnvironment(env)
				f.run(func() { windowByLabel(CredentialApprovalPrefix + id).Focus() })
			}
			if scenario != "before-focus" {
				focus()
			}
			env.Lifecycle, env.FrontmostApp.PID = core.LifecycleInactive, origin+1
			if scenario == "back-to-origin" {
				env.FrontmostApp.PID = origin
			}
			if scenario == "lost-tracking" {
				env.CanReadFrontmostApp = false
			}
			f.m.SetEnvironment(env)
			focus()
			w := f.m.Surface("id:credential.root")
			w.Press("id:credential.deny")
			f.cleared(t)
			if len(answers) != 1 || len(attempts) != 0 {
				t.Fatal("closing the refocused prompt reactivated the earlier app")
			}
		})
	}
}

func TestCredentialApprovalNotificationOnly(t *testing.T) {
	f := newCredentialFixture(t)
	_, _, answers := f.present(t, "wayland", false)
	if len(f.m.Opened) != 0 || len(f.a.approvalSubscribers()) != 0 {
		t.Fatal("automatic presentation on a compositor without inactive show")
	}
	f.m.ChooseNotificationAction(CredentialApprovalPrefix+"wayland", "open", "")
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Opened) == 1 && ordered(f.m.Surface("id:credential.root")) })
	assertNativeApproval(t, f.m, f.router, "id:credential.root")
	w := f.m.Surface("id:credential.root")
	w.Type("id:credential.secret", "unused")
	w.Press("id:credential.deny")
	f.cleared(t)
	if len(answers) != 1 {
		t.Fatal("expected one refusal")
	}
	if got := <-answers; got.Source != "deny" || got.Secret != "" || got.Username != "" || got.Choice != "" || got.Remember || len(got.Values) != 0 {
		t.Fatal("refusal submitted an input")
	}
}

func TestCredentialApprovalDismissal(t *testing.T) {
	for _, action := range []string{"close", "escape", "cancel", "cancel-before-open"} {
		t.Run(action, func(t *testing.T) {
			f := newCredentialFixture(t)
			ctx, cancel, answers := f.present(t, "pending", action != "cancel-before-open")
			switch action {
			case "close":
				if !f.m.Surface("id:credential.root").Close() {
					t.Fatal("system close was blocked")
				}
			case "escape":
				w := f.m.Surface("id:credential.root")
				w.Type("id:credential.secret", "unused")
				w.Key("Escape")
			default:
				cancel()
			}
			f.cleared(t)
			if ctx.Err() == nil || len(answers) != 0 {
				t.Fatal("dismissal failed to cancel or submitted an answer")
			}
		})
	}
}

func TestCredentialApprovalReplacementIsolation(t *testing.T) {
	f := newCredentialFixture(t)
	_, cancel, oldAnswers := f.present(t, "old", true)
	f.m.Surface("id:credential.root").Type("id:credential.secret", "previous")
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	// End the first review and publish the second before the ordered worker
	// can process the old context's cleanup or a delayed press.
	shell.Enqueue(func() {
		cancel()
		f.a.presentCredentialApproval(ctx, credentialRequest("next"), credentialbroker.Review{Dismiss: stop}, false)
		f.a.notificationPressed(CredentialApprovalPrefix + "old")
	})
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Surfaces()) == 0 && len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == CredentialApprovalPrefix+"next"
	})
	if f.m.Badge != 1 || len(f.m.Opened) != 1 || ctx.Err() != nil || len(oldAnswers) != 0 {
		t.Fatal("old close or notification reached replacement")
	}
	f.m.PressNotification(CredentialApprovalPrefix + "next")
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Opened) == 2 })
	w := f.m.Surface("id:credential.root")
	if w.Find("id:credential.secret").Text != "" || w.Find("id:credential.remember").Props.Checked {
		t.Fatal("inputs crossed request boundaries")
	}
	stop()
	f.cleared(t)
}

func TestCredentialApprovalShutdownRetractsNotice(t *testing.T) {
	f := newCredentialFixture(t)
	f.present(t, "shutdown", false)
	f.m.RequestQuit(false)
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Notifications) == 0 })
}

func TestFocusAndDenyPendingCredential(t *testing.T) {
	f := newCredentialFixture(t)
	ctx, _, _ := f.present(t, "tray-open", false)
	if len(f.m.Opened) != 0 {
		t.Fatal("unexpected automatic window")
	}
	f.a.FocusCredentialApproval("tray-open")
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Opened) == 1 && ordered(f.m.Surface("id:credential.root")) })
	f.a.denyCurrentCredentialApproval("tray-open")
	f.cleared(t)
	if ctx.Err() == nil {
		t.Fatal("denyCurrentCredentialApproval did not cancel pending request")
	}
}

func (a *App) presentCredentialApproval(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review, inactive bool) {
	a.reserveCredential(ctx, request, review, false, func() bool { return inactive })
}

func remoteCredential(id string) credentialbroker.BrokerApproval {
	r := credentialRequest(id)
	r.Session, r.AllowRemember = "", false
	r.RemoteDeviceName, r.RemoteDeviceRole, r.RemoteFingerprint = "Build Mac", "follower", "01234567-89ABCDEF"
	r.Agent, r.Reason, r.Host, r.BodyPreview = "private caller", "private purpose", "/private/tool", "private body"
	return r
}

func TestCredentialBaseSize(t *testing.T) {
	single := credentialbroker.BrokerApproval{
		Input: &agentinput.Request{Kind: agentinput.Process}, Fields: make([]credentialbroker.InputField, 1),
	}
	filtered := single
	filtered.Input = &agentinput.Request{Kind: agentinput.Terminal, FilteredOutput: true}
	multi := filtered
	multi.Fields = make([]credentialbroker.InputField, 2)
	for _, tc := range []struct {
		name    string
		request credentialbroker.BrokerApproval
		height  int
	}{
		{"status only", single, 500},
		{"filtered", filtered, 560},
		{"multiple fields", multi, 680},
		{"API write", credentialbroker.BrokerApproval{Method: "POST", Fields: single.Fields}, 680},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.request
			if w, h := credentialBaseSize(r); w != 560 || h != tc.height {
				t.Fatalf("local size = %dx%d, want 560x%d", w, h, tc.height)
			}
			r.RemoteDeviceName = "Build Mac"
			r.RemoteCommand, r.Input = r.CommandPreview(), nil
			if w, h := credentialBaseSize(r); w != 560 || h != tc.height+68 {
				t.Fatalf("remote size = %dx%d, want 560x%d", w, h, tc.height+68)
			}
		})
	}
}

func TestRemoteCredentialWindow(t *testing.T) {
	for _, tc := range []struct{ name, spec string }{
		{"terminal", `{"reason":"Check backup","fields":[{"id":"pass","type":"secret","label":"Password"}],"target":{"type":"terminal","program":"verify","args":["--check"],"stdin":{"field":"pass"}}}`},
		{"sudo", `{"reason":"Check identity","target":{"type":"terminal","program":"sudo","args":["/usr/bin/id","-u"]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := agentinput.Parse([]byte(tc.spec))
			if err != nil {
				t.Fatal(err)
			}
			r := remoteCredential(tc.name)
			r.Scheme, r.Host, r.Resource, r.BodyPreview = "fields", in.Program, "Linux", ""
			r.Input, r.Fields, r.Reason = in, in.Fields, in.Reason
			r.RemoteCommand, r.Input = r.CommandPreview(), nil
			testRemoteCredentialWindow(t, r)
		})
	}
}

func testRemoteCredentialWindow(t *testing.T, r credentialbroker.BrokerApproval) {
	t.Helper()
	for _, tc := range []struct {
		action                      string
		workW, workH, width, height core.Points
	}{
		{"allow", 1280, 720, 560, 628},
		{"deny", 1024, 600, 560, 536},
		{"dismiss", 412, 520, 380, 456},
	} {
		t.Run(tc.action, func(t *testing.T) {
			f := newCredentialFixture(t)
			frame := core.Bounds{Size: core.Size{Width: 1440, Height: 900}}
			work := core.Bounds{Size: core.Size{Width: tc.workW, Height: tc.workH}}
			f.m.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop,
				Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: frame, VisibleFrame: work, Scale: 1}}})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var dismissed atomic.Bool
			answers := make(chan credentialbroker.BrokerAnswer, 2)
			show, busy := f.a.reserveCredential(ctx, r, credentialbroker.Review{
				Dismiss: func() { dismissed.Store(true) },
				Decide: func(a credentialbroker.BrokerAnswer) error {
					answers <- a
					cancel()
					return nil
				},
			}, true, func() bool { return true })
			if busy || show == nil {
				t.Fatal("remote reservation failed")
			}
			show()
			f.m.WaitUntil(time.Second, func() bool { return len(f.m.Notifications) == 1 })
			w := f.m.Surface("id:credential.root")
			cfg := w.Config()
			scroll := w.Find("id:credential.scroll")
			if cfg.Width != tc.width || cfg.Height != tc.height || cfg.TitleBar != desktop.TitleBarDefault ||
				scroll.Frame.Size.Height < .6*cfg.Height || !w.Exists("id:credential.header >> id:credential.remote") {
				t.Fatalf("remote approval did not fit the work area: %vx%v", cfg.Width, cfg.Height)
			}
			if scroll.Offset.Y != 0 {
				t.Fatal("remote window opened partway down the review")
			}
			viewport := scroll.Bounds()
			top, bottom := viewport.Origin.Y, viewport.Origin.Y+viewport.Size.Height
			for _, id := range []string{"credential.output", "credential.field.0"} {
				child := w.FindMounted("id:" + id).Bounds()
				t.Logf("%.0fx%.0f viewport %.0f–%.0f, unscrolled %s %.0f–%.0f", tc.workW, tc.workH, top, bottom,
					id, child.Origin.Y, child.Origin.Y+child.Size.Height)
				if tc.width > 380 && (child.Origin.Y < top || child.Origin.Y+child.Size.Height > bottom || child.Size.Height <= 0) {
					t.Fatalf("%s is clipped before scrolling", id)
				}
			}
			if tc.width == 380 && scroll.Content.Height > scroll.Frame.Size.Height {
				w.Scroll("id:credential.scroll", scroll.Content.Height)
			}
			w.Type("id:credential.field.0", "fixture")
			w.Press("id:credential.output")
			w.Press("id:credential." + tc.action)
			f.cleared(t)
			if tc.action == "dismiss" {
				if !dismissed.Load() || len(answers) != 0 {
					t.Fatal("dismissal must close only this device's review")
				}
				return
			}
			if dismissed.Load() || len(answers) != 1 {
				t.Fatal("expected one decision and no dismissal")
			}
			a := <-answers
			if tc.action == "deny" {
				if a.Source != "deny" || len(a.Values) != 0 {
					t.Fatal("denial submitted an input")
				}
			} else if !r.ValidInput(a) || a.FilteredOutput || !slices.Equal(a.Values, []string{"fixture"}) {
				t.Fatal("incorrect terminal input or output consent")
			}
		})
	}
}

func TestCredentialSlotAdmissionBeforeEnqueue(t *testing.T) {
	f := newCredentialFixture(t)
	local, stop := context.WithCancel(t.Context())
	defer stop()
	f.a.presentCredentialApproval(local, credentialRequest("local"), credentialbroker.Review{Dismiss: stop}, true)
	if show, busy := f.a.ReserveRemoteApproval(t.Context(), remoteCredential("busy"), credentialbroker.Review{}); !busy || show != nil {
		t.Fatal("remote reservation overwrote a local prompt")
	}
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Notifications) == 1 })
	w := f.m.Surface("id:credential.root")
	w.Type("id:credential.secret", "fixture")
	if show, busy := f.a.ReserveRemoteApproval(t.Context(), remoteCredential("busy2"), credentialbroker.Review{}); !busy || show != nil || w.Find("id:credential.secret").Text != "fixture" {
		t.Fatal("active local input disturbed")
	}
	stop()
	f.cleared(t)
}

func TestRemoteCredentialPromotionAndStaleTray(t *testing.T) {
	f := newCredentialFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unexpected := make(chan string, 3)
	remote := remoteCredential("remote")
	show, busy := f.a.reserveCredential(ctx, remote, credentialbroker.Review{
		Dismiss:     func() { unexpected <- "dismiss" },
		Unavailable: func() { unexpected <- "unavailable" },
		Decide:      func(a credentialbroker.BrokerAnswer) error { unexpected <- a.Source; return nil },
	}, true, func() bool { return true })
	if busy || show == nil {
		t.Fatal("remote admission failed")
	}
	// No badge, surface or notice while Connect writes the ACK.
	f.cleared(t)
	if _, busy := f.a.ReserveRemoteApproval(t.Context(), remoteCredential("other"), credentialbroker.Review{}); !busy {
		t.Fatal("second remote accepted")
	}
	show()
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Notifications) == 1 })
	n := f.m.Notifications[0]
	locale := f.a.locale()
	if n.Title != prefs.T(locale, "host.credentialApproval.remoteNotificationTitle", "device", remote.RemoteDeviceName) ||
		n.Body != prefs.T(locale, "host.credentialApproval.remoteNotificationBody") {
		t.Fatal("unexpected remote notification content")
	}
	p := f.a.tray.projection().model().PendingCredential
	if p == nil || p.RemoteDeviceRole != "follower" || p.Agent != "" || p.Host != "" || p.ID != remote.ID {
		t.Fatal("private data in tray projection or wrong owner")
	}
	model := f.a.tray.currentModel()
	items, _ := f.a.tray.menu(model)
	if items[0].Label != model.Tooltip || !strings.Contains(model.Tooltip, prefs.T(locale, "tray.remoteCredentialPendingSummary", "device", remote.RemoteDeviceName)) ||
		!strings.Contains(model.Tooltip, prefs.T(locale, "tray.remoteCredentialPendingTitle", "device", remote.RemoteDeviceName)) {
		t.Fatal("missing remote-specific menu or tooltip")
	}
	local, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	deadline, _ := local.Deadline()
	r := credentialRequest("waiting")
	r.Expires = deadline.UnixMilli()
	answers := make(chan string, 2)
	f.a.presentCredentialApproval(local, r, credentialbroker.Review{
		Decide:  func(a credentialbroker.BrokerAnswer) error { answers <- a.Source; stop(); return nil },
		Dismiss: func() { unexpected <- "local dismissal" },
	}, false)
	if _, busy := f.a.ReserveRemoteApproval(t.Context(), remoteCredential("other"), credentialbroker.Review{}); !busy {
		t.Fatal("bypassed waiting local")
	}
	f.m.Surface("id:credential.root").Type("id:credential.secret", "fixture")
	cancel()
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Surfaces()) == 0 && len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == CredentialApprovalPrefix+r.ID
	})
	if pending := f.a.tray.projection().model().PendingCredential; pending == nil || pending.ID != r.ID || pending.ExpiresAt.UnixMilli() != r.Expires || f.m.Badge != 1 {
		t.Fatal("promotion replaced deadline or failed to transfer badge")
	}
	items[1].OnSelect()
	items[2].OnSelect()
	shell.Enqueue(func() { f.a.notificationPressed(n.ID) })
	f.a.denyCurrentCredentialApproval(r.ID)
	f.cleared(t)
	if len(f.m.Opened) != 1 || len(answers) != 1 || <-answers != "deny" || len(unexpected) != 0 {
		t.Fatal("stale action, spurious dismissal or missing tray denial")
	}
}

func TestCredentialAbandonedReservationAndExpiredQueue(t *testing.T) {
	f := newCredentialFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	show, busy := f.a.ReserveRemoteApproval(ctx, remoteCredential("no-ack"), credentialbroker.Review{})
	if show == nil || busy {
		t.Fatal("reservation rejected")
	}
	expired, expire := context.WithCancel(t.Context())
	f.a.presentCredentialApproval(expired, credentialRequest("expired"), credentialbroker.Review{}, true)
	expire()
	next, stop := context.WithCancel(t.Context())
	defer stop()
	f.a.presentCredentialApproval(next, credentialRequest("next"), credentialbroker.Review{}, false)
	cancel()
	show()
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == CredentialApprovalPrefix+"next"
	})
	if len(f.m.Opened) != 0 {
		t.Fatal("canceled prompt presented")
	}
	stop()
	f.cleared(t)
}

func TestCredentialUnavailableIsNotDismissal(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		t.Run(map[bool]string{true: "wayland", false: "inactive"}[deferred], func(t *testing.T) {
			f := newCredentialFixture(t)
			f.a.newCredentialWindow = func(string, shell.NativeWindowOptions, shell.NativeMount) *shell.Surface { return nil }
			event := make(chan string, 2)
			f.a.presentCredentialApproval(t.Context(), credentialRequest("failure"), credentialbroker.Review{
				Unavailable: func() { event <- "unavailable" },
				Dismiss:     func() { event <- "dismiss" },
			}, !deferred)
			if deferred {
				f.m.WaitUntil(time.Second, func() bool { return len(event) > 0 || len(f.m.Notifications) == 1 })
				if len(event) != 0 {
					t.Fatal("deferred creation treated as failure")
				}
				f.m.PressNotification(CredentialApprovalPrefix + "failure")
			}
			f.m.WaitUntil(time.Second, func() bool { return len(event) > 0 })
			f.cleared(t)
			if len(event) != 1 || <-event != "unavailable" {
				t.Fatal("display failure dismissed review")
			}
		})
	}
}

func TestRemoteTrayDenyFailureKeepsPending(t *testing.T) {
	f := newCredentialFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := remoteCredential("retry")
	var attempts atomic.Int32
	release := make(chan struct{})
	show, busy := f.a.reserveCredential(ctx, r, credentialbroker.Review{
		Decide: func(a credentialbroker.BrokerAnswer) error {
			if a.Source != "deny" {
				t.Error("tray did not submit deny")
			}
			if attempts.Add(1) == 1 {
				select {
				case <-release:
					return context.DeadlineExceeded
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			cancel()
			return nil
		},
	}, true, func() bool { return false })
	if busy || show == nil {
		t.Fatal("remote admission failed")
	}
	show()
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Notifications) == 1 })
	f.a.denyCurrentCredentialApproval(r.ID)
	f.m.WaitUntil(time.Second, func() bool { return attempts.Load() == 1 })
	// The ordered shell worker must still make progress during the RPC.
	var tick atomic.Bool
	shell.Enqueue(func() { tick.Store(true) })
	f.m.WaitUntil(time.Second, tick.Load)
	close(release)
	f.m.WaitUntil(time.Second, func() bool {
		if len(f.m.Opened) != 1 {
			return false
		}
		w := f.m.Surface("id:credential.root")
		return ordered(w) && w.Exists("id:credential.error") && !w.Find("id:credential.deny").Props.Disabled
	})
	if p := f.a.tray.projection().model().PendingCredential; p == nil || p.ID != r.ID || f.m.Badge != 1 {
		t.Fatal("failed tray denial lost the pending review")
	}
	f.a.denyCurrentCredentialApproval(r.ID)
	f.cleared(t)
}
