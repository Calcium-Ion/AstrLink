package scene

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

var local = time.FixedZone("test", 8*3600)
var start = time.Date(2026, 11, 16, 14, 32, 0, 0, local)

func setup() *PetEngine {
	e := NewEngine(WithSeed(5), WithLocation(local))
	e.Apply(Input{At: start, Geometry: &Geometry{W: 1280, H: 720, Top: 24, Floor: 700, DPR: 2, Dock: &Dock{Y: 650}}})
	return e
}

func advance(e *PetEngine, seconds float64) Frame {
	var f Frame
	for {
		dt := min(.2, seconds)
		d := time.Duration(round(dt * 1e9))
		f, _ = e.Step(d, e.wall.Add(d))
		seconds -= dt
		if seconds < 1e-9 {
			return f
		}
	}
}

func hasEffect(f Frame, kind EffectKind) bool {
	return slices.ContainsFunc(f.Effects, func(x Effect) bool { return x.Kind == kind })
}

func TestPetSizesAtDisplayScales(t *testing.T) {
	e := setup()
	for _, dpr := range []float64{1, 1.25, 1.5, 1.75, 2, 3} {
		g := e.geometry
		g.DPR = dpr
		e.Apply(Input{Geometry: &g})
		var previous Frame
		for _, tc := range []struct {
			size prefs.ToySize
			cell float64
		}{{prefs.ToySmall, 1}, {prefs.ToySizeNormal, 1.5}, {prefs.ToyLarge, 2}} {
			cfg := e.cfg
			cfg.Pet.Size = tc.size
			e.Apply(Input{Prefs: &cfg})
			f := advance(e, 0)
			if f.Pose.CellSize != tc.cell || f.Pose.SpriteBounds().H <= previous.Pose.SpriteBounds().H ||
				f.HitRects.Body.H <= previous.HitRects.Body.H || f.RenderKey == previous.RenderKey {
				t.Errorf("%gx %s: cell %g, sprite height %g, hit height %g", dpr, tc.size, f.Pose.CellSize, f.Pose.SpriteBounds().H, f.HitRects.Body.H)
			}
			previous = f
		}
	}
}

func TestPose(t *testing.T) {
	e := setup()
	f := advance(e, 0)
	if f.Pose.KitID != prefs.PetDeepseekHarness || f.Pose.Anchor != (Point{1080, 610}) || f.Pose.Hand != (Point{1057.5, 532}) || f.Pose.Body.H != 141 || f.HitRects.Body.Y != 463 || f.HitRects.Body.H != 151 {
		t.Fatal(f)
	}
	for id, k := range kits {
		e.client = id
		for act, clip := range map[string]string{"": "idle", "bash": "type", "write": "type", "edit": "sketch", "read": "read", "search": "lens", "think": "think", "wait": "idle"} {
			if e.clip(act) != clip {
				t.Fatal(act)
			}
		}
		for _, clip := range []string{"held", "glad", "doze", "stretch", "type", "read", "think", "lens", "sketch", "coffee", "greet"} {
			if k.frame(clip, 0) != clip {
				t.Fatalf("%s %s", id, clip)
			}
		}
		if k.frame("coffee", 3) != "coffee-sip" {
			t.Fatal("sip")
		}
	}
	// Map iteration above can end on Claude, whose pat expression is happy.
	e.client = prefs.PetDeepseekHarness
	e.t = 10
	if e.clip("wait") != "coffee" {
		t.Fatal("coffee")
	}
	e.t = 0
	if e.pose().LegLift != 0 {
		t.Fatal("near")
	}
	e.t = 2.1
	if e.pose().LegLift != 1 {
		t.Fatal("far")
	}
	e.t = .5
	if kits[e.client].Curl != nil && e.pose().CurlSway != 1 {
		t.Fatal("curl")
	}
	e.t = 0
	e.blink, e.whim, e.wave, e.pat, e.bang, e.pout, e.dizzy = .1, 1, 1, 1, 1, 1, 1
	e.whimFace = "sparkle"
	for _, tc := range []struct {
		want  string
		timer *float64
	}{{"wince", &e.dizzy}, {"pout", &e.pout}, {"wow", &e.bang}, {"shy", &e.pat}, {"happy", &e.wave}, {"sparkle", &e.whim}, {"blink", &e.blink}} {
		if e.mood(true) != tc.want {
			t.Fatal(tc.want, e.mood(true))
		}
		*tc.timer = 0
	}
	if e.mood(true) != "happy" {
		t.Fatal("hover")
	}
	for _, tc := range []struct {
		level prefs.ToyLevel
		want  motion
	}{{prefs.ToyCalm, motion{0, 0, 3}}, {prefs.ToyNormal, motion{1, 1, 7}}, {prefs.ToyLively, motion{1.5, 1.8, 9}}} {
		e.cfg.Level = tc.level
		if e.motion() != tc.want {
			t.Fatal(tc)
		}
	}
	e.cfg.Level = prefs.ToyCalm
	e.hop = .5
	if e.pose().Anchor.Y != 604 || e.pose().LegLift != -1 {
		t.Fatal("calm hop fallback")
	}
}

