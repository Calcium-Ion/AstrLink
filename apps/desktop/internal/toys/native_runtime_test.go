package toys

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

type toyRouter struct {
	bridge.Router
	attached atomic.Int32
}

func (r *toyRouter) Attach(ep bridge.Endpoint) { r.attached.Add(1); r.Router.Attach(ep) }

type probeSample struct {
	at   point
	down bool
}

type fakeDesktop struct {
	ticks   chan time.Time
	screens geometry
	samples chan probeSample
	closed  atomic.Int32
}

func (s *fakeDesktop) available() bool                                     { return shell.CanNativeOverlay() }
func (s *fakeDesktop) geometry(bool) (geometry, bool)                      { return s.screens, true }
func (s *fakeDesktop) openProbe(context.Context) (probe, <-chan time.Time) { return s, s.ticks }
func (s *fakeDesktop) pointer() (point, bool, bool)                        { v := <-s.samples; return v.at, true, v.down }
func (s *fakeDesktop) idleSeconds() (float64, bool)                        { return 700, true }
func (s *fakeDesktop) close()                                              { s.closed.Add(1) }

type petFixture struct {
	*nsgotest.App
	env    core.Environment
	sys    *fakeDesktop
	router *toyRouter
	r      *Runtime
	prefs  Prefs
	nav    chan scene.ActionKind
	p      *panel
	cancel func()
}

func (f *petFixture) run(fn func()) {
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	f.WaitUntil(time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

func (f *petFixture) apply() {
	f.run(func() {
		f.r.Apply()
		f.r.do(func() { f.p = f.r.live })
	})
	if f.p != nil {
		s := f.Surface("id:toy-root")
		f.WaitUntil(time.Second, func() bool {
			return slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowShow })
		})
	}
}

func testPet(t *testing.T) *petFixture {
	t.Helper()
	return testPetMode(t, false)
}

func testPetMode(t *testing.T, dev bool) *petFixture {
	t.Helper()
	b := rect{0, 0, 1280, 720}
	right := rect{1400, 0, 1280, 720}
	sys := &fakeDesktop{ticks: make(chan time.Time), samples: make(chan probeSample), screens: geometry{screens: []screen{
		{frame: b, visible: b, scale: 1}, {frame: right, visible: right, scale: 1},
	}}}
	f := &petFixture{sys: sys, router: &toyRouter{Router: bridge.NewRouter()}, prefs: Prefs{DesktopToysPreferences: prefs.DefaultDesktopToys(), Locale: prefs.LocaleEn}, nav: make(chan scene.ActionKind, 5)}
	f.env = core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, PixelRatio: 1, FontScale: 1, WindowCapabilities: desktop.WindowCapabilities{Place: true, Transparent: true},
		Displays: []core.DisplayInfo{{Main: true, Scale: 1, Frame: core.Bounds{Size: core.Size{Width: 1280, Height: 720}}}}}
	clock := core.NewManualClock(time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local))
	var app *shell.App
	f.App = nsgotest.StartApp(t, func(cx *core.Scope) { app = shell.New(cx, buildinfo.Current(), nil, f.router) }, nsgotest.Environment(f.env), nsgotest.Clock(clock), nsgotest.ManualFrames())
	app.Start(nil, nil)
	t.Cleanup(app.Finish)
	ctx, cancel := context.WithCancel(shell.Context())
	f.cancel = cancel
	f.r = newRuntime(ctx, sys, Deps{Debug: dev, Prefs: func() Prefs { return f.prefs }, ConfigDir: t.TempDir(), Now: clock.WallTime, Navigate: func(kind scene.ActionKind) { f.nav <- kind }})
	t.Cleanup(func() { cancel(); f.run(f.r.Wait) })
	return f
}

const body = "id:toy-hit-body"

func mode(s *nsgotest.Surface) core.WindowPointerEvents {
	m := s.Config().PointerEvents
	for _, c := range s.Window() {
		if c.Action == nsgotest.WindowSetPointerEvents {
			m = c.PointerEvents
		}
	}
	return m
}

func TestNativeOverlayGeneration(t *testing.T) {
	f := testPet(t)
	for _, caps := range []desktop.WindowCapabilities{{Place: true}, {Transparent: true}} {
		env := f.env
		env.WindowCapabilities = caps
		f.SetEnvironment(env)
		f.apply()
		if f.p != nil || len(f.Opened) != 0 {
			t.Fatal("ignored capability gate")
		}
	}
	f.SetEnvironment(f.env)
	f.apply()
	s := f.Surface("id:toy-root")
	c := s.Config()
	if c.Kind != nsgotest.SurfacePanel || !c.NoAnimation || !c.NoActivate || !c.Transparent || c.PointerEvents != desktop.WindowPointerNone || mode(s) != desktop.WindowPointerPainted || len(s.QueryMounted("id:desktop-page")) != 0 || f.router.attached.Load() != 0 {
		t.Fatal(c, s.Window())
	}
	old := f.p
	f.run(func() {
		if shell.ReloadAll() {
			t.Error("native surface reloaded")
		}
	})
	s.MouseDown(body, core.MouseButtonLeft)
	if mode(s) != desktop.WindowPointerAuto {
		t.Fatal("hold did not capture")
	}
	f.prefs.Switched.Pet = new(false)
	f.apply()
	if mode(s) != desktop.WindowPointerNone || f.p != nil || old.ctx.Err() == nil || len(f.Surfaces()) != 0 || f.sys.closed.Load() != 1 {
		t.Fatal("workers or panel survived toggle off")
	}
	f.prefs.Switched.Pet = nil
	f.apply()
	next := f.p
	f.Post(func() {
		next.input(scene.Input{Generation: old.generation, Memo: &scene.Memo{Pats: 88}})
	})
	f.Settle()
	if next == old || next.latest.Load().Pats != 0 || len(f.Surfaces()) != 1 {
		t.Fatal("stale generation")
	}
	s = f.Surface("id:toy-root")
	// nsgotest fixes panel transparency at creation. Drop the compositor
	// capability here. shell.TestNativeOverlayLosesTransparency also tests
	// a platform reporting an opaque window after attachment.
	f.env.WindowCapabilities.Transparent = false
	f.SetEnvironment(f.env)
	f.WaitUntil(time.Second, func() bool { return next.window.IsDestroyed() })
	if mode(s) != desktop.WindowPointerNone || len(f.Surfaces()) != 0 {
		t.Fatal("opaque surface retained input", s.Window())
	}
}

