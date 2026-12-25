package rawapproval

import (
	"math"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
)

type selection struct {
	id         string
	generation uint64
	locale     prefs.Locale
	dark       bool
}

type view struct {
	selection
	p                               nativeui.Palette
	model                           *core.Signal[*Model]
	actions                         Actions
	now                             *core.Signal[time.Time]
	password                        *core.Signal[string]
	usePassword, latched, dismissed *core.Signal[bool]
}

func (v view) t(key string, args ...string) string { return prefs.T(v.locale, key, args...) }
func (v view) client(name string) string {
	if name == "" {
		return v.t("rawAccess.unnamedClient")
	}
	return name
}
func (v view) date(t time.Time) string {
	if t.IsZero() {
		return v.t("common.unknown")
	}
	return nativeui.FormatLocalDateTime(v.locale, t)
}
func (v view) clear() {
	v.password.Set("")
	v.usePassword.Set(false)
	v.dismissed.Set(false)
}

func newView(cx *core.Scope, initial *Model, actions Actions) view {
	if initial == nil {
		initial = &Model{}
	}
	v := view{
		model: core.NewSignal(cx, initial), actions: actions,
		now:         core.NewSignal(cx, cx.WallTime()),
		password:    core.NewSignal(cx, ""),
		usePassword: core.NewSignal(cx, false),
		latched:     core.NewSignal(cx, false),
		dismissed:   core.NewSignal(cx, false),
	}
	cx.Cleanup(v.clear)
	return v
}

// Mount binds immutable snapshots to the native graph. Only a replacement
// selection or appearance change rebuilds the decision controls.
func Mount(cx *core.Scope, initial *Model, actions Actions, bind func(update func(*Model), reset func())) core.Node {
	v := newView(cx, initial, actions)
	cx.OnBackPress(func() bool {
		v.clear()
		if actions.Close != nil {
			actions.Close()
		}
		return true
	})
	scroll := &core.Ref{}
	if bind != nil {
		bind(func(m *Model) {
			if m == nil {
				return
			}
			cx.Post(func() {
				prev := v.model.Get()
				if prev.ItemGen != m.ItemGen || prev.Grant.ID != m.Grant.ID {
					v.clear()
					v.latched.Set(false)
					scroll.ScrollTo(core.Point{}, false)
				} else if prev.Completion != m.Completion {
					v.dismissed.Set(false)
					v.latched.Set(false)
					if m.Refusal == raw.OutcomeProofRequired || m.Refusal == raw.OutcomeBiometricUnavailable {
						v.password.Set("")
						v.usePassword.Set(true)
					}
				}
				if m.PasswordUnset || m.SealingLoading || (!v.usePassword.Get() && touchID(m)) {
					v.password.Set("")
				}
				v.model.Set(m)
				v.now.Set(cx.WallTime())
			})
		}, func() { cx.Post(func() { v.clear(); scroll.ScrollTo(core.Point{}, false) }) })
	}
	selected := core.NewMemo(cx, func() selection {
		m := v.model.Get()
		locale := m.Locale
		if locale == "" {
			locale = prefs.LocaleEn
		}
		return selection{m.Grant.ID, m.ItemGen, locale, m.ThemePref == prefs.ThemeDark || m.ThemePref != prefs.ThemeLight && cx.Env().Dark()}
	})
	v.clock(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		w := v
		w.selection = selected.Get()
		w.p = nativeui.Theme(w.dark)
		var footer core.Node
		if w.id != "" {
			footer = w.footer(cx)
		}
		return nativeui.WindowScaffold(cx, nativeui.WindowScaffoldProps{
			TestID: "raw.root", Label: w.t("host.window.rawAccessApproval"), Palette: w.p, Locale: w.locale, ScrollRef: scroll,
			Body: core.Group{core.Dynamic(w.details), w.active(cx)}, Footer: footer,
		})
	})
}

