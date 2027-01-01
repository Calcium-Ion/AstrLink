package traypanel

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

var fixed = time.Date(2026, 1, 1, 23, 59, 30, 0, time.Local)

type fixture struct {
	*nsgotest.App
	update func(*Model)
	reset  func()
	log    []string
}

func env(dark bool) core.Environment {
	return core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Dark: dark, FontScale: 1}
}

func start(t *testing.T, m *Model) *fixture {
	t.Helper()
	// Keep the initial snapshot immutable when tests prepare the next projection.
	initial := *m
	f := &fixture{}
	record := func(name string) func() { return func() { f.log = append(f.log, name) } }
	actions := Actions{OpenMain: record("open"), OpenSettings: record("settings"), Close: record("close"), Quit: record("quit"), Refresh: record("refresh"), CopyURL: record("copy"),
		StartCore: record("start"), RestartCore: record("restart"), StopCore: record("stop"), OpenFailures: record("failures"), OpenPrivacy: record("privacy"),
		OpenACPActivity: record("activity"), OpenACPChanges: record("changes"), OpenRawAccess: record("raw"),
		OpenCredentialApproval: func(id string) { record("cred_open:" + id)() }, DenyCredentialApproval: func(id string) { record("cred_deny:" + id)() },
		RevokeRawGrant: func(id string) { record("revoke:" + id)() }}
	f.App = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, &initial, actions, func(update func(*Model), reset func()) { f.update, f.reset = update, reset })
	}, nsgotest.Size(360, 720), nsgotest.Environment(env(false)), nsgotest.WallTime(fixed))
	return f
}

func (f *fixture) set(m Model) { f.update(&m); f.Settle() }
func (f *fixture) check(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(f.log, want) {
		t.Fatalf("actions %v, want %v", f.log, want)
	}
	f.log = nil
}

func plans(n int) []PlanService {
	var plans []PlanService
	for i := range n {
		if i%6 == 0 {
			plans = append(plans, PlanService{ID: "s" + strconv.Itoa(i/6), Name: "Demo", Provider: "codex_subscription"})
		}
		s := &plans[i/6]
		s.Windows = append(s.Windows, PlanWindow{ID: "w" + strconv.Itoa(i%6), Label: "5 hours", Percent: 62, Tone: TonePositive})
	}
	return plans
}

func ready() Model {
	return Model{Locale: prefs.LocaleEn, Phase: PhaseReady, ShowControls: true, CanStop: true, ShowCopy: true, Address: "localhost:9800", FullURL: "http://localhost:9800/", DigestAt: &fixed,
		ShowUsage: true, Usage: &UsageSummary{Requests: "1,020", TotalTokens: "8.4K", Cost: "$0.84", FailedCount: "2", FailedClickable: true, Details: []DetailRow{{"cache", "Cache hit rate", "23%", TonePositive}}},
		ShowPrivacy: true, Privacy: &PrivacySummary{ProtectedCount: 5, BlockedCount: 2, FlaggedCount: 3, FailOpenCount: 1, Kinds: []KindCount{{"Email", 1}, {"Phone", 5}, {"IP", 2}, {"Token", 1}}},
	}
}

func TestTrayRefreshKeepsFocusAndIgnoresRepeatPresses(t *testing.T) {
	m := ready()
	f := start(t, &m)
	const id = "id:tray.refresh"
	f.Focus(id)
	m.Refreshing = true
	f.set(m)
	if b := f.Find(id); !b.Focused || !b.Props.Busy || b.Props.Disabled {
		t.Fatal("busy refresh should stay focused")
	}
	f.Key("Enter")
	f.check(t)
	m.Refreshing = false
	f.set(m)
	f.Key("Enter")
	f.check(t, "refresh")
	m.Refreshing = true
	f.set(m)
	f.Press(id)
	f.check(t)
}

func TestSmallViewport(t *testing.T) {
	m := ready()
	m.MaxWidth, m.MaxHeight = 300, 320
	m.Plans = plans(12)
	m.ShowPlans = true
	f := start(t, &m)
	header, footer := f.Find("id:tray.header").Bounds(), f.Find("id:tray.footer").Bounds()
	s := f.Find("id:tray.scroll")
	if s.Content.Height <= s.Frame.Size.Height || footer.Origin.Y+footer.Size.Height > 320 || s.Frame.Size.Height < 192 {
		t.Fatal("unbounded viewport")
	}
	f.Scroll("id:tray.scroll", 700)
	if f.Find("id:tray.scroll").Offset.Y <= 0 || f.Find("id:tray.header").Bounds() != header || f.Find("id:tray.footer").Bounds() != footer {
		t.Fatal("chrome moved")
	}
	f.Press("id:tray.plans.toggle")
	f.FindMounted("id:tray.plan.s1.w5")
	f.Press("id:tray.quit")
	f.check(t, "quit")
}

