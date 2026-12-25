package scene

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestReadActivity(t *testing.T) {
	raw := json.RawMessage(`{"now":"2026-01-01T12:00:00Z","calls":[
 {"session_id":"child","parent_session_id":"root","client_type":"codex","started_at":"2026-01-01T11:59:40Z","status":"pending","output":{"kind":"text"}},
 {"session_id":"grandchild","parent_session_id":"child","client_type":"codex","started_at":"2026-01-01T11:59:45Z","status":"pending","output":{"kind":"reasoning"}},
 {"session_id":"root","side":true,"client_type":"codex","started_at":"2026-01-01T11:59:50Z","completed_at":"2026-01-01T11:59:50Z","status":"succeeded","output_tokens":60,"output":{"kind":"text"},"model":"title"},
 {"session_id":"root","started_at":"2026-01-01T11:58:30Z","completed_at":"2026-01-01T11:59:30Z","status":"succeeded","output_tokens":600,"output":{"kind":"tool","tools":["Bash","Read","Bash"]},"failed_service_id":"old","model":"gpt-5"},
 {"session_id":"error","started_at":"2026-01-01T11:59:30Z","completed_at":"2026-01-01T11:59:55Z","status":"failed","output_tokens":120},
 {"session_id":"old","started_at":"2026-01-01T11:58:00Z","completed_at":"2026-01-01T11:59:00Z","status":"succeeded"},
 {"session_id":"future","started_at":"2026-01-01T12:00:01Z","status":"pending"}
 ]}`)
	a, ok := readActivity(raw)
	if !ok || len(a.members) != 2 || a.rate != 8 {
		t.Fatalf("activity %+v", a)
	}
	r := a.members[0]
	if r.id != "root" || r.client != "codex" || r.act != "read" || r.model != "gpt-5" || r.rate != 6 || len(r.failovers) != 1 || len(r.clones) != 2 || r.clones[0].act != "write" || r.clones[1].act != "think" {
		t.Fatalf("root %+v", r)
	}
	if !a.members[1].failed || a.members[1].act != "wait" {
		t.Fatal("failed wait")
	}
	if rootOf(map[string]string{"a": "b", "b": "a"}, "b") != "b" {
		t.Fatal("parent cycle")
	}
	for _, tc := range []struct {
		minutes          int
		side, next, want bool
	}{
		{29, false, false, true}, {30, false, false, false}, {18, true, true, true}, {18, false, true, false},
	} {
		calls := `{"session_id":"r","started_at":"2026-01-01T11:59:59Z","completed_at":"2026-01-01T12:00:00Z","status":"succeeded","output":{"kind":"tool","tools":["Bash"]}}`
		if tc.next {
			calls += fmt.Sprintf(`,{"session_id":"r","started_at":"2026-01-01T12:01:00Z","completed_at":"2026-01-01T12:02:00Z","side":%t,"status":"succeeded"}`, tc.side)
		}
		a, ok := readActivity([]byte(fmt.Sprintf(`{"now":"2026-01-01T12:%02d:00Z","calls":[%s]}`, tc.minutes, calls)))
		if !ok || (len(a.members) > 0) != tc.want {
			t.Errorf("%+v => %+v", tc, a)
		}
	}
}

