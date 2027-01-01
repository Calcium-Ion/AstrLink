package ui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/darwin"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
	"github.com/QuantumNous/astrlink/desktop/internal/widget"
)

// PopoverLabel identifies the retained native tray panel.
const PopoverLabel = "tray-popover"

const (
	schedulerTick         = 5 * time.Second
	localRefreshHidden    = 30 * time.Second
	planRefreshVisible    = 120 * time.Second
	planRefreshBackground = 300 * time.Second
	clickRefreshDebounce  = 10 * time.Second
	// digestTimeout bounds one collection; the panel keeps its numbers
	// past it.
	digestTimeout = 45 * time.Second
	copiedFlash   = 1500 * time.Millisecond
	// popoverReopenGuard: the press on the tray icon that closed the
	// popover must not open it again with the click that follows.
	popoverReopenGuard = 350 * time.Millisecond
	// popoverHandoffTimeout is how long a dismissal waits for the app it
	// hands the foreground to before it hides the popover anyway.
	popoverHandoffTimeout = 400 * time.Millisecond
	// menuRelease is how long the panel waits to open from the Linux tray
	// menu. The desktop's panel draws that menu and holds the keyboard
	// while it shows, and tells the click before it lets go: a panel shown
	// at once does not get the keyboard, and closes only as it loses it.
	menuRelease = 200 * time.Millisecond
	popoverGap  = 2
)

// The panel opens from the tray menu on Linux, whose tray reports no
// clicks; the shell places a panel in the middle of the primary display's
// work area there.
const linuxMenu = runtime.GOOS == "linux"

//go:embed icons/*.png
var icons embed.FS

// iconFor is the image of a state, and whether macOS tints it as a
// template. Running is the template glyph; idle is a fixed black glyph and
// watched a light one with a red badge, which a template would lose.
// Windows and Linux get the color mark.
func iconFor(state TrayIconState) ([]byte, bool) {
	name := "icons/color-" + string(state) + ".png"
	if mac {
		name = "icons/mac-" + string(state) + ".png"
	}
	png, err := icons.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return png, mac && state == TrayReady
}

// planRefresh is how a refresh treats the upstream plan quota lookups.
type planRefresh struct {
	kind   planKind
	maxAge time.Duration
}

type planKind int

const (
	// planReuse reuses whatever is cached, however old; never upstream.
	planReuse planKind = iota
	// planIfOlder calls upstream unless the cache is younger than maxAge.
	planIfOlder
	// planForce calls upstream now, and has Core skip its own snapshot.
	planForce
)

func ifOlderThan(age time.Duration) planRefresh { return planRefresh{kind: planIfOlder, maxAge: age} }

func (p planRefresh) strongest(other planRefresh) planRefresh {
	if other.kind > p.kind || (p.kind == planIfOlder && other.kind == planIfOlder && other.maxAge < p.maxAge) {
		return other
	}
	return p
}

// trayController keeps the tray icon, its popover and the usage digest
// the popover shows.
type trayController struct {
	a                 *App
	now               func() time.Time
	after             func(time.Duration, func())
	view              func() core.View
	preferences       func() prefs.Preferences
	writeClipboard    func(string) error
	rawAccess         raw.Grants
	onMain            func(func())
	enqueue           func(func())
	frontmostOtherApp func() int
	returnForeground  func(int) bool
	usageAPI          control.API

	mu       sync.Mutex
	tray     *shell.Tray
	popover  *shell.Surface
	model    *TrayModel
	menuKey  string
	digest   *UsageDigest
	digestAt time.Time
	// Keep successful reads separate from attempts so failures do not
	// make old numbers look fresh or retry on every local tick.
	subscriptionsAttemptAt  time.Time
	subscriptionsAt         time.Time
	lastClickRefresh        time.Time
	refreshing              bool
	retryPlans              planRefresh // strongest policy requested during this collection
	sourceGeneration        uint64
	coreGeneration          uint64
	session                 *trayNativeSession
	quotaPanel              *quotaPanelSession
	presented               bool
	presentation            uint64
	acpTurns, acpConfigs    int
	credentialPending       *traypanel.PendingCredential
	copyFeedback, copyError bool
	copyGeneration          uint64
	copyTail                <-chan struct{}
	grants                  trayGrants
	popoverHiddenAt         time.Time
	// returnTo is the app the popover took the foreground from (macOS).
	returnTo int
	// handoff: a dismissal waits for that app to take the foreground.
	handoff bool
	// navigation is the page last asked of the main window, until it
	// takes it.
	navigation  *string
	copiedUntil time.Time
	// widget feeds the macOS desktop widget; nil without one.
	widget *widget.Feed
	// widgetPlans is the last plan read the widget can show, read at
	// widgetReadAt (zero for none). It outlives the digest: a stopped
	// gateway leaves the widget its last numbers, which it marks as old.
	widgetPlans      []SubscriptionDigest
	widgetReadAt     time.Time
	widgetPublishSeq uint64

	// Never take mu while publishing. Snapshot order is reserved under mu.
	widgetPublishMu      sync.Mutex
	lastWidgetPublishSeq uint64
}