func TestWaylandUnavailable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux session detection")
	}
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if platformAvailable() {
		t.Fatal("Wayland with XWayland enabled")
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	if platformAvailable() {
		t.Fatal("Wayland session enabled")
	}
}

func TestNativePlayAndPersistence(t *testing.T) {
	f := testPet(t)
	f.apply()
	p := f.p
	s := f.Surface("id:toy-root")
	size := s.Find(body).Bounds().Size
	for _, dx := range []core.Points{-5, 5, -5, 5, -5} {
		s.HoverAt(body, core.Point{X: size.Width/2 + dx, Y: size.Height / 4})
	}
	if p.latest.Load().Pats != 1 {
		t.Fatal("pat missing", p.latest.Load())
	}
	at := core.Point{X: size.Width / 2, Y: size.Height / 2}
	s.MouseDownAt(body, at, core.MouseButtonLeft)
	if mode(s) != desktop.WindowPointerAuto || !p.frame.HoldActive {
		t.Fatal("no hold", s.Window())
	}
	s.MouseUpAt(body, at, core.MouseButtonLeft)
	if mode(s) != desktop.WindowPointerPainted || p.frame.HoldActive || !slices.ContainsFunc(p.frame.Effects, func(e scene.Effect) bool { return e.Kind == scene.EffectBang }) {
		t.Fatal("no poke", p.frame)
	}
	s.MouseDownAt(body, at, core.MouseButtonLeft)
	s.MouseUpAt(body, at, core.MouseButtonLeft)
	if p.frame.Speech.Kind != scene.SpeechGreet {
		t.Fatal("no greeting", p.frame.Speech)
	}
	s.RightClick(body)
	s.Press("id:toy-menu-quiet")
	f.prefs.Locale = prefs.LocaleJa
	f.run(f.r.PrefsChanged)
	if !p.latest.Load().Quiet || p.frame.Locale != prefs.LocaleJa || p.frame.Speech.Visible {
		t.Fatal("quiet lost after locale update")
	}
	f.Advance(2200 * time.Millisecond)
	path := filepath.Join(f.r.deps.ConfigDir, memoFile)
	f.WaitUntil(time.Second, func() bool { _, err := os.Stat(path); return err == nil })
	read := func() scene.Memo {
		m, err := LoadMemo(f.r.deps.ConfigDir, "2026-11-11")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := read(); !m.Quiet || m.Pats != 1 {
		t.Fatal(m)
	}
	f.run(func() {
		raw := `{"day":"2026-11-11","client":"codex","quiet":false,"pats":3,"replies":2}`
		for _, want := range []bool{true, false} {
			if ok, err := f.r.ImportLegacyPetMemo(raw); ok != want || err != nil {
				t.Error(ok, err)
			}
		}
	})
	if m := p.latest.Load(); !m.Imported || !m.Quiet || m.Pats != 4 || m.Replies != 2 || p.frame.Pose.KitID != prefs.PetCodex {
		t.Fatal(m, p.frame.Pose)
	}
	s.RightClick(body)
	s.Press("id:toy-menu-pat")
	f.cancel()
	f.run(f.r.Wait)
	if m := read(); m.Pats != 5 || !m.Imported {
		t.Fatal("shutdown lost pending changes", m)
	}
}

func TestNativeHeadwearAndRecipeNavigation(t *testing.T) {
	f := testPet(t)
	f.prefs.Locale = prefs.LocaleZhCN
	f.apply()
	s := f.Surface("id:toy-root")
	s.RightClick(body)
	press := func(id string) { t.Helper(); s.Press("id:toy-menu-" + id) }
	press("tea")
	press("rabbit")
	if m := f.p.frame.Menu.Companion; m.Trial != "rabbit" || m.Page != scene.MenuWardrobe || f.p.frame.Pose.GearStage != scene.Piece("rabbit").Stage {
		t.Fatal("no trial in release", m)
	}
	press("endTrial")
	if f.p.frame.Menu.Companion.Trial != "" || f.p.frame.Pose.GearStage != 0 {
		t.Fatal("cannot revert trial")
	}
	press("rabbit")
	press("follow")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.Target != scene.Jasmine || m.Trial != "" || m.Tea.Track != "rabbit" || m.Tea.FedToday != 0 {
		t.Fatal("missing recipe guidance", m)
	}
	press("special")
	press("ocean")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.Target != scene.Ocean || m.Tea.FedToday != 0 || !slices.Contains(s.Texts(), "查看配方 · 0/3") {
		t.Fatal("locked card should explain the recipe in place", m, s.Texts())
	}
	press("recipe-ocean")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuBook || m.Tea.Selected != scene.Ocean || m.Tea.FedToday != 0 {
		t.Fatal("locked recipe was served", m)
	}
	press("locate")
	press("feed-jasmine")
	if m := f.p.frame.Menu.Companion; m.Tea.FedToday != 1 || m.Tea.Book.Count(scene.Jasmine) != 1 || m.Wearing != "sprout" || !slices.Contains(s.Texts(), "新头饰 · 茉莉新芽") {
		t.Fatal("did not get the sprout", m, s.Texts())
	}
	f.Advance(4200 * time.Millisecond)
	press("whitePeach")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.FedToday != 1 || !s.Find("id:toy-menu-buy-whitePeach").Props.Disabled || !s.Find("id:toy-menu-feed-whitePeach").Props.Disabled || !slices.Contains(s.Texts(), "余额不足 · 需要 60 轮") {
		t.Fatal("an unaffordable drink must stay in tea and explain why", m, s.Texts())
	}
	press("wardrobe")
	press("star")
	press("night")
	press("close")
	if f.p.frame.Menu.Open || f.p.frame.Pose.GearStage != 1 {
		t.Fatal("trial persisted instead of star")
	}
}

func TestNativeTeaAndWardrobe(t *testing.T) {
	f := testPetMode(t, true)
	f.prefs.Pet.Reply = false
	f.prefs.Locale = prefs.LocaleZhCN
	f.prefs.Pet.Character = prefs.PetGeminiCLI
	f.apply()
	s := f.Surface("id:toy-root")
	s.RightClick(body)
	press := func(id string) {
		t.Helper()
		s.Press("id:toy-menu-" + id)
	}
	press("tea")
	if s.Exists("id:toy-menu-teaRules") {
		t.Fatal("tea rewards must not be editable")
	}
	if stock := f.p.frame.Menu.Companion.Tea; *stock.Cups != (scene.TeaStock{}) || s.Find("id:toy-menu-feed-whitePeach").Props.Disabled || !s.Find("id:toy-menu-buy-whitePeach").Props.Disabled || s.Exists("id:toy-menu-pat") {
		t.Fatal("first cup must be free", stock)
	}
	for _, source := range []string{"已喂 0 / 2 杯", "0 轮 · 0 Token", "购买", "免费投喂", "试饮券 × 1", "清爽果饮", "经典茶饮", "暖心热饮", "隐藏特调", "试戴头饰"} {
		if !slices.Contains(s.Texts(), source) {
			t.Fatalf("missing %q in %v", source, s.Texts())
		}
	}
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local).Format(time.RFC3339)
	for _, status := range []string{`"status":"pending"`, `"status":"succeeded","total_tokens":140550000,"completed_at":"` + now + `"`} {
		data := json.RawMessage(`{"now":"` + now + `","calls":[{"session_id":"tea","started_at":"` + now + `","output":{"kind":"text"},` + status + `}]}`)
		f.p.cx.Post(func() { f.p.input(scene.Input{Reading: &scene.Reading{Activity: data}}) })
		f.Settle()
	}
	if tea := f.p.frame.Menu.Companion.Tea; *tea.Cups != (scene.TeaStock{}) || tea.Balance != (scene.TeaBalance{Turns: 1, Tokens: 140_550_000}) || tea.FedToday != 0 {
		t.Fatal("usage automatically redeemed a drink", tea)
	}
	press("classic")
	press("soda")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.FedToday != 0 || m.Tea.Balance.Tokens != 140_550_000 || m.Tea.Target != scene.Soda || m.Tea.Sipping {
		t.Fatal("card tap triggered an action", m)
	}
	press("feed-soda")
	frame := f.p.frame
	if frame.Pose.Drink != scene.Soda || frame.Speech.Title == "" || frame.Menu.Companion.Favorite != scene.Soda || !slices.Contains(s.Texts(), "已喂 1 / 2 杯") || frame.Menu.Companion.Tea.Balance.Tokens != 140_550_000 {
		t.Fatal("missing favorite reaction", frame.Speech, s.Texts())
	}
	if !s.Exists("id:toy-menu-feed-soda >> text:投喂") || !slices.Contains(s.Texts(), "图鉴 +1") || !slices.Contains(s.Texts(), "亲密度 +2") || !s.Find("id:toy-menu-feed-soda").Props.Disabled {
		t.Fatal("missing first feed feedback", s.Texts())
	}
	f.Advance(2600 * time.Millisecond)
	if f.p.frame.Pose.Frame != "coffee-sip" {
		t.Fatal("no sip", f.p.frame.Pose)
	}
	f.Advance(1600 * time.Millisecond)
	if !s.Exists("id:toy-menu-feed-soda >> text:投喂") || !slices.Contains(s.Texts(), "亲密度 +2") {
		t.Fatal("missing result after sip", s.Texts())
	}
	press("warm")
	if !slices.Contains(s.Texts(), "4000 万 Token") || !slices.Contains(s.Texts(), "购买") || !slices.Contains(s.Texts(), "投喂") || s.Find("id:toy-menu-buy-cocoa").Props.Disabled || !s.Find("id:toy-menu-feed-cocoa").Props.Disabled {
		t.Fatal("a payable cup must require buying first", s.Texts())
	}
	press("cocoa")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.Balance.Tokens != 140_550_000 || m.Tea.FedToday != 1 || !slices.Contains(s.Texts(), "先购买一杯，再点「投喂」") {
		t.Fatal("clicking a drink spent funds or navigated away", m, s.Texts())
	}
	before := f.p.frame.Menu.Companion
	press("buy-cocoa")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Affinity != before.Affinity || m.Tea.Book != before.Tea.Book || m.Tea.Sipping || m.Tea.FedToday != 1 || m.Tea.Balance.Tokens != 100_550_000 || m.Tea.Stock(scene.Cocoa) != 1 || !slices.Contains(s.Texts(), "已购买热可可 × 1") || s.Find("id:toy-menu-feed-cocoa").Props.Disabled {
		t.Fatal("purchase should only charge and stock one cup", m, s.Texts())
	}
	press("feed-cocoa")
	if tea := f.p.frame.Menu.Companion.Tea; tea.Stamps != 1 || tea.FedToday != 2 || !tea.Sipping || tea.Balance.Tokens != 100_550_000 || tea.Gain.Affinity != 0 {
		t.Fatal("second drink", tea)
	}
	if !s.Exists("id:toy-menu-feed-cocoa >> text:投喂") || !s.Find("id:toy-menu-feed-cocoa").Props.Disabled {
		t.Fatal("the feed button should keep its label while disabled", s.Texts())
	}
	f.Advance(4200 * time.Millisecond)
	if !slices.Contains(s.Texts(), "已喂 2 / 2 杯") || !s.Exists("id:toy-tea-balance >> text:可用") || slices.Contains(s.Texts(), "亲密度 +2") {
		t.Fatal("cap or unearned points", s.Texts())
	}
	press("cocoa")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.FedToday != 2 || m.Tea.Stock(scene.Cocoa) != 0 || !s.Find("id:toy-menu-feed-cocoa").Props.Disabled || s.Find("id:toy-menu-buy-cocoa").Props.Disabled {
		t.Fatal("full pet should stay in tea with buying available", m)
	}
	press("buy-cocoa")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuTea || m.Tea.FedToday != 2 || m.Tea.Stock(scene.Cocoa) != 1 || m.Tea.Balance.Tokens != 60_550_000 || !s.Find("id:toy-menu-feed-cocoa").Props.Disabled {
		t.Fatal("saving tomorrow's drink failed", m)
	}
	press("book")
	if m := f.p.frame.Menu.Companion; m.Page != scene.MenuBook || m.Tea.Selected != scene.Cocoa || m.Tea.Book.Count(scene.Cocoa) != 1 || !s.Exists("id:toy-tea-stamps") {
		t.Fatal("explicit book tab did not open tasting history", m)
	}
	press("wardrobe")
	press("crown")
	if m := f.p.frame.Menu.Companion; m.Trial != "crown" || m.Wearing != "star" {
		t.Fatal("preview persisted", m)
	}
	press("endTrial")
	press("plain")
	press("close")
	if f.p.frame.Menu.Open || f.p.frame.Pose.GearStage != 0 {
		t.Fatal("menu stayed open or gear stuck")
	}
	f.prefs.Switched.Pet = new(false)
	f.apply()
	f.prefs.Switched.Pet = nil
	f.apply()
	got := f.p.latest.Load().Companionship
	if got.Days != 1 || got.Gemini.Outfit != scene.MenuPlain || !got.Gemini.FavoriteFound || got.Gemini.LastDrink != scene.Cocoa || got.Gemini.Affinity != 3 || got.Gemini.TeaStamps != 1 || got.Shelf.Cups != (scene.TeaStock{0, 1}) || got.Gemini.Book.Count(scene.Soda) != 1 || got.Gemini.Book.Count(scene.Cocoa) != 1 || got.Shelf.FedToday != 2 || got.Shelf.Balance != (scene.TeaBalance{Turns: 1, Tokens: 60_550_000}) {
		t.Fatal("progress lost", got)
	}
}

