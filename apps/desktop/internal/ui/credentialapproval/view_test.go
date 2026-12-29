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
				r.Session, r.SwitchAccount = "Claude Code · b0a826fb", true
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
	r.Session = "Claude Code · b0a826fb"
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
		return Mount(cx, r, review, prefs.Default(0), func(apply func(prefs.Preferences)) {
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
