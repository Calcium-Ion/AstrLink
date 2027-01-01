package ui

import (
	"context"
	"log"
	"os"
	"sync"
	"sync/atomic"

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
	a *App
	credentialReservation
	stop          context.CancelFunc
	label         string
	request       credentialbroker.BrokerApproval
	review        credentialbroker.Review
	cancelNotice  context.CancelFunc
	window        *shell.Surface
	reportFailure func(error)  // native graph only
	returnTo      atomic.Int64 // cleared permanently when the user switches away
}

// Local admission is synchronous. Window creation, including the Wayland
// inactive-show check, stays on the ordered shell worker.
func (a *App) PresentCredentialApproval(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review) {
	a.reserveCredential(ctx, request, review, false, shell.CanShowInactive)
}

// ReserveRemoteApproval returns a one-shot presentation callback. Until the
// ACK is written the reservation is invisible and cancellation simply frees it.
func (a *App) ReserveRemoteApproval(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review) (func(), bool) {
	return a.reserveCredential(ctx, request, review, true, shell.CanShowInactive)
}

func (a *App) reserveCredential(ctx context.Context, request credentialbroker.BrokerApproval, review credentialbroker.Review, remote bool, inactive func() bool) (func(), bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	owner := shell.Current()
	if owner == nil || shell.Context().Err() != nil {
		if !remote && review.Unavailable != nil {
			review.Unavailable()
		}
		return nil, false
	}
	ctx, stop := context.WithCancel(ctx)
	s := &credentialSession{a: a, label: CredentialApprovalPrefix + request.ID, request: request, review: review, stop: stop}
	s.ctx, s.remote = ctx, remote
	s.present = sync.OnceFunc(func() {
		owner.Enqueue(func() {
			if ctx.Err() == nil {
				s.begin(inactive())
			}
		})
	})
	active, ok := a.credentialSlot.reserve(&s.credentialReservation)
	if !ok {
		stop()
		if !remote && review.Unavailable != nil {
			review.Unavailable()
		}
		return nil, true
	}
	context.AfterFunc(ctx, func() { owner.Enqueue(s.finish) })
	if remote {
		return s.present, false
	}
	if active {
		s.present()
	}
	return nil, false
}

func (s *credentialSession) begin(inactive bool) {
	a, request := s.a, s.request
	notice, cancel := context.WithCancel(s.ctx)
	s.cancelNotice = cancel
	a.credentialApproval = s
	a.badges.setCredential(1)
	if a.tray != nil {
		a.tray.setCredentialPending(pendingCredential(request))
	}
	// On Wayland wait for an explicit press before creating a surface.
	if inactive {
		s.show(false)
	}
	if notice.Err() != nil {
		return
	}
	locale := a.locale()
	title := prefs.T(locale, "host.credentialApproval.notificationTitle")
	body := prefs.T(locale, "host.credentialApproval.notificationBody")
	if request.RemoteDeviceName != "" {
		title = prefs.T(locale, "host.credentialApproval.remoteNotificationTitle", "device", request.RemoteDeviceName)
		body = prefs.T(locale, "host.credentialApproval.remoteNotificationBody")
	}
	go func() {
		err := a.notifyApproval(notice, shell.NotificationOptions{
			ID: s.label, CloseOnShutdown: true, Title: title, Body: body,
			Actions: []shell.NotificationAction{reviewAction(locale)},
		})
		if notice.Err() != nil {
			// Native delivery may have completed after cancellation.
			shell.CloseNotification(s.label)
		} else if err != nil {
			log.Print("astrlink: credential approval notification unavailable")
		}
	}()
}

func (s *credentialSession) finish() {
	owned, next := s.a.credentialSlot.release(&s.credentialReservation)
	if !owned {
		return
	}
	if next != nil {
		defer next.present()
	}
	if s.a.credentialApproval != s {
		return // ACK failed, or canceled before presentation
	}
	s.a.credentialApproval = nil
	s.a.badges.setCredential(0)
	if s.a.tray != nil {
		s.a.tray.setCredentialPending(nil)
	}
	shell.CloseNotification(s.label)
	if s.window == nil || s.window.IsClosing() {
		return
	}
	// The panel normally leaves the other app active. Keep the handoff
	// for system activation (e.g. a notification) and stock NSGo windows.
	if s.window.IsFocused() {
		if pid := int(s.returnTo.Swap(0)); pid > 0 && s.a.returnForeground(s.window, pid) {
			s.window.CloseAfterBlur(popoverHandoffTimeout)
			return
		}
	}
	s.window.Close()
}

func (a *App) FocusCredentialApproval(id string) {
	shell.Enqueue(func() { a.openCredentialApproval(CredentialApprovalPrefix + id) })
}

