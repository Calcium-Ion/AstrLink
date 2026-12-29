package ui

import (
	"context"
	"errors"
	"log"
	"sync"

	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

type quotaHotkey struct {
	mu   sync.Mutex
	key  string
	stop func()
}

// Startup and preference saves run on workers. Read the latest saved value
// under the lock so overlapping saves cannot reinstall an older binding.
func (a *App) applyQuotaHotkey() {
	b := &a.quotaHotkey
	b.mu.Lock()
	defer b.mu.Unlock()
	key := a.prefs().Hotkeys.QuotaPanel
	if key == b.key {
		return
	}
	if b.stop != nil {
		b.stop()
		b.stop = nil
	}
	b.key = key
	a.h.SetQuotaPanelHotkeyStatus(host.HotkeyStatus{})
	if key == "" {
		return
	}
	app := shell.Current()
	if app == nil {
		return
	}
	stop, err := app.RegisterHotKey(key, a.tray.toggleQuotaPanel, func(state desktop.HotKeyState) {
		if state == desktop.HotKeyTaken || state == desktop.HotKeyUnsupported {
			log.Printf("astrlink: quota panel shortcut %q is %s", key, state)
		}
		a.h.SetQuotaPanelHotkeyStatus(host.HotkeyStatus{Shortcut: key, State: state.String()})
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) && shell.Context().Err() == nil {
			log.Printf("astrlink: unable to register quota panel shortcut %q: %v", key, err)
			a.h.SetQuotaPanelHotkeyStatus(host.HotkeyStatus{Shortcut: key, State: desktop.HotKeyUnsupported.String()})
		}
		return
	}
	b.stop = stop
}
