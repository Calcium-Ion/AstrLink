package shell

import (
	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
)

func preferredLanguages() []string { langs, _ := darwin.Locales(); return langs }

func region() string { _, locale := darwin.Locales(); return locale }

func RegisterLinks() error { return nil }

// OnMain waits only on a worker. No NSGo graph call may be made by fn.
func OnMain(fn func()) {
	done := make(chan struct{})
	darwin.Dispatch(func() { defer close(done); fn() })
	<-done
}

func (s *Surface) WithNativeWindow(fn func(uintptr)) {
	var object uintptr
	s.do(func() {
		if handle, ok := s.window.NativeHandle(); ok {
			object = handle.Object
		}
	})
	if object == 0 {
		return
	}
	OnMain(func() {
		if !s.IsDestroyed() && darwin.LiveWindow(object) {
			fn(object)
		}
	})
}

func DecorationLayout() *string { return nil }

func hasInactiveHint() bool { return true }
