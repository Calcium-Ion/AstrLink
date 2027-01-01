// Package host holds what the desktop app's parts share: the instance it
// is, its directories, preferences, the Core it supervises and the main
// window. Services of every area are built on a *Host.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/instance"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// MainLabel is the main window's label, as the frontend reads it from
// getCurrentWindow().label.
const MainLabel = "main"

// observerPollInterval spaces the observer and privacy warning polls.
// Agent-side reads are short bursts; a tight local poll keeps the "being
// watched" state honest without any push channel from Core.
const observerPollInterval = 4 * time.Second

const observerStopTimeout = 2 * time.Second

// Autostart is the login item.
type Autostart interface {
	Enabled() (bool, error)
	SetEnabled(enabled bool) error
}

// Host is the running desktop app. New only allocates it; Start, called
// once the app is ready, loads the preferences, starts Core and optionally
// opens the main window.
type Host struct {
	instance  instance.Instance
	dirs      instance.Directories
	prefs     *prefs.Store
	core      *core.Manager
	pins      *keystore.RawKeyPins
	autostart Autostart
	// openURL opens a link in the system browser.
	openURL func(url string) error
	// writeClipboard puts text on the system clipboard.
	writeClipboard func(text string) error
	// preferredLanguages are the user's languages, most preferred first.
	// macOS and Windows keep them in system settings.
	preferredLanguages func() []string
	// applyTheme sets the appearance of native UI.
	applyTheme func(theme prefs.ThemePreference)
	// stop ends the background polls; stopped is closed once they ended.
	stop            context.CancelFunc
	stopped         chan struct{}
	deferMainWindow func(prefs.Preferences) bool
	verifyUpdate    func(context.Context) bool
	// mainOpened takes over each main window as it is built
	// (OnMainWindowOpened).
	mainOpened func(w *shell.Surface)
	// mainPreload adds to the main window's preload script
	// (OnMainWindowPreload).
	mainPreload func() string
	// preload adds to every window's preload script (OnPreload).
	preload func() string

	mu               sync.Mutex
	main             *shell.Surface
	quotaPanelHotkey HotkeyStatus
	// started runs once the host is up, for areas that start their own work
	// after Core's (the tray, updates).
	started            []func()
	recordsChanged     []func()
	configChanged      []func()
	preferencesChanged []func(previous, current prefs.Preferences)
	privacyPolicy      []func()
	privacyReleases    []func()
	rawSealingChanged  []func()
}

// New returns a host that has not started.
func New() *Host {
	return &Host{
		instance:           instance.FromEnvironment(),
		autostart:          shell.LoginItem{},
		openURL:            shell.OpenURL,
		writeClipboard:     shell.WriteClipboard,
		applyTheme:         func(theme prefs.ThemePreference) { shell.SetAppearance(string(theme)) },
		preferredLanguages: shell.PreferredLanguages,
		stopped:            make(chan struct{}),
	}
}

// BeforeCoreAutoStart registers the post-install verifier during setup.
// Returning true means the marker determined whether to start Core.
func (h *Host) BeforeCoreAutoStart(verify func(context.Context) bool) { h.verifyUpdate = verify }

// OnStarted registers fn to run on a worker once Start finished.
// Areas register in their register*Commands function.
func (h *Host) OnStarted(fn func()) {
	h.mu.Lock()
	h.started = append(h.started, fn)
	h.mu.Unlock()
}

// OnRecordsChanged registers fn to run after request records were deleted,
// so the tray counts again.
func (h *Host) OnRecordsChanged(fn func()) {
	h.mu.Lock()
	h.recordsChanged = append(h.recordsChanged, fn)
	h.mu.Unlock()
}

// OnPreferencesChanged registers fn to run after the preferences were
// saved, for the tray, the display currency and the theme of native UI.
func (h *Host) OnPreferencesChanged(fn func(previous, current prefs.Preferences)) {
	h.mu.Lock()
	h.preferencesChanged = append(h.preferencesChanged, fn)
	h.mu.Unlock()
}

// OnPrivacyPolicyChanged registers fn to run after the privacy policy
// changed, so the model update reminder settles at once.
func (h *Host) OnPrivacyPolicyChanged(fn func()) {
	h.mu.Lock()
	h.privacyPolicy = append(h.privacyPolicy, fn)
	h.mu.Unlock()
}

