package raw

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

// fakeCore answers the raw routes from an httptest listener through the
// real control client and records what the commands told it.
type fakeCore struct {
	server *httptest.Server
	client *control.Client
	pins   *fakePins

	mu        sync.Mutex
	requests  []string
	bodies    []string
	heldPins  []bool
	status    int
	body      string
	directory string
	replaced  []bool
	polls     int
	// moved is what NoteRawKeyReplaced reports.
	moved bool
}

func newFakeCore(t *testing.T, pins *fakePins) *fakeCore {
	f := &fakeCore{client: control.NewClient(), pins: pins, status: http.StatusOK, directory: "/data/astrlink"}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		f.bodies = append(f.bodies, string(body))
		f.heldPins = append(f.heldPins, pins.held())
		status, answer := f.status, f.body
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	return f.client.Do(ctx, f.server.URL, "operator-token", req)
}

func (f *fakeCore) DataDirectory() string { return f.directory }

func (f *fakeCore) NoteRawKeyReplaced(replaced bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replaced = append(f.replaced, replaced)
	return f.moved
}

func (f *fakeCore) PollObservers(context.Context) error {
	f.mu.Lock()
	f.polls++
	f.mu.Unlock()
	return nil
}

func (f *fakeCore) answer(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.requests, f.bodies, f.heldPins, f.replaced, f.polls = nil, nil, nil, nil, 0
	f.mu.Unlock()
}

type pinCall struct {
	account string
	action  keystore.PinAction
}

type fakePins struct {
	mu       sync.Mutex
	locked   bool
	calls    []pinCall
	replaced bool
}

func (p *fakePins) Lock() {
	p.mu.Lock()
	p.locked = true
	p.mu.Unlock()
}

func (p *fakePins) Unlock() {
	p.mu.Lock()
	p.locked = false
	p.mu.Unlock()
}

func (p *fakePins) held() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.locked
}

func (p *fakePins) Apply(account string, _ json.RawMessage, action keystore.PinAction) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, pinCall{account, action})
	return p.replaced
}

type rawBridge struct {
	core    *fakeCore
	pins    *fakePins
	raw     Raw
	changes int
}

func newRawBridge(t *testing.T) *rawBridge {
	b := &rawBridge{pins: &fakePins{}}
	b.core = newFakeCore(t, b.pins)
	b.raw = Raw{Core: b.core, Pins: b.pins, Changed: func() { b.changes++ }}
	return b
}

const (
	grantBase    = `{"grant_id":"` + grant + `","request_id":"req_01","client_name":"agent","reason":"inspect","created_at":"2026-01-01T00:00:00Z",`
	endTime      = `"2026-01-01T00:10:00Z"`
	onceGrant    = grantBase + `"status":"approved","decision":"once","scope":"request","expires_at":` + endTime + `}`
	deniedGrant  = grantBase + `"status":"denied","decision":"deny","expires_at":` + endTime + `}`
	revokedGrant = grantBase + `"status":"revoked","decision":"until_lock","scope":"all_requests","expires_at":` + endTime + `}`
)

const sealedStatus = `{"raw_available":true,"configured":true,"unlocked":false}`

func passwordArg(value string) ProofArg { return ProofArg{Kind: "password", Password: &value} }

var biometricArg = ProofArg{Kind: "biometric"}

func sameJSON(t *testing.T, got []byte, literal string) bool {
	t.Helper()
	return reflect.DeepEqual(decoded(t, got), want(t, literal))
}

func testApprover(r Raw) *Approver {
	return NewApprover(r, func(gen uint64, id string) bool { return gen == 1 && id == grant })
}

