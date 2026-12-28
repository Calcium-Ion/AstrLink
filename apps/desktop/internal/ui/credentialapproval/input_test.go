package credentialapproval

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func inputRequest(t *testing.T, process bool) credentialbroker.BrokerApproval {
	t.Helper()
	raw := `{"reason":"Draft expense report","fields":[{"id":"project","label":"Project","type":"text"}],"target":{"type":"placeholder"}}`
	if process {
		raw = `{"reason":"Check local backup","fields":[{"id":"account","label":"Account","type":"text"},{"id":"password","label":"Password","type":"secret"}],"target":{"type":"process","program":"backupctl","args":["verify","--account",{"field":"account"}],"stdin":{"field":"password"}}}`
	}
	in, err := agentinput.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	q := request("fields", "Passwords")
	q.Reason, q.Resource, q.Host = in.Reason, "WSL · Alpine", ""
	q.Input, q.Fields = in, in.Fields
	if process {
		q.Host = "/usr/bin/backupctl"
	}
	return q
}

func TestDirectAndProcessForm(t *testing.T) {
	for _, process := range []bool{false, true} {
		t.Run(fmt.Sprint(process), func(t *testing.T) {
			r := inputRequest(t, process)
			app, answers := fixture(t, r, credentialbroker.Review{})
			if app.Exists("id:credential.remember") || app.Exists("id:credential.secret") || app.Exists("id:credential.manager.0") != process || !app.Exists("text:"+prefs.T(prefs.Default(0).Locale, "broker."+r.Input.Kind)+" · "+r.Resource) {
				t.Fatal("wrong controls for local request")
			}
			app.Type("id:credential.field.0", "Example")
			values := []string{"Example"}
			if process {
				if app.Find("id:credential.program").Text != r.Host || !app.Exists("text:"+r.Input.Preview()) || !app.Find("id:credential.field.1").Input.Masked || !app.Find("id:credential.allow").Props.Disabled {
					t.Fatal("missing executable review")
				}
				app.Type("id:credential.field.1", "fixture-only")
				app.Press("id:credential.trust")
				values = append(values, "fixture-only")
			}
			if app.Find("id:credential.allow").Props.Disabled {
				t.Fatal("cannot approve")
			}
			app.Press("id:credential.allow")
			got := decision(t, app, answers)
			if !slices.Equal(got.Values, values) || got.Source != "manual" || got.Remember || got.TrustProgram != process || app.Find("id:credential.field.0").Text != "" {
				t.Fatal("incorrect approval or uncleared inputs")
			}
		})
	}
}

