package ui

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	ns "github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/rawapproval"
)

// Approving an agent's request to read raw content happens only in a small
// window of its own: it opens by itself when a request arrives, without
// taking the keyboard, so no keystroke meant for another window approves
// anything, and every approval asks for Touch ID or the raw password. It
// floats above other windows only while a request waits. Closing it
// decides nothing and ends no grant; a pending request waits until it
// expires, and the tray opens the window again.

// ApprovalLabel identifies the native raw review surface.
const ApprovalLabel = raw.ApprovalLabel

const (
	approvalWidth     = 440
	approvalHeight    = 620
	approvalMinWidth  = 380
	approvalMinHeight = 460
)

// Raw requests share a single notice. A newer delivery supersedes the
// previous one, but only resolution retracts the shared ID.
type rawNotice struct {
	sync.Mutex
	gen    uint64
	cancel context.CancelFunc
}

func (n *rawNotice) dismiss() {
	n.Lock()
	defer n.Unlock()
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
	}
	n.gen++
	shell.CloseNotification(ApprovalLabel)
}

// On Wayland the notification is the only way to present a new request
// without taking focus. The same ID also makes ordinary notices actionable.
func (a *App) presentRawApproval(ctx context.Context, canShowInactive bool) {
	a.presentRawApprovalFor(ctx, canShowInactive, a.tray.view().Generation)
}

func (a *App) presentRawApprovalFor(ctx context.Context, canShowInactive bool, pendingGen uint64) {
	// Wayland cannot open a new window without stealing focus, but an
	// existing review must still cancel its drain and show the new request.
	a.showRawApproval(false, true, canShowInactive, pendingGen)
	locale := a.locale()
	n := &a.rawNotice
	n.Lock()
	if n.cancel != nil {
		n.cancel()
	}
	ctx, cancel := context.WithCancel(ctx)
	n.cancel = cancel
	n.gen++
	gen := n.gen
	n.Unlock()
	options := shell.NotificationOptions{
		CloseOnShutdown: true,
		ID:              ApprovalLabel,
		Actions:         []shell.NotificationAction{reviewAction(locale)},
		Title:           prefs.T(locale, "host.rawAccess.notificationTitle"),
		Body:            prefs.T(locale, "host.rawAccess.notificationBody"),
	}
	go func() {
		err := a.notifyApproval(ctx, options)
		n.Lock()
		defer n.Unlock()
		if gen != n.gen && n.cancel == nil {
			shell.CloseNotification(ApprovalLabel)
		} else if err != nil && ctx.Err() == nil {
			log.Printf("astrlink: pending raw access notification: %v", err)
		}
	}()
}

// setApprovalFloating floats the approval window while a request waits,
// including one left open from the tray; once none is left, other windows
// cover it again.
func (a *App) setApprovalFloating(floating bool) {
	if w := windowByLabel(ApprovalLabel); w != nil {
		w.SetAlwaysOnTop(floating)
	}
}

func reviewAction(locale prefs.Locale) shell.NotificationAction {
	return shell.NotificationAction{ID: "open", Title: prefs.T(locale, "host.notification.review")}
}

// The mutex guards surface identity and the selection visible to proof workers.
// Never hold it across a call that dispatches to the graph.
type rawApprovalState struct {
	sync.Mutex
	generation, coreGeneration uint64
	current                    *rawSession
}

type rawSession struct {
	a          *App
	grants     raw.Grants
	generation uint64
	// Protected by a.rawApproval.
	window                                  *shell.Surface
	focus, closing, closingForDrain, reopen bool
	hadPending                              bool
	coreViewGen                             uint64
	displayed                               string
	item                                    uint64
	cx                                      *ns.Scope
	drain                                   atomic.Uint64

	// Serializes periodic polls with the final drain confirmation read so
	// an older empty list can never close a window after a newer poll saw
	// a replacement request.
	listMu sync.Mutex

	// Everything below belongs to the window graph.
	enqueue                    func(func())
	ctx                        context.Context
	update                     func(*rawapproval.Model)
	model                      rawapproval.Model
	pending, active            []raw.Grant
	settled, revoked, revoking map[string]bool
	failedRevokes              map[string]bool
	reading, again             bool
	coreGeneration             uint64
	submitted                  int
	sealingGen                 uint64
}

func (a *App) openApproval(focus bool) {
	a.showRawApproval(focus, false, true, 0)
}