func TestDecideRawAccessRequiresApprovalWindowBeforeProofOrCore(t *testing.T) {
	b, touch := newTouchIDBridge(t)
	for _, name := range []string{"ListRawAccess", "DecideRawAccess", "RevokeRawGrant"} {
		if _, ok := reflect.TypeOf(&b.raw).MethodByName(name); ok {
			t.Errorf("Raw exposes %s", name)
		}
	}
	check := func(ctx context.Context, a *Approver, gen uint64, id string) {
		for _, decision := range []string{"deny", "until_lock"} {
			arg := &biometricArg
			if decision == "deny" {
				arg = nil
			}
			if _, err := a.Decide(ctx, gen, id, decision, arg); err != bridge.ErrUnauthorized {
				t.Errorf("%s: %v", decision, err)
			}
		}
	}
	a := testApprover(b.raw)
	for _, label := range []string{"main", "inspector", "toy", "plugin-approval", "", ApprovalLabel} {
		ctx := bridge.ContextWithCaller(t.Context(), bridge.Caller{Label: label})
		check(ctx, a, 1, grant)
		g := Grants{b.raw}
		if _, err := g.ListRawAccess(ctx); err != bridge.ErrUnauthorized {
			t.Error(err)
		}
		if _, err := g.RevokeRawGrant(ctx, grant); err != bridge.ErrUnauthorized {
			t.Error(err)
		}
	}
	check(t.Context(), nil, 1, grant)
	check(t.Context(), NewApprover(b.raw, nil), 1, grant)
	check(t.Context(), a, 2, grant)
	check(t.Context(), a, 1, "rawgrant_ffffffffffffffff")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check(ctx, a, 1, grant)
	a = NewApprover(b.raw, func(uint64, string) bool { return true })
	for _, tc := range []struct {
		id, decision string
		arg          *ProofArg
	}{
		{"bad", "once", &biometricArg}, {grant, "never", &biometricArg}, {grant, "deny", &biometricArg}, {grant, "once", nil},
		{grant, "once", &ProofArg{Kind: "unknown"}}, {grant, "once", &ProofArg{Kind: "password"}},
		{grant, "once", &ProofArg{Kind: "biometric", Password: new("bad")}},
		{grant, "once", &ProofArg{Kind: "password", Password: new("")}},
		{grant, "once", &ProofArg{Kind: "password", Password: new(strings.Repeat("🦊", 129))}},
	} {
		if _, err := a.Decide(t.Context(), 1, tc.id, tc.decision, tc.arg); err == nil {
			t.Error("accepted invalid argument")
		}
	}
	if len(touch.reasons) != 0 || len(b.core.requests) != 0 || b.core.polls != 0 {
		t.Fatal("unauthorized decision reached Touch ID or Core")
	}
}

type gatedRelease struct {
	Biometrics
	started, release chan struct{}
	key              []byte
	refusal          string
}

func (g gatedRelease) Release(string, string) ([]byte, string) {
	close(g.started)
	<-g.release
	return g.key, g.refusal
}

func TestApproverAfterPrompt(t *testing.T) {
	for _, mode := range []string{"cancel", "stale", "refused", "success"} {
		t.Run(mode, func(t *testing.T) {
			b := newRawBridge(t)
			b.core.answer(200, onceGrant)
			g := gatedRelease{started: make(chan struct{}), release: make(chan struct{}), key: bytes.Repeat([]byte{1}, BiometricKeyBytes)}
			if mode == "refused" {
				g.refusal = OutcomeBiometricCancelled
			}
			b.raw.Biometrics = g
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			live := true
			a := NewApprover(b.raw, func(uint64, string) bool { return live })
			done := make(chan error, 1)
			go func() {
				out, err := a.Decide(ctx, 1, grant, "once", &biometricArg)
				if mode == "refused" && out.Outcome != OutcomeBiometricCancelled || mode == "success" && out.Outcome != OutcomeDecided {
					t.Error("wrong outcome")
				}
				done <- err
			}()
			select {
			case <-g.started:
			case <-done:
				t.Fatal("skipped proof")
			}
			if mode == "cancel" {
				cancel()
			}
			if mode == "stale" {
				live = false
			}
			close(g.release)
			err := <-done
			var want error
			if mode == "cancel" || mode == "stale" {
				want = bridge.ErrUnauthorized
			}
			calls := 0
			if mode == "success" {
				calls = 1
			}
			if err != want || len(b.core.requests) != calls || b.core.polls != calls || !bytes.Equal(g.key, make([]byte, BiometricKeyBytes)) {
				t.Fatalf("error=%v requests=%d polls=%d", err, len(b.core.requests), b.core.polls)
			}
		})
	}
}