func TestOpenMainLabelFitsCompactToolbar(t *testing.T) {
	for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
		t.Run(string(locale), func(t *testing.T) {
			m := ready()
			m.Locale, m.MaxWidth, m.MaxHeight = locale, 300, 320
			f := start(t, &m)
			label := prefs.T(locale, "tray.open")
			button := f.Find("id:tray.open")
			text := f.Find("text:" + label)
			if button.Props.Label != label || text.Parent != button || text.Frame.Size.Width <= 0 {
				t.Fatal(f.Dump())
			}
			right := core.Points(0)
			for _, id := range []string{"open", "settings", "quotas", "refresh", "close"} {
				b := f.Find("id:tray." + id).Bounds()
				if b.Origin.X < right || b.Origin.X+b.Size.Width > 300 || b.Size.Height != 28 {
					t.Fatal(f.Dump())
				}
				right = b.Origin.X + b.Size.Width
			}
			f.Press("id:tray.open")
			f.check(t, "open")
		})
	}
}

func TestPhases(t *testing.T) {
	for _, l := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
		for _, dark := range []bool{true, false} {
			for _, phase := range []Phase{PhaseReady, PhaseStarting, PhaseStopping, PhaseStopped, PhaseExited, PhaseError, PhaseUnavailable} {
				t.Run(fmt.Sprintf("%s/%t/%s", l, dark, phase), func(t *testing.T) {
					m := ready()
					m.Locale, m.Phase = l, phase
					m.ThemePref = prefs.ThemeLight
					if dark {
						m.ThemePref = prefs.ThemeDark
					}
					m.CanStart = phase == PhaseStopped || phase == PhaseExited || phase == PhaseError
					m.Busy = phase == PhaseStarting || phase == PhaseStopping
					p := nativeui.Theme(dark)
					key, dot := "tray.status."+string(phase), p.MutedForeground
					switch phase {
					case PhaseReady:
						dot = p.Positive
						m.ACPPending = ACPPending{1, 2}
						m.ShowPlans = true
						m.Plans = plans(2)
					case PhaseStarting, PhaseStopping:
						dot = p.Warning
					case PhaseExited, PhaseError:
						key, dot = "tray.status.failed", p.Danger
						m.ErrorText = strings.Repeat("error", 100)
					}
					f := start(t, &m)
					if !prefs.HasKey(l, key) || f.Find("id:tray.status").Text != prefs.T(l, key) || f.Find("id:tray.status.dot").Style.Background != dot {
						t.Fatal(f.Dump())
					}
					if f.Exists("id:tray.usage") != (phase == PhaseReady) {
						t.Fatal(f.Dump())
					}
					if m.ErrorText != "" && f.Find("id:tray.error").MaxLines != 2 {
						t.Error("missing line clamp")
					}
					if m.Busy && !f.Find("id:tray.core.restart").Props.Disabled {
						t.Error("busy restart enabled")
					}
					if m.CanStart {
						f.Press("id:tray.core.start")
						f.check(t, "start")
					}
					for _, id := range []string{"open", "settings", "close", "quit"} {
						f.Find("id:tray." + id)
					}
					checkLabels(t, f.Find("id:tray.root"))
				})
			}
		}
	}
}

func checkLabels(t *testing.T, v *nsgotest.View) {
	t.Helper()
	for _, text := range []string{v.Text, v.Props.Label, v.Props.Value.Text} {
		if strings.Contains(text, "{{") {
			t.Fatalf("unresolved %q", text)
		}
		for _, prefix := range []string{"tray.", "common.", "rawAccess.", "acpRelay.", "privacyStats.", "usage."} {
			if strings.Contains(text, prefix) {
				t.Fatalf("missing key in %q", text)
			}
		}
	}
	for _, child := range v.Children {
		checkLabels(t, child)
	}
}

