package ui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ns "github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
)

const (
	replacementID = "rawgrant_fedcba9876543210"
	reviewID      = "rawgrant_0123456789abcdef"
	reviewRow     = `{"grant_id":"` + reviewID + `","request_id":"req_01","status":"pending","reason":"check","client_name":"A","created_at":"2026-01-01T00:00:00Z","expires_at":"2099-01-01T00:00:00Z"}`
	approvedRow   = `{"grant_id":"` + reviewID + `","request_id":"req_01","status":"approved","reason":"check","client_name":"A","created_at":"2026-01-01T00:00:00Z","expires_at":null,"scope":"all_requests","decision":"until_lock"}`
	onceRow       = `{"grant_id":"` + reviewID + `","request_id":"req_01","status":"approved","reason":"check","client_name":"A","created_at":"2026-01-01T00:00:00Z","expires_at":"2099-01-01T00:00:00Z","scope":"request","decision":"once"}`
	revokedRow    = `{"grant_id":"rawgrant_1111111111111111","request_id":"req_02","status":"revoked","reason":"verify","client_name":"B","created_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-01T00:01:00Z","scope":"all_requests","decision":"until_lock"}`
	activeRow     = `{"grant_id":"rawgrant_1111111111111111","request_id":"req_02","status":"approved","reason":"verify","client_name":"B","created_at":"2026-01-01T00:00:00Z","expires_at":null,"scope":"all_requests","decision":"until_lock"}`
)

type reviewCore struct {
	firstList func(context.Context) control.Response
	onList    func(context.Context) control.Response
	sync.Mutex
	t                                     *testing.T
	pending, active, failed, stopped      atomic.Bool
	replacement                           atomic.Bool
	generation                            atomic.Uint64
	reads, polls, posts, prompts, deletes atomic.Int32
	sealing, refusal                      atomic.Value
	answer                                func(control.Request) control.Response
	release                               func()
}

func (r *reviewCore) Apply(string, json.RawMessage, keystore.PinAction) bool { return false }
func (r *reviewCore) DataDirectory() string                                  { return "/fake" }
func (r *reviewCore) NoteRawKeyReplaced(bool) bool                           { return false }
func (r *reviewCore) PollObservers(context.Context) error                    { r.polls.Add(1); return nil }
func (r *reviewCore) Available() bool                                        { return true }
func (r *reviewCore) Store(string, []byte) error                             { panic("unexpected store") }
func (r *reviewCore) Forget(string)                                          { panic("unexpected forget") }
func (r *reviewCore) Release(string, string) ([]byte, string) {
	r.prompts.Add(1)
	if r.release != nil {
		r.release()
	}
	if v, _ := r.refusal.Load().(string); v != "" {
		return nil, v
	}
	return make([]byte, raw.BiometricKeyBytes), ""
}

func (r *reviewCore) Call(ctx context.Context, q control.Request) (control.Response, error) {
	if _, ok := bridge.CallerFromContext(ctx); ok {
		r.t.Error("renderer caller on native work")
	}
	switch q.Path {
	case control.RawAccessPath:
		if r.reads.Add(1) == 1 && r.firstList != nil {
			return r.firstList(ctx), nil
		}
		if r.onList != nil {
			return r.onList(ctx), nil
		}
		if r.failed.Load() {
			return control.Response{}, errors.New("unavailable")
		}
		var pending, active string
		if r.replacement.Load() {
			pending = strings.Replace(reviewRow, reviewID, replacementID, 1)
		} else if r.pending.Load() {
			pending = reviewRow
		}
		if r.active.Load() {
			active = activeRow
		}
		return control.Response{Status: 200, Body: []byte(`{"items":[` + pending + `],"active":[` + active + `]}`)}, nil
	case control.RawSealingPath:
		return control.Response{Status: 200, Body: []byte(r.sealing.Load().(string))}, nil
	case "/control/v1/requests/req_01":
		return control.Response{Status: 200, Body: []byte(`{"requested_model":"model-a","started_at":"2026-01-01T00:10:00Z"}`)}, nil
	case raw.DecisionPath(reviewID):
		if q.Method != "POST" {
			r.t.Error("wrong method")
		}
		r.posts.Add(1)
		return r.answer(q), nil
	case control.RawAccessPath + "/rawgrant_1111111111111111":
		if q.Method != "DELETE" {
			r.t.Error("wrong method")
		}
		r.deletes.Add(1)
		return r.answer(q), nil
	default:
		r.t.Error("unexpected route")
		return control.Response{}, errors.New("unexpected")
	}
}

type reviewFixture struct {
	m      *nsgotest.App
	a      *App
	run    func(func())
	router *trayRouter
	r      *reviewCore
}