func (a *App) showRawApproval(focus, pending, create bool, pendingGen uint64) {
	if pending {
		view := a.tray.view()
		if view.Phase != core.PhaseReady || (pendingGen != 0 && view.Generation != 0 && pendingGen != view.Generation) {
			return
		}
	}
	state := &a.rawApproval
	state.Lock()
	if s := state.current; s != nil {
		w := s.window
		if pending {
			cur := s.observeCoreLocked()
			if cur.Phase != core.PhaseReady || (pendingGen != 0 && s.coreViewGen != 0 && pendingGen != s.coreViewGen) {
				state.Unlock()
				return
			}
		}
		if s.closing {
			// The shell reuses windows by label until OnClosed. Defer a
			// racing open so it cannot acquire the cancelled surface.
			s.reopen = s.reopen || create || (s.closingForDrain && pending)
			s.focus = s.focus || focus
			state.Unlock()
			return
		}
		if w == nil || !w.IsDestroyed() {
			// The constructor consumes any focus requests queued before
			// publication. Once published, explicit review focuses directly.
			if w == nil {
				s.focus = s.focus || focus
			}
			cx := s.cx
			if pending {
				s.hadPending = true
			}
			s.drain.Add(1)
			state.Unlock()
			if cx != nil {
				cx.Post(func() { s.read(true) })
			}
			if w != nil && pending {
				w.SetAlwaysOnTop(true)
			}
			if w != nil && focus {
				bringToFront(w)
			}
			return
		}
	}
	if !create {
		state.Unlock()
		return
	}
	state.generation++
	s := &rawSession{
		a: a, grants: a.tray.rawAccess, generation: state.generation, focus: focus,
		coreGeneration: state.coreGeneration, hadPending: pending,
		coreViewGen: pendingGen,
		settled:     map[string]bool{}, revoked: map[string]bool{}, revoking: map[string]bool{}, failedRevokes: map[string]bool{},
	}
	state.current = s
	state.Unlock()

	view := a.tray.view()
	state.Lock()
	if s.coreGeneration == state.coreGeneration {
		s.observeCoreViewLocked(view)
	}
	floatInit := s.hadPending || (view.Phase == core.PhaseReady && view.PendingRawAccess > 0)
	state.Unlock()
	w := shell.NewNativeWindow(ApprovalLabel, shell.NativeWindowOptions{
		Title: prefs.T(a.locale(), "host.window.rawAccessApproval"),
		Width: approvalWidth, Height: approvalHeight, MinWidth: approvalMinWidth, MinHeight: approvalMinHeight,
		AlwaysOnTop: floatInit, Resizable: true,
	}, s.mount)
	if w == nil {
		s.closed()
		return
	}
	w.OnClosed(s.closed)
	state.Lock()
	s.observeCoreLocked()
	s.window = w
	focus = s.focus
	closing, float := s.closing, s.hadPending
	state.Unlock()
	if closing {
		w.Close()
		return
	}
	if float && !pending && view.PendingRawAccess == 0 {
		w.SetAlwaysOnTop(true)
	}
	if focus {
		w.Focus()
	} else {
		w.ShowInactive()
	}
}

func (s *rawSession) closed() {
	state := &s.a.rawApproval
	state.Lock()
	reopen, focus := state.current == s && s.reopen, s.focus
	if state.current == s {
		state.current = nil
	}
	state.Unlock()
	if reopen {
		s.a.openApproval(focus)
	}
}

// Called on the graph. Mark the session unavailable before handing the
// worker the exact surface to close, even if a new open races the callback.
func (s *rawSession) closeSession(cancel context.CancelFunc) {
	state := &s.a.rawApproval
	state.Lock()
	if state.current != s || s.closing {
		state.Unlock()
		return
	}
	s.closing, s.focus = true, false
	w := s.window
	state.Unlock()
	cancel()
	if w != nil {
		s.enqueue(w.Close)
	}
}

func (s *rawSession) live(gen, coreGen, item uint64, id string) bool {
	state := &s.a.rawApproval
	state.Lock()
	defer state.Unlock()
	if state.current != s || s.closing || state.generation != gen || state.coreGeneration != coreGen {
		return false
	}
	view := s.observeCoreLocked()
	if state.coreGeneration != coreGen || view.Phase != core.PhaseReady {
		return false
	}
	return !s.window.IsDestroyed() && s.item == item && s.displayed == id && id != "" && s.ctx.Err() == nil
}

