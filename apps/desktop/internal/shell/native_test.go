package shell

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func testNativePanel(t *testing.T, m *nsgotest.App, o NativePanelOptions, mount NativeMount) (*Surface, *nsgotest.Surface) {
	t.Helper()
	s := worker(m, func() *Surface { return NewNativePanel("native", o, mount) })
	if !s.IsNative() || s.IsDestroyed() {
		t.Fatal("missing native panel")
	}
	return s, m.Surface("index:0")
}

func TestNativePanelLifetime(t *testing.T) {
	m, a, router := testApp(t)
	m.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Lifecycle: core.LifecycleActive})
	var content *core.Scope
	var enqueue func(func())
	var ready, hidden, closing, closed, actions atomic.Int32
	o := NativePanelOptions{Width: 300, Height: 140, HideOnBlur: true, Transparent: true, Material: desktop.WindowMaterialPopover}
	s, panel := testNativePanel(t, m, o, func(cx *core.Scope, dispatch func(func())) core.Node {
		content, enqueue = cx, dispatch
		return core.View{TestID: "card", Style: core.Style{FlexGrow: 1}, OnPress: func(core.PressEvent) {
			dispatch(func() {
				if w := Lookup("native"); w != nil && w.IsVisible() {
					actions.Add(1)
				}
			})
		}}
	})
	if cfg := panel.Config(); cfg.Kind != nsgotest.SurfacePanel || !cfg.Hidden || !cfg.HideOnBlur || !cfg.Transparent || cfg.Material != desktop.WindowMaterialNone {
		t.Fatalf("wrong opening options: %+v", cfg)
	}
	if s.view != nil || s.page != nil || len(panel.QueryMounted("id:desktop-page")) != 0 || worker(m, ReloadAll) {
		t.Fatal("native surface created or reloaded a WebView")
	}
	worker(m, func() bool {
		s.OnClosing(func() { closing.Add(1) })
		s.OnHidden(func() { hidden.Add(1) })
		s.OnClosed(func() { closed.Add(1) })
		s.OnReadyToShow(func() { ready.Add(1); s.Show() })
		return true
	})
	drainWindowCallbacks(m, a)
	if ready.Load() != 1 || !worker(m, s.IsVisible) || s.stopDeadline != nil {
		t.Fatal("native show waited for a WebView")
	}
	panel.Press("id:card")
	drainWindowCallbacks(m, a)
	if actions.Load() != 1 {
		t.Fatal("panel action failed to round-trip through the worker")
	}
	panel.BlurWindow()
	panel.BlurWindow()
	drainWindowCallbacks(m, a)
	if hidden.Load() != 1 || closing.Load() != 0 || worker(m, s.IsVisible) || worker(m, s.IsFocused) {
		t.Fatal("blur did not deliver exactly one hide")
	}
	worker(m, func() bool {
		s.Show()
		s.Hide()
		s.Hide()
		s.Show()
		s.Focus()
		return true
	})
	// Simulate the OS returning focus to the app after BlurWindow.
	panel.FocusWindow()
	drainWindowCallbacks(m, a)
	if hidden.Load() != 2 || !worker(m, s.IsVisible) || content.Disposed() || len(m.Surfaces()) != 1 {
		t.Fatalf("panel reuse failed, hidden = %d", hidden.Load())
	}
	if !worker(m, s.IsFocused) || !s.state.focused {
		t.Fatal("focus did not return to the reopened panel")
	}
	if panel.Close() {
		t.Fatal("user close bypassed OnClosing")
	}
	drainWindowCallbacks(m, a)
	if closing.Load() != 1 || s.IsDestroyed() {
		t.Fatal("intercepted close disposed the panel")
	}

	// Hold the callback queue until the surface has been retired.
	release := make(chan struct{})
	a.callbacks.add(func() {
		select {
		case <-release:
		case <-a.ctx.Done():
		}
	})
	m.Post(func() { enqueue(func() { actions.Add(1) }) })
	m.Settle()
	worker(m, func() bool { s.Destroy(); s.Close(); return true })
	close(release)
	drainWindowCallbacks(m, a)
	if !s.IsDestroyed() || !s.listeners.Disposed() || !content.Disposed() || closed.Load() != 1 || actions.Load() != 1 || len(a.windows) != 0 {
		t.Fatal("destroy leaked scopes, callbacks or label")
	}
	if len(router.attached) != 0 || len(router.detached) != 0 || len(router.events) != 0 {
		t.Fatal("native panel interacted with the bridge")
	}
}

