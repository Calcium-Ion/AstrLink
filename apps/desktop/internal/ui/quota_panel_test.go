package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ns "github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
	"github.com/QuantumNous/astrlink/desktop/internal/widget"
)

func (f *nativeTrayFixture) quotaSession() *quotaPanelSession {
	c := f.a.tray
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quotaPanel
}

func (f *nativeTrayFixture) waitQuota(t *testing.T) *nsgotest.Surface {
	t.Helper()
	f.m.WaitUntil(time.Second, func() bool { return f.a.tray.quotaPanelOpen() })
	s := f.quotaSession()
	f.run(func() {
		if !s.window.IsNative() || !s.window.IsVisible() || s.window.Label != QuotaPanelLabel {
			t.Error("missing native quota panel")
		}
	})
	surfaces := f.m.Surfaces()
	panel := surfaces[len(surfaces)-1]
	if !panel.Exists("id:quota.root") || len(panel.QueryMounted("id:desktop-page")) != 0 || f.router.attached.Load() != 0 {
		t.Fatal("expected native quota content without a bridge")
	}
	return panel
}

func TestQuotaPanelLifecycle(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseStopped})
	c := f.a.tray
	c.widgetPlans, c.widgetReadAt = c.digest.Subscriptions, c.now()
	c.digest = nil
	popover := f.click(t)
	if popover.Find("id:tray.quotas").Props.Label != prefs.T(prefs.LocaleEn, "tray.toggleQuotas") {
		t.Fatal("missing tray action")
	}
	popover.Press("id:tray.quotas")
	f.hidden(t)
	panel := f.waitQuota(t)
	panel.Find("id:tray.plan.ag.w0")
	if !panel.Find("id:quota.refresh").Props.Disabled {
		t.Fatal("stopped Core offered Refresh")
	}
	panel.BlurWindow()
	old := f.quotaSession()
	f.run(func() {
		if !old.window.IsVisible() {
			t.Error("blur dismissed panel")
		}
	})
	var late []func()
	actions := c.quotaActions(old, func(fn func()) { late = append(late, fn) })
	actions.Close()
	actions.OpenMain()
	actions.Refresh()
	panel.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool { return !c.quotaPanelOpen() && old.window.IsDestroyed() })
	for _, how := range []string{"button", "hide", "system", "toggle"} {
		f.run(c.toggleQuotaPanel)
		panel = f.waitQuota(t)
		current := f.quotaSession()
		f.run(func() {
			for _, fn := range late {
				fn()
			}
			c.closeQuotaPanel(old)
			old.update(&traypanel.QuotaModel{Locale: prefs.LocaleJa})
		})
		if f.quotaSession() != current || !panel.Exists("id:tray.plan.ag.w0") || panel.Find("id:quota.title").Text != "Quotas" || f.router.attached.Load() != 0 {
			t.Fatalf("%s: stale callback affected new session", how)
		}
		switch how {
		case "button":
			panel.Press("id:quota.close")
		case "hide":
			f.run(current.window.Hide)
		case "system":
			panel.Close()
		case "toggle":
			f.run(c.toggleQuotaPanel)
		}
		f.m.WaitUntil(time.Second, func() bool { return !c.quotaPanelOpen() && current.window.IsDestroyed() })
		if len(f.m.Surfaces()) != 1 || f.m.Quits != 0 {
			t.Fatalf("%s left a surface or quit", how)
		}
	}
}