func reviewTest(t *testing.T, pending bool) *reviewFixture {
	t.Helper()
	router := &trayRouter{Router: bridge.NewRouter()}
	m, a, run := windowModelWithRouter(t, ns.Environment{OS: ns.OSMacOS, Idiom: ns.IdiomDesktop, Lifecycle: ns.LifecycleActive}, router)
	r := &reviewCore{t: t}
	r.pending.Store(pending)
	r.sealing.Store(`{"configured":true,"password_set":true,"envelopes":["password","biometric"]}`)
	a.tray.view = func() core.View {
		v := core.View{Phase: core.PhaseReady, Generation: r.generation.Load()}
		if r.pending.Load() {
			v.PendingRawAccess = 1
		}
		if r.stopped.Load() {
			v.Phase = core.PhaseStopped
		}
		return v
	}
	a.tray.rawAccess = raw.Grants{Raw: raw.Raw{Core: r, Pins: r, Biometrics: r}}
	return &reviewFixture{m, a, run, router, r}
}

func (f *reviewFixture) open(focus bool) *nsgotest.Surface {
	f.run(func() { f.a.openApproval(focus) })
	return f.m.Surface("id:raw.root")
}

func ordered(w *nsgotest.Surface) bool {
	return slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowOrderFront })
}

func TestNativeRawApprovalWindow(t *testing.T) {
	f := reviewTest(t, true)
	w := f.open(false)
	cfg := w.Config()
	if cfg.Kind != nsgotest.SurfaceWindow || cfg.Width != 440 || cfg.Height != 620 || cfg.Constraints != (desktop.WindowConstraints{MinWidth: 380, MinHeight: 460}) || cfg.Main || cfg.NoActivate || cfg.TitleBar != desktop.TitleBarDefault || ordered(w) || len(w.QueryMounted("id:desktop-page")) != 0 || len(w.QueryMounted("id:raw.root")) != 1 || f.router.attached.Load() != 0 {
		t.Fatalf("unexpected native window %+v", cfg)
	}
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("text:model-a") && w.Exists("id:raw.switch") })
	if !slices.ContainsFunc(w.Window(), func(req nsgotest.WindowRequest) bool {
		return req.Action == nsgotest.WindowSetLevel && req.Level == desktop.WindowLevelFloating
	}) {
		t.Fatal("pending window did not float")
	}
	if f.open(true) != w || !ordered(w) || len(f.m.Opened) != 1 {
		t.Fatal("explicit focus did not reuse surface")
	}
	w.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool {
		f.a.rawApproval.Lock()
		cleared := f.a.rawApproval.current == nil
		f.a.rawApproval.Unlock()
		return len(f.m.Surfaces()) == 0 && cleared
	})
	if f.m.Quits != 0 || f.r.prompts.Load()+f.r.posts.Load()+f.r.deletes.Load() != 0 || len(f.a.approvalSubscribers()) != 0 {
		t.Fatal("dismissal leaked a subscription or acted")
	}
	if !ordered(f.open(true)) {
		t.Fatal("manual review did not focus")
	}
}

func TestNativeRawApprovalRacingFocus(t *testing.T) {
	f := reviewTest(t, true)
	view := f.a.tray.view
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.a.tray.view = func() core.View { once.Do(func() { close(entered); <-release }); return view() }
	go func() { defer close(done); f.a.openApproval(false) }()
	select {
	case <-entered:
	case <-done:
		t.Fatal("construction skipped")
	}
	f.run(func() { f.a.openApproval(true) })
	close(release)
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	if len(f.m.Opened) != 1 || !ordered(f.m.Surface("id:raw.root")) {
		t.Fatal("lost racing focus")
	}
}