// OnPrivacyReleasesRead registers fn to run after the page read the privacy
// model releases, which the reminder may not have seen.
func (h *Host) OnPrivacyReleasesRead(fn func()) {
	h.mu.Lock()
	h.privacyReleases = append(h.privacyReleases, fn)
	h.mu.Unlock()
}

// OnRawSealingChanged registers fn to run when raw sealing state changes,
// so native approval windows refresh their proof options without WebView events.
func (h *Host) OnRawSealingChanged(fn func()) {
	h.mu.Lock()
	h.rawSealingChanged = append(h.rawSealingChanged, fn)
	h.mu.Unlock()
}

// SetAutostart replaces the login item, for the area that owns it.
func (h *Host) SetAutostart(autostart Autostart) { h.autostart = autostart }

// DeferMainWindow registers a startup policy before Start. When it returns
// true the first explicit show creates the main window.
func (h *Host) DeferMainWindow(fn func(prefs.Preferences) bool) { h.deferMainWindow = fn }

// OnMainWindowOpened hands each main window, hidden as it is built, to fn,
// which places and shows it: at Start, and again in OpenMainWindow. Without
// it the window shows once its page is ready. Call it before Start.
func (h *Host) OnMainWindowOpened(fn func(w *shell.Surface)) { h.mainOpened = fn }

// OnMainWindowPreload appends what fn returns to the preload script of each
// main window as it is built. Call it before Start.
func (h *Host) OnMainWindowPreload(fn func() string) { h.mainPreload = fn }

// OnPreload adds fn's script to every window's preload script. Call it
// before Start.
func (h *Host) OnPreload(fn func() string) { h.preload = fn }