func TestToolsAndMarks(t *testing.T) {
	for name, want := range map[string]string{"WebSearch": "search", "web_fetch": "search", "ShellEdit": "bash", "exec_command": "bash", "applyPatch": "edit", "write_file": "edit", "fileSearch": "read", "readFile": "read", "unknown": "bash"} {
		if got := toolAct(name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	for model, want := range map[string]string{"org/gpt-new": "openai", "anthropic/claude": "claude", "anthropic": "anthropic", "/glm4": "zhipu", "llama": "meta", "gemini": "gemini", "gemma": "gemma", "moonshot": "kimi", "wan2.1-i": "qwen", "abab": "minimax", "codestral": "mistral", "step": "stepfun", "ernie": "wenxin", "ep-1": "doubao", "hy3": "hunyuan", "seed-2": "bytedance", "x/grok-3": "grok", "DEEPSEEK": "deepseek", "mimo-1": "xiaomi", "?": "brain"} {
		if got := ModelVendor(model); got != want {
			t.Errorf("%s: %s", model, got)
		}
	}
}

func convo(id, client, act, tool string) conversation {
	return conversation{lane: lane{id: id, act: act, tool: tool}, client: client, model: "gpt-5"}
}

func TestPacing(t *testing.T) {
	e := setup()
	r := convo("1", "codex", "read", "Read")
	r.clones = make([]lane, 3)
	feed := func(act, tool string) { r.act, r.tool = act, tool; e.syncCrew(activity{members: []conversation{r}}) }
	feed("read", "Read")
	f := advance(e, .1)
	m := e.crew.members[0]
	if len(m.clones) != 2 || f.Pose.Clip != "read" || f.Chips[1].Text != "0 tok/s" {
		t.Fatalf("initial %+v", f)
	}
	feed("think", "")
	feed("read", "Read")
	f = advance(e, .1)
	if f.Chips[0].Text != "Read ×2" || f.Chips[1].Anchor.Y-f.Chips[0].Anchor.Y != 26 {
		t.Fatal(f.Chips)
	}
	feed("bash", "Bash")
	feed("edit", "Edit")
	feed("search", "WebSearch")
	if len(m.queue) != 2 || m.queue[0].act != "edit" || m.queue[1].act != "search" {
		t.Fatal(m.queue)
	}
	advance(e, 2.7)
	if m.act != "read" {
		t.Fatal("dropped too early")
	}
	advance(e, .2)
	if m.act != "edit" {
		t.Fatal(m.act)
	}
	e.cfg.Status = false
	e.crew.rate = 4.5
	f = advance(e, 0)
	if len(f.Chips) != 1 || f.Chips[0].Text != "5 tok/s" {
		t.Fatal(f.Chips)
	}
	e.cfg.Pet.Rate = false
	if len(advance(e, 0).Chips) > 0 {
		t.Fatal("rate toggle")
	}
	e.syncCrew(activity{})
	f = advance(e, .01)
	if len(f.Orbs) != 0 || !hasEffect(f, EffectParticle) {
		t.Fatal("departure")
	}
}

func TestEntriesPriorityAndCharacter(t *testing.T) {
	e := setup()
	var a activity
	for i, client := range []string{"claude_code", "codex", "antigravity", "gemini_cli", "pi", "unknown", "deepseek_harness"} {
		a.members = append(a.members, convo(fmt.Sprint(i), client, "think", ""))
	}
	e.syncCrew(a)
	f := advance(e, .1)
	if len(f.Orbs) != 6 || f.Pose.KitID != prefs.PetGeminiCLI || !e.crew.members[0].entered || e.crew.members[1].entered {
		t.Fatal(f.Orbs)
	}
	advance(e, 1)
	if !e.crew.members[1].entered || e.crew.members[2].entered {
		t.Fatal("entry spacing")
	}
	e.syncCrew(activity{members: a.members[:3]})
	if advance(e, 0).Pose.KitID != prefs.PetGeminiCLI {
		t.Fatal("incumbent")
	}
	e.syncCrew(activity{members: a.members[:2]})
	if advance(e, 0).Pose.KitID != prefs.PetClaudeCode {
		t.Fatal("oldest")
	}
	e.cfg.Pet.Character = prefs.PetCodex
	e.grab = &grab{}
	if advance(e, 0).Pose.KitID != prefs.PetClaudeCode {
		t.Fatal("changed in hand")
	}
	e.grab = nil
	e.flying = true
	e.velocity.X = 400
	if advance(e, .01).Pose.KitID != prefs.PetClaudeCode {
		t.Fatal("changed in flight")
	}
	e.settle()
	if advance(e, 0).Pose.KitID != prefs.PetCodex {
		t.Fatal("fixed")
	}
	e.crew.members = nil
	for _, act := range []string{"wait", "think", "search", "read", "edit", "bash", "write"} {
		e.crew.members = append(e.crew.members, &member{step: step{act: act}})
		if e.lead().act != act {
			t.Fatal(act)
		}
	}
}

func TestWaveAndSlips(t *testing.T) {
	for _, tc := range []struct {
		reply, failed, clone bool
		want                 int
	}{{true, false, false, 1}, {false, false, false, 1}, {true, true, false, 0}, {true, false, true, 0}} {
		e := setup()
		e.cfg.Pet.Reply = tc.reply
		r := convo("1", "codex", "write", "")
		r.failovers = []string{"prior"}
		feed := func() { e.syncCrew(activity{members: []conversation{r}}) }
		feed()
		if advance(e, .1).Speech.Visible {
			t.Fatal("replayed failover")
		}
		r.act = "wait"
		r.failed = tc.failed
		if tc.clone {
			r.clones = []lane{{id: "child"}}
		}
		feed()
		f := advance(e, 3.1)
		if e.memo.Replies != tc.want || f.Speech.Visible != (tc.want > 0 && tc.reply) || f.Orbs[0].Held != f.Speech.Visible {
			t.Fatalf("%+v => %+v", tc, f)
		}
		if tc.clone {
			r.clones = nil
			feed()
			advance(e, .1)
			if e.memo.Replies != 1 {
				t.Fatal("clone finished")
			}
		}
		if f.Speech.Visible {
			f = advance(e, 1)
			if math.Abs(f.Orbs[0].Position.Y-(f.Pose.Hand.Y-8)) > 5 || f.Pose.Clip != "greet" {
				t.Fatal(f.Orbs)
			}
			e.gesture(Gesture{Kind: GestureBubbleClick}, time.Time{})
			_, actions := e.Step(0, e.wall)
			if !slices.ContainsFunc(actions, func(a Action) bool { return a.Kind == ActionOpenRecords }) {
				t.Fatal(actions)
			}
		}
	}
	e := setup()
	r := convo("s", "pi", "think", "")
	e.syncCrew(activity{members: []conversation{r}})
	advance(e, 1)
	r.model = "kimi"
	r.failovers = []string{"fresh"}
	e.syncCrew(activity{members: []conversation{r}})
	f := advance(e, .1)
	if f.Speech.Kind != SpeechFailover || f.Orbs[0].Vendor != "kimi" || !hasEffect(f, EffectSweat) || !hasEffect(f, EffectBurst) || f.Orbs[0].Alpha >= 1 {
		t.Fatalf("%+v", f)
	}
	e.syncCrew(activity{members: []conversation{r}})
	if advance(e, 5.1).Speech.Visible {
		t.Fatal("replayed slip")
	}
}

func TestOrbHoverAndRest(t *testing.T) {
	e := setup()
	r := convo("s", "codex", "wait", "")
	e.syncCrew(activity{members: []conversation{r}})
	f := advance(e, 2)
	if e.memo.Replies != 0 || f.Orbs[0].Alpha != .55 {
		t.Fatal("initial wait")
	}
	e.move(f.Orbs[0].Position)
	advance(e, 0)
	if advance(e, .7).Orbs[0].Card != nil {
		t.Fatal("early card")
	}
	f = advance(e, .11)
	if c := f.Orbs[0].Card; c == nil || c.Name != "Codex" || c.Model != "gpt-5" || c.Action != "Done, waiting for your reply" {
		t.Fatal(c)
	}
	e.move(Point{})
	if advance(e, 0).Orbs[0].Card != nil {
		t.Fatal("stale card")
	}
	e.pos.X = 60
	if e.slot(0).X < 60 {
		t.Fatal("edge correction")
	}
}

func TestSample(t *testing.T) {
	e := setup()
	e.Apply(Input{Reading: &Reading{Sample: true}})
	if len(advance(e, .9).Orbs) != 0 {
		t.Fatal("early reading")
	}
	f := advance(e, .1)
	if len(f.Orbs) != 3 || e.sample.ticks != 4 || e.today.Tokens != int64(round(3e4*math.Pow(2e9/3e4, 1.0/80))) {
		t.Fatal("first second", e.sample, e.today)
	}
	// Recorded from toy-sample.ts after 60 and 180 quarter-second ticks.
	advance(e, 14)
	if math.Abs(e.crew.rate-169.41688642714132) > 1e-9 {
		t.Fatal("15s sample rate", e.crew.rate)
	}
	advance(e, 30)
	if math.Abs(e.crew.rate-104.00789264664365) > 1e-9 {
		t.Fatal("45s sample rate", e.crew.rate)
	}
	if e.crew.members[2].model != "deepseek-v4" || e.sweat <= 0 {
		t.Fatal("sample slip")
	}
	advance(e, 35)
	if e.today.Tokens != 0 || e.sample.ticks != 320 {
		t.Fatal("cycle")
	}
}

func deepAncestry() ([]string, map[string]string) {
	ids := make([]string, 5000)
	parents := make(map[string]string, len(ids))
	for i := range ids {
		ids[i] = strconv.Itoa(i)
		if i > 0 {
			parents[ids[i]] = ids[i-1]
		}
	}
	return ids, parents
}

func TestPrepareActivityDeepAncestry(t *testing.T) {
	ids, parents := deepAncestry()
	if rootOf(parents, ids[len(ids)-1]) != ids[0] {
		t.Fatal("wrong root")
	}
	// Verify compression directly. A wall-clock threshold is flaky under -race.
	for _, id := range ids[1:] {
		if parents[id] != ids[0] || rootOf(parents, id) != ids[0] {
			t.Fatal("uncompressed", id)
		}
	}
	cycle := map[string]string{"a": "b", "b": "c", "c": "b", "d": "a"}
	for _, id := range []string{"a", "b", "c", "d"} {
		if got := rootOf(cycle, id); got != id {
			t.Fatalf("cyclic path from %s resolved to %s", id, got)
		}
	}

	var raw strings.Builder
	raw.WriteString(`{"now":"2026-01-01T12:00:00Z","calls":[`)
	for i, id := range slices.Backward(ids) {
		fmt.Fprintf(&raw, `{"session_id":%q,"started_at":"2026-01-01T11:59:59Z","status":"pending"`, id)
		if i > 0 {
			fmt.Fprintf(&raw, `,"parent_session_id":%q},`, ids[i-1])
		} else {
			raw.WriteString("}]}")
		}
	}
	prepared := PrepareActivity([]byte(raw.String()))
	if !prepared.valid || len(prepared.activity.members) != 1 {
		t.Fatal("invalid activity tree")
	}
	root := prepared.activity.members[0]
	if root.id != ids[0] || len(root.clones) != len(ids)-1 {
		t.Fatal(root.id, len(root.clones))
	}
	e := setup()
	empty := json.RawMessage(`{"now":"2026-01-01T12:00:00Z","calls":[]}`)
	for range 2 {
		e.Apply(Input{Reading: &Reading{Prepared: prepared, Activity: empty}})
		if len(e.crew.members) != 1 || e.crew.members[0].id != ids[0] || len(e.crew.members[0].clones) != 2 {
			t.Fatal("prepared reading ignored")
		}
	}
	bad := PrepareActivity([]byte("{"))
	if bad == nil || bad.valid {
		t.Fatal("missing invalid snapshot")
	}
	e.Apply(Input{Reading: &Reading{Prepared: bad, Activity: empty}})
	if len(e.crew.members) != 1 || len(prepared.activity.members[0].clones) != len(ids)-1 {
		t.Fatal("retried invalid reading or mutated snapshot")
	}
	e.Apply(Input{Reading: &Reading{Activity: empty}})
	if len(e.crew.members) != 0 {
		t.Fatal("raw fallback ignored")
	}
}

func BenchmarkDeepAncestry(b *testing.B) {
	ids, parents := deepAncestry()
	for b.Loop() {
		for i, id := range ids[1:] {
			parents[id] = ids[i]
		}
		for _, id := range slices.Backward(ids) {
			if rootOf(parents, id) != ids[0] {
				b.Fatal(id)
			}
		}
	}
}

func TestReplyAccountingIndependentOfMotion(t *testing.T) {
	e := setup()
	feed := func(end string) {
		raw := `{"now":"2026-11-16T06:32:10Z","calls":[{"session_id":"s","client_type":"codex","started_at":"2026-11-16T06:31:58Z","completed_at":"2026-11-16T06:32:` + end + `Z","status":"succeeded"}]}`
		e.Apply(Input{Reading: &Reading{Prepared: PrepareActivity([]byte(raw))}})
	}
	for i, level := range []prefs.ToyLevel{prefs.ToyCalm, prefs.ToyLively, prefs.ToyCalm, prefs.ToyNormal} {
		cfg := e.cfg
		cfg.Level = level
		e.Apply(Input{Prefs: &cfg})
		feed("01")
		if i == 0 {
			advance(e, 4)
		}
		if f := advance(e, .1); len(f.Orbs) != 1 || f.Speech.Visible || e.memo.Replies != 0 {
			t.Fatalf("%s: %+v", level, e.memo)
		}
	}
	for range 2 {
		feed("05")
		if f := advance(e, .1); e.memo.Replies != 1 || f.Speech.Kind != SpeechReply {
			t.Fatal("fresh completion", e.memo)
		}
	}
	e.syncCrew(activity{})
	if len(e.crew.countedReplies) != 0 {
		t.Fatal("stale reply state")
	}
}

func TestPreparedFailoverHistory(t *testing.T) {
	e := setup()
	feed := func(n int) {
		var raw strings.Builder
		raw.WriteString(`{"now":"2026-01-01T12:00:00Z","calls":[`)
		for i := range n {
			if i > 0 {
				raw.WriteByte(',')
			}
			fmt.Fprintf(&raw, `{"session_id":"s","client_type":"codex","started_at":"2026-01-01T11:59:%02dZ","status":"pending","failed_service_id":"old"}`, i)
		}
		raw.WriteString("]}")
		p := PrepareActivity([]byte(raw.String()))
		if !p.valid || len(p.activity.failovers) != n || len(p.activity.members[0].failovers) != 1 {
			t.Fatal("missing failover index")
		}
		e.Apply(Input{Reading: &Reading{Prepared: p}})
	}
	feed(40)
	feed(39)
	if advance(e, .1).Speech.Visible {
		t.Fatal("replayed old failover")
	}
	feed(41)
	if advance(e, .1).Speech.Kind != SpeechFailover {
		t.Fatal("missed new failover")
	}
}
