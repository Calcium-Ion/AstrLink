package shell

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

// Surface identifies one native window. A new page in the same window gets
// a fresh endpoint and cancellation scope. Mutable state belongs to the graph
// except for the atomic liveness check used by worker and AppKit callbacks.
type Surface struct {
	ID                    uint64
	Label                 string
	app                   *App
	window                *desktop.Window
	listeners             *core.Scope
	view                  *core.Ref
	native, fitContent    bool
	fitted                bool
	fittedSize            core.Size
	pendingUnanchoredShow bool
	options               surfaceOptions
	closing               atomic.Bool
	closeScheduled        atomic.Bool
	closed                atomic.Bool
	epoch                 uint64
	page                  *endpoint
	frame                 Rectangle
	pendingBounds         bool // frame is reserved for the first presentation
	state                 windowState
	ready                 func()
	shown                 bool   // initial OnReadyToShow callback already queued
	foreground            bool   // presentation requested and not since hidden
	presentGen            uint64 // Hide invalidates queued failures for this presentation
	stopDeadline          func() bool
	loadFailed            bool
	fatalInit             bool
	failureQueued         bool
	onClosing, onClosed   func()
	onHidden              func()
	onPlacementError      func(error)
}

type endpoint struct {
	update  *updateProbe
	surface *Surface
	caller  bridge.Caller
	ctx     context.Context
	cancel  context.CancelFunc
	ready   bool
	pending map[string]any
}

func (e *endpoint) Caller() bridge.Caller { return e.caller }

func (e *endpoint) Context() context.Context { return e.ctx }

func (e *endpoint) Send(raw []byte) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	s := e.surface
	data := string(raw)
	s.app.Post(func() {
		if s.page == e && e.ctx.Err() == nil {
			s.view.PostMessage(data)
		}
	})
	return nil
}

func (s *Surface) attach() {
	s.detach()
	if s.IsDestroyed() {
		return
	}
	s.epoch++
	s.loadFailed = false
	ctx, cancel := context.WithCancel(s.app.ctx)
	s.page = &endpoint{surface: s, caller: bridge.Caller{WindowID: s.ID, Label: s.Label, Epoch: s.epoch}, ctx: ctx, cancel: cancel}
	s.app.router.Attach(s.page)
	s.signalReady()
}

func (s *Surface) detach() {
	s.cancelDeadline()
	if old := s.page; old != nil {
		s.page = nil
		old.cancel()
		s.app.router.Detach(old.caller)
	}
}

// IsClosing reports whether the surface has entered close teardown or
// finished disposing.
func (s *Surface) IsClosing() bool {
	return s == nil || s.closing.Load() || s.closed.Load() || s.app.ctx.Err() != nil
}

// SetPointerEvents routes panel pointer updates while refusing to re-enable
// input after close teardown has started.
func (s *Surface) SetPointerEvents(mode desktop.WindowPointerEvents) {
	if s == nil || s.window.Closed() {
		return
	}
	if (s.closing.Load() || s.closed.Load()) && mode != desktop.WindowPointerNone {
		return
	}
	desktop.SetWindowPointerEvents(s.window.Scope(), mode)
}

// NSGo marks a window closed before OnClose, so release capture while
// the platform can still accept pointer mode changes.
func (s *Surface) releasePanelInput() {
	s.closing.Store(true)
	if s.native && s.options.Panel && !s.window.Closed() {
		desktop.SetWindowPointerEvents(s.window.Scope(), desktop.WindowPointerNone)
	}
}

func (s *Surface) detachForClose() {
	s.releasePanelInput()
	s.pendingUnanchoredShow = false
	s.foreground = false
	s.ready = nil
	s.detach()
}

func (s *Surface) dispose() {
	if s.closed.Swap(true) {
		return
	}
	s.detachForClose()
	s.listeners.Dispose()
	if s.app.windows[s.Label] == s {
		delete(s.app.windows, s.Label)
	}
	if s.onClosed != nil {
		s.app.callbacks.add(s.onClosed)
	}
}

