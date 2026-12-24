package host

import (
	"encoding/json"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// The events the frontend listens to, under the names the Tauri shell
// emitted them with (src/native-host/events.ts maps each to the typed
// client). Payloads owned by another part of the app are declared as any: the
// part that emits them owns their type, and the frontend listener keeps its
// own parser.
var (
	// AppUpdateStatus carries the update snapshot to the main window.
	AppUpdateStatus = newEvent[any]("app-update-status")
	// PrivacyModelUpdate tells the main window of a new privacy model release.
	PrivacyModelUpdate = newEvent[any]("privacy-model-update")
	// ProviderImport tells the main window an astrlink:// import is pending.
	ProviderImport = newEvent[any]("provider-import")
	// TrayNavigate asks the main window to take the page the tray chose.
	TrayNavigate = newEvent[struct{}]("tray:navigate")
	// TrayState carries the tray popover's snapshot.
	TrayState = newEvent[any]("tray:state")
	// TrajectoryInspectorSelect hands an inspector window its selection.
	TrajectoryInspectorSelect = newEvent[json.RawMessage]("trajectory-inspector:select")
	// RawSealingChanged tells every window the raw content was unlocked,
	// locked or its key changed.
	RawSealingChanged = newEvent[struct{}]("raw-sealing-changed")
	// LocalClientStatus carries the local AI clients' version snapshot.
	LocalClientStatus = newEvent[any]("local-client-status")
	// ACPPermissions carries how many permission requests wait in ACP Link.
	ACPPermissions = newEvent[int]("acp-permissions")
	// DisplayCurrencyChanged carries the currency amounts are shown in.
	DisplayCurrencyChanged = newEvent[any]("display-currency-changed")
	// QuotaDisplayModeChanged carries whether quotas show what is used or
	// what remains.
	QuotaDisplayModeChanged = newEvent[string]("quota-display-mode-changed")
	// ThemePreferenceChanged carries the theme the user chose.
	ThemePreferenceChanged = newEvent[string]("theme-preference-changed")
	// PluginApprovalFinished tells every window that the user decided the
	// plugin change waiting in the plugin confirmation window.
	PluginApprovalFinished = newEvent[control.PluginApprovalFinished]("plugin-approval-finished")
	// PluginApprovalChanged tells the plugin confirmation window that a
	// newer change replaced the one it shows.
	PluginApprovalChanged = newEvent[struct{}]("plugin-approval-changed")
	// WindowResized tells a window's page that it was resized, maximized or
	// went into or out of full screen, so a custom title bar reads its
	// state again (getCurrentWindow().onResized).
	WindowResized = newEvent[struct{}]("window:resized")

	// The desktop pet's window hears its feed, preferences, the mouse over
	// it, the other windows on its screen, the idle time and a move to
	// another screen (internal/toys owns the payloads).
	ToysFeed    = newEvent[any]("toys:feed")
	ToysPrefs   = newEvent[any]("toys:prefs")
	ToysPointer = newEvent[any]("toys:pointer")
	ToysFrames  = newEvent[any]("toys:frames")
	ToysIdle    = newEvent[any]("toys:idle")
	ToysScreen  = newEvent[any]("toys:screen")
)

// Event keeps the payload type at the Go call site. The surface selects the
// current native caller, never a renderer-supplied window label.
type Event[T any] struct{ name string }

func newEvent[T any](name string) *Event[T]              { return &Event[T]{name} }
func (e *Event[T]) Emit(w *shell.Surface, value T) error { return w.Emit(e.name, value) }
func (e *Event[T]) Broadcast(value T) error              { return shell.Broadcast(e.name, value) }