func TestFeedInvalidatesYesterdayOnSummaryFailure(t *testing.T) {
	now := time.Date(2026, 11, 11, 23, 59, 59, 0, time.Local)
	requests := 0
	r := Runtime{deps: Deps{
		Now: func() time.Time { return now },
		Activity: func(context.Context, string) (json.RawMessage, bool) {
			return json.RawMessage(`{"now":"2026-11-11T12:00:00Z","calls":[]}`), true
		},
		Today: func(context.Context) (*Today, bool) {
			requests++
			return &Today{Tokens: 500_000}, requests == 1
		},
	}}
	engine := scene.NewEngine()
	var state feedState
	for i := range 3 {
		reading := r.readFeed(t.Context(), &state)
		if reading == nil || reading.Prepared == nil {
			t.Fatal("feed did not prepare activity")
		}
		engine.Apply(scene.Input{At: now, Reading: reading})
		frame, _ := engine.Step(0, now)
		if i == 0 {
			if reading.Today == nil || reading.Today.Tokens != 500_000 || frame.Pose.GearStage != 0 {
				t.Fatal("usage must not equip a headpiece", reading.Today, frame.Pose)
			}
		} else if requests != 2 || reading.Today != nil || frame.Pose.GearStage != 0 {
			t.Fatalf("after midnight requests=%d today=%+v gear=%d", requests, reading.Today, frame.Pose.GearStage)
		}
		now = now.Add(time.Second)
	}
}

