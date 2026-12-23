package shell

import (
	"errors"
	"log"
	"runtime"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

// All windows open hidden. A panel is either an anchored popover or a
// nonactivating overlay. Ordinary windows have a WebView title bar.
type WindowOptions struct {
	Title, Preload                           string
	X, Y, Width, Height, MinWidth, MinHeight int
	Positioned, Main, AlwaysOnTop            bool
	Panel, NoActivate, Transparent           bool
	Tray                                     *Tray
	Gap                                      int
}

type windowState struct {
	focused, maximized, fullscreen, minimized, visible bool
	size                                               core.Size
}

func NewWindow(label string, o WindowOptions) *Surface {
	a := Current()
	if a == nil {
		return nil
	}
	var s *Surface
	err := a.Do(a.ctx, func() error {
		if existing := a.windows[label]; existing != nil {
			s = existing
			return nil
		}
		a.nextID++
		s = &Surface{ID: a.nextID, Label: label, app: a, options: o, view: &core.Ref{}, frame: Rectangle{o.X, o.Y, o.Width, o.Height}}
		frame := s.frame.frame(o.Positioned)
		if o.Panel {
			opts := desktop.PanelOptions{
				Width: frame.Width, Height: frame.Height, Frame: frame,
				Transparent: o.Transparent, NoActivate: o.NoActivate,
				NoAnimation: o.NoActivate, HideOnBlur: o.Tray != nil,
			}
			if o.NoActivate {
				opts.PointerEvents = desktop.WindowPointerNone
			}
			s.window = desktop.OpenPanel(a.scope, opts, nil)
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
		s.window.OnClose(a.scope, s.dispose)
		s.window.OnClosing(a.scope, func(c *desktop.WindowClosing) {
			if s.onClosing != nil && a.ctx.Err() == nil {
				c.Cancel()
				a.callbacks.add(s.onClosing)
			}
		})
		s.window.Mount(func(cx *core.Scope) core.Node {
			if !o.Panel {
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
			return s.mount(cx)
		})
		if o.Transparent {
			transparent(s.view)
		}
		return nil
	})
	if err != nil && a.ctx.Err() == nil {
		log.Printf("astrlink: open %s: %v", label, err)
	}
	return s
}

func (s *Surface) observe(cx *core.Scope) {
	old := s.state
	s.state = windowState{
		focused:   cx.Env().Lifecycle() == core.LifecycleActive,
		maximized: desktop.Maximized(cx), fullscreen: desktop.FullScreen(cx),
		minimized: desktop.Minimized(cx), visible: s.window.Visible(), size: cx.Env().Window(),
	}
	frame := s.window.Frame()
	resized := old.size != s.state.size || old.maximized != s.state.maximized || old.fullscreen != s.state.fullscreen
	if frame.Width > 0 && frame.Height > 0 {
		r := Rectangle{points(frame.X), points(frame.Y), points(frame.Width), points(frame.Height)}
		resized = resized || s.frame.Width != r.Width || s.frame.Height != r.Height
		s.frame = r
	}
	if s.page != nil && s.page.ready {
		if old.focused != s.state.focused {
			_ = s.app.router.Emit(s.page.caller, bridge.EventWindowFocus, s.state.focused)
		}
		if resized {
			s.page.coalesce(bridge.EventWindowResized, struct{}{})
		}
	}
	if s.options.Tray != nil && old.visible && !s.state.visible && s.onClosing != nil {
		s.app.callbacks.add(s.onClosing)
	}
}

func (s *Surface) OnClosing(fn func()) { s.do(func() { s.onClosing = fn }) }

func (s *Surface) OnClosed(fn func()) { s.do(func() { s.onClosed = fn }) }

func (s *Surface) Show() {
	s.do(func() {
		if t := s.options.Tray; t != nil {
			t.present(s)
			return
		}
		s.window.Show()
		if !s.options.NoActivate {
			s.window.Focus()
		}
	})
}

func (s *Surface) ShowInactive() { s.do(func() { showInactive(s.window, s.options.Panel) }) }

func (s *Surface) Hide() { s.do(func() { s.state.visible = false; s.window.Hide() }) }

func (s *Surface) Focus() { s.do(func() { s.window.Focus() }) }

func (s *Surface) Close() { s.do(func() { desktop.CloseWindow(s.window.Scope()) }) }

func (s *Surface) Destroy()  { s.do(func() { s.window.Close() }) }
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

func (s *Surface) SetIgnoreMouseEvents(ignore bool) {
	s.do(func() {
		events := desktop.WindowPointerAuto
		if ignore {
			events = desktop.WindowPointerNone
		}
		desktop.SetWindowPointerEvents(s.window.Scope(), events)
	})
}

func (s *Surface) snapshot() (v windowState) {
	s.do(func() { v = s.state; v.visible = s.window.Visible() })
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
		s.window.SetFrame(r.frame(true))
	})
}

func (s *Surface) SetContentSize(w, h int) {
	s.do(func() {
		s.frame.Width, s.frame.Height = w, h
		s.window.SetFrame(s.frame.frame(false))
		if t := s.options.Tray; t != nil && s.window.Visible() {
			t.place(s, false)
		}
	})
}

func capabilities() (c desktop.WindowCapabilities) {
	a := Current()
	if a != nil {
		_ = a.Do(a.ctx, func() error { c = desktop.Capabilities(a.scope); return nil })
	}
	return
}

func CanOverlay() bool {
	c := capabilities()
	return c.Place && c.Transparent && supportsTransparency()
}
