package ui

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

type testLoginItem struct{}

func (testLoginItem) Enabled() (bool, error) { return true, nil }
func (testLoginItem) SetEnabled(bool) error  { return nil }

// Exercise the real host and window hooks with a temporary home, without
// registering unrelated background services or touching a system login item.
func startupModel(t *testing.T, login, hidden bool) (*nsgotest.App, *App, func(func()), <-chan bool) {
	t.Helper()
	m, a, run := windowModel(t, core.Environment{
		OS: core.OSMacOS, Idiom: core.IdiomDesktop, LaunchedAtLogin: login,
		Displays: []core.DisplayInfo{{Main: true, Scale: 1, Frame: core.Bounds{Size: core.Size{Width: 1600, Height: 1000}}}},
	})
	h := a.h
	configureStartup(t, h, hidden)
	// NSGo's headless model does not expose Dock state. Record the calls
	// while still forwarding them to the real shell.
	dock := make(chan bool, 4)
	a.setDockVisible = func(on bool) {
		dock <- on
		shell.SetDockVisible(on)
	}
	a.registerMainWindow()
	started := false
	h.OnStarted(func() { started = true })
	run(h.Start)
	t.Cleanup(h.Shutdown)
	if !started || h.CoreManager() == nil {
		t.Fatal("host did not run startup hooks")
	}
	return m, a, run, dock
}

func readyAndFocused(t *testing.T, m *nsgotest.App, index string) {
	t.Helper()
	page := m.Surface(index)
	page.PostMessage("id:desktop-page", `{"v":1,"kind":"ready","document":"approval-test"}`)
	m.WaitUntil(time.Second, func() bool {
		return slices.ContainsFunc(page.Window(), func(cmd nsgotest.WindowRequest) bool {
			return cmd.Action == nsgotest.WindowOrderFront
		})
	})
}

func TestWindowsMainWindowPlacementSurvivesTitleBarSetup(t *testing.T) {
	for _, tc := range []struct {
		name          string
		scale         float32
		width, height core.Points
		want          core.WindowFrame
	}{
		{"1080p", 1, 1920, 1032, core.WindowFrame{Move: true, X: 360, Y: 107, Width: 1200, Height: 818}},
		{"1080p at 125%", 1.25, 1536, 824, core.WindowFrame{Move: true, X: 233, Y: 47, Width: 1069, Height: 729}},
		{"1080p at 150%", 1.5, 1280, 680, core.WindowFrame{Move: true, X: 128, Y: 39, Width: 1024, Height: 601}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, PixelRatio: tc.scale,
				Displays: []core.DisplayInfo{{Main: true, Scale: tc.scale,
					Frame:        core.Bounds{Size: core.Size{Width: tc.width, Height: 1080 / core.Points(tc.scale)}},
					VisibleFrame: core.Bounds{Size: core.Size{Width: tc.width, Height: tc.height}}}}}
			m, a, run := windowModel(t, env)
			a.registerMainWindow()
			run(func() { a.h.OpenMainWindow() })
			page := m.Surface("index:0")
			// NSGo can process early frame requests while removing the native
			// title bar, then put the window back at its creation size.
			cfg := page.Config()
			m.SetWindowEnvironment(cfg.Title, func(e *core.Environment) {
				e.WindowFrame = core.WindowFrame{Move: true, Width: cfg.Width, Height: cfg.Height}
			})
			start := len(page.Window())
			readyAndFocused(t, m, "index:0")
			var applied core.WindowFrame
			for _, cmd := range page.Window()[start:] {
				switch cmd.Action {
				case nsgotest.WindowSetFrame:
					applied = cmd.Frame
				case nsgotest.WindowShow, nsgotest.WindowOrderFront:
					if applied != tc.want {
						t.Fatalf("frame on first show = %+v, want %+v", applied, tc.want)
					}
				}
			}
		})
	}
}

func TestSilentStartupDefersUntilFirstShow(t *testing.T) {
	m, a, run, dock := startupModel(t, true, true)
	if len(m.Opened) != 0 || a.h.MainWindow() != nil || a.mainFocused() || a.lookup(host.MainLabel) != nil {
		t.Fatal("silent login created a window")
	}
	if mac && (len(dock) != 1 || <-dock) {
		t.Fatal("silent login did not hide Dock")
	}
	// Hold the build before creating a WebView and request a second show.
	building, release := make(chan struct{}), make(chan struct{})
	a.h.OnMainWindowPreload(func() string {
		select {
		case <-building:
			t.Error("concurrent show attempted a second build")
			return ""
		default:
			close(building)
		}
		<-release
		return ""
	})
	run(func() {
		done := make(chan struct{})
		go func() { defer close(done); a.ShowMain() }()
		select {
		case <-building:
		case <-done:
			t.Error("show returned without starting a build")
			return
		}
		a.secondInstance(nil)
		close(release)
		<-done
	})
	if len(m.Opened) != 1 || a.builds.Load() != 1 || a.h.MainWindow() == nil {
		t.Fatal("first show must build exactly once")
	}
	if mac && (len(dock) == 0 || !<-dock) {
		t.Fatal("show did not restore Dock")
	}
	if !slices.ContainsFunc(m.Surface("index:0").Window(), func(cmd nsgotest.WindowRequest) bool {
		return cmd.Action == nsgotest.WindowSetFrame && cmd.Frame.Width == maxStartupWidth && cmd.Frame.X == 200
	}) {
		t.Fatalf("window not fitted to display: %v", m.Surface("index:0").Window())
	}
	readyAndFocused(t, m, "index:0")
	run(func() {
		if !a.mainFocused() {
			t.Error("first show left the main window hidden or unfocused")
		}
	})
}

