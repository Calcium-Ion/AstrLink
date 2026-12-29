package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ns "github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/currency"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
)

type trayRouter struct {
	bridge.Router
	attached atomic.Int32
}

func (r *trayRouter) Attach(ep bridge.Endpoint) { r.attached.Add(1); r.Router.Attach(ep) }

type nativeTrayFixture struct {
	m      *nsgotest.App
	a      *App
	run    func(func())
	clock  *ns.ManualClock
	router *trayRouter
	armed  chan func()
}

const testTrayURL = "https://127.0.0.1:8317/"

func nativeTray(t *testing.T, view core.View) *nativeTrayFixture {
	t.Helper()
	r := &trayRouter{Router: bridge.NewRouter()}
	m, a, run := windowModelWithRouter(t, ns.Environment{OS: ns.OSWindows, Idiom: ns.IdiomDesktop, FontScale: 1}, r)
	clock := ns.NewManualClock(time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC))
	c := a.tray
	c.now = clock.Now
	c.after = func(d time.Duration, fn func()) { clock.AfterFunc(d, fn) }
	c.onMain = func(func()) {} // Do not touch the real desktop's foreground app.
	url := testTrayURL
	view.InferenceURL = &url
	c.view = func() core.View { return view }
	p := prefs.Default(prefs.DefaultInferencePort)
	p.Locale = prefs.LocaleEn
	c.preferences = func() prefs.Preferences { return p }
	c.lastClickRefresh = clock.Now() // Keep this fixture's cached digest through presentation.
	c.digest = &UsageDigest{Today: &UsageTotals{Requests: 2345, Failed: 2}, Privacy: &PrivacyDigest{Checked: 3}, Subscriptions: []SubscriptionDigest{{ID: "ag", Name: "Antigravity", Kind: "antigravity_subscription", Windows: []WindowDigest{{UsedPercent: 50}}}}}
	model := c.currentModel()
	c.model = &model
	armed := make(chan func(), 8)
	a.reclaim.after = func(d time.Duration, f func()) {
		if d != 5*time.Minute {
			t.Errorf("reclaim after %v", d)
		}
		armed <- f
	}
	run(func() {
		var err error
		c.tray, err = shell.NewTray(shell.TrayOptions{Click: c.toggle, DoubleClick: c.openMain})
		if err != nil {
			t.Error(err)
		}
	})
	return &nativeTrayFixture{m, a, run, clock, r, armed}
}

func (f *nativeTrayFixture) click(t *testing.T) *nsgotest.Surface {
	t.Helper()
	f.m.ClickTrayIndex(0, ns.MouseButtonLeft, ns.Bounds{Origin: ns.Point{X: 120, Y: 6}, Size: ns.Size{Width: 20, Height: 18}})
	f.m.WaitUntil(time.Second, func() bool {
		c := f.a.tray
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.presented && c.popover != nil
	})
	var visible bool
	f.m.WaitUntil(time.Second, func() bool {
		f.run(func() { visible = f.a.tray.popoverVisible() })
		return visible
	})
	if len(f.m.Surfaces()) != 1 || f.router.attached.Load() != 0 {
		t.Fatalf("surfaces %d attachments %d", len(f.m.Surfaces()), f.router.attached.Load())
	}
	panel := f.m.Surface("index:0")
	if !panel.Exists("id:tray.root") || len(panel.QueryMounted("id:desktop-page")) != 0 {
		t.Fatal("expected only native content")
	}
	return panel
}

func (f *nativeTrayFixture) hidden(t *testing.T) func() {
	t.Helper()
	f.m.WaitUntil(time.Second, func() bool { return len(f.armed) > 0 })
	f.run(func() {
		if f.a.tray.popoverVisible() {
			t.Error("panel remained visible")
		}
	})
	if f.m.Quits != 0 || len(f.armed) != 1 {
		t.Fatalf("quits %d, timers %d", f.m.Quits, len(f.armed))
	}
	return <-f.armed
}

func TestWindowsTrayDoubleClickOpensAndRestoresMain(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseStopped})
	tray, ok := any(f.m).(interface{ DoubleClickTray(string) })
	if !ok {
		if os.Getenv("ASTRLINK_NSGO_PATCHED") == "1" {
			t.Fatal("missing Windows double-click support in patched NSGo")
		}
		t.Skip("requires the NSGo tray patch")
	}
	f.m.SetEnvironment(ns.Environment{OS: ns.OSWindows, Idiom: ns.IdiomDesktop, FontScale: 1,
		Displays: []ns.DisplayInfo{{Main: true, Scale: 1, Frame: ns.Bounds{Size: ns.Size{Width: 1600, Height: 1000}}}}})
	f.a.registerMainWindow()
	f.a.deferredStartup.Store(true)
	f.click(t)
	tray.DoubleClickTray("index:0")
	f.drainWorker()
	f.hidden(t)
	main := f.a.h.MainWindow()
	if main == nil || len(f.m.Opened) != 2 {
		t.Fatal("double-click did not build the main window")
	}
	readyAndFocused(t, f.m, "id:desktop-page")

	// A visible panel may lose focus on the first press, suppressing
	// the primary click. The native double-click must still restore main.
	f.run(main.Hide)
	page := f.m.Surface("id:desktop-page")
	start := len(page.Window())
	tray.DoubleClickTray("index:0")
	f.drainWorker()
	if f.a.h.MainWindow() != main || len(f.m.Opened) != 2 || !slices.ContainsFunc(page.Window()[start:], func(cmd nsgotest.WindowRequest) bool {
		return cmd.Action == nsgotest.WindowOrderFront
	}) {
		t.Fatal("double-click did not bring the existing window to the front")
	}
}

func TestNativeTrayRoutes(t *testing.T) {
	for _, tc := range []struct{ id, page string }{
		{"open", ""}, {"settings", "settings"}, {"usage.failures", "failedToday"}, {"privacy.open", "privacyOverview"}, {"raw.open", ""}, {"acp.activity", acpActivityPage}, {"acp.changes", "acpChanges"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady, PendingRawAccess: 1})
			f.a.tray.setACPPending(1, 1)
			panel := f.click(t)
			if len(f.m.Opened) != 1 || !panel.Exists("id:tray.plan.ag.w0") || panel.Find("id:tray.usage.requests").Text != "2,345" {
				t.Fatal("missing initial panel data")
			}
			panel.Press("id:tray." + tc.id)
			f.hidden(t)
			want := host.MainLabel
			if tc.id == "raw.open" {
				want = ApprovalLabel
			}
			var destination *shell.Surface
			f.run(func() { destination = shell.Lookup(want) })
			if destination == nil || len(f.m.Opened) != 2 {
				t.Fatalf("missing %s", want)
			}
			if page := f.a.tray.takeNavigation(); deref(page) != tc.page || (page == nil) != (tc.page == "") || f.a.tray.takeNavigation() != nil {
				t.Fatalf("unexpected navigation %v", page)
			}
			if strings.HasPrefix(tc.id, "acp.") && (Tray{f.a}).TrayAction(TrayAction{Kind: TrayNavigate, Page: tc.page}) == nil {
				t.Fatal("private link exposed by RPC")
			}
		})
	}
}