func TestProtectedSourceCannotBeEdited(t *testing.T) {
	r := inputRequest(t, true)
	in, err := agentinput.Parse([]byte(`{"reason":"Verify project","fields":[{"id":"project","type":"text","label":"Project","placeholder":"<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"}],"target":{"type":"process","program":"backupctl","stdin":{"field":"project"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Input, r.Fields = in, in.Fields
	app, answers := fixture(t, r, credentialbroker.Review{})
	if !app.Exists("id:credential.protected.0") || app.Exists("id:credential.field.0") || app.Exists("text:"+in.Fields[0].Placeholder) || !app.Find("id:credential.allow").Props.Disabled {
		t.Fatal("expected a read-only field and explicit program approval")
	}
	app.Press("id:credential.trust")
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if !got.TrustProgram || !slices.Equal(got.Values, []string{""}) {
		t.Fatal("review supplied a replacement value")
	}
}

func TestChinesePrivateInputReview(t *testing.T) {
	for _, process := range []bool{false, true} {
		t.Run(fmt.Sprint(process), func(t *testing.T) {
			r := inputRequest(t, process)
			r.Agent = "Codex"
			r.Resource = "macOS · Codex · 12345678"
			if process {
				in, err := agentinput.Parse([]byte(`{"reason":"检查测试输入","fields":[{"id":"sample","type":"text","label":"测试文本","placeholder":"<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"}],"target":{"type":"process","program":"grep","args":["-Ev","^$|^<PRIVATE_CUSTOM_INPUT_"],"stdin":{"field":"sample"}}}`))
				if err != nil {
					t.Fatal(err)
				}
				r.Host, r.Input, r.Fields, r.Reason = "/usr/bin/grep", in, in.Fields, in.Reason
			}
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: prefs.LocaleZhCN}, nil)
			}, nsgotest.Size(496, 980), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
			labels := []string{"申请理由"}
			action := "生成占位符"
			if process {
				action = "运行一次"
				labels = append(labels, "Codex 请求运行本机命令", "程序路径", "命令参数",
					"仅返回退出状态，不返回程序输出。", "{sample} · 标准输入 · 第 1 行",
					"来自本会话的受保护输入，使用后失效。", "我信任这个程序和以上参数")
			} else {
				labels = append(labels, "Codex 请你填写信息", "project · 仅向 Agent 返回占位符")
			}
			for _, label := range labels {
				if !app.Exists("text:" + label) {
					t.Errorf("missing translated review label %q", label)
				}
			}
			if app.Find("id:credential.allow").Props.Label != action || app.Find("id:credential.deny").Props.Label != "拒绝" {
				t.Error("review actions are not localized")
			}
		})
	}
}

func terminalRequest(t *testing.T) credentialbroker.BrokerApproval {
	t.Helper()
	form, err := agentinput.Parse([]byte(`{"reason":"检查预发布服务器","fields":[{"id":"pass","label":"登录密码","type":"secret"}],"target":{"type":"terminal","program":"ssh","args":["example.invalid","df","-h","/"],"prompt":{"field":"pass","match":"Login password:","via":"askpass"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r := request("fields", "Passwords")
	r.Agent, r.Host, r.Resource = "Codex", "/usr/bin/ssh", "macOS"
	r.Input, r.Fields, r.Reason = form, form.Fields, form.Reason
	return r
}

func TestTerminalReview(t *testing.T) {
	r := terminalRequest(t)
	app, answers := fixture(t, r, credentialbroker.Review{})
	if app.Exists("id:credential.remember") || app.Exists("id:credential.trust") || !app.Find("id:credential.field.0").Input.Masked || !app.Find("id:credential.output").Props.Checked {
		t.Fatal("wrong terminal controls")
	}
	line := app.Find("id:credential.prompt")
	if !strings.Contains(line.Text, "Login password:") || !strings.Contains(line.Text, "{pass}") {
		t.Fatal("prompt or highlighted destination missing")
	}
	app.Type("id:credential.field.0", "fixture-secret")
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if !r.ValidInput(got) || got.Remember || !got.FilteredOutput || !got.TrustProgram || app.Find("id:credential.field.0").Text != "" {
		t.Fatal("wrong terminal consent")
	}
}

func TestSudoPasswordWindow(t *testing.T) {
	form, err := agentinput.Parse([]byte(`{"reason":"检查命令身份","target":{"type":"terminal","program":"sudo","args":["/usr/bin/id","-u"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	r := request("fields")
	r.Agent, r.Host, r.Resource = "Codex", form.Program, map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "WSL · Ubuntu"}[runtime.GOOS]
	r.Input, r.Fields, r.Reason = form, form.Fields, form.Reason
	app, answers := fixture(t, r, credentialbroker.Review{})
	if app.Exists("id:credential.remember") || app.Exists("id:credential.trust") || app.Exists("id:credential.prompt") ||
		!app.Find("id:credential.field.0").Input.Masked || app.Exists("id:credential.field.1") ||
		app.Find("id:credential.program").Text != "/usr/bin/sudo" || app.Find("id:credential.args").Text != form.Preview() ||
		!app.Exists("text:"+form.Reason) {
		t.Fatal("expected one masked field with the actual sudo command and purpose")
	}
	app.Type("id:credential.field.0", "test-only")
	app.Press("id:credential.allow")
	got := decision(t, app, answers)
	if !r.ValidInput(got) || got.Remember || app.Find("id:credential.field.0").Text != "" {
		t.Fatal("sudo submission must be one-shot")
	}
	testTerminalLayout(t, r)
}

func TestAPIReviewShowsTheActualGrantScope(t *testing.T) {
	r := request("bearer")
	r.Session = "Claude Code · 12345678"
	r.Resource = "/v1/accounts/a/balance"
	r.ReusePath = "/v1/accounts/a/*"
	app, _ := fixture(t, r, credentialbroker.Review{})
	if !app.Exists("text:{api_key}") {
		t.Fatal("API key destination missing")
	}
	for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
		if !strings.Contains(prefs.T(locale, "broker.scope", "path", r.ReusePath), r.ReusePath) {
			t.Fatalf("missing grant path in %s", locale)
		}
	}
}

func TestAPIWriteReview(t *testing.T) {
	r := request("fields")
	r.Method, r.Resource = "PATCH", "/v1/profile"
	r.Fields = []credentialbroker.InputField{{ID: "name", Type: "text", Label: "Project", Placeholder: "<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"}, {ID: "org", Type: "text", Label: "Tenant", Header: "X-Tenant"}}
	r.BodyPaths = []string{`$["profile"]["name"]`, ""}
	r.BodyPreview = `{"profile":{"name":{"field":"name"},"note":"` + strings.Repeat("x", 1024) + `"}}`
	for _, size := range []struct{ w, h, sw, sh core.Points }{{560, 656, 1280, 720}, {560, 536, 1024, 600}, {380, 360, 400, 520}} {
		for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%vx%v/%s", size.sw, size.sh, locale), func(t *testing.T) {
				display := core.Bounds{Size: core.Size{Width: size.sw, Height: size.sh}}
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.w, Height: size.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
						return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: locale}, nil)
					})
				}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}))
				s := app.Surface("id:credential.root")
				scroll, footer := s.Find("id:credential.scroll"), s.Find("id:credential.footer").Frame
				t.Logf("request %.1f / %.1f pt, footer %.1f", scroll.Frame.Size.Height, size.h, footer.Size.Height)
				if scroll.Frame.Size.Height < size.h*.6 || s.Find("id:credential.resource").Text != "PATCH /v1/profile" ||
					len(s.QueryMounted("text:"+r.BodyPreview)) != 1 || len(s.QueryMounted("id:credential.remember")) != 0 ||
					!s.Exists("text:"+prefs.T(locale, "broker.sendOnce", "method", "PATCH")) || len(s.QueryMounted("text:"+prefs.T(locale, "broker.writeWarning", "method", "PATCH"))) != 1 {
					t.Fatal("method, template or per-write consent missing")
				}
				s.Scroll("id:credential.scroll", scroll.Content.Height)
				if !s.Exists("id:credential.field.1") || s.Exists("id:credential.field.0") || len(s.QueryMounted("text:{name} · JSON · "+r.BodyPaths[0])) != 1 ||
					len(s.QueryMounted("text:{org} · X-Tenant")) != 1 || s.Find("id:credential.footer").Frame != footer {
					t.Fatal("missing or editable protected destination")
				}
			})
		}
	}
}

func TestTerminalPromptStep(t *testing.T) {
	req, err := agentinput.Parse([]byte(`{"reason":"Select the project","fields":[{"id":"team","type":"text","label":"Team"},{"id":"project","type":"text","label":"Project","placeholder":"<PRIVATE_CUSTOM_INPUT_0123456789abcdef>"}],"target":{"type":"terminal","program":"example","prompts":[{"field":"team","via":"stdin","match":"Team:"},{"field":"project","via":"stdin","match":"Project:"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	r := request("fields")
	r.Input = req.ReviewStep(1)
	r.Fields, r.Reason, r.Host = r.Input.Fields, req.Reason, "/usr/bin/example"
	app, _ := fixture(t, r, credentialbroker.Review{})
	if !app.Exists("text:"+prefs.T(prefs.Default(0).Locale, "broker.promptStep", "current", "2", "total", "2")) ||
		!app.Exists("id:credential.protected.0") || app.Exists("text:Team") || !strings.Contains(app.Find("id:credential.prompt").Text, "Project:") {
		t.Fatal("expected the current prompt only")
	}
}

func TestTerminalReviewLayout(t *testing.T) {
	testTerminalLayout(t, terminalRequest(t))
}

func testTerminalLayout(t *testing.T, r credentialbroker.BrokerApproval) {
	t.Helper()
	r.Reason = strings.Repeat("检查预发布服务器", 18)
	for _, size := range []struct{ w, h, sw, sh core.Points }{{560, 656, 1280, 720}, {560, 536, 1024, 600}, {380, 360, 400, 520}} {
		for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%vx%v/%v", size.sw, size.sh, locale), func(t *testing.T) {
				display := core.Bounds{Size: core.Size{Width: size.sw, Height: size.sh}}
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.w, Height: size.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
						return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: locale}, nil)
					})
				}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}))
				s := app.Surface("id:credential.root")
				body, footer := s.Find("id:credential.scroll"), s.Find("id:credential.footer").Frame
				t.Logf("review %.1f / %.1f pt, footer %.1f", body.Frame.Size.Height, size.h, footer.Size.Height)
				if body.Frame.Size.Height < size.h*.6 || footer.Origin.Y+footer.Size.Height != size.h || !s.Exists("text:"+prefs.T(locale, "broker.fillOnce")) {
					t.Fatal("terminal review clipped or untranslated")
				}
				if r.Input.IsSudo() {
					if !s.Exists("text:"+r.Agent+" · "+prefs.T(locale, "broker.sudoRequest")) || len(s.QueryMounted("text:"+prefs.T(locale, "broker.sudoWarning"))) != 1 {
						t.Fatal("missing localized sudo details")
					}
				} else if len(s.QueryMounted("id:credential.prompt")) != 1 {
					t.Fatal("missing prompt")
				}
				if body.Content.Height > body.Frame.Size.Height {
					s.Scroll("id:credential.scroll", body.Content.Height)
				}
				if !s.Exists("id:credential.field.0") || s.Find("id:credential.footer").Frame != footer {
					t.Fatal("input unreachable")
				}
			})
		}
	}
}