func TestNativePanelLabelAndReload(t *testing.T) {
	m, _, router := testApp(t)
	mount := func(*core.Scope, func(func())) core.Node { return core.Text{TestID: "card", Content: "Ready"} }
	o := NativePanelOptions{Width: 300, Height: 160, Material: desktop.WindowMaterialPopover}
	s, panel := testNativePanel(t, m, o, mount)
	if panel.Config().Material != o.Material {
		t.Fatal("opaque panel lost material")
	}
	web, page := testWindow(t, m, "main")
	page.PostMessage("id:desktop-page", readyMessage)
	ep := web.page
	if web.IsNative() || !worker(m, func() bool {
		return NewNativePanel("native", o, mount) == s && NewWindow("native", WindowOptions{}) == nil &&
			NewNativePanel("main", o, mount) == nil && Lookup("main") == web
	}) || len(m.Surfaces()) != 2 {
		t.Fatal("label collision created or returned the wrong surface")
	}
	worker(m, func() bool { s.Show(); return true })
	if !worker(m, ReloadAll) || ep.ctx.Err() == nil || len(router.attached) != 1 || len(router.detached) != 1 || router.detached[0] != ep.caller {
		t.Fatal("reload did not retire just the WebView")
	}
	commands := page.FindMounted("id:desktop-page").WebCommands
	if len(commands) == 0 || commands[len(commands)-1].Command != nsgotest.WebReload {
		t.Fatalf("sibling WebView did not reload: %+v", commands)
	}
	if !worker(m, s.IsVisible) || !panel.Exists("id:card") || s.page != nil || s.view != nil {
		t.Fatal("reload disturbed the native panel")
	}
}

