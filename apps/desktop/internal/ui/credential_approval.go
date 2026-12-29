package ui

import (
	"context"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/credentialapproval"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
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
	returnTo     atomic.Int64 // cleared permanently when the user switches away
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
	if a.tray != nil {
		var expiresAt *time.Time
		if request.Expires > 0 {
			t := time.UnixMilli(request.Expires)
			expiresAt = &t
		}
		kind := ""
		if request.Input != nil {
			kind = request.Input.Kind
		}
		a.tray.setCredentialPending(&traypanel.PendingCredential{
			ID: request.ID, Agent: request.Agent, Host: request.Host, Kind: kind, Scheme: request.Scheme, ExpiresAt: expiresAt,
		})
	}
	// A late dismissal must not clear the badge of a subsequent app.
	owner := shell.Current()
	context.AfterFunc(ctx, func() { owner.Enqueue(s.finish) })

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
		if s.a.tray != nil {
			s.a.tray.setCredentialPending(nil)
		}
	}
	shell.CloseNotification(s.label)
	if s.window == nil || s.window.IsClosing() {
		return
	}
	// The panel normally leaves the other app active. Keep the handoff
	// for system activation (e.g. a notification) and stock NSGo windows.
	if current && s.window.IsFocused() {
		if pid := int(s.returnTo.Swap(0)); pid > 0 && s.a.returnForeground(s.window, pid) {
			s.window.CloseAfterBlur(popoverHandoffTimeout)
			return
		}
	}
	s.window.Close()
}

// FocusCredentialApproval brings the active native privacy input window to
// front when triggered explicitly by the operator from the tray or main UI.
func (a *App) FocusCredentialApproval() {
	shell.Enqueue(func() {
		s := a.credentialApproval
		if s == nil || s.ctx.Err() != nil {
			return
		}
		s.cancelNotice()
		shell.CloseNotification(s.label)
		s.show(true)
	})
}

func (a *App) denyCurrentCredentialApproval() {
	shell.Enqueue(func() {
		s := a.credentialApproval
		if s == nil || s.ctx.Err() != nil {
			return
		}
		s.cancelNotice()
		shell.CloseNotification(s.label)
		if s.review.Dismiss != nil {
			s.review.Dismiss()
		}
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
	if request.IsProcess() || request.Method != "" {
		// Keep the command, highlighted destinations and decision controls together
		// on a laptop while leaving space for native window chrome.
		height := 720
		if request.IsProcess() && len(request.Fields) == 1 && !request.Input.FilteredOutput {
			height = 560
		}
		return 560, height
	}
	height := 396
	if request.Input != nil {
		height += 80
	} else if request.Agent == "" {
		height += 64
	}
	if request.SwitchAccount && request.Session != "" {
		height += 54
	}
	if request.Scheme == "basic" {
		height += 68
	}
	if request.Scheme == "fields" {
		height -= 72
	}
	height += len(request.Fields) * 76
	if request.Session != "" {
		height += 48
	}
	for _, src := range request.Sources {
		if src != "manual" && src != "onepassword" && src != "keychain" {
			height += 28
			break
		}
	}
	return 496, min(620, max(400, height))
}

func (s *credentialSession) show(focus bool) {
	if s.window == nil {
		width, height := credentialBaseSize(s.request)
		if s.request.IsProcess() || s.request.Method != "" {
			if work := shell.PrimaryDisplay().WorkArea; work.Width > 0 && work.Height > 0 {
				width = min(width, max(380, work.Width-32))
				height = min(height, max(360, work.Height-64))
			}
		}
		s.window = shell.NewNativeWindow(s.label, shell.NativeWindowOptions{
			Title: prefs.T(s.a.locale(), "host.window.credentialApproval"),
			Width: width, Height: height, MinWidth: 380, MinHeight: 360,
			AlwaysOnTop: true, Resizable: true, NonactivatingPanel: true,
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