func TestNativeTrayPrivacyNavigation(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name    string
		privacy PrivacyDigest
		page    string
	}{
		{"off", PrivacyDigest{Enabled: &off}, "safety"},
		{"checked", PrivacyDigest{Checked: 1}, "privacyOverview"},
		{"unchecked", PrivacyDigest{Unchecked: 1}, "privacyOverview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady})
			c := f.a.tray
			panel := f.click(t)
			c.mu.Lock()
			c.digest = &UsageDigest{Privacy: &tc.privacy}
			c.mu.Unlock()
			c.pushNative()
			if tc.page == "safety" {
				f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:" + prefs.T(prefs.LocaleEn, "tray.privacyOff")) })
			}
			panel.Press("id:tray.privacy.open")
			f.hidden(t)
			if got := deref(c.takeNavigation()); got != tc.page {
				t.Fatalf("privacy opened %q, want %q", got, tc.page)
			}
		})
	}
}

func TestNativeTrayACPNotices(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	panel := f.click(t)
	turn, config := acpPermission{turn: "turn", id: "a"}, acpPermission{turn: "config-b", id: "b"}
	var previous map[string]string
	for _, tc := range []struct {
		items             []acpPermission
		activity, changes bool
	}{
		{[]acpPermission{turn}, true, false}, {[]acpPermission{config}, false, true}, {[]acpPermission{turn, config}, true, true}, {nil, false, false},
	} {
		f.run(func() { previous = f.a.updateACPNotices(t.Context(), previous, tc.items) })
		f.m.WaitUntil(time.Second, func() bool {
			return panel.Exists("id:tray.acp.activity") == tc.activity && panel.Exists("id:tray.acp.changes") == tc.changes
		})
		if f.a.tray.currentModel().Icon != TrayReady || f.a.badges.total() != len(tc.items) {
			t.Fatal("ACP changed the tray icon or badge total")
		}
	}
}

func TestNativeTrayCopy(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	writes := make(chan string, 3)
	var fail atomic.Bool
	f.a.tray.writeClipboard = func(text string) error {
		writes <- text
		if fail.Load() {
			return errors.New("readback failed")
		}
		return f.a.h.WriteClipboard(text)
	}
	panel := f.click(t)
	copyURL := func(key string) {
		t.Helper()
		panel.Press("id:tray.copy")
		f.m.WaitUntil(time.Second, func() bool {
			return len(writes) > 0 && panel.Exists("id:tray.copy.feedback") && panel.Find("id:tray.copy.feedback").Text == prefs.T(prefs.LocaleEn, key)
		})
		if got := <-writes; got != testTrayURL {
			t.Fatalf("clipboard %q", got)
		}
	}
	copyURL("tray.copied")
	if f.m.Clipboard != testTrayURL {
		t.Fatalf("native clipboard %q", f.m.Clipboard)
	}
	f.m.WaitUntil(time.Second, func() bool { _, ok := f.clock.NextDue(); return ok })
	f.clock.Advance(1499 * time.Millisecond)
	if !panel.Exists("id:tray.copy.feedback") {
		t.Fatal("feedback expired early")
	}
	f.clock.Advance(time.Millisecond)
	f.m.WaitUntil(time.Second, func() bool { return !panel.Exists("id:tray.copy.feedback") })
	copyURL("tray.copied")
	fail.Store(true)
	copyURL("tray.copyFailed")
	f.clock.Advance(copiedFlash)
	f.m.Settle()
	if panel.Find("id:tray.copy.feedback").Text != prefs.T(prefs.LocaleEn, "tray.copyFailed") {
		t.Fatal("previous flash cleared the error")
	}
}

type grantCore struct {
	raw.Core
	poll func(context.Context) error
	call func(context.Context, control.Request) (control.Response, error)
}

func (g grantCore) PollObservers(ctx context.Context) error {
	if g.poll != nil {
		return g.poll(ctx)
	}
	return nil
}

func (g grantCore) Call(ctx context.Context, r control.Request) (control.Response, error) {
	return g.call(ctx, r)
}

func TestNativeTrayRevoke(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	const id = "rawgrant_2222222222222222"
	var reads, deletes, polls atomic.Int32
	release := make(chan struct{})
	f.a.tray.rawAccess.Core = grantCore{poll: func(context.Context) error {
		polls.Add(1)
		c := f.a.tray
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(c.grants.active) != 0 || c.grants.revoking[id] != 0 {
			t.Error("observer poll preceded revoke completion")
		}
		return nil
	}, call: func(ctx context.Context, r control.Request) (control.Response, error) {
		body := "{}"
		switch r.Method + " " + r.Path {
		case "GET " + control.RawAccessPath:
			body = `{"items":[],"active":[]}`
			if reads.Add(1) == 1 {
				body = `{"items":[{"reason":"pending-secret"}],"active":[{"grant_id":"` + id + `","status":"approved","scope":"all_requests","client_name":"Codex","expires_at":null}]}`
			}
		case "DELETE " + control.RawAccessPath + "/" + id:
			body = testRevokedGrant
			deletes.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		default:
			t.Errorf("unexpected decision or request %s %s", r.Method, r.Path)
		}
		return control.Response{Status: 200, Body: json.RawMessage(body)}, nil
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grant.0.revoke") })
	if panel.Exists("text:pending-secret") || !panel.Exists("text:Codex") || !strings.Contains(panel.Find("id:tray.grant.0.expires").Text, "All requests") {
		t.Fatal("incorrect active grant")
	}
	panel.Press("id:tray.grant.0.revoke")
	f.m.WaitUntil(time.Second, func() bool { return deletes.Load() == 1 && panel.Find("id:tray.grant.0.revoke").Props.Disabled })
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return reads.Load() == 2 && !panel.Exists("id:tray.grants") })
	if deletes.Load() != 1 || polls.Load() != 1 || len(f.m.Opened) != 1 {
		t.Fatal("unexpected revoke, observer poll or window")
	}
}

func TestNativeTrayLifetime(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseStopped})
	panel := f.click(t)
	first := f.a.tray.popoverWindow()
	panel.BlurWindow()
	stale := f.hidden(t)
	f.clock.Advance(349 * time.Millisecond)
	f.run(f.a.tray.toggle)
	f.run(func() {
		if first.IsVisible() {
			t.Error("reopened on blur click")
		}
	})
	f.clock.Advance(time.Millisecond)
	panel = f.click(t)
	f.run(stale)
	if first.IsDestroyed() || len(f.m.Opened) != 1 {
		t.Fatal("failed to retain the panel")
	}
	panel.Key("Escape")
	destroy := f.hidden(t)
	f.run(destroy)
	f.m.WaitUntil(time.Second, func() bool {
		c := f.a.tray
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.session == nil && c.popover == nil
	})
	f.clock.Advance(popoverReopenGuard)
	panel = f.click(t)
	if !first.IsDestroyed() || f.a.tray.popoverWindow() == first || len(f.m.Opened) != 2 {
		t.Fatal("failed to rebuild")
	}
	panel.Press("id:tray.close")
	f.hidden(t)
}

