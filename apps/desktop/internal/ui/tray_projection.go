package ui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/currency"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
)

// Project only what the tray can safely display. In particular, Host may
// contain a full program path, and remote request details are peer supplied.
func pendingCredential(r credentialbroker.BrokerApproval) *traypanel.PendingCredential {
	p := &traypanel.PendingCredential{ID: r.ID, RemoteDeviceName: r.RemoteDeviceName, RemoteDeviceRole: r.RemoteDeviceRole}
	if r.Expires > 0 {
		t := time.UnixMilli(r.Expires)
		p.ExpiresAt = &t
	}
	if r.RemoteDeviceName == "" {
		p.Agent, p.Scheme = r.Agent, r.Scheme
		if r.Input != nil {
			p.Kind = r.Input.Kind
		} else {
			p.Host = r.Host
		}
	}
	return p
}

// Digest data is immutable after collection. The projection owns every slice
// and timestamp it hands to the graph, including those used for countdowns.
type trayProjection struct {
	view               core.View
	values             prefs.Preferences
	display            currency.Display
	digest             *UsageDigest
	now, digestAt      time.Time
	pending            traypanel.ACPPending
	credentialPending  *traypanel.PendingCredential
	refreshing         bool
	copied, copyFailed bool
	grants             []activeGrant
	grantsError        string
}

func (s trayProjection) model() *traypanel.Model {
	v, p := s.view, s.values
	l := p.Locale
	m := &traypanel.Model{
		Locale: l, ThemePref: p.Theme,
		ShowControls: p.Tray.GatewayControls, ShowCopy: p.Tray.CopyAddress,
		FullURL: deref(v.InferenceURL), Refreshing: s.refreshing,
		QuotaRemainingMode: p.QuotaDisplayMode != prefs.QuotaUsed,
	}
	m.Address = displayAddress(m.FullURL)
	if s.copied {
		m.CopyFeedback = prefs.T(l, "tray.copied")
	}
	if s.copyFailed {
		m.CopyError = prefs.T(l, "tray.copyFailed")
	}
	m.Phase = traypanel.Phase(v.Phase)
	key := string(m.Phase)
	switch v.Phase {
	case core.PhaseReady:
		m.StatusTone, m.CanStop = traypanel.TonePositive, true
	case core.PhaseStopped:
		m.StatusTone, m.CanStart = traypanel.ToneNeutral, true
	case core.PhaseExited, core.PhaseError:
		key = "failed"
		m.StatusTone, m.CanStart, m.ErrorText = traypanel.ToneDanger, true, deref(v.LastError)
	case core.PhaseSpawning, core.PhaseWaitingForReady, core.PhaseHandshaking:
		m.Phase, key = traypanel.PhaseStarting, "starting"
		m.Busy, m.StatusTone = true, traypanel.ToneWarning
	case core.PhaseStopping:
		m.Busy, m.StatusTone = true, traypanel.ToneWarning
	default:
		m.Phase, key, m.StatusTone = traypanel.PhaseUnavailable, "unavailable", traypanel.ToneNeutral
	}
	m.StatusText = prefs.T(l, "tray.status."+key)
	m.Notices = s.notices()
	if s.credentialPending != nil {
		cp := *s.credentialPending
		cp.ExpiresAt = cloneTime(cp.ExpiresAt)
		m.PendingCredential = &cp
	}
	if v.Phase != core.PhaseReady {
		return m
	}
	m.ACPPending = s.pending
	if v.ActiveRawGrants > 0 {
		for _, g := range s.grants {
			scope := "rawAccess.active.scopeRequest"
			if g.Scope == "all_requests" {
				scope = "rawAccess.active.scopeAll"
			}
			m.RawGrants = append(m.RawGrants, traypanel.RawGrant{ID: g.ID, ClientName: g.ClientName, ScopeLabel: prefs.T(l, scope), ExpiresAt: cloneTime(g.ExpiresAt), Revoking: g.revoking})
		}
		if s.grantsError != "" {
			m.RawGrantsError = prefs.T(l, s.grantsError, "message", prefs.T(l, "common.retry"))
		}
	}
	u := p.Tray.Usage
	m.ShowUsage = u.Today || u.Cost
	if !s.digestAt.IsZero() {
		m.DigestAt = &s.digestAt
	}
	if d := s.digest; d != nil {
		m.Usage = s.usage(u)
		m.ShowUsage = m.ShowUsage || len(m.Usage.Details) > 0
		if u.Privacy && d.Privacy != nil {
			m.Privacy = projectPrivacy(l, d.Privacy)
			m.ShowPrivacy = m.Privacy != nil
		}
		if u.SubscriptionWindows {
			m.Plans = s.planServices(d.Subscriptions)
			m.ShowPlans = len(m.Plans) > 0
		}
	}
	return m
}

