package darwin

import (
	"context"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var dispatch = sync.OnceValue(func() func(func()) {
	queue, err := purego.Dlsym(purego.RTLD_DEFAULT, "_dispatch_main_q")
	if err != nil {
		panic(err)
	}
	var async func(uintptr, objc.Block)
	purego.RegisterLibFunc(&async, purego.RTLD_DEFAULT, "dispatch_async")
	return func(fn func()) {
		block := objc.NewBlock(func(objc.Block) { fn() })
		async(queue, block)
		block.Release()
	}
})

// Dispatch schedules native work without making the NSGo graph wait on
// AppKit. NSGo's graph and the process main thread are different threads.
func Dispatch(fn func()) { dispatch()(fn) }

// LiveWindow compares pointers before sending anything to an NSWindow that
// may have been retired between the graph callback and this main-queue turn.
func LiveWindow(object uintptr) bool {
	if object == 0 || !loaded() {
		return false
	}
	windows := class("NSApplication").Send(sel("sharedApplication")).Send(sel("windows"))
	for i := range uint(windows.Send(sel("count"))) {
		if windows.Send(sel("objectAtIndex:"), i) == objc.ID(object) {
			return true
		}
	}
	return false
}

func WatchLocks(ctx context.Context, lock func(string)) {
	Dispatch(func() {
		if !loaded() || ctx.Err() != nil {
			return
		}
		OnSessionResignActive(func() {
			if ctx.Err() == nil {
				lock("a user switch")
			}
		})
		observe := func(center objc.ID, name, reason string) {
			block := objc.NewBlock(func(objc.Block, objc.ID) {
				if ctx.Err() == nil {
					lock(reason)
				}
			})
			token := msgAddObserver(center, sel("addObserverForName:object:queue:usingBlock:"), nsString(name), 0, 0, block)
			block.Release()
			if token != 0 {
				context.AfterFunc(ctx, func() { Dispatch(func() { center.Send(sel("removeObserver:"), token) }) })
			}
		}
		observe(workspace().Send(sel("notificationCenter")), "NSWorkspaceWillSleepNotification", "sleep")
		observe(class("NSDistributedNotificationCenter").Send(sel("defaultCenter")), "com.apple.screenIsLocked", "screen lock")
	})
}

func OpensLinks(scheme string) bool {
	if !loaded() {
		return false
	}
	url := class("NSURL").Send(sel("URLWithString:"), nsString(scheme+"://open"))
	if url == 0 {
		return false
	}
	app := workspace().Send(sel("URLForApplicationToOpenURL:"), url)
	return app != 0 && class("NSFileManager").Send(sel("defaultManager")).Send(sel("fileExistsAtPath:"), app.Send(sel("path"))) != 0
}

func localeString(obj objc.ID) string {
	if obj == 0 {
		return ""
	}
	var text func(objc.ID, objc.SEL) string
	purego.RegisterLibFunc(&text, purego.RTLD_DEFAULT, "objc_msgSend")
	return text(obj, sel("UTF8String"))
}

func Locales() ([]string, string) {
	if !loaded() {
		return nil, ""
	}
	locale := class("NSLocale")
	array := locale.Send(sel("preferredLanguages"))
	var languages []string
	for i := range uint(array.Send(sel("count"))) {
		languages = append(languages, localeString(array.Send(sel("objectAtIndex:"), i)))
	}
	return languages, localeString(locale.Send(sel("currentLocale")).Send(sel("localeIdentifier")))
}