func TestKeysCadenceAndMemo(t *testing.T) {
	e := setup()
	f := advance(e, 0)
	if f.NextDelay != time.Second/15 || f.RenderKey == 0 || advance(e, .1).RenderKey != f.RenderKey || advance(setup(), 0).RenderKey != f.RenderKey {
		t.Fatal("idle")
	}
	e.geometry.Scale = 2
	k := advance(e, 0).RenderKey
	if k == f.RenderKey {
		t.Fatal("scale")
	}
	e.cfg.Locale = prefs.LocaleJa
	if k == advance(e, 0).RenderKey {
		t.Fatal("locale")
	}
	e.selectItem(MenuPat)
	f, actions := e.Step(time.Second, e.wall)
	if math.Abs(e.t-.3) > 1e-8 || len(actions) != 0 || f.NextDelay != time.Second/30 || !hasEffect(f, EffectHeart) {
		t.Fatal(f, actions)
	}
	advance(e, 1.6)
	_, actions = e.Step(150*time.Millisecond, e.wall)
	if len(actions) != 1 || actions[0].Kind != ActionSaveMemo || actions[0].Memo.Pats != 1 {
		t.Fatal(actions)
	}
	e.selectItem(MenuPat)
	if actions[0].Memo.Pats != 1 {
		t.Fatal("mutable action")
	}
	if _, actions = e.Step(0, e.wall); len(actions) > 0 {
		t.Fatal("replayed action")
	}
	e.memo.Quiet = true
	e.settle()
	e.usage(&Today{})
	e.usage(&Today{Tokens: 500000})
	e.Step(0, time.Date(2026, 11, 16, 16, 0, 0, 0, time.UTC))
	if m := e.Memo(); m.Date != "2026-11-17" || !m.Quiet || !m.HasSpot || m.Pats != 0 || m.LastMilestone != 0 || len(m.Milestones) != 0 || e.today != nil {
		t.Fatal(m)
	}
}

func TestPatPokeAndGreet(t *testing.T) {
	e := setup()
	p := Point{e.pos.X, e.top() + 30}
	for _, dx := range []float64{0, 5, -5, 5, -5, 5, -5} {
		e.Apply(Input{Pointer: &Pointer{Local: Point{p.X + dx, p.Y}}})
		advance(e, .1)
	}
	f := advance(e, .1)
	if e.memo.Pats != 1 || f.Pose.Face != "shy" || f.Pose.Blush <= 0 || !hasEffect(f, EffectHeart) {
		t.Fatal(f)
	}
	advance(e, 2)
	e.cfg.Pet.Grab = false
	hit := e.bodyHit()
	for i := range 5 {
		e.down(p, time.Time{})
		e.drag(Point{}, time.Time{})
		e.release(p, false, time.Time{})
		f = advance(e, .1)
		if f.HitRects.Body != hit || i == 0 && (!hasEffect(f, EffectBang) || f.Pose.Face != "wow") {
			t.Fatal(f)
		}
	}
	if f.Pose.Face != "pout" || f.Speech.Kind != SpeechPoked || !hasEffect(f, EffectAnger) {
		t.Fatal(f)
	}
	advance(e, 3.5)
	e.Apply(Input{Gesture: &Gesture{Kind: GestureDoubleClick, Position: p}})
	f = advance(e, 0)
	if f.Speech.Kind != SpeechGreet || f.Pose.Clip != "greet" || f.Speech.Greeting.Pats != 1 {
		t.Fatal(f)
	}
}