func TestNativePanelPlacement(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		place, anchor, transparent bool
	}{
		{"anchored", true, true, true},
		{"X11", true, false, false},
		{"Wayland", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, router := testAppOn(t, core.OSLinux)
			primary := Rectangle{20, 40, 1000, 720}
			secondary := Rectangle{-960, 30, 960, 690}
			bounds := func(r Rectangle) core.Bounds {
				return core.Bounds{Origin: core.Point{X: core.Points(r.X), Y: core.Points(r.Y)}, Size: core.Size{Width: core.Points(r.Width), Height: core.Points(r.Height)}}
			}
			m.SetEnvironment(core.Environment{
				OS: core.OSLinux, Idiom: core.IdiomDesktop,
				WindowCapabilities: desktop.WindowCapabilities{Place: tc.place, Transparent: tc.transparent},
				Displays: []core.DisplayInfo{
					{ID: "left", Frame: bounds(Rectangle{-960, 0, 960, 720}), VisibleFrame: bounds(secondary), Scale: 2},
					{ID: "main", Main: true, Frame: bounds(Rectangle{0, 0, 1040, 800}), VisibleFrame: bounds(primary), Scale: 1},
				},
			})
			tray := worker(m, func() *Tray {
				tray, err := NewTray(TrayOptions{Title: "Native", Click: func() {}})
				if err != nil {
					t.Error(err)
				}
				return tray
			})
			icon := bounds(Rectangle{-500, 4, 20, 20})
			wantWork := primary
			if tc.anchor {
				m.ClickTrayTitle("Native", core.MouseButtonLeft, icon)
				wantWork = secondary
			}
			var height *core.Signal[core.Points]
			var work Rectangle
			o := NativePanelOptions{Width: 1080, Height: 2880, FitContent: true, Transparent: true, Material: desktop.WindowMaterialPopover, Tray: tray, Gap: 2}
			s, panel := testNativePanel(t, m, o, func(cx *core.Scope, _ func(func())) core.Node {
				work = WorkAreaForTray(tray)
				height = core.NewSignal(cx, core.Points(120))
				return core.View{TestID: "card", StyleFunc: func() core.Style {
					return core.Style{Width: core.Pt(320), Height: core.Pt(height.Get())}
				}}
			})
			if work != wantWork || panel.Config().Material != desktop.WindowMaterialNone || panel.Config().Transparent != tc.transparent || s.options.Transparent != tc.transparent {
				t.Fatalf("work area %+v, config %+v", work, panel.Config())
			}
			worker(m, func() bool { s.Show(); return true })
			if !worker(m, s.IsVisible) || s.stopDeadline != nil || len(router.attached) != 0 {
				t.Fatal("native panel did not show directly")
			}
			for i, h := range []int{120, 380, 80} {
				m.Post(func() { height.Set(core.Points(h)) })
				m.Settle()
				got := worker(m, s.Bounds)
				if got.Width != 320 || got.Height != h {
					t.Fatalf("fitted frame = %+v, want 320 x %d", got, h)
				}
				var moves []core.WindowFrame
				var shows []nsgotest.WindowRequest
				for _, req := range panel.Window() {
					switch req.Action {
					case nsgotest.WindowSetFrame:
						moves = append(moves, req.Frame)
					case nsgotest.WindowShow:
						shows = append(shows, req)
					}
				}
				if len(shows) != 1 {
					t.Fatalf("show requests: %+v", shows)
				}
				switch {
				case !tc.place:
					if len(moves) != 0 || shows[0].Placement != 0 || shows[0].AnchorBounds != (core.Bounds{}) {
						t.Fatal("attempted absolute positioning on Wayland")
					}
				case tc.anchor:
					if len(moves) != 0 || shows[0].AnchorBounds != anchorWithGap(icon, 2) || got.X != -650 || got.Y != 32 {
						t.Fatalf("anchored frame %+v, commands %+v", got, panel.Window())
					}
				default:
					want := core.WindowFrame{Move: true, X: 360, Y: core.Points(40 + (720-h)/2)}
					if len(moves) != i+1 || moves[i] != want {
						t.Fatalf("moves %+v, want move %d = %+v", moves, i+1, want)
					}
				}
			}
			if !slices.ContainsFunc(panel.Window(), func(req nsgotest.WindowRequest) bool {
				return req.Action == nsgotest.WindowFitSize && req.Frame.Height == 80
			}) {
				t.Fatal("no fitted size after shrink")
			}
		})
	}
}

func TestNativePanelTrayClosingPolicy(t *testing.T) {
	m, a, _ := testApp(t)
	tray := worker(m, func() *Tray {
		tray, err := NewTray(TrayOptions{Title: "Native"})
		if err != nil {
			t.Error(err)
		}
		return tray
	})
	o := NativePanelOptions{Tray: tray, Width: 300, Height: 140, HideOnBlur: true}
	s, panel := testNativePanel(t, m, o, func(*core.Scope, func(func())) core.Node { return core.Text{Content: "Tray"} })
	var closing, failures atomic.Int32
	err := errors.New("placement unavailable")
	worker(m, func() bool {
		s.OnClosing(func() { closing.Add(1) })
		s.OnPlacementError(func(got error) {
			if errors.Is(got, err) && !s.IsVisible() {
				failures.Add(1)
			}
		})
		s.Show()
		s.Hide()
		s.Show()
		return true
	})
	drainWindowCallbacks(m, a)
	if closing.Load() != 0 {
		t.Fatal("explicit hide re-entered the tray closing policy")
	}
	panel.BlurWindow()
	drainWindowCallbacks(m, a)
	if closing.Load() != 1 {
		t.Fatal("blur missed the existing tray closing policy")
	}

	worker(m, func() bool { s.Show(); return true })
	// nsgotest has no placement failure event. Mirror NSGo's transition
	// to hidden before invoking the shell handler.
	m.Post(func() { s.window.Hide(); s.placementFailed(err) })
	m.Settle()
	drainWindowCallbacks(m, a)
	if failures.Load() != 1 {
		t.Fatal("placement failure missed worker callback")
	}
}

