package ui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// The entries auto-launch 0.5 wrote for the Tauri shell.
const (
	legacyPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
  <dict>
  <key>Label</key>
  <string>AstrLink</string>
  <key>ProgramArguments</key>
  <array><string>/Applications/AstrLink.app/Contents/MacOS/AstrLink</string><string>--autostart</string></array>
  <key>RunAtLoad</key>
  <true/>
  </dict>
</plist>`
	legacyDesktop = "[Desktop Entry]\nType=Application\nVersion=1.0\nName=AstrLink\nComment=AstrLinkstartup script\nExec=/usr/bin/astrlink --autostart\nStartupNotify=false\nTerminal=false"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestTheShellsLaunchAgentIsRemoved(t *testing.T) {
	home := t.TempDir()
	agent := filepath.Join(home, "Library", "LaunchAgents", "AstrLink.plist")
	// The macOS 12 launch agent uses the bundle identifier.
	own := filepath.Join(home, "Library", "LaunchAgents", "com.astrlink.desktop.plist")
	write(t, agent, legacyPlist)
	write(t, own, legacyPlist)
	removed, err := legacyAutostart{goos: "darwin", home: home, name: "AstrLink"}.Remove()
	if err != nil || !slices.Equal(removed, []string{agent}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	if exists(agent) || !exists(own) {
		t.Fatal("the wrong launch agent was removed")
	}
}

func TestTheShellsAutostartEntryIsRemovedFromTheHomeConfig(t *testing.T) {
	home := t.TempDir()
	entry := filepath.Join(home, ".config", "autostart", "AstrLink Dev.desktop")
	other := filepath.Join(home, ".config", "autostart", "AstrLink.desktop")
	write(t, entry, legacyDesktop)
	write(t, other, legacyDesktop)
	removed, err := legacyAutostart{goos: "linux", home: home, name: "AstrLink Dev"}.Remove()
	if err != nil || !slices.Equal(removed, []string{entry}) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	// The other instance's entry is its own to remove.
	if exists(entry) || !exists(other) {
		t.Fatal("the wrong instance's entry was removed")
	}
}

func TestAnEntryThatIsNotTheShellsStays(t *testing.T) {
	home := t.TempDir()
	entry := filepath.Join(home, ".config", "autostart", "AstrLink.desktop")
	write(t, entry, "[Desktop Entry]\nName=AstrLink\nExec=/opt/astrlink/run.sh --minimized\n")
	agent := filepath.Join(home, "Library", "LaunchAgents", "AstrLink.plist")
	write(t, agent, "<plist><string>/Applications/AstrLink.app</string></plist>")
	for _, goos := range []string{"linux", "darwin"} {
		removed, err := legacyAutostart{goos: goos, home: home, name: "AstrLink"}.Remove()
		if err != nil || len(removed) != 0 {
			t.Fatalf("%s: removed %v, %v", goos, removed, err)
		}
	}
	if !exists(entry) || !exists(agent) {
		t.Fatal("an entry the operator made was removed")
	}
	// Nothing to find is no error.
	if removed, err := (legacyAutostart{goos: "linux", home: t.TempDir(), name: "AstrLink"}).Remove(); err != nil || removed != nil {
		t.Fatalf("empty home: %v, %v", removed, err)
	}
}

// fakeRun is the Run key.
type fakeRun struct {
	values  map[string]string
	deleted []string
	fail    error
}

func (f *fakeRun) Value(name string) (string, bool, error) {
	value, ok := f.values[name]
	return value, ok, f.fail
}

func (f *fakeRun) Delete(name string) error {
	f.deleted = append(f.deleted, name)
	delete(f.values, name)
	return nil
}

func TestTheShellsRunEntryIsRemoved(t *testing.T) {
	run := &fakeRun{values: map[string]string{
		"AstrLink":             `C:\Program Files\AstrLink\astrlink-desktop.exe --autostart`,
		"com.astrlink.desktop": `"C:\Program Files\AstrLink\AstrLink.exe" --mygo-opened-at-login`,
	}}
	removed, err := legacyAutostart{goos: "windows", home: t.TempDir(), name: "AstrLink", run: run}.Remove()
	if err != nil || len(removed) != 1 || !slices.Equal(run.deleted, []string{"AstrLink"}) {
		t.Fatalf("removed %v, deleted %v, %v", removed, run.deleted, err)
	}
	if _, ok := run.values["com.astrlink.desktop"]; !ok {
		t.Fatal("the identifier-based Run entry was removed")
	}
	// A value under the name that does not start the app at login stays.
	run = &fakeRun{values: map[string]string{"AstrLink": `C:\Tools\astrlink.exe`}}
	if removed, _ := (legacyAutostart{goos: "windows", name: "AstrLink", run: run}).Remove(); len(removed) != 0 {
		t.Fatalf("removed %v", removed)
	}
	failing := &fakeRun{fail: errors.New("access denied")}
	if _, err := (legacyAutostart{goos: "windows", name: "AstrLink", run: failing}).Remove(); err == nil {
		t.Fatal("a registry failure was not reported")
	}
}

func TestMyGoLoginEntryIsRemovedWhenAutostartDisabled(t *testing.T) {
	home := t.TempDir()
	mygoPlist := strings.ReplaceAll(legacyPlist, "--autostart", "--mygo-opened-at-login")
	nsgoPlist := strings.ReplaceAll(legacyPlist, "--autostart", "--nsgo-launched-at-login")
	darwinEntry := filepath.Join(home, "Library", "LaunchAgents", "com.astrlink.desktop.plist")
	write(t, darwinEntry, mygoPlist)

	// Kept when removeMyGo is false (autostart enabled; NSGo overwrites it).
	if removed, err := (legacyAutostart{goos: "darwin", home: home, name: "AstrLink", identifier: "com.astrlink.desktop"}).Remove(); err != nil || len(removed) != 0 {
		t.Fatalf("darwin keep: removed %v, %v", removed, err)
	}
	if !exists(darwinEntry) {
		t.Fatal("removed MyGo plist while removeMyGo was false")
	}

	// Removed when autostart is disabled.
	if removed, err := (legacyAutostart{goos: "darwin", home: home, name: "AstrLink", identifier: "com.astrlink.desktop", removeMyGo: true}).Remove(); err != nil || !slices.Equal(removed, []string{darwinEntry}) {
		t.Fatalf("darwin remove: removed %v, %v", removed, err)
	}
	if exists(darwinEntry) {
		t.Fatal("stale MyGo plist remained")
	}

	// NSGo's own entry under the same identifier must never be touched.
	write(t, darwinEntry, nsgoPlist)
	if removed, err := (legacyAutostart{goos: "darwin", home: home, name: "AstrLink", identifier: "com.astrlink.desktop", removeMyGo: true}).Remove(); err != nil || len(removed) != 0 || !exists(darwinEntry) {
		t.Fatalf("darwin nsgo preserved: removed %v, %v, exists=%v", removed, err, exists(darwinEntry))
	}

	// Linux honors XDG_CONFIG_HOME and removes only --mygo-opened-at-login.
	xdg := filepath.Join(home, "xdg")
	linuxEntry := filepath.Join(xdg, "autostart", "com.astrlink.desktop.desktop")
	write(t, linuxEntry, "[Desktop Entry]\nType=Application\nName=AstrLink\nExec=\"/opt/astrlink/astrlink\" --mygo-opened-at-login\n")
	if removed, err := (legacyAutostart{goos: "linux", home: home, name: "AstrLink", identifier: "com.astrlink.desktop", xdgConfig: xdg, removeMyGo: true}).Remove(); err != nil || !slices.Equal(removed, []string{linuxEntry}) || exists(linuxEntry) {
		t.Fatalf("linux remove: removed %v, %v", removed, err)
	}

	// Windows removes stale Run entry for --mygo-opened-at-login, never NSGo's.
	run := &fakeRun{values: map[string]string{
		"com.astrlink.desktop": `"C:\Users\test\AppData\Local\Programs\AstrLink\AstrLink.exe" --mygo-opened-at-login`,
	}}
	if removed, err := (legacyAutostart{goos: "windows", home: home, name: "AstrLink", identifier: "com.astrlink.desktop", removeMyGo: true, run: run}).Remove(); err != nil || len(removed) != 1 || !slices.Equal(run.deleted, []string{"com.astrlink.desktop"}) {
		t.Fatalf("windows remove: removed %v, deleted %v, %v", removed, run.deleted, err)
	}
	nsgoRun := &fakeRun{values: map[string]string{
		"com.astrlink.desktop": `"C:\Users\test\AppData\Local\Programs\AstrLink\AstrLink.exe" --nsgo-launched-at-login`,
	}}
	if removed, err := (legacyAutostart{goos: "windows", home: home, name: "AstrLink", identifier: "com.astrlink.desktop", removeMyGo: true, run: nsgoRun}).Remove(); err != nil || len(removed) != 0 || len(nsgoRun.deleted) != 0 {
		t.Fatalf("windows nsgo preserved: removed %v, deleted %v, %v", removed, nsgoRun.deleted, err)
	}
}

func TestLoginMarkersAcrossShells(t *testing.T) {
	values := prefs.Preferences{Autostart: true, AutostartHidden: true}
	for _, arg := range []string{"--autostart", "--mygo-opened-at-login", "--nsgo-launched-at-login"} {
		if !startHidden(values, []string{arg}, false) || startHidden(values, []string{arg + "-extra"}, false) {
			t.Fatal(arg)
		}
	}
}
