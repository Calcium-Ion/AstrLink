// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  cancelPrivacyModelInstallation: vi.fn(),
  deletePrivacyModelInstallation: vi.fn(),
  dryRunPrivacyPolicy: vi.fn(),
  getPrivacyModelCatalog: vi.fn(),
  getPrivacyModelInstallation: vi.fn(),
  getPrivacyModelReleases: vi.fn(),
  getPrivacyPolicy: vi.fn(),
  getPrivacyRegexBuiltinRules: vi.fn(),
  getPrivacySummary: vi.fn(),
  getRawSealingStatus: vi.fn(),
  installPrivacyModel: vi.fn(),
  listenRawSealingChanged: vi.fn(async () => () => {}),
  listPrivacyModelInstallations: vi.fn(),
  pausePrivacyModelInstallation: vi.fn(),
  resumePrivacyModelInstallation: vi.fn(),
  probeLocalPrivacyModel: vi.fn(),
  probePrivacyModel: vi.fn(),
  updatePrivacyPolicy: vi.fn(),
}));

vi.mock("./bridge", () => bridgeMocks);

const notifyMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
}));
vi.mock("./notify", () => ({ notify: notifyMocks }));

import { SafetyPolicy } from "./SafetyPolicy";
import { WorkspaceSnapshotProvider } from "./workspace-snapshots";
import {
  ASTRLINK_GUARD_CATALOG_ID,
  ASTRLINK_GUARD_REPO_ID,
  GUARD_LOW_CONFIDENCE_DISMISSED_KEY,
} from "./privacy-guard-confidence";
import { defaultPrivacyKindRules } from "./privacy-policy-model";
import { emptyPrivacySummary } from "./privacy-summary-model";
import type { UsageWindow } from "./usage-range";
import type {
  PrivacyCatalogModel,
  PrivacyLabelMapping,
  PrivacyModelInstallation,
  PrivacyModelProbe,
  PrivacyPolicyRecord,
} from "./privacy-policy-model";
import type { RawSealingState } from "./raw-sealing-model";
import { settleClosedLayer } from "./lib/test-layer-settle";

function rawSealing(overrides: Partial<RawSealingState> = {}): RawSealingState {
  return {
    raw_available: false,
    configured: true,
    password_set: true,
    password_required: overrides.password_set === false,
    envelopes: ["password"],
    key_verified: true,
    unlocked: false,
    unlock_expires_at: null,
    unlock_idle_seconds: 900,
    retry_after_seconds: 0,
    password_min_length: 8,
    password_max_length: 128,
    key_replaced: false,
    biometric_available: false,
    ...overrides,
  };
}

const etag = `"sha256:${"a".repeat(64)}"`;
const revision = "53d55aa8dbb28efaa4e9cf6b4b6015d00e43c088";
const catalogInstallationID = "model_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const customInstallationID = "model_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
const catalogModel: PrivacyCatalogModel = {
  id: "catalog_sheltron_ettin_32m",
  name: "Ettin Privacy 32M",
  summary: "轻量英文隐私实体检测模型。",
  source: "community",
  repo_id: "sheltron-ai/privacy-filter-ettin-32m",
  revision,
  version: null,
  license: "apache-2.0",
  languages: ["en"],
  adapter: "hf_token_classification",
  recommended: false,
  variants: [
    {
      id: "cpu_int8",
      name: "CPU INT8",
      quantization: "int8",
      bytes_total: 180_000_000,
      estimated_ram_bytes: 420_000_000,
      recommended: true,
      supported: true,
      unsupported_reason: null,
    },
  ],
};

function policyRecord(
  overrides: Partial<PrivacyPolicyRecord["policy"]> = {},
): PrivacyPolicyRecord {
  return {
    policy: {
      id: "policy_privacy_default",
      name: "隐私保护",
      enabled: false,
      priority: 0,
      detector: "regex",
      local_model_id: null,
      min_confidence: 0.6,
      regex_source: "builtin",
      custom_regex_rules: [],
      request_action: "redact",
      response_action: "allow",
      response_restore: true,
      kind_rules: defaultPrivacyKindRules(),
      allowlist_rules: [{ type: "domain_suffix", value: "github.com" }],
      restore_tool_arguments: true,
      placeholder_notice: true,
      skip_tool_declarations: false,
      inspect_additional_tools: false,
      match: {},
      ...overrides,
    },
    etag,
  };
}

function installation(
  overrides: Partial<PrivacyModelInstallation> = {},
): PrivacyModelInstallation {
  const variant = catalogModel.variants[0];
  return {
    id: catalogInstallationID,
    source: "catalog",
    catalog_id: catalogModel.id,
    catalog_source: catalogModel.source,
    name: catalogModel.name,
    license: catalogModel.license,
    languages: catalogModel.languages,
    repo_id: catalogModel.repo_id,
    revision,
    variant_id: variant.id,
    variant_name: variant.name,
    quantization: variant.quantization,
    adapter: catalogModel.adapter,
    status: "downloading",
    bytes_downloaded: 45_000_000,
    bytes_total: variant.bytes_total,
    estimated_ram_bytes: variant.estimated_ram_bytes,
    error: null,
    label_mapping: {},
    installed_at: null,
    preparation: null,
    ...overrides,
  };
}

function readyInstallation(): PrivacyModelInstallation {
  const variant = catalogModel.variants[0];
  return installation({
    status: "ready",
    bytes_downloaded: variant.bytes_total,
    error: null,
    installed_at: "2026-07-24T10:30:00Z",
  });
}

function probe(overrides: Partial<PrivacyModelProbe> = {}): PrivacyModelProbe {
  return {
    repo_id: "example/privacy-filter",
    requested_revision: "main",
    revision,
    name: "Custom Privacy Filter",
    license: "apache-2.0",
    languages: ["en", "zh"],
    adapter: "hf_token_classification",
    variants: catalogModel.variants,
    labels: [
      { label: "EMAIL", suggested_kind: "email" },
      { label: "PERSON", suggested_kind: "private_person" },
      { label: "MISC", suggested_kind: null },
    ],
    requires_label_mapping: true,
    ...overrides,
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((complete, fail) => {
    resolve = complete;
    reject = fail;
  });
  return { promise, reject, resolve };
}

function button(label: string): HTMLButtonElement {
  const match = [...document.querySelectorAll("button")].find(
    (candidate) => candidate.textContent?.trim() === label,
  );
  if (!(match instanceof HTMLButtonElement)) {
    throw new Error(`Missing button: ${label}`);
  }
  return match;
}

function actionButton(label: string): HTMLButtonElement {
  const match = [...document.querySelectorAll("button")].find(
    (candidate) =>
      candidate.textContent?.trim() === label &&
      candidate.getAttribute("role") !== "tab",
  );
  if (!(match instanceof HTMLButtonElement)) {
    throw new Error(`Missing action button: ${label}`);
  }
  return match;
}

async function openModels(): Promise<void> {
  await act(async () => {
    button("模型").click();
    await Promise.resolve();
  });
}

async function openPolicySection(label: string): Promise<void> {
  const tab = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="tab"]'),
  ].find((candidate) => candidate.textContent?.trim().startsWith(label));
  if (!tab) throw new Error(`Missing policy section: ${label}`);
  await act(async () => {
    tab.dispatchEvent(
      new MouseEvent("mousedown", { bubbles: true, button: 0 }),
    );
    await Promise.resolve();
  });
}

async function openDryRun(): Promise<void> {
  await act(async () => {
    document
      .querySelector<HTMLButtonElement>('[role="tab"][aria-label="试运行"]')
      ?.click();
    await Promise.resolve();
  });
}