func TestActionsAndReactiveAppearance(t *testing.T) {
	m := ready()
	f := start(t, &m)
	root := f.Find("id:tray.root").ID
	for _, id := range []string{"open", "settings", "refresh", "copy", "core.stop", "core.restart", "close", "quit"} {
		f.Press("id:tray." + id)
	}
	f.Key("Escape")
	f.check(t, "open", "settings", "refresh", "copy", "stop", "restart", "close", "quit", "close")
	f.Focus("id:tray.copy")
	m.CopyFeedback = "Copied"
	f.set(m)
	if !f.Find("id:tray.copy").Focused {
		t.Fatal("lost keyboard focus after copy")
	}
	f.SetEnvironment(env(true))
	if f.Find("id:tray.root").Style.Background != nativeui.Theme(true).Popover {
		t.Fatal("did not follow system")
	}
	m.Locale = prefs.LocaleJa
	m.ThemePref = prefs.ThemeLight
	m.CopyFeedback = prefs.T(m.Locale, "tray.copied")
	m.Refreshing = true
	f.set(m)
	if f.Find("id:tray.copy.feedback").Text != m.CopyFeedback ||
		!f.Find("id:tray.refresh").Props.Busy ||
		f.Find("id:tray.settings").Props.Label != prefs.T(m.Locale, "tray.settings") ||
		f.Find("id:tray.root").Style.Background != nativeui.Theme(false).Popover {
		t.Fatal(f.Dump())
	}
	m.CopyFeedback = ""
	m.CopyError = prefs.T(m.Locale, "tray.copyFailed")
	m.ThemePref = prefs.ThemeDark
	m.UseMaterial = true
	m.Address = ""
	f.SetEnvironment(env(false))
	f.set(m)
	if f.Find("id:tray.copy.feedback").Text != m.CopyError ||
		!f.Find("id:tray.copy").Props.Disabled ||
		f.Find("id:tray.root").Style.Background != nativeui.Theme(true).CardTranslucent {
		t.Fatal(f.Dump())
	}
	m.ShowCopy, m.ShowControls, m.ShowUsage, m.ShowPrivacy = false, false, false, false
	m.Phase = PhaseStopped
	m.Locale = prefs.LocaleZhCN
	f.set(m)
	if f.Find("id:tray.root").ID != root ||
		f.Exists("id:tray.copy") ||
		f.Exists("id:tray.core.restart") ||
		f.Exists("id:tray.usage") ||
		f.Exists("id:tray.privacy") {
		t.Fatal(f.Dump())
	}
	if f.Find("id:tray.root").Frame.Size.Height > 240 {
		t.Fatalf("sparse panel did not shrink: %s", f.Dump())
	}
}

func TestUsageAndPrivacy(t *testing.T) {
	m := ready()
	d := fixed.Add(-30 * time.Second)
	m.DigestAt = &d
	hours := make([]HourBucket, 24)
	for i := range hours {
		hours[i] = HourBucket{Hour: i}
	}
	hours[0].Requests, hours[23].Requests = 2000, 1
	m.Usage.HasHours = true
	m.Usage.Hours = hours
	f := start(t, &m)
	for i := range hours {
		f.Find("id:tray.hour." + strconv.Itoa(i))
	}
	if f.Find("id:tray.usage.requests").Text != "1,020" ||
		f.Find("id:tray.usage.tokens").Text != "8.4K" ||
		f.Find("id:tray.usage.cost").Text != "$0.84" ||
		f.Find("id:tray.privacy.kinds").Text != "Phone 5 · IP 2 · Email 1 · +1 more" ||
		m.Privacy.Kinds[0].Label != "Email" {
		t.Fatal(f.Dump())
	}
	f.Press("id:tray.usage.failures")
	f.Press("id:tray.privacy.open")
	f.check(t, "failures", "privacy")
	p := nativeui.Theme(false)
	bar := func(id string) *nsgotest.View { return f.Find("id:tray.hour." + id).Children[0] }
	if bar("23").Style.Background != p.ChartBar ||
		bar("1").Frame.Size.Height != 1 ||
		bar("0").Frame.Size.Height != 32 ||
		bar("23").Frame.Size.Height < 4 ||
		f.Find("id:tray.hour.0").Props.Label != "00:00 · 2K" {
		t.Fatal(f.Dump())
	}
	f.Hover("id:tray.hour.0")
	if bar("23").Style.Opacity >= 1 {
		t.Error("no hover feedback")
	}
	f.Advance(30 * time.Second)
	if bar("0").Style.Background != p.ChartBar || f.Find("id:tray.updated").Text != "Updated 1 min ago" {
		t.Fatal(f.Dump())
	}
	m.Usage = nil
	m.Privacy = &PrivacySummary{Clean: true}
	f.set(m)
	f.Find("text:Reading usage…")
	f.Find("text:Nothing private found today")
	if f.Exists("id:tray.usage.chart") {
		t.Error("stale chart")
	}
	m.Usage = &UsageSummary{HasHours: true, Hours: make([]HourBucket, 24)}
	m.Privacy = &PrivacySummary{ModeLabel: "Off. Requests go out as written", FailOpenCount: 2}
	f.set(m)
	f.Find("text:No calls yet today")
	if f.Exists("id:tray.usage.chart") || strings.Contains(f.Dump(), "checks failed") {
		t.Fatal(f.Dump())
	}
}

