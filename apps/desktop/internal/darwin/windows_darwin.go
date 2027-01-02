package darwin

import (
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var windowList = sync.OnceValue(func() func(uint32, uint32) objc.ID {
	const path = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	symbol, err := purego.Dlsym(lib, "CGWindowListCopyWindowInfo")
	if err != nil {
		return nil
	}
	var copyList func(uint32, uint32) objc.ID
	purego.RegisterFunc(&copyList, symbol)
	return copyList
})

// VisitWindowBounds reports visible, normal-level app windows in global
// top-left points. Desktop elements and floating panels are excluded.
func VisitWindowBounds(visit func(x, y, width, height float64)) {
	copyList := windowList()
	if copyList == nil || !loaded() {
		return
	}
	withPool(func() {
		const onScreenOnly, excludeDesktop = 1, 1 << 4
		list := copyList(onScreenOnly|excludeDesktop, 0)
		if list == 0 {
			return
		}
		defer list.Send(sel("release"))
		at, get, number := sel("objectAtIndex:"), sel("objectForKey:"), sel("doubleValue")
		layer, alpha, bounds := nsString("kCGWindowLayer"), nsString("kCGWindowAlpha"), nsString("kCGWindowBounds")
		x, y, width, height := nsString("X"), nsString("Y"), nsString("Width"), nsString("Height")
		for i := range list.Send(sel("count")) {
			w := list.Send(at, i)
			if w.Send(get, layer).Send(sel("integerValue")) != 0 || objc.Send[float64](w.Send(get, alpha), number) <= 0 {
				continue
			}
			r := w.Send(get, bounds)
			value := func(key objc.ID) float64 { return objc.Send[float64](r.Send(get, key), number) }
			visit(value(x), value(y), value(width), value(height))
		}
	})
}
