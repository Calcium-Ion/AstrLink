import {
  disabledConnectSnapshot,
  type BatchUpdatePlan,
  type BatchUpdateResult,
  type BatchUpdateStrategy,
  type BatchStrategyWire,
  type ConnectRole,
  type ConnectRoutePreference,
  type ConnectSettingsPatch,
  type ConnectSnapshot,
  type PairInviteView,
  type PairJoinView,
  type SyncScope,
  type SyncTriggerResult,
} from "./connect-model";

import { isWebEdition } from "./edition";
import type { ConnectMode as NativeConnectMode } from "./native-host/bindings";
import { isDesktopHost, invoke } from "./native-host/core";
import { listen } from "./native-host/event";

export type ConnectMode = Exclude<NativeConnectMode, "resume">;
type Listener = (snapshot: ConnectSnapshot) => void;

export interface ConnectTransport {
  getConnectSnapshot(): Promise<ConnectSnapshot>;
  clearConnectActivities(): Promise<ConnectSnapshot>;
  enableConnect(mode: NativeConnectMode): Promise<ConnectSnapshot>;
  disableConnect(forget: boolean): Promise<ConnectSnapshot>;
  updateConnectSettings(patch: ConnectSettingsPatch): Promise<ConnectSnapshot>;
  setConnectDeviceRole(
    deviceId: string,
    role: ConnectRole,
    scope: SyncScope | null,
  ): Promise<ConnectSnapshot>;
  setConnectDeviceScope(
    deviceId: string,
    scope: SyncScope,
  ): Promise<ConnectSnapshot>;
  setConnectDeviceRoutePreference(
    deviceId: string,
    route: ConnectRoutePreference,
  ): Promise<ConnectSnapshot>;
  startConnectPairInvite(
    role: ConnectRole,
    scope: SyncScope,
  ): Promise<PairInviteView>;
  cancelConnectPair(): Promise<ConnectSnapshot>;
  confirmConnectPair(accept: boolean): Promise<ConnectSnapshot>;
  joinConnectWithPairUri(uri: string): Promise<PairJoinView>;
  renameConnectDevice(deviceId: string, name: string): Promise<ConnectSnapshot>;
  removeConnectDevice(deviceId: string): Promise<ConnectSnapshot>;
  manualConnectRekey(): Promise<ConnectSnapshot>;
  syncConnectNow(deviceId: string): Promise<SyncTriggerResult>;
  resolveConnectSyncProposal(
    proposalId: string,
    approve: boolean,
  ): Promise<ConnectSnapshot>;
  planConnectBatchUpdate(
    strategy: BatchStrategyWire,
    deviceIds: string[],
  ): Promise<BatchUpdatePlan>;
  startConnectBatchUpdate(
    strategy: BatchStrategyWire,
    deviceIds: string[],
    queueOffline: boolean,
  ): Promise<BatchUpdateResult>;
  cancelConnectRemoteUpdate(
    deviceId: string,
    operationId: string,
  ): Promise<ConnectSnapshot>;
  subscribeConnectSnapshot(listener: Listener): () => void;
}

async function unavailable(): Promise<never> {
  throw new Error("connect_unavailable");
}

const disabled: ConnectTransport = {
  getConnectSnapshot: async () => disabledConnectSnapshot(),
  clearConnectActivities: unavailable,
  enableConnect: unavailable,
  disableConnect: unavailable,
  updateConnectSettings: unavailable,
  setConnectDeviceRole: unavailable,
  setConnectDeviceScope: unavailable,
  setConnectDeviceRoutePreference: unavailable,
  startConnectPairInvite: unavailable,
  cancelConnectPair: unavailable,
  confirmConnectPair: unavailable,
  joinConnectWithPairUri: unavailable,
  renameConnectDevice: unavailable,
  removeConnectDevice: unavailable,
  manualConnectRekey: unavailable,
  syncConnectNow: unavailable,
  resolveConnectSyncProposal: unavailable,
  planConnectBatchUpdate: unavailable,
  startConnectBatchUpdate: unavailable,
  cancelConnectRemoteUpdate: unavailable,
  subscribeConnectSnapshot: () => () => {},
};

