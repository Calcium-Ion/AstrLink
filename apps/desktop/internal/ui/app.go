package ui

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/currency"
	"github.com/QuantumNous/astrlink/desktop/internal/devreload"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/toys"
)

const mac = runtime.GOOS == "darwin"

// App runs the windows around the main one and the app's place in the
// system: it places the main window and hides it to the tray, keeps the
// tray and its popover, the trajectory inspectors and the raw access
// approval window, and answers a second launch, links and the session
// lock.
type App struct {
	h            *host.Host
	startup      Startup
	reclaim      *Reclaim
	probeWindows func(context.Context) bool
	tray         *trayController
	quotaHotkey  quotaHotkey
	inspectors   inspectorRegistry
	rates        atomic.Pointer[currency.Rates]
	// toys is the desktop pet, once the host started.
	toys atomic.Pointer[toys.Runtime]

	builds              atomic.Int32
	deferredStartup     atomic.Bool
	setDockVisible      func(bool)
	badges              approvalBadges
	acpNotices          acpNotices
	pluginPresentation  pluginPresentation
	newCredentialWindow func(string, shell.NativeWindowOptions, shell.NativeMount) *shell.Surface
	credentialSlot      credentialSlot
	credentialApproval  *credentialSession // ordered shell callback worker only
	rawNotice           rawNotice
	rawApproval         rawApprovalState
	approvalMu          sync.Mutex
	approvalUpdates     []*approvalUpdate
	notifyApproval      func(context.Context, shell.NotificationOptions) error
	returnForeground    func(*shell.Surface, int) bool
	// notices are the notices shown once.
	notices notices
	// legacyStorage is the main window's script handing the pages what
	// the previous WebViews stored, read once.
	legacyStorage func() string
	legacyRun     legacyRunEntries
	watchSession  func(context.Context)
}

// New returns the app's window runtime and registers its lifecycle hooks.
// Call it on the graph before the host starts.
func New(h *host.Host) *App {
	a := &App{
		h: h, badges: newApprovalBadges(shell.SetBadge),
		setDockVisible: shell.SetDockVisible, notifyApproval: shell.Notify,
		returnForeground:    returnApprovalForeground,
		newCredentialWindow: shell.NewNativeWindow,
		legacyRun:           systemLegacyRunEntries(),
	}
	current.Store(a)
	a.reclaim = NewReclaim(a.lookup)
	a.probeWindows = shell.WebViewsReadyForUpdate
	a.tray = newTray(a)
	a.legacyStorage = sync.OnceValue(func() string { return legacyStorageScript(readLegacyStorage(h.Instance().Identifier())) })
	h.OnMainWindowPreload(a.legacyStorage)
	h.OnPreload(toysPreload)
	a.registerMainWindow()
	h.OnStarted(a.startBackground)
	h.OnRecordsChanged(a.tray.recordsChanged)
	h.OnPreferencesChanged(a.preferencesChanged)
	h.OnRawSealingChanged(a.NotifyRawSealingChanged)

	shell.Current().CloseNotificationsOnShutdown(ApprovalLabel, control.PluginApprovalLabel)
	shell.Current().OnLaunch(a.ShowMain, a.secondInstance, a.openURL, a.notificationPressed)
	shell.Current().OnNotificationAction(func(event shell.NotificationActionEvent) {
		a.notificationAction(h, event)
	})
	return a
}

func (a *App) notificationAction(caller control.Caller, event shell.NotificationActionEvent) {
	switch event.ActionID {
	case "open":
		a.notificationPressed(event.NotificationID)
	case "deny":
		a.acpNotices.deny(shell.Context(), caller, event.NotificationID)
	}
}

func (a *App) notificationPressed(id string) {
	switch {
	case id == hiddenNotificationID:
		a.ShowMain()
	case id == ApprovalLabel:
		a.openApproval(true)
	case id == control.PluginApprovalLabel || strings.HasPrefix(id, control.PluginApprovalLabel+":"):
		shell.CloseNotification(id)
		_ = a.PluginApprovalWindow().Open(true)
	case strings.HasPrefix(id, CredentialApprovalPrefix):
		a.openCredentialApproval(id)
	case strings.HasPrefix(id, resetCreditNotificationPrefix):
		a.tray.navigate("list")
	case strings.HasPrefix(id, acpPermissionPrefix+"config-"):
		a.tray.navigate("acpChanges")
	case strings.HasPrefix(id, acpPermissionPrefix):
		a.tray.navigate(acpActivityPage)
	}
}