func TestPlans(t *testing.T) {
	m := Model{Locale: prefs.LocaleEn, Phase: PhaseReady, ShowPlans: true, Plans: plans(12)}
	reset := fixed.Add(80 * time.Second)
	m.Plans[1].Windows[5] = PlanWindow{ID: "w5", Label: "Weekly", Percent: 100, Tone: ToneDanger, ResetAt: &reset}
	f := start(t, &m)
	if len(f.QueryMounted("id:tray.plan.s1.w4")) != 0 || f.Exists("text:Resets") {
		t.Fatal("fold did not hide reset")
	}
	f.Find("id:tray.plan.s1.w3")
	f.Focus("id:tray.plans.toggle")
	f.Key("Space")
	if !f.Find("id:tray.plans.toggle").Focused {
		t.Fatal("toggle lost focus")
	}
	last := f.Find("id:tray.plan.s1.w5")
	if last.Props.Value.Now != 100 ||
		!strings.Contains(last.Props.Value.Text, "Usage limit reached") ||
		last.Children[0].Children[0].Style.Background != nativeui.Theme(false).Danger ||
		f.Find("id:tray.plan.s1.w5.reset").Text != "in 1m" ||
		f.Find("id:tray.plan.s0.w0.reset").Text != "—" {
		t.Fatal(f.Dump())
	}
	f.Advance(30 * time.Second)
	if f.Find("id:tray.plan.s1.w5.reset").Text != "Soon" {
		t.Fatal(f.Dump())
	}
	m.QuotaRemainingMode = true
	m.Plans = plans(12)
	m.Plans[1].Windows[5].Percent = 0
	f.set(m)
	f.Find("text:Left")
	if f.Find("id:tray.plan.s1.w5").Props.Value.Text != "0% remaining" {
		t.Fatal(f.Dump())
	}
	f.Press("id:tray.plans.toggle")
	if f.Exists("id:tray.plan.s1.w5") {
		t.Fatal("did not collapse")
	}
	f.Press("id:tray.plans.toggle")
	f.reset()
	f.Settle()
	if f.Exists("id:tray.plan.s1.w5") {
		t.Fatal("did not reset")
	}
	m.Plans = plans(10)
	f.set(m)
	if f.Exists("id:tray.plans.toggle") {
		t.Fatal("unexpected toggle at 10")
	}
	for _, provider := range []string{"codex", "grok", "claude", "copilot", "opencode", "antigravity", "kimi", "zhipu", "minimax"} {
		if serviceIcons()[provider] == nil {
			t.Errorf("missing mark for %s", provider)
		}
	}
}