func TestNativeProjection(t *testing.T) {
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	reset := now.Add(5 * time.Hour)
	yesterday, latency, window := int64(4000), int64(1250), int64(18000)
	p := prefs.Default(prefs.DefaultInferencePort)
	p.Locale = prefs.LocaleEn
	p.Tray.Usage.CompareYesterday, p.Tray.Usage.CacheHit, p.Tray.Usage.LastRequest = true, true, true
	d := &UsageDigest{
		Today: &UsageTotals{Requests: 1234567, Failed: 1234, TotalTokens: 1250, CacheSampleReadTokens: 2, CacheSampleInputTokens: 3, InputTokens: 100}, YesterdayTokens: &yesterday, HourlyTokens: make([]int64, 24), CostToday: &CostDigest{AmountUSD: 12345.67},
		LastRequest: &LastRequest{StartedAt: now, LatencyMS: &latency}, TopModel: &Share{Name: "a", Percent: 83},
		Privacy:       &PrivacyDigest{Checked: 4, Redacted: 2, Blocked: 1, Unchecked: 1, Replaced: 3, Kinds: []PrivacyKindCount{{"other", 1}, {"custom_xyz", 2}, {"payment_card", 5}, {"phone", 2}}},
		Subscriptions: []SubscriptionDigest{{ID: "id", Kind: "codex_subscription", Windows: []WindowDigest{{UsedPercent: 81.2, ResetAt: &reset, LimitWindowSeconds: &window}, {UsedPercent: 120}}}},
	}
	d.HourlyTokens[3] = 9876
	s := trayProjection{view: core.View{Phase: core.PhaseReady}, values: p, now: now, display: currency.USD(), digest: d}
	m := s.model()
	u := m.Usage
	if u.Requests != "1,234,567" || u.FailedCount != "1,234" || !u.FailedClickable || u.Cost != "$12,345.67" || u.TotalTokens != "1.3K" || !u.HasHours || u.Hours[3].Requests != 9876 || len(u.Details) != 4 || u.Details[1].Value != "67%" || !strings.Contains(u.Details[3].Value, "1.3 s") {
		t.Fatalf("usage %+v", u)
	}
	if m.Privacy.MoreKinds != 1 || m.Privacy.FlaggedCount != 3 || m.Privacy.Kinds[0].Label != prefs.T(p.Locale, "privacy.payment_card") || m.Privacy.Kinds[1].Label != prefs.T(p.Locale, "privacy.customKind", "id", "xyz") || d.Privacy.Kinds[0].Kind != "other" {
		t.Fatalf("privacy %+v", m.Privacy)
	}
	for _, mode := range []prefs.QuotaDisplayMode{prefs.QuotaRemaining, prefs.QuotaUsed} {
		s.values.QuotaDisplayMode = mode
		plans := s.model().Plans
		w := plans[0].Windows[0]
		if w.Percent != mode.Percent(81.2) || w.UsedText != fmt.Sprintf("%.0f%%", w.Percent) || w.ResetShort == "" || w.ResetFull == "" || w.ResetAt == &reset || w.Label != prefs.T(p.Locale, "usage.hours5") || w.Tone != traypanel.ToneWarning || plans[0].Windows[1].Tone != traypanel.ToneDanger {
			t.Fatalf("plans %+v", plans)
		}
	}
	for n, want := range map[int64]string{999: "999", 1e3: "1K", 1250000: "1.3M", 3500000000: "3.5B"} {
		d.Today.TotalTokens = n
		if got := s.model().Usage.TotalTokens; got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

func TestNativeTrayDiscardsStaleDigest(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	gen, coreGen := c.sourceGeneration, c.coreGeneration
	previous := c.digest
	c.refreshing = true // Coalesce the preference change into this in-flight read.
	c.preferencesChanged()
	c.refreshing = false
	stale := &UsageDigest{Today: &UsageTotals{Requests: 555}}
	if stored, plansStored := c.storeDigest(gen, coreGen, 0, stale, time.Time{}, f.clock.Now()); stored || plansStored || c.digest != previous || !c.widgetReadAt.IsZero() {
		t.Fatal("previous preferences overwrote current data")
	}
	gen, coreGen = c.sourceGeneration, c.coreGeneration
	c.acpTurns, c.acpConfigs = 3, 2
	c.mu.Lock()
	c.clearCoreLocked()
	c.mu.Unlock()
	if stored, plansStored := c.storeDigest(gen, coreGen, 0, stale, time.Time{}, f.clock.Now()); stored || plansStored || c.digest != nil || !c.digestAt.IsZero() || c.acpTurns+c.acpConfigs != 0 || !c.widgetReadAt.IsZero() {
		t.Fatal("previous Core overwrote current data")
	}
	if stored, _ := c.storeDigest(c.sourceGeneration, c.coreGeneration, 0, previous, time.Time{}, time.Time{}); !stored || c.digest != previous {
		t.Fatal("fresh data rejected")
	}
}

func TestNativeTrayFit(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	panel := f.click(t)
	for _, tc := range []struct {
		w, h  int
		scale float32
	}{{1280, 720, 1}, {1024, 600, 1.25}, {320, 480, 1}} {
		bounds := ns.Bounds{Size: ns.Size{Width: ns.Points(tc.w), Height: ns.Points(tc.h)}}
		f.m.SetEnvironment(ns.Environment{OS: ns.OSWindows, Idiom: ns.IdiomDesktop, FontScale: tc.scale, Displays: []ns.DisplayInfo{{ID: "main", Main: true, Frame: bounds, VisibleFrame: bounds, Scale: 1}}})
		f.m.Settle()
		size := panel.Find("id:tray.root").Bounds().Size
		scroll := panel.Find("id:tray.scroll").Bounds().Size.Height
		t.Logf("%dx%d at %v: panel %v, scroll %v", tc.w, tc.h, tc.scale, size, scroll)
		if size.Width != min(ns.Points(tc.w-16), 360*ns.Points(tc.scale)) || size.Height > ns.Points(tc.h-16-popoverGap) || scroll <= 0 || !panel.Exists("id:tray.footer") {
			t.Fatalf("bad fit: %v", size)
		}
	}
}

func TestNativeMailboxCoalescesAndRejectsLateProjections(t *testing.T) {
	var queue []func()
	var received []*traypanel.Model
	s := &trayNativeSession{
		post:   func(f func()) { queue = append(queue, f) },
		update: func(m *traypanel.Model) { received = append(received, m) },
	}
	first, last := &traypanel.Model{}, &traypanel.Model{}
	seq := s.sequence.Add(1)
	s.submit(seq, first)
	s.submit(s.sequence.Add(1), last)
	s.submit(seq, first)
	if len(queue) != 1 {
		t.Fatalf("%d outstanding posts", len(queue))
	}
	queue[0]()
	if len(received) != 1 || received[0] != last {
		t.Fatal("older projection replaced latest")
	}
}

func TestNativeTrayCancelsGrantsOnZero(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	var count atomic.Uint32
	count.Store(1)
	c.view = func() core.View { return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load()} }
	started, canceled := make(chan struct{}), make(chan struct{})
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return control.Response{}, ctx.Err()
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	count.Store(0)
	f.run(c.refresh)
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-canceled:
			return true
		default:
			return false
		}
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grants.read != 0 || len(c.grants.active) > 0 || c.grants.errorKey() != "" || panel.Exists("id:tray.grants.error") {
		t.Fatal("grant state survived count change")
	}
}

