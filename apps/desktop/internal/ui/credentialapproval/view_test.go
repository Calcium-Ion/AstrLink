package credentialapproval

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func request(scheme string, sources ...string) credentialbroker.BrokerApproval {
	return credentialbroker.BrokerApproval{
		ID: "review", Reason: "Check balance", Host: "api.example.org", Resource: "/v1/balance?limit=2",
		Scheme: scheme, Sources: append([]string{"manual"}, sources...),
	}
}

func fields() []credentialbroker.InputField {
	return []credentialbroker.InputField{
		{Label: "Company", Header: "X-Company", Type: "text", Hint: "Billing account"},
		{Label: "Access code", Header: "X-Check", Type: "secret"},
		{Label: "Amount", Header: "X-Amount", Type: "number"},
		{Label: "Region", Header: "X-Region", Type: "select", Options: []string{"eu", "us"}},
	}
}

func fixture(t *testing.T, r credentialbroker.BrokerApproval, review credentialbroker.Review) (*nsgotest.App, <-chan credentialbroker.BrokerAnswer) {
	t.Helper()
	answers := make(chan credentialbroker.BrokerAnswer, 2)
	review.Decide = func(a credentialbroker.BrokerAnswer) error { answers <- a; return nil }
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, r, review, prefs.Default(0), nil)
	}, nsgotest.Size(496, 980), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	return app, answers
}

func decision(t *testing.T, app *nsgotest.App, answers <-chan credentialbroker.BrokerAnswer) credentialbroker.BrokerAnswer {
	t.Helper()
	app.WaitUntil(time.Second, func() bool { return len(answers) != 0 })
	if len(answers) != 1 || !app.Find("id:credential.allow").Props.Disabled || !app.Find("id:credential.deny").Props.Disabled {
		t.Fatal("submission did not latch")
	}
	return <-answers
}

func TestFieldsAndMixedApproval(t *testing.T) {
	for _, scheme := range []string{"fields", "api-key"} {
		t.Run(scheme, func(t *testing.T) {
			r := request(scheme)
			r.Fields = fields()
			app, answers := fixture(t, r, credentialbroker.Review{})
			if app.Exists("id:credential.remember") || app.Exists("id:credential.secret") != (scheme == "api-key") ||
				!app.Exists("text:X-Company") || !app.Exists("text:Billing account") || !app.Exists("text:Region") ||
				app.Find("id:credential.field.0").Input.Masked || !app.Find("id:credential.field.1").Input.Masked ||
				app.Find("id:credential.field.2").Input.KeyboardType != core.KeyboardDecimal {
				t.Fatal("incorrect field rendering")
			}
			secret := ""
			if scheme == "api-key" {
				if !app.Exists("text:X-API-Key") {
					t.Fatal("missing API key header")
				}
				secret = "test-key"
				app.Type("id:credential.secret", secret)
			}
			app.Type("id:credential.field.0", "demo")
			app.Type("id:credential.field.1", "fixture")
			app.Type("id:credential.field.2", "bad")
			rejected := func() {
				t.Helper()
				app.Press("id:credential.allow")
				if !app.Exists("id:credential.error") || len(answers) > 0 || app.Find("id:credential.field.1").Text != "fixture" {
					t.Fatal("invalid input accepted or erased")
				}
			}
			rejected()
			app.Press("id:credential.field.3")
			app.Press("role:option us")
			rejected() // Bad number, with all other fields valid.
			app.Clear("id:credential.field.2")
			app.Type("id:credential.field.2", "-2.5")
			app.Press("id:credential.allow")
			got := decision(t, app, answers)
			if got.Source != "manual" || got.Secret != secret || got.Remember || !slices.Equal(got.Values, []string{"demo", "fixture", "-2.5", "us"}) {
				t.Fatal("mixed values out of order")
			}
			if app.Find("id:credential.field.0").Text != "" || app.Find("id:credential.field.1").Text != "" || app.Find("id:credential.field.2").Text != "" {
				t.Fatal("submitted fields retained")
			}
		})
	}
}

func TestBasicApproval(t *testing.T) {
	for _, source := range []string{"manual", "keychain"} {
		t.Run(source, func(t *testing.T) {
			r := request("basic", "keychain")
			app, answers := fixture(t, r, credentialbroker.Review{})
			if !app.Exists("text:Authorization · Basic") || !app.Exists("text:Password") {
				t.Fatal("missing basic authentication details")
			}
			password := "demo-pass"
			app.Type("id:credential.secret", password)
			if source == "keychain" {
				app.Press("id:credential.source.keychain")
				if app.Exists("id:credential.secret") || !app.Exists("text:"+prefs.T(prefs.LocaleEn, "broker.keychainHint")) {
					t.Fatal("keychain offered manual secret")
				}
				password = ""
			}
			app.Type("id:credential.username", "invalid:user")
			app.Press("id:credential.allow")
			if !app.Exists("id:credential.error") || len(answers) != 0 {
				t.Fatal("invalid username accepted")
			}
			app.Clear("id:credential.username")
			app.Type("id:credential.username", "user")
			app.Press("id:credential.allow")
			got := decision(t, app, answers)
			if got.Source != source || got.Secret != password || got.Username != "user" || got.Remember {
				t.Fatal("incorrect basic authorization")
			}
		})
	}
}

