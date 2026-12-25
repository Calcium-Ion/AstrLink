package pluginapproval

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func project(t *testing.T, id string, a contract.PluginApproval) *Model {
	t.Helper()
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	m := New(&control.PendingPluginApproval{ID: id, Key: a.Plugin, Approval: data}, prefs.Preferences{Locale: prefs.LocaleEn})
	if m.Approval == nil {
		t.Fatal("rejected valid review")
	}
	return m
}

func enabled() contract.PluginApproval {
	return contract.PluginApproval{Plugin: "gate", Name: "Gate", Enable: true, AddedCapabilities: []string{"request.gate", "network", "ui.code", "future.action"}, AddedOrigins: []string{"http://192.0.2.7:80"}, Plaintext: []string{"http://192.0.2.7:80", "http://existing"}, Trusted: true, FailClosed: true}
}

func installReview() contract.PluginApproval {
	return contract.PluginApproval{Plugin: "memory", Name: "Memory", Install: &contract.PluginInstallReview{
		Key: "memory", Name: "Memory", Token: "private-token", ExpiresAt: "2026-10-23T13:00:00Z", APIVersion: 2, Version: "2.0.0", Kind: "provider", Author: "Example", Description: "A description",
		Source:       contract.PluginInstallSource{Kind: "github", Repository: "acme/memory", Subdir: "plugins/memory", RefKind: "tag", Ref: "v2", Commit: "0123456789abcdef", CommittedAt: "2026-10-01T12:00:00Z"},
		Capabilities: []string{"network", "ui.code"}, NetworkPurpose: "Read notes", Hooks: []string{}, Client: true, PluginBytes: 4096, ClientBytes: 1024,
		Dependencies: []contract.PluginDependency{{Name: "zod", Version: "3.22.4", Bytes: 600000}}, DependencyBytes: 600000,
		Replaces:  &contract.PluginInstallReplace{Origin: "builtin", Name: "Memory"},
		Warnings:  []contract.PluginInstallWarning{{Code: "install_scripts_skipped", Package: "pkg"}, {Code: "build_warning", Detail: "inspect"}, {Code: "unknown", Detail: "details"}},
		Changelog: "Added notes", Icon: "data:image/svg+xml,<script>alert()</script>",
	}}
}

func startView(t *testing.T, m *Model, actions Actions) (*nsgotest.App, *nsgotest.Surface, func(*Model)) {
	t.Helper()
	var update func(*Model)
	app := nsgotest.StartApp(t, func(cx *core.Scope) {
		desktop.OpenWindow(cx, desktop.WindowOptions{Width: 460, Height: 600, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
			return Mount(cx, m, actions, func(u func(*Model), _ func()) { update = u })
		})
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	return app, app.Surface("id:plugin.root"), func(m *Model) { update(m); app.Settle() }
}

func content(w *nsgotest.Surface) string {
	var b strings.Builder
	var visit func(*nsgotest.View)
	visit = func(v *nsgotest.View) {
		b.WriteString(v.Text)
		b.WriteByte('\n')
		for _, c := range v.Children {
			visit(c)
		}
	}
	visit(w.Find("id:plugin.root"))
	return b.String()
}
func expect(t *testing.T, w *nsgotest.Surface, want ...string) {
	t.Helper()
	text := content(w)
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q in %s", s, text)
		}
	}
}

func TestPluginApprovalSettings(t *testing.T) {
	m := project(t, "one", enabled())
	count := 0
	_, w, push := startView(t, m, Actions{Decide: func(id string, approve bool, kept *[]string) {
		count++
		if id == "one" && (!approve || kept == nil || *kept == nil || len(*kept) != 0) {
			t.Fatal("expected explicit empty selection")
		}
		if id == "two" && (approve || kept != nil) {
			t.Fatal("deny carried capabilities")
		}
	}})
	w.Focus("id:plugin.confirm")
	w.Key("Enter")
	if count != 0 {
		t.Fatal("Enter approved")
	}
	w.Press("id:plugin.cap.1")
	capID := w.Find("id:plugin.cap.1").ID
	m = m.WithSettings([]byte(`{"key":"gate","network_purpose":"Sync files","notice":"<script>literal</script>","metadata":[{"label":"Project","marker":"workspace"}]}`))
	push(m)
	expect(t, w, "Enable Gate", prefs.T(prefs.LocaleEn, "plugins.capabilities.requestGate"), "future.action", "Interface code has", "http://192.0.2.7:80 · plain HTTP", "Plain HTTP allowed to: http://existing", "privacy check is skipped", "request is refused", "In the plugin's words", "Sync files", "<script>literal</script>", "Project · session marker workspace")
	if c := w.Find("id:plugin.cap.1"); c.Props.Checked || c.ID != capID {
		t.Fatal("enrichment reset selection")
	}
	for _, i := range []int{0, 2, 3} {
		w.Press(fmt.Sprintf("id:plugin.cap.%d", i))
	}
	w.Press("id:plugin.confirm")
	if count != 1 || !w.Find("id:plugin.deny").Props.Disabled || !w.Find("id:plugin.confirm").Props.Disabled {
		t.Fatal("not latched")
	}
	w.Key("Space")
	if count != 1 {
		t.Fatal("double decision")
	}
	failed := *m
	failed.Failures++
	push(&failed)
	if !w.Exists("id:plugin.error") || w.Find("id:plugin.deny").Props.Disabled {
		t.Fatal("pre-take failure did not restore actions")
	}
	w.Scroll("id:plugin.scroll", 150)
	a := enabled()
	a.Enable = false
	push(project(t, "two", a).WithSettings([]byte(`{"key":"gate","network_purpose":"Sync","notice":"not on grant"}`)))
	expect(t, w, "Let Gate do more", "Allow", "Sync")
	if strings.Contains(content(w), "not on grant") || w.Exists("id:plugin.error") || !w.Find("id:plugin.cap.1").Props.Checked || w.Find("id:plugin.scroll").Offset.Y != 0 {
		t.Fatal("replacement retained state")
	}
	w.Press("id:plugin.deny")
	if count != 2 {
		t.Fatal("missing deny")
	}
	push(project(t, "three", contract.PluginApproval{Plugin: "gate", Name: "Gate", Enable: true}))
	expect(t, w, "asks for no capabilities")
}