func newTray(a *App) *trayController {
	t := &trayController{
		a: a, now: time.Now, preferences: a.prefs,
		writeClipboard: a.h.WriteClipboard, rawAccess: raw.Grants{Raw: a.h.Raw()},
		onMain: shell.OnMain, enqueue: shell.Enqueue,
		frontmostOtherApp: darwin.FrontmostOtherApp, returnForeground: darwin.ReturnForeground,
		usageAPI: control.API{Caller: a.h},
		after:    func(d time.Duration, f func()) { time.AfterFunc(d, f) },
	}
	t.view = t.coreView
	return t
}

func (t *trayController) coreView() core.View {
	if manager := t.a.h.CoreManager(); manager != nil {
		view, _ := manager.View()
		return view
	}
	return core.View{Phase: core.PhaseStopped}
}

func (t *trayController) currentModel() TrayModel {
	values := t.preferences()
	t.mu.Lock()
	digest, pending := t.digest, t.credentialPending
	t.mu.Unlock()
	model := trayModel(t.view(), values.Tray, digest, values.Locale, values.QuotaDisplayMode, t.a.display(), mac)
	if pending != nil {
		model.credentialID = pending.ID
		if device := pending.RemoteDeviceName; device != "" {
			model.Tooltip = prefs.T(values.Locale, "tray.remoteCredentialPendingTitle", "device", device) + "\n" +
				prefs.T(values.Locale, "tray.remoteCredentialPendingSummary", "device", device)
		}
	}
	return model
}

func (t *trayController) widgetFeed() *widget.Feed {
	if t.widget != nil {
		return t.widget
	}
	return widget.Default()
}

// start builds the tray icon and starts following Core and the usage
// ticker, until ctx ends.
func (t *trayController) start(ctx context.Context) {
	model := t.currentModel()
	png, template := iconFor(model.Icon)
	options := shell.TrayOptions{Icon: png, Template: template, Tooltip: model.Tooltip, Unavailable: t.unavailable}
	if mac && model.Title != nil {
		options.Title = *model.Title
	}
	var menuKey string
	if linuxMenu {
		options.Menu, menuKey = t.menu(model)
	} else {
		options.Click = t.toggle
		options.DoubleClick = t.openMain
	}
	tray, err := shell.NewTray(options)
	if err != nil {
		log.Printf("astrlink: unable to show the tray icon: %v", err)
		t.unavailable()
	}
	t.mu.Lock()
	t.tray, t.model, t.menuKey = tray, &model, menuKey
	t.mu.Unlock()
	go t.watchCore(ctx)
	go t.schedule(ctx)
}

func (t *trayController) available() bool { t.mu.Lock(); defer t.mu.Unlock(); return t.tray.Visible() }
func (t *trayController) unavailable() {
	if t.available() {
		return
	}
	// macOS also reports an auto-hidden menu bar as unavailable. Keep the
	// Dock reachable without activating a window over another full-screen app.
	if mac {
		shell.SetDockVisible(true)
		return
	}
	if w := t.a.h.MainWindow(); w == nil || !w.IsVisible() {
		t.a.ShowMain()
	}
}

// menu is the Linux tray menu: the status as a disabled row, gateway
// controls for the current phase, the panel and the window actions. Its
// key changes whenever anything it shows does.
func (t *trayController) menu(model TrayModel) ([]shell.MenuItem, string) {
	values := t.preferences()
	locale := values.Locale
	phase := t.view().Phase
	item := func(key string, click func()) shell.MenuItem { return shell.Action(prefs.T(locale, key), click) }
	items := []shell.MenuItem{{Label: model.Tooltip, Disabled: true}}
	if id := model.credentialID; id != "" {
		items = append(items,
			item("tray.credentialOpen", func() { t.a.FocusCredentialApproval(id) }),
			item("tray.credentialDeny", func() { t.a.denyCurrentCredentialApproval(id) }))
	}
	if values.Tray.GatewayControls {
		switch phase {
		case core.PhaseReady:
			items = append(items, shell.Separator(),
				item("host.tray.core.restart", func() { t.runCore(CoreRestart) }),
				item("host.tray.core.stop", func() { t.runCore(CoreStop) }))
		case core.PhaseStopped, core.PhaseExited, core.PhaseError:
			items = append(items, shell.Separator(),
				item("host.tray.core.start", func() { t.runCore(CoreStart) }))
		}
	}
	items = append(items, shell.Separator(),
		item("host.tray.panel", func() { t.after(menuRelease, t.reopen) }),
		item("host.tray.show", t.a.ShowMain),
		item("host.tray.settings", func() { t.navigate("settings") }),
		item("host.tray.quit", shell.Quit))
	key := string(locale) + "\x00" + model.Tooltip + "\x00" + string(phase) + "\x00" + model.credentialID
	if values.Tray.GatewayControls {
		key += "\x00controls"
	}
	return items, key
}