func TestDecideRawAccessSendsOneProofAndReadsTheQueueAgain(t *testing.T) {
	b := newRawBridge(t)
	ctx := t.Context()
	a := testApprover(b.raw)
	decided := onceGrant
	b.core.answer(http.StatusOK, decided)
	arg := passwordArg("hunter2")
	outcome, err := a.Decide(ctx, 1, grant, "once", &arg)
	if err != nil || outcome.Outcome != OutcomeDecided || string(outcome.Grant) != decided {
		t.Fatalf("decide = %+v, %v", outcome, err)
	}
	path := DecisionPath(grant)
	if !reflect.DeepEqual(b.core.requests, []string{"POST " + path}) ||
		!sameJSON(t, []byte(b.core.bodies[0]), `{"decision":"once","proof":{"password":"hunter2"}}`) {
		t.Errorf("request = %v %v", b.core.requests, b.core.bodies)
	}
	if control.Timeout(http.MethodPost, path) != control.ProofTimeout || !control.IsProofRequest(http.MethodPost, path) {
		t.Error("a decision is not a single-attempt proof request")
	}
	if b.core.polls != 1 {
		t.Errorf("polls = %d", b.core.polls)
	}

	b.core.answer(http.StatusOK, deniedGrant)
	if _, err := a.Decide(ctx, 1, grant, "deny", nil); err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, []byte(b.core.bodies[0]), `{"decision":"deny"}`) {
		t.Errorf("a denial carried %s", b.core.bodies[0])
	}

	b.core.answer(http.StatusForbidden, `{"error":{"code":"raw_password_invalid"}}`)
	if outcome, err := a.Decide(ctx, 1, grant, "once", &arg); err != nil || outcome.Outcome != OutcomePasswordInvalid {
		t.Errorf("wrong password = %+v, %v", outcome, err)
	}

	refusal := `{"error":{"code":"raw_access_unavailable"}}`
	b.core.answer(http.StatusConflict, refusal)
	_, err = a.Decide(ctx, 1, grant, "once", &arg)
	if err == nil || err.Error() != "POST "+path+" returned 409 Conflict: "+refusal {
		t.Errorf("refusal error = %v", err)
	}
	if b.core.polls != 1 {
		t.Errorf("a failed decision did not read the queue again: %d polls", b.core.polls)
	}

	b.core.answer(http.StatusOK, decided)
	if outcome, err := a.Decide(ctx, 1, grant, "once", &biometricArg); err != nil || outcome.Outcome != OutcomeBiometricUnavailable {
		t.Errorf("touch id = %+v, %v", outcome, err)
	}
	if _, err := a.Decide(ctx, 1, "rawgrant_bad", "once", &arg); err == nil {
		t.Error("a malformed grant ID was accepted")
	}
	if len(b.core.requests) != 0 {
		t.Errorf("sent %v", b.core.requests)
	}
}