// Services are the bound services of windows, the tray, inspectors, files,
// the display currency and the desktop pet
// (src/native-host/commands-window.ts).
func (a *App) Services() []any {
	return []any{MainWindow{a}, Files{a}, Currency{a}, Tray{a}, TrajectoryInspector{a}, Toys{a}}
}

func (a *App) prefs() prefs.Preferences { return a.h.NativePreferences() }

func (a *App) locale() prefs.Locale { return a.prefs().Locale }

// Background services start even if the main window was deferred.
func (a *App) startBackground() {
	ctx := shell.Context()
	shell.Current().Observe(func(context.Context) { a.removeLegacyAutostart() })
	a.startCurrency(ctx)
	a.tray.start(ctx)
	a.applyQuotaHotkey()
	shell.Current().Observe(a.watchResetCredits)
	shell.Current().Observe(a.watchACPPermissions)
	// The native pet can run at silent login without creating any WebView.
	a.startToys(ctx, time.Now)
	lock := a.sessionLock()
	watch := a.watchSession
	if watch == nil {
		watch = lock.Watch
	}
	shell.Current().Observe(watch)
	off := shell.OnResume(func() { lock.Lock("wake") })
	context.AfterFunc(ctx, off)
	if p := buildinfo.Current(); p.Development && p.DevURL != "" {
		go devreload.Run(ctx, p.DevURL, shell.ReloadAll)
	}
}

func (a *App) sessionLock() raw.SessionLock {
	return raw.SessionLock{
		Raw: a.h.Raw(),
		Ready: func() bool {
			manager := a.h.CoreManager()
			if manager == nil {
				return false
			}
			view, _ := manager.View()
			return view.Phase == core.PhaseReady
		},
	}
}

func (a *App) removeLegacyAutostart() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	legacy := legacyAutostart{
		goos:       runtime.GOOS,
		home:       home,
		name:       a.h.Instance().Name(),
		identifier: buildinfo.Current().NativeID,
		xdgConfig:  os.Getenv("XDG_CONFIG_HOME"),
		removeMyGo: !a.prefs().Autostart,
		run:        a.legacyRun,
	}
	removed, err := legacy.Remove()
	for _, entry := range removed {
		log.Printf("astrlink: removed the login entry of the previous release: %s", entry)
	}
	if err != nil {
		log.Printf("astrlink: unable to remove the login entry of the previous release: %v", err)
	}
}

// ---- The main window ----

// startHidden reports whether this launch keeps the main window in the
// tray: a login launch with both autostart preferences on.
func startHidden(values prefs.Preferences, args []string, openedAtLogin bool) bool {
	login := openedAtLogin || slices.Contains(args, LegacyAutostartArg) || slices.Contains(args, legacyLoginArg) || slices.Contains(args, "--nsgo-launched-at-login")
	return values.Autostart && values.AutostartHidden && login
}

func (a *App) registerMainWindow() {
	a.h.DeferMainWindow(func(values prefs.Preferences) bool {
		deferWindow := startHidden(values, os.Args[1:], shell.OpenedAtLogin())
		a.deferredStartup.Store(deferWindow)
		return deferWindow
	})
	a.h.OnMainWindowOpened(a.mainOpened)
	a.h.OnStarted(a.start)
}

// Set the initial Dock visibility before the tray starts. An unavailable
// tray can then restore the Dock so the app remains reachable.
func (a *App) start() {
	if mac && a.setDockVisible != nil && a.h.MainWindow() == nil {
		a.setDockVisible(false)
	}
}

// mainOpened places each main window as it is built, hidden, and shows it.
func (a *App) mainOpened(w *shell.Surface) {
	w.OnClosing(func() { a.mainClosing(w) })
	w.OnClosed(func() { a.windowClosed(host.MainLabel) })
	show := w.Show
	if a.builds.Add(1) > 1 {
		// Built again after the hidden one was released: where it was.
		a.startup.Restore(w)
		show = func() { bringToFront(w) }
	} else {
		if err := a.startup.FitToDisplay(w); err != nil {
			log.Printf("astrlink: unable to size the main window for the current display: %v", err)
		}
		// A deferred first build is an explicit show, just like a rebuild.
		if a.deferredStartup.Load() {
			show = func() { bringToFront(w) }
		}
	}
	w.OnReadyToShow(func() {
		show()
		a.replayPluginApprovalFinished()
	})
}