// refresh derives the icon again, shows it when it changed, and hands an
// open popover a fresh snapshot.
func (t *trayController) refresh() {
	t.refreshChrome()
	t.refreshGrants(false)
	t.pushNative()
}

func (t *trayController) refreshChrome() {
	model := t.currentModel()
	var menu []shell.MenuItem
	var menuKey string
	if linuxMenu {
		menu, menuKey = t.menu(model)
	}
	t.mu.Lock()
	tray := t.tray
	changed := t.model == nil || !t.model.equal(model)
	menuChanged := linuxMenu && menuKey != t.menuKey
	t.model = &model
	t.menuKey = menuKey
	plans, readAt := t.widgetPlans, t.widgetReadAt
	t.widgetPublishSeq++
	seq := t.widgetPublishSeq
	t.mu.Unlock()
	t.pushQuotaPanel()
	if !readAt.IsZero() {
		values := t.preferences()
		t.publishWidget(seq, widget.NewSnapshot(widgetPlans(plans), readAt, values.Locale, values.QuotaDisplayMode))
	}
	if tray != nil && (changed || menuChanged) {
		t.render(tray, model, menu)
	}
}

func (t *trayController) publishWidget(seq uint64, snapshot widget.Snapshot) {
	t.widgetPublishMu.Lock()
	defer t.widgetPublishMu.Unlock()
	if seq <= t.lastWidgetPublishSeq {
		return
	}
	t.widgetFeed().Publish(snapshot)
	t.lastWidgetPublishSeq = seq
}

func (t *trayController) render(tray *shell.Tray, model TrayModel, menu []shell.MenuItem) {
	png, template := iconFor(model.Icon)
	tray.SetIcon(png, template)
	tray.SetTooltip(model.Tooltip)
	if mac {
		t.mu.Lock()
		if !t.now().Before(t.copiedUntil) {
			t.restoreTitleLocked()
		}
		t.mu.Unlock()
	}
	if menu != nil {
		tray.SetMenu(menu)
	}
}