func TestVaultRequiresUserAction(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	choices := func() ([]credentialbroker.BrokerChoice, error) {
		calls.Add(1)
		select {
		case <-release:
		case <-t.Context().Done():
			return nil, t.Context().Err()
		}
		return []credentialbroker.BrokerChoice{
			{ID: "unlinked", Title: "Other", Vault: "Work"},
			{ID: "opaque", Title: "Demo", Vault: "Work", Matched: true},
		}, nil
	}
	app, answers := fixture(t, request("bearer", "onepassword"), credentialbroker.Review{Choices: choices})
	app.Type("id:credential.secret", "unused")
	if calls.Load() != 0 {
		t.Fatal("automatic vault access")
	}
	app.Press("id:credential.source.onepassword")
	app.WaitUntil(time.Second, func() bool { return calls.Load() == 1 })
	if !app.Find("id:credential.allow").Props.Disabled || app.Find("id:credential.deny").Props.Disabled ||
		app.Exists("id:credential.secret") || !app.Exists("text:"+prefs.T(prefs.LocaleEn, "broker.onepasswordLoading")) {
		t.Fatal("unsafe lookup state")
	}
	close(release)
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.choice") })
	if !app.Exists("text:Demo") || !app.Exists("text:Work · Matching host") || !app.Find("id:credential.choice.0").Props.Selected {
		t.Fatal("unique host match was not selected")
	}
	app.Press("id:credential.allow")
	if got := decision(t, app, answers); got.Source != "onepassword" || got.Choice != "opaque" || got.Secret != "" || calls.Load() != 1 {
		t.Fatal("vault selection sent unused input or incorrect reference")
	}
}

func TestVaultRetryAndUnlinkedSelection(t *testing.T) {
	var calls atomic.Int32
	app, answers := fixture(t, request("api-key", "onepassword"), credentialbroker.Review{Choices: func() ([]credentialbroker.BrokerChoice, error) {
		switch calls.Add(1) {
		case 1:
			return nil, errors.New("private provider failure")
		case 2:
			return nil, nil
		}
		return []credentialbroker.BrokerChoice{{ID: "selected", Title: "API Key", Vault: "Personal"}}, nil
	}})
	app.Type("id:credential.secret", "unused")
	for _, key := range []string{"errors.failed", "noItems"} {
		app.Press("id:credential.source.onepassword")
		app.WaitUntil(time.Second, func() bool { return app.Exists("text:" + prefs.T(prefs.LocaleEn, "broker."+key)) })
		if !app.Find("id:credential.allow").Props.Disabled || app.Exists("text:private provider failure") {
			t.Fatal("unsafe provider error")
		}
	}
	app.Press("id:credential.source.manual")
	if app.Find("id:credential.secret").Text != "" {
		t.Fatal("unused credential survived source switch")
	}
	app.Press("id:credential.source.onepassword")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.choice") })
	if !app.Find("id:credential.allow").Props.Disabled {
		t.Fatal("unlinked item selected by default")
	}
	app.Press("id:credential.choice.0")
	if !app.Exists("id:credential.unlinkedWarning") {
		t.Fatal("missing unlinked-item warning")
	}
	app.Press("id:credential.allow")
	if got := decision(t, app, answers); got.Choice != "selected" || got.Secret != "" {
		t.Fatal("wrong selection")
	}
}

func TestManagerShortcutAndDeny(t *testing.T) {
	r := request("fields", "Passwords")
	r.Fields = fields()[:2]
	opened := make(chan string, 1)
	app, answers := fixture(t, r, credentialbroker.Review{OpenManager: func(name string) error {
		opened <- name
		return nil
	}})
	if len(opened) != 0 {
		t.Fatal("automatically opened a manager")
	}
	app.Press("id:credential.manager.0")
	app.WaitUntil(time.Second, func() bool {
		return app.Exists("text:" + prefs.T(prefs.LocaleEn, "broker.opened", "name", "Passwords"))
	})
	if len(opened) != 1 || <-opened != "Passwords" || !app.Find("id:credential.field.1").Focused {
		t.Fatal("manager shortcut failed to target the masked field")
	}
	app.Type("id:credential.field.1", "unused")
	app.Press("id:credential.deny")
	if got := decision(t, app, answers); got.Source != "deny" || len(got.Values) > 0 || app.Find("id:credential.field.1").Text != "" {
		t.Fatal("denial sent or retained a field")
	}
}

func TestCredentialApprovalLayout(t *testing.T) {
	for _, size := range []struct{ w, h, sw, sh core.Points }{{496, 540, 1280, 720}, {496, 500, 1024, 600}, {380, 360, 400, 520}} {
		for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%vx%v/%v", size.sw, size.sh, locale), func(t *testing.T) {
				r := request("basic", "keychain", "Passwords")
				r.Session, r.SwitchAccount, r.AllowRemember = "Claude Code · b0a826fb", true, true
				r.Fields = fields()
				r.Reason = strings.Repeat("x", 180)
				r.Resource = "/v1/" + strings.Repeat("long-path/", 30) + "?limit=2"
				display := core.Bounds{Size: core.Size{Width: size.sw, Height: size.sh}}
				env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.w, Height: size.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
						return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: locale, Theme: prefs.ThemeSystem}, nil)
					})
				}, nsgotest.Environment(env))
				w := app.Surface("id:credential.root")
				body, footer := w.Find("id:credential.scroll"), w.Find("id:credential.footer").Frame
				t.Logf("body %.1f of %.1f pt, footer %.1f pt", body.Frame.Size.Height, size.h, footer.Size.Height)
				if body.Frame.Size.Height < .6*size.h || body.Content.Height <= body.Frame.Size.Height || footer.Origin.Y+footer.Size.Height != size.h ||
					w.Find("id:credential.root").Style.Background != nativeui.Theme(true).Background || len(w.QueryMounted("id:credential.switchAccount")) != 1 ||
					len(w.QueryMounted("text:GET "+r.Resource)) != 1 || !w.Exists("id:credential.remember") || !w.Exists("id:credential.scopeInfo") {
					t.Fatal("incorrect layout or missing request metadata")
				}
				w.Scroll("id:credential.scroll", body.Content.Height)
				if body.Offset.Y <= 0 || w.Find("id:credential.footer").Frame != footer || !w.Exists("id:credential.remember") {
					t.Fatal("controls unreachable or footer moved")
				}
			})
		}
	}
}