func TestQuotaPanelConsumers(t *testing.T) {
	for _, placed := range []bool{false, true} {
		name := "nil feed"
		if placed {
			name = "placed widget"
		}
		t.Run(name, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady})
			c := f.a.tray
			if placed {
				c.widget = widget.NewFeed(t.TempDir(), &placedWidget{count: 1})
			} else if c.widgetFeed() != nil {
				t.Fatal("test requires an unsigned development feed")
			}
			values := prefs.Preferences{Locale: prefs.LocaleEn, Theme: prefs.ThemeLight, QuotaDisplayMode: prefs.QuotaRemaining}
			var pref atomic.Pointer[prefs.Preferences]
			pref.Store(&values)
			c.preferences = func() prefs.Preferences { return *pref.Load() }
			fake := newFakeCore()
			c.usageAPI.Caller = fake
			c.digest = nil
			f.run(c.toggleQuotaPanel)
			panel := f.waitQuota(t)
			const meter = "id:tray.plan.svc_codex.w0"
			waitReads := func(n, forced int) {
				t.Helper()
				f.m.WaitUntil(time.Second, func() bool {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					c.mu.Lock()
					defer c.mu.Unlock()
					return fake.lookups == n && len(fake.fresh) == forced && !c.refreshing
				})
			}
			waitReads(2, 0)
			f.m.WaitUntil(time.Second, func() bool { return panel.Exists(meter) && !panel.Find("id:quota.refresh").Props.Disabled })
			if panel.Find(meter).Props.Value.Now != 38 || c.projection().model().ShowPlans {
				t.Fatal("wrong display or disabled tray card became visible")
			}
			if p, ok := c.tickPlan(true, prefs.MenubarNone); !ok || p != ifOlderThan(planRefreshVisible) {
				t.Fatal("popover cadence changed")
			}
			f.clock.Advance(planRefreshBackground - time.Second)
			if p, ok := c.tickPlan(false, prefs.MenubarNone); !ok || p.kind != planReuse {
				t.Fatal("premature plan refresh")
			}
			f.clock.Advance(time.Second)
			if p, ok := c.tickPlan(false, prefs.MenubarNone); !ok || p != ifOlderThan(planRefreshBackground) {
				t.Fatal("missing panel demand")
			}
			next := values
			next.Locale, next.Theme, next.QuotaDisplayMode = prefs.LocaleJa, prefs.ThemeDark, prefs.QuotaUsed
			pref.Store(&next)
			f.run(c.preferencesChanged)
			f.m.WaitUntil(time.Second, func() bool {
				c.mu.Lock()
				done := c.digestAt.Equal(c.now()) && !c.refreshing
				c.mu.Unlock()
				return done && !panel.Find("id:quota.refresh").Props.Disabled && panel.Find("id:quota.title").Text == prefs.T(prefs.LocaleJa, "tray.quotaTitle")
			})
			if panel.Find(meter).Props.Value.Now != 62 || panel.Find("id:quota.root").Style.Background != nativeui.Theme(true).Popover {
				t.Fatal("theme or display mode did not update")
			}
			panel.Press("id:quota.refresh")
			waitReads(4, 2)
			f.clock.Advance(planRefreshBackground)
			f.run(c.toggleQuotaPanel)
			p, ok := c.tickPlan(false, prefs.MenubarNone)
			if !ok || placed && p != ifOlderThan(planRefreshBackground) || !placed && p.kind != planReuse {
				t.Fatalf("wrong demand after close: %+v", p)
			}
			f.run(func() { c.refreshUsage(t.Context(), p) })
			if placed {
				waitReads(6, 2)
			} else {
				waitReads(4, 2)
			}
		})
	}
}

func TestQuotaPanelJoinsInFlightCollection(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	c.preferences = func() prefs.Preferences {
		return prefs.Preferences{Locale: prefs.LocaleEn, Tray: prefs.TrayPreferences{Usage: prefs.TrayUsagePreferences{Today: true}}}
	}
	started, release := make(chan struct{}), make(chan struct{})
	fake := newFakeCore()
	var first atomic.Bool
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		if !first.Swap(true) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		}
		return fake.Call(ctx, r)
	}}
	c.requestRefresh(true, ifOlderThan(planRefreshVisible))
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	f.run(c.toggleQuotaPanel)
	panel := f.waitQuota(t)
	panel.Find("id:quota.unread")
	close(release)
	f.m.WaitUntil(time.Second, func() bool {
		return panel.Exists("id:tray.plan.svc_codex.w0") && !panel.Find("id:quota.refresh").Props.Disabled
	})
}

