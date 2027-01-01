// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { settleClosedLayer } from "@/lib/test-layer-settle";
import { ConnectDevices } from "./ConnectDevices";
import {
  enableConnect,
  getConnectSnapshot,
  setConnectDeviceRole,
  setConnectTransportForTest,
  type ConnectTransport,
} from "./connect-bridge";
import {
  disabledConnectSnapshot,
  localDevice,
  rolePresetScope,
  type BatchStrategyWire,
  type ConnectPeerView,
  type ConnectSnapshot,
  type ConnectRole,
  type SyncScope,
} from "./connect-model";
import { applyLocale } from "./i18n";
import { refreshConnect, useConnectSnapshot } from "./use-connect";

function Sidebar() {
  useConnectSnapshot();
  return null;
}

const notices = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
}));
vi.mock("./notify", () => ({ notify: notices }));

const relayRepo = "https://github.com/Calcium-Ion/astrlink-relay";
const chineseGuide = relayRepo + "/blob/main/README.zh-CN.md";

const uri = `astrlink://pair?v=1&room=${"1".repeat(32)}&fp=${"2".repeat(64)}&s=${"3".repeat(32)}&role=restricted`;
const directUri = uri.replace(
  "room=" + "1".repeat(32),
  "addr=192.168.0.8%3A80",
);
const expires = () => new Date(Date.now() + 300000).toISOString();
const pair = () => ({
  peer_name: "Studio",
  code: "012345",
  role: "restricted" as const,
  scope: rolePresetScope("restricted"),
  expires_at: expires(),
});

function group(): ConnectSnapshot {
  const s: ConnectSnapshot = {
    ...disabledConnectSnapshot(),
    enabled: true,
    local_device_id: "local",
    local_fingerprint: "a".repeat(64),
    local_device_name: "Laptop",
    local_role: "primary",
    local_channel: "stable",
    local_version: "1.4.0",
    local_allow_remote_update: true,
    group_id: "group",
    key_gen: 2,
    sync_revision: 3,
    sync_box_enabled: true,
    sync_box_revision: 3,
    transports: {
      lan: true,
      tailscale: true,
      relay: true,
      relay_mode: "official",
      custom_relay_url: "",
    },
    activities: [
      { kind: "sync.applied", at: "2026-12-21T18:00:00Z" },
      { kind: "group.joined", at: "2026-12-20T18:00:00Z" },
      { kind: "secret should never render", at: "" },
    ],
  };
  const peer = (
    name: string,
    patch: Partial<ConnectPeerView> = {},
  ): ConnectPeerView => ({
    ...localDevice(s),
    device_id: name,
    name,
    platform: "linux",
    arch: "amd64",
    install_capability: "unattended",
    version: "1.2.0",
    role: "follower",
    active_route: "relay",
    routes: { lan_ms: null, relay_ms: 55, tailscale_ms: null },
    ...patch,
  });
  s.peers = [
    peer("Server"),
    peer("Debian", {
      install_capability: "local_auth_required",
      routes: { lan_ms: 3, relay_ms: 25, tailscale_ms: null },
    }),
    peer("Offline", { online: false, active_route: "", synced_revision: 1 }),
    peer("Updated", { version: "1.4.0", active_route: "lan" }),
    peer("Work", { allow_remote_update: false, active_route: "lan" }),
  ];
  return s;
}

const findButton = (text: string, within: ParentNode = document) => {
  const found = [...within.querySelectorAll("button")].find(
    (node) =>
      node.getAttribute("aria-label") === text ||
      node.textContent?.trim() === text,
  );
  if (!found) throw Error("Missing button " + text);
  return found;
};
const click = async (target: string | HTMLElement) =>
  act(async () => {
    (typeof target === "string" ? findButton(target) : target).click();
  });
const dialog = () => document.querySelector<HTMLElement>("[role=alertdialog]")!;
async function close(label: string) {
  await click(findButton(label, dialog()));
  await settleClosedLayer();
  expect(dialog()).toBeNull();
}
async function tab(name: string) {
  await act(async () => {
    findButton(name, document.querySelector("[role=tablist]")!).dispatchEvent(
      new MouseEvent("mousedown", { bubbles: true, button: 0 }),
    );
  });
}
function toggle(name: string) {
  const label = [...document.querySelectorAll("label")].find(
    (node) => node.textContent?.startsWith(name) && node.htmlFor,
  );
  if (!label) throw Error("Missing switch " + name);
  return document.getElementById(label.htmlFor) as HTMLButtonElement;
}
async function input(selector: string, value: string) {
  const field = document.querySelector<HTMLInputElement | HTMLTextAreaElement>(
    selector,
  )!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(
      Object.getPrototypeOf(field),
      "value",
    )!.set!.call(field, value);
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
function selectPeer(name: string) {
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>(
      "[data-slot=panel-body] button",
    ),
  ].find((node) => node.textContent?.startsWith(name));
  return click(button!);
}

