package rawapproval

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
)

var start = time.Date(2026, 8, 9, 10, 0, 0, 0, time.UTC)

func pending() Model {
	return Model{Locale: prefs.LocaleEn, Loaded: true, Pending: 2, ItemGen: 5, Grant: raw.Grant{ID: "rawgrant_0123456789abcdef", RequestID: "req_01", ClientName: "Agent", Reason: "<script>plain text", ExpiresAt: start.Add(time.Minute)}}
}

func TestRawApprovalLayout(t *testing.T) {
	for _, size := range []struct{ w, h, sw, sh core.Points }{{440, 620, 1280, 720}, {380, 460, 1024, 600}, {380, 460, 390, 500}} {
		for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
			for _, dark := range []bool{true, false} {
				t.Run(fmt.Sprintf("%v/%v/%v", size, locale, dark), func(t *testing.T) {
					m := pending()
					m.Locale = locale
					m.BiometricAvailable, m.BiometricEnrolled = true, true
					m.Grant.ClientName = strings.Repeat("狐", 256)
					m.Grant.Reason = strings.Repeat("x", 4096)
					m.Grant.RequestID = strings.Repeat("y", 128)
					m.Active = []Active{{ID: "id", ClientName: "other", Scope: "all_requests"}}
					display := core.Bounds{Size: core.Size{Width: size.sw, Height: size.sh}}
					env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: dark, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}
					app := nsgotest.StartApp(t, func(cx *core.Scope) {
						desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.w, Height: size.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node { return Mount(cx, &m, Actions{}, nil) })
					}, nsgotest.Environment(env), nsgotest.WallTime(start))
					w := app.Surface("id:raw.root")
					check := func() {
						root, body, footer := w.Find("id:raw.root"), w.Find("id:raw.scroll"), w.Find("id:raw.footer").Frame
						t.Logf("body %.1f/%.1f, footer %.1f", body.Frame.Size.Height, size.h, footer.Size.Height)
						if root.Style.Background != nativeui.Theme(dark).Background || body.Frame.Size.Height < .6*size.h || body.Content.Height <= body.Frame.Size.Height || footer.Origin.Y+footer.Size.Height != size.h {
							t.Fatal("wrong scroll allocation")
						}
						for _, id := range []string{"once", "until_lock", "window_1h", "deny"} {
							b := w.Find("id:raw." + id)
							if b.Focused || b.Frame.Size.Width < 140 || b.Frame.Size.Height < 28 {
								t.Fatalf("button %s %v", id, b.Frame)
							}
						}
					}
					check()
					reason := w.Find("id:raw.reason")
					if reason.Content.Height <= reason.Frame.Size.Height || reason.Frame.Size.Height > 96 {
						t.Fatalf("reason %v %v", reason.Content, reason.Frame)
					}
					w.Press("id:raw.switch")
					w.Type("id:raw.password", strings.Repeat("🦊", 129))
					check()
				})
			}
		}
	}
}

func fixture(t *testing.T, m Model, a Actions) (*nsgotest.App, func(Model)) {
	t.Helper()
	var send func(*Model)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, &m, a, func(update func(*Model), _ func()) { send = update })
	}, nsgotest.Size(440, 620), nsgotest.WallTime(start), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	return app, func(next Model) { send(&next); app.Settle() }
}

func TestRawApprovalProof(t *testing.T) {
	m := pending()
	m.BiometricAvailable, m.BiometricEnrolled = true, true
	calls := 0
	password := strings.Repeat("🦊", 127) + " "
	f, set := fixture(t, m, Actions{Decide: func(gen uint64, id, decision string, p *raw.ProofArg) {
		calls++
		if gen != m.ItemGen || id != m.Grant.ID || decision != "once" || p == nil || p.Kind != "password" || *p.Password != password {
			t.Fatal("wrong decision")
		}
	}})
	for _, key := range []string{"once", "until_lock", "window_1h"} {
		f.Focus("id:raw." + key)
		f.Key("Enter")
	}
	if calls != 0 || f.Exists("id:raw.password") {
		t.Fatal("Enter acted or incorrect default mode")
	}
	f.Press("id:raw.switch")
	field := func() string { return f.Find("id:raw.password").Text }
	blocked := func() bool { return f.Find("id:raw.once").Props.Disabled }
	if !blocked() {
		t.Fatal("empty password accepted")
	}
	f.Type("id:raw.password", " ")
	if blocked() {
		t.Fatal("space trimmed")
	}
	f.Press("id:raw.switch")
	f.Press("id:raw.switch")
	if field() != "" {
		t.Fatal("switch kept password")
	}
	f.Type("id:raw.password", password+"x")
	if !blocked() || field() != password+"x" || !f.Exists("id:raw.proofError") {
		t.Fatal("overlength handling")
	}
	m.ItemGen++
	m.Grant.ID = "rawgrant_1111111111111111"
	set(m)
	if f.Exists("id:raw.password") {
		t.Fatal("fallback survived grant change")
	}
	f.Press("id:raw.switch")
	if field() != "" {
		t.Fatal("password survived grant change")
	}
	f.Type("id:raw.password", password)
	if blocked() {
		t.Fatal("128 code points rejected")
	}
	f.Press("id:raw.once")
	if calls != 1 || !blocked() || field() != "" {
		t.Fatal("submission did not latch and clear")
	}
}

