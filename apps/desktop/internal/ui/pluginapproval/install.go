package pluginapproval

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func (v view) install(cx *core.Scope, p appearance, m Model) core.Node {
	r := m.Approval.Install
	name := p.text(r.Name)
	name.Style.FontWeight = core.FontWeightSemibold
	name.Style.FlexShrink = core.Shrink(1)
	identity := core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter, Wrap: core.Wrap}, Children: []core.Node{p.avatar(v.model.Get()), name, p.text(r.Version)}}
	kind := r.Kind
	if r.Task != nil {
		kind = "task"
	}
	kindLabel := p.t("groups.extensions")
	if kind == "task" || kind == "request" || kind == "provider" {
		kindLabel = p.t("install." + kind + "Kind")
	}
	identity.Children = append(identity.Children, nativeui.Badge(p.Palette, kindLabel, nativeui.ToneNeutral))
	nodes := core.Group{identity, p.text(r.Key)}
	if r.Description != "" {
		nodes = append(nodes, p.text(r.Description))
	}
	if r.Author != "" {
		nodes = append(nodes, p.text(p.t("install.author", "author", r.Author)))
	}
	var risks []string
	if m.Approval.Rollback || isUpdate(m) {
		key, from := "install.updateFrom", p.t("install.unknownVersion")
		if m.Approval.Rollback {
			key = "install.rollbackFrom"
		}
		if r.Replaces != nil && r.Replaces.Version != "" {
			from = r.Replaces.Version
		}
		if r.Changes != nil && r.Changes.FromVersion != "" {
			from = r.Changes.FromVersion
		}
		nodes = append(nodes, p.text(p.t(key, "from", from, "to", r.Version)))
		if lines := p.changes(r.Changes); len(lines) > 0 {
			nodes = append(nodes, p.group(cx, "plugin.changes", p.t("install.changesTitle"), lines...))
		}
	} else if rep := r.Replaces; rep != nil {
		risks = append(risks, p.t("install.replaces."+rep.Origin, "name", plain(rep.Name), "repository", plain(rep.Repository)))
	}
	if r.Client {
		risks = append(risks, p.t("install.client"))
	}
	if slices.Contains(r.Capabilities, "ui.code") {
		risks = append(risks, p.t("install.highRisk", "capability", p.capability("ui.code")))
	}
	nodes = append(nodes, v.source(cx, p, r.Source), p.abilities(cx, r), p.dependencies(cx, r))
	if len(risks) > 0 {
		nodes = append(nodes, p.risk(cx, "plugin.risks", risks...))
	}
	if r.Changelog != "" {
		nodes = append(nodes, p.disclosure(cx, "changelog", p.t("install.changelog"), "", func() core.Node { return p.text(r.Changelog) }))
	}
	return nodes
}

func (p appearance) changes(c *contract.PluginInstallChanges) []core.Node {
	if c == nil {
		return nil
	}
	var lines []core.Node
	add := func(s string, risky bool) {
		line := p.text(s)
		if risky {
			line.Style.Color = p.DangerForeground
		}
		lines = append(lines, line)
	}
	for _, name := range c.AddedCapabilities {
		add(p.t("install.changes.addedCapability", "capability", p.capability(name)), name == "ui.code")
	}
	for _, name := range c.RemovedCapabilities {
		add(p.t("install.changes.removedCapability", "capability", p.capability(name)), false)
	}
	if c.Client != "" {
		add(p.t("install.changes.client."+c.Client), c.Client == "added")
	}
	if c.NetworkPurposeChanged {
		add(p.t("install.changes.network"), false)
	}
	if n := len(c.AddedDependencies) + len(c.ChangedDependencies) + len(c.RemovedDependencies); n > 0 {
		add(p.t("install.changes.dependencies", "count", strconv.Itoa(n)), false)
	}
	return lines
}