func TestUnanchoredFirstFit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		hide          bool
		width, height core.Points
		x, y          core.Points
	}{
		{"early show", false, 360, 300, 460, 210},
		{"cancel before fit", true, 360, 300, 460, 210},
		{"oversized", false, 1080, 800, 100, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, _ := testAppOn(t, core.OSLinux)
			work := core.Bounds{Size: core.Size{Width: 1280, Height: 720}}
			env := core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop,
				WindowCapabilities: desktop.WindowCapabilities{Place: true},
				Displays:           []core.DisplayInfo{{ID: "main", Main: true, Frame: work, VisibleFrame: work, Scale: 1}},
			}
			m.SetEnvironment(env)
			o := NativePanelOptions{Width: 1080, Height: 2880, FitContent: true, Tray: &Tray{app: a}}
			var s *Surface
			// Mount before Settle so it drains all mount-time posts before
			// attaching and committing the new surface.
			a.scope.Run(func() {
				post := a.post
				a.post = func(fn func()) { fn() }
				defer func() { a.post = post }()
				s = NewNativePanel("native", o, func(*core.Scope, func(func())) core.Node {
					return core.View{Style: core.Style{Width: core.Pt(tc.width), Height: core.Pt(tc.height)}}
				})
				s.Show()
				if s.fitted || !s.pendingUnanchoredShow || s.window.Visible() {
					t.Error("show did not wait for first fit")
				}
				if tc.hide {
					s.Hide()
				}
				s.window.Scope().Post(func() {
					if s.fitted || s.window.Visible() {
						t.Error("a queued post presented the panel before layout")
					}
				})
			})
			m.Settle()
			panel := m.Surface("index:0")
			if !s.fitted || s.pendingUnanchoredShow || worker(m, s.IsVisible) == tc.hide {
				t.Fatal("wrong presentation state after first fit")
			}
			want := core.WindowFrame{Move: true, X: tc.x, Y: tc.y}
			type command struct {
				action nsgotest.WindowAction
				frame  core.WindowFrame
			}
			expectedCommands := []command{{nsgotest.WindowFitSize, core.WindowFrame{Width: tc.width, Height: tc.height}}}
			if !tc.hide {
				expectedCommands = append(expectedCommands, command{nsgotest.WindowSetFrame, want}, command{nsgotest.WindowShow, core.WindowFrame{}})
			}
			var commands []command
			for _, req := range panel.Window() {
				switch req.Action {
				case nsgotest.WindowFitSize, nsgotest.WindowSetFrame, nsgotest.WindowShow:
					commands = append(commands, command{req.Action, req.Frame})
				}
			}
			if !slices.Equal(commands, expectedCommands) {
				t.Fatalf("first presentation %+v, want %+v", commands, expectedCommands)
			}
			// Simulate GTK reporting its initial, positive frame late.
			env.WindowFrame = core.WindowFrame{Move: true, Width: 1080, Height: 2880}
			m.SetEnvironment(env)
			m.Post(func() {
				if frame := s.window.Frame(); frame != env.WindowFrame {
					t.Errorf("test did not inject stale frame: %+v", frame)
				}
			})
			m.Settle()
			if got := worker(m, s.Bounds); got.Width != int(tc.width) || got.Height != int(tc.height) {
				t.Fatalf("stale platform size replaced fitted bounds: %+v", got)
			}
			worker(m, func() bool { s.Hide(); s.Show(); return true })
			moves, shows := 0, 0
			for _, req := range panel.Window() {
				switch req.Action {
				case nsgotest.WindowSetFrame:
					if req.Frame != want {
						t.Fatalf("move %+v, want %+v", req.Frame, want)
					}
					moves++
				case nsgotest.WindowShow:
					shows++
					if moves != shows {
						t.Fatal("show before move")
					}
				}
			}
			expected := 2
			if tc.hide {
				expected = 1
			}
			if shows != expected || moves != expected {
				t.Fatalf("got %d moves, %d shows", moves, shows)
			}
		})
	}
}

