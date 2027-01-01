import type {
  BatchStrategyWire,
  ConnectRole,
  ConnectRoutePreference,
  ConnectSettingsPatch,
  SyncScope,
} from "../connect-model";
import { Connect, type ConnectMode } from "./bindings";
import type { CommandTable } from "./types";

export const connectCommands = {
  connect_get_snapshot: () => Connect.getSnapshot(),
  connect_clear_activities: () => Connect.clearActivities(),
  connect_enable: (a: { mode: ConnectMode }) => Connect.enable(a.mode),
  connect_disable: (a: { forget: boolean }) => Connect.disable(a.forget),
  connect_update_settings: (a: { patch: ConnectSettingsPatch }) =>
    Connect.updateSettings(a.patch),
  connect_rename_device: (a: { deviceId: string; name: string }) =>
    Connect.renameDevice(a.deviceId, a.name),
  connect_set_device_role: (a: {
    deviceId: string;
    role: ConnectRole;
    scope: SyncScope | null;
  }) => Connect.setDeviceRole(a.deviceId, a.role, a.scope),
  connect_set_device_scope: (a: { deviceId: string; scope: SyncScope }) =>
    Connect.setDeviceScope(a.deviceId, a.scope),
  connect_set_device_route_preference: (a: {
    deviceId: string;
    route: ConnectRoutePreference;
  }) => Connect.setDeviceRoutePreference(a.deviceId, a.route),
  connect_start_pair_invite: (a: { role: ConnectRole; scope: SyncScope }) =>
    Connect.startPairInvite(a.role, a.scope),
  connect_cancel_pair: () => Connect.cancelPair(),
  connect_confirm_pair: (a: { accept: boolean }) =>
    Connect.confirmPair(a.accept),
  connect_join_with_pair_uri: (a: { uri: string }) =>
    Connect.joinWithPairUri(a.uri),
  connect_remove_device: (a: { deviceId: string }) =>
    Connect.removeDevice(a.deviceId),
  connect_manual_rekey: () => Connect.manualRekey(),
  connect_sync_now: (a: { deviceId: string }) => Connect.syncNow(a.deviceId),
  connect_resolve_sync_proposal: (a: {
    proposalId: string;
    approve: boolean;
  }) => Connect.resolveSyncProposal(a.proposalId, a.approve),
  connect_plan_batch_update: (a: {
    strategy: BatchStrategyWire;
    deviceIds: string[];
  }) => Connect.planBatchUpdate(a.strategy, a.deviceIds),
  connect_start_batch_update: (a: {
    strategy: BatchStrategyWire;
    deviceIds: string[];
    queueOffline: boolean;
  }) => Connect.startBatchUpdate(a.strategy, a.deviceIds, a.queueOffline),
  connect_cancel_remote_update: (a: {
    deviceId: string;
    operationId: string;
  }) => Connect.cancelRemoteUpdate(a.deviceId, a.operationId),
} satisfies CommandTable;