func TestQuotaPanelLevel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		os     ns.OS
		server string
		level  bool
	}{
		{"Wayland", ns.OSLinux, "wayland", false},
		{"X11", ns.OSLinux, "x11", true},
		{"Windows", ns.OSWindows, "", true},
		{"macOS", ns.OSMacOS, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := ns.Environment{OS: tc.os, Idiom: ns.IdiomDesktop, FontScale: 1, DisplayServer: tc.server}
			e.WindowCapabilities.Level = tc.level
			m, a, run := windowModelWithRouter(t, e, bridge.NewRouter())
			a.tray.view = func() core.View { return core.View{Phase: core.PhaseStopped} }
			a.tray.preferences = func() prefs.Preferences { return prefs.Preferences{Locale: prefs.LocaleEn} }
			run(a.tray.toggleQuotaPanel)
			s := m.Surface("index:0")
			if !s.Exists("id:quota.root") || slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool {
				return r.Action == nsgotest.WindowSetLevel && r.Level == desktop.WindowLevelFloating
			}) != tc.level {
				t.Fatal("floating level did not respect capability")
			}
			s.Press("id:quota.open")
			m.WaitUntil(time.Second, func() bool { return len(m.Surfaces()) == 2 })
			if !a.tray.quotaPanelOpen() {
				t.Fatal("opening main closed quotas")
			}
		})
	}
}

func TestQuotaCloseDuringLocalRead(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	c.preferences = func() prefs.Preferences {
		return prefs.Preferences{Locale: prefs.LocaleEn, Tray: prefs.TrayPreferences{Usage: prefs.TrayUsagePreferences{Today: true}}}
	}
	previousAt := c.now().Add(-planRefreshBackground)
	c.subscriptionsAt = previousAt
	fake := newFakeCore()
	started, release := make(chan struct{}), make(chan struct{})
	var serviceCalls atomic.Int32
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch {
		case strings.HasPrefix(r.Path, "/control/v1/usage-summary"):
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		case strings.HasPrefix(r.Path, "/control/v1/services"):
			serviceCalls.Add(1)
		}
		return fake.Call(ctx, r)
	}}
	f.run(c.toggleQuotaPanel)
	f.waitQuota(t)
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	f.run(c.toggleQuotaPanel)
	close(release)
	f.m.WaitUntil(time.Second, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.refreshing
	})
	if serviceCalls.Load() != 0 || !c.subscriptionsAttemptAt.IsZero() || !c.subscriptionsAt.Equal(previousAt) ||
		len(c.digest.Subscriptions) != 1 || c.digest.Subscriptions[0].ID != "ag" || c.digest.Today.TotalTokens != 600 {
		t.Fatalf("lost cache or started a lookup after close: %+v, calls %d", c.digest, serviceCalls.Load())
	}
}

func TestQuotaRejectsRestartBeforeWatcher(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	var generation atomic.Uint64
	generation.Store(1)
	c.view = func() core.View { return core.View{Phase: core.PhaseReady, Generation: generation.Load()} }
	c.preferences = func() prefs.Preferences {
		return prefs.Preferences{Locale: prefs.LocaleEn, Tray: prefs.TrayPreferences{MenubarText: prefs.MenubarSubscription}}
	}
	previous, at := c.digest, c.now().Add(-time.Hour)
	c.widgetPlans, c.widgetReadAt, c.digestAt, c.subscriptionsAt = previous.Subscriptions, at, at, at
	fake := newFakeCore()
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		response, err := fake.Call(ctx, r)
		generation.Store(2)
		return response, err
	}}
	c.refreshUsage(t.Context(), planRefresh{kind: planForce})
	if fake.lookups != 2 || c.digest != previous || c.digestAt != at || c.subscriptionsAt != at ||
		c.widgetReadAt != at || c.widgetPlans[0].ID != "ag" || c.refreshing {
		t.Fatalf("obsolete read committed after restart: %+v at %v", c.digest, c.widgetReadAt)
	}
	// The generation can also flip between the outer check and taking mu.
	if stored, plansStored := c.storeDigest(c.sourceGeneration, c.coreGeneration, 1, &UsageDigest{}, at, c.now()); stored || plansStored || c.digest != previous || c.widgetReadAt != at {
		t.Fatal("commit did not recheck generation")
	}
}

