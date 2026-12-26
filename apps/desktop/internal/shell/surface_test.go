package shell

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

const readyMessage = `{"v":1,"kind":"ready","document":"one"}`

func testWindow(t *testing.T, m *nsgotest.App, label string) (*Surface, *nsgotest.Surface) {
	t.Helper()
	s := worker(m, func() *Surface {
		return NewWindow(label, WindowOptions{Main: label == "main", Title: label, Width: 950, Height: 620, Preload: Preload(label) + "window.extra=true;"})
	})
	if s == nil {
		t.Fatal("missing native window")
	}
	return s, m.Surface("title:" + label)
}

func TestSurfaceAuthenticatesBeforeReadyAndRotatesEpoch(t *testing.T) {
	m, a, r := testApp(t)
	s, page := testWindow(t, m, "main")
	web := page.FindMounted("id:desktop-page").Web
	if !web.Restricted || web.Source.Src != buildinfo.AppOrigin+"/" || web.Navigable("https://outside.example/") || web.Navigable("data:text/html,hi") || web.SchemeHandlers[buildinfo.AppScheme] == nil {
		t.Fatalf("unsafe page: %+v", web)
	}
	if !strings.Contains(web.InjectedJavaScriptBeforeContent, Preload("main")) || !strings.Contains(web.InjectedJavaScriptBeforeContent, "window.extra=true;") {
		t.Fatal("missing preload")
	}
	page.PostMessageFrom("id:desktop-page", "https://outside.example/", true, readyMessage)
	page.PostMessageFrom("id:desktop-page", buildinfo.AppOrigin+"/", false, readyMessage)
	if len(r.received) > 0 {
		t.Fatal("accepted a foreign origin or nested frame")
	}
	page.PostMessage("id:desktop-page", readyMessage)
	if len(r.received) != 1 || s.page == nil || !s.page.ready {
		t.Fatalf("handshake: %v", r.received)
	}
	old := s.page
	if old.caller.Label != "main" || old.caller.WindowID != s.ID || old.caller.Epoch == 0 {
		t.Fatal(old.caller)
	}
	if len(r.events) != 2 || r.events[0].name != bridge.EventWindowFocus || r.events[1].name != bridge.EventWindowResized {
		t.Fatal(r.events)
	}
	if !worker(m, ReloadAll) || old.ctx.Err() == nil || len(r.detached) != 1 {
		t.Fatal("reload left old page attached")
	}
	if err := old.Send([]byte("stale")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	page.PostMessage("id:desktop-page", readyMessage)
	if s.page == old || s.page.caller.Epoch <= old.caller.Epoch {
		t.Fatal("reused endpoint")
	}
	if err := worker(m, func() error {
		return a.withCaller(bridge.ContextWithCaller(t.Context(), old.caller), func(*Surface) error { return nil })
	}); !errors.Is(err, errCaller) {
		t.Fatal(err)
	}
	currentPage := s.page
	worker(m, func() bool { s.Destroy(); return true })
	if !s.IsDestroyed() || currentPage.ctx.Err() == nil || len(a.windows) != 0 {
		t.Fatal("surface survived disposal")
	}
	next, _ := testWindow(t, m, "main")
	if next.ID == s.ID {
		t.Fatal("window generation reused")
	}
}

func TestControlTargetsOnlyTheNativeCaller(t *testing.T) {
	m, a, r := testApp(t)
	if err := a.RegisterWindowMethods(); err != nil {
		t.Fatal(err)
	}
	control, ok := r.methods[bridge.MethodWindowControl].(func(context.Context, bridge.WindowControlRequest) (bridge.WindowControlResponse, error))
	if !ok {
		t.Fatal("wrong window.control contract")
	}
	drag, ok := r.methods[bridge.MethodWindowDragRegions].(func(context.Context, bridge.DragRegionsRequest) error)
	if !ok {
		t.Fatal("wrong window.dragRegions contract")
	}
	s, page := testWindow(t, m, "inspector-2")
	page.PostMessage("id:desktop-page", readyMessage)
	ctx := bridge.ContextWithCaller(t.Context(), s.page.caller)
	if err := drag(context.Background(), bridge.DragRegionsRequest{}); !errors.Is(err, errCaller) {
		t.Fatal(err)
	}
	if err := worker(m, func() error {
		return drag(ctx, bridge.DragRegionsRequest{Regions: []bridge.DragRegion{{Width: 90, Height: 30}}, ViewportWidth: 950, ViewportHeight: 620, DevicePixelRatio: 2})
	}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"isFocused", "isMaximized", "isFullscreen", "minimize", "toggleMaximize"} {
		var res bridge.WindowControlResponse
		err := worker(m, func() error {
			var err error
			res, err = control(ctx, bridge.WindowControlRequest{Action: action})
			return err
		})
		if err != nil || strings.HasPrefix(action, "is") != (res.Bool != nil) {
			t.Fatalf("%s: %+v %v", action, res, err)
		}
	}
	if err := worker(m, func() error { _, err := control(ctx, bridge.WindowControlRequest{Action: "unexpected"}); return err }); err == nil {
		t.Fatal("accepted unknown action")
	}
}

func TestClosePolicyAndReadyAreIndependentOfDisposal(t *testing.T) {
	m, _, _ := testApp(t)
	s, page := testWindow(t, m, "main")
	ready, closing := make(chan struct{}, 1), make(chan struct{}, 1)
	worker(m, func() bool {
		s.OnReadyToShow(func() { ready <- struct{}{} })
		s.OnClosing(func() { closing <- struct{}{} })
		return true
	})
	select {
	case <-ready:
		t.Fatal("shown before handshake")
	default:
	}
	page.PostMessage("id:desktop-page", readyMessage)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("missed ready")
	}
	if page.Close() {
		t.Fatal("close policy bypassed")
	}
	select {
	case <-closing:
	case <-time.After(time.Second):
		t.Fatal("missed user close")
	}
	worker(m, func() bool { s.Destroy(); return true })
	if !s.IsDestroyed() {
		t.Fatal("permanent close canceled")
	}
}