func TestApprovalFailureAllowsCorrection(t *testing.T) {
	review := credentialbroker.Review{Decide: func(credentialbroker.BrokerAnswer) error {
		return errors.New("invalid_input")
	}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, request("bearer"), review, prefs.Default(0), nil)
	}, nsgotest.Size(496, 540))
	app.Type("id:credential.secret", "fixture")
	app.Press("id:credential.allow")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.error") })
	if app.Find("id:credential.secret").Text != "" || app.Find("id:credential.deny").Props.Disabled ||
		app.Find("id:credential.allow").Props.Disabled {
		t.Fatal("failure retained the credential or left approval disabled")
	}
	app.Type("id:credential.secret", "retry")
	if app.Exists("id:credential.error") {
		t.Fatal("input correction did not clear feedback")
	}
}

func TestSelectKeyboardEnterAndEscape(t *testing.T) {
	r := request("bearer", "onepassword")
	r.Session, r.AllowRemember = "Claude Code · b0a826fb", true
	r.Fields = []credentialbroker.InputField{
		{Label: "Region", Header: "X-Region", Type: "select", Options: []string{"eu", "us"}},
	}
	var dismissed atomic.Bool
	var update func(prefs.Preferences)
	answers := make(chan credentialbroker.BrokerAnswer, 2)
	review := credentialbroker.Review{
		Dismiss: func() { dismissed.Store(true) },
		Choices: func() ([]credentialbroker.BrokerChoice, error) {
			return []credentialbroker.BrokerChoice{
				{ID: "first", Title: "Alpha", Vault: "Work"},
				{ID: "second", Title: "Beta", Vault: "Work"},
			}, nil
		},
		Decide: func(a credentialbroker.BrokerAnswer) error { answers <- a; return nil },
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, r, review, prefs.Default(0), func(apply func(prefs.Preferences), _ func(error)) {
			update = apply
		})
	}, nsgotest.Size(496, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))

	// Custom select field: Enter opens and confirms, Escape closes only the popup.
	app.Focus("id:credential.field.0")
	app.Key("Enter")
	if !app.Exists("role:option eu") {
		t.Fatal("Enter did not open custom select field")
	}
	app.Key("Escape")
	if app.Exists("role:option eu") || dismissed.Load() {
		t.Fatal("Escape did not close select popup without dismissing review")
	}
	app.Key("Enter")
	app.Key("Down")
	app.Key("Enter")
	if app.Exists("role:option eu") || !app.Exists("text:us") {
		t.Fatal("Enter did not confirm custom select field option")
	}

	// Inline 1Password option list survives theme/locale updates and supports keyboard selection.
	app.Press("id:credential.source.onepassword")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.choice.1") })
	app.Post(func() { update(prefs.Preferences{Locale: prefs.LocaleEn, Theme: prefs.ThemeDark}) })
	app.Settle()
	app.Focus("id:credential.choice.1")
	app.Key("Space")
	if !app.Find("id:credential.choice.1").Props.Selected {
		t.Fatal("Space did not select 1Password choice")
	}

	// Guarded controls still refuse Enter.
	app.Focus("id:credential.remember")
	app.Key("Enter")
	app.Focus("id:credential.allow")
	app.Key("Enter")
	if app.Find("id:credential.remember").Props.Checked || len(answers) != 0 || dismissed.Load() {
		t.Fatal("Enter toggled remember or submitted decision")
	}

	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if got.Source != "onepassword" || got.Choice != "second" || !slices.Equal(got.Values, []string{"us"}) {
		t.Fatalf("unexpected approval answer: %+v", got)
	}
}

func TestVaultDecisionFailureRemainsRecoverable(t *testing.T) {
	r := request("bearer", "onepassword")
	r.Fields = []credentialbroker.InputField{
		{Label: "Company", Header: "X-Company", Type: "text"},
	}
	var attempts atomic.Int32
	answers := make(chan credentialbroker.BrokerAnswer, 2)
	review := credentialbroker.Review{
		Choices: func() ([]credentialbroker.BrokerChoice, error) {
			return []credentialbroker.BrokerChoice{
				{ID: "first", Title: "Primary", Vault: "Work", Matched: true},
				{ID: "second", Title: "Backup", Vault: "Work"},
			}, nil
		},
		Decide: func(a credentialbroker.BrokerAnswer) error {
			switch attempts.Add(1) {
			case 1:
				return errors.New("source_unavailable")
			case 2:
				return errors.New("invalid_input")
			default:
				answers <- a
				return nil
			}
		},
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return Mount(cx, r, review, prefs.Default(0), nil)
	}, nsgotest.Size(496, 620), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))

	app.Press("id:credential.source.onepassword")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.choice") })
	app.Type("id:credential.field.0", "acme")
	app.Press("id:credential.allow")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.error") })

	if app.Find("id:credential.field.0").Text != "" {
		t.Fatal("failed submission retained typed custom field")
	}
	if !app.Exists("id:credential.choice") || app.Find("id:credential.allow").Props.Disabled {
		t.Fatal("failed 1Password submission hid choices or disabled approval")
	}

	// Trigger invalid_input, then verify changing the choice clears the error.
	app.Type("id:credential.field.0", "acme")
	app.Press("id:credential.allow")
	app.WaitUntil(time.Second, func() bool {
		return app.Exists("text:" + prefs.T(prefs.LocaleEn, "broker.errors.invalid_input"))
	})
	app.Press("id:credential.choice.1")
	if app.Exists("id:credential.error") {
		t.Fatal("changing 1Password choice did not clear invalid_input feedback")
	}

	app.Type("id:credential.field.0", "acme-2")
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if got.Source != "onepassword" || got.Choice != "second" || !slices.Equal(got.Values, []string{"acme-2"}) {
		t.Fatalf("unexpected retried 1Password answer: %+v", got)
	}
}