// SetTitle posts asynchronously. Queue every title under mu so a delayed
// render or an expired flash cannot overwrite a newer copy.
func (t *trayController) restoreTitleLocked() {
	t.copiedUntil = time.Time{}
	if t.tray != nil && t.model != nil {
		t.tray.SetTitle(deref(t.model.Title))
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// snapshot is what the popover renders, for the stored tray preferences
// or a draft of them.
func (t *trayController) snapshot(draft *prefs.TrayPreferences) TrayStateSnapshot {
	values := t.preferences()
	tray := values.Tray
	if draft != nil {
		tray = *draft
	}
	t.mu.Lock()
	digest := t.digest
	var age *uint64
	if !t.digestAt.IsZero() {
		ms := uint64(max(t.now().Sub(t.digestAt).Milliseconds(), 0))
		age = &ms
	}
	icon := t.tray
	t.mu.Unlock()
	if digest != nil {
		copied := *digest
		digest = &copied
	}
	return TrayStateSnapshot{
		AppVersion:   buildinfo.Current().Version,
		Platform:     host.PlatformName(),
		View:         t.view(),
		Digest:       digest,
		DigestAgeMS:  age,
		Tray:         tray,
		PopoverBelow: popoverBelow(icon),
	}
}

// popoverBelow is whether the popover hangs below the tray icon (a menu
// bar) or rises above it (a taskbar at the bottom).
func popoverBelow(tray *shell.Tray) bool {
	if tray == nil || linuxMenu {
		return true
	}
	bounds := tray.Bounds()
	if bounds.Width == 0 && bounds.Height == 0 {
		return true
	}
	work := shell.DisplayMatching(bounds).WorkArea
	if work.Width == 0 {
		return true
	}
	return anchorBelow(box(bounds), box(work))
}

func box(r shell.Rectangle) Box {
	return Box{X: float64(r.X), Y: float64(r.Y), Width: float64(r.Width), Height: float64(r.Height)}
}

// ---- The popover ----

func (t *trayController) popoverWindow() *shell.Surface {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.popover == nil || t.popover.IsDestroyed() {
		return nil
	}
	return t.popover
}

func (t *trayController) popoverVisible() bool {
	w := t.popoverWindow()
	return w != nil && w.IsVisible()
}

// toggle answers a click on the tray icon.
func (t *trayController) toggle() {
	if t.popoverVisible() {
		t.dismiss()
		return
	}
	t.mu.Lock()
	closedByThisClick := !t.popoverHiddenAt.IsZero() && t.now().Sub(t.popoverHiddenAt) < popoverReopenGuard
	t.mu.Unlock()
	if !closedByThisClick {
		t.open()
	}
}

// open shows the popover, building it when the hidden one was released.
func (t *trayController) open() {
	t.mu.Lock()
	tray := t.tray
	t.mu.Unlock()
	if tray == nil {
		t.a.ShowMain()
		return
	}
	switch t.a.reclaim.Show(PopoverLabel) {
	case ShowExisting:
		t.present()
	case ShowBuild:
		w := t.buildPopover(tray)
		t.a.reclaim.Built(PopoverLabel)
		if w == nil {
			t.a.ShowMain()
			return
		}
		t.present()
	case ShowPending:
	}
}

// reopen opens the popover a click asked for while it was released.
func (t *trayController) reopen() { t.enqueue(t.open) }

func (t *trayController) hide() {
	if w := t.popoverWindow(); w != nil && w.IsVisible() {
		w.Hide()
	}
}

// dismiss closes the popover at the operator's request: Escape, its close
// button, a click beside the panel or on the tray icon. Hiding the key
// window of the active app makes macOS raise the app's next window, so
// the main window would jump in front of what the operator was using.
// When the popover took the foreground from another app, that app gets it
// back first, and the popover hides as AstrLink deactivates.
func (t *trayController) dismiss() {
	if !t.popoverVisible() {
		return
	}
	t.mu.Lock()
	if !t.presented || t.handoff {
		t.mu.Unlock()
		return
	}
	w, generation := t.popover, t.presentation
	returnTo := t.returnTo
	t.returnTo = 0
	t.mu.Unlock()
	handed := false
	if returnTo > 0 {
		t.onMain(func() { handed = t.returnForeground(returnTo) })
	}
	if !handed {
		w.Hide()
		return
	}
	t.mu.Lock()
	t.handoff = true
	t.mu.Unlock()
	t.after(popoverHandoffTimeout, func() {
		t.enqueue(func() {
			t.mu.Lock()
			pending := t.popover == w && t.presentation == generation && t.handoff && t.presented
			if pending {
				t.handoff = false
			}
			t.mu.Unlock()
			if pending {
				w.Hide()
			}
		})
	})
}

// closing answers the popover closing as a menu does. A dismissal waiting
// for the other app to take the foreground ends here; otherwise it is
// dismissed.
func (t *trayController) closing() {
	t.mu.Lock()
	handoff := t.handoff
	t.mu.Unlock()
	if handoff {
		t.hide()
		return
	}
	t.dismiss()
}

// ---- Actions ----

func (t *trayController) openMain() {
	t.hide()
	t.a.ShowMain()
}

// perform runs an action the popover asks for.
func (t *trayController) perform(action TrayAction) error {
	switch action.Kind {
	case TrayOpen:
		t.openMain()
	case TrayNavigate:
		t.hide()
		t.navigate(action.Page)
	case TrayCopyAddress:
		return t.copyAddress()
	case TrayCore:
		t.runCore(action.Op)
	case TrayRefresh:
		// An explicit refresh means now, plans included.
		t.requestRefresh(true, planRefresh{kind: planForce})
		t.refreshGrants(true)
	case TrayRawAccess:
		t.hide()
		t.a.openApproval(true)
	case TrayQuit:
		shell.Quit()
	}
	return nil
}

// navigate keeps the page for the main window to take: a window built
// again listens only once it loaded.
func (t *trayController) navigate(page string) {
	t.mu.Lock()
	t.navigation = &page
	t.mu.Unlock()
	t.a.ShowMain()
	if w := t.a.h.MainWindow(); w != nil {
		_ = host.TrayNavigate.Emit(w, struct{}{})
	}
}

func (t *trayController) takeNavigation() *string {
	t.mu.Lock()
	defer t.mu.Unlock()
	page := t.navigation
	t.navigation = nil
	return page
}

func (t *trayController) runCore(op CoreOp) {
	manager := t.a.h.CoreManager()
	if manager == nil {
		return
	}
	go func() {
		var err error
		switch op {
		case CoreStart:
			// It may wait on a keychain prompt.
			err = manager.Start()
		case CoreStop:
			err = manager.StopAndWait(context.Background())
		case CoreRestart:
			err = manager.Restart(context.Background())
		}
		if err != nil {
			log.Printf("astrlink: unable to %s astrlink-core from the tray: %v", op, err)
		}
	}()
}

func (t *trayController) copyAddress() error {
	run := t.prepareCopy()
	return run()
}

// Reserve the click in worker order before starting a clipboard operation.
func (t *trayController) prepareCopy() func() error {
	t.mu.Lock()
	// Goroutines can start out of order. Chain writes by reservation so
	// slow clipboard I/O never blocks the shell worker or overtakes a click.
	previous, done := t.copyTail, make(chan struct{})
	t.copyTail = done
	t.copyGeneration++
	generation, presentation := t.copyGeneration, t.presentation
	t.mu.Unlock()
	view := t.view()
	locale := t.preferences().Locale
	return func() error {
		if previous != nil {
			<-previous
		}
		var err error
		if view.InferenceURL == nil {
			err = errors.New(prefs.T(locale, "host.sidecar.notReady"))
		} else {
			err = t.writeClipboard(*view.InferenceURL)
		}
		close(done)
		t.mu.Lock()
		if generation != t.copyGeneration {
			t.mu.Unlock()
			return err
		}
		if presentation == t.presentation && t.presented {
			t.copyFeedback, t.copyError = err == nil, err != nil
		}
		if mac && t.tray != nil {
			if err == nil {
				t.copiedUntil = t.now().Add(copiedFlash)
				t.tray.SetTitle(prefs.T(locale, "host.tray.copied"))
			} else if !t.copiedUntil.IsZero() {
				t.restoreTitleLocked()
			}
		}
		until := t.copiedUntil
		t.mu.Unlock()
		t.pushNative()
		if err != nil {
			return err
		}
		t.after(copiedFlash, func() {
			t.mu.Lock()
			clear := generation == t.copyGeneration && presentation == t.presentation && t.copyFeedback
			if clear {
				t.copyFeedback = false
			}
			if mac && generation == t.copyGeneration && !until.IsZero() && t.copiedUntil.Equal(until) {
				t.restoreTitleLocked()
			}
			t.mu.Unlock()
			if clear {
				t.pushNative()
			}
		})
		return nil
	}
}

// ---- The usage digest ----

func (t *trayController) recordsChanged() {
	// Invalidate any read of the old records. Its defer will start a
	// replacement once the slot is free, even after a recent tray click.
	t.mu.Lock()
	t.sourceGeneration++
	busy := t.refreshing
	t.mu.Unlock()
	if !busy {
		t.requestRefresh(false, planRefresh{kind: planReuse})
	}
}

func (t *trayController) preferencesChanged() {
	t.mu.Lock()
	t.sourceGeneration++
	t.mu.Unlock()
	t.refresh()
	t.requestRefresh(true, planRefresh{kind: planReuse})
}

// requestRefresh schedules a usage refresh. A click is debounced; a state
// change is not.
func (t *trayController) requestRefresh(immediate bool, plans planRefresh) {
	// A local-only refresh after a records change must neither consume
	// nor be suppressed by the debounce for clicks that refresh plans.
	t.mu.Lock()
	if plans.kind == planForce {
		t.subscriptionsAttemptAt = time.Time{}
	}
	if !immediate && plans.kind != planReuse {
		now := t.now()
		if !t.lastClickRefresh.IsZero() && now.Sub(t.lastClickRefresh) < clickRefreshDebounce {
			t.mu.Unlock()
			return
		}
		t.lastClickRefresh = now
	}
	busy := t.mergeRefreshLocked(plans)
	t.mu.Unlock()
	if !busy {
		go t.refreshUsage(shell.Context(), plans)
	}
}

// Coalesce requests arriving during collection. If the digest is invalidated,
// its replacement must honor both the original and any stronger policy.
func (t *trayController) mergeRefreshLocked(plans planRefresh) bool {
	if t.refreshing {
		t.retryPlans = t.retryPlans.strongest(plans)
	}
	return t.refreshing
}

// tickPlan is what a scheduler tick does: false skips it, otherwise the
// local numbers are read and plans follow the policy.
func (t *trayController) tickPlan(visible bool, menubar prefs.TrayMenubarText) (planRefresh, bool) {
	if visible {
		return ifOlderThan(planRefreshVisible), true
	}
	t.mu.Lock()
	now := t.now()
	localDue := t.digestAt.IsZero() || now.Sub(t.digestAt) >= localRefreshHidden
	plansDue := t.subscriptionsAttemptAt.IsZero() || now.Sub(t.subscriptionsAttemptAt) >= planRefreshBackground
	t.mu.Unlock()
	if !localDue {
		return planRefresh{}, false
	}
	// The menu bar, floating panel and placed widget show plan figures,
	// so they get a background cadence, and nothing faster.
	if (menubar == prefs.MenubarSubscription || t.widgetFeed().Placed() || t.quotaPanelOpen()) && plansDue {
		return ifOlderThan(planRefreshBackground), true
	}
	return planRefresh{kind: planReuse}, true
}

func (t *trayController) schedule(ctx context.Context) {
	ticker := time.NewTicker(schedulerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if plans, ok := t.tickPlan(t.popoverVisible(), t.preferences().Tray.MenubarText); ok {
			t.refreshUsage(ctx, plans)
		}
	}
}

func (t *trayController) readyGeneration(start uint64) bool {
	cur := t.view()
	return cur.Phase == core.PhaseReady && (start == 0 || cur.Generation == 0 || cur.Generation == start)
}

// refreshUsage collects the digest while the gateway is ready and shows
// it. One runs at a time.
func (t *trayController) refreshUsage(ctx context.Context, plans planRefresh) {
	startView := t.view()
	if startView.Phase != core.PhaseReady {
		return
	}
	startCoreGen := startView.Generation
	t.mu.Lock()
	if t.mergeRefreshLocked(plans) {
		t.mu.Unlock()
		return
	}
	t.refreshing = true
	t.retryPlans = plans
	generation, coreGen := t.sourceGeneration, t.coreGeneration
	var previous []SubscriptionDigest
	previousAt := t.subscriptionsAt
	if t.digest != nil {
		previous = t.digest.Subscriptions
	}
	t.mu.Unlock()
	usage := collectedUsage(t.preferences().Tray, t.widgetFeed().Placed() || t.quotaPanelOpen())
	// Local reads can outlive the panel that requested the plans.
	beginSubscriptions := func() bool {
		popoverVisible := t.popoverVisible()
		tray := t.preferences().Tray
		activeConsumer := (popoverVisible && tray.Usage.SubscriptionWindows) ||
			tray.MenubarText == prefs.MenubarSubscription ||
			t.widgetFeed().Placed()
		t.mu.Lock()
		defer t.mu.Unlock()
		if generation != t.sourceGeneration || !t.readyGeneration(startCoreGen) {
			return false
		}
		demand := activeConsumer || t.quotaPanel.open() || (plans.kind == planForce && tray.Usage.SubscriptionWindows)
		usage.SubscriptionWindows = demand
		if !demand {
			return false
		}
		now := t.now()
		if plans.kind == planIfOlder && !t.subscriptionsAttemptAt.IsZero() && now.Sub(t.subscriptionsAttemptAt) < plans.maxAge {
			return false
		}
		t.subscriptionsAttemptAt = now
		return true
	}
	// Whatever happens below, the next refresh must be allowed to run.
	defer func() {
		t.mu.Lock()
		t.refreshing = false
		retryPlans := t.retryPlans
		// Opening the panel may have joined a collection with an equally
		// strong policy but no consumer when usage was selected.
		missedPlans := !usage.SubscriptionWindows && t.quotaPanel.open()
		retry := generation != t.sourceGeneration || retryPlans != plans || missedPlans
		t.mu.Unlock()
		t.pushNative()
		t.pushQuotaPanel()
		if retry && ctx.Err() == nil && t.view().Phase == core.PhaseReady {
			t.requestRefresh(true, retryPlans)
		}
	}()

	t.pushNative()
	t.pushQuotaPanel()
	var digest *UsageDigest
	var subscriptionsAt time.Time
	if usage.NeedsAnything() {
		collectCtx, cancel := context.WithTimeout(ctx, digestTimeout)
		collected, at := collectDigest(collectCtx, &t.usageAPI, usage, previous, previousAt, plans, t.now(), beginSubscriptions)
		timedOut := errors.Is(collectCtx.Err(), context.DeadlineExceeded)
		cancel()
		if timedOut {
			log.Printf("astrlink: the tray's usage digest took over %s; keeping the previous numbers", digestTimeout)
			return
		}
		if ctx.Err() != nil {
			return
		}
		digest, subscriptionsAt = &collected, at
	}
	if !t.readyGeneration(startCoreGen) {
		return
	}
	if stored, plansStored := t.storeDigest(generation, coreGen, startCoreGen, digest, previousAt, subscriptionsAt); stored {
		t.refresh()
	} else if plansStored {
		t.refreshChrome()
		t.pushNative()
		t.pushQuotaPanel()
	}
}

// Core, records and preferences can change while collection waits for upstream.
// Presentation-only preference changes do not invalidate valid subscription
// results from the same Core process.
func (t *trayController) storeDigest(generation, coreGen, startCoreGen uint64, digest *UsageDigest, previousAt, subscriptionsAt time.Time) (stored, plansStored bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.coreGeneration != coreGen || !t.readyGeneration(startCoreGen) {
		return false, false
	}
	now := t.now()
	if digest != nil && (t.sourceGeneration == generation || digest.subscriptionServices != nil) {
		if plans, ok := widgetRead(*digest, previousAt, subscriptionsAt); ok {
			t.widgetPlans, t.widgetReadAt = plans, now
			t.subscriptionsAt = subscriptionsAt
			plansStored = true
			if t.sourceGeneration != generation {
				if t.digest != nil {
					updated := *t.digest
					updated.Subscriptions = plans
					t.digest = &updated
				} else {
					t.digest = &UsageDigest{Subscriptions: plans}
				}
			}
		}
	}
	if t.sourceGeneration != generation {
		return false, plansStored
	}
	t.digest, t.digestAt, t.subscriptionsAt = digest, now, subscriptionsAt
	return true, plansStored
}

// widgetRead is the plans a refresh just read for the desktop widget: a
// new read, or a fresh service list with no plans in it. A cached read
// changes nothing, and an empty read with plans listed is a failed lookup,
// after which the widget keeps its last numbers.
func widgetRead(digest UsageDigest, previousAt, subscriptionsAt time.Time) ([]SubscriptionDigest, bool) {
	if !subscriptionsAt.IsZero() && !subscriptionsAt.Equal(previousAt) {
		return digest.Subscriptions, true
	}
	if digest.subscriptionServices != nil && *digest.subscriptionServices == 0 {
		return []SubscriptionDigest{}, true
	}
	return nil, false
}

// widgetPlans is the digest's plans as the widget snapshot lists them.
func widgetPlans(plans []SubscriptionDigest) []widget.Plan {
	out := make([]widget.Plan, 0, len(plans))
	for _, plan := range plans {
		windows := make([]widget.Window, 0, len(plan.Windows))
		for _, w := range plan.Windows {
			windows = append(windows, widget.Window{
				Label: w.Label, LimitWindowSeconds: w.LimitWindowSeconds, Secondary: w.Secondary,
				UsedPercent: w.UsedPercent, ResetAt: w.ResetAt,
			})
		}
		out = append(out, widget.Plan{ID: plan.ID, Name: plan.Name, Kind: plan.Kind, Windows: windows})
	}
	return out
}

// collectDigest reads only what the enabled cards need. Local numbers are
// always read; plan windows follow plans against the cached ones.
func collectDigest(ctx context.Context, api *control.API, usage prefs.TrayUsagePreferences,
	previous []SubscriptionDigest, previousAt time.Time, plans planRefresh, now time.Time, beginSubscriptions func() bool) (UsageDigest, time.Time) {
	digest := newDigest()
	windows := localWindowsAt(now, localTimeZone())
	summaries := control.Usage{API: api}
	read := func(raw json.RawMessage, err error) (object, bool) {
		if err != nil {
			return nil, false
		}
		return objectOf(raw)
	}

	if usage.NeedsUsageSummary() {
		if summary, ok := read(summaries.GetUsageSummary(ctx, windows.todayFrom, windows.todayTo, windows.timeZone, "hour")); ok {
			digest.Today = totalsFrom(summary)
			digest.HourlyTokens = hourlyFrom(summary)
			if usage.TopModel {
				var total int64
				if digest.Today != nil {
					total = digest.Today.TotalTokens
				}
				digest.TopModel = topGroup(summary, total)
			}
		}
		if usage.CompareYesterday {
			if summary, ok := read(summaries.GetUsageSummary(ctx, windows.yesterdayFrom, windows.todayFrom, windows.timeZone, "day")); ok {
				if totals := totalsFrom(summary); totals != nil {
					digest.YesterdayTokens = &totals.TotalTokens
				}
			}
		}
	}

	if usage.Cost {
		input, _ := json.Marshal(map[string]string{"from": windows.todayFrom, "to": windows.todayTo})
		if summary, ok := read(control.Pricing{API: api}.Pricing(ctx, "summary", nil, input)); ok {
			digest.CostToday = costFrom(summary)
		}
	}

	if usage.Privacy {
		if summary, ok := read(summaries.GetPrivacySummary(ctx, windows.todayFrom, windows.todayTo, windows.timeZone, "day")); ok {
			// Read beside the counts, so the card can say protection is
			// off instead of showing zeros that look like a clean day.
			var enabled *bool
			if record, err := (control.Privacy{API: api}).GetPrivacyPolicy(ctx); err == nil {
				if policy, ok := objectOf(record.Policy); ok {
					if value, ok := field[bool](policy, "enabled"); ok {
						enabled = &value
					}
				}
			}
			digest.Privacy = privacyFrom(summary, enabled)
		}
	}

	if usage.TopClient {
		tokens, tokensOK := read(control.Tokens{API: api}.ListAccessTokens(ctx))
		tokenUsage, usageOK := read(summaries.ListAccessTokenUsage(ctx, windows.todayFrom))
		if tokensOK && usageOK {
			digest.TopClient = topClientFrom(tokens, tokenUsage)
		}
	}

	if usage.LastRequest {
		if page, ok := read(control.Records{API: api}.ListRequestRecords(ctx, json.RawMessage(`{"limit":1}`))); ok {
			digest.LastRequest = lastRequestFrom(page)
		}
	}

	if usage.MonthTotal {
		if summary, ok := read(summaries.GetUsageSummary(ctx, windows.monthFrom, windows.todayTo, windows.timeZone, "day")); ok {
			if totals := totalsFrom(summary); totals != nil {
				digest.MonthTokens = &totals.TotalTokens
			}
		}
	}

	// A skipped lookup keeps the cache, including when the last consumer
	// disappeared during a local read. Only successful reads advance its age.
	digest.Subscriptions = previous
	if !usage.SubscriptionWindows || plans.kind == planReuse ||
		(plans.kind == planIfOlder && len(previous) > 0 && !previousAt.IsZero() && now.Sub(previousAt) < plans.maxAge) ||
		!beginSubscriptions() {
		return digest, previousAt
	}
	subscriptions, listed := collectSubscriptions(ctx, control.Services{API: api}, plans.kind == planForce)
	digest.Subscriptions, digest.subscriptionServices = subscriptions, listed
	if len(subscriptions) > 0 || listed != nil && *listed == 0 {
		return digest, now
	}
	return digest, previousAt
}

// collectSubscriptions reads the plans of the plan-backed services side by
// side, in the order Core lists them.
func collectSubscriptions(ctx context.Context, services control.Services, fresh bool) ([]SubscriptionDigest, *int) {
	page, err := services.ListServices(ctx)
	if err != nil {
		return []SubscriptionDigest{}, nil
	}
	listed := subscriptionServices(page.Items)
	count := len(listed)
	results := make([]*SubscriptionDigest, len(listed))
	var wg sync.WaitGroup
	for i, service := range listed {
		wg.Go(func() {
			usage, err := services.GetServiceUsage(ctx, service.id, &fresh)
			if err != nil {
				// The panel omits the plan until a refresh succeeds.
				log.Printf("astrlink: subscription usage of %s unavailable: %v", service.id, err)
				return
			}
			if parsed, ok := objectOf(usage); ok {
				if digest := subscriptionFrom(service.name, service.kind, parsed); digest != nil {
					digest.ID = service.id
					results[i] = digest
				}
			}
		})
	}
	wg.Wait()
	digests := []SubscriptionDigest{}
	for _, digest := range results {
		if digest != nil {
			digests = append(digests, *digest)
		}
	}
	return digests, &count
}

// ---- Core ----

func (t *trayController) clearCoreLocked() {
	t.resetCoreLocked(0)
}

func (t *trayController) resetCoreLocked(generation uint64) {
	t.coreGeneration++
	if t.a != nil {
		t.a.rawApprovalCoreReset(generation)
	}
	t.sourceGeneration++
	t.acpTurns, t.acpConfigs = 0, 0
	t.clearGrantsLocked()
	t.digest, t.digestAt, t.subscriptionsAt = nil, time.Time{}, time.Time{}
	t.subscriptionsAttemptAt = time.Time{}
}

// watchCore follows Core's view until ctx ends: it opens the approval
// window for a new raw access request, checks the raw key pin, warms and
// clears the digest, and shows the state in the tray.
func (t *trayController) watchCore(ctx context.Context) {
	manager := t.a.h.CoreManager()
	if manager == nil {
		return
	}
	var watcher coreWatcher
	for {
		view, changed := manager.View()
		step := watcher.observe(view)
		if step.clear {
			// Invalidate old grants and queued closes before any UI dispatch.
			t.mu.Lock()
			t.resetCoreLocked(watcher.generation)
			t.mu.Unlock()
		}
		t.a.updateRawApprovals(ctx, watcher.pendingRaws, watcher.generation, step)
		if step.checkKey {
			// A key replaced while the app was closed, or through another
			// client of this Core, shows only against the pin.
			go raw.CheckKey(ctx, t.a.h.Raw())
		}
		if step.warm {
			// Warm the panel once so the first open is not blank.
			t.requestRefresh(true, ifOlderThan(planRefreshVisible))
		}
		t.refresh()
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

func (a *App) updateRawApprovals(ctx context.Context, pending uint32, coreGen uint64, step coreStep) {
	a.badges.setRaw(int(pending))
	if step.openApproval {
		// Without focus, so no keystroke meant for another window
		// approves anything; a notification in case the operator
		// looks away.
		a.presentRawApprovalFor(ctx, shell.CanShowInactive(), coreGen)
	}
	if step.warm && pending == 0 {
		shell.CloseNotification(control.PluginApprovalLabel)
	}
	if pending == 0 && (step.warm || step.floating != nil) {
		a.rawNotice.dismiss()
	}
	if step.floating != nil {
		a.setApprovalFloating(*step.floating)
	}
}

// coreWatcher turns Core views into what the tray does about them.
type coreWatcher struct {
	generation  uint64
	wasReady    bool
	keyEvent    *core.RawKeyEvent
	pendingRaws uint32
}

type coreStep struct {
	openApproval bool
	// floating is set when the approval window's level changes: it floats
	// only while a request waits.
	floating *bool
	checkKey bool
	warm     bool
	clear    bool
}

func (c *coreWatcher) observe(view core.View) coreStep {
	var step coreStep
	ready := view.Phase == core.PhaseReady
	restarted := ready && c.wasReady && view.Generation != 0 && c.generation != 0 && view.Generation != c.generation
	if restarted {
		c.pendingRaws = 0
	}
	if ready {
		c.generation = view.Generation
	} else {
		c.generation = 0
		view.PendingRawAccess = 0
	}
	step.openApproval = view.PendingRawAccess > c.pendingRaws
	if waiting := view.PendingRawAccess > 0; restarted || waiting != (c.pendingRaws > 0) {
		step.floating = &waiting
	}
	c.pendingRaws = view.PendingRawAccess
	step.warm = ready && (!c.wasReady || restarted)
	step.clear = restarted || !ready && c.wasReady
	step.checkKey = step.warm || ready && !sameKeyEvent(view.RawKeyEvent, c.keyEvent)
	c.keyEvent = view.RawKeyEvent
	c.wasReady = ready
	return step
}

func sameKeyEvent(a, b *core.RawKeyEvent) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