describe("My Devices", () => {
  let container: HTMLDivElement;
  let root: Root;
  let current: ConnectSnapshot;
  let emit: (snapshot: ConnectSnapshot) => void;
  const onSettings = vi.fn();
  const patch = (next: Partial<ConnectSnapshot>) =>
    (current = { ...current, ...next });
  const setDevice = (id: string, fields: Partial<ConnectPeerView>) =>
    patch({
      peers: current.peers.map((peer) =>
        peer.device_id === id ? { ...peer, ...fields } : peer,
      ),
    });
  const plan = async (strategy: BatchStrategyWire, ids: string[]) => ({
    strategy,
    devices: ids.map((device_id) => ({
      device_id,
      target_version: device_id === "Offline" ? "" : "1.4.0",
      operation_id: "op-" + device_id,
      state: "" as const,
      queued: false,
      install_capability: "unattended" as const,
    })),
  });
  const api = {
    getConnectSnapshot: vi.fn(async () => current),
    clearConnectActivities: vi.fn(async () => patch({ activities: [] })),
    subscribeConnectSnapshot: vi.fn((listener) => {
      emit = listener;
      return () => {};
    }),
    enableConnect: vi.fn(async (mode) =>
      patch({
        enabled: true,
        paused: false,
        transports: { ...current.transports, relay: mode === "relay" },
      }),
    ),
    disableConnect: vi.fn(async (forget) =>
      patch({
        enabled: false,
        paused: !forget,
        group_id: forget ? "" : current.group_id,
        forget_pending: false,
        review_required: false,
      }),
    ),
    updateConnectSettings: vi.fn(async (settings) =>
      patch({
        ...settings,
        transports: { ...current.transports, ...settings },
      }),
    ),
    setConnectDeviceRole: vi.fn(
      async (id: string, role: ConnectRole, scope: SyncScope | null) =>
        setDevice(id, { role, scope: scope ?? rolePresetScope(role) }),
    ),
    setConnectDeviceScope: vi.fn(async (id: string, scope: SyncScope) =>
      setDevice(id, { scope }),
    ),
    setConnectDeviceRoutePreference: vi.fn(async (id, preferred_route) =>
      setDevice(id, { preferred_route }),
    ),
    renameConnectDevice: vi.fn(async (id: string, name: string) =>
      id === current.local_device_id
        ? patch({ local_device_name: name })
        : setDevice(id, { name }),
    ),
    removeConnectDevice: vi.fn(async (id) =>
      patch({ peers: current.peers.filter((p) => p.device_id !== id) }),
    ),
    manualConnectRekey: vi.fn(async () => patch({ key_gen: 3 })),
    syncConnectNow: vi.fn(async (device_id) => ({
      revision: 4,
      device_id,
      pending: false,
    })),
    startConnectPairInvite: vi.fn(
      async (role: ConnectRole, scope: SyncScope) => {
        const expires_at = expires();
        patch({ pending_pair: { expires_at, role: "" } });
        return { role, scope, uri, expires_at };
      },
    ),
    cancelConnectPair: vi.fn(async () => patch({ pending_pair: null })),
    confirmConnectPair: vi.fn(async () => patch({ pending_pair: null })),
    joinConnectWithPairUri: vi.fn(async () => {
      const pending_pair = pair();
      patch({ pending_pair });
      return pending_pair;
    }),
    planConnectBatchUpdate: vi.fn(plan),
    startConnectBatchUpdate: vi.fn(
      async (strategy: BatchStrategyWire, ids: string[]) => {
        setDevice("Server", {
          update_state: "downloading",
          update_target: "1.4.0",
        });
        return plan(strategy, ids);
      },
    ),
    cancelConnectRemoteUpdate: vi.fn(async (id) =>
      setDevice(id, { update_state: "canceled" }),
    ),
    resolveConnectSyncProposal: vi.fn(async () =>
      patch({ pending_sync_proposals: [] }),
    ),
  } satisfies ConnectTransport;
  beforeEach(() => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    vi.clearAllMocks();
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    current = group();
    setConnectTransportForTest(api);
  });
  afterEach(async () => {
    vi.useRealTimers();
    await act(async () => root.unmount());
    container.remove();
    setConnectTransportForTest(null);
    await applyLocale("zh-CN");
    vi.unstubAllGlobals();
  });
  const render = () =>
    act(async () =>
      root.render(<ConnectDevices onOpenSyncSettings={onSettings} />),
    );
  const navigate = (devices: boolean) =>
    act(async () => {
      root.render(
        <>
          <Sidebar />
          {devices && <ConnectDevices />}
        </>,
      );
    });
  const publish = async (next: Partial<ConnectSnapshot>) =>
    act(async () => emit(patch(next)));

  it("stays offline without bindings and never silently enables Connect", async () => {
    setConnectTransportForTest(null);
    expect((await getConnectSnapshot()).enabled).toBe(false);
    await expect(enableConnect("relay")).rejects.toThrow("connect_unavailable");
    await render();
    expect(findButton("开始使用").disabled).toBe(true);
    expect(api.enableConnect).not.toHaveBeenCalled();
    const modes = container.querySelector("[role=radiogroup]")!;
    expect(modes.classList.contains("grid-cols-1")).toBe(true);
    expect(modes.classList.contains("sm:grid-cols-2")).toBe(true);
  });
  it.each([
    ["仅直连模式", "direct_only"],
    ["自动连接（推荐）", "relay"],
  ])("opts into %s only after a click", async (label, mode) => {
    current = disabledConnectSnapshot();
    await render();
    expect(container.textContent).toContain("中继无法读取内容");
    expect(container.textContent).toContain("同步需设备同时在线");
    expect(container.textContent).toContain(
      "设备密钥保存在本机安全存储中；若系统询问钥匙串授权，请点击允许。",
    );
    await click(label);
    expect(api.enableConnect).not.toHaveBeenCalled();
    await click("开始使用");
    expect(api.enableConnect).toHaveBeenCalledWith(mode);
    expect(
      [...container.querySelectorAll("[role=tab]")].map(
        (node) => node.textContent,
      ),
    ).toEqual(["设备", "同步与网络", "活动记录"]);
  });
  it.each([true, false])(
    "retries a locked startup using stored consent (enabled %s)",
    async (enabled) => {
      current = disabledConnectSnapshot();
      patch({ keystore_locked: true, paused: true });
      api.enableConnect.mockImplementationOnce(async () =>
        patch({
          enabled,
          paused: false,
          keystore_locked: false,
          transports: { ...current.transports, relay: enabled },
        }),
      );
      await render();
      await click("重试");
      expect(api.enableConnect.mock.calls).toEqual([["resume"]]);
      expect(container.querySelectorAll("[role=tab]")).toHaveLength(
        enabled ? 3 : 0,
      );
    },
  );
  it("refreshes keychain status when the host rejects activation", async () => {
    current = disabledConnectSnapshot();
    api.enableConnect.mockImplementationOnce(async () => {
      patch({ keystore_locked: true, paused: true });
      throw Error("private diagnostic");
    });
    await render();
    await click("开始使用");
    expect(container.textContent).toContain("钥匙串已锁定");
    expect(findButton("开始使用").disabled).toBe(true);
    expect(notices.error).not.toHaveBeenCalledWith(
      expect.stringContaining("private"),
    );
    patch({ keystore_locked: false });
    await click("重试");
    expect(api.enableConnect.mock.calls).toEqual([["relay"], ["relay"]]);
    expect(container.querySelectorAll("[role=tab]")).toHaveLength(3);
  });
  it("retries a locked direct-link join in direct mode even when onboarding defaulted to relay", async () => {
    current = disabledConnectSnapshot();
    current.transports.relay = true;
    api.enableConnect.mockImplementationOnce(async () => {
      patch({ keystore_locked: true, paused: true });
      throw Error("locked");
    });
    await navigate(true);
    expect(findButton("自动连接（推荐）").getAttribute("aria-checked")).toBe(
      "true",
    );
    await click("加入已有设备组");
    await input("textarea", directUri);
    await click("连接邀请设备");
    await settleClosedLayer();
    expect(dialog()).toBeNull();
    expect(container.textContent).toContain("钥匙串已锁定");
    await navigate(false);
    await navigate(true);
    expect(findButton("仅直连模式").getAttribute("aria-checked")).toBe("true");
    expect(findButton("自动连接（推荐）").disabled).toBe(true);
    patch({ keystore_locked: false });
    await click("重试");
    expect(api.enableConnect.mock.calls).toEqual([
      ["direct_only"],
      ["direct_only"],
    ]);
    expect(current.transports.relay).toBe(false);
    expect(api.joinConnectWithPairUri).not.toHaveBeenCalled();
  });
  it("does not let an old read overwrite a push and blocks changes on keychain or rollback warnings", async () => {
    let finish!: (s: ConnectSnapshot) => void;
    api.getConnectSnapshot.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    await render();
    await publish({ keystore_locked: true });
    await act(async () => finish(disabledConnectSnapshot()));
    expect(container.textContent).toContain("钥匙串已锁定");
    expect(findButton("添加设备").disabled).toBe(true);
    patch({ keystore_locked: false });
    await click("重试");
    expect(api.getConnectSnapshot).toHaveBeenCalledTimes(2);
    expect(api.enableConnect).not.toHaveBeenCalled();
    expect(findButton("添加设备").disabled).toBe(false);
    await publish({ keystore_locked: false, review_required: true });
    expect(container.textContent).toContain("回滚");
    expect(container.textContent).not.toContain("重试");
    await publish({ review_required: false, paused: true });
    await click("恢复");
    expect(api.enableConnect).toHaveBeenCalledWith("relay");
  });
  it("lets a primary rename this device with Enter and a peer with Save", async () => {
    await render();
    await click("重命名设备");
    const field = dialog().querySelector("input")!;
    expect(field.value).toBe("Laptop");
    expect(field.hasAttribute("maxlength")).toBe(false);
    expect(dialog().textContent).toContain("最多 40 个字符");
    const save = findButton("保存", dialog());
    for (const value of ["", "  ", " Laptop ", "名".repeat(41)]) {
      await input("[role=alertdialog] input", value);
      expect(save.disabled).toBe(true);
    }
    const name = "🚀".repeat(40);
    await input("[role=alertdialog] input", name + "🚀");
    expect(save.disabled).toBe(true);
    expect(field.getAttribute("aria-invalid")).toBe("true");
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain(
      "40 个字符",
    );
    await input("[role=alertdialog] input", `  ${name}  `);
    expect(dialog().querySelector('[role="alert"]')).toBeNull();
    expect(save.disabled).toBe(false);
    const submit = new Event("submit", { bubbles: true, cancelable: true });
    await act(async () => {
      field.form!.dispatchEvent(submit);
    });
    await settleClosedLayer();
    expect(submit.defaultPrevented).toBe(true);
    expect(dialog()).toBeNull();
    expect(api.renameConnectDevice).toHaveBeenCalledWith("local", name);
    expect(container.textContent).toContain(name + "本机");
    await selectPeer("Server");
    await click("重命名设备");
    expect(dialog().querySelector("input")!.value).toBe("Server");
    await input("[role=alertdialog] input", "Workstation");
    api.renameConnectDevice.mockRejectedValueOnce(new Error("NOT_ALLOWED"));
    await click(findButton("保存", dialog()));
    expect(dialog().querySelector("input")!.value).toBe("Workstation");
    await close("保存");
    expect(api.renameConnectDevice).toHaveBeenLastCalledWith(
      "Server",
      "Workstation",
    );
    expect(container.textContent).toContain("Workstation");
  });
  it("blocks group and local pulls when all local sync items are off", async () => {
    patch({
      local_role: "follower",
      local_scope: {
        services: false,
        credentials: false,
        policies: false,
        pricing: false,
        tokens: false,
      },
    });
    await render();
    for (const label of ["同步全部", "拉取最新配置"]) {
      const button = findButton(label);
      expect(button.disabled).toBe(true);
      expect(button.title).toBe("未开启任何同步项");
      await click(button);
    }
    await selectPeer("Server");
    expect(findButton("从此设备拉取").disabled).toBe(true);
    expect(api.syncConnectNow).not.toHaveBeenCalled();
    expect(notices.success).not.toHaveBeenCalled();
  });
  it("blocks a targeted sync when the peer has no enabled items", async () => {
    setDevice("Server", {
      scope: {
        services: false,
        credentials: false,
        policies: false,
        pricing: false,
        tokens: false,
      },
    });
    await render();
    await selectPeer("Server");
    const target = findButton("同步到此设备");
    expect(target.disabled).toBe(true);
    expect(target.title).toBe("未开启任何同步项");
    expect(findButton("同步全部").disabled).toBe(false);
    await click(target);
    expect(api.syncConnectNow).not.toHaveBeenCalled();
    expect(notices.success).not.toHaveBeenCalled();
  });
  it("reports a group push when a rekey lowers the revision during sync", async () => {
    await render();
    api.syncConnectNow.mockImplementationOnce(async () => {
      emit(patch({ key_gen: 3, sync_revision: 1 }));
      return { device_id: "", revision: 1, pending: false };
    });
    await click("同步全部");
    expect(notices.success).toHaveBeenLastCalledWith(
      expect.stringContaining("同步到设备组"),
    );
  });
  it("only offers group sync on the primary and explains a solo sync", async () => {
    patch({
      peers: [],
      sync_box_enabled: false,
      local_scope: rolePresetScope("restricted"),
    });
    await render();
    expect(container.textContent).not.toContain("立即同步");
    expect(container.textContent).not.toContain("同步到此设备");
    const all = findButton("同步全部");
    expect(all.disabled).toBe(true);
    expect(all.title).toBe("暂无其他设备，添加设备后即可同步");
    await publish({ sync_box_enabled: true });
    expect(all.disabled).toBe(false);
    expect(all.title).toBe("同步范围：提供商、隐私策略、计费");
    await click(all);
    expect(notices.success).toHaveBeenLastCalledWith(
      "已将本机配置（提供商、隐私策略、计费）加密暂存，添加其他设备后将自动同步。",
    );
    await publish({ peers: group().peers });
    await click(all);
    expect(notices.success).toHaveBeenLastCalledWith(
      "已将本机配置（提供商、隐私策略、计费）同步到设备组。",
    );
    await publish({ sync_revision: 4 });
    await click(all);
    expect(notices.success).toHaveBeenLastCalledWith(
      "已将本机配置（提供商、隐私策略、计费）同步到设备组。",
    );
  });
  it.each(["follower", "restricted"] as const)(
    "shows pull actions and review feedback to a %s",
    async (local_role) => {
      patch({ local_role, local_scope: rolePresetScope("restricted") });
      await render();
      expect(container.querySelector('[aria-label="重命名设备"]')).toBeNull();
      await click("拉取最新配置");
      expect(api.syncConnectNow).toHaveBeenCalledWith("");
      expect(notices.success).toHaveBeenLastCalledWith(
        "已检查设备组最新配置（提供商、隐私策略、计费）。",
      );
      await publish({ sync_revision: 4 });
      await click("拉取最新配置");
      expect(notices.success).toHaveBeenLastCalledWith(
        "已检查设备组最新配置（提供商、隐私策略、计费）。",
      );
      await selectPeer("Server");
      expect(container.querySelector('[aria-label="重命名设备"]')).toBeNull();
      api.syncConnectNow.mockResolvedValueOnce({
        device_id: "Server",
        revision: 5,
        pending: true,
      });
      await click("从此设备拉取");
      expect(api.syncConnectNow).toHaveBeenLastCalledWith("Server");
      expect(notices.success).toHaveBeenLastCalledWith(
        "收到新的配置变更，请先审核后再写入本机。",
      );
    },
  );
  it.each([
    ["en", "Providers, Privacy policy, Pricing"],
    ["ja", "プロバイダー、プライバシーポリシー、料金"],
  ] as const)(
    "localizes the enabled scope list in %s",
    async (locale, scopes) => {
      await applyLocale(locale);
      patch({ local_scope: rolePresetScope("restricted") });
      await render();
      const button = container.querySelector<HTMLButtonElement>(
        "[data-slot=page-header] button[title]",
      )!;
      expect(button.title).toContain(scopes);
      await click(button);
      expect(notices.success).toHaveBeenCalledWith(
        expect.stringContaining(scopes),
      );
    },
  );
  it("explains the relay switch and security in plain language", async () => {
    await render();
    await tab("同步与网络");
    expect(container.textContent).toContain(
      "设备离线时加密暂存最新配置，上线后自动同步",
    );
    expect(container.textContent).toContain("密钥版本 #2");
    expect(container.textContent).toContain("中继仅转发和暂存密文");
    expect(container.textContent).not.toContain("系统钥匙串服务");
    expect(container.textContent).not.toMatch(/Hybrid PQC|Key Gen|AAD|暂存箱/);
    await publish({ transports: { ...current.transports, relay: false } });
    expect(toggle("离线自动同步").disabled).toBe(true);
    expect(container.textContent).toContain("启用中继后可用");
    expect(container.textContent).toContain("不经过任何中继服务器");
    await publish({ group_id: "", key_gen: 0, local_key_file_fallback: true });
    expect(container.textContent).not.toContain("密钥版本");
    expect(container.textContent).toContain("添加第一台设备后");
    expect(container.textContent).toContain("仅本用户可读");
  });
  it("confirms clearing all activity while paused, even from an empty filter", async () => {
    await applyLocale("en");
    patch({ enabled: false, paused: true, peers: [] });
    await render();
    await tab("Activity");
    await click("Updates");
    const clear = findButton("Clear activity");
    expect(
      clear
        .closest("[data-slot=panel-header]")
        ?.querySelector("[data-slot=segmented-control]"),
    ).toBeTruthy();
    expect(clear.disabled).toBe(false);
    await click(clear);
    expect(dialog().textContent).toContain("Clear all activity?");
    expect(dialog().textContent).toContain(
      "Paired devices and sync settings are not affected.",
    );
    await close("Cancel");
    expect(api.clearConnectActivities).not.toHaveBeenCalled();
    let finish!: (snapshot: ConnectSnapshot) => void;
    api.clearConnectActivities.mockImplementationOnce(
      () =>
        new Promise<ConnectSnapshot>((resolve) => {
          finish = resolve;
        }),
    );
    await click(clear);
    const confirm = findButton("Clear all", dialog());
    await click(confirm);
    expect(clear.disabled).toBe(true);
    expect(dialog().textContent).toContain("Clearing…");
    expect(dialog().contains(confirm)).toBe(false);
    expect(findButton("Cancel", dialog()).disabled).toBe(true);
    expect(api.clearConnectActivities).toHaveBeenCalledOnce();
    await act(async () => finish(patch({ activities: [] })));
    await settleClosedLayer();
    expect(dialog()).toBeNull();
    expect(clear.disabled).toBe(true);
    await click("All");
    expect(container.textContent).toContain("No activity yet");
    expect(container.querySelector("time")).toBeNull();
    await click(clear);
    expect(dialog()).toBeNull();
  });

  it("keeps activity on a clear error and disables clearing with a locked vault", async () => {
    await render();
    await tab("活动记录");
    api.clearConnectActivities.mockRejectedValueOnce(
      new Error("private diagnostic"),
    );
    await click("清空记录");
    await close("确认清空");
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      "操作未完成",
    );
    expect(container.textContent).not.toContain("private diagnostic");
    expect(container.querySelectorAll("time")).toHaveLength(2);
    await publish({ keystore_locked: true });
    expect(findButton("清空记录").disabled).toBe(true);
  });

  it("keeps the local device first, filters, searches and shows only known activity", async () => {
    await render();
    expect(
      container.querySelector("[data-slot=panel-body] button")?.textContent,
    ).toContain("Laptop本机");
    expect(container.textContent).toContain("待同步");
    expect(container.textContent).toContain("5/6 在线 · 已开启离线同步");
    expect(container.textContent).not.toContain("配置 v");
    expect(container.querySelector('[title="配置版本 v3"]')?.textContent).toBe(
      "已同步",
    );
    expect(container.querySelector('[title="配置版本 v1"]')?.textContent).toBe(
      "待同步",
    );
    await click("可更新");
    expect(container.textContent).not.toContain("Debian");
    await click("全部");
    await click("搜索设备");
    await input("input[type=search]", "debian");
    expect(container.querySelectorAll('[aria-label="清除搜索"]')).toHaveLength(
      1,
    );
    expect(findButton("关闭设备搜索")).toBeDefined();
    expect(container.textContent).toContain(".deb");
    expect(container.textContent).not.toContain("Laptop");
    await input("input[type=search]", "missing");
    expect(container.textContent).toContain("没有匹配的结果");
    expect(container.textContent).toContain("没有符合筛选条件的设备");
    await tab("同步与网络");
    await click("设置 → 同步与备份");
    expect(onSettings).toHaveBeenCalledOnce();
    await tab("活动记录");
    expect(container.textContent).toContain("已加入设备组");
    expect(container.textContent).not.toContain("secret");
    expect(container.querySelectorAll("time")).toHaveLength(2);
    await click("配置同步");
    expect(container.textContent).not.toContain("已加入设备组");
    await click("版本更新");
    expect(container.textContent).toContain("暂无活动记录");
    await tab("设备");
    expect(container.textContent).toContain("Laptop");
  });
  it.each([
    ["en", "How to self-host a relay"],
    ["ja", "リレーのセルフホスト手順"],
  ] as const)(
    "links to the relay repository during %s onboarding",
    async (locale, label) => {
      current = disabledConnectSnapshot();
      current.transports.relay_mode = "custom";
      current.transports.custom_relay_url = "wss://relay.example.org";
      await applyLocale(locale);
      await render();
      expect(
        container.querySelector(`a[href="${relayRepo}"]`)?.textContent,
      ).toBe(label);
    },
  );
  it("discloses the saved relay address on first run and before joining", async () => {
    current = disabledConnectSnapshot();
    const endpoint = "wss://relay.example.org";
    current.transports.relay_mode = "custom";
    current.transports.custom_relay_url = endpoint;
    await render();
    expect(container.textContent).toContain(endpoint);
    expect(container.textContent).not.toContain("自动连接（推荐）");
    await click("加入已有设备组");
    await input("textarea", uri);
    expect(dialog().textContent).toContain(endpoint);
    await close("取消");
  });
  it.each(["添加设备", "批量更新 (2)"])(
    "closes %s permanently when the host becomes blocked",
    async (label) => {
      await render();
      await click(label);
      expect(dialog()).not.toBeNull();
      await publish({ review_required: true });
      await settleClosedLayer();
      expect(dialog()).toBeNull();
      await publish({ review_required: false });
      expect(dialog()).toBeNull();
    },
  );
  it("moves focus between the originating device and the narrow detail back button without scrolling", async () => {
    await render();
    expect(
      container.querySelector("[role=tablist]")?.parentElement?.className,
    ).toContain("flex-wrap");
    const split = container.querySelector("[data-slot=split-workspace]")!;
    Object.defineProperty(split, "clientWidth", {
      value: 600,
      configurable: true,
    });
    const row = Array.from(
      split.querySelectorAll<HTMLButtonElement>(
        "[data-slot=panel-body] button",
      ),
    ).find((n) => n.textContent?.startsWith("Server"))!;
    const focus = vi.spyOn(row, "focus");
    await click(row);
    const back = findButton("返回");
    expect(document.activeElement).toBe(back);
    await click(back);
    expect(document.activeElement).toBe(row);
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    focus.mockRestore();
  });
  it("blocks demotion of the only primary and accepts null to request host role defaults", async () => {
    await render();
    expect(findButton("副机 / 开发机").disabled).toBe(true);
    expect(container.textContent).toContain("唯一的主力机");
    await click("副机 / 开发机");
    expect(api.setConnectDeviceRole).not.toHaveBeenCalled();
    await act(async () => emit(setDevice("Server", { role: "primary" })));
    expect(findButton("副机 / 开发机").disabled).toBe(false);
    await setConnectDeviceRole("Server", "primary", null);
    expect(api.setConnectDeviceRole).toHaveBeenCalledWith(
      "Server",
      "primary",
      null,
    );
  });
  it("stages keyboard promotion and leaves the peer unchanged on cancel", async () => {
    await render();
    await selectPeer("Server");
    const follower = findButton("副机 / 开发机");
    await act(async () => {
      follower.focus({ preventScroll: true });
      document.dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }),
      );
      findButton("主力机").focus({ preventScroll: true });
      document.dispatchEvent(
        new KeyboardEvent("keyup", { key: "ArrowLeft", bubbles: true }),
      );
    });
    expect(dialog().textContent).toContain("主力机");
    expect(dialog().textContent).toContain("Server");
    expect(api.setConnectDeviceRole).not.toHaveBeenCalled();
    await close("取消");
    expect(follower.getAttribute("aria-checked")).toBe("true");
  });
  it.each([
    ["凭据", "credentials"],
    ["访问令牌", "tokens"],
  ] as const)(
    "requires approval before syncing %s to a peer",
    async (label, key) => {
      setDevice("Server", {
        role: "restricted",
        scope: rolePresetScope("restricted"),
      });
      await render();
      await selectPeer("Server");
      await click(toggle(label));
      expect(dialog().textContent).toContain("Server");
      expect(dialog().textContent).toContain(label);
      expect(api.setConnectDeviceScope).not.toHaveBeenCalled();
      await close("取消");
      expect(toggle(label).getAttribute("aria-checked")).toBe("false");
      await click(toggle(label));
      await close("确认");
      expect(api.setConnectDeviceScope).toHaveBeenCalledWith("Server", {
        ...rolePresetScope("restricted"),
        [key]: true,
      });
      await click(toggle(label));
      expect(dialog()).toBeNull();
      expect(api.setConnectDeviceScope).toHaveBeenCalledTimes(2);
    },
  );
  const approvalLabel = "允许代其他设备审批隐私输入";
  it("shows private input approval only on the grouped local primary", async () => {
    setDevice("Server", { role: "primary" });
    await render();
    expect(toggle(approvalLabel).disabled).toBe(false);
    await selectPeer("Server");
    expect(container.textContent).not.toContain(approvalLabel);
    await selectPeer("Laptop");
    await publish({ paused: true });
    expect(toggle(approvalLabel).disabled).toBe(true);
    await publish({ paused: false, local_role: "follower" });
    expect(container.textContent).not.toContain(approvalLabel);
    await publish({ local_role: "restricted" });
    expect(container.textContent).not.toContain(approvalLabel);
    await publish({ local_role: "primary", group_id: "", peers: [] });
    expect(container.textContent).not.toContain(approvalLabel);
  });
  it("requires confirmation before opting into remote private input approval", async () => {
    await render();
    await click(toggle(approvalLabel));
    expect(dialog().textContent).toContain("端到端加密");
    await close("取消");
    expect(toggle(approvalLabel).getAttribute("aria-checked")).toBe("false");
    await click(toggle(approvalLabel));
    expect(api.updateConnectSettings).not.toHaveBeenCalled();
    await close("确认");
    expect(api.updateConnectSettings).toHaveBeenCalledExactlyOnceWith({
      local_allow_remote_input_approval: true,
    });
    expect(toggle(approvalLabel).getAttribute("aria-checked")).toBe("true");
  });
  it("turns off remote private input approval immediately", async () => {
    patch({ local_allow_remote_input_approval: true });
    await render();
    await click(toggle(approvalLabel));
    expect(dialog()).toBeNull();
    expect(api.updateConnectSettings).toHaveBeenCalledExactlyOnceWith({
      local_allow_remote_input_approval: false,
    });
    expect(toggle(approvalLabel).getAttribute("aria-checked")).toBe("false");
  });
  it("confirms remote update consent and disabling restricted-device approvals", async () => {
    patch({
      local_role: "restricted",
      local_allow_remote_update: false,
      local_confirm_before_sync: true,
    });
    await render();
    for (const [label, patch] of [
      ["允许设备组触发更新", { local_allow_remote_update: true }],
      ["写入前在本机确认", { local_confirm_before_sync: false }],
    ] as const) {
      api.updateConnectSettings.mockClear();
      await click(toggle(label));
      expect(dialog().textContent).toContain("Laptop");
      await close("取消");
      expect(api.updateConnectSettings).not.toHaveBeenCalled();
      await click(toggle(label));
      await close("确认");
      expect(api.updateConnectSettings).toHaveBeenCalledWith(patch);
    }
  });
  it("applies a role preset atomically and enforces dependent scope switches", async () => {
    await render();
    await selectPeer("Server");
    await click("办公 / 临时机");
    expect(api.setConnectDeviceRole).not.toHaveBeenCalled();
    expect(dialog().textContent).toContain("Server");
    expect(dialog().textContent).toContain("办公 / 临时机");
    expect(dialog().textContent).toContain("提供商 · 隐私策略 · 计费");
    expect(dialog().textContent).not.toContain("凭据");
    await close("取消");
    expect(api.setConnectDeviceRole).not.toHaveBeenCalled();
    await click("办公 / 临时机");
    await close("确认");
    expect(api.setConnectDeviceRole).toHaveBeenCalledWith(
      "Server",
      "restricted",
      rolePresetScope("restricted"),
    );
    expect(toggle("凭据").getAttribute("aria-checked")).toBe("false");
    await click("副机 / 开发机");
    expect(dialog().textContent).toContain("访问令牌");
    await close("确认");
    expect(toggle("凭据").getAttribute("aria-checked")).toBe("true");
    expect(container.textContent).toContain("订阅账号需在各设备单独登录");
    await click(toggle("提供商"));
    expect(api.setConnectDeviceScope).toHaveBeenCalledWith("Server", {
      services: false,
      pricing: false,
      credentials: false,
      policies: true,
      tokens: true,
    });
    expect(toggle("凭据").disabled).toBe(true);
    expect(container.textContent).not.toContain("订阅账号需在各设备单独登录");
    expect(toggle("计费").disabled).toBe(true);
    expect(toggle("访问令牌").disabled).toBe(false);
    expect(toggle("允许设备组触发更新").disabled).toBe(true);
    await click("完整指纹");
    expect(container.textContent).toContain("a".repeat(64));
    await click("同步到此设备");
    expect(api.syncConnectNow).toHaveBeenCalledWith("Server");
    expect(notices.success).toHaveBeenCalledWith(
      "已向「Server」发起同步（隐私策略、访问令牌）。",
    );
  });
  it("changes this device's update consent, syncs the group and pins or restores a peer route", async () => {
    await render();
    await click(toggle("允许设备组触发更新"));
    expect(api.updateConnectSettings).toHaveBeenCalledWith({
      local_allow_remote_update: false,
    });
    await click("同步全部");
    expect(api.syncConnectNow).toHaveBeenCalledWith("");
    await selectPeer("Debian");
    const route = [...container.querySelectorAll("button")].find(
      (n) =>
        n.textContent?.includes("3 ms") && n.textContent?.includes("局域网"),
    );
    await click(route!);
    expect(api.setConnectDeviceRoutePreference).toHaveBeenCalledWith(
      "Debian",
      "lan",
    );
    await click("恢复自动优选");
    expect(api.setConnectDeviceRoutePreference).toHaveBeenLastCalledWith(
      "Debian",
      "auto",
    );
  });
  it("selects the invite role before issuing a QR code, burns it on edit and verifies both ends", async () => {
    await render();
    await click("添加设备");
    expect(api.startConnectPairInvite).not.toHaveBeenCalled();
    const roles = dialog().querySelector("[data-slot=radio-group]")!;
    expect(roles.classList.contains("grid-cols-1")).toBe(true);
    expect(roles.classList.contains("sm:grid-cols-3")).toBe(true);
    expect(dialog().textContent).not.toContain(uri);
    await click(findButton("办公 / 临时机", dialog()));
    expect(findButton("凭据", dialog()).getAttribute("aria-checked")).toBe(
      "false",
    );
    await click(findButton("提供商", dialog()));
    expect(findButton("计费", dialog()).disabled).toBe(true);
    await click(findButton("生成配对码", dialog()));
    expect(api.startConnectPairInvite).toHaveBeenCalledWith("restricted", {
      ...rolePresetScope("restricted"),
      services: false,
      pricing: false,
    });
    expect(dialog().querySelector("svg[role=img]")).not.toBeNull();
    expect(dialog().textContent).toContain(uri);
    expect(dialog().querySelector("[role=timer]")).not.toBeNull();
    expect(findButton("修改角色", dialog()).dataset.variant).toBe("outline");
    expect(dialog().querySelector("[role=status]")?.textContent).toContain(
      "等待对方扫码",
    );
    expect(
      dialog().querySelector("[data-slot=alert-dialog-action]"),
    ).toBeNull();
    await click("修改角色");
    expect(api.cancelConnectPair).toHaveBeenCalledOnce();
    await click("生成配对码");
    const ticket = await api.startConnectPairInvite.mock.results.at(-1)!.value;
    await publish({ pending_pair: { expires_at: ticket.expires_at } });
    expect(dialog().textContent).toContain(uri);
    await publish({
      pending_pair: {
        ...pair(),
        scope: ticket.scope,
        expires_at: ticket.expires_at,
      },
    });
    expect(dialog().textContent).toContain("Studio");
    expect(dialog().querySelector("[role=timer]")).not.toBeNull();
    expect(dialog().textContent).toContain("012345");
    expect(dialog().textContent).not.toContain(uri);
    expect(api.confirmConnectPair).not.toHaveBeenCalled();
    await close("确认加入设备组");
    expect(api.confirmConnectPair).toHaveBeenCalledWith(true);
    expect(api.cancelConnectPair).toHaveBeenCalledOnce();
  });
  it("counts down the relay's two-minute invite deadline", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    api.startConnectPairInvite.mockImplementationOnce(async (role, scope) => {
      const expires_at = new Date(Date.now() + 120000).toISOString();
      patch({ pending_pair: { expires_at } });
      return { role, scope, uri, expires_at };
    });
    await render();
    await click("添加设备");
    await click("生成配对码");
    expect(dialog().querySelector("[role=timer]")?.textContent).toContain(
      "2:00",
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(dialog().querySelector("[role=timer]")?.textContent).toContain(
      "1:59",
    );
    await close("取消");
  });
  it("recovers a dropped pairing event by polling only while waiting for the peer", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    await render();
    await click("添加设备");
    await click("生成配对码");
    const expires_at = current.pending_pair!.expires_at;
    patch({ pending_pair: { ...pair(), expires_at } });
    api.getConnectSnapshot.mockClear();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1499);
    });
    expect(api.getConnectSnapshot).not.toHaveBeenCalled();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(dialog().textContent).toContain("012345");
    expect(dialog().querySelector("[role=timer]")).not.toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000);
    });
    expect(api.getConnectSnapshot).toHaveBeenCalledOnce();
    await close("取消");
  });
  it.each(["invite", "join"])(
    "clears stale %s data when a host attempt ends or changes",
    async (mode) => {
      await render();
      await click("添加设备");
      if (mode === "invite") {
        await click("生成配对码");
        expect(dialog().textContent).toContain(uri);
        await publish({
          pending_pair: {
            ...pair(),
            expires_at: new Date(Date.now() + 600000).toISOString(),
          },
        });
      } else {
        await click("加入已有设备组");
        await input("textarea", uri);
        await click("连接邀请设备");
        expect(dialog().textContent).toContain("012345");
        await publish({ pending_pair: null });
      }
      expect(dialog().textContent).not.toContain("012345");
      expect(dialog().textContent).not.toContain(uri);
      expect(dialog().textContent).toContain("已取消");
      await click(findButton("重试", dialog()));
      expect(dialog().textContent).not.toContain("已取消");
      expect(api.cancelConnectPair).not.toHaveBeenCalled();
      await close("取消");
    },
  );
  it.each(["invite", "join"])(
    "locks %s submission and cancels a response arriving after close",
    async (mode) => {
      let finish!: () => void;
      const wait = new Promise<void>((resolve) => {
        finish = resolve;
      });
      await render();
      await click("添加设备");
      if (mode === "invite") {
        api.startConnectPairInvite.mockImplementationOnce(
          async (role, scope) => {
            await wait;
            return { uri, role, scope, expires_at: expires() };
          },
        );
      } else {
        await click("加入已有设备组");
        await input("textarea", uri);
        api.joinConnectWithPairUri.mockImplementationOnce(async () => {
          await wait;
          return pair();
        });
      }
      const submit = findButton(
        mode === "invite" ? "生成配对码" : "连接邀请设备",
        dialog(),
      );
      await act(async () => {
        submit.click();
        submit.click();
      });
      expect(
        mode === "invite"
          ? api.startConnectPairInvite
          : api.joinConnectWithPairUri,
      ).toHaveBeenCalledOnce();
      await close("取消");
      api.cancelConnectPair.mockClear();
      await act(async () => finish());
      expect(api.cancelConnectPair).toHaveBeenCalledOnce();
      expect(dialog()).toBeNull();
    },
  );
  it("serializes role edits when the host is still canceling the previous invite", async () => {
    await render();
    await click("添加设备");
    await click("生成配对码");
    const edit = findButton("修改角色", dialog());
    await act(async () => {
      edit.click();
      edit.click();
    });
    expect(api.cancelConnectPair).toHaveBeenCalledOnce();
    expect(findButton("生成配对码", dialog()).disabled).toBe(false);
    await close("取消");
  });
  it("cancels an outstanding invitation on close and never shows expired tickets", async () => {
    api.startConnectPairInvite.mockResolvedValueOnce({
      role: "primary",
      scope: rolePresetScope("primary"),
      uri,
      expires_at: new Date(0).toISOString(),
    });
    await render();
    await click("添加设备");
    await click("生成配对码");
    expect(dialog().textContent).not.toContain(uri);
    expect(dialog().textContent).toContain("已失效");
    await close("取消");
    expect(api.cancelConnectPair).toHaveBeenCalledOnce();
  });
  it("joins from first run, rejects bad URIs and never enables a relay in direct mode", async () => {
    current = disabledConnectSnapshot();
    await render();
    await click("仅直连模式");
    await click("加入已有设备组");
    await input("textarea", "https://example.org");
    expect(findButton("连接邀请设备").disabled).toBe(true);
    await input("textarea", uri);
    expect(findButton("连接邀请设备").disabled).toBe(true);
    expect(dialog().textContent).toContain("此链接需要中继");
    expect(api.enableConnect).not.toHaveBeenCalled();
    await input("textarea", directUri);
    await click("连接邀请设备");
    expect(api.enableConnect).toHaveBeenCalledWith("direct_only");
    expect(api.joinConnectWithPairUri).toHaveBeenCalledWith(directUri);
    expect(dialog().querySelector("[role=timer]")).not.toBeNull();
    expect(dialog().textContent).toContain("012345");
    expect(dialog().querySelector("textarea")).toBeNull();
    await close("确认加入设备组");
    expect(api.confirmConnectPair).toHaveBeenCalledOnce();
  });
  it("persists a custom relay before first activation", async () => {
    current = disabledConnectSnapshot();
    await render();
    expect(container.querySelector(`a[href="${chineseGuide}"]`)).toBeNull();
    await click("自建中继");
    expect(
      findButton("自动连接（自建中继）").getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      container.querySelector(`a[href="${chineseGuide}"]`)?.textContent,
    ).toBe("如何部署自建中继");
    await input("input[type=url]", "wss://127.0.0.1");
    expect(findButton("开始使用").disabled).toBe(true);
    await input("input[type=url]", "wss://relay.example.org:8443");
    await click("开始使用");
    expect(api.updateConnectSettings).toHaveBeenCalledWith({
      relay_mode: "custom",
      custom_relay_url: "wss://relay.example.org:8443",
    });
    expect(api.enableConnect).toHaveBeenCalledWith("relay");
    expect(api.updateConnectSettings).toHaveBeenCalledBefore(api.enableConnect);
  });
  it.each([true, false])(
    "applies local confirmation (%s) before the first restricted import on a custom relay",
    async (confirm) => {
      current = disabledConnectSnapshot();
      let writes = 0;
      api.confirmConnectPair.mockImplementationOnce(async () => {
        if (!current.local_confirm_before_sync) writes++;
        return patch({ pending_pair: null });
      });
      await render();
      await click("加入已有设备组");
      await click(findButton("自建中继", dialog()));
      await input("textarea", uri);
      expect(findButton("连接邀请设备", dialog()).disabled).toBe(true);
      await input(
        "[role=alertdialog] input[type=url]",
        "wss://relay.example.org",
      );
      await click("连接邀请设备");
      expect(api.updateConnectSettings).toHaveBeenCalledWith({
        relay_mode: "custom",
        custom_relay_url: "wss://relay.example.org",
      });
      expect(api.updateConnectSettings).toHaveBeenCalledBefore(
        api.enableConnect,
      );
      expect(api.enableConnect).toHaveBeenCalledBefore(
        api.joinConnectWithPairUri,
      );
      const choice = toggle("写入前在本机确认");
      expect(choice.getAttribute("aria-checked")).toBe("true");
      if (!confirm) await click(choice);
      expect(writes).toBe(0);
      await close("确认加入设备组");
      expect(api.updateConnectSettings).toHaveBeenLastCalledWith({
        local_confirm_before_sync: confirm,
      });
      expect(
        api.updateConnectSettings.mock.invocationCallOrder.at(-1),
      ).toBeLessThan(api.confirmConnectPair.mock.invocationCallOrder[0]);
      expect(writes).toBe(confirm ? 0 : 1);
    },
  );
  it("leaves the join unconfirmed if saving the first import choice fails", async () => {
    current = disabledConnectSnapshot();
    await render();
    await click("加入已有设备组");
    await input("textarea", uri);
    await click("连接邀请设备");
    api.updateConnectSettings.mockRejectedValueOnce(Error(uri));
    await click("确认加入设备组");
    expect(api.confirmConnectPair).not.toHaveBeenCalled();
    expect(dialog().textContent).not.toContain(uri);
    await close("取消");
  });
  it.each([
    ["RELAY_UNAVAILABLE", "无法连接中继"],
    ["RELAY_ROOM_TAKEN", "已被占用"],
    ["RATE_LIMITED", "请求过于频繁"],
  ])(
    "localizes %s without disclosing invite material",
    async (code, expected) => {
      api.startConnectPairInvite.mockRejectedValueOnce(code);
      await render();
      await click("添加设备");
      await click("生成配对码");
      expect(dialog().textContent).toContain(expected);
      expect(dialog().textContent).not.toContain(uri);
      await close("取消");
    },
  );
  it("switches pairing modes and shows no raw errors even when a join fails", async () => {
    api.joinConnectWithPairUri.mockRejectedValueOnce(Error(uri));
    await render();
    await click("添加设备");
    await click("加入已有设备组");
    await input("textarea", uri);
    await click("连接邀请设备");
    expect(dialog().textContent).toContain("操作未完成");
    expect(dialog().textContent).not.toContain(uri);
    await close("取消");
    expect(api.cancelConnectPair).not.toHaveBeenCalled();
  });
  it("keeps the host's actual activation state after a failed first-run join", async () => {
    current = disabledConnectSnapshot();
    api.joinConnectWithPairUri.mockRejectedValueOnce(Error(uri));
    await render();
    await click("加入已有设备组");
    await input("textarea", uri);
    await click("连接邀请设备");
    expect(api.enableConnect).toHaveBeenCalledWith("relay");
    expect(document.querySelector("textarea")?.value).toBe("");
    await close("取消");
    expect(container.querySelectorAll("[role=tab]")).toHaveLength(3);
  });
  it("plans all strategies, skips local authorization and current versions, queues offline devices and cancels by operation", async () => {
    await navigate(true);
    await click("批量更新 (2)");
    expect(api.planConnectBatchUpdate.mock.calls[0][0]).toBe("per_device");
    for (const [label, wire] of [
      ["与本机同版", "same_version"],
      ["最新稳定版", "stable"],
      ["最新预览版", "preview"],
    ]) {
      await click(findButton(label, dialog()));
      expect(api.planConnectBatchUpdate.mock.lastCall?.[0]).toBe(wire);
    }
    expect(dialog().textContent).toContain("预览版可能不稳定");
    expect(dialog().textContent).toContain(".deb");
    expect(dialog().textContent).toContain("已是最新版本");
    for (const name of ["Debian", "Updated", "Work", "Offline"])
      expect(findButton(name, dialog()).disabled).toBe(true);
    expect(findButton("Server", dialog()).disabled).toBe(false);
    await click(
      dialog().querySelector<HTMLButtonElement>(
        "[role=checkbox]:not([aria-label])",
      )!,
    );
    expect(findButton("Offline", dialog()).getAttribute("aria-checked")).toBe(
      "true",
    );
    await close("开始更新 (2)");
    expect(api.startConnectBatchUpdate).toHaveBeenCalledWith(
      "preview",
      ["Server", "Offline"],
      true,
    );
    await navigate(false);
    await navigate(true);
    expect(api.subscribeConnectSnapshot).toHaveBeenCalledOnce();
    await selectPeer("Server");
    expect(container.querySelector("[role=progressbar]")).not.toBeNull();
    api.getConnectSnapshot.mockRejectedValueOnce(Error("transient"));
    await act(async () => refreshConnect());
    expect(notices.warning).toHaveBeenCalledWith(
      expect.stringContaining("暂时无法刷新"),
    );
    expect(container.querySelector("[role=progressbar]")).not.toBeNull();
    await click("取消更新");
    expect(api.cancelConnectRemoteUpdate).toHaveBeenCalledWith(
      "Server",
      "op-Server",
    );
  });
  it("replans on channel and eligibility changes and remembers exclusions", async () => {
    await render();
    await click("批量更新 (2)");
    await click(findButton("Server", dialog()));
    expect(api.planConnectBatchUpdate).toHaveBeenCalledOnce();
    let calls = 1;
    for (const patch of [
      { online: true },
      { channel: "preview" },
      { version: "1.2.1" },
      { install_capability: "manual_only" },
      { allow_remote_update: false },
    ] as const) {
      await act(async () => emit(setDevice("Offline", patch)));
      expect(api.planConnectBatchUpdate).toHaveBeenCalledTimes(++calls);
      expect(findButton("Server", dialog()).getAttribute("aria-checked")).toBe(
        "false",
      );
    }
    await publish({ sync_revision: 77 });
    expect(api.planConnectBatchUpdate).toHaveBeenCalledTimes(calls);
    await close("取消");
  });
  it("formats queued strategies or versions and cancels by a host-provided operation after reload", async () => {
    await render();
    await selectPeer("Server");
    for (const [target, label] of [
      ["per_device", "按各机渠道"],
      ["stable", "最新稳定版"],
      ["preview", "最新预览版"],
      ["v1.4.5", "v1.4.5"],
    ]) {
      await act(async () =>
        emit(
          setDevice("Server", {
            queued_update_target: target,
            update_target: "previous",
            update_operation_id: "host-op",
          }),
        ),
      );
      expect(container.textContent).toContain(label);
      expect(container.textContent).not.toContain("previous");
    }
    await click("取消更新");
    expect(api.cancelConnectRemoteUpdate).toHaveBeenCalledWith(
      "Server",
      "host-op",
    );
  });
  it("renders localized terminal results instead of a stale progress bar", async () => {
    await render();
    await selectPeer("Server");
    for (const [state, label] of [
      ["failed", "更新失败"],
      ["deferred", "更新已推迟"],
      ["canceled", "更新已取消"],
      ["recovery_required", "请在目标设备上恢复"],
      ["succeeded", "更新成功"],
    ] as const) {
      await act(async () =>
        emit(
          setDevice("Server", { update_state: state, update_target: "1.9.0" }),
        ),
      );
      expect(container.textContent).toContain(label + " 1.9.0");
      expect(container.querySelector("[role=progressbar]")).toBeNull();
    }
  });
  it("uses the host operation in preference to an older local cancellation ID", async () => {
    await render();
    await selectPeer("Server");
    await click("更新此设备");
    await close("开始更新 (1)");
    await act(async () =>
      emit(setDevice("Server", { update_operation_id: "fresh-operation" })),
    );
    await click("取消更新");
    expect(api.cancelConnectRemoteUpdate).toHaveBeenCalledWith(
      "Server",
      "fresh-operation",
    );
  });
  it("limits a single update to the selected peer even when a stale plan returns", async () => {
    let finish!: (result: Awaited<ReturnType<typeof plan>>) => void;
    api.planConnectBatchUpdate.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    await render();
    await selectPeer("Server");
    await click("更新此设备");
    await click("最新稳定版");
    await act(async () => finish({ strategy: "per_device", devices: [] }));
    expect(api.planConnectBatchUpdate).toHaveBeenLastCalledWith("stable", [
      "Server",
    ]);
    await close("开始更新 (1)");
    expect(api.startConnectBatchUpdate).toHaveBeenCalledWith(
      "stable",
      ["Server"],
      false,
    );
  });
  it.each([
    ["批准写入", true],
    ["拒绝", false],
  ] as const)(
    "reviews redacted changes locally with %s",
    async (label, approve) => {
      patch({
        local_role: "restricted",
        pending_sync_proposals: [
          {
            proposal_id: "p1",
            revision: 7,
            preview: {
              services: 1,
              policies: 2,
              credentials: 0,
              pricing: 3,
              tokens: 0,
              deletions: 1,
              conflicts: 2,
            },
          },
        ],
      });
      await render();
      expect(findButton("添加设备").disabled).toBe(true);
      expect(
        container.querySelector("[data-slot=page-header]")?.textContent,
      ).toContain("1 项待审核");
      expect(
        container.querySelector("[data-slot=panel-body] button")?.textContent,
      ).toContain("1 项待审核");
      await click(toggle("写入前在本机确认"));
      expect(api.updateConnectSettings).toHaveBeenCalledWith({
        local_confirm_before_sync: true,
      });
      await click("审核配置变更");
      expect(dialog().textContent).toContain("提供商 1");
      expect(dialog().textContent).toContain("隐私策略 2");
      expect(dialog().textContent).toContain("其中删除 1 项 · 冲突 2 项");
      expect(dialog().textContent).not.toContain("新增");
      await close("取消");
      expect(api.resolveConnectSyncProposal).not.toHaveBeenCalled();
      await click("审核配置变更");
      await close(label);
      expect(api.resolveConnectSyncProposal).toHaveBeenCalledWith(
        "p1",
        approve,
      );
    },
  );
  it("confirms removal with rekey and upstream rotation warnings", async () => {
    await render();
    await selectPeer("Server");
    await click("移除设备");
    expect(dialog().textContent).toContain("自动更换设备组密钥");
    expect(dialog().textContent).toContain("API Key");
    await close("取消");
    expect(api.removeConnectDevice).not.toHaveBeenCalled();
    await click("移除设备");
    await close("移除设备");
    expect(api.removeConnectDevice).toHaveBeenCalledWith("Server");
  });
  it("warns only about relay-only devices and gates relay, rekey and clear-pairing actions", async () => {
    await render();
    await tab("同步与网络");
    await click(toggle("加密中继"));
    expect(dialog().textContent).toContain("Server");
    expect(dialog().textContent).not.toContain("Debian");
    expect(api.updateConnectSettings).not.toHaveBeenCalled();
    await close("关闭中继");
    expect(api.updateConnectSettings).toHaveBeenCalledWith({
      relay: false,
    });
    expect(toggle("离线自动同步").disabled).toBe(true);
    await click(toggle("加密中继"));
    expect(toggle("离线自动同步").getAttribute("aria-checked")).toBe("true");
    await click("更换组密钥");
    expect(api.manualConnectRekey).not.toHaveBeenCalled();
    await close("更换组密钥");
    expect(container.textContent).toContain("密钥版本 #3");
    await click("清除本机配对");
    expect(api.disableConnect).not.toHaveBeenCalled();
    await close("清除本机配对");
    expect(api.disableConnect).toHaveBeenCalledWith(true);
    expect(container.textContent).toContain("仅直连模式");
  });
  it.each([
    { enabled: false, paused: true, review_required: false },
    { enabled: true, paused: true, review_required: true },
    { enabled: false, group_id: "", paused: true, review_required: true },
    { enabled: false, group_id: "", paused: true, forget_pending: true },
    { enabled: false, paused: true, forget_pending: true },
  ])(
    "allows confirmed cleanup of paused or revoked devices, %o",
    async (flags) => {
      patch(flags);
      await render();
      await tab("同步与网络");
      if ("forget_pending" in flags) {
        expect(container.textContent).toContain("清除配对尚未完成");
        expect(container.textContent).not.toContain("数据库可能已回滚");
      }
      expect(findButton("更换组密钥").disabled).toBe(true);
      await click("清除本机配对");
      expect(api.disableConnect).not.toHaveBeenCalled();
      await close("清除本机配对");
      expect(api.disableConnect).toHaveBeenCalledWith(true);
    },
  );
  it.each(["direct_only", "custom"])(
    "recovers a paired installation after an invalid official relay via %s",
    async (mode) => {
      patch({ enabled: false, paused: true });
      await render();
      await tab("同步与网络");
      expect(findButton("更换组密钥").disabled).toBe(true);
      if (mode === "direct_only") {
        await click(toggle("加密中继"));
        await close("关闭中继");
        expect(api.updateConnectSettings).toHaveBeenCalledWith({
          relay: false,
        });
      } else {
        await click("自建中继");
        await input("input[type=url]", "wss://relay.example.org");
        await close("保存");
        expect(api.updateConnectSettings).toHaveBeenCalledWith({
          relay_mode: "custom",
          custom_relay_url: "wss://relay.example.org",
        });
      }
      expect(api.enableConnect).not.toHaveBeenCalled();
      await click("恢复");
      expect(api.enableConnect).toHaveBeenCalledWith(
        mode === "custom" ? "relay" : "direct_only",
      );
      expect(toggle("暂停本机").getAttribute("aria-checked")).toBe("false");
      await publish({ paused: true, review_required: true });
      expect(toggle("加密中继").disabled).toBe(true);
      expect(findButton("自建中继").disabled).toBe(true);
    },
  );
  it("validates custom relays, pauses without forgetting and resumes the same mode", async () => {
    await render();
    await tab("同步与网络");
    await click("自建中继");
    expect(
      dialog().querySelector(`a[href="${chineseGuide}"]`)?.textContent,
    ).toBe("如何部署自建中继");
    await input("input[type=url]", "ws://example.org");
    expect(findButton("保存", dialog()).disabled).toBe(true);
    await input("input[type=url]", "wss://example.org");
    await close("保存");
    expect(api.updateConnectSettings).toHaveBeenCalledWith({
      relay_mode: "custom",
      custom_relay_url: "wss://example.org",
    });
    expect(
      container.querySelector(`a[href="${chineseGuide}"]`)?.textContent,
    ).toBe("如何部署自建中继");
    await click(toggle("暂停本机"));
    expect(api.disableConnect).toHaveBeenCalledWith(false);
    expect(toggle("暂停本机").disabled).toBe(false);
    await click(toggle("暂停本机"));
    expect(api.enableConnect).toHaveBeenCalledWith("relay");
    await publish({ group_id: "" });
    expect(toggle("暂停本机").disabled).toBe(true);
  });
});
