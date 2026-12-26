package scene

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// Each snapshot uses the same gateway clock as the test's manual clock.
func pollActivity(t *testing.T, e *PetEngine, calls ...call) Frame {
	t.Helper()
	if calls == nil {
		calls = []call{}
	}
	raw, err := json.Marshal(contract.RequestActivity{Now: e.wall, Calls: calls})
	if err != nil {
		t.Fatal(err)
	}
	prepared := PrepareActivity(raw)
	if !prepared.valid {
		t.Fatalf("invalid activity: %s", raw)
	}
	e.Apply(Input{At: e.wall, Reading: &Reading{Prepared: prepared}})
	return advance(e, 0)
}

func textCall(id string, offset time.Duration) call {
	return call{SessionID: contract.SessionID(id), ClientType: "codex", Model: "gpt-5", StartedAt: start.Add(offset), Status: "pending", Output: &contract.OutputActivity{Kind: "text"}}
}

func finish(c call, after time.Duration) call {
	end := c.StartedAt.Add(after)
	c.CompletedAt = &end
	c.Status = "succeeded"
	return c
}

func TestShortRepliesBetweenPolls(t *testing.T) {
	e := setup()
	old := finish(textCall("old", -time.Second), time.Millisecond)
	pollActivity(t, e, old)
	advance(e, 1)
	a := finish(textCall("s", 100*time.Millisecond), 500*time.Millisecond)
	f := pollActivity(t, e, old, a)
	if e.Memo().Replies != 1 || f.Speech.Kind != SpeechReply {
		t.Fatal(e.Memo(), f.Speech)
	}
	b := finish(textCall("s", 1100*time.Millisecond), 100*time.Millisecond)
	c := finish(textCall("s", 1500*time.Millisecond), 200*time.Millisecond)
	advance(e, 1)
	pollActivity(t, e, c, b, a, old)
	pollActivity(t, e, old, a, b, c)
	if e.Memo().Replies != 3 {
		t.Fatalf("overlapping polls counted %d replies", e.Memo().Replies)
	}
	// A historical call resurfacing after its session disappeared isn't new.
	advance(e, 1)
	pollActivity(t, e)
	advance(e, 1)
	pollActivity(t, e, old)
	if e.Memo().Replies != 3 {
		t.Fatal("replayed an old session", e.Memo())
	}
}

func TestHelperAndNonAnswerCalls(t *testing.T) {
	for _, kind := range []string{"helper", "reasoning", "tool"} {
		t.Run(kind, func(t *testing.T) {
			e := setup()
			c := textCall("s", 0)
			if kind == "helper" {
				c.Side = true
			} else {
				c.Output.Kind = contract.OutputKind(kind)
			}
			pollActivity(t, e, c)
			advance(e, 1)
			pollActivity(t, e, finish(c, time.Second))
			if f := advance(e, 3.2); e.Memo().Replies != 0 || f.Speech.Visible {
				t.Fatal(e.Memo(), f.Speech)
			}
		})
	}
}

func TestFailedActionsNeverWaitForUser(t *testing.T) {
	for _, status := range []contract.RequestStatus{"failed", "cancelled", "blocked"} {
		t.Run(string(status), func(t *testing.T) {
			e := setup()
			e.cfg.Locale = prefs.LocaleZhCN
			c := textCall("s", 0)
			c.Output = &contract.OutputActivity{Kind: "tool", Tools: []string{"Read"}}
			pollActivity(t, e, c)
			advance(e, 1)
			c = finish(c, time.Second)
			c.Status = status
			f := pollActivity(t, e, c)
			if len(f.Orbs) != 1 || f.Orbs[0].RingProgress != 0 || len(f.Chips) != 0 {
				t.Fatalf("stale tool after failure: %+v", f)
			}
			e.move(f.Orbs[0].Position)
			f = advance(e, 1)
			if h := f.Orbs[0].Card; h == nil || h.Action != prefs.T(e.cfg.Locale, "status."+string(status)) {
				t.Fatal(h)
			}
			e.readIdle(Idle{Available: true, IdleDuration: 31 * time.Minute})
			e.readIdle(Idle{Available: true})
			if b := advance(e, 0).Speech; b.Kind != SpeechBack || b.Clickable || strings.Contains(b.Text, "在等你") || e.Memo().Replies != 0 {
				t.Fatal(b)
			}
		})
	}
}