func TestGrantsAndACP(t *testing.T) {
	expiry := fixed.Add(2 * time.Second)
	m := Model{Locale: prefs.LocaleEn, Phase: PhaseReady, RawGrants: []RawGrant{{ID: "secret", ScopeLabel: "All requests", ExpiresAt: &expiry}, {ID: "other", ClientName: "Agent", ScopeLabel: "This request", Revoking: true}},
		Notices: []Notice{{ID: "pending", Text: "Pending", ActionTarget: "raw_access", Tone: ToneWarning}, {ID: "password", Text: "Setup", ActionTarget: "open", Tone: ToneWarning}, {ID: "observer", Text: "Observed", Tone: TonePrimary}}}
	f := start(t, &m)
	f.Press("id:tray.raw.open")
	f.Press("id:tray.notice.password")
	f.Press("id:tray.grant.0.revoke")
	if !f.Find("id:tray.grant.1.revoke").Props.Disabled ||
		f.Find("id:tray.grant.0.expires").Text != "All requests · 0:02 left" ||
		strings.Contains(f.Dump(), "secret") {
		t.Fatal(f.Dump())
	}
	f.check(t, "raw", "open", "revoke:secret")
	f.Advance(time.Second)
	if f.Find("id:tray.grant.0.expires").Text != "All requests · 0:01 left" {
		t.Fatal(f.Dump())
	}
	f.Advance(time.Second)
	if f.Exists("id:tray.grant.1.revoke") || !f.Find("id:tray.grant.0.revoke").Props.Disabled {
		t.Fatal(f.Dump())
	}
	m.RawGrants = nil
	m.RawGrantsError = "Unable to revoke"
	for _, pending := range []ACPPending{{1, 0}, {0, 1}, {2, 1}, {0, 0}} {
		m.ACPPending = pending
		f.set(m)
		if f.Exists("id:tray.grants") ||
			!f.Exists("id:tray.grants.error") ||
			f.Exists("id:tray.acp.activity") != (pending.TurnCount > 0) ||
			f.Exists("id:tray.acp.changes") != (pending.ConfigCount > 0) {
			t.Fatal(f.Dump())
		}
		if pending.TurnCount > 0 {
			f.Press("id:tray.acp.activity")
		}
		if pending.ConfigCount > 0 {
			f.Press("id:tray.acp.changes")
		}
	}
	f.check(t, "activity", "changes", "activity", "changes")
	m.Phase = PhaseStopped
	m.ACPPending = ACPPending{1, 1}
	f.set(m)
	if f.Exists("id:tray.acp.activity") || f.Exists("id:tray.acp.changes") {
		t.Fatal("stale ACP pending")
	}
}

func TestPendingCredentialCard(t *testing.T) {
	expiry := fixed.Add(95 * time.Second)
	m := Model{
		Locale: prefs.LocaleEn, Phase: PhaseStopped,
		PendingCredential: &PendingCredential{ID: "req1", Agent: "Claude Code", Host: "api.stripe.com", Scheme: "bearer", ExpiresAt: &expiry},
	}
	f := start(t, &m)
	if !f.Exists("id:tray.credential.pending") || !f.Exists("text:Claude Code → api.stripe.com") ||
		f.Find("id:tray.credential.timer").Text != "1:35" {
		t.Fatal(f.Dump())
	}
	f.Advance(time.Second)
	if f.Find("id:tray.credential.timer").Text != "1:34" {
		t.Fatal("tray credential countdown did not tick")
	}
	f.Press("id:tray.credential.open")
	f.Press("id:tray.credential.deny")
	f.check(t, "cred_open:req1", "cred_deny:req1")
	m.PendingCredential = nil
	f.set(m)
	if f.Exists("id:tray.credential.pending") {
		t.Fatal("pending credential card did not clear")
	}
}

func TestRemoteCredentialCardUsesDisplayedID(t *testing.T) {
	m := Model{Locale: prefs.LocaleEn, Phase: PhaseStopped, PendingCredential: &PendingCredential{
		ID: "one", RemoteDeviceName: "Build Mac", RemoteDeviceRole: "follower",
		Agent: "private agent", Host: "/private/path",
	}}
	f := start(t, &m)
	for _, id := range []string{"one", "two"} {
		if !f.Exists("text:"+prefs.T(m.Locale, "tray.remoteCredentialPendingTitle", "device", "Build Mac")) ||
			!f.Exists("text:"+prefs.T(m.Locale, "tray.remoteCredentialPendingSummary", "device", "Build Mac")) ||
			strings.Contains(f.Dump(), "private agent") || strings.Contains(f.Dump(), "/private/path") {
			t.Fatal("unsafe remote tray summary")
		}
		f.Press("id:tray.credential.open")
		f.Press("id:tray.credential.deny")
		f.check(t, "cred_open:"+id, "cred_deny:"+id)
		next := *m.PendingCredential
		next.ID = "two"
		m.PendingCredential = &next
		f.set(m)
	}
}

func TestFittedPanelLifetime(t *testing.T) {
	for _, size := range []core.Size{{Width: 1280, Height: 720}, {Width: 1024, Height: 600}, {Width: 300, Height: 320}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) { checkFittedPanel(t, size) })
	}
}