func TestNativeRawApprovalProofAndDrain(t *testing.T) {
	f := reviewTest(t, true)
	r := f.r
	r.refusal.Store(raw.OutcomeBiometricCancelled)
	r.answer = func(q control.Request) control.Response {
		body := string(q.Body.(json.RawMessage))
		switch r.posts.Load() {
		case 1:
			if body != `{"decision":"once","proof":{"biometric":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}}` {
				t.Error("unexpected biometric decision")
			}
			return control.Response{Status: 422, Body: []byte(`{"error":{"code":"raw_proof_required"}}`)}
		case 2:
			return control.Response{Status: 403, Body: []byte(`{"error":{"code":"raw_password_invalid"}}`)}
		case 3:
			return control.Response{Status: 429, Body: []byte(`{"error":{"code":"raw_password_backoff","details":[{"retry_after_seconds":2}]}}`)}
		case 4:
			if body != `{"decision":"until_lock","proof":{"password":" 🔑 "}}` {
				t.Error("unexpected password decision")
			}
			r.pending.Store(false)
			return control.Response{Status: 200, Body: []byte(approvedRow)}
		default:
			t.Error("retried proof")
			return control.Response{Status: 500}
		}
	}
	w := f.open(true)
	wait := func(id string) {
		t.Helper()
		f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw." + id) })
	}
	wait("switch")
	w.Press("id:raw.once")
	wait("proofError")
	if w.Exists("id:raw.password") || r.posts.Load() != 0 || r.polls.Load() != 0 {
		t.Fatal("cancel submitted proof")
	}
	r.refusal.Store(raw.OutcomeBiometricUnavailable)
	w.Press("id:raw.once")
	wait("password")
	if !w.Exists("id:raw.proofError") || r.posts.Load() != 0 || r.polls.Load() != 0 {
		t.Fatal("local refusal submitted")
	}
	r.refusal.Store("")
	w.Press("id:raw.switch")
	w.Press("id:raw.once")
	wait("password")
	if r.posts.Load() != 1 || w.Exists("id:raw.proofError") {
		t.Fatal("proof_required did not fall back")
	}
	w.Type("id:raw.password", "incorrect")
	w.Press("id:raw.once")
	wait("proofError")
	if w.Find("id:raw.proofError").Text != prefs.T(f.a.locale(), "proofDialog.passwordInvalid") {
		t.Fatal("wrong refusal")
	}
	w.Type("id:raw.password", "incorrect")
	w.Press("id:raw.once")
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("text:" + prefs.T(f.a.locale(), "proofDialog.backoff", "seconds", "2")) })
	w.Type("id:raw.password", " 🔑 ")
	if w.Find("id:raw.deny").Props.Disabled || !w.Find("id:raw.once").Props.Disabled {
		t.Fatal("incorrect backoff gates")
	}
	f.m.Advance(2 * time.Second)
	w.Press("id:raw.until_lock")
	f.m.WaitUntil(time.Second, func() bool {
		return w.Exists("id:raw.feedback") && !w.Exists("id:raw.once") && f.a.rawApproval.current.model.Grant.ID == "" && len(f.a.rawApproval.current.pending) == 0
	})
	if r.posts.Load() != 4 || r.prompts.Load() != 3 || r.polls.Load() != 4 {
		t.Fatal("proof retried or poll missed")
	}
	f.m.Advance(rawFeedbackDelay)
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Surfaces()) == 0 })
}

func TestNativeRawApprovalDeny(t *testing.T) {
	f := reviewTest(t, true)
	r := f.r
	release := make(chan struct{})
	r.answer = func(q control.Request) control.Response {
		if string(q.Body.(json.RawMessage)) != `{"decision":"deny"}` {
			t.Error("denial carried proof")
		}
		if r.posts.Load() == 1 {
			<-release
			return control.Response{Status: 503}
		}
		return control.Response{Status: 409, Body: []byte(`{"error":{"code":"raw_access_not_pending"}}`)}
	}
	w := f.open(true)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.deny") })
	w.Press("id:raw.deny")
	f.m.WaitUntil(time.Second, func() bool {
		return w.Exists("id:raw.deny") && w.Find("id:raw.deny").Props.Disabled && r.posts.Load() == 1
	})
	f.m.Advance(time.Second)
	if len(f.m.Surfaces()) != 1 {
		t.Fatal("closed review before denial was confirmed")
	}
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.deny") && w.Exists("id:raw.feedback") })
	r.failed.Store(true)
	w.Press("id:raw.deny")
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.loadError") && r.polls.Load() == 2 })
	f.m.Advance(3 * time.Second)
	if len(f.m.Surfaces()) != 1 || r.prompts.Load() != 0 {
		t.Fatal("load failure closed review or prompted")
	}
	r.stopped.Store(true)
	r.pending.Store(false)
	r.failed.Store(false)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return !w.Exists("id:raw.loadError") })
	f.m.Advance(time.Second)
	if len(f.m.Surfaces()) != 1 {
		t.Fatal("Core shutdown closed review")
	}
}

func TestNativeRawApprovalRevoke(t *testing.T) {
	f := reviewTest(t, false)
	r := f.r
	r.active.Store(true)
	release := make(chan struct{})
	r.answer = func(control.Request) control.Response {
		if r.deletes.Load() == 1 {
			return control.Response{Status: 503}
		}
		<-release
		r.active.Store(false)
		return control.Response{Status: 200, Body: []byte(revokedRow)}
	}
	w := f.open(true)
	const button = "id:raw.revoke.0"
	f.m.WaitUntil(time.Second, func() bool { return w.Exists(button) })
	w.Press(button)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.feedback") && !w.Find(button).Props.Disabled })
	w.Press(button)
	if !w.Find(button).Props.Disabled {
		t.Fatal("revocation not latched")
	}
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return !w.Exists(button) && w.Exists("id:raw.feedback") })
	f.m.Advance(3 * time.Second)
	if r.deletes.Load() != 2 || r.polls.Load() != 1 || len(f.m.Surfaces()) != 1 {
		t.Fatal("manual active-only review closed or wrong revoke count")
	}
}