func (v view) source(cx *core.Scope, p appearance, s contract.PluginInstallSource) core.Node {
	var lines []core.Node
	switch s.Kind {
	case "directory":
		lines = append(lines, p.text(p.t("install.directorySource")))
	case "local":
		lines = append(lines, p.text(p.t("install.localSource")), p.text(s.URL))
	case "market":
		repo := s.Repository
		if repo == "" {
			repo = p.t("source.market")
		}
		if s.Key != "" {
			repo += " / " + s.Key
		}
		lines = append(lines, p.text(repo), p.text(p.t("install.marketRef", "version", s.Ref)))
	case "github":
		repo := s.Repository
		if s.Subdir != "" {
			repo += " / " + s.Subdir
		}
		lines = append(lines, nativeui.SectionHeader(cx, p.Palette, plain(repo), nativeui.IconButton(cx, p.Palette, nativeui.IconButtonProps{
			TestID: "plugin.repository", Label: p.t("install.openRepository", "repository", plain(s.Repository)), Icon: lucide.ArrowUpRight,
			OnPress: func() {
				if v.actions.OpenRepository != nil {
					v.actions.OpenRepository("https://github.com/" + s.Repository)
				}
			},
		})))
		ref := p.t("install.refCommit")
		if s.RefKind != "commit" {
			ref = p.t("install.ref."+s.RefKind, "ref", s.Ref)
		}
		if day, err := time.Parse(time.RFC3339, s.CommittedAt); err == nil {
			ref = p.t("install.refAt", "ref", ref, "day", nativeui.FormatLocalDateTime(p.locale, day))
		}
		lines = append(lines, p.text(ref))
	}
	return p.group(cx, "plugin.source", p.t("install.groups.source"), lines...)
}

func (p appearance) disclosure(cx *core.Scope, id, more, less string, body func() core.Node) core.Node {
	expanded := core.NewSignal(cx, false)
	b := nativeui.ActionButton(cx, p.Palette, nativeui.ActionButtonProps{TestID: "plugin." + id, Variant: nativeui.Ghost, LabelFunc: func() string {
		if expanded.Get() {
			if less != "" {
				return less
			}
			return "▾ " + more
		}
		return "▸ " + more
	}, OnPress: func() { expanded.Set(!expanded.Get()) }})
	b.Style.AlignSelf = core.AlignStart
	return core.Group{b, core.Show{When: expanded.Get, Then: func(*core.Scope) core.Node { return body() }}}
}

func size(n int64) string {
	if n < 1<<20 {
		return strconv.FormatInt(max(1, (n+512)/1024), 10) + " KB"
	}
	return nativeui.FormatOneDecimal(float64(n)/(1<<20)) + " MB"
}

func (p appearance) dependencies(cx *core.Scope, r *contract.PluginInstallReview) core.Node {
	desc := p.t("install.noDependencies")
	if n := len(r.Dependencies); n > 0 {
		desc = p.t("install.dependencies", "count", strconv.Itoa(n), "size", size(r.DependencyBytes))
	}
	nodes := []core.Node{p.text(p.t("install.code", "size", size(int64(r.PluginBytes)+int64(r.ClientBytes))) + " · " + desc)}
	if len(r.Dependencies) > 0 {
		nodes = append(nodes, p.disclosure(cx, "dependencies", p.t("install.dependencyList"), "", func() core.Node {
			var lines core.Group
			for _, d := range r.Dependencies {
				lines = append(lines, p.text(d.Name+" "+d.Version))
			}
			return lines
		}))
	}
	var scripts []string
	for _, w := range r.Warnings {
		if w.Code == "install_scripts_skipped" {
			scripts = append(scripts, w.Package)
			continue
		}
		fallback := w.Detail
		if fallback == "" {
			fallback = w.Code
		}
		line := p.text(p.lookup("install.warnings", w.Code, fallback, "detail", w.Detail))
		line.Style.Color = p.WarningForeground
		nodes = append(nodes, line)
	}
	if len(scripts) > 0 {
		nodes = append(nodes, p.text(p.t("install.scripts", "packages", strings.Join(scripts, ", "))))
	}
	return p.group(cx, "plugin.files", p.t("install.groups.dependencies"), nodes...)
}