func (s *rawSession) mount(cx *ns.Scope, enqueue func(func())) ns.Node {
	ctx, cancel := context.WithCancel(shell.Context())
	s.ctx, s.enqueue = ctx, enqueue
	cx.Cleanup(cancel)
	state := &s.a.rawApproval
	state.Lock()
	s.cx = cx
	s.coreGeneration = state.coreGeneration
	state.Unlock()
	closeWindow := func() { s.closeSession(cancel) }
	cx.Cleanup(s.a.subscribeApprovalUpdates(func(p prefs.Preferences) {
		cx.Post(func() {
			s.model.Locale, s.model.ThemePref = p.Locale, p.Theme
			s.publish()
		})
	}, func() {
		cx.Post(func() {
			s.read(true)
			s.readSealing()
			s.publish()
		})
	}))
	p := s.a.prefs()
	s.model.Locale, s.model.ThemePref = p.Locale, p.Theme
	initial := s.model
	node := rawapproval.Mount(cx, &initial, rawapproval.Actions{Close: closeWindow, Refresh: func() { s.read(true) }, Decide: s.decide, Revoke: s.revoke},
		func(update func(*rawapproval.Model), _ func()) { s.update = update })
	s.poll()
	return node
}

// The tray and the window can observe a restart in either order. Keep a
// local epoch to invalidate workers even when Core has no generation yet.
func (s *rawSession) invalidateCoreLocked(generation uint64) {
	s.a.rawApproval.coreGeneration++
	s.coreViewGen = generation
	s.hadPending, s.displayed = false, ""
	s.drain.Add(1)
}

func (a *App) rawApprovalCoreReset(generation uint64) {
	state := &a.rawApproval
	state.Lock()
	s := state.current
	if s == nil || s.closing || generation != 0 && generation == s.coreViewGen {
		state.Unlock()
		return
	}
	s.invalidateCoreLocked(generation)
	gen, cx := state.coreGeneration, s.cx
	state.Unlock()
	if cx != nil {
		cx.Post(func() {
			if gen > s.coreGeneration {
				s.read(true)
			}
		})
	}
}

// Called with rawApproval locked, including just before committing a close.
func (s *rawSession) observeCoreLocked() core.View {
	return s.observeCoreViewLocked(s.a.tray.view())
}

func (s *rawSession) observeCoreViewLocked(view core.View) core.View {
	if view.Generation != 0 && s.coreViewGen != 0 && view.Generation != s.coreViewGen {
		s.invalidateCoreLocked(view.Generation)
	}
	if view.Generation != 0 {
		s.coreViewGen = view.Generation
	}
	if view.Phase != core.PhaseReady {
		s.hadPending = false
		s.drain.Add(1)
	}
	return view
}

func (s *rawSession) resetCore(gen uint64) {
	s.coreGeneration = gen
	s.reading, s.again, s.submitted = false, false, 0
	s.pending, s.active = nil, nil
	clear(s.settled)
	clear(s.revoked)
	clear(s.revoking)
	clear(s.failedRevokes)
	s.model.FeedbackKey, s.model.FeedbackClient = "", ""
	s.model.Loaded, s.model.LoadFailed = false, false
	s.selectGrant()
}

func (s *rawSession) poll() {
	s.read(false)
	s.cx.AfterFunc(2*time.Second, s.poll)
}

// Coalesce forced invalidations behind one in-flight read. Periodic ticks
// alone must not starve a slow response.
func (s *rawSession) read(force bool) {
	if s.ctx.Err() != nil {
		return
	}
	state := &s.a.rawApproval
	state.Lock()
	if state.current != s || s.closing {
		state.Unlock()
		return
	}
	s.observeCoreLocked()
	if force {
		s.drain.Add(1)
	}
	gen := state.coreGeneration
	state.Unlock()
	if gen != s.coreGeneration {
		s.resetCore(gen)
	}
	if s.reading {
		s.again = s.again || force
		return
	}
	s.startRead(0)
}

// A nonzero token makes this the final live check after the feedback delay.
// Share the poll worker so a slow check cannot overlap a periodic read.
func (s *rawSession) startRead(token uint64) {
	s.reading = true
	gen := s.coreGeneration
	go func() {
		s.listMu.Lock()
		body, err := s.grants.ListRawAccess(s.ctx)
		var pending, active []raw.Grant
		if err == nil {
			pending, active, err = raw.ParseReview(body)
		}
		if err != nil || len(pending) > 0 {
			// Cancel any pending drain BEFORE releasing listMu so a serialized
			// closeDrained worker cannot close after this poll saw pending work.
			s.drain.Add(1)
		}
		s.listMu.Unlock()
		s.cx.Post(func() { s.finishRead(gen, token, pending, active, err) })
	}()
}