func TestNativeWindowLifetime(t *testing.T) {
	m, a, router := testApp(t)
	m.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Lifecycle: core.LifecycleActive})
	o := NativeWindowOptions{Title: "Review", Width: 440, Height: 620, MinWidth: 380, MinHeight: 460, Resizable: true, AlwaysOnTop: true}
	var content *core.Scope
	blurs := 0
	s := worker(m, func() *Surface {
		return NewNativeWindow("review", o, func(cx *core.Scope, _ func(func())) core.Node {
			content = cx
			OnWindowBlur(cx, func() { blurs++ })
			return core.View{TestID: "review.root", Style: core.Style{FlexGrow: 1}}
		})
	})
	if !s.IsNative() || s.IsDestroyed() || worker(m, s.IsVisible) || s.fitContent || s.options.Panel {
		t.Fatal("expected a hidden, live native window")
	}
	window := m.Surface("id:review.root")
	cfg := window.Config()
	if cfg.Kind != nsgotest.SurfaceWindow || !cfg.Hidden || cfg.Main || cfg.HideOnBlur || cfg.NoActivate ||
		cfg.Title != o.Title || cfg.TitleBar != desktop.TitleBarDefault || cfg.Width != 440 || cfg.Height != 620 ||
		cfg.Frame.Move || cfg.Constraints != (desktop.WindowConstraints{MinWidth: 380, MinHeight: 460}) {
		t.Fatalf("wrong opening options: %+v", cfg)
	}
	if s.view != nil || s.page != nil || s.stopDeadline != nil || len(window.QueryMounted("id:desktop-page")) != 0 || worker(m, ReloadAll) {
		t.Fatal("native window created or reloaded a WebView")
	}
	if worker(m, CanShowInactive) {
		// The review appears while a different application has the keyboard.
		window.BlurWindow()
		worker(m, func() bool { s.ShowInactive(); return true })
		if !worker(m, s.IsVisible) || slices.ContainsFunc(window.Window(), func(r nsgotest.WindowRequest) bool {
			return r.Action == nsgotest.WindowOrderFront
		}) {
			t.Fatal("inactive show must map without ordering front")
		}
		if worker(m, s.IsFocused) {
			t.Fatal("inactive show took focus")
		}
		worker(m, func() bool { s.Hide(); return true })
	}
	worker(m, func() bool { s.Focus(); return true })
	window.FocusWindow()
	if blurs != 0 {
		t.Fatal("initially hidden or inactive window reported a blur")
	}
	if !worker(m, s.IsVisible) || !worker(m, s.IsFocused) || !slices.ContainsFunc(window.Window(), func(r nsgotest.WindowRequest) bool {
		return r.Action == nsgotest.WindowOrderFront
	}) {
		t.Fatal("explicit focus did not activate a hidden window")
	}
	window.BlurWindow()
	window.BlurWindow()
	if blurs != 1 || !worker(m, s.IsVisible) {
		t.Fatalf("expected one blur without hiding the window, got %d", blurs)
	}
	worker(m, func() bool {
		s.Hide()
		s.Show()
		s.SetTitle("检查")
		s.SetAlwaysOnTop(false)
		s.SetAlwaysOnTop(true)
		return true
	})
	if m.Surface("title:检查") != window || !worker(m, s.IsVisible) || !window.Exists("id:review.root") {
		t.Fatal("show or title change replaced the window")
	}
	var levels []core.WindowLevel
	for _, r := range window.Window() {
		switch r.Action {
		case nsgotest.WindowSetLevel:
			levels = append(levels, r.Level)
		case nsgotest.WindowSetControls:
			t.Fatal("native window overrode system controls")
		}
	}
	if !slices.Equal(levels, []core.WindowLevel{desktop.WindowLevelFloating, desktop.WindowLevelNormal, desktop.WindowLevelFloating}) {
		t.Fatalf("window levels = %v", levels)
	}
	var closing, closed atomic.Int32
	worker(m, func() bool {
		s.OnClosing(func() { closing.Add(1) })
		s.OnClosed(func() { closed.Add(1) })
		return true
	})
	if window.Close() {
		t.Fatal("OnClosing did not intercept the system close")
	}
	drainWindowCallbacks(m, a)
	if closing.Load() != 1 || closed.Load() != 0 || s.IsDestroyed() {
		t.Fatal("intercepted close disposed the window")
	}
	worker(m, func() bool { s.Close(); s.Close(); return true })
	drainWindowCallbacks(m, a)
	if closing.Load() != 1 || closed.Load() != 1 || !s.IsDestroyed() || !content.Disposed() || !s.listeners.Disposed() || len(a.windows) != 0 {
		t.Fatal("close leaked the native window or ran callbacks twice")
	}
	if len(router.attached) != 0 || len(router.detached) != 0 || len(router.events) != 0 {
		t.Fatal("native window interacted with the bridge")
	}
}

