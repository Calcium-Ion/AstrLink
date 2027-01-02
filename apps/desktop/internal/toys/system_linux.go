//go:build linux

package toys

import (
	"log"
	"os"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// platformAvailable: an X11 session, where the pet's window may be placed
// and kept on top. Wayland allows neither, nor reading the mouse outside a
// window.
func platformAvailable() bool {
	return os.Getenv("DISPLAY") != "" && os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("XDG_SESSION_TYPE") != "wayland"
}

// platformMinTop: no menu bar to keep under; panels are outside the work
// area.
const platformMinTop = 0.0

func screenOf(bounds, work rect) screen {
	area := petArea(bounds, work)
	return screen{frame: area, visible: area, scale: 1}
}

func dockRect() *rect { return nil }

func styleWindow(*shell.Surface) {}

// NSGo creates an unmanaged X11 window for NoActivate panels.
func preventActivation(*shell.Surface) {}
func frontRegardless(*shell.Surface)   {}

// screenSaverInfo is XScreenSaverInfo.
type screenSaverInfo struct {
	window     uint64
	state      int32
	kind       int32
	tilOrSince uint64
	idle       uint64
	eventMask  uint64
}

var xlib struct {
	once         sync.Once
	open         func(name *byte) uintptr
	close        func(display uintptr) int32
	root         func(display uintptr) uint64
	query        func(display uintptr, window uint64, root, child *uint64, rootX, rootY, x, y *int32, mask *uint32) int32
	free         func(data unsafe.Pointer) int32
	allocSaver   func() unsafe.Pointer
	querySaver   func(display uintptr, drawable uint64, info unsafe.Pointer) int32
	loaded, idle bool
}

func openLibrary(names ...string) uintptr {
	for _, name := range names {
		if lib, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL); err == nil {
			return lib
		}
	}
	return 0
}

func register(lib uintptr, fns map[string]any) bool {
	if lib == 0 {
		return false
	}
	for name, fn := range fns {
		symbol, err := purego.Dlsym(lib, name)
		if err != nil {
			return false
		}
		purego.RegisterFunc(fn, symbol)
	}
	return true
}

func loadXlib() {
	xlib.once.Do(func() {
		xlib.loaded = register(openLibrary("libX11.so.6", "libX11.so"), map[string]any{
			"XOpenDisplay": &xlib.open, "XCloseDisplay": &xlib.close, "XDefaultRootWindow": &xlib.root,
			"XQueryPointer": &xlib.query, "XFree": &xlib.free,
		})
		xlib.idle = xlib.loaded && register(openLibrary("libXss.so.1", "libXss.so"), map[string]any{
			"XScreenSaverAllocInfo": &xlib.allocSaver, "XScreenSaverQueryInfo": &xlib.querySaver,
		})
		if xlib.loaded && !xlib.idle {
			log.Printf("astrlink: desktop toys: no libXss; the pet will not notice you stepping away")
		}
	})
}

// osProbe reads the button and the idle time from the X server, on the
// poll's own connection.
type osProbe struct{ display uintptr }

func openOSProbe() osProbe {
	loadXlib()
	if !xlib.loaded {
		return osProbe{}
	}
	display := xlib.open(nil)
	if display == 0 {
		log.Printf("astrlink: desktop toys: unable to reach the X server; the pet cannot see the mouse button")
	}
	return osProbe{display}
}

const button1Mask = 1 << 8

func (p osProbe) buttonDown() bool {
	if p.display == 0 {
		return false
	}
	var root, child uint64
	var rootX, rootY, x, y int32
	var mask uint32
	if xlib.query(p.display, xlib.root(p.display), &root, &child, &rootX, &rootY, &x, &y, &mask) == 0 {
		return false
	}
	return mask&button1Mask != 0
}

func (p osProbe) idleSeconds() (float64, bool) {
	if p.display == 0 || !xlib.idle {
		return 0, false
	}
	info := xlib.allocSaver()
	if info == nil {
		return 0, false
	}
	defer xlib.free(info)
	if xlib.querySaver(p.display, xlib.root(p.display), info) == 0 {
		return 0, false
	}
	return float64((*screenSaverInfo)(info).idle) / 1000, true
}

func (p osProbe) close() {
	if p.display != 0 {
		xlib.close(p.display)
	}
}

// XCB returns an error reply if the focused window disappears mid-query.
// Asking Xlib to translate a stale window instead can invoke its fatal error handler.
type translatedPoint struct {
	response, sameScreen byte
	sequence             uint16
	length, child        uint32
	x, y                 int16
}

var focusPoint = sync.OnceValue(func() func(uintptr) (point, bool) {
	var connection func(uintptr) uintptr
	var focus func(uintptr, *uint64, *int32) int32
	var translate func(uintptr, uint32, uint32, int16, int16) uint32
	var reply func(uintptr, uint32, uintptr) *translatedPoint
	if !register(openLibrary("libX11-xcb.so.1"), map[string]any{"XGetXCBConnection": &connection}) ||
		!register(openLibrary("libX11.so.6", "libX11.so"), map[string]any{"XGetInputFocus": &focus}) ||
		!register(openLibrary("libxcb.so.1"), map[string]any{
			"xcb_translate_coordinates": &translate, "xcb_translate_coordinates_reply": &reply,
		}) {
		return nil
	}
	return func(display uintptr) (point, bool) {
		var window uint64
		var revert int32
		c := connection(display)
		if c == 0 || focus(display, &window, &revert) == 0 || window <= 1 {
			return point{}, false
		}
		p := reply(c, translate(c, uint32(window), uint32(xlib.root(display)), 0, 0), 0)
		if p == nil {
			return point{}, false
		}
		defer xlib.free(unsafe.Pointer(p))
		return point{float64(p.x), float64(p.y)}, p.sameScreen != 0
	}
})

func markFullscreen(displays []transform) {
	if !shell.FrontmostFullscreen() {
		return
	}
	if len(displays) == 1 {
		displays[0].fullscreen = true
		return
	}
	locate := focusPoint()
	if locate == nil {
		return
	}
	p := openOSProbe()
	defer p.close()
	if p.display != 0 {
		if at, ok := locate(p.display); ok {
			for i, d := range displays {
				displays[i].fullscreen = d.pixels(d.bounds).holds(at)
			}
		}
	}
}
