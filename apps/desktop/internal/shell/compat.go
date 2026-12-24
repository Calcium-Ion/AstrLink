package shell

import (
	"runtime"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Keep extensions optional so ordinary Go builds use the published module.
// The packaging coordinator applies the patches in patches/ for releases.
type dragView interface{ SetWebDragRegions([]core.Bounds) }
type transparentView interface{ SetWebTransparent(bool) }
type webCreatedView interface{ OnWebCreated(*core.Scope, func()) }
type secondaryTray interface{ OnSecondaryClick(func()) }
type inactiveWindow interface{ ShowInactive() }
type closeRequester interface{ RequestClose() }
type focusWindow interface {
	Focused() bool
	OnFocus(*core.Scope, func(bool))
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

func transparent(ref *core.Ref) {
	if v, ok := any(ref).(transparentView); ok {
		v.SetWebTransparent(true)
	}
}

func onWebCreated(ref *core.Ref, cx *core.Scope, fn func()) {
	if v, ok := any(ref).(webCreatedView); ok {
		v.OnWebCreated(cx, fn)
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

func supportsTransparency() bool {
	_, patched := any((*core.Ref)(nil)).(transparentView)
	return runtime.GOOS == "darwin" || patched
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