func TestNativeRawApprovalReplacementDuringPrompt(t *testing.T) {
	f := reviewTest(t, true)
	release := make(chan struct{})
	f.r.release = func() { <-release }
	f.r.answer = func(control.Request) control.Response {
		t.Error("replaced approval reached Core")
		return control.Response{Status: 500}
	}
	w := f.open(true)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
	w.Press("id:raw.once")
	f.m.WaitUntil(time.Second, func() bool { return f.r.prompts.Load() == 1 })
	f.r.pending.Store(false)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return !w.Exists("id:raw.once") })
	f.m.Advance(2 * time.Second)
	if len(f.m.Surfaces()) != 1 {
		t.Fatal("window closed with proof pending")
	}
	f.r.pending.Store(true)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return f.a.rawApproval.current.submitted == 0 })
	if f.r.posts.Load()+f.r.polls.Load() != 0 || !w.Exists("id:raw.once") || w.Find("id:raw.once").Props.Disabled {
		t.Fatal("old proof crossed replacement")
	}
}

func TestNativeRawApprovalSubmittedBeforeEscape(t *testing.T) {
	f := reviewTest(t, true)
	r := f.r
	release := make(chan struct{})
	r.answer = func(control.Request) control.Response {
		<-release
		return control.Response{Status: 200, Body: []byte(onceRow)}
	}
	r.sealing.Store(`{}`)
	w := f.open(true)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.password") })
	r.sealing.Store(`{"configured":true,"password_set":false}`)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.unreachable") })
	if !w.Find("id:raw.once").Props.Disabled || w.Find("id:raw.deny").Props.Disabled {
		t.Fatal("unset password did not block approvals")
	}
	r.sealing.Store(`{"configured":true,"password_set":true,"unlocked":true}`)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.password") })
	if !w.Find("id:raw.once").Props.Disabled {
		t.Fatal("unlock bypassed fresh proof")
	}
	w.Type("id:raw.password", "proof")
	w.Press("id:raw.once")
	f.m.WaitUntil(time.Second, func() bool { return r.posts.Load() == 1 })
	w.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Surfaces()) == 0 })
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return r.polls.Load() == 1 })
	if r.posts.Load() != 1 || r.prompts.Load() != 0 {
		t.Fatal("submitted proof retried")
	}
}

func TestRawApprovalErrorMapping(t *testing.T) {
	if rawSealingErrorKey(errors.New("untrusted body")) != "proofDialog.failed" {
		t.Fatal("unsafe fallback")
	}
	for code, key := range map[string]string{
		"raw_access_unavailable": "notConfigured", "raw_password_not_set": "notConfigured",
		"raw_sealing_unavailable": "unavailable", "raw_password_already_set": "alreadySet",
		"raw_proof_required": "proofRequired", "raw_sealing_changed": "changed",
		"validation_failed": "policy", "raw_vault_unavailable": "vault",
	} {
		if got := rawSealingErrorKey(errors.New(`POST failed: {"error":{"code":"` + code + `"}}`)); got != "rawSealing.errors."+key || !prefs.HasKey(prefs.LocaleEn, got) {
			t.Errorf("%s: %s", code, got)
		}
	}
}

func TestNativeRawApprovalCoalescesAndDiscardsStaleList(t *testing.T) {
	f := reviewTest(t, false)
	r := f.r
	release := make(chan struct{})
	r.firstList = func(ctx context.Context) control.Response {
		select {
		case <-ctx.Done():
			return control.Response{Status: 500}
		case <-release:
		}
		return control.Response{Status: 200, Body: []byte(`{"items":[` + reviewRow + `],"active":[]}`)}
	}
	w := f.open(true)
	f.m.WaitUntil(time.Second, func() bool { return r.reads.Load() == 1 })
	for range 3 {
		f.a.NotifyRawSealingChanged()
	}
	f.m.Settle()
	if r.reads.Load() != 1 {
		t.Fatal("overlapping list calls")
	}
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("text:" + prefs.T(f.a.locale(), "rawAccess.emptyTitle")) })
	f.m.Advance(time.Second)
	if r.reads.Load() != 2 || w.Exists("id:raw.once") || len(f.m.Surfaces()) != 1 {
		t.Fatal("accepted stale list")
	}
	r.pending.Store(true)
	f.m.Advance(time.Second)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.once") })
	r.failed.Store(true)
	f.m.Advance(2 * time.Second)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.loadError") })
	if !w.Exists("id:raw.once") {
		t.Fatal("failed read dropped last list")
	}
	r.failed.Store(false)
	r.pending.Store(false)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return !w.Exists("id:raw.once") && w.Exists("id:raw.feedback") })
	r.pending.Store(true)
	f.open(false)
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.once") })
	f.m.Advance(rawFeedbackDelay)
	if len(f.m.Surfaces()) != 1 {
		t.Fatal("stale drain closed newer request")
	}
}

