// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  applyClientConfigs: vi.fn(),
  checkClientProxy: vi.fn(),
  copyAccessToken: vi.fn(),
  getClientCatalog: vi.fn(),
  getCodexModelReasoning: vi.fn(),
  getClientConfigStatus: vi.fn(),
  getRoutingSettings: vi.fn(),
  getService: vi.fn(),
  isCCSwitchInstalled: vi.fn(),
  listRequestRecords: vi.fn(),
  listServices: vi.fn(),
  openClientImportLink: vi.fn(),
  previewClientConfigChanges: vi.fn(),
  removeClientConfig: vi.fn(),
  updateService: vi.fn(),
}));

vi.mock("./bridge", () => bridgeMocks);

const pricingMocks = vi.hoisted(() => ({
  getOfficialModelLimits: vi.fn(),
}));

vi.mock("./pricing-bridge", () => pricingMocks);

import type { AccessTokenSummary } from "./access-token-model";
import {
  clientConfigClients,
  type ClientCatalog,
  type ClientCatalogEntry,
  type ClientConfigClient,
  type ClientConfigItem,
  type ClientConfigOverview,
  type ClientConfigStatus,
} from "./client-config-model";
import { ClientSetupDialog } from "./ClientSetupDialog";
import type { ConversionEngineCapability } from "./core-model";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { onClientConfigsChanged } from "./use-client-configs";
import type { Service } from "./service-model";

const token: AccessTokenSummary = {
  id: "token_01",
  name: "工作机",
  hint: "astr_…K8Q2",
  source: "user",
  created_at: "2026-07-24T10:30:00Z",
  service_scope: "all",
  service_ids: [],
};

const otherToken: AccessTokenSummary = {
  id: "token_02",
  name: "家里",
  hint: "astr_…7HT4",
  source: "user",
  created_at: "2026-07-24T10:31:00Z",
  service_scope: "all",
  service_ids: [],
};

/** The six clients as the host lists them, in rail order. */
const builtinEntries: ClientCatalogEntry[] = [
  ["claude", "Claude Code", "anthropic.messages", false],
  ["codex", "Codex", "openai.responses", true],
  ["gemini", "Gemini CLI", "google.generate_content", false],
  ["opencode", "OpenCode", "openai.chat", true],
  ["openclaw", "OpenClaw", "openai.chat", true],
  ["pi", "Pi", "openai.responses", true],
].map(([id, name, protocol, list]) => ({
  id: id as string,
  name: name as string,
  kind: "file" as const,
  targets: [],
  protocols:
    id === "pi"
      ? [
          "openai.responses",
          "openai.chat",
          "anthropic.messages",
          "google.generate_content",
        ]
      : [protocol as string],
  list: list as boolean,
}));

/** The clients AstrLink only lists: one to fill in, one it cannot reach. */
const listedEntries: ClientCatalogEntry[] = [
  {
    id: "trae",
    name: "TRAE",
    kind: "guide",
    targets: [],
    protocols: ["anthropic.messages", "openai.responses", "openai.chat"],
    list: false,
  },
  {
    id: "cherry_studio",
    name: "Cherry Studio",
    kind: "link",
    targets: [],
    protocols: [
      "openai.chat",
      "openai.responses",
      "anthropic.messages",
      "google.generate_content",
    ],
    list: false,
  },
  {
    id: "cursor",
    name: "Cursor",
    kind: "unsupported",
    targets: [],
    protocols: [],
    list: false,
  },
];

const catalog: ClientCatalog = { clients: builtinEntries };

const dirs: Record<ClientConfigClient, string> = {
  claude: ".claude",
  codex: ".codex",
  gemini: ".gemini",
  opencode: ".config/opencode",
  openclaw: ".openclaw",
  pi: ".pi/agent",
};
const files: Record<ClientConfigClient, string[]> = {
  claude: ["settings.json"],
  codex: ["config.toml", "astrlink-model-catalog.json"],
  gemini: [".env", "settings.json"],
  opencode: ["opencode.jsonc"],
  openclaw: ["openclaw.json"],
  pi: ["models.json", "settings.json"],
};

function place(
  client: ClientConfigClient,
  overrides: Partial<ClientConfigStatus> = {},
  wsl: string | null = null,
): ClientConfigStatus {
  const home = wsl === null ? "/Users/me" : `\\\\wsl$\\${wsl}\\home\\me`;
  const dir = `${home}/${dirs[client]}`;
  return {
    client,
    wsl,
    target: null,
    detected: true,
    home,
    dir,
    paths: files[client].map((file) => `${dir}/${file}`),
    exists: files[client].map(() => false),
    state: "not_configured",
    token_id: null,
    models: {},
    notes: [],
    paste_since_unix: null,
    paste_into: [],
    ...overrides,
  };
}

/** This computer's six clients, with overrides by client. */
function overview(
  overrides: Partial<
    Record<ClientConfigClient, Partial<ClientConfigStatus>>
  > = {},
  extra: Partial<ClientConfigOverview> = {},
): ClientConfigOverview {
  return {
    clients: clientConfigClients.map((client) =>
      place(client, overrides[client]),
    ),
    wsl_unchecked: [],
    wsl_localhost: false,
    installed: [],
    ...extra,
  };
}

const ours = (
  state: ClientConfigStatus["state"],
  models: ClientConfigStatus["models"] = {},
): Partial<ClientConfigStatus> => ({ state, token_id: token.id, models });

/** One provider that takes every client's entry natively. */
const gateway: Service = {
  id: "service_all",
  name: "API 提供商",
  kind: "openai_compatible",
  enabled: true,
  models: ["claude-sonnet-5", "claude-opus-5-5", "gpt-5.6", "vendor/glm-5"],
  capabilities: [
    { protocol: "anthropic.messages", mode: "native", streaming: true },
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
    { protocol: "google.generate_content", mode: "native", streaming: true },
  ],
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const chatOnly: Service = {
  id: "service_chat",
  name: "Chat provider",
  kind: "openai_compatible",
  enabled: true,
  models: ["chat-model", "claude-sonnet-5"],
  capabilities: [{ protocol: "openai.chat", mode: "native", streaming: true }],
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const engine: ConversionEngineCapability = {
  name: "relaykit",
  version: null,
  available: true,
  edges: [
    "openai.responses",
    "anthropic.messages",
    "google.generate_content",
  ].map((from) => ({
    from,
    to: "openai.chat",
    quality: "good" as const,
    streaming: true,
  })),
};

function done(
  items: ClientConfigItem[],
  failed: Partial<Record<string, string>> = {},
) {
  return {
    status: "done" as const,
    results: items.map((item) => {
      const message = failed[item.client];
      return {
        client: item.client,
        wsl: item.wsl,
        target: item.target,
        action: item.action,
        ok: !message,
        error: message
          ? {
              message,
              path: `/Users/me/${dirs[item.client]}/settings.json`,
              line: 12,
            }
          : null,
      };
    }),
  };
}

function dialog(): HTMLElement {
  const match = document.querySelector<HTMLElement>('[role="dialog"]');
  if (!match) throw new Error("Missing dialog");
  return match;
}

/**
 * A confirmed place's settings, one [name, now, after the write] row each;
 * a file heading shows as [file].
 */
function keyRows(place: Element): string[][] {
  const files = place.querySelectorAll(
    '[data-slot="client-confirmation-file"]',
  );
  return [...files].flatMap((group) =>
    [...group.children].flatMap((child) =>
      child.tagName === "DL"
        ? [...child.children].map((row) =>
            [...row.children].map((cell) => cell.textContent ?? ""),
          )
        : [[child.textContent ?? ""]],
    ),
  );
}

function confirmation(): HTMLElement | null {
  return document.querySelector<HTMLElement>('[role="alertdialog"]');
}

function button(label: string, root: ParentNode = dialog()): HTMLButtonElement {
  const match = [...root.querySelectorAll("button")].find(
    (candidate) => candidate.textContent?.trim() === label,
  );
  if (!(match instanceof HTMLButtonElement)) {
    throw new Error(`Missing button: ${label}`);
  }
  return match;
}

function row(client: ClientConfigClient): HTMLElement {
  const match = dialog().querySelector<HTMLElement>(
    `[data-client="${client}"]`,
  );
  if (!match) throw new Error(`Missing row: ${client}`);
  return match;
}

function box(label: string): HTMLButtonElement {
  const match = dialog().querySelector<HTMLButtonElement>(
    `[role="checkbox"][aria-label="写入 ${label} 的配置"]`,
  );
  if (!match) throw new Error(`Missing checkbox: ${label}`);
  return match;
}

/** A rail group's fold button, by its title. */
function groupHeader(title: string): HTMLButtonElement {
  const match = [
    ...dialog().querySelectorAll<HTMLButtonElement>(
      "[data-group] button[aria-expanded]",
    ),
  ].find((candidate) => candidate.textContent?.startsWith(title));
  if (!match) throw new Error(`Missing group: ${title}`);
  return match;
}

const checked = (label: string) => box(label).getAttribute("aria-checked");

function pane(): HTMLElement {
  const match = dialog().querySelector<HTMLElement>(
    '[data-testid="client-setup-pane"]',
  );
  if (!match) throw new Error("Missing pane");
  return match;
}

/** Lets the bridge calls a step started settle before checking the result. */
async function settle(): Promise<void> {
  await act(async () => {
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  });
}

async function click(target: HTMLElement): Promise<void> {
  await act(async () => {
    target.click();
    await Promise.resolve();
  });
  await settle();
}

async function open(client: ClientConfigClient): Promise<void> {
  const target = row(client).querySelector<HTMLButtonElement>(
    'button:not([role="checkbox"])',
  );
  if (!target) throw new Error(`Missing row button: ${client}`);
  await click(target);
}

async function setInput(selector: string, value: string): Promise<void> {
  const input = document.querySelector<HTMLInputElement>(selector);
  if (!input) throw new Error(`Missing input: ${selector}`);
  const valueSetter = Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    "value",
  )?.set;
  await act(async () => {
    valueSetter?.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await settle();
}

async function chooseOption(trigger: HTMLElement, option: string) {
  await act(async () => {
    trigger.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        button: 0,
        pointerType: "mouse",
      }),
    );
    await Promise.resolve();
  });
  const item = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((candidate) => candidate.textContent?.trim().startsWith(option));
  if (!item) throw new Error(`Missing option: ${option}`);
  await act(async () => {
    item.click();
    await Promise.resolve();
  });
  await settleClosedLayer();
  await settle();
}

async function choosePiOverride(model: string, label: string) {
  const control = document.querySelector<HTMLElement>(
    `[aria-label="${model} 的入口协议"]`,
  )!;
  await act(async () =>
    control.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        button: 0,
        pointerType: "mouse",
      }),
    ),
  );
  const option = [
    ...document.querySelectorAll<HTMLElement>('[role="menuitemradio"]'),
  ].find((el) => el.textContent?.trim().startsWith(label))!;
  await click(option);
  await settleClosedLayer();
}

function lastItems(): ClientConfigItem[] {
  const call = bridgeMocks.applyClientConfigs.mock.lastCall;
  if (!call) throw new Error("applyClientConfigs was not called");
  return call[0].items;
}