func (a *App) mainClosing(w *shell.Surface) {
	if shell.Context().Err() != nil {
		return
	}

	if a.prefs().CloseBehavior == prefs.CloseHideToTray {
		if a.tray.available() {
			a.hideMainToTray(w)
		} else {
			w.Minimize()
		}
		return
	}
	// Closing this window alone ends nothing while the tray popover or a
	// pinned inspector is still open.
	shell.Quit()
}

func (a *App) hideMainToTray(w *shell.Surface) {
	a.startup.Remember(w)
	w.Hide()
	a.reclaim.Hidden(host.MainLabel)
	// Hiding a window leaves a regular macOS app in the Dock; an accessory
	// keeps the tray and pinned inspectors.
	if mac && a.setDockVisible != nil {
		a.setDockVisible(false)
	}
	// An inspector following the list must not stay on screen showing a
	// request the operator can no longer reach. Pinned ones stay.
	a.closeUnpinnedInspectors()
	// An in-window toast is not seen once the window hides. A notification
	// says where the window went the first time only: from then on, closing
	// to the tray is what the operator expects of it.
	path := a.noticesPath()
	if !a.notices.Seen(path, noticeHiddenToTray) {
		go a.notifyHidden(path)
	}
}

// notifyHidden shows hiddenNotification, which brings the window back when
// clicked, and keeps that it was shown.
func (a *App) notifyHidden(path string) {
	if err := shell.Notify(shell.Context(), hiddenNotification(a.locale())); err != nil {
		log.Printf("astrlink: unable to show a notification: %v", err)
		return
	}
	if err := a.notices.Record(path, noticeHiddenToTray); err != nil {
		log.Printf("astrlink: unable to keep that the tray notice was shown: %v", err)
	}
}

// noticesPath is the file of the notices shown, none when the config
// directory is unknown.
func (a *App) noticesPath() string {
	if config := a.h.Directories().Config; config != "" {
		return filepath.Join(config, noticesFile)
	}
	return ""
}

// ShowMain brings up the main window, building it on demand after a
// silent launch or after the hidden window was released.
func (a *App) ShowMain() {
	if a.reclaim == nil || a.h == nil {
		return
	}
	if mac && a.setDockVisible != nil {
		a.setDockVisible(true)
	}
	switch a.reclaim.Show(host.MainLabel) {
	case ShowExisting:
		if w := a.h.MainWindow(); w != nil {
			bringToFront(w)
		}
	case ShowBuild:
		a.h.OpenMainWindow()
		a.reclaim.Built(host.MainLabel)
	case ShowPending:
	}
}

func bringToFront(w *shell.Surface) { w.Focus() }

// lookup finds a live window by label, for Reclaim.
func (a *App) lookup(label string) ReclaimedWindow {
	var w *shell.Surface
	switch label {
	case host.MainLabel:
		w = a.h.MainWindow()
	case PopoverLabel:
		w = a.tray.popoverWindow()
	default:
		w = windowByLabel(label)
	}
	if w == nil || w.IsDestroyed() {
		return nil
	}
	return w
}

func windowByLabel(label string) *shell.Surface { return shell.Lookup(label) }

// windowClosed forgets a window that closed and builds it again when a
// show arrived while it was released.
func (a *App) windowClosed(label string) {
	if strings.HasPrefix(label, InspectorLabelPrefix) {
		a.inspectors.mu.Lock()
		a.inspectors.remove(label)
		a.inspectors.mu.Unlock()
	}
	if !a.reclaim.Destroyed(label) || shell.Context().Err() != nil {
		return
	}
	switch label {
	case host.MainLabel:
		go a.ShowMain()
	case PopoverLabel:
		go a.tray.reopen()
	}
}

// ---- Launches and links ----

// secondInstance answers a second launch: it shows the main window unless
// it is a login launch that stays in the tray. Its links reach openURL.
func (a *App) secondInstance(args []string) {
	if startHidden(a.prefs(), args, false) {
		return
	}
	a.ShowMain()
}

// openURL takes the instance's own links; others are not AstrLink's.
func (a *App) openURL(link string) {
	scheme, _, ok := strings.Cut(link, ":")
	if !ok || !strings.EqualFold(scheme, a.h.Instance().LinkScheme()) {
		return
	}
	if !links.deliver(link) {
		// Nothing imports links yet; the window at least comes up.
		a.ShowMain()
	}
}

