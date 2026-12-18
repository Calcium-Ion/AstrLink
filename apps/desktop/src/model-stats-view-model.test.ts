import { describe, expect, it } from "vitest";

import {
  formatLatencyMs,
  formatLatencyParts,
} from "@/components/UsagePerformanceDetails";
import { emptyModelStats, type ModelStatsGroup } from "./model-stats-model";
import {
  asClientType,
  buildActiveModelList,
  buildClientBreakdownRows,
  buildModelSparklines,
  buildProviderRows,
  formatCacheRatePercent,
  formatPercentNumber,
  formatSuccessRate,
  formatTpsValue,
  matchingSummaryWindow,
  modelBillingCost,
  sortProvidersByCacheRate,
} from "./model-stats-view-model";
import type { BillingSummary } from "./pricing-model";
import type { Service } from "./service-model";
import {
  emptyServicePerformance,
  emptyUsageSummary,
  emptyUsageTotals,
  resolveUsageWindow,
  type UsageGroup,
} from "./usage-range";

const now = new Date(2026, 8, 19, 18, 0, 0);
const sevenDayWindow = resolveUsageWindow("7d", now);
const oneDayWindow = resolveUsageWindow("1d", now);
const ninetyDayWindow = resolveUsageWindow("90d", now);

function makeService(overrides: Partial<Service> = {}): Service {
  return {
    id: "service_primary",
    name: "Primary Gateway",
    kind: "anthropic",
    enabled: true,
    models: ["claude-sonnet-4"],
    capabilities: [],
    http: {
      base_url: "https://api.example.com",
      auth: { scheme: "bearer" },
    },
    created_at: "2026-07-01T00:00:00Z",
    updated_at: "2026-07-01T00:00:00Z",
    ...overrides,
  };
}

function makeGroup(
  id: string | null,
  overrides: Partial<ModelStatsGroup> = {},
): ModelStatsGroup {
  return {
    id,
    ...emptyUsageTotals(),
    performance: emptyServicePerformance(),
    ...overrides,
  };
}

