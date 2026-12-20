// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  beginServiceAuthorization: vi.fn(),
  cancelServiceAuthorization: vi.fn(),
  cancelServiceTest: vi.fn(),
  clearServiceKeyRisk: vi.fn(),
  clearServiceRisk: vi.fn(),
  completeServiceAuthorization: vi.fn(),
  createService: vi.fn(),
  deleteService: vi.fn(),
  getService: vi.fn(),
  getServiceOrder: vi
    .fn()
    .mockResolvedValue({ service_ids: [], etag: '"order"' }),
  updateServiceOrder: vi.fn(),
  getServicePackages: vi.fn(),
  updateServicePackage: vi.fn(),
  updateServicePackageStrategy: vi.fn(),
  PACKAGE_STRATEGIES: ["auto", "preferred", "soonest_reset", "most_remaining"],
  getRoutingSettings: vi.fn(),
  getServiceAuthorization: vi.fn(),
  getServiceUsage: vi.fn(),
  getServiceResetCredits: vi.fn(),
  getUsageSummary: vi.fn(),
  listServiceRiskEvents: vi.fn(),
  listPlugins: vi.fn(),
  logoutService: vi.fn(),
  resetServiceUsage: vi.fn(),
  openAuthorizationURL: vi.fn(),
  probeDraftServiceModels: vi.fn(),
  probeServiceModels: vi.fn(),
  probeServiceProxy: vi.fn(),
  testService: vi.fn(),
  updateService: vi.fn(),
  listTerminalApps: vi.fn(),
  getClientConfigStatus: vi.fn(),
  openServiceTerminal: vi.fn(),
  pickTerminalDirectory: vi.fn(),
  getClaudeCLI: vi.fn().mockResolvedValue({
    installed: true,
    supported: true,
    version: "2.1.300",
    minimum_version: "2.1.248",
    install_available: false,
    installing: false,
  }),
  installClaudeCLI: vi.fn(),
  openExternalURL: vi.fn(),
}));

vi.mock("./bridge", () => bridgeMocks);

const pricingMocks = vi.hoisted(() => ({
  getBillingSummary: vi.fn(),
  getQuotaEstimates: vi.fn(),
}));
vi.mock("./pricing-bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./pricing-bridge")>()),
  ...pricingMocks,
}));

const notifyMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
}));
vi.mock("./notify", () => ({ notify: notifyMocks }));

import { PROTOCOL_MODE_GUIDE_KEY } from "./ProtocolModeHelp";
import { SERVICE_EDITOR_TOUR_KEY } from "./ServiceEditorTour";
import { SERVICE_ORDER_GUIDE_KEY } from "./ServiceOrderHelp";
import {
  ServiceKindPickerDialog,
  ServiceManager,
  type ServiceManagerProps,
} from "./ServiceManager";
import type { Service } from "./service-model";

const samplePayload =
  '{"_type":"newapi_channel_conn","key":"sk-xxx","url":"https://www.nekoapi.com"}';

const timestamp = "2026-07-28T12:00:00Z";
const etag = `"sha256:${"a".repeat(64)}"`;

const savedNewAPIService: Service = {
  id: "service_newapi_saved",
  name: "New API",
  kind: "newapi",
  enabled: true,
  models: ["gpt-5.4"],
  capabilities: [
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
  ],
  http: {
    base_url: "https://old.example.com",
    auth: { scheme: "bearer" },
    credential_ref: "local://service/service_newapi_saved",
    credential_hint: "…1234",
  },
  created_at: timestamp,
  updated_at: timestamp,
};

function pasteEvent(text: string): Event {
  const event = new Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", {
    configurable: true,
    value: {
      getData: (type: string) =>
        type === "text" || type === "text/plain" ? text : "",
    },
  });
  return event;
}

function setInputValue(input: HTMLInputElement, value: string): void {
  const setter = Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    "value",
  )?.set;
  setter?.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