func TestNativeNavigation(t *testing.T) {
	f := testPet(t)
	f.apply()
	s := f.Surface("id:toy-root")
	expect := func(k scene.ActionKind) {
		f.WaitUntil(time.Second, func() bool { return len(f.nav) != 0 })
		if got := <-f.nav; got != k {
			t.Fatalf("got %s want %s", got, k)
		}
	}
	for id, k := range map[string]scene.ActionKind{"open": scene.ActionOpenMain, "settings": scene.ActionOpenSettings} {
		s.RightClick(body)
		s.Press("id:toy-menu-" + id)
		expect(k)
	}
	for _, status := range []string{`"status":"pending"`, `"status":"succeeded","completed_at":"2026-11-11T11:59:59Z"`} {
		data := json.RawMessage(`{"now":"2026-11-11T12:00:00Z","calls":[{"session_id":"r","started_at":"2026-11-11T11:59:50Z","client_type":"codex","output":{"kind":"text"},` + status + `}]}`)
		f.p.cx.Post(func() { f.p.input(scene.Input{Reading: &scene.Reading{Activity: data}}) })
		f.Settle()
		f.Advance(1700 * time.Millisecond)
	}
	if !f.p.frame.Speech.Clickable {
		t.Fatal(f.p.frame)
	}
	s.Press("id:toy-hit-bubble")
	expect(scene.ActionOpenRecords)
}

