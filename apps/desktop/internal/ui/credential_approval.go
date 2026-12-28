package ui

import (
	"context"
	"log"
	"os"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/credentialapproval"
)

// The same opaque, host-generated ID routes both the window and its notice.
// A late press, reply or close must never reach a replacement request.
const CredentialApprovalPrefix = "credential-approval-"

type credentialSession struct {
	a            *App
	ctx          context.Context
	label        string
	request      credentialbroker.BrokerApproval
	review       credentialbroker.Review
	cancelNotice context.CancelFunc
	window       *shell.Surface
	returnTo     int // set during the initial mount, before NewNativeWindow returns
}

// PresentCredentialApproval runs on the broker's request worker. Serialize the
// window lifecycle with notification presses on the shell callback worker.
func (a *App) PresentCredentialApproval(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review) {
	shell.Enqueue(func() {
		a.presentCredentialApproval(ctx, request, review, shell.CanShowInactive())
	})
}

func (a *App) presentCredentialApproval(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review, inactive bool) {
	if ctx.Err() != nil {
		return
	}
	label := CredentialApprovalPrefix + request.ID
	notice, cancel := context.WithCancel(ctx)
	s := &credentialSession{a: a, ctx: ctx, label: label, request: request, review: review, cancelNotice: cancel}
	// The broker admits one request at a time. Its previous context may
	// have ended before that request's cleanup reached this worker.
	a.credentialApproval = s
	a.badges.setCredential(1)
	context.AfterFunc(ctx, func() { shell.Enqueue(s.finish) })

	// On Wayland, wait for an explicit notification press before even
	// creating the surface. A new review never requests keyboard focus.
	if inactive {
		s.show(false)
	}
	if ctx.Err() != nil {
		return
	}
	locale := a.locale()
	go func() {
		err := a.notifyApproval(notice, shell.NotificationOptions{
			ID: label, CloseOnShutdown: true,
			Title:   prefs.T(locale, "host.credentialApproval.notificationTitle"),
			Body:    prefs.T(locale, "host.credentialApproval.notificationBody"),
			Actions: []shell.NotificationAction{reviewAction(locale)},
		})
		if notice.Err() != nil {
			// Native delivery may have completed after cancellation.
			shell.CloseNotification(label)
		} else if err != nil {
			log.Printf("astrlink: credential approval notification: %v", err)
		}
	}()
}

func (s *credentialSession) finish() {
	current := s.a.credentialApproval == s
	if current {
		s.a.credentialApproval = nil
		s.a.badges.setCredential(0)
	}
	shell.CloseNotification(s.label)
	if s.window == nil || s.window.IsClosing() {
		return
	}
	// Closing the key window while AstrLink is active can raise the
	// main window. A superseded review must never move the focus.
	if current && s.returnTo > 0 && s.window.IsFocused() && s.a.returnForeground(s.window, s.returnTo) {
		s.window.CloseAfterBlur(popoverHandoffTimeout)
		return
	}
	s.window.Close()
}

func (a *App) openCredentialApproval(label string) {
	s := a.credentialApproval
	if s == nil || s.label != label || s.ctx.Err() != nil {
		return
	}
	s.cancelNotice()
	shell.CloseNotification(label)
	s.show(true)
}

func (s *credentialSession) show(focus bool) {
	if s.window == nil {
		s.window = shell.NewNativeWindow(s.label, shell.NativeWindowOptions{
			Title: prefs.T(s.a.locale(), "host.window.credentialApproval"),
			Width: 496, Height: 540, MinWidth: 380, MinHeight: 360,
			AlwaysOnTop: true, Resizable: true,
		}, s.mount)
		if s.window == nil {
			s.review.Dismiss()
			return
		}
	}
	if s.ctx.Err() != nil || s.window.IsClosing() {
		return
	}
	if focus {
		s.window.Focus()
	} else {
		s.window.ShowInactive()
	}
}

func returnApprovalForeground(w *shell.Surface, pid int) (handed bool) {
	// Recheck on the AppKit thread in case another window became key
	// between the graph's focus report and this callback.
	w.WithNativeWindow(func(object uintptr) {
		handed = darwin.IsKeyWindow(object) && darwin.ReturnForeground(pid)
	})
	return handed
}

func (s *credentialSession) mount(cx *core.Scope, _ func(func())) core.Node {
	// Mount runs before the first show. A notification can later focus
	// this same window, even after AstrLink has become active.
	if cx.Env().OS() == core.OSMacOS {
		if pid := desktop.FrontmostApp(cx).PID; pid > 0 && pid != os.Getpid() {
			s.returnTo = pid
			// Cancel the review immediately on the graph. Its completion
			// will return focus before disposing the native window.
			desktop.CurrentWindow(cx).OnClosing(cx, func(c *desktop.WindowClosing) {
				c.Cancel()
				s.review.Dismiss()
			})
		}
	}
	// Cancel on graph disposal, before any delayed close callback.
	cx.Cleanup(s.review.Dismiss)
	var update func(prefs.Preferences)
	cx.Cleanup(s.a.subscribeApprovalUpdates(func(pref prefs.Preferences) {
		cx.Post(func() {
			desktop.SetTitle(cx, prefs.T(pref.Locale, "host.window.credentialApproval"))
			update(pref)
		})
	}, nil))
	return credentialapproval.Mount(cx, s.request, s.review, s.a.prefs(), func(apply func(prefs.Preferences)) {
		update = apply
	})
}