describe("New API channel connection quick-fill", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    localStorage.setItem(SERVICE_EDITOR_TOUR_KEY, "1");
    localStorage.setItem(PROTOCOL_MODE_GUIDE_KEY, "1");
    localStorage.setItem(SERVICE_ORDER_GUIDE_KEY, "1");
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);

    vi.clearAllMocks();
    bridgeMocks.getServiceOrder.mockResolvedValue({
      service_ids: [],
      etag: '"order"',
    });
    bridgeMocks.getServicePackages.mockResolvedValue([]);
    bridgeMocks.getRoutingSettings.mockResolvedValue({
      failure_policy: {
        retry_count: 1,
        initial_backoff_ms: 500,
        max_backoff_ms: 2000,
        cooldown_ms: 60000,
        circuit_failure_threshold: 3,
      },
    });
    bridgeMocks.listPlugins.mockResolvedValue({
      directory: "/plugins",
      plugins: [],
    });
    pricingMocks.getBillingSummary.mockResolvedValue({
      by_service: [],
      totals: {},
    });
    pricingMocks.getQuotaEstimates.mockResolvedValue({ services: [] });
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
    localStorage.clear();
  });

  async function renderManager(props: Partial<ServiceManagerProps> = {}) {
    await act(async () => {
      root.render(
        <ServiceManager
          catalogError={null}
          catalogStatus="ready"
          isReady
          onDirtyChange={() => {}}
          onRefresh={() => {}}
          onServiceRemoved={() => {}}
          onServiceSaved={() => {}}
          onViewChange={() => {}}
          protocols={[]}
          services={[]}
          view={{ kind: "create", serviceKind: "newapi" }}
          {...props}
        />,
      );
      await Promise.resolve();
    });
  }

  function nameInput(): HTMLInputElement {
    return container.querySelector<HTMLInputElement>("#service-name")!;
  }

  function urlInput(): HTMLInputElement {
    return container.querySelector<HTMLInputElement>('input[type="url"]')!;
  }

  function keyInput(): HTMLInputElement {
    return container.querySelector<HTMLInputElement>('input[type="password"]')!;
  }

  it("fills name, address, and API key when pasting into the API address input and saves cleanly", async () => {
    bridgeMocks.probeDraftServiceModels.mockResolvedValue({
      model_ids: ["gpt-5.4"],
      endpoint_types: {},
    });
    bridgeMocks.createService.mockResolvedValue({
      service: {
        ...savedNewAPIService,
        name: "www.nekoapi.com",
        http: {
          base_url: "https://www.nekoapi.com",
          auth: { scheme: "bearer" },
          credential_ref: "local://service/service_newapi_saved",
        },
      },
      etag,
    });

    await renderManager();
    expect(container.textContent).toContain("New API 连接配置 JSON");

    const event = pasteEvent(samplePayload);
    await act(async () => {
      urlInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "已从 New API 连接配置填充地址和 API Key。",
    );

    const form = container.querySelector<HTMLFormElement>(
      '[data-testid="service-form"]',
    )!;
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
      await Promise.resolve();
    });

    expect(bridgeMocks.createService).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "www.nekoapi.com",
        kind: "newapi",
        http: expect.objectContaining({
          base_url: "https://www.nekoapi.com",
          credential: { secret: "sk-xxx" },
        }),
      }),
    );
  });

  it("fills address and API key when pasting into the API key input or via onChange", async () => {
    await renderManager();

    const event = pasteEvent(samplePayload);
    await act(async () => {
      keyInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");

    notifyMocks.success.mockReset();

    await act(async () => {
      setInputValue(
        urlInput(),
        '{"_type":"newapi_channel_conn","key":"sk-second","url":"https://relay.example.com/"}',
      );
    });

    expect(nameInput().value).toBe("relay.example.com");
    expect(urlInput().value).toBe("https://relay.example.com");
    expect(keyInput().value).toBe("sk-second");
    expect(notifyMocks.success).toHaveBeenCalledTimes(1);
  });

  it("preserves a user-customized name and supports unfocused paste on the New API connection tab", async () => {
    await renderManager();

    await act(async () => {
      setInputValue(nameInput(), "我的猫猫中转");
    });

    const event = pasteEvent(samplePayload);
    await act(async () => {
      window.dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("我的猫猫中转");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
  });

  it("updates address and key in edit mode without renaming the provider and clears removeStoredKey", async () => {
    bridgeMocks.getService.mockResolvedValue({
      service: savedNewAPIService,
      etag,
    });

    await renderManager({
      view: { kind: "edit", serviceId: savedNewAPIService.id },
    });
    await act(async () => {
      await Promise.resolve();
    });

    const removeCheckbox = container.querySelector<HTMLButtonElement>(
      'button[role="checkbox"][aria-checked="false"]',
    );
    expect(removeCheckbox).not.toBeNull();
    await act(async () => {
      removeCheckbox?.click();
    });
    expect(removeCheckbox?.getAttribute("aria-checked")).toBe("true");

    const event = pasteEvent(samplePayload);
    await act(async () => {
      urlInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("New API");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
    expect(removeCheckbox?.getAttribute("aria-checked")).toBe("false");
  });

  it("rejects invalid New API connection payloads without leaking the key into the URL box", async () => {
    await renderManager();

    const event = pasteEvent(
      '{"_type":"newapi_channel_conn","key":"sk-secret","url":"javascript:alert(1)"}',
    );
    await act(async () => {
      urlInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(urlInput().value).toBe("");
    expect(keyInput().value).toBe("");
    expect(notifyMocks.error).toHaveBeenCalledWith(
      "New API 连接配置中的地址无效，需为不带查询参数和片段的 http(s) 地址。",
    );
    expect(notifyMocks.success).not.toHaveBeenCalled();
  });

  it("leaves ordinary URL and key pastes untouched", async () => {
    await renderManager();

    const urlPaste = pasteEvent("https://www.nekoapi.com");
    const keyPaste = pasteEvent("sk-plain");
    await act(async () => {
      urlInput().dispatchEvent(urlPaste);
      keyInput().dispatchEvent(keyPaste);
    });

    expect(urlPaste.defaultPrevented).toBe(false);
    expect(keyPaste.defaultPrevented).toBe(false);
    expect(notifyMocks.success).not.toHaveBeenCalled();
    expect(notifyMocks.error).not.toHaveBeenCalled();
  });

  it("opens a pre-filled New API editor when pasting while ServiceKindPickerDialog is open", async () => {
    const onOpenChange = vi.fn();
    const onSelect = vi.fn();
    await act(async () => {
      root.render(
        <ServiceKindPickerDialog
          onOpenChange={onOpenChange}
          onSelect={onSelect}
          open
        />,
      );
      await Promise.resolve();
    });

    const event = pasteEvent(samplePayload);
    await act(async () => {
      window.dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(onSelect).toHaveBeenCalledWith("newapi", undefined, {
      url: "https://www.nekoapi.com",
      host: "www.nekoapi.com",
      key: "sk-xxx",
    });
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "已从 New API 连接配置填充地址和 API Key。",
    );
  });

  it("pre-fills draft fields and marks the editor dirty when opened with initialConnection", async () => {
    const onDirtyChange = vi.fn();
    await renderManager({
      onDirtyChange,
      view: {
        kind: "create",
        serviceKind: "newapi",
        initialConnection: {
          url: "https://www.nekoapi.com",
          host: "www.nekoapi.com",
          key: "sk-xxx",
        },
      },
    });

    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
  });

  it("starts a pre-filled New API provider when pasting on the list view, except inside search or when not ready", async () => {
    const onViewChange = vi.fn();
    await renderManager({
      onViewChange,
      view: { kind: "list" },
    });

    const search = container.querySelector<HTMLInputElement>(
      'input[aria-label="搜索 API 提供商"]',
    )!;
    const searchPaste = pasteEvent(samplePayload);
    await act(async () => {
      search.dispatchEvent(searchPaste);
    });
    expect(searchPaste.defaultPrevented).toBe(false);
    expect(onViewChange).not.toHaveBeenCalled();

    const listPaste = pasteEvent(samplePayload);
    await act(async () => {
      window.dispatchEvent(listPaste);
    });
    expect(listPaste.defaultPrevented).toBe(true);
    expect(onViewChange).toHaveBeenCalledWith({
      kind: "create",
      serviceKind: "newapi",
      initialConnection: {
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
        key: "sk-xxx",
      },
    });

    onViewChange.mockReset();
    await renderManager({
      isReady: false,
      onViewChange,
      view: { kind: "list" },
    });
    const blockedPaste = pasteEvent(samplePayload);
    await act(async () => {
      window.dispatchEvent(blockedPaste);
    });
    expect(blockedPaste.defaultPrevented).toBe(false);
    expect(onViewChange).not.toHaveBeenCalled();
  });

  it("supports pasting into address/key fields on openai_compatible while keeping its provider type", async () => {
    await renderManager({
      view: { kind: "create", serviceKind: "openai_compatible" },
    });

    expect(container.textContent).not.toContain("New API 连接配置 JSON");

    const event = pasteEvent(samplePayload);
    await act(async () => {
      urlInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(
      container.querySelector('[aria-label="API 提供商类型"]')?.textContent,
    ).toContain("OpenAI 兼容");
    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
  });

  it("handles partial url-only and key-only payloads and pasting into the name input", async () => {
    await renderManager();

    const urlOnly = pasteEvent(
      '{"_type":"newapi_channel_conn","url":"https://www.nekoapi.com/","key":""}',
    );
    await act(async () => {
      nameInput().dispatchEvent(urlOnly);
    });

    expect(urlOnly.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("");
    expect(notifyMocks.success).toHaveBeenLastCalledWith(
      "已从 New API 连接配置填充地址。",
    );

    const keyOnly = pasteEvent(
      '{"_type":"newapi_channel_conn","key":"sk-only-key"}',
    );
    await act(async () => {
      urlInput().dispatchEvent(keyOnly);
    });

    expect(keyOnly.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("www.nekoapi.com");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-only-key");
    expect(notifyMocks.success).toHaveBeenLastCalledWith(
      "已从 New API 连接配置填充 API Key。",
    );
  });

  it("supports quick-fill for a task plugin whose upstream is another New API gateway without renaming it", async () => {
    await renderManager({
      view: {
        kind: "create",
        serviceKind: "plugin",
        plugin: {
          plugin: "video-gen",
          pluginName: "Video Gen",
          task: {
            base_url: "https://vendor.example.com",
            fetch_mode: "per_task",
            auth: "api_key",
            new_api: true,
            models: ["vid-1"],
            protocols: [],
            routes: [],
          },
          provider: {
            id: "video-gen",
            name: "Video Gen",
            base_url: "https://vendor.example.com",
            auth: { scheme: "bearer" },
            protocols: [],
            models: ["vid-1"],
          },
        },
      },
    });

    const toggle = container.querySelector<HTMLButtonElement>(
      'button[role="switch"][aria-label="上游是另一个 New API 网关"]',
    );
    expect(toggle).not.toBeNull();
    await act(async () => {
      toggle?.click();
    });

    expect(container.textContent).toContain("New API 连接配置 JSON");

    const event = pasteEvent(samplePayload);
    await act(async () => {
      urlInput().dispatchEvent(event);
    });

    expect(event.defaultPrevented).toBe(true);
    expect(nameInput().value).toBe("Video Gen");
    expect(urlInput().value).toBe("https://www.nekoapi.com");
    expect(keyInput().value).toBe("sk-xxx");
  });
});
