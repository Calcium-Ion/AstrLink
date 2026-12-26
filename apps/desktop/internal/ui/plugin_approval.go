package ui

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/pluginapproval"
)

// A change that grants a plugin more is confirmed only in a small window
// of its own (control.PluginApprovalWindow): it opens by itself, without
// taking the keyboard, when the main window asks for such a change, so
// plugin interface code in the main window can click nothing there. It
// floats above other windows; closing it decides nothing.

const (
	pluginApprovalWidth     = 460
	pluginApprovalHeight    = 600
	pluginApprovalMinWidth  = 380
	pluginApprovalMinHeight = 420
)

type pluginPresentation struct {
	// Only workers serialize window operations. The graph and liveness
	// checks may take the state lock, so never hold it across a graph call.
	operations sync.Mutex
	sync.Mutex
	presentedID, notifID string
	gen                  uint64
	cancel               context.CancelFunc
	review               *control.PluginReview
	session              *pluginSession
	surfaceGen           uint64
	completions          pluginCompletions
}

// SetPluginReview installs the host-only handle before startup.
func (a *App) SetPluginReview(review *control.PluginReview) {
	a.pluginPresentation.review = review
}

// PluginReviewLive runs on the decision worker. IsDestroyed is an atomic
// liveness check and does not dispatch to the graph.
func (a *App) PluginReviewLive(gen uint64, id string) bool {
	state := &a.pluginPresentation
	state.Lock()
	defer state.Unlock()
	s := state.session
	return s != nil && s.gen == gen && !s.window.IsDestroyed() && state.presentedID == id && id != ""
}

type pluginSession struct {
	gen         uint64
	displayedID string         // graph only, updated alongside the mounted model
	window      *shell.Surface // guarded by pluginPresentation
	// Updates are serialized independently of window lifecycle operations.
	mu     sync.Mutex
	model  *pluginapproval.Model
	update func(*pluginapproval.Model)
	cancel context.CancelFunc
	closed bool
}

func (s *pluginSession) change(id string, change func(*pluginapproval.Model)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || id != "" && id != s.model.ID {
		return
	}
	next := *s.model
	change(&next)
	s.model = &next
	s.update(s.model)
}

func (s *pluginSession) dispose() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *pluginSession) show(m *pluginapproval.Model, review *control.PluginReview) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.model = m
	s.update(m)
	if m.Approval == nil || m.Approval.Install != nil {
		return
	}
	ctx, cancel := context.WithCancel(shell.Context())
	s.cancel = cancel
	go func() {
		defer cancel()
		data, err := review.GetPluginSettings(ctx, m.Approval.Plugin)
		if err != nil || ctx.Err() != nil {
			return
		}
		enriched := m.WithSettings(data)
		if enriched == m {
			return
		}
		s.change(m.ID, func(next *pluginapproval.Model) {
			enriched.Locale, enriched.ThemePref, enriched.Failures = next.Locale, next.ThemePref, next.Failures
			*next = *enriched
		})
	}()
}

// Capture the displayed item on the graph. The worker may already be
// presenting a replacement to the same surface when it processes Escape.
func (p pluginApproval) queueClose(s *pluginSession, enqueue func(func())) {
	id := s.displayedID
	enqueue(func() {
		state := &p.a.pluginPresentation
		state.operations.Lock()
		defer state.operations.Unlock()
		state.Lock()
		if state.session != s || state.presentedID != id {
			state.Unlock()
			return
		}
		w := s.window
		state.Unlock()
		w.Close()
	})
}

func (p pluginApproval) mount(s *pluginSession, review *control.PluginReview) shell.NativeMount {
	return func(cx *core.Scope, enqueue func(func())) core.Node {
		actions := pluginapproval.Actions{
			Close:          func() { p.queueClose(s, enqueue) },
			OpenRepository: func(url string) { go func() { _ = shell.OpenURL(url) }() },
			Decide: func(id string, approved bool, kept *[]string) {
				// Only detail reads belong to the surface. A taken change must
				// finish even when the operator closes its window during replay.
				go func() {
					if err := review.Decide(shell.Context(), s.gen, id, approved, kept); err != nil {
						s.change(id, func(next *pluginapproval.Model) { next.Failures++ })
					}
				}()
			},
		}
		root := pluginapproval.Mount(cx, nil, actions, func(update func(*pluginapproval.Model), _ func()) {
			s.update = func(m *pluginapproval.Model) {
				update(m)
				cx.Post(func() { s.displayedID = m.ID })
			}
		})
		onPrefs := func(pref prefs.Preferences) {
			s.change("", func(next *pluginapproval.Model) { next.Locale, next.ThemePref = pref.Locale, pref.Theme })
		}
		cx.Cleanup(s.dispose)
		cx.Cleanup(p.a.subscribeApprovalUpdates(onPrefs, nil))
		return root
	}
}

func pluginNotificationID(id string) string {
	if id == "" {
		return control.PluginApprovalLabel
	}
	return control.PluginApprovalLabel + ":" + id
}

// Called with the presentation lock held.
func (s *pluginPresentation) replace(id, notifID string) {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.notifID != "" && s.notifID != notifID {
		shell.CloseNotification(s.notifID)
	}
	s.gen++
	s.presentedID, s.notifID = id, notifID
}

// PluginApprovalWindow is the plugin confirmation window, for the plugin
// commands.
func (a *App) PluginApprovalWindow() control.PluginApprovalWindow { return pluginApproval{a} }

type pluginApproval struct{ a *App }

// Open shows the window, or tells an open one that the change waiting was
// replaced. One opened for a new change does not take the keyboard; the
// user asking for it does.
func (p pluginApproval) Open(focus bool) error {
	return p.present(focus, shell.CanShowInactive())
}

