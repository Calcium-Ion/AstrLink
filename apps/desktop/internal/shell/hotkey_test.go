package shell

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func TestHotKeyCallbackOrderAndShutdown(t *testing.T) {
	for _, platform := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux} {
		t.Run(string(platform), func(t *testing.T) {
			m, app, _ := testAppOn(t, platform)
			rejected := worker(m, func() bool {
				stop, err := app.RegisterHotKey("a", func() {}, nil)
				return err != nil && stop == nil
			})
			if !rejected || len(app.hotkeys) != 0 {
				t.Fatal("invalid key reached the graph")
			}
			const key = "alt+shift+q"
			calls := make(chan string, 4)
			var stop func()
			bind := func() error {
				var err error
				stop, err = app.RegisterHotKey(key, func() { calls <- "hotkey" }, nil)
				return err
			}
			if err := worker(m, bind); err != nil {
				t.Fatal(err)
			}
			app.callbacks.add(func() { calls <- "before" })
			m.HotKey(key)
			app.callbacks.add(func() { calls <- "after" })
			m.WaitUntil(time.Second, func() bool { return len(calls) == 3 })
			for _, want := range []string{"before", "hotkey", "after"} {
				if got := <-calls; got != want {
					t.Fatalf("callback = %s, want %s", got, want)
				}
			}

			// A press already queued when its binding disappears must not
			// open the panel after a rebind.
			release := make(chan struct{})
			app.callbacks.add(func() {
				select {
				case <-release:
				case <-app.ctx.Done():
				}
			})
			m.HotKey(key)
			worker(m, func() bool { stop(); stop(); return true })
			close(release)
			app.callbacks.add(func() { calls <- "drained" })
			m.WaitUntil(time.Second, func() bool { return len(calls) > 0 })
			if <-calls != "drained" || len(app.hotkeys) != 0 {
				t.Fatal("stale hotkey survived unregister")
			}
			if err := worker(m, bind); err != nil {
				t.Fatal(err)
			}
			var probe *desktop.HotKey
			m.Post(func() {
				probe = desktop.RegisterHotKey(app.scope, key, func() {})
			})
			m.Settle()
			if probe.State() != desktop.HotKeyTaken {
				t.Fatal("replacement did not own the shortcut")
			}
			m.RequestQuit(false)
			m.Settle()
			if app.ctx.Err() == nil || len(app.hotkeys) != 0 || probe.State() != desktop.HotKeyRegistered {
				t.Fatalf("shutdown left the shortcut in use: %s", probe.State())
			}
			stop()
			if err := bind(); !errors.Is(err, context.Canceled) {
				t.Fatalf("registration after shutdown: %v", err)
			}
			var stopped *App
			if stop, err := stopped.RegisterHotKey(key, func() {}, nil); stop != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("registration on nil app: %v, %v", stop != nil, err)
			}
		})
	}
}
