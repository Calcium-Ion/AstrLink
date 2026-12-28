package shell

import (
	"runtime"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Keep extensions optional so ordinary Go builds use the published module.
// The packaging coordinator applies the patches in patches/ for releases.
type dragView interface{ SetWebDragRegions([]core.Bounds) }
type secondaryTray interface{ OnSecondaryClick(func()) }
type doubleClickTray interface{ OnDoubleClick(func()) }
type inactiveWindow interface{ ShowInactive() }
type closeRequester interface{ RequestClose() }
type focusWindow interface {
	Focused() bool
	OnFocus(*core.Scope, func(bool))
}

// OnWindowBlur observes key-window switches within the same application
// on hosts with per-window focus events. Register from the window scope.
func OnWindowBlur(cx *core.Scope, onBlur func()) {
	if w, ok := any(desktop.CurrentWindow(cx)).(focusWindow); ok {
		w.OnFocus(cx, func(focused bool) {
			if !focused {
				onBlur()
			}
		})
	}
}

// requestClose runs on the graph. The patched path invokes the same
// OnClosing handler as a native close. Stock NSGo lacks that entry point.
func (s *Surface) requestClose() {
	if w, ok := any(s.window).(closeRequester); ok {
		w.RequestClose()
	} else if !s.interceptClose() {
		s.window.Close()
	}
}

func (s *Surface) focused() bool {
	if w, ok := any(s.window).(focusWindow); ok {
		return w.Focused()
	}
	return s.window.Visible() && !s.options.NoActivate && s.window.Scope().Env().Lifecycle() == core.LifecycleActive
}

func setDragRegions(ref *core.Ref, regions []core.Bounds) {
	if v, ok := any(ref).(dragView); ok {
		v.SetWebDragRegions(regions)
	}
}

func secondary(tray *desktop.Tray, fn func()) {
	if t, ok := any(tray).(secondaryTray); ok {
		t.OnSecondaryClick(fn)
	}
}

func CanShowInactive() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	_, patched := any((*desktop.Window)(nil)).(inactiveWindow)
	return patched && capabilities().Place && hasInactiveHint()
}

func showInactive(w *desktop.Window, panel bool) {
	// Stock Show is inactive for ordinary windows on macOS and Windows.
	if !panel {
		if v, ok := any(w).(inactiveWindow); ok {
			v.ShowInactive()
			return
		}
		if runtime.GOOS == "linux" {
			return
		}
	}
	w.Show()
}