func TestPluginApprovalInstall(t *testing.T) {
	m := project(t, "install", installReview())
	if m.icon != nil || m.Approval.Install.Token != "" || m.Approval.Install.Source.Commit != "" {
		t.Fatal("unsafe projection")
	}
	var link, decision string
	_, w, push := startView(t, m, Actions{OpenRepository: func(s string) { link = s }, Decide: func(id string, approved bool, kept *[]string) {
		if !approved || kept != nil {
			t.Fatal("partial install")
		}
		decision = id
	}})
	expect(t, w, "Install “Memory”", "Provider plugin", "2.0.0", "By Example", "A description", "acme/memory / plugins/memory", "Tag v2", "2026", "Read notes", "5 KB built", "Dependencies: 1, 586 KB", "did not run: pkg", "Build note: inspect", "details", "Replaces the builtin", "Brings interface code", "high-risk")
	for _, s := range []string{"private-token", "0123456789abcdef", "3.22.4", "Added notes", "script>alert"} {
		if strings.Contains(content(w), s) {
			t.Fatal("unexpected private or collapsed text")
		}
	}
	if len(w.QueryMounted("role:checkbox")) != 0 {
		t.Fatal("install shows checkboxes")
	}
	w.Press("id:plugin.repository")
	if link != "https://github.com/acme/memory" {
		t.Fatal("incorrect link")
	}
	for _, id := range []string{"id:plugin.dependencies", "id:plugin.changelog"} {
		w.ScrollIntoView(id)
		w.Press(id)
	}
	expect(t, w, "zod 3.22.4", "Added notes")
	w.Press("id:plugin.confirm")
	if decision != "install" {
		t.Fatal("not installed")
	}
	a := installReview()
	r := a.Install
	r.Replaces = &contract.PluginInstallReplace{Name: r.Name, Origin: "source", Repository: r.Source.Repository}
	r.Changes = &contract.PluginInstallChanges{FromVersion: "1.0", AddedCapabilities: []string{"ui.code"}, RemovedCapabilities: []string{"network"}, Client: "added", NetworkPurposeChanged: true, ChangedDependencies: []string{"zod"}}
	push(project(t, "update", a))
	expect(t, w, "Update “Memory”", "From 1.0 to 2.0.0", "Newly asks for", "No longer asks for", "Adds interface code", "network for changed", "Dependency changes: 1")
	a.Rollback = true
	push(project(t, "rollback", a))
	expect(t, w, "Roll back “Memory”", "From 1.0 back to 2.0.0")
	r.Source = contract.PluginInstallSource{Kind: "directory"}
	r.Token, r.ExpiresAt = "", ""
	push(project(t, "directory", a))
	expect(t, w, "The version the plugin directory held")
	w.Press("id:plugin.confirm")
	if decision != "directory" {
		t.Fatal("not rolled back")
	}
}

