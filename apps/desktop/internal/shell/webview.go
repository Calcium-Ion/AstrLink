package shell

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/nativeui"
)

func Preload(label string) string {
	name, _ := json.Marshal(label)
	return "window.__ASTRLINK_NATIVE__ = true;\nwindow.__ASTRLINK_WINDOW_LABEL__ = " + string(name) + ";\n"
}

func (s *Surface) mount(cx *core.Scope) core.Node {
	a := s.app
	origin := a.profile.FrontendOrigin()
	if origin == buildinfo.AppOrigin {
		if err := cx.ServeSchemeRequest(buildinfo.AppScheme, a.asset); err != nil {
			log.Printf("astrlink: register app assets: %v", err)
			s.fatalInit = true
			return nil
		}
	}
	cx.ProvideAccess(pageAccess{origin})
	if s.options.NoActivate && a.scope.Env().OS() == core.OSLinux {
		onWebCreated(s.view, cx, func() {
			s.webCreated = true
			s.signalReady()
		})
	}
	// NSGo can restrict network navigation by hostname only. Keep the exact
	// scheme and port check on both sides of the preload/IPC boundary.
	quoted, _ := json.Marshal(origin)
	script := s.options.Preload
	if prefix := Preload(s.Label); !strings.HasPrefix(script, prefix) {
		script = prefix + script
	}
	script = `if (window === window.top && location.protocol + "//" + location.host === ` + string(quoted) + ") {\n" + script + "\n}"
	view := core.WebView{
		TestID:                          "desktop-page",
		Ref:                             s.view,
		Source:                          core.WebSrc(a.profile.FrontendURL("/")),
		Style:                           core.Style{FlexGrow: 1},
		InjectedJavaScriptBeforeContent: script,
		MessageOrigins:                  []string{origin},
		OnMessageFrom:                   s.receive,
		OnLoadStart: func(core.WebNavigation) {
			setDragRegions(s.view, nil)
			s.attach()
		},
		OnError: s.webError,
	}
	if !s.options.Transparent {
		// Paint the theme-matched page backdrop on opaque windows so Windows
		// DXGI_SCALING_NONE swap-chain edges and WebView2/WebKit defaults match
		// light and dark themes during resize and initial load (#176).
		view.StyleFunc = func() core.Style {
			return core.Style{
				FlexGrow:   1,
				Background: webViewBackground(cx.Dark()),
			}
		}
	}
	return view
}

func webViewBackground(dark bool) core.Color {
	return nativeui.Theme(dark).Background
}

func (s *Surface) receive(m core.WebMessage) {
	if s.IsDestroyed() || m.Origin != s.app.profile.FrontendOrigin() {
		return
	}
	if s.page == nil {
		s.attach()
	}
	if s.page != nil {
		s.app.router.Receive(s.page, m.Data)
	}
}

// OnReady is called by the router only after it has pinned the document.
// Return to the graph before emitting events back through the router.
func (e *endpoint) OnReady(document string) {
	if document == "" || e.ctx.Err() != nil {
		return
	}
	s := e.surface
	s.app.Post(func() {
		if s.page != e || e.ready || e.ctx.Err() != nil {
			return
		}
		e.ready = true
		s.signalReady()
		_ = s.app.router.Emit(e.caller, bridge.EventWindowFocus, s.focused())
		_ = s.app.router.Emit(e.caller, bridge.EventWindowResized, struct{}{})
	})
}

func (s *Surface) isFatalWebViewInitError(err error) bool {
	// Packaged backends wrap ErrUnsupported for a permanently unavailable
	// runtime or controller, including a controller recreated after a crash.
	if errors.Is(err, errors.ErrUnsupported) {
		return true
	}
	// Stock NSGo's WebView2 startFailed supplies the underlying error
	// before LoadStart. Navigation failures have a domain and can reload.
	var failure *core.WebError
	return s.epoch == 0 && s.app.scope.Env().OS() == core.OSWindows &&
		errors.As(err, &failure) && failure.Err != nil && failure.Domain == ""
}

func (s *Surface) webError(err error) {
	if s.IsDestroyed() || errors.Is(err, context.Canceled) || errors.Is(err, core.ErrWebPageLeft) {
		return
	}
	switch {
	case errors.Is(err, core.ErrWebProcessGone):
		// NSGo attempts recovery once. Retire calls and input immediately.
		s.detach()
		log.Printf("astrlink: WebView renderer exited in %s", s.Label)
	case s.isFatalWebViewInitError(err):
		s.fatalInit = true
		log.Printf("astrlink: WebView unavailable in %s", s.Label)
	default:
		// Do not log the failing page's URL.
		log.Printf("astrlink: WebView initialization or navigation failed in %s (epoch %d)", s.Label, s.epoch)
	}
	s.loadFailed = true
	s.signalReady()
}