func (s *rawSession) finishRead(gen, token uint64, pending, active []raw.Grant, err error) {
	if gen != s.coreGeneration {
		return
	}
	if token == 0 {
		s.reading = false
		if s.again {
			s.again = false
			s.read(true)
			return
		}
	}
	state := &s.a.rawApproval
	state.Lock()
	if state.current != s || s.closing {
		state.Unlock()
		return
	}
	view := s.observeCoreLocked()
	if state.coreGeneration != gen {
		state.Unlock()
		s.read(true)
		return
	}
	if token != 0 && s.drain.Load() != token {
		state.Unlock()
		return
	}
	if err != nil || len(pending) > 0 {
		s.drain.Add(1)
	}
	if len(pending) > 0 || token != 0 && err != nil {
		s.hadPending = view.Phase == core.PhaseReady && len(pending) > 0
	}
	hadPending := s.hadPending
	state.Unlock()

	// An unchanged poll must preserve scroll within a long reason.
	unchanged := s.model.Loaded && !s.model.LoadFailed && slices.Equal(s.pending, pending) && slices.Equal(s.active, active)
	s.model.LoadFailed = err != nil
	if err != nil && token == 0 {
		// Preserve the last useful list across a failed periodic poll.
		s.publish()
		return
	}
	s.model.Loaded = err == nil
	s.pending, s.active = pending, active
	trimSettled(s.settled, pending)
	trimSettled(s.revoked, active)
	trimSettled(s.failedRevokes, active)
	if hadPending && s.canDrain() {
		s.confirmDrain()
	}
	if !unchanged || len(pending) == 0 {
		s.selectGrant()
	}
}

func trimSettled(hidden map[string]bool, rows []raw.Grant) {
	for id := range hidden {
		if !slices.ContainsFunc(rows, func(g raw.Grant) bool { return g.ID == id }) {
			delete(hidden, id)
		}
	}
}

const rawFeedbackDelay = 900 * time.Millisecond

func (s *rawSession) canDrain() bool {
	return !s.reading && !s.model.LoadFailed && len(s.pending) == 0 &&
		s.submitted == 0 && len(s.revoking) == 0 && len(s.failedRevokes) == 0
}

func (s *rawSession) confirmDrain() {
	if s.model.FeedbackKey == "" {
		s.model.FeedbackKey = "rawAccess.notPending"
	}
	gen, token := s.coreGeneration, s.drain.Add(1)
	s.cx.AfterFunc(rawFeedbackDelay, func() {
		if s.drain.Load() != token || !s.canDrain() {
			return
		}
		s.enqueue(func() { go s.closeDrained(gen, token) })
	})
}

