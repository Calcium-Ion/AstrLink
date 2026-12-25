package ui

import (
	"context"
	"errors"
	"log"
	"sync"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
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

// Serialize window creation and cancel any in-flight notification when the
// change is replaced or decided, including while OS permission is pending.
type pluginPresentation struct {
	sync.Mutex
	presentedID, notifID string
	gen                  uint64
	cancel               context.CancelFunc
}

// SetPluginApprovals shares the command layer's pending change with native
// presentation. Register it before starting the application.
func (a *App) SetPluginApprovals(approvals *control.PluginApprovals) {
	a.pluginApprovals = approvals
}

func (a *App) currentPluginApproval() *control.PendingPluginApproval {
	if a.pluginApprovals == nil {
		return nil
	}
	return a.pluginApprovals.Current()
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
	state := &p.a.pluginPresentation
	state.Lock()
	defer state.Unlock()
	current := p.a.currentPluginApproval()
	if p.a.pluginApprovals != nil && current == nil {
		// Stale clicks (including those from an earlier process) cannot
		// resurrect a decision or create an empty confirmation window.
		state.replace("", "")
		shell.CloseNotification(control.PluginApprovalLabel)
		p.a.badges.setPlugin(0)
		return nil
	}
	var id string
	if current != nil {
		id = current.ID
	}
	existing := windowByLabel(control.PluginApprovalLabel)
	changed := !focus || (id != "" && id != state.presentedID)
	if !focus {
		state.replace(id, pluginNotificationID(id))
		p.a.badges.setPlugin(1)
		if existing == nil || !existing.IsFocused() {
			ctx, cancel := context.WithCancel(shell.Context())
			state.cancel = cancel
			go p.notify(ctx, state.gen, state.notifID, p.a.locale())
		}
	} else if changed {
		state.presentedID = id
	}
	if existing != nil {
		// Review of the same change must preserve unchecked capabilities.
		if changed {
			if err := host.PluginApprovalChanged.Emit(existing, struct{}{}); err != nil {
				log.Printf("astrlink: unable to tell the plugin confirmation window of a new change: %v", err)
			}
		}
		if focus {
			bringToFront(existing)
		}
		return nil
	}
	options := shell.WindowOptions{
		Title:       prefs.T(p.a.locale(), "host.window.pluginApproval"),
		Width:       pluginApprovalWidth,
		Height:      pluginApprovalHeight,
		MinWidth:    pluginApprovalMinWidth,
		MinHeight:   pluginApprovalMinHeight,
		AlwaysOnTop: true,
		Preload:     p.a.h.PreloadScript(control.PluginApprovalLabel),
	}

	// On Wayland wait for an intentional click before taking focus.
	if !focus && !shell.CanShowInactive() {
		return nil
	}
	w := shell.NewWindow(control.PluginApprovalLabel, options)
	if w == nil {
		return errors.New("plugin confirmation window unavailable")
	}
	w.OnReadyToShow(func() {
		if focus {
			w.Show()
		} else {
			w.ShowInactive()
		}
	})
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

// Decided tells every window what the user decided and closes the
// confirmation window.
func (p pluginApproval) Decided(finished control.PluginApprovalFinished) {
	if err := host.PluginApprovalFinished.Broadcast(finished); err != nil {
		log.Printf("astrlink: unable to announce a plugin confirmation: %v", err)
	}
	state := &p.a.pluginPresentation
	state.Lock()
	defer state.Unlock()
	shell.CloseNotification(pluginNotificationID(finished.ID))
	// Applying a granted change can take time. A newer one may already
	// own the same window by the time the earlier decision returns.
	if p.a.currentPluginApproval() != nil || (state.presentedID != "" && finished.ID != "" && state.presentedID != finished.ID) {
		return
	}
	state.replace("", "")
	p.a.badges.setPlugin(0)
	if w := windowByLabel(control.PluginApprovalLabel); w != nil {
		w.Close()
	}
}