func TestDragCarryCancelAndFling(t *testing.T) {
	e := setup()
	p := Point{1080, 520}
	send := func(kind GestureKind, x float64, ms int) {
		e.Apply(Input{Generation: 1, At: start.Add(time.Duration(ms) * time.Millisecond), Gesture: &Gesture{Kind: kind, Position: Point{x, p.Y}}})
	}
	send(GestureDown, p.X, 10)
	e.Apply(Input{Generation: 2, Pointer: &Pointer{Lost: true}})
	e.Apply(Input{Generation: 1, At: start, Pointer: &Pointer{Edge: EdgeUp}})
	send(GestureMove, p.X+5, 15)
	f, a := e.Step(0, e.wall)
	if !f.HoldActive || f.CarryActive || f.PointerMode != PointerAuto || len(a) != 1 || a[0].PointerMode != PointerAuto {
		t.Fatal(f, a)
	}
	send(GestureMove, p.X+6, 20)
	send(GestureMove, 1200, 40)
	f = advance(e, 0)
	if !f.CarryActive || f.Pose.Clip != "held" || e.pos.X != 1194 {
		t.Fatal(f)
	}
	send(GestureUp, 1200, 45)
	f, a = e.Step(0, e.wall)
	if !f.Pose.Flying || f.HoldActive || len(a) != 1 || a[0].PointerMode != PointerPainted || e.velocity.X != 1600 {
		t.Fatal(f, a)
	}
	f = advance(e, .1)
	if e.velocity.X >= 0 || !hasEffect(f, EffectDizzyStar) || !hasEffect(f, EffectDust) {
		t.Fatal(f)
	}
	advance(e, 3)
	if !e.floating() || !e.memo.HasSpot {
		t.Fatal("settle")
	}
	e.syncCrew(activity{members: []conversation{convo("x", "pi", "think", "")}})
	e.selectItem(MenuPat)
	advance(e, .1)
	e.down(Point{e.pos.X, p.Y}, time.Time{})
	e.drag(Point{e.pos.X - 20, p.Y}, time.Time{})
	e.hoverID = "x"
	e.puff(EffectBurst, e.pos, 1, "red", "", 1, 1, 1, 1, false)
	points := []*Point{&e.pos, e.pointer, e.press, &e.grab.samples[0].Point, &e.hearts[0].Point, &e.crew.members[0].orb.Point}
	var before []Point
	for _, q := range points {
		before = append(before, *q)
	}
	e.Apply(Input{Carry: &Carry{-500, 12}, Geometry: &Geometry{W: 1000, H: 800, DPR: 1.5}})
	for i, q := range points {
		if q.X != before[i].X-500 || q.Y != before[i].Y+12 {
			t.Fatalf("carry %d", i)
		}
	}
	if e.hoverID != "" || len(e.particles) > 0 {
		t.Fatal("stale carry effects")
	}
	e.Apply(Input{Pointer: &Pointer{Lost: true}})
	if !e.floating() || e.press != nil || e.velocity != (Point{}) {
		t.Fatal("lost capture")
	}
	e.down(Point{e.pos.X, e.pos.Y - 10}, time.Time{})
	e.drag(Point{10, 0}, time.Time{})
	e.drag(Point{20, 0}, time.Time{})
	advance(e, .1)
	e.release(Point{}, false, time.Time{})
	if !e.floating() || e.top() < e.geometry.Top+5 {
		t.Fatal("paused throw or top margin")
	}
}

func TestMilestones(t *testing.T) {
	for i, tokens := range stages {
		e := setup()
		e.usage(&Today{Tokens: tokens})
		f := advance(e, 0)
		if e.stage() != i || f.Pose.GearStage != 0 || f.Speech.Visible {
			t.Fatal(i, f)
		}
		if i == 0 {
			continue
		}
		e.usage(&Today{})
		e.usage(&Today{Tokens: tokens})
		f = advance(e, .1)
		if f.Pose.Clip != "glad" || !hasEffect(f, EffectConfetti) || f.Speech.Kind != SpeechMilestone || len(e.memo.Milestones) != 1 || e.memo.LastMilestone != tokens || e.memo.LastMilestoneAt != 872 {
			t.Fatal(i, f)
		}
		if f.Pose.GearStage != 0 || f.Speech.Text != "" {
			t.Fatal(i, f.Speech)
		}
	}
	e := setup()
	e.cfg.Milestone = false
	e.usage(&Today{})
	e.usage(&Today{Tokens: 1e9})
	if f := advance(e, 0); e.stage() != 7 || f.Pose.GearStage != 0 || f.Speech.Visible {
		t.Fatal(f)
	}
}

func TestSleepAndAway(t *testing.T) {
	e := setup()
	f := advance(e, 35)
	if f.Pose.Clip != "doze" || !hasEffect(f, EffectZ) || f.NextDelay != time.Second/6 {
		t.Fatal(f)
	}
	e.readIdle(Idle{Available: true})
	if advance(e, .1).Pose.Sleeping {
		t.Fatal("keyboard")
	}
	advance(e, 35)
	e.move(Point{10, 10})
	if e.sleeping {
		t.Fatal("movement")
	}
	advance(e, 35)
	r := convo("a", "codex", "write", "")
	e.syncCrew(activity{members: []conversation{r}})
	f = advance(e, .1)
	if f.Pose.Clip != "stretch" {
		t.Fatal(f)
	}
	e.usage(&Today{Tokens: 500})
	e.activityAt, e.running = e.wall, true
	e.readIdle(Idle{Available: true, IdleDuration: 600 * time.Second})
	if e.away() {
		t.Fatal("still working")
	}
	e.activityAt = e.wall.Add(-61 * time.Second)
	e.greet()
	e.readIdle(Idle{Available: true, IdleDuration: 600 * time.Second})
	if !e.away() || len(e.bubbles) > 0 {
		t.Fatal("stale feed")
	}
	r.act = "wait"
	e.syncCrew(activity{members: []conversation{r}})
	e.usage(&Today{Tokens: 650})
	f = advance(e, 5)
	if !f.Pose.Sleeping || e.awayReplies != 1 || f.Speech.Visible {
		t.Fatal(f)
	}
	e.readIdle(Idle{Available: true, IdleDuration: time.Second})
	f = advance(e, 0)
	if f.Speech.Kind != SpeechBack || !f.Speech.Clickable || f.Pose.Clip != "stretch" || !strings.Contains(f.Speech.Text, "150 tokens used") || !strings.Contains(f.Speech.Title, "10 min") {
		t.Fatal(f)
	}
	e.readIdle(Idle{Available: true, AwayAfter: time.Second, IdleDuration: 4 * time.Second})
	if e.away() {
		t.Fatal("minimum")
	}
	e.readIdle(Idle{Available: true, AwayAfter: time.Second, IdleDuration: 5 * time.Second})
	e.usage(&Today{Tokens: 20})
	e.move(Point{100, 200})
	if e.away() || strings.Contains(advance(e, 0).Speech.Text, "tokens") {
		t.Fatal("day reset away")
	}
}