func TestNativeTrayPhaseAndNoticeProjection(t *testing.T) {
	now := time.Now()
	url, detail := testTrayURL, strings.Repeat("failure", 25)
	rawLevel := core.ReadRaw
	for _, l := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
		s := trayProjection{now: now, values: prefs.Preferences{Locale: l, Tray: prefs.DefaultTrayPreferences()},
			view: core.View{Phase: core.PhaseReady, InferenceURL: &url, ObserverActive: true, ObserverReadLevel: &rawLevel,
				PendingRawAccess: 3, RawPasswordRequired: true, RawKeyReplaced: true, RawKeyEvent: &core.RawKeyEvent{Kind: core.RawPasswordChanged, At: now.Add(-2 * time.Minute).Format(time.RFC3339)}}}
		m := s.model()
		if m.Address != "127.0.0.1:8317" || m.FullURL != testTrayURL || !m.CanStop || m.StatusTone != traypanel.TonePositive || len(m.Notices) != 5 || m.Notices[0].Text != prefs.T(l, "tray.observedRaw") || m.Notices[1].ActionTarget != "raw_access" || m.Notices[2].ActionTarget != "open" || m.Notices[3].ActionTarget != "open" {
			t.Fatalf("ready %s: %+v", l, m)
		}
		for _, n := range m.Notices {
			if strings.Contains(n.Text, "{{") || strings.HasPrefix(n.Text, "tray.") {
				t.Errorf("untranslated notice %s: %s", l, n.Text)
			}
		}
		s.view = core.View{Phase: core.PhaseExited, LastError: &detail, RecoveryScheduled: true, RecoveryAttempt: 2}
		m = s.model()
		if m.ErrorText != detail || m.ShowUsage || !m.CanStart || m.Busy || len(m.Notices) != 1 || m.StatusTone != traypanel.ToneDanger {
			t.Fatalf("failure %s: %+v", l, m)
		}
		s.view = core.View{Phase: core.PhaseWaitingForReady}
		if m = s.model(); !m.Busy || m.Phase != traypanel.PhaseStarting || m.CanStart || m.CanStop {
			t.Fatalf("busy %s: %+v", l, m)
		}
	}
}

const (
	testRevokedGrant = `{"grant_id":"` + testGrantID + `","request_id":"req_02","status":"revoked","reason":"verify","client_name":"First","created_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-01T00:01:00Z","scope":"all_requests","decision":"until_lock"}`
	testGrantID      = "rawgrant_2222222222222222"
	testGrant        = `{"grant_id":"` + testGrantID + `","status":"approved","scope":"all_requests","client_name":"First"}`
	otherGrant       = `{"grant_id":"rawgrant_3333333333333333","status":"approved","scope":"request","client_name":"Second"}`
)

func grantList(rows ...string) control.Response {
	return control.Response{Status: 200, Body: json.RawMessage(`{"items":[],"active":[` + strings.Join(rows, ",") + `]}`)}
}

func TestNativeTrayDropsGrantsBeforeFailedReplacement(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	var count atomic.Uint32
	count.Store(2)
	c.view = func() core.View { return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load()} }
	release := make(chan struct{})
	var reads atomic.Int32
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		if r.Method != "GET" {
			t.Errorf("stale action %s", r.Method)
			return control.Response{}, errors.New("unexpected action")
		}
		if reads.Add(1) == 1 {
			return grantList(testGrant, otherGrant), nil
		}
		select {
		case <-release:
			return control.Response{}, errors.New("list unavailable")
		case <-ctx.Done():
			return control.Response{}, ctx.Err()
		}
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grant.1.revoke") })
	count.Store(1)
	if len(c.projection().grants) != 0 {
		t.Fatal("unrelated update would publish the old grant list")
	}
	c.refreshGrants(false)
	empty := func() bool {
		return !panel.Exists("id:tray.grants") && !panel.Exists("id:tray.grant.0.revoke") && !panel.Exists("id:tray.grant.1.revoke")
	}
	f.m.WaitUntil(time.Second, func() bool { return reads.Load() == 2 && empty() })
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grants.error") })
	c.revokeGrant(testGrantID)
	if !empty() || !panel.Exists("text:"+prefs.T(prefs.LocaleEn, "rawAccess.loadFailed", "message", prefs.T(prefs.LocaleEn, "common.retry"))) {
		t.Fatal("failed read retained grants or omitted the load error")
	}
}

func TestNativeTrayRevokeSurvivesGrantCountChange(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	var count atomic.Uint32
	count.Store(2)
	c.view = func() core.View { return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load()} }
	var deletes atomic.Int32
	release := make(chan struct{})
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch r.Method + " " + r.Path {
		case "GET " + control.RawAccessPath:
			if count.Load() == 2 {
				return grantList(testGrant, otherGrant), nil
			}
			return grantList(testGrant), nil
		case "DELETE " + control.RawAccessPath + "/" + testGrantID:
			deletes.Add(1)
			select {
			case <-release:
				return control.Response{}, errors.New("revoke failed")
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		default:
			t.Errorf("unexpected grant request %s %s", r.Method, r.Path)
			return control.Response{}, errors.New("unexpected request")
		}
	}}
	panel := f.click(t)
	const revoke = "id:tray.grant.0.revoke"
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
	panel.Press(revoke)
	f.m.WaitUntil(time.Second, func() bool { return deletes.Load() == 1 })
	count.Store(1)
	c.refreshGrants(false)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") && !panel.Exists("text:Second") })
	rows := c.projection().model().RawGrants
	if len(rows) != 1 || rows[0].ID != testGrantID || !rows[0].Revoking || !panel.Find(revoke).Props.Disabled {
		t.Errorf("replacement lost pending revoke: %+v", rows)
	}
	// Press requires an enabled target. Send the pointer events directly.
	panel.MouseDown(revoke, ns.MouseButtonLeft)
	panel.MouseUp(revoke, ns.MouseButtonLeft)
	f.drainWorker()
	c.revokeGrant(testGrantID) // Even a delayed action must be rejected by the controller.
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grants.error") })
	if got := deletes.Load(); got != 1 {
		t.Fatalf("sent %d DELETEs for the same grant, want one", got)
	}
	failure := prefs.T(prefs.LocaleEn, "rawAccess.active.revokeFailed", "message", prefs.T(prefs.LocaleEn, "common.retry"))
	if panel.Find(revoke).Props.Disabled || !panel.Exists("text:"+failure) {
		t.Fatal("missing revoke failure or disabled retry")
	}
}