func TestOnlyRunningChildrenKeepParentBusy(t *testing.T) {
	e := setup()
	child := textCall("child", 0)
	root := contract.SessionID("root")
	child.ParentSessionID = &root
	f := pollActivity(t, e, child)
	if f.Pose.Clip != "type" || len(f.Orbs) != 1 || f.Orbs[0].ID != "root" || f.Orbs[0].Model != child.Model || f.Orbs[0].RingProgress == 0 {
		t.Fatal(f)
	}
	advance(e, 1)
	parent := finish(textCall("root", 100*time.Millisecond), 200*time.Millisecond)
	pollActivity(t, e, parent, child)
	if f = advance(e, 3.2); f.Speech.Visible || e.Memo().Replies != 0 {
		t.Fatal(f.Speech)
	}
	child = finish(child, 4*time.Second)
	pollActivity(t, e, child, parent)
	if f = advance(e, .1); e.Memo().Replies != 1 || f.Speech.Kind != SpeechReply {
		t.Fatal(e.Memo(), f.Speech)
	}
	pollActivity(t, e, child, parent)
	if e.Memo().Replies != 1 {
		t.Fatal("counted a child reply", e.Memo())
	}
}

func TestVisibleOrbsDoNotLimitAccounting(t *testing.T) {
	e := setup()
	var calls []call
	for i := range 6 {
		c := textCall(fmt.Sprint(i), -time.Second)
		c.ClientType = "claude_code"
		calls = append(calls, finish(c, 500*time.Millisecond))
	}
	pollActivity(t, e, calls...)
	advance(e, 1)
	calls = append(calls, textCall("live", 100*time.Millisecond))
	f := pollActivity(t, e, calls...)
	if len(f.Orbs) != 6 || !slices.ContainsFunc(f.Orbs, func(o Orb) bool { return o.ID == "live" && o.RingProgress > 0 }) || f.Pose.Clip != "type" || f.Pose.KitID != prefs.PetCodex {
		t.Fatal(f.Pose, f.Orbs)
	}
	advance(e, 1)
	calls[6] = finish(calls[6], time.Second)
	calls = append(calls, finish(textCall("short", 1100*time.Millisecond), 100*time.Millisecond))
	pollActivity(t, e, calls...)
	if e.Memo().Replies != 2 {
		t.Fatal(e.Memo())
	}
	e.readIdle(Idle{Available: true, IdleDuration: 31 * time.Minute})
	e.readIdle(Idle{Available: true})
	if s := advance(e, 0).Speech; !strings.Contains(s.Text, "8 conversations") {
		t.Fatal(s)
	}
	pollActivity(t, e, calls[6:]...)
	advance(e, 4)
	if e.Memo().Replies != 2 {
		t.Fatal("replayed when slots freed", e.Memo())
	}
}

func TestDisconnectedActivityExpiresAndRebaselines(t *testing.T) {
	e := setup()
	c := textCall("s", 0)
	old := finish(textCall("old", -time.Second), time.Millisecond)
	old.OutputTokens = 600
	f := pollActivity(t, e, c, old)
	if f.Pose.Clip != "type" || len(f.Chips) != 1 {
		t.Fatal(f)
	}
	e.countPat()
	e.Apply(Input{Reading: &Reading{Activity: []byte("invalid")}})
	if f = advance(e, 2); f.Pose.Clip != "type" {
		t.Fatal("a transient failure cleared state")
	}
	f, _ = e.Step(time.Millisecond, start.Add(2*time.Minute))
	if len(f.Orbs) != 0 || len(f.Chips) != 0 || f.Pose.Clip == "type" || e.Memo().Pats != 1 {
		t.Fatal(f, e.Memo())
	}
	ended := finish(textCall("s", 119*time.Second), time.Millisecond)
	f = pollActivity(t, e, ended)
	if len(f.Orbs) != 1 || f.Speech.Visible || e.Memo().Replies != 0 {
		t.Fatal("history on reconnect", f.Speech, e.Memo())
	}
	advance(e, 1)
	pollActivity(t, e, ended, finish(textCall("next", 120*time.Second), time.Millisecond))
	if e.Memo().Replies != 1 {
		t.Fatal("didn't resume", e.Memo())
	}
}

func TestAwayAcrossMidnightWithHigherTotal(t *testing.T) {
	e := setup()
	e.usage(&Today{Tokens: 1000})
	e.readIdle(Idle{Available: true, IdleDuration: 31 * time.Minute})
	e.Step(0, start.AddDate(0, 0, 1))
	e.usage(&Today{Tokens: 1200})
	e.readIdle(Idle{Available: true})
	if b := advance(e, 0).Speech; b.Kind != SpeechBack || strings.Contains(b.Text, "tokens") {
		t.Fatal(b)
	}
}

