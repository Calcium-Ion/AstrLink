//go:build darwin

package toys

import (
	"log"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func platformAvailable() bool { return true }

// platformMinTop is the menu bar's height at least, where the pet does not
// go.
const platformMinTop = 24.0

// petLevel is above the Dock (20), under the menu bar (24) and its menus.
const petLevel = 21

// Allow the panel in full-screen Spaces when auto-hide is turned off.
const petCollection = 1<<0 | // CanJoinAllSpaces
	1<<4 | // Stationary
	1<<6 | // IgnoresCycle
	1<<8 // FullScreenAuxiliary

func screenOf(bounds, work rect) screen { return screen{frame: bounds, visible: work, scale: 1} }

func markFullscreen(displays []transform) {
	if len(displays) == 1 {
		displays[0].fullscreen = shell.FrontmostFullscreen()
		return
	}
	// The frontmost app doesn't describe a video on a second display.
	darwin.VisitWindowBounds(func(x, y, width, height float64) {
		for i := range displays {
			displays[i].observeWindow(rect{x, y, width, height}, false)
		}
	})
}

type cgRect struct{ x, y, w, h float64 }

var cg struct {
	once         sync.Once
	ok           bool
	buttonState  func(state int32, button uint32) bool
	secondsSince func(state int32, kind uint32) float64
	dock         func(out *cgRect)
}

func loadCG() bool {
	cg.once.Do(func() {
		graphics, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		for name, fn := range map[string]any{
			"CGEventSourceButtonState":               &cg.buttonState,
			"CGEventSourceSecondsSinceLastEventType": &cg.secondsSince,
		} {
			symbol, err := purego.Dlsym(graphics, name)
			if err != nil {
				return
			}
			purego.RegisterFunc(fn, symbol)
		}
		// The Dock's frame from the Dock itself: its width follows every
		// icon, kept or running, which no count of its preferences gets
		// right. Private API, looked up at run time so a macOS without it
		// only loses the Dock as a place to stand.
		if symbol, err := purego.Dlsym(purego.RTLD_DEFAULT, "CoreDockGetRect"); err == nil {
			purego.RegisterFunc(&cg.dock, symbol)
		} else {
			log.Printf("astrlink: desktop toys: no CoreDockGetRect; pets will not stand on the Dock")
		}
		cg.ok = true
	})
	return cg.ok
}

// dockRect is the Dock's frame in global top-left points.
func dockRect() *rect {
	if !loadCG() || cg.dock == nil {
		return nil
	}
	var r cgRect
	cg.dock(&r)
	if r.w <= 0 || r.h <= 0 {
		return nil
	}
	return &rect{r.x, r.y, r.w, r.h}
}

// styleWindow puts the pet's window above the Dock, on every Space and over
// full-screen apps, out of the window cycle.
func styleWindow(w *shell.Surface) {
	w.WithNativeWindow(func(object uintptr) {
		ns := objc.ID(object)
		if ns == 0 {
			return
		}
		ns.Send(objc.RegisterName("setLevel:"), petLevel)
		ns.Send(objc.RegisterName("setCollectionBehavior:"), uint(petCollection))
	})
}

// preventActivation keeps the keyboard where it is, too: the panel becomes
// the key window only for a control that needs typing. That the panel
// never activates AstrLink comes from its creation (WindowOptions.Panel).
func preventActivation(w *shell.Surface) {
	w.WithNativeWindow(func(object uintptr) {
		ns := objc.ID(object)
		selector := objc.RegisterName("setBecomesKeyOnlyIfNeeded:")
		if ns == 0 || !respondsTo(ns, selector) {
			log.Printf("astrlink: desktop toys: the pet's window is no panel; a click on her may activate AstrLink")
			return
		}
		ns.Send(selector, true)
	})
}

func respondsTo(object objc.ID, selector objc.SEL) bool {
	return object.Send(objc.RegisterName("respondsToSelector:"), selector) != 0
}

// frontRegardless orders the pet's window in front though AstrLink is not
// the active app.
func frontRegardless(w *shell.Surface) {
	w.WithNativeWindow(func(object uintptr) {
		if ns := objc.ID(object); ns != 0 {
			ns.Send(objc.RegisterName("orderFrontRegardless"))
		}
	})
}

type osProbe struct{}

func openOSProbe() osProbe { return osProbe{} }

const (
	combinedState = 0
	hidState      = 1
	anyInput      = ^uint32(0)
)

func (osProbe) buttonDown() bool { return loadCG() && cg.buttonState(combinedState, 0) }

func (osProbe) idleSeconds() (float64, bool) {
	if !loadCG() {
		return 0, false
	}
	// No permission is needed for the HID idle time.
	return cg.secondsSince(hidState, anyInput), true
}

func (osProbe) close() {}