func TestSilentStartupTrayNavigation(t *testing.T) {
	m, a, run, _ := startupModel(t, true, true)
	run(func() { a.tray.navigate(acpActivityPage) })
	if len(m.Opened) != 1 {
		t.Fatal(m.Opened)
	}
	readyAndFocused(t, m, "index:0")
	tray := Tray{a}
	if page := tray.TakeTrayNavigation(); page == nil || *page != acpActivityPage || tray.TakeTrayNavigation() != nil {
		t.Fatal("navigation was lost or repeated")
	}
}

func TestForegroundStartupOpensImmediately(t *testing.T) {
	for _, test := range []struct {
		name          string
		login, hidden bool
	}{
		{"visible login", true, false}, {"manual launch", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, a, _, dock := startupModel(t, test.login, test.hidden)
			if len(m.Opened) != 1 || a.h.MainWindow() == nil || len(dock) != 0 {
				t.Fatalf("windows %d, Dock changes %d", len(m.Opened), len(dock))
			}
			readyAndFocused(t, m, "index:0")
		})
	}
}

func configureStartup(t *testing.T, h *host.Host, hidden bool) {
	configureStartupToys(t, h, hidden, false)
}

func configureStartupToys(t *testing.T, h *host.Host, hidden, enabled bool) *prefs.Store {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, home)
	}
	dirs, err := h.Instance().Dirs()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{dirs.Config, dirs.Data} {
		if rel, err := filepath.Rel(home, dir); err != nil || !filepath.IsLocal(rel) {
			t.Fatalf("unexpected test directory %q", dir)
		}
	}
	h.SetAutostart(testLoginItem{})
	port := h.Instance().DefaultInferencePort()
	values := prefs.Default(port)
	values.CoreAutoStart = false
	values.DisplayCurrency = "USD"
	values.Autostart, values.AutostartHidden = true, hidden
	store := prefs.Load(dirs.Config, dirs.Data, port)
	if _, err := store.Replace(values); err != nil {
		t.Fatal(err)
	}
	values.DesktopToys.Switched.Pet = &enabled
	if _, err := store.ReplaceDesktopToys(values.DesktopToys); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestSilentStartupWithBackgroundServicesAndToysDisabled(t *testing.T) {
	testSilentLogin(t, false)
}

func TestSilentStartupWithNativePet(t *testing.T) {
	testSilentLogin(t, true)
}

func silentLoginFixture(t *testing.T, platform core.OS, enabled bool, shortcut string, options ...nsgotest.Option) *nativeTrayFixture {
	t.Helper()
	t.Setenv("DISPLAY", ":999")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "x11")
	router := &trayRouter{Router: bridge.NewRouter()}
	m, base, run := windowModelWithRouter(t, core.Environment{OS: platform, Idiom: core.IdiomDesktop, LaunchedAtLogin: true,
		WindowCapabilities: desktop.WindowCapabilities{Place: true, Transparent: true},
		Displays:           []core.DisplayInfo{{Main: true, Scale: 1, Frame: core.Bounds{Size: core.Size{Width: 1280, Height: 720}}}}}, router, options...)
	h := base.h
	store := configureStartupToys(t, h, true, enabled)
	if shortcut != "" {
		values := store.Values()
		values.Hotkeys.QuotaPanel = shortcut
		if _, err := store.Replace(values); err != nil {
			t.Fatal(err)
		}
	}
	old := current.Load()
	t.Cleanup(func() { current.Store(old) })
	a := New(h)
	// Never use real registry entries or the native session event loop
	// in the headless host.
	a.legacyRun = nil
	watching := make(chan struct{})
	a.watchSession = func(ctx context.Context) { close(watching); <-ctx.Done() }
	run(h.Start)
	t.Cleanup(h.Shutdown)
	// Join observers before restoring the temporary home.
	t.Cleanup(shell.Current().Finish)
	m.WaitUntil(time.Second, func() bool {
		select {
		case <-watching:
			return a.tray.available()
		default:
			return false
		}
	})
	run(func() { a.toys.Load().Apply() })
	m.Settle()
	return &nativeTrayFixture{m: m, a: a, run: run, router: router}
}

func testSilentLogin(t *testing.T, enabled bool) {
	f := silentLoginFixture(t, core.OSMacOS, enabled, "")
	m, a, router, h := f.m, f.a, f.router, f.a.h
	want := 0
	if enabled {
		want = 1
		panel := m.Surface("id:toy-root")
		cfg := panel.Config()
		if cfg.Kind != nsgotest.SurfacePanel || !cfg.Transparent || !cfg.NoActivate || !cfg.NoAnimation || len(panel.QueryMounted("id:desktop-page")) != 0 {
			t.Fatalf("unexpected native panel: %+v", cfg)
		}
	}
	if router.attached.Load() != 0 || len(m.Opened) != want || len(m.Surfaces()) != want || h.MainWindow() != nil || a.toyPrefs().On().Any() != enabled ||
		a.rates.Load() == nil || h.CoreManager() == nil {
		t.Fatalf("unexpected silent startup: %d opens, %d surfaces", len(m.Opened), len(m.Surfaces()))
	}
}
