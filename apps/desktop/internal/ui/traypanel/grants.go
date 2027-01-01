package traypanel

import (
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

func hasNotices(m *Model) bool {
	return len(m.Notices) > 0 || m.ErrorText != "" || m.PendingCredential != nil ||
		m.Phase == PhaseReady && (m.ACPPending.TurnCount > 0 || m.ACPPending.ConfigCount > 0)
}

func (v panel) notices(cx *core.Scope, a appearance) core.Node {
	p := a.Palette
	rows := core.Each(func() []Notice { return v.model.Get().Notices }, func(n Notice) string { return n.ID },
		func(cx *core.Scope, get func() Notice, _ func() int) core.Node {
			return v.notice(cx, a, get)
		})
	errorText := func() string { return v.model.Get().ErrorText }
	nodes := []core.Node{v.pendingCredential(cx, a), rows, core.Show{
		When: func() bool { return errorText() != "" },
		Then: func(*core.Scope) core.Node {
			err := line("", p.Font.XS, p.DangerForeground)
			err.ContentFunc, err.TestID, err.MaxLines = errorText, "tray.error", 2
			return err
		},
	}}
	for _, link := range []struct {
		id, key string
		count   func() int
		open    func()
	}{
		{"activity", "acpRelay.views.activity", func() int { return v.model.Get().ACPPending.TurnCount }, v.actions.OpenACPActivity},
		{"changes", "acpRelay.roles.changes", func() int { return v.model.Get().ACPPending.ConfigCount }, v.actions.OpenACPChanges},
	} {
		nodes = append(nodes, core.Show{
			When: func() bool { return v.model.Get().Phase == PhaseReady && link.count() > 0 },
			Then: func(cx *core.Scope) core.Node {
				return nativeui.NoticeRow(cx, p, nativeui.NoticeProps{
					TestID: "tray.acp." + link.id, Tone: ToneWarning,
					TextFunc:    func() string { return a.t("acpRelay.title") + " · " + a.plural("acpRelay.pending", link.count()) },
					ActionLabel: a.t(link.key), OnAction: link.open,
				})
			},
		})
	}
	return core.View{Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Bottom: 10}, Gap: 5}, Children: nodes}
}

func (v panel) pendingCredential(cx *core.Scope, a appearance) core.Node {
	p := a.Palette
	// Credential projections are immutable for the lifetime of an ID.
	// Keep the focused action mounted during unrelated tray refreshes.
	pending := core.NewMemoFunc(cx, func() *PendingCredential { return v.model.Get().PendingCredential },
		func(x, y *PendingCredential) bool { return x == y || x != nil && y != nil && x.ID == y.ID })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c := pending.Get()
		if c == nil {
			return nil
		}
		// Capture the displayed ID, even when another request replaces
		// this one without an intervening empty model.
		id := c.ID
		title := a.t("tray.credentialPendingTitle")
		caller := c.Agent
		if caller == "" {
			caller = a.t("broker.unknownCaller")
		}
		target := c.Host
		if c.Kind != "" {
			target = a.t("broker." + c.Kind)
		}
		detail := caller + " → " + target
		if c.RemoteDeviceName != "" {
			title = a.t("tray.remoteCredentialPendingTitle", "device", c.RemoteDeviceName)
			detail = a.t("tray.remoteCredentialPendingSummary", "device", c.RemoteDeviceName)
		}
		header := core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
			Children: []core.Node{
				core.Icon{SVGFunc: lucide.Lock, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: p.AccentForeground, FlexShrink: core.Shrink(0)}},
				core.Text{
					Content: title,
					Style:   core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightSemibold, Color: p.AccentForeground, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				},
				core.Text{
					TestID: "tray.credential.timer",
					ContentFunc: func() string {
						if c.ExpiresAt == nil {
							return ""
						}
						return nativeui.FormatCountdown(c.ExpiresAt.Sub(v.now.Get()))
					},
					Style: core.Style{FontSize: p.Font.Micro, FontWeight: core.FontWeightMedium, Color: p.AccentForeground},
				},
			},
		}
		summary := core.Text{
			MaxLines: 1, Content: detail,
			Style: core.Style{FontSize: p.Font.XS, FontWeight: core.FontWeightMedium, Color: p.Foreground},
		}
		openBtn := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
			TestID: "tray.credential.open", Label: a.t("tray.credentialOpen"), Variant: nativeui.Primary,
			OnPress: func() { v.actions.OpenCredentialApproval(id) },
		})
		openBtn.Style.FlexGrow = 1
		openBtn.Style.FlexBasis = core.Pt(0)
		denyBtn := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
			TestID: "tray.credential.deny", Label: a.t("tray.credentialDeny"), Variant: nativeui.Outline,
			OnPress: func() { v.actions.DenyCredentialApproval(id) },
		})
		return core.View{
			TestID: "tray.credential.pending",
			Style: core.Style{
				Padding: core.Symmetric(9, 10), Gap: 6, CornerRadius: p.Radii.LG,
				Background: p.Accent, BorderWidth: 1, BorderColor: p.Border,
			},
			Children: []core.Node{
				header, summary,
				core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{openBtn, denyBtn}},
			},
		}
	})
}