func (s trayProjection) planServices(plans []SubscriptionDigest) []traypanel.PlanService {
	var out []traypanel.PlanService
	for _, plan := range plans {
		service := traypanel.PlanService{ID: plan.ID, Name: plan.Name, Provider: plan.Kind}
		for i, w := range plan.Windows {
			service.Windows = append(service.Windows, s.planWindow(i, w))
		}
		out = append(out, service)
	}
	return out
}

func cloneTime(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	t := *at
	return &t
}

func (s trayProjection) notices() []traypanel.Notice {
	v, l := s.view, s.values.Locale
	var out []traypanel.Notice
	add := func(id, key, target string, tone traypanel.Tone, vars ...string) {
		out = append(out, traypanel.Notice{ID: id, Text: prefs.T(l, "tray."+key, vars...), ActionTarget: target, Tone: tone})
	}
	if v.RecoveryScheduled {
		add("recovery", "status.recovery", "", traypanel.ToneWarning, "attempt", strconv.Itoa(int(v.RecoveryAttempt)))
	}
	if v.ObserverActive {
		key := "observed"
		if v.ObserverReadLevel != nil && *v.ObserverReadLevel == core.ReadRaw {
			key = "observedRaw"
		}
		add("observer", key, "", traypanel.TonePrimary)
	}
	if v.PendingRawAccess > 0 {
		add("pending", "rawAccessPending", "raw_access", traypanel.ToneWarning, "count", strconv.Itoa(int(v.PendingRawAccess)))
	}
	if v.RawPasswordRequired {
		add("password", "rawPasswordRequired", "open", traypanel.ToneWarning)
	}
	if v.RawKeyReplaced {
		add("key", "rawKeyReplaced", "open", traypanel.ToneWarning)
	}
	if e := v.RawKeyEvent; e != nil {
		key := map[core.RawKeyEventKind]string{core.RawPasswordSet: "passwordSet", core.RawPasswordChanged: "passwordChanged", core.RawKeyReset: "keyReset"}[e.Kind]
		if at, err := time.Parse(time.RFC3339, e.At); err == nil && key != "" {
			add("event", "rawKeyEvent."+key, "", traypanel.ToneNeutral, "ago", s.ago(at))
		}
	}
	if f := v.InferencePortFallback; f != nil {
		add("fallback", "status.fallback", "", traypanel.ToneWarning, "requested", strconv.Itoa(int(f.RequestedPort)), "active", strconv.Itoa(int(f.ActivePort)))
	}
	return out
}

func (s trayProjection) ago(at time.Time) string {
	age, l := s.now.Sub(at), s.values.Locale
	for _, u := range []struct {
		unit time.Duration
		key  string
	}{{24 * time.Hour, "daysAgo"}, {time.Hour, "hoursAgo"}, {time.Minute, "minutesAgo"}} {
		if age >= u.unit {
			return prefs.T(l, "common."+u.key, "count", strconv.Itoa(int(age/u.unit)))
		}
	}
	return prefs.T(l, "common.justNow")
}