func TestNativeWindowLabels(t *testing.T) {
	m, _, _ := testApp(t)
	mount := func(*core.Scope, func(func())) core.Node { return core.View{TestID: "card"} }
	o := NativeWindowOptions{Width: 460, Height: 600}
	if !worker(m, func() bool {
		s := NewNativeWindow("review", o, mount)
		panel := NewNativePanel("tray", NativePanelOptions{Width: 300, Height: 120}, mount)
		return s != nil && panel != nil && NewNativeWindow("review", o, mount) == s &&
			NewNativePanel("review", NativePanelOptions{}, mount) == nil && NewNativeWindow("tray", o, mount) == nil &&
			NewWindow("review", WindowOptions{}) == nil && NewNativeWindow("missing", o, nil) == nil
	}) || len(m.Surfaces()) != 2 || !m.Surface("index:0").Config().Constraints.NoResize {
		t.Fatal("incorrect native surface reuse or resize policy")
	}
	web, _ := testWindow(t, m, "main")
	if !worker(m, func() bool {
		return NewNativeWindow("main", o, mount) == nil && NewNativePanel("main", NativePanelOptions{}, mount) == nil && Lookup("main") == web
	}) || len(m.Surfaces()) != 3 {
		t.Fatal("kind mismatch reused a WebView label")
	}
}

func TestCanNativeOverlay(t *testing.T) {
	m, _, _ := testAppOn(t, core.OSLinux)
	for _, caps := range []desktop.WindowCapabilities{
		{}, {Place: true}, {Transparent: true}, {Place: true, Transparent: true},
	} {
		m.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, WindowCapabilities: caps})
		if got := worker(m, CanNativeOverlay); got != (caps.Place && caps.Transparent) {
			t.Fatalf("CanNativeOverlay() = %v with %+v", got, caps)
		}
	}
}

