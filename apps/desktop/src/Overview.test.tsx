// @vitest-environment happy-dom

import {
  act,
  cloneElement,
  isValidElement,
  type ComponentProps,
  type ReactElement,
  type ReactNode,
} from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const billingMocks = vi.hoisted(() => ({ getBillingSummary: vi.fn() }));
vi.mock("./pricing-bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./pricing-bridge")>()),
  getBillingSummary: billingMocks.getBillingSummary,
}));

// The star trail reads the week behind a day's numbers itself.
const usageMocks = vi.hoisted(() => ({ getUsageSummary: vi.fn() }));
vi.mock("./bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./bridge")>()),
  getUsageSummary: usageMocks.getUsageSummary,
}));

// Memo wrappers with the same prop checks count how often the star trail's
// panel and its disc actually render.
const trailRenders = vi.hoisted(() => ({ panel: 0, disc: 0 }));
vi.mock("./UsageStarTrail", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./UsageStarTrail")>();
  const { createElement, memo } = await import("react");
  return {
    ...actual,
    UsageStarTrail: memo(
      (props: Parameters<typeof actual.UsageStarTrail>[0]) => {
        trailRenders.panel += 1;
        return createElement(actual.UsageStarTrail, props);
      },
    ),
  };
});
vi.mock("@/components/StarTrailChart", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/components/StarTrailChart")>();
  const { createElement, memo } = await import("react");
  return {
    ...actual,
    StarTrailChart: memo(
      (props: Parameters<typeof actual.StarTrailChart>[0]) => {
        trailRenders.disc += 1;
        return createElement(actual.StarTrailChart, props);
      },
    ),
  };
});

vi.mock("recharts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("recharts")>();
  return {
    ...actual,
    // happy-dom never lays out, so give BarChart a fixed plot box.
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => (
      <div data-slot="chart-frame" style={{ width: 320, height: 160 }}>
        {isValidElement(children)
          ? cloneElement(
              children as ReactElement<{ width?: number; height?: number }>,
              { width: 320, height: 160 },
            )
          : children}
      </div>
    ),
  };
});

import { applyLocale } from "./i18n";
import type { AccessTokenCatalog } from "./AccessTokenManager";
import { browserSnapshot, type AppSnapshot } from "./core-model";
import { Overview, type ServiceCatalog } from "./Overview";
import { WorkspaceSnapshotProvider } from "./workspace-snapshots";
import {
  DAY_TRAIL_MODE_STORAGE_KEY,
  resetTrailWeekForTests,
} from "./UsageStarTrail";
import {
  DEFAULT_HIDDEN_MODULES,
  DEFAULT_OVERVIEW_LAYOUT,
  OVERVIEW_LAYOUT_STORAGE_KEY,
} from "./overview-layout";
import type { Service } from "./service-model";
import {
  aggregateUsage,
  DEFAULT_USAGE_RANGE_PRESET,
  emptyUsageSummary,
  emptyUsageTotals,
  localDayKey,
  resolveUsageWindow,
  type UsageGroup,
  type UsageRange,
  type UsageSummary,
} from "./usage-range";
import { customRangeLabel } from "@/components/UsageRangePicker";
import { settleClosedLayer } from "@/lib/test-layer-settle";

const readySnapshot: AppSnapshot = {
  app_version: "0.1.0",
  phase: "ready",
  pid: 42,
  ready: {
    event: "ready",
    core_version: "0.1.0",
    control_api_version: "v1",
    protocol_contract_version: "v1",
    inference_url: "http://127.0.0.1:8317",
    client_inference_url: "http://localhost:8317",
    control_url: "http://127.0.0.1:43117",
  },
  health: { status: "ok" },
  version: {
    core_version: "0.1.0",
    control_api_version: "v1",
    protocol_contract_version: "v1",
    build_commit: "unknown",
  },
  capabilities: {
    protocol_contract_version: "v1",
    protocols: [
      {
        id: "openai.responses",
        phase: "alpha",
        primary: true,
        streaming: true,
      },
    ],
    plan_types: [],
    conversion_engine: {
      name: "relaykit",
      version: null,
      available: false,
      edges: [],
    },
  },
  last_error: null,
  inference_port_fallback: null,
  inference_listen_active: null,
  restart_pending: false,
  recovery_attempt: 0,
  recovery_scheduled_in_ms: null,
};

const gateway: Service = {
  id: "service_gateway_01",
  name: "Primary gateway",
  kind: "newapi",
  enabled: true,
  models: ["gpt-5"],
  capabilities: [
    {
      protocol: "openai.responses",
      mode: "delegated",
      streaming: true,
    },
  ],
  http: {
    base_url: "https://gateway.example",
    auth: { scheme: "bearer" },
  },
  created_at: "2026-07-28T08:00:00Z",
  updated_at: "2026-07-28T08:00:00Z",
};

const readyCatalog: ServiceCatalog = {
  status: "ready",
  items: [gateway],
  error: null,
  stale: false,
};

const readyTokens: AccessTokenCatalog = {
  status: "ready",
  items: [
    {
      id: "token_01",
      name: "VS Code",
      hint: "astr_…K8Q2",
      source: "user",
      created_at: "2026-07-24T10:30:00Z",
      service_scope: "all",
      service_ids: [],
    },
  ],
  error: null,
  stale: false,
};

const orderedModules = DEFAULT_OVERVIEW_LAYOUT.filter((id) => id !== "system");
const shownModules = orderedModules.filter(
  (id) => !DEFAULT_HIDDEN_MODULES.includes(id),
);
const defaultLayout = {
  order: DEFAULT_OVERVIEW_LAYOUT,
  hidden: DEFAULT_HIDDEN_MODULES,
};

const now = new Date(2026, 8, 4, 21, 0, 0);
const sevenDayWindow = resolveUsageWindow("7d", now);
const oneDayWindow = resolveUsageWindow("1d", now);

function group(id: string | null, overrides: Partial<UsageGroup>): UsageGroup {
  return { ...emptyUsageTotals(), id, ...overrides };
}

function readySummary(overrides: Partial<UsageSummary> = {}): UsageSummary {
  return { ...emptyUsageSummary(sevenDayWindow), ...overrides };
}

/** Visible tooltip text; Radix also renders a hidden copy for readers. */
function tooltipTexts(): string[] {
  return [
    ...document.querySelectorAll<HTMLElement>("[data-slot='tooltip-content']"),
  ].map((node) => node.firstChild?.textContent ?? "");
}

async function hover(target: Element): Promise<void> {
  await act(async () => {
    target.dispatchEvent(
      new PointerEvent("pointermove", { bubbles: true, pointerType: "mouse" }),
    );
    // Row tooltips wait out a short delay before they open.
    await new Promise((resolve) => setTimeout(resolve, 450));
  });
}