func TestProcessReviewLayout(t *testing.T) {
	for _, size := range []struct{ w, h, sw, sh core.Points }{{496, 540, 1280, 720}, {496, 500, 1024, 600}, {380, 360, 400, 520}} {
		for _, locale := range []prefs.Locale{prefs.LocaleEn, prefs.LocaleZhCN, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%vx%v/%v", size.sw, size.sh, locale), func(t *testing.T) {
				r := inputRequest(t, true)
				r.Reason = strings.Repeat("查看最近备份", 25)
				display := core.Bounds{Size: core.Size{Width: size.sw, Height: size.sh}}
				env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{{ID: "main", Main: true, Frame: display, VisibleFrame: display, Scale: 1}}}
				app := nsgotest.StartApp(t, func(cx *core.Scope) {
					desktop.OpenWindow(cx, desktop.WindowOptions{Width: size.w, Height: size.h, TitleBar: desktop.TitleBarDefault}, func(cx *core.Scope) core.Node {
						return Mount(cx, r, credentialbroker.Review{}, prefs.Preferences{Locale: locale}, nil)
					})
				}, nsgotest.Environment(env))
				w := app.Surface("id:credential.root")
				body, footer := w.Find("id:credential.scroll"), w.Find("id:credential.footer").Frame
				t.Logf("body %.1f of %.1f pt, footer %.1f pt", body.Frame.Size.Height, size.h, footer.Size.Height)
				if body.Frame.Size.Height < size.h*.6 || footer.Origin.Y+footer.Size.Height != size.h || len(w.QueryMounted("text:{account} · "+prefs.T(locale, "broker.toArgument", "position", "3"))) != 1 || len(w.QueryMounted("text:{password} · "+prefs.T(locale, "broker.toStdin", "position", "1"))) != 1 {
					t.Fatal("missing bindings or clipped review")
				}
				w.Scroll("id:credential.scroll", body.Content.Height)
				if !w.Exists("id:credential.trust") || w.Find("id:credential.footer").Frame != footer {
					t.Fatal("approval controls inaccessible")
				}
			})
		}
	}
}

