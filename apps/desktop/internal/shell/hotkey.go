package shell

import (
	"context"
	"errors"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/shell/accelerator"
)

// RegisterHotKey is called from a worker. Setup errors are synchronous, but
// platform decisions (including a Wayland permission prompt) arrive via changed.
// Both callbacks run in order with tray clicks. Call the returned stop from a
// worker to release the binding before shutdown.
func (a *App) RegisterHotKey(shortcut string, pressed func(), changed func(desktop.HotKeyState)) (func(), error) {
	if a == nil {
		return nil, context.Canceled
	}
	if pressed == nil {
		return nil, errors.New("missing global shortcut handler")
	}
	key, err := accelerator.Parse(shortcut)
	if err != nil {
		return nil, err
	}
	var owner *core.Scope
	err = a.Do(a.ctx, func() error {
		owner = a.scope.Child()
		enqueue := func(fn func()) {
			a.callbacks.add(func() {
				if !owner.Disposed() {
					fn()
				}
			})
		}
		// RegisterHotKey attaches to the current graph owner, even when a
		// different scope is passed. Run makes this child the current owner.
		owner.Run(func() {
			handle := desktop.RegisterHotKey(owner, key, func() { enqueue(pressed) })
			if changed != nil {
				owner.Effect(func() {
					state := handle.State()
					enqueue(func() { changed(state) })
				})
			}
		})
		a.hotkeys[owner] = struct{}{}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = a.Do(a.ctx, func() error {
			delete(a.hotkeys, owner)
			owner.Dispose()
			return nil
		})
	}), nil
}