func TestRawApprovalClocks(t *testing.T) {
	m := pending()
	m.Grant.ExpiresAt = start.Add(3250 * time.Millisecond)
	m.RetryAt = start.Add(1250 * time.Millisecond)
	refresh := 0
	f, set := fixture(t, m, Actions{Refresh: func() { refresh++ }})
	f.Type("id:raw.password", "x")
	original := f.Find("id:raw.password").ID
	if !f.Find("id:raw.once").Props.Disabled || f.Find("id:raw.deny").Props.Disabled || !strings.Contains(f.Find("id:raw.proofError").Text, "2 s") {
		t.Fatal("backoff state")
	}
	f.Advance(250 * time.Millisecond)
	if !strings.Contains(f.Find("id:raw.proofError").Text, "1 s") {
		t.Fatal("250 ms tick")
	}
	f.Advance(time.Second)
	set(m)
	if f.Exists("id:raw.proofError") || f.Find("id:raw.once").Props.Disabled || f.Find("id:raw.countdown").Text != "0:02" {
		t.Fatal("backoff did not expire")
	}
	f.Advance(time.Second)
	if field := f.Find("id:raw.password"); field.ID != original || !field.Focused || field.Text != "x" {
		t.Fatal("lost focused input")
	}
	f.Advance(time.Second)
	if refresh != 1 || !f.Find("id:raw.once").Props.Disabled || !f.Find("id:raw.deny").Props.Disabled {
		t.Fatal("expiry did not block and refresh")
	}
}

func TestRawApprovalStates(t *testing.T) {
	m := pending()
	m.SealingLoading = true
	f, set := fixture(t, m, Actions{})
	if !f.Find("id:raw.once").Props.Disabled || f.Exists("id:raw.password") {
		t.Fatal("loading allowed proof")
	}
	m.SealingLoading = false
	m.PasswordUnset = true
	set(m)
	if !f.Exists("id:raw.unreachable") || f.Exists("id:raw.password") || !f.Find("id:raw.once").Props.Disabled || f.Find("id:raw.deny").Props.Disabled {
		t.Fatal("unset password")
	}
	m = Model{Loaded: true, LoadFailed: true, Active: []Active{{ID: "one", ExpiresAt: start.Add(time.Second), Scope: "request", Revoking: true}, {ID: "two", Scope: "all_requests"}}}
	set(m)
	if f.Exists("id:raw.footer") || !f.Exists("id:raw.loadError") || !f.Find("id:raw.revoke.0").Props.Disabled || f.Find("id:raw.revoke.1").Props.Disabled || !f.Exists("text:No requests waiting") {
		t.Fatal("active-only state")
	}
	f.Advance(time.Second)
	if f.Exists("id:raw.revoke.1") || f.Find("id:raw.revoke.0").Props.Disabled {
		t.Fatal("expiry did not retire grant")
	}
	set(Model{Loaded: true})
	if f.Exists("id:raw.active") || f.Exists("id:raw.loadError") {
		t.Fatal("empty state")
	}
}

func TestRawApprovalDisposeClearsPassword(t *testing.T) {
	cx := core.NewRoot(core.RootOptions{})
	v := newView(cx, nil, Actions{})
	v.password.Set("pending input")
	cx.Dispose()
	if v.password.GetUntracked() != "" {
		t.Fatal("disposed view retained password")
	}
}