func (s *Surface) IsDestroyed() bool { return s == nil || s.closed.Load() || s.app.ctx.Err() != nil }

func (s *Surface) do(fn func()) {
	if s.IsDestroyed() {
		return
	}
	_ = s.app.Do(s.app.ctx, func() error {
		if !s.IsDestroyed() {
			fn()
		}
		return nil
	})
}

func Lookup(label string) *Surface {
	a := Current()
	if a == nil {
		return nil
	}
	var s *Surface
	_ = a.Do(a.ctx, func() error { s = a.windows[label]; return nil })
	return s
}

var errCaller = errors.New("no live calling window")

func (a *App) withCaller(ctx context.Context, fn func(*Surface) error) error {
	caller, ok := bridge.CallerFromContext(ctx)
	if !ok || a == nil {
		return errCaller
	}
	return a.Do(ctx, func() error {
		s := a.windows[caller.Label]
		if s == nil || s.page == nil || s.page.caller != caller || s.page.ctx.Err() != nil {
			return errCaller
		}
		return fn(s)
	})
}

func CallerWindow(ctx context.Context) *Surface {
	var s *Surface
	_ = Current().withCaller(ctx, func(w *Surface) error { s = w; return nil })
	return s
}

func (s *Surface) Emit(name string, payload any) error {
	var ep *endpoint
	s.do(func() { ep = s.page })
	if ep == nil {
		return errCaller
	}
	return s.app.router.Emit(ep.caller, name, payload)
}

func Broadcast(name string, payload any) error {
	if a := Current(); a != nil && a.ctx.Err() == nil {
		return a.router.Broadcast(name, payload)
	}
	return errCaller
}

func (a *App) RegisterWindowMethods() error {
	if err := a.router.HandleFunc(bridge.MethodWindowControl, a.control); err != nil {
		return err
	}
	return a.router.HandleFunc(bridge.MethodWindowDragRegions, a.drag)
}

func (a *App) control(ctx context.Context, req bridge.WindowControlRequest) (res bridge.WindowControlResponse, err error) {
	err = a.withCaller(ctx, func(s *Surface) error {
		switch req.Action {
		case bridge.WindowControlUpdateProbe:
			if !s.page.replyToUpdateProbe(req) {
				return errors.New("unknown update probe")
			}
		case bridge.WindowControlClose:
			s.requestClose()
		case bridge.WindowControlMinimize:
			desktop.MinimizeWindow(s.window.Scope())
		case bridge.WindowControlToggleMaximize:
			desktop.ToggleMaximize(s.window.Scope())
		case bridge.WindowControlIsFocused:
			res.Bool = new(s.window.Focused())
		case bridge.WindowControlIsMaximized:
			res.Bool = new(s.state.maximized)
		case bridge.WindowControlIsFullscreen:
			res.Bool = new(s.state.fullscreen)
		default:
			return errors.New("unknown window action")
		}
		return nil
	})
	return
}

func (a *App) drag(ctx context.Context, req bridge.DragRegionsRequest) error {
	return a.withCaller(ctx, func(s *Surface) error {
		frame, _ := s.view.Bounds()
		regions, err := dragRegions(req, frame)
		if err == nil {
			setDragRegions(s.view, regions)
		}
		return err
	})
}

// Coalesce only state samples, never approvals, navigation or updates.
// The graph owns this queue. The endpoint check retires pending samples
// along with their document.
func (e *endpoint) coalesce(name string, payload any) {
	if !e.ready {
		return
	}
	if e.pending == nil {
		e.pending = make(map[string]any)
	}
	if _, queued := e.pending[name]; !queued {
		s := e.surface
		s.listeners.Run(func() {
			s.listeners.AfterFunc(time.Second/60, func() {
				if s.page != e || e.ctx.Err() != nil {
					return
				}
				v := e.pending[name]
				delete(e.pending, name)
				_ = s.app.router.Emit(e.caller, name, v)
			})
		})
	}
	e.pending[name] = payload
}