func TestNativeRawApprovalRejectsMismatchedDecisions(t *testing.T) {
	for _, tc := range []struct{ decision, response string }{
		{"once", approvedRow},
		{"until_lock", activeRow},
		{"deny", onceRow},
		{"deny", strings.Replace(reviewRow, `"pending"`, `"denied"`, 1)},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			f := reviewTest(t, true)
			f.r.answer = func(control.Request) control.Response {
				return control.Response{Status: 200, Body: []byte(tc.response)}
			}
			w := f.open(true)
			s := f.a.rawApproval.current
			f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
			w.Press("id:raw." + tc.decision)
			f.m.WaitUntil(time.Second, func() bool { return s.model.Completion == 1 && !s.reading })
			if s.settled[reviewID] || !w.Exists("id:raw.deny") || w.Find("id:raw.deny").Props.Disabled {
				t.Fatal("invalid success suppressed pending grant")
			}
			if tc.decision == "deny" {
				if s.model.FeedbackKey != "rawAccess.denyFailed" {
					t.Fatal("false denial feedback")
				}
				w.Press("id:raw.deny")
				f.m.WaitUntil(time.Second, func() bool { return s.model.Completion == 2 && !s.reading })
				if f.r.posts.Load() != 2 || s.model.Grant.ID != reviewID || s.model.FeedbackKey != "rawAccess.denyFailed" {
					t.Fatal("could not retry failed denial")
				}
			} else if s.model.FeedbackKey != "" || !w.Exists("id:raw.proofError") {
				t.Fatal("false approval feedback")
			}
		})
	}
}

func (f *reviewFixture) beginDrain(t *testing.T) {
	t.Helper()
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return s.model.Grant.ID == reviewID })
	f.r.pending.Store(false)
	f.a.NotifyRawSealingChanged()
	f.m.WaitUntil(time.Second, func() bool { return !s.reading && s.model.FeedbackKey == "rawAccess.notPending" })
}

// Hold the final worker callback so the next event races an already fired
// timer deterministically, without depending on scheduler timing.
func (f *reviewFixture) queuedDrain(t *testing.T) func() {
	t.Helper()
	f.beginDrain(t)
	s := f.a.rawApproval.current
	enqueue := s.enqueue
	var queued func()
	s.enqueue = func(fn func()) { queued = fn }
	f.m.Advance(rawFeedbackDelay)
	f.m.WaitUntil(time.Second, func() bool { return queued != nil })
	s.enqueue = enqueue
	return queued
}

func TestNativeRawApprovalDrainReplacement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count uint32
	}{
		{"unchanged observer count", 1},
		{"only live list sees replacement", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := reviewTest(t, true)
			f.a.tray.view = func() core.View {
				return core.View{Phase: core.PhaseReady, Generation: 1, PendingRawAccess: tc.count}
			}
			w := f.open(false)
			s := f.a.rawApproval.current
			f.beginDrain(t)
			before := f.r.reads.Load()
			f.r.replacement.Store(true)
			f.m.Advance(rawFeedbackDelay)
			f.m.WaitUntil(time.Second, func() bool { return s.model.Grant.ID == replacementID && w.Exists("id:raw.deny") })
			if len(f.m.Surfaces()) != 1 || !s.hadPending || s.closing || f.r.reads.Load() != before+1 || w.Find("id:raw.deny").Props.Disabled {
				t.Fatal("drain did not show the replacement in the same window")
			}
		})
	}
}

func TestNativeRawApprovalDrainRechecksObserverBeforeClose(t *testing.T) {
	f := reviewTest(t, true)
	w := f.open(false)
	s := f.a.rawApproval.current
	closeOld := f.queuedDrain(t)
	f.r.replacement.Store(true)
	f.r.pending.Store(true)
	f.run(closeOld)
	f.m.WaitUntil(time.Second, func() bool { return s.model.Grant.ID == replacementID && w.Exists("id:raw.deny") })
	if len(f.m.Surfaces()) != 1 || s.closing {
		t.Fatal("queued close ignored the latest pending count")
	}
}

func TestNativeRawApprovalDrainRequiresLiveEmptyList(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "confirmed empty"
		if fail {
			name = "failed confirmation"
		}
		t.Run(name, func(t *testing.T) {
			f := reviewTest(t, true)
			w := f.open(true)
			s := f.a.rawApproval.current
			f.beginDrain(t)
			before := f.r.reads.Load()
			f.r.failed.Store(fail)
			f.m.Advance(rawFeedbackDelay - time.Millisecond)
			if f.r.reads.Load() != before || s.closing || len(f.m.Surfaces()) != 1 {
				t.Fatal("did not wait for feedback delay")
			}
			f.m.Advance(time.Millisecond)
			if fail {
				f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.loadError") })
				if len(f.m.Surfaces()) != 1 || s.hadPending || s.closing {
					t.Fatal("failed confirmation allowed auto-close")
				}
			} else {
				f.m.WaitUntil(time.Second, func() bool { return len(f.m.Surfaces()) == 0 })
			}
			if f.r.reads.Load() != before+1 {
				t.Fatal("expected one final live list check")
			}
		})
	}
}