// Run the final live list check directly on the worker right before marking
// closing and closing the surface, eliminating any post-check queue hop.
func (s *rawSession) closeDrained(gen, token uint64) {
	state := &s.a.rawApproval
	state.Lock()
	if state.current != s || s.closing || !s.hadPending || state.coreGeneration != gen || s.drain.Load() != token {
		state.Unlock()
		return
	}
	view := s.observeCoreLocked()
	if state.coreGeneration != gen || view.Phase != core.PhaseReady || view.PendingRawAccess > 0 {
		state.Unlock()
		if view.Phase == core.PhaseReady {
			s.cx.Post(func() { s.read(true) })
		}
		return
	}
	state.Unlock()

	s.listMu.Lock()
	if s.drain.Load() != token {
		s.listMu.Unlock()
		return
	}
	body, err := s.grants.ListRawAccess(s.ctx)
	var pending, active []raw.Grant
	if err == nil {
		pending, active, err = raw.ParseReview(body)
	}
	if err != nil || len(pending) > 0 {
		s.listMu.Unlock()
		s.cx.Post(func() { s.finishRead(gen, token, pending, active, err) })
		return
	}

	// Hold listMu through state.Lock() -> s.closing = true so no periodic
	// poll can interleave and discover a replacement before close commits.
	state.Lock()
	if state.current != s || s.closing || !s.hadPending || state.coreGeneration != gen || s.drain.Load() != token {
		state.Unlock()
		s.listMu.Unlock()
		return
	}
	view = s.observeCoreLocked()
	if state.coreGeneration != gen || view.Phase != core.PhaseReady || view.PendingRawAccess > 0 || s.drain.Load() != token {
		state.Unlock()
		s.listMu.Unlock()
		if view.Phase == core.PhaseReady {
			s.cx.Post(func() { s.read(true) })
		}
		return
	}
	s.closing, s.closingForDrain, s.focus = true, true, false
	w := s.window
	state.Unlock()
	s.listMu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (s *rawSession) publish() {
	m := s.model
	if len(s.failedRevokes) > 0 {
		m.FeedbackKey = "rawAccess.active.revokeFailed"
	}
	for _, g := range s.active {
		if !s.revoked[g.ID] {
			m.Active = append(m.Active, rawapproval.Active{ID: g.ID, ClientName: g.ClientName, Scope: g.Scope, ExpiresAt: g.ExpiresAt, Revoking: s.revoking[g.ID]})
		}
	}
	s.update(&m)
}

func (s *rawSession) selectGrant() {
	next, count := raw.OldestPending(s.pending, s.settled)
	m := &s.model
	if m.Grant != next {
		m.ItemGen++
		m.Grant = next
		state := &s.a.rawApproval
		state.Lock()
		if s.coreGeneration == state.coreGeneration {
			s.item, s.displayed = m.ItemGen, next.ID
		}
		state.Unlock()
		m.RequestedModel, m.StartedAt = "", time.Time{}
		m.Busy, m.PasswordUnset, m.SealingLoading = false, false, false
		m.BiometricAvailable, m.BiometricEnrolled = false, false
		m.Refusal, m.ErrorKey, m.RetryAt = "", "", time.Time{}
		if next.ID != "" {
			s.readSealing()
			s.readRecord(m.ItemGen, next.RequestID)
		}
	}
	m.Pending = count
	s.publish()
}

func (s *rawSession) readRecord(item uint64, id string) {
	go func() {
		records := control.Records{API: &control.API{Caller: s.grants.Core}}
		body, err := records.GetRequestRecord(s.ctx, id)
		var facts struct {
			Model   string    `json:"requested_model"`
			Started time.Time `json:"started_at"`
		}
		if err != nil || json.Unmarshal(body, &facts) != nil || len(facts.Model) > 1024 {
			return
		}
		s.cx.Post(func() {
			if s.model.ItemGen == item {
				s.model.RequestedModel, s.model.StartedAt = facts.Model, facts.Started
				s.publish()
			}
		})
	}()
}

func (s *rawSession) readSealing() {
	if s.model.Grant.ID == "" {
		return
	}
	s.model.SealingLoading = true
	s.sealingGen++
	gen, item := s.sealingGen, s.model.ItemGen
	go func() {
		body, err := s.grants.RawSealingStatus(s.ctx)
		var status struct {
			Password  *bool    `json:"password_set"`
			Biometric bool     `json:"biometric_available"`
			Envelopes []string `json:"envelopes"`
		}
		ok := err == nil && json.Unmarshal(body, &status) == nil
		s.cx.Post(func() {
			if gen != s.sealingGen || item != s.model.ItemGen {
				return
			}
			m := &s.model
			m.SealingLoading = false
			m.PasswordUnset = status.Password != nil && !*status.Password
			m.BiometricAvailable = ok && status.Biometric
			m.BiometricEnrolled = ok && slices.Contains(status.Envelopes, "biometric")
			s.publish()
		})
	}()
}

func (s *rawSession) decide(item uint64, id, decision string, proof *raw.ProofArg) {
	m := &s.model
	now := s.cx.WallTime()
	if !s.live(s.generation, s.coreGeneration, item, id) || m.Busy {
		return
	}
	if (!m.Grant.ExpiresAt.IsZero() && !m.Grant.ExpiresAt.After(now)) ||
		decision != "deny" && (m.PasswordUnset || m.SealingLoading || m.RetryAt.After(now)) {
		// A sealing event can arrive between a press and its view update.
		m.Completion++
		s.publish()
		return
	}
	client, expires := m.Grant.ClientName, m.Grant.ExpiresAt
	m.Busy = true
	m.ErrorKey, m.Refusal, m.FeedbackKey = "", "", ""
	s.submitted++
	s.drain.Add(1)
	s.publish()
	ctx, coreGen := shell.Context(), s.coreGeneration
	go func() {
		approver := raw.NewApprover(s.grants.Raw, func(gen uint64, target string) bool {
			return s.live(gen, coreGen, item, target) && (expires.IsZero() || expires.After(s.cx.WallTime()))
		})
		outcome, err := approver.Decide(ctx, s.generation, id, decision, proof)
		if proof != nil {
			proof.Password = nil
		}
		outcome.Grant = nil // Keep the worker response out of view state.
		s.cx.Post(func() { s.finish(coreGen, item, id, client, decision, outcome, err) })
	}()
}

// A worker can post its result before the graph processes a Core reset.
// Check both the graph snapshot and the generation announced by the tray.
func (s *rawSession) currentCore(gen uint64) bool {
	state := &s.a.rawApproval
	state.Lock()
	defer state.Unlock()
	return state.current == s && !s.closing && gen == state.coreGeneration && gen == s.coreGeneration
}

func (s *rawSession) finish(coreGen, item uint64, id, client, decision string, out raw.ProofOutcome, err error) {
	if !s.currentCore(coreGen) {
		return
	}
	s.submitted--
	m := &s.model
	current := m.ItemGen == item
	if current {
		m.Busy = false
		m.Completion++
	}
	switch {
	case err == nil && (out.Outcome == raw.OutcomeDecided || out.Outcome == raw.OutcomeNotPending):
		s.settled[id] = true
		m.FeedbackClient = client
		m.FeedbackKey = map[string]string{
			"once":       "rawAccess.approvedOnce",
			"until_lock": "rawAccess.approvedUntilLock",
			"window_1h":  "rawAccess.approved1h",
			"deny":       "rawAccess.denied",
		}[decision]
		if out.Outcome == raw.OutcomeNotPending {
			m.FeedbackKey = "rawAccess.notPending"
		}
	case decision == "deny":
		delete(s.settled, id)
		m.FeedbackKey = "rawAccess.denyFailed"
	case current:
		m.Refusal = out.Outcome
		switch out.Outcome {
		case raw.OutcomeProofRequired:
		case raw.OutcomeBiometricUnavailable:
			m.ErrorKey = "rawSealing.biometric.unavailable"
		case raw.OutcomeBiometricCancelled:
			m.ErrorKey = "rawSealing.biometric.cancelled"
		case raw.OutcomePasswordInvalid:
			m.ErrorKey = "proofDialog.passwordInvalid"
		case raw.OutcomeBackoff:
			m.RetryAt = s.cx.WallTime().Add(time.Duration(min(out.RetryAfterSeconds, uint64(math.MaxInt64/int64(time.Second)))) * time.Second)
		default:
			m.ErrorKey = rawSealingErrorKey(err)
		}
	}
	s.selectGrant()
	s.read(true)
}

var rawCode = regexp.MustCompile(`"code"\s*:\s*"([a-z0-9_]{1,64})"`)

func rawSealingErrorKey(err error) string {
	if err != nil {
		if match := rawCode.FindStringSubmatch(err.Error()); match != nil {
			key := map[string]string{
				"raw_access_unavailable":   "notConfigured",
				"raw_password_not_set":     "notConfigured",
				"raw_sealing_unavailable":  "unavailable",
				"raw_password_already_set": "alreadySet",
				"raw_proof_required":       "proofRequired",
				"raw_sealing_changed":      "changed",
				"validation_failed":        "policy",
				"raw_vault_unavailable":    "vault",
			}[match[1]]
			if key != "" {
				return "rawSealing.errors." + key
			}
		}
	}
	return "proofDialog.failed"
}

func (s *rawSession) revoke(id string) {
	if s.revoking[id] || s.revoked[id] || s.ctx.Err() != nil || !s.currentCore(s.coreGeneration) {
		return
	}
	for _, g := range s.active {
		if g.ID != id || !g.ExpiresAt.IsZero() && !g.ExpiresAt.After(s.cx.WallTime()) {
			continue
		}
		s.drain.Add(1)
		delete(s.failedRevokes, id)
		s.revoking[id] = true
		s.model.FeedbackKey = ""
		s.publish()
		ctx, coreGen := shell.Context(), s.coreGeneration
		go func() {
			_, err := s.grants.RevokeRawGrant(ctx, id)
			if err == nil {
				_ = s.grants.Core.PollObservers(ctx)
			}
			s.cx.Post(func() {
				if !s.currentCore(coreGen) {
					return
				}
				delete(s.revoking, id)
				if err != nil {
					s.failedRevokes[id] = true
				} else {
					s.revoked[id] = true
					s.model.FeedbackKey, s.model.FeedbackClient = "rawAccess.active.revoked", g.ClientName
				}
				s.publish()
				s.read(true)
			})
		}()
		return
	}
}