func TestGreeting(t *testing.T) {
	for _, tc := range []struct {
		locale            prefs.Locale
		title, text, next string
	}{
		{prefs.LocaleEn, "1 reply written today", "60.8M tokens used · patted 2 times", "139M to go until 200M"},
		{prefs.LocaleZhCN, "今天写完 1 次回复", "用掉 6076万 Token · 摸了 2 次头", "离 2亿 还差 1.39亿"},
		{prefs.LocaleJa, "今日の返信 1 回", "6076万 トークンを使いました · なでた回数 2 回", "2億 まで あと 1.39億"},
	} {
		e := setup()
		e.cfg.Locale = tc.locale
		e.memo.Replies, e.memo.Pats = 1, 2
		e.memo.Milestones = []Milestone{{50000000, 873}}
		model, client := "claude-opus-5-5", "claude_code"
		hours := make([]int64, 24)
		hours[10] = 9e6
		e.usage(&Today{Tokens: 60760000, Hours: hours, Model: &model, Client: &client})
		e.greet()
		s := advance(e, 0).Speech
		day := s.Greeting
		if s.Title != tc.title || s.Text != tc.text || len(day.Lines) != 4 || day.Lines[1] != tc.next || day.PeakHour != 10 || day.Hour != 14 || !strings.Contains(day.Lines[3], "Claude Code") {
			t.Fatal(s, day)
		}
		if tc.locale == prefs.LocaleZhCN && !reflect.DeepEqual(day.Lines, []string{"14:33 冲过了 5000万 Token ✨", "离 2亿 还差 1.39亿", "10–11 点最忙，用了 900万", "Claude Code 最勤快，主要在用 claude-opus-5-5"}) {
			t.Fatal(day)
		}
	}
	e := setup()
	for n, want := range map[int64]string{999: "999", 1125: "1.13K", 999500: "1M", 100500000: "101M"} {
		if e.compact(n) != want {
			t.Fatal(n, e.compact(n))
		}
	}
	e.cfg.Locale = prefs.LocaleJa
	if e.compact(9999) != "9,999" || e.compact(99999999) != "1億" {
		t.Fatal("compact")
	}
}

func TestSpeechAndMenu(t *testing.T) {
	e := setup()
	for _, client := range []string{"a", "b", "c", "d", "c"} {
		e.say(bubble{kind: SpeechReply, client: client, life: 5})
	}
	if len(e.bubbles) != 3 || e.bubbles[0].client != "a" || e.bubbles[1].client != "d" || e.bubbles[2].client != "c" {
		t.Fatal(e.bubbles)
	}
	e.say(bubble{kind: SpeechPoked, life: 2.4})
	if e.bubbles[0].kind != SpeechPoked || len(e.bubbles) != 3 {
		t.Fatal("priority")
	}
	e.gesture(Gesture{Kind: GestureHover, Hovered: true}, time.Time{})
	if advance(e, 3).Speech.Kind != SpeechPoked {
		t.Fatal("hover")
	}
	e.gesture(Gesture{Kind: GestureHover}, time.Time{})
	e.pos.Y = 200
	f := advance(e, .01)
	if f.Speech.Kind != SpeechReply || !f.Speech.FlipBelow {
		t.Fatal(f)
	}
	p := Point{e.pos.X, e.pos.Y - 20}
	e.gesture(Gesture{Kind: GestureContextMenu, Position: p}, time.Time{})
	f = advance(e, 0)
	e.Apply(Input{Layout: &Layout{RenderKey: f.RenderKey, Menu: Rect{W: 208, H: 160}, Bubble: Rect{W: 230, H: 60}}})
	f = advance(e, 0)
	if !f.Menu.Open || len(f.Menu.Items) != 6 || f.Menu.Items[2].ID != MenuQuiet || f.Menu.Items[3].ID != MenuHide || !f.Menu.Items[4].SeparatorBefore || f.HitRects.Menu.W != 208 || f.HitRects.Bubble != f.Speech.Bounds || f.Speech.Bounds.W != 230 {
		t.Fatal(f)
	}
	e.gesture(Gesture{Kind: GestureMenuSelect, Item: MenuQuiet}, time.Time{})
	e.greet()
	f, a := e.Step(0, e.wall)
	if f.Speech.Visible || f.Menu.Open || len(a) != 2 || a[1].Kind != ActionSaveMemo || a[0].Kind != ActionSetQuiet || !a[0].Quiet {
		t.Fatal(f, a)
	}
	e.gesture(Gesture{Kind: GestureContextMenu, Position: p}, time.Time{})
	if !advance(e, 0).Menu.Items[2].Checked {
		t.Fatal("checked")
	}
	p.X -= 10
	e.gesture(Gesture{Kind: GestureDown, Position: p}, time.Time{})
	f = advance(e, 0)
	if f.Menu.Open || !f.HoldActive {
		t.Fatal("swallowed down")
	}
}