func TestPasswordRevealAndPasteCleanup(t *testing.T) {
	r := request("bearer")
	r.Agent = "Claude Code"
	r.Fields = fields()[:1]
	app, answers := fixture(t, r, credentialbroker.Review{})
	if app.Exists("id:credential.unknownAgent") {
		t.Fatal("recognized agent showed unknown-caller warning")
	}
	if !app.Find("id:credential.secret").Input.Masked {
		t.Fatal("secret started unmasked")
	}
	app.Type("id:credential.secret", "Bearer sk_test_123 ")
	if !app.Exists("id:credential.secret.issue") || !app.Exists("id:credential.secret.fix") {
		t.Fatal("missing inline bearer/whitespace cleanup")
	}
	app.Press("id:credential.secret.reveal")
	if app.Find("id:credential.secret").Input.Masked {
		t.Fatal("reveal toggle did not unmask secret")
	}
	app.Press("id:credential.secret.fix")
	if app.Find("id:credential.secret").Text != "sk_test_123" || app.Exists("id:credential.secret.issue") {
		t.Fatal("one-click cleanup did not normalize bearer secret")
	}
	app.Type("id:credential.field.0", " acct_1 ")
	if !app.Exists("id:credential.field.0.fix") {
		t.Fatal("missing inline whitespace cleanup for custom field")
	}
	app.Press("id:credential.field.0.fix")
	if app.Find("id:credential.field.0").Text != "acct_1" {
		t.Fatal("custom field cleanup failed")
	}
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if got.Secret != "sk_test_123" || !slices.Equal(got.Values, []string{"acct_1"}) {
		t.Fatalf("unexpected cleaned approval: %+v", got)
	}
	if !app.Find("id:credential.secret").Input.Masked {
		t.Fatal("secret stayed unmasked after clearing")
	}
}

func TestVaultSearchAndUnknownCallerAlert(t *testing.T) {
	r := request("bearer", "onepassword")
	r.Expires = time.Now().Add(20 * time.Second).UnixMilli()
	app, _ := fixture(t, r, credentialbroker.Review{Choices: func() ([]credentialbroker.BrokerChoice, error) {
		return []credentialbroker.BrokerChoice{
			{ID: "a", Title: "Stripe Prod", Vault: "Work", Matched: true},
			{ID: "b", Title: "GitHub Billing", Vault: "Personal", Matched: false},
		}, nil
	}})
	if !app.Exists("id:credential.unknownAgent") || !app.Exists("id:credential.timer") {
		t.Fatal("missing unknown-caller warning or countdown timer")
	}
	app.Press("id:credential.source.onepassword")
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:credential.choice.search") })
	app.Type("id:credential.choice.search", "github")
	if app.Exists("text:Stripe Prod") || !app.Exists("text:GitHub Billing") {
		t.Fatal("search did not filter 1Password items")
	}
	app.Press("id:credential.choice.0")
	if !app.Exists("id:credential.unlinkedWarning") {
		t.Fatal("missing warning after selecting unlinked filtered item")
	}
}

func remoteRequest(t *testing.T, local credentialbroker.BrokerApproval) credentialbroker.BrokerApproval {
	t.Helper()
	local.Expires = time.Now().Add(time.Minute).UnixMilli()
	local.RemoteResource = "Linux"
	body, ok, err := credentialbroker.ExportRemoteInput(local, strings.Repeat("a", 32), 1, strings.Repeat("b", 64))
	if !ok || err != nil {
		t.Fatal("export", err)
	}
	r, err := credentialbroker.ImportRemoteInput(body, "verified", "Build Mac", "follower", "01234567-89ABCDEF-12345678")
	if err != nil || r.Input != nil || r.AllowRemember || r.Session != "" {
		t.Fatal("remote view", err)
	}
	return r
}

func TestRemoteCommandPaths(t *testing.T) {
	const win = `C:\WINDOWS\System32\WindowsPowerShell\v1.0\powershell.exe`
	const canonical = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	for _, tc := range []struct{ name, resource, program, host, resolved string }{
		{"Windows case", "Windows", win, win + " → " + canonical, ""},
		{"Windows session", "Windows · Codex", win, canonical, ""},
		{"Windows Kelvin sign", "Windows", `C:\Kit.exe`, `C:\Kit.exe → C:\Kit.exe`, `C:\Kit.exe`},
		{"Windows long s", "Windows", `C:\service.exe`, `C:\ſervice.exe`, `C:\ſervice.exe`},
		{"Windows non-ASCII case", "Windows", `C:\Ä.exe`, `C:\ä.exe`, `C:\ä.exe`},
		{"Windows different path", "Windows", win, win + " → " + `C:\Tools\powershell.exe`, `C:\Tools\powershell.exe`},
		{"Unix symlink", "Linux", "/bin/tool", "/bin/tool → /opt/bin/tool", "/opt/bin/tool"},
		{"Unix case", "Linux", "/bin/Tool", "/bin/Tool → /bin/tool", "/bin/tool"},
		{"mismatched program", "Linux", "tool", "/bin/other → /opt/bin/other", "/bin/other → /opt/bin/other"},
		{"bare program", "Linux", "tool", "/bin/tool", "/bin/tool"},
		{"same path", "Linux", "/bin/tool", "/bin/tool", ""},
		{"empty host", "Linux", "tool", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := remoteRequest(t, inputRequest(t, true))
			r.Resource, r.RemoteCommand.Program, r.Host = tc.resource, tc.program, tc.host
			app, _ := fixture(t, r, credentialbroker.Review{})
			if got := app.Find("id:credential.program").Text; got != tc.program {
				t.Fatalf("program = %q, want %q", got, tc.program)
			}
			if tc.resolved == "" {
				if app.Exists("id:credential.resolved") {
					t.Fatalf("unexpected resolution %q", app.Find("id:credential.resolved").Text)
				}
			} else if got := app.Find("id:credential.resolved").Text; got != "→ "+tc.resolved {
				t.Fatalf("resolution = %q, want → %s", got, tc.resolved)
			}
		})
	}
}

