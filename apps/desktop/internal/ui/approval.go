package ui

import (
	"context"
	"log"
	"sync"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// Approving an agent's request to read raw content happens only in a small
// window of its own: it opens by itself when a request arrives, without
// taking the keyboard, so no keystroke meant for another window approves
// anything, and every approval asks for Touch ID or the raw password. It
// floats above other windows only while a request waits. Closing it
// decides nothing and ends no grant; a pending request waits until it
// expires, and the tray opens the window again.

// ApprovalLabel is the approval window's label
// (RAW_ACCESS_APPROVAL_LABEL in the frontend).
const ApprovalLabel = raw.ApprovalLabel

const (
	approvalWidth     = 440
	approvalHeight    = 620
	approvalMinWidth  = 380
	approvalMinHeight = 460
)

// approvalOpening keeps two requests from building two windows.
var approvalOpening struct {
	sync.Mutex
	building bool
}

// On Wayland the notification is the only way to present a new request
// without taking focus. The same ID also makes ordinary notices actionable.
func (a *App) presentRawApproval(ctx context.Context, canShowInactive bool) {
	if canShowInactive {
		a.openApproval(false)
	}
	locale := a.locale()
	err := shell.Notify(ctx, shell.NotificationOptions{
		ID:    ApprovalLabel,
		Title: prefs.T(locale, "host.rawAccess.notificationTitle"),
		Body:  prefs.T(locale, "host.rawAccess.notificationBody"),
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("astrlink: pending raw access notification: %v", err)
	}
}

// openApproval opens the approval window. One opened for a new request
// does not take the keyboard; the tray asks for focus because the
// operator clicked it.
func (a *App) openApproval(focus bool) {
	approvalOpening.Lock()
	if approvalOpening.building {
		approvalOpening.Unlock()
		return
	}
	existing := windowByLabel(ApprovalLabel)
	approvalOpening.building = existing == nil
	approvalOpening.Unlock()
	if existing != nil {
		// An open window already lists the new request; showing it again
		// would make it the key window.
		if focus {
			bringToFront(existing)
		}
		return
	}
	defer func() {
		approvalOpening.Lock()
		approvalOpening.building = false
		approvalOpening.Unlock()
	}()
	view := a.tray.view()
	options := shell.WindowOptions{
		Title:     prefs.T(a.locale(), "host.window.rawAccessApproval"),
		Width:     approvalWidth,
		Height:    approvalHeight,
		MinWidth:  approvalMinWidth,
		MinHeight: approvalMinHeight,
		// The main window may be in the tray; a request must still be
		// seen above whatever the operator works in.
		AlwaysOnTop: view.PendingRawAccess > 0,
		Preload:     a.h.PreloadScript(ApprovalLabel),
	}

	w := shell.NewWindow(ApprovalLabel, options)
	if w == nil {
		return
	}
	w.OnReadyToShow(func() {
		if focus {
			w.Show()
		} else {
			w.ShowInactive()
		}
	})
}

// setApprovalFloating floats the approval window while a request waits,
// including one left open from the tray; once none is left, other windows
// cover it again.
func (a *App) setApprovalFloating(floating bool) {
	if w := windowByLabel(ApprovalLabel); w != nil {
		w.SetAlwaysOnTop(floating)
	}
}

// A Wayland compositor or an unpatched Linux host can activate a newly
// presented window. Require an intentional click before showing it.
func announceInactiveApproval(focus bool, label, title string) bool {
	if focus || shell.CanShowInactive() {
		return false
	}
	go func() {
		if err := shell.Notify(shell.Context(), shell.NotificationOptions{ID: label, Title: title}); err != nil {
			log.Printf("astrlink: pending approval notification: %v", err)
		}
	}()
	return true
}