func TestTSRandomAndFeedReplay(t *testing.T) {
	rand := seededRandom(5)
	for _, want := range []float64{.6897749109193683, .7727432732935995, .21976301027461886} {
		if got := rand(); got != want {
			t.Fatalf("seed 5: got %g, want %g", got, want)
		}
	}
	e := setup()
	feed := func(raw string) { e.Apply(Input{Reading: &Reading{Activity: []byte(raw)}}) }
	feed(`{"now":"2026-11-16T06:32:00Z","calls":[{"session_id":"s","client_type":"codex","model":"gpt-5","started_at":"2026-11-16T06:31:58Z","completed_at":null,"status":"pending","output":{"kind":"text"}}]}`)
	if f := advance(e, .1); f.Pose.Clip != "type" || len(f.Orbs) != 1 || f.Orbs[0].RingProgress != 1 {
		t.Fatal(f)
	}
	feed(`{"now":"2026-11-16T06:32:01Z","calls":[{"session_id":"s","started_at":"2026-11-16T06:31:58Z","status":"bad"}]}`)
	if f := advance(e, 1); f.Pose.Clip != "type" || f.Orbs[0].Client != "codex" {
		t.Fatal(f)
	}
	feed(`{"now":"2026-11-16T06:32:02Z","calls":[{"session_id":"s","client_type":"codex","model":"gpt-5","started_at":"2026-11-16T06:31:58Z","completed_at":"2026-11-16T06:32:02Z","status":"succeeded","output_tokens":600,"output":{"kind":"text"}}]}`)
	f := advance(e, 2.1)
	if f.Speech.Title != "Codex is done" || !f.Speech.Clickable || f.Chips[0].Text != "10 tok/s" || e.memo.Replies != 1 {
		t.Fatal(f)
	}
	advance(e, 4.1)
	if e.wave > 0 || !advance(e, 0).Speech.Visible {
		t.Fatal("visible wave cap")
	}
}

func TestPointerOrderingAndDayBoundary(t *testing.T) {
	e := setup()
	day := start.AddDate(0, 0, 1)
	e.Step(0, day)
	e.countPat()
	p := Point{1080, 540}
	e.Apply(Input{At: day, Gesture: &Gesture{Kind: GestureDown, Position: p}})
	e.Apply(Input{At: start, Pointer: &Pointer{Edge: EdgeUp}})
	if e.memo.Pats != 1 || e.press == nil {
		t.Fatal("stale probe changed capture or day")
	}
	e.Apply(Input{At: day, Pointer: &Pointer{Local: p, Down: true, Edge: EdgeDown}})
	e.Apply(Input{At: day, Pointer: &Pointer{Local: Point{}, Down: true}})
	if e.grab != nil {
		t.Fatal("probe started drag")
	}
	e.Apply(Input{At: day, Pointer: &Pointer{Local: p, Edge: EdgeUp}})
	f, a := e.Step(0, day)
	if f.HoldActive || len(a) != 2 || a[0].PointerMode != PointerAuto || a[1].PointerMode != PointerPainted {
		t.Fatal(f, a)
	}
}

func TestMemoSaturatingCountsAndExplicitPrefs(t *testing.T) {
	e := setup()
	e.Apply(Input{Memo: &Memo{Date: start.Format(time.DateOnly), Character: prefs.PetDeepseekHarness, Replies: MaxMemoCount - 1, Pats: MaxMemoCount - 1}})
	cfg := e.cfg
	cfg.Pet.Character = prefs.PetDeepseekHarness
	cfg.Quiet = true
	e.Apply(Input{Prefs: &cfg})
	cfg.Quiet = false
	e.Apply(Input{Prefs: &cfg})
	for range 3 {
		e.selectItem(MenuPat)
		e.countReply(start.UnixNano(), "codex")
	}
	m := e.Memo()
	if !m.CharacterTouched || !m.QuietTouched || m.Quiet || m.Pats != MaxMemoCount || m.Replies != MaxMemoCount {
		t.Fatal(m)
	}
}

func TestRepeatedContextMenuMeasurement(t *testing.T) {
	e := setup()
	e.pos = Point{e.geometry.W - 75, e.geometry.H - 25}
	e.keepOn()
	open := func(dy float64) Point {
		p := Point{e.pos.X, e.pos.Y - dy}
		e.Apply(Input{Gesture: &Gesture{Kind: GestureContextMenu, Position: p}})
		return p
	}
	open(20)
	f := advance(e, 0)
	e.Apply(Input{Layout: &Layout{RenderKey: f.RenderKey, Menu: Rect{W: 382, H: 332}}})
	f = advance(e, 0)
	if f.HitRects.Menu.W != 382 {
		t.Fatal(f.HitRects)
	}
	for _, dy := range []float64{25, 30, 35} {
		if dy == 35 {
			e.Apply(Input{Gesture: &Gesture{Kind: GestureMenuDismiss}})
			f = advance(e, 0)
			e.Apply(Input{Layout: &Layout{RenderKey: f.RenderKey}})
			if f.Menu.Open || f.HitRects.Menu != (Rect{}) {
				t.Fatal("stale menu")
			}
		}
		p := open(dy)
		want := Rect{X: e.geometry.W - 308 - 382, Y: e.geometry.H - CompanionHeight - 4, W: 382, H: 332}
		if e.menuBounds != want {
			t.Fatalf("before frame: %v want %v", e.menuBounds, want)
		}
		f = advance(e, 0)
		if !f.Menu.Open || f.Menu.Anchor != p || f.HitRects.Menu != want {
			t.Fatal(f.Menu, f.HitRects)
		}
	}
	play := f.HitRects.Menu
	e.chooseCompanion(MenuTea)
	e.layout.Menu.H = CompanionHeight
	if tea := e.menuRect(); tea.X != play.X || tea.Y != play.Y {
		t.Fatalf("tabs jumped %v to %v", play, tea)
	}
}