func TestQuotaHiddenBeforeWorkerCleanup(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseStopped})
	c := f.a.tray
	f.run(c.toggleQuotaPanel)
	f.waitQuota(t)
	s := f.quotaSession()
	started, release := make(chan struct{}), make(chan struct{})
	shell.Enqueue(func() { close(started); <-release })
	defer close(release)
	<-started
	if p, ok := c.tickPlan(false, prefs.MenubarNone); !ok || p.kind != planIfOlder {
		t.Fatal("missing initial demand")
	}
	f.run(s.window.Hide)
	f.m.Settle()
	if f.quotaSession() != s || s.window.IsDestroyed() || c.quotaPanelOpen() {
		t.Fatal("demand must end on the graph before worker cleanup")
	}
	if p, ok := c.tickPlan(false, prefs.MenubarNone); !ok || p.kind != planReuse {
		t.Fatal("hidden session still scheduled a lookup")
	}
}

func TestQuotaFittedGrowthClampsToWorkArea(t *testing.T) {
	for _, tc := range []struct {
		name  string
		os    ns.OS
		place bool
	}{
		{"Windows", ns.OSWindows, true},
		{"macOS", ns.OSMacOS, true},
		{"Wayland", ns.OSLinux, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := ns.Bounds{Origin: ns.Point{X: -1280, Y: 30}, Size: ns.Size{Width: 1280, Height: 720}}
			main := ns.Bounds{Size: ns.Size{Width: 1920, Height: 1080}}
			e := ns.Environment{OS: tc.os, Idiom: ns.IdiomDesktop, FontScale: 1, DisplayID: "left",
				Displays: []ns.DisplayInfo{
					{ID: "primary", Main: true, Frame: main, VisibleFrame: main},
					{ID: "left", Frame: work, VisibleFrame: work},
				},
			}
			e.WindowCapabilities.Place = tc.place
			if !tc.place {
				e.DisplayServer = "wayland"
			}
			m, a, run := windowModelWithRouter(t, e, bridge.NewRouter())
			c := a.tray
			c.view = func() core.View { return core.View{Phase: core.PhaseStopped} }
			c.preferences = func() prefs.Preferences { return prefs.Preferences{Locale: prefs.LocaleEn} }
			run(c.toggleQuotaPanel)
			s := m.Surface("index:0")
			small := s.Find("id:quota.root").Bounds().Size
			if small.Height != 125 {
				t.Fatalf("unread size %+v", small)
			}
			e.WindowFrame = ns.WindowFrame{X: -400, Y: 500, Width: small.Width, Height: small.Height, Move: true}
			m.SetEnvironment(e)
			if slices.ContainsFunc(s.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowSetFrame }) {
				t.Fatal("moved an already fitting window")
			}
			q := c.quotaModel()
			q.ReadAt = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
			for i := range 30 {
				q.Plans = append(q.Plans, traypanel.PlanService{ID: strconv.Itoa(i), Name: "Demo",
					Windows: []traypanel.PlanWindow{{ID: "w0", Label: "Weekly"}}})
			}
			c.quotaPanel.update(q)
			m.Settle()
			if size := s.Find("id:quota.root").Bounds().Size; size.Height != 704 {
				t.Fatalf("loaded size %+v", size)
			}
			moves := 0
			for _, r := range s.Window() {
				if r.Action == nsgotest.WindowSetFrame {
					moves++
					if r.Frame != (ns.WindowFrame{Move: true, X: -400, Y: 46}) {
						t.Fatalf("expected move only on matching monitor, got %+v", r.Frame)
					}
				}
			}
			if tc.place && moves != 1 || !tc.place && moves != 0 {
				t.Fatalf("unexpected move count %d", moves)
			}
			// A larger font widens the panel past the right work-area edge.
			e.WindowFrame.Y, e.WindowFrame.Height = 46, 704
			e.FontScale = 1.25
			before := len(s.Window())
			m.SetEnvironment(e)
			var got []ns.WindowFrame
			for _, r := range s.Window()[before:] {
				if r.Action == nsgotest.WindowSetFrame {
					got = append(got, r.Frame)
				}
			}
			var want []ns.WindowFrame
			if tc.place {
				want = []ns.WindowFrame{{Move: true, X: -425, Y: 46}}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("width clamp got %+v, want %+v", got, want)
			}
		})
	}
}

