// @vitest-environment happy-dom

import { act, type ComponentProps } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({ getModelStats: vi.fn() }));
vi.mock("./bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./bridge")>()),
  getModelStats: bridgeMocks.getModelStats,
}));

const billingMocks = vi.hoisted(() => ({ getBillingSummary: vi.fn() }));
vi.mock("./pricing-bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./pricing-bridge")>()),
  getBillingSummary: billingMocks.getBillingSummary,
}));

import { settleClosedLayer } from "@/lib/test-layer-settle";
import { applyLocale } from "./i18n";
import {
  emptyModelStats,
  type ModelStats as ModelStatsData,
} from "./model-stats-model";
import { ModelStats } from "./ModelStats";
import type { ServiceCatalog } from "./Overview";
import type { Service } from "./service-model";
import {
  emptyServicePerformance,
  emptyUsageSummary,
  emptyUsageTotals,
  resolveUsageWindow,
  type UsageGroup,
  type UsageRange,
} from "./usage-range";
import { WorkspaceSnapshotProvider } from "./workspace-snapshots";

const now = new Date(2026, 8, 19, 18, 0, 0);
const sevenDayWindow = resolveUsageWindow("7d", now);
const oneDayWindow = resolveUsageWindow("1d", now);

const anthropicService: Service = {
  id: "service_anthropic",
  name: "Anthropic Direct",
  kind: "anthropic",
  enabled: true,
  models: ["claude-sonnet-4", "claude-opus-4"],
  capabilities: [],
  http: { base_url: "https://api.anthropic.com", auth: { scheme: "bearer" } },
  created_at: "2026-07-01T00:00:00Z",
  updated_at: "2026-07-01T00:00:00Z",
};

const vertexService: Service = {
  ...anthropicService,
  id: "service_vertex",
  name: "Vertex Backup",
  kind: "vertex",
};

const readyCatalog: ServiceCatalog = {
  status: "ready",
  items: [anthropicService, vertexService],
  error: null,
  stale: false,
};

function makeModelGroup(
  id: string,
  overrides: Partial<UsageGroup> = {},
): UsageGroup {
  return {
    id,
    ...emptyUsageTotals(),
    requests: 10,
    total_tokens: 10_000,
    ...overrides,
  };
}

function makeRichStats(model: string, window = sevenDayWindow): ModelStatsData {
  const stats = emptyModelStats(model, window);
  stats.totals = {
    ...emptyUsageTotals(),
    requests: 328,
    failed_requests: 3,
    input_tokens: 400_000,
    output_tokens: 124_000,
    total_tokens: 524_000,
    cache_read_tokens: 329_600,
    cache_write_tokens: 21_000,
    cache_sample_input_tokens: 400_000,
    cache_sample_read_tokens: 329_600,
  };
  stats.status_counts = {
    succeeded: 328,
    failed: 3,
    blocked: 0,
    cancelled: 0,
    pending: 0,
  };
  stats.performance = {
    cache_hit_rate: 0.824,
    output_tokens_per_second: 74.2,
    average_ttft_ms: 460,
    average_latency_ms: 2160,
    cache_samples: 320,
    speed_samples: 320,
    ttft_samples: 310,
    latency_samples: 328,
  };
  stats.scanned_records = 331;
  if (stats.by_hour.length > 0) {
    stats.by_hour[14] = {
      ...stats.by_hour[14],
      requests: 40,
      failed_requests: 1,
      total_tokens: 80_000,
      performance: stats.performance,
    };
  } else {
    stats.by_day[6] = {
      ...stats.by_day[6],
      requests: 100,
      failed_requests: 1,
      total_tokens: 150_000,
      performance: stats.performance,
    };
  }
  stats.by_service = [
    {
      id: "service_anthropic",
      ...emptyUsageTotals(),
      requests: 220,
      failed_requests: 2,
      total_tokens: 360_000,
      performance: {
        cache_hit_rate: 0.862,
        output_tokens_per_second: 78.5,
        average_ttft_ms: 410,
        average_latency_ms: 1900,
        cache_samples: 215,
        speed_samples: 215,
        ttft_samples: 210,
        latency_samples: 220,
      },
    },
    {
      id: "service_vertex",
      ...emptyUsageTotals(),
      requests: 100,
      failed_requests: 1,
      total_tokens: 150_000,
      performance: {
        cache_hit_rate: 0.72,
        output_tokens_per_second: 65.0,
        average_ttft_ms: 1240,
        average_latency_ms: 2600,
        cache_samples: 98,
        speed_samples: 98,
        ttft_samples: 95,
        latency_samples: 100,
      },
    },
    {
      id: "service_deleted",
      ...emptyUsageTotals(),
      requests: 8,
      total_tokens: 14_000,
      performance: emptyServicePerformance(),
    },
  ];
  stats.by_client = [
    {
      id: "claude_code",
      ...emptyUsageTotals(),
      requests: 250,
      failed_requests: 2,
      total_tokens: 410_000,
      performance: stats.performance,
    },
    {
      id: "codex",
      ...emptyUsageTotals(),
      requests: 70,
      failed_requests: 1,
      total_tokens: 100_000,
      performance: stats.performance,
    },
    {
      id: null,
      ...emptyUsageTotals(),
      requests: 8,
      total_tokens: 14_000,
      performance: emptyServicePerformance(),
    },
  ];
  return stats;
}