func TestNativeTrayReopenDuringRevokePoll(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	c := f.a.tray
	var reads atomic.Int32
	polling, release := make(chan context.Context, 1), make(chan struct{})
	c.rawAccess.Core = grantCore{
		poll: func(ctx context.Context) error {
			polling <- ctx
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		call: func(_ context.Context, r control.Request) (control.Response, error) {
			if r.Method == "DELETE" {
				return control.Response{Status: 200, Body: json.RawMessage(testRevokedGrant)}, nil
			}
			switch reads.Add(1) {
			case 1:
				return grantList(testGrant), nil
			case 2:
				return grantList(otherGrant), nil
			default:
				return control.Response{}, errors.New("unexpected stale list")
			}
		},
	}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") })
	panel.Press("id:tray.grant.0.revoke")
	f.m.WaitUntil(time.Second, func() bool { return len(polling) == 1 })
	ctx := <-polling
	panel.BlurWindow()
	f.hidden(t)
	f.clock.Advance(popoverReopenGuard)
	panel = f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
	c.mu.Lock()
	read := c.grants.read
	c.mu.Unlock()
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return ctx.Err() != nil })
	c.mu.Lock()
	defer c.mu.Unlock()
	if reads.Load() != 2 || c.grants.read != read || len(c.grants.active) != 1 || c.grants.active[0].ClientName != "Second" || !panel.Exists("text:Second") {
		t.Fatalf("old observer poll refreshed reopened grants: %d reads, %+v", reads.Load(), c.grants.active)
	}
}

func TestNativeTrayDiscardsStaleRevoke(t *testing.T) {
	for _, change := range []string{"hide", "restart"} {
		t.Run(change, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
			c := f.a.tray
			var polls, reads atomic.Int32
			started := make(chan context.Context, 1)
			release := make(chan struct{})
			c.rawAccess.Core = grantCore{
				poll: func(context.Context) error { polls.Add(1); return nil },
				call: func(ctx context.Context, r control.Request) (control.Response, error) {
					if r.Method == "GET" {
						reads.Add(1)
						return grantList(testGrant), nil
					}
					started <- ctx
					select {
					case <-release:
						return control.Response{Status: 200, Body: json.RawMessage(testRevokedGrant)}, nil
					case <-ctx.Done():
						return control.Response{}, ctx.Err()
					}
				},
			}
			panel := f.click(t)
			f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grant.0.revoke") })
			panel.Press("id:tray.grant.0.revoke")
			f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
			ctx := <-started
			if change == "hide" {
				panel.BlurWindow()
				f.hidden(t)
			} else {
				c.mu.Lock()
				c.clearCoreLocked()
				c.mu.Unlock()
				c.refreshGrants(true)
				f.m.WaitUntil(time.Second, func() bool {
					c.mu.Lock()
					defer c.mu.Unlock()
					return len(c.grants.active) == 1
				})
			}
			c.mu.Lock()
			serial, active := c.grants.serial, len(c.grants.active)
			c.mu.Unlock()
			close(release)
			// The revoke goroutine cancels its context on return.
			f.m.WaitUntil(time.Second, func() bool { return ctx.Err() != nil })
			c.mu.Lock()
			defer c.mu.Unlock()
			if polls.Load() != 0 || c.grants.serial != serial || len(c.grants.active) != active || c.grants.errorKey() != "" {
				t.Fatalf("stale completion changed state or polled observers (%d reads, %d polls)", reads.Load(), polls.Load())
			}
		})
	}
}

func TestNativeTrayGrantListClearsRevokeFailure(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	c := f.a.tray
	var reads atomic.Int32
	c.rawAccess.Core = grantCore{call: func(_ context.Context, r control.Request) (control.Response, error) {
		if r.Method == "DELETE" {
			return control.Response{}, errors.New("revoke failed")
		}
		if reads.Add(1) == 1 {
			return grantList(testGrant), nil
		}
		return grantList(otherGrant), nil
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grant.0.revoke") })
	panel.Press("id:tray.grant.0.revoke")
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grants.error") })
	c.refreshGrants(true)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") && !panel.Exists("id:tray.grants.error") })
}

func TestNativeTrayRetryKeepsStrongestPlanPolicy(t *testing.T) {
	reuse := planRefresh{kind: planReuse}
	background := ifOlderThan(planRefreshBackground)
	visible := ifOlderThan(planRefreshVisible)
	force := planRefresh{kind: planForce}
	for _, tc := range []struct{ running, queued, want planRefresh }{
		{reuse, background, background},
		{background, visible, visible},
		{visible, background, visible},
		{visible, force, force},
		{force, reuse, force},
	} {
		c := &trayController{refreshing: true, retryPlans: tc.running}
		c.requestRefresh(true, tc.queued)
		if c.retryPlans != tc.want {
			t.Errorf("running %+v, queued %+v: retry %+v, want %+v", tc.running, tc.queued, c.retryPlans, tc.want)
		}
	}
}

func TestNativeTrayRecordsChangedDuringDigest(t *testing.T) {
	t.Run("visible", func(t *testing.T) { testRecordsChangedDuringDigest(t, true) })
	t.Run("hidden", func(t *testing.T) { testRecordsChangedDuringDigest(t, false) })
}

func testRecordsChangedDuringDigest(t *testing.T, visible bool) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	p := c.preferences()
	p.Tray.Usage = prefs.TrayUsagePreferences{Today: true, SubscriptionWindows: true}
	c.preferences = func() prefs.Preferences { return p }
	var reads, lookups atomic.Int32
	first, second := make(chan struct{}), make(chan struct{})
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		if strings.HasPrefix(r.Path, control.ServicesPath+"?") {
			return control.Response{Status: 200, Body: json.RawMessage(`{"items":[{"id":"svc_codex","name":"Codex","kind":"codex_subscription","enabled":true}],"next_cursor":null}`)}, nil
		}
		if strings.HasPrefix(r.Path, control.ServicesPath+"/svc_codex/usage") {
			lookups.Add(1)
			return control.Response{Status: 200, Body: json.RawMessage("{}")}, nil
		}
		read := reads.Add(1)
		wait, requests := first, 999
		if read == 2 {
			wait, requests = second, 7
		}
		if read == 3 {
			requests = 5
		}
		if read > 3 || !strings.Contains(r.Path, "/usage-summary?") {
			t.Errorf("unexpected read %d: %s", read, r.Path)
			return control.Response{}, errors.New("unexpected read")
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return control.Response{}, ctx.Err()
		}
		body := fmt.Sprintf(`{"totals":{"requests":%d,"failed_requests":0,"total_tokens":0,"input_tokens":0,"cache_read_tokens":0}}`, requests)
		return control.Response{Status: 200, Body: json.RawMessage(body)}, nil
	}}
	var panel *nsgotest.Surface
	if visible {
		panel = f.click(t)
	}
	c.recordsChanged()
	f.m.WaitUntil(time.Second, func() bool { return reads.Load() == 1 })
	c.recordsChanged()
	close(first)
	f.m.WaitUntil(time.Second, func() bool { return reads.Load() == 2 })
	if got := c.projection().digest.Today.Requests; got != 2345 {
		t.Fatalf("published stale digest with %d requests", got)
	}
	close(second)
	f.m.WaitUntil(time.Second, func() bool {
		s := c.projection()
		return !s.refreshing && s.digest.Today.Requests == 7 && (!visible || panel.Find("id:tray.usage.requests").Text == "7")
	})
	// An idle read must also bypass the fixture's recent click.
	c.recordsChanged()
	f.m.WaitUntil(time.Second, func() bool {
		s := c.projection()
		return !s.refreshing && s.digest.Today.Requests == 5 && (!visible || panel.Find("id:tray.usage.requests").Text == "5")
	})
	if got := lookups.Load(); got != 0 {
		t.Fatalf("records-only refresh made %d quota lookups", got)
	}
}

