package shell

import (
	"log"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// NativeMount builds the native view on the graph. Use enqueue for ordered worker
// callbacks, including any operation that dispatches back to the graph.
type NativeMount func(cx *core.Scope, enqueue func(func())) core.Node

type NativePanelOptions struct {
	Width, Height int
	FitContent    bool
	Transparent   bool
	Material      desktop.WindowMaterial
	HideOnBlur    bool
	Tray          *Tray
	Gap           int
}

type NativeOverlayOptions struct {
	Bounds      Rectangle
	AlwaysOnTop bool
	// NSGo's zero value is Auto. Start click-through unless Painted is
	// requested explicitly. A grab can switch to Auto on the mounted scope.
	PointerEvents desktop.WindowPointerEvents
}

type nativeSurface struct {
	mount      NativeMount
	open       func(*core.Scope, *Surface) *desktop.Window
	fitContent bool
}

type NativeWindowOptions struct {
	Title                  string
	Width, Height          int
	MinWidth, MinHeight    int
	AlwaysOnTop, Resizable bool
	// On macOS the window can take keyboard input while another app stays active.
	NonactivatingPanel bool
}

// NewNativeWindow opens a hidden, independent Go window with system chrome.
func NewNativeWindow(label string, o NativeWindowOptions, mount NativeMount) *Surface {
	return newSurface(label, surfaceOptions{
		WindowOptions: WindowOptions{
			Title: o.Title, Width: o.Width, Height: o.Height,
			MinWidth: o.MinWidth, MinHeight: o.MinHeight, AlwaysOnTop: o.AlwaysOnTop,
		},
	}, &nativeSurface{mount: mount, open: o.open})
}

func (o NativeWindowOptions) open(cx *core.Scope, _ *Surface) *desktop.Window {
	opts := desktop.WindowOptions{
		Title: o.Title, Width: core.Points(o.Width), Height: core.Points(o.Height),
		Hidden: true, TitleBar: desktop.TitleBarDefault,
		Constraints: desktop.WindowConstraints{
			MinWidth: core.Points(o.MinWidth), MinHeight: core.Points(o.MinHeight), NoResize: !o.Resizable,
		},
	}
	if o.NonactivatingPanel && cx.Env().OS() == core.OSMacOS {
		if panel, ok := any(&opts).(nonactivatingWindow); ok {
			panel.SetNonactivatingPanel(true)
		}
	}
	return desktop.OpenWindow(cx, opts, nil)
}

// NewNativePanel opens a hidden Go view tree without a WebView or bridge.
func NewNativePanel(label string, o NativePanelOptions, mount NativeMount) *Surface {
	return newSurface(label, surfaceOptions{
		WindowOptions: WindowOptions{Width: o.Width, Height: o.Height},
		Panel:         true, Transparent: o.Transparent, Tray: o.Tray, Gap: o.Gap,
	}, &nativeSurface{mount: mount, open: o.open, fitContent: o.FitContent})
}

func (o NativePanelOptions) open(cx *core.Scope, s *Surface) *desktop.Window {
	// GTK material is window-only. A whole-window material would also
	// fill the clear margins of a transparent card on other platforms.
	if cx.Env().OS() == core.OSLinux {
		o.Transparent = o.Transparent && desktop.Capabilities(cx).Transparent
		o.Material = desktop.WindowMaterialNone
	}
	if o.Transparent {
		o.Material = desktop.WindowMaterialNone
	}
	s.options.Transparent = o.Transparent
	return desktop.OpenPanel(cx, desktop.PanelOptions{
		Width: core.Points(o.Width), Height: core.Points(o.Height), FitContent: o.FitContent,
		Transparent: o.Transparent, Material: o.Material, HideOnBlur: o.HideOnBlur,
	}, nil)
}

// NewNativeOverlay opens a hidden, nonactivating panel in desktop points.
// The mount can track desktop.Transparent(cx) and set pointer routing on cx.
func NewNativeOverlay(label string, o NativeOverlayOptions, mount NativeMount) *Surface {
	b := o.Bounds
	return newSurface(label, surfaceOptions{
		WindowOptions: WindowOptions{
			X: b.X, Y: b.Y, Width: b.Width, Height: b.Height,
			Positioned: true, AlwaysOnTop: o.AlwaysOnTop,
		},
		Panel: true, Transparent: true, NoActivate: true,
	}, &nativeSurface{mount: mount, open: o.open})
}

func (o NativeOverlayOptions) open(cx *core.Scope, _ *Surface) *desktop.Window {
	mode := o.PointerEvents
	if mode != desktop.WindowPointerPainted {
		mode = desktop.WindowPointerNone
	}
	return desktop.OpenPanel(cx, desktop.PanelOptions{
		Frame: o.Bounds.frame(true), Transparent: true, NoActivate: true,
		NoAnimation: true, PointerEvents: mode,
	}, nil)
}

// The initial environment echoes the request. Only after attachment can
// the platform report an opaque panel, including after compositor loss.
func (s *Surface) watchOverlay(cx *core.Scope) {
	cx.Effect(func() {
		if !desktop.Transparent(cx) {
			desktop.SetWindowPointerEvents(cx, desktop.WindowPointerNone)
			s.window.Hide()
			s.enqueue(s.Close)
		}
	})
}

func (s *Surface) IsNative() bool { return s != nil && s.native }

// OnHidden observes a visible-to-hidden transition, including explicit Hide.
// A tray with only OnClosing registered retains its original blur policy.
func (s *Surface) OnHidden(fn func()) { s.do(func() { s.onHidden = fn }) }

// OnPlacementError reports an asynchronous native placement failure on the
// worker. NSGo leaves the panel hidden and remembers the rejected anchor.
func (s *Surface) OnPlacementError(fn func(error)) {
	s.do(func() { s.onPlacementError = fn })
}

func (s *Surface) placementFailed(err error) {
	if fn := s.onPlacementError; fn != nil {
		s.enqueue(func() { fn(err) })
	} else {
		log.Printf("astrlink: place %s: %v", s.Label, err)
	}
}

func (s *Surface) enqueue(fn func()) {
	if fn == nil || s.IsDestroyed() {
		return
	}
	s.app.callbacks.add(func() {
		if !s.IsDestroyed() {
			fn()
		}
	})
}