func TestNativeRawApprovalCoalescedRestart(t *testing.T) {
	for _, when := range []string{"before poll", "during delay", "before close"} {
		t.Run(when, func(t *testing.T) {
			f := reviewTest(t, true)
			f.r.generation.Store(1)
			w := f.open(true)
			s := f.a.rawApproval.current
			f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
			var closeOld func()
			switch when {
			case "during delay":
				f.beginDrain(t)
			case "before close":
				closeOld = f.queuedDrain(t)
			}
			// The watcher has not run yet. Only the ready view changed.
			oldGen := s.coreGeneration
			f.r.pending.Store(false)
			f.r.generation.Store(2)
			switch when {
			case "before poll":
				f.m.Advance(2 * time.Second)
			case "during delay":
				f.m.Advance(rawFeedbackDelay)
			case "before close":
				f.run(closeOld)
			}
			// The drain worker can observe the restart before the window has
			// reset its model. Wait for the window to reload the new generation.
			f.m.WaitUntil(time.Second, func() bool {
				return s.coreGeneration != oldGen && s.model.Loaded && !s.reading && s.model.Grant.ID == ""
			})
			f.m.Advance(rawFeedbackDelay)
			f.a.rawApproval.Lock()
			viewGen, hadPending, closing := s.coreViewGen, s.hadPending, s.closing
			f.a.rawApproval.Unlock()
			if viewGen != 2 || len(f.m.Surfaces()) != 1 || hadPending || closing || w.Exists("id:raw.feedback") || w.Exists("id:raw.once") {
				t.Fatal("restarted Core inherited drain eligibility")
			}
		})
	}
}

func TestNativeRawApprovalWaylandRefreshesOpenWindow(t *testing.T) {
	f := reviewTest(t, true)
	w := f.open(false)
	closeOld := f.queuedDrain(t)
	f.run(func() { f.a.setApprovalFloating(false) })
	before := len(w.Window())
	f.r.pending.Store(true)
	f.run(func() { f.a.presentRawApproval(t.Context(), false) })
	f.run(closeOld)
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 1 && w.Exists("id:raw.once")
	})
	if len(f.m.Opened) != 1 || ordered(w) || !slices.ContainsFunc(w.Window()[before:], func(r nsgotest.WindowRequest) bool {
		return r.Action == nsgotest.WindowSetLevel && r.Level == desktop.WindowLevelFloating
	}) {
		t.Fatal("Wayland review did not refresh and float in place")
	}
}

func (f *reviewFixture) restartCore() {
	// A complete restart between list reads. The next view is already ready.
	c := f.a.tray
	c.mu.Lock()
	c.clearCoreLocked()
	c.mu.Unlock()
}

func TestNativeRawApprovalCoreResetCancelsDrain(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "between polls"
		if queued {
			name = "after timer fired"
		}
		t.Run(name, func(t *testing.T) {
			f := reviewTest(t, true)
			w := f.open(true)
			s := f.a.rawApproval.current
			f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
			var closeOld func()
			if queued {
				closeOld = f.queuedDrain(t)
			}
			f.r.pending.Store(false)
			f.restartCore()
			if closeOld != nil {
				f.run(closeOld)
			}
			f.m.WaitUntil(time.Second, func() bool { return s.coreGeneration == 1 && s.model.Loaded && !s.reading })
			f.m.Advance(rawFeedbackDelay)
			if len(f.m.Surfaces()) != 1 || s.hadPending || w.Exists("id:raw.feedback") || w.Exists("id:raw.once") {
				t.Fatal("empty restarted Core inherited drain eligibility")
			}
		})
	}
}

func TestNativeRawApprovalCoreResetDropsSuppression(t *testing.T) {
	f := reviewTest(t, true)
	f.r.active.Store(true)
	f.r.answer = func(q control.Request) control.Response {
		if q.Method == "DELETE" {
			return control.Response{Status: 200, Body: []byte(revokedRow)}
		}
		return control.Response{Status: 200, Body: []byte(onceRow)}
	}
	w := f.open(true)
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
	w.Press("id:raw.once")
	f.m.WaitUntil(time.Second, func() bool { return len(s.settled) == 1 && !s.reading })
	w.Press("id:raw.revoke.0")
	f.m.WaitUntil(time.Second, func() bool { return len(s.revoked) == 1 && !s.reading })
	oldGen, oldItem := s.coreGeneration, s.model.ItemGen
	f.restartCore()
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.once") && w.Exists("id:raw.revoke.0") })
	// An old worker can finish after the restarted Core has reused the ID.
	w.Post(func() {
		s.finish(oldGen, oldItem, reviewID, "A", "once", raw.ProofOutcome{Outcome: raw.OutcomeDecided}, nil)
	})
	f.m.Settle()
	if s.submitted != 0 || len(s.settled)+len(s.revoked) != 0 || w.Exists("id:raw.feedback") {
		t.Fatal("previous Core suppressed new grants")
	}
}

