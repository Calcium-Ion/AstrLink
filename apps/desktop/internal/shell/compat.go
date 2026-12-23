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
type secondaryTray interface{ OnSecondaryClick(func()) }
type inactiveWindow interface{ ShowInactive() }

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
	if runtime.GOOS == "linux" && !panel {
		if v, ok := any(w).(inactiveWindow); ok {
			v.ShowInactive()
		}
		return
	}
	w.Show()
}
