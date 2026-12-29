package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func (f *nativeTrayFixture) saveHotkey(t *testing.T, key string) {
	t.Helper()
	values := f.a.prefs()
	values.Hotkeys.QuotaPanel = key
	input, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	_, service, _ := f.a.h.Services()
	f.run(func() {
		_, err = service.UpdatePreferences(input)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *nativeTrayFixture) waitHotkey(t *testing.T, key, state string) {
	t.Helper()
	f.m.WaitUntil(time.Second, func() bool {
		status := f.a.h.SettingsSnapshot().QuotaPanelHotkey
		if status == nil || status.State == "pending" {
			return false
		}
		if *status != (host.HotkeyStatus{Shortcut: key, State: state}) {
			t.Fatalf("unexpected shortcut status: %+v", status)
		}
		return true
	})
}

func (f *nativeTrayFixture) toggleQuotaWithKey(t *testing.T, key string) {
	t.Helper()
	before := len(f.m.Opened)
	f.m.HotKey(key)
	panel := f.waitQuota(t)
	if panel.Config().Kind != nsgotest.SurfacePanel || len(f.m.Surfaces()) != 1 || len(f.m.Opened) != before+1 {
		t.Fatal("shortcut did not open exactly one native panel")
	}
	s := f.quotaSession()
	f.m.HotKey(key)
	f.m.WaitUntil(time.Second, func() bool {
		return f.quotaSession() == nil && s.window.IsDestroyed() && len(f.m.Surfaces()) == 0
	})
	if f.a.h.MainWindow() != nil || f.a.builds.Load() != 0 || f.router.attached.Load() != 0 || f.m.Quits != 0 {
		t.Fatal("shortcut created the main window, attached a WebView or quit")
	}
}

// HotKey fails the test for an unbound key. Claim the released combination
// and check that only the new owner receives it.
func (f *nativeTrayFixture) checkReleased(t *testing.T, key string) {
	t.Helper()
	fired := make(chan struct{}, 1)
	var stop func()
	var err error
	f.run(func() {
		stop, err = shell.Current().RegisterHotKey(key, func() { fired <- struct{}{} }, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.m.HotKey(key)
	f.m.WaitUntil(time.Second, func() bool {
		if len(f.m.Surfaces()) != 0 {
			t.Fatal("released shortcut opened the quota panel")
		}
		return len(fired) != 0
	})
	f.run(stop)
}

func TestQuotaHotkeySilentLoginAndRebinding(t *testing.T) {
	for _, platform := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux} {
		t.Run(string(platform), func(t *testing.T) {
			const first, next = "mod+shift+6", "alt+f8"
			f := silentLoginFixture(t, platform, false, first)
			f.waitHotkey(t, first, "registered")
			if len(f.m.Opened) != 0 {
				t.Fatal("registration opened a window")
			}
			press := "ctrl+shift+6"
			if platform == core.OSMacOS {
				press = "cmd+shift+6"
			}
			for range 20 {
				f.toggleQuotaWithKey(t, press)
			}
			f.saveHotkey(t, "Alt+F8")
			f.waitHotkey(t, next, "registered")
			f.checkReleased(t, first)
			f.toggleQuotaWithKey(t, next)
			f.saveHotkey(t, "")
			f.checkReleased(t, next)
			if f.a.h.SettingsSnapshot().QuotaPanelHotkey != nil || f.a.prefs().Hotkeys.QuotaPanel != "" {
				t.Fatal("cleared shortcut still present")
			}
		})
	}
}

func TestQuotaHotkeyDisabledAndRegistrationFailures(t *testing.T) {
	for _, platform := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux} {
		t.Run(string(platform), func(t *testing.T) { testQuotaHotkeyFailures(t, platform) })
	}
}

func testQuotaHotkeyFailures(t *testing.T, platform core.OS) {
	const taken, unsupported, available = "ctrl+alt+q", "alt+space", "ctrl+alt+w"
	f := silentLoginFixture(t, platform, false, "", nsgotest.HotKeyTaken(taken), nsgotest.HotKeyUnsupported(unsupported))
	if f.a.quotaHotkey.stop != nil || f.a.h.SettingsSnapshot().QuotaPanelHotkey != nil {
		t.Fatal("default preferences registered a global shortcut")
	}
	f.saveHotkey(t, available)
	f.waitHotkey(t, available, "registered")
	for _, tc := range []struct {
		key   string
		state desktop.HotKeyState
	}{{taken, desktop.HotKeyTaken}, {unsupported, desktop.HotKeyUnsupported}} {
		f.saveHotkey(t, tc.key)
		f.waitHotkey(t, tc.key, tc.state.String())
		f.checkReleased(t, available)
		dirs := f.a.h.Directories()
		saved := prefs.Load(dirs.Config, dirs.Data, prefs.DefaultInferencePort).Snapshot()
		if saved.Values.Hotkeys.QuotaPanel != tc.key || saved.LoadWarning != nil || len(f.m.Opened) != 0 {
			t.Fatal("platform refusal disrupted silent startup or lost the preference")
		}
	}
	f.saveHotkey(t, available)
	f.waitHotkey(t, available, "registered")
	f.toggleQuotaWithKey(t, available)
}

func TestApplyQuotaHotkeyAfterShellFinishDoesNotPanic(t *testing.T) {
	f := silentLoginFixture(t, core.OSWindows, false, "")
	shell.Current().Finish()
	f.saveHotkey(t, "alt+f8")
	if f.a.quotaHotkey.stop != nil || f.a.h.SettingsSnapshot().QuotaPanelHotkey != nil {
		t.Fatalf("hotkey registered after shell finish: stop=%v status=%+v", f.a.quotaHotkey.stop != nil, f.a.h.SettingsSnapshot().QuotaPanelHotkey)
	}
}