func TestReviewMarksOnlyBoundFieldsAndAllowsStatusOnly(t *testing.T) {
	for _, filtered := range []bool{true, false} {
		t.Run(fmt.Sprint(filtered), func(t *testing.T) {
			r := inputRequest(t, true)
			in, err := agentinput.Parse([]byte(`{"reason":"Log in","fields":[{"id":"account","type":"text","label":"Account"},{"id":"password","type":"secret","label":"Password"}],"target":{"type":"process","program":"example","args":["{account}","--user",{"field":"account"}],"stdin":{"field":"password"},"output":"filtered"}}`))
			if err != nil {
				t.Fatal(err)
			}
			r.Input, r.Fields = in, in.Fields
			r.Host = "/usr/local/bin/example → /Applications/Example.app/Contents/MacOS/tools"
			app, answers := fixture(t, r, credentialbroker.Review{})
			if app.Find("id:credential.program").Text != "/usr/local/bin/example" || !app.Exists("id:credential.resolved") || !app.Find("id:credential.output").Props.Checked {
				t.Fatal("missing review details")
			}
			app.Type("id:credential.field.0", "fixture-user")
			app.Type("id:credential.field.1", "fixture-secret")
			for id, field := range map[string]string{"credential.args": "{account}", "credential.stdin": "{password}"} {
				line := app.Find("id:" + id)
				if strings.Contains(line.Text, "fixture") {
					t.Fatal("raw input in command preview")
				}
				marked := 0
				for _, span := range line.Spans {
					if core.Color(span.Background.Color) == nativeui.Theme(false).Mark && strings.Contains(line.Text[span.Start:span.End], field) {
						if strings.Contains(line.Text[span.Start:span.End], `"`) {
							t.Fatal("literal styled as a field")
						}
						marked++
					}
				}
				if marked != 1 {
					t.Fatalf("expected one bound highlight in %s, got %d", id, marked)
				}
			}
			if !filtered {
				app.Press("id:credential.output")
			}
			app.Press("id:credential.trust")
			app.Press("id:credential.allow")
			if decision(t, app, answers).FilteredOutput != filtered {
				t.Fatal("output preference lost")
			}
		})
	}
}