func (a *App) denyCurrentCredentialApproval(id string) {
	owner := shell.Current()
	owner.Enqueue(func() {
		s := a.credentialApproval
		if s == nil || s.request.ID != id || s.ctx.Err() != nil {
			return
		}
		go func() {
			if err := s.review.Decide(credentialbroker.BrokerAnswer{Source: "deny"}); err != nil {
				// Keep the badge and pending card. Bring up the same review for
				// retry, even if this display was notification-only on Wayland.
				owner.Enqueue(func() {
					if a.credentialApproval != s || s.ctx.Err() != nil {
						return
					}
					s.show(true)
					owner.Post(func() {
						if s.ctx.Err() == nil && s.reportFailure != nil {
							s.reportFailure(err)
						}
					})
				})
			}
		}()
	})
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

func credentialBaseSize(request credentialbroker.BrokerApproval) (int, int) {
	extra := 0
	if request.RemoteDeviceName != "" {
		extra = 152 // fixed identity banner and one-time entry notice
	}
	if request.IsProcess() || request.Method != "" {
		// Keep the command, highlighted destinations and decision controls together
		// on a laptop while leaving space for native window chrome.
		height := 720
		if request.IsProcess() && len(request.Fields) == 1 && !request.OffersFilteredOutput() {
			height = 560
		}
		return 560, height + extra
	}
	height := 396
	if request.Input != nil {
		height += 80
	} else if request.Agent == "" {
		height += 64
	}
	if request.SwitchAccount && (request.Session != "" || request.RemoteDeviceName != "") {
		height += 54
	}
	if request.Scheme == "basic" {
		height += 68
	}
	if request.Scheme == "fields" {
		height -= 72
	}
	height += len(request.Fields) * 76
	if request.AllowRemember {
		height += 48
	}
	for _, src := range request.Sources {
		if src != "manual" && src != "onepassword" && src != "keychain" {
			height += 28
			break
		}
	}
	return 496, min(620, max(400, height)) + extra
}

func (s *credentialSession) unavailable() {
	if s.ctx.Err() == nil {
		s.stop()
		if s.review.Unavailable != nil {
			s.review.Unavailable()
		}
	}
}

func (s *credentialSession) show(focus bool) {
	if s.window == nil {
		width, height := credentialBaseSize(s.request)
		if s.remote || s.request.IsProcess() || s.request.Method != "" {
			if work := shell.PrimaryDisplay().WorkArea; work.Width > 0 && work.Height > 0 {
				width = min(width, max(380, work.Width-32))
				height = min(height, max(360, work.Height-64))
			}
		}
		s.window = s.a.newCredentialWindow(s.label, shell.NativeWindowOptions{
			Title: prefs.T(s.a.locale(), "host.window.credentialApproval"),
			Width: width, Height: height, MinWidth: 380, MinHeight: 360,
			AlwaysOnTop: true, Resizable: true, NonactivatingPanel: true,
		}, s.mount)
		if s.window == nil {
			s.unavailable()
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
			s.returnTo.Store(int64(pid))
			// Inactive presentation may outlive the originating app. Once the
			// user switches, refocusing this review must not resurrect its target.
			var activated bool
			cx.Effect(func() {
				front := desktop.FrontmostApp(cx).PID
				active := cx.Env().Lifecycle() == core.LifecycleActive
				if (front != pid && front != os.Getpid()) || (activated && (!active || front != os.Getpid())) {
					s.returnTo.Store(0)
				}
				if front == os.Getpid() && active {
					activated = true
				}
			})
			shell.OnWindowBlur(cx, func() { s.returnTo.Store(0) })
		}
	}
	// Only explicit user actions dismiss. Close() and graph cleanup can also
	// result from another device answering, an expired request or shutdown.
	review := s.review
	review.Dismiss = func() {
		if s.ctx.Err() == nil {
			s.stop()
			if s.review.Dismiss != nil {
				s.review.Dismiss()
			}
		}
	}
	desktop.CurrentWindow(cx).OnClosing(cx, func(c *desktop.WindowClosing) {
		if s.ctx.Err() != nil {
			return
		}
		if s.returnTo.Load() != 0 {
			c.Cancel()
		}
		review.Dismiss()
	})
	cx.Cleanup(s.unavailable)
	var update func(prefs.Preferences)
	cx.Cleanup(s.a.subscribeApprovalUpdates(func(pref prefs.Preferences) {
		cx.Post(func() {
			desktop.SetTitle(cx, prefs.T(pref.Locale, "host.window.credentialApproval"))
			update(pref)
		})
	}, nil))
	return credentialapproval.Mount(cx, s.request, review, s.a.prefs(), func(apply func(prefs.Preferences), fail func(error)) {
		update, s.reportFailure = apply, fail
	})
}
