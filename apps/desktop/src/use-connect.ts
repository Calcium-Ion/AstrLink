import { useRef, useState, useSyncExternalStore } from "react";
import {
  clearConnectActivities,
  enableConnect,
  updateConnectSettings,
  getConnectSnapshot,
  subscribeConnectSnapshot,
  type ConnectMode,
} from "./connect-bridge";
import {
  updateStage,
  customRelay,
  validRelayUrl,
  type BatchUpdateItem,
  type ConnectSnapshot,
} from "./connect-model";
import { i18n } from "./i18n";
import { notify } from "./notify";

// Share one host subscription between the navigation badge and the workspace.
// An event during a read always wins over the older response.
const listeners = new Set<() => void>();
let stop: (() => void) | undefined;
let revision = 0;
let current: ConnectSnapshot | null | undefined;
let refreshFailed = false;
// A locked host may still report the previous transport settings. Keep the
// requested mode with the shared snapshot across dialog and page unmounts.
let attemptedMode: ConnectMode | undefined;
let attemptedRelay: string | null | undefined;
export async function activateConnect(
  mode: ConnectMode,
  relay?: string | null,
) {
  attemptedMode = mode;
  attemptedRelay = relay;
  if (mode === "relay" && relay !== undefined) {
    const saved = current && customRelay(current.transports);
    if (relay !== null) {
      const url = relay.trim();
      if (!validRelayUrl(url)) throw new Error("INVALID_FRAME");
      if (saved !== url)
        await updateConnectSettings({
          relay_mode: "custom",
          custom_relay_url: url,
        });
    } else if (saved) {
      await updateConnectSettings({ relay_mode: "official" });
    }
  }
  return enableConnect(mode);
}

// Only fixed, public relay codes may reach localized UI. Never interpolate
// arbitrary native diagnostics, invite material or deployment URLs.
export function connectFailure(error: unknown) {
  switch (error instanceof Error ? error.message : error) {
    case "RELAY_UNAVAILABLE":
      return "connect.relayUnavailable";
    case "RATE_LIMITED":
      return "connect.rateLimited";
    case "RELAY_ROOM_TAKEN":
      return "connect.roomTaken";
    default:
      return "connect.failed";
  }
}

// Older hosts only return operation IDs from StartBatchUpdate.
const operations = new Map<string, string>();
export function rememberConnectUpdates(
  groupId: string,
  devices: BatchUpdateItem[],
) {
  if (groupId !== current?.group_id) return;
  for (const item of devices) {
    if (!item.error && item.operation_id)
      operations.set(item.device_id, item.operation_id);
  }
}

function publish(snapshot: ConnectSnapshot | null) {
  refreshFailed = false;
  if (snapshot?.enabled) {
    attemptedMode = undefined;
    attemptedRelay = undefined;
  }
  if (!snapshot || snapshot.group_id !== current?.group_id) {
    operations.clear();
  } else {
    for (const id of operations.keys()) {
      const peer = snapshot.peers.find((p) => p.device_id === id);
      if (!peer || (!peer.queued_update_target && updateStage(peer) < 0))
        operations.delete(id);
    }
  }
  revision++;
  current = snapshot;
  listeners.forEach((listener) => listener());
}

export async function refreshConnect() {
  if (!listeners.size) return;
  const ticket = ++revision;
  try {
    const snapshot = await getConnectSnapshot();
    if (ticket === revision) publish(snapshot);
  } catch {
    if (ticket !== revision) return;
    if (!current) publish(null);
    else if (!refreshFailed) {
      refreshFailed = true;
      notify.warning(i18n.t("connect.refreshFailed"));
    }
  }
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  if (listeners.size === 1) {
    stop = subscribeConnectSnapshot(publish);
    void refreshConnect();
  }
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      stop?.();
      stop = undefined;
      current = undefined;
      attemptedMode = undefined;
      attemptedRelay = undefined;
      operations.clear();
      revision++;
    }
  };
}

export function useConnectSnapshot() {
  return useSyncExternalStore(
    subscribe,
    () => current,
    () => undefined,
  );
}

export interface ConnectActions {
  snapshot: ConnectSnapshot;
  busy: boolean;
  run: (
    command: () => Promise<ConnectSnapshot | void>,
    feedback?: string,
  ) => Promise<boolean>;
}

export function useConnectActions() {
  const [pending, setPending] = useState(false);
  const inFlight = useRef(false);
  const execute: ConnectActions["run"] = async (command, feedback) => {
    if (inFlight.current) return false;
    inFlight.current = true;
    setPending(true);
    const ticket = revision;
    try {
      const snapshot = await command();
      if (snapshot && ticket === revision) publish(snapshot);
      else if (listeners.size) await refreshConnect();
      if (feedback) notify.success(feedback);
      return true;
    } catch (error) {
      // Enabling can fail because the keychain is locked. Read the safe flags
      // even when the mutation itself did not return a snapshot.
      if (ticket === revision) await refreshConnect();
      throw error;
    } finally {
      setPending(false);
      inFlight.current = false;
    }
  };
  const run: ConnectActions["run"] = async (command, feedback) => {
    try {
      return await execute(command, feedback);
    } catch (error) {
      notify.error(i18n.t(connectFailure(error)));
      return false;
    }
  };
  return {
    run,
    async clearActivities() {
      await execute(clearConnectActivities);
    },
    pending,
    operations,
    retryRelay: current?.keystore_locked ? attemptedRelay : undefined,
    retryMode: current?.keystore_locked ? attemptedMode : undefined,
  };
}
