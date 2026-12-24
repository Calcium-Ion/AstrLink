package toys

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

type dragSystem struct{ system }

func (dragSystem) origin(window) (rect, float64, bool) {
	return rect{0, 0, 1024, 720}, 1, true
}

type toyRouter struct {
	bridge.Router
	caller bridge.Caller
}

func (r *toyRouter) Attach(ep bridge.Endpoint) {
	r.caller = ep.Caller()
	r.Router.Attach(ep)
}

func TestRendererDetachImmediatelyRestoresClickThrough(t *testing.T) {
	router := &toyRouter{Router: bridge.NewRouter()}
	var app *shell.App
	m := nsgotest.StartApp(t, func(cx *core.Scope) {
		app = shell.New(cx, buildinfo.Current(), nil, router)
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop}))
	app.Start(nil, nil)
	t.Cleanup(app.Finish)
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
	r := newRuntime(t.Context(), dragSystem{}, Deps{})
	var s *shell.Surface
	run(func() {
		opts := petWindowOptions(shell.Rectangle{Width: 1024, Height: 720}, "")
		opts.OnDetach = r.detach
		s = shell.NewWindow(PetLabel, opts)
		r.windows[PetLabel] = desktopWindow{s, PetLabel}
	})
	page := m.Surface("index:0")
	assertPointer := func(want core.WindowPointerEvents) {
		t.Helper()
		cmds := page.Window()
		if len(cmds) == 0 || cmds[len(cmds)-1].Action != nsgotest.WindowSetPointerEvents || cmds[len(cmds)-1].PointerEvents != want {
			t.Fatalf("want pointer mode %v, commands %+v", want, cmds)
		}
	}
	hit := func(caller bridge.Caller) {
		ctx := bridge.ContextWithCaller(t.Context(), caller)
		shell.WithCaller(ctx, func(live bridge.Caller) {
			r.Hit(live, []HitRect{{W: 25, H: 25, Click: true}}, true, nil)
		})
	}
	var old bridge.Caller
	for _, reason := range []string{"crash", "reload"} {
		page.PostMessage("id:desktop-page", `{"v":1,"kind":"ready","document":"toy"}`)
		live := router.caller
		if old.Epoch != 0 {
			run(func() { hit(old); s.SetIgnoreMouseEvents(old, false) })
			if r.hits[PetLabel] != nil {
				t.Fatal("old epoch reactivated the replacement renderer")
			}
			assertPointer(core.WindowPointerNone)
		}
		run(func() {
			stale := live
			stale.WindowID++
			hit(stale)
		})
		if r.hits[PetLabel] != nil {
			t.Fatal("accepted hit from a different window generation")
		}
		run(func() { hit(live); r.trackPointer(point{900, 400}, true) })
		assertPointer(core.WindowPointerAuto)
		if reason == "crash" {
			page.EndWebProcess("id:desktop-page")
		} else {
			run(func() { shell.ReloadAll() })
		}
		// No poll tick and no reportHits([]) from the dead page.
		assertPointer(core.WindowPointerNone)
		run(func() { hit(live); s.SetIgnoreMouseEvents(live, false); r.trackPointer(point{900, 400}, true) })
		if r.hits[PetLabel] != nil {
			t.Fatalf("%s left drag state behind", reason)
		}
		assertPointer(core.WindowPointerNone)
		old = live
	}
}

func TestThePetWindowNeverActivatesAstrLink(t *testing.T) {
	b := shell.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 719}
	o := petWindowOptions(b, "window.x = 1;")
	if !o.Transparent || !o.Panel || !o.NoActivate || !o.AlwaysOnTop || !o.Positioned || o.X != b.X || o.Y != b.Y || o.Width != b.Width || o.Height != b.Height || o.Preload != "window.x = 1;" {
		t.Fatal(o)
	}
}

func TestTransformsMixedScaleAndNegativeOrigins(t *testing.T) {
	displays := []shell.Display{{Bounds: shell.Rectangle{Width: 1280, Height: 720}, ScaleFactor: 1.5}, {Bounds: shell.Rectangle{X: -1600, Y: -80, Width: 1200, Height: 800}, ScaleFactor: 2}}
	b := rect{-1550, -50, 200, 100}
	for goos, want := range map[string]rect{"windows": {-2300, -60, 400, 200}, "darwin": b, "linux": {-3100, -100, 400, 200}} {
		d := transforms(displays, goos)[1]
		if got := d.pixels(b); got != want || d.points(got) != b {
			t.Errorf("%s: %v, inverse %v", goos, got, d.points(got))
		}
	}
}