describe("ClientSetupDialog", () => {
  let container: HTMLDivElement;
  let reactRoot: Root;
  const onClose = vi.fn();
  // Every list of configured clients reads again on this signal.
  const onChanged = vi.fn();
  let stopListening = () => {};

  beforeEach(() => {
    (
      globalThis as typeof globalThis & {
        IS_REACT_ACT_ENVIRONMENT?: boolean;
      }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    bridgeMocks.getClientCatalog.mockResolvedValue(catalog);
    bridgeMocks.getCodexModelReasoning.mockResolvedValue({});
    bridgeMocks.getClientConfigStatus.mockResolvedValue(overview());
    bridgeMocks.copyAccessToken.mockResolvedValue(true);
    bridgeMocks.isCCSwitchInstalled.mockResolvedValue(false);
    bridgeMocks.listRequestRecords.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.listServices.mockResolvedValue({ items: [gateway] });
    bridgeMocks.getRoutingSettings.mockResolvedValue({ model_redirects: [] });
    bridgeMocks.applyClientConfigs.mockImplementation(async ({ items }) =>
      done(items),
    );
    bridgeMocks.previewClientConfigChanges.mockResolvedValue({
      files: [],
      replaced: 0,
      restored: 0,
    });
    bridgeMocks.checkClientProxy.mockResolvedValue({
      client: { route: "direct" },
      numeric: null,
    });
    pricingMocks.getOfficialModelLimits.mockResolvedValue(null);
    stopListening = onClientConfigsChanged(onChanged);
    container = document.createElement("div");
    document.body.append(container);
    reactRoot = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => reactRoot.unmount());
    stopListening();
    vi.restoreAllMocks();
    container.remove();
  });

  const renderDialog = async ({
    inferenceURL = "http://127.0.0.1:8317",
    conversionEngine,
    attentionFirst = false,
  }: {
    inferenceURL?: string;
    conversionEngine?: ConversionEngineCapability | null;
    attentionFirst?: boolean;
  } = {}) => {
    await act(async () => {
      reactRoot.render(
        <ClientSetupDialog
          attentionFirst={attentionFirst}
          conversionEngine={conversionEngine}
          inferenceURL={inferenceURL}
          onClose={onClose}
          token={token}
          tokens={[token, otherToken]}
        />,
      );
      await Promise.resolve();
    });
    await settle();
  };

  it("keeps Claude Code's 1M switch through autofill, preview and writing", async () => {
    bridgeMocks.listServices.mockResolvedValue({
      items: [
        {
          ...gateway,
          models: [
            "claude-sonnet-4-6",
            "claude-sonnet-5[1M]",
            "claude-opus-5-5",
            "claude-haiku-4-5",
            "claude-fable-5-2",
          ],
        },
      ],
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: ours("configured", {
          model: "claude-sonnet-4-6[1m]",
          claude1m: true,
          subagentModel: "claude-opus-5-5",
        }),
      }),
    );
    await renderDialog();
    await open("claude");
    expect(row("claude").textContent).not.toContain("已停用");
    const toggle = () =>
      pane().querySelector<HTMLButtonElement>("#client-setup-claude-1m")!;
    const model = () =>
      pane().querySelector<HTMLInputElement>("#client-setup-model")!.value;
    expect(toggle().getAttribute("aria-checked")).toBe("true");
    expect(model()).toBe("claude-sonnet-4-6[1m]");
    await click(toggle());
    expect(model()).toBe("claude-sonnet-4-6");
    await click(button("改动"));
    expect(
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models,
    ).not.toHaveProperty("claude1m");
    await click(button("设置"));
    await click(toggle());
    await click(button("按名称自动填写"));
    await open("codex");
    expect(pane().querySelector("#client-setup-claude-1m")).toBeNull();
    await open("claude");
    expect(toggle().getAttribute("aria-checked")).toBe("true");
    const expected = {
      claude1m: true,
      model: "claude-sonnet-4-6",
      sonnetModel: "claude-sonnet-4-6",
      opusModel: "claude-opus-5-5",
      haikuModel: "claude-haiku-4-5",
      fableModel: "claude-fable-5-2",
      subagentModel: "claude-opus-5-5",
    };
    await click(button("改动"));
    expect(
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models,
    ).toEqual(expected);
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toEqual(expected);
  });

  it("sets up Claude Desktop separately with Claude models, a local URL and no CLI options", async () => {
    const entry: ClientCatalogEntry = {
      id: "claude_desktop",
      name: "Claude Desktop",
      kind: "file",
      targets: [],
      protocols: ["anthropic.messages"],
      list: true,
    };
    bridgeMocks.getClientCatalog.mockResolvedValue({
      clients: [...builtinEntries, entry],
    });
    const state = overview();
    const dir = "/Users/me/.config/Claude-3p";
    state.clients.push({
      ...place("claude"),
      client: entry.id,
      dir,
      paths: [
        `${dir}/configLibrary/profile.json`,
        `${dir}/configLibrary/_meta.json`,
        `${dir}/claude_desktop_config.json`,
        "/Users/me/.config/Claude/claude_desktop_config.json",
      ],
      exists: [false, false, false, true],
    });
    state.network_addresses = [{ interface: "en0", ip: "192.168.0.1" }];
    bridgeMocks.getClientConfigStatus.mockResolvedValue(state);
    await renderDialog();
    await open(entry.id);
    await click(box("Claude Desktop"));
    expect(checked("Claude Code")).toBe("false");
    expect(pane().textContent).toContain("独立的会话列表");
    expect(pane().querySelector("#client-setup-claude-1m")).toBeNull();
    expect(pane().querySelector("#client-setup-address")).toBeNull();
    expect(pane().textContent).not.toContain("gpt-5.6");
    const paths = button("4 个配置文件");
    expect(pane().textContent).not.toContain("_meta.json");
    await click(paths);
    expect(document.body.textContent).toContain("configLibrary/_meta.json");
    await click(paths);
    await settleClosedLayer();
    const expected = {
      model: "claude-sonnet-5",
      models: ["claude-sonnet-5", "claude-opus-5-5"],
    };
    await click(button("改动"));
    expect(
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models,
    ).toEqual(expected);
    await click(button("写入 1 个客户端"));
    expect(lastItems()).toEqual([
      {
        client: entry.id,
        wsl: null,
        target: null,
        action: "write",
        models: expected,
      },
    ]);
  });

  it("lists every client and checks only what this token configures", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: ours("configured", { model: "claude-sonnet-5" }),
        codex: ours("outdated", { model: "gpt-5.6" }),
        opencode: ours("modified", { model: "gpt-5.6" }),
        openclaw: { detected: false },
        pi: {
          state: "configured",
          token_id: otherToken.id,
          models: { model: "gpt-5.6" },
        },
      }),
    );
    await renderDialog();

    expect(bridgeMocks.getClientConfigStatus).toHaveBeenCalledWith(
      "http://127.0.0.1:8317",
      catalog,
    );
    expect(
      [...dialog().querySelectorAll("[data-client]")].map((item) =>
        item.getAttribute("data-client"),
      ),
    ).toEqual(["claude", "codex", "gemini", "opencode", "pi"]);
    expect(checked("Claude Code")).toBe("true");
    expect(checked("Codex")).toBe("true");
    // A client nobody set up, an edited config and another token keep what
    // they have until the user checks.
    expect(checked("Gemini CLI")).toBe("false");
    expect(checked("OpenCode")).toBe("false");
    expect(checked("Pi")).toBe("false");
    expect(row("pi").textContent).toContain("正在使用「家里」");
    expect(row("pi").textContent).toContain("其他令牌");
    expect(row("codex").textContent).toContain("端口待更新");
    expect(row("gemini").textContent).toContain("未配置");
    expect(row("gemini").textContent).not.toContain("将写入");
    await click(box("Gemini CLI"));
    expect(row("gemini").textContent).toContain(
      "未配置 · 将写入 claude-sonnet-5",
    );
    // A client that is not installed waits in a folded group and names the
    // folder it looked for.
    expect(groupHeader("未安装").getAttribute("aria-expanded")).toBe("false");
    expect(groupHeader("未安装").textContent).toBe("未安装1");
    await click(groupHeader("未安装"));
    expect(box("OpenClaw").disabled).toBe(true);
    expect(row("openclaw").textContent).toContain("本机未找到 ~/.openclaw");
    expect(dialog().textContent).toContain(
      "将写入 Claude Code、Codex、Gemini CLI",
    );
    expect(button("写入 3 个客户端").disabled).toBe(false);
    expect(dialog().textContent).toContain("API 地址 http://127.0.0.1:8317");
  });

  it("writes every checked client at once and shows each result", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: ours("configured", { model: "claude-sonnet-5" }),
        codex: ours("outdated", { model: "gpt-5.6" }),
        opencode: { detected: false },
        openclaw: { detected: false },
      }),
    );
    bridgeMocks.applyClientConfigs.mockImplementation(async ({ items }) =>
      done(items, { pi: "invalid JSON" }),
    );
    await renderDialog();

    await click(button("全选"));
    await click(button("写入 4 个客户端"));
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledOnce();
    const call = bridgeMocks.applyClientConfigs.mock.calls[0][0];
    expect(call).toMatchObject({
      tokenId: token.id,
      inferenceUrl: "http://127.0.0.1:8317",
      confirmed: false,
    });
    expect(call.items).toEqual([
      {
        client: "claude",
        wsl: null,
        target: null,
        action: "write",
        models: { model: "claude-sonnet-5" },
      },
      {
        client: "codex",
        wsl: null,
        target: null,
        action: "write",
        models: {
          model: "gpt-5.6",
          models: [
            "gpt-5.6",
            ...gateway.models.filter((id) => id !== "gpt-5.6"),
          ],
        },
      },
      {
        client: "gemini",
        wsl: null,
        target: null,
        action: "write",
        models: { model: "claude-sonnet-5" },
      },
      {
        client: "pi",
        wsl: null,
        target: null,
        action: "write",
        models: {
          defaultProtocol: "anthropic.messages",
          model: "claude-sonnet-5",
          models: [
            "claude-sonnet-5",
            "claude-opus-5-5",
            "gpt-5.6",
            "vendor/glm-5",
          ],
        },
      },
    ]);
    expect(onChanged).toHaveBeenCalledOnce();
    expect(row("claude").textContent).toContain("已更新");
    expect(row("codex").textContent).toContain("已更新端口");
    expect(row("gemini").textContent).toContain("已写入 · claude-sonnet-5");
    expect(row("pi").textContent).toContain("settings.json 格式有误");
    expect(row("pi").querySelector('[aria-label="失败"]')).not.toBeNull();
    expect(dialog().textContent).toContain(
      "已写入 3 个客户端，重新打开后生效。Pi 未写入。",
    );

    // The failed client opens with what went wrong; only it is written again.
    await open("pi");
    expect(pane().textContent).toContain(
      "~/.pi/agent/settings.json 第 12 行格式有误，两份文件都没有改动。修正后点「重新写入 Pi」。",
    );
    bridgeMocks.applyClientConfigs.mockImplementation(async ({ items }) =>
      done(items),
    );
    await click(button("重新写入 Pi"));
    expect(lastItems()).toEqual([
      expect.objectContaining({ client: "pi", action: "write" }),
    ]);
    expect(dialog().textContent).toContain(
      "已写入 4 个客户端，重新打开后生效。",
    );
    await click(button("完成"));
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("keeps each address through preview, confirmation and a failed-item retry", async () => {
    const local = "http://localhost:18317";
    const ip = "fd00::12";
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview(
        {
          claude: { state: "configured", token_id: otherToken.id },
          codex: ours("configured", { model: "gpt-5.6" }),
          gemini: {
            ...ours("configured", { model: "claude-sonnet-5" }),
            network_ip: "10.1.2.3",
          },
        },
        {
          network_addresses: [
            { interface: "en0", ip: "10.1.2.3" },
            { interface: "utun3", ip },
          ],
        },
      ),
    );
    bridgeMocks.applyClientConfigs
      .mockResolvedValueOnce({
        status: "needs_confirmation",
        items: [
          {
            client: "claude",
            wsl: null,
            target: null,
            dir: "/Users/me/.claude",
            remove: false,
            keys: [],
            gateway: null,
            token_id: otherToken.id,
          },
        ],
      })
      .mockImplementationOnce(async ({ items }) =>
        done(items, { claude: "write failed" }),
      );
    await renderDialog({ inferenceURL: local });
    await open("gemini");
    expect(
      pane().querySelector("#client-setup-address")?.textContent,
    ).toContain("http://10.1.2.3:18317");
    await open("claude");
    const trigger = pane().querySelector<HTMLElement>("#client-setup-address")!;
    expect(trigger.textContent).toContain(local);
    await chooseOption(trigger, "http://[fd00::12]:18317");
    expect(trigger.textContent).toContain("utun3");
    expect(pane().textContent).toContain("仅同步到可信设备");
    await click(button("改动"));
    expect(bridgeMocks.previewClientConfigChanges).toHaveBeenLastCalledWith(
      expect.objectContaining({
        client: "claude",
        inferenceUrl: local,
        network_ip: ip,
      }),
    );
    await click(button("写入 3 个客户端"));
    const items = lastItems();
    expect(items.map(({ client, network_ip }) => [client, network_ip])).toEqual(
      [
        ["claude", ip],
        ["codex", undefined],
        ["gemini", "10.1.2.3"],
      ],
    );
    await click(button("改用并写入", confirmation()!));
    await settleClosedLayer();
    expect(bridgeMocks.applyClientConfigs).toHaveBeenLastCalledWith({
      tokenId: token.id,
      inferenceUrl: local,
      items,
      confirmed: true,
    });
    await click(button("重新写入 Claude Code"));
    expect(lastItems()).toEqual([items[0]]);
  });

  it("leaves an unavailable address untouched until explicitly replaced", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: {
          ...ours("outdated"),
          network_ip: "10.1.2.3",
          notes: ["network_unavailable"],
        },
        codex: ours("configured", { model: "gpt-5.6" }),
      }),
    );
    await renderDialog();
    await open("codex");
    expect(pane().querySelector("#client-setup-address")).toBeNull();
    await open("claude");
    expect(checked("Claude Code")).toBe("false");
    expect(row("claude").textContent).toContain("地址不可用");
    const trigger = pane().querySelector<HTMLElement>("#client-setup-address")!;
    expect(trigger.textContent).toContain("10.1.2.3");
    expect(pane().textContent).toContain("原配置会保留");
    await click(box("Claude Code"));
    expect(button("写入 2 个客户端").disabled).toBe(true);
    await click(box("Claude Code"));
    expect(button("写入 1 个客户端").disabled).toBe(false);
    expect(dialog().textContent).not.toContain("将移除");
    await chooseOption(trigger, "http://127.0.0.1:8317");
    expect(button("写入 2 个客户端").disabled).toBe(false);
    await click(button("写入 2 个客户端"));
    expect(lastItems()[0]).toMatchObject({ client: "claude", action: "write" });
    expect(lastItems()[0]).not.toHaveProperty("network_ip");
  });

  it("confirms every replaced setting in one dialog before writing", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: { detected: false },
        codex: { detected: false },
        openclaw: { detected: false },
        pi: { state: "configured", token_id: otherToken.id },
      }),
    );
    bridgeMocks.applyClientConfigs.mockResolvedValueOnce({
      status: "needs_confirmation",
      items: [
        {
          client: "gemini",
          wsl: null,
          dir: "/Users/me/.gemini",
          remove: false,
          keys: [
            {
              path: "/Users/me/.gemini/.env",
              key: "GEMINI_API_KEY",
              current: "…12",
              next: null,
              removed: true,
            },
            {
              path: "/Users/me/.gemini/settings.json",
              key: "security.auth.selectedType",
              current: "oauth-personal",
              next: "gemini-api-key",
              removed: false,
            },
          ],
          gateway: null,
          token_id: null,
        },
        {
          client: "pi",
          wsl: null,
          dir: "/Users/me/.pi/agent",
          remove: false,
          keys: [],
          gateway: "http://localhost:18317",
          token_id: otherToken.id,
        },
      ],
    });
    await renderDialog();
    await click(button("全选"));
    await click(button("写入 3 个客户端"));

    // Gemini's keys are someone else's; Pi only moves from another token
    // and gateway, which AstrLink wrote.
    const prompt = confirmation();
    expect(prompt?.textContent).toContain("改用「工作机」并替换现有设置？");
    expect(prompt?.textContent).toContain(
      "写入会替换表中的设置。移除 AstrLink 配置时，会从备份恢复此后未改动的设置。",
    );
    expect(prompt?.textContent).not.toContain("不是 AstrLink 写入的");
    const groups = prompt?.querySelectorAll(
      '[data-slot="client-confirmation"]',
    );
    expect(groups).toHaveLength(2);
    // Gemini's settings sit in two files: each file heads its own rows.
    const gemini = keyRows(groups![0]);
    expect(groups?.[0].querySelector("header")?.textContent).toContain(
      "~/.gemini",
    );
    // What the write sets comes first, then what it takes out.
    expect(gemini).toEqual([
      ["settings.json"],
      ["security.auth.selectedType", "oauth-personal", "gemini-api-key"],
      [".env"],
      ["GEMINI_API_KEY", "…12", "删除"],
    ]);
    expect(groups?.[1].textContent).toContain(
      "改用「工作机」，「家里」不再用于 Pi",
    );
    expect(groups?.[1].textContent).toContain(
      "改连这个 AstrLink，http://localhost:18317 不再收到 Pi 的请求",
    );
    expect(prompt?.textContent).not.toContain("CC Switch");

    await click(button("替换并写入", prompt!));
    await settleClosedLayer();
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledTimes(2);
    expect(bridgeMocks.applyClientConfigs.mock.lastCall?.[0]).toMatchObject({
      confirmed: true,
      items: bridgeMocks.applyClientConfigs.mock.calls[0][0].items,
    });
    expect(dialog().textContent).toContain("已写入 3 个客户端");
  });

  it("explains an equal-size Pi model replacement and lets the user review it without writing", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({ pi: ours("configured", { model: "gpt-5.6" }) }),
    );
    const path = "/Users/me/.pi/agent/models.json";
    bridgeMocks.applyClientConfigs.mockResolvedValueOnce({
      status: "needs_confirmation",
      items: [
        {
          client: "pi",
          wsl: null,
          target: null,
          dir: "/Users/me/.pi/agent",
          remove: false,
          keys: [
            {
              path,
              key: "providers.astrlink.models",
              current: null,
              next: null,
              removed: false,
              models: {
                current: 4,
                next: 4,
                removed: ["old"],
                added: ["vendor/glm-5"],
                updated: ["gpt-5.6"],
              },
            },
          ],
          gateway: null,
          token_id: null,
        },
      ],
    });
    bridgeMocks.previewClientConfigChanges.mockResolvedValueOnce({
      files: [
        {
          path,
          created: false,
          deleted: false,
          changes: 1,
          unit: "key",
          lines: [
            { kind: "remove", text: '"maxTokens": 1024' },
            { kind: "add", text: '"maxTokens": 2048' },
          ],
        },
      ],
      replaced: 1,
      restored: 0,
    });
    await renderDialog();
    await open("claude");
    await click(button("写入 1 个客户端"));
    const prompt = confirmation()!;
    expect(keyRows(prompt)[0].slice(0, 3)).toEqual([
      "providers.astrlink.models",
      "4 个模型",
      "4 个模型",
    ]);
    expect(prompt.textContent).toContain("移除模型 (1)old");
    expect(prompt.textContent).toContain("新增模型 (1)vendor/glm-5");
    expect(prompt.textContent).toContain("更新模型设置 (1)gpt-5.6");
    expect(prompt.textContent).not.toContain("—");
    await click(button("查看改动", prompt));
    await settleClosedLayer();
    expect(confirmation()).toBeNull();
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledTimes(1);
    expect(bridgeMocks.previewClientConfigChanges).toHaveBeenCalledWith(
      expect.objectContaining({
        client: "pi",
        action: "write",
        models: lastItems()[0].models,
      }),
    );
    expect(pane().textContent).toContain('- "maxTokens": 1024');
    expect(pane().textContent).toContain('+ "maxTokens": 2048');
  });

  it("lists many replaced settings one per line under the file, folding the rest", async () => {
    const models = [
      "FABLE_MODEL",
      "FABLE_MODEL_NAME",
      "HAIKU_MODEL",
      "HAIKU_MODEL_NAME",
      "OPUS_MODEL",
      "OPUS_MODEL_NAME",
      "SONNET_MODEL_NAME",
    ].map((name) => ({
      path: "/Users/me/.claude/settings.json",
      key: `env.ANTHROPIC_DEFAULT_${name}`,
      current: "claude-opus-5-5",
      // Tiers left empty in the dialog go; the rest take the new model.
      next: name.endsWith("_NAME") ? null : "claude-sonnet-4-5",
      removed: name.endsWith("_NAME"),
    }));
    bridgeMocks.applyClientConfigs.mockResolvedValueOnce({
      status: "needs_confirmation",
      items: [
        {
          client: "claude",
          wsl: null,
          dir: "/Users/me/.claude",
          remove: false,
          keys: [
            {
              path: "/Users/me/.claude/settings.json",
              key: "env.ANTHROPIC_AUTH_TOKEN",
              current: "sk-o…789",
              next: "astr…AA0",
              removed: false,
            },
            {
              path: "/Users/me/.claude/settings.json",
              key: "env.ANTHROPIC_BASE_URL",
              current: "https://relay.example/v1",
              next: "http://localhost:18317",
              removed: false,
            },
            ...models,
          ],
          gateway: null,
          token_id: null,
        },
      ],
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        codex: { detected: false },
        gemini: { detected: false },
        opencode: { detected: false },
        openclaw: { detected: false },
        pi: { detected: false },
      }),
    );
    await renderDialog();
    await click(box("Claude Code"));
    await click(button("写入 1 个客户端"));

    const prompt = confirmation()!;
    expect(prompt.textContent).toContain("替换现有设置？");
    const [place] = prompt.querySelectorAll(
      '[data-slot="client-confirmation"]',
    );
    // The file is named once, in the place's heading, not on every line.
    expect(place.querySelector("header")?.textContent).toContain(
      "~/.claude/settings.json",
    );
    expect(prompt.textContent).not.toContain("里的");
    // Every row says what the setting holds now and after the write.
    const columns = place.querySelector(
      '[data-slot="client-confirmation-keys"]',
    )?.firstElementChild;
    expect(
      [...(columns?.children ?? [])].map((cell) => cell.textContent),
    ).toEqual(["设置", "现在", "写入后"]);
    expect(keyRows(place)).toEqual([
      ["env.ANTHROPIC_AUTH_TOKEN", "sk-o…789", "astr…AA0"],
      [
        "env.ANTHROPIC_BASE_URL",
        "https://relay.example/v1",
        "http://localhost:18317",
      ],
      [
        "env.ANTHROPIC_DEFAULT_FABLE_MODEL",
        "claude-opus-5-5",
        "claude-sonnet-4-5",
      ],
      [
        "env.ANTHROPIC_DEFAULT_HAIKU_MODEL",
        "claude-opus-5-5",
        "claude-sonnet-4-5",
      ],
    ]);
    await click(button("再显示 5 项", prompt));
    expect(keyRows(place)).toHaveLength(9);
    expect(keyRows(place)[8]).toEqual([
      "env.ANTHROPIC_DEFAULT_SONNET_MODEL_NAME",
      "claude-opus-5-5",
      "删除",
    ]);
    expect(() => button("再显示 5 项", prompt)).toThrow("Missing button");
  });

  it("names a move to this token without calling AstrLink's settings someone else's", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        codex: { detected: false },
        gemini: { detected: false },
        opencode: { detected: false },
        openclaw: { detected: false },
        pi: { detected: false },
        claude: { state: "configured", token_id: otherToken.id },
      }),
    );
    bridgeMocks.applyClientConfigs.mockResolvedValueOnce({
      status: "needs_confirmation",
      items: [
        {
          client: "claude",
          wsl: null,
          dir: "/Users/me/.claude",
          remove: false,
          keys: [],
          gateway: null,
          token_id: otherToken.id,
        },
      ],
    });
    await renderDialog();
    await click(box("Claude Code"));
    await click(button("写入 1 个客户端"));

    const prompt = confirmation();
    expect(prompt?.textContent).toContain("改用「工作机」？");
    expect(prompt?.textContent).toContain(
      "改用「工作机」，「家里」不再用于 Claude Code",
    );
    expect(prompt?.textContent).not.toContain("不是 AstrLink 写入的");
    expect(prompt?.textContent).not.toContain("替换现有设置");
    await click(button("改用并写入", prompt!));
    await settleClosedLayer();
    expect(bridgeMocks.applyClientConfigs.mock.lastCall?.[0]).toMatchObject({
      confirmed: true,
    });
  });

  it("writes nothing when the confirmation is cancelled", async () => {
    bridgeMocks.applyClientConfigs.mockResolvedValue({
      status: "needs_confirmation",
      items: [
        {
          client: "claude",
          wsl: null,
          dir: "/Users/me/.claude",
          remove: false,
          keys: [
            {
              path: "/Users/me/.claude/settings.json",
              key: "env.ANTHROPIC_AUTH_TOKEN",
              current: "astr…123",
              next: "astr…123",
              removed: false,
            },
            {
              path: "/Users/me/.claude/settings.json",
              key: "env.ANTHROPIC_API_KEY",
              current: "…12",
              next: null,
              removed: true,
            },
          ],
          gateway: null,
          token_id: null,
        },
      ],
    });
    await renderDialog();
    await click(button("全选"));
    await click(button("写入 6 个客户端"));
    expect(confirmation()?.textContent).toContain("新旧值不同，无法在此对比");
    await click(button("取消", confirmation()!));
    await settleClosedLayer();
    expect(confirmation()).toBeNull();
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledOnce();
    expect(onChanged).not.toHaveBeenCalled();
  });

  it("removes a config this token wrote when the user unchecks it", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: ours("configured", { model: "claude-sonnet-5" }),
        codex: { detected: false },
        gemini: { detected: false },
        opencode: { detected: false },
        openclaw: { detected: false },
        pi: { detected: false },
      }),
    );
    bridgeMocks.applyClientConfigs.mockImplementationOnce(
      async ({ items }) => ({
        status: "needs_confirmation",
        items: items.map((item: ClientConfigItem) => ({
          client: item.client,
          wsl: item.wsl,
          dir: "/Users/me/.claude",
          remove: true,
          keys: [],
          gateway: null,
          token_id: null,
        })),
      }),
    );
    await renderDialog();
    await click(box("Claude Code"));
    expect(row("claude").textContent).toContain("将移除配置");
    expect(dialog().textContent).toContain("将移除 Claude Code 的配置");

    await click(button("移除 1 个客户端的配置"));
    expect(lastItems()).toEqual([
      { client: "claude", wsl: null, target: null, action: "remove" },
    ]);
    const prompt = confirmation();
    expect(prompt?.textContent).toContain("移除 1 个客户端的配置？");
    expect(prompt?.textContent).toContain("写入时替换掉的设置会恢复成原来的值");
    expect(prompt?.textContent).toContain("移除 AstrLink 写入的配置");
    await click(button("移除", prompt!));
    await settleClosedLayer();
    expect(bridgeMocks.applyClientConfigs.mock.lastCall?.[0]).toMatchObject({
      confirmed: true,
      items: [{ client: "claude", wsl: null, target: null, action: "remove" }],
    });
    expect(row("claude").textContent).toContain("已移除");
  });

  it("re-reads every client when the user picks another token", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: {
          state: "configured",
          token_id: otherToken.id,
          models: { model: "gpt-5.6" },
        },
      }),
    );
    await renderDialog();
    expect(checked("Pi")).toBe("false");
    expect(bridgeMocks.getClientConfigStatus).toHaveBeenCalledOnce();

    await chooseOption(
      document.querySelector<HTMLElement>("#client-setup-token")!,
      "家里",
    );
    expect(bridgeMocks.getClientConfigStatus).toHaveBeenCalledTimes(2);
    // Pi already uses the picked token, so it is checked and kept.
    expect(checked("Pi")).toBe("true");
    expect(row("pi").textContent).toContain("已配置");
    await click(button("写入 1 个客户端"));
    expect(bridgeMocks.applyClientConfigs.mock.lastCall?.[0].tokenId).toBe(
      otherToken.id,
    );
  });

  it("opens on what needs attention, listed first and checked", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: ours("configured", { model: "claude-sonnet-5" }),
        opencode: ours("configured", {
          model: "gpt-5.6",
          models: ["gpt-5.6", "retired-model"],
        }),
        openclaw: ours("modified", { model: "gpt-5.6" }),
      }),
    );
    await renderDialog({ attentionFirst: true });

    const order = [...dialog().querySelectorAll("[data-client]")].map((item) =>
      item.getAttribute("data-client"),
    );
    expect(order.slice(0, 2)).toEqual(["opencode", "openclaw"]);
    expect(checked("OpenClaw")).toBe("true");
    expect(row("opencode").textContent).toContain("1 个模型已停用");
    expect(pane().querySelector("h3")?.textContent).toBe("OpenCode");
    expect(pane().textContent).toContain(
      "retired-model 已停用，写入时不再使用。",
    );
  });

  it("enables the Claude Code route using the base ID while keeping the 1M variant in the config", async () => {
    const service = { ...chatOnly, models: ["claude-opus-4-6"] };
    bridgeMocks.listServices.mockResolvedValue({ items: [service] });
    bridgeMocks.getService.mockResolvedValue({ service, etag: '"latest"' });
    bridgeMocks.updateService.mockImplementation(async (_id, _etag, patch) => ({
      service: { ...service, ...patch },
      etag: '"updated"',
    }));
    await renderDialog({ conversionEngine: engine });
    await open("claude");
    await click(box("Claude Code"));
    await setInput("#client-setup-model", "claude-opus-4-6[1m]");
    await setInput("#client-setup-opusModel", "");
    expect(pane().textContent).toContain(
      "Chat provider 尚未开启 Anthropic Messages 入口",
    );
    await click(button("写入 1 个客户端"));
    expect(bridgeMocks.updateService).toHaveBeenCalledOnce();
    expect(lastItems()[0].models).toEqual({
      model: "claude-opus-4-6[1m]",
      claude1m: true,
    });
  });

  it("enables a missing entry once per provider before writing", async () => {
    const fresh = {
      ...chatOnly,
      capabilities: [
        ...chatOnly.capabilities,
        { protocol: "openai.models", mode: "native", streaming: false },
      ],
    } as Service;
    bridgeMocks.listServices.mockResolvedValue({ items: [chatOnly] });
    bridgeMocks.getService.mockResolvedValue({
      service: fresh,
      etag: '"fresh-etag"',
    });
    bridgeMocks.updateService.mockImplementation(async (_id, _etag, patch) => ({
      service: { ...fresh, ...patch },
      etag: '"updated-etag"',
    }));
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        gemini: { detected: false },
        opencode: { detected: false },
        openclaw: { detected: false },
        pi: { detected: false },
      }),
    );
    await renderDialog({ conversionEngine: engine });
    await open("codex");
    expect(pane().textContent).toContain(
      "Chat provider 尚未开启 OpenAI Responses 入口，写入配置时会自动开启（转换为 OpenAI Chat Completions）。",
    );
    expect(bridgeMocks.updateService).not.toHaveBeenCalled();

    await click(button("全选"));
    await click(button("写入 2 个客户端"));
    // One patch adds both clients' entries and keeps the concurrent edit.
    expect(bridgeMocks.updateService).toHaveBeenCalledOnce();
    expect(bridgeMocks.updateService).toHaveBeenCalledWith(
      chatOnly.id,
      '"fresh-etag"',
      {
        capabilities: [
          ...fresh.capabilities,
          {
            protocol: "anthropic.messages",
            mode: "native",
            streaming: true,
            convert_to: "openai.chat",
          },
          {
            protocol: "openai.responses",
            mode: "native",
            streaming: true,
            convert_to: "openai.chat",
          },
        ],
      },
    );
    expect(bridgeMocks.updateService.mock.invocationCallOrder[0]).toBeLessThan(
      bridgeMocks.applyClientConfigs.mock.invocationCallOrder[0],
    );
  });

  it("stops before writing when enabling an entry fails", async () => {
    bridgeMocks.listServices.mockResolvedValue({ items: [chatOnly] });
    bridgeMocks.getService.mockResolvedValue({
      service: chatOnly,
      etag: '"fresh-etag"',
    });
    bridgeMocks.updateService.mockRejectedValue(new Error("ETag conflict"));
    await renderDialog({ conversionEngine: engine });
    await click(button("全选"));
    await click(button("写入 6 个客户端"));
    expect(dialog().textContent).toContain("无法为 Chat provider 开启");
    expect(dialog().textContent).toContain("ETag conflict");
    expect(bridgeMocks.applyClientConfigs).not.toHaveBeenCalled();
  });

  it("enables Responses before writing Codex's provider-local model alias", async () => {
    const service = {
      ...chatOnly,
      model_redirects: [{ from: "alias", to: "chat-model", enabled: true }],
    };
    bridgeMocks.listServices.mockResolvedValue({ items: [service] });
    bridgeMocks.getService.mockResolvedValue({ service, etag: '"fresh"' });
    bridgeMocks.updateService.mockImplementationOnce(
      async (_id, _etag, patch) => ({ service: { ...service, ...patch } }),
    );
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        codex: ours("configured", { model: "alias", models: ["alias"] }),
      }),
    );
    await renderDialog({ conversionEngine: engine });
    await open("codex");
    await click(button("写入 1 个客户端"));
    expect(bridgeMocks.updateService).toHaveBeenCalledWith(
      service.id,
      '"fresh"',
      {
        capabilities: [
          ...service.capabilities,
          {
            protocol: "openai.responses",
            mode: "native",
            streaming: true,
            convert_to: "openai.chat",
          },
        ],
      },
    );
    expect(bridgeMocks.updateService.mock.invocationCallOrder[0]).toBeLessThan(
      bridgeMocks.applyClientConfigs.mock.invocationCallOrder[0],
    );
    expect(lastItems()[0].models).toEqual({
      model: "alias",
      models: ["alias"],
    });
  });

  it("writes the models a list client switches between", async () => {
    await renderDialog({ conversionEngine: engine });
    await click(button("全选"));
    await open("opencode");
    const list = pane().querySelector<HTMLElement>(
      '[data-slot="model-checklist"]',
    );
    expect(list?.getAttribute("aria-label")).toBe("在 OpenCode 里可切换的模型");
    expect(list?.textContent).toContain("已选 4 / 4");
    expect(row("opencode").textContent).toContain("未配置 · 将写入 4 个模型");
    // The default model stays in the list.
    expect(
      list?.querySelector<HTMLButtonElement>('[aria-label="claude-sonnet-5"]')
        ?.disabled,
    ).toBe(true);
    await click(
      list!.querySelector<HTMLElement>('[aria-label="vendor/glm-5"]')!,
    );
    expect(list?.textContent).toContain("已选 3 / 4");
    await click(button("写入 6 个客户端"));
    expect(
      lastItems().find((item) => item.client === "opencode")?.models,
    ).toEqual({
      model: "claude-sonnet-5",
      models: ["claude-sonnet-5", "claude-opus-5-5", "gpt-5.6"],
    });
  });

  it("stops before writing when the fresh provider no longer serves the alias", async () => {
    const before = {
      ...chatOnly,
      model_redirects: [{ from: "alias", to: "chat-model", enabled: true }],
    };
    bridgeMocks.listServices.mockResolvedValue({ items: [before] });
    bridgeMocks.getService.mockResolvedValue({
      service: chatOnly,
      etag: '"new"',
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        codex: ours("configured", { model: "alias", models: ["alias"] }),
      }),
    );
    await renderDialog({ conversionEngine: engine });
    await open("codex");
    await click(button("写入 1 个客户端"));
    expect(dialog().textContent).toContain("无法为 Chat provider 开启");
    expect(bridgeMocks.updateService).not.toHaveBeenCalled();
    expect(bridgeMocks.applyClientConfigs).not.toHaveBeenCalled();
  });

  it("shows how to switch models when adding a model to Pi's list", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: ours("configured", { model: "gpt-5.6", models: ["gpt-5.6"] }),
      }),
    );
    await renderDialog();
    await open("pi");
    const trigger = button("1 个模型", pane());
    const hint = document.getElementById(
      trigger.getAttribute("aria-describedby") ?? "",
    );
    expect(hint?.textContent).toContain("/model");
    expect(hint?.textContent).toContain("在主机设置中刷新 Pi");

    await click(trigger);
    const additionalModel = document.querySelector<HTMLElement>(
      '[data-slot="model-checklist"] [aria-label="vendor/glm-5"]',
    )!;
    await click(additionalModel);
    await click(trigger);
    await settleClosedLayer();
    expect(trigger.textContent).toBe("2 个模型");
    await click(button("写入 1 个客户端"));
    expect(
      lastItems().find((item) => item.client === "pi")?.models,
    ).toMatchObject({
      model: "gpt-5.6",
      models: ["gpt-5.6", "vendor/glm-5"],
    });
  });

  it("previews and writes Pi's default protocol and individual overrides", async () => {
    const models = ["claude-sonnet-5", "gpt-5.6", "vendor/glm-5"];
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: ours("configured", {
          model: models[0],
          models,
          defaultProtocol: "anthropic.messages",
          modelProtocols: { "gpt-5.6": "openai.responses" },
        }),
      }),
    );
    await renderDialog();
    await open("pi");
    const protocol = pane().querySelector<HTMLButtonElement>(
      "#client-setup-pi-protocol",
    )!;
    expect(protocol.textContent).toContain("Anthropic Messages");
    await chooseOption(protocol, "Gemini Generate Content");
    expect(button("写入 1 个客户端").disabled).toBe(true);
    expect(pane().textContent).toContain(
      "vendor/glm-5 无法使用 Gemini Generate Content",
    );
    const trigger = button("3 个模型", pane());
    await click(trigger);
    expect(
      document.querySelector('[aria-label="gpt-5.6 的入口协议"]')?.textContent,
    ).toContain("OpenAI Responses");
    await choosePiOverride("vendor/glm-5", "OpenAI Chat Completions");
    await choosePiOverride("gpt-5.6", "跟随默认入口");
    await click(trigger);
    await settleClosedLayer();
    expect(button("写入 1 个客户端").disabled).toBe(false);
    const expected = {
      model: models[0],
      models,
      defaultProtocol: "google.generate_content",
      modelProtocols: { "vendor/glm-5": "openai.chat" },
    };
    await click(button("改动"));
    expect(
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models,
    ).toEqual(expected);
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toEqual(expected);
  });

  it("retains a pinned Pi model when changing the default on a new config", async () => {
    await renderDialog();
    await open("pi");
    await click(box("Pi"));
    const trigger = button("4 个模型", pane());
    await click(trigger);
    await choosePiOverride("vendor/glm-5", "OpenAI Responses");
    await click(trigger);
    await settleClosedLayer();
    await chooseOption(
      pane().querySelector("#client-setup-pi-protocol")!,
      "Gemini Generate Content",
    );
    await click(button("改动"));
    const preview =
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models;
    expect(preview).toMatchObject({
      defaultProtocol: "google.generate_content",
      modelProtocols: { "vendor/glm-5": "openai.responses" },
    });
    expect(preview.models).toContain("vendor/glm-5");
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toEqual(preview);
  });

  it("enables only the entries used by Pi's selected protocols", async () => {
    bridgeMocks.listServices.mockResolvedValue({ items: [chatOnly] });
    bridgeMocks.getService.mockResolvedValueOnce({
      service: chatOnly,
      etag: '"etag"',
    });
    bridgeMocks.updateService.mockImplementationOnce(
      async (_id, _etag, patch) => ({ service: { ...chatOnly, ...patch } }),
    );
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: ours("configured", {
          model: "claude-sonnet-5",
          models: chatOnly.models,
          defaultProtocol: "anthropic.messages",
          modelProtocols: { "chat-model": "google.generate_content" },
        }),
      }),
    );
    await renderDialog({ conversionEngine: engine });
    await open("pi");
    await click(button("写入 1 个客户端"));
    expect(bridgeMocks.updateService).toHaveBeenCalledOnce();
    const capabilities =
      bridgeMocks.updateService.mock.calls[0][2].capabilities;
    expect(
      capabilities.map((row: { protocol: string }) => row.protocol).sort(),
    ).toEqual(["anthropic.messages", "google.generate_content", "openai.chat"]);
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledOnce();
  });

  it("reselects an automatic Pi default and its limits, and keeps a manual choice", async () => {
    const responses: Service = {
      ...gateway,
      models: ["response-a", "response-b"],
      capabilities: [
        { protocol: "openai.responses", mode: "native", streaming: true },
      ],
    };
    bridgeMocks.listServices.mockResolvedValue({
      items: [responses, { ...chatOnly, models: ["chat-only"] }],
    });
    pricingMocks.getOfficialModelLimits.mockImplementation(async (model) => ({
      contextTokens: model === "chat-only" ? 24000 : 16000,
      outputTokens: 2000,
    }));
    await renderDialog();
    await open("pi");
    await click(box("Pi"));
    const protocol = pane().querySelector<HTMLElement>(
      "#client-setup-pi-protocol",
    )!;
    const input = (field: string) =>
      pane().querySelector<HTMLInputElement>(`#client-setup-${field}`)!.value;
    expect(input("model")).toBe("response-a");
    await chooseOption(protocol, "OpenAI Chat Completions");
    expect(input("model")).toBe("chat-only");
    expect(input("contextWindow")).toBe("24000");
    expect(button("写入 1 个客户端").disabled).toBe(false);
    await chooseOption(protocol, "OpenAI Responses");
    expect(input("contextWindow")).toBe("16000");
    await setInput("#client-setup-model", "response-b");
    await chooseOption(protocol, "OpenAI Chat Completions");
    expect(input("model")).toBe("response-b");
    expect(button("写入 1 个客户端").disabled).toBe(true);
  });

  it.each(["non-streaming", "pinned upstream"] as const)(
    "blocks an unusable Pi Chat entry (%s)",
    async (reason) => {
      const model = "gemini-x";
      const service: Service = {
        ...gateway,
        models: [model],
        capabilities: [
          {
            protocol: "openai.chat",
            mode: "native",
            streaming: reason !== "non-streaming",
          },
          {
            protocol: "google.generate_content",
            mode: "native",
            streaming: true,
          },
        ],
        model_protocols:
          reason === "pinned upstream"
            ? [{ model, protocol: "google.generate_content" }]
            : [],
      };
      bridgeMocks.listServices.mockResolvedValue({ items: [service] });
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        overview({
          pi: ours("configured", {
            model,
            models: [model],
            defaultProtocol: "google.generate_content",
          }),
        }),
      );
      await renderDialog({ conversionEngine: null });
      await open("pi");
      await chooseOption(
        pane().querySelector("#client-setup-pi-protocol")!,
        "OpenAI Chat Completions",
      );
      expect(button("写入 1 个客户端").disabled).toBe(true);
      expect(pane().textContent).toContain(
        "gemini-x 无法使用 OpenAI Chat Completions",
      );
      expect(bridgeMocks.applyClientConfigs).not.toHaveBeenCalled();
    },
  );

  it("lets a narrow model editor reopen the client list without clearing the selection", async () => {
    await renderDialog();
    await open("opencode");
    const toggle = () =>
      pane().querySelector<HTMLButtonElement>(
        'button[aria-controls="client-setup-clients"]',
      );
    expect(toggle()).toBeNull();
    await click(box("OpenCode"));
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");
    await click(toggle()!);
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    await open("opencode");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");
    expect(checked("OpenCode")).toBe("true");
  });

  it.each(["pi", "opencode"])(
    "lets the user reduce an oversized %s config to 500 models and write it",
    async (client) => {
      const models = Array.from({ length: 501 }, (_, i) => `model-${i}`);
      bridgeMocks.listServices.mockResolvedValue({
        items: [{ ...gateway, models }],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        overview({
          [client]: ours("configured", { model: models[0], models }),
        }),
      );
      await renderDialog();
      await open(client);
      expect(button("写入 1 个客户端").disabled).toBe(true);
      expect(pane().textContent).toContain("最多可选 500 个模型，含默认模型");
      if (client === "pi") await click(button("501 个模型", pane()));
      const last = [...document.querySelectorAll("label")].find((label) =>
        label.textContent?.includes("model-500"),
      )!;
      await click(last.querySelector<HTMLElement>('[role="checkbox"]')!);
      if (client === "pi") {
        await click(button("500 个模型", pane()));
        await settleClosedLayer();
      }
      expect(pane().textContent).not.toContain("最多可选 500 个模型");
      await click(button("写入 1 个客户端"));
      expect(lastItems()[0].models?.models).toEqual(models.slice(0, 500));
    },
  );

  it("follows Pi's default model on New API until the user chooses a protocol", async () => {
    const models = ["gemini-4-argon", "claude-sonnet-5", "gpt-5.6"];
    bridgeMocks.listServices.mockResolvedValue({
      items: [{ ...gateway, kind: "newapi", models }],
    });
    pricingMocks.getOfficialModelLimits.mockResolvedValue({
      contextTokens: 1048576,
      outputTokens: 65536,
    });
    await renderDialog({ conversionEngine: engine });
    await open("pi");
    await click(box("Pi"));
    const protocol = () =>
      pane().querySelector<HTMLElement>("#client-setup-pi-protocol")!;
    expect(
      pane().querySelector<HTMLInputElement>("#client-setup-model")!.value,
    ).toBe("gemini-4-argon");
    expect(protocol().textContent).toBe("Gemini Generate Content");
    await click(button("改动"));
    expect(
      bridgeMocks.previewClientConfigChanges.mock.lastCall?.[0].models,
    ).toMatchObject({
      model: "gemini-4-argon",
      defaultProtocol: "google.generate_content",
    });
    await click(button("设置"));
    await setInput("#client-setup-model", "claude-sonnet-5");
    expect(protocol().textContent).toBe("Anthropic Messages");
    await setInput("#client-setup-model", "gpt-5.6");
    expect(protocol().textContent).toBe("OpenAI Responses");
    await chooseOption(protocol(), "OpenAI Chat Completions");
    await setInput("#client-setup-model", "gemini-4-argon");
    expect(protocol().textContent).toBe("OpenAI Chat Completions");
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toMatchObject({
      model: "gemini-4-argon",
      defaultProtocol: "openai.chat",
    });
    expect(bridgeMocks.updateService).not.toHaveBeenCalled();
  });

  it("keeps Pi's saved protocol when another model has a different native entry", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: ours("configured", {
          model: "claude-sonnet-5",
          defaultProtocol: "openai.chat",
          modelProtocols: { "vendor/glm-5": "openai.responses" },
        }),
      }),
    );
    await renderDialog();
    await open("pi");
    await setInput("#client-setup-model", "gpt-5.6");
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toMatchObject({
      model: "gpt-5.6",
      defaultProtocol: "openai.chat",
      modelProtocols: { "vendor/glm-5": "openai.responses" },
    });
  });

  it("starts Pi on a Chat-only provider without first requiring Responses", async () => {
    bridgeMocks.listServices.mockResolvedValue({ items: [chatOnly] });
    await renderDialog();
    await open("pi");
    await click(box("Pi"));
    expect(pane().querySelector("#client-setup-pi-protocol")?.textContent).toBe(
      "OpenAI Chat Completions",
    );
    expect(button("2 个模型", pane())).toBeTruthy();
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).toMatchObject({
      defaultProtocol: "openai.chat",
      models: chatOnly.models,
    });
  });

  it("offers Gemini CLI only models its URL path can carry", async () => {
    await renderDialog();
    await open("gemini");
    const input = document.querySelector<HTMLInputElement>(
      "#client-setup-model",
    )!;
    await act(async () => input.click());
    const options = [...document.querySelectorAll('[role="option"]')].map(
      (option) => option.getAttribute("aria-label"),
    );
    expect(options).not.toContain("vendor/glm-5");
    expect(options).toContain("gpt-5.6");
  });

  it("offers a limited token only its providers' models", async () => {
    const scoped: Service = {
      ...gateway,
      id: "service_scoped",
      name: "张三的 new-api",
      models: ["scoped-model"],
    };
    bridgeMocks.listServices.mockResolvedValue({ items: [gateway, scoped] });
    const limited: AccessTokenSummary = {
      ...token,
      service_scope: "selected",
      service_ids: [scoped.id],
    };
    await act(async () => {
      reactRoot.render(
        <ClientSetupDialog
          inferenceURL="http://127.0.0.1:8317"
          onClose={onClose}
          token={limited}
          tokens={[limited, otherToken]}
        />,
      );
      await Promise.resolve();
    });
    await open("gemini");
    const input = document.querySelector<HTMLInputElement>(
      "#client-setup-model",
    )!;
    await act(async () => input.click());
    const options = [...document.querySelectorAll('[role="option"]')].map(
      (option) => option.getAttribute("aria-label"),
    );
    expect(options).toContain("scoped-model");
    expect(options).not.toContain("gpt-5.6");
  });

  it("shows a place's changes before writing", async () => {
    bridgeMocks.previewClientConfigChanges.mockResolvedValue({
      files: [
        {
          path: "/Users/me/.gemini/.env",
          created: false,
          deleted: false,
          changes: 3,
          unit: "line",
          lines: [
            { kind: "context", text: "# Gemini CLI" },
            { kind: "remove", text: "GEMINI_API_KEY=AIza…k2Q" },
            { kind: "add", text: "GEMINI_API_KEY=astr_…K8Q2" },
          ],
        },
      ],
      replaced: 2,
      restored: 0,
    });
    await renderDialog();
    await open("gemini");
    await click(box("Gemini CLI"));
    await click(button("改动"));
    expect(bridgeMocks.previewClientConfigChanges).toHaveBeenCalledWith({
      tokenId: token.id,
      client: "gemini",
      wsl: null,
      target: null,
      inferenceUrl: "http://127.0.0.1:8317",
      action: "write",
      models: { model: "claude-sonnet-5" },
    });
    const text = pane().textContent;
    expect(text).toContain("~/.gemini/.env");
    expect(text).toContain("修改 3 行");
    expect(text).toContain("- GEMINI_API_KEY=AIza…k2Q");
    expect(text).toContain("+ GEMINI_API_KEY=astr_…K8Q2");
    expect(text).toContain("写入会替换 2 项现有设置");

    // Unchecked, it lists nothing.
    await click(box("Gemini CLI"));
    expect(pane().textContent).toContain(
      "勾选 Gemini CLI 后，这里会列出写入时的改动。",
    );
  });

  it("offers the reasoning efforts of Codex's model", async () => {
    bridgeMocks.getCodexModelReasoning.mockResolvedValue({
      "gpt-5.6": {
        levels: ["low", "medium", "high"],
        default: "medium",
        reasoning: true,
      },
      "vendor/glm-5": {
        levels: ["high", "max"],
        default: null,
        reasoning: true,
      },
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({ codex: ours("configured", { model: "gpt-5.6" }) }),
    );
    await renderDialog();
    await open("codex");
    await click(button("选择显示的模型", pane()));
    expect(pane().textContent).toContain("low / medium / high");
    expect(pane().textContent).toContain("high / max");
    expect(pane().textContent).toContain("未声明");
    await chooseOption(
      document.querySelector<HTMLElement>("#client-setup-reasoningEffort")!,
      "high",
    );
    await click(button("写入 1 个客户端"));
    expect(lastItems().find((item) => item.client === "codex")?.models).toEqual(
      {
        model: "gpt-5.6",
        reasoningEffort: "high",
        models: ["gpt-5.6", ...gateway.models.filter((id) => id !== "gpt-5.6")],
      },
    );
  });

  it("looks up only new Codex model names while the default is typed", async () => {
    let typed: () => void = () => {};
    const lookedUp = new Promise<void>((resolve) => (typed = resolve));
    bridgeMocks.getCodexModelReasoning.mockImplementation(
      async (_token: string, _url: string, models: string[]) => {
        if (models.includes("typed-model")) typed();
        return Object.fromEntries(
          models.map((id) => [
            id,
            { levels: ["high"], default: null, reasoning: true },
          ]),
        );
      },
    );
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({ codex: ours("configured", { model: "gpt-5.6" }) }),
    );
    await renderDialog();
    await open("codex");
    await click(button("选择显示的模型", pane()));
    expect(pane().textContent).toContain("high");
    const before = bridgeMocks.getCodexModelReasoning.mock.calls.length;
    await setInput("#client-setup-model", "typed-mod");
    await setInput("#client-setup-model", "typed-model");
    // Known models keep their levels while the new name waits.
    expect(pane().textContent?.split("high · ").length).toBe(5);
    await act(async () => {
      await lookedUp;
    });
    const later = bridgeMocks.getCodexModelReasoning.mock.calls.slice(before);
    expect(later.map((call) => call[2])).toEqual([["typed-model"]]);
  });

  it("keeps Pi limits scoped to the current token and entry even when an older lookup resolves last", async () => {
    const model = "same-model";
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        pi: ours("configured", { model, defaultProtocol: "openai.responses" }),
      }),
    );
    bridgeMocks.listServices.mockResolvedValue({
      items: [
        {
          ...gateway,
          models: [model],
          capabilities: [
            { protocol: "openai.responses", mode: "native", streaming: true },
            { protocol: "openai.chat", mode: "native", streaming: true },
          ],
        },
      ],
    });
    let finish!: (value: {
      contextTokens: number;
      outputTokens: number;
    }) => void;
    const late = new Promise<{ contextTokens: number; outputTokens: number }>(
      (resolve) => {
        finish = resolve;
      },
    );
    pricingMocks.getOfficialModelLimits.mockImplementation(
      async (id, route) => {
        if (id !== model) return null;
        if (route.tokenId === otherToken.id)
          return { contextTokens: 98000, outputTokens: 5000 };
        if (route.protocol === "openai.responses") return late;
        return { contextTokens: 32000, outputTokens: 2000 };
      },
    );
    await renderDialog();
    await open("pi");
    const field = () =>
      pane().querySelector<HTMLInputElement>("#client-setup-contextWindow")!
        .value;
    const protocol = pane().querySelector<HTMLElement>(
      "#client-setup-pi-protocol",
    )!;
    await chooseOption(protocol, "OpenAI Chat Completions");
    expect(pricingMocks.getOfficialModelLimits).toHaveBeenCalledWith(model, {
      tokenId: token.id,
      protocol: "openai.responses",
      streaming: true,
    });
    expect(field()).toBe("32000");
    await chooseOption(
      document.querySelector<HTMLElement>("#client-setup-token")!,
      "家里",
    );
    expect(pricingMocks.getOfficialModelLimits).toHaveBeenCalledWith(model, {
      tokenId: otherToken.id,
      protocol: "openai.chat",
      streaming: true,
    });
    await act(async () => {
      finish({ contextTokens: 10000, outputTokens: 1000 });
      await late;
    });
    expect(field()).toBe("98000");
    await click(box("Pi"));
    await click(button("写入 1 个客户端"));
    expect(lastItems()[0].models).not.toHaveProperty("contextWindow");
  });

  it("fills Pi's limits from the official model and writes what the user keeps", async () => {
    pricingMocks.getOfficialModelLimits.mockImplementation(async (model) =>
      model === "gpt-5.6"
        ? { contextTokens: 1050000, outputTokens: 128000 }
        : null,
    );
    await renderDialog();
    await open("pi");
    await click(box("Pi"));
    const field = (key: string) =>
      document.querySelector<HTMLInputElement>(`#client-setup-${key}`)!;
    expect(field("contextWindow").placeholder).toContain("128000");

    await setInput("#client-setup-model", "gpt-5.6");
    expect(field("contextWindow").value).toBe("1050000");
    expect(field("maxTokens").value).toBe("128000");

    await setInput("#client-setup-contextWindow", "400000");
    await setInput("#client-setup-maxTokens", "");
    await click(button("写入 1 个客户端"));
    expect(
      lastItems().find((item) => item.client === "pi")?.models,
    ).toMatchObject({ model: "gpt-5.6", contextWindow: 400000 });
    expect(
      lastItems().find((item) => item.client === "pi")?.models,
    ).not.toHaveProperty("maxTokens");

    // A number Pi cannot take blocks the write.
    await setInput("#client-setup-maxTokens", "12k");
    expect(pane().textContent).toContain("1 到 100000000");
    expect(button("写入 1 个客户端").disabled).toBe(true);
    expect(dialog().textContent).toContain("先填好 Pi 的设置");
  });

  it("names a config set up by hand without offering to remove it", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        claude: { state: "manual", token_id: token.id },
        pi: { state: "manual", token_id: otherToken.id },
      }),
    );
    await renderDialog();
    expect(row("claude").textContent).toContain("手动配置");
    expect(row("pi").textContent).toContain("正在使用「家里」");
    expect(row("pi").textContent).toContain("其他令牌");
    // What the user pasted stays theirs until they choose to write it.
    expect(checked("Claude Code")).toBe("false");
    await open("claude");
    expect(pane().textContent).toContain("手动配置");
    expect(pane().textContent).toContain(
      "这份配置是手动粘贴的，不是 AstrLink 写入的，所以这里不能移除。",
    );
    expect(() => button("移除", pane())).toThrow("Missing button");
    await open("pi");
    expect(() => button("移除", pane())).toThrow("Missing button");
  });

  it("removes one place's config from the pane after confirmation", async () => {
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({ codex: ours("configured", { model: "gpt-5.6" }) }),
    );
    bridgeMocks.removeClientConfig.mockResolvedValue(undefined);
    await renderDialog();
    await open("codex");
    await click(button("恢复原配置", pane()));
    const prompt = confirmation();
    expect(prompt?.textContent).toContain("恢复 Codex 原配置？");
    expect(prompt?.textContent).toContain("手动修改过的内容会保留");
    await click(button("恢复原配置", prompt!));
    await settleClosedLayer();
    expect(bridgeMocks.removeClientConfig).toHaveBeenCalledWith(
      "codex",
      null,
      null,
    );
    expect(onChanged).toHaveBeenCalledOnce();
    // Removed on purpose, so the next write leaves it out.
    expect(checked("Codex")).toBe("false");
  });

  it("lists WSL places under their client and explains the WSL network", async () => {
    const wsl = "Ubuntu-24.04";
    bridgeMocks.getClientConfigStatus.mockResolvedValue({
      ...overview({ codex: { detected: false } }),
      clients: [
        ...overview({ codex: { detected: false } }).clients,
        ...clientConfigClients.map((client) =>
          place(client, { detected: client === "codex" }, wsl),
        ),
      ],
      wsl_unchecked: ["Debian"],
    });
    await renderDialog();

    const codex = row("codex").closest("li")!;
    const places = [...codex.querySelectorAll("[data-place]")].map((item) =>
      item.getAttribute("data-place"),
    );
    expect(places).toEqual(["codex:", `codex:${wsl}`]);
    expect(checked(`Codex（WSL · ${wsl}）`)).toBe("false");
    expect(checked("Codex")).toBe("false");
    await click(box(`Codex（WSL · ${wsl}）`));
    expect(checked(`Codex（WSL · ${wsl}）`)).toBe("true");
    expect(checked("Codex")).toBe("true");
    expect(dialog().textContent).toContain("Debian 未运行");

    await click(
      codex.querySelector<HTMLElement>(
        `[data-place="codex:${wsl}"] button:not([role="checkbox"])`,
      )!,
    );
    expect(pane().querySelector("h3")?.textContent).toBe(
      `Codex（WSL · ${wsl}）`,
    );
    expect(pane().textContent).toContain("networkingMode=mirrored");
    expect(pane().textContent).toContain("http://127.0.0.1:8317/v1");
  });

  it("notes in the confirmation that CC Switch can overwrite the write", async () => {
    bridgeMocks.isCCSwitchInstalled.mockResolvedValue(true);
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      overview({
        codex: { detected: false },
        gemini: { detected: false },
        opencode: { detected: false },
        openclaw: { detected: false },
        pi: { detected: false },
      }),
    );
    bridgeMocks.applyClientConfigs.mockResolvedValueOnce({
      status: "needs_confirmation",
      items: [
        {
          client: "claude",
          wsl: null,
          dir: "/Users/me/.claude",
          remove: false,
          keys: [
            {
              path: "/Users/me/.claude/settings.json",
              key: "env.ANTHROPIC_BASE_URL",
              current: "https://api.example.com",
              next: "http://localhost:18317",
              removed: false,
            },
          ],
          gateway: null,
          token_id: null,
        },
      ],
    });
    await renderDialog();
    // The client CC Switch wrote reads like any other config.
    expect(pane().textContent).not.toContain("CC Switch");
    await click(box("Claude Code"));
    await click(button("写入 1 个客户端"));
    expect(confirmation()?.textContent).toContain(
      "如果你也用 CC Switch 管理这些客户端，切换供应商可能会覆盖这里的配置。",
    );
  });

  it("warns in the Codex pane when the system proxy blocks it", async () => {
    bridgeMocks.checkClientProxy.mockResolvedValue({
      client: { route: "blocked", proxy: "127.0.0.1:7892" },
      numeric: null,
    });
    await renderDialog({ inferenceURL: "http://localhost:8317" });
    expect(bridgeMocks.checkClientProxy).not.toHaveBeenCalled();

    await open("codex");
    expect(bridgeMocks.checkClientProxy).toHaveBeenCalledWith(
      "http://localhost:8317",
    );
    expect(pane().textContent).toContain(
      "系统代理 127.0.0.1:7892 会拦下 Codex 发往 AstrLink 的请求",
    );
    await open("claude");
    expect(pane().textContent).not.toContain("系统代理");
  });

  it("reports a failed status read", async () => {
    bridgeMocks.getClientConfigStatus.mockRejectedValue(new Error("offline"));
    await renderDialog();
    expect(dialog().textContent).toContain("无法读取客户端的配置状态");
    expect(button("写入配置").disabled).toBe(true);
  });
  describe("with a catalog beyond the six", () => {
    const workbuddy: ClientCatalogEntry = {
      id: "workbuddy",
      name: "WorkBuddy",
      kind: "file",
      targets: ["cn", "intl"],
      protocols: ["openai.chat", "openai.responses"],
      list: true,
    };
    const missingSix = Object.fromEntries(
      clientConfigClients.map((client) => [client, { detected: false }]),
    );

    function targetPlace(
      target: string,
      overrides: Partial<ClientConfigStatus> = {},
    ): ClientConfigStatus {
      const dir = `/Users/me/${target === "cn" ? ".workbuddy" : ".workbuddy-ai"}`;
      return {
        client: "workbuddy",
        wsl: null,
        target,
        detected: true,
        home: "/Users/me",
        dir,
        paths: [`${dir}/models.json`],
        exists: [false],
        state: "not_configured",
        token_id: null,
        models: {},
        notes: [],
        paste_since_unix: null,
        paste_into: [],
        ...overrides,
      };
    }

    const railRows = () =>
      [...dialog().querySelectorAll("[data-client]")].map((item) =>
        item.getAttribute("data-client"),
      );

    async function search(query: string) {
      await setInput('input[aria-label="搜索客户端"]', query);
    }

    it("groups clients by what AstrLink can do and checks only installed ones", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, ...listedEntries],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        overview({
          opencode: { detected: false },
          openclaw: { detected: false },
          pi: { detected: false },
        }),
      );
      await renderDialog();

      expect(
        [...dialog().querySelectorAll("[data-group]")].map((item) =>
          item.getAttribute("data-group"),
        ),
      ).toEqual(["installed", "missing", "guide", "unsupported"]);
      expect(groupHeader("本机已安装").textContent).toBe("本机已安装3");
      expect(groupHeader("本机已安装").getAttribute("aria-expanded")).toBe(
        "true",
      );
      for (const [title, count] of [
        ["未安装", 4],
        ["在客户端里填写", 1],
        ["接不了本机网关", 1],
      ] as const) {
        expect(groupHeader(title).textContent).toBe(`${title}${count}`);
        expect(groupHeader(title).getAttribute("aria-expanded")).toBe("false");
      }
      expect(railRows()).toEqual(["claude", "codex", "gemini"]);

      // Nothing starts checked; 全选 and 全不选 reach only the installed
      // clients.
      expect(checked("Claude Code")).toBe("false");
      expect(checked("Gemini CLI")).toBe("false");
      expect(dialog().textContent).toContain("勾选要写入的客户端");
      await click(groupHeader("未安装"));
      await click(button("全选"));
      expect(checked("Claude Code")).toBe("true");
      expect(checked("Codex")).toBe("true");
      expect(checked("Pi")).toBe("false");
      expect(box("Pi").disabled).toBe(true);
      // Only clients AstrLink writes count toward the write.
      expect(button("写入 3 个客户端").disabled).toBe(false);
      await click(button("全不选"));
      expect(checked("Codex")).toBe("false");
    });

    it("searches every group and opens the groups with matches", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, ...listedEntries],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        overview({ pi: { detected: false } }),
      );
      await renderDialog();

      await search("cur");
      expect(railRows()).toEqual(["cursor"]);
      expect(groupHeader("接不了本机网关").textContent).toBe("接不了本机网关1");
      expect(dialog().querySelector('[data-group="installed"]')).toBeNull();

      // Spaces, case and separators do not matter.
      await search("claudecode");
      expect(railRows()).toEqual(["claude"]);
      await search("P");
      expect(railRows()).toEqual(["opencode", "openclaw", "pi"]);
      expect(groupHeader("未安装").getAttribute("aria-expanded")).toBe("true");

      // 全选 reaches only the installed clients the search shows.
      await search("codex");
      await click(button("全选"));
      await search("");
      expect(checked("Codex")).toBe("true");
      expect(checked("Claude Code")).toBe("false");

      await search("zzz");
      expect(railRows()).toEqual([]);
      expect(dialog().textContent).toContain("没有匹配的客户端");

      // Clearing the search folds the groups back.
      await click(
        dialog().querySelector<HTMLButtonElement>(
          'button[aria-label="清除搜索"]',
        )!,
      );
      expect(railRows()).toEqual([
        "claude",
        "codex",
        "gemini",
        "opencode",
        "openclaw",
      ]);
    });

    it("writes the Droid catalog and saved protocols into the WorkBuddy config", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, workbuddy],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue({
        ...overview(missingSix),
        clients: [...overview(missingSix).clients, targetPlace("cn")],
      });
      bridgeMocks.listServices.mockResolvedValue({
        items: [
          {
            ...gateway,
            kind: "droid_subscription",
            subscription: { provider: "factory_droid", status: "connected" },
            models: [
              "beam-1.0",
              "deepseek-v4.1-flash-1214",
              "muse-spark-1.3",
              "ergo-1.0",
              "grok-4.7",
            ],
            model_protocols: [
              {
                model: "deepseek-v4.1-flash-1214",
                protocol: "openai.responses",
              },
            ],
          },
        ],
      });
      await renderDialog();
      await click(box("WorkBuddy"));
      await click(button("写入 1 个客户端"));
      expect(lastItems()).toMatchObject([
        {
          client: "workbuddy",
          models: {
            modelProtocols: {
              "beam-1.0": "openai.chat",
              "deepseek-v4.1-flash-1214": "openai.responses",
              "muse-spark-1.3": "openai.responses",
              "ergo-1.0": "openai.responses",
              "grok-4.7": "openai.responses",
            },
          },
        },
      ]);
    });

    it("writes a client with two targets once per checked target", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, workbuddy],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue({
        ...overview(missingSix),
        clients: [
          ...overview(missingSix).clients,
          targetPlace("cn"),
          targetPlace("intl", { detected: false }),
        ],
      });
      await renderDialog();

      expect(railRows()).toEqual(["workbuddy"]);
      await click(box("WorkBuddy"));
      expect(row("workbuddy").textContent).toContain("未配置 · 国内版");
      const text = pane().textContent;
      expect(text).toContain("写入位置");
      expect(text).toContain("WorkBuddy 要登录后才能用自定义模型");
      const intl = pane().querySelector<HTMLElement>(
        '[data-place="workbuddy::intl"]',
      )!;
      expect(intl.textContent).toContain("~/.workbuddy-ai/models.json");
      expect(intl.textContent).toContain("未安装");
      expect(intl.className).toContain("opacity-55");
      expect(checked("WorkBuddy（国内版）")).toBe("true");
      expect(box("WorkBuddy（国际版）").disabled).toBe(true);

      await click(button("写入 1 个客户端"));
      expect(lastItems()).toEqual([
        {
          client: "workbuddy",
          wsl: null,
          target: "cn",
          action: "write",
          models: {
            model: "claude-sonnet-5",
            models: [
              "claude-sonnet-5",
              "claude-opus-5-5",
              "gpt-5.6",
              "vendor/glm-5",
            ],
            // Each model takes the protocol the gateway serves it with best.
            modelProtocols: {
              "claude-sonnet-5": "openai.chat",
              "claude-opus-5-5": "openai.chat",
              "gpt-5.6": "openai.responses",
              "vendor/glm-5": "openai.chat",
            },
          },
        },
      ]);
      expect(dialog().textContent).toContain("已写入 1 个客户端");
    });

    it("previews each checked target under its name", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, workbuddy],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue({
        ...overview(missingSix),
        network_addresses: [{ interface: "en0", ip: "192.168.1.20" }],
        clients: [
          ...overview(missingSix).clients,
          targetPlace("cn"),
          targetPlace("intl"),
        ],
      });
      await renderDialog();
      await click(box("WorkBuddy"));
      expect(row("workbuddy").textContent).toContain("未配置 · 国内版、国际版");
      await chooseOption(
        pane().querySelector<HTMLElement>('[aria-label="国内版 · API 地址"]')!,
        "http://192.168.1.20:8317",
      );

      await click(button("改动"));
      expect(bridgeMocks.previewClientConfigChanges).toHaveBeenCalledTimes(2);
      expect(
        bridgeMocks.previewClientConfigChanges.mock.calls.map(
          ([request]) => request.target,
        ),
      ).toEqual(["cn", "intl"]);
      expect(
        bridgeMocks.previewClientConfigChanges.mock.calls.map(
          ([request]) => request.network_ip,
        ),
      ).toEqual(["192.168.1.20", undefined]);
      expect(
        [...pane().querySelectorAll("section[aria-label]")].map((item) =>
          item.getAttribute("aria-label"),
        ),
      ).toEqual(["WorkBuddy（国内版）", "WorkBuddy（国际版）"]);
    });

    it("lists what to fill in a guide client and copies the token through the host", async () => {
      pricingMocks.getOfficialModelLimits.mockImplementation(async (model) =>
        model === "claude-sonnet-5"
          ? { contextTokens: 1000000, outputTokens: 64000 }
          : null,
      );
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, ...listedEntries],
      });
      const writeText = vi
        .spyOn(navigator.clipboard, "writeText")
        .mockResolvedValue(undefined);
      await renderDialog();
      await click(button("全选"));

      await click(groupHeader("在客户端里填写"));
      expect(row("trae").querySelector('[role="checkbox"]')).toBeNull();
      expect(row("trae").textContent).toContain("模型存在 TRAE 的服务器上");
      await open("trae");
      expect(pane().textContent).toContain(
        "在 TRAE 的「设置 → 模型 → 添加模型 → 自定义模型」里填写：",
      );
      const field = (key: string) =>
        pane().querySelector<HTMLElement>(`[data-field="${key}"]`);
      expect(field("type")?.textContent).toContain("Anthropic 兼容");
      expect(field("type")?.querySelector("button")).toBeNull();
      expect(field("url")?.textContent).toContain("http://127.0.0.1:8317");
      expect(field("url")?.textContent).not.toContain("/v1");
      expect(field("key")?.textContent).toContain(token.hint);
      expect(field("model")?.textContent).toContain("claude-sonnet-5");
      expect(field("context")?.textContent).toContain("1000000");
      expect(pane().textContent).toContain(
        "模型存在 TRAE 的服务器上，AstrLink 改不了。端口或令牌变了需要回来重新填。",
      );

      await click(field("key")!.querySelector("button")!);
      expect(bridgeMocks.copyAccessToken).toHaveBeenCalledWith(token.id);
      expect(writeText).not.toHaveBeenCalled();
      await click(field("url")!.querySelector("button")!);
      expect(writeText).toHaveBeenCalledWith("http://127.0.0.1:8317");

      // The type and address follow the chosen model's protocol.
      await setInput("#client-setup-guide-model", "gpt-5.6");
      expect(field("type")?.textContent).toContain("OpenAI Responses 兼容");
      expect(field("url")?.textContent).toContain("http://127.0.0.1:8317/v1");
      expect(field("context")).toBeNull();
      // A guide client is not written.
      expect(dialog().textContent).toContain(
        "将写入 Claude Code、Codex、Gemini CLI、OpenCode、OpenClaw、Pi",
      );
    });

    function mockDimAgent(installed: string[]) {
      const directories: Record<string, string> = {
        standard: ".dimcode/v2",
        rust: ".dimcode/rust",
        alpha: ".dimcode-alpha/rust",
        nightly: ".dimcode-nightly/rust",
        global_standard: ".dim/v2",
        global_rust: ".dim/rust",
      };
      const targets = Object.keys(directories);
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [
          ...builtinEntries,
          {
            id: "dimagent",
            name: "DimAgent",
            kind: "file",
            targets,
            protocols: [
              "openai.chat",
              "openai.responses",
              "anthropic.messages",
              "google.generate_content",
            ],
            list: true,
          },
        ],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue({
        ...overview(missingSix),
        clients: targets.map((target) => {
          const detected = installed.includes(target);
          const dir = `/Users/me/${directories[target]}`;
          const db =
            target === "global_standard"
              ? "dimglobal.sqlite"
              : "dimcode.sqlite";
          return {
            ...targetPlace(target),
            client: "dimagent",
            detected,
            dir,
            paths: [`${dir}/${db}`],
            exists: [detected],
            notes: [target.endsWith("standard") ? "restart" : "live"],
          };
        }),
      });
    }

    it("allows Rust DimAgent setup without telling the user to quit", async () => {
      mockDimAgent(["rust", "alpha", "nightly"]);
      await renderDialog();
      expect(pane().textContent).toContain("新版 Rust 支持运行中接入");
      expect(pane().textContent).toContain("默认模型用于新会话");
      expect(pane().textContent).not.toContain("退出");
    });

    it("previews and writes each detected DimAgent edition with selected models", async () => {
      mockDimAgent(["standard", "rust", "nightly"]);
      await renderDialog();
      expect(railRows()).toEqual(["dimagent"]);
      expect(pane().textContent).toContain(
        "常规版请先退出再写入，新版 Rust 支持运行中接入",
      );
      await click(box("DimAgent"));
      const targetsToggle = pane().querySelector<HTMLButtonElement>(
        '[data-testid="client-setup-targets-toggle"]',
      )!;
      expect(targetsToggle.textContent).toContain(
        "常规版、Rust 版、Rust Nightly",
      );
      expect(targetsToggle.getAttribute("aria-expanded")).toBe("false");
      await click(targetsToggle);
      expect(checked("DimAgent（常规版）")).toBe("true");
      expect(checked("DimAgent（Rust 版）")).toBe("true");
      expect(checked("DimAgent（Rust Nightly）")).toBe("true");
      expect(box("DimAgent（Rust Alpha）").disabled).toBe(true);
      expect(pane().textContent).toContain(
        ".dimcode-nightly/rust/dimcode.sqlite",
      );
      await click(targetsToggle);
      await click(button("改动"));
      expect(
        bridgeMocks.previewClientConfigChanges.mock.calls.map(
          ([request]) => request.target,
        ),
      ).toEqual(["standard", "rust", "nightly"]);
      expect(pane().textContent).toContain("DimAgent（常规版）");
      expect(pane().textContent).toContain("DimAgent（Rust 版）");
      expect(pane().textContent).toContain("DimAgent（Rust Nightly）");
      await click(button("写入 1 个客户端"));
      expect(
        lastItems().map((item) => [item.client, item.target, item.action]),
      ).toEqual([
        ["dimagent", "standard", "write"],
        ["dimagent", "rust", "write"],
        ["dimagent", "nightly", "write"],
      ]);
      for (const item of lastItems()) {
        expect(item.models?.model).toBeTruthy();
        expect(item.models?.models).toHaveLength(4);
        expect(item.models?.modelProtocols).toBeDefined();
      }
      expect(dialog().textContent).toContain("已写入 1 个客户端");
    });

    it("opens an import link through the host with the chosen protocol", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, ...listedEntries],
      });
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        overview({}, { installed: ["cherry_studio"] }),
      );
      bridgeMocks.openClientImportLink.mockResolvedValue(undefined);
      await renderDialog();
      await click(button("全选"));

      expect(
        row("cherry_studio").querySelector('[role="checkbox"]'),
      ).toBeNull();
      await open("cherry_studio");
      expect(pane().getAttribute("data-kind")).toBe("link");
      expect(pane().textContent).toContain(
        "在服务商列表里打开「AstrLink」的开关。",
      );
      expect(pane().textContent).not.toContain("没检测到");
      const chips = [
        ...pane().querySelectorAll<HTMLElement>('ul[aria-label="模型 ID"] li'),
      ].map((item) => item.textContent);
      expect(chips).toEqual([
        "claude-sonnet-5",
        "claude-opus-5-5",
        "gpt-5.6",
        "vendor/glm-5",
      ]);

      await chooseOption(
        pane().querySelector<HTMLElement>("#client-setup-link-protocol")!,
        "Anthropic 兼容",
      );
      expect(pane().textContent).toContain(
        "在服务商列表里打开「AstrLink Anthropic」的开关。",
      );
      await click(button("在 Cherry Studio 中导入"));
      expect(bridgeMocks.openClientImportLink).toHaveBeenCalledWith({
        tokenId: token.id,
        client: "cherry_studio",
        protocol: "anthropic.messages",
        inferenceUrl: "http://127.0.0.1:8317",
      });
      // A link client is not written.
      expect(dialog().textContent).toContain(
        "将写入 Claude Code、Codex、Gemini CLI、OpenCode、OpenClaw、Pi",
      );
    });

    it("waits until a paste client sends a request with the token", async () => {
      const zed: ClientCatalogEntry = {
        id: "zed",
        name: "Zed",
        kind: "paste",
        targets: [],
        protocols: ["openai.chat", "openai.responses", "anthropic.messages"],
        list: true,
      };
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, zed],
      });
      const written: ClientConfigStatus = {
        ...place("claude", ours("configured", { model: "gpt-5.6" })),
        client: "zed",
        dir: "/Users/me/.config/zed",
        paths: ["/Users/me/.config/zed/settings.json"],
        exists: [true],
        paste_since_unix: 1_790_000_000,
        paste_into: ["AstrLink", "AstrLink Anthropic"],
      };
      const statuses = overview();
      bridgeMocks.getClientConfigStatus.mockResolvedValue({
        ...statuses,
        clients: [...statuses.clients, written],
      });
      await renderDialog();

      expect(bridgeMocks.listRequestRecords).toHaveBeenCalledWith({
        local_access_token_ids: [token.id],
        client_type: "zed",
        from: "2026-09-21T14:13:20.000Z",
        limit: 1,
      });
      expect(row("zed").textContent).toContain("差一步");
      expect(row("zed").textContent).toContain("已写入 · 等你粘贴令牌");
      await open("zed");
      expect(pane().textContent).toContain(
        "在 Zed 的「Settings → AI → LLM Providers」里粘贴到 AstrLink、AstrLink Anthropic。",
      );
      await click(button("复制令牌"));
      expect(bridgeMocks.copyAccessToken).toHaveBeenCalledWith(token.id);
      expect(button("令牌已复制")).toBeTruthy();

      // Once the gateway records a request from Zed, the wait is over.
      bridgeMocks.listRequestRecords.mockResolvedValue({
        items: [{ id: "request_01" }],
        next_cursor: null,
      });
      await act(async () => reactRoot.unmount());
      reactRoot = createRoot(container);
      await renderDialog();
      expect(row("zed").textContent).not.toContain("差一步");
      expect(row("zed").textContent).toContain("已配置");
    });

    it("tells only why a client cannot reach the gateway", async () => {
      bridgeMocks.getClientCatalog.mockResolvedValue({
        clients: [...builtinEntries, ...listedEntries],
      });
      await renderDialog();

      await click(groupHeader("接不了本机网关"));
      const cursor = row("cursor");
      expect(cursor.className).toContain("opacity-55");
      expect(cursor.querySelector('[role="checkbox"]')).toBeNull();
      expect(cursor.textContent).toContain("请求从 Cursor 的服务器发出");
      await open("cursor");
      expect(pane().getAttribute("data-kind")).toBe("unsupported");
      expect(pane().querySelector("h3")?.textContent).toBe("Cursor");
      expect(
        [...pane().querySelectorAll("p")].map((item) => item.textContent),
      ).toEqual(["请求从 Cursor 的服务器发出，接不了这台电脑上的 AstrLink。"]);
      expect(pane().querySelector("button")).toBeNull();
    });
  });
});