func TestNativeHideMenuFits(t *testing.T) {
	for _, size := range []core.Size{{Width: 1280, Height: 720}, {Width: 1024, Height: 600}, {Width: 320, Height: 600}} {
		for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleJa, prefs.LocaleEn} {
			t.Run(fmt.Sprintf("%gx%g/%s", size.Width, size.Height, locale), func(t *testing.T) {
				f := testPet(t)
				f.prefs.Locale = locale
				b := rect{0, 0, float64(size.Width), float64(size.Height)}
				f.sys.screens.screens = []screen{{frame: b, visible: b, scale: 1}}
				f.env.Displays[0].Frame.Size = size
				f.SetEnvironment(f.env)
				f.apply()
				s := f.Surface("id:toy-root")
				s.RightClick(body)
				s.Press("id:toy-menu-hide")
				r := f.p.frame.HitRects.Menu
				area := s.Find("id:toy-hide-options").Bounds()
				t.Logf("choice area %.0f of %.0f pt", area.Size.Height, r.H)
				if r.X < 0 || r.Y < platformMinTop || r.X+r.W > b.w || r.Y+r.H > b.h || float64(area.Size.Height) < .6*r.H {
					t.Fatal("clipped menu", r, area)
				}
				for _, id := range []string{"back", "hide5m", "hide15m", "hide30m", "hide1h", "hide2h", "hide4h"} {
					button := s.Find("id:toy-menu-" + id).Bounds()
					if float64(button.Origin.X) < r.X || float64(button.Origin.Y) < r.Y || float64(button.Origin.X+button.Size.Width) > r.X+r.W || float64(button.Origin.Y+button.Size.Height) > r.Y+r.H {
						t.Fatal(id, "outside menu", button, r)
					}
				}
				if texts := strings.Join(s.Texts(), " "); strings.Contains(texts, "desktopToys.") || strings.Contains(texts, "{{") {
					t.Fatal(texts)
				}
			})
		}
	}
}

