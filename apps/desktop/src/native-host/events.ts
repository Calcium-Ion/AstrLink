import type { HostEvent } from "./runtime";
import { events } from "./bindings";

// The events the Go host emits, under the names the frontend listens to.
export const eventTable = {
  "connect-snapshot-changed": events.connectSnapshotChanged,
  "credential-broker-changed": events.credentialBrokerChanged,
  "app-update-status": events.appUpdateStatus,
  "privacy-model-update": events.privacyModelUpdate,
  "provider-import": events.providerImport,
  "tray:navigate": events.trayNavigate,
  "pet-visibility-changed": events.petVisibilityChanged,
  "trajectory-inspector:select": events.trajectoryInspectorSelect,
  "raw-sealing-changed": events.rawSealingChanged,
  "local-client-status": events.localClientStatus,
  "acp-permissions": events.acpPermissions,
  "display-currency-changed": events.displayCurrencyChanged,
  "quota-display-mode-changed": events.quotaDisplayModeChanged,
  "quota-panel-hotkey-changed": events.quotaPanelHotkeyChanged,
  "theme-preference-changed": events.themePreferenceChanged,
  "plugin-approval-finished": events.pluginApprovalFinished,
} satisfies Record<string, HostEvent<unknown>>;

export type EventName = keyof typeof eventTable;
