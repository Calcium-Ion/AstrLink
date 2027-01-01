import { readFileSync } from "node:fs";
import { describe, expect, it, vi } from "vitest";

import contract from "../../internal/bridge/testdata/desktop-contract.json";
import { scopeKeys, type ConnectPendingSyncProposal } from "../connect-model";
import { downloadAppUpdate } from "../update-bridge";
import { browserUpdateSnapshot } from "../update-model";
import * as bindings from "./bindings";
import { commandTable } from "./core";
import { eventTable } from "./events";

const { send, subscribe } = vi.hoisted(() => ({
  send: vi.fn(),
  subscribe: vi.fn(),
}));
vi.mock("./runtime", () => ({
  call: send,
  nativeRuntime: () => ({
    transport: {
      request: (method: string, args: unknown[]) => send(method, ...args),
    },
  }),
  event: (name: string) => ({ on: () => subscribe(name) }),
}));

describe("desktop client compatibility", () => {
  it("keeps all public command names, service methods and positional arguments", () => {
    expect(Object.keys(commandTable).sort()).toEqual(
      [...contract.commands].sort(),
    );
    const { events: _, ...groups } = bindings;
    expect(Object.keys(groups).sort()).toEqual([...contract.services].sort());
    const methods: string[] = [];
    for (const [service, group] of Object.entries(groups)) {
      for (const [name, fn] of Object.entries(group)) {
        // The fourth TestService parameter controls the local transport.
        const length = fn === bindings.Services.testService ? 3 : fn.length;
        const args = Array.from({ length }, (_, i) => "arg" + i);
        Reflect.apply(fn, group, args);
        const [method, ...sent] = send.mock.lastCall!;
        expect(method.toLowerCase()).toBe((service + "." + name).toLowerCase());
        expect(sent).toEqual(args);
        methods.push(method);
      }
    }
    expect(methods.sort()).toEqual([...contract.methods].sort());
    const source = readFileSync(
      new URL("./bindings.ts", import.meta.url),
      "utf8",
    );
    expect(source.match(/^export interface /gm)).toHaveLength(88);
    expect(source.match(/^export type /gm)).toHaveLength(39);
  });

  it("keeps the Connect commands in one-to-one positional correspondence with Go", () => {
    const scope = {
      services: true,
      credentials: false,
      policies: true,
      pricing: true,
      tokens: false,
    };
    const previewFields = [
      ...scopeKeys,
      "deletions",
      "conflicts",
    ] satisfies (keyof ConnectPendingSyncProposal["preview"])[];
    expect(previewFields).toEqual(contract.connectPreviewFields);
    const patch = { local_confirm_before_sync: true };
    const args = {
      mode: "relay",
      forget: false,
      patch,
      deviceId: "device",
      name: "Work",
      role: "restricted",
      scope,
      route: "lan",
      accept: true,
      uri: "ticket",
      proposalId: "proposal",
      approve: false,
      strategy: "stable",
      deviceIds: ["device"],
      queueOffline: true,
      operationId: "operation",
    };
    const expected: Record<string, unknown[]> = {
      GetSnapshot: [],
      ClearActivities: [],
      Enable: ["relay"],
      Disable: [false],
      UpdateSettings: [patch],
      RenameDevice: ["device", "Work"],
      SetDeviceRole: ["device", "restricted", scope],
      SetDeviceScope: ["device", scope],
      SetDeviceRoutePreference: ["device", "lan"],
      StartPairInvite: ["restricted", scope],
      CancelPair: [],
      ConfirmPair: [true],
      JoinWithPairURI: ["ticket"],
      RemoveDevice: ["device"],
      ManualRekey: [],
      SyncNow: ["device"],
      ResolveSyncProposal: ["proposal", false],
      PlanBatchUpdate: ["stable", ["device"]],
      StartBatchUpdate: ["stable", ["device"], true],
      CancelRemoteUpdate: ["device", "operation"],
    };
    expect(Object.keys(expected)).toHaveLength(20);
    for (const [method, positional] of Object.entries(expected)) {
      const command =
        "connect" +
        method
          .replace("URI", "Uri")
          .replace(/[A-Z]/g, (c) => "_" + c.toLowerCase());
      commandTable[command](args);
      expect(send).toHaveBeenLastCalledWith("Connect." + method, ...positional);
    }
  });

  it("exposes only credential history, pending focus and revocation to WebViews", () => {
    expect(Object.keys(bindings.CredentialBroker).sort()).toEqual([
      "openPending",
      "revoke",
      "state",
    ]);
    expect(
      Object.keys(commandTable)
        .filter((name) => name.startsWith("credential_broker_"))
        .sort(),
    ).toEqual([
      "credential_broker_open_pending",
      "credential_broker_revoke",
      "credential_broker_state",
    ]);
  });

  it("passes the one-time download source and leaves normal retries on the saved source", async () => {
    for (const source of ["download_site", "github"] as const) {
      send.mockResolvedValueOnce(browserUpdateSnapshot());
      await downloadAppUpdate(source);
      expect(send).toHaveBeenLastCalledWith(
        "Release.DownloadAppUpdate",
        source,
      );
    }
    send.mockResolvedValueOnce(browserUpdateSnapshot());
    await downloadAppUpdate();
    expect(send).toHaveBeenLastCalledWith("Release.DownloadAppUpdate", null);
  });

  it("passes the selected role and client scope to the native connection handler", () => {
    const request: bindings.ConnectionRequest = {
      client: "lody",
      action: "connect",
      mode: "mcp",
      workspace: "personal",
      roleId: "review",
    };
    commandTable.acp_relay_client({ request });
    expect(send).toHaveBeenLastCalledWith("AgentTools.RelayClient", request);
  });

  it("passes the selected IP separately from the local preview session", () => {
    const request = {
      tokenId: "token_01",
      client: "claude",
      action: "write",
      models: {},
      inferenceUrl: "http://localhost:18317",
    };
    for (const ip of [undefined, "192.168.1.20"]) {
      commandTable.preview_client_config_changes({
        ...request,
        network_ip: ip,
      });
      expect(send).toHaveBeenLastCalledWith(
        "Clients.PreviewClientConfigChanges",
        request.tokenId,
        "claude",
        null,
        null,
        "write",
        {},
        request.inferenceUrl,
        ip ?? "",
      );
    }
  });

  it("preserves every event, including the private resize subscription", () => {
    for (const [name, event] of Object.entries(eventTable)) {
      event.on(vi.fn());
      expect(subscribe).toHaveBeenLastCalledWith(name);
    }
    bindings.events.windowResized.on(vi.fn());
    expect(subscribe.mock.calls.map(([name]) => name).sort()).toEqual(
      [...contract.events].sort(),
    );
  });
});
