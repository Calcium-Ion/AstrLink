package shell

import (
	"errors"
	"log"
	"runtime"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

type WindowOptions struct {
	Title, Preload                           string
	X, Y, Width, Height, MinWidth, MinHeight int
	Positioned, Main, AlwaysOnTop            bool
	ReadyTimeout                             time.Duration
}

type surfaceOptions struct {
	WindowOptions
	Panel, NoActivate, Transparent bool
	Tray                           *Tray
	Gap                            int
}

type windowState struct {
	focused, maximized, fullscreen, minimized, visible bool
	size                                               core.Size
}

func NewWindow(label string, o WindowOptions) *Surface {
	return newSurface(label, surfaceOptions{WindowOptions: o}, nil)
}

func newSurface(label string, o surfaceOptions, native *nativeSurface) *Surface {
	a := Current()
	if a == nil {
		return nil
	}
	var s *Surface
	err := a.Do(a.ctx, func() error {
		if existing := a.windows[label]; existing != nil {
			if existing.native == (native != nil) && existing.options.Panel == o.Panel &&
				existing.options.NoActivate == o.NoActivate {
				s = existing
			}
			return nil
		}
		if native != nil && native.mount == nil {
			return errors.New("missing native surface mount")
		}
		a.nextID++
		s = &Surface{
			ID: a.nextID, Label: label, app: a, options: o, native: native != nil,
			frame: Rectangle{o.X, o.Y, o.Width, o.Height},
		}
		frame := s.frame.frame(o.Positioned)
		if native != nil {
			s.fitContent = native.fitContent
			s.window = native.open(a.scope, s)
		} else {
			s.window = desktop.OpenWindow(a.scope, desktop.WindowOptions{
				Title: o.Title, Width: frame.Width, Height: frame.Height, Frame: frame,
				Hidden: true, TitleBar: desktop.TitleBarHidden,
				Constraints: desktop.WindowConstraints{MinWidth: core.Points(o.MinWidth), MinHeight: core.Points(o.MinHeight)},
			}, nil)
		}
		if s.window == nil {
			s = nil
			return errors.New("native window unavailable")
		}
		a.windows[label] = s
		if o.Main {
			desktop.SetMainWindow(a.scope, s.window)
		}
		// The window's own scope is already disposing when NSGo delivers
		// OnClose. A sibling scope lives through that callback and no longer.
		s.listeners = a.scope.Child()
		s.listeners.Run(func() {
			s.window.OnClose(s.listeners, s.dispose)
			s.window.OnClosing(s.listeners, func(c *desktop.WindowClosing) {
				if s.interceptClose() {
					c.Cancel()
					return
				}
				if s.native && o.Panel && !c.Canceled() {
					// NSGo discards uncommitted window commands on disposal.
					// Always cancel platform closes so a second request before the
					// commit cannot dispose the window ahead of WindowPointerNone;
					// the single deferred Window.Close bypasses OnClosing after commit.
					c.Cancel()
					s.releasePanelInput()
					if !s.closeScheduled.Swap(true) {
						cx := s.window.Scope()
						cx.Post(func() { cx.Post(s.window.Close) })
					}
				}
			})
		})
		s.window.Mount(func(cx *core.Scope) core.Node {
			if !s.native {
				desktop.SetWindowControls(cx, desktop.WindowControls{Hidden: runtime.GOOS != "darwin"})
			}
			if o.AlwaysOnTop {
				desktop.SetWindowLevel(cx, desktop.WindowLevelFloating)
			}
			if o.NoActivate {
				desktop.SetWindowShadow(cx, false)
				desktop.SetSkipTaskbar(cx, true)
				desktop.SetWindowWorkspaces(cx, desktop.WindowWorkspacesAll)
			}
			cx.Effect(func() { s.observe(cx) })
			if s.native {
				if o.NoActivate {
					cx.Cleanup(s.releasePanelInput)
					s.watchOverlay(cx)
				}
				s.window.OnPlacementError(cx, s.placementFailed)
				root := native.mount(cx, s.enqueue)
				if s.fitContent {
					return core.View{OnLayout: s.onFit, Children: []core.Node{root}}
				}
				return root
			}
			s.view = &core.Ref{}
			return s.mount(cx)
		})
		if o.Main && a.badgeCount > 0 {
			a.setBadge(s.window.Scope(), a.badgeCount)
		}
		return nil
	})
	if err != nil && a.ctx.Err() == nil {
		log.Printf("astrlink: open %s: %v", label, err)
	}
	return s
}

// OnLayout runs before NSGo publishes the fitted size to Env.Window.
// Even a post from Mount can run before the surface is attached.
func (s *Surface) onFit(b core.Bounds) {
	previous := s.frame
	s.fitted, s.fittedSize = true, b.Size
	s.frame.Width, s.frame.Height = points(b.Size.Width), points(b.Size.Height)
	if t := s.options.Tray; t != nil {
		if s.pendingUnanchoredShow {
			s.pendingUnanchoredShow = false
			t.present(s)
		} else if s.state.visible && !t.hasAnchor() && (previous.Width != s.frame.Width || previous.Height != s.frame.Height) {
			t.place(s, false)
		}
	}
}

func (s *Surface) contentSize() core.Size {
	if s.fittedSize.Width > 0 && s.fittedSize.Height > 0 {
		return s.fittedSize
	}
	return s.state.size
}

func (s *Surface) observe(cx *core.Scope) {
	old := s.state
	s.state = windowState{
		focused:   s.window.Focused(),
		maximized: desktop.Maximized(cx), fullscreen: desktop.FullScreen(cx),
		minimized: desktop.Minimized(cx), visible: s.window.Visible(), size: cx.Env().Window(),
	}
	if old.focused != s.state.focused && s.page != nil && s.page.ready {
		_ = s.app.router.Emit(s.page.caller, bridge.EventWindowFocus, s.state.focused)
	}
	previous := s.frame
	frame := s.window.Frame()
	if !s.pendingBounds && frame.Width > 0 && frame.Height > 0 {
		s.frame.X, s.frame.Y = points(frame.X), points(frame.Y)
		if !s.fitContent {
			s.frame.Width, s.frame.Height = points(frame.Width), points(frame.Height)
		}
	}
	if s.fitContent {
		// GTK may still report the fit ceiling after the content has shrunk.
		size := s.contentSize()
		s.frame.Width, s.frame.Height = points(size.Width), points(size.Height)
	}
	frameResized := previous.Width != s.frame.Width || previous.Height != s.frame.Height
	resized := frameResized || old.size != s.state.size || old.maximized != s.state.maximized || old.fullscreen != s.state.fullscreen
	if resized && s.page != nil && s.page.ready {
		s.page.coalesce(bridge.EventWindowResized, struct{}{})
	}
	if old.visible && !s.state.visible {
		if s.onHidden != nil {
			s.enqueue(s.onHidden)
		} else if s.options.Tray != nil && s.onClosing != nil {
			s.app.callbacks.add(s.onClosing)
		}
	}
}

func (s *Surface) interceptClose() bool {
	if s.onClosing == nil || s.IsDestroyed() {
		return false
	}
	s.app.callbacks.add(s.onClosing)
	return true
}

func (s *Surface) OnClosing(fn func()) { s.do(func() { s.onClosing = fn }) }

func (s *Surface) OnClosed(fn func()) { s.do(func() { s.onClosed = fn }) }

func (s *Surface) present(fn func()) {
	s.do(func() {
		if s.native && s.options.NoActivate && !desktop.Transparent(s.window.Scope()) {
			return
		}
		s.foreground = !s.options.NoActivate
		if !s.native && s.failIfUnavailable() {
			return
		}
		if s.pendingBounds {
			s.pendingBounds = false
			s.window.SetFrame(s.frame.frame(true))
		}
		fn()
	})
}

func (s *Surface) Show() {
	s.present(func() {
		if t := s.options.Tray; t != nil {
			t.present(s)
			return
		}
		s.window.Show()
		if !s.native {
			s.window.Focus()
		}
	})
}

func (s *Surface) ShowInactive() { s.present(func() { showInactive(s.window, s.options.Panel) }) }

func (s *Surface) Hide() {
	s.do(func() {
		s.cancelDeadline()
		s.ready = nil
		s.pendingUnanchoredShow = false
		s.presentGen++
		s.foreground = false
		s.failureQueued = false
		// Hiding the HWND alone leaves WebView2's transparent window over
		// the desktop, intercepting clicks. Minimize first to move both offscreen.
		if s.options.Main && s.app.scope.Env().OS() == core.OSWindows && s.window.Visible() && !s.state.minimized {
			desktop.MinimizeWindow(s.window.Scope())
		}
		// Explicit hides already run the tray controller's closing policy.
		if s.onHidden == nil {
			s.state.visible = false
		}
		s.window.Hide()
	})
}

func (s *Surface) Focus() { s.present(func() { s.window.Focus() }) }

// CloseAfterBlur lets an in-flight foreground change finish before the
// key window goes away. Both callbacks expire with this surface.
func (s *Surface) CloseAfterBlur(timeout time.Duration) {
	s.do(func() {
		cx := s.window.Scope()
		cx.Run(func() {
			cx.AfterFunc(timeout, s.window.Close)
			cx.Effect(func() {
				if !s.window.Focused() {
					cx.Post(s.window.Close)
				}
			})
		})
	})
}

// Close and Destroy permanently dispose a window. Only user actions run the policy.
func (s *Surface) Close() { s.Destroy() }

func (s *Surface) Destroy() {
	if s != nil && s.native && s.options.Panel {
		s.do(s.releasePanelInput)
	}
	s.do(func() {
		s.pendingUnanchoredShow = false
		s.window.Close()
	})
}

func (s *Surface) Minimize() { s.do(func() { desktop.MinimizeWindow(s.window.Scope()) }) }

func (s *Surface) Maximize() { s.do(func() { desktop.SetMaximized(s.window.Scope(), true) }) }

func (s *Surface) SetAlwaysOnTop(on bool) {
	s.do(func() {
		level := desktop.WindowLevelNormal
		if on {
			level = desktop.WindowLevelFloating
		}
		desktop.SetWindowLevel(s.window.Scope(), level)
	})
}

func (s *Surface) SetTitle(title string) { s.do(func() { desktop.SetTitle(s.window.Scope(), title) }) }

func (s *Surface) snapshot() (v windowState) {
	s.do(func() { v = s.state; v.visible = s.window.Visible(); v.focused = s.window.Focused() })
	return
}

func (s *Surface) IsFocused() bool { return s.snapshot().focused }

func (s *Surface) IsVisible() bool { return s.snapshot().visible }

func (s *Surface) IsFullScreen() bool { return s.snapshot().fullscreen }

func (s *Surface) IsMinimized() bool { return s.snapshot().minimized }

func (s *Surface) IsMaximized() bool { return s.snapshot().maximized }

func (s *Surface) Bounds() (r Rectangle) { s.do(func() { r = s.frame }); return }

func (s *Surface) SetMinimumSize(w, h int) {
	s.do(func() {
		desktop.SetWindowConstraints(s.window.Scope(), desktop.WindowConstraints{MinWidth: core.Points(w), MinHeight: core.Points(h)})
	})
}

func (s *Surface) SetBounds(r Rectangle) {
	s.do(func() {
		s.frame = r
		// NSGo on Windows may process the first batch during title bar
		// setup, then re-center at the creation size. Send the main frame
		// in the same batch as its first Show or Focus instead.
		if s.options.Main && !s.shown && !s.window.Visible() && s.app.scope.Env().OS() == core.OSWindows {
			s.pendingBounds = true
			return
		}
		s.pendingBounds = false
		s.window.SetFrame(r.frame(true))
	})
}

func capabilities() (c desktop.WindowCapabilities) {
	a := Current()
	if a != nil {
		_ = a.Do(a.ctx, func() error { c = desktop.Capabilities(a.scope); return nil })
	}
	return
}

// CanNativeOverlay checks desktop placement and compositing.
func CanNativeOverlay() bool {
	c := capabilities()
	return c.Place && c.Transparent
}