describe("ModelStats", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    bridgeMocks.getModelStats.mockReset();
    billingMocks.getBillingSummary.mockReset();
    billingMocks.getBillingSummary.mockRejectedValue(
      new Error("billing unavailable"),
    );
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
  });

  async function renderModelStats(
    overrides: Partial<ComponentProps<typeof ModelStats>> = {},
  ) {
    const onBack = overrides.onBack ? vi.fn(overrides.onBack) : vi.fn();
    const onOpenRecords = overrides.onOpenRecords
      ? vi.fn(overrides.onOpenRecords)
      : vi.fn();
    const onUsageRangeChange = overrides.onUsageRangeChange
      ? vi.fn(overrides.onUsageRangeChange)
      : vi.fn();
    const defaultSummary = emptyUsageSummary(sevenDayWindow);
    defaultSummary.by_model = [
      makeModelGroup("claude-sonnet-4", {
        requests: 328,
        failed_requests: 3,
        total_tokens: 524_000,
        performance: {
          cache_hit_rate: 0.824,
          output_tokens_per_second: 74.2,
          average_ttft_ms: 460,
          cache_samples: 320,
          speed_samples: 320,
          ttft_samples: 310,
        },
      }),
      makeModelGroup("gpt-5", {
        requests: 90,
        total_tokens: 180_000,
        performance: {
          cache_hit_rate: 0.5,
          output_tokens_per_second: 52.0,
          cache_samples: 80,
          speed_samples: 80,
        },
      }),
    ];

    await act(async () => {
      root.render(
        <WorkspaceSnapshotProvider sessionKey="model-stats-session">
          <ModelStats
            catalog={overrides.catalog ?? readyCatalog}
            initialModel={overrides.initialModel}
            isReady={overrides.isReady ?? true}
            onBack={onBack}
            onOpenRecords={onOpenRecords}
            onRefreshUsage={overrides.onRefreshUsage}
            onUsageRangeChange={onUsageRangeChange}
            usage={
              overrides.usage ?? {
                status: "ready",
                summary: defaultSummary,
                error: null,
              }
            }
            usageRange={overrides.usageRange ?? "7d"}
          />
        </WorkspaceSnapshotProvider>,
      );
    });

    return { onBack, onOpenRecords, onUsageRangeChange };
  }

  it("renders master-detail metrics, sparklines, bar lists, provider table, and opens filtered records", async () => {
    bridgeMocks.getModelStats.mockResolvedValue(
      makeRichStats("claude-sonnet-4"),
    );
    billingMocks.getBillingSummary.mockResolvedValue({
      from: sevenDayWindow.from,
      to: sevenDayWindow.to,
      amount_usd: "18.42",
      priced: 328,
      unpriced: 0,
      pending: 0,
      revalued: 0,
      requests: 328,
      by_service: [],
      by_token: [],
      by_model: [
        {
          model: "claude-sonnet-4",
          provider: "anthropic",
          amount_usd: "18.42",
          priced: 328,
          unpriced: 0,
          pending: 0,
          revalued: 0,
          requests: 328,
        },
      ],
    });

    const { onBack, onOpenRecords } = await renderModelStats();

    expect(bridgeMocks.getModelStats).toHaveBeenCalledWith(
      "claude-sonnet-4",
      sevenDayWindow,
    );

    const list = container.querySelector('[data-testid="model-stats-list"]')!;
    expect(list.textContent).toContain("活跃模型 · 2");
    expect(list.textContent).toContain("claude-sonnet-4");
    expect(list.textContent).toContain("74.2 tok/s");
    expect(list.textContent).toContain("缓存 82.4%");
    // Search bar stays hidden when <= 8 active models.
    expect(list.querySelector('input[type="search"]')).toBeNull();

    const summary = container.querySelector(
      '[data-testid="model-stats-summary"]',
    )!;
    expect(summary.textContent).toContain("近 7 天");
    expect(summary.textContent).toContain("331 次请求");
    expect(summary.textContent).toContain("$18.42");

    const metrics = container.querySelector(
      '[data-testid="model-stats-metrics"]',
    )!;
    expect(metrics.textContent).toContain("74.2 tok/s");
    expect(metrics.textContent).toContain("82.4%");
    expect(metrics.textContent).toContain("460 ms");
    expect(metrics.textContent).toContain("2.2 s");
    expect(metrics.textContent).toContain("成功 328 · 失败 3 (99.1%)");
    expect(metrics.querySelectorAll('[data-slot="sparkline"]')).toHaveLength(4);

    const providerCache = container.querySelector(
      '[data-testid="model-stats-provider-cache"]',
    )!;
    expect(providerCache.textContent).toContain("Anthropic Direct");
    expect(providerCache.textContent).toContain("86.2%");
    expect(providerCache.textContent).toContain("Vertex Backup");
    expect(providerCache.textContent).toContain("72.0%");

    const clientCalls = container.querySelector(
      '[data-testid="model-stats-client-calls"]',
    )!;
    expect(clientCalls.textContent).toContain("Claude Code");
    expect(clientCalls.textContent).toContain("252 次");
    expect(clientCalls.textContent).toContain("Codex");

    const providerRows = container.querySelectorAll<HTMLTableRowElement>(
      '[data-testid="model-stats-provider-row"]',
    );
    expect(providerRows).toHaveLength(3);
    expect(providerRows[0].textContent).toContain("Anthropic Direct");
    expect(providerRows[0].textContent).toContain("410 ms");
    expect(providerRows[1].textContent).toContain("Vertex Backup");
    expect(providerRows[1].textContent).toContain("1.2 s");
    // Deleted provider renders fallback name and is non-clickable without hover fill.
    expect(providerRows[2].textContent).toContain("未知 API 提供商");
    expect(providerRows[2].className).toContain("hover:bg-transparent");

    // Report pane queries its own container width for metrics and bar lists.
    const report = container.querySelector(
      '[data-testid="model-stats-report"]',
    )!;
    expect(report.className).toContain("@container/model-stats-report");
    expect(metrics.getAttribute("data-slot")).toBe("metric-group");
    expect(metrics.className).toContain(
      "@min-[560px]/model-stats-report:grid-cols-4",
    );
    expect(metrics.className).not.toContain(
      "@min-[640px]/workspace-surface:grid-cols-4",
    );
    expect(providerCache.parentElement?.className).toContain(
      "@min-[520px]/model-stats-report:grid-cols-2",
    );

    await act(async () => providerRows[2].click());
    expect(onOpenRecords).not.toHaveBeenCalled();

    await act(async () => providerRows[0].click());
    expect(onOpenRecords).toHaveBeenCalledWith({
      serviceId: "service_anthropic",
      models: ["claude-sonnet-4"],
      range: "7d",
    });

    const viewRequestsBtn = [...container.querySelectorAll("button")].find(
      (btn) => btn.textContent?.includes("查看请求记录"),
    )!;
    await act(async () => viewRequestsBtn.click());
    expect(onOpenRecords).toHaveBeenLastCalledWith({
      models: ["claude-sonnet-4"],
      range: "7d",
    });

    const backBtn = container.querySelector<HTMLButtonElement>(
      'button[aria-label="运行概览"]',
    )!;
    await act(async () => backBtn.click());
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it("ignores stale responses when switching models quickly", async () => {
    let resolveFirst!: (value: ModelStatsData) => void;
    let resolveSecond!: (value: ModelStatsData) => void;
    bridgeMocks.getModelStats
      .mockImplementationOnce(
        () =>
          new Promise<ModelStatsData>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<ModelStatsData>((resolve) => {
            resolveSecond = resolve;
          }),
      );

    await renderModelStats();
    expect(container.querySelector('[data-slot="loading-state"]')).toBeTruthy();

    const gptButton = container.querySelector<HTMLButtonElement>(
      '[data-testid="model-stats-item"][data-model="gpt-5"]',
    )!;
    await act(async () => gptButton.click());

    // Second model resolves first.
    await act(async () => {
      resolveSecond(makeRichStats("gpt-5"));
    });
    expect(
      container.querySelector('[data-testid="model-stats-summary"]')
        ?.textContent,
    ).toContain("gpt-5");

    // Late resolution from the first model must be ignored.
    await act(async () => {
      resolveFirst(makeRichStats("claude-sonnet-4"));
    });
    expect(
      container.querySelector('[data-testid="model-stats-summary"]')
        ?.textContent,
    ).toContain("gpt-5");
    expect(
      container.querySelector('[data-testid="model-stats-summary"] h2')
        ?.textContent,
    ).toBe("gpt-5");
  });

  it("switches usage ranges and renders hourly sparklines for 1d windows", async () => {
    bridgeMocks.getModelStats.mockResolvedValue(
      makeRichStats("claude-sonnet-4", oneDayWindow),
    );
    const onUsageRangeChange = vi.fn();
    let currentRange: UsageRange = "7d";
    const summary7d = emptyUsageSummary(sevenDayWindow);
    summary7d.by_model = [makeModelGroup("claude-sonnet-4")];

    await renderModelStats({
      usageRange: currentRange,
      usage: { status: "ready", summary: summary7d, error: null },
      onUsageRangeChange: (next) => {
        currentRange = next;
        onUsageRangeChange(next);
      },
    });

    const pickerTrigger = container.querySelector<HTMLButtonElement>(
      'button[aria-label="用量区间"]',
    )!;
    await act(async () => pickerTrigger.click());
    const preset1d = [
      ...document.querySelectorAll<HTMLButtonElement>(
        '[data-slot="usage-range-picker"] button',
      ),
    ].find((btn) => btn.textContent?.includes("近 24 小时"))!;
    await act(async () => preset1d.click());
    await settleClosedLayer();

    expect(onUsageRangeChange).toHaveBeenCalledWith("1d");

    const summary1d = emptyUsageSummary(oneDayWindow);
    summary1d.by_model = [makeModelGroup("claude-sonnet-4")];
    await renderModelStats({
      usageRange: "1d",
      usage: { status: "ready", summary: summary1d, error: null },
    });

    const firstSparkline = container.querySelector('[data-slot="sparkline"]')!;
    expect(firstSparkline.getAttribute("aria-label")).toContain("14:00");
  });

  it("shows search input when more than 8 models are active and filters the list", async () => {
    const models = Array.from({ length: 10 }, (_, index) =>
      makeModelGroup(`model-${index + 1}`, {
        total_tokens: (10 - index) * 1000,
      }),
    );
    const summary = emptyUsageSummary(sevenDayWindow);
    summary.by_model = models;
    bridgeMocks.getModelStats.mockResolvedValue(makeRichStats("model-1"));

    await renderModelStats({
      usage: { status: "ready", summary, error: null },
    });

    const search = container.querySelector<HTMLInputElement>(
      'input[type="search"]',
    )!;
    expect(search).toBeTruthy();

    await act(async () => {
      Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        "value",
      )!.set!.call(search, "model-10");
      search.dispatchEvent(new Event("input", { bubbles: true }));
    });

    const items = container.querySelectorAll(
      '[data-testid="model-stats-item"]',
    );
    expect(items).toHaveLength(1);
    expect(items[0].getAttribute("data-model")).toBe("model-10");
  });

  it("supports error retry, empty range state, and pinned zero-usage initialModel", async () => {
    bridgeMocks.getModelStats
      .mockRejectedValueOnce(new Error("database busy"))
      .mockResolvedValueOnce(makeRichStats("claude-sonnet-4"));

    await renderModelStats();
    expect(container.textContent).toContain("无法加载模型统计数据");
    expect(container.textContent).toContain("database busy");

    const retryBtn = [...container.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("重试"),
    )!;
    await act(async () => retryBtn.click());
    expect(
      container.querySelector('[data-testid="model-stats-summary"]'),
    ).toBeTruthy();

    // Pinned initialModel with 0 calls in the active window shows clean zero-usage state.
    const emptySummary = emptyUsageSummary(sevenDayWindow);
    bridgeMocks.getModelStats.mockResolvedValueOnce(
      emptyModelStats("claude-opus-4", sevenDayWindow),
    );
    await renderModelStats({
      initialModel: "claude-opus-4",
      usage: { status: "ready", summary: emptySummary, error: null },
    });
    expect(container.textContent).toContain("claude-opus-4");
    expect(container.textContent).toContain("该区间内暂无此模型的请求");
    expect(
      container.querySelector('[data-testid="model-stats-providers"]'),
    ).toBeNull();

    // Completely empty range with no initialModel renders workspace empty state.
    await act(async () => {
      root.unmount();
    });
    root = createRoot(container);
    await renderModelStats({
      initialModel: undefined,
      usage: { status: "ready", summary: emptySummary, error: null },
    });
    expect(container.textContent).toContain("所选区间暂无模型活动");
  });

  it("clears stale stats on range switch, fetches billing in parallel, and re-triggers billing on Retry", async () => {
    let resolveNextStats!: (value: ModelStatsData) => void;
    bridgeMocks.getModelStats
      .mockResolvedValueOnce(makeRichStats("claude-sonnet-4", sevenDayWindow))
      .mockImplementationOnce(
        () =>
          new Promise<ModelStatsData>((resolve) => {
            resolveNextStats = resolve;
          }),
      );
    billingMocks.getBillingSummary.mockResolvedValue({
      from: sevenDayWindow.from,
      to: sevenDayWindow.to,
      amount_usd: "18.42",
      priced: 328,
      unpriced: 0,
      pending: 0,
      revalued: 0,
      requests: 328,
      by_service: [],
      by_token: [],
      by_model: [
        {
          model: "claude-sonnet-4",
          provider: "anthropic",
          amount_usd: "18.42",
          priced: 328,
          unpriced: 0,
          pending: 0,
          revalued: 0,
          requests: 328,
        },
      ],
    });

    const summary7d = emptyUsageSummary(sevenDayWindow);
    summary7d.by_model = [makeModelGroup("claude-sonnet-4")];
    await renderModelStats({
      usageRange: "7d",
      usage: { status: "ready", summary: summary7d, error: null },
    });
    expect(
      container.querySelector('[data-testid="model-stats-summary"]')
        ?.textContent,
    ).toContain("331 次请求");
    expect(billingMocks.getBillingSummary).toHaveBeenCalledTimes(1);

    // Switch range to 1d while usage.summary still holds 7d and 1d stats are pending.
    await renderModelStats({
      usageRange: "1d",
      usage: { status: "ready", summary: summary7d, error: null },
    });
    // Must not render stale 7d figures under the new "近 24 小时" label.
    expect(
      container.querySelector('[data-testid="model-stats-summary"]'),
    ).toBeNull();
    expect(container.querySelector('[data-slot="loading-state"]')).toBeTruthy();
    // Billing for the new 1d window starts immediately in parallel with getModelStats.
    expect(billingMocks.getBillingSummary).toHaveBeenCalledTimes(2);
    const requested1dWindow = bridgeMocks.getModelStats.mock.calls[1][1];
    expect(billingMocks.getBillingSummary).toHaveBeenLastCalledWith(
      requested1dWindow.from,
      requested1dWindow.to,
    );

    await act(async () => {
      resolveNextStats(makeRichStats("claude-sonnet-4", requested1dWindow));
    });
    expect(
      container.querySelector('[data-testid="model-stats-summary"]')
        ?.textContent,
    ).toContain("近 24 小时");

    // Clicking Retry after an error re-fetches both getModelStats and billing.
    bridgeMocks.getModelStats
      .mockRejectedValueOnce(new Error("transient failure"))
      .mockResolvedValueOnce(makeRichStats("claude-sonnet-4", sevenDayWindow));
    await renderModelStats({
      usageRange: "7d",
      usage: { status: "ready", summary: summary7d, error: null },
    });
    const billingCallsBeforeRetry =
      billingMocks.getBillingSummary.mock.calls.length;
    const retryBtn = [...container.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("重试"),
    )!;
    await act(async () => retryBtn.click());
    expect(billingMocks.getBillingSummary.mock.calls.length).toBeGreaterThan(
      billingCallsBeforeRetry,
    );
  });

  it("renders an error state instead of an empty state when usage summary fails with no models", async () => {
    const onRefreshUsage = vi.fn();
    await renderModelStats({
      onRefreshUsage,
      usage: {
        status: "error",
        summary: null,
        error: "无法连接统计数据库",
      },
    });

    expect(container.textContent).toContain("无法加载模型统计数据");
    expect(container.textContent).toContain("无法连接统计数据库");
    expect(container.textContent).not.toContain("所选区间暂无模型活动");

    const retryBtn = [...container.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("重试"),
    )!;
    await act(async () => retryBtn.click());
    expect(onRefreshUsage).toHaveBeenCalledTimes(1);
  });

  it("uses singular English wording for 1 request and 1 sample", async () => {
    try {
      await applyLocale("en");
      const single = emptyModelStats("claude-sonnet-4", sevenDayWindow);
      single.totals = {
        ...emptyUsageTotals(),
        requests: 1,
        input_tokens: 200,
        output_tokens: 100,
        total_tokens: 300,
      };
      single.status_counts.succeeded = 1;
      single.scanned_records = 1;
      single.performance = {
        cache_hit_rate: 0.5,
        output_tokens_per_second: 50,
        average_ttft_ms: 300,
        average_latency_ms: 900,
        cache_samples: 1,
        speed_samples: 1,
        ttft_samples: 1,
        latency_samples: 1,
      };
      bridgeMocks.getModelStats.mockResolvedValue(single);

      await renderModelStats();
      const summary = container.querySelector(
        '[data-testid="model-stats-summary"]',
      )!;
      expect(summary.textContent).toContain("1 request");
      expect(summary.textContent).not.toContain("1 requests");
      expect(summary.textContent).toContain("1 sample · Output 100");
      expect(summary.textContent).not.toContain("1 samples");
    } finally {
      await applyLocale("zh-CN");
    }
  });
});
