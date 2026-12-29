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
type nonactivatingWindow interface{ SetNonactivatingPanel(bool) }
type closeRequester interface{ RequestClose() }

// OnWindowBlur observes key-window switches within the same application.
// Register from the window scope. The initial hidden state is not a blur.
func OnWindowBlur(cx *core.Scope, onBlur func()) {
	var focused bool
	cx.Untrack(func() { focused = cx.Env().WindowFocused() })
	cx.Effect(func() {
		wasFocused := focused
		focused = cx.Env().WindowFocused()
		if wasFocused && !focused {
			cx.Untrack(onBlur)
		}
	})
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