func TestRemoteCredentialLayout(t *testing.T) {
	local := request("basic", "keychain", "Passwords")
	local.Session, local.SwitchAccount, local.Fields = "private", true, fields()
	local.Reason = strings.Repeat("test ", 35) + "end"
	api := remoteRequest(t, local)
	api.Sources = append(api.Sources, "Passwords", "keychain")
	t.Run("basic", func(t *testing.T) { testRemoteLayout(t, api, 496, 688) })

	post := request("fields")
	post.Method, post.BodyPreview = "POST", `{"pin":{"field":"pin"}}`
	post.Fields = []credentialbroker.InputField{{ID: "pin", Label: "PIN", Type: "secret"}}
	post.BodyPaths = []string{`$["pin"]`}
	t.Run("POST", func(t *testing.T) { testRemoteLayout(t, remoteRequest(t, post), 560, 748) })
	t.Run("askpass", func(t *testing.T) { testRemoteLayout(t, remoteRequest(t, terminalRequest(t)), 560, 628) })

	for _, tc := range []struct {
		name, spec string
		height     core.Points
	}{
		{"terminal", `{"reason":"Check backup","fields":[{"id":"pass","label":"Passphrase","type":"secret"}],"target":{"type":"terminal","program":"verify","args":["--check"],"stdin":{"field":"pass"}}}`, 628},
		{"sudo", `{"reason":"Check identity","target":{"type":"terminal","program":"sudo","args":["/usr/bin/id","-u"]}}`, 628},
		{"process", `{"reason":"Verify","fields":[{"id":"pass","label":"Passphrase","type":"secret"}],"target":{"type":"process","program":"verify","args":["--check"],"stdin":{"field":"pass"},"output":"filtered"}}`, 628},
		{"status", `{"reason":"Check status","fields":[{"id":"pass","label":"Passphrase","type":"secret"}],"target":{"type":"terminal","program":"verify","args":["--check"],"stdin":{"field":"pass"},"output":"status"}}`, 568},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := agentinput.Parse([]byte(tc.spec))
			if err != nil {
				t.Fatal(err)
			}
			cmd := request("fields")
			cmd.Agent, cmd.Host, cmd.Input, cmd.Fields, cmd.Reason = "Codex", in.Program, in, in.Fields, in.Reason
			if tc.name == "terminal" {
				cmd.Reason = local.Reason // Deep review with a long caller-supplied reason.
			}
			testRemoteLayout(t, remoteRequest(t, cmd), 560, tc.height)
		})
	}
}

func testRemoteLayout(t *testing.T, r credentialbroker.BrokerApproval, width, height core.Points) {
	t.Helper()
	for _, device := range []struct{ name, value string }{
		{"short", r.RemoteDeviceName}, {"CJK40", strings.Repeat("测", 40)}, {"W40", strings.Repeat("W", 40)},
	} {
		r.RemoteDeviceName = device.value
		t.Run(device.name, func(t *testing.T) { testRemoteScreens(t, r, width, height) })
	}
}

