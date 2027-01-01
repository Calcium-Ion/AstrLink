import type { SyncScope } from "./sync-model";
export type { SyncScope } from "./sync-model";

export const connectRoles = ["primary", "follower", "restricted"] as const;
export type ConnectRole = (typeof connectRoles)[number];
export const scopeKeys = [
  "services",
  "credentials",
  "policies",
  "pricing",
  "tokens",
] as const satisfies readonly (keyof SyncScope)[];
export const batchStrategies = [
  "native",
  "match",
  "stable",
  "preview",
] as const;
export type BatchUpdateStrategy = (typeof batchStrategies)[number];

export function rolePresetScope(role: ConnectRole): SyncScope {
  return {
    services: true,
    credentials: role !== "restricted",
    policies: true,
    pricing: true,
    tokens: role !== "restricted",
  };
}

export function requiresServices(key: keyof SyncScope) {
  return key === "credentials" || key === "pricing";
}

export function effectiveSyncScope(scope: SyncScope): SyncScope {
  return {
    ...scope,
    credentials: scope.services && scope.credentials,
    pricing: scope.services && scope.pricing,
  };
}

export function enabledScopeKeys(scope: SyncScope, peerScope?: SyncScope) {
  const local = effectiveSyncScope(scope);
  const peer = peerScope && effectiveSyncScope(peerScope);
  return scopeKeys.filter((key) => local[key] && (!peer || peer[key]));
}