func TestNativeRawApprovalRevokeBlocksDrain(t *testing.T) {
	f := reviewTest(t, true)
	f.r.active.Store(true)
	release := make(chan struct{})
	f.r.answer = func(control.Request) control.Response {
		if f.r.deletes.Load() == 1 {
			<-release
			// HTTP success for a different grant must leave retry enabled.
			return control.Response{Status: 200, Body: []byte(testRevokedGrant)}
		}
		f.r.active.Store(false)
		return control.Response{Status: 200, Body: []byte(revokedRow)}
	}
	w := f.open(true)
	s := f.a.rawApproval.current
	closeOld := f.queuedDrain(t)
	const button = "id:raw.revoke.0"
	w.Press(button)
	f.m.WaitUntil(time.Second, func() bool { return f.r.deletes.Load() == 1 })
	f.run(closeOld)
	f.a.NotifyRawSealingChanged()
	f.m.Settle()
	f.m.WaitUntil(time.Second, func() bool { return !s.reading })
	f.m.Advance(rawFeedbackDelay)
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return !s.reading && len(s.revoking) == 0 })
	if len(s.revoked) != 0 || f.r.polls.Load() != 0 || !w.Exists(button) || w.Find(button).Props.Disabled || !w.Exists("id:raw.feedback") {
		t.Fatal("malformed revoke suppressed the grant or reported success")
	}
	f.m.Advance(2 * time.Second)
	f.m.WaitUntil(time.Second, func() bool { return !s.reading })
	f.m.Advance(rawFeedbackDelay)
	if len(f.m.Surfaces()) != 1 || len(s.failedRevokes) != 1 {
		t.Fatal("drain ignored outstanding revoke failure")
	}
	w.Press(button)
	f.m.WaitUntil(time.Second, func() bool { return s.model.FeedbackKey == "rawAccess.active.revoked" && !s.reading })
	f.m.Advance(rawFeedbackDelay)
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Surfaces()) == 0 })
}

func TestNativeRawApprovalEscapeDefersRacingReopen(t *testing.T) {
	f := reviewTest(t, true)
	w := f.open(false)
	old := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.switch") })
	var queued func()
	old.enqueue = func(fn func()) { queued = fn }
	w.Key("Escape")
	if queued == nil || !old.closing || old.ctx.Err() == nil {
		t.Fatal("Escape left a cancelled window available for reuse")
	}
	f.run(func() { f.a.openApproval(true) })
	if ordered(w) {
		t.Fatal("explicit open focused a closing surface")
	}
	f.run(queued)
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Opened) == 2 && len(f.m.Surfaces()) == 1 && ordered(f.m.Surface("id:raw.root"))
	})
	replacement := f.m.Surface("id:raw.root")
	f.m.WaitUntil(time.Second, func() bool { return replacement.Exists("id:raw.switch") })
	f.run(queued)
	if len(f.m.Surfaces()) != 1 || replacement == w || !replacement.Exists("id:raw.once") {
		t.Fatal("stale Escape closed the replacement")
	}
}

func TestNativeRawApprovalStaleWatcherCannotRearmHadPending(t *testing.T) {
	f := reviewTest(t, false)
	f.r.generation.Store(1)
	f.r.active.Store(true)
	w := f.open(true)
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.revoke.0") && !s.reading })
	// Core restarts to generation 2 with zero pending and one active grant.
	f.r.generation.Store(2)
	f.a.rawApprovalCoreReset(2)
	f.m.WaitUntil(time.Second, func() bool { return s.coreViewGen == 2 && !s.reading && !s.hadPending })
	// Delayed watcher arrival from generation 1 must NOT rearm hadPending or trigger auto-close.
	f.run(func() { f.a.presentRawApprovalFor(t.Context(), false, 1) })
	f.m.Advance(2 * time.Second)
	f.m.WaitUntil(time.Second, func() bool { return !s.reading })
	f.m.Advance(rawFeedbackDelay)
	f.m.Settle()
	if len(f.m.Surfaces()) != 1 || s.hadPending || s.closing || !w.Exists("id:raw.revoke.0") {
		t.Fatal("stale previous-generation watcher notification rearmed drain close")
	}
}

func TestNativeRawApprovalRestartDuringBiometricBlocksStalePOST(t *testing.T) {
	f := reviewTest(t, true)
	f.r.generation.Store(1)
	started, release := make(chan struct{}, 1), make(chan struct{})
	f.r.release = func() {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}
	w := f.open(true)
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.once") && w.Exists("id:raw.switch") })
	w.Press("id:raw.once")
	f.m.WaitUntil(time.Second, func() bool { return len(started) == 1 })
	// Core coalesced-restarts while Touch ID prompt is blocked.
	f.r.generation.Store(2)
	close(release)
	f.m.WaitUntil(time.Second, func() bool { return s.coreViewGen == 2 })
	f.m.Settle()
	if f.r.posts.Load() != 0 {
		t.Fatalf("stale decision sent %d POST(s) after Core restart during biometric prompt", f.r.posts.Load())
	}
}