// Wait for all callbacks queued before this barrier while pumping the graph.
func (f *nativeTrayFixture) drainWorker() {
	done := make(chan struct{})
	shell.Enqueue(func() { close(done) })
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

func TestNativeTrayReentrantReopen(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseStopped})
	c := f.a.tray
	panel := f.click(t)
	w := c.popoverWindow()
	for range 3 {
		shell.Enqueue(func() {
			c.open()
			// Reopen is ahead of the hidden notification in the FIFO.
			// The delayed notification must not clear the new presentation.
			c.reopen()
			w.Hide()
		})
		f.drainWorker()
		f.drainWorker()
		c.mu.Lock()
		presented := c.presented
		c.mu.Unlock()
		if !presented || len(f.armed) != 0 {
			t.Fatal("old hide retired the new presentation")
		}
		panel.BlurWindow()
		f.hidden(t)
		c.mu.Lock()
		presented = c.presented
		c.mu.Unlock()
		if presented {
			t.Fatal("hidden panel remained presented")
		}
		c.reopen()
		f.drainWorker()
	}
}

func TestNativeTrayForegroundHandoff(t *testing.T) {
	for _, end := range []string{"blur", "timeout", "reopen", "replace"} {
		t.Run(end, func(t *testing.T) {
			f := nativeTray(t, core.View{Phase: core.PhaseStopped})
			c := f.a.tray
			c.onMain = func(fn func()) { fn() }
			c.frontmostOtherApp = func() int { return 42 }
			c.returnForeground = func(pid int) bool { return pid == 42 }
			panel := f.click(t)
			first := c.popoverWindow()
			dismiss := func() {
				t.Helper()
				shell.Enqueue(c.dismiss)
				f.drainWorker()
				c.mu.Lock()
				defer c.mu.Unlock()
				if !c.handoff || !c.presented {
					t.Fatal("dismissal did not wait for foreground handoff")
				}
			}
			dismiss()
			f.clock.Advance(popoverHandoffTimeout - time.Millisecond)
			switch end {
			case "blur", "replace":
				panel.BlurWindow()
				destroy := f.hidden(t)
				if end == "replace" {
					f.run(destroy)
					f.m.WaitUntil(time.Second, func() bool {
						c.mu.Lock()
						defer c.mu.Unlock()
						return c.popover == nil
					})
				}
			}
			if end == "replace" || end == "reopen" {
				c.reopen()
				f.drainWorker()
				if (c.popoverWindow() == first) != (end == "reopen") {
					t.Fatal("unexpected surface after reopening")
				}
				// Even another pending handoff belongs to a different presentation.
				dismiss()
			}
			f.clock.Advance(time.Millisecond)
			f.drainWorker()
			if end == "timeout" {
				f.hidden(t)
			}
			wantVisible := end == "replace" || end == "reopen"
			f.run(func() {
				if c.popoverVisible() != wantVisible {
					t.Errorf("expected visible=%v after first timer", wantVisible)
				}
			})
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.presented != wantVisible || c.handoff != wantVisible || len(f.armed) != 0 {
				t.Fatalf("presented=%v handoff=%v extra hides=%d", c.presented, c.handoff, len(f.armed))
			}
		})
	}
}

func TestNativeTrayClipboardWritesFollowClickOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		url := "first"
		writes := make(chan string, 2)
		c := &trayController{
			view:           func() core.View { value := url; return core.View{InferenceURL: &value} },
			preferences:    func() prefs.Preferences { return prefs.Preferences{Locale: prefs.LocaleEn} },
			writeClipboard: func(value string) error { writes <- value; return nil },
			after:          func(time.Duration, func()) {},
		}
		first := c.prepareCopy()
		url = "second"
		second := c.prepareCopy()
		go second()
		synctest.Wait()
		if len(writes) != 0 {
			t.Fatal("second write overtook the first")
		}
		go first()
		synctest.Wait()
		if len(writes) != 2 || <-writes != "first" || <-writes != "second" {
			t.Fatal("clipboard did not retain the latest address")
		}
	})
}

func TestNativeTrayTitleFlashGeneration(t *testing.T) {
	if !mac {
		t.Skip("macOS tray title")
	}
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	c.writeClipboard = func(string) error { return nil }
	var timers []func()
	c.after = func(_ time.Duration, fn func()) { timers = append(timers, fn) }
	// Both clicks have the same expiry, so only the generation distinguishes them.
	for range 2 {
		if err := c.copyAddress(); err != nil {
			t.Fatal(err)
		}
	}
	timers[0]()
	f.m.Settle()
	if got := f.m.Tray("index:0").Title; got != prefs.T(prefs.LocaleEn, "host.tray.copied") {
		t.Fatalf("old timer restored title %q", got)
	}
	timers[1]()
	f.m.Settle()
	if got := f.m.Tray("index:0").Title; got != deref(c.model.Title) {
		t.Fatalf("title remained %q", got)
	}
}

func TestNativeTrayHideAndReopenPreservesInFlightRevoke(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	c := f.a.tray
	var deletes atomic.Int32
	started, release := make(chan struct{}, 1), make(chan struct{})
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch r.Method + " " + r.Path {
		case "GET " + control.RawAccessPath:
			return grantList(testGrant), nil
		case "DELETE " + control.RawAccessPath + "/" + testGrantID:
			deletes.Add(1)
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
				return control.Response{}, errors.New("revoke failed")
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		default:
			return control.Response{}, errors.New("unexpected request")
		}
	}}
	panel := f.click(t)
	const revoke = "id:tray.grant.0.revoke"
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") })
	panel.Press(revoke)
	f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
	panel.BlurWindow()
	f.hidden(t)
	f.clock.Advance(popoverReopenGuard)
	panel = f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") })
	if !panel.Find(revoke).Props.Disabled {
		t.Fatal("reopened panel allowed revoking a grant with an in-flight DELETE")
	}
	c.revokeGrant(testGrantID)
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("id:tray.grants.error") })
	if got := deletes.Load(); got != 1 {
		t.Fatalf("sent %d concurrent DELETEs across hide+reopen, want 1", got)
	}
}