func TestNativeTimedHideAndRestore(t *testing.T) {
	f := testPet(t)
	changes := make(chan scene.PetVisibility, 8)
	f.r.deps.VisibilityChanged = func(v scene.PetVisibility) { changes <- v }
	f.apply()
	p, s := f.p, f.Surface("id:toy-root")
	expect := func(want scene.PetVisibility) {
		t.Helper()
		f.WaitUntil(time.Second, func() bool { return len(changes) != 0 })
		if got := <-changes; got != want {
			t.Fatalf("visibility event: %v want %v", got, want)
		}
		var got scene.PetVisibility
		f.run(func() { got = f.r.Visibility() })
		if got != want || p.frame.Visibility != want || s.Exists("id:toy-ink") == want.Hidden() {
			t.Fatal("visibility or hit area mismatch", got, want, p.frame.Visibility)
		}
		visible := false
		for _, request := range s.Window() {
			switch request.Action {
			case nsgotest.WindowShow:
				visible = true
			case nsgotest.WindowHide:
				visible = false
			}
		}
		if visible == want.Hidden() || (mode(s) == desktop.WindowPointerNone) != want.Hidden() {
			t.Fatal("native window or pointer mode mismatch", s.Window())
		}
	}
	press := func(id string) { t.Helper(); s.Press("id:toy-menu-" + id) }
	s.RightClick(body)
	press("quiet")
	s.RightClick(body)
	press("hide")
	press("back")
	if !s.Exists("id:toy-menu-quiet") || p.frame.Visibility.Hidden() {
		t.Fatal("back should return to play without hiding")
	}
	press("hide")
	press("hide15m")
	until := f.Clock.WallTime().Add(15 * time.Minute).UnixMilli()
	expect(scene.PetVisibility{HiddenUntil: until})
	f.prefs.Locale = prefs.LocaleJa
	f.apply()
	if p != f.p || !p.latest.Load().Quiet || p.latest.Load().HiddenUntil != until {
		t.Fatal("changing preferences lost the timer or quiet state")
	}
	f.Clock.Jump(15 * time.Minute)
	f.Settle()
	expect(scene.PetVisibility{})
	s.RightClick(body)
	press("hide")
	press("hide2h")
	expect(scene.PetVisibility{HiddenUntil: f.Clock.WallTime().Add(2 * time.Hour).UnixMilli()})
	f.run(func() {
		if v := f.r.Resume(); v.Hidden() {
			t.Errorf("resume returned %v", v)
		}
	})
	expect(scene.PetVisibility{})
	if !p.latest.Load().Quiet || f.prefs.Switched.Pet != nil || f.sys.closed.Load() != 0 {
		t.Fatal("temporary hiding changed the switch, quiet setting or active workers")
	}
}

func TestNativePetStaysHiddenOnStartupAndFullscreen(t *testing.T) {
	f := testPet(t)
	now := f.Clock.WallTime()
	m := scene.Memo{Date: now.Format(time.DateOnly), Character: prefs.PetCodex, HiddenUntil: now.Add(time.Hour).UnixMilli()}
	if err := SaveMemo(f.r.deps.ConfigDir, m); err != nil {
		t.Fatal(err)
	}
	f.sys.screens.screens[0].fullscreen = true
	f.run(func() { f.r.Apply(); f.r.do(func() { f.p = f.r.live }) })
	s := f.Surface("id:toy-root")
	f.run(func() {
		if v := f.r.Resume(); v.HiddenUntil != 0 || !v.Fullscreen {
			t.Errorf("timer cancellation bypassed fullscreen: %v", v)
		}
	})
	if slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowShow }) || mode(s) != desktop.WindowPointerNone {
		t.Fatal("pet flashed over a full-screen app on startup")
	}
	g := geometry{screens: slices.Clone(f.sys.screens.screens)}
	g.screens[0].fullscreen, g.screens[1].fullscreen = false, true
	refresh := func() {
		f.run(func() {
			f.p.post(func() { f.p.sample(scene.Input{Generation: f.p.generation}, g, nil, true) })
		})
	}
	refresh()
	f.WaitUntil(time.Second, func() bool {
		return slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowShow })
	})
	if f.p.frame.Visibility.Hidden() || mode(s) != desktop.WindowPointerPainted {
		t.Fatal("full-screen app on another display kept pet hidden")
	}
	g.screens[0].fullscreen = true
	refresh()
	f.WaitUntil(time.Second, func() bool {
		return slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowHide })
	})
	f.prefs.Pet.HideOnFullscreen = false
	f.apply()
	if f.p.frame.Visibility.Hidden() || mode(s) != desktop.WindowPointerPainted {
		t.Fatal("fullscreen toggle didn't restore pet")
	}
}

func TestNativeDragAndCancel(t *testing.T) {
	f := testPet(t)
	f.apply()
	s := f.Surface("id:toy-root")
	s.MouseDown(body, core.MouseButtonLeft)
	s.HoverAt(body, core.Point{X: 20, Y: 50})
	s.HoverAt(body, core.Point{X: 45, Y: 50})
	if !f.p.frame.CarryActive {
		t.Fatal("no drag")
	}
	s.MouseUp(body, core.MouseButtonLeft)
	if !f.p.frame.Pose.Flying || mode(s) != desktop.WindowPointerPainted {
		t.Fatal("no fling", f.p.frame)
	}
	f.Advance(2 * time.Second)
	s.MouseDown(body, core.MouseButtonLeft)
	s.HoverAt(body, core.Point{X: 15, Y: 50})
	s.BlurWindow()
	if f.p.frame.HoldActive || f.p.frame.Pose.Flying || mode(s) != desktop.WindowPointerPainted {
		t.Fatal("cancel launched or retained grab")
	}
}