func TestQuotaWidgetConcurrentRefreshChrome(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	c := &trayController{a: &App{}, widget: widget.NewFeed(dir, nil), widgetReadAt: at,
		widgetPlans: []SubscriptionDigest{{ID: "old"}}, view: func() core.View { return core.View{Phase: core.PhaseReady} }}
	captured, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	c.preferences = func() prefs.Preferences {
		c.mu.Lock()
		seq := c.widgetPublishSeq
		c.mu.Unlock()
		// Stall the first publisher after it has captured the plans.
		if seq == 1 && !first.Swap(true) {
			close(captured)
			<-release
			return prefs.Preferences{Locale: prefs.LocaleEn, QuotaDisplayMode: prefs.QuotaRemaining}
		}
		return prefs.Preferences{Locale: prefs.LocaleJa, QuotaDisplayMode: prefs.QuotaUsed}
	}
	go func() { defer close(done); c.refreshChrome() }()
	select {
	case <-captured:
	case <-done:
		t.Fatal("first publisher never captured its snapshot")
	}
	c.mu.Lock()
	c.widgetReadAt, c.widgetPlans = at.Add(time.Minute), []SubscriptionDigest{{ID: "new"}}
	c.mu.Unlock()
	c.refreshChrome()
	close(release)
	<-done
	data, err := os.ReadFile(filepath.Join(dir, "quota-widget.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Generated time.Time              `json:"generated_at"`
		Mode      prefs.QuotaDisplayMode `json:"quota_display"`
		Locale    prefs.Locale
		Plans     []widget.Plan
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Generated.Equal(at.Add(time.Minute)) || got.Mode != prefs.QuotaUsed || got.Locale != prefs.LocaleJa ||
		len(got.Plans) != 1 || got.Plans[0].ID != "new" {
		t.Fatalf("late publisher overwrote newer snapshot: %s", data)
	}
}

func TestQuotaBackgroundAttemptCadence(t *testing.T) {
	for _, result := range []string{"empty", "unavailable", "list error"} {
		t.Run(result, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady})
			c := f.a.tray
			c.preferences = func() prefs.Preferences {
				return prefs.Preferences{Locale: prefs.LocaleEn, Tray: prefs.TrayPreferences{MenubarText: prefs.MenubarSubscription}}
			}
			fake := newFakeCore()
			const services = "/control/v1/services"
			switch result {
			case "empty":
				fake.bodies[services] = `{"items":[]}`
			case "unavailable":
				fake.fail[services+"/svc_codex/usage"], fake.fail[services+"/svc_claude/usage"] = true, true
			case "list error":
				fake.fail[services] = true
			}
			var attempts atomic.Int32
			c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
				if strings.HasPrefix(r.Path, services) && !strings.Contains(r.Path, "/usage") {
					attempts.Add(1)
				}
				return fake.Call(ctx, r)
			}}
			start := c.now()
			last := start.Add(-time.Hour)
			c.subscriptionsAt, c.widgetReadAt, c.widgetPlans = last, last, c.digest.Subscriptions
			for elapsed := time.Duration(0); elapsed <= planRefreshBackground; elapsed += localRefreshHidden {
				p, ok := c.tickPlan(false, prefs.MenubarSubscription)
				due := elapsed == 0 || elapsed == planRefreshBackground
				if !ok || (p.kind == planIfOlder) != due {
					t.Fatalf("at %s: policy %+v, scheduled %v", elapsed, p, ok)
				}
				c.refreshUsage(t.Context(), p)
				if due && result == "empty" {
					last = c.now()
				}
				if c.widgetReadAt != last || c.subscriptionsAt != last {
					t.Fatalf("wrong successful read at %s: %v, %v", elapsed, c.widgetReadAt, c.subscriptionsAt)
				}
				f.clock.Advance(localRefreshHidden)
			}
			if attempts.Load() != 2 || c.subscriptionsAttemptAt != start.Add(planRefreshBackground) {
				t.Fatalf("attempt count %d, last %v", attempts.Load(), c.subscriptionsAttemptAt)
			}
			c.mu.Lock()
			c.clearCoreLocked()
			c.mu.Unlock()
			if !c.subscriptionsAttemptAt.IsZero() {
				t.Fatal("Core reset retained attempt time")
			}
		})
	}
}