func TestNativeOverlayLifetime(t *testing.T) {
	m, a, router := testAppOn(t, core.OSMacOS)
	m.SetEnvironment(core.Environment{
		OS: core.OSMacOS, Idiom: core.IdiomDesktop, Lifecycle: core.LifecycleActive,
		WindowCapabilities: desktop.WindowCapabilities{Place: true, Transparent: true},
	})
	o := NativeOverlayOptions{Bounds: Rectangle{-1280, 24, 1280, 696}, AlwaysOnTop: true}
	var content *core.Scope
	var clear bool
	mount := func(cx *core.Scope, _ func(func())) core.Node {
		content = cx
		cx.Effect(func() { clear = desktop.Transparent(cx) })
		return core.View{TestID: "toy-root", Style: core.Style{FlexGrow: 1}}
	}
	s := worker(m, func() *Surface { return NewNativeOverlay("toy-pet", o, mount) })
	if !s.IsNative() || s.IsDestroyed() || worker(m, s.IsVisible) || s.fitContent || !clear {
		t.Fatal("expected a hidden transparent native overlay")
	}
	panel := m.Surface("id:toy-root")
	cfg := panel.Config()
	if cfg.Kind != nsgotest.SurfacePanel || !cfg.Hidden || cfg.Main || !cfg.Transparent ||
		!cfg.NoActivate || !cfg.NoAnimation || cfg.PointerEvents != desktop.WindowPointerNone ||
		cfg.Frame != o.Bounds.frame(true) || cfg.Width != 1280 || cfg.Height != 696 ||
		cfg.HideOnBlur || cfg.Material != desktop.WindowMaterialNone || cfg.Dock != (core.PanelDock{}) ||
		worker(m, s.Bounds) != o.Bounds {
		t.Fatalf("wrong overlay opening options: %+v", cfg)
	}
	if s.view != nil || s.page != nil || s.epoch != 0 || len(panel.QueryMounted("id:desktop-page")) != 0 {
		t.Fatal("overlay created a WebView or bridge endpoint")
	}
	var ready atomic.Int32
	worker(m, func() bool {
		s.OnReadyToShow(func() { ready.Add(1); s.ShowInactive() })
		return true
	})
	drainWindowCallbacks(m, a)
	if ready.Load() != 1 || !worker(m, s.IsVisible) || worker(m, s.IsFocused) || s.stopDeadline != nil {
		t.Fatal("overlay did not show directly and inactively")
	}
	next := Rectangle{0, -900, 1440, 900}
	worker(m, func() bool { s.SetBounds(next); return true })
	if got := worker(m, s.Bounds); got != next {
		t.Fatalf("moved overlay bounds = %+v, want %+v", got, next)
	}
	worker(m, func() bool { s.Hide(); return true })
	if worker(m, s.IsVisible) || content.Disposed() {
		t.Fatal("hide failed to retain a hidden overlay")
	}
	worker(m, func() bool { s.Show(); return true })
	if worker(m, ReloadAll) || !worker(m, s.IsVisible) || worker(m, s.IsFocused) || !panel.Exists("id:toy-root") {
		t.Fatal("show or reload disturbed overlay or focus")
	}
	want := []nsgotest.WindowRequest{
		{Action: nsgotest.WindowSetLevel, Level: desktop.WindowLevelFloating},
		{Action: nsgotest.WindowSetShadow, On: false},
		{Action: nsgotest.WindowSetSkipTaskbar, On: true},
		{Action: nsgotest.WindowSetWorkspaces, Workspaces: desktop.WindowWorkspacesAll},
		{Action: nsgotest.WindowShow},
		{Action: nsgotest.WindowSetFrame, Frame: next.frame(true)},
		{Action: nsgotest.WindowHide},
		{Action: nsgotest.WindowShow},
	}
	if got := panel.Window(); !slices.Equal(got, want) {
		t.Fatalf("overlay commands = %+v, want %+v", got, want)
	}
	worker(m, func() bool { s.Close(); return true })
	if !s.IsDestroyed() || !content.Disposed() || !s.listeners.Disposed() || len(a.windows) != 0 {
		t.Fatal("close leaked overlay or scopes")
	}
	if len(router.attached) != 0 || len(router.detached) != 0 || len(router.events) != 0 {
		t.Fatal("native overlay interacted with the bridge")
	}
}

func TestNativeOverlayReleaseOnClose(t *testing.T) {
	for _, source := range []string{"platform", "application"} {
		t.Run(source, func(t *testing.T) {
			m, _, _ := testApp(t)
			s := worker(m, func() *Surface {
				return NewNativeOverlay("pet", NativeOverlayOptions{Bounds: Rectangle{0, 0, 1024, 600}},
					func(*core.Scope, func(func())) core.Node { return core.View{TestID: "overlay"} })
			})
			worker(m, func() bool { s.ShowInactive(); return true })
			panel := m.Surface("id:overlay")
			m.Post(func() { desktop.SetWindowPointerEvents(s.window.Scope(), desktop.WindowPointerAuto) })
			m.Settle()
			if source == "platform" {
				if !panel.Close() {
					t.Fatal("platform close was intercepted")
				}
			} else {
				worker(m, func() bool { s.Close(); return true })
			}
			var modes []core.WindowPointerEvents
			for _, cmd := range panel.Window() {
				if cmd.Action == nsgotest.WindowSetPointerEvents {
					modes = append(modes, cmd.PointerEvents)
				}
			}
			if !s.IsDestroyed() || !slices.Equal(modes, []core.WindowPointerEvents{desktop.WindowPointerAuto, desktop.WindowPointerNone}) {
				t.Fatalf("pointer modes on close: %v", modes)
			}
		})
	}
}