func TestListAndRevokeRawAccess(t *testing.T) {
	b := newRawBridge(t)
	ctx := t.Context()
	b.core.answer(http.StatusOK, `{"items":[],"active":[],"approval_requires_proof":true}`)
	if list, err := (Grants{b.raw}).ListRawAccess(ctx); err != nil || !strings.Contains(string(list), "approval_requires_proof") {
		t.Fatalf("list = %s, %v", list, err)
	}
	if !reflect.DeepEqual(b.core.requests, []string{"GET " + control.RawAccessPath}) {
		t.Errorf("list request = %v", b.core.requests)
	}
	b.core.answer(http.StatusOK, `{"items":[]}`)
	if _, err := (Grants{b.raw}).ListRawAccess(ctx); err == nil {
		t.Error("a list without active was accepted")
	}

	b.core.answer(http.StatusOK, revokedGrant)
	if _, err := (Grants{b.raw}).RevokeRawGrant(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.core.requests, []string{"DELETE " + control.RawAccessPath + "/" + grant}) {
		t.Errorf("revoke request = %v", b.core.requests)
	}
	b.core.answer(http.StatusOK, "not json")
	if _, err := (Grants{b.raw}).RevokeRawGrant(ctx, grant); err == nil || !strings.Contains(err.Error(), "invalid raw grant revoke response") {
		t.Errorf("invalid answer = %v", err)
	}
	b.core.answer(http.StatusNotFound, `{"error":{"code":"not_found"}}`)
	if _, err := (Grants{b.raw}).RevokeRawGrant(ctx, grant); err == nil || !strings.Contains(err.Error(), "returned 404 Not Found") {
		t.Errorf("missing grant = %v", err)
	}
	b.core.answer(http.StatusOK, `{}`)
	if _, err := (Grants{b.raw}).RevokeRawGrant(ctx, "../x"); err == nil || len(b.core.requests) != 0 {
		t.Errorf("a malformed grant ID was sent: %v", b.core.requests)
	}
}

// TestSealingCommandsCheckTheKeyPin covers the commands that read or move
// the raw unlock: the pin action each applies under the pins lock, the
// verdict handed to the tray and the fields added for the dialogs.
func TestSealingCommandsCheckTheKeyPin(t *testing.T) {
	account := keystore.KeychainAccount("/data/astrlink")
	ctx := t.Context()
	for _, tc := range []struct {
		name    string
		call    func(r Raw) (json.RawMessage, error)
		request string
		body    string
		action  keystore.PinAction
		changes int
	}{
		{"raw_sealing_status", func(r Raw) (json.RawMessage, error) { return r.RawSealingStatus(ctx) },
			"GET " + control.RawSealingPath, "", keystore.PinCheck, 0},
		{"lock_raw", func(r Raw) (json.RawMessage, error) { return r.LockRaw(ctx) },
			"POST " + control.RawLockPath, "", keystore.PinCheck, 1},
		{"unlock_raw", func(r Raw) (json.RawMessage, error) {
			outcome, err := r.UnlockRaw(ctx, passwordArg("pw"))
			return outcome.Status, err
		}, "POST " + control.RawUnlockPath, `{"proof":{"password":"pw"}}`, keystore.PinCheck, 1},
		{"acknowledge_raw_key", func(r Raw) (json.RawMessage, error) {
			outcome, err := r.AcknowledgeRawKey(ctx, passwordArg("pw"))
			return outcome.Status, err
		}, "POST " + control.RawVerifyPath, `{"proof":{"password":"pw"}}`, keystore.PinRecord, 1},
		{"set_raw_password set", func(r Raw) (json.RawMessage, error) {
			outcome, err := r.SetRawPassword(ctx, "set", new("new-pw"), nil)
			return outcome.Status, err
		}, "POST " + control.RawPasswordPath, `{"action":"set","password":"new-pw"}`, keystore.PinRecord, 1},
		{"set_raw_password change", func(r Raw) (json.RawMessage, error) {
			arg := passwordArg("old-pw")
			outcome, err := r.SetRawPassword(ctx, "change", new("new-pw"), &arg)
			return outcome.Status, err
		}, "POST " + control.RawPasswordPath, `{"action":"change","password":"new-pw","proof":{"password":"old-pw"}}`, keystore.PinCheck, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newRawBridge(t)
			b.pins.replaced = true
			b.core.answer(http.StatusOK, sealedStatus)
			status, err := tc.call(b.raw)
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSON(t, status, `{"raw_available":true,"configured":true,"unlocked":false,"key_replaced":true,"biometric_available":false}`) {
				t.Errorf("status = %s", status)
			}
			if !reflect.DeepEqual(b.core.requests, []string{tc.request}) || !b.core.heldPins[0] {
				t.Errorf("requests = %v, pins held %v", b.core.requests, b.core.heldPins)
			}
			if tc.body == "" && b.core.bodies[0] != "" || tc.body != "" && !sameJSON(t, []byte(b.core.bodies[0]), tc.body) {
				t.Errorf("body = %s, want %s", b.core.bodies[0], tc.body)
			}
			if !reflect.DeepEqual(b.pins.calls, []pinCall{{account, tc.action}}) {
				t.Errorf("pin calls = %+v", b.pins.calls)
			}
			if !reflect.DeepEqual(b.core.replaced, []bool{true}) {
				t.Errorf("tray verdicts = %v", b.core.replaced)
			}
			if b.changes != tc.changes {
				t.Errorf("changes = %d, want %d", b.changes, tc.changes)
			}
			if b.pins.held() {
				t.Error("the pins stayed locked")
			}

			b.core.answer(http.StatusServiceUnavailable, `{"error":{"code":"unavailable"}}`)
			if _, err := tc.call(b.raw); err == nil || !strings.Contains(err.Error(), "returned 503 Service Unavailable") {
				t.Errorf("refusal = %v", err)
			}
		})
	}
}

