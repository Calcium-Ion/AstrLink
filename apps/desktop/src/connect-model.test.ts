import { describe, expect, expectTypeOf, it } from "vitest";
import {
  batchSkipReason,
  countUpdatablePeers,
  disabledConnectSnapshot,
  localDevice,
  newerVersion,
  peerSyncSummary,
  syncResultKey,
  type ConnectPeerView,
  type ConnectSettingsPatch,
  effectiveSyncScope,
  enabledScopeKeys,
  parsePairUriPreview,
  rolePresetScope,
  readyPair,
  validRelayUrl,
} from "./connect-model";

const fingerprint = "a".repeat(64);
const room = "b".repeat(32);
const secret = "c".repeat(32);
const uri = `astrlink://pair?v=1&room=${room}&fp=${fingerprint}&s=${secret}&role=restricted`;

describe("Connect scope", () => {
  it("leaves remote private input approval off unless explicitly enabled", () => {
    expect(disabledConnectSnapshot().local_allow_remote_input_approval).toBe(
      false,
    );
    expectTypeOf<
      ConnectSettingsPatch["local_allow_remote_input_approval"]
    >().toEqualTypeOf<boolean | undefined>();
  });
  it("starts private devices with all five groups and skips secrets on work devices", () => {
    const full = {
      services: true,
      credentials: true,
      policies: true,
      pricing: true,
      tokens: true,
    };
    expect(rolePresetScope("primary")).toEqual(full);
    expect(rolePresetScope("follower")).toEqual(full);
    expect(rolePresetScope("restricted")).toEqual({
      ...full,
      credentials: false,
      tokens: false,
    });
  });
  it("drops dependent groups without mutating the preset or dropping tokens", () => {
    const scope = { ...rolePresetScope("primary"), services: false };
    expect(effectiveSyncScope(scope)).toEqual({
      services: false,
      credentials: false,
      policies: true,
      pricing: false,
      tokens: true,
    });
    expect(scope.credentials).toBe(true);
    expect(
      effectiveSyncScope({ ...scope, services: true, credentials: false })
        .credentials,
    ).toBe(false);
  });
});

describe("Connect pairing preview", () => {
  it("does not treat a preparing host as a verifier", () => {
    const expires_at = new Date().toISOString();
    expect(readyPair({ expires_at })).toBe(false);
    expect(readyPair({ expires_at, role: "", code: "" })).toBe(false);
  });
  it("returns only public preview fields", () => {
    expect(parsePairUriPreview(uri)).toEqual({
      fingerprint,
      role: "restricted",
      direct: false,
    });
  });
  it.each([
    "192.168.0.2:70",
    "10.0.2.1:123",
    "172.31.2.4:80",
    "100.64.0.5:443",
    "[fd01::1234]:2345",
  ])("accepts a private direct address %s", (address) => {
    expect(
      parsePairUriPreview(
        uri.replace("room=" + room, "addr=" + encodeURIComponent(address)),
      )?.direct,
    ).toBe(true);
  });
  it.each([
    "192.168.1.2:0",
    "127.0.0.1:1234",
    "100.128.1.2:443",
    "10.0.0.1:65536",
    "10.0.0.03:80",
    "[::1]:500",
    "[fd00:1]:123",
    "[::ffff:10.1.2.3]:444",
    "host:8000",
  ])("refuses non-private or invalid address %s", (address) => {
    expect(
      parsePairUriPreview(
        uri.replace("room=" + room, "addr=" + encodeURIComponent(address)),
      ),
    ).toBeNull();
  });
  it("rejects extra fields, wrong sizes, malformed encodings and unsafe schemes", () => {
    for (const bad of [
      "https://example.org",
      uri.replace("v=1", "v=2"),
      uri.replace("pair?", "pair/?"),
      uri.replace("restricted", "admin"),
      uri.replace(fingerprint, "ff"),
      uri.replace(room, "XYZ"),
      uri.replace(secret, "0".repeat(32)),
      uri.replace(secret, "%ZZ"),
      uri + "&role=primary",
      uri + "&relay=wss://example.org",
      uri + "#test",
      uri + "&addr=10.1.1.1:12",
      uri + "\n",
    ])
      expect(parsePairUriPreview(bad)).toBeNull();
  });
  it("only accepts secure custom relay URLs without credentials or query data", () => {
    expectTypeOf<ConnectSettingsPatch["relay_mode"]>().toEqualTypeOf<
      "official" | "custom" | undefined
    >();
    expect(validRelayUrl("wss://relay.example.org:8080")).toBe(true);
    expect(validRelayUrl("wss://127.example.com")).toBe(true);
    expect(validRelayUrl("wss://169.254.example.com")).toBe(true);
    expect(validRelayUrl("wss://192.168.1.15:7443/")).toBe(true);
    expect(validRelayUrl("wss://[::ffff:192.168.1.15]")).toBe(true);
    expect(validRelayUrl("wss://[fd00:ec2::255]")).toBe(true);
    for (const url of [
      "wss://",
      "wss://localhost",
      "wss://127.1",
      "wss://127.12.34.56",
      "wss://relay.example.org:8080/ws",
      "wss://relay.example.org/hidden/../",
      "ws://relay.example.org",
      "wss://user:pass@example.org",
      "wss://example.org/?token=test",
      "wss://example.org/#path",
    ])
      expect(validRelayUrl(url)).toBe(false);
  });
  it.each([
    "relay.localhost",
    "Relay.LocalHost.",
    "localhost.",
    "0.0.0.0",
    "[::]",
    "[::1]",
    "[::ffff:127.0.0.1]",
    "[::ffff:0:0]",
    "169.254.0.2",
    "169.254.169.254",
    "[::ffff:a9fe:1]",
    "[fe80::ff]",
    "[febf::1]",
    "100.100.100.200",
    "[::ffff:100.100.100.200]",
    "[fd00:ec2::254]",
    "224.1.2.3",
    "[ff02::1]",
    "relay.test\u0000",
    "relay.test\u007f",
  ])("rejects disallowed custom relay host %s", (host) => {
    expect(validRelayUrl("wss://" + host)).toBe(false);
  });
});