func TestNativeTrayRevokeFailureBeforeCountChangeReadSurvives(t *testing.T) {
	var count atomic.Uint32
	count.Store(2)
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 2})
	c := f.a.tray
	url := testTrayURL
	c.view = func() core.View {
		return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load(), InferenceURL: &url}
	}
	releaseDelete := make(chan struct{})
	deleteStarted := make(chan struct{}, 1)
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch r.Method + " " + r.Path {
		case "GET " + control.RawAccessPath:
			if count.Load() == 2 {
				return grantList(testGrant, otherGrant), nil
			}
			return grantList(testGrant), nil
		case "DELETE " + control.RawAccessPath + "/" + testGrantID:
			select {
			case deleteStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseDelete:
				return control.Response{}, errors.New("revoke failed")
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		default:
			return control.Response{}, errors.New("unexpected request")
		}
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
	panel.Press("id:tray.grant.0.revoke")
	f.m.WaitUntil(time.Second, func() bool { return len(deleteStarted) == 1 })
	// Count drops to 1 and the DELETE fails BEFORE the replacement read starts.
	count.Store(1)
	close(releaseDelete)
	f.m.WaitUntil(time.Second, func() bool {
		c.mu.Lock()
		done := len(c.grants.revoking) == 0
		c.mu.Unlock()
		return done
	})
	c.refreshGrants(false)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") && !panel.Exists("text:Second") })
	failure := prefs.T(prefs.LocaleEn, "rawAccess.active.revokeFailed", "message", prefs.T(prefs.LocaleEn, "common.retry"))
	if !panel.Exists("id:tray.grants.error") || !panel.Exists("text:"+failure) {
		t.Fatal("replacement list discarded revoke failure for surviving grant")
	}
}

func TestNativeTrayGuardedPostPollRefreshRejectsStalePresentation(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	c := f.a.tray
	var reads atomic.Int32
	c.rawAccess.Core = grantCore{call: func(_ context.Context, r control.Request) (control.Response, error) {
		if reads.Add(1) <= 2 {
			return grantList(otherGrant), nil
		}
		return control.Response{}, errors.New("stale read must not happen")
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
	c.mu.Lock()
	staleCoreGen, stalePresentation := c.coreGeneration, c.presentation
	c.mu.Unlock()
	panel.BlurWindow()
	f.hidden(t)
	f.clock.Advance(popoverReopenGuard)
	panel = f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return reads.Load() == 2 && panel.Exists("text:Second") })
	if ok := c.refreshGrantsFor(false, staleCoreGen, stalePresentation, true); ok {
		t.Fatal("guarded refresh accepted a stale presentation generation")
	}
	if reads.Load() != 2 || !panel.Exists("text:Second") {
		t.Fatalf("stale guarded refresh ran extra read (%d) or cleared grants", reads.Load())
	}
}

func TestNativeTrayStrongerRefreshDuringLocalCollectionRuns(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady})
	c := f.a.tray
	p := c.preferences()
	p.Tray.Usage = prefs.TrayUsagePreferences{Today: true, SubscriptionWindows: true}
	c.preferences = func() prefs.Preferences { return p }
	var summaryReads, planLookups atomic.Int32
	firstStarted, releaseFirst := make(chan struct{}, 1), make(chan struct{})
	c.usageAPI.Caller = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		if strings.HasPrefix(r.Path, control.ServicesPath+"?") {
			return control.Response{Status: 200, Body: json.RawMessage(`{"items":[{"id":"svc_codex","name":"Codex","kind":"codex_subscription","enabled":true}],"next_cursor":null}`)}, nil
		}
		if strings.HasPrefix(r.Path, control.ServicesPath+"/svc_codex/usage") {
			planLookups.Add(1)
			return control.Response{Status: 200, Body: json.RawMessage("{}")}, nil
		}
		if summaryReads.Add(1) == 1 {
			select {
			case firstStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseFirst:
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		}
		return control.Response{Status: 200, Body: json.RawMessage(`{"requests":1,"input_tokens":1,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"cache_sample_input_tokens":0,"cache_sample_read_tokens":0,"failed":0}`)}, nil
	}}
	c.requestRefresh(true, planRefresh{kind: planReuse})
	f.m.WaitUntil(time.Second, func() bool { return len(firstStarted) == 1 })
	// Stronger policy arrives while local-only collection is still running.
	c.requestRefresh(true, planRefresh{kind: planForce})
	close(releaseFirst)
	f.m.WaitUntil(time.Second, func() bool { return planLookups.Load() == 1 })
	if summaryReads.Load() != 2 || planLookups.Load() != 1 {
		t.Fatalf("expected 2 summary reads and 1 forced plan lookup, got %d / %d", summaryReads.Load(), planLookups.Load())
	}
}

func TestNativeTrayReopenGETCannotResurrectRevokedGrant(t *testing.T) {
	f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
	c := f.a.tray
	var gets, deletes atomic.Int32
	deleteStarted, releaseDelete := make(chan struct{}, 1), make(chan struct{})
	secondGetStarted, releaseSecondGet := make(chan struct{}, 1), make(chan struct{})
	c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
		switch r.Method + " " + r.Path {
		case "GET " + control.RawAccessPath:
			if gets.Add(1) == 2 {
				select {
				case secondGetStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseSecondGet:
				case <-ctx.Done():
					return control.Response{}, ctx.Err()
				}
			}
			return grantList(testGrant), nil
		case "DELETE " + control.RawAccessPath + "/" + testGrantID:
			deletes.Add(1)
			select {
			case deleteStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseDelete:
				return control.Response{Status: 200, Body: json.RawMessage(testRevokedGrant)}, nil
			case <-ctx.Done():
				return control.Response{}, ctx.Err()
			}
		default:
			return control.Response{}, errors.New("unexpected request")
		}
	}}
	panel := f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") })
	panel.Press("id:tray.grant.0.revoke")
	f.m.WaitUntil(time.Second, func() bool { return len(deleteStarted) == 1 })
	panel.BlurWindow()
	f.hidden(t)
	f.clock.Advance(popoverReopenGuard)
	panel = f.click(t)
	f.m.WaitUntil(time.Second, func() bool { return len(secondGetStarted) == 1 })
	// Original DELETE succeeds before the reopened panel's GET returns a stale snapshot.
	close(releaseDelete)
	f.m.WaitUntil(time.Second, func() bool {
		c.mu.Lock()
		done := len(c.grants.revoking) == 0 && c.grants.revoked[testGrantID]
		c.mu.Unlock()
		return done
	})
	close(releaseSecondGet)
	f.m.WaitUntil(time.Second, func() bool {
		c.mu.Lock()
		done := c.grants.loaded
		c.mu.Unlock()
		return done
	})
	f.m.Settle()
	if panel.Exists("text:First") || panel.Exists("id:tray.grant.0.revoke") {
		t.Fatal("stale reopened GET resurrected a revoked grant")
	}
	c.revokeGrant(testGrantID)
	if got := deletes.Load(); got != 1 {
		t.Fatalf("sent %d DELETEs after resurrection attempt, want 1", got)
	}
}