func TestTallSpeechAndUpperEdgeChips(t *testing.T) {
	for _, width := range []float64{1024, 480} {
		e := setup()
		g := Geometry{W: width, H: 600, Top: 24, Floor: 598, DPR: 2}
		e.Apply(Input{Geometry: &g})
		e.usage(&Today{Tokens: 1_000_000_000, Hours: make([]int64, 24)})
		for i, tokens := range stages[1:] {
			e.memo.Milestones = append(e.memo.Milestones, Milestone{Tokens: tokens, At: 60 * i})
		}
		e.greet()
		f := advance(e, 0)
		e.Apply(Input{Layout: &Layout{RenderKey: f.RenderKey, Bubble: Rect{W: 320, H: 400}}})
		for _, tc := range []struct {
			y     float64
			below bool
		}{{260, true}, {460, false}} {
			e.pos.Y = tc.y
			f = advance(e, 0)
			s := f.Speech
			r := s.Bounds
			if s.Kind != SpeechGreet || s.Greeting == nil || s.FlipBelow != tc.below || r.H != 400 || r.Y < g.Top+8 || r.Y+r.H > g.H-8 || r.X < 8 || r.X+r.W > g.W-8 {
				t.Fatalf("width %g, Y %g: %+v", width, tc.y, s)
			}
			if s.FlipBelow && s.Anchor.Y != r.Y || !s.FlipBelow && s.Anchor.Y != r.Y+r.H || f.HitRects.Bubble != (Rect{}) {
				t.Fatal(s, f.HitRects)
			}
		}
		e.dismiss()
		e.say(bubble{kind: SpeechReply, life: 5})
		f = advance(e, 0)
		e.Apply(Input{Layout: &Layout{RenderKey: f.RenderKey, Bubble: Rect{W: 320, H: 400}}})
		f = advance(e, 0)
		if r := f.HitRects.Bubble; r != f.Speech.Bounds || r.Y < g.Top+8 || r.Y+r.H > g.H-8 || r.H != 400 {
			t.Fatal(f.Speech, r)
		}
		advance(e, 2.5) // Let the greeting wave finish before testing the work chips.
		e.pos.Y = 0
		e.keepOn()
		e.syncCrew(activity{members: []conversation{convo("s", "codex", "read", "Read")}})
		f = advance(e, .1)
		if len(f.Chips) != 2 || f.Chips[0].Anchor.Y <= f.Pose.Anchor.Y || f.Chips[1].Anchor.Y-f.Chips[0].Anchor.Y != 26 {
			t.Fatal(f.Chips)
		}
		for _, c := range f.Chips {
			if c.Anchor.Y < g.Top+12 || c.Anchor.Y > g.H-12 {
				t.Fatal(c)
			}
		}
	}
}

func TestMidnightDropsQueuedGreeting(t *testing.T) {
	e := NewEngine(WithLocation(time.UTC))
	before := time.Date(2026, 11, 8, 23, 59, 59, 0, time.UTC)
	g := Geometry{W: 1200, H: 800, Floor: 798, DPR: 2}
	e.Apply(Input{At: before, Geometry: &g, Reading: &Reading{Today: &Today{Tokens: 500_000, Hours: make([]int64, 24)}}})
	e.Step(0, before)
	e.countPat()
	// Queue a greeting behind a priority bubble just before midnight.
	e.say(bubble{kind: SpeechPoked, life: 5})
	e.greet()
	if len(e.bubbles) != 2 || e.bubbles[1].kind != SpeechGreet || e.bubbles[1].day.Today == nil {
		t.Fatalf("expected queued greeting with yesterday usage, got %+v", e.bubbles)
	}
	after := time.Date(2026, 11, 9, 0, 0, 1, 0, time.UTC)
	e.Apply(Input{At: after})
	f, _ := e.Step(0, after)
	if f.Pose.GearStage != 1 || e.Memo().Pats != 0 {
		t.Fatalf("midnight must reset pats but retain the star, got %d", f.Pose.GearStage)
	}
	// Dismiss the remaining non-day bubble; yesterday's greeting must not surface.
	e.dismiss()
	f, _ = e.Step(0, after)
	if f.Speech.Visible || f.Speech.Kind == SpeechGreet {
		t.Fatalf("yesterday greeting surfaced after midnight: %+v", f.Speech)
	}
}

