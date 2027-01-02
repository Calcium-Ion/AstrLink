//go:build windows

package toys

import (
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func platformAvailable() bool { return true }

// platformMinTop: no menu bar to keep under.
const platformMinTop = 0.0

func screenOf(bounds, work rect) screen {
	area := petArea(bounds, work)
	return screen{frame: area, visible: area, scale: 1}
}

func dockRect() *rect { return nil }

func styleWindow(*shell.Surface) {}

// NSGo creates NoActivate panels with WS_EX_NOACTIVATE and handles
// WM_MOUSEACTIVATE in the window's own procedure on the UI thread.
func preventActivation(*shell.Surface) {}

func frontRegardless(*shell.Surface) {}

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	getAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
	getWindowInfo    = user32.NewProc("GetWindowInfo")
	checkWindow      = windows.NewCallback(checkFullscreenWindow)
)

// A video can stay full screen on the pet's display while the user works
// on another. Checking the foreground window alone misses that case.
func markFullscreen(displays []transform) {
	_ = windows.EnumWindows(checkWindow, unsafe.Pointer(&displays))
}

// WINDOWINFO contains both rectangles in virtual screen coordinates.
type windowInfo struct {
	size                                     uint32
	window, client                           windows.Rect
	style, exStyle, status, borderX, borderY uint32
	class, version                           uint16
}

func checkFullscreenWindow(hwnd windows.HWND, displays *[]transform) uintptr {
	const (
		minimized  = 0x20000000
		maximized  = 0x01000000
		caption    = 0x00c00000
		resizable  = 0x00040000
		noActivate = 0x08000000
	)
	if !windows.IsWindowVisible(hwnd) {
		return 1
	}
	var info windowInfo
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := getWindowInfo.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.style&minimized != 0 || info.exStyle&noActivate != 0 {
		return 1
	}
	// Borderless full-screen apps can keep WS_MAXIMIZE. A maximized
	// window with its caption or sizing frame intact is still windowed.
	windowed := info.style&maximized != 0 && info.style&(caption|resizable) != 0
	r := info.client
	client := rect{float64(r.Left), float64(r.Top), float64(r.Right - r.Left), float64(r.Bottom - r.Top)}
	for i, d := range *displays {
		if d.occupied || !client.holds(d.pixels(d.bounds).middle()) {
			continue
		}
		var name [64]uint16
		n, _ := windows.GetClassName(hwnd, &name[0], int32(len(name)))
		switch windows.UTF16ToString(name[:n]) {
		case "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
			return 1
		}
		// A window parked on another virtual desktop is still WS_VISIBLE.
		var cloaked uint32
		if windows.DwmGetWindowAttribute(hwnd, windows.DWMWA_CLOAKED, unsafe.Pointer(&cloaked), 4) == nil && cloaked != 0 {
			return 1
		}
		(*displays)[i].observeWindow(client, windowed)
	}
	return 1
}

const (
	vkLButton    = 0x01
	vkRButton    = 0x02
	smSwapButton = 23
)

type osProbe struct{}

func openOSProbe() osProbe { return osProbe{} }

// buttonDown is the main button, the right one for a left-handed mouse.
func (osProbe) buttonDown() bool {
	main := uintptr(vkLButton)
	if swapped, _, _ := getSystemMetrics.Call(smSwapButton); swapped != 0 {
		main = vkRButton
	}
	state, _, _ := getAsyncKeyState.Call(main)
	return uint16(state)&0x8000 != 0
}

// idleSeconds leaves the reading to NSGo's GetLastInputInfo.
func (osProbe) idleSeconds() (float64, bool) { return 0, false }

func (osProbe) close() {}