describe("Connect update and sync status", () => {
  it("never queues a denied or revoked request, even when the peer is offline", () => {
    const peer = {
      ...localDevice(disabledConnectSnapshot()),
      allow_remote_update: true,
      online: false,
    };
    const item = {
      device_id: "remote",
      operation_id: "",
      state: "" as const,
      target_version: "",
      queued: false,
      install_capability: "" as const,
      error: "VERIFY_FAILED",
    };
    expect(batchSkipReason(peer, item, true)).toBeNull();
    expect(
      batchSkipReason(peer, { ...item, error: "EXPIRED" }, true),
    ).toBeNull();
    expect(
      batchSkipReason(
        { ...peer, online: true },
        { ...item, error: "EXPIRED" },
        true,
      ),
    ).toBe("skipped");
    expect(batchSkipReason(peer, item, false)).toBe("offline");
    expect(batchSkipReason(peer, { ...item, error: "NOT_ALLOWED" }, true)).toBe(
      "disallowed",
    );
    expect(batchSkipReason(peer, { ...item, error: "REVOKED" }, true)).toBe(
      "skipped",
    );
  });
  it("counts eligible newer versions, including offline members, once", () => {
    const snapshot = disabledConnectSnapshot();
    snapshot.enabled = true;
    snapshot.local_version = "v1.10.0";
    const peer: ConnectPeerView = {
      ...localDevice(snapshot),
      version: "1.9.0",
      install_capability: "unattended",
      allow_remote_update: true,
    };
    snapshot.peers = [
      peer,
      { ...peer, online: false },
      { ...peer, version: "1.11.0" },
      { ...peer, version: "1.10.0" },
      { ...peer, install_capability: "local_auth_required" },
      { ...peer, install_capability: "manual_only" },
      { ...peer, allow_remote_update: false },
      { ...peer, update_state: "downloading" },
      { ...peer, queued_update_target: "1.10.0" },
    ];
    expect(countUpdatablePeers(snapshot)).toBe(2);
    expect(countUpdatablePeers({ ...snapshot, enabled: false })).toBe(0);
    expect(newerVersion("1.0.0-preview.2", "1.0.0-preview.10")).toBe(true);
    expect(newerVersion("1.0.0", "1.0.0-preview.2")).toBe(false);
    expect(newerVersion("dev", "1.0.0")).toBe(false);
  });
  it("only lists items enabled on both devices, including provider dependencies", () => {
    const local = { ...rolePresetScope("primary"), services: false };
    expect(enabledScopeKeys(local)).toEqual(["policies", "tokens"]);
    const peer = rolePresetScope("restricted");
    expect(enabledScopeKeys(local, peer)).toEqual(["policies"]);
    expect(enabledScopeKeys(local, { ...peer, policies: false })).toEqual([]);
  });
  it.each(["follower", "restricted"] as const)(
    "reports a check for a %s even with a positive revision",
    (local_role) => {
      const snapshot = disabledConnectSnapshot();
      snapshot.local_role = local_role;
      snapshot.sync_revision = 4;
      snapshot.peers = [localDevice(snapshot)];
      for (const revision of [4, 5]) {
        expect(
          syncResultKey(snapshot, { device_id: "", revision, pending: false }),
        ).toBe("connect.syncResult.checked");
      }
    },
  );
  it("never infers freshness or staging from a zero result", () => {
    const snapshot = disabledConnectSnapshot();
    snapshot.sync_revision = 17;
    snapshot.transports.relay = true;
    snapshot.sync_box_enabled = true;
    const result = { device_id: "", revision: 0, pending: false };
    expect(syncResultKey(snapshot, result)).toBe("connect.syncResult.checked");
    snapshot.peers = [localDevice(snapshot)];
    expect(syncResultKey(snapshot, result)).toBe("connect.syncResult.checked");
  });
  it("compares device progress with local and reachable offline revisions", () => {
    const snapshot = disabledConnectSnapshot();
    const peer = localDevice(snapshot);
    snapshot.sync_box_enabled = true;
    snapshot.sync_box_revision = 2;
    expect(peerSyncSummary(peer, snapshot)).toBe("connect.notSynced");
    expect(
      syncResultKey(snapshot, { device_id: "", revision: 0, pending: false }),
    ).toBe("connect.syncResult.noPeers");
    snapshot.sync_revision = 1;
    expect(peerSyncSummary(peer, snapshot)).toBe("connect.pending");
    expect(peerSyncSummary({ ...peer, synced_revision: 1 }, snapshot)).toBe(
      "connect.synced",
    );
    snapshot.transports.relay = true;
    expect(peerSyncSummary(peer, snapshot)).toBe("connect.pending");
    expect(peerSyncSummary({ ...peer, synced_revision: 2 }, snapshot)).toBe(
      "connect.synced",
    );
  });
});