func TestPreviousDayReplyDoesNotEnterToday(t *testing.T) {
	e := setup()
	before := time.Date(2026, 11, 16, 23, 59, 59, 0, local)
	e.Step(0, before)
	c := textCall("s", before.Sub(start))
	pollActivity(t, e, c)
	advance(e, 1)
	pollActivity(t, e, finish(c, 500*time.Millisecond))
	if e.Memo().Replies != 0 {
		t.Fatal(e.Memo())
	}
	advance(e, 1)
	pollActivity(t, e, finish(c, 500*time.Millisecond), finish(textCall("s", before.Sub(start)+time.Second), time.Millisecond))
	if e.Memo().Replies != 1 {
		t.Fatal(e.Memo())
	}
}

func TestStaleSnapshotDoesNotReviveWork(t *testing.T) {
	e := setup()
	c := textCall("s", 0)
	pollActivity(t, e, c)
	stale := PrepareActivity([]byte(`{"now":"2026-11-16T06:32:00Z","calls":[{"session_id":"s","started_at":"2026-11-16T06:32:00Z","status":"pending"}]}`))
	e.Apply(Input{At: start.Add(2 * time.Minute), Reading: &Reading{Prepared: stale}})
	if f := advance(e, 0); len(f.Orbs) != 0 || len(f.Chips) != 0 {
		t.Fatal(f.Orbs, f.Chips)
	}
	pollActivity(t, e, c)
	if f := advance(e, 0); len(f.Orbs) != 1 || f.Pose.Clip != "type" {
		t.Fatal(f.Orbs, f.Pose)
	}
}

func TestOverlappingPrimaryCompletions(t *testing.T) {
	e := setup()
	pollActivity(t, e)
	advance(e, 1)
	a := finish(textCall("s", time.Millisecond), 999*time.Millisecond)
	b := finish(textCall("s", 2*time.Millisecond), 998*time.Millisecond)
	pollActivity(t, e, a, b)
	pollActivity(t, e, b, a)
	if got := e.Memo().Replies; got != 2 {
		t.Fatalf("counted %d of two calls finishing at the same time", got)
	}
}

func TestBusyOverflowKeepsLeadAndCountsHiddenReplies(t *testing.T) {
	e := setup()
	var calls []call
	for i := range 7 {
		c := textCall(fmt.Sprint(i), 0)
		if i != 6 {
			c.Output = nil
		}
		calls = append(calls, c)
	}
	f := pollActivity(t, e, calls...)
	if len(f.Orbs) != 6 || f.Pose.Clip != "type" || !slices.ContainsFunc(f.Orbs, func(o Orb) bool { return o.ID == "6" }) {
		t.Fatal(f.Pose, f.Orbs)
	}
	e.readIdle(Idle{Available: true, IdleDuration: 31 * time.Minute})
	advance(e, 1)
	for i := range calls {
		calls[i] = finish(calls[i], time.Second)
	}
	pollActivity(t, e, calls...)
	pollActivity(t, e, calls...)
	if e.Memo().Replies != 7 || e.awayReplies != 7 || e.crew.waiting != 7 {
		t.Fatal(e.Memo(), e.awayReplies, e.crew.waiting)
	}
}

func TestFollowUpReplacesOnlyItsOwnReply(t *testing.T) {
	e := setup()
	pollActivity(t, e)
	advance(e, 1)
	a := finish(textCall("first", 100*time.Millisecond), time.Millisecond)
	b := finish(textCall("second", 200*time.Millisecond), time.Millisecond)
	b.ClientType = "claude_code"
	pollActivity(t, e, a, b)
	advance(e, 1.2)
	if len(e.bubbles) != 2 {
		t.Fatal(e.bubbles)
	}
	next := finish(textCall("first", 2*time.Second), time.Millisecond)
	next.Status = "failed"
	f := pollActivity(t, e, a, b, next)
	if len(e.bubbles) != 1 || f.Speech.Title != "Claude Code is done" || e.crew.waiting != 1 || e.Memo().Replies != 2 {
		t.Fatal(f.Speech, e.crew.waiting, e.Memo())
	}
	retry := textCall("second", 2100*time.Millisecond)
	retry.ClientType = "claude_code"
	if f = pollActivity(t, e, a, b, next, retry); f.Speech.Visible || f.Pose.Clip != "type" || e.crew.waiting != 0 {
		t.Fatal(f.Speech, f.Pose, e.crew.waiting)
	}
}