func testRemoteScreens(t *testing.T, r credentialbroker.BrokerApproval, width, height core.Points) {
	t.Helper()
	for _, screen := range []core.Size{{Width: 1280, Height: 720}, {Width: 1024, Height: 600}, {Width: 412, Height: 520}} {
		w, h := min(width, screen.Width-32), min(height, screen.Height-64)
		for _, l := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%vx%v/%v", screen.Width, screen.Height, l), func(t *testing.T) {
				display := core.Bounds{Size: screen}
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					desktop.OpenWindow(cx, desktop.WindowOptions{Width: w, Height: h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
						return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: l}, nil)
					})
				}, nsgotest.WallTime(time.UnixMilli(r.Expires).Add(-time.Minute)),
					nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}))
				s := app.Surface("id:credential.root")
				header, body, footer := s.Find("id:credential.header").Frame, s.Find("id:credential.scroll"), s.Find("id:credential.footer").Frame
				t.Logf("window %.0fx%.0f pt, header %.1f, body %.1f, footer %.1f", w, h, header.Size.Height, body.Frame.Size.Height, footer.Size.Height)
				maxHeader := core.Points(80)
				if w == 380 {
					maxHeader = 96
				}
				if header.Size.Height > maxHeader || body.Frame.Size.Height < h*.6 || header.Size.Height != body.Frame.Origin.Y ||
					body.Frame.Origin.Y+body.Frame.Size.Height != footer.Origin.Y || footer.Origin.Y+footer.Size.Height != h {
					t.Fatal("remote review clipped")
				}
				strip := s.Find("id:credential.header >> id:credential.remote")
				from := prefs.T(l, "broker.remoteFrom", "device", r.RemoteDeviceName)
				title := s.Find("id:credential.remote >> text:" + from)
				summary := s.Find("id:credential.remote >> text:" + prefs.T(l, "broker.remoteSummary"))
				fp := prefs.T(l, "broker.remoteFingerprintShort", "fingerprint", "01234567-89ABCDEF")
				if len(strip.Children) != 2 || strip.Children[0].Bounds().Origin.Y != title.Bounds().Origin.Y ||
					title.MaxLines != 1 || title.Text != from || title.Frame.Size.Width <= 0 ||
					summary.Bounds().Origin.Y <= title.Bounds().Origin.Y || summary.Frame.Size.Height > 30 ||
					!s.Exists("id:credential.remote >> text:"+prefs.T(l, "connect.role."+r.RemoteDeviceRole)) ||
					s.Find("id:credential.remote >> text:"+fp).Text != fp || s.Exists("text:"+prefs.T(l, "broker.remoteWarning")) {
					t.Fatal("expected a pinned identity row followed by the concise summary")
				}
				dismiss, deny, allow := s.Find("id:credential.dismiss").Bounds(), s.Find("id:credential.deny").Bounds(), s.Find("id:credential.allow").Bounds()
				if dismiss.Origin.X != 16 || allow.Origin.X+allow.Size.Width != w-16 || deny.Origin.Y != allow.Origin.Y ||
					deny.Origin.X+deny.Size.Width+8 != allow.Origin.X || deny.Origin.X < dismiss.Origin.X+dismiss.Size.Width {
					t.Fatalf("expected dismissal on left and decisions grouped on right: %v %v %v", dismiss, deny, allow)
				}
				if body.Offset.Y != 0 {
					t.Fatal("expected an unscrolled review")
				}
				checkRemoteEntry(t, s, l, r)
				if r.IsProcess() {
					checkRemoteConsent(t, s, l, r, body, w > 380)
				}
				for _, id := range []string{"remember", "manager.0", "source.keychain", "sources"} {
					if len(s.QueryMounted("id:credential."+id)) > 0 {
						t.Fatal("local control shown", id)
					}
				}
				s.Press("id:credential.help")
				if !s.Exists("text:"+prefs.T(l, "broker.remoteWarning")) ||
					!slices.ContainsFunc(s.QueryMounted("text:"+from), func(n *nsgotest.View) bool {
						return n != title && n.Text == from && n.MaxLines == 0 && n.Props.Selectable == core.SelectableOn
					}) {
					t.Fatal("missing full device name or remote warning in Help")
				}
				s.Key("Escape")
				if r.Scheme == "basic" && body.Content.Height <= body.Frame.Size.Height {
					t.Fatal("long review must exercise scrolling")
				}
				if body.Content.Height > body.Frame.Size.Height {
					s.Scroll("id:credential.scroll", body.Content.Height)
					if body.Offset.Y <= 0 {
						t.Fatal("long review did not scroll")
					}
				}
				last := fmt.Sprintf("id:credential.field.%d", len(r.Fields)-1)
				if s.Find("id:credential.header").Frame != header || s.Find("id:credential.footer").Frame != footer || !s.Exists(last) {
					t.Fatal("banner or decisions moved, or last input unreachable")
				}
				if r.IsProcess() && w == 380 {
					checkRemoteConsent(t, s, l, r, body, true)
				}
			})
		}
	}
}

func checkRemoteConsent(t *testing.T, s *nsgotest.Surface, l prefs.Locale, r credentialbroker.BrokerApproval, body *nsgotest.View, mustFit bool) {
	t.Helper()
	selector := "text:" + prefs.T(l, "broker.statusOnly")
	if r.OffersFilteredOutput() {
		selector = "id:credential.output"
		if !s.FindMounted(selector).Props.Checked {
			t.Fatal("expected initial filtered output consent")
		}
	} else if len(s.QueryMounted("id:credential.output")) != 0 {
		t.Fatal("unexpected output control in a status-only review")
	}
	viewport := body.Bounds()
	notice := s.FindMounted(selector).Bounds()
	field := s.FindMounted("id:credential.field.0").Bounds()
	top, bottom := viewport.Origin.Y, viewport.Origin.Y+viewport.Size.Height
	t.Logf("offset %.0f, viewport %.0f–%.0f, output/status %.0f–%.0f, field.0 %.0f–%.0f", body.Offset.Y, top, bottom,
		notice.Origin.Y, notice.Origin.Y+notice.Size.Height, field.Origin.Y, field.Origin.Y+field.Size.Height)
	warning := s.FindMounted("id:credential.warning").Bounds()
	if notice.Origin.Y < warning.Origin.Y+warning.Size.Height || notice.Origin.Y+notice.Size.Height > field.Origin.Y {
		t.Fatal("output information must follow the warning and precede the field")
	}
	if mustFit {
		for _, child := range []core.Bounds{notice, field} {
			if child.Size.Height <= 0 || child.Origin.Y < top || child.Origin.Y+child.Size.Height > bottom {
				t.Fatal("output information and input must both be fully inside the viewport")
			}
		}
	}
}