func TestNativeGlobalDragTracksEveryMove(t *testing.T) {
	f := testPet(t)
	f.apply()
	p := f.p
	s := f.Surface("id:toy-root")
	b := s.Find(body).Bounds()
	y := float64(b.Origin.Y + b.Size.Height/2)
	sample := func(at time.Time, x float64, down bool) {
		t.Helper()
		f.Post(func() {
			ptr := scene.Pointer{Source: scene.PointerGlobal, Global: scene.Point{X: x, Y: y}, Down: down}
			p.sample(scene.Input{Generation: p.generation, At: at, Pointer: &ptr}, f.sys.screens, nil, false)
		})
		f.Settle()
	}
	for _, x := range []float64{1080, 800, 700, 1450} {
		sample(f.r.deps.Now(), x, true)
		if p.frame.HoldActive || p.frame.CarryActive || p.frame.Geometry.Bounds.X != 0 || s.Exists("id:toy-capture") {
			t.Fatalf("passive sample at %v started a grab", x)
		}
	}
	sample(f.r.deps.Now(), 1080, false)
	s.MouseDownAt(body, core.Point{X: 1080 - b.Origin.X, Y: b.Size.Height / 2}, core.MouseButtonLeft)
	if !p.frame.HoldActive || !s.Exists("id:toy-capture") {
		t.Fatal("local press did not install capture")
	}
	for _, x := range []float64{800, 700, 1450, 1600} {
		prev := f.r.deps.Now()
		f.Advance(10 * time.Millisecond)
		now := f.r.deps.Now()
		sample(now, x, true)
		screenX := p.frame.Geometry.Bounds.X
		got := screenX + p.frame.Pose.Anchor.X
		// At the left edge the whole body and its six-point margin must fit.
		want := max(x, screenX+p.frame.Pose.Body.W/2+6)
		if !p.frame.CarryActive || (x >= 1400) != (screenX == 1400) || got < want-6 || got > want+6 {
			t.Fatalf("cursor %v pet %v screen %v held %v", x, got, screenX, p.frame.CarryActive)
		}
		sample(prev, 1080, true)
		sample(now, x, true)
		if p.lastLocal != now || p.frame.Geometry.Bounds.X+p.frame.Pose.Anchor.X != got {
			t.Fatal("stale sample rewound drag")
		}
	}
	sample(f.r.deps.Now(), 1600, false)
	if p.frame.HoldActive || s.Exists("id:toy-capture") || mode(s) != desktop.WindowPointerPainted {
		t.Fatal("physical release left capture active")
	}
}

func TestNativeCarryAndPhysicalRelease(t *testing.T) {
	f := testPet(t)
	f.apply()
	s := f.Surface("id:toy-root")
	s.MouseDown(body, core.MouseButtonLeft)
	s.HoverAt(body, core.Point{X: 20, Y: 50})
	send := func(n int, at point, down bool) {
		f.run(func() {
			for range n {
				select {
				case f.sys.ticks <- time.Time{}:
					f.sys.samples <- probeSample{at, down}
				case <-f.p.ctx.Done():
					return
				}
			}
		})
	}
	send(1, point{1350, 420}, true)
	f.WaitUntil(time.Second, func() bool { return f.p.frame.Pose.Held })
	send(1, point{1600, 420}, true)
	f.WaitUntil(time.Second, func() bool { return homePoint(f.r.loadHomes()) != nil })
	if f.p.frame.Geometry.Bounds.X != 1400 || !f.p.frame.CarryActive || !slices.ContainsFunc(s.Window(), func(c nsgotest.WindowRequest) bool { return c.Action == nsgotest.WindowSetFrame && c.Frame.X == 1400 }) {
		t.Fatal(f.p.frame, s.Window())
	}
	if got := f.p.frame.Pose.Anchor.X; got < 180 || got > 240 {
		t.Fatalf("carry shifted cursor offset: %v", got)
	}
	f.sys.screens.screens = f.sys.screens.screens[:1]
	send(28, point{1600, 420}, true)
	send(1, point{1600, 420}, false)
	f.WaitUntil(time.Second, func() bool { return !f.p.frame.HoldActive })
	if mode(s) != desktop.WindowPointerPainted || f.p.frame.Geometry.Bounds.X != 1400 {
		t.Fatal("repositioned during hold or missed release")
	}
	f.Advance(3 * time.Second)
	send(29, point{100, 400}, false)
	f.WaitUntil(time.Second, func() bool { return f.p.frame.Geometry.Bounds.X == 0 })
	f.sys.screens.screens = f.sys.screens.screens[:2]
	send(30, point{100, 400}, false)
	f.WaitUntil(time.Second, func() bool { return f.p.frame.Geometry.Bounds.X == 1400 })
	if !f.p.frame.Pose.Sleeping || f.p.frame.NextDelay != time.Second/6 {
		t.Fatal("idle reading did not put pet to sleep", f.p.frame)
	}
}