func TestPluginApprovalTask(t *testing.T) {
	a := installReview()
	r := a.Install
	r.Source = contract.PluginInstallSource{Kind: "market", Repository: "Gallery", Key: "photos", Ref: "v9"}
	r.Kind = "task"
	r.Task = &contract.PluginTask{Icon: "text:ab", FetchMode: "batch", Auth: "api_key", BaseURL: "https://example.com/api", AllowedHosts: []string{"example.com", "second.com", "second.com"},
		Protocols: []contract.PluginTaskProtocol{{Name: "openai_responses", Supports: []string{"stream", "sync"}}}, Routes: []contract.PluginTaskRoute{{Method: "POST", Path: "/vendor", Type: "submit"}}}
	for i := 1; i <= 13; i++ {
		r.Task.Models = append(r.Task.Models, fmt.Sprintf("model-%d", i))
		r.Dependencies = append(r.Dependencies, contract.PluginDependency{Name: fmt.Sprintf("library-%d", i), Version: "1.0.1"})
	}
	_, w, push := startView(t, project(t, "task", a), Actions{})
	expect(t, w, "AB", "Task plugin", "Gallery / photos", "Version v9", "/v1/responses", "streaming · synchronous", "POST /vendor · Submit", "model-12", "1 more", "API key", "https://example.com/api", "example.com, second.com")
	if strings.Contains(content(w), "model-13") || strings.Count(content(w), "second.com") != 1 {
		t.Fatal("model or host projection")
	}
	w.ScrollIntoView("id:plugin.models")
	w.Press("id:plugin.models")
	expect(t, w, "model-13", "Show fewer")
	w.Press("id:plugin.models")
	if strings.Contains(content(w), "model-13") {
		t.Fatal("failed to collapse")
	}
	w.ScrollIntoView("id:plugin.dependencies")
	w.Press("id:plugin.dependencies")
	expect(t, w, "library-13 1.0.1")
	r.Source = contract.PluginInstallSource{Kind: "local", URL: "/plugins/local"}
	push(project(t, "local", a))
	expect(t, w, "Local folder", "/plugins/local")
}

func TestPluginApprovalInvalid(t *testing.T) {
	_, w, push := startView(t, nil, Actions{})
	expect(t, w, "Reading the change")
	push(New(nil, prefs.Preferences{}))
	expect(t, w, "No plugin change")
	for _, raw := range []string{`bad`, `{}`, `{"plugin":"other","name":"Gate","enable":true}`, `{"plugin":"gate","enable":true}`, `{"plugin":"gate","name":"Gate","install":{"key":"gate"}}`, `{"plugin":"gate","name":"Gate","rollback":true,"enable":true}`} {
		push(New(&control.PendingPluginApproval{ID: "invalid", Key: "gate", Approval: []byte(raw)}, prefs.Preferences{}))
		if !w.Exists("id:plugin.invalid") || !w.Find("id:plugin.confirm").Props.Disabled {
			t.Fatal("invalid review actionable")
		}
	}
	a := installReview()
	a.Install.Key = "other"
	data, _ := json.Marshal(a)
	if New(&control.PendingPluginApproval{ID: "one", Key: a.Plugin, Approval: data}, prefs.Preferences{}).Approval != nil {
		t.Fatal("mismatch")
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if embeddedIcon("data:image/png;base64,"+base64.StdEncoding.EncodeToString(b.Bytes())) == nil || embeddedIcon("https://example.com/icon.png") != nil {
		t.Fatal("unsafe icon handling")
	}
}

func TestPluginApprovalLayout(t *testing.T) {
	for _, s := range []struct{ w, h, sw, sh core.Points }{{460, 600, 1280, 720}, {380, 420, 1024, 600}, {380, 420, 400, 540}} {
		for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
			for _, dark := range []bool{false, true} {
				t.Run(fmt.Sprintf("%vx%v/%v/%v/%v", s.w, s.h, s.sw, locale, dark), func(t *testing.T) {
					a := enabled()
					a.Name = strings.Repeat("A very long name ", 20)
					a.AddedOrigins = append(a.AddedOrigins, strings.Repeat("long-host.", 70))
					m := project(t, "test", a)
					m.Locale = locale
					m.ThemePref = prefs.ThemeLight
					if dark {
						m.ThemePref = prefs.ThemeDark
					}
					var update func(*Model)
					frame := core.Bounds{Size: core.Size{Width: s.sw, Height: s.sh}}
					app := nsgotest.StartApp(t, func(cx *core.Scope) {
						desktop.OpenWindow(cx, desktop.WindowOptions{Width: s.w, Height: s.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
							return Mount(cx, m, Actions{}, func(u func(*Model), _ func()) { update = u })
						})
					}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: frame, VisibleFrame: frame, Scale: 1}}}))
					w := app.Surface("id:plugin.root")
					body, footer := w.Find("id:plugin.scroll"), w.Find("id:plugin.footer").Frame
					t.Logf("body %v of %v, footer %v", body.Frame.Size.Height, s.h, footer.Size.Height)
					if body.Frame.Size.Height < s.h*.6 || body.Content.Height <= body.Frame.Size.Height || footer.Origin.Y+footer.Size.Height != s.h || w.Find("id:plugin.root").Style.Background != nativeui.Theme(dark).Background {
						t.Fatal(w.Dump())
					}
					w.Scroll("id:plugin.scroll", 100)
					if body.Offset.Y <= 0 || w.Find("id:plugin.footer").Frame != footer {
						t.Fatal("footer moved")
					}
					install := project(t, "next", installReview())
					install.Locale, install.ThemePref = locale, m.ThemePref
					update(install)
					app.Settle()
					body = w.Find("id:plugin.scroll")
					t.Logf("install body %v of %v", body.Frame.Size.Height, s.h)
					if body.Frame.Size.Height < s.h*.6 || body.Offset.Y != 0 || body.Content.Height <= body.Frame.Size.Height || w.Find("id:plugin.footer").Frame != footer {
						t.Fatal("install review lost usable height or footer")
					}
				})
			}
		}
	}
}