func TestFailedCallFollowedByPendingRetryDoesNotFabricateReply(t *testing.T) {
	e := setup()
	// 1. Conversation starts with an active pending call.
	e.syncCrew(activity{members: []conversation{convo("s1", "codex", "think", "")}})
	advance(e, 1.1)
	// 2. The call fails (act=wait, failed=true, completedAt set).
	failed := convo("s1", "codex", "wait", "")
	failed.failed = true
	failed.completedAt = 1000
	e.syncCrew(activity{members: []conversation{failed}})
	advance(e, 0.2)
	// 3. Before the 3s hold drains, a retry starts and is still pending (failed=false).
	retry := convo("s1", "codex", "think", "")
	retry.failed = false
	e.syncCrew(activity{members: []conversation{retry}})
	// 4. Advance past the initial step hold so the queued failed wait step pops.
	for range 12 {
		advance(e, 0.5)
	}
	if e.memo.Replies != 0 {
		t.Fatalf("expected 0 replies after failed call + pending retry, got %d", e.memo.Replies)
	}
	f := advance(e, 0)
	if f.Speech.Kind == SpeechReply {
		t.Fatalf("unexpected reply speech after failed call + pending retry: %+v", f.Speech)
	}
}

func TestNewDayMemoClearsYesterdayUsageAndBubbles(t *testing.T) {
	e := NewEngine(WithLocation(time.UTC))
	before := time.Date(2026, 11, 8, 23, 59, 59, 0, time.UTC)
	g := Geometry{W: 1200, H: 800, Floor: 798, DPR: 2}
	e.Apply(Input{At: before, Geometry: &g, Reading: &Reading{Today: &Today{Tokens: 500_000, Hours: make([]int64, 24)}}})
	e.Step(0, before)
	e.say(bubble{kind: SpeechMilestone, life: 6, tokens: 500_000})
	e.greet()
	nextDay := Memo{Date: "2026-11-09", Character: prefs.PetDeepseekHarness, Imported: true}
	after := time.Date(2026, 11, 9, 0, 0, 1, 0, time.UTC)
	e.Apply(Input{At: after, Memo: &nextDay})
	f, _ := e.Step(0, after)
	if f.Pose.GearStage != 0 || f.Speech.Visible {
		t.Fatalf("new-day memo retained yesterday state: stage=%d speech=%+v", f.Pose.GearStage, f.Speech)
	}
	// Advancing past the prior milestone duration must not reveal yesterday's queued greeting.
	f, _ = e.Step(6*time.Second, after.Add(6*time.Second))
	if f.Speech.Visible {
		t.Fatalf("yesterday queued greeting appeared after new-day memo: %+v", f.Speech)
	}
}

func TestDelayedCrewEntryDuringFailoverDoesNotFabricateReply(t *testing.T) {
	e := setup()
	// Establish two earlier conversations so a third conversation enters staggered.
	c1 := convo("s1", "claude_code", "think", "")
	c2 := convo("s2", "gemini_cli", "think", "")
	e.syncCrew(activity{members: []conversation{c1, c2}})
	advance(e, 0.2)
	// Third conversation begins with a pending text-producing call.
	c3 := convo("s3", "codex", "write", "")
	e.syncCrew(activity{members: []conversation{c1, c2, c3}})
	advance(e, 0.2)
	// Call fails with failover info before s3 finishes staggered entry.
	c3Fail := convo("s3", "codex", "wait", "")
	c3Fail.failed = true
	c3Fail.completedAt = 1000
	c3Fail.failovers = []string{"fo-1"}
	e.syncCrew(activity{members: []conversation{c1, c2, c3Fail}})
	advance(e, 1.0) // s3 enters while failed & slipping from failover
	// Pending retry clears member-level failed flag while placeholder step is still held by slip.
	c3Retry := convo("s3", "codex", "think", "")
	c3Retry.failed = false
	e.syncCrew(activity{members: []conversation{c1, c2, c3Retry}})
	for range 12 {
		advance(e, 0.25)
	}
	if e.memo.Replies != 0 {
		t.Fatalf("expected 0 replies for delayed crew entry + failover + retry, got %d", e.memo.Replies)
	}
	if f := advance(e, 0); f.Speech.Kind == SpeechReply {
		t.Fatalf("unexpected SpeechReply after delayed failover retry: %+v", f.Speech)
	}
}