func TestDeniedMessageDoesNotCreateEndpoint(t *testing.T) {
	_, a, r := testApp(t)
	s := Surface{app: a}
	s.receive(core.WebMessage{Origin: buildinfo.AppOrigin + ".example", Data: readyMessage})
	if len(r.attached) != 0 || len(r.received) != 0 {
		t.Fatal("origin mismatch reached router")
	}
}

func TestStateEventsAreScopedAndCoalesced(t *testing.T) {
	m, _, r := testApp(t)
	s, page := testWindow(t, m, "main")
	worker(m, func() bool { s.Show(); return true })
	page.PostMessage("id:desktop-page", readyMessage)
	r.events = nil
	m.SetWindowEnvironment("main", func(e *core.Environment) { e.Lifecycle = core.LifecycleInactive; e.Maximized = true })
	m.SetWindowEnvironment("main", func(e *core.Environment) { e.FullScreen = true })
	m.Settle()
	m.Advance(20 * time.Millisecond)
	seen := map[string]int{}
	for _, ev := range r.events {
		if ev.caller != s.page.caller {
			t.Fatal("wrong endpoint")
		}
		seen[ev.name]++
		if ev.name == bridge.EventWindowFocus && ev.payload != false {
			t.Fatalf("focus %+v", ev)
		}
	}
	for _, name := range []string{bridge.EventWindowFocus, bridge.EventWindowResized} {
		if seen[name] != 1 {
			t.Fatalf("wrong event count: %v", seen)
		}
	}
}

func TestReloadRetiresEveryPageAndDropsQueuedTraffic(t *testing.T) {
	m, _, r := testApp(t)
	main, first := testWindow(t, m, "main")
	other, second := testWindow(t, m, "approval")
	for _, page := range []*nsgotest.Surface{first, second} {
		page.PostMessage("id:desktop-page", readyMessage)
	}
	old := main.page
	if err := old.Send([]byte("first")); err != nil {
		t.Fatal(err)
	}
	m.Settle()
	m.Post(func() { old.coalesce(bridge.EventWindowResized, 1); main.attach() })
	if err := old.Send([]byte("stale")); err != nil {
		t.Fatal(err)
	}
	m.Settle()
	m.Advance(20 * time.Millisecond)
	for _, ev := range r.events {
		if ev.name == bridge.EventWindowResized && ev.payload == 1 {
			t.Fatal("queued samples crossed reload")
		}
	}
	if !worker(m, ReloadAll) || main.page != nil || other.page != nil {
		t.Fatal("incomplete reload")
	}
	for i, p := range []*nsgotest.Surface{first, second} {
		messages, reloads := 0, 0
		for _, cmd := range p.FindMounted("id:desktop-page").WebCommands {
			if cmd.Command == nsgotest.WebReload {
				reloads++
			}
			if cmd.Command == nsgotest.WebPostMessage {
				messages++
				if cmd.Value != "first" {
					t.Fatal("wrong envelope")
				}
			}
		}
		if messages != 1-i || reloads != 1 {
			t.Fatalf("page %d: %d messages, %d reloads", i, messages, reloads)
		}
	}
}