async function unhover(target: Element): Promise<void> {
  // React derives pointer leave from pointerout and where the pointer went.
  await act(async () => {
    target.dispatchEvent(
      new PointerEvent("pointerout", {
        bubbles: true,
        pointerType: "mouse",
        relatedTarget: document.body,
      }),
    );
  });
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

describe("Overview", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    resetTrailWeekForTests();
    billingMocks.getBillingSummary.mockRejectedValue(
      new Error("billing unavailable"),
    );
    usageMocks.getUsageSummary.mockRejectedValue(
      new Error("usage unavailable"),
    );
    localStorage.removeItem(OVERVIEW_LAYOUT_STORAGE_KEY);
    localStorage.removeItem(DAY_TRAIL_MODE_STORAGE_KEY);
    (
      globalThis as typeof globalThis & {
        IS_REACT_ACT_ENVIRONMENT?: boolean;
      }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    localStorage.removeItem(OVERVIEW_LAYOUT_STORAGE_KEY);
    localStorage.removeItem(DAY_TRAIL_MODE_STORAGE_KEY);
  });

  async function renderOverview(
    overrides: Partial<ComponentProps<typeof Overview>> = {},
  ): Promise<{
    onOpenModelStats: ReturnType<typeof vi.fn>;
    onOpenRecords: ReturnType<typeof vi.fn>;
    onOpenService: ReturnType<typeof vi.fn>;
    onUsageRangeChange: ReturnType<typeof vi.fn>;
    onAddService: ReturnType<typeof vi.fn>;
    onManageServices: ReturnType<typeof vi.fn>;
    onManageTokens: ReturnType<typeof vi.fn>;
    onRestart: ReturnType<typeof vi.fn>;
  }> {
    const onOpenModelStats = overrides.onOpenModelStats
      ? vi.fn(overrides.onOpenModelStats)
      : vi.fn();
    const onOpenService = overrides.onOpenService
      ? vi.fn(overrides.onOpenService)
      : vi.fn();
    const onUsageRangeChange = overrides.onUsageRangeChange
      ? vi.fn(overrides.onUsageRangeChange)
      : vi.fn();
    const onOpenRecords = vi.fn();
    const onAddService = vi.fn();
    const onManageServices = vi.fn();
    const onManageTokens = vi.fn();
    const onRestart = vi.fn();
    await act(async () => {
      root.render(
        <WorkspaceSnapshotProvider sessionKey="session">
          <Overview
            catalog={overrides.catalog ?? readyCatalog}
            copyState="idle"
            isNativeApp={overrides.isNativeApp ?? true}
            isReady={overrides.isReady ?? true}
            isRestarting={overrides.isRestarting ?? false}
            onAddService={onAddService}
            onCopy={() => undefined}
            onManageServices={onManageServices}
            onManageTokens={onManageTokens}
            onOpenModelStats={onOpenModelStats}
            onOpenRecords={onOpenRecords}
            onOpenService={onOpenService}
            onRefreshServices={() => undefined}
            onRefresh={() => undefined}
            onRestart={onRestart}
            onUsageRangeChange={onUsageRangeChange}
            snapshot={
              overrides.snapshot === undefined
                ? readySnapshot
                : overrides.snapshot
            }
            tokenCatalog={overrides.tokenCatalog ?? readyTokens}
            usage={
              overrides.usage ?? {
                status: "ready",
                summary: emptyUsageSummary(resolveUsageWindow("1y", now)),
                error: null,
              }
            }
            usageRange={overrides.usageRange ?? "1y"}
          />
        </WorkspaceSnapshotProvider>,
      );
    });
    return {
      onOpenModelStats,
      onOpenRecords,
      onOpenService,
      onUsageRangeChange,
      onAddService,
      onManageServices,
      onManageTokens,
      onRestart,
    };
  }

  const emptyCatalog: ServiceCatalog = {
    status: "ready",
    items: [],
    error: null,
    stale: false,
  };
  const emptyTokens: AccessTokenCatalog = {
    status: "ready",
    items: [],
    error: null,
    stale: false,
  };

  const moduleOrder = () =>
    [...container.querySelectorAll<HTMLElement>("[data-ordered-item]")].map(
      (item) => item.dataset.orderedItem,
    );
  const layoutButton = (label: string) =>
    container.querySelector<HTMLButtonElement>(
      `button[aria-label="${label}"]`,
    )!;

  it("keeps the default layout free of reorder controls and moves providers and models together", async () => {
    await renderOverview();
    // Usage leads with the live crew under it; the request sky waits in the
    // editor.
    expect(moduleOrder()).toEqual(shownModules);
    expect(moduleOrder().slice(0, 2)).toEqual(["usage", "live-crew"]);
    expect(container.querySelector('[data-slot="request-sky"]')).toBeNull();
    expect(layoutButton("API 提供商与模型")).toBeNull();
    const providerPanel = container.querySelector(
      "[aria-labelledby='usage-by-service-heading']",
    );
    const modelPanel = container.querySelector(
      "[aria-labelledby='usage-by-model-heading']",
    );
    expect(providerPanel?.closest("[data-ordered-item]")).toBe(
      modelPanel?.closest("[data-ordered-item]"),
    );
    await act(async () => layoutButton("自定义布局").click());
    await act(async () =>
      layoutButton("API 提供商与模型").dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
      ),
    );
    expect(moduleOrder()).toEqual([
      "usage",
      "live-crew",
      "request-sky",
      "tokens",
      "providers-models",
      "access",
    ]);
    expect(
      container.querySelector("[aria-labelledby='usage-by-service-heading']"),
    ).toBe(providerPanel);
    expect(
      container.querySelector("[aria-labelledby='usage-by-model-heading']"),
    ).toBe(modelPanel);
    expect(document.activeElement).not.toBe(document.body);
    expect(
      JSON.parse(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)!),
    ).toEqual({
      order: [...moduleOrder(), "system"],
      hidden: ["request-sky"],
    });
    await act(async () => layoutButton("完成布局").click());
    expect(layoutButton("API 提供商与模型")).toBeNull();
    await act(async () => root.unmount());
    root = createRoot(container);
    await renderOverview();
    expect(moduleOrder()[2]).toBe("tokens");
    await act(async () => layoutButton("自定义布局").click());
    await act(async () => layoutButton("恢复默认布局").click());
    expect(moduleOrder()).toEqual(orderedModules);
    expect(
      JSON.parse(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)!),
    ).toEqual(defaultLayout);
  });

  it("persists module visibility and preserves hidden modules in the editable order", async () => {
    await renderOverview();
    expect(container.querySelector('[role="switch"]')).toBeNull();
    await act(async () => layoutButton("自定义布局").click());
    await act(async () => layoutButton("显示API 提供商与模型").click());
    expect(
      layoutButton("显示API 提供商与模型").getAttribute("aria-checked"),
    ).toBe("false");
    expect(
      container.querySelector("[aria-labelledby='usage-by-service-heading']"),
    ).toBeNull();
    expect(
      container.querySelector("[aria-labelledby='usage-by-model-heading']"),
    ).toBeNull();
    expect(moduleOrder()).toEqual(orderedModules);
    await act(async () =>
      layoutButton("API 提供商与模型").dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
      ),
    );
    expect(
      JSON.parse(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)!),
    ).toEqual({
      order: [
        "usage",
        "live-crew",
        "request-sky",
        "tokens",
        "providers-models",
        "access",
        "system",
      ],
      hidden: ["request-sky", "providers-models"],
    });
    await act(async () => layoutButton("完成布局").click());
    expect(moduleOrder()).toEqual(["usage", "live-crew", "tokens", "access"]);
    await act(async () => root.unmount());
    root = createRoot(container);
    await renderOverview();
    expect(moduleOrder()).toEqual(["usage", "live-crew", "tokens", "access"]);
    await act(async () => layoutButton("自定义布局").click());
    expect(moduleOrder()[4]).toBe("providers-models");
    await act(async () => layoutButton("显示API 提供商与模型").click());
    expect(
      container.querySelector("[aria-labelledby='usage-by-service-heading']"),
    ).not.toBeNull();
    expect(
      container.querySelector("[aria-labelledby='usage-by-model-heading']"),
    ).not.toBeNull();
    expect(moduleOrder()[4]).toBe("providers-models");
  });

  it("keeps customization reachable when every module is hidden and resets visibility with order", async () => {
    await renderOverview();
    await act(async () => layoutButton("自定义布局").click());
    for (const toggle of container.querySelectorAll<HTMLButtonElement>(
      '[role="switch"][aria-checked="true"]',
    )) {
      await act(async () => toggle.click());
    }
    expect(moduleOrder()).toEqual(orderedModules);
    expect(
      [...container.querySelectorAll('[role="switch"]')].every(
        (toggle) => toggle.getAttribute("aria-checked") === "false",
      ),
    ).toBe(true);
    await act(async () => layoutButton("完成布局").click());
    expect(moduleOrder()).toEqual([]);
    expect(container.textContent).toContain("所有模块已隐藏");
    await act(async () => button("自定义布局").click());
    expect(moduleOrder()).toEqual(orderedModules);
    expect(layoutButton("恢复默认布局").disabled).toBe(false);
    await act(async () => layoutButton("恢复默认布局").click());
    expect(
      [
        ...container.querySelectorAll('[role="switch"][aria-checked="false"]'),
      ].map((toggle) => toggle.getAttribute("aria-label")),
    ).toEqual(["显示今天的请求"]);
    expect(
      JSON.parse(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)!),
    ).toEqual(defaultLayout);
    await act(async () => layoutButton("完成布局").click());
    expect(moduleOrder()).toEqual(shownModules);
  });

  it("loads legacy orders with every module visible but the optional ones", async () => {
    // Saved before the live crew and the request sky.
    const order = ["system", "access", "tokens", "providers-models", "usage"];
    localStorage.setItem(OVERVIEW_LAYOUT_STORAGE_KEY, JSON.stringify(order));
    await renderOverview();
    // The live crew joins after usage, shown.
    expect(moduleOrder()).toEqual([
      "access",
      "tokens",
      "providers-models",
      "usage",
      "live-crew",
    ]);
    await act(async () => layoutButton("自定义布局").click());
    expect(
      [
        ...container.querySelectorAll('[role="switch"][aria-checked="false"]'),
      ].map((toggle) => toggle.getAttribute("aria-label")),
    ).toEqual(["显示今天的请求"]);
  });

  it("ignores unknown hidden modules and adds new ones, hiding the optional ones", async () => {
    localStorage.setItem(
      OVERVIEW_LAYOUT_STORAGE_KEY,
      JSON.stringify({
        order: ["tokens", "tokens", "obsolete"],
        hidden: ["tokens", "tokens", "obsolete", null],
      }),
    );
    await renderOverview();
    expect(moduleOrder()).toEqual([
      "usage",
      "live-crew",
      "providers-models",
      "access",
    ]);
    await act(async () => layoutButton("自定义布局").click());
    expect(moduleOrder()).toEqual([
      "usage",
      "live-crew",
      "request-sky",
      "providers-models",
      "tokens",
      "access",
    ]);
    expect(
      container.querySelectorAll('[role="switch"][aria-checked="false"]'),
    ).toHaveLength(2);
  });

  it("starts the request sky hidden in a layout that showed it before", async () => {
    localStorage.setItem(
      OVERVIEW_LAYOUT_STORAGE_KEY,
      JSON.stringify({
        order: ["sky", "tokens", "usage", "access", "providers-models"],
        hidden: ["access"],
      }),
    );
    await renderOverview();
    expect(moduleOrder()).toEqual([
      "tokens",
      "usage",
      "live-crew",
      "providers-models",
    ]);
    expect(container.querySelector('[data-slot="request-sky"]')).toBeNull();

    // The editor still offers it, after the module it follows by default.
    await act(async () => layoutButton("自定义布局").click());
    expect(moduleOrder()).toEqual([
      "tokens",
      "usage",
      "live-crew",
      "request-sky",
      "access",
      "providers-models",
    ]);
    await act(async () => layoutButton("显示今天的请求").click());
    await act(async () => layoutButton("完成布局").click());
    expect(moduleOrder()).toEqual([
      "tokens",
      "usage",
      "live-crew",
      "request-sky",
      "providers-models",
    ]);
    expect(
      container.querySelector('[data-slot="request-sky"] h2')?.textContent,
    ).toBe("今天的请求");
    expect(
      JSON.parse(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)!).hidden,
    ).toEqual(["access"]);
  });

  it("collapses system details by default and expands them from the heading", async () => {
    await renderOverview();
    const details = container
      .querySelector("#system-details-heading")
      ?.closest("details");
    expect(details?.open).toBe(false);
    await act(async () => details?.querySelector("summary")?.click());
    expect(details?.open).toBe(true);
    expect(details?.textContent).toContain("协议能力");
  });

  it("puts the usage view and range in the page header row", async () => {
    await renderOverview();
    const header = container.querySelector('[data-slot="page-header"]');
    expect(header?.querySelector('[aria-label="用量展示方式"]')).not.toBeNull();
    expect(header?.querySelector('[aria-label="用量区间"]')).not.toBeNull();
    expect(header?.querySelector('[aria-label="统计说明"]')).not.toBeNull();
    // The sidebar already shows a ready gateway, and the overview reads
    // itself again on return, on a timer and when the window shows.
    expect(header?.textContent).not.toContain("网关正常运行");
    expect(header?.querySelector('[aria-label="刷新"]')).toBeNull();

    localStorage.setItem(
      OVERVIEW_LAYOUT_STORAGE_KEY,
      JSON.stringify({
        order: DEFAULT_OVERVIEW_LAYOUT,
        hidden: [...DEFAULT_HIDDEN_MODULES, "usage"],
      }),
    );
    await act(async () => root.unmount());
    root = createRoot(container);
    await renderOverview();
    const hidden = container.querySelector('[data-slot="page-header"]');
    expect(hidden?.querySelector('[data-slot="overview-toolbar"]')).toBeNull();
    expect(hidden?.querySelector('[aria-label="统计说明"]')).toBeNull();
  });

  it("lets an empty workspace restore its hidden system module", async () => {
    localStorage.setItem(
      OVERVIEW_LAYOUT_STORAGE_KEY,
      JSON.stringify({ order: DEFAULT_OVERVIEW_LAYOUT, hidden: ["system"] }),
    );
    await renderOverview({ catalog: emptyCatalog, tokenCatalog: emptyTokens });
    expect(container.querySelector("#system-details-heading")).toBeNull();
    await act(async () => layoutButton("自定义布局").click());
    await act(async () => layoutButton("显示系统详情").click());
    await act(async () => layoutButton("完成布局").click());
    expect(container.querySelector("#system-details-heading")).not.toBeNull();
    expect(container.querySelector("#usage-heading")).not.toBeNull();
  });

  it.each(["not json", "{}", '["tokens","tokens","obsolete"]'])(
    "recovers missing or invalid saved modules: %s",
    async (saved) => {
      localStorage.setItem(OVERVIEW_LAYOUT_STORAGE_KEY, saved);
      await renderOverview();
      expect(new Set(moduleOrder())).toEqual(new Set(shownModules));
      expect(moduleOrder()).toHaveLength(shownModules.length);
      expect(moduleOrder()[0]).toBe("usage");
    },
  );

  it("keeps reordering usable and reports unavailable storage", async () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("storage unavailable");
      },
      setItem: () => {
        throw new Error("storage unavailable");
      },
    });
    await renderOverview();
    expect(moduleOrder()).toEqual(shownModules);
    await act(async () => layoutButton("自定义布局").click());
    await act(async () =>
      layoutButton("API 提供商与模型").dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
      ),
    );
    expect(moduleOrder()[3]).toBe("tokens");
    expect(container.querySelector("[role='alert']")?.textContent).toContain(
      "无法保存到本机",
    );
    await act(async () => layoutButton("显示API 提供商与模型").click());
    expect(
      container.querySelector("[aria-labelledby='usage-by-service-heading']"),
    ).toBeNull();
    expect(
      layoutButton("显示API 提供商与模型").getAttribute("aria-checked"),
    ).toBe("false");
    expect(container.querySelector("[role='alert']")?.textContent).toContain(
      "无法保存到本机",
    );
  });

  it.each(["drop", "drop-down", "Escape", "pointercancel"])(
    "handles dragging modules of different heights: %s",
    async (finish) => {
      // The crew and the sky go last so the tall usage panels stay above the
      // dragged row.
      const saved = [
        "usage",
        "providers-models",
        "tokens",
        "access",
        "live-crew",
        "request-sky",
      ];
      const savedLayout = JSON.stringify({
        order: [...saved, "system"],
        hidden: [],
      });
      localStorage.setItem(OVERVIEW_LAYOUT_STORAGE_KEY, savedLayout);
      await renderOverview();
      await act(async () => layoutButton("自定义布局").click());
      const list = container.querySelector<HTMLOListElement>(
        'ol[aria-label="自定义布局"]',
      )!;
      const rows = () => [
        ...list.querySelectorAll<HTMLElement>("[data-ordered-item]"),
      ];
      const heights: Record<string, number> = {
        "live-crew": 280,
        "request-sky": 316,
        usage: 380,
        "providers-models": 440,
        tokens: 240,
        access: 80,
        system: 200,
      };
      const scroller = container.querySelector<HTMLElement>(
        '[data-slot="overview-content"]',
      )!;
      scroller.style.overflowY = "auto";
      scroller.scrollTop = 400;
      Object.defineProperty(scroller, "clientHeight", {
        configurable: true,
        value: 600,
      });
      vi.spyOn(scroller, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 100, 800, 600),
      );
      list.setPointerCapture = vi.fn();
      list.hasPointerCapture = () => false;
      vi.spyOn(list, "getBoundingClientRect").mockImplementation(
        () => new DOMRect(0, 100 - scroller.scrollTop, 800, 1400),
      );
      for (const row of rows()) {
        Object.defineProperty(row, "offsetHeight", {
          configurable: true,
          get: () =>
            list.dataset.sorting === "true"
              ? Math.min(154, heights[row.dataset.orderedItem!])
              : heights[row.dataset.orderedItem!],
        });
        Object.defineProperty(row, "offsetTop", {
          configurable: true,
          get: () =>
            (parseFloat(list.style.paddingTop) || 0) +
            rows()
              .slice(0, rows().indexOf(row))
              .reduce((total, other) => total + other.offsetHeight + 12, 0),
        });
        vi.spyOn(row, "getBoundingClientRect").mockImplementation(
          () =>
            new DOMRect(
              0,
              100 - scroller.scrollTop + row.offsetTop,
              800,
              row.offsetHeight,
            ),
        );
        vi.spyOn(
          row.querySelector("button")!,
          "getBoundingClientRect",
        ).mockImplementation(
          () =>
            new DOMRect(0, 100 - scroller.scrollTop + row.offsetTop, 28, 28),
        );
      }
      const handle = layoutButton("请求状态与访问令牌");
      await act(async () =>
        handle.dispatchEvent(
          new PointerEvent("pointerdown", {
            bubbles: true,
            pointerId: 1,
            button: 0,
            clientX: 15,
            clientY: handle.getBoundingClientRect().top + 10,
          }),
        ),
      );
      const originalContent = container.querySelector(
        "[data-testid='token-usage-panel']",
      );
      await act(async () =>
        list.dispatchEvent(
          new PointerEvent("pointermove", {
            bubbles: true,
            pointerId: 1,
            clientX: 15,
            clientY: handle.getBoundingClientRect().top + 16,
          }),
        ),
      );
      expect(moduleOrder()).toEqual(saved);
      expect(list.style.paddingTop).toBe("0px");
      expect(scroller.scrollTop).toBe(0);
      expect(
        [
          ...container.querySelectorAll<HTMLElement>(
            '[data-slot="ordered-module-content"]',
          ),
        ].every((element) => element.classList.contains("max-h-28")),
      ).toBe(true);
      expect(container.querySelector("[data-testid='token-usage-panel']")).toBe(
        originalContent,
      );
      await act(async () =>
        list.dispatchEvent(
          new PointerEvent("pointermove", {
            bubbles: true,
            pointerId: 1,
            clientX: 15,
            clientY:
              finish === "drop-down"
                ? rows().at(-1)!.getBoundingClientRect().bottom
                : rows()[0].getBoundingClientRect().top + 5,
          }),
        ),
      );
      expect(
        finish === "drop-down" ? moduleOrder().at(-1) : moduleOrder()[0],
      ).toBe("tokens");
      expect(localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY)).toBe(
        savedLayout,
      );
      await act(async () => {
        if (finish === "Escape") {
          handle.dispatchEvent(
            new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
          );
        } else {
          list.dispatchEvent(
            new PointerEvent(
              finish.startsWith("drop") ? "pointerup" : "pointercancel",
              { bubbles: true, pointerId: 1 },
            ),
          );
        }
      });
      expect(moduleOrder()[0]).toBe(finish === "drop" ? "tokens" : "usage");
      if (finish === "drop-down") expect(moduleOrder().at(-1)).toBe("tokens");
      expect(container.querySelector("[data-drop-slot]")).toBeNull();
      if (!finish.startsWith("drop")) expect(scroller.scrollTop).toBe(400);
      expect(
        [
          ...container.querySelectorAll<HTMLElement>(
            '[data-slot="ordered-module-content"]',
          ),
        ].every((element) => !element.classList.contains("max-h-28")),
      ).toBe(true);
      expect(container.querySelector("[data-testid='token-usage-panel']")).toBe(
        originalContent,
      );
      expect(
        localStorage.getItem(OVERVIEW_LAYOUT_STORAGE_KEY) !== savedLayout,
      ).toBe(finish.startsWith("drop"));
    },
  );

  it("keeps normal overview modules for an empty workspace", async () => {
    const { onAddService } = await renderOverview({
      catalog: emptyCatalog,
      tokenCatalog: emptyTokens,
    });
    expect(moduleOrder()).toEqual(shownModules);
    expect(container.querySelector("#usage-heading")).not.toBeNull();
    expect(container.textContent).not.toContain("欢迎使用 AstrLink");
    await act(async () => button("添加 API 提供商").click());
    expect(onAddService).toHaveBeenCalledOnce();
  });

  it("previews the normal overview without a separate welcome page", async () => {
    await renderOverview({
      catalog: { ...emptyCatalog, status: "blocked" },
      tokenCatalog: { ...emptyTokens, status: "blocked" },
      snapshot: browserSnapshot(),
      isReady: false,
      isNativeApp: false,
      usage: { status: "blocked", summary: null, error: null },
    });
    expect(moduleOrder()).toEqual(shownModules);
    expect(container.textContent).toContain("浏览器预览");
    expect(container.textContent).not.toContain("欢迎使用 AstrLink");
    expect(container.textContent).not.toContain("重启网关");
  });

  it("shows catalog loading inside the normal overview", async () => {
    await renderOverview({
      catalog: { ...emptyCatalog, status: "loading" },
      tokenCatalog: { ...emptyTokens, status: "loading" },
    });
    expect(moduleOrder()).toEqual(shownModules);
    expect(container.querySelector("[data-slot='loading-state']")).toBeTruthy();
    expect(container.textContent).not.toContain("欢迎使用 AstrLink");
  });

  it("shows gateway failure and preserves the restart action", async () => {
    const { onRestart } = await renderOverview({
      catalog: { ...emptyCatalog, status: "blocked" },
      tokenCatalog: { ...emptyTokens, status: "blocked" },
      snapshot: {
        ...readySnapshot,
        phase: "error",
        ready: null,
        last_error: "连接失败",
      },
      isReady: false,
    });
    expect(container.querySelector("[role='alert']")?.textContent).toBe(
      "连接失败",
    );
    expect(container.textContent).not.toContain("欢迎使用 AstrLink");
    expect(container.textContent).not.toContain("创建访问令牌");
    await act(async () => button("重启网关").click());
    expect(onRestart).toHaveBeenCalledOnce();
    await renderOverview({
      catalog: { ...emptyCatalog, status: "blocked" },
      tokenCatalog: { ...emptyTokens, status: "blocked" },
      snapshot: { ...readySnapshot, phase: "stopping", ready: null },
      isReady: false,
      isRestarting: true,
    });
    expect(button("重启中…").disabled).toBe(true);
  });

  it("offers a restart while saved settings wait for one", async () => {
    await renderOverview();
    expect(container.textContent).not.toContain("重启以应用设置");
    const { onRestart } = await renderOverview({
      snapshot: { ...readySnapshot, restart_pending: true },
    });
    expect(container.textContent).not.toContain("重启网关");
    await act(async () => button("重启以应用设置").click());
    expect(onRestart).toHaveBeenCalledOnce();
  });

  it("keeps historical usage visible after services and tokens are removed", async () => {
    await renderOverview({
      catalog: emptyCatalog,
      tokenCatalog: emptyTokens,
      usage: {
        status: "ready",
        summary: readySummary({
          totals: { ...emptyUsageTotals(), requests: 12 },
        }),
        error: null,
      },
    });
    expect(container.querySelector("#usage-heading")).toBeTruthy();
    expect(
      container.querySelector("[data-slot='metric-group']")?.textContent,
    ).toContain("12");
  });

  it("shows catalog and usage errors in the normal overview", async () => {
    await renderOverview({
      catalog: { ...emptyCatalog, status: "error", error: "目录读取失败" },
      tokenCatalog: emptyTokens,
      usage: { status: "error", summary: null, error: "用量读取失败" },
    });
    expect(container.textContent).toContain("目录读取失败");
    expect(container.textContent).toContain("用量读取失败");
    expect(button("重试").disabled).toBe(false);
  });

  it("shows range usage with compact metrics and billing", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          totals: {
            ...emptyUsageTotals(),
            requests: 4,
            failed_requests: 2,
            input_tokens: 100,
            output_tokens: 20,
            total_tokens: 120,
            cache_read_tokens: 40,
            cache_sample_read_tokens: 40,
            cache_sample_input_tokens: 100,
          },
          by_service: [
            group("service_gateway_01", {
              requests: 4,
              input_tokens: 100,
              output_tokens: 20,
              total_tokens: 120,
            }),
          ],
          by_model: [
            group("gpt-4o", {
              requests: 3,
              input_tokens: 80,
              output_tokens: 16,
              total_tokens: 96,
            }),
            group(null, {
              requests: 1,
              input_tokens: 20,
              output_tokens: 4,
              total_tokens: 24,
            }),
          ],
        }),
        error: null,
      },
    });

    expect(container.textContent).toContain("用量");
    expect(container.textContent).toContain("请求数");
    expect(container.textContent).toContain("总 Token");
    expect(container.textContent).toContain("缓存命中率");
    expect(container.textContent).toContain("输入 100");
    expect(container.textContent).toContain("输出 20");
    expect(container.textContent).toContain("40%");
    expect(container.textContent).toContain("折算金额");
    expect(container.textContent).toContain("按 API 提供商");
    expect(container.textContent).toContain("按模型");
    expect(container.textContent).toContain("Primary gateway");
    expect(container.textContent).toContain("gpt-4o");
    expect(container.textContent).toContain("未知模型");
    expect(container.textContent).not.toContain("上游服务");
    expect(container.textContent).not.toContain("连接 AstrLink");
  });

  it("ranks access tokens by total tokens without sort controls", async () => {
    const tokenCatalog: AccessTokenCatalog = {
      ...readyTokens,
      items: [
        readyTokens.items[0],
        {
          id: "token_02",
          name: "Terminal",
          hint: "astr_…T2",
          source: "user",
          created_at: "2026-07-25T10:30:00Z",
          service_scope: "all",
          service_ids: [],
        },
        {
          id: "token_03",
          name: "CI",
          hint: "astr_…C3",
          source: "user",
          created_at: "2026-07-26T10:30:00Z",
          service_scope: "all",
          service_ids: [],
        },
      ],
    };
    const summary = readySummary({
      by_token: [
        group("token_01", { total_tokens: 100, requests: 1 }),
        group("token_02", { total_tokens: 100, requests: 3 }),
        group("token_03", { total_tokens: 50, requests: 5 }),
      ],
    });
    await renderOverview({
      tokenCatalog,
      usage: { status: "ready", summary, error: null },
    });

    const panel = container.querySelector<HTMLElement>(
      "[data-testid='token-usage-panel']",
    )!;
    const rowNames = () =>
      [
        ...panel.querySelectorAll<HTMLElement>(
          "[data-testid='token-usage-row'] [data-slot='token-usage-name']",
        ),
      ].map((node) => node.textContent);

    expect(panel.querySelector("[aria-pressed]")).toBeNull();
    expect(panel.textContent).toContain("按 Token 排序");
    // Equal token totals fall back to request count.
    expect(rowNames()).toEqual(["Terminal", "VS Code", "CI"]);
  });

  it("shows each provider's and model's cost beside its calls", async () => {
    const amounts = (amount_usd: string, requests: number) => ({
      amount_usd,
      priced: requests,
      unpriced: 0,
      pending: 0,
      revalued: 0,
      requests,
    });
    billingMocks.getBillingSummary.mockResolvedValue({
      from: sevenDayWindow.from,
      to: sevenDayWindow.to,
      ...amounts("3.5", 6),
      by_model: [
        { provider: "openai", model: "gpt-5", ...amounts("3", 4) },
        { provider: "azure", model: "gpt-5", ...amounts("0.5", 1) },
        {
          provider: "",
          model: "gpt-4o",
          ...amounts("0", 1),
          priced: 0,
          unpriced: 1,
        },
      ],
      by_token: [{ token_id: "token_01", ...amounts("3.5", 6) }],
      by_service: [{ service_id: "service_gateway_01", ...amounts("3.5", 6) }],
    });
    await renderOverview({
      usageRange: "7d",
      usage: {
        status: "ready",
        error: null,
        summary: readySummary({
          by_service: [
            group("service_gateway_01", { requests: 6, total_tokens: 500 }),
          ],
          by_model: [
            group("gpt-5", { requests: 5, total_tokens: 400 }),
            group("gpt-4o", { requests: 1, total_tokens: 100 }),
          ],
        }),
      },
    });
    const details = (heading: string) =>
      [
        ...container.querySelectorAll<HTMLElement>(
          `[aria-labelledby='${heading}'] [data-slot='paginated-list-items'] .text-micro`,
        ),
      ].map((node) => node.textContent);

    // The range total leads the metrics.
    expect(container.textContent).toContain("$3.50");
    expect(details("usage-by-service-heading")).toEqual(["6 次 · $3.50"]);
    // Both official prices of a model add up; an unpriced one shows no amount.
    expect(details("usage-by-model-heading")).toEqual(["5 次 · $3.50", "1 次"]);
  });

  it("reports an unread token catalog as unknown instead of empty", async () => {
    await renderOverview({
      tokenCatalog: { status: "blocked", items: [], error: null, stale: false },
      usage: {
        status: "ready",
        summary: readySummary({
          by_token: [group("token_01", { total_tokens: 100, requests: 1 })],
        }),
        error: null,
      },
    });

    const panel = container.querySelector<HTMLElement>(
      "[data-testid='token-usage-panel']",
    )!;
    expect(panel.textContent).toContain("网关就绪后显示访问令牌用量。");
    expect(panel.textContent).toContain("当前没有可用的访问令牌目录数据。");
    expect(panel.textContent).not.toContain("该区间没有访问令牌用量");
  });

  it("suppresses retained token figures after a failed refresh", async () => {
    await renderOverview({
      usage: {
        status: "error",
        summary: readySummary({
          by_token: [group("token_01", { total_tokens: 100, requests: 2 })],
        }),
        error: "boom",
      },
    });

    const panel = container.querySelector<HTMLElement>(
      "[data-testid='token-usage-panel']",
    )!;
    expect(panel.textContent).toContain("等待刷新");
    expect(panel.textContent).toContain("—");
    expect(panel.textContent).not.toContain("100");
    expect(panel.textContent).not.toContain("2 次请求");
  });

  it("opens on the star trail for the default range and keeps a picked view", async () => {
    expect(DEFAULT_USAGE_RANGE_PRESET).toBe("1d");
    const day = emptyUsageSummary(
      resolveUsageWindow(DEFAULT_USAGE_RANGE_PRESET, now),
    );
    const usage = { status: "ready" as const, summary: day, error: null };
    const { onUsageRangeChange } = await renderOverview({
      usage,
      usageRange: DEFAULT_USAGE_RANGE_PRESET,
    });
    expect(button("星轨").getAttribute("data-state")).toBe("on");
    expect(
      container.querySelector("[data-slot='usage-star-trail']"),
    ).not.toBeNull();
    expect(
      container.querySelector("[data-slot='activity-heatmap']"),
    ).toBeNull();
    expect(onUsageRangeChange).not.toHaveBeenCalled();
    expect(
      container.querySelector('[aria-label="用量区间"]')?.textContent,
    ).toBe("近 24 小时");

    // A view picked by hand outlives leaving the overview.
    await act(async () => button("图表").click());
    await act(async () =>
      root.render(
        <WorkspaceSnapshotProvider sessionKey="session">
          <div />
        </WorkspaceSnapshotProvider>,
      ),
    );
    await renderOverview({ usage, usageRange: DEFAULT_USAGE_RANGE_PRESET });
    expect(button("图表").getAttribute("data-state")).toBe("on");
    expect(button("星轨").getAttribute("data-state")).toBe("off");
  });

  it("opens a yearly range on the heatmap and reports range switches", async () => {
    const { onUsageRangeChange } = await renderOverview();
    expect(button("热力图").getAttribute("data-state")).toBe("on");
    expect(
      container.querySelectorAll("[data-slot='activity-cell']"),
    ).toHaveLength(365);

    const trigger = container.querySelector<HTMLButtonElement>(
      'button[aria-label="用量区间"]',
    )!;
    expect(trigger.textContent).toBe("近一年");
    const openPicker = async () => {
      await act(async () => trigger.click());
      return document.querySelector<HTMLElement>(
        '[data-slot="usage-range-picker"]',
      )!;
    };
    let picker = await openPicker();
    // A calendar of one or seven days says less than a bar chart.
    const options = [
      ...picker.querySelectorAll<HTMLButtonElement>("button[aria-pressed]"),
    ];
    expect(options.map((option) => option.textContent)).toEqual([
      "近 30 天",
      "近 90 天",
      "近一年",
    ]);
    expect(document.activeElement?.textContent).toBe("近一年");
    await act(async () => {
      options.find((option) => option.textContent === "近 30 天")!.click();
    });
    expect(onUsageRangeChange).toHaveBeenLastCalledWith("30d");
    expect(
      document.querySelector('[data-slot="usage-range-picker"]'),
    ).toBeNull();

    // Custom days open on the range shown and apply only a readable span.
    picker = await openPicker();
    const [start, end] = [
      ...picker.querySelectorAll<HTMLInputElement>('input[type="date"]'),
    ];
    expect(end.value).toBe(localDayKey(new Date()));
    const type = async (input: HTMLInputElement, value: string) => {
      await act(async () => {
        Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        )!.set!.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    };
    await type(start, "2026-08-31");
    await type(end, "2026-08-01");
    const apply = [...picker.querySelectorAll("button")].find(
      (candidate) => candidate.textContent === "应用",
    )!;
    await act(async () => apply.click());
    expect(picker.querySelector('[role="alert"]')?.textContent).toBe(
      "结束日期要在开始日期当天或之后",
    );
    expect(onUsageRangeChange).toHaveBeenCalledTimes(1);
    await type(start, "2026-08-01");
    await type(end, "2026-08-31");
    await act(async () => apply.click());
    expect(onUsageRangeChange).toHaveBeenLastCalledWith({
      from: "2026-08-01",
      to: "2026-08-31",
    });
  });

  it("labels a custom range by its days and keeps it in either view", async () => {
    const range = { from: "2026-08-01", to: "2026-08-31" };
    const window = resolveUsageWindow(range, now);
    await renderOverview({
      usageRange: range,
      usage: {
        status: "ready",
        summary: emptyUsageSummary(window),
        error: null,
      },
    });
    expect(
      container.querySelector('button[aria-label="用量区间"]')?.textContent,
    ).toBe(customRangeLabel(range, "今天"));
    expect(
      container.querySelectorAll("[data-slot='activity-cell']"),
    ).toHaveLength(31);
    await act(async () => button("图表").click());
    expect(
      container.querySelectorAll(
        "[data-testid='usage-day'][data-series='input']",
      ),
    ).toHaveLength(31);
  });

  it("pages the two usage cards independently without dropping rows or rescaling bars", async () => {
    const services = Array.from({ length: 7 }, (_, index) => ({
      ...gateway,
      id: `service_${index}`,
      name: `Provider ${index + 1}`,
    }));
    const models = Array.from({ length: 14 }, (_, index) =>
      group(`model-${index + 1}`, {
        requests: 14 - index,
        total_tokens: (14 - index) * 100,
      }),
    );
    await renderOverview({
      catalog: { ...readyCatalog, items: services },
      usage: {
        status: "ready",
        error: null,
        summary: readySummary({
          by_service: services.map((service, index) =>
            group(service.id, {
              requests: 7 - index,
              total_tokens: (7 - index) * 100,
            }),
          ),
          by_model: models,
        }),
      },
    });

    const serviceCard = container.querySelector<HTMLElement>(
      '[aria-labelledby="usage-by-service-heading"]',
    )!;
    const modelCard = container.querySelector<HTMLElement>(
      '[aria-labelledby="usage-by-model-heading"]',
    )!;
    const labels = (card: HTMLElement) =>
      [
        ...card.querySelectorAll(
          '[data-slot="paginated-list-items"] [data-slot="breakdown-label"]',
        ),
      ].map((node) => node.textContent);
    const next = (card: HTMLElement) =>
      card.querySelector<HTMLButtonElement>('button[aria-label="下一页"]')!;

    expect(labels(serviceCard)).toEqual(
      services.slice(0, 5).map((service) => service.name),
    );
    expect(labels(modelCard)).toEqual(
      models.slice(0, 5).map((model) => model.id),
    );
    const allModelLabels = labels(modelCard);
    await act(async () => next(modelCard).click());
    allModelLabels.push(...labels(modelCard));
    expect(labels(serviceCard)).toEqual(
      services.slice(0, 5).map((service) => service.name),
    );
    const firstBar = modelCard.querySelector<HTMLElement>(
      '[data-slot="paginated-list-items"] [aria-hidden="true"] > span[style]',
    )!;
    expect(Number.parseFloat(firstBar.style.width)).toBeCloseTo(
      (900 / 1400) * 100,
      0,
    );
    await act(async () => next(modelCard).click());
    allModelLabels.push(...labels(modelCard));
    expect(allModelLabels).toEqual(models.map((model) => model.id));
    expect(next(modelCard).disabled).toBe(true);
    await act(async () => next(serviceCard).click());
    expect(labels(serviceCard)).toEqual(
      services.slice(5).map((service) => service.name),
    );
    expect(labels(modelCard)).toEqual(
      models.slice(10).map((model) => model.id),
    );
    expect(next(serviceCard).disabled).toBe(true);
    expect(button("热力图").getAttribute("data-state")).toBe("on");
  });

  it("keeps card pages valid after refresh and resets them when the usage range changes", async () => {
    const models = Array.from({ length: 12 }, (_, index) =>
      group(`model-${index + 1}`, {
        requests: 12 - index,
        total_tokens: 1200 - index * 100,
      }),
    );
    const usage = {
      status: "ready" as const,
      error: null,
      summary: readySummary({ by_model: models }),
    };
    await renderOverview({ usage });
    const card = () =>
      container.querySelector<HTMLElement>(
        '[aria-labelledby="usage-by-model-heading"]',
      )!;
    const next = () =>
      card().querySelector<HTMLButtonElement>('button[aria-label="下一页"]')!;
    await act(async () => next().click());
    await act(async () => next().click());
    expect(card().textContent).toContain("model-12");

    await renderOverview({
      usage: {
        ...usage,
        summary: readySummary({ by_model: models.slice(0, 2) }),
      },
    });
    expect(card().textContent).toContain("model-1");
    expect(card().querySelector("nav")).toBeNull();
    await renderOverview({ usage });
    expect(card().textContent).not.toContain("model-12");
    await act(async () => next().click());
    expect(card().textContent).toContain("model-6");

    await renderOverview({ usage, usageRange: "30d" });
    expect(card().textContent).toContain("model-1");
    expect(card().textContent).not.toContain("model-6");
  });

  it("switches between heatmap and chart without changing the selected range", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("30d", now));
    summary.by_day[0] = {
      ...summary.by_day[0],
      requests: 2,
      total_tokens: 100,
    };
    summary.by_day[1] = { ...summary.by_day[1], failed_requests: 4 };
    const { onUsageRangeChange } = await renderOverview({
      usageRange: "30d",
      usage: { status: "ready", summary, error: null },
    });
    await act(async () => button("热力图").click());
    const cells = [
      ...container.querySelectorAll<HTMLButtonElement>(
        "[data-slot='activity-cell']",
      ),
    ];
    expect(cells).toHaveLength(30);
    expect(cells[0].getAttribute("data-level")).toBe("4");
    expect(cells[1].getAttribute("data-level")).toBe("0");
    expect(cells[0].getAttribute("aria-label")).toContain("100 Token");
    expect(() => button("请求数")).toThrow();
    expect(container.textContent).toContain("2 / 30 天有活动");
    const footer = container.querySelector("[data-slot='activity-detail']")!;
    const caption = footer.textContent;
    await act(async () => cells[0].focus());
    await act(async () => {
      cells[0].dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
      );
    });
    expect(document.activeElement).toBe(cells[1]);
    expect(document.querySelector('[role="tooltip"]')?.textContent).toContain(
      "4 次失败",
    );
    expect(footer.textContent).toBe(caption);
    await act(async () => button("图表").click());
    expect(
      container.querySelector("[data-slot='activity-heatmap']"),
    ).toBeNull();
    expect(
      container.querySelectorAll(
        "[data-testid='usage-day'][data-series='input']",
      ),
    ).toHaveLength(30);
    expect(onUsageRangeChange).not.toHaveBeenCalled();
  });

  it("switches to the star trail on a day and offers a day, a week or a month", async () => {
    const { onUsageRangeChange } = await renderOverview();
    await act(async () => button("星轨").click());
    expect(onUsageRangeChange).toHaveBeenLastCalledWith("1d");
    expect(button("星轨").getAttribute("data-state")).toBe("on");
    const month = emptyUsageSummary(resolveUsageWindow("30d", now));
    const { onUsageRangeChange: onMonthChange } = await renderOverview({
      usageRange: "30d",
      usage: { status: "ready", summary: month, error: null },
    });
    expect(
      container.querySelectorAll("[data-slot='star-trail-arc']"),
    ).toHaveLength(0);
    expect(
      container.querySelector("[data-slot='usage-star-trail']")?.textContent,
    ).toContain("所选区间暂无请求");
    expect(
      container.querySelector("[data-slot='star-trail-models']"),
    ).toBeNull();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('button[aria-label="用量区间"]')!
        .click(),
    );
    const picker = document.querySelector<HTMLElement>(
      '[data-slot="usage-range-picker"]',
    )!;
    expect(
      [
        ...picker.querySelectorAll<HTMLButtonElement>("button[aria-pressed]"),
      ].map((option) => option.textContent),
    ).toEqual(["近 24 小时", "近 7 天", "近 30 天"]);
    expect(picker.querySelector('input[type="date"]')).toBeNull();
    await act(async () => {
      [...picker.querySelectorAll<HTMLButtonElement>("button[aria-pressed]")]
        .find((option) => option.textContent === "近 7 天")!
        .click();
    });
    expect(onMonthChange).toHaveBeenLastCalledWith("7d");
    await settleClosedLayer();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('button[aria-label="统计说明"]')!
        .click(),
    );
    expect(document.body.textContent).toContain("星轨的每一圈是一天");
    expect(document.body.textContent).not.toContain("热力图颜色越深");

    // A week stays a week; leaving and coming back keeps the range.
    const week = emptyUsageSummary(resolveUsageWindow("7d", now));
    const { onUsageRangeChange: onWeekChange } = await renderOverview({
      usageRange: "7d",
      usage: { status: "ready", summary: week, error: null },
    });
    await act(async () => button("图表").click());
    await act(async () => button("星轨").click());
    expect(onWeekChange).not.toHaveBeenCalled();
  });

  it("holds the star trail's numbers in its panel and the tiles elsewhere", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("30d", new Date()));
    const last = summary.by_day.length - 1;
    summary.totals = {
      ...emptyUsageTotals(),
      requests: 1101,
      input_tokens: 600,
      output_tokens: 200,
      total_tokens: 800,
    };
    summary.by_day[last] = { ...summary.by_day[last], requests: 24 };
    summary.by_model = [
      group("gpt-5.5", { requests: 1101, total_tokens: 800 }),
    ];
    summary.by_hour_model = [
      {
        date: summary.by_day[last].date,
        hour: 9,
        model: "gpt-5.5",
        requests: 24,
        total_tokens: 800,
      },
    ];
    await renderOverview({
      usageRange: "30d",
      usage: { status: "ready", summary, error: null },
    });
    const groups = () =>
      container.querySelectorAll("[data-slot='metric-group']");
    const trail = container.querySelector("[data-slot='usage-star-trail']")!;
    expect(groups()).toHaveLength(1);
    expect(trail.contains(groups()[0])).toBe(true);
    expect(
      [...groups()[0].querySelectorAll("dt")].map((label) => label.textContent),
    ).toEqual(["请求数", "总 Token", "缓存命中率", "折算金额"]);
    expect(groups()[0].querySelectorAll("svg")).toHaveLength(0);
    const details = [...groups()[0].querySelectorAll("dd + dd")].map(
      (detail) => detail.textContent,
    );
    expect(details).toEqual(["今天 24 次", "输入 600 · 输出 200"]);
    expect(
      trail.querySelector("[data-slot='star-trail-models']"),
    ).not.toBeNull();

    // The chart keeps its four tiles above the panel, without today's count.
    await act(async () => button("图表").click());
    expect(
      container.querySelector("[data-slot='usage-star-trail']"),
    ).toBeNull();
    expect(groups()).toHaveLength(1);
    expect(groups()[0].querySelectorAll("svg")).toHaveLength(4);
    expect(groups()[0].textContent).not.toContain("今天");
  });

  it("draws a day as a ring per model and leaves out today's count", async () => {
    localStorage.setItem(DAY_TRAIL_MODE_STORAGE_KEY, "models");
    const summary = emptyUsageSummary(oneDayWindow);
    const today = summary.by_day.at(-1)!.date;
    const models = [
      "gpt-5.5",
      "claude-opus-5-5",
      "glm-5.3",
      "gemini-3-pro",
      "kimi-k3",
      "qwen-4",
      "deepseek-v4",
    ];
    summary.totals = {
      ...emptyUsageTotals(),
      requests: 28,
      total_tokens: 2800,
    };
    summary.by_day = summary.by_day.map((day) =>
      day.date === today ? { ...day, requests: 28 } : day,
    );
    summary.by_model = models.map((id, index) =>
      group(id, { total_tokens: 700 - index * 100, requests: 7 - index }),
    );
    summary.by_hour_model = models.map((model, index) => ({
      date: today,
      hour: 8 + index,
      model,
      requests: 7 - index,
      total_tokens: 700 - index * 100,
    }));
    await renderOverview({
      usageRange: "1d",
      usage: { status: "ready", summary, error: null },
    });
    const trail = container.querySelector("[data-slot='usage-star-trail']")!;
    expect(
      trail.querySelector("[aria-label^='星轨：近 24 小时']"),
    ).not.toBeNull();
    // Five named rings, the busiest outermost, and one muted ring for the rest.
    const arc = (hour: number, ring: number | "rest") =>
      trail.querySelector<SVGPathElement>(
        `[data-slot='star-trail-arc'][data-keys~='${today}T${hour}/${ring}']`,
      );
    const rows = [
      ...trail.querySelectorAll<HTMLElement>("[data-slot='star-trail-model']"),
    ];
    expect(rows).toHaveLength(6);
    rows.slice(0, 5).forEach((row, index) => {
      const bar = row.querySelector("[data-slot='star-trail-model-bar']")!;
      expect(bar.getAttribute("style")).toContain(
        `background: ${arc(8 + index, index)!.getAttribute("stroke")}`,
      );
    });
    for (const hour of [13, 14])
      expect(arc(hour, "rest")!.getAttribute("stroke")).toBe(
        "var(--muted-foreground)",
      );
    // The day's requests already are today's.
    const details = [
      ...trail.querySelectorAll("[data-slot='metric-group'] dd + dd"),
    ].map((detail) => detail.textContent);
    expect(details.some((detail) => detail?.startsWith("今天"))).toBe(false);

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('button[aria-label="统计说明"]')!
        .click(),
    );
    expect(document.body.textContent).toContain("每一圈是一个模型");
  });

  it("draws the week behind a day's numbers until a ring per model is picked", async () => {
    const day = emptyUsageSummary(oneDayWindow);
    const today = day.by_day.at(-1)!.date;
    day.totals = { ...emptyUsageTotals(), requests: 3, total_tokens: 300 };
    day.by_model = [group("gpt-5.5", { requests: 3, total_tokens: 300 })];
    day.by_hour_model = [
      {
        date: today,
        hour: 9,
        model: "gpt-5.5",
        requests: 3,
        total_tokens: 300,
      },
    ];
    const week = emptyUsageSummary(resolveUsageWindow("7d", now));
    const days = week.by_day.map((bucket) => bucket.date);
    week.by_hour_model = [
      {
        date: days[0],
        hour: 22,
        model: "gpt-5.5",
        requests: 1,
        total_tokens: 90,
      },
      {
        date: today,
        hour: 9,
        model: "gpt-5.5",
        requests: 3,
        total_tokens: 300,
      },
    ];
    week.by_model = [
      group("claude-opus-5-5", { requests: 9, total_tokens: 900 }),
      group("gpt-5.5", { requests: 4, total_tokens: 390 }),
    ];
    week.by_hour_model.push({
      date: days[1],
      hour: 13,
      model: "claude-opus-5-5",
      requests: 9,
      total_tokens: 900,
    });
    usageMocks.getUsageSummary.mockResolvedValue(week);
    await renderOverview({
      usageRange: "1d",
      usage: { status: "ready", summary: day, error: null },
    });
    const trail = container.querySelector("[data-slot='usage-star-trail']")!;
    // A ring a day for the week, today outermost; the numbers stay the day's.
    expect(usageMocks.getUsageSummary).toHaveBeenCalledWith(
      expect.objectContaining({ preset: "7d" }),
    );
    expect(trail.querySelector("[aria-label^='星轨：每天']")).not.toBeNull();
    const keys = [
      ...trail.querySelectorAll("[data-slot='star-trail-arc']"),
    ].flatMap((arc) => arc.getAttribute("data-keys")!.split(" "));
    expect(keys.sort()).toEqual(
      [`${days[0]}T22`, `${days[1]}T13`, `${today}T9`].sort(),
    );
    // A model only the week used keeps its color, not the muted one.
    expect(
      trail
        .querySelector(`[data-keys~='${days[1]}T13']`)
        ?.getAttribute("stroke"),
    ).toBe("var(--model-series-1)");
    expect(
      trail.querySelector("[data-slot='metric-group']")?.textContent,
    ).toContain("3");

    // Nothing on the page switches it; the help does.
    expect(
      [...document.querySelectorAll("button")].some((candidate) =>
        candidate.textContent?.includes("每圈"),
      ),
    ).toBe(false);
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('button[aria-label="统计说明"]')!
        .click(),
    );
    expect(document.body.textContent).toContain("每一圈是一天");
    await act(async () => button("改成每圈一个模型").click());
    expect(localStorage.getItem(DAY_TRAIL_MODE_STORAGE_KEY)).toBe("models");
    expect(document.body.textContent).toContain("每一圈是一个模型");
    expect(button("改成每圈一天")).toBeTruthy();
    expect(
      trail.querySelector("[aria-label^='星轨：近 24 小时']"),
    ).not.toBeNull();
    expect(
      trail.querySelector(
        `[data-slot='star-trail-arc'][data-keys~='${today}T9/0']`,
      ),
    ).not.toBeNull();
  });

  it("keeps big numbers short and on one line in the star trail's panel", async () => {
    billingMocks.getBillingSummary.mockResolvedValue({
      from: "",
      to: "",
      amount_usd: "12345.67",
      priced: 9,
      unpriced: 0,
      pending: 0,
      revalued: 0,
      requests: 9,
      by_model: [],
      by_token: [],
      by_service: [],
    });
    const summary = emptyUsageSummary(resolveUsageWindow("30d", new Date()));
    summary.totals = {
      ...emptyUsageTotals(),
      requests: 1_234_567,
      input_tokens: 1_200_000_000,
      output_tokens: 30_000_000,
      total_tokens: 1_230_000_000,
      cache_read_tokens: 1_200_000_000,
      cache_sample_read_tokens: 1_200_000_000,
      cache_sample_input_tokens: 1_200_000_000,
    };
    summary.by_model = [
      group("gpt-5.5", { requests: 1_000_000, total_tokens: 987_000_000 }),
    ];
    summary.by_hour_model = [
      {
        date: summary.by_day[0].date,
        hour: 9,
        model: "gpt-5.5",
        requests: 1_000_000,
        total_tokens: 987_000_000,
      },
    ];
    await renderOverview({
      usageRange: "30d",
      usage: { status: "ready", summary, error: null },
    });
    await act(async () => {});

    const row = container.querySelector("[data-slot='metric-group']")!;
    // Two by two in a narrow column, four across once it has the room.
    expect(row.className).toContain("grid-cols-2");
    expect(row.className).toContain("@min-[35rem]:grid-cols-4");
    const values = [...row.querySelectorAll("dt + dd")];
    expect(values.map((value) => value.textContent)).toEqual([
      "123万",
      "12.3亿",
      "100%",
      "$12,346",
    ]);
    for (const value of values) expect(value.className).toContain("truncate");
    expect(values[0].getAttribute("title")).toBe("1,234,567");
    expect(values[1].querySelector("[title]")?.getAttribute("title")).toBe(
      "1,230,000,000",
    );
    expect(values[3].getAttribute("title")).toContain("$12,345.67");

    const tokens = row.querySelectorAll("dd + dd")[1];
    expect(tokens.className).toContain("truncate");
    expect(tokens.textContent).toBe("输入 12亿 · 输出 3000万");
    expect(tokens.querySelector("[title]")?.getAttribute("title")).toBe(
      "输入 1,200,000,000 · 输出 30,000,000",
    );
    const model = container.querySelector("[data-slot='star-trail-model']")!;
    expect(model.textContent).toContain("9.87亿");
  });

  it("renders the star trail's disc again only for a new read", async () => {
    let settle: (value: unknown) => void = () => undefined;
    billingMocks.getBillingSummary.mockReturnValue(
      new Promise((resolve) => {
        settle = resolve;
      }),
    );
    const summary = emptyUsageSummary(resolveUsageWindow("30d", now));
    summary.by_model = [group("gpt-5.5", { requests: 3, total_tokens: 90 })];
    summary.by_hour_model = [
      {
        date: summary.by_day[3].date,
        hour: 9,
        model: "gpt-5.5",
        requests: 3,
        total_tokens: 90,
      },
    ];
    const usage = { status: "ready" as const, summary, error: null };
    await renderOverview({ usageRange: "30d", usage });
    const rendered = { ...trailRenders };

    // The overview drawing again for anything else leaves the panel alone.
    await renderOverview({ usageRange: "30d", usage });
    expect(trailRenders).toEqual(rendered);

    // The cost arriving changes the numbers, not the disc.
    const amounts = {
      amount_usd: "212.69",
      priced: 3,
      unpriced: 0,
      pending: 0,
      revalued: 0,
      requests: 3,
    };
    await act(async () =>
      settle({
        from: summary.window.from,
        to: summary.window.to,
        ...amounts,
        by_model: [],
        by_token: [],
        by_service: [],
      }),
    );
    expect(
      container.querySelector("[data-slot='metric-group']")?.textContent,
    ).toContain("$212.69");
    expect(trailRenders.panel).toBe(rendered.panel + 1);
    expect(trailRenders.disc).toBe(rendered.disc);
  });

  it("colors each lit hour like its model in the list and splits clients into 100%", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("30d", now));
    const days = summary.by_day.map((day) => day.date);
    const models = [
      "gpt-5.5",
      "claude-opus-5-5",
      "glm-5.3",
      "gemini-3-pro",
      "kimi-k3",
      "qwen-4",
    ];
    summary.by_model = [
      ...models.map((id, index) =>
        group(id, { total_tokens: 600 - index * 100, requests: index + 1 }),
      ),
      group(null, { total_tokens: 5, requests: 1 }),
    ];
    summary.by_hour_model = models.map((model, index) => ({
      date: days[29 - index],
      hour: 9 + index,
      model,
      requests: index + 1,
      total_tokens: 600 - index * 100,
    }));
    summary.by_client = [
      group("claude_code", { total_tokens: 1000 }),
      group("codex", { total_tokens: 900 }),
      group(null, { total_tokens: 205 }),
    ];
    await renderOverview({
      usageRange: "30d",
      usage: { status: "ready", summary, error: null },
    });
    await act(async () => button("星轨").click());

    const rows = [
      ...container.querySelectorAll<HTMLElement>(
        "[data-slot='star-trail-model']",
      ),
    ];
    expect(rows).toHaveLength(6);
    expect(rows[5].textContent).toContain("其他 2 个模型");
    const arcOf = (index: number) =>
      container.querySelector(
        `[data-slot='star-trail-arc'][data-keys~='${days[29 - index]}T${9 + index}']`,
      )!;
    rows.slice(0, 5).forEach((row, index) => {
      expect(row.getAttribute("data-model")).toBe(models[index]);
      const bar = row.querySelector<HTMLElement>(
        "[data-slot='star-trail-model-bar']",
      )!;
      expect(bar.getAttribute("style")).toContain(
        `background: ${arcOf(index).getAttribute("stroke")}`,
      );
    });
    // The sixth model is not in the list, so its hour takes the rest's color.
    expect(arcOf(5).getAttribute("stroke")).toBe("var(--muted-foreground)");
    expect(arcOf(5).getAttribute("stroke-opacity")).toBe("1");

    const chips = [
      ...container.querySelectorAll("[data-slot='star-trail-client-chips'] li"),
    ];
    expect(chips.at(-1)?.textContent).toContain("未知客户端");
    expect(
      chips
        .map((chip) => Number(/(\d+)%/.exec(chip.textContent ?? "")![1]))
        .reduce((sum, value) => sum + value, 0),
    ).toBe(100);

    const chart = container.querySelector("[data-slot='star-trail-chart']")!;
    expect(chart.getAttribute("aria-label")).toBe("星轨：每天每小时的请求");
    expect(chart.textContent).toContain("最忙的是");
    const latest = chart.querySelector<HTMLButtonElement>(
      "[data-slot='star-trail-hour'][tabindex='0']",
    )!;
    await act(async () => latest.focus());
    expect(document.querySelector('[role="tooltip"]')?.textContent).toContain(
      "主要用 gpt-5.5",
    );
    await act(async () => {
      latest.dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }),
      );
    });
    expect(document.activeElement?.getAttribute("aria-label")).toContain(
      "claude-opus-5-5",
    );
    expect(document.querySelector('[role="tooltip"]')?.textContent).toContain(
      "2 次请求",
    );
  });

  it("refreshes cached calendar labels when language or summary data changes", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("1y", now));
    const usage = { status: "ready" as const, summary, error: null };
    await renderOverview({ usage, usageRange: "1y" });
    const firstLabel = () =>
      container
        .querySelector('[data-slot="activity-cell"]')
        ?.getAttribute("aria-label");
    expect(firstLabel()).toContain("2025年9月5日");
    try {
      await act(async () => applyLocale("en"));
      expect(firstLabel()).toContain("Sep 5, 2025");
      await renderOverview({
        usage: {
          ...usage,
          summary: {
            ...summary,
            by_day: summary.by_day.map((day, index) =>
              index === 0 ? { ...day, total_tokens: 999 } : day,
            ),
          },
        },
        usageRange: "1y",
      });
      expect(firstLabel()).toContain("999 Token");
    } finally {
      await act(async () => applyLocale("zh-CN"));
    }
    expect(firstLabel()).toContain("2025年9月5日");
    expect(firstLabel()).toContain("999 Token");
  });

  it("aligns a full year by weekday and supports keyboard navigation across weeks", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("1y", now));
    await renderOverview({
      usageRange: "1y",
      usage: { status: "ready", summary, error: null },
    });
    await act(async () => button("热力图").click());
    const cells = [
      ...container.querySelectorAll<HTMLButtonElement>(
        "[data-slot='activity-cell']",
      ),
    ];
    expect(cells).toHaveLength(365);
    expect(cells[0].style.gridRow).toBe("6"); // Friday, 2025-09-05; weeks start Monday.
    expect(cells[0].style.gridColumn).toBe("1");
    expect(cells[3].style.gridRow).toBe("2");
    expect(cells[3].style.gridColumn).toBe("2");
    await act(async () => {
      cells[0].focus();
      cells[0].dispatchEvent(
        new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }),
      );
    });
    expect(document.activeElement).toBe(cells[7]);
    expect(cells.filter((cell) => cell.tabIndex === 0)).toHaveLength(1);
  });

  it.each([1600, 1000, 700, 320])(
    "fits one year calendar to %i px without losing dates or keyboard navigation",
    async (width) => {
      const summary = emptyUsageSummary(resolveUsageWindow("1y", now));
      const measure = vi
        .spyOn(HTMLElement.prototype, "getBoundingClientRect")
        .mockReturnValue(new DOMRect(0, 0, width, 160));
      try {
        await renderOverview({
          usageRange: "1y",
          usage: { status: "ready", summary, error: null },
        });
        await act(async () => button("热力图").click());
      } finally {
        measure.mockRestore();
      }
      const bands = [
        ...container.querySelectorAll<HTMLElement>(
          "[data-slot='activity-calendar']",
        ),
      ];
      expect(bands).toHaveLength(1);
      for (const band of bands) {
        const [, columns, cellWidth] = band.style.gridTemplateColumns
          .match(/repeat\((\d+), ([\d.]+)px\)/)!
          .map(Number);
        const rowHeight = Number(
          band.style.gridTemplateRows.match(/repeat\(7, ([\d.]+)px\)/)?.[1],
        );
        const gap = Number.parseFloat(band.style.gap);
        expect(cellWidth).toBeGreaterThanOrEqual(8);
        expect(rowHeight).toBeGreaterThanOrEqual(8);
        expect(rowHeight).toBeLessThanOrEqual(Math.min(22, cellWidth));
        // Gaps tighten before cells drop under ten pixels.
        expect(gap).toBe(width >= 1000 ? 3 : 2);
        // Panels are filled edge to edge; only below pointable cells does
        // the calendar scroll instead.
        const minimumWidth = columns * 8 + (columns - 1) * 2;
        expect(columns * cellWidth + (columns - 1) * gap).toBeCloseTo(
          Math.max(minimumWidth, width - 28 - gap),
        );
      }
      const cells = [
        ...container.querySelectorAll<HTMLButtonElement>(
          "[data-slot='activity-cell']",
        ),
      ];
      expect(cells.map((cell) => cell.dataset.date)).toEqual(
        summary.by_day.map((day) => day.date),
      );
      const target = cells[7];
      const previousWeek = cells[cells.indexOf(target) - 7];
      await act(async () => {
        previousWeek.focus();
        previousWeek.dispatchEvent(
          new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }),
        );
      });
      expect(document.activeElement).toBe(target);
      expect(cells.filter((cell) => cell.tabIndex === 0)).toHaveLength(1);
    },
  );

  it("gives the chart back the range picked by hand after the heatmap and star trail", async () => {
    let range: UsageRange = "1d";
    const rerender = () =>
      renderOverview({
        onUsageRangeChange: (next) => {
          range = next;
        },
        usage: {
          status: "ready",
          summary: emptyUsageSummary(resolveUsageWindow(range, now)),
          error: null,
        },
        usageRange: range,
      });
    const rangeLabel = () =>
      container.querySelector('button[aria-label="用量区间"]')?.textContent;
    const pick = async (label: string) => {
      await act(async () =>
        container
          .querySelector<HTMLButtonElement>('button[aria-label="用量区间"]')!
          .click(),
      );
      await act(async () => {
        [
          ...document.querySelectorAll<HTMLButtonElement>(
            '[data-slot="usage-range-picker"] button[aria-pressed]',
          ),
        ]
          .find((option) => option.textContent === label)!
          .click();
      });
      await settleClosedLayer();
      await rerender();
    };
    const show = async (view: string) => {
      await act(async () => button(view).click());
      await rerender();
    };

    await rerender();
    await show("图表");
    expect(rangeLabel()).toBe("近 24 小时");
    // A day or a week has no calendar, so the heatmap borrows a year.
    await show("热力图");
    expect(rangeLabel()).toBe("近一年");
    await show("图表");
    expect(rangeLabel()).toBe("近 24 小时");

    await pick("近 90 天");
    await show("星轨");
    expect(rangeLabel()).toBe("近 24 小时");
    await show("热力图");
    expect(rangeLabel()).toBe("近 90 天");
    await show("图表");
    expect(rangeLabel()).toBe("近 90 天");

    // A year picked by hand on the heatmap stays a year on the chart.
    await pick("近一年");
    await show("图表");
    expect(rangeLabel()).toBe("近一年");
  });

  it("switches hourly heatmaps to a yearly calendar and hides cells after failure", async () => {
    const { onUsageRangeChange } = await renderOverview({
      usageRange: "1d",
      usage: {
        status: "ready",
        summary: emptyUsageSummary(oneDayWindow),
        error: null,
      },
    });
    // A day opens on the star trail.
    expect(button("星轨").getAttribute("data-state")).toBe("on");
    expect(
      container.querySelector('[aria-label="用量区间"]')?.textContent,
    ).toBe("近 24 小时");
    await act(async () => button("热力图").click());
    expect(onUsageRangeChange).toHaveBeenCalledWith("1y");
    await renderOverview({
      usageRange: "1y",
      usage: {
        status: "ready",
        summary: emptyUsageSummary(resolveUsageWindow("1y", now)),
        error: null,
      },
    });
    expect(
      container.querySelectorAll("[data-slot='activity-cell']"),
    ).toHaveLength(365);
    expect(container.textContent).toContain("所选区间暂无请求");
    await renderOverview({
      usage: { status: "error", summary: readySummary(), error: "加载失败" },
    });
    expect(
      container.querySelectorAll("[data-slot='activity-cell']"),
    ).toHaveLength(0);
    expect(container.textContent).toContain("暂时无法加载用量趋势");
  });

  it("charts one bar group per day in the window", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        summary: aggregateUsage([], sevenDayWindow, false),
        error: null,
      },
    });
    await act(async () => button("图表").click());

    const days = [
      ...container.querySelectorAll(
        "[data-testid='usage-day'][data-series='input']",
      ),
    ];
    expect(days).toHaveLength(7);
    expect(days.map((day) => day.getAttribute("data-date"))).toEqual([
      "2026-08-29",
      "2026-08-30",
      "2026-08-31",
      "2026-09-01",
      "2026-09-02",
      "2026-09-03",
      "2026-09-04",
    ]);
    // No traffic yet, so every bar sits on the baseline.
    expect(days.every((day) => Number(day.getAttribute("height")) === 0)).toBe(
      true,
    );
    expect(container.textContent).toContain("按日 Token");
    expect(container.textContent).toContain("输入");
    expect(container.textContent).toContain("输出");
    expect(container.textContent).toContain("缓存读取");
    expect(container.textContent).toContain("缓存写入");
    expect(container.textContent).toContain("所选区间暂无请求");
  });

  it("charts one stacked bar per hour when the range is today", async () => {
    await renderOverview({
      usageRange: "1d",
      usage: {
        status: "ready",
        summary: emptyUsageSummary(oneDayWindow),
        error: null,
      },
    });
    await act(async () => button("图表").click());

    const hours = [
      ...container.querySelectorAll(
        "[data-testid='usage-day'][data-series='input']",
      ),
    ];
    expect(hours).toHaveLength(24);
    expect(hours.map((hour) => hour.getAttribute("data-hour"))).toEqual([
      "22",
      "23",
      ...[...Array(22).keys()].map(String),
    ]);
    expect(hours[0]?.getAttribute("data-date")).toBe("2026-09-03");
    expect(hours.at(-1)?.getAttribute("data-date")).toBe("2026-09-04");
    expect(hours.at(-1)?.getAttribute("data-hour")).toBe("21");
    expect(
      hours.every((hour) => Number(hour.getAttribute("height")) === 0),
    ).toBe(true);
    expect(container.textContent).toContain("按小时 Token");
    expect(container.textContent).not.toContain("按日 Token");
    await act(async () =>
      (
        container.querySelector(
          'button[aria-label="统计说明"]',
        ) as HTMLButtonElement
      ).click(),
    );
    expect(document.body.textContent).toContain(
      "统计过去 24 小时内已记录的请求与 Token",
    );
    expect(container.textContent).not.toContain("按本机日历日统计");
  });

  it("shows an hour detail card on hover", async () => {
    const hours = emptyUsageSummary(oneDayWindow).by_hour.map((bucket) =>
      bucket.hour === 9
        ? {
            ...bucket,
            requests: 21,
            failed_requests: 2,
            input_tokens: 2_117_100,
            output_tokens: 15_700,
            cache_read_tokens: 1_905_390,
            cache_sample_read_tokens: 1_905_390,
            cache_sample_input_tokens: 2_117_100,
            cache_write_tokens: 8_000,
            total_tokens: 2_132_800,
          }
        : bucket,
    );
    await renderOverview({
      usageRange: "1d",
      usage: {
        status: "ready",
        summary: {
          ...emptyUsageSummary(oneDayWindow),
          totals: {
            ...emptyUsageTotals(),
            requests: 21,
            failed_requests: 2,
            input_tokens: 2_117_100,
            output_tokens: 15_700,
            cache_read_tokens: 1_905_390,
            cache_write_tokens: 8_000,
            cache_sample_read_tokens: 1_905_390,
            cache_sample_input_tokens: 2_117_100,
            total_tokens: 2_132_800,
          },
          by_hour: hours,
        },
        error: null,
      },
    });

    await act(async () => button("图表").click());
    const hour = container.querySelector(
      "[data-testid='usage-day'][data-series='input'][data-date='2026-09-04'][data-hour='9']",
    );
    if (!(hour instanceof SVGElement)) {
      throw new Error("Missing busy hour bar");
    }
    expect(Number(hour.getAttribute("height"))).toBeGreaterThan(0);

    const hoverX =
      Number(hour.getAttribute("x")) + Number(hour.getAttribute("width")) / 2;
    const hoverY =
      Number(hour.getAttribute("y")) +
      Math.max(Number(hour.getAttribute("height")) / 2, 4);
    const surface = container.querySelector(".recharts-surface");
    if (!surface) throw new Error("Missing chart surface");

    await act(async () => {
      surface.dispatchEvent(
        new MouseEvent("mousemove", {
          bubbles: true,
          clientX: hoverX,
          clientY: hoverY,
        }),
      );
      await Promise.resolve();
    });

    const card = document.querySelector("[data-slot='usage-day-tooltip']");
    expect(card?.textContent).toContain("2026年9月4日 09:00");
    expect(card?.textContent).toContain("213.28万 Token（2,132,800）");
    expect(card?.textContent).toContain("21 次请求");
    expect(card?.textContent).toContain("2 次失败");
  });

  it("shows a day detail card on hover", async () => {
    const days = emptyUsageSummary(sevenDayWindow).by_day.map((bucket) =>
      bucket.date === "2026-09-04"
        ? {
            ...bucket,
            requests: 362,
            failed_requests: 3,
            input_tokens: 46_350_581,
            output_tokens: 296_114,
            cache_read_tokens: 18_540_232,
            cache_sample_read_tokens: 18_540_232,
            cache_sample_input_tokens: 46_350_581,
            cache_write_tokens: 800_000,
            total_tokens: 46_646_695,
          }
        : bucket,
    );
    await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          totals: {
            ...emptyUsageTotals(),
            requests: 362,
            failed_requests: 3,
            input_tokens: 46_350_581,
            output_tokens: 296_114,
            total_tokens: 46_646_695,
          },
          by_day: days,
        }),
        error: null,
      },
    });

    await act(async () => button("图表").click());
    const segments = [
      ...container.querySelectorAll(
        "[data-testid='usage-day'][data-date='2026-09-04']",
      ),
    ];
    expect(
      segments.map((segment) => segment.getAttribute("data-series")),
    ).toEqual(["input", "output", "cache_write", "cache_read"]);
    expect(segments.map((segment) => segment.getAttribute("fill"))).toEqual([
      "var(--primary)",
      "var(--violet)",
      "var(--warning)",
      "var(--success)",
    ]);
    const day = segments.find(
      (segment) => segment.getAttribute("data-series") === "input",
    );
    if (!(day instanceof SVGElement)) {
      throw new Error("Missing busy day bar");
    }
    expect(Number(day.getAttribute("height"))).toBeGreaterThan(0);

    // Recharts maps client coordinates onto the plot; happy-dom reports the
    // surface at (0, 0), so the bar's SVG x/y is the hover point.
    const hoverX =
      Number(day.getAttribute("x")) + Number(day.getAttribute("width")) / 2;
    const hoverY =
      Number(day.getAttribute("y")) +
      Math.max(Number(day.getAttribute("height")) / 2, 4);
    const surface = container.querySelector(".recharts-surface");
    if (!surface) throw new Error("Missing chart surface");

    await act(async () => {
      surface.dispatchEvent(
        new MouseEvent("mousemove", {
          bubbles: true,
          clientX: hoverX,
          clientY: hoverY,
        }),
      );
      await Promise.resolve();
    });

    const card = document.querySelector("[data-slot='usage-day-tooltip']");
    expect(card?.textContent).toContain("2026年9月4日");
    expect(card?.closest("[data-slot='panel']")).toBeNull();
    expect(document.body.contains(card)).toBe(true);
    expect(card).toBeInstanceOf(HTMLElement);
    if (card instanceof HTMLElement) {
      expect(card.style.position).toBe("fixed");
      expect(card.style.transform).toBe("");
      expect(card.className).toContain("w-max");
    }
    expect(card?.textContent).toContain("4664.67万 Token（46,646,695）");
    expect(card?.textContent).toContain("362 次请求");
    expect(card?.textContent).toContain("3 次失败");
    expect(card?.textContent).toContain("输入: 4635.06万");
    expect(card?.textContent).toContain("输出: 29.61万");
    expect(card?.textContent).toContain("缓存读取: 1854.02万");
    expect(card?.textContent).toContain("缓存写入: 80万");
    expect(card?.textContent).toContain("缓存命中率: 40%");
  });

  it("localizes large numbers and keeps the exact value in the title", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          totals: {
            ...emptyUsageTotals(),
            requests: 362,
            input_tokens: 46_350_581,
            output_tokens: 296_114,
            total_tokens: 46_646_695,
          },
          by_day: [
            {
              date: "2026-09-04",
              ...emptyUsageTotals(),
              requests: 362,
              total_tokens: 46_646_695,
            },
          ],
          by_model: [
            group("claude-fable-5", {
              requests: 105,
              total_tokens: 22_714_604,
            }),
          ],
        }),
        error: null,
      },
    });

    expect(container.textContent).toContain("4664.67万");
    expect(container.textContent).toContain("输入 4635.06万");
    expect(container.textContent).toContain("输出 29.61万");
    expect(container.textContent).toContain("2271.46万");
    expect(container.textContent).toContain("105 次");

    // Grouped digits belong in the hover title, never in the rendered value.
    const values = [...container.querySelectorAll("strong, span.tabular-nums")];
    expect(values.map((node) => node.textContent)).not.toContain("46,646,695");
    const totalTokens = values.find((node) => node.textContent === "4664.67万");
    expect(totalTokens?.getAttribute("title")).toBe("46,646,695");
  });

  it("covers retained usage with a loading overlay while refreshing", async () => {
    await renderOverview({
      usage: {
        status: "loading",
        summary: readySummary({
          totals: {
            ...emptyUsageTotals(),
            requests: 1380,
            total_tokens: 85_178_700,
          },
        }),
        error: null,
      },
    });

    const overlay = container.querySelector("[data-slot='usage-loading']");
    expect(overlay?.textContent).toContain("统计中");
    expect(container.querySelector("[data-slot='loading-state']")).toBeTruthy();
    expect(container.textContent).toContain("1,380");
    expect(container.textContent).toContain("8517.87万");
    expect(
      [...container.querySelectorAll("[data-slot='badge']")].some((node) =>
        node.textContent?.includes("统计中"),
      ),
    ).toBe(false);
  });

  it("shows a usage skeleton on the first load", async () => {
    await renderOverview({
      usage: { status: "loading", summary: null, error: null },
    });

    expect(
      container.querySelector("[data-slot='usage-skeleton']"),
    ).toBeTruthy();
    expect(container.querySelector("[data-testid='usage-day']")).toBeNull();
    expect(container.querySelector("[data-slot='usage-loading']")).toBeNull();
  });

  it("replaces retained metrics and the chart with unavailable states after a refresh fails", async () => {
    await renderOverview({
      usage: {
        status: "error",
        summary: readySummary({
          totals: {
            ...emptyUsageTotals(),
            requests: 747,
            total_tokens: 44_062_250,
          },
          by_model: [
            group("gpt-5", { requests: 747, total_tokens: 44_062_250 }),
          ],
        }),
        error: "统计服务暂时不可用",
      },
    });

    expect(container.querySelector("[role='alert']")?.textContent).toBe(
      "统计服务暂时不可用",
    );
    expect(container.textContent).toContain("暂时无法加载用量趋势");
    expect(
      container.querySelector("[data-slot='metric-group']")?.textContent,
    ).not.toContain("747");
    expect(container.querySelector("[data-testid='usage-day']")).toBeNull();
    expect(container.textContent).not.toContain("所选区间暂无请求");
    expect(container.textContent).not.toContain("1 个模型");
  });

  it("reports how many records a capped range scanned", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({ capped: true, scanned_records: 4000 }),
        error: null,
      },
    });

    expect(container.textContent).toContain("仅统计最近 4,000 条");
  });

  it("shows empty usage states when the range has no successful requests", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        error: null,
        summary: readySummary({
          by_service: [group(null, { failed_requests: 1 })],
          by_model: [group(null, {}), group("claude-haiku-4-5", {})],
        }),
      },
    });

    expect(container.textContent).toContain("所选区间没有成功请求");
    expect(container.textContent).not.toContain("Primary gateway");
    expect(container.textContent).not.toContain("尚未添加 API 提供商");
    expect(container.querySelector("[data-slot='breakdown-row']")).toBeNull();
  });

  it("charts calls by outcome and opens the records behind a bar or the legend", async () => {
    const summary = readySummary({
      totals: { ...emptyUsageTotals(), requests: 6, failed_requests: 2 },
      status_counts: {
        succeeded: 6,
        failed: 2,
        blocked: 1,
        cancelled: 0,
        pending: 1,
      },
    });
    summary.by_day[5] = { ...summary.by_day[5], requests: 6 };
    summary.by_day[6] = { ...summary.by_day[6], failed_requests: 2 };
    const { onOpenRecords } = await renderOverview({
      usageRange: "7d",
      usage: { status: "ready", summary, error: null },
    });
    const panel = container.querySelector<HTMLElement>(
      "[data-testid='request-status-panel']",
    )!;
    const legend = (status: string) =>
      panel.querySelector<HTMLButtonElement>(
        `button[data-status="${status}"]`,
      )!;

    expect(panel.textContent).toContain("共 10 次");
    expect(legend("succeeded").textContent).toBe("完成6");
    expect(legend("failed").textContent).toBe("失败2");
    // Outcomes the days do not split are named under the chart.
    expect(panel.textContent).toContain("已拦截 1 次");
    expect(panel.textContent).toContain("进行中 1 次");
    expect(panel.textContent).not.toContain("已取消");
    expect(
      panel.querySelectorAll(
        "[data-testid='status-day'][data-status='failed']",
      ),
    ).toHaveLength(7);

    await act(async () => legend("failed").click());
    // The caller adds the range the overview shows.
    expect(onOpenRecords).toHaveBeenLastCalledWith({ status: "failed" });

    const failedDay = panel.querySelector<SVGRectElement>(
      `[data-testid='status-day'][data-status='failed'][data-date='${summary.by_day[6].date}']`,
    )!;
    await act(async () => {
      failedDay.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(onOpenRecords).toHaveBeenLastCalledWith({
      status: "failed",
      range: { from: summary.by_day[6].date, to: summary.by_day[6].date },
    });
  });

  it("opens the selected hour and outcome even after the status bar highlights", async () => {
    const summary = emptyUsageSummary(oneDayWindow);
    const hour = summary.by_hour.find((bucket) => bucket.hour === 17)!;
    hour.requests = summary.status_counts.succeeded = 48;
    hour.failed_requests = summary.status_counts.failed = 2;
    const { onOpenRecords } = await renderOverview({
      usageRange: "1d",
      usage: { status: "ready", summary, error: null },
    });
    const bar = (status: string) =>
      container.querySelector<SVGRectElement>(
        `[data-testid="status-day"][data-hour="17"][data-status="${status}"]`,
      )!;
    const segment = bar("succeeded");
    await act(async () => {
      segment.dispatchEvent(
        new MouseEvent("mousemove", {
          bubbles: true,
          clientX:
            Number(segment.getAttribute("x")) +
            Number(segment.getAttribute("width")) / 2,
          clientY:
            Number(segment.getAttribute("y")) +
            Number(segment.getAttribute("height")) / 2,
        }),
      );
    });
    expect(
      document.querySelector('[data-slot="status-day-tooltip"]')?.textContent,
    ).toContain("17:00");

    // Re-read each segment after hover, as Recharts moves active bars to a new layer.
    for (const status of ["succeeded", "failed"]) {
      await act(async () => {
        bar(status).dispatchEvent(new MouseEvent("click", { bubbles: true }));
      });
      expect(onOpenRecords).toHaveBeenLastCalledWith({
        status,
        range: { date: hour.date, hour: 17 },
      });
    }
    expect(onOpenRecords).toHaveBeenCalledTimes(2);
  });

  it("keeps request status off the page until the gateway can count it", async () => {
    await renderOverview({
      usage: { status: "blocked", summary: readySummary(), error: null },
    });
    const panel = container.querySelector<HTMLElement>(
      "[data-testid='request-status-panel']",
    )!;
    expect(panel.textContent).toContain("网关就绪后统计请求状态");
    expect(panel.querySelector("button[data-status]")).toBeNull();
  });

  it("opens a provider's requests from its row and its settings from the gear", async () => {
    const { onOpenRecords, onOpenService } = await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          by_service: [
            group("service_gateway_01", { total_tokens: 40, requests: 2 }),
          ],
        }),
        error: null,
      },
    });
    const row = [
      ...container.querySelectorAll<HTMLElement>("[data-slot='breakdown-row']"),
    ].find((candidate) => candidate.textContent?.includes("Primary gateway"))!;
    const open = row.querySelector("button")!;

    await act(async () => open.click());
    expect(onOpenRecords).toHaveBeenCalledWith({
      serviceId: "service_gateway_01",
    });
    expect(onOpenService).not.toHaveBeenCalled();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>(
          'button[aria-label="Primary gateway 的设置"]',
        )!
        .click(),
    );
    expect(onOpenService).toHaveBeenCalledWith("service_gateway_01");

    // Focus says what the row opens; resting on the name lists the models
    // in place of that hint.
    await act(async () => open.focus());
    expect(tooltipTexts()).toEqual(["查看「Primary gateway」的请求记录"]);
    await hover(row.querySelector("[data-slot='breakdown-label']")!);
    expect(tooltipTexts()).toEqual(["Primary gateway已配置 1 个模型gpt-5"]);
  });

  it("opens the selected model's statistics and names the providers that list it", async () => {
    const backup: Service = {
      ...gateway,
      id: "service_backup_01",
      name: "Backup",
      enabled: false,
      models: ["gpt-5", "gpt-5-mini"],
    };
    const { onOpenModelStats, onOpenRecords } = await renderOverview({
      catalog: { ...readyCatalog, items: [gateway, backup] },
      usage: {
        status: "ready",
        summary: readySummary({
          by_model: [
            group("gpt-5", { total_tokens: 40, requests: 2 }),
            group("claude-opus-5-5", { total_tokens: 20, requests: 1 }),
            group(null, { total_tokens: 10, requests: 1 }),
          ],
        }),
        error: null,
      },
    });
    const label = (row: Element) =>
      row.querySelector<HTMLElement>("[data-slot='breakdown-label']")!;
    // An unknown model has no statistics page of its own.
    const rows = [
      ...container.querySelectorAll<HTMLButtonElement>(
        "[aria-labelledby='usage-by-model-heading'] [data-slot='paginated-list-items'] button",
      ),
    ].filter((row) => row.querySelector("[data-slot='breakdown-label']"));
    expect(rows.map((row) => label(row).textContent)).toEqual([
      "gpt-5",
      "claude-opus-5-5",
    ]);

    await act(async () => rows[1].click());
    expect(onOpenModelStats).toHaveBeenCalledWith("claude-opus-5-5");
    expect(onOpenRecords).not.toHaveBeenCalled();

    await act(async () => rows[0].focus());
    expect(tooltipTexts()).toEqual(["查看「gpt-5」的模型统计"]);
    await hover(label(rows[0]));
    expect(tooltipTexts()).toEqual([
      "gpt-52 个 API 提供商提供Primary gatewayBackup（已停用）",
    ]);
    await unhover(label(rows[0]));
    await hover(label(rows[1]));
    expect(tooltipTexts()).toEqual([
      "claude-opus-5-5没有 API 提供商列出这个模型",
    ]);
  });

  it("opens a token's requests from its count and its failures from the rate", async () => {
    const { onOpenRecords } = await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          by_token: [
            group("token_01", {
              total_tokens: 100,
              requests: 3,
              failed_requests: 1,
            }),
          ],
        }),
        error: null,
      },
    });
    const row = container.querySelector<HTMLElement>(
      "[data-testid='token-usage-row']",
    )!;

    await act(async () => button("4 次请求").click());
    expect(onOpenRecords).toHaveBeenLastCalledWith({ tokenId: "token_01" });
    await act(async () => button("失败率 25.0%").click());
    expect(onOpenRecords).toHaveBeenLastCalledWith({
      tokenId: "token_01",
      status: "failed",
    });
    await act(async () =>
      row
        .querySelector<HTMLButtonElement>(
          'button[aria-label="查看「VS Code」的请求记录"]',
        )!
        .click(),
    );
    expect(onOpenRecords).toHaveBeenCalledTimes(3);
    expect(onOpenRecords).toHaveBeenLastCalledWith({ tokenId: "token_01" });

    await act(async () => button("失败率 25.0%").focus());
    expect(tooltipTexts()).toEqual([
      "失败 1 次 / 共 4 次请求，点击只看失败的请求",
    ]);
  });

  it("does not surface a failed-request chip on the usage header", async () => {
    await renderOverview({
      usage: {
        status: "ready",
        summary: readySummary({
          totals: { ...emptyUsageTotals(), failed_requests: 3 },
        }),
        error: null,
      },
    });

    expect(
      [...container.querySelectorAll("button")].some(
        (candidate) => candidate.textContent?.trim() === "3 次失败",
      ),
    ).toBe(false);
  });

  it("shows model performance details inline, opens the TTFT popover, and jumps to model statistics", async () => {
    const modelPerf = {
      cache_hit_rate: 0.824,
      output_tokens_per_second: 74.2,
      average_ttft_ms: 460,
      average_latency_ms: 1900,
      cache_samples: 300,
      speed_samples: 320,
      ttft_samples: 310,
      latency_samples: 331,
    };
    usageMocks.getUsageSummary.mockResolvedValue(
      readySummary({
        by_model: [
          group("claude-sonnet-4", {
            requests: 331,
            total_tokens: 524_000,
            performance: modelPerf,
          }),
        ],
      }),
    );

    const { onOpenModelStats, onOpenRecords } = await renderOverview({
      usageRange: "7d",
      usage: {
        status: "ready",
        summary: readySummary({
          by_model: [
            group("claude-sonnet-4", {
              requests: 331,
              total_tokens: 524_000,
              performance: modelPerf,
            }),
            group(null, {
              requests: 2,
              total_tokens: 500,
            }),
          ],
        }),
        error: null,
      },
    });

    const modelCard = container.querySelector<HTMLElement>(
      '[aria-labelledby="usage-by-model-heading"]',
    )!;
    expect(modelCard.className).toContain("@container/breakdown-panel");
    expect(modelCard.textContent).toContain("331 次 · 74.2 tok/s · 缓存 82.4%");
    const perfSegment = [...modelCard.querySelectorAll("span")].find(
      (node) => node.textContent === " · 74.2 tok/s · 缓存 82.4%",
    );
    expect(perfSegment?.className).toContain(
      "hidden @min-[420px]/breakdown-panel:inline",
    );
    // Only the named model has a performance popover button; unknown model reserves blank space.
    const perfButtons = modelCard.querySelectorAll<HTMLButtonElement>(
      '[data-testid="model-performance"]',
    );
    expect(perfButtons).toHaveLength(1);

    await act(async () => perfButtons[0].click());
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(dialog).toBeTruthy();
    expect(dialog.textContent).toContain("TTFT");
    expect(dialog.textContent).toContain("460 ms");

    const compareButton = [...dialog.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("按提供商对比"),
    )!;
    await act(async () => compareButton.click());
    await settleClosedLayer();

    expect(document.querySelector('[role="dialog"]')).toBeNull();
    expect(onOpenModelStats).toHaveBeenCalledWith("claude-sonnet-4");
    expect(onOpenRecords).not.toHaveBeenCalled();

    // Footer link opens ModelStats without narrowing to a specific initial model.
    const footerLink = [...modelCard.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("模型统计"),
    )!;
    await act(async () => footerLink.click());
    expect(onOpenModelStats).toHaveBeenLastCalledWith();

    expect(onOpenRecords).not.toHaveBeenCalled();
  });

  it("opens model statistics when clicking a model in the star trail legend", async () => {
    const { onOpenModelStats, onOpenRecords } = await renderOverview({
      usageRange: "7d",
      usage: {
        status: "ready",
        summary: readySummary({
          by_model: [
            group("gemini-4-neon", {
              requests: 120,
              total_tokens: 4_130_000,
            }),
            group("claude-opus-5-5", {
              requests: 12,
              total_tokens: 109_100,
            }),
          ],
        }),
        error: null,
      },
    });

    const trailModelButton = container.querySelector<HTMLButtonElement>(
      '[data-slot="star-trail-model"][data-model="gemini-4-neon"] button',
    )!;
    expect(trailModelButton).not.toBeNull();
    await act(async () => trailModelButton.click());

    expect(onOpenModelStats).toHaveBeenCalledWith("gemini-4-neon");
    expect(onOpenRecords).not.toHaveBeenCalled();
  });
});