func checkRemoteEntry(t *testing.T, s *nsgotest.Surface, l prefs.Locale, r credentialbroker.BrokerApproval) {
	t.Helper()
	// Neither the old manual-entry line nor the delivery pledge belongs in the body.
	for _, child := range s.Find("id:credential.request").Parent.Children {
		if child.Kind == nsgotest.KindText && child.Text != prefs.T(l, "broker.statusOnly") {
			t.Fatalf("unexpected standalone guidance %q", child.Text)
		}
	}
	input := "id:credential.secret"
	if r.Scheme == "fields" {
		input = "id:credential.field.0"
	}
	if s.FindMounted(input).Input.Placeholder != prefs.T(l, "broker.enter") {
		t.Fatal("incorrect placeholder")
	}
	entry := "text:" + prefs.T(l, "broker.remoteOneTimeEntry")
	if r.Method == "POST" {
		if !s.Exists("text:"+prefs.T(l, "broker.sendOnce", "method", r.Method)) || len(s.QueryMounted(entry)) != 0 ||
			len(s.QueryMounted("text:{pin} · JSON · "+r.BodyPaths[0])) != 1 || len(s.QueryMounted("id:credential.output")) != 0 {
			t.Fatal("incorrect POST binding or consent")
		}
		return
	}
	if r.RemoteCommand != nil && r.RemoteCommand.Prompt != nil {
		dest := "{" + r.Fields[0].ID + "} · " + prefs.T(l, "broker.toAskpass")
		if len(s.QueryMounted(entry)) != 0 || len(s.QueryMounted("text:"+dest)) != 1 {
			t.Fatal("prompt destination missing")
		}
		return
	}
	hint := s.FindMounted(entry)
	if r.IsProcess() {
		stdin := s.Find("id:credential.stdin")
		kind := "broker.terminal"
		if !r.IsTerminal() {
			kind = "broker.program"
			if s.FindMounted("id:credential.trust").Bounds().Origin.Y <= s.FindMounted(input).Bounds().Origin.Y {
				t.Fatal("program consent must follow the field")
			}
		}
		badge := s.Find("text:" + prefs.T(l, kind) + " · " + r.Resource)
		dest := prefs.T(l, "broker.toStdin", "position", "1")
		if stdin.Parent != badge.Parent.Parent || stdin.Props.Selectable != core.SelectableOn ||
			!strings.Contains(stdin.Text, dest) || !strings.Contains(stdin.Text, "{pass}") || len(s.QueryMounted("text:"+dest)) != 1 {
			t.Fatal("expected one selectable stdin binding beside the terminal badge")
		}
		label := s.FindMounted("text:" + r.Fields[0].Label)
		if label.Parent != hint.Parent || !strings.Contains(label.Text, "{pass}") || label.Bounds().Origin.X >= hint.Bounds().Origin.X ||
			len(label.Spans) == 0 || core.Color(label.Spans[len(label.Spans)-1].Background.Color) != nativeui.Theme(false).Mark {
			t.Fatal("missing field identity or right-aligned entry hint")
		}
	} else if !s.Exists("text:"+prefs.T(l, "broker.remoteSwitchAccount", "device", r.RemoteDeviceName)) ||
		hint.Parent != s.FindMounted("text:"+prefs.T(l, "broker.password")).Parent {
		t.Fatal("missing switch warning or manual secret hint")
	}
	if len(s.QueryMounted(entry)) != 1 || hint.Frame.Origin.X+hint.Frame.Size.Width != hint.Parent.Frame.Size.Width {
		t.Fatal("duplicate or misplaced entry guidance")
	}
}

func TestRemoteCommandResizePreservesEntry(t *testing.T) {
	app, _ := fixture(t, remoteRequest(t, terminalRequest(t)), credentialbroker.Review{})
	app.Press("id:credential.output")
	app.Type("id:credential.field.0", "fixture")
	for _, height := range []core.Points{536, 628} {
		app.Resize(560, height)
		field := app.FindMounted("id:credential.field.0")
		if !field.Focused || !field.Input.Masked || field.Text != "fixture" || app.FindMounted("id:credential.output").Props.Checked {
			t.Fatal("resizing lost input, focus, masking, or the user's output choice")
		}
	}
}

func TestRemoteProcessDestinations(t *testing.T) {
	r := remoteRequest(t, inputRequest(t, true))
	app, _ := fixture(t, r, credentialbroker.Review{})
	l := prefs.Default(0).Locale
	if !app.Exists("text:{account} · "+prefs.T(l, "broker.toArgument", "position", "3")) ||
		!app.Exists("text:{password} · "+prefs.T(l, "broker.toStdin", "position", "1")) ||
		app.Exists("text:"+prefs.T(l, "broker.remoteOneTimeEntry")) {
		t.Fatal("multi-field process lost an explicit delivery destination")
	}
	first := app.Find("id:credential.field.0").Bounds()
	status := app.Find("text:" + prefs.T(l, "broker.statusOnly")).Bounds()
	if app.Exists("id:credential.output") || status.Origin.Y+status.Size.Height > first.Origin.Y ||
		app.Exists("id:credential.request >> text:"+prefs.T(l, "broker.statusOnly")) {
		t.Fatal("status-only hint must precede all fields outside the card")
	}
}

func TestRemoteCommandForm(t *testing.T) {
	local := inputRequest(t, true)
	in, err := agentinput.Parse([]byte(`{"reason":"Verify","fields":[{"id":"team","label":"Team","type":"text"},{"id":"pass","label":"Pass","type":"secret"},{"id":"pin","label":"Pin","type":"secret"}],"target":{"type":"process","program":"verify","args":["{team}",{"field":"team"}],"stdin":[{"field":"pin"},{"field":"pass"}],"output":"filtered"}}`))
	if err != nil {
		t.Fatal(err)
	}
	local.Input, local.Fields = in, in.Fields
	r := remoteRequest(t, local)
	app, answers := fixture(t, r, credentialbroker.Review{})
	args, stdin := app.Find("id:credential.args"), app.Find("id:credential.stdin").Text
	if args.Parent.Style.Background != nativeui.Theme(false).Muted ||
		app.Find("id:credential.stdin").Bounds().Origin.Y < args.Bounds().Origin.Y+args.Frame.Size.Height {
		t.Fatal("expected the arguments strip above the multi-line stdin list")
	}
	first, output := app.Find("id:credential.field.0").Bounds(), app.Find("id:credential.output").Bounds()
	if output.Origin.Y+output.Size.Height > first.Origin.Y || app.Exists("id:credential.request >> id:credential.output") {
		t.Fatal("output consent must precede all fields outside the card")
	}
	if app.Find("id:credential.program").Text != "verify" || strings.NewReplacer("\uFFFC", "", "\u2060", "").Replace(args.Text) != `"{team}" {team}` ||
		!strings.Contains(stdin, "{pin}") || strings.Index(stdin, "{pin}") >= strings.Index(stdin, "{pass}") ||
		!app.Find("id:credential.allow").Props.Disabled || !app.Find("id:credential.output").Props.Checked {
		t.Fatalf("incorrect command %q, args %q, stdin %q, disabled %v, output %v", app.Find("id:credential.program").Text, args.Text, stdin, app.Find("id:credential.allow").Props.Disabled, app.Find("id:credential.output").Props.Checked)
	}
	marked := 0
	for _, span := range args.Spans {
		if core.Color(span.Background.Color) == nativeui.Theme(false).Mark {
			marked++
			if !strings.Contains(args.Text[span.Start:span.End], "{team}") || strings.Contains(args.Text[span.Start:span.End], "\"") {
				t.Fatal("highlighted literal")
			}
		}
	}
	if marked != 1 {
		t.Fatal("expected just the bound argument to be marked")
	}
	app.Type("id:credential.field.0", "team")
	app.Type("id:credential.field.1", " pass ")
	app.Type("id:credential.field.2", "fixture")
	if app.Exists("id:credential.field.1.issue") {
		t.Fatal("lost stdin whitespace semantics")
	}
	app.Press("id:credential.output")
	app.Press("id:credential.trust")
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if !got.TrustProgram || got.FilteredOutput || !r.ValidInput(got) || got.Values[1] != " pass " {
		t.Fatal("incorrect process answer")
	}
}