// Group the integral digits without disturbing a currency symbol or a
// below-smallest-unit prefix.
func grouped(value string) string {
	whole, _, _ := strings.Cut(value, ".")
	start := strings.IndexAny(whole, "0123456789")
	if start < 0 {
		return value
	}
	for i := len(whole) - 3; i > start; i -= 3 {
		value = value[:i] + "," + value[i:]
	}
	return value
}

func (s trayProjection) usage(u prefs.TrayUsagePreferences) *traypanel.UsageSummary {
	d, l := s.digest, s.values.Locale
	out := &traypanel.UsageSummary{}
	today := d.Today
	if u.Today && today != nil {
		out.Requests = grouped(strconv.FormatInt(today.Requests, 10))
		out.TotalTokens = formatTokens(today.TotalTokens)
		out.FailedCount = grouped(strconv.FormatInt(today.Failed, 10))
		out.FailedClickable = today.Failed > 0
	}
	if u.Today && len(d.HourlyTokens) == 24 && slices.Max(d.HourlyTokens) > 0 {
		out.HasHours = true
		for h, n := range d.HourlyTokens {
			out.Hours = append(out.Hours, traypanel.HourBucket{Hour: h, Requests: int(n), Label: fmt.Sprintf("%02d:00", h)})
		}
	}
	if u.Cost && d.CostToday != nil {
		out.Cost = grouped(s.display.Format(d.CostToday.AmountUSD))
	}
	add := func(key, label, value string, tone traypanel.Tone) {
		out.Details = append(out.Details, traypanel.DetailRow{Key: key, Label: prefs.T(l, "tray."+label), Value: value, Tone: tone})
	}
	if y := d.YesterdayTokens; u.CompareYesterday && today != nil && y != nil {
		key, tone, percent := "noYesterday", traypanel.ToneNeutral, 0
		if *y > 0 {
			percent = int(math.Floor((float64(today.TotalTokens)-float64(*y))*100/float64(*y) + 0.5))
			switch {
			case percent > 0:
				key, tone = "up", traypanel.ToneWarning
			case percent < 0:
				key, tone, percent = "down", traypanel.TonePositive, -percent
			default:
				key = "flat"
			}
		}
		add("compare", "vsYesterday", prefs.T(l, "tray."+key, "percent", strconv.Itoa(percent)), tone)
	}
	if u.CacheHit && today != nil && today.CacheSampleInputTokens > 0 {
		add("cache", "cacheHit", fmt.Sprintf("%d%%", percentOf(today.CacheSampleReadTokens, today.CacheSampleInputTokens)), traypanel.ToneNeutral)
	}
	if u.TopModel && d.TopModel != nil {
		add("model", "topModel", fmt.Sprintf("%s · %d%%", d.TopModel.Name, d.TopModel.Percent), traypanel.ToneNeutral)
	}
	if u.TopClient && d.TopClient != nil {
		add("client", "topClient", fmt.Sprintf("%s · %d%%", d.TopClient.Name, d.TopClient.Percent), traypanel.ToneNeutral)
	}
	if last := d.LastRequest; u.LastRequest && last != nil {
		parts := []string{s.ago(last.StartedAt)}
		if name := deref(last.Model); name != "" {
			parts = append(parts, name)
		}
		if ms := last.LatencyMS; ms != nil {
			text := strconv.FormatInt(*ms, 10) + " ms"
			if *ms >= 1000 {
				text = oneDecimal(float64(*ms)/1000) + " s"
			}
			parts = append(parts, text)
		}
		if last.Failed {
			parts = append(parts, prefs.T(l, "tray.lastFailed"))
		}
		add("last", "lastRequest", strings.Join(parts, " · "), traypanel.ToneNeutral)
	}
	if u.MonthTotal && d.MonthTokens != nil {
		add("month", "month", formatTokens(*d.MonthTokens)+" tokens", traypanel.ToneNeutral)
	}
	return out
}