func TestSyntheticParentWithFailedChildDoesNotFabricateReply(t *testing.T) {
	e := NewEngine(WithLocation(time.UTC))
	g := Geometry{W: 1200, H: 800, Floor: 798, DPR: 2}
	t0 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	// 1. Only a failed child session exists; parent has zero calls (synthetic wait).
	raw1 := []byte(`{
		"now":"2026-11-08T12:00:00Z",
		"calls":[
			{"session_id":"other","client_type":"claude_code","started_at":"2026-11-08T11:59:55Z","status":"pending"},
			{"session_id":"child","parent_session_id":"parent","client_type":"codex","started_at":"2026-11-08T11:59:02Z","completed_at":"2026-11-08T11:59:03Z","status":"failed"}
		]
	}`)
	e.Apply(Input{At: t0, Geometry: &g, Reading: &Reading{Prepared: PrepareActivity(raw1)}})
	e.Step(0, t0)
	// 2. Parent starts a pending retry with a failover before entry while child is still active.
	t1 := t0.Add(400 * time.Millisecond)
	raw2 := []byte(`{
		"now":"2026-11-08T12:00:00.400Z",
		"calls":[
			{"session_id":"other","client_type":"claude_code","started_at":"2026-11-08T11:59:55Z","status":"pending"},
			{"session_id":"child","parent_session_id":"parent","client_type":"codex","started_at":"2026-11-08T11:59:02Z","completed_at":"2026-11-08T11:59:03Z","status":"failed"},
			{"session_id":"parent","client_type":"codex","started_at":"2026-11-08T12:00:00.300Z","status":"pending","failed_service_id":"svc-a"}
		]
	}`)
	e.Apply(Input{At: t1, Reading: &Reading{Prepared: PrepareActivity(raw2)}})
	e.Step(400*time.Millisecond, t1)
	// 3. Child ages out (>60s) during failover slip; parent is still pending with zero completed calls.
	t2 := t0.Add(4 * time.Second)
	raw3 := []byte(`{
		"now":"2026-11-08T12:00:04Z",
		"calls":[
			{"session_id":"other","client_type":"claude_code","started_at":"2026-11-08T11:59:55Z","status":"pending"},
			{"session_id":"child","parent_session_id":"parent","client_type":"codex","started_at":"2026-11-08T11:59:02Z","completed_at":"2026-11-08T11:59:03Z","status":"failed"},
			{"session_id":"parent","client_type":"codex","started_at":"2026-11-08T12:00:00.300Z","status":"pending","failed_service_id":"svc-a"}
		]
	}`)
	e.Apply(Input{At: t2, Reading: &Reading{Prepared: PrepareActivity(raw3)}})
	now := t2
	for range 20 {
		now = now.Add(500 * time.Millisecond)
		f, _ := e.Step(500*time.Millisecond, now)
		if e.memo.Replies != 0 || f.Speech.Kind == SpeechReply {
			t.Fatalf("synthetic parent with failed child fabricated reply: replies=%d speech=%+v", e.memo.Replies, f.Speech)
		}
	}
}

func TestMemoSnapshotsFollowChangesNotFrames(t *testing.T) {
	e := setup()
	initial := e.TakeMemoSnapshot()
	if initial == nil || initial.Date != e.memo.Date {
		t.Fatal("missing initial snapshot")
	}
	e.menu = &e.pos
	e.chooseCompanion(MenuTea)
	advance(e, 1)
	if e.TakeMemoSnapshot() != nil {
		t.Fatal("animation republished unchanged progress")
	}
	e.serve(Peach)
	fed := e.TakeMemoSnapshot()
	if fed == nil || fed.Companionship.Shelf.FedToday != 1 || initial.Companionship.Shelf.FedToday != 0 {
		t.Fatal("first cup was not published immediately and independently")
	}
	advance(e, 4.2)
	if e.TakeMemoSnapshot() != nil {
		t.Fatal("disk debounce republished the last snapshot")
	}
	e.chooseCompanion(MenuWardrobe)
	e.chooseCompanion("night")
	if e.TakeMemoSnapshot() != nil {
		t.Fatal("trial was persisted")
	}
	e.chooseCompanion(MenuPlain)
	if current := e.TakeMemoSnapshot(); current == nil || current.Companionship.DeepSeek.Outfit != MenuPlain || fed.Companionship.DeepSeek.Outfit != "" {
		t.Fatal("headwear choice did not produce an independent snapshot")
	}
	e.Apply(Input{Memo: fed})
	if restored := e.TakeMemoSnapshot(); restored == nil || restored.Companionship != fed.Companionship {
		t.Fatal("restored progress did not reach the panel")
	}
	e.Step(0, start.AddDate(0, 0, 1))
	if tomorrow := e.TakeMemoSnapshot(); tomorrow == nil || tomorrow.Companionship.Shelf.FedToday != 0 || fed.Companionship.Shelf.FedToday != 1 {
		t.Fatal("new day did not publish a fresh snapshot")
	}
}

// Include render-key generation, which runs on every overlay tick even
// when the menu is closed. Warm the sprite cache before timing.
func BenchmarkCompanionFrame(b *testing.B) {
	for _, page := range []MenuID{"", MenuTea, MenuWardrobe} {
		name := string(page)
		if name == "" {
			name = "idle"
		}
		b.Run(name, func(b *testing.B) {
			e := setup()
			e.memo.Companionship.Days = 1
			e.memo.Companionship.DeepSeek.Outfit = "star"
			if page != "" {
				e.menu = &e.pos
				e.menuPage = page
				e.layout.Menu = Rect{W: 382, H: 502}
			}
			e.frame()
			b.ReportAllocs()
			for b.Loop() {
				e.Step(time.Second/15, start)
			}
		})
	}
}