func (v panel) notice(cx *core.Scope, a appearance, get func() Notice) core.Node {
	p := a.Palette
	key := get().ID
	if key == "observer" || key == "observed" {
		return core.Dynamic(func(*core.Scope) core.Node {
			badge := nativeui.Badge(p, get().Text, TonePrimary)
			badge.TestID = "tray.notice." + key
			badge.Style.Direction = core.Row
			badge.Style.AlignItems = core.AlignCenter
			badge.Style.Gap = 4
			badge.Children = append([]core.Node{core.Icon{SVG: lucide.Eye(), Style: core.Style{Color: p.Primary, FontSize: 12}}}, badge.Children...)
			return badge
		})
	}
	target := core.NewMemo(cx, func() string { return get().ActionTarget })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := "tray.notice." + key
		var action func()
		switch target.Get() {
		case "raw_access", "rawAccess", "raw":
			id, action = "tray.raw.open", v.actions.OpenRawAccess
		case "open", "main":
			action = v.actions.OpenMain
		}
		return nativeui.NoticeRow(cx, p, nativeui.NoticeProps{
			TestID: id, OnAction: action, ToneFunc: func() Tone { return get().Tone },
			TextFunc: func() string { return get().Text }, ActionLabelFunc: func() string { return get().ActionLabel },
		})
	})
}

func grantsEqual(a, b []RawGrant) bool {
	return slices.EqualFunc(a, b, func(x, y RawGrant) bool {
		return x.ID == y.ID && x.ClientName == y.ClientName && x.ScopeLabel == y.ScopeLabel &&
			x.ExpiresLabel == y.ExpiresLabel && x.Revoking == y.Revoking && timePtrEqual(x.ExpiresAt, y.ExpiresAt)
	})
}

func (v panel) grants(cx *core.Scope) core.Node {
	active := core.NewMemoFunc(cx, func() []RawGrant {
		var grants []RawGrant
		for _, g := range v.model.Get().RawGrants {
			if g.ExpiresAt == nil || g.ExpiresAt.After(v.now.Get()) {
				grants = append(grants, g)
			}
		}
		return grants
	}, grantsEqual)
	errText := core.NewMemo(cx, func() string { return v.model.Get().RawGrantsError })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a := v.look.Get()
		p := a.Palette
		return core.Group{
			core.Show{When: func() bool { return len(active.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return section(p, "tray.grants", nativeui.SectionHeader(cx, p, a.t("tray.rawGrantsTitle"), nil),
					core.Each(active.Get, func(g RawGrant) string { return g.ID }, func(cx *core.Scope, get func() RawGrant, index func() int) core.Node {
						return v.grantRow(cx, a, get, index)
					}))
			}},
			core.Dynamic(func(*core.Scope) core.Node {
				if msg := errText.Get(); msg != "" {
					return section(p, "tray.grants.error", line(msg, p.Font.XS, p.DangerForeground))
				}
				return nil
			}),
		}
	})
}

func (v panel) grantRow(cx *core.Scope, a appearance, get func() RawGrant, index func() int) core.Node {
	p := a.Palette
	id := func() string { return "tray.grant." + strconv.Itoa(index()) }
	name := core.NewMemo(cx, func() string {
		if client := get().ClientName; client != "" {
			return client
		}
		return a.t("rawAccess.unnamedClient")
	})
	client := line("", p.Font.SM, p.Foreground)
	client.ContentFunc = name.Get
	client.MaxLines = 1
	client.Style.FontWeight = core.FontWeightMedium
	scope := line("", p.Font.Micro, p.Secondary)
	scope.TestIDFunc = func() string { return id() + ".expires" }
	scope.ContentFunc = func() string {
		g := get()
		expires := g.ExpiresLabel
		if g.ExpiresAt != nil {
			expires = a.t("rawAccess.active.remaining", "time", nativeui.FormatCountdown(g.ExpiresAt.Sub(v.now.Get())))
		} else if expires == "" {
			expires = a.t("rawAccess.active.untilLock")
		}
		if g.ScopeLabel == "" {
			return expires
		}
		return g.ScopeLabel + " · " + expires
	}
	revoke := nativeui.ActionButton(cx, p, nativeui.ActionButtonProps{
		Label: a.t("rawAccess.active.revoke"), Variant: nativeui.Outline,
		OnPress: func() {
			if v.actions.RevokeRawGrant != nil {
				v.actions.RevokeRawGrant(get().ID)
			}
		},
	})
	revoke.Disabled = func() bool { return get().Revoking }
	// A client can supply a token as its name. Identify actions by ordinal.
	label := revoke.Label
	revoke.Label = ""
	revoke.LabelFunc = func() string { return label + " · " + strconv.Itoa(index()+1) }
	// base.Button only exposes a static TestID. Bind the ordinal on its
	// rendered view so an earlier expiry can move this button in place.
	button := revoke.Render(cx).(core.View)
	button.TestIDFunc = func() string { return id() + ".revoke" }
	tooltip := core.Dynamic(func(*core.Scope) core.Node { return nativeui.Tooltip(p, name.Get()) })
	return row(8, core.View{Style: flexible(), Tooltip: tooltip, Children: []core.Node{client, scope}}, button)
}