func TestProofCommandsReturnRefusalsAsOutcomes(t *testing.T) {
	b := newRawBridge(t)
	ctx := t.Context()
	b.core.answer(http.StatusTooManyRequests, `{"error":{"code":"raw_password_backoff","details":[{"retry_after_seconds":8}]}}`)
	outcome, err := b.raw.UnlockRaw(ctx, passwordArg("pw"))
	if err != nil || !reflect.DeepEqual(outcome, ProofOutcome{Outcome: OutcomeBackoff, RetryAfterSeconds: 8}) {
		t.Fatalf("backoff = %+v, %v", outcome, err)
	}
	if len(b.pins.calls) != 0 {
		t.Errorf("a refusal touched the pin: %+v", b.pins.calls)
	}
	b.core.answer(http.StatusOK, sealedStatus)
	for name, call := range map[string]func() (ProofOutcome, error){
		"unlock":      func() (ProofOutcome, error) { return b.raw.UnlockRaw(ctx, biometricArg) },
		"acknowledge": func() (ProofOutcome, error) { return b.raw.AcknowledgeRawKey(ctx, biometricArg) },
		"password":    func() (ProofOutcome, error) { return b.raw.SetRawPassword(ctx, "reset", nil, &biometricArg) },
		"enroll":      func() (ProofOutcome, error) { return b.raw.EnrollRawBiometric(ctx, "pw") },
	} {
		if outcome, err := call(); err != nil || outcome.Outcome != OutcomeBiometricUnavailable {
			t.Errorf("%s = %+v, %v", name, outcome, err)
		}
	}
	if _, err := b.raw.SetRawPassword(ctx, "rotate", new("pw"), nil); err == nil {
		t.Error("an unknown password action was accepted")
	}
	if len(b.core.requests) != 0 {
		t.Errorf("sent %v", b.core.requests)
	}
	b.core.directory = ""
	if _, err := b.raw.EnrollRawBiometric(ctx, "pw"); err == nil || err.Error() != "AstrLink is not running" {
		t.Errorf("enroll before Core = %v", err)
	}
}

func TestRemoveRawBiometricKeepsThePin(t *testing.T) {
	b := newRawBridge(t)
	b.core.answer(http.StatusOK, sealedStatus)
	status, err := b.raw.RemoveRawBiometric(t.Context())
	if err != nil || !sameJSON(t, status, `{"raw_available":true,"configured":true,"unlocked":false,"biometric_available":false}`) {
		t.Fatalf("remove = %s, %v", status, err)
	}
	if !reflect.DeepEqual(b.core.requests, []string{"DELETE " + control.RawBiometricPath}) || len(b.pins.calls) != 0 || b.changes != 1 {
		t.Errorf("requests %v, pin calls %+v, changes %d", b.core.requests, b.pins.calls, b.changes)
	}
}