describe("model-stats-view-model", () => {
  it("formats latency durations in ms below 1s and seconds at 1s+", () => {
    expect(formatLatencyParts(0)).toEqual({ value: "0", unit: "ms" });
    expect(formatLatencyMs(460)).toBe("460 ms");
    expect(formatLatencyMs(999.4)).toBe("999 ms");
    // Avoid ever displaying "1000 ms" when rounding crosses 1 second.
    expect(formatLatencyMs(999.6)).toBe("1.0 s");
    expect(formatLatencyMs(1200)).toBe("1.2 s");
    expect(formatLatencyMs(12540)).toBe("12.5 s");
  });

  it("formats success rates without rounding failures up to 100%", () => {
    expect(formatSuccessRate(0, 0)).toBeNull();
    expect(formatSuccessRate(15, 0)).toBe("100%");
    expect(formatSuccessRate(991, 9)).toBe("99.1%");
    expect(formatSuccessRate(9999, 1)).toBe("99.9%");
    expect(formatSuccessRate(0, 4)).toBe("0.0%");
  });

  it("formats TPS and cache hit rates consistently", () => {
    expect(formatTpsValue(74.24)).toBe("74.2 tok/s");
    expect(formatCacheRatePercent(0.824)).toBe("82.4%");
    expect(formatCacheRatePercent(1)).toBe("100%");
    expect(formatPercentNumber(100)).toBe("100%");
    expect(formatPercentNumber(0)).toBe("0.0%");
  });

  it("sums billing entries for one model across multiple official providers", () => {
    const billing: BillingSummary = {
      from: sevenDayWindow.from,
      to: sevenDayWindow.to,
      amount_usd: "25.00",
      priced: 12,
      unpriced: 1,
      pending: 0,
      revalued: 0,
      requests: 13,
      by_service: [],
      by_token: [],
      by_model: [
        {
          model: "claude-sonnet-4",
          provider: "anthropic",
          amount_usd: "10.50",
          priced: 5,
          unpriced: 0,
          pending: 0,
          revalued: 0,
          requests: 5,
        },
        {
          model: "claude-sonnet-4",
          provider: "vertex",
          amount_usd: "7.92",
          priced: 4,
          unpriced: 1,
          pending: 0,
          revalued: 0,
          requests: 5,
        },
        {
          model: "gpt-5",
          provider: "openai",
          amount_usd: "6.58",
          priced: 3,
          unpriced: 0,
          pending: 0,
          revalued: 0,
          requests: 3,
        },
      ],
    };

    const cost = modelBillingCost(billing, "claude-sonnet-4");
    expect(cost).toEqual({
      amount_usd: "18.42",
      priced: 9,
      unpriced: 1,
      pending: 0,
      revalued: 0,
      requests: 10,
    });
    expect(modelBillingCost(billing, "unpriced-model")).toBeNull();
    expect(modelBillingCost(null, "claude-sonnet-4")).toBeNull();
  });

  it("matches summary windows only when they cover the requested range", () => {
    const weekSummary = emptyUsageSummary(sevenDayWindow);
    expect(matchingSummaryWindow(weekSummary, "7d")).toEqual(sevenDayWindow);
    expect(matchingSummaryWindow(weekSummary, "30d")).toBeNull();

    const customRange = { from: "2026-09-10", to: "2026-09-12" };
    const customWindow = resolveUsageWindow(customRange, now);
    const customSummary = emptyUsageSummary(customWindow);
    expect(matchingSummaryWindow(customSummary, customRange)).toEqual(
      customWindow,
    );
    expect(
      matchingSummaryWindow(customSummary, {
        from: "2026-09-10",
        to: "2026-09-13",
      }),
    ).toBeNull();
  });

  it("builds hourly sparklines and keeps null samples distinct from real zeros", () => {
    const stats = emptyModelStats("claude-sonnet-4", oneDayWindow);
    stats.by_hour[10] = {
      ...stats.by_hour[10],
      requests: 8,
      failed_requests: 2,
      performance: {
        cache_hit_rate: 0.75,
        output_tokens_per_second: 64.5,
        average_ttft_ms: 420,
        average_latency_ms: 1900,
        cache_samples: 8,
        speed_samples: 8,
        ttft_samples: 6,
        latency_samples: 8,
      },
    };
    stats.by_hour[11] = {
      ...stats.by_hour[11],
      requests: 3,
      performance: {
        cache_hit_rate: 0,
        output_tokens_per_second: null,
        average_ttft_ms: 0,
        average_latency_ms: 1200,
        cache_samples: 3,
        speed_samples: 0,
        ttft_samples: 1,
        latency_samples: 3,
      },
    };

    const sparklines = buildModelSparklines(stats);
    expect(sparklines.tps).toHaveLength(24);
    expect(sparklines.tps[0]).toMatchObject({
      value: 0,
      display: "—",
    });
    expect(sparklines.tps[10]).toMatchObject({
      value: 64.5,
    });
    expect(sparklines.tps[10].label).toMatch(/^\d{2}:00$/);
    expect(sparklines.tps[10].display).toBeUndefined();

    // Real 0% cache hit rate and 0 ms TTFT keep explicit numeric labels.
    expect(sparklines.cacheHitRate[10]).toMatchObject({
      value: 75,
      display: "75.0%",
    });
    expect(sparklines.cacheHitRate[11]).toMatchObject({
      value: 0,
      display: "0.0%",
    });
    expect(sparklines.cacheHitRate[0]).toMatchObject({
      value: 0,
      display: "—",
    });

    expect(sparklines.ttft[10]).toMatchObject({
      value: 420,
      display: "420 ms",
    });
    expect(sparklines.ttft[11]).toMatchObject({
      value: 0,
      display: "0 ms",
    });
    expect(sparklines.ttft[0]).toMatchObject({
      value: 0,
      display: "—",
    });

    expect(sparklines.requests[10].value).toBe(10);
    expect(sparklines.requests[11].value).toBe(3);
  });

  it("groups long day windows (>31 days) into compact weighted sparkline buckets", () => {
    const stats = emptyModelStats("claude-sonnet-4", ninetyDayWindow);
    // Chunk size is Math.ceil(90 / 30) = 3 days.
    stats.by_day[0] = {
      ...stats.by_day[0],
      requests: 2,
      cache_sample_input_tokens: 100,
      cache_sample_read_tokens: 50,
      performance: {
        cache_hit_rate: 0.5,
        output_tokens_per_second: 40,
        average_ttft_ms: 200,
        average_latency_ms: 1000,
        cache_samples: 2,
        speed_samples: 1,
        ttft_samples: 1,
        latency_samples: 2,
      },
    };
    stats.by_day[1] = {
      ...stats.by_day[1],
      requests: 4,
      failed_requests: 1,
      cache_sample_input_tokens: 300,
      cache_sample_read_tokens: 270,
      performance: {
        cache_hit_rate: 0.9,
        output_tokens_per_second: 70,
        average_ttft_ms: 500,
        average_latency_ms: 2000,
        cache_samples: 4,
        speed_samples: 3,
        ttft_samples: 3,
        latency_samples: 4,
      },
    };

    const sparklines = buildModelSparklines(stats);
    expect(sparklines.tps).toHaveLength(30);
    // Cache rate uses exact sampled token ratio: (50 + 270) / (100 + 300) = 80.0%.
    expect(sparklines.cacheHitRate[0]).toMatchObject({
      value: 80,
      display: "80.0%",
    });
    // TPS weighted by speed_samples: (40*1 + 70*3) / 4 = 62.5.
    expect(sparklines.tps[0].value).toBeCloseTo(62.5, 5);
    // TTFT weighted by ttft_samples: (200*1 + 500*3) / 4 = 425 ms.
    expect(sparklines.ttft[0]).toMatchObject({
      value: 425,
      display: "425 ms",
    });
    expect(sparklines.requests[0].value).toBe(7);
    // Empty chunks stay "—".
    expect(sparklines.tps[5]).toMatchObject({ value: 0, display: "—" });
  });

  it("joins provider rows with catalog services, deleted providers, and unattributed calls", () => {
    const primary = makeService({
      id: "service_primary",
      name: "Anthropic Direct",
      kind: "anthropic",
    });
    const backup = makeService({
      id: "service_backup",
      name: "Vertex Backup",
      kind: "vertex",
      enabled: false,
    });
    const rows = buildProviderRows(
      [
        makeGroup("service_primary", {
          requests: 90,
          failed_requests: 10,
          total_tokens: 50_000,
          performance: {
            ...emptyServicePerformance(),
            cache_hit_rate: 0.6,
            output_tokens_per_second: 60,
          },
        }),
        makeGroup("service_backup", {
          requests: 40,
          total_tokens: 20_000,
          performance: {
            ...emptyServicePerformance(),
            cache_hit_rate: 0.85,
            output_tokens_per_second: 72,
          },
        }),
        makeGroup("service_deleted", {
          requests: 5,
          total_tokens: 2_000,
        }),
        makeGroup(null, {
          failed_requests: 2,
        }),
        makeGroup("service_empty"),
      ],
      [primary, backup],
    );

    expect(rows).toHaveLength(4);
    expect(rows[0]).toMatchObject({
      serviceId: "service_primary",
      name: "Anthropic Direct",
      kind: "anthropic",
      inCatalog: true,
      totalRequests: 100,
      successRate: "90.0%",
    });
    expect(rows[1]).toMatchObject({
      serviceId: "service_backup",
      name: "Vertex Backup",
      kind: "vertex",
      enabled: false,
      inCatalog: true,
      successRate: "100%",
    });
    expect(rows[2]).toMatchObject({
      serviceId: "service_deleted",
      kind: null,
      inCatalog: false,
    });
    expect(rows[3]).toMatchObject({
      serviceId: null,
      kind: null,
      inCatalog: false,
      totalRequests: 2,
      successRate: "0.0%",
    });

    const byCache = sortProvidersByCacheRate(rows);
    expect(byCache.map((row) => row.serviceId)).toEqual([
      "service_backup",
      "service_primary",
      "service_deleted",
      null,
    ]);
  });

  it("builds client breakdown rows sorted by total requests with clean fallbacks", () => {
    expect(asClientType("codex")).toBe("codex");
    expect(asClientType("unknown")).toBeNull();
    expect(asClientType(null)).toBeNull();
    expect(asClientType("custom-client")).toBeNull();

    const rows = buildClientBreakdownRows([
      makeGroup("codex", { requests: 12, total_tokens: 1000 }),
      makeGroup("claude_code", {
        requests: 25,
        failed_requests: 5,
        total_tokens: 4000,
      }),
      makeGroup(null, { requests: 4, total_tokens: 200 }),
      makeGroup("custom-agent", { requests: 7, total_tokens: 500 }),
      makeGroup("pi", { requests: 0, failed_requests: 0 }),
    ]);

    expect(rows.map((row) => [row.key, row.requests, row.clientType])).toEqual([
      ["claude_code", 30, "claude_code"],
      ["codex", 12, "codex"],
      ["custom-agent", 7, null],
      ["__unknown__", 4, null],
    ]);
    expect(rows[2].label).toBe("custom-agent");
  });

  it("builds active model list and pins an explicit zero-usage model when absent", () => {
    const groups: UsageGroup[] = [
      { id: "gpt-5", ...emptyUsageTotals(), requests: 10, total_tokens: 5000 },
      { id: null, ...emptyUsageTotals(), requests: 2, total_tokens: 300 },
      { id: "idle-model", ...emptyUsageTotals() },
    ];

    expect(buildActiveModelList(groups, null).map((m) => m.id)).toEqual([
      "gpt-5",
    ]);
    expect(buildActiveModelList(groups, "gpt-5").map((m) => m.id)).toEqual([
      "gpt-5",
    ]);
    expect(
      buildActiveModelList(groups, "claude-opus-4").map((m) => [
        m.id,
        m.total_tokens,
      ]),
    ).toEqual([
      ["claude-opus-4", 0],
      ["gpt-5", 5000],
    ]);
  });
});