func (s *Surface) cancelDeadline() {
	if s.stopDeadline != nil {
		s.stopDeadline()
		s.stopDeadline = nil
	}
}

func (s *Surface) waitForReady() {
	if s.stopDeadline != nil || s.options.NoActivate {
		return
	}
	timeout := s.options.ReadyTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	epoch := s.epoch
	s.listeners.Run(func() {
		s.stopDeadline = s.listeners.AfterFunc(timeout, func() {
			if s.IsDestroyed() || s.epoch != epoch || s.ready == nil {
				return
			}
			log.Printf("astrlink: %s WebView did not signal ready within %s (epoch %d), showing window for recovery", s.Label, timeout, epoch)
			s.loadFailed = true
			s.signalReady()
		})
	})
}

func (s *Surface) failMainWindow() {
	log.Printf("astrlink: cannot create main WebView, quitting")
	ctx, cancel := context.WithTimeout(s.app.ctx, 2*time.Second)
	defer cancel()
	if err := Notify(ctx, NotificationOptions{Title: s.app.profile.ProductName, Body: "Cannot initialize the desktop WebView."}); err != nil {
		log.Printf("astrlink: WebView failure notification: %v", err)
	}
	Quit()
}

// A deadline can reveal the main window before the controller fails. Also
// check explicit Show/Focus requests after a silent login launch.
func (s *Surface) failIfUnavailable() bool {
	if !s.fatalInit || !s.options.Main {
		return false
	}
	if !s.failureQueued {
		gen := s.presentGen
		s.failureQueued = true
		s.cancelDeadline()
		s.ready = nil
		s.app.callbacks.add(func() {
			// A close-to-tray callback ahead of us may have hidden the
			// window. A later reopen owns its own failure notification.
			var stillForeground bool
			_ = s.app.Do(s.app.ctx, func() error {
				stillForeground = !s.IsDestroyed() && s.fatalInit && s.presentGen == gen &&
					(s.foreground || s.window.Visible())
				if !stillForeground && s.presentGen == gen {
					s.failureQueued = false
				}
				return nil
			})
			if stillForeground {
				s.failMainWindow()
			}
		})
	}
	return true
}

func (s *Surface) closeFailedOverlay() bool {
	if !s.fatalInit || !s.options.NoActivate {
		return false
	}
	// Never present an always-on-top error placeholder. Detach while the
	// panel still has a scope so it becomes click-through before OnClose.
	s.detachForClose()
	s.window.Close()
	return true
}

func (s *Surface) signalReady() {
	if s.IsDestroyed() || s.closeFailedOverlay() {
		return
	}
	if (s.foreground || s.window.Visible()) && s.failIfUnavailable() {
		return
	}
	if s.shown || s.ready == nil {
		return
	}
	// WebKitGTK defers first navigation until the widget is mapped.
	// Hidden login launches never request presentation or arm a deadline.
	mappedFirst := s.app.scope.Env().OS() == core.OSLinux
	if mappedFirst && s.options.NoActivate && !s.webCreated {
		// Without a native widget, mapping the panel could reveal
		// WebKitGTK's error placeholder above every other window.
		return
	}
	recoverVisible := s.loadFailed && !s.options.NoActivate
	if !s.fatalInit && !mappedFirst && !recoverVisible && (s.page == nil || !s.page.ready) {
		s.waitForReady()
		return
	}
	s.cancelDeadline()
	s.shown = true
	fn := s.ready
	s.ready = nil
	s.app.callbacks.add(func() {
		if !s.IsDestroyed() {
			fn()
		}
	})
}

func (s *Surface) OnReadyToShow(fn func()) {
	s.do(func() {
		if s.native {
			s.enqueue(fn)
			return
		}
		if !s.shown {
			s.ready = fn
			// A foreground launch can fail before the first Show or Focus.
			s.foreground = fn != nil && !s.options.NoActivate
			s.signalReady()
		}
	})
}

// ReloadAll is called from the dev supervisor worker.
func ReloadAll() bool {
	a := Current()
	if a == nil {
		return false
	}
	reloaded := false
	_ = a.Do(a.ctx, func() error {
		for _, s := range a.windows {
			if s.view == nil {
				continue
			}
			s.detach()
			s.loadFailed = false
			s.signalReady()
			s.view.Reload()
			reloaded = true
		}
		return nil
	})
	return reloaded
}