// linkInbox holds the last link until something takes links.
type linkInbox struct {
	mu      sync.Mutex
	receive func(link string)
	pending string
}

var links linkInbox

// current is the App New returned, which ShowMainWindow brings up.
var current atomic.Pointer[App]

// ShowMainWindow brings the main window up, building it again when the
// hidden one was released, for code that takes links outside the window
// runtime. It does nothing before New.
func ShowMainWindow() {
	if a := current.Load(); a != nil {
		a.ShowMain()
	}
}

// ReceiveLinks hands every link of the instance's scheme
// (astrlink://, astrlink-isolated:// in development) to fn, starting with
// one that arrived before, such as the link the app was launched with. fn
// runs on the lifecycle worker and shows the main window itself
// (ShowMainWindow); one link is confirmed at a time, so only the last one
// waiting is kept.
func ReceiveLinks(fn func(link string)) {
	links.mu.Lock()
	links.receive = fn
	pending := links.pending
	links.pending = ""
	links.mu.Unlock()
	if pending != "" {
		fn(pending)
	}
}

// deliver hands link over, or keeps it; it reports whether it was handed.
func (l *linkInbox) deliver(link string) bool {
	l.mu.Lock()
	receive := l.receive
	if receive == nil {
		l.pending = link
	}
	l.mu.Unlock()
	if receive == nil {
		return false
	}
	receive(link)
	return true
}

// ---- Preferences and the currency ----

type approvalUpdate struct {
	preferences func(prefs.Preferences)
	rawSealing  func()
}

// subscribeApprovalUpdates returns a cleanup for the mounted view's scope.
// Callbacks may run on a host worker and should post updates to that scope.
func (a *App) subscribeApprovalUpdates(preferences func(prefs.Preferences), rawSealing func()) func() {
	sub := &approvalUpdate{preferences: preferences, rawSealing: rawSealing}
	a.approvalMu.Lock()
	a.approvalUpdates = append(a.approvalUpdates, sub)
	a.approvalMu.Unlock()
	return func() {
		a.approvalMu.Lock()
		a.approvalUpdates = slices.DeleteFunc(a.approvalUpdates, func(s *approvalUpdate) bool { return s == sub })
		a.approvalMu.Unlock()
	}
}

func (a *App) approvalSubscribers() []*approvalUpdate {
	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	return slices.Clone(a.approvalUpdates)
}

// NotifyRawSealingChanged asks live raw approval views to refresh their proof state.
func (a *App) NotifyRawSealingChanged() {
	for _, sub := range a.approvalSubscribers() {
		if sub.rawSealing != nil {
			sub.rawSealing()
		}
	}
}

func (a *App) preferencesChanged(previous, current prefs.Preferences) {
	a.applyQuotaHotkey()
	if previous.DisplayCurrency != current.DisplayCurrency || previous.UseSystemProxy != current.UseSystemProxy {
		if rates := a.rates.Load(); rates != nil {
			rates.Wake()
		}
		a.currencyChanged()
	}
	if previous.Locale != current.Locale {
		a.inspectorLocaleChanged(current.Locale)
		// The pet says things.
		if runtime := a.toys.Load(); runtime != nil {
			runtime.PrefsChanged()
		}
	}
	for _, sub := range a.approvalSubscribers() {
		if sub.preferences != nil {
			sub.preferences(current)
		}
	}
	a.tray.preferencesChanged()
}

func (a *App) startCurrency(ctx context.Context) {
	rates := currency.Load(a.h.Directories().Config)
	rates.Choice = func() string { return a.prefs().DisplayCurrency }
	rates.UseSystemProxy = func() bool { return a.prefs().UseSystemProxy }
	system := currency.SystemCurrency(slices.Concat(
		[]string{shell.Region(), currency.PosixLocale(os.Getenv)},
		shell.PreferredLanguages()))
	rates.System = func() string { return system }
	rates.Changed = a.currencyChanged
	a.rates.Store(rates)
	go rates.Run(ctx)
}

// display is the currency amounts show in, USD before the rates load.
func (a *App) display() currency.Display {
	if rates := a.rates.Load(); rates != nil {
		return rates.Display()
	}
	return currency.USD()
}

func (a *App) currencyChanged() {
	_ = host.DisplayCurrencyChanged.Broadcast(a.display())
	a.tray.refresh()
}