func TestNativeRawApprovalDrainCloseRechecksLiveListDirectly(t *testing.T) {
	f := reviewTest(t, true)
	f.a.tray.view = func() core.View {
		return core.View{Phase: core.PhaseReady, Generation: 1, PendingRawAccess: 0}
	}
	w := f.open(false)
	s := f.a.rawApproval.current
	closeOld := f.queuedDrain(t)
	// Replacement arrives BEFORE the worker executes closeDrained, even though
	// the observer still reports PendingRawAccess == 0.
	f.r.replacement.Store(true)
	f.run(closeOld)
	f.m.WaitUntil(time.Second, func() bool { return s.model.Grant.ID == replacementID && w.Exists("id:raw.deny") })
	if len(f.m.Surfaces()) != 1 || s.closing || !s.hadPending {
		t.Fatal("drain close lost replacement request when observer reported zero")
	}
}

func TestNativeRawApprovalRestartDuringCreateDoesNotInheritHadPending(t *testing.T) {
	f := reviewTest(t, false)
	f.r.generation.Store(1)
	f.r.active.Store(true)
	var calls atomic.Int32
	baseView := f.a.tray.view
	f.a.tray.view = func() core.View {
		if calls.Add(1) == 2 {
			// Core restarted between the initial check and new-session view capture.
			f.r.generation.Store(2)
		}
		return baseView()
	}
	f.run(func() { f.a.presentRawApprovalFor(t.Context(), true, 1) })
	w := f.m.Surface("id:raw.root")
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.revoke.0") && !s.reading })
	f.m.Advance(rawFeedbackDelay)
	f.m.Settle()
	if len(f.m.Surfaces()) != 1 || s.hadPending || s.closing || !w.Exists("id:raw.revoke.0") {
		t.Fatal("restart during window creation carried stale hadPending into new Core generation")
	}
}

func TestNativeRawApprovalConcurrentPeriodicPollSerializesWithDrain(t *testing.T) {
	f := reviewTest(t, true)
	f.a.tray.view = func() core.View {
		return core.View{Phase: core.PhaseReady, Generation: 1, PendingRawAccess: 0}
	}
	w := f.open(false)
	s := f.a.rawApproval.current
	closeOld := f.queuedDrain(t)
	// Start a periodic poll that blocks in flight while replacement arrives.
	pollEntered, releasePoll := make(chan struct{}, 1), make(chan struct{})
	f.r.onList = func(ctx context.Context) control.Response {
		select {
		case pollEntered <- struct{}{}:
			<-releasePoll
			return control.Response{Status: 200, Body: []byte(`{"items":[` + strings.Replace(reviewRow, reviewID, replacementID, 1) + `],"active":[]}`)}
		default:
			return control.Response{Status: 200, Body: []byte(`{"items":[],"active":[]}`)}
		}
	}
	f.m.Advance(2 * time.Second)
	f.m.WaitUntil(time.Second, func() bool { return len(pollEntered) == 1 })
	// Queue closeDrained while the periodic poll holds listMu.
	f.run(closeOld)
	close(releasePoll)
	f.m.WaitUntil(time.Second, func() bool { return s.model.Grant.ID == replacementID && w.Exists("id:raw.deny") })
	if len(f.m.Surfaces()) != 1 || s.closing || !s.hadPending {
		t.Fatal("concurrent drain closed window after periodic poll discovered replacement")
	}
}

func TestNativeRawApprovalManualCreateClearsConcurrentWatcherAcrossRestart(t *testing.T) {
	f := reviewTest(t, false)
	f.r.generation.Store(1)
	f.r.active.Store(true)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	baseView := f.a.tray.view
	f.a.tray.view = func() core.View {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return baseView()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.a.openApproval(true)
	}()
	<-entered
	// Concurrent watcher arms hadPending for generation 1 before Core restarts to generation 2.
	f.a.showRawApproval(false, true, false, 1)
	f.r.generation.Store(2)
	close(release)
	f.m.WaitUntil(time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	w := f.m.Surface("id:raw.root")
	s := f.a.rawApproval.current
	f.m.WaitUntil(time.Second, func() bool { return w.Exists("id:raw.revoke.0") && !s.reading })
	f.m.Advance(rawFeedbackDelay)
	f.m.Settle()
	if len(f.m.Surfaces()) != 1 || s.hadPending || s.closing || !w.Exists("id:raw.revoke.0") {
		t.Fatal("restart during manual creation carried watcher's hadPending into generation 2")
	}
}