func (p appearance) abilities(cx *core.Scope, r *contract.PluginInstallReview) core.Node {
	var nodes []core.Node
	switch {
	case r.Task != nil:
		nodes = p.task(cx, r.Task)
	case len(r.Capabilities) == 0:
		nodes = append(nodes, p.text(p.t("noCapabilities")))
	default:
		badges := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 5}}
		for _, name := range r.Capabilities {
			tone := nativeui.ToneNeutral
			if name == "ui.code" {
				tone = nativeui.ToneDanger
			}
			badges.Children = append(badges.Children, nativeui.Badge(p.Palette, p.capability(name), tone))
		}
		nodes = append(nodes, badges)
	}
	if r.Task == nil && r.NetworkPurpose != "" {
		nodes = append(nodes, nativeui.KeyValueRow(p.Palette, p.t("about.network"), plain(r.NetworkPurpose), "plugin.purpose"))
	}
	return p.group(cx, "plugin.abilities", p.t("install.groups.abilities"), nodes...)
}

func (p appearance) modelCount(key string, n int) string {
	suffix := "_other"
	if n == 1 && p.locale == prefs.LocaleEn {
		suffix = "_one"
	}
	return p.t("market."+key+suffix, "count", strconv.Itoa(n))
}

func (p appearance) task(cx *core.Scope, t *contract.PluginTask) []core.Node {
	endpoints := map[string]string{"openai_video": "/v1/videos", "openai_image": "/v1/images/generations · /v1/images/edits", "openai_responses": "/v1/responses"}
	var nodes []core.Node
	for _, proto := range t.Protocols {
		lines := []string{p.lookup("task.protocols", proto.Name, proto.Name)}
		if path := endpoints[proto.Name]; path != "" {
			lines = append(lines, path)
		}
		for _, mode := range proto.Supports {
			lines = append(lines, p.lookup("task.modes", mode, mode))
		}
		if len(proto.Models) > 0 {
			lines = append(lines, p.modelCount("models", len(proto.Models)))
		}
		nodes = append(nodes, p.text(strings.Join(lines, " · ")))
	}
	for _, route := range t.Routes {
		nodes = append(nodes, p.text(route.Method+" "+route.Path+" · "+p.lookup("task.routeTypes", route.Type, route.Type)))
	}
	if len(nodes) == 0 {
		nodes = append(nodes, p.text(p.t("task.noEndpoints")))
	}
	chips := func(list []string) core.Node {
		row := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 4}}
		for _, name := range list {
			row.Children = append(row.Children, nativeui.Badge(p.Palette, plain(name), nativeui.ToneNeutral))
		}
		return row
	}
	nodes = append(nodes, nativeui.Divider(p.Palette), p.text(p.modelCount("models", len(t.Models))), chips(t.Models[:min(12, len(t.Models))]))
	if n := len(t.Models) - 12; n > 0 {
		nodes = append(nodes, p.disclosure(cx, "models", p.modelCount("moreModels", n), p.t("market.fewerModels"), func() core.Node { return chips(t.Models[12:]) }))
	}
	var hosts []string
	base := t.BaseURL
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		hosts = append(hosts, u.Host)
	}
	for _, host := range t.AllowedHosts {
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	if base == "" {
		base = p.t("task.noBaseUrl")
	}
	nodes = append(nodes, nativeui.KeyValueRow(p.Palette, p.t("task.authLabel"), plain(p.lookup("task.auth", t.Auth, t.Auth)), "plugin.auth"),
		nativeui.KeyValueRow(p.Palette, p.t("task.baseUrl"), plain(base), "plugin.base"))
	if len(hosts) > 0 {
		nodes = append(nodes, nativeui.KeyValueRow(p.Palette, p.t("install.keyHosts"), plain(strings.Join(hosts, ", ")), "plugin.hosts"))
	}
	return nodes
}