func TestRemotePromptAndSudo(t *testing.T) {
	for _, sudo := range []bool{false, true} {
		t.Run(fmt.Sprint(sudo), func(t *testing.T) {
			spec := `{"reason":"Select project","fields":[{"id":"team","type":"text","label":"Team"},{"id":"project","type":"text","label":"Project","placeholder":"<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"}],"target":{"type":"terminal","program":"example","prompts":[{"field":"team","via":"stdin","match":"Team:"},{"field":"project","via":"stdin","match":"Project:"}]}}`
			if sudo {
				spec = `{"reason":"Check identity","target":{"type":"terminal","program":"sudo","args":["/usr/bin/id","-u"]}}`
			}
			in, err := agentinput.Parse([]byte(spec))
			if err != nil {
				t.Fatal(err)
			}
			if !sudo {
				in = in.ReviewStep(1)
			}
			local := request("fields")
			local.Input, local.Fields, local.Host = in, in.Fields, in.Program
			r := remoteRequest(t, local)
			app, answers := fixture(t, r, credentialbroker.Review{})
			l := prefs.Default(0).Locale
			line := app.Find("id:credential.prompt").Text
			if app.Exists("id:credential.trust") || app.Exists("id:credential.manager.0") || app.Exists("text:"+prefs.T(l, "broker.remoteOneTimeEntry")) {
				t.Fatal("incorrect command controls")
			}
			if sudo {
				if !app.Exists("text:"+prefs.T(l, "broker.remoteSudoWarning", "device", r.RemoteDeviceName)) ||
					!app.Exists("text:{password} · "+prefs.T(l, "broker.toAskpass")) || !strings.Contains(line, "Password:") || !app.Find("id:credential.field.0").Input.Masked {
					t.Fatal("missing sudo warning or password prompt")
				}
				app.Type("id:credential.field.0", "fixture")
			} else if !app.Exists("text:"+prefs.T(l, "broker.promptStep", "current", "2", "total", "2")) ||
				!app.Exists("text:"+prefs.T(l, "broker.remoteProtectedSource", "device", r.RemoteDeviceName)) ||
				app.Exists("id:credential.field.0") || !strings.Contains(line, "Project:") {
				t.Fatal("missing protected prompt")
			}
			app.Press("id:credential.allow")
			if !r.ValidInput(decision(t, app, answers)) {
				t.Fatal("invalid terminal answer")
			}
		})
	}
}

func TestRemoteAnswerLimitKeepsAllInputs(t *testing.T) {
	r := request("fields")
	for i := range 6 {
		r.Fields = append(r.Fields, credentialbroker.InputField{Label: fmt.Sprintf("Token %d", i), Header: fmt.Sprintf("X-Token-%d", i), Type: "secret"})
	}
	r = remoteRequest(t, r)
	answers := make(chan credentialbroker.BrokerAnswer, 1)
	var form *form
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		form = newForm(cx, r, credentialbroker.Review{Decide: func(a credentialbroker.BrokerAnswer) error { answers <- a; return nil }})
		for _, value := range form.values {
			value.Set(strings.Repeat("v", 8192))
		}
		v := view{form, nativeui.Theme(false), prefs.LocaleEn}
		return nativeui.WindowScaffold(cx, nativeui.WindowScaffoldProps{Palette: v.p, Footer: v.footer(cx)})
	}, nsgotest.Size(496, 540))
	app.Press("id:credential.allow")
	if len(answers) != 0 || app.Find("id:credential.error").Text != prefs.T(prefs.LocaleEn, "broker.remoteAnswerTooLarge") {
		t.Fatal("oversize accepted or missing inline error")
	}
	for _, value := range form.values {
		if len(value.Get()) != 8192 {
			t.Fatal("input erased")
		}
	}
	form.values[0].Set(strings.Repeat("v", connect.MaxInputValuesBytes-5*8192))
	app.Press("id:credential.allow")
	if got := decision(t, app, answers); !got.FitsRemoteInput() || len(got.Values) != 6 {
		t.Fatal("boundary-sized answer lost")
	}
}

func TestCredentialSourcesIndependentOfRemember(t *testing.T) {
	for _, tc := range []struct{ name, method, device string }{
		{"sessionless", "", ""}, {"api", "POST", ""}, {"remote", "", "Laptop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request("basic", "onepassword", "keychain", "Passwords")
			r.Method, r.RemoteDeviceName = tc.method, tc.device
			app, _ := fixture(t, r, credentialbroker.Review{})
			if r.AllowRemember || app.Exists("id:credential.remember") || !app.Exists("id:credential.secret") {
				t.Fatal("expected manual entry without Remember")
			}
			for _, id := range []string{"source.onepassword", "source.keychain", "manager.0"} {
				if app.Exists("id:credential."+id) != (tc.device == "") {
					t.Fatal("wrong source visibility", id)
				}
			}
		})
	}
}