func checkFittedPanel(t *testing.T, size core.Size) {
	var w *desktop.Window
	var update func(*Model)
	m := Model{Locale: prefs.LocaleEn, Phase: PhaseReady, DigestAt: &fixed, MaxHeight: float64(size.Height), MaxWidth: float64(size.Width)}
	environment := env(false)
	bounds := core.Bounds{Size: size}
	environment.Displays = []core.DisplayInfo{{ID: "main", Frame: bounds, VisibleFrame: bounds, Main: true, Scale: 1}}
	app := nsgotest.StartApp(t, func(cx *core.Scope) {
		cx.SetMainView(func(*core.Scope) core.Node { return core.View{} })
		w = desktop.OpenPanel(cx, desktop.PanelOptions{Width: 360, Height: 720, FitContent: true}, func(cx *core.Scope) core.Node {
			return Mount(cx, &m, Actions{}, func(push func(*Model), reset func()) { update = push })
		})
	}, nsgotest.Environment(environment), nsgotest.WallTime(fixed))
	frame := func() core.WindowFrame {
		var got core.WindowFrame
		app.Post(func() { got = w.Frame() })
		app.Settle()
		return got
	}
	show := func() {
		app.Post(func() {
			if err := w.ShowAt(core.Bounds{Origin: core.Point{X: size.Width / 2}, Size: core.Size{Width: 20, Height: 20}}, core.PlaceBottom, core.AlignEnd); err != nil {
				t.Error(err)
			}
		})
		app.Settle()
	}
	show()
	surface := app.Surface("index:1")
	small := frame()
	dense := ready()
	dense.MaxHeight, dense.MaxWidth = m.MaxHeight, m.MaxWidth
	dense.ShowPlans = true
	dense.Plans = plans(48)
	update(&dense)
	app.Settle()
	large := frame()
	viewport := surface.Find("id:tray.scroll")
	t.Logf("sparse %v dense %v scroll %v content %v", small, large, viewport.Bounds(), viewport.Content)
	if small.Height >= large.Height ||
		large.Height != size.Height ||
		large.Width != min(size.Width, 360) ||
		viewport.Frame.Size.Height < size.Height*.6 ||
		viewport.Content.Height <= viewport.Frame.Size.Height {
		t.Fatal("bad fit")
	}
	update(&m)
	app.Settle()
	if shrunk := frame(); shrunk.Height != small.Height {
		t.Fatalf("did not shrink back: %v", shrunk)
	}
	app.Post(w.Hide)
	app.Settle()
	app.Advance(2 * time.Minute)
	if got := surface.FindMounted("id:tray.updated").Text; got != "Updated just now" {
		t.Fatalf("timer ticked while hidden: %s", got)
	}
	show()
	if got := surface.Find("id:tray.updated").Text; got != "Updated 2 min ago" {
		t.Fatalf("stale age on show: %s", got)
	}
}

