package raw

import (
	"context"
	"log"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmSessionChange  = 0x02B1
	sessionLock      = 0x7
	wmPowerBroadcast = 0x0218
	powerSuspend     = 0x4
)

func lockReason(msg, param uintptr) string {
	switch {
	case msg == wmSessionChange && param == sessionLock:
		return "screen lock"
	case msg == wmPowerBroadcast && param == powerSuspend:
		return "sleep"
	}
	return ""
}

// A hidden top-level window receives power broadcasts. A message-only HWND
// would miss them. Its private message pump and cleanup share one OS thread.
func watchSession(ctx context.Context, lock func(string)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	wts := windows.NewLazySystemDLL("wtsapi32.dll")
	create := user.NewProc("CreateWindowExW")
	destroy := user.NewProc("DestroyWindow")
	post := user.NewProc("PostThreadMessageW")
	thread := windows.GetCurrentThreadId()
	get := user.NewProc("GetMessageW")
	dispatch := user.NewProc("DispatchMessageW")
	def := user.NewProc("DefWindowProcW")
	register := user.NewProc("RegisterClassExW")
	unregister := user.NewProc("UnregisterClassW")
	name, _ := windows.UTF16PtrFromString("AstrLinkSessionObserver")
	module, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	type windowClass struct {
		size, style                        uint32
		proc                               uintptr
		classExtra, windowExtra            int32
		instance, icon, cursor, background uintptr
		menu, name                         *uint16
		smallIcon                          uintptr
	}
	class := windowClass{instance: module, name: name, proc: windows.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
		if reason := lockReason(msg, w); reason != "" {
			lock(reason)
			return 1
		}
		result, _, _ := def.Call(hwnd, msg, w, l)
		return result
	})}
	class.size = uint32(unsafe.Sizeof(class))
	if ok, _, err := register.Call(uintptr(unsafe.Pointer(&class))); ok == 0 {
		log.Printf("astrlink: register session observer: %v", err)
		return
	}
	defer unregister.Call(uintptr(unsafe.Pointer(name)), module)
	hwnd, _, err := create.Call(0, uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		log.Printf("astrlink: create session observer: %v", err)
		return
	}
	defer destroy.Call(hwnd)
	if ok, _, err := wts.NewProc("WTSRegisterSessionNotification").Call(hwnd, 0); ok != 0 {
		defer wts.NewProc("WTSUnRegisterSessionNotification").Call(hwnd)
	} else {
		log.Printf("astrlink: observe session lock: %v", err)
	}
	const wmQuit = 0x0012
	stop := context.AfterFunc(ctx, func() { post.Call(uintptr(thread), wmQuit, 0, 0) })
	defer stop()
	var msg struct {
		hwnd      uintptr
		id        uint32
		w, l      uintptr
		timestamp uint32
		x, y      int32
		private   uint32
	}
	for {
		ok, _, err := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ok) == -1 {
			log.Printf("astrlink: session message pump: %v", err)
			return
		}
		if ok == 0 {
			return
		}
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