func TestNativeTrayLateRevokeFailureDoesNotPolluteGoneGrant(t *testing.T) {
	t.Run("excluded_by_replacement", func(t *testing.T) {
		var count atomic.Uint32
		count.Store(2)
		f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 2})
		c := f.a.tray
		url := testTrayURL
		c.view = func() core.View {
			return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load(), InferenceURL: &url}
		}
		deleteStarted, releaseDelete := make(chan struct{}, 1), make(chan struct{})
		c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
			switch r.Method + " " + r.Path {
			case "GET " + control.RawAccessPath:
				if count.Load() == 2 {
					return grantList(testGrant, otherGrant), nil
				}
				return grantList(otherGrant), nil
			case "DELETE " + control.RawAccessPath + "/" + testGrantID:
				select {
				case deleteStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseDelete:
					return control.Response{}, errors.New("late failure")
				case <-ctx.Done():
					return control.Response{}, ctx.Err()
				}
			default:
				return control.Response{}, errors.New("unexpected request")
			}
		}}
		panel := f.click(t)
		f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
		panel.Press("id:tray.grant.0.revoke")
		f.m.WaitUntil(time.Second, func() bool { return len(deleteStarted) == 1 })
		count.Store(1)
		c.refreshGrants(false)
		f.m.WaitUntil(time.Second, func() bool { return !panel.Exists("text:First") && panel.Exists("text:Second") })
		close(releaseDelete)
		f.m.WaitUntil(time.Second, func() bool {
			c.mu.Lock()
			done := len(c.grants.revoking) == 0
			c.mu.Unlock()
			return done
		})
		f.m.Settle()
		c.mu.Lock()
		errKey := c.grants.errorKey()
		c.mu.Unlock()
		if errKey != "" || panel.Exists("id:tray.grants.error") {
			t.Fatalf("late revoke failure polluted replacement list: errKey=%q", errKey)
		}
	})

	t.Run("count_reached_zero", func(t *testing.T) {
		var count atomic.Uint32
		count.Store(1)
		f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 1})
		c := f.a.tray
		url := testTrayURL
		c.view = func() core.View {
			return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load(), InferenceURL: &url}
		}
		deleteStarted, releaseDelete := make(chan struct{}, 1), make(chan struct{})
		var gets atomic.Int32
		c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
			switch r.Method + " " + r.Path {
			case "GET " + control.RawAccessPath:
				if gets.Add(1) == 1 {
					return grantList(testGrant), nil
				}
				return grantList(otherGrant), nil
			case "DELETE " + control.RawAccessPath + "/" + testGrantID:
				select {
				case deleteStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseDelete:
					return control.Response{}, errors.New("late failure")
				case <-ctx.Done():
					return control.Response{}, ctx.Err()
				}
			default:
				return control.Response{}, errors.New("unexpected request")
			}
		}}
		panel := f.click(t)
		f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:First") })
		panel.Press("id:tray.grant.0.revoke")
		f.m.WaitUntil(time.Second, func() bool { return len(deleteStarted) == 1 })
		count.Store(0)
		close(releaseDelete)
		f.m.WaitUntil(time.Second, func() bool {
			c.mu.Lock()
			done := len(c.grants.revoking) == 0
			c.mu.Unlock()
			return done
		})
		count.Store(1)
		c.refreshGrants(true)
		f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
		c.mu.Lock()
		errKey := c.grants.errorKey()
		c.mu.Unlock()
		if errKey != "" || panel.Exists("id:tray.grants.error") {
			t.Fatalf("late revoke failure survived count=0: errKey=%q", errKey)
		}
	})

	t.Run("excluded_then_hide_reopen", func(t *testing.T) {
		var count atomic.Uint32
		count.Store(2)
		f := nativeTray(t, core.View{Phase: core.PhaseReady, ActiveRawGrants: 2})
		c := f.a.tray
		url := testTrayURL
		c.view = func() core.View {
			return core.View{Phase: core.PhaseReady, ActiveRawGrants: count.Load(), InferenceURL: &url}
		}
		var gets atomic.Int32
		deleteStarted, releaseDelete := make(chan struct{}, 1), make(chan struct{})
		reopenGetStarted, releaseReopenGet := make(chan struct{}, 1), make(chan struct{})
		var deleteCtx atomic.Pointer[context.Context]
		c.rawAccess.Core = grantCore{call: func(ctx context.Context, r control.Request) (control.Response, error) {
			switch r.Method + " " + r.Path {
			case "GET " + control.RawAccessPath:
				switch gets.Add(1) {
				case 1:
					return grantList(testGrant, otherGrant), nil
				case 2:
					return grantList(otherGrant), nil
				default:
					select {
					case reopenGetStarted <- struct{}{}:
					default:
					}
					select {
					case <-releaseReopenGet:
						return grantList(otherGrant), nil
					case <-ctx.Done():
						return control.Response{}, ctx.Err()
					}
				}
			case "DELETE " + control.RawAccessPath + "/" + testGrantID:
				deleteCtx.Store(&ctx)
				select {
				case deleteStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseDelete:
					return control.Response{}, errors.New("late failure")
				case <-ctx.Done():
					return control.Response{}, ctx.Err()
				}
			default:
				return control.Response{}, errors.New("unexpected request")
			}
		}}
		panel := f.click(t)
		f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
		panel.Press("id:tray.grant.0.revoke")
		f.m.WaitUntil(time.Second, func() bool { return len(deleteStarted) == 1 })
		// Step 2: replacement GET excludes testGrant while DELETE is pending.
		count.Store(1)
		c.refreshGrants(false)
		f.m.WaitUntil(time.Second, func() bool { return !panel.Exists("text:First") && panel.Exists("text:Second") })
		// Step 3: hide and reopen resets loaded before the reopened GET finishes.
		panel.BlurWindow()
		f.hidden(t)
		f.clock.Advance(popoverReopenGuard)
		panel = f.click(t)
		f.m.WaitUntil(time.Second, func() bool { return len(reopenGetStarted) == 1 })
		// Step 4: DELETE fails BEFORE the reopened GET completes.
		close(releaseDelete)
		f.m.WaitUntil(time.Second, func() bool {
			ctx := deleteCtx.Load()
			return ctx != nil && (*ctx).Err() != nil
		})
		f.m.Settle()
		c.mu.Lock()
		errKey := c.grants.errorKey()
		c.mu.Unlock()
		if errKey != "" || panel.Exists("id:tray.grants.error") {
			t.Fatalf("late revoke failure resurrected after exclusion+reopen: errKey=%q", errKey)
		}
		close(releaseReopenGet)
		f.m.WaitUntil(time.Second, func() bool { return panel.Exists("text:Second") })
		if panel.Exists("id:tray.grants.error") {
			t.Fatal("spurious revoke error remained after reopened GET completed")
		}
	})
}
