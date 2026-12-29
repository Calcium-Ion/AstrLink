package scene

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func (e *PetEngine) tr(key string, vars ...string) string {
	return prefs.T(e.cfg.Locale, "desktopToys."+key, vars...)
}

func (e *PetEngine) plural(key string, count int) string {
	suffix := "_other"
	if e.cfg.Locale == prefs.LocaleEn && count == 1 {
		suffix = "_one"
	}
	return e.tr(key+suffix, "count", strconv.Itoa(count))
}

func (e *PetEngine) name(client string) string {
	for c := range clientcatalog.All() {
		if c.Request != nil && string(c.Request.Type) == client {
			return cmp.Or(c.Request.Name, c.Name)
		}
	}
	return prefs.T(e.cfg.Locale, "records.unknownClient")
}

func (e *PetEngine) label(m *member) string {
	if m.failed {
		return prefs.T(e.cfg.Locale, "status."+string(cmp.Or(m.status, "failed")))
	}
	if m.act == "wait" && !m.waiting {
		return e.tr("acts.leave")
	}
	if m.waving(e.motion().wave) {
		return e.tr("waved")
	}
	s := e.tr("acts."+m.act, "tool", m.tool, "rate", strconv.Itoa(int(round(m.rate))))
	if m.count > 1 && (m.act == "read" || m.act == "edit" || m.act == "bash") {
		s += e.tr("acts.times", "count", strconv.Itoa(m.count))
	}
	return s
}

func (e *PetEngine) duration(seconds float64) string {
	minutes := max(1, int(round(seconds/60)))
	if minutes < 60 {
		return e.plural("duration.minutes", minutes)
	}
	if minutes%60 == 0 {
		return e.plural("duration.hours", minutes/60)
	}
	return e.tr("duration.hoursMinutes", "hours", strconv.Itoa(minutes/60), "minutes", strconv.Itoa(minutes%60))
}

// Match Number(value.toFixed(digits)). Go rounds ties to even, JS rounds
// exact halfway values up. In binary, ties have denominator 2^(digits+1).
func shortFraction(value float64) float64 {
	digits := 0
	if value < 10 {
		digits = 2
	} else if value < 100 {
		digits = 1
	}
	if math.Mod(math.Ldexp(value, digits+1), 2) == 1 {
		value = math.Nextafter(value, math.Inf(1))
	}
	s := strconv.FormatFloat(value, 'f', digits, 64)
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func (e *PetEngine) compact(n int64) string {
	type unit struct {
		size   float64
		suffix string
	}
	units := []unit{{1e9, "B"}, {1e6, "M"}, {1e3, "K"}}
	if e.cfg.Locale != prefs.LocaleEn {
		hundredMillion := "亿"
		if e.cfg.Locale == prefs.LocaleJa {
			hundredMillion = "億"
		}
		units = []unit{{1e8, hundredMillion}, {1e4, "万"}}
	}
	for i, u := range units {
		if float64(n) < u.size {
			continue
		}
		v := shortFraction(float64(n) / u.size)
		if i > 0 && v*u.size >= units[i-1].size {
			v = shortFraction(v * u.size / units[i-1].size)
			u = units[i-1]
		}
		return strconv.FormatFloat(v, 'f', -1, 64) + u.suffix
	}
	s := strconv.FormatInt(n, 10)
	if n >= 1000 {
		return s[:1] + "," + s[1:]
	}
	return s
}

func (e *PetEngine) words(b bubble) Speech {
	s := Speech{Visible: true, Kind: b.kind, Clickable: b.clickable() && !e.cfg.Pet.ClickThrough}
	if s.Clickable {
		s.Action = e.tr("pet.look")
	}
	switch b.kind {
	case SpeechReply:
		s.Title = e.tr("pet.replied", "name", e.name(b.client))
		s.Text = e.tr("acts.wait")
	case SpeechFailover:
		s.Title = e.tr("pet.failover", "name", e.name(b.client))
		s.Text = e.tr("pet.failoverModel", "model", b.model)
	case SpeechMilestone:
		s.Title = e.tr("milestone", "amount", e.compact(b.tokens))
	case SpeechCompanion:
		if b.line == "care.wishMiss" {
			s.Title = e.tr("pet."+b.line, "drink", e.tr("pet.care."+string(dailyWish(e.memo.Date, e.client))))
		} else if b.line == "care.again" || b.line == "care.wishHit" {
			s.Title = e.tr("pet."+b.line, "drink", e.tr("pet.care."+string(b.drink)))
		} else {
			s.Title = e.tr("pet." + b.line)
		}
		if strings.HasPrefix(b.line, "care.wear.") || b.line == "care.mugReady" {
			s.Icon = EffectSpark
		} else if b.drink == "" || b.drink == favorite(e.client) {
			s.Icon = EffectHeart
		}
	case SpeechPoked:
		s.Title = e.tr("pet.poked")
	case SpeechBack:
		s.Title = e.tr("away.title", "duration", e.duration(b.seconds))
		parts := []string{e.plural("away.replies", b.replies)}
		if b.tokens >= 0 {
			parts = append(parts, e.tr("away.tokens", "amount", e.compact(b.tokens)))
		}
		if b.waiting > 0 {
			parts = append(parts, e.plural("away.waiting", b.waiting))
		}
		s.Text = strings.Join(parts, " · ")
	case SpeechGreet:
		e.dayWords(&s, b.day)
	}
	return s
}

func (e *PetEngine) dayWords(s *Speech, day Greeting) {
	day.PeakHour = -1
	day.ChartLabel = prefs.T(e.cfg.Locale, "tray.hourlyChart")
	s.Greeting = &day
	s.Title = e.tr("pet.day.none")
	if day.Replies > 0 {
		s.Title = e.plural("pet.today", day.Replies)
	}
	s.Text = e.plural("pet.pats", day.Pats)
	line := func(key string, vars ...string) { day.Lines = append(day.Lines, e.tr("pet.day."+key, vars...)) }
	if n := len(day.Milestones); n > 0 {
		last := day.Milestones[n-1]
		line("passed", "time", fmt.Sprintf("%d:%02d", last.At/60, last.At%60), "amount", e.compact(last.Tokens))
	}
	t := day.Today
	if t == nil {
		return
	}
	s.Text = e.tr("away.tokens", "amount", e.compact(t.Tokens)) + " · " + s.Text
	if i := Stage(t.Tokens) + 1; i < len(stages) {
		line("next", "target", e.compact(stages[i]), "amount", e.compact(stages[i]-t.Tokens))
	}
	var peak int64
	for hour, n := range t.Hours {
		if n > peak {
			peak = n
			day.PeakHour = hour
		}
	}
	if peak > 0 {
		line("peak", "from", strconv.Itoa(day.PeakHour), "to", strconv.Itoa(day.PeakHour+1), "amount", e.compact(peak))
	}
	if t.Model != nil && *t.Model != "" {
		if t.Client != nil && *t.Client != "" {
			line("busiest", "name", e.name(*t.Client), "model", *t.Model)
		} else {
			line("model", "model", *t.Model)
		}
	}
}