func TestQuotaCloseSkipsLookupsWithDefaultHiddenTrayPrefs(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	// Default preferences leave SubscriptionWindows enabled, but tray popover is hidden.
	p := prefs.Default(prefs.DefaultInferencePort)
	p.Locale = prefs.LocaleEn
	c.preferences = func() prefs.Preferences { return p }
	c.digest = &UsageDigest{Subscriptions: []SubscriptionDigest{{ID: "ag", Name: "Antigravity"}}}
	c.subscriptionsAt = c.now().Add(-time.Hour)
	localStarted, releaseLocal := make(chan struct{}, 1), make(chan struct{})
	var serviceCalls atomic.Int32
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch {
		case strings.HasPrefix(r.Path, control.ServicesPath):
			serviceCalls.Add(1)
			return control.Response{Status: 200, Body: json.RawMessage("{\"items\":[],\"next_cursor\":null}")}, nil
		default:
			select {
			case localStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseLocal:
				return control.Response{Status: 200, Body: json.RawMessage("{\"requests\":1,\"total_tokens\":10}")}, nil
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		}
	}}
	f.run(c.toggleQuotaPanel)
	q := f.waitQuota(t)
	f.m.WaitUntil(time.Second, func() bool { return len(localStarted) == 1 })
	q.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool { return !c.quotaPanelOpen() && len(f.m.Surfaces()) == 0 })
	close(releaseLocal)
	f.m.WaitUntil(time.Second, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.refreshing
	})
	if serviceCalls.Load() != 0 {
		t.Fatalf("started %d subscription lookup(s) after closing panel with hidden default tray", serviceCalls.Load())
	}
}

