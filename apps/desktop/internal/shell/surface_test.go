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
)

const readyMessage = `{"v":1,"kind":"ready","document":"one","label":"spoof"}`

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
	page.PostMessage("id:desktop-page", readyMessage)
	r.events = nil
	m.SetWindowEnvironment("main", func(e *core.Environment) { e.Lifecycle = core.LifecycleInactive; e.Maximized = true })
	m.SetWindowEnvironment("main", func(e *core.Environment) { e.FullScreen = true })
	m.Post(func() { s.page.coalesce("toys:pointer", 1); s.page.coalesce("toys:pointer", 2) })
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
		if ev.name == "toys:pointer" && ev.payload != 2 {
			t.Fatal("stale pointer")
		}
	}
	for _, name := range []string{bridge.EventWindowFocus, bridge.EventWindowResized, "toys:pointer"} {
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
	m.Post(func() { old.coalesce("toys:frames", 1); main.attach() })
	if err := old.Send([]byte("stale")); err != nil {
		t.Fatal(err)
	}
	m.Settle()
	m.Advance(20 * time.Millisecond)
	for _, ev := range r.events {
		if ev.name == "toys:frames" {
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

func TestOverlayStartsTransparentWithoutFocusOrPointerCapture(t *testing.T) {
	m, _, _ := testApp(t)
	s := worker(m, func() *Surface {
		return NewWindow("toy-pet", WindowOptions{
			Width: 1280, Height: 719, X: -1280, Positioned: true, Panel: true, NoActivate: true, Transparent: true, AlwaysOnTop: true,
		})
	})
	if s == nil || len(m.Opened) != 1 {
		t.Fatal("panel unavailable")
	}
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
