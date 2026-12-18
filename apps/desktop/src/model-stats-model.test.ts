import { describe, expect, it } from "vitest";
import {
  emptyServicePerformance,
  emptyUsageStatusCounts,
  emptyUsageTotals,
  resolveUsageWindow,
} from "./usage-range";
import { emptyModelStats, parseModelStats } from "./model-stats-model";

const dayWindow = resolveUsageWindow("7d", new Date(2026, 8, 19, 23));
const hourWindow = resolveUsageWindow("1d", new Date(2026, 8, 19, 23));
const date = "2026-09-19";

const totals = {
  ...emptyUsageTotals(),
  requests: 12,
  failed_requests: 2,
  input_tokens: 1000,
  output_tokens: 400,
  total_tokens: 1400,
  cache_read_tokens: 300,
  cache_sample_input_tokens: 1000,
  cache_sample_read_tokens: 300,
};

const statusCounts = {
  succeeded: 12,
  failed: 2,
  blocked: 1,
  cancelled: 0,
  pending: 1,
};

const fullPerformance = {
  cache_hit_rate: 0.3,
  output_tokens_per_second: 55.5,
  average_ttft_ms: 240,
  average_latency_ms: 1800,
  cache_samples: 10,
  speed_samples: 12,
  ttft_samples: 8,
  latency_samples: 12,
};

const response = {
  model: "claude-sonnet-4",
  totals,
  status_counts: statusCounts,
  performance: fullPerformance,
  by_day: [{ date, ...totals, performance: fullPerformance }],
  by_hour: [{ date, hour: 9, ...totals, performance: fullPerformance }],
  by_service: [
    { id: "service_a", ...totals, performance: fullPerformance },
    { id: null, ...emptyUsageTotals(), performance: emptyServicePerformance() },
  ],
  by_client: [
    { id: "codex", ...totals, performance: fullPerformance },
    { id: null, ...emptyUsageTotals(), performance: emptyServicePerformance() },
  ],
  scanned_records: 14,
};

describe("model stats contract", () => {
  it("pads sparse hour and day buckets with empty performance for sparklines", () => {
    const stats = parseModelStats(response, hourWindow, "claude-sonnet-4");
    expect(stats.model).toBe("claude-sonnet-4");
    expect(stats.window).toEqual(hourWindow);
    expect(stats.totals).toEqual(totals);
    expect(stats.status_counts).toEqual(statusCounts);
    expect(stats.performance).toEqual(fullPerformance);
    expect(stats.scanned_records).toBe(14);
    expect(stats.by_day).toHaveLength(1);
    expect(stats.by_day[0].performance).toEqual(fullPerformance);
    expect(stats.by_hour).toHaveLength(24);
    expect(stats.by_hour[9].total_tokens).toBe(1400);
    expect(stats.by_hour[9].performance).toEqual(fullPerformance);
    expect(stats.by_hour[8].total_tokens).toBe(0);
    expect(stats.by_hour[8].performance).toEqual(emptyServicePerformance());
    expect(stats.by_service).toEqual(response.by_service);
    expect(stats.by_client).toEqual(response.by_client);
  });

  it("pads multi-day windows to all local days and leaves by_hour empty", () => {
    const stats = parseModelStats(
      { ...response, by_hour: [] },
      dayWindow,
      "claude-sonnet-4",
    );
    expect(stats.by_day).toHaveLength(7);
    expect(stats.by_day[6].date).toBe(date);
    expect(stats.by_day[6].performance).toEqual(fullPerformance);
    expect(stats.by_day[0].total_tokens).toBe(0);
    expect(stats.by_day[0].performance).toEqual(emptyServicePerformance());
    expect(stats.by_hour).toEqual([]);
  });

  it("accepts zeroed empty responses and legacy 4-key performance objects", () => {
    const legacyPerf = {
      cache_hit_rate: null,
      output_tokens_per_second: null,
      cache_samples: 0,
      speed_samples: 0,
    };
    const empty = parseModelStats(
      {
        model: "gpt-5.2",
        totals: emptyUsageTotals(),
        status_counts: emptyUsageStatusCounts(),
        performance: legacyPerf,
        by_day: [],
        by_hour: [],
        by_service: [],
        by_client: [],
        scanned_records: 0,
      },
      dayWindow,
    );
    expect(empty.model).toBe("gpt-5.2");
    expect(empty.performance).toEqual(legacyPerf);
    expect(empty.by_day).toHaveLength(7);
    expect(empty.by_day[0].performance).toEqual(emptyServicePerformance());

    const blank = emptyModelStats("gpt-5.2", hourWindow);
    expect(blank.by_hour).toHaveLength(24);
    expect(blank.performance).toEqual(emptyServicePerformance());
  });

  it("rejects mismatched expected model name", () => {
    expect(() =>
      parseModelStats(response, hourWindow, "other-model"),
    ).toThrow();
  });

  it.each([
    { ...response, model: "" },
    { ...response, model: " claude-sonnet-4 " },
    { ...response, model: "claude\nsonnet" },
    { ...response, model: "m".repeat(1025) },
    { ...response, scanned_records: 12 },
    { ...response, status_counts: { ...statusCounts, succeeded: 11 } },
    { ...response, status_counts: { ...statusCounts, failed: 1 } },
    { ...response, status_counts: undefined },
    {
      ...response,
      performance: { ...fullPerformance, average_ttft_ms: -1 },
    },
    {
      ...response,
      performance: { ...fullPerformance, ttft_samples: 0 },
    },
    {
      ...response,
      by_day: [{ date: "2026-09-18", ...totals, performance: fullPerformance }],
    },
    {
      ...response,
      by_day: [response.by_day[0], response.by_day[0]],
    },
    {
      ...response,
      by_day: [{ date, ...totals }],
    },
    {
      ...response,
      by_hour: [{ date, hour: 24, ...totals, performance: fullPerformance }],
    },
    {
      ...response,
      by_hour: [response.by_hour[0], response.by_hour[0]],
    },
    {
      ...response,
      by_service: [{ id: "service_a", ...totals }],
    },
    {
      ...response,
      by_service: [response.by_service[0], response.by_service[0]],
    },
    {
      ...response,
      by_client: [response.by_client[0], response.by_client[0]],
    },
    { ...response, extra: true },
  ])("rejects malformed or inconsistent model stats", (value) => {
    expect(() => parseModelStats(value, hourWindow)).toThrow();
  });

  it("rejects hour buckets on a multi-day window", () => {
    expect(() => parseModelStats(response, dayWindow)).toThrow();
  });
});