func testOverlay(t *testing.T, m *nsgotest.App) *Surface {
	t.Helper()
	s := worker(m, func() *Surface {
		return NewWindow("test-overlay", WindowOptions{
			Width: 1280, Height: 719, X: -1280, Positioned: true, Panel: true, NoActivate: true, Transparent: true, AlwaysOnTop: true,
		})
	})
	if s == nil || len(m.Opened) != 1 {
		t.Fatal("panel unavailable")
	}
	return s
}

func TestOverlayStartsTransparentWithoutFocusOrPointerCapture(t *testing.T) {
	m, _, _ := testApp(t)
	s := testOverlay(t, m)
	o := m.Opened[0]
	if o.Kind != nsgotest.SurfacePanel || !o.Hidden || !o.NoAnimation || !o.NoActivate || !o.Transparent || o.PointerEvents != core.WindowPointerNone || !o.Frame.Move || o.Frame.X != -1280 {
		t.Fatalf("bad overlay %+v", o)
	}
	if _, ok := any(s.view).(transparentView); ok {
		commands := m.Surface("index:0").FindMounted("id:desktop-page").WebCommands
		if len(commands) == 0 || commands[0].Value != "1" {
			t.Fatalf("no transparent WebView request: %+v", commands)
		}
	}
}

func TestWebKitGTKMapsOnlyRequestedWindowsBeforeFirstNavigation(t *testing.T) {
	m, _, _ := testAppOn(t, core.OSLinux)
	hidden, _ := testWindow(t, m, "main")
	requested, page := testWindow(t, m, "inspector")
	if worker(m, hidden.IsVisible) || worker(m, requested.IsVisible) {
		t.Fatal("unexpectedly visible at creation")
	}
	presented := make(chan struct{}, 1)
	worker(m, func() bool {
		requested.OnReadyToShow(func() { requested.Show(); presented <- struct{}{} })
		return true
	})
	m.WaitUntil(time.Second, func() bool { return len(presented) == 1 })
	<-presented
	if worker(m, hidden.IsVisible) || !worker(m, requested.IsVisible) {
		t.Fatal("incorrect Linux mount order")
	}
	page.PostMessage("id:desktop-page", readyMessage)
	if requested.page == nil || !requested.page.ready {
		t.Fatal("handshake missed after mapping")
	}
}