func TestFirstDragDirectlyOntoSecondMonitorAndStaleWatermark(t *testing.T) {
	f := testPet(t)
	f.apply()
	p := f.p
	s := f.Surface("id:toy-root")
	s.MouseDown(body, core.MouseButtonLeft)
	base := f.r.deps.Now()
	sample := func(at time.Time, x float64, down bool, edge scene.ButtonEdge) (*screen, bool) {
		var moved *screen
		var carried bool
		f.run(func() {
			p.post(func() {
				moved, carried = p.sample(scene.Input{
					Generation: p.generation,
					At:         at,
					Pointer:    &scene.Pointer{Global: scene.Point{X: x, Y: 420}, Down: down, Edge: edge},
				}, f.sys.screens, nil, false)
			})
		})
		return moved, carried
	}
	// Very first drag sample jumps directly onto monitor 2 (X=1500 >= 1400).
	moved, carried := sample(base.Add(10*time.Millisecond), 1500, true, scene.EdgeNone)
	if moved == nil || !carried || p.frame.Geometry.Bounds.X != 1400 || !p.frame.CarryActive {
		t.Fatalf("first drag directly onto monitor 2 failed: moved=%v carried=%v bounds=%+v carryActive=%v",
			moved, carried, p.frame.Geometry.Bounds, p.frame.CarryActive)
	}
	// Stationary sample at +30ms advances watermark so stale move at +20ms cannot rewind drag.
	sample(base.Add(30*time.Millisecond), 1500, true, scene.EdgeNone)
	beforeX := p.frame.Pose.Anchor.X
	sample(base.Add(20*time.Millisecond), 1420, true, scene.EdgeNone)
	if p.frame.Pose.Anchor.X != beforeX {
		t.Fatalf("stale move rewound drag after stationary probe: before=%v after=%v", beforeX, p.frame.Pose.Anchor.X)
	}
	// Global physical release at +40ms releases hold and advances watermark.
	sample(base.Add(40*time.Millisecond), 1500, false, scene.EdgeUp)
	if p.frame.HoldActive || p.frame.Geometry.Bounds.X != 1400 {
		t.Fatalf("release did not land on monitor 2: hold=%v bounds=%+v", p.frame.HoldActive, p.frame.Geometry.Bounds)
	}
	// A stale local press at +25ms after global release at +40ms must NOT reactivate capture.
	f.run(func() {
		p.post(func() {
			p.input(scene.Input{
				Generation: p.generation,
				At:         base.Add(25 * time.Millisecond),
				Gesture:    &scene.Gesture{Kind: scene.GestureDown, Position: p.frame.Pose.Anchor},
			})
		})
	})
	if p.frame.HoldActive || mode(s) != desktop.WindowPointerPainted {
		t.Fatalf("stale local press reactivated capture after global release: hold=%v mode=%v", p.frame.HoldActive, mode(s))
	}
}

func TestPlatformCloseBlocksQueuedReleasePointerRestore(t *testing.T) {
	f := testPet(t)
	f.apply()
	p := f.p
	s := f.Surface("id:toy-root")
	s.MouseDown(body, core.MouseButtonLeft)
	if mode(s) != desktop.WindowPointerAuto {
		t.Fatalf("expected WindowPointerAuto during hold, got %v", mode(s))
	}
	// Trigger platform close and immediately queue a release on the graph before
	// the deferred destruction completes.
	// Trigger platform close and immediately queue a release on the graph before
	// the deferred destruction completes.
	s.Close()
	_ = p.post(func() {
		p.input(scene.Input{
			Generation: p.generation,
			At:         f.r.deps.Now().Add(time.Millisecond),
			Gesture:    &scene.Gesture{Kind: scene.GestureUp, Position: p.frame.Pose.Anchor},
		})
	})
	f.WaitUntil(time.Second, func() bool { return p.window.IsDestroyed() })
	if got := mode(s); got != desktop.WindowPointerNone {
		t.Fatalf("expected final pointer mode WindowPointerNone after close, got %v (reqs=%+v)", got, s.Window())
	}
}

func TestConcurrentLegacyImportsDuringPlatformCloseAcknowledgeOnce(t *testing.T) {
	const raw = `{"day":"2026-11-8","client":"codex","quiet":true,"replies":3,"pats":1}`
	for range 20 {
		f := testPet(t)
		f.apply()
		s := f.Surface("id:toy-root")
		var wg sync.WaitGroup
		var acks atomic.Int32
		start := make(chan struct{})
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if ok, err := f.r.ImportLegacyPetMemo(raw); err == nil && ok {
					acks.Add(1)
				}
			}()
		}
		close(start)
		s.Close()
		wg.Wait()
		f.WaitUntil(time.Second, func() bool { return f.p.window.IsDestroyed() })
		if got := acks.Load(); got != 1 {
			t.Fatalf("expected exactly 1 migration acknowledgement during platform close, got %d", got)
		}
	}
}

func TestClickThroughCanBeRestoredWithoutReopeningPanel(t *testing.T) {
	f := testPet(t)
	f.prefs.Pet.ClickThrough = true
	f.apply()
	s := f.Surface("id:toy-root")
	p := f.p
	check := func(want core.WindowPointerEvents) {
		t.Helper()
		if f.p != p || mode(s) != want || (len(s.QueryMounted("id:toy-ink")) == 0) != (want == desktop.WindowPointerNone) {
			t.Fatalf("panel changed or incorrect input area for pointer mode %v, got %v", want, mode(s))
		}
	}
	check(desktop.WindowPointerNone)
	f.prefs.Pet.ClickThrough = false
	f.apply()
	check(desktop.WindowPointerPainted)
	s.RightClick(body)
	if !p.frame.Menu.Open {
		t.Fatal("menu did not open")
	}
	f.prefs.Pet.ClickThrough = true
	f.apply()
	check(desktop.WindowPointerNone)
	if p.frame.Menu.Open {
		t.Fatal("menu left open")
	}
	f.prefs.Pet.ClickThrough = false
	f.apply()
	s.MouseDown(body, core.MouseButtonLeft)
	check(desktop.WindowPointerAuto)
	f.prefs.Pet.ClickThrough = true
	f.apply()
	check(desktop.WindowPointerNone)
	if p.frame.HoldActive || s.Exists("id:toy-capture") {
		t.Fatal("capture survived click-through")
	}
	f.prefs.Pet.ClickThrough = false
	f.apply()
	check(desktop.WindowPointerPainted)
}