async function setInput(selector: string, value: string): Promise<void> {
  const input = document.querySelector<HTMLInputElement>(selector);
  if (input === null) throw new Error(`Missing input: ${selector}`);
  const setter = Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    "value",
  )?.set;
  if (setter === undefined) throw new Error("Missing input value setter");
  await act(async () => {
    setter.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function chooseOption(selector: string, option: string): Promise<void> {
  const trigger = document.querySelector<HTMLButtonElement>(selector);
  if (trigger === null) throw new Error(`Missing select trigger: ${selector}`);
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
  ].find((candidate) => candidate.textContent?.trim() === option);
  if (!item) throw new Error(`Missing select option: ${option}`);
  await act(async () => {
    item.click();
    await Promise.resolve();
  });
}

async function flush(): Promise<void> {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

describe("SafetyPolicy", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as typeof globalThis & {
        IS_REACT_ACT_ENVIRONMENT?: boolean;
      }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    window.confirm = vi.fn(() => true);
    bridgeMocks.getPrivacyPolicy.mockResolvedValue(policyRecord());
    bridgeMocks.getPrivacyModelCatalog.mockResolvedValue({
      items: [catalogModel],
    });
    bridgeMocks.getPrivacyModelReleases.mockResolvedValue({ items: [] });
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValue({ items: [] });
    bridgeMocks.getRawSealingStatus.mockResolvedValue(rawSealing());
    bridgeMocks.getPrivacySummary.mockImplementation(
      async (window: UsageWindow) => emptyPrivacySummary(window),
    );
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    vi.restoreAllMocks();
    vi.useRealTimers();
    container.remove();
  });

  const onRegexDirtyChange = vi.fn();
  async function renderPolicy(
    session = "session-1",
    initialView?: "models" | "overview",
  ): Promise<void> {
    await act(async () => {
      root.render(
        <SafetyPolicy
          onRegexDirtyChange={onRegexDirtyChange}
          coreSessionKey={session}
          initialView={initialView}
          isReady
        />,
      );
      await Promise.resolve();
    });
    await flush();
  }

  function tabLabels(): string[] {
    return [...container.querySelectorAll('[role="tab"]')].map(
      (tab) => tab.textContent ?? "",
    );
  }

  function selectedTab(): string | null {
    return (
      container.querySelector('[role="tab"][aria-selected="true"]')
        ?.textContent ?? null
    );
  }

  function checkedSummary(window: UsageWindow) {
    const summary = emptyPrivacySummary(window);
    summary.totals = {
      ...summary.totals,
      requests: 3,
      allowed: 2,
      redacted: 1,
      replaced: 2,
    };
    return summary;
  }

  it("leaves the overview out until a call went through the privacy check", async () => {
    await renderPolicy();

    expect(tabLabels()).not.toContain("概览");
    expect(selectedTab()).toBe("检测与还原");
    expect(
      container.querySelector('[role="combobox"][aria-label="统计范围"]'),
    ).toBeNull();
    expect(
      container.querySelector('[data-slot="privacy-overview"]'),
    ).toBeNull();
    // One look over the last year decides; the empty range is never charted.
    expect(bridgeMocks.getPrivacySummary).toHaveBeenCalledTimes(1);
    expect(bridgeMocks.getPrivacySummary.mock.calls[0][0].preset).toBe("1y");
  });

  it("opens on the overview once the last year has checked calls", async () => {
    bridgeMocks.getPrivacySummary.mockImplementation(
      async (window: UsageWindow) => checkedSummary(window),
    );
    await renderPolicy();

    expect(tabLabels()[0]).toBe("概览");
    expect(selectedTab()).toBe("概览");
    expect(
      bridgeMocks.getPrivacySummary.mock.calls.map(([window]) => window.preset),
    ).toEqual(["1y", "7d"]);
    expect(
      container.querySelector('[role="combobox"][aria-label="统计范围"]'),
    ).not.toBeNull();

    await openPolicySection("检测与还原");
    expect(
      container.querySelector('[role="combobox"][aria-label="统计范围"]'),
    ).toBeNull();
  });

  it("opens the overview the tray asks for, also on a page already open", async () => {
    // An earlier visit found nothing, but the tray has seen checked calls.
    await renderPolicy();
    expect(tabLabels()).not.toContain("概览");

    await renderPolicy("session-1", "overview");
    expect(tabLabels()[0]).toBe("概览");
    expect(selectedTab()).toBe("概览");
    expect(
      container.querySelector('[data-slot="privacy-overview"]'),
    ).not.toBeNull();
  });

  it("adds the overview beside the open tab when the first call is checked", async () => {
    vi.useFakeTimers();
    bridgeMocks.getPrivacyPolicy.mockResolvedValue(
      policyRecord({ enabled: true }),
    );
    await renderPolicy();
    expect(tabLabels()).not.toContain("概览");

    bridgeMocks.getPrivacySummary.mockImplementation(
      async (window: UsageWindow) => checkedSummary(window),
    );
    await act(async () => {
      vi.advanceTimersByTime(30_000);
      await Promise.resolve();
    });
    await flush();

    expect(tabLabels()[0]).toBe("概览");
    expect(selectedTab()).toBe("检测与还原");
  });

  it("keeps the raw password one click away in the page header", async () => {
    bridgeMocks.getRawSealingStatus.mockResolvedValue(
      rawSealing({ configured: false, password_set: false, envelopes: [] }),
    );
    await renderPolicy();

    const header = container.querySelector('[data-slot="page-header"]');
    const entry = container.querySelector<HTMLButtonElement>(
      '[data-slot="raw-password-entry"]',
    );
    expect(entry?.textContent).toContain("原文保护");
    expect(entry?.querySelector(".sr-only")?.textContent).toBe("未设置");
    expect(header?.contains(entry ?? null)).toBe(true);
    await act(async () => {
      entry?.click();
      await Promise.resolve();
    });
    const missing = document.querySelector(
      '[data-slot="raw-password-missing"]',
    );
    expect(missing?.textContent).toContain("新请求的原文不会保存");
    const set = [...(missing?.querySelectorAll("button") ?? [])].find(
      (button) => button.textContent === "开始设置",
    );
    await act(async () => {
      set?.click();
      await Promise.resolve();
    });
    const dialog = document.querySelector('[data-slot="proof-confirm-dialog"]');
    expect(dialog?.textContent).toContain("保护请求原文");
    // Opened from the page, the dialog can be cancelled.
    expect(
      [...(dialog?.querySelectorAll("button") ?? [])].some(
        (button) => button.textContent === "取消",
      ),
    ).toBe(true);
  });

  it("uses backend values and rolls an optimistic ETag patch back on failure", async () => {
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.updatePrivacyPolicy.mockReturnValueOnce(pending.promise);
    await renderPolicy();

    const enabled = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="启用隐私保护"]',
    );
    expect(enabled?.getAttribute("aria-checked")).toBe("false");

    await act(async () => {
      enabled?.click();
      await Promise.resolve();
    });
    expect(enabled?.getAttribute("aria-checked")).toBe("true");
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      enabled: true,
    });

    await act(async () => {
      pending.reject(new Error("ETag mismatch"));
      await Promise.resolve();
    });
    expect(enabled?.getAttribute("aria-checked")).toBe("false");
    expect(container.textContent).toContain("ETag mismatch");
  });

  it("shows an unload notice while disabling protection stops the local model", async () => {
    vi.useFakeTimers();
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: ready.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.updatePrivacyPolicy.mockReturnValueOnce(pending.promise);
    await renderPolicy();

    const enabled = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="启用隐私保护"]',
    );
    await act(async () => {
      enabled?.click();
      await Promise.resolve();
    });
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      enabled: false,
    });
    const notice = () =>
      container.querySelector('[data-testid="privacy-model-unloading"]');
    expect(notice()?.textContent).toBe("正在关闭本地模型…");
    expect(notice()?.getAttribute("role")).toBe("status");
    expect(enabled?.disabled).toBe(true);

    await act(async () => {
      pending.resolve(
        policyRecord({
          enabled: false,
          detector: "local_model",
          local_model_id: ready.id,
        }),
      );
      await Promise.resolve();
    });
    // A fast Core reply must not make the notice flash past unread.
    expect(notice()).not.toBeNull();
    expect(notifyMocks.success).not.toHaveBeenCalled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(800);
    });
    expect(notice()).toBeNull();
    expect(enabled?.disabled).toBe(false);
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "安全策略已保存，新请求立即生效。本地模型已关闭。",
    );
  });

  it("keeps the plain saving notice when no local model is running", async () => {
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true }),
    );
    bridgeMocks.updatePrivacyPolicy.mockReturnValueOnce(pending.promise);
    await renderPolicy();

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[role="switch"][aria-label="启用隐私保护"]',
        )
        ?.click();
      await Promise.resolve();
    });
    expect(
      container.querySelector('[data-testid="privacy-model-unloading"]'),
    ).toBeNull();
    expect(container.textContent).toContain("保存中…");

    await act(async () => {
      pending.resolve(policyRecord({ enabled: false }));
      await Promise.resolve();
    });
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "安全策略已保存，新请求立即生效。",
    );
  });

  it("keeps rendering when switching a catalog quantization variant", async () => {
    const openAIModel: PrivacyCatalogModel = {
      ...catalogModel,
      id: "catalog_openai_privacy_filter",
      name: "OpenAI Privacy Filter",
      source: "official",
      repo_id: "openai/privacy-filter",
      variants: [
        {
          ...catalogModel.variants[0],
          id: "cpu_q4",
          name: "CPU Q4",
          quantization: "q4",
          bytes_total: 512 * 1024 ** 2,
          estimated_ram_bytes: 2 * 1024 ** 3,
          recommended: true,
        },
        {
          ...catalogModel.variants[0],
          id: "cpu_int8",
          name: "CPU INT8",
          quantization: "int8",
          bytes_total: 1024 ** 3,
          estimated_ram_bytes: 3 * 1024 ** 3,
          recommended: false,
        },
      ],
    };
    bridgeMocks.getPrivacyModelCatalog.mockResolvedValueOnce({
      items: [openAIModel],
    });
    await renderPolicy();
    await openModels();

    const selector = container.querySelector<HTMLButtonElement>(
      '[aria-label="OpenAI Privacy Filter 模型版本"]',
    );
    expect(selector?.textContent).toContain("CPU Q4");

    await chooseOption(
      '[aria-label="OpenAI Privacy Filter 模型版本"]',
      "CPU INT8",
    );

    expect(selector?.textContent).toContain("CPU INT8");
    expect(container.textContent).toContain("OpenAI Privacy Filter");
    expect(container.textContent).toContain("下载 1.0 GB");
  });

  it.each([
    {
      system: "macOS 26",
      accelerated: [
        ["coreml_fp16_gpu", "Core ML FP16 · GPU"],
        ["coreml_fp16_ane", "Core ML FP16 · Neural Engine"],
      ],
      reason: null,
      recommended: "coreml_fp16_gpu",
      shown: [
        "CPU INT8",
        "Core ML FP16 · GPU · 推荐",
        "Core ML FP16 · 神经网络引擎（较慢）",
      ],
      hint: "开始使用 Core ML 版本时",
    },
    {
      system: "macOS 15",
      accelerated: [
        ["coreml_fp16_gpu", "Core ML FP16 · GPU"],
        ["coreml_fp16_ane", "Core ML FP16 · Neural Engine"],
      ],
      reason: "requires_macos_26" as const,
      recommended: "cpu_int8",
      shown: [
        "CPU INT8 · 推荐",
        "Core ML FP16 · GPU · 需要 macOS 26 或更高版本",
        "Core ML FP16 · 神经网络引擎（较慢） · 需要 macOS 26 或更高版本",
      ],
      hint: null,
    },
    {
      system: "Windows",
      accelerated: [["directml_fp16_gpu", "DirectML FP16 · GPU"]],
      reason: null,
      recommended: "cpu_int8",
      shown: ["CPU INT8 · 推荐", "DirectML FP16 · GPU"],
      hint: "开始使用 DirectML 版本时",
    },
  ])(
    "offers AstrLink Guard's FP16 variants from the catalog on $system",
    async ({ accelerated, reason, recommended, shown, hint }) => {
      const guard: PrivacyCatalogModel = {
        ...catalogModel,
        id: "catalog_astrlink_guard",
        name: "AstrLink Guard",
        source: "official",
        repo_id: "QuantumNous/astrlink-guard",
        version: "0.1.3",
        recommended: true,
        variants: [
          {
            ...catalogModel.variants[0],
            recommended: recommended === "cpu_int8",
          },
          ...accelerated.map(([id, name]) => ({
            ...catalogModel.variants[0],
            id,
            name,
            quantization: "f16",
            bytes_total: 75_462_203,
            recommended: id === recommended,
            supported: reason === null,
            unsupported_reason: reason,
          })),
        ],
      };
      bridgeMocks.getPrivacyModelCatalog.mockResolvedValueOnce({
        items: [guard],
      });
      await renderPolicy();
      await openModels();

      const selector = '[aria-label="AstrLink Guard 模型版本"]';
      const trigger = container.querySelector<HTMLButtonElement>(selector);
      expect(trigger?.textContent).toBe(
        shown[recommended === "cpu_int8" ? 0 : 1],
      );
      if (recommended === "cpu_int8") {
        expect(container.textContent).not.toContain("开始使用");
      }
      await act(async () => {
        trigger?.dispatchEvent(
          new PointerEvent("pointerdown", {
            bubbles: true,
            button: 0,
            pointerType: "mouse",
          }),
        );
        await Promise.resolve();
      });
      const options = [
        ...document.querySelectorAll<HTMLElement>('[role="option"]'),
      ];
      expect(options.map((option) => option.textContent?.trim())).toEqual(
        shown,
      );
      expect(
        options.slice(1).map((option) => option.dataset.disabled !== undefined),
      ).toEqual(accelerated.map(() => reason !== null));
      await act(async () => {
        document.dispatchEvent(
          new KeyboardEvent("keydown", { bubbles: true, key: "Escape" }),
        );
        await Promise.resolve();
      });
      await settleClosedLayer();
      if (hint === null) return;
      if (recommended === "cpu_int8") {
        await chooseOption(selector, shown[1]);
        await settleClosedLayer();
      }
      expect(trigger?.textContent).toBe(shown[1]);
      expect(container.textContent).toContain(hint);
      expect(container.textContent).toContain("下载 72 MB");

      bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
        probe({
          repo_id: guard.repo_id,
          requested_revision: revision,
          name: guard.name,
          variants: guard.variants,
          labels: [{ label: "email", suggested_kind: "email" }],
          requires_label_mapping: false,
        }),
      );
      bridgeMocks.installPrivacyModel.mockResolvedValueOnce(installation());
      await act(async () => button("检查并安装").click());
      expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith(
        expect.objectContaining({
          repo_id: guard.repo_id,
          revision,
          variant_id: accelerated[0][0],
        }),
      );
    },
  );

  it.each([
    new Error("privacy model probe label has missing or unexpected fields"),
    "privacy model probe label has missing or unexpected fields",
  ])(
    "explains model response failures and lets users retry: %s",
    async (failure) => {
      bridgeMocks.probePrivacyModel.mockRejectedValueOnce(failure);
      await renderPolicy();
      await openModels();
      await act(async () => button("检查并安装").click());

      const alert = container.querySelector('[role="alert"]');
      expect(alert?.textContent).toContain("应用未能读取模型信息");
      expect(alert?.textContent).toContain("请重启 AstrLink 后重试");
      expect(alert?.textContent).not.toContain("missing or unexpected fields");
      expect(bridgeMocks.installPrivacyModel).not.toHaveBeenCalled();
      expect(button("检查并安装").disabled).toBe(false);

      await act(async () => {
        container
          .querySelector<HTMLButtonElement>('[aria-label="查看技术详情"]')
          ?.click();
      });
      expect(
        document.querySelector('[data-slot="popover-content"]')?.textContent,
      ).toContain("privacy model probe label has missing or unexpected fields");
      await act(async () => {
        container
          .querySelector<HTMLButtonElement>('[aria-label="查看技术详情"]')
          ?.click();
      });

      bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
        probe({
          repo_id: catalogModel.repo_id,
          requested_revision: revision,
          labels: [{ label: "EMAIL", suggested_kind: "email" }],
          requires_label_mapping: false,
        }),
      );
      bridgeMocks.installPrivacyModel.mockResolvedValueOnce(installation());
      await act(async () => button("检查并安装").click());
      expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledOnce();
      expect(container.querySelector('[role="alert"]')).toBeNull();
    },
  );

  it.each([false, true])(
    "installs INT4 PII-Tracer with complete defaults and optional configuration=%s",
    async (configureLabels) => {
      const model: PrivacyCatalogModel = {
        ...catalogModel,
        id: "catalog_pplx_pii_tracer",
        name: "AstrLink PII-Tracer 0.6B INT4",
        repo_id: "QuantumNous/astrlink-pii-tracer-int4",
        license: "MIT",
        adapter: "pplx_bioes_viterbi",
        variants: [
          {
            ...catalogModel.variants[0],
            id: "cpu_int4",
            name: "CPU INT4",
            quantization: "int4",
            bytes_total: 471931100,
            estimated_ram_bytes: 2147483648,
          },
        ],
      };
      bridgeMocks.getPrivacyModelCatalog.mockResolvedValueOnce({
        items: [model],
      });
      const defaults: PrivacyLabelMapping = {
        account_number: "account",
        other_pii: null,
        private_address: "private_address",
        private_date: "private_date",
        private_email: "email",
        private_person: "private_person",
        private_phone: "phone",
        private_url: "url",
        secret: "common_secret",
      };
      bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
        probe({
          repo_id: model.repo_id,
          requested_revision: revision,
          name: model.name,
          adapter: model.adapter,
          variants: model.variants,
          labels: Object.entries(defaults).map(([label, kind]) => ({
            label,
            suggested_kind: kind,
            suggested_ignore: kind === null,
          })),
          requires_label_mapping: false,
        }),
      );
      bridgeMocks.installPrivacyModel.mockResolvedValueOnce(
        installation({
          repo_id: model.repo_id,
          name: model.name,
          adapter: model.adapter,
          variant_id: "cpu_int4",
        }),
      );
      await renderPolicy();
      await openModels();
      expect(container.textContent).toContain(model.name);
      expect(container.textContent).toContain("CPU INT4");
      expect(container.textContent).toContain("下载 450 MB");
      expect(container.textContent).not.toContain("Ettin Privacy 32M");
      await act(async () => {
        button(configureLabels ? "配置标签" : "检查并安装").click();
        await Promise.resolve();
      });
      expect(bridgeMocks.probePrivacyModel).toHaveBeenCalledWith({
        repo_id: model.repo_id,
        revision,
      });
      if (configureLabels) {
        expect(button("确认安装").disabled).toBe(false);
        expect(
          document.querySelector('[aria-label="other_pii 标签映射"]')
            ?.textContent,
        ).toContain("忽略此标签");
        expect(
          document.querySelector('[role="dialog"]')?.textContent,
        ).not.toContain("请选择");
        await chooseOption('[aria-label="other_pii 标签映射"]', "账号");
        await act(async () => button("确认安装").click());
      } else {
        expect(
          document.querySelector('[aria-label="other_pii 标签映射"]'),
        ).toBeNull();
        expect(document.querySelector('[role="dialog"]')).toBeNull();
      }
      // Keep the existing resource confirmation, without asking users to map labels.
      await act(async () => button("继续安装").click());
      expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith({
        repo_id: model.repo_id,
        revision,
        variant_id: "cpu_int4",
        label_mapping: {
          ...defaults,
          other_pii: configureLabels ? "account" : null,
        },
      });
    },
  );

  describe("AstrLink Guard releases", () => {
    const guard: PrivacyCatalogModel = {
      ...catalogModel,
      id: "catalog_astrlink_guard",
      name: "AstrLink Guard",
      source: "official",
      repo_id: "QuantumNous/astrlink-guard",
      version: "0.1.0",
      languages: ["zh", "en"],
      recommended: true,
    };
    const releaseRevision = "1".repeat(40);
    const release: PrivacyCatalogModel = {
      ...guard,
      revision: releaseRevision,
      version: "0.2.0",
      variants: [{ ...guard.variants[0], bytes_total: 40_000_000 }],
    };
    const gpuRelease: PrivacyCatalogModel = {
      ...release,
      variants: [
        { ...release.variants[0], recommended: false },
        {
          ...release.variants[0],
          id: "coreml_fp16_gpu",
          name: "Core ML FP16 · GPU",
          quantization: "f16",
          recommended: true,
        },
      ],
    };
    const installedGuard = () =>
      installation({
        catalog_id: guard.id,
        catalog_source: "official",
        name: guard.name,
        repo_id: guard.repo_id,
        status: "ready",
        bytes_downloaded: guard.variants[0].bytes_total,
        installed_at: "2026-09-30T10:30:00Z",
      });

    beforeEach(() => {
      bridgeMocks.getPrivacyModelCatalog.mockResolvedValue({ items: [guard] });
    });

    it("uses the newer release's GPU recommendation unless the user picks a variant", async () => {
      bridgeMocks.getPrivacyModelReleases.mockResolvedValueOnce({
        items: [gpuRelease],
      });
      const pinned = installedGuard();
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({ detector: "local_model", local_model_id: pinned.id }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [pinned],
      });
      await renderPolicy();
      await openModels();
      const selector = '[aria-label="AstrLink Guard 模型版本"]';
      const trigger = container.querySelector(selector);
      expect(trigger?.textContent).toBe("Core ML FP16 · GPU · 推荐");
      await chooseOption(selector, "CPU INT8");
      await settleClosedLayer();
      expect(trigger?.textContent).toBe("CPU INT8");
      expect(container.textContent).not.toContain("开始使用 Core ML 版本时");
      expect(button("更新到 v0.2.0")).toBeTruthy();
      expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    });

    it("shows the GPU recommendation once when probing the Guard repository", async () => {
      bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
        probe({
          repo_id: guard.repo_id,
          variants: gpuRelease.variants,
          requires_label_mapping: false,
        }),
      );
      await renderPolicy();
      await openModels();
      await act(async () => button("自定义").click());
      await setInput('[aria-label="Hugging Face 仓库"]', guard.repo_id);
      await act(async () => button("检查兼容性").click());
      expect(
        container.querySelector('[aria-label="自定义模型版本"]')?.textContent,
      ).toBe("Core ML FP16 · GPU · 推荐");
    });

    it("recommends Guard and installs the pinned release while offline", async () => {
      bridgeMocks.getPrivacyModelReleases.mockRejectedValueOnce(
        new Error("offline"),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [installedGuard()],
      });
      await renderPolicy();
      await openModels();

      expect(container.textContent).toContain("AstrLink Guard推荐");
      expect(container.textContent).toContain("官方 · apache-2.0 · v0.1.0");
      expect(container.textContent).not.toContain("有新版本");
      expect(button("用于策略")).toBeTruthy();
      await act(async () => button("已安装 1").click());
      expect(container.textContent).toContain("CPU INT8 · int8 · v0.1.0");
      expect(container.textContent).not.toContain("更新到");
    });

    it("tells apart Guard installs by release in detection", async () => {
      bridgeMocks.getPrivacyModelReleases.mockRejectedValueOnce(
        new Error("offline"),
      );
      const pinned = installedGuard();
      const unknown = {
        ...installedGuard(),
        id: customInstallationID,
        revision: "2".repeat(40),
      };
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({ detector: "local_model", local_model_id: pinned.id }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [pinned, unknown],
      });
      await renderPolicy();

      const trigger = container.querySelector<HTMLButtonElement>(
        "#privacy-detector-local-model",
      )!;
      expect(trigger.closest("label")?.textContent).toContain(
        "AstrLink Guard · CPU INT8 · v0.1.0",
      );
      await act(async () => trigger.click());
      const choice = (id: string) =>
        document.querySelector(`label[for="privacy-model-choice-${id}"]`)
          ?.textContent;
      expect(choice(pinned.id)).toContain("CPU INT8 · v0.1.0 · 当前模型");
      expect(choice(unknown.id)).toContain("CPU INT8 · 版本 22222222");
    });

    it.each(["catalog", "installed"])(
      "updates from %s without leaving the model card",
      async (view) => {
        bridgeMocks.getPrivacyModelReleases.mockResolvedValueOnce({
          items: [release],
        });
        bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
          items: [installedGuard()],
        });
        await renderPolicy();
        await openModels();

        expect(container.textContent).toContain("官方 · apache-2.0 · v0.2.0");
        expect(container.textContent).toContain("有新版本 v0.2.0");
        expect(container.textContent).toContain("下载 38 MB");
        if (view === "installed") {
          await act(async () => button("已安装 1").click());
          expect(container.textContent).toContain("CPU INT8 · int8 · v0.1.0");
          expect(container.textContent).toContain("有新版本 v0.2.0");
        }

        bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
          probe({
            repo_id: guard.repo_id,
            requested_revision: releaseRevision,
            revision: releaseRevision,
            name: guard.name,
            variants: release.variants,
            labels: [{ label: "email", suggested_kind: "email" }],
            requires_label_mapping: false,
          }),
        );
        bridgeMocks.installPrivacyModel.mockResolvedValueOnce(
          installation({
            id: "model_cccccccccccccccccccccccccccccccc",
            catalog_id: guard.id,
            name: guard.name,
            repo_id: guard.repo_id,
            revision: releaseRevision,
          }),
        );
        await act(async () => {
          actionButton("更新到 v0.2.0").click();
          await Promise.resolve();
        });
        expect(bridgeMocks.probePrivacyModel).toHaveBeenCalledWith({
          repo_id: guard.repo_id,
          revision: releaseRevision,
        });
        expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith({
          repo_id: guard.repo_id,
          revision: releaseRevision,
          variant_id: "cpu_int8",
          label_mapping: { email: "email" },
        });
        expect(notifyMocks.success).toHaveBeenCalledWith(
          "新版本已开始下载，完成后可在模型卡片中切换。",
        );
        // The policy keeps the installed version until the user switches.
        expect(
          button(view === "catalog" ? "内置" : "已安装 1").getAttribute(
            "aria-selected",
          ),
        ).toBe("true");
        const card = container.querySelector(
          'article[aria-label="AstrLink Guard"]',
        )!;
        expect(
          card
            .querySelector('[role="progressbar"]')
            ?.getAttribute("aria-valuenow"),
        ).toBe("25");
        expect(container.querySelectorAll("article")).toHaveLength(1);
        expect(button("已安装 1")).toBeTruthy();
        if (view === "installed") {
          expect(card.textContent).toContain("CPU INT8 · v0.2.0");
        }
        expect(container.textContent).not.toContain("有新版本");
        expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
      },
    );

    it("forces a fresh release check when the operator refreshes", async () => {
      await renderPolicy();
      expect(bridgeMocks.getPrivacyModelReleases).toHaveBeenCalledWith(false);
      bridgeMocks.getPrivacyModelReleases.mockClear();
      await act(async () => button("刷新").click());
      await flush();
      expect(bridgeMocks.getPrivacyModelReleases).toHaveBeenCalledOnce();
      expect(bridgeMocks.getPrivacyModelReleases).toHaveBeenCalledWith(true);
    });

    it("offers the switch once the newer tag is installed", async () => {
      const pinned = installedGuard();
      const downloaded = {
        ...installedGuard(),
        id: "model_cccccccccccccccccccccccccccccccc",
        revision: releaseRevision,
      };
      const running = (id: string) =>
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: id,
        });
      bridgeMocks.getPrivacyModelReleases.mockResolvedValue({
        items: [release],
      });
      bridgeMocks.getPrivacyPolicy.mockResolvedValue(running(pinned.id));
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValue({
        items: [pinned, downloaded],
      });
      await renderPolicy();
      await openModels();
      const switchButtons = () =>
        [...document.querySelectorAll("button")].filter(
          (candidate) => candidate.textContent?.trim() === "切换到 v0.2.0",
        );

      expect(container.textContent).toContain("新版本 v0.2.0 已下载");
      expect(container.textContent).not.toContain("有新版本");
      expect(switchButtons()).toHaveLength(1);
      // Only the row of the policy's model offers the switch.
      await act(async () => button("已安装 2").click());
      expect(switchButtons()).toHaveLength(1);

      bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
        running(downloaded.id),
      );
      await act(async () => switchButtons()[0].click());
      await act(async () => button("确认用于策略").click());
      expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
        detector: "local_model",
        local_model_id: downloaded.id,
      });
      expect(switchButtons()).toHaveLength(0);
      expect(container.textContent).not.toContain("新版本 v0.2.0 已下载");
    });
  });

  it("installs a catalog variant and polls its per-installation progress", async () => {
    vi.useFakeTimers();
    bridgeMocks.probePrivacyModel.mockResolvedValueOnce(
      probe({
        repo_id: catalogModel.repo_id,
        requested_revision: revision,
        name: catalogModel.name,
        license: catalogModel.license,
        languages: catalogModel.languages,
        labels: [
          { label: "EMAIL", suggested_kind: "email" },
          { label: "MISC", suggested_kind: null },
        ],
        requires_label_mapping: true,
      }),
    );
    bridgeMocks.installPrivacyModel.mockResolvedValueOnce(installation());
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce(
      readyInstallation(),
    );
    await renderPolicy();
    await openModels();

    await act(async () => {
      button("检查并安装").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.probePrivacyModel).toHaveBeenCalledWith({
      repo_id: catalogModel.repo_id,
      revision,
    });
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      "标签映射",
    );
    expect(button("确认安装").disabled).toBe(true);
    await chooseOption('[aria-label="MISC 标签映射"]', "忽略此标签");
    await Promise.all([settleClosedLayer(), vi.advanceTimersByTimeAsync(0)]);
    expect(button("确认安装").disabled).toBe(false);

    await act(async () => {
      button("确认安装").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith({
      repo_id: catalogModel.repo_id,
      revision,
      variant_id: "cpu_int8",
      label_mapping: { EMAIL: "email", MISC: null },
    });
    expect(container.textContent).toContain("25%");
    expect(button("取消")).toBeTruthy();
    expect(button("内置").getAttribute("aria-selected")).toBe("true");
    expect(button("已安装 0")).toBeTruthy();
    expect(
      container.querySelector(
        `article[aria-label="${catalogModel.name}"] [role="progressbar"]`,
      ),
    ).not.toBeNull();
    await Promise.all([settleClosedLayer(), vi.advanceTimersByTimeAsync(0)]);
    await act(async () => button("已安装 0").click());
    expect(container.textContent).toContain("尚未安装本地模型");
    expect(container.querySelector('[role="progressbar"]')).toBeNull();
    await act(async () => button("内置").click());

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );
    expect(container.textContent).toContain("已就绪");
    expect(container.textContent).toContain("社区");
    expect(container.textContent).toContain(catalogModel.license);
    expect(button("用于策略")).toBeTruthy();
    expect(button("内置").getAttribute("aria-selected")).toBe("true");
    expect(button("已安装 1")).toBeTruthy();
  });

  it("keeps downloads for other variants and revisions on their model card", async () => {
    const int4 = {
      ...catalogModel.variants[0],
      id: "cpu_int4",
      name: "CPU INT4",
      recommended: false,
    };
    const other = installation({
      id: customInstallationID,
      revision: "2".repeat(40),
      variant_id: int4.id,
      variant_name: int4.name,
      status: "paused",
      bytes_downloaded: 90_000_000,
    });
    bridgeMocks.getPrivacyModelCatalog.mockResolvedValueOnce({
      items: [{ ...catalogModel, variants: [...catalogModel.variants, int4] }],
    });
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation(), other],
    });
    bridgeMocks.resumePrivacyModelInstallation.mockResolvedValueOnce({
      ...other,
      status: "downloading",
    });
    await renderPolicy();
    await openModels();

    expect(button("已安装 0")).toBeTruthy();
    expect(container.querySelectorAll("article")).toHaveLength(1);
    expect(container.querySelectorAll('[role="progressbar"]')).toHaveLength(2);
    expect(container.textContent).toContain("CPU INT4 · 版本 22222222");
    await chooseOption(
      `[aria-label="${catalogModel.name} 模型版本"]`,
      "CPU INT4",
    );
    await settleClosedLayer();
    expect(container.querySelectorAll('[role="progressbar"]')).toHaveLength(2);
    expect(button("检查并安装")).toBeTruthy();
    await act(async () => button("继续下载").click());
    expect(bridgeMocks.resumePrivacyModelInstallation).toHaveBeenCalledWith(
      other.id,
    );
    expect(container.querySelectorAll('[role="progressbar"]')).toHaveLength(2);
  });

  it("keeps an unfinished model accessible if it leaves the catalog", async () => {
    bridgeMocks.getPrivacyModelCatalog.mockResolvedValueOnce({ items: [] });
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation({ status: "error", error: "download_failed" })],
    });
    bridgeMocks.resumePrivacyModelInstallation.mockResolvedValueOnce(
      installation(),
    );
    await renderPolicy();
    await openModels();

    expect(button("已安装 0")).toBeTruthy();
    expect(container.textContent).toContain("下载失败");
    await act(async () => button("重试").click());
    expect(bridgeMocks.resumePrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );
    expect(button("暂停下载")).toBeTruthy();
  });

  it("pauses without losing progress, ignores a stale poll, and resumes polling", async () => {
    vi.useFakeTimers();
    const stalePoll = deferred<PrivacyModelInstallation>();
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation()],
    });
    bridgeMocks.getPrivacyModelInstallation.mockReturnValueOnce(
      stalePoll.promise,
    );
    bridgeMocks.pausePrivacyModelInstallation.mockResolvedValueOnce(
      installation({ status: "paused" }),
    );
    bridgeMocks.resumePrivacyModelInstallation.mockResolvedValueOnce(
      installation(),
    );
    await renderPolicy();
    await openModels();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
    });
    await act(async () => button("暂停下载").click());
    expect(bridgeMocks.pausePrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );
    expect(container.textContent).toContain("已暂停");
    expect(
      container
        .querySelector('[role="progressbar"]')
        ?.getAttribute("aria-valuenow"),
    ).toBe("25");
    await act(async () =>
      stalePoll.resolve(installation({ bytes_downloaded: 90_000_000 })),
    );
    expect(button("继续下载")).toBeTruthy();
    expect(
      container
        .querySelector('[role="progressbar"]')
        ?.getAttribute("aria-valuenow"),
    ).toBe("25");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1800);
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledTimes(1);
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce(
      readyInstallation(),
    );
    await act(async () => button("继续下载").click());
    expect(bridgeMocks.resumePrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );
    expect(button("暂停下载")).toBeTruthy();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
    });
    expect(container.textContent).toContain("已就绪");
    expect(bridgeMocks.cancelPrivacyModelInstallation).not.toHaveBeenCalled();
  });

  it("keeps a paused installation and reports a failed resume", async () => {
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation({ status: "paused" })],
    });
    bridgeMocks.resumePrivacyModelInstallation.mockRejectedValueOnce(
      new Error("网络暂不可用"),
    );
    await renderPolicy();
    await openModels();
    await act(async () => button("继续下载").click());
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      "继续下载失败",
    );
    expect(container.textContent).toContain("已暂停");
    expect(button("继续下载").disabled).toBe(false);
  });

  it("does not restore a cancelled installation from an older poll", async () => {
    vi.useFakeTimers();
    const stalePoll = deferred<PrivacyModelInstallation>();
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation()],
    });
    bridgeMocks.getPrivacyModelInstallation.mockReturnValueOnce(
      stalePoll.promise,
    );
    bridgeMocks.cancelPrivacyModelInstallation.mockResolvedValueOnce(undefined);
    await renderPolicy();
    await openModels();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );

    await act(async () => {
      button("取消").click();
      await Promise.resolve();
    });
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("取消模型下载");
    expect(bridgeMocks.cancelPrivacyModelInstallation).not.toHaveBeenCalled();
    await act(async () => {
      button("确认取消下载").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.cancelPrivacyModelInstallation).toHaveBeenCalledWith(
      catalogInstallationID,
    );
    expect(button("检查并安装")).toBeTruthy();

    await act(async () => {
      stalePoll.resolve(
        installation({
          bytes_downloaded: 90_000_000,
        }),
      );
      await Promise.resolve();
    });
    expect(button("检查并安装")).toBeTruthy();
    expect(
      container.querySelector(`[aria-label="${catalogModel.name} 下载进度"]`),
    ).toBeNull();
  });

  it("continues polling after a transient progress request failure", async () => {
    vi.useFakeTimers();
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [installation()],
    });
    bridgeMocks.getPrivacyModelInstallation
      .mockRejectedValueOnce(new Error("temporary unavailable"))
      .mockResolvedValueOnce(readyInstallation());
    await renderPolicy();
    await openModels();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      "无法刷新模型下载进度",
    );
    expect(container.textContent).not.toContain("temporary unavailable");
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledTimes(2);
    expect(container.textContent).toContain("已就绪");
  });

  it("explains invalid custom model input without blaming the app", async () => {
    await renderPolicy();
    await openModels();
    await act(async () => button("自定义").click());
    await setInput('[aria-label="Hugging Face 仓库"]', "invalid-repo");
    await act(async () => button("检查兼容性").click());
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      "模型地址或版本填写有误",
    );
    expect(bridgeMocks.probePrivacyModel).not.toHaveBeenCalled();
  });

  it("probes a custom model, exposes base-label mapping, and confirms heavy resources", async () => {
    const heavyProbe = probe({
      variants: [
        {
          ...catalogModel.variants[0],
          id: "cpu_fp32",
          name: "CPU FP32",
          bytes_total: 2 * 1024 ** 3,
          estimated_ram_bytes: 4 * 1024 ** 3,
        },
      ],
    });
    bridgeMocks.probePrivacyModel.mockResolvedValueOnce(heavyProbe);
    bridgeMocks.installPrivacyModel.mockResolvedValueOnce(
      installation({
        id: customInstallationID,
        source: "custom",
        catalog_id: null,
        catalog_source: null,
        name: heavyProbe.name,
        license: heavyProbe.license,
        languages: heavyProbe.languages,
        repo_id: heavyProbe.repo_id,
        variant_id: "cpu_fp32",
        variant_name: "CPU FP32",
        quantization: "int8",
        bytes_downloaded: 0,
        bytes_total: 2 * 1024 ** 3,
        estimated_ram_bytes: 4 * 1024 ** 3,
        label_mapping: {
          EMAIL: "email",
          PERSON: "private_person",
          MISC: null,
        },
      }),
    );
    await renderPolicy();
    await openModels();

    await act(async () => button("自定义").click());
    await setInput('[aria-label="Hugging Face 仓库"]', heavyProbe.repo_id);
    await act(async () => {
      button("检查兼容性").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.probePrivacyModel).toHaveBeenCalledWith({
      repo_id: heavyProbe.repo_id,
      revision: "main",
    });
    expect(document.body.textContent).toContain("标签映射");
    expect(
      document.querySelector<HTMLButtonElement>(
        '[aria-label="PERSON 标签映射"]',
      )?.textContent,
    ).toContain("人名");
    expect(
      document.querySelector<HTMLButtonElement>('[aria-label="MISC 标签映射"]')
        ?.textContent,
    ).toContain("请选择");
    expect(button("安装自定义模型").disabled).toBe(true);

    await chooseOption('[aria-label="MISC 标签映射"]', "忽略此标签");
    await act(async () => button("应用映射").click());
    expect(document.querySelector('[role="dialog"]')).toBeNull();
    expect(button("安装自定义模型").disabled).toBe(false);

    await act(async () => {
      button("安装自定义模型").click();
      await Promise.resolve();
    });
    expect(document.body.textContent).toContain("性能较低的设备");
    expect(bridgeMocks.installPrivacyModel).not.toHaveBeenCalled();
    expect(window.confirm).not.toHaveBeenCalled();
    await act(async () => {
      button("继续安装").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith({
      repo_id: heavyProbe.repo_id,
      revision,
      variant_id: "cpu_fp32",
      label_mapping: {
        EMAIL: "email",
        PERSON: "private_person",
        MISC: null,
      },
    });
    expect(container.textContent).toContain("自定义公开仓库");
    expect(container.textContent).toContain(heavyProbe.license);
    expect(button("自定义").getAttribute("aria-selected")).toBe("true");
    expect(button("已安装 0")).toBeTruthy();
    expect(button("暂停下载")).toBeTruthy();
  });

  it("probes an already-mounted ONNX file and reuses the install flow", async () => {
    const localProbe = probe({
      repo_id: "local/model-aaaaaaaaaaaa",
      requested_revision: revision,
      name: "Astr PII Ettin 32M",
    });
    const localInstallation = installation({
      id: customInstallationID,
      source: "local",
      catalog_id: null,
      catalog_source: null,
      name: localProbe.name,
      license: localProbe.license,
      languages: localProbe.languages,
      repo_id: localProbe.repo_id,
      revision: localProbe.revision,
      label_mapping: {
        EMAIL: "email",
        PERSON: "private_person",
        MISC: null,
      },
    });
    bridgeMocks.probeLocalPrivacyModel.mockResolvedValueOnce(localProbe);
    bridgeMocks.installPrivacyModel.mockResolvedValueOnce(localInstallation);
    await renderPolicy();
    await openModels();

    await act(async () => button("本地导入").click());
    expect(container.textContent).toContain("请先在系统中挂载网络共享");
    expect(container.textContent).toContain("smb://");

    await setInput(
      '[aria-label="本地模型路径"]',
      "smb://host/share/model.onnx",
    );
    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.probeLocalPrivacyModel).not.toHaveBeenCalled();
    expect(container.textContent).toContain("本地导入不接收 URI");

    await setInput(
      '[aria-label="本地模型路径"]',
      "  /Volumes/models/astr-pii-ettin/model_int8.onnx  ",
    );
    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.probeLocalPrivacyModel).toHaveBeenCalledWith({
      path: "/Volumes/models/astr-pii-ettin/model_int8.onnx",
    });
    expect(container.textContent).toContain(localProbe.name);
    expect(container.textContent).toContain("已检查此路径");
    expect(container.textContent).not.toContain(
      "/Volumes/models/astr-pii-ettin/model_int8.onnx ·",
    );
    expect(
      document.querySelector<HTMLButtonElement>('[aria-label="MISC 标签映射"]')
        ?.textContent,
    ).toContain("请选择");

    await chooseOption('[aria-label="MISC 标签映射"]', "忽略此标签");
    await act(async () => button("应用映射").click());
    await act(async () => {
      button("导入本地模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.installPrivacyModel).toHaveBeenCalledWith({
      repo_id: localProbe.repo_id,
      revision: localProbe.revision,
      variant_id: catalogModel.variants[0].id,
      label_mapping: {
        EMAIL: "email",
        PERSON: "private_person",
        MISC: null,
      },
    });
    expect(container.textContent).toContain("本地导入");
    expect(container.textContent).toContain("导入中");
    expect(button("本地导入").getAttribute("aria-selected")).toBe("true");
    expect(button("已安装 0")).toBeTruthy();
    expect(
      container.querySelector('article [role="progressbar"]'),
    ).not.toBeNull();
    expect(window.confirm).not.toHaveBeenCalled();
  });

  it.each([
    ["integrity_failed", "模型文件校验未通过，请删除后重新下载或导入"],
    ["download_failed", "模型导入失败。请检查本地文件和读取权限"],
  ] as const)(
    "explains failed local imports without a remote retry: %s",
    async (error, message) => {
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [
          installation({
            source: "local",
            catalog_id: null,
            catalog_source: null,
            status: "error",
            error,
            bytes_downloaded: 0,
            installed_at: null,
          }),
        ],
      });
      await renderPolicy();
      await openModels();

      await act(async () => button("本地导入").click());
      expect(container.textContent).toContain("本地导入");
      expect(container.textContent).toContain(message);
      expect(
        [...container.querySelectorAll("button")].some(
          (candidate) => candidate.textContent?.trim() === "重试",
        ),
      ).toBe(false);
    },
  );

  it("locks the custom repository identity while a probe is in flight", async () => {
    const pending = deferred<PrivacyModelProbe>();
    bridgeMocks.probePrivacyModel.mockReturnValueOnce(pending.promise);
    await renderPolicy();
    await openModels();

    await act(async () => button("自定义").click());
    await setInput(
      '[aria-label="Hugging Face 仓库"]',
      "example/privacy-filter",
    );
    await act(async () => {
      button("检查兼容性").click();
      await Promise.resolve();
    });

    expect(
      container.querySelector<HTMLInputElement>(
        '[aria-label="Hugging Face 仓库"]',
      )?.disabled,
    ).toBe(true);
    expect(
      container.querySelector<HTMLInputElement>('[aria-label="模型 Revision"]')
        ?.disabled,
    ).toBe(true);

    await act(async () => {
      pending.resolve(probe());
      await Promise.resolve();
    });
    expect(
      container.querySelector<HTMLInputElement>(
        '[aria-label="Hugging Face 仓库"]',
      )?.disabled,
    ).toBe(false);
  });

  it("keeps a selected model undeletable and ignores old Core-session results", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        detector: "local_model",
        local_model_id: catalogInstallationID,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [readyInstallation()],
    });
    await renderPolicy();
    await openModels();
    await act(async () => button("已安装 1").click());
    expect(button("当前模型").disabled).toBe(true);
    expect(button("删除").disabled).toBe(true);

    const oldPolicy = deferred<PrivacyPolicyRecord>();
    bridgeMocks.getPrivacyPolicy
      .mockReturnValueOnce(oldPolicy.promise)
      .mockResolvedValueOnce(policyRecord({ request_action: "block" }));
    bridgeMocks.getPrivacyModelCatalog
      .mockResolvedValueOnce({ items: [catalogModel] })
      .mockResolvedValueOnce({ items: [catalogModel] });
    bridgeMocks.listPrivacyModelInstallations
      .mockResolvedValueOnce({ items: [] })
      .mockResolvedValueOnce({ items: [] });

    await act(async () => {
      root.render(<SafetyPolicy coreSessionKey="session-old" isReady />);
      await Promise.resolve();
    });
    await renderPolicy("session-new");
    expect(
      container.querySelector<HTMLButtonElement>("#privacy-request-action")
        ?.textContent,
    ).toContain("阻止请求");

    await act(async () => {
      oldPolicy.resolve(policyRecord({ request_action: "warn" }));
      await Promise.resolve();
    });
    expect(
      container.querySelector<HTMLButtonElement>("#privacy-request-action")
        ?.textContent,
    ).toContain("阻止请求");
  });

  it.each([false, true])(
    "selects an installed model from detection without changing enabled=%s",
    async (enabled) => {
      const ready = readyInstallation();
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({ enabled }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [
          ready,
          installation({ id: customInstallationID, name: "Downloading model" }),
        ],
      });
      bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled,
          detector: "local_model",
          local_model_id: ready.id,
        }),
      );
      await renderPolicy();

      const trigger = container.querySelector<HTMLButtonElement>(
        "#privacy-detector-local-model",
      )!;
      expect(trigger.disabled).toBe(false);
      await act(async () => trigger.click());
      const dialog = document.querySelector('[role="dialog"]')!;
      expect(dialog.textContent).toContain("选择已安装模型");
      expect(dialog.textContent).not.toContain("Downloading model");
      expect(trigger.getAttribute("aria-checked")).toBe("false");
      expect(button("使用所选模型").disabled).toBe(true);
      await act(async () => {
        dialog
          .querySelector<HTMLLabelElement>(
            `label[for="privacy-model-choice-${ready.id}"]`,
          )!
          .click();
      });
      expect(dialog.textContent).toContain("预计内存");
      expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

      await act(async () => button("使用所选模型").click());
      expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
        etag,
        {
          detector: "local_model",
          local_model_id: ready.id,
        },
      );
      expect(document.querySelector('[role="dialog"]')).toBeNull();
      expect(document.querySelector('[role="alertdialog"]')).toBeNull();
      expect(trigger.getAttribute("aria-checked")).toBe("true");
      expect(trigger.closest("label")?.textContent).toContain(ready.name);
    },
  );

  it("reopens the selected local detector to change models and leaves it unchanged on cancel", async () => {
    const ready = readyInstallation();
    const another = {
      ...ready,
      id: customInstallationID,
      name: "Another model",
    };
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ detector: "local_model", local_model_id: ready.id }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready, another],
    });
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ detector: "local_model", local_model_id: another.id }),
    );
    await renderPolicy();
    const trigger = container.querySelector<HTMLButtonElement>(
      "#privacy-detector-local-model",
    )!;
    await act(async () => trigger.click());
    expect(
      document
        .querySelector(`#privacy-model-choice-${ready.id}`)
        ?.getAttribute("aria-checked"),
    ).toBe("true");
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(
          `#privacy-model-choice-${another.id}`,
        )!
        .click(),
    );
    await act(async () => button("取消").click());
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(trigger.closest("label")?.textContent).toContain(ready.name);
    await settleClosedLayer();
    expect(document.activeElement?.id).toBe(trigger.id);

    await act(async () => trigger.click());
    expect(
      document
        .querySelector(`#privacy-model-choice-${ready.id}`)
        ?.getAttribute("aria-checked"),
    ).toBe("true");
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(
          `#privacy-model-choice-${another.id}`,
        )!
        .click(),
    );
    await act(async () => button("使用所选模型").click());
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      detector: "local_model",
      local_model_id: another.id,
    });
    expect(trigger.closest("label")?.textContent).toContain(another.name);
  });

  it("keeps a failed model switch in the picker for retry", async () => {
    const ready = readyInstallation();
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    bridgeMocks.updatePrivacyPolicy.mockRejectedValueOnce(
      new Error("Could not save model"),
    );
    await renderPolicy();
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>("#privacy-detector-local-model")!
        .click(),
    );
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(`#privacy-model-choice-${ready.id}`)!
        .click(),
    );
    await act(async () => button("使用所选模型").click());
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      "Could not save model",
    );
    expect(
      container
        .querySelector("#privacy-detector-regex")
        ?.getAttribute("aria-checked"),
    ).toBe("true");
    expect(button("使用所选模型").disabled).toBe(false);
  });

  it("opens the picker without installed models and links to the model library", async () => {
    await renderPolicy();
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>("#privacy-detector-local-model")!
        .click(),
    );
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(dialog.textContent).toContain("暂无可用的已安装模型");
    expect(button("使用所选模型").disabled).toBe(true);
    await act(async () => {
      [...dialog.querySelectorAll("button")]
        .find((item) => item.textContent === "去模型库")!
        .click();
    });
    expect(document.querySelector('[role="dialog"]')).toBeNull();
    expect(button("模型").getAttribute("data-state")).toBe("active");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
  });

  it("confirms resource use before activating a local model", async () => {
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: ready.id,
      }),
    );
    await renderPolicy();
    await openModels();

    await act(async () => button("已安装 1").click());
    await act(async () => {
      button("用于策略").click();
      await Promise.resolve();
    });

    const dialog = document.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain("确认使用本地模型");
    expect(dialog?.textContent).toContain("预计内存");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

    await act(async () => {
      button("确认用于策略").click();
      await Promise.resolve();
    });
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      detector: "local_model",
      local_model_id: ready.id,
    });
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "安全策略已保存，新请求立即生效。",
    );
  });

  it("notes the Core ML compile on enable and the macOS 26 requirement on local import", async () => {
    const coreMLVariant = {
      id: "coreml_fp16_gpu",
      name: "Core ML FP16 · GPU",
      quantization: "f16",
      bytes_total: 74_000_000,
      estimated_ram_bytes: 370_000_000,
      recommended: false,
      supported: true,
      unsupported_reason: null,
    } as const;
    const localProbe = probe({
      repo_id: "local/model-aaaaaaaaaaaa",
      requested_revision: revision,
      name: "Guard FP16",
      variants: [coreMLVariant, catalogModel.variants[0]],
    });
    const hint = "开始使用 Core ML 版本时，AstrLink 会立即为这台 Mac 编译模型";
    bridgeMocks.probeLocalPrivacyModel
      .mockResolvedValueOnce(localProbe)
      .mockResolvedValueOnce({
        ...localProbe,
        variants: [
          {
            ...coreMLVariant,
            supported: false,
            unsupported_reason: "requires_macos_26",
          },
          catalogModel.variants[0],
        ],
      });
    await renderPolicy();
    await openModels();
    await act(async () => button("本地导入").click());
    await setInput(
      '[aria-label="本地模型路径"]',
      "/Volumes/models/guard/model_fp16_static512.onnx",
    );
    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(container.textContent).toContain(localProbe.name);
    expect(container.textContent).toContain(hint);

    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.probeLocalPrivacyModel).toHaveBeenCalledTimes(2);
    expect(container.textContent).not.toContain(hint);
    const trigger = document.querySelector<HTMLButtonElement>(
      '[aria-label="本地模型版本"]',
    )!;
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
    const options = [
      ...document.querySelectorAll<HTMLElement>('[role="option"]'),
    ];
    const coreMLOption = options.find((option) =>
      option.textContent?.startsWith("Core ML FP16 · GPU"),
    );
    expect(coreMLOption?.textContent).toBe(
      "Core ML FP16 · GPU（推荐） · 需要 macOS 26 或更高版本",
    );
    expect(coreMLOption?.getAttribute("aria-disabled")).toBe("true");
  });

  it("names Core ML variants in the user's language and keeps unknown names", async () => {
    const variant = (id: string, name: string) =>
      ({
        id,
        name,
        quantization: "f16",
        bytes_total: 74_000_000,
        estimated_ram_bytes: 370_000_000,
        recommended: false,
        supported: true,
        unsupported_reason: null,
      }) as const;
    bridgeMocks.probeLocalPrivacyModel.mockResolvedValueOnce(
      probe({
        repo_id: "local/model-aaaaaaaaaaaa",
        requested_revision: revision,
        name: "AstrLink Guard · 1a2b3c4d",
        variants: [
          variant("coreml_fp16_gpu", "Core ML FP16 · GPU"),
          variant("coreml_fp16_ane", "Core ML FP16 · Neural Engine"),
          variant("coreml_fp16_gpu_mobile", "Core ML FP16 · GPU mobile"),
        ],
      }),
    );
    // An install from before "All units" was withdrawn keeps its own name.
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [
        {
          ...readyInstallation(),
          id: customInstallationID,
          variant_id: "coreml_fp16_all",
          variant_name: "Core ML FP16 · All units",
          quantization: "f16",
        },
      ],
    });
    await renderPolicy();
    await openModels();
    await act(async () => button("已安装 1").click());
    expect(container.textContent).toContain("Core ML FP16 · 全部计算单元");
    expect(container.textContent).not.toContain("All units");

    await act(async () => button("本地导入").click());
    await setInput(
      '[aria-label="本地模型路径"]',
      "/Volumes/models/guard/model_fp16_static512.onnx",
    );
    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(container.textContent).toContain("AstrLink Guard · 1a2b3c4d");
    const trigger = document.querySelector<HTMLButtonElement>(
      '[aria-label="本地模型版本"]',
    )!;
    expect(trigger.textContent).toContain("Core ML FP16 · GPU（推荐）");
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
    expect(
      [...document.querySelectorAll<HTMLElement>('[role="option"]')].map(
        (option) => option.textContent,
      ),
    ).toEqual([
      "Core ML FP16 · GPU（推荐）",
      "Core ML FP16 · 神经网络引擎（较慢）",
      "Core ML FP16 · GPU mobile",
    ]);
  });

  it("notes the Core ML compile on enable when a Core ML model is chosen for the policy", async () => {
    const cpu = readyInstallation();
    const coreML = {
      ...cpu,
      id: customInstallationID,
      name: "Guard FP16",
      variant_id: "coreml_fp16_gpu",
      variant_name: "Core ML FP16 · GPU",
      quantization: "f16",
    };
    const hint = "开始使用 Core ML 版本时，AstrLink 会立即为这台 Mac 编译模型";
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: cpu.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [cpu, coreML],
    });
    await renderPolicy();
    const trigger = container.querySelector<HTMLButtonElement>(
      "#privacy-detector-local-model",
    )!;
    await act(async () => trigger.click());
    const picker = () =>
      document.querySelector('[role="dialog"]')?.textContent ?? "";
    expect(picker()).toContain("确认后会立即更新全局策略");
    expect(picker()).not.toContain(hint);
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(`#privacy-model-choice-${coreML.id}`)!
        .click(),
    );
    expect(picker()).toContain(hint);
    await act(async () => button("取消").click());
    await settleClosedLayer();

    await openModels();
    await act(async () => button("已安装 2").click());
    const useButtons = [...container.querySelectorAll("button")].filter(
      (candidate) => candidate.textContent?.trim() === "用于策略",
    );
    expect(useButtons).toHaveLength(1);
    await act(async () => {
      useButtons[0].click();
      await Promise.resolve();
    });
    const dialog = document.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain("确认使用本地模型");
    expect(dialog?.textContent).toContain(hint);
  });

  function coreMLInstallation(
    overrides: Partial<PrivacyModelInstallation> = {},
  ): PrivacyModelInstallation {
    return {
      ...readyInstallation(),
      id: customInstallationID,
      name: "Guard FP16",
      variant_id: "coreml_fp16_gpu",
      variant_name: "Core ML FP16 · GPU",
      quantization: "f16",
      ...overrides,
    };
  }

  it("shows a spinner while the policy's Core ML model compiles, then that it is ready", async () => {
    vi.useFakeTimers();
    const coreML = coreMLInstallation({
      preparation: { state: "preparing", fallback: "local_model" },
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: coreML.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [coreML],
    });
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce({
      ...coreML,
      preparation: { state: "ready", fallback: null },
    });
    await renderPolicy();

    const notice = () =>
      container.querySelector('[data-testid="model-preparation"]');
    expect(
      notice()?.querySelector('[role="status"][aria-busy="true"]'),
    ).not.toBeNull();
    expect(notice()?.textContent).toContain(
      "正在为这台 Mac 编译模型，首次约需 15–25 秒…",
    );
    expect(notice()?.textContent).toContain(
      "就绪之前，之前的本地模型会继续检查请求。",
    );
    expect(container.textContent).toContain("正在准备本地模型…");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledWith(
      coreML.id,
    );
    expect(notice()?.textContent).toBe("已为这台 Mac 编译完成，可以使用。");
    expect(notice()?.getAttribute("role")).toBe("status");
    expect(container.textContent).not.toContain("正在准备本地模型…");

    // Polling stops once the model is ready.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1800);
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledTimes(1);
  });

  it("explains a failed Core ML preparation and retries it", async () => {
    const coreML = coreMLInstallation({
      preparation: { state: "failed", fallback: null },
    });
    const record = policyRecord({
      enabled: true,
      detector: "local_model",
      local_model_id: coreML.id,
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(record);
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [coreML],
    });
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(record);
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce({
      ...coreML,
      preparation: { state: "preparing", fallback: null },
    });
    await renderPolicy();

    const notice = () =>
      container.querySelector('[data-testid="model-preparation"]');
    expect(notice()?.getAttribute("role")).toBe("alert");
    expect(notice()?.textContent).toBe(
      "这个模型没能在这台 Mac 上准备好。在模型可用或你改选其他模型之前，请求会被拦截。重试",
    );

    await act(async () => {
      button("重试").click();
      await Promise.resolve();
    });
    await flush();
    await flush();
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      local_model_id: coreML.id,
    });
    expect(bridgeMocks.getPrivacyModelInstallation).toHaveBeenCalledWith(
      coreML.id,
    );
    expect(notice()?.textContent).toContain("就绪之前，请求会先等待。");
  });

  it("keeps the previous model while a newly chosen Core ML model compiles", async () => {
    const cpu = { ...readyInstallation(), preparation: null };
    const coreML = coreMLInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: cpu.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [cpu, coreML],
    });
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.updatePrivacyPolicy.mockReturnValueOnce(pending.promise);
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce({
      ...coreML,
      preparation: { state: "preparing", fallback: "local_model" },
    });
    await renderPolicy();
    expect(
      container.querySelector('[data-testid="model-preparation"]'),
    ).toBeNull();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>("#privacy-detector-local-model")!
        .click(),
    );
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(`#privacy-model-choice-${coreML.id}`)!
        .click(),
    );
    await act(async () => {
      button("使用所选模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      detector: "local_model",
      local_model_id: coreML.id,
    });
    // Core keeps the previous model, so nothing is being closed.
    expect(
      container.querySelector('[data-testid="privacy-model-unloading"]'),
    ).toBeNull();

    await act(async () => {
      pending.resolve(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: coreML.id,
        }),
      );
      await Promise.resolve();
    });
    await flush();
    await flush();
    const notice = container.querySelector('[data-testid="model-preparation"]');
    expect(notice?.textContent).toContain(
      "正在为这台 Mac 编译模型，首次约需 15–25 秒…",
    );
    expect(notice?.textContent).toContain(
      "就绪之前，之前的本地模型会继续检查请求。",
    );
  });

  it("names the DirectML variant and notes the GPU load on local import", async () => {
    const directMLVariant = {
      id: "directml_fp16_gpu",
      name: "DirectML FP16 · GPU",
      quantization: "f16",
      bytes_total: 74_000_000,
      estimated_ram_bytes: 370_000_000,
      recommended: false,
      supported: true,
      unsupported_reason: null,
    } as const;
    const localProbe = probe({
      repo_id: "local/model-aaaaaaaaaaaa",
      requested_revision: revision,
      name: "Guard FP16",
      variants: [directMLVariant, catalogModel.variants[0]],
    });
    bridgeMocks.probeLocalPrivacyModel.mockResolvedValueOnce(localProbe);
    await renderPolicy();
    await openModels();
    await act(async () => button("本地导入").click());
    await setInput(
      '[aria-label="本地模型路径"]',
      "C:\\models\\guard\\model_fp16_static512.onnx",
    );
    await act(async () => {
      button("检查本地模型").click();
      await Promise.resolve();
    });
    expect(container.textContent).toContain(
      "开始使用 DirectML 版本时，AstrLink 会立即把模型加载到显卡上并显示进度，一般几秒钟就能完成。",
    );
    expect(container.textContent).not.toContain("Core ML");
    const trigger = document.querySelector<HTMLButtonElement>(
      '[aria-label="本地模型版本"]',
    )!;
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
    const options = [
      ...document.querySelectorAll<HTMLElement>('[role="option"]'),
    ].map((option) => option.textContent);
    expect(options).toContain("DirectML FP16 · GPU");
  });

  function directMLInstallation(
    overrides: Partial<PrivacyModelInstallation> = {},
  ): PrivacyModelInstallation {
    return {
      ...readyInstallation(),
      id: customInstallationID,
      name: "Guard FP16",
      variant_id: "directml_fp16_gpu",
      variant_name: "DirectML FP16 · GPU",
      quantization: "f16",
      ...overrides,
    };
  }

  it("notes the GPU load when a DirectML model is chosen for the policy", async () => {
    const cpu = readyInstallation();
    const directML = directMLInstallation();
    const hint = "开始使用 DirectML 版本时，AstrLink 会立即把模型加载到显卡上";
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: cpu.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [cpu, directML],
    });
    await renderPolicy();
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>("#privacy-detector-local-model")!
        .click(),
    );
    const picker = () =>
      document.querySelector('[role="dialog"]')?.textContent ?? "";
    expect(picker()).not.toContain(hint);
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(
          `#privacy-model-choice-${directML.id}`,
        )!
        .click(),
    );
    expect(picker()).toContain(hint);
    expect(picker()).not.toContain("Core ML");
    await act(async () => button("取消").click());
    await settleClosedLayer();

    await openModels();
    await act(async () => button("已安装 2").click());
    const useButton = [...container.querySelectorAll("button")].find(
      (candidate) => candidate.textContent?.trim() === "用于策略",
    )!;
    await act(async () => {
      useButton.click();
      await Promise.resolve();
    });
    const dialog = document.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain(hint);
  });

  it("shows a spinner while the policy's DirectML model loads onto the GPU, then that it is ready", async () => {
    vi.useFakeTimers();
    const directML = directMLInstallation({
      preparation: { state: "preparing", fallback: "regex" },
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: directML.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [directML],
    });
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce({
      ...directML,
      preparation: { state: "ready", fallback: null },
    });
    await renderPolicy();

    const notice = () =>
      container.querySelector('[data-testid="model-preparation"]');
    expect(
      notice()?.querySelector('[role="status"][aria-busy="true"]'),
    ).not.toBeNull();
    expect(notice()?.textContent).toContain("正在显卡上加载模型…");
    expect(notice()?.textContent).toContain(
      "就绪之前，正则规则会继续检查请求。",
    );
    expect(notice()?.textContent).not.toContain("Mac");
    expect(container.textContent).toContain("正在准备本地模型…");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(900);
      await Promise.resolve();
    });
    expect(notice()?.textContent).toBe("已加载到显卡上，可以使用。");
    expect(container.textContent).not.toContain("正在准备本地模型…");
  });

  it("explains a failed DirectML preparation without mentioning the Mac", async () => {
    const directML = directMLInstallation({
      preparation: { state: "failed", fallback: "local_model" },
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: directML.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [directML],
    });
    await renderPolicy();

    const notice = container.querySelector('[data-testid="model-preparation"]');
    expect(notice?.getAttribute("role")).toBe("alert");
    expect(notice?.textContent).toBe(
      "这个模型没能加载到显卡上。之前的本地模型会继续检查请求。重试",
    );
  });

  it("keeps the previous model while a newly chosen DirectML model loads", async () => {
    const cpu = { ...readyInstallation(), preparation: null };
    const directML = directMLInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: cpu.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [cpu, directML],
    });
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.updatePrivacyPolicy.mockReturnValueOnce(pending.promise);
    bridgeMocks.getPrivacyModelInstallation.mockResolvedValueOnce({
      ...directML,
      preparation: { state: "preparing", fallback: "local_model" },
    });
    await renderPolicy();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>("#privacy-detector-local-model")!
        .click(),
    );
    await act(async () =>
      document
        .querySelector<HTMLButtonElement>(
          `#privacy-model-choice-${directML.id}`,
        )!
        .click(),
    );
    await act(async () => {
      button("使用所选模型").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      detector: "local_model",
      local_model_id: directML.id,
    });
    // Core keeps the previous model, so nothing is being closed.
    expect(
      container.querySelector('[data-testid="privacy-model-unloading"]'),
    ).toBeNull();

    await act(async () => {
      pending.resolve(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: directML.id,
        }),
      );
      await Promise.resolve();
    });
    await flush();
    await flush();
    const notice = container.querySelector('[data-testid="model-preparation"]');
    expect(notice?.textContent).toContain("正在显卡上加载模型…");
    expect(notice?.textContent).toContain(
      "就绪之前，之前的本地模型会继续检查请求。",
    );
  });

  it("shows an in-app confirmation and feedback when deleting a model", async () => {
    const ready = readyInstallation();
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    bridgeMocks.deletePrivacyModelInstallation.mockResolvedValueOnce(undefined);
    await renderPolicy();
    await openModels();

    await act(async () => button("已安装 1").click());
    await act(async () => {
      button("删除").click();
      await Promise.resolve();
    });

    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("删除本地模型");
    expect(bridgeMocks.deletePrivacyModelInstallation).not.toHaveBeenCalled();

    await act(async () => {
      button("确认删除").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.deletePrivacyModelInstallation).toHaveBeenCalledWith(
      ready.id,
    );
    expect(notifyMocks.success).toHaveBeenCalledWith("本地模型已删除。");
    expect(container.textContent).toContain("尚未安装本地模型");
  });

  it("keeps an enabled policy unchanged when model activation is cancelled", async () => {
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    await renderPolicy();
    await openModels();

    await act(async () => button("已安装 1").click());
    await act(async () => button("用于策略").click());
    await act(async () => button("返回").click());

    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(
      container
        .querySelector<HTMLButtonElement>('[role="radio"][aria-label="Regex"]')
        ?.getAttribute("aria-checked"),
    ).toBe("true");
  });

  it("patches response restore independently of request action", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ response_restore: false }),
    );
    await renderPolicy();

    const toggle = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="响应还原占位符"]',
    );
    expect(toggle?.getAttribute("aria-checked")).toBe("true");

    await act(async () => {
      toggle?.click();
      await Promise.resolve();
    });
    await flush();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      response_restore: false,
    });
    expect(
      container
        .querySelector<HTMLButtonElement>(
          '[role="switch"][aria-label="响应还原占位符"]',
        )
        ?.getAttribute("aria-checked"),
    ).toBe("false");
  });

  // The whole kind_rules list is sent because a patch replaces it rather than
  // merging, so a partial list would silently reset the omitted kinds.
  it("patches the whole kind rule list when one kind is toggled", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(policyRecord());
    await renderPolicy();
    await openPolicySection("脱敏规则");

    const toggle = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="脱敏URL"]',
    );
    expect(toggle?.getAttribute("aria-checked")).toBe("false");

    await act(async () => {
      toggle?.click();
      await Promise.resolve();
    });
    await flush();

    const expected = defaultPrivacyKindRules().map((rule) =>
      rule.kind === "url" ? { ...rule, enabled: true } : rule,
    );
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      kind_rules: expected,
    });
  });

  it("chooses per kind which warnings notify under warn and continue", async () => {
    // Emails are off by default; this user turned them on.
    const withEmail = defaultPrivacyKindRules().map((rule) =>
      rule.kind === "email" ? { ...rule, enabled: true } : rule,
    );
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ request_action: "warn", kind_rules: withEmail }),
    );
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ request_action: "warn", kind_rules: withEmail }),
    );
    await renderPolicy();
    expect(container.textContent).toContain("把不需要通知的类型设为「仅记录」");
    await openPolicySection("脱敏规则");

    expect(sectionButton("逐类型检测与通知", "重置此组设置").disabled).toBe(
      false,
    );
    expect(
      container.querySelector('[aria-label="邮箱 占位符形态"]'),
    ).toBeNull();
    expect(
      container
        .querySelector('[role="switch"][aria-label="检测邮箱"]')
        ?.getAttribute("aria-checked"),
    ).toBe("true");
    // A kind that is not detected has nothing to notify about.
    expect(
      container
        .querySelector('[aria-label="URL 通知方式"]')
        ?.getAttribute("data-disabled"),
    ).not.toBeNull();

    await chooseOption('[aria-label="邮箱 通知方式"]', "仅记录");
    await flush();
    await settleClosedLayer();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      kind_rules: withEmail.map((rule) =>
        rule.kind === "email" ? { ...rule, notify: false } : rule,
      ),
    });
  });

  function sectionButton(heading: string, label: string): HTMLButtonElement {
    const panel = [
      ...container.querySelectorAll<HTMLElement>('[data-slot="panel"]'),
    ].find(
      (candidate) => candidate.querySelector("h2")?.textContent === heading,
    );
    const match = panel?.querySelector<HTMLButtonElement>(
      `button[aria-label="${label}"]`,
    );
    if (!match) throw new Error(`Missing ${label} in ${heading}`);
    return match;
  }

  it("restores per-kind redaction defaults only after confirmation", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        kind_rules: defaultPrivacyKindRules().map((rule) =>
          rule.kind === "url" ? { ...rule, enabled: true } : rule,
        ),
      }),
    );
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(policyRecord());
    await renderPolicy();
    await openPolicySection("脱敏规则");

    await act(async () => sectionButton("逐类型脱敏", "重置此组设置").click());
    const dialog = document.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain("将逐类型脱敏恢复默认？");
    expect(dialog?.textContent).toContain("默认只开启常见密钥，其他类型关闭");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

    await act(async () => button("恢复默认").click());
    await flush();
    await settleClosedLayer();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      kind_rules: defaultPrivacyKindRules(),
    });
    expect(sectionButton("逐类型脱敏", "重置此组设置").disabled).toBe(true);
  });

  it("restores request and response defaults and leaves them on cancel", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        placeholder_notice: false,
        skip_tool_declarations: true,
        inspect_additional_tools: true,
      }),
    );
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(policyRecord());
    await renderPolicy();

    await act(async () => sectionButton("请求与响应", "重置此组设置").click());
    const rows = [...document.querySelectorAll('[role="alertdialog"] li')].map(
      (row) => row.textContent,
    );
    expect(rows).toEqual([
      "响应还原占位符开启",
      "还原工具调用参数开启",
      "注入占位符约定说明开启",
      "跳过函数调用检查关闭",
      "跳过 additional_tools 检查开启",
    ]);
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

    await act(async () => sectionButton("请求与响应", "重置此组设置").click());
    await act(async () => button("恢复默认").click());
    await flush();
    await settleClosedLayer();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      response_restore: true,
      restore_tool_arguments: true,
      placeholder_notice: true,
      skip_tool_declarations: false,
      inspect_additional_tools: false,
    });
    expect(sectionButton("请求与响应", "重置此组设置").disabled).toBe(true);
  });

  it("adds back only the missing default allowlist entries", async () => {
    let current = policyRecord({
      allowlist_rules: [
        { type: "literal", value: "build-01" },
        { type: "domain_suffix", value: "GitHub.com" },
        { type: "cidr", value: "10.0.0.0/8" },
      ],
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(current);
    bridgeMocks.updatePrivacyPolicy.mockImplementation(async (_etag, patch) => {
      current = { ...current, policy: { ...current.policy, ...patch } };
      return current;
    });
    await renderPolicy();
    await openPolicySection("脱敏规则");
    await setInput('input[type="search"]', "build");

    await act(async () => sectionButton("免脱敏名单", "补回默认条目").click());
    const dialog = document.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain("将补回以下 13 条默认条目");
    const domains = [
      "localhost",
      "githubusercontent.com",
      // Reserved for examples and tests.
      "example.com",
      "example.net",
      "example.org",
      "example",
      "test",
      "invalid",
    ];
    const ranges = [
      "127.0.0.0/8",
      "::1/128",
      "172.16.0.0/12",
      "192.168.0.0/16",
      "169.254.0.0/16",
    ];
    expect(
      [...(dialog?.querySelectorAll("li") ?? [])].map((row) => row.textContent),
    ).toEqual([...domains, ...ranges]);

    await act(async () => button("补回").click());
    await flush();
    await settleClosedLayer();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      allowlist_rules: [
        { type: "literal", value: "build-01" },
        { type: "domain_suffix", value: "GitHub.com" },
        { type: "cidr", value: "10.0.0.0/8" },
        ...domains.map((value) => ({ type: "domain_suffix", value })),
        ...ranges.map((value) => ({ type: "cidr", value })),
      ],
    });
    expect(notifyMocks.success).toHaveBeenLastCalledWith(
      "已补回 13 条默认条目，新请求立即生效。",
    );
    expect(
      container.querySelector<HTMLInputElement>('input[type="search"]')?.value,
    ).toBe("");
    expect(sectionButton("免脱敏名单", "补回默认条目").disabled).toBe(true);
  });

  it("locks the placeholder style of kinds where the shape is a safety property", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        kind_rules: defaultPrivacyKindRules().map((rule) =>
          rule.kind === "email" ? { ...rule, enabled: true } : rule,
        ),
      }),
    );
    await renderPolicy();
    await openPolicySection("脱敏规则");

    const locked = container.querySelector<HTMLButtonElement>(
      '[aria-label="常见密钥 占位符形态"]',
    );
    expect(locked?.getAttribute("data-disabled")).not.toBeNull();
    expect(locked?.textContent).toContain("标记占位符");
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('[aria-label="了解两种占位符"]')
        ?.click(),
    );
    expect(document.body.textContent).toContain("诱导模型真的拿去调用 API");

    const configurable = container.querySelector<HTMLButtonElement>(
      '[aria-label="邮箱 占位符形态"]',
    );
    expect(configurable?.getAttribute("data-disabled")).toBeNull();
    expect(configurable?.textContent).toContain("保留域假值");
  });

  const renderSync = (key: number, visible = true) =>
    act(async () => {
      root.render(
        <WorkspaceSnapshotProvider
          sessionKey="session"
          connectSyncRefreshKey={key}
        >
          {visible && <SafetyPolicy coreSessionKey="session" isReady />}
        </WorkspaceSnapshotProvider>,
      );
    });

  it("refreshes the active policy tab after Connect sync and preserves unsaved edits", async () => {
    await renderSync(1);
    await openPolicySection("脱敏规则");
    const selector = 'input[aria-label="名单 1 值"]';
    const input = container.querySelector<HTMLInputElement>(selector)!;
    expect(input.value).toBe("github.com");
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        allowlist_rules: [{ type: "domain_suffix", value: "synced.example" }],
      }),
    );
    await renderSync(2);
    expect(container.querySelector(selector)).toBe(input);
    expect(input.value).toBe("synced.example");
    await setInput(selector, "draft.example");
    await renderSync(3);
    expect(input.value).toBe("draft.example");
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(2);
  });

  it("appends an allowlist rule only once it has a value", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(policyRecord());
    await renderPolicy();
    await openPolicySection("脱敏规则");

    await act(async () => {
      button("添加名单").click();
      await Promise.resolve();
    });
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

    await setInput('input[aria-label="名单 2 值"]', "internal.example");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    await act(async () => {
      container
        .querySelector<HTMLInputElement>('input[aria-label="名单 2 值"]')
        ?.blur();
    });
    await flush();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      allowlist_rules: [
        { type: "domain_suffix", value: "github.com" },
        { type: "domain_suffix", value: "internal.example" },
      ],
    });
  });

  it("edits and removes the original allowlist entry while search is active", async () => {
    let current = policyRecord({
      allowlist_rules: [
        { type: "domain_suffix", value: "github.com" },
        { type: "cidr", value: "10.0.0.0/8" },
        { type: "domain_suffix", value: "internal.example" },
      ],
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(current);
    bridgeMocks.updatePrivacyPolicy.mockImplementation(async (_etag, patch) => {
      current = { ...current, policy: { ...current.policy, ...patch } };
      return current;
    });
    await renderPolicy();
    await openPolicySection("脱敏规则");
    await setInput('input[type="search"]', "  INTERNAL  ");
    expect(container.querySelector('input[aria-label="名单 1 值"]')).toBeNull();

    const input = container.querySelector<HTMLInputElement>(
      'input[aria-label="名单 3 值"]',
    )!;
    await act(async () => input.focus());
    await setInput('input[aria-label="名单 3 值"]', "internal.updated.example");
    await act(async () => input.blur());
    await flush();
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(etag, {
      allowlist_rules: [
        { type: "domain_suffix", value: "github.com" },
        { type: "cidr", value: "10.0.0.0/8" },
        { type: "domain_suffix", value: "internal.updated.example" },
      ],
    });

    await act(async () => button("移除").click());
    await flush();
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(etag, {
      allowlist_rules: [
        { type: "domain_suffix", value: "github.com" },
        { type: "cidr", value: "10.0.0.0/8" },
      ],
    });
    expect(container.textContent).toContain("没有匹配的名单条目");
  });

  it("clears a search when adding a rule and keeps the pending row across section switches", async () => {
    await renderPolicy();
    await openPolicySection("脱敏规则");
    await setInput('input[type="search"]', "no-match");
    expect(container.textContent).toContain("没有匹配的名单条目");
    await act(async () => button("添加名单").click());
    expect(
      container.querySelector<HTMLInputElement>('input[type="search"]')?.value,
    ).toBe("");
    await chooseOption('[aria-label="名单 2 类型"]', "IP 段");
    await openPolicySection("检测与还原");
    await openPolicySection("脱敏规则");
    expect(
      container.querySelector<HTMLInputElement>('input[aria-label="名单 2 值"]')
        ?.value,
    ).toBe("");
    expect(
      container.querySelector('[aria-label="名单 2 类型"]')?.textContent,
    ).toContain("IP 段");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
  });

  it("ties tool argument restore to response restore", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ response_restore: false }),
    );
    await renderPolicy();

    const toggle = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="还原工具调用参数"]',
    );
    expect(toggle?.getAttribute("aria-checked")).toBe("true");
    expect(toggle?.getAttribute("disabled")).not.toBeNull();
    expect(container.textContent).toContain(
      "工具在本机执行；关闭后 Agent 会拿着假值去请求或写入文件",
    );
  });

  it("offers the privacy redaction skill beside the notice switch", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    const install = vi.fn();
    await act(async () => {
      root.render(
        <SafetyPolicy
          coreSessionKey="session-1"
          isReady
          onInstallPlaceholderSkill={install}
        />,
      );
      await Promise.resolve();
    });
    await flush();

    const notice = container.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="注入占位符约定说明"]',
    );
    const row = notice?.closest("label")?.parentElement;
    expect(row?.textContent).toContain("安装隐私脱敏 Skill");
    const button = [...(row?.querySelectorAll("button") ?? [])].find(
      (item) => item.textContent === "安装 Skill",
    );
    // The button sits outside the switch's label, so it leaves the policy alone.
    expect(button?.closest("label")).toBeNull();
    await act(async () => button?.click());
    expect(install).toHaveBeenCalledTimes(1);
    expect(notice?.getAttribute("aria-checked")).toBe("true");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
  });

  it("keeps the two tool declaration switches independent", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    bridgeMocks.updatePrivacyPolicy
      .mockResolvedValueOnce(policyRecord({ skip_tool_declarations: true }))
      .mockResolvedValueOnce(
        policyRecord({
          skip_tool_declarations: true,
          inspect_additional_tools: true,
        }),
      );
    await renderPolicy();

    const switchFor = (label: string) =>
      container.querySelector<HTMLButtonElement>(
        `[role="switch"][aria-label="${label}"]`,
      );
    const toggle = async (label: string) => {
      await act(async () => {
        switchFor(label)?.click();
        await Promise.resolve();
      });
      await flush();
    };
    const skipTools = () => switchFor("跳过函数调用检查");
    const skipAdditional = () => switchFor("跳过 additional_tools 检查");
    // Declarations are inspected and additional_tools skipped by default.
    expect(skipTools()?.getAttribute("aria-checked")).toBe("false");
    expect(skipAdditional()?.getAttribute("aria-checked")).toBe("true");
    expect(container.textContent).toContain(
      "替换后还会改动函数定义，影响模型调用这些工具，所以默认跳过",
    );

    await toggle("跳过函数调用检查");
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(etag, {
      skip_tool_declarations: true,
    });
    expect(skipTools()?.getAttribute("aria-checked")).toBe("true");
    expect(skipAdditional()?.getAttribute("aria-checked")).toBe("true");

    await toggle("跳过 additional_tools 检查");
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(etag, {
      inspect_additional_tools: true,
    });
    expect(skipTools()?.getAttribute("aria-checked")).toBe("true");
    expect(skipAdditional()?.getAttribute("aria-checked")).toBe("false");
  });

  it("opens a local streaming restore demo without mutating policy", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        request_action: "block",
        response_restore: false,
      }),
    );
    await renderPolicy();
    await flush();

    const bridgeCallsBefore = Object.fromEntries(
      Object.entries(bridgeMocks).map(([name, mock]) => [
        name,
        mock.mock.calls.length,
      ]),
    );

    await act(async () => {
      button("查看流式演示").click();
      await Promise.resolve();
    });

    const dialog = document.querySelector('[role="dialog"]');
    expect(dialog).not.toBeNull();
    expect(dialog?.getAttribute("data-state")).toBe("open");
    expect(
      dialog?.querySelector("#streaming-restore-demo-title")?.textContent,
    ).toBe("流式响应还原演示");
    expect(dialog?.textContent).toContain("请求侧脱敏");
    expect(dialog?.textContent).toContain("还原占位符");
    expect(dialog?.textContent).toContain("不审核响应内容");
    expect(dialog?.textContent).toContain("固定值");
    expect(dialog?.textContent).toContain("alice@example.com");
    expect(dialog?.textContent).toContain("<PRIVATE_EMAIL_7f3a91c04d28be56>");
    expect(dialog?.textContent).toContain(
      '"type":"response.output_text.delta"',
    );
    expect(dialog?.textContent).toContain('"delta":"<PRIVATE_EMAIL_7f3a"');
    expect(dialog?.textContent).toContain('"delta":"91c04d28be56>"');
    expect(dialog?.textContent).toContain("正文: alice@example.com");
    expect(dialog?.textContent).toContain("客户端");
    expect(dialog?.textContent).toContain("AstrLink");
    expect(dialog?.textContent).toContain("上游");
    expect(dialog?.textContent).not.toContain("响应审核扫描");
    expect(dialog?.textContent).not.toContain("SSE 审核");

    const canvasBefore = dialog?.querySelector(
      '[data-testid="streaming-restore-demo"]',
    );
    const packetsBefore = [...document.querySelectorAll("[data-packet]")];
    expect(canvasBefore).not.toBeNull();
    expect(packetsBefore).toHaveLength(5);
    expect(document.querySelector('[data-lane="request"]')).not.toBeNull();
    expect(document.querySelector('[data-lane="response"]')).not.toBeNull();
    expect(
      document.querySelector('[data-packet="plain"]')?.textContent,
    ).toContain("alice@example.com");
    expect(
      document.querySelector('[data-packet="redacted"]')?.textContent,
    ).toContain("<PRIVATE_EMAIL_7f3a91c04d28be56>");
    expect(
      document.querySelector('[data-packet="chunk-a"]')?.textContent,
    ).toContain('"delta":"<PRIVATE_EMAIL_7f3a"');
    expect(
      document.querySelector('[data-packet="chunk-b"]')?.textContent,
    ).toContain('"delta":"91c04d28be56>"');
    expect(
      document.querySelector('[data-packet="restored"]')?.textContent,
    ).toContain("正文: alice@example.com");

    await act(async () => {
      button("重新播放").click();
      await Promise.resolve();
    });
    const canvasAfter = document.querySelector(
      '[data-testid="streaming-restore-demo"]',
    );
    const packetsAfter = [...document.querySelectorAll("[data-packet]")];
    expect(canvasAfter).not.toBeNull();
    expect(canvasAfter).not.toBe(canvasBefore);
    expect(packetsAfter).toHaveLength(5);
    expect(packetsAfter[0]).not.toBe(packetsBefore[0]);

    for (const [name, mock] of Object.entries(bridgeMocks)) {
      expect(mock.mock.calls.length, name).toBe(bridgeCallsBefore[name]);
    }
    expect(
      container
        .querySelector<HTMLButtonElement>(
          '[role="switch"][aria-label="响应还原占位符"]',
        )
        ?.getAttribute("aria-checked"),
    ).toBe("false");
    expect(
      container.querySelector<HTMLButtonElement>("#privacy-request-action")
        ?.textContent,
    ).toContain("阻止请求");

    await act(async () => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
      );
      await Promise.resolve();
    });
    expect(document.querySelector('[role="dialog"]')).toBeNull();

    await act(async () => {
      button("查看流式演示").click();
      await Promise.resolve();
    });
    expect(document.querySelector('[role="dialog"]')).not.toBeNull();
    await act(async () => {
      button("关闭").click();
      await Promise.resolve();
    });
    expect(document.querySelector('[role="dialog"]')).toBeNull();

    for (const [name, mock] of Object.entries(bridgeMocks)) {
      expect(mock.mock.calls.length, name).toBe(bridgeCallsBefore[name]);
    }
  });

  it("patches the model confidence threshold", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(policyRecord());
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ min_confidence: 0.87 }),
    );
    await renderPolicy();

    const threshold = container.querySelector<HTMLInputElement>(
      'input[aria-label="模型最低置信度"]',
    );
    expect(threshold?.min).toBe("0");
    expect(threshold?.max).toBe("1");
    expect(threshold?.step).toBe("0.01");

    threshold?.focus();
    await setInput('input[aria-label="模型最低置信度"]', "0.87");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    await act(async () => threshold?.blur());
    await flush();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      min_confidence: 0.87,
    });
    expect(
      container.querySelector<HTMLInputElement>(
        'input[aria-label="模型最低置信度"]',
      )?.value,
    ).toBe("0.87");
    expect(container.textContent).toContain("Regex 不受此门槛影响");
  });

  it("runs a ready local-model dry-run with live protection on", async () => {
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: ready.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    bridgeMocks.dryRunPrivacyPolicy.mockResolvedValueOnce({
      decision: "redact",
      findings_summary: "email=1",
      findings: [
        {
          kind: "email",
          path: "/messages/0/content",
          start: 6,
          end: 23,
          confidence: 0.91,
        },
      ],
      suppressed_findings: [
        {
          kind: "private_person",
          path: "/messages/0/content",
          start: 0,
          end: 6,
          confidence: 0.42,
        },
      ],
      redactions: [
        {
          placeholder: "<PRIVATE_EMAIL_7f3a91c04d28be56>",
          kind: "email",
          value: "alice@example.com",
        },
      ],
      redacted_body:
        '{"messages":[{"content":"email <PRIVATE_EMAIL_7f3a91c04d28be56>","role":"user"}]}',
      inspected_body:
        '{"messages":[{"content":"email alice@example.com","role":"user"}]}',
    });
    await renderPolicy();
    await openDryRun();

    await act(async () => {
      actionButton("开始检测").click();
      await Promise.resolve();
    });
    await flush();

    expect(bridgeMocks.dryRunPrivacyPolicy).toHaveBeenCalledWith({
      protocol: "openai.chat",
      sample_text: expect.stringContaining("chen.yu@example.com"),
      policy: {
        enabled: true,
        detector: "local_model",
        local_model_id: ready.id,
        min_confidence: 0.6,
        request_action: "redact",
      },
    });
    expect(container.textContent).toContain("脱敏后继续");
    expect(container.textContent).toContain("邮箱 × 1");
    expect(container.textContent).toContain("置信度 91%，达到 60% 门槛");
    expect(container.textContent).toContain("已忽略 1 处");
    expect(container.textContent).toContain("置信度 42%，低于 60% 门槛");
    expect(container.textContent).toContain("替换为");
    expect(container.textContent).toContain("<PRIVATE_EMAIL_7f3a91c04d28be56>");
    expect(container.textContent).toContain("alice@example.com");
    expect(container.textContent).toContain("脱敏后的请求");
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(
      container
        .querySelector('[aria-label="启用隐私保护"]')
        ?.getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      document
        .querySelector('[role="tab"][aria-label="试运行"]')
        ?.getAttribute("data-state"),
    ).toBe("active");
    await openPolicySection("检测与还原");
    expect(button("检测与还原").getAttribute("data-state")).toBe("active");
  });

  it("explains that local-model dry-runs need privacy protection on", async () => {
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: false,
        detector: "local_model",
        local_model_id: ready.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    await renderPolicy();
    await openDryRun();

    const reason =
      "隐私保护已关闭，本地模型没有运行。打开右上角的「启用隐私保护」后再检测。";
    expect(actionButton("开始检测").disabled).toBe(true);
    expect(container.textContent).toContain(reason);
    await act(async () => {
      container.querySelector("#privacy-dry-run-sample")!.dispatchEvent(
        new KeyboardEvent("keydown", {
          key: "Enter",
          ctrlKey: true,
          bubbles: true,
        }),
      );
    });
    await flush();
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      reason,
    );
    expect(bridgeMocks.dryRunPrivacyPolicy).not.toHaveBeenCalled();
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
  });

  it("explains a failed local-model dry-run instead of showing the raw error", async () => {
    const ready = readyInstallation();
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        enabled: true,
        detector: "local_model",
        local_model_id: ready.id,
      }),
    );
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
      items: [ready],
    });
    const raw =
      'POST /control/v1/policies/policy_privacy_default/dry-run returned 503 Service Unavailable: {"error":{"code":"safety_engine_unavailable","message":"local safety engine is unavailable","retryable":false,"details":[]}}';
    bridgeMocks.dryRunPrivacyPolicy.mockRejectedValueOnce(new Error(raw));
    await renderPolicy();
    await openDryRun();

    await act(async () => {
      actionButton("开始检测").click();
      await Promise.resolve();
    });
    await flush();

    const alert = container.querySelector('[role="alert"]');
    expect(alert?.textContent).toContain("本地模型没有完成这次检测。");
    expect(container.textContent).not.toContain("returned 503");
    expect(container.textContent).not.toContain("等待检测");
    expect(alert?.querySelector('[aria-label="查看技术详情"]')).not.toBeNull();
  });

  it("locates UTF-8 matches in the exact input and supports repeated keyboard tests", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true }),
    );
    const text = "  中文😀：alice@example.com，再次 alice@example.com  ";
    const value = "alice@example.com";
    const start = text.lastIndexOf(value);
    bridgeMocks.dryRunPrivacyPolicy.mockResolvedValue({
      decision: "warn",
      findings_summary: "email=1",
      findings: [
        {
          kind: "email",
          path: "/messages/0/content",
          confidence: 1,
          start: new TextEncoder().encode(text.slice(0, start)).length,
          end: new TextEncoder().encode(text.slice(0, start + value.length))
            .length,
        },
      ],
      suppressed_findings: [],
      inspected_body: JSON.stringify({ messages: [{ content: text }] }),
    });
    await renderPolicy();
    await openDryRun();
    const input = container.querySelector<HTMLTextAreaElement>(
      "#privacy-dry-run-sample",
    )!;
    const setter = Object.getOwnPropertyDescriptor(
      HTMLTextAreaElement.prototype,
      "value",
    )!.set!;
    await act(async () => {
      setter.call(input, text);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    for (const modifier of ["metaKey", "ctrlKey"]) {
      const target = modifier === "metaKey" ? input : document.activeElement!;
      await act(async () =>
        target.dispatchEvent(
          new KeyboardEvent("keydown", {
            key: "Enter",
            [modifier]: true,
            bubbles: true,
          }),
        ),
      );
      await flush();
      expect(bridgeMocks.dryRunPrivacyPolicy).toHaveBeenLastCalledWith(
        expect.objectContaining({ sample_text: text }),
      );
    }
    const row = container.querySelector('[data-testid="dry-run-finding"]')!;
    expect(row.querySelector("mark")?.textContent).toBe(value);
    expect(row.textContent).toContain("匹配正则规则");
    expect(row.textContent).toContain("发出警告");
    await act(async () => button("定位原文").click());
    expect(document.activeElement).toBe(input);
    expect(input.selectionStart).toBe(start);
    expect(input.selectionEnd).toBe(start + value.length);
    const details = container.querySelector(
      '[data-testid="safety-dry-run-result"] details',
    )!;
    expect(details.hasAttribute("open")).toBe(false);
    await act(async () => button("清空").click());
    expect(input.value).toBe("");
    expect(actionButton("开始检测").disabled).toBe(true);
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).toBeNull();
    await chooseOption('[aria-label="选择示例"]', "售后工单");
    expect(input.value).toContain("chen.yu@example.com");
    await chooseOption('[aria-label="选择示例"]', "报销付款邮件");
    expect(input.value).toContain("IBAN");
    await chooseOption('[aria-label="选择示例"]', "售后工单");
    expect(input.value).toContain("chen.yu@example.com");
  });

  it("offers diverse dry-run presets and clears stale results when switching", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true, detector: "regex" }),
    );
    bridgeMocks.dryRunPrivacyPolicy.mockResolvedValueOnce({
      decision: "allow",
      findings_summary: "",
      findings: [],
      suppressed_findings: [],
      redactions: [],
      inspected_body: '{"messages":[{"content":"故障信息","role":"user"}]}',
    });
    await renderPolicy();
    await openDryRun();

    await chooseOption('[aria-label="选择示例"]', "服务故障日志");
    const sample = container.querySelector<HTMLTextAreaElement>(
      'textarea[aria-label="待检测文本"]',
    );
    expect(sample?.value).toContain("10.24.8.16");
    expect(sample?.value).toContain("https://hooks.example.com/");
    expect(
      container.querySelector('[aria-label="选择示例"]')?.textContent,
    ).toContain("服务故障日志");

    await act(async () => {
      actionButton("开始检测").click();
      await Promise.resolve();
    });
    await flush();

    expect(bridgeMocks.dryRunPrivacyPolicy).toHaveBeenCalledWith({
      protocol: "openai.chat",
      sample_text: expect.stringContaining("10.24.8.16"),
      policy: {
        enabled: true,
        detector: "regex",
        local_model_id: null,
        min_confidence: 0.6,
        request_action: "redact",
      },
    });
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).not.toBeNull();

    await chooseOption('[aria-label="选择示例"]', "产品发布说明");
    expect(sample?.value).toContain("本次更新支持将多份文档合并导出");
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).toBeNull();
    expect(
      container.querySelector('[aria-label="选择示例"]')?.textContent,
    ).toContain("产品发布说明");
  });

  it("applies a request format chosen from the compact settings and clears stale results", async () => {
    bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
      policyRecord({ enabled: true }),
    );
    bridgeMocks.dryRunPrivacyPolicy.mockResolvedValue({
      decision: "allow",
      findings_summary: "",
      findings: [],
      suppressed_findings: [],
      inspected_body: '{"messages":[]}',
    });
    await renderPolicy();
    await openDryRun();
    await act(async () => actionButton("开始检测").click());
    await flush();
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).not.toBeNull();

    await act(async () => button("请求格式").click());
    await chooseOption('[aria-label="试运行协议"]', "Anthropic Messages");
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).toBeNull();
    await act(async () => button("请求格式").click());
    await act(async () => actionButton("开始检测").click());
    await flush();
    expect(bridgeMocks.dryRunPrivacyPolicy).toHaveBeenLastCalledWith(
      expect.objectContaining({
        protocol: "anthropic.messages",
        sample_text: expect.stringContaining("chen.yu@example.com"),
      }),
    );
    expect(
      container.querySelector('[data-testid="safety-dry-run-result"]'),
    ).not.toBeNull();
  });

  it.each(["click", "metaKey", "ctrlKey"])(
    "previews regex while live protection stays disabled via %s",
    async (trigger) => {
      bridgeMocks.dryRunPrivacyPolicy.mockResolvedValueOnce({
        decision: "redact",
        findings_summary: "email=1",
        findings: [
          {
            kind: "email",
            path: "/messages/0/content",
            start: 6,
            end: 23,
            confidence: 1,
          },
        ],
        suppressed_findings: [],
        redactions: [
          {
            placeholder: "redacted-1@private.invalid",
            kind: "email",
            value: "alice@example.com",
          },
        ],
        redacted_body:
          '{"messages":[{"content":"email redacted-1@private.invalid","role":"user"}]}',
        inspected_body:
          '{"messages":[{"content":"email alice@example.com","role":"user"}]}',
      });
      await renderPolicy();
      await openDryRun();

      expect(container.textContent).toContain("等待检测");
      expect(actionButton("开始检测").disabled).toBe(false);

      await act(async () => {
        if (trigger === "click") {
          actionButton("开始检测").click();
        } else {
          container.querySelector("#privacy-dry-run-sample")!.dispatchEvent(
            new KeyboardEvent("keydown", {
              key: "Enter",
              [trigger]: true,
              bubbles: true,
            }),
          );
        }
      });
      await flush();

      expect(bridgeMocks.dryRunPrivacyPolicy).toHaveBeenCalledWith({
        protocol: "openai.chat",
        sample_text: expect.stringContaining("chen.yu@example.com"),
        policy: {
          enabled: true,
          detector: "regex",
          local_model_id: null,
          min_confidence: 0.6,
          request_action: "redact",
        },
      });
      expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
      expect(
        container
          .querySelector('[aria-label="启用隐私保护"]')
          ?.getAttribute("aria-checked"),
      ).toBe("false");
      expect(container.textContent).toContain("邮箱 × 1");
      expect(container.textContent).toContain("redacted-1@private.invalid");
      expect(
        container.querySelector('[data-testid="safety-dry-run-result"]'),
      ).not.toBeNull();
      expect(
        document
          .querySelector('[role="tab"][aria-label="试运行"]')
          ?.getAttribute("data-state"),
      ).toBe("active");
    },
  );

  it.each([false, true])(
    "requires a ready local model for dry-runs with live protection enabled=%s",
    async (enabled) => {
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled,
          detector: "local_model",
          local_model_id: catalogInstallationID,
        }),
      );
      await renderPolicy();
      await openDryRun();

      expect(actionButton("开始检测").disabled).toBe(true);
      expect(container.textContent).toContain("需要先选择已就绪的本地模型");
      await act(async () => {
        container.querySelector("#privacy-dry-run-sample")!.dispatchEvent(
          new KeyboardEvent("keydown", {
            key: "Enter",
            ctrlKey: true,
            bubbles: true,
          }),
        );
      });
      await flush();
      expect(container.textContent).toContain(
        "本地模型未就绪，无法试运行当前策略。",
      );
      expect(bridgeMocks.dryRunPrivacyPolicy).not.toHaveBeenCalled();
      expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    },
  );

  it("switches regex source and can seed custom rules from the builtin catalog", async () => {
    const builtinRules = [
      { kind: "email" as const, pattern: `(?i)alice@[a-z.]+` },
      { kind: "common_secret" as const, pattern: `sk-[A-Za-z0-9]+` },
    ];
    bridgeMocks.getPrivacyRegexBuiltinRules.mockResolvedValue({
      rules: builtinRules,
    });
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: builtinRules,
      }),
    );
    await renderPolicy();

    expect(container.textContent).toContain("Regex 规则来源");
    expect(container.textContent).toContain("固定且不可编辑");

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[role="radio"][aria-label="自定义规则"]',
        )
        ?.click();
      await Promise.resolve();
    });
    await flush();

    expect(bridgeMocks.getPrivacyRegexBuiltinRules).toHaveBeenCalled();
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      regex_source: "custom",
      custom_regex_rules: builtinRules,
    });
    expect(container.textContent).toContain("一键填入内置规则");
    expect(container.textContent).toContain("添加规则");
  });

  // Core answers a PATCH with the merged policy; these tests keep the mock in
  // step so the page sees what Core would store.
  function storePatches(
    initial: PrivacyPolicyRecord,
  ): () => PrivacyPolicyRecord {
    let current = initial;
    bridgeMocks.getPrivacyPolicy.mockImplementation(async () => current);
    bridgeMocks.updatePrivacyPolicy.mockImplementation(
      async (_etag: string, patch: Partial<PrivacyPolicyRecord["policy"]>) => {
        current = { ...current, policy: { ...current.policy, ...patch } };
        return current;
      },
    );
    return () => current;
  }

  async function click(target: HTMLButtonElement): Promise<void> {
    await act(async () => {
      target.click();
      await Promise.resolve();
    });
    await flush();
  }

  const emailPattern = `(?i)\\b[A-Z0-9._%+-]+@[A-Z0-9.-]+\\.[A-Z]{2,}\\b`;

  it("adds a custom regex rule as an unsaved draft until Save is clicked", async () => {
    storePatches(
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "account", pattern: "ACME-[0-9]+" }],
      }),
    );
    await renderPolicy();

    await click(button("添加规则"));

    expect(onRegexDirtyChange).toHaveBeenLastCalledWith(true);
    // Adding a rule must not PATCH the live policy or report a save.
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(notifyMocks.success).not.toHaveBeenCalled();
    expect(
      container.querySelector('input[aria-label="规则 2 正则"]'),
    ).not.toBeNull();
    expect(container.textContent).toContain("2/64");

    await click(button("保存"));

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      etag,
      {
        custom_regex_rules: [
          { kind: "account", pattern: "ACME-[0-9]+" },
          { kind: "email", pattern: emailPattern },
        ],
      },
    );
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "安全策略已保存，新请求立即生效。",
    );
    expect(() => button("保存")).toThrow();
    expect(onRegexDirtyChange).toHaveBeenLastCalledWith(false);
  });

  it("keeps custom regex kind and pattern edits local until Save, including a still-focused field", async () => {
    storePatches(
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "email", pattern: `(?i)alice@[a-z.]+` }],
      }),
    );
    await renderPolicy();

    await chooseOption('button[aria-label="规则 1 类型"]', "常见密钥");
    await settleClosedLayer();
    const patternInput = container.querySelector<HTMLInputElement>(
      'input[aria-label="规则 1 正则"]',
    )!;
    await act(async () => patternInput.focus());
    await setInput('input[aria-label="规则 1 正则"]', `sk-[A-Za-z0-9]+`);
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();

    // Save while the pattern field still has focus: the typed text counts.
    expect(document.activeElement).toBe(patternInput);
    await click(button("保存"));

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      etag,
      {
        custom_regex_rules: [
          { kind: "common_secret", pattern: `sk-[A-Za-z0-9]+` },
        ],
      },
    );
  });

  it("keeps the original regex draft ETag when Connect syncs different rules", async () => {
    const original = policyRecord({
      regex_source: "custom",
      custom_regex_rules: [{ kind: "account", pattern: "OLD-[0-9]+" }],
    });
    const synced = {
      ...policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "account", pattern: "SYNC-[0-9]+" }],
      }),
      etag: '"synced"',
    };
    bridgeMocks.getPrivacyPolicy
      .mockResolvedValueOnce(original)
      .mockResolvedValue(synced);
    bridgeMocks.updatePrivacyPolicy.mockRejectedValueOnce(
      new Error("ETag mismatch"),
    );
    await renderSync(0);
    const selector = 'input[aria-label="规则 1 正则"]';
    await setInput(selector, "DRAFT-[0-9]+");
    await renderSync(1);
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(1);
    expect(container.querySelector<HTMLInputElement>(selector)?.value).toBe(
      "DRAFT-[0-9]+",
    );
    await click(button("保存"));
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      original.etag,
      {
        custom_regex_rules: [{ kind: "account", pattern: "DRAFT-[0-9]+" }],
      },
    );
    expect(container.textContent).toContain("ETag mismatch");
  });

  it("reloads the latest rules and ETag after discarding a remounted regex draft", async () => {
    const rules = (pattern: string) => ({
      ...policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "account", pattern }],
      }),
      etag: '"' + pattern + '"',
    });
    const latest = rules("LATEST");
    bridgeMocks.getPrivacyPolicy
      .mockResolvedValueOnce(rules("OLD"))
      .mockResolvedValueOnce(rules("SYNC"))
      .mockResolvedValue(latest);
    await renderSync(0);
    const selector = 'input[aria-label="规则 1 正则"]';
    await setInput(selector, "DRAFT");
    await renderSync(0, false);
    await renderSync(1, false);
    await renderSync(1);
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(2);
    expect(container.querySelector<HTMLInputElement>(selector)?.value).toBe(
      "DRAFT",
    );

    await click(button("放弃修改"));
    expect(container.querySelector<HTMLInputElement>(selector)?.value).toBe(
      "LATEST",
    );
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(3);
    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(rules("EDITED"));
    await setInput(selector, "EDITED");
    await click(button("保存"));
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      latest.etag,
      { custom_regex_rules: [{ kind: "account", pattern: "EDITED" }] },
    );
  });

  it("defers a pending Connect read if a regex edit starts before it resolves", async () => {
    const rules = (pattern: string) =>
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "account", pattern }],
      });
    const pending = deferred<PrivacyPolicyRecord>();
    bridgeMocks.getPrivacyPolicy
      .mockResolvedValueOnce(rules("OLD"))
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValue(rules("SYNC"));
    await renderSync(0);
    await renderSync(1);
    const selector = 'input[aria-label="规则 1 正则"]';
    await setInput(selector, "DRAFT");
    await act(async () => pending.resolve(rules("SYNC")));
    expect(container.querySelector<HTMLInputElement>(selector)?.value).toBe(
      "DRAFT",
    );
    await click(button("放弃修改"));
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(3);
    expect(container.querySelector<HTMLInputElement>(selector)?.value).toBe(
      "SYNC",
    );
  });

  it("keeps unsaved regex edits when saving fails and across a refresh", async () => {
    const saved = policyRecord({
      regex_source: "custom",
      custom_regex_rules: [{ kind: "email", pattern: `(?i)alice@[a-z.]+` }],
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValue(saved);
    bridgeMocks.updatePrivacyPolicy.mockRejectedValueOnce(
      new Error("Core 拒绝了这次修改。"),
    );
    await renderPolicy();

    await setInput('input[aria-label="规则 1 正则"]', `(?i)bob@[a-z.]+`);
    await click(button("保存"));
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain("Core 拒绝了这次修改。");
    expect(
      container.querySelector<HTMLInputElement>(
        'input[aria-label="规则 1 正则"]',
      )?.value,
    ).toBe(`(?i)bob@[a-z.]+`);

    // A refreshed policy from Core does not overwrite the draft either.
    const refreshedEtag = `"sha256:${"b".repeat(64)}"`;
    bridgeMocks.getPrivacyPolicy.mockResolvedValue({
      ...saved,
      etag: refreshedEtag,
    });
    await click(button("刷新"));
    expect(
      container.querySelector<HTMLInputElement>(
        'input[aria-label="规则 1 正则"]',
      )?.value,
    ).toBe(`(?i)bob@[a-z.]+`);

    bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce({
      ...saved,
      etag: refreshedEtag,
      policy: {
        ...saved.policy,
        custom_regex_rules: [{ kind: "email", pattern: `(?i)bob@[a-z.]+` }],
      },
    });
    await click(button("保存"));
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(
      refreshedEtag,
      { custom_regex_rules: [{ kind: "email", pattern: `(?i)bob@[a-z.]+` }] },
    );
    expect(() => button("保存")).toThrow();
  });

  it("discards unsaved regex edits without touching the policy", async () => {
    storePatches(
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "email", pattern: `(?i)alice@[a-z.]+` }],
      }),
    );
    await renderPolicy();

    await click(button("添加规则"));
    await setInput('input[aria-label="规则 1 正则"]', "");
    await click(button("保存"));
    // An empty pattern is named here instead of being sent to Core.
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(container.textContent).toContain("正则长度需为 1–512 个字符。");

    await click(button("放弃修改"));
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(
      container.querySelector<HTMLInputElement>(
        'input[aria-label="规则 1 正则"]',
      )?.value,
    ).toBe(`(?i)alice@[a-z.]+`);
    expect(container.querySelector('input[aria-label="规则 2 正则"]')).toBe(
      null,
    );
    expect(() => button("保存")).toThrow();
  });

  it("defines a custom type and saves it together with the rules that use it", async () => {
    const current = storePatches(
      policyRecord({
        regex_source: "custom",
        custom_regex_rules: [{ kind: "account", pattern: "ACME-[0-9]+" }],
      }),
    );
    await renderPolicy();

    await click(button("添加类型"));
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(dialog.textContent).toContain("类型名称");
    await setInput("#privacy-custom-kind-label", "公司名称");
    await setInput("#privacy-custom-kind-id", "Company-");
    expect(dialog.textContent).toContain("只能用小写字母、数字和单个下划线");
    await setInput("#privacy-custom-kind-id", "company");
    expect(dialog.textContent).toContain("<PRIVATE_CUSTOM_COMPANY_…>");
    await click(button("添加"));
    await settleClosedLayer();

    // The type is part of the draft only.
    expect(bridgeMocks.updatePrivacyPolicy).not.toHaveBeenCalled();
    expect(
      container.querySelector<HTMLInputElement>(
        'input[aria-label="自定义类型 1 名称"]',
      )?.value,
    ).toBe("公司名称");
    expect(container.textContent).toContain("未保存");

    await chooseOption('button[aria-label="规则 1 类型"]', "公司名称");
    await settleClosedLayer();
    await click(button("保存"));

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      etag,
      {
        custom_regex_rules: [
          { kind: "custom_company", pattern: "ACME-[0-9]+" },
        ],
        kind_rules: [
          ...defaultPrivacyKindRules(),
          {
            kind: "custom_company",
            enabled: true,
            style: "token",
            notify: true,
            label: "公司名称",
          },
        ],
      },
    );
    expect(container.textContent).not.toContain("未保存");

    // The saved type gets its own switch beside the built-in kinds, and a
    // switch change keeps its declaration.
    await openPolicySection("脱敏规则");
    const row = container.querySelector(
      '[data-testid="privacy-kind-rule-custom_company"]',
    );
    expect(row?.textContent).toContain("公司名称");
    expect(container.textContent).toContain("已启用 2 / 11");
    await click(
      container.querySelector<HTMLButtonElement>(
        '[role="switch"][aria-label="脱敏公司名称"]',
      )!,
    );
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenLastCalledWith(etag, {
      kind_rules: [
        ...defaultPrivacyKindRules(),
        {
          kind: "custom_company",
          enabled: false,
          style: "token",
          notify: true,
          label: "公司名称",
        },
      ],
    });
    expect(current().policy.kind_rules.at(-1)?.enabled).toBe(false);
  });

  it("renames a custom type and refuses to delete one a rule still uses", async () => {
    const companyRule = {
      kind: "custom_company" as const,
      enabled: false,
      style: "token" as const,
      notify: false,
      label: "公司名称",
    };
    storePatches(
      policyRecord({
        regex_source: "custom",
        kind_rules: [...defaultPrivacyKindRules(), companyRule],
        custom_regex_rules: [
          { kind: "custom_company", pattern: "ACME-[0-9]+" },
          { kind: "email", pattern: `(?i)alice@[a-z.]+` },
        ],
      }),
    );
    await renderPolicy();

    expect(
      container.querySelector<HTMLButtonElement>(
        'button[aria-label="规则 1 类型"]',
      )?.textContent,
    ).toContain("公司名称");
    await click(
      container.querySelector<HTMLButtonElement>(
        'button[aria-label="删除类型公司名称"]',
      )!,
    );
    expect(container.textContent).toContain(
      "还有 1 条规则使用「公司名称」。先删除这些规则或改用其他类型。",
    );
    expect(
      container.querySelector('input[aria-label="自定义类型 1 名称"]'),
    ).not.toBeNull();

    await setInput('input[aria-label="自定义类型 1 名称"]', " 合作公司 ");
    await click(button("保存"));
    // Renaming keeps the ID the rules and records use, and the switches.
    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledExactlyOnceWith(
      etag,
      {
        kind_rules: [
          ...defaultPrivacyKindRules(),
          { ...companyRule, label: "合作公司" },
        ],
      },
    );
  });

  it("restores kind defaults without dropping custom types", async () => {
    const companyRule = {
      kind: "custom_company" as const,
      enabled: false,
      style: "token" as const,
      notify: false,
      label: "公司名称",
    };
    storePatches(
      policyRecord({
        regex_source: "custom",
        kind_rules: [...defaultPrivacyKindRules(), companyRule],
        custom_regex_rules: [
          { kind: "custom_company", pattern: "ACME-[0-9]+" },
        ],
      }),
    );
    await renderPolicy();
    await openPolicySection("脱敏规则");

    const reset = [
      ...container.querySelectorAll<HTMLButtonElement>(
        'button[aria-label="重置此组设置"]',
      ),
    ].find((candidate) => !candidate.disabled)!;
    await click(reset);
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("自定义类型保留，并全部开启。");
    await click(button("恢复默认"));
    await settleClosedLayer();

    expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
      kind_rules: [
        ...defaultPrivacyKindRules(),
        { ...companyRule, enabled: true, notify: true },
      ],
    });
  });

  describe("AstrLink Guard low-confidence warning", () => {
    const guardReady = (
      overrides: Partial<PrivacyModelInstallation> = {},
    ): PrivacyModelInstallation => ({
      ...readyInstallation(),
      id: catalogInstallationID,
      source: "catalog",
      catalog_id: ASTRLINK_GUARD_CATALOG_ID,
      catalog_source: "official",
      name: "AstrLink Guard",
      repo_id: ASTRLINK_GUARD_REPO_ID,
      adapter: "hf_token_classification",
      ...overrides,
    });

    const warningBanner = () =>
      container.querySelector('[data-testid="guard-low-confidence-warning"]');

    it("warns when AstrLink Guard runs below 0.80 and raises to 0.80 in one click", async () => {
      const guard = guardReady();
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: guard.id,
          min_confidence: 0.6,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [guard],
      });
      bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: guard.id,
          min_confidence: 0.8,
        }),
      );

      await renderPolicy();

      const banner = warningBanner();
      expect(banner?.textContent).toContain(
        "AstrLink Guard 按 0.80 置信度设计，当前最低置信度为 0.60，偏低容易引起误报。",
      );

      // Visible across tabs too, including Models.
      await openModels();
      expect(warningBanner()).not.toBeNull();

      await click(actionButton("设为 0.80"));
      await flush();

      expect(bridgeMocks.updatePrivacyPolicy).toHaveBeenCalledWith(etag, {
        min_confidence: 0.8,
      });
      expect(warningBanner()).toBeNull();

      await openPolicySection("检测与还原");
      expect(
        container.querySelector<HTMLInputElement>(
          'input[aria-label="模型最低置信度"]',
        )?.value,
      ).toBe("0.80");
    });

    it("stays quiet for 0.80+, regex, and non-Guard models, and warns on local Guard imports", async () => {
      const guard = guardReady();
      // At 0.80: no warning.
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: guard.id,
          min_confidence: 0.8,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [guard],
      });
      await renderPolicy("session-at-80");
      expect(warningBanner()).toBeNull();

      // Lowering via the input immediately triggers the warning.
      bridgeMocks.updatePrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: guard.id,
          min_confidence: 0.65,
        }),
      );
      const input = container.querySelector<HTMLInputElement>(
        'input[aria-label="模型最低置信度"]',
      );
      input?.focus();
      await setInput('input[aria-label="模型最低置信度"]', "0.65");
      await act(async () => input?.blur());
      await flush();
      expect(warningBanner()?.textContent).toContain("0.65");

      // Non-Guard model below 0.80: no warning.
      const other = readyInstallation();
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: other.id,
          min_confidence: 0.6,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [other],
      });
      await renderPolicy("session-other-model");
      expect(warningBanner()).toBeNull();

      // Regex below 0.80: no warning.
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "regex",
          local_model_id: null,
          min_confidence: 0.6,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [guard],
      });
      await renderPolicy("session-regex");
      expect(warningBanner()).toBeNull();

      // Locally imported AstrLink Guard below 0.80: warns even before enabling.
      const localGuard = guardReady({
        id: customInstallationID,
        source: "local",
        catalog_id: null,
        catalog_source: null,
        repo_id: "local/model-aaaaaaaaaaaa",
        name: "AstrLink Guard · 1a2b3c4d",
      });
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: false,
          detector: "local_model",
          local_model_id: localGuard.id,
          min_confidence: 0.6,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [localGuard],
      });
      await renderPolicy("session-local-guard");
      expect(warningBanner()).not.toBeNull();
    });

    it("lets the user dismiss the warning permanently and persists across remounts", async () => {
      const guard = guardReady();
      const loadGuard = () => {
        bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
          policyRecord({
            enabled: true,
            detector: "local_model",
            local_model_id: guard.id,
            min_confidence: 0.6,
          }),
        );
        bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
          items: [guard],
        });
      };

      loadGuard();
      await renderPolicy("session-dismiss-1");
      expect(warningBanner()).not.toBeNull();

      await click(actionButton("不再提醒"));
      expect(warningBanner()).toBeNull();
      expect(localStorage.getItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY)).toBe(
        "1",
      );

      // Remounting keeps the warning dismissed.
      await act(async () => root.unmount());
      root = createRoot(container);
      loadGuard();
      await renderPolicy("session-dismiss-2");
      expect(warningBanner()).toBeNull();
    });

    it("still dismisses cleanly when browser storage is unavailable", async () => {
      const blocked = () => {
        throw new Error("storage blocked");
      };
      vi.stubGlobal("localStorage", { getItem: blocked, setItem: blocked });
      const guard = guardReady();
      bridgeMocks.getPrivacyPolicy.mockResolvedValueOnce(
        policyRecord({
          enabled: true,
          detector: "local_model",
          local_model_id: guard.id,
          min_confidence: 0.6,
        }),
      );
      bridgeMocks.listPrivacyModelInstallations.mockResolvedValueOnce({
        items: [guard],
      });
      await renderPolicy("session-blocked-storage");
      expect(warningBanner()).not.toBeNull();

      await click(actionButton("不再提醒"));
      expect(warningBanner()).toBeNull();
    });
  });
});