func projectPrivacy(l prefs.Locale, d *PrivacyDigest) *traypanel.PrivacySummary {
	if d.Enabled != nil && !*d.Enabled {
		return &traypanel.PrivacySummary{ModeLabel: prefs.T(l, "tray.privacyOff")}
	}
	if d.Checked == 0 && d.Unchecked == 0 {
		return nil
	}
	p := &traypanel.PrivacySummary{
		ProtectedCount: int(d.Replaced), BlockedCount: int(d.Blocked),
		FlaggedCount: int(d.Redacted + d.Warned + d.Blocked), FailOpenCount: int(d.Unchecked),
	}
	p.Clean = p.FlaggedCount == 0 && d.Checked > 0
	if p.Clean {
		p.ModeLabel = prefs.T(l, "tray.privacyClean")
	}
	if p.FlaggedCount > 0 {
		p.ModeLabel = prefs.T(l, "tray.privacyRestoredCount", "value", formatTokens(d.Restored))
		kinds := slices.Clone(d.Kinds)
		slices.SortStableFunc(kinds, func(a, b PrivacyKindCount) int { return cmp.Compare(b.Count, a.Count) })
		for _, k := range kinds[:min(3, len(kinds))] {
			label := k.Kind
			switch k.Kind {
			case "email", "phone", "account", "payment_card", "ip_address", "url", "common_secret", "private_address", "private_date", "private_person", "unknown":
				label = prefs.T(l, "privacy."+k.Kind)
			default:
				if id, ok := strings.CutPrefix(k.Kind, "custom_"); ok {
					label = prefs.T(l, "privacy.customKind", "id", id)
				}
			}
			p.Kinds = append(p.Kinds, traypanel.KindCount{Label: label, Count: int(k.Count)})
		}
		p.MoreKinds = len(kinds) - len(p.Kinds)
	}
	return p
}

func (s trayProjection) planWindow(i int, w WindowDigest) traypanel.PlanWindow {
	l := s.values.Locale
	share := s.values.QuotaDisplayMode.Percent(w.UsedPercent)
	out := traypanel.PlanWindow{
		ID: "w" + strconv.Itoa(i), Label: windowLabel(l, w), ResetAt: cloneTime(w.ResetAt),
		Percent: share, UsedText: strconv.Itoa(int(math.Round(share))) + "%",
	}
	switch {
	case w.UsedPercent >= 100:
		out.Tone = traypanel.ToneDanger
	case w.UsedPercent >= 80:
		out.Tone = traypanel.ToneWarning
	default:
		out.Tone = traypanel.TonePositive
	}
	if w.ResetAt != nil {
		d := w.ResetAt.Sub(s.now)
		key, n := "usage.resetSoon", 0
		switch {
		case d >= 24*time.Hour:
			key, n = "usage.resetInDays", (int(d/time.Hour)+12)/24
		case d >= time.Hour:
			key, n = "usage.resetInHours", int(d/time.Hour)
		case d >= time.Minute:
			key, n = "usage.resetInMinutes", int(d/time.Minute)
		}
		out.ResetShort = prefs.T(l, key+"Short", "count", strconv.Itoa(n))
		out.ResetFull = prefs.T(l, key, "count", strconv.Itoa(n))
	}
	return out
}

func windowLabel(l prefs.Locale, w WindowDigest) string {
	if label := deref(w.Label); label != "" {
		return label
	}
	if n := w.LimitWindowSeconds; n != nil && *n > 0 {
		switch *n {
		case 18000:
			return prefs.T(l, "usage.hours5")
		case 604800:
			return prefs.T(l, "usage.days7")
		case 86400:
			return prefs.T(l, "usage.daily")
		case 3600:
			return prefs.T(l, "usage.hourly")
		}
		for _, unit := range []struct {
			seconds int64
			key     string
		}{{86400, "days"}, {3600, "hours"}, {60, "minutes"}} {
			if *n%unit.seconds == 0 {
				return prefs.T(l, "usage."+unit.key, "count", strconv.FormatInt(*n/unit.seconds, 10))
			}
		}
	}
	if w.Secondary {
		return prefs.T(l, "usage.periodLimit")
	}
	return prefs.T(l, "usage.rollingLimit")
}