func (h *Host) run(hooks *[]func()) {
	h.mu.Lock()
	fns := append([]func(){}, *hooks...)
	h.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// RecordsChanged runs the OnRecordsChanged hooks.
func (h *Host) RecordsChanged() { h.run(&h.recordsChanged) }

// PrivacyPolicyChanged runs the OnPrivacyPolicyChanged hooks.
func (h *Host) PrivacyPolicyChanged() { h.run(&h.privacyPolicy) }

// PrivacyReleasesRead runs the OnPrivacyReleasesRead hooks.
func (h *Host) PrivacyReleasesRead() { h.run(&h.privacyReleases) }

// RawSealingChanged tells every window that the raw unlock or key may have
// changed.
func (h *Host) RawSealingChanged() {
	RawSealingChanged.Broadcast(struct{}{})
	h.run(&h.rawSealingChanged)
}

// Instance is the instance this app runs as.
func (h *Host) Instance() instance.Instance { return h.instance }

// Directories are the instance's data and config directories.
func (h *Host) Directories() instance.Directories { return h.dirs }

// PreferencesStore is the preferences, loaded at Start.
func (h *Host) PreferencesStore() *prefs.Store { return h.prefs }

// CoreManager is the Core supervisor, created at Start.
func (h *Host) CoreManager() *core.Manager { return h.core }

// Call sends a control request to the running Core, for the services.
func (h *Host) Call(ctx context.Context, req control.Request) (control.Response, error) {
	if h.core == nil {
		return control.Response{}, errors.New("AstrLink is not running")
	}
	res, err := h.core.Call(ctx, req)
	if err == nil && res.OK() && changesSyncConfig(req) {
		h.run(&h.configChanged)
	}
	return res, err
}

// OnConfigChanged wakes Connect after writes to synchronized categories.
// Connect's own preview, apply and receipt traffic must not feed this hook.
func (h *Host) OnConfigChanged(fn func()) {
	h.mu.Lock()
	h.configChanged = append(h.configChanged, fn)
	h.mu.Unlock()
}

func changesSyncConfig(req control.Request) bool {
	switch req.Method {
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return false
	}
	path, _, _ := strings.Cut(req.Path, "?")
	category, _, _ := strings.Cut(strings.TrimPrefix(path, "/control/v1/"), "/")
	switch category {
	case "services", "service-order", "service-packages", "builtin-tools", "policies", "pricing", "access-tokens", "privacy":
		return true
	}
	return false
}

// Raw returns the raw content service.
func (h *Host) Raw() raw.Raw {
	return raw.Raw{Core: rawCore{h}, Pins: rawPins{h}, Changed: h.RawSealingChanged, Locale: h.locale}
}

// NativePreferences also serves standalone approval windows. They can be
// mounted before Start installs the native language source and loads settings.
func (h *Host) NativePreferences() prefs.Preferences {
	if h.prefs != nil {
		return h.prefs.Values()
	}
	if h.preferredLanguages != nil {
		return prefs.Preferences{Locale: prefs.LocaleFromPreferred(h.preferredLanguages())}
	}
	return prefs.Preferences{Locale: prefs.SystemLocale()}
}

func (h *Host) locale() prefs.Locale { return h.NativePreferences().Locale }

// rawCore and rawPins reach the Core and the pins Start creates.
type rawCore struct{ h *Host }

func (c rawCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	return c.h.Call(ctx, req)
}

func (c rawCore) DataDirectory() string {
	if c.h.core == nil {
		return ""
	}
	return c.h.core.DataDirectory()
}

func (c rawCore) NoteRawKeyReplaced(replaced bool) bool {
	return c.h.core != nil && c.h.core.NoteRawKeyReplaced(replaced)
}

func (c rawCore) PollObservers(ctx context.Context) error {
	if c.h.core == nil {
		return errors.New("AstrLink is not running")
	}
	return c.h.core.PollObservers(ctx)
}

type rawPins struct{ h *Host }

func (p rawPins) Lock() {
	if p.h.pins != nil {
		p.h.pins.Lock()
	}
}

func (p rawPins) Unlock() {
	if p.h.pins != nil {
		p.h.pins.Unlock()
	}
}

func (p rawPins) Apply(account string, status json.RawMessage, action keystore.PinAction) bool {
	return p.h.pins != nil && p.h.pins.Apply(account, status, action)
}

// RegisterServiceTest and CancelServiceTest keep the connection tests
// windows started (control.TestRegistry).
func (h *Host) RegisterServiceTest(owner, serviceID, testID string, cancel func()) (func(), error) {
	if h.core == nil {
		return nil, errors.New("AstrLink is not running")
	}
	return h.core.RegisterServiceTest(owner, serviceID, testID, cancel)
}

func (h *Host) CancelServiceTest(owner, serviceID, testID string) bool {
	return h.core != nil && h.core.CancelServiceTest(owner, serviceID, testID)
}

// GatewayFile is the link of a file the running gateway serves for a task,
// such as a generated image or video, parsed; false for any other link.
func (h *Host) GatewayFile(raw string) (*url.URL, bool) {
	if h.core == nil {
		return nil, false
	}
	return h.core.GatewayFileURL(raw)
}

// IsGatewayFile reports a link of a file the running gateway serves.
func (h *Host) IsGatewayFile(raw string) bool {
	_, ok := h.GatewayFile(raw)
	return ok
}

// OpenURL opens a link in the system browser.
func (h *Host) OpenURL(url string) error { return h.openURL(url) }

// WriteClipboard puts text on the system clipboard, or says why it could
// not.
func (h *Host) WriteClipboard(text string) error { return h.writeClipboard(text) }

func (h *Host) appVersion() string { return buildinfo.Current().Version }

// followSystemLanguages makes the language of a first run, and of native
// prompts before the preferences load, the system's: the languages of
// System Settings on macOS and the display languages on Windows. LANG
// alone, which apps started from the Dock or Finder do not get, left them
// in English.
func (h *Host) followSystemLanguages() {
	if h.preferredLanguages == nil {
		return
	}
	languages := h.preferredLanguages
	prefs.SetSystemLanguages(func() []string { return languages() })
}

// Start loads preferences, starts Core and opens the main window unless
// deferred. It runs on a worker once the app is ready.
func (h *Host) Start() {
	h.followSystemLanguages()
	dirs, err := h.instance.Dirs()
	if err != nil {
		log.Printf("astrlink: unable to resolve the app directories: %v", err)
	}
	h.dirs = dirs
	h.prefs = prefs.Load(dirs.Config, dirs.Data, h.instance.DefaultInferencePort())
	h.pins = keystore.SystemRawKeyPins(dirs.Config)
	resources, err := shell.Resources()
	if err != nil {
		log.Printf("astrlink: unable to resolve the resource directory: %v", err)
	}
	h.core = core.New(core.Config{DataDirectory: dirs.Data, ResourceDirectory: resources, Isolated: h.instance.Isolated})
	values := h.prefs.Values()
	h.core.Configure(values)
	h.reconcileAutostart(values)
	h.applyTheme(values.Theme)

	ctx, stop := context.WithCancel(shell.Context())
	h.stop = stop
	go h.pollObservers(ctx)
	if (values.CoreAutoStart || h.verifyUpdate != nil) && ctx.Err() == nil {
		// The start may wait on a keychain prompt; keep it off the main
		// thread.
		go func() {
			if h.verifyUpdate != nil && h.verifyUpdate(ctx) {
				return
			}
			if !values.CoreAutoStart || ctx.Err() != nil {
				return
			}
			if err := h.core.Start(); err != nil {
				log.Printf("astrlink: unable to start astrlink-core: %v", err)
			}
		}()
	}
	if ctx.Err() != nil {
		return
	}

	if h.deferMainWindow == nil || !h.deferMainWindow(values) {
		if h.OpenMainWindow() == nil {
			return
		}
	}
	h.mu.Lock()
	started := h.started
	h.mu.Unlock()
	for _, fn := range started {
		fn()
	}
}

// OpenMainWindow builds the main window at startup or on demand.
func (h *Host) OpenMainWindow() *shell.Surface {
	w := h.openMainWindow()
	h.mu.Lock()
	h.main = w
	h.mu.Unlock()
	return w
}

// reconcileAutostart makes the login item match the preference, which a
// system settings change or an older release may have moved.
func (h *Host) reconcileAutostart(values prefs.Preferences) {
	actual, err := h.autostart.Enabled()
	if err == nil && actual != values.Autostart {
		err = h.autostart.SetEnabled(values.Autostart)
	}
	if err != nil {
		h.prefs.ReportWarning(prefs.T(values.Locale, "host.autostart.startupCheckFailed", "error", err.Error()))
	}
}

// Shutdown stops the polls and Core before the app quits.
func (h *Host) Shutdown() {
	if h.core == nil {
		return
	}
	h.core.BeginShutdown()
	if h.stop != nil {
		h.stop()
		select {
		case <-h.stopped:
		case <-time.After(observerStopTimeout):
			log.Printf("astrlink: observer polling did not stop within %s; continuing Core shutdown", observerStopTimeout)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.core.StopAndWait(ctx); err != nil {
		log.Printf("astrlink: unable to stop astrlink-core: %v", err)
	}
}

// pollObservers reads what agents do and the privacy warnings while Core
// is ready, until ctx ends.
func (h *Host) pollObservers(ctx context.Context) {
	defer close(h.stopped)
	var cursor core.WarningCursor
	ticker := time.NewTicker(observerPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if view, _ := h.core.View(); view.Phase != core.PhaseReady {
			continue
		}
		// Errors are transient (Core restarting); the next tick retries.
		_ = h.core.PollObservers(ctx)
		core.PollPrivacyWarnings(ctx, h.core, &cursor, h.prefs.Values().Locale, notify)
	}
}

func notify(title, body string) {
	if err := shell.Notify(shell.Context(), shell.NotificationOptions{Title: title, Body: body}); err != nil {
		log.Printf("astrlink: unable to show a notification: %v", err)
	}
}

// PlatformName is the OS as the frontend names it
// (window.__ASTRLINK_DESKTOP_PLATFORM__): macos, linux or windows.
func PlatformName() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

// PreloadScript is what every window's page runs first: its label, the
// platform and the instance it belongs to.
func (h *Host) PreloadScript(label string) string {
	quote := func(s string) string {
		encoded, _ := json.Marshal(s)
		return string(encoded)
	}
	script := shell.Preload(label) +
		"window.__ASTRLINK_DESKTOP_PLATFORM__ = " + quote(PlatformName()) + ";\n" +
		h.instance.InitializationScript() + "\n"
	if h.preload != nil {
		script += h.preload() + "\n"
	}
	return script
}

// openMainWindow opens the main window, hidden until its page is ready.
// macOS keeps the traffic lights over the page; elsewhere the page draws
// its own title bar.
func (h *Host) openMainWindow() *shell.Surface {
	preload := h.PreloadScript(MainLabel)
	if h.mainPreload != nil {
		preload += h.mainPreload()
	}
	w := shell.NewWindow(MainLabel, shell.WindowOptions{Main: true, Title: h.instance.Name(), Preload: preload, Width: 950, Height: 620, MinWidth: 760, MinHeight: 600})
	if w == nil {
		log.Printf("astrlink: cannot create main window, quitting")
		shell.Quit()
		return nil
	}
	if h.mainOpened != nil {
		h.mainOpened(w)
	} else {
		w.OnReadyToShow(w.Show)
	}
	return w
}

// MainWindow returns the main window, or nil before its first build or once closed.
func (h *Host) MainWindow() *shell.Surface {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.main == nil || h.main.IsDestroyed() {
		return nil
	}
	return h.main
}

// Label is the native window label, or empty if there is no window.
func Label(w *shell.Surface) string {
	if w == nil {
		return ""
	}
	return w.Label
}

// SettingsSnapshot is what the settings page shows, for the services that
// save a part of the preferences on their own.
func (h *Host) SettingsSnapshot() SettingsSnapshot { return h.settingsSnapshot() }

// SetQuotaPanelHotkeyStatus also reaches Settings if the platform answers
// after the save returned. A silent launch has no pages to notify.
func (h *Host) SetQuotaPanelHotkeyStatus(status HotkeyStatus) {
	h.mu.Lock()
	h.quotaPanelHotkey = status
	h.mu.Unlock()
	if status.Shortcut != "" {
		_ = QuotaPanelHotkeyChanged.Broadcast(status)
	}
}

// settingsSnapshot is what the settings page shows. The backups are
// rescanned every time, so a backup the user deletes stops showing.
func (h *Host) settingsSnapshot() SettingsSnapshot {
	snapshot := SettingsSnapshot{
		Snapshot:    h.prefs.Snapshot(),
		DataBackups: core.ScanBackupFiles(h.dirs.Data),
	}
	if actual, err := h.autostart.Enabled(); err != nil {
		message := prefs.T(snapshot.Values.Locale, "host.autostart.readFailed", "error", err.Error())
		snapshot.AutostartError = &message
	} else {
		snapshot.AutostartActual = &actual
	}
	if storage := h.core.LocalKeyStorage(); storage != "" {
		snapshot.LocalKeyStorage = &storage
	}
	if key := snapshot.Values.Hotkeys.QuotaPanel; key != "" {
		h.mu.Lock()
		status := h.quotaPanelHotkey
		h.mu.Unlock()
		if status.Shortcut == key {
			snapshot.QuotaPanelHotkey = &status
		}
	}
	return snapshot
}

// updatePreferences saves values, first moving the login item to match and
// moving it back when the save fails, then applies them.
func (h *Host) updatePreferences(values prefs.Preferences) error {
	if err := values.Validate(); err != nil {
		return err
	}
	locale := values.Locale
	previous := h.prefs.Values()
	actual, err := h.autostart.Enabled()
	if err != nil {
		return errors.New(prefs.T(locale, "host.autostart.readFailedUnsaved", "error", err.Error()))
	}
	if values.Autostart != actual {
		if err := h.autostart.SetEnabled(values.Autostart); err != nil {
			key := "host.autostart.disableFailed"
			if values.Autostart {
				key = "host.autostart.enableFailed"
			}
			return errors.New(prefs.T(locale, key, "error", err.Error()))
		}
		reconciled, err := h.autostart.Enabled()
		if err != nil {
			return errors.New(prefs.T(locale, "host.autostart.verifyFailed", "error", err.Error()))
		}
		if reconciled != values.Autostart {
			return errors.New(prefs.T(locale, "host.autostart.mismatch"))
		}
	}
	saved, persistErr := h.prefs.Replace(values)
	if persistErr != nil {
		if values.Autostart == actual {
			return persistErr
		}
		if err := h.autostart.SetEnabled(actual); err != nil {
			return errors.New(prefs.T(locale, "host.autostart.rollbackFailed",
				"persist_error", persistErr.Error(), "rollback_error", err.Error()))
		}
		return errors.New(prefs.T(locale, "host.autostart.rollbackOk", "persist_error", persistErr.Error()))
	}
	// Hooks and Core see the same canonical settings as the next read.
	values = saved.Values
	h.core.Configure(values)
	h.mu.Lock()
	hooks := append([]func(previous, current prefs.Preferences){}, h.preferencesChanged...)
	h.mu.Unlock()
	for _, fn := range hooks {
		fn(previous, values)
	}
	QuotaDisplayModeChanged.Broadcast(string(values.QuotaDisplayMode))
	h.applyTheme(values.Theme)
	ThemePreferenceChanged.Broadcast(string(values.Theme))
	return nil
}

// decorationLayout is GTK's button layout, as gtk-decoration-layout spells
// it, on Linux.
func decorationLayout() *string { return shell.DecorationLayout() }