// Match pairing.ParseURI's LAN, Tailscale and ULA addresses. URL alone
// accepts abbreviated IPv4, octal octets, hostnames and user information.
function validDirectAddress(address: string): boolean {
  const parts = /^(\[[\da-fA-F:.]+\]|[\d.]+):(\d+)$/.exec(address);
  if (!parts || Number(parts[2]) < 1 || Number(parts[2]) > 65535) return false;
  const host = parts[1];
  if (host.startsWith("[")) {
    try {
      return (
        /^\[f[cd]/.test(new URL("https://" + host).hostname) &&
        /^\[f[cd][\da-f]{2}:/i.test(host)
      );
    } catch {
      return false;
    }
  }
  const octets = host.split(".");
  if (
    octets.length !== 4 ||
    octets.some((part) => String(Number(part)) !== part || Number(part) > 255)
  )
    return false;
  const [a, b] = octets.map(Number);
  return (
    a === 10 ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) ||
    (a === 100 && b >= 64 && b <= 127)
  );
}

/** Preview only. The host authenticates the ticket. Never return the secret or make the URI a navigation target. */
export function parsePairUriPreview(raw: string) {
  const prefix = "astrlink://pair?";
  if (raw.length > 512 || !raw.startsWith(prefix) || /[#\s;]/.test(raw))
    return null;
  const query = new URLSearchParams(raw.slice(prefix.length));
  const role = connectRoles.find((value) => value === query.get("role"));
  const fingerprint = query.get("fp") ?? "";
  const secret = query.get("s") ?? "";
  const room = query.get("room");
  const address = query.get("addr");
  if (
    [...query].length !== 5 ||
    query.get("v") !== "1" ||
    !role ||
    !/^[a-f0-9]{64}$/.test(fingerprint) ||
    !/^[a-f0-9]{32}$/.test(secret) ||
    /^0+$/.test(secret) ||
    (room === null
      ? !address || !validDirectAddress(address)
      : !/^[a-f0-9]{32}$/.test(room))
  )
    return null;
  return { role, fingerprint, direct: address !== null };
}

// URL.hostname canonicalizes IP literals. Match relayclient's Unmap before
// checking loopback, unspecified, link-local, multicast and metadata addresses.
function validRelayHost(hostname: string): boolean {
  let host = hostname.replace(/\.+$/, "");
  if (!host || host === "localhost" || host.endsWith(".localhost"))
    return false;
  const mapped = /^\[::ffff:([\da-f]+):([\da-f]+)\]$/.exec(host);
  if (mapped) {
    const high = parseInt(mapped[1], 16);
    const low = parseInt(mapped[2], 16);
    host = [high >> 8, high & 255, low >> 8, low & 255].join(".");
  }
  if (host.startsWith("[")) {
    return (
      host !== "[::]" &&
      host !== "[::1]" &&
      host !== "[fd00:ec2::254]" &&
      !/^\[(?:fe[89ab][\da-f]|ff[\da-f]{2}):/.test(host)
    );
  }
  if (!/^\d+(?:\.\d+){3}$/.test(host)) return true;
  const [first, second] = host.split(".").map(Number);
  return (
    host !== "0.0.0.0" &&
    host !== "100.100.100.200" &&
    first !== 127 &&
    !(first === 169 && second === 254) &&
    !(first >= 224 && first <= 239)
  );
}

export function selfHostRelayGuideUrl(language: string) {
  return language.toLowerCase().startsWith("zh")
    ? "https://github.com/Calcium-Ion/astrlink-relay/blob/main/README.zh-CN.md"
    : "https://github.com/Calcium-Ion/astrlink-relay";
}

export function validRelayUrl(value: string): boolean {
  if (!/^wss:\/\/[^/\s\p{Cc}#?@\\%]+\/?$/u.test(value)) return false;
  try {
    const url = new URL(value);
    return (
      url.pathname === "/" &&
      !/:\/?$/.test(value) &&
      url.port !== "0" &&
      validRelayHost(url.hostname)
    );
  } catch {
    return false;
  }
}

export const routes = ["lan", "tailscale", "relay"] as const;
export type ConnectRoute = (typeof routes)[number];
export type ConnectRoutePreference = ConnectRoute | "auto";

export interface ConnectTransports {
  lan: boolean;
  tailscale: boolean;
  relay: boolean;
  relay_mode: "official" | "custom" | "";
  custom_relay_url: string;
}

export function customRelay(transports: ConnectTransports) {
  return transports.relay_mode === "custom" ? transports.custom_relay_url : "";
}

export type ConnectSettingsPatch = Partial<
  Omit<ConnectTransports, "relay_mode"> & {
    relay_mode: "official" | "custom";
    discovery: boolean;
    auto_sync_on_save: boolean;
    sync_box_enabled: boolean;
    local_allow_remote_update: boolean;
    local_allow_remote_input_approval: boolean;
    local_confirm_before_sync: boolean;
    local_scope: SyncScope;
  }
>;

export const updateStages = [
  "pending",
  "waiting",
  "downloading",
  "verifying",
  "restarting",
] as const;
type UpdateState =
  | (typeof updateStages)[number]
  | "succeeded"
  | "failed"
  | "canceled"
  | "deferred"
  | "recovery_required"
  | "";

export interface ConnectPeerView {
  device_id: string;
  fingerprint: string;
  name: string;
  platform: string;
  arch: string;
  version: string;
  channel: "stable" | "preview" | "";
  role: ConnectRole;
  online: boolean;
  active_route: ConnectRoute | "";
  preferred_route: ConnectRoutePreference;
  routes: Record<`${ConnectRoute}_ms`, number | null>;
  install_capability: "unattended" | "local_auth_required" | "manual_only" | "";
  busy_requests: number;
  allow_remote_update: boolean;
  synced_revision: number;
  scope: SyncScope;
  update_state: UpdateState;
  update_operation_id?: string;
  update_target: string;
  queued_update_target: string;
  last_seen_at: string | null;
}

export interface ConnectPendingSyncProposal {
  proposal_id: string;
  revision: number;
  preview: Record<keyof SyncScope | "deletions" | "conflicts", number>;
}

export interface ConnectActivityItem {
  kind: string;
  at: string;
}

export interface ConnectSnapshot {
  enabled: boolean;
  paused: boolean;
  forget_pending: boolean;
  review_required: boolean;
  keystore_locked: boolean;
  local_device_id: string;
  local_fingerprint: string;
  local_device_name: string;
  local_role: ConnectRole | "";
  local_channel: ConnectPeerView["channel"];
  local_version: string;
  group_id: string;
  group_generation: number;
  key_gen: number;
  local_key_file_fallback?: boolean;
  sync_revision: number;
  auto_sync_on_save: boolean;
  sync_box_enabled: boolean;
  sync_box_revision: number;
  local_allow_remote_update: boolean;
  local_allow_remote_input_approval: boolean;
  local_confirm_before_sync: boolean;
  local_scope: SyncScope;
  transports: ConnectTransports;
  peers: ConnectPeerView[];
  pending_sync_proposals: ConnectPendingSyncProposal[];
  pending_pair: ConnectPendingPair | null;
  activities: ConnectActivityItem[];
}

export function disabledConnectSnapshot(): ConnectSnapshot {
  return {
    enabled: false,
    paused: false,
    forget_pending: false,
    review_required: false,
    keystore_locked: false,
    local_device_id: "",
    local_fingerprint: "",
    local_device_name: "",
    local_role: "",
    local_channel: "",
    local_version: "",
    group_id: "",
    group_generation: 0,
    key_gen: 0,
    local_key_file_fallback: false,
    sync_revision: 0,
    auto_sync_on_save: false,
    sync_box_enabled: false,
    sync_box_revision: 0,
    local_allow_remote_update: false,
    local_allow_remote_input_approval: false,
    local_confirm_before_sync: false,
    local_scope: rolePresetScope("primary"),
    transports: {
      lan: false,
      tailscale: false,
      relay: false,
      relay_mode: "",
      custom_relay_url: "",
    },
    peers: [],
    pending_sync_proposals: [],
    pending_pair: null,
    activities: [],
  };
}

export function localDevice(snapshot: ConnectSnapshot): ConnectPeerView {
  return {
    device_id: snapshot.local_device_id,
    fingerprint: snapshot.local_fingerprint,
    name: snapshot.local_device_name,
    version: snapshot.local_version,
    channel: snapshot.local_channel,
    role: snapshot.local_role || "primary",
    scope: snapshot.local_scope,
    online: true,
    allow_remote_update: snapshot.local_allow_remote_update,
    synced_revision: snapshot.sync_revision,
    platform: "",
    arch: "",
    active_route: "",
    preferred_route: "auto",
    routes: { lan_ms: null, tailscale_ms: null, relay_ms: null },
    install_capability: "",
    busy_requests: 0,
    update_state: "",
    update_target: "",
    queued_update_target: "",
    last_seen_at: null,
  };
}

export function updateStage(peer: ConnectPeerView) {
  return updateStages.findIndex((stage) => stage === peer.update_state);
}

export function updateBlock(peer: ConnectPeerView) {
  if (
    peer.install_capability === "local_auth_required" ||
    peer.install_capability === "manual_only"
  )
    return peer.install_capability;
  if (!peer.allow_remote_update) return "disallowed";
  if (updateStage(peer) >= 0 || peer.queued_update_target) return "active";
  return null;
}

// The list can only hint at a newer version. The device-specific plan
// determines eligibility and the official target before an update starts.
export function newerVersion(current: string, target: string) {
  const parse = (value: string) =>
    /^v?(\d+)\.(\d+)\.(\d+)(?:-([a-z0-9.-]+))?(?:\+.*)?$/i.exec(value);
  const from = parse(current),
    to = parse(target);
  if (!from || !to) return false;
  for (let i = 1; i <= 3; i++) {
    if (Number(to[i]) !== Number(from[i]))
      return Number(to[i]) > Number(from[i]);
  }
  if (!from[4]) return false;
  return !to[4] || to[4].localeCompare(from[4], "en", { numeric: true }) > 0;
}

export function peerUpdatable(
  peer: ConnectPeerView,
  snapshot: ConnectSnapshot,
) {
  return (
    !updateBlock(peer) &&
    peer.install_capability === "unattended" &&
    newerVersion(peer.version, peer.update_target || snapshot.local_version)
  );
}

export function countUpdatablePeers(snapshot: ConnectSnapshot) {
  return snapshot.enabled
    ? snapshot.peers.filter((peer) => peerUpdatable(peer, snapshot)).length
    : 0;
}

export function peerSyncSummary(
  peer: ConnectPeerView,
  snapshot: ConnectSnapshot,
) {
  const latest = Math.max(
    snapshot.sync_revision,
    mailboxActive(snapshot) ? snapshot.sync_box_revision : 0,
  );
  if (latest === 0 && peer.synced_revision === 0) return "connect.notSynced";
  return peer.synced_revision < latest ? "connect.pending" : "connect.synced";
}

export function syncResultKey(
  snapshot: ConnectSnapshot,
  result: SyncTriggerResult,
) {
  if (result.pending) return "connect.syncResult.pending";
  if (result.device_id) return "connect.syncResult.peer";
  if (!snapshot.peers.length && !mailboxActive(snapshot))
    return "connect.syncResult.noPeers";
  // A positive revision can already be present on this device.
  if (!result.revision || snapshot.local_role !== "primary")
    return "connect.syncResult.checked";
  return snapshot.peers.length
    ? "connect.syncResult.pushedGroup"
    : "connect.syncResult.stagedSolo";
}

export function mailboxActive(snapshot: ConnectSnapshot) {
  return snapshot.transports.relay && snapshot.sync_box_enabled;
}

export function networkStatus(snapshot: ConnectSnapshot) {
  return !snapshot.transports.relay
    ? "connect.direct"
    : mailboxActive(snapshot)
      ? "connect.mailboxOn"
      : "connect.mailboxOff";
}

export function relayOnlyPeers(snapshot: ConnectSnapshot) {
  return snapshot.peers.filter(
    (peer) =>
      peer.online &&
      peer.active_route === "relay" &&
      (!snapshot.transports.lan || peer.routes.lan_ms === null) &&
      (!snapshot.transports.tailscale || peer.routes.tailscale_ms === null),
  );
}

export interface PairInviteView {
  uri: string;
  role: ConnectRole;
  scope: SyncScope;
  expires_at: string;
}
export interface PairJoinView {
  peer_name: string;
  role: ConnectRole;
  scope: SyncScope;
  code: string;
  expires_at: string;
}
// Before the peer responds the host has a deadline, but no verification code.
export type ConnectPendingPair =
  | PairJoinView
  | {
      expires_at: string;
      role?: ConnectRole | "";
      scope?: SyncScope;
      peer_name?: string;
      code?: "";
    };

export function readyPair(
  pair: ConnectPendingPair | null,
): pair is PairJoinView {
  return (
    !!pair?.role && !!pair.scope && !!pair.code && /^\d{6}$/.test(pair.code)
  );
}

export function queuedTargetStrategy(
  target: string,
): BatchUpdateStrategy | undefined {
  switch (target) {
    case "per_device":
      return "native";
    case "same_version":
      return "match";
    case "stable":
    case "preview":
      return target;
  }
}

export interface SyncTriggerResult {
  device_id: string;
  revision: number;
  pending: boolean;
}

export type BatchStrategyWire =
  | "per_device"
  | "same_version"
  | "stable"
  | "preview";
export interface BatchUpdateItem {
  device_id: string;
  operation_id: string;
  target_version: string;
  install_capability: ConnectPeerView["install_capability"];
  state: UpdateState | "queued";
  queued: boolean;
  error?: string;
}
export interface BatchUpdatePlan {
  strategy: BatchStrategyWire;
  devices: BatchUpdateItem[];
}
export type BatchUpdateResult = BatchUpdatePlan;

export function batchSkipReason(
  peer: ConnectPeerView,
  item: BatchUpdateItem | undefined,
  queue: boolean,
) {
  const block = updateBlock(peer);
  if (block) return block;
  if (!item) return "skipped";
  if (item.error === "NOT_ALLOWED") return "disallowed";
  if (
    item.install_capability === "local_auth_required" ||
    item.install_capability === "manual_only"
  )
    return item.install_capability;
  if (!peer.online && !queue) return "offline";
  if (item.target_version && !newerVersion(peer.version, item.target_version))
    return "up_to_date";
  // An offline plan has no target. The host rechecks the requested channel
  // and consent when delivering a queued request.
  if (
    item.error &&
    (peer.online ||
      (item.error !== "VERIFY_FAILED" && item.error !== "EXPIRED"))
  )
    return "skipped";
  if (
    peer.online &&
    (!item.target_version || item.install_capability !== "unattended")
  )
    return "skipped";
  return null;
}