func (p pluginApproval) present(focus, canShowInactive bool) error {
	state := &p.a.pluginPresentation
	state.operations.Lock()
	defer state.operations.Unlock()
	state.Lock()
	current := state.review.Current()
	if current == nil && state.review != nil {
		// A stale notice must not resurrect a decision. A taken change
		// retains its badge until Decided reports completion.
		if state.presentedID == "" {
			state.replace("", "")
			shell.CloseNotification(control.PluginApprovalLabel)
			p.a.badges.setPlugin(0)
		}
		state.Unlock()
		return nil
	}
	var id string
	if current != nil {
		id = current.ID
	}
	s := state.session
	if s != nil && s.window.IsDestroyed() {
		s = nil
	}
	changed := state.presentedID != id
	if !focus {
		state.replace(id, pluginNotificationID(id))
		p.a.badges.setPlugin(1)
	} else if changed {
		state.replace(id, "")
	}
	state.Unlock()
	if !focus && (s == nil || !s.window.IsFocused()) {
		ctx, cancel := context.WithCancel(shell.Context())
		state.Lock()
		state.cancel = cancel
		gen, notifID := state.gen, state.notifID
		state.Unlock()
		go p.notify(ctx, gen, notifID, p.a.locale())
	}
	if s != nil {
		if changed {
			s.show(pluginapproval.New(current, p.a.prefs()), state.review)
		}
		if focus {
			s.window.Focus()
		}
		return nil
	}
	if !focus && !canShowInactive {
		return nil
	}
	state.surfaceGen++
	s = &pluginSession{gen: state.surfaceGen, model: &pluginapproval.Model{}}
	options := shell.NativeWindowOptions{
		Title: prefs.T(p.a.locale(), "host.window.pluginApproval"),
		Width: pluginApprovalWidth, Height: pluginApprovalHeight, MinWidth: pluginApprovalMinWidth, MinHeight: pluginApprovalMinHeight,
		AlwaysOnTop: true, Resizable: true,
	}
	w := shell.NewNativeWindow(control.PluginApprovalLabel, options, p.mount(s, state.review))
	if w == nil {
		return errors.New("plugin confirmation window unavailable")
	}
	s.window = w
	state.Lock()
	state.session = s
	state.Unlock()
	w.OnClosed(func() {
		state.Lock()
		defer state.Unlock()
		if state.session == s {
			state.session = nil
		}
	})
	s.show(pluginapproval.New(current, p.a.prefs()), state.review)
	if focus {
		w.Focus()
	} else {
		w.ShowInactive()
	}
	return nil
}

func (p pluginApproval) notify(ctx context.Context, gen uint64, id string, locale prefs.Locale) {
	err := p.a.notifyApproval(ctx, shell.NotificationOptions{
		ID:              id,
		CloseOnShutdown: true,
		Title:           prefs.T(locale, "host.pluginApproval.notificationTitle"),
		Body:            prefs.T(locale, "host.pluginApproval.notificationBody"),
		Actions:         []shell.NotificationAction{reviewAction(locale)},
	})
	state := &p.a.pluginPresentation
	state.Lock()
	defer state.Unlock()
	if state.gen != gen && state.notifID != id {
		shell.CloseNotification(id)
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("astrlink: pending plugin approval notification: %v", err)
	}
}

// Broadcast may also succeed when no page is listening. Keep the last 32
// outcomes for explicit reconciliation, including failures to deliver. No
// pending change or request input is retained here.
type pluginCompletions struct {
	sync.Mutex
	recent []pluginCompletion
}

type pluginCompletion struct {
	event       control.PluginApprovalFinished
	undelivered bool
}

func (c *pluginCompletion) send() {
	err := host.PluginApprovalFinished.Broadcast(c.event)
	c.undelivered = err != nil
	if err != nil {
		log.Printf("astrlink: unable to announce a plugin confirmation: %v", err)
	}
}

func (c *pluginCompletions) publish(event control.PluginApprovalFinished) {
	c.Lock()
	defer c.Unlock()
	const limit = 32
	if len(c.recent) == limit {
		c.recent = slices.Delete(c.recent, 0, 1)
	}
	c.recent = append(c.recent, pluginCompletion{event: event})
	c.recent[len(c.recent)-1].send()
}

func (c *pluginCompletions) replay(all bool) {
	c.Lock()
	defer c.Unlock()
	for i := range c.recent {
		if all || c.recent[i].undelivered {
			c.recent[i].send()
		}
	}
}

func (a *App) replayPluginApprovalFinished() {
	// Broadcast succeeds even when the main page has no listener yet.
	a.pluginPresentation.completions.replay(true)
}

// ReplayPluginApprovalFinished handles a request to reopen a finished review.
func (p pluginApproval) ReplayPluginApprovalFinished() {
	p.a.pluginPresentation.completions.replay(true)
}

// Decided tells every window what the user decided and closes the
// confirmation window.
func (p pluginApproval) Decided(finished control.PluginApprovalFinished) {
	state := &p.a.pluginPresentation
	state.completions.publish(finished)
	state.operations.Lock()
	defer state.operations.Unlock()
	state.Lock()
	shell.CloseNotification(pluginNotificationID(finished.ID))
	// Applying a granted change can take time. A newer one may already
	// own the same window by the time the earlier decision returns.
	if state.review.Current() != nil || (state.presentedID != "" && state.presentedID != finished.ID) {
		state.Unlock()
		return
	}
	state.replace("", "")
	p.a.badges.setPlugin(0)
	s := state.session
	state.Unlock()
	if s != nil {
		s.window.Close()
	}
}
