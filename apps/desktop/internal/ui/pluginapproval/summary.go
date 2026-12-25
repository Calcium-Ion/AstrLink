package pluginapproval

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

var dotted = regexp.MustCompile(`\.[a-z]`)

func (p appearance) capability(name string) string {
	key := dotted.ReplaceAllStringFunc(name, func(s string) string { return strings.ToUpper(s[1:]) })
	return p.lookup("capabilities", key, plain(name))
}

func (v view) summary(cx *core.Scope, p appearance, m Model) core.Node {
	a := m.Approval
	var nodes core.Group
	if len(a.AddedCapabilities) > 0 {
		title := "approval.capabilitiesAdded"
		if a.Enable {
			title = "approval.capabilitiesEnable"
		}
		var rows []core.Node
		for i, c := range a.AddedCapabilities {
			rows = append(rows, nativeui.CheckboxRow(cx, p.Palette, nativeui.CheckboxRowProps{
				TestID: "plugin.cap." + strconv.Itoa(i), Title: p.capability(c), Disabled: v.busy.Get,
				Checked: func() bool { return !v.unchecked.Get()[c] },
				OnChange: func(checked bool) {
					if idOf(v.model.Get()) != m.ID || v.busy.Get() {
						return
					}
					next := maps.Clone(v.unchecked.Get())
					next[c] = !checked
					v.unchecked.Set(next)
				},
			}))
			if c == "ui.code" {
				rows = append(rows, p.risk(cx, "plugin.code", p.t("approval.risk.ui_code")))
			}
		}
		nodes = append(nodes, p.group(cx, "plugin.capabilities", p.t(title), rows...))
	} else if a.Enable {
		nodes = append(nodes, p.text(p.t("approval.noCapabilities")))
	}
	if len(a.AddedOrigins) > 0 {
		var origins []core.Node
		for _, origin := range a.AddedOrigins {
			text := p.text(origin)
			if slices.Contains(a.Plaintext, origin) {
				text.Content += " · " + p.t("approval.plaintext")
				text.Style.Color = p.DangerForeground
			}
			origins = append(origins, text)
		}
		nodes = append(nodes, p.group(cx, "plugin.origins", p.t("approval.origins"), origins...))
	}
	var risks, existing []string
	for _, origin := range a.Plaintext {
		if !slices.Contains(a.AddedOrigins, origin) {
			existing = append(existing, plain(origin))
		}
	}
	if len(existing) > 0 {
		risks = append(risks, p.t("approval.plaintextExisting", "origins", strings.Join(existing, ", ")))
	}
	if a.Trusted {
		risks = append(risks, p.t("approval.trusted"))
	}
	if a.FailClosed {
		risks = append(risks, p.t("approval.failClosed"))
	}
	if len(risks) > 0 {
		nodes = append(nodes, p.risk(cx, "plugin.risks", risks...))
	}
	return append(nodes, core.Dynamic(func(cx *core.Scope) core.Node {
		current := v.model.Get()
		if idOf(current) != m.ID || current.detail == nil {
			return nil
		}
		return p.words(cx, a, current.detail)
	}))
}

func (p appearance) words(cx *core.Scope, a *contract.PluginApproval, d *settings) core.Node {
	var lines []core.Node
	if d.NetworkPurpose != "" && (a.Enable || len(a.AddedOrigins) > 0) {
		lines = append(lines, p.text(p.t("enableDialog.purpose", "purpose", d.NetworkPurpose)))
	}
	if a.Enable && d.Notice != "" {
		lines = append(lines, nativeui.SectionHeader(cx, p.Palette, p.t("enableDialog.notice"), nil), p.text(d.Notice))
	}
	if a.Enable && len(d.Metadata) > 0 {
		lines = append(lines, nativeui.SectionHeader(cx, p.Palette, p.t("enableDialog.metadata"), nil))
		for _, meta := range d.Metadata {
			s := meta.Label
			if meta.Marker != "" {
				s += " · " + p.t("enableDialog.marker", "marker", meta.Marker)
			}
			lines = append(lines, p.text(s))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return p.group(cx, "plugin.words", p.t("approval.pluginWords"), lines...)
}