func TestQuotaRetryCadenceAcrossLocaleChangeAndInFlightOpen(t *testing.T) {
	t.Run("locale_change_during_failed_read", func(t *testing.T) {
		f := nativeTray(t, core.View{Phase: core.PhaseReady})
		c := f.a.tray
		p := prefs.Default(prefs.DefaultInferencePort)
		p.Locale = prefs.LocaleEn
		p.Tray.MenubarText = prefs.MenubarSubscription
		var prefMu sync.Mutex
		c.preferences = func() prefs.Preferences {
			prefMu.Lock()
			defer prefMu.Unlock()
			return p
		}
		var listCalls atomic.Int32
		started, release := make(chan struct{}, 1), make(chan struct{})
		c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
			if strings.HasPrefix(r.Path, control.ServicesPath+"?") {
				if listCalls.Add(1) == 1 {
					select {
					case started <- struct{}{}:
					default:
					}
					select {
					case <-release:
					case <-ctx.Done():
						return control.Response{}, ctx.Err()
					}
				}
				return control.Response{}, errors.New("upstream unavailable")
			}
			return control.Response{Status: 200, Body: json.RawMessage("{\"requests\":1}")}, nil
		}}
		c.requestRefresh(true, ifOlderThan(planRefreshBackground))
		f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
		f.clock.Advance(time.Second)
		prefMu.Lock()
		p.Locale = prefs.LocaleZhCN
		prefMu.Unlock()
		c.preferencesChanged()
		close(release)
		f.m.WaitUntil(time.Second, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.refreshing
		})
		if listCalls.Load() != 1 {
			t.Fatalf("locale change bypassed 5m cadence: %d service-list calls, want 1", listCalls.Load())
		}
	})

	t.Run("open_joins_in_flight_empty_read", func(t *testing.T) {
		f := nativeTray(t, core.View{Phase: core.PhaseReady})
		c := f.a.tray
		p := prefs.Default(prefs.DefaultInferencePort)
		p.Locale = prefs.LocaleEn
		p.Tray.MenubarText = prefs.MenubarSubscription
		c.preferences = func() prefs.Preferences { return p }
		var listCalls atomic.Int32
		started, release := make(chan struct{}, 1), make(chan struct{})
		c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
			if strings.HasPrefix(r.Path, control.ServicesPath+"?") {
				if listCalls.Add(1) == 1 {
					select {
					case started <- struct{}{}:
					default:
					}
					select {
					case <-release:
					case <-ctx.Done():
						return control.Response{}, ctx.Err()
					}
				}
				return control.Response{Status: 200, Body: json.RawMessage("{\"items\":[],\"next_cursor\":null}")}, nil
			}
			return control.Response{Status: 200, Body: json.RawMessage("{\"requests\":1}")}, nil
		}}
		c.requestRefresh(true, ifOlderThan(planRefreshBackground))
		f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
		// Opening panel joins the in-flight read and must preserve its attempt timestamp.
		f.run(c.toggleQuotaPanel)
		f.waitQuota(t)
		close(release)
		f.m.WaitUntil(time.Second, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.refreshing
		})
		f.clock.Advance(localRefreshHidden)
		plan, ok := c.tickPlan(false, prefs.MenubarSubscription)
		if !ok || plan.kind != planReuse {
			t.Fatalf("30s tick after in-flight empty read bypassed 5m cadence: %+v %v", plan, ok)
		}
		if listCalls.Load() != 1 {
			t.Fatalf("expected 1 service-list call, got %d", listCalls.Load())
		}
	})

	for _, empty := range []bool{false, true} {
		name := "locale_change_preserves_successful_plans"
		if empty {
			name = "locale_change_preserves_confirmed_empty"
		}
		t.Run(name, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady})
			c := f.a.tray
			p := prefs.Default(prefs.DefaultInferencePort)
			p.Locale = prefs.LocaleEn
			var prefMu sync.Mutex
			c.preferences = func() prefs.Preferences {
				prefMu.Lock()
				defer prefMu.Unlock()
				return p
			}
			c.digest, c.widgetPlans, c.widgetReadAt, c.subscriptionsAt = nil, nil, time.Time{}, time.Time{}
			var listCalls atomic.Int32
			started, release := make(chan struct{}, 1), make(chan struct{})
			c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
				switch {
				case strings.HasPrefix(r.Path, control.ServicesPath+"?"):
					if listCalls.Add(1) == 1 {
						select {
						case started <- struct{}{}:
						default:
						}
						select {
						case <-release:
						case <-ctx.Done():
							return control.Response{}, ctx.Err()
						}
					}
					if empty {
						return control.Response{Status: 200, Body: json.RawMessage("{\"items\":[],\"next_cursor\":null}")}, nil
					}
					return control.Response{Status: 200, Body: json.RawMessage("{\"items\":[{\"id\":\"svc_codex\",\"name\":\"Codex\",\"kind\":\"codex_subscription\",\"enabled\":true}],\"next_cursor\":null}")}, nil
				case strings.HasPrefix(r.Path, control.ServicesPath+"/svc_codex/usage"):
					return control.Response{Status: 200, Body: json.RawMessage("{\"service_id\":\"svc_codex\",\"fetched_at\":\"2026-11-13T08:00:00Z\",\"primary\":{\"used_percent\":42,\"limit_window_seconds\":18000}}")}, nil
				default:
					return control.Response{Status: 200, Body: json.RawMessage("{\"requests\":1}")}, nil
				}
			}}
			f.run(c.toggleQuotaPanel)
			q := f.waitQuota(t)
			f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
			f.clock.Advance(time.Second)
			prefMu.Lock()
			p.Locale = prefs.LocaleZhCN
			prefMu.Unlock()
			c.preferencesChanged()
			close(release)
			f.m.WaitUntil(time.Second, func() bool {
				if empty {
					return q.Exists("id:quota.empty")
				}
				return q.Exists("text:Codex")
			})
			f.m.WaitUntil(time.Second, func() bool {
				c.mu.Lock()
				defer c.mu.Unlock()
				return !c.refreshing
			})
			if listCalls.Load() != 1 || q.Exists("id:quota.unread") {
				t.Fatalf("panel stayed unread or bypassed cooldown: calls=%d unread=%v", listCalls.Load(), q.Exists("id:quota.unread"))
			}
		})
	}
}
