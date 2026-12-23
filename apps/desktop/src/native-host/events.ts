import type { HostEvent } from "./runtime";
import { events } from "./bindings";

// The events the Go host emits, under the names the frontend listens to.
export const eventTable = {
  "app-update-status": events.appUpdateStatus,
  "privacy-model-update": events.privacyModelUpdate,
  "provider-import": events.providerImport,
  "tray:navigate": events.trayNavigate,
  "tray:state": events.trayState,
  "trajectory-inspector:select": events.trajectoryInspectorSelect,
  "raw-sealing-changed": events.rawSealingChanged,
  "local-client-status": events.localClientStatus,
  "acp-permissions": events.acpPermissions,
  "display-currency-changed": events.displayCurrencyChanged,
  "quota-display-mode-changed": events.quotaDisplayModeChanged,
  "theme-preference-changed": events.themePreferenceChanged,
  "plugin-approval-finished": events.pluginApprovalFinished,
  "plugin-approval-changed": events.pluginApprovalChanged,
  "toys:feed": events.toysFeed,
  "toys:prefs": events.toysPrefs,
  "toys:pointer": events.toysPointer,
  "toys:frames": events.toysFrames,
  "toys:idle": events.toysIdle,
  "toys:screen": events.toysScreen,
} satisfies Record<string, HostEvent<unknown>>;

export type EventName = keyof typeof eventTable;