// Only the countdown labels, disabled states and expired rows observe now.
func (v view) clock(cx *core.Scope) {
	var expiredID string
	cx.Effect(func() {
		m, now := v.model.Get(), v.now.Get()
		interval := time.Second
		if m.RetryAt.After(now) {
			interval = 250 * time.Millisecond
		}
		next := func(t time.Time) {
			if t.After(now) {
				interval = min(interval, t.Sub(now))
			}
		}
		next(m.RetryAt)
		for _, g := range m.Active {
			next(g.ExpiresAt)
		}
		if expired(m.Grant.ExpiresAt, now) {
			if expiredID != m.Grant.ID && v.actions.Refresh != nil {
				expiredID = m.Grant.ID
				v.actions.Refresh()
			}
		} else {
			expiredID = ""
			next(m.Grant.ExpiresAt)
		}
		cx.AfterFunc(interval, func() { v.now.Set(cx.WallTime()) })
	})
}

func expired(end, now time.Time) bool { return !end.IsZero() && !end.After(now) }
func touchID(m *Model) bool           { return m.BiometricAvailable && m.BiometricEnrolled }
func (v view) line(text string) core.Text {
	return core.Text{Content: text, Style: core.Style{FontSize: v.p.Font.XS, Color: v.p.Secondary, LineHeightMultiple: 1.4}}
}

func (v view) details(cx *core.Scope) core.Node {
	m, p := v.model.Get(), v.p
	var nodes core.Group
	if m.LoadFailed {
		nodes = append(nodes, nativeui.NoticeRow(cx, p, nativeui.NoticeProps{TestID: "raw.loadError", Tone: nativeui.ToneDanger, Text: v.t("rawAccess.loadFailed", "message", v.t("common.retry"))}))
	}
	if m.FeedbackKey != "" {
		tone := nativeui.TonePositive
		if m.FeedbackKey == "rawAccess.denyFailed" || m.FeedbackKey == "rawAccess.active.revokeFailed" {
			tone = nativeui.ToneDanger
		}
		nodes = append(nodes, nativeui.NoticeRow(cx, p, nativeui.NoticeProps{TestID: "raw.feedback", Tone: tone, Text: v.t(m.FeedbackKey, "message", v.t("common.retry"), "client", v.client(m.FeedbackClient))}))
	}
	g := m.Grant
	if g.ID == "" {
		if m.Loaded {
			nodes = append(nodes, nativeui.SectionHeader(cx, p, v.t("rawAccess.emptyTitle"), nil), v.line(v.t("rawAccess.emptyDescription")))
		} else if !m.LoadFailed {
			nodes = append(nodes, v.line(v.t("common.loading")))
		}
		return nodes
	}
	nodes = append(nodes, core.Text{Content: v.t("rawAccess.title"), Role: core.RoleHeader, Style: core.Style{FontSize: p.Font.SM, FontWeight: core.FontWeightSemibold}})
	if m.Pending > 1 {
		nodes = append(nodes, nativeui.Badge(p, v.t("rawAccess.queued", "count", strconv.Itoa(m.Pending-1)), nativeui.TonePrimary))
	}
	model := m.RequestedModel
	if model == "" {
		model = v.t("common.unknown")
	}
	expires := nativeui.KeyValueRow(p, v.t("rawAccess.expires"), v.date(g.ExpiresAt), "raw.expires")
	if !g.ExpiresAt.IsZero() {
		countdown := v.line("")
		countdown.TestID = "raw.countdown"
		countdown.ContentFunc = func() string { return nativeui.FormatCountdown(g.ExpiresAt.Sub(v.now.Get())) }
		expires.Children = append(expires.Children, countdown)
	}
	nodes = append(nodes, nativeui.DetailCard(p, "raw.request",
		v.line(v.t("rawAccess.description", "client", v.client(g.ClientName))),
		nativeui.Divider(p),
		nativeui.KeyValueRow(p, v.t("rawAccess.request"), g.RequestID, "raw.requestID"),
		nativeui.KeyValueRow(p, v.t("rawAccess.model"), model, "raw.model"),
		nativeui.KeyValueRow(p, v.t("rawAccess.requestTime"), v.date(m.StartedAt), "raw.started"),
		expires,
		nativeui.SectionHeader(cx, p, v.t("rawAccess.reason"), nil),
		core.Scroll{TestID: "raw.reason", Style: core.Style{MaxHeight: core.Pt(96)}, Children: []core.Node{v.line(g.Reason)}},
	))
	for _, hint := range []struct {
		key  string
		tone nativeui.Tone
	}{
		{"onceHint", nativeui.TonePrimary}, {"timedWarning", nativeui.ToneWarning}, {"providerWarning", nativeui.ToneWarning},
	} {
		nodes = append(nodes, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "raw." + hint.key, Body: v.t("rawAccess." + hint.key), Tone: hint.tone}))
	}
	nodes = append(nodes, v.line(v.t("rawAccess.closeHint")), core.Show{
		When: func() bool { return !m.SealingLoading && !m.PasswordUnset && (!touchID(m) || v.usePassword.Get()) },
		Then: func(*core.Scope) core.Node { return v.line(v.t("rawAccess.proofPassword")) },
	})
	if m.PasswordUnset {
		nodes = append(nodes, nativeui.RiskCallout(cx, p, nativeui.RiskCalloutProps{TestID: "raw.unreachable", Body: v.t("rawAccess.proofUnavailable")}))
	}
	return nodes
}