func TestCompactRounding(t *testing.T) {
	for n, want := range map[int64]string{1250: "1.3K", 1750: "1.8K", 2250000: "2.3M", 1000: "1K", 1150: "1.1K"} {
		if got := nativeui.FormatCompact(n); got != want {
			t.Errorf("FormatCompact(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestRefreshPreservesKeyboardFocus(t *testing.T) {
	snapshot := func() Model {
		m := ready()
		expiry := fixed.Add(time.Minute)
		m.RawGrants = []RawGrant{{ID: "secret", ClientName: "Agent", ExpiresAt: &expiry}}
		m.ACPPending.TurnCount = 1
		m.Notices = []Notice{{ID: "pending", Text: "Pending", ActionTarget: "raw_access"}}
		return m
	}
	for _, id := range []string{"grant.0.revoke", "acp.activity", "usage.failures", "raw.open", "privacy.open", "refresh", "open", "settings", "copy", "quit"} {
		t.Run(id, func(t *testing.T) {
			m := snapshot()
			f := start(t, &m)
			selector := "id:tray." + id
			f.Focus(selector)
			original := f.Find(selector).ID
			check := func(step string) {
				t.Helper()
				if b := f.Find(selector); b.ID != original || !b.Focused {
					t.Fatalf("%s: %s changed from %v to %v, focused=%v", step, id, original, b.ID, b.Focused)
				}
			}
			check("initial")
			f.set(snapshot())
			check("identical projection")
			f.Advance(time.Second)
			check("countdown tick")
			if text := f.Find("id:tray.grant.0.expires").Text; text != "0:59 left" {
				t.Fatalf("countdown stalled: %s", text)
			}
			next := snapshot()
			digest := fixed.Add(time.Second)
			next.DigestAt = &digest
			next.StatusText = "Online"
			next.ShowPlans, next.Plans = true, plans(1)
			next.Usage.Requests, next.Usage.TotalTokens, next.Usage.FailedCount = "1,021", "9K", "3"
			next.Usage.Cost = ""
			next.Usage.Details[0].Value = "24%"
			next.Usage.HasHours = true
			for hour := range 24 {
				next.Usage.Hours = append(next.Usage.Hours, HourBucket{Hour: hour, Requests: 1})
			}
			f.set(next)
			check("usage totals, failures, details and hours changed")
			f.Find(`text:"3 failed"`)
			f.Find("text:24%")
			if f.Find("id:tray.usage.requests").Text != "1,021" || f.Find("id:tray.usage.tokens").Text != "9K" ||
				f.Find("id:tray.usage.failures").Props.Label != "3 failed today. View in request records" || f.Exists("id:tray.usage.cost") || !f.Exists("id:tray.usage.chart") {
				t.Fatal(f.Dump())
			}

			next.Privacy = &PrivacySummary{ProtectedCount: 7, BlockedCount: 4, FlaggedCount: 5, ModeLabel: "Active", Kinds: []KindCount{{"Email", 7}}}
			f.set(next)
			check("privacy counts, kinds and inline status changed")
			f.Find("text:Active")
			f.Find("text:Email 7")
			next.Privacy = &PrivacySummary{ModeLabel: strings.Repeat("Long status ", 8)}
			f.set(next)
			check("privacy status moved below header")

			raw := next.Notices[0]
			for _, text := range []string{"Observed", "Observed raw"} {
				next.Notices = []Notice{{ID: "observer", Text: text}, raw}
				f.set(next)
				check("observer added or changed")
				f.Find("text:" + text)
			}
			next.Notices = []Notice{raw}
			f.set(next)
			check("observer removed")
			raw.Text = "Pending requests"
			next.Notices = []Notice{raw}
			f.set(next)
			check("pending text changed")
			if f.Find("id:tray.raw.open").Props.Label != raw.Text {
				t.Fatal("stale raw access label")
			}

			raw.ActionLabel, raw.Tone = "Review", ToneWarning
			next.Notices = []Notice{raw}
			next.ErrorText = "Refresh failed"
			f.set(next)
			check("action label and error added")
			f.Find("text:Review")
			if f.Find("id:tray.raw.open").Props.Label != "Review" {
				t.Fatal("stale raw access action label")
			}

			next.ACPPending = ACPPending{TurnCount: 3, ConfigCount: 2}
			f.set(next)
			check("ACP turns and changes increased")
			f.Find("id:tray.acp.changes")
			f.Find("text:ACP Link · 3 need approval")
			f.Find("text:ACP Link · 2 need approval")
			next.RawGrants = append(next.RawGrants, RawGrant{ID: "other", ClientName: "Agent 2"})
			f.set(next)
			check("other data changed")
			f.Advance(4 * time.Second)
			check("next refresh interval")
		})
	}
}

func TestRevokeLabelDoesNotExposeTokens(t *testing.T) {
	for _, name := range []string{"grant_private", "client raw_12345", "0123456789abcdef0123456789abcdef"} {
		m := Model{Locale: prefs.LocaleEn, Phase: PhaseReady, RawGrants: []RawGrant{{ID: "secret", ClientName: name}}}
		f := start(t, &m)
		if got := f.Find("id:tray.grant.0.revoke").Props.Label; !strings.Contains(got, "Revoke") || strings.Contains(got, name) || strings.Contains(got, "secret") {
			t.Errorf("unsafe revoke label %q", got)
		}
	}
}

func TestRevokeFollowsGrantAfterEarlierExpiry(t *testing.T) {
	expiry := fixed.Add(time.Second)
	m := Model{Phase: PhaseReady, RawGrants: []RawGrant{{ID: "first", ExpiresAt: &expiry}, {ID: "second"}}}
	f := start(t, &m)
	f.Focus("id:tray.grant.1.revoke")
	original := f.Find("id:tray.grant.1.revoke").ID
	f.Advance(time.Second)
	if b := f.Find("id:tray.grant.0.revoke"); !b.Focused || b.ID != original || b.Props.Label != "Revoke · 1" {
		t.Fatal("focused revoke action did not follow its grant")
	}
	f.Key("Enter")
	f.check(t, "revoke:second")
}