func TestCheckKeyTellsWindowsOnlyWhenTheVerdictMoves(t *testing.T) {
	b := newRawBridge(t)
	b.core.answer(http.StatusOK, sealedStatus)
	CheckKey(t.Context(), b.raw)
	if b.changes != 0 || len(b.pins.calls) != 1 {
		t.Errorf("unchanged verdict: changes %d, pin calls %+v", b.changes, b.pins.calls)
	}
	b.core.moved = true
	CheckKey(t.Context(), b.raw)
	if b.changes != 1 {
		t.Errorf("moved verdict: changes %d", b.changes)
	}
	b.core.answer(http.StatusServiceUnavailable, `{}`)
	CheckKey(t.Context(), b.raw)
	if b.changes != 1 || len(b.core.replaced) != 0 {
		t.Errorf("a failed read changed the verdict: %v", b.core.replaced)
	}
}

func TestParseReview(t *testing.T) {
	first := `{"grant_id":"rawgrant_1111111111111111","request_id":"req","client_name":"agent","reason":"why","created_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-01T01:00:00Z","status":"pending"}`
	second := strings.Replace(first, "1111111111111111", "2222222222222222", 1)
	later := strings.Replace(strings.Replace(first, "1111111111111111", "3333333333333333", 1), "00:00:00", "00:30:00", 1)
	body := `{"items":[` + later + "," + first + "," + second + `],"active":[]}`
	rows, _, err := ParseReview([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	g, n := OldestPending(rows, nil)
	if n != 3 || g != rows[1] {
		t.Fatal("lost stable ordering")
	}
	if next, n := OldestPending(rows, map[string]bool{g.ID: true}); n != 2 || next != rows[2] {
		t.Fatal("settled ID redisplayed")
	}
	for from, to := range map[string]string{
		"rawgrant_": "other_", "pending": "approved", "agent": strings.Repeat("界", 257), "why": strings.Repeat("🦊", 2049), `"req"`: "null", "00:00:00Z": "invalid", "expires_at": "gone", `"status"`: `"scope":"unknown","status"`, `"reason"`: `"decision":"maybe","reason"`,
	} {
		if _, _, err := ParseReview([]byte(strings.Replace(body, from, to, 1))); err == nil {
			t.Errorf("accepted invalid %s", from)
		}
	}
}

type proofBufferCore struct {
	*fakeCore
	captured json.RawMessage
}

func (b *proofBufferCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	b.captured = req.Body.(json.RawMessage)
	return b.fakeCore.Call(ctx, req)
}
func TestApproverClearsPOSTOnRefusal(t *testing.T) {
	b := newRawBridge(t)
	b.core.answer(403, `{"error":{"code":"raw_password_invalid"}}`)
	c := &proofBufferCore{fakeCore: b.core}
	b.raw.Core = c
	arg := passwordArg(strings.Repeat("🦊", 127) + " ")
	out, err := testApprover(b.raw).Decide(t.Context(), 1, grant, "once", &arg)
	if err != nil || out.Outcome != OutcomePasswordInvalid || len(c.captured) == 0 || !bytes.Equal(c.captured, make([]byte, len(c.captured))) || len(c.requests) != 1 || c.polls != 1 {
		t.Fatal("password body retained, retried or rejected before POST")
	}
}

func TestGrantStateCombinations(t *testing.T) {
	// All possible predecessors of an ended grant retain their original
	// decision and scope. A lock-only approval cannot expire on a timer.
	type state struct {
		status, mode, scope string
		noExpiry            bool
	}
	valid := map[state]bool{
		{"pending", "", "", false}:                       true,
		{"approved", "once", "request", false}:           true,
		{"approved", "until_lock", "all_requests", true}: true,
		{"approved", "window_1h", "all_requests", false}: true,
		{"denied", "deny", "", false}:                    true,
		{"revoked", "", "", false}:                       true,
		{"revoked", "once", "request", false}:            true,
		{"revoked", "until_lock", "all_requests", false}: true,
		{"revoked", "window_1h", "all_requests", false}:  true,
		{"expired", "", "", false}:                       true,
		{"expired", "once", "request", false}:            true,
		{"expired", "window_1h", "all_requests", false}:  true,
		{"consumed", "once", "request", false}:           true,
	}
	for _, status := range []string{"pending", "approved", "denied", "revoked", "expired", "consumed", "other"} {
		for _, mode := range []string{"", "once", "until_lock", "window_1h", "deny", "other"} {
			for _, scope := range []string{"", "request", "all_requests", "other"} {
				for _, expiry := range []string{endTime, "null"} {
					key := state{status, mode, scope, expiry == "null"}
					row := grantBase + `"status":"` + status + `","decision":"` + mode + `","scope":"` + scope + `","expires_at":` + expiry + `}`
					if _, ok := parseGrant([]byte(row)); ok != valid[key] {
						t.Errorf("state %+v accepted=%t", key, ok)
					}
					if status == "approved" || status == "pending" {
						items, active := row, ""
						if status == "approved" {
							items, active = "", row
						}
						_, _, err := ParseReview([]byte(`{"items":[` + items + `],"active":[` + active + `]}`))
						if (err == nil) != (valid[key] && mode != "once") {
							t.Errorf("review %+v error=%v", key, err)
						}
					}
				}
			}
		}
	}
}

func TestRevokeRequiresMatchingLastingGrant(t *testing.T) {
	b := newRawBridge(t)
	g := Grants{b.raw}
	for _, body := range []string{
		"null", "{}", `{"grant_id":"` + grant + `","status":"revoked"}`,
		strings.Replace(revokedGrant, grant, "rawgrant_ffffffffffffffff", 1),
		strings.Replace(revokedGrant, endTime, "null", 1),
		strings.Replace(revokedGrant, "all_requests", "request", 1),
		strings.Replace(revokedGrant, "req_01", "../bad", 1),
		strings.Replace(revokedGrant, `"reason"`, `"status":"approved","reason"`, 1),
		strings.Replace(revokedGrant, `"agent"`, "null", 1),
		strings.Replace(onceGrant, "approved", "revoked", 1),
		onceGrant, deniedGrant,
	} {
		b.core.answer(200, body)
		if got, err := g.RevokeRawGrant(t.Context(), grant); err == nil || got != nil {
			t.Errorf("accepted revoke response %s", body)
		}
	}
	for _, body := range []string{revokedGrant, strings.Replace(revokedGrant, "until_lock", "window_1h", 1)} {
		b.core.answer(200, body)
		if got, err := g.RevokeRawGrant(t.Context(), grant); err != nil || string(got) != body {
			t.Errorf("revoke=%s, %v", got, err)
		}
	}
}

func TestApproverRequiresMatchingDecision(t *testing.T) {
	b := newRawBridge(t)
	a := testApprover(b.raw)
	arg := passwordArg("proof")
	untilLock := grantBase + `"status":"approved","decision":"until_lock","scope":"all_requests","expires_at":null}`
	window := grantBase + `"status":"approved","decision":"window_1h","scope":"all_requests","expires_at":` + endTime + `}`
	for decision, wantBody := range map[string]string{"deny": deniedGrant, "once": onceGrant, "until_lock": untilLock, "window_1h": window} {
		proof := &arg
		if decision == "deny" {
			proof = nil
		}
		for _, body := range []string{
			onceGrant, deniedGrant, untilLock, window, revokedGrant, "null",
			strings.Replace(deniedGrant, `"decision":"deny",`, "", 1),
			strings.Replace(wantBody, grant, "rawgrant_ffffffffffffffff", 1),
			strings.Replace(wantBody, `"expires_at"`, `"missing"`, 1),
			strings.Replace(wantBody, `"decision"`, `"scope":"bad","decision"`, 1),
			`{"grant_id":"` + grant + `","status":"approved"}`,
		} {
			b.core.answer(200, body)
			got, err := a.Decide(t.Context(), 1, grant, decision, proof)
			if (err == nil) != (body == wantBody) || (got.Outcome == OutcomeDecided) != (body == wantBody) {
				t.Errorf("decision=%s response=%s outcome=%s error=%v", decision, body, got.Outcome, err)
			}
		}
	}
}