func TestNativeOverlayLabels(t *testing.T) {
	m, _, _ := testApp(t)
	mount := func(*core.Scope, func(func())) core.Node { return core.View{TestID: "overlay"} }
	o := NativeOverlayOptions{Bounds: Rectangle{0, 0, 1024, 600}, PointerEvents: desktop.WindowPointerPainted}
	p := NativePanelOptions{Width: 300, Height: 140}
	if !worker(m, func() bool {
		s := NewNativeOverlay("pet", o, mount)
		return s != nil && NewNativeOverlay("pet", o, mount) == s &&
			NewNativePanel("pet", p, mount) == nil && NewNativeWindow("pet", NativeWindowOptions{}, mount) == nil &&
			NewWindow("pet", WindowOptions{}) == nil &&
			NewNativePanel("tray", p, mount) != nil && NewNativeOverlay("tray", o, mount) == nil
	}) || len(m.Surfaces()) != 2 {
		t.Fatal("overlay label collision returned the wrong surface")
	}
	panel := m.Surface("index:0")
	if panel.Config().PointerEvents != desktop.WindowPointerPainted || slices.ContainsFunc(panel.Window(), func(r nsgotest.WindowRequest) bool {
		return r.Action == nsgotest.WindowSetLevel
	}) {
		t.Fatal("explicit painted mode or normal level lost")
	}
}

func TestNativeOverlayLosesTransparency(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSLinux)
	// SetWindowEnvironment targets titled windows only. Use one to inject
	// compositor loss into the same mounted overlay observer as a panel.
	s := worker(m, func() *Surface {
		return newSurface("overlay", surfaceOptions{Panel: true, NoActivate: true, Transparent: true}, &nativeSurface{
			open: func(cx *core.Scope, _ *Surface) *desktop.Window {
				return desktop.OpenWindow(cx, desktop.WindowOptions{
					Title: "Overlay", Width: 800, Height: 600, Hidden: true, Transparent: true,
					PointerEvents: desktop.WindowPointerPainted,
				}, nil)
			},
			mount: func(*core.Scope, func(func())) core.Node { return core.View{TestID: "overlay"} },
		})
	})
	worker(m, func() bool { s.ShowInactive(); return true })
	if !worker(m, s.IsVisible) {
		t.Fatal("transparent overlay did not show")
	}
	window := m.Surface("id:overlay")
	m.SetWindowEnvironment("Overlay", func(env *core.Environment) { env.WindowTransparent = false })
	drainWindowCallbacks(m, a)
	if !s.IsDestroyed() {
		t.Fatal("opaque overlay survived compositor loss")
	}
	commands := window.Window()
	off := slices.Index(commands, nsgotest.WindowRequest{Action: nsgotest.WindowSetPointerEvents, PointerEvents: desktop.WindowPointerNone})
	hide := slices.Index(commands, nsgotest.WindowRequest{Action: nsgotest.WindowHide})
	if off < 0 || hide <= off {
		t.Fatalf("overlay did not disable input before hiding: %+v", commands)
	}
}

func TestNativeOverlayDoublePlatformCloseCommitsPointerNone(t *testing.T) {
	m, a, _ := testApp(t)
	s := worker(m, func() *Surface {
		return NewNativeOverlay("pet-double-close", NativeOverlayOptions{
			Bounds:        Rectangle{0, 0, 800, 600},
			PointerEvents: desktop.WindowPointerPainted,
		}, func(*core.Scope, func(func())) core.Node { return core.View{TestID: "overlay-double"} })
	})
	worker(m, func() bool {
		s.ShowInactive()
		return true
	})
	window := m.Surface("id:overlay-double")
	// Switch to WindowPointerAuto (drag capture), mark closing and attempt to
	// restore WindowPointerPainted, then fire platform close.
	worker(m, func() bool {
		s.do(func() {
			s.SetPointerEvents(desktop.WindowPointerAuto)
			s.releasePanelInput()
			s.SetPointerEvents(desktop.WindowPointerPainted)
		})
		return true
	})
	window.Close()
	drainWindowCallbacks(m, a)
	reqs := window.Window()
	var last desktop.WindowPointerEvents
	var sawPointer bool
	for _, r := range reqs {
		if r.Action == nsgotest.WindowSetPointerEvents {
			last = r.PointerEvents
			sawPointer = true
		}
	}
	if !sawPointer || last != desktop.WindowPointerNone {
		t.Fatalf("expected final WindowPointerNone after close, got saw=%v last=%v reqs=%+v", sawPointer, last, reqs)
	}
}