func (v view) active(cx *core.Scope) core.Node {
	rows := core.NewMemoFunc(cx, func() []Active {
		var result []Active
		for _, g := range v.model.Get().Active {
			if !expired(g.ExpiresAt, v.now.Get()) {
				result = append(result, g)
			}
		}
		return result
	}, slices.Equal[[]Active])
	return core.Show{When: func() bool { return len(rows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return nativeui.DetailCard(v.p, "raw.active", nativeui.SectionHeader(cx, v.p, v.t("rawAccess.active.title"), nil),
			v.line(v.t("rawAccess.active.closeKeeps")),
			core.Each(rows.Get, func(g Active) string { return g.ID }, func(cx *core.Scope, get func() Active, index func() int) core.Node {
				id := get().ID
				name := v.line("")
				name.ContentFunc = func() string { return v.client(get().ClientName) }
				remaining := v.line("")
				remaining.ContentFunc = func() string {
					g := get()
					scope := v.t("rawAccess.active.scopeRequest")
					if g.Scope == "all_requests" {
						scope = v.t("rawAccess.active.scopeAll")
					}
					end := v.t("rawAccess.active.untilLock")
					if !g.ExpiresAt.IsZero() {
						end = v.t("rawAccess.active.remaining", "time", nativeui.FormatCountdown(g.ExpiresAt.Sub(v.now.Get())))
					}
					return scope + " · " + end
				}
				revoke := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{Label: v.t("rawAccess.active.revoke"), Variant: nativeui.Outline, OnPress: func() {
					if !get().Revoking && !expired(get().ExpiresAt, cx.WallTime()) && v.actions.Revoke != nil {
						v.actions.Revoke(id)
					}
				}})
				revoke.Disabled = func() bool { return get().Revoking }
				revoke.Label = ""
				revoke.LabelFunc = func() string { return v.t("rawAccess.active.revoke") + " · " + strconv.Itoa(index()+1) }
				button := revoke.Render(cx).(core.View)
				button.TestIDFunc = func() string { return "raw.revoke." + strconv.Itoa(index()) }
				return core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{name, remaining}}, button,
				}}
			}))
	}}
}