func htmlClose(t *testing.T, m *nsgotest.App, s *Surface) {
	t.Helper()
	ctx := bridge.ContextWithCaller(t.Context(), s.page.caller)
	if err := worker(m, func() error {
		_, err := s.app.control(ctx, bridge.WindowControlRequest{Action: bridge.WindowControlClose})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHTMLClosePreservesHeldMainWindowAndCanQuit(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	s, page := testWindow(t, m, "main")
	page.PostMessage("id:desktop-page", readyMessage)
	edits := s.page
	hidden := make(chan struct{}, 1)
	worker(m, func() bool {
		s.Show()
		s.OnClosing(func() { s.Hide(); hidden <- struct{}{} })
		return true
	})
	htmlClose(t, m, s)
	m.WaitUntil(time.Second, func() bool { return len(hidden) == 1 })
	if worker(m, s.IsVisible) || s.IsDestroyed() || edits.ctx.Err() != nil || a.windows["main"] != s {
		t.Fatal("hide-to-tray disposed the page holding unsaved edits")
	}
	worker(m, func() bool { s.Focus(); s.OnClosing(Quit); return true })
	if !worker(m, s.IsVisible) || s.page != edits || m.Quits != 0 {
		t.Fatal("reopening the held window lost its page")
	}
	htmlClose(t, m, s)
	m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
	if a.ctx.Err() == nil {
		t.Fatal("close-to-quit bypassed shutdown")
	}
}

func TestHTMLCloseReleasesSecondaryWindowListenersAndAllowsReopen(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	for _, label := range []string{"trajectory-inspector-1", "raw-access-approval", "plugin-approval"} {
		var previous uint64
		for range 12 {
			s, page := testWindow(t, m, label)
			page.PostMessage("id:desktop-page", readyMessage)
			if s.ID <= previous || s.listeners == a.scope || s.listeners.Disposed() {
				t.Fatal("stale window or incorrect listener owner")
			}
			previous = s.ID
			closed := make(chan struct{}, 1)
			worker(m, func() bool { s.OnClosed(func() { closed <- struct{}{} }); return true })
			htmlClose(t, m, s)
			m.WaitUntil(time.Second, func() bool { return len(closed) == 1 })
			if !s.IsDestroyed() || !s.listeners.Disposed() || s.page != nil || len(a.windows) != 0 || len(m.Surfaces()) != 0 || a.scope.Disposed() {
				t.Fatalf("closing %s retained a surface or its listeners", label)
			}
		}
	}
}

func TestPermanentCloseBypassesPolicy(t *testing.T) {
	m, _, _ := testApp(t)
	s, _ := testWindow(t, m, "main")
	worker(m, func() bool {
		s.OnClosing(func() { t.Error("policy ran during disposal") })
		s.Close()
		return true
	})
	if !s.IsDestroyed() || !s.listeners.Disposed() {
		t.Fatal("permanent close canceled")
	}
}

func TestFocusFollowsKeyWindowAcrossAppAndSystem(t *testing.T) {
	m, a, r := testApp(t)
	main, page := testWindow(t, m, "main")
	if _, ok := any(main.window).(focusWindow); !ok {
		t.Skip("stock NSGo only reports application activation")
	}
	page.PostMessage("id:desktop-page", readyMessage)
	inspector, ip := testWindow(t, m, "inspector")
	approval, ap := testWindow(t, m, "approval")
	ip.PostMessage("id:desktop-page", readyMessage)
	ap.PostMessage("id:desktop-page", readyMessage)
	r.events = nil
	for _, target := range []*Surface{main, inspector, approval, nil, main} {
		if target == nil {
			// Simulate another app taking the keyboard.
			ap.BlurWindow()
		} else {
			worker(m, func() bool { target.Focus(); return true })
			if target == inspector {
				worker(m, func() bool { approval.ShowInactive(); return true })
				if !worker(m, approval.IsVisible) {
					t.Fatal("inactive approval was not mapped")
				}
			}
		}
		for _, s := range []*Surface{main, inspector, approval} {
			ctx := bridge.ContextWithCaller(t.Context(), s.page.caller)
			got := worker(m, func() bool {
				res, err := a.control(ctx, bridge.WindowControlRequest{Action: bridge.WindowControlIsFocused})
				return err == nil && res.Bool != nil && *res.Bool
			})
			if want := s == target; got != want || worker(m, s.IsFocused) != want || s.state.focused != want {
				t.Fatalf("%s focus = %v, want %v", s.Label, got, want)
			}
		}
	}
	var mainFocus []bool
	for _, e := range r.events {
		if e.caller == main.page.caller && e.name == bridge.EventWindowFocus {
			mainFocus = append(mainFocus, e.payload.(bool))
		}
	}
	if len(mainFocus) != 3 || !mainFocus[0] || mainFocus[1] || !mainFocus[2] {
		t.Fatalf("main window:focus = %v", mainFocus)
	}
}

func TestOnlyRouterCanMarkCurrentEndpointReady(t *testing.T) {
	m, _, r := testApp(t)
	s, page := testWindow(t, m, "main")
	for _, malformed := range []string{
		`{"v":1,"kind":"ready","document":"one","label":"spoof"}`,
		`{"v":1,"kind":"ready","document":"one","id":"bad"}`,
		`{"v":1,"kind":"ready","document":"` + strings.Repeat("x", 129) + `"}`,
	} {
		page.PostMessage("id:desktop-page", malformed)
	}
	if s.page == nil || s.page.ready || len(r.events) != 0 {
		t.Fatal("an unaccepted handshake triggered presentation")
	}
	old := s.page
	m.Post(s.attach)
	old.OnReady("one")
	m.Settle()
	old.OnReady("one")
	s.page.OnReady("")
	m.Settle()
	if s.page.ready || len(r.events) != 0 {
		t.Fatal("stale or empty handshake reached the new page")
	}
	s.page.OnReady("two")
	s.page.OnReady("two")
	m.Settle()
	if !s.page.ready || len(r.events) != 2 {
		t.Fatal("router readiness did not publish exactly one initial state")
	}
}

func TestStartupDeadlineFollowsEpochAndLeavesLoginHidden(t *testing.T) {
	m, _, _ := testApp(t)
	s, _ := testWindow(t, m, "main")
	hidden, _ := testWindow(t, m, "login-hidden")
	s.options.ReadyTimeout = time.Second
	m.Post(func() { s.attach(); hidden.attach() })
	m.Settle()
	worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
	m.Advance(600 * time.Millisecond)
	if !worker(m, ReloadAll) {
		t.Fatal("reload unavailable")
	}
	m.Post(s.attach)
	m.Settle()
	m.Advance(600 * time.Millisecond)
	if s.shown || s.window.Visible() {
		t.Fatal("retired epoch's deadline fired")
	}
	m.Advance(500 * time.Millisecond)
	m.WaitUntil(time.Second, s.window.Visible)
	if s.page.ready || s.stopDeadline != nil {
		t.Fatal("timeout fabricated a handshake or retained a timer")
	}
	m.Post(func() { hidden.webError(errors.New("load error")) })
	m.Settle()
	m.Advance(12 * time.Second)
	if hidden.shown || hidden.window.Visible() || hidden.stopDeadline != nil {
		t.Fatal("login-hidden window presented itself")
	}
}

func TestLoadFailureRevealsForegroundAndPermitsDevReload(t *testing.T) {
	m, _, _ := testApp(t)
	s, page := testWindow(t, m, "main")
	m.Post(func() { s.webError(context.Canceled) })
	m.Settle()
	worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
	if s.shown || s.stopDeadline == nil {
		t.Fatal("canceled navigation incorrectly revealed the window")
	}
	m.Post(func() { s.webError(&core.WebError{Message: "failed to load"}) })
	m.WaitUntil(time.Second, s.window.Visible)
	if !worker(m, ReloadAll) {
		t.Fatal("recovery cannot reload")
	}
	page.PostMessage("id:desktop-page", readyMessage)
	if !s.page.ready || s.loadFailed || s.stopDeadline != nil {
		t.Fatal("new document could not recover")
	}
}

func TestCrashBeforeReadyRevealsWindowAndDetaches(t *testing.T) {
	m, _, _ := testApp(t)
	s, page := testWindow(t, m, "main")
	m.Post(s.attach)
	m.Settle()
	old := s.page
	worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
	page.EndWebProcess("id:desktop-page")
	m.WaitUntil(time.Second, s.window.Visible)
	if s.page != nil || old.ctx.Err() == nil || s.stopDeadline != nil {
		t.Fatal("crashed page remained active")
	}
}

func TestFatalWebViewFailureBeforePresentationStopsForegroundLaunch(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	s, _ := testWindow(t, m, "main")
	m.Post(func() { s.webError(&core.WebError{Err: errors.New("WebView2 could not make the web view")}) })
	m.Settle()
	if m.Quits != 0 || s.shown {
		t.Fatal("no presentation requested yet")
	}
	worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
	m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
	if len(m.Notifications) != 1 || a.ctx.Err() == nil {
		t.Fatal("fatal failure did not notify and shut down")
	}
}

// The packaged module dispatches the backends' actual initialization event
// through the mounted WebView. Stock NSGo lacks that headless test step.
func reportUnavailable(m *nsgotest.App, s *Surface, page *nsgotest.Surface, cause error) {
	if host, ok := any(page).(interface{ FailWebInit(string, error) }); ok {
		host.FailWebInit("id:desktop-page", cause)
	} else {
		m.Post(func() {
			s.webError(&core.WebError{Message: cause.Error(), Err: errors.Join(errors.ErrUnsupported, cause)})
		})
	}
	m.Settle()
}

func TestMissingRuntimeWaitsForForegroundRequest(t *testing.T) {
	for name, platform := range map[string]core.OS{"WebView2": core.OSWindows, "libwebkitgtk-6.0.so.4": core.OSLinux} {
		t.Run(name, func(t *testing.T) {
			m, a, _ := testAppOn(t, platform)
			s, page := testWindow(t, m, "main")
			reportUnavailable(m, s, page, errors.New(name+" missing"))
			m.Advance(11 * time.Second)
			if !s.fatalInit || s.failureQueued || s.shown || s.window.Visible() || len(m.Notifications) != 0 || m.Quits != 0 {
				t.Fatal("hidden login must retain the error without showing or quitting")
			}
			// Reopening an already mounted hidden login window uses Focus.
			worker(m, func() bool { s.Focus(); return true })
			m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
			if len(m.Notifications) != 1 || a.ctx.Err() == nil {
				t.Fatal("foreground request did not notify and quit")
			}
		})
	}
}

func TestHiddenMainDefersControllerFailureUntilReopened(t *testing.T) {
	for _, action := range []string{"show", "focus", "reclaim"} {
		t.Run(action, func(t *testing.T) {
			m, a, _ := testAppOn(t, core.OSWindows)
			s, page := testWindow(t, m, "main")
			worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
			page.PostMessage("id:desktop-page", readyMessage)
			m.WaitUntil(time.Second, s.window.Visible)
			worker(m, func() bool { s.Hide(); return true })
			if !s.shown || s.foreground || s.window.Visible() {
				t.Fatal("hide did not retire the initial foreground presentation")
			}
			page.EndWebProcess("id:desktop-page")
			if s.page != nil || s.fatalInit {
				t.Fatal("browser exit should detach the page and allow controller recreation")
			}
			reportUnavailable(m, s, page, errors.New("controller recreation failed"))
			if !s.fatalInit || s.failureQueued || s.window.Visible() || s.IsDestroyed() || len(m.Notifications) != 0 || m.Quits != 0 {
				t.Fatalf("hidden main after crash: fatal=%v queued=%v visible=%v destroyed=%v notifications=%d quits=%d",
					s.fatalInit, s.failureQueued, s.window.Visible(), s.IsDestroyed(), len(m.Notifications), m.Quits)
			}

			switch action {
			case "show":
				worker(m, func() bool { s.Show(); return true })
			case "focus":
				worker(m, func() bool { s.Focus(); return true })
			case "reclaim":
				worker(m, func() bool { s.Destroy(); return true })
				fresh, next := testWindow(t, m, "main")
				worker(m, func() bool { fresh.OnReadyToShow(fresh.Focus); return true })
				next.PostMessage("id:desktop-page", readyMessage)
				m.WaitUntil(time.Second, fresh.window.Visible)
				if fresh.ID == s.ID || fresh.fatalInit || len(m.Notifications) != 0 || m.Quits != 0 {
					t.Fatal("reclaimed main window carried its failure into the new surface")
				}
				return
			}
			m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
			if len(m.Notifications) != 1 || a.ctx.Err() == nil || s.window.Visible() {
				t.Fatal("reopening the failed main window should notify and quit without presenting it")
			}
		})
	}
}

// Wait for earlier lifecycle callbacks and any graph work they posted.
func drainWindowCallbacks(m *nsgotest.App, a *App) {
	done := make(chan struct{}, 1)
	a.callbacks.add(func() { done <- struct{}{} })
	m.WaitUntil(time.Second, func() bool { return len(done) != 0 || m.Quits != 0 })
	m.Settle()
}

func TestCloseToTrayCancelsQueuedControllerFailure(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	s, page := testWindow(t, m, "main")
	allowHide := make(chan struct{})
	worker(m, func() bool {
		s.OnClosing(func() {
			select {
			case <-allowHide:
				s.Hide()
			case <-a.ctx.Done():
			}
		})
		s.OnReadyToShow(s.Show)
		return true
	})
	page.PostMessage("id:desktop-page", readyMessage)
	m.WaitUntil(time.Second, s.window.Visible)
	if page.Close() {
		t.Fatal("close bypassed the tray policy")
	}
	// The close callback owns the lifecycle worker, but the graph can still
	// report a failed controller recreation before that callback calls Hide.
	page.EndWebProcess("id:desktop-page")
	reportUnavailable(m, s, page, errors.New("controller recreation failed"))
	if !s.failureQueued || !s.window.Visible() || !s.foreground {
		t.Fatal("expected a queued failure while the close was pending")
	}
	close(allowHide)
	drainWindowCallbacks(m, a)
	if s.window.Visible() || s.foreground || s.failureQueued || !s.fatalInit || s.IsDestroyed() ||
		len(m.Notifications) != 0 || m.Quits != 0 {
		t.Fatalf("after hide: visible=%v foreground=%v queued=%v fatal=%v destroyed=%v notifications=%d quits=%d",
			s.window.Visible(), s.foreground, s.failureQueued, s.fatalInit, s.IsDestroyed(), len(m.Notifications), m.Quits)
	}

	worker(m, func() bool { s.Show(); return true })
	m.WaitUntil(time.Second, func() bool { return m.Quits != 0 })
	if len(m.Notifications) != 1 || m.Quits != 1 || s.window.Visible() {
		t.Fatal("reopening the failed window should notify and quit exactly once without showing it")
	}
}

func TestQueuedFailureCannotConsumeNewForegroundRequest(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	s, page := testWindow(t, m, "main")
	reportUnavailable(m, s, page, errors.New("controller unavailable"))

	// Hold the worker until both presentations have queued their failures.
	resume := make(chan struct{})
	a.callbacks.add(func() {
		select {
		case <-resume:
		case <-a.ctx.Done():
		}
	})
	var reopenPending bool
	worker(m, func() bool {
		s.Show()
		s.Hide()
		// Inspect the graph between the stale callback and the new one.
		a.callbacks.add(func() {
			s.do(func() {
				reopenPending = s.foreground && s.failureQueued && len(m.Notifications) == 0
			})
		})
		s.Focus()
		return true
	})
	close(resume)
	m.WaitUntil(time.Second, func() bool { return m.Quits != 0 })
	if !reopenPending || len(m.Notifications) != 1 || m.Quits != 1 || s.window.Visible() {
		t.Fatal("the stale callback consumed or cleared the new foreground request")
	}
}

func TestFatalOverlayWebViewFailureClosesWithoutPresentation(t *testing.T) {
	t.Run("WebView2", func(t *testing.T) { testFailedOverlay(t, core.OSWindows) })
	t.Run("WebKitGTK", func(t *testing.T) { testFailedOverlay(t, core.OSLinux) })
}

func testFailedOverlay(t *testing.T, platform core.OS) {
	t.Helper()
	m, a, _ := testAppOn(t, platform)
	s := testOverlay(t, m)
	page := m.Surface("index:0")
	outcome := make(chan string, 2)
	worker(m, func() bool {
		s.OnClosed(func() { outcome <- "closed" })
		s.OnReadyToShow(func() { s.ShowInactive(); outcome <- "presented" })
		return true
	})
	// Give a premature ShowInactive a chance to reach the backend before
	// it reports the permanent failure from its first WebView configuration.
	drainWindowCallbacks(m, a)
	if s.window.Visible() || s.shown || len(outcome) != 0 || page.Config().PointerEvents != core.WindowPointerNone {
		t.Fatal("overlay presented or captured input before native WebView creation")
	}
	reportUnavailable(m, s, page, errors.New("web runtime missing"))
	m.WaitUntil(time.Second, func() bool { return len(outcome) != 0 })
	if got := <-outcome; got != "closed" {
		t.Fatalf("failed overlay was %s", got)
	}
	if !s.fatalInit || s.shown || s.ready != nil || s.stopDeadline != nil || s.window.Visible() || !s.window.Closed() {
		t.Fatal("failed overlay kept a window or a presentation request")
	}
	if !s.IsDestroyed() || !s.listeners.Disposed() || a.windows[s.Label] != nil || len(m.Surfaces()) != 0 {
		t.Fatal("failed overlay did not run normal close cleanup")
	}
	for _, cmd := range page.Window() {
		if cmd.Action == nsgotest.WindowShow || cmd.Action == nsgotest.WindowOrderFront {
			t.Fatal("failed overlay sent a native presentation command")
		}
		if cmd.Action == nsgotest.WindowSetPointerEvents && cmd.PointerEvents != core.WindowPointerNone {
			t.Fatal("failed overlay captured the pointer")
		}
	}
	if len(m.Notifications) != 0 || m.Quits != 0 || a.ctx.Err() != nil {
		t.Fatal("failed overlay interrupted the gateway")
	}
}

func TestWebKitGTKOverlayMapsAfterCreationBeforeNavigation(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSLinux)
	s := testOverlay(t, m)
	page := m.Surface("index:0")
	host, ok := any(page).(interface{ CreateWeb(string) })
	if !ok {
		t.Skip("stock NSGo has no WebView creation event")
	}
	worker(m, func() bool { s.OnReadyToShow(s.ShowInactive); return true })
	drainWindowCallbacks(m, a)
	if s.webCreated || s.shown || s.window.Visible() || s.stopDeadline != nil {
		t.Fatal("overlay mapped before WebKitGTK created its widget")
	}
	host.CreateWeb("id:desktop-page")
	drainWindowCallbacks(m, a)
	if !s.webCreated || !s.shown || !s.window.Visible() || s.foreground || s.focused() || s.page != nil {
		t.Fatal("overlay must map without activation before the first navigation")
	}
	page.Navigate("id:desktop-page", core.WebNavigation{URL: buildinfo.AppOrigin + "/"})
	page.PostMessage("id:desktop-page", readyMessage)
	drainWindowCallbacks(m, a)
	if s.page == nil || !s.page.ready || s.fatalInit || s.IsDestroyed() {
		t.Fatal("mapped overlay did not complete the handshake")
	}
	shows := 0
	for _, cmd := range page.Window() {
		switch cmd.Action {
		case nsgotest.WindowShow:
			shows++
		case nsgotest.WindowOrderFront:
			t.Fatal("overlay requested activation")
		}
	}
	if shows != 1 {
		t.Fatalf("got %d native show requests, want one", shows)
	}
}

func TestFailedOverlayRejectsExplicitPresentation(t *testing.T) {
	for name, present := range map[string]func(*Surface){
		"show": (*Surface).Show, "inactive": (*Surface).ShowInactive, "focus": (*Surface).Focus,
	} {
		t.Run(name, func(t *testing.T) {
			m, _, _ := testAppOn(t, core.OSWindows)
			s := testOverlay(t, m)
			// A synchronous mount failure can set fatalInit before OnReadyToShow.
			m.Post(func() { s.fatalInit = true })
			m.Settle()
			worker(m, func() bool { present(s); return true })
			if s.window.Visible() || !s.IsDestroyed() || m.Quits != 0 || len(m.Notifications) != 0 {
				t.Fatal("explicit presentation retained or showed a failed overlay")
			}
		})
	}
}

func TestFatalWebViewErrorAfterDeadlineOrLinuxMapping(t *testing.T) {
	for name, platform := range map[string]core.OS{"deadline": core.OSWindows, "mapped": core.OSLinux} {
		t.Run(name, func(t *testing.T) {
			m, a, _ := testAppOn(t, platform)
			s, page := testWindow(t, m, "main")
			worker(m, func() bool { s.OnReadyToShow(s.Show); return true })
			if platform == core.OSWindows {
				m.Advance(10 * time.Second)
			}
			m.WaitUntil(time.Second, s.window.Visible)
			if !s.shown || !s.foreground || s.ready != nil || s.stopDeadline != nil || s.fatalInit {
				t.Fatal("expected the foreground window to have finished presentation")
			}
			reportUnavailable(m, s, page, errors.New("controller unavailable"))
			m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
			if len(m.Notifications) != 1 || a.ctx.Err() == nil {
				t.Fatal("late failure did not notify and shut down")
			}
		})
	}
}

func TestWebViewFailureDoesNotQuitForSecondaryOrRecoverableErrors(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	s, page := testWindow(t, m, "main")
	secondary, other := testWindow(t, m, "inspector")
	worker(m, func() bool {
		s.OnReadyToShow(s.Show)
		secondary.OnReadyToShow(secondary.Show)
		return true
	})
	reportUnavailable(m, secondary, other, errors.New("secondary controller unavailable"))
	m.Post(func() {
		s.webError(&core.WebError{Domain: "COREWEBVIEW2_WEB_ERROR_STATUS", Err: errors.New("development server unavailable")})
	})
	m.WaitUntil(time.Second, s.window.Visible)
	if !worker(m, ReloadAll) {
		t.Fatal("developer reload unavailable")
	}
	page.PostMessage("id:desktop-page", readyMessage)
	if s.fatalInit || !s.page.ready || m.Quits != 0 || len(m.Notifications) != 0 || a.ctx.Err() != nil {
		t.Fatal("recoverable development navigation or secondary view shut down the app")
	}
}

func TestWebViewBackgroundTracksAppearanceAndPreservesTransparentPanels(t *testing.T) {
	m, _, _ := testAppOn(t, core.OSWindows)
	_, page := testWindow(t, m, "main")
	panel := worker(m, func() *Surface {
		return NewWindow("overlay-web", WindowOptions{
			Panel: true, Transparent: true, NoActivate: true, Width: 300, Height: 200,
		})
	})
	if panel == nil {
		t.Fatal("missing transparent panel")
	}
	panelSurface := m.Surface("index:1")

	check := func(want core.Color) {
		t.Helper()
		got := page.FindMounted("id:desktop-page").Style.Background
		if got != want {
			t.Fatalf("opaque desktop-page background = %#08x, want %#08x", uint32(got), uint32(want))
		}
		if transparentBg := panelSurface.FindMounted("id:desktop-page").Style.Background; transparentBg != 0 {
			t.Fatalf("transparent panel background = %#08x, want 0", uint32(transparentBg))
		}
	}

	check(nativeui.Theme(false).Background)

	worker(m, func() bool { SetAppearance("dark"); return true })
	m.Settle()
	check(nativeui.Theme(true).Background)

	worker(m, func() bool { SetAppearance("light"); return true })
	m.Settle()
	check(nativeui.Theme(false).Background)

	worker(m, func() bool { SetAppearance("system"); return true })
	m.SetEnvironment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Dark: true})
	m.Settle()
	check(nativeui.Theme(true).Background)
}