const native: ConnectTransport = {
  getConnectSnapshot: () => invoke("connect_get_snapshot"),
  clearConnectActivities: () => invoke("connect_clear_activities"),
  enableConnect: (mode) => invoke("connect_enable", { mode }),
  disableConnect: (forget) => invoke("connect_disable", { forget }),
  updateConnectSettings: (patch) =>
    invoke("connect_update_settings", { patch }),
  setConnectDeviceRole: (deviceId, role, scope) =>
    invoke("connect_set_device_role", { deviceId, role, scope }),
  setConnectDeviceScope: (deviceId, scope) =>
    invoke("connect_set_device_scope", { deviceId, scope }),
  setConnectDeviceRoutePreference: (deviceId, route) =>
    invoke("connect_set_device_route_preference", { deviceId, route }),
  startConnectPairInvite: (role, scope) =>
    invoke("connect_start_pair_invite", { role, scope }),
  cancelConnectPair: () => invoke("connect_cancel_pair"),
  confirmConnectPair: (accept) => invoke("connect_confirm_pair", { accept }),
  joinConnectWithPairUri: (uri) =>
    invoke("connect_join_with_pair_uri", { uri }),
  renameConnectDevice: (deviceId, name) =>
    invoke("connect_rename_device", { deviceId, name }),
  removeConnectDevice: (deviceId) =>
    invoke("connect_remove_device", { deviceId }),
  manualConnectRekey: () => invoke("connect_manual_rekey"),
  syncConnectNow: (deviceId) => invoke("connect_sync_now", { deviceId }),
  resolveConnectSyncProposal: (proposalId, approve) =>
    invoke("connect_resolve_sync_proposal", { proposalId, approve }),
  planConnectBatchUpdate: (strategy, deviceIds) =>
    invoke("connect_plan_batch_update", { strategy, deviceIds }),
  startConnectBatchUpdate: (strategy, deviceIds, queueOffline) =>
    invoke("connect_start_batch_update", { strategy, deviceIds, queueOffline }),
  cancelConnectRemoteUpdate: (deviceId, operationId) =>
    invoke("connect_cancel_remote_update", { deviceId, operationId }),
  subscribeConnectSnapshot(listener) {
    let closed = false;
    const subscription = listen<ConnectSnapshot>(
      "connect-snapshot-changed",
      ({ payload }) => {
        if (!closed) listener(payload);
      },
    ).catch(() => {
      // The window can close while the native runtime is initializing.
      return undefined;
    });
    return () => {
      closed = true;
      void subscription.then((unlisten) => unlisten?.());
    };
  },
};

let testTransport: ConnectTransport | undefined;
function transport(): ConnectTransport {
  return (
    testTransport ?? (!isWebEdition && isDesktopHost() ? native : disabled)
  );
}
export function setConnectTransportForTest(
  mock?: Partial<ConnectTransport> | null,
) {
  testTransport = mock ? { ...disabled, ...mock } : undefined;
}

export function connectAvailable() {
  return transport() !== disabled;
}
export const getConnectSnapshot = () => transport().getConnectSnapshot();
export const clearConnectActivities = () =>
  transport().clearConnectActivities();
export const enableConnect = (mode: NativeConnectMode) =>
  transport().enableConnect(mode);
export const disableConnect = (forget: boolean) =>
  transport().disableConnect(forget);
export const updateConnectSettings = (patch: ConnectSettingsPatch) =>
  transport().updateConnectSettings(patch);
export const setConnectDeviceRole = (
  deviceId: string,
  role: ConnectRole,
  scope: SyncScope | null,
) => transport().setConnectDeviceRole(deviceId, role, scope);
export const setConnectDeviceScope = (deviceId: string, scope: SyncScope) =>
  transport().setConnectDeviceScope(deviceId, scope);
export const setConnectDeviceRoutePreference = (
  deviceId: string,
  route: ConnectRoutePreference,
) => transport().setConnectDeviceRoutePreference(deviceId, route);
export const startConnectPairInvite = (role: ConnectRole, scope: SyncScope) =>
  transport().startConnectPairInvite(role, scope);
export const cancelConnectPair = () => transport().cancelConnectPair();
export const confirmConnectPair = (accept: boolean) =>
  transport().confirmConnectPair(accept);
export const joinConnectWithPairUri = (uri: string) =>
  transport().joinConnectWithPairUri(uri);
export const renameConnectDevice = (deviceId: string, name: string) =>
  transport().renameConnectDevice(deviceId, name);
export const removeConnectDevice = (deviceId: string) =>
  transport().removeConnectDevice(deviceId);
export const manualConnectRekey = () => transport().manualConnectRekey();
export const syncConnectNow = (deviceId: string) =>
  transport().syncConnectNow(deviceId);
export const resolveConnectSyncProposal = (
  proposalId: string,
  approve: boolean,
) => transport().resolveConnectSyncProposal(proposalId, approve);
// Public strategy names stay short. The host uses its protocol names.
const wireStrategy: Record<BatchUpdateStrategy, BatchStrategyWire> = {
  native: "per_device",
  match: "same_version",
  stable: "stable",
  preview: "preview",
};
export const planConnectBatchUpdate = (
  strategy: BatchUpdateStrategy,
  deviceIds: string[],
) => transport().planConnectBatchUpdate(wireStrategy[strategy], deviceIds);
export const startConnectBatchUpdate = (
  strategy: BatchUpdateStrategy,
  deviceIds: string[],
  queueOffline: boolean,
) =>
  transport().startConnectBatchUpdate(
    wireStrategy[strategy],
    deviceIds,
    queueOffline,
  );
export const cancelConnectRemoteUpdate = (
  deviceId: string,
  operationId: string,
) => transport().cancelConnectRemoteUpdate(deviceId, operationId);
export const subscribeConnectSnapshot = (listener: Listener) =>
  transport().subscribeConnectSnapshot(listener);