func (v view) footer(cx *core.Scope) core.Node {
	busy := func() bool { return v.latched.Get() || v.model.Get().Busy }
	password := func() bool { return !touchID(v.model.Get()) || v.usePassword.Get() }
	tooLong := func() bool { return utf8.RuneCountInString(v.password.Get()) > 128 }
	canProve := func() bool { return !v.model.Get().PasswordUnset && !v.model.Get().SealingLoading }
	proof := core.Show{When: canProve, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{
				core.Show{When: password, Then: func(cx *core.Scope) core.Node {
					return nativeui.PasswordInput(cx, v.p, nativeui.PasswordInputProps{
						TestID: "raw.password", Label: v.t("proofDialog.passwordLabel"), Placeholder: v.t("proofDialog.passwordLabel"),
						Value: v.password.Get, OnChange: func(s string) {
							if !busy() {
								v.password.Set(s)
							}
						}, Disabled: busy, Invalid: tooLong,
					})
				}, Else: func(*core.Scope) core.Node { return v.line(v.t("rawAccess.proofTouchId")) }},
			}},
			core.Show{When: func() bool { return touchID(v.model.Get()) }, Then: func(cx *core.Scope) core.Node {
				b := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{TestID: "raw.switch", Variant: nativeui.Ghost, LabelFunc: func() string {
					if password() {
						return v.t("rawAccess.useTouchId")
					}
					return v.t("rawAccess.usePassword")
				}, OnPress: func() {
					if !busy() {
						v.password.Set("")
						v.usePassword.Set(!v.usePassword.Get())
						v.dismissed.Set(true)
					}
				}})
				b.Disabled = busy
				return b
			}},
		}}
	}}
	message := func() string {
		m := v.model.Get()
		if tooLong() {
			return v.t("rawSealing.tooLong", "max", "128")
		}
		if d := m.RetryAt.Sub(v.now.Get()); d > 0 {
			return v.t("proofDialog.backoff", "seconds", strconv.Itoa(int(math.Ceil(d.Seconds()))))
		}
		if m.ErrorKey != "" && !v.dismissed.Get() {
			return v.t(m.ErrorKey)
		}
		return ""
	}
	errorLine := core.Show{When: func() bool { return message() != "" }, Then: func(*core.Scope) core.Node {
		line := v.line("")
		line.TestID = "raw.proofError"
		line.Style.Color = v.p.DangerForeground
		line.ContentFunc = message
		return line
	}}
	button := func(decision, key string) core.Node {
		disabled := func() bool {
			m := v.model.Get()
			return m.ItemGen != v.generation || m.Grant.ID != v.id || busy() || expired(m.Grant.ExpiresAt, v.now.Get()) ||
				decision != "deny" && (!canProve() || m.RetryAt.After(v.now.Get()) || password() && (v.password.Get() == "" || tooLong()))
		}
		submit := func() {
			if disabled() || expired(v.model.Get().Grant.ExpiresAt, cx.WallTime()) || v.actions.Decide == nil {
				return
			}
			var arg *raw.ProofArg
			if decision != "deny" {
				if password() {
					arg = &raw.ProofArg{Kind: "password", Password: new(v.password.Get())}
				} else {
					arg = &raw.ProofArg{Kind: "biometric"}
				}
			}
			v.latched.Set(true)
			v.password.Set("")
			v.actions.Decide(v.generation, v.id, decision, arg)
		}
		variant := nativeui.Outline
		if decision == "once" {
			variant = nativeui.Primary
		}
		b := nativeui.ActionButton(cx, v.p, nativeui.ActionButtonProps{TestID: "raw." + decision, Label: v.t("rawAccess." + key), Variant: variant, OnPress: submit})
		b.Disabled = disabled
		b.Style.FlexBasis = core.Pt(0)
		b.Style.FlexGrow = 1
		return b
	}
	row := func(a, b core.Node) core.Node {
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{a, b}}
	}
	return core.Group{proof, errorLine, row(button("once", "once"), button("until_lock", "untilLock")), row(button("window_1h", "window1h"), button("deny", "deny"))}
}
