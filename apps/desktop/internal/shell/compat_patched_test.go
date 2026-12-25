package shell

import (
	"os"
	"reflect"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type patchedWebHost interface {
	CreateWeb(string)
	FailWebInit(string, error)
}

func requirePatchedNSGo(t *testing.T) {
	t.Helper()
	check := func(value any, api reflect.Type) {
		t.Helper()
		if reflect.TypeOf(value).Implements(api) {
			return
		}
		if os.Getenv("ASTRLINK_NSGO_PATCHED") == "1" {
			t.Fatalf("expected patched NSGo: %T does not implement %v", value, api)
		}
		t.Skipf("stock NSGo lacks %v; run bun scripts/nsgo.mjs test", api)
	}
	check((*core.Ref)(nil), reflect.TypeFor[transparentView]())
	check((*core.Ref)(nil), reflect.TypeFor[dragView]())
	check((*core.Ref)(nil), reflect.TypeFor[webCreatedView]())
	check((*desktop.Tray)(nil), reflect.TypeFor[secondaryTray]())
	check((*desktop.Window)(nil), reflect.TypeFor[inactiveWindow]())
	check((*desktop.Window)(nil), reflect.TypeFor[focusWindow]())
	check((*desktop.Window)(nil), reflect.TypeFor[closeRequester]())
	check((*nsgotest.Surface)(nil), reflect.TypeFor[patchedWebHost]())
}

func TestPatchedNSGoTransparentOverlayCreation(t *testing.T) {
	requirePatchedNSGo(t)
	m, a, _ := testAppOn(t, core.OSLinux)
	s := testOverlay(t, m)
	page := m.Surface("index:0")
	commands := page.FindMounted("id:desktop-page").WebCommands
	if len(commands) != 1 || commands[0].Value != "1" || commands[0].Data != nil {
		t.Fatalf("transparent overlay commands = %+v", commands)
	}

	worker(m, func() bool { s.OnReadyToShow(s.ShowInactive); return true })
	drainWindowCallbacks(m, a)
	if s.webCreated || s.window.Visible() {
		t.Fatal("overlay presented before native WebView creation")
	}
	any(page).(patchedWebHost).CreateWeb("id:desktop-page")
	drainWindowCallbacks(m, a)
	if !s.webCreated || !s.window.Visible() || s.focused() || s.page != nil {
		t.Fatal("WebView creation should reveal the overlay without focus or navigation")
	}
}

// NSGo 0.7.0's nsgotest maps both extension commands to kind zero. Inspect
// a raw commit too, before the model discards the driver's command IDs.
func TestPatchedNSGoWebCommands(t *testing.T) {
	requirePatchedNSGo(t)
	const (
		webSetTransparent = 240
		webSetDragRegions = 241
	)
	root := core.NewRoot(core.RootOptions{CheckCommits: true})
	defer root.Dispose()
	tree := core.NewTree(root, core.ApproxTextEngine{})
	tree.Resize(core.Size{Width: 320, Height: 240}, core.Geometry{})
	ref := &core.Ref{}
	tree.Mount(func(*core.Scope) core.Node { return core.WebView{Ref: ref} })
	tree.Commit()
	transparent(ref)
	setDragRegions(ref, nil)
	batch := tree.Commit()
	if batch == nil || len(batch.Items) != 2 {
		t.Fatalf("expected transparency and drag commands, got %+v", batch)
	}
	first, second := batch.Items[0], batch.Items[1]
	if first.WebCommand != webSetTransparent || first.Value != "1" || second.WebCommand != webSetDragRegions || first.ID != second.ID {
		t.Fatalf("wrong WebView commands: %+v", batch.Items)
	}
}

func TestPatchedNSGoDragRegions(t *testing.T) {
	requirePatchedNSGo(t)
	m, _, _ := testApp(t)
	s, page := testWindow(t, m, "main")
	web := page.FindMounted("id:desktop-page")
	regions := make([]core.Bounds, 128)
	for i := range regions {
		regions[i] = core.Bounds{Origin: core.Point{X: core.Points(i)}, Size: core.Size{Width: 1, Height: 24}}
	}
	want := slices.Clone(regions)
	m.Post(func() {
		setDragRegions(s.view, regions)
		clear(regions)
		setDragRegions(s.view, append(regions, core.Bounds{}))
	})
	m.Settle()
	if len(web.WebCommands) != 2 {
		t.Fatalf("expected two drag commands, got %+v", web.WebCommands)
	}
	// The driver's named []Bounds payload is internal to NSGo.
	for i, expected := range [][]core.Bounds{want, nil} {
		payload := reflect.ValueOf(web.WebCommands[i].Data)
		if !payload.IsValid() || !payload.CanConvert(reflect.TypeOf(want)) ||
			!slices.Equal(payload.Convert(reflect.TypeOf(want)).Interface().([]core.Bounds), expected) {
			t.Fatalf("drag command %d: expected %d copied regions, got %+v", i, len(expected), web.WebCommands[i])
		}
	}
}

func TestPatchedNSGoSecondaryTrayClick(t *testing.T) {
	requirePatchedNSGo(t)
	m, a, _ := testApp(t)
	var clicks atomic.Int32
	tray := worker(m, func() *Tray {
		tray, err := NewTray(TrayOptions{Title: "Usage", Click: func() { clicks.Add(1) }})
		if err != nil {
			t.Error(err)
		}
		return tray
	})
	if tray == nil {
		t.Fatal("missing tray")
	}
	anchor := core.Bounds{Origin: core.Point{X: 20}, Size: core.Size{Width: 16, Height: 16}}
	m.ClickTrayTitle("Usage", core.MouseButtonRight, anchor)
	drainWindowCallbacks(m, a)
	if clicks.Load() != 1 || worker(m, tray.Bounds) != rectangle(anchor) {
		t.Fatalf("secondary click count = %d, anchor = %+v", clicks.Load(), tray.anchor)
	}
	m.Post(func() { secondary(tray.tray, nil) })
	m.Settle()
	m.ClickTrayTitle("Usage", core.MouseButtonRight)
	m.ClickTrayTitle("Usage", core.MouseButtonLeft)
	drainWindowCallbacks(m, a)
	if clicks.Load() != 2 {
		t.Fatalf("removing the secondary handler should leave only primary clicks, got %d", clicks.Load())
	}
}

func TestPatchedNSGoInactiveShowAndWindowFocus(t *testing.T) {
	requirePatchedNSGo(t)
	m, _, _ := testAppOn(t, core.OSLinux)
	if got, want := worker(m, CanShowInactive), runtime.GOOS != "linux"; got != want {
		t.Fatalf("CanShowInactive without placement = %v, want %v", got, want)
	}
	m.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, WindowCapabilities: desktop.WindowCapabilities{Place: true}})
	if got, want := worker(m, CanShowInactive), hasInactiveHint(); got != want {
		t.Fatalf("CanShowInactive with placement = %v, want %v", got, want)
	}
	main, _ := testWindow(t, m, "main")
	other, _ := testWindow(t, m, "approval")
	checkFocus := func(s *Surface, want bool) {
		t.Helper()
		if got := worker(m, s.IsFocused); got != want || s.state.focused != want {
			t.Fatalf("%s Focused = %v, OnFocus state = %v, want %v", s.Label, got, s.state.focused, want)
		}
	}
	worker(m, func() bool { main.Focus(); other.ShowInactive(); return true })
	if !worker(m, other.IsVisible) {
		t.Fatal("inactive window did not map after confirmation")
	}
	checkFocus(main, true)
	checkFocus(other, false)
	worker(m, func() bool { other.Focus(); return true })
	checkFocus(main, false)
	checkFocus(other, true)
}

func TestPatchedNSGoHTMLAndNativeCloseShareInterception(t *testing.T) {
	requirePatchedNSGo(t)
	m, a, _ := testAppOn(t, core.OSWindows)
	s, page := testWindow(t, m, "main")
	page.PostMessage("id:desktop-page", readyMessage)
	var requests []*desktop.WindowClosing
	m.Post(func() {
		s.window.OnClosing(s.listeners, func(c *desktop.WindowClosing) { requests = append(requests, c) })
	})
	var calls atomic.Int32
	worker(m, func() bool { s.OnClosing(func() { calls.Add(1) }); return true })
	htmlClose(t, m, s)
	drainWindowCallbacks(m, a)
	if calls.Load() != 1 || len(requests) != 1 || !requests[0].Canceled() || s.IsDestroyed() {
		t.Fatal("HTML close bypassed the native closing handler or shell veto")
	}
	if page.Close() {
		t.Fatal("native close bypassed the shell veto")
	}
	drainWindowCallbacks(m, a)
	if calls.Load() != 2 || len(requests) != 2 || !requests[1].Canceled() || s.IsDestroyed() {
		t.Fatal("native close did not follow the same cancellation path")
	}
}
