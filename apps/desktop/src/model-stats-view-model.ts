import { clientTypeName } from "@/components/ClientTypeIcon";
import type { SparklinePoint } from "@/components/Sparkline";
import {
  formatCacheRate,
  formatLatencyMs,
} from "@/components/UsagePerformanceDetails";
import { customRangeLabel } from "@/components/UsageRangePicker";
import { dayLabel } from "./chart-axis";
import { currentLocale } from "./i18n";
import type {
  ModelStats,
  ModelStatsDayBucket,
  ModelStatsGroup,
} from "./model-stats-model";
import type { BillingAmounts, BillingSummary } from "./pricing-model";
import { CLIENT_TYPES, type ClientType } from "./request-record-model";
import type { Service, ServiceKind } from "./service-model";
import {
  isCustomUsageRange,
  localDayKey,
  unattributedServiceLabel,
  unknownServiceLabel,
  type ServicePerformance,
  type UsageGroup,
  type UsageRange,
  type UsageRangePreset,
  type UsageSummary,
  type UsageWindow,
} from "./usage-range";

export interface ModelSparklines {
  tps: SparklinePoint[];
  cacheHitRate: SparklinePoint[];
  ttft: SparklinePoint[];
  requests: SparklinePoint[];
}

export interface ModelProviderRow {
  key: string;
  serviceId: string | null;
  name: string;
  kind: ServiceKind | null;
  enabled: boolean | null;
  inCatalog: boolean;
  requests: number;
  failedRequests: number;
  totalRequests: number;
  successRate: string | null;
  totalTokens: number;
  performance: ServicePerformance;
}

export interface ModelClientRow {
  key: string;
  clientType: ClientType | null;
  label: string;
  requests: number;
  succeededRequests: number;
  failedRequests: number;
  totalTokens: number;
}

export interface ActiveModelItem {
  id: string;
  total_tokens: number;
  requests: number;
  failed_requests: number;
  performance?: ServicePerformance;
}

const KNOWN_CLIENT_TYPES = new Set<string>(CLIENT_TYPES);
const MAX_SPARKLINE_DAY_POINTS = 31;
const TARGET_GROUPED_SPARKLINE_POINTS = 30;

/** Formats `succeeded / (succeeded + failed)` without rounding failures to 100%. */
export function formatSuccessRate(
  succeeded: number,
  failed: number,
): string | null {
  const total = succeeded + failed;
  if (total <= 0) return null;
  if (failed <= 0) return "100%";
  const percent = (succeeded / total) * 100;
  if (percent >= 99.95) return "99.9%";
  return `${percent.toFixed(1)}%`;
}

export function formatTpsValue(tps: number): string {
  return `${tps.toFixed(1)} tok/s`;
}

export function formatCacheRatePercent(rate: number): string {
  return `${formatCacheRate(rate)}%`;
}

export function formatPercentNumber(percent: number): string {
  return `${formatCacheRate(percent / 100)}%`;
}

export function formatUsageRangeLabel(
  range: UsageRange,
  todayLabel: string,
  presetLabel: (preset: UsageRangePreset) => string,
): string {
  return isCustomUsageRange(range)
    ? customRangeLabel(range, todayLabel)
    : presetLabel(range);
}

/**
 * Reuses the overview summary's resolved window when it already covers `range`,
 * so model statistics and billing requests share identical `from`/`to` bounds.
 */
export function matchingSummaryWindow(
  summary: UsageSummary | null,
  range: UsageRange,
): UsageWindow | null {
  if (!summary) return null;
  const window = summary.window;
  if (isCustomUsageRange(range)) {
    if (window.preset !== "custom") return null;
    const fromDay = localDayKey(new Date(window.from));
    const toDay = localDayKey(new Date(new Date(window.to).getTime() - 1));
    return fromDay === range.from && toDay === range.to ? window : null;
  }
  return window.preset === range ? window : null;
}

/** Sums official-price billing entries for one served model across official providers. */
export function modelBillingCost(
  billing: BillingSummary | null,
  model: string,
): BillingAmounts | null {
  let total: BillingAmounts | null = null;
  for (const row of billing?.by_model ?? []) {
    if (row.model !== model) continue;
    total = total
      ? {
          amount_usd: String(Number(total.amount_usd) + Number(row.amount_usd)),
          priced: total.priced + row.priced,
          unpriced: total.unpriced + row.unpriced,
          pending: total.pending + row.pending,
          revalued: total.revalued + row.revalued,
          requests: total.requests + row.requests,
        }
      : row;
  }
  return total;
}

export function asClientType(id: string | null): ClientType | null {
  if (!id || id === "unknown") return null;
  return KNOWN_CLIENT_TYPES.has(id) ? (id as ClientType) : null;
}

interface NormalizedSparkBucket {
  key: string;
  label: string;
  tps: number | null;
  cacheHitRate: number | null;
  ttftMs: number | null;
  requests: number;
}

function weightedAverage(
  items: ReadonlyArray<{ value: number | null | undefined; weight: number }>,
): number | null {
  let sum = 0;
  let totalWeight = 0;
  for (const item of items) {
    if (item.value == null || !Number.isFinite(item.value)) continue;
    const weight = item.weight > 0 ? item.weight : 1;
    sum += item.value * weight;
    totalWeight += weight;
  }
  return totalWeight > 0 ? sum / totalWeight : null;
}

function aggregateDayChunk(
  chunk: readonly ModelStatsDayBucket[],
): NormalizedSparkBucket {
  const first = chunk[0];
  const last = chunk[chunk.length - 1];
  const label =
    chunk.length === 1
      ? dayLabel(first.date, "short")
      : `${dayLabel(first.date, "short")} – ${dayLabel(last.date, "short")}`;
  const key = chunk.length === 1 ? first.date : `${first.date}~${last.date}`;

  let requests = 0;
  let sampleInput = 0;
  let sampleRead = 0;
  for (const bucket of chunk) {
    requests += bucket.requests + bucket.failed_requests;
    sampleInput += bucket.cache_sample_input_tokens;
    sampleRead += bucket.cache_sample_read_tokens;
  }

  const cacheHitRate =
    sampleInput > 0
      ? sampleRead / sampleInput
      : weightedAverage(
          chunk.map((bucket) => ({
            value: bucket.performance.cache_hit_rate,
            weight: bucket.performance.cache_samples,
          })),
        );
  const tps = weightedAverage(
    chunk.map((bucket) => ({
      value: bucket.performance.output_tokens_per_second,
      weight: bucket.performance.speed_samples,
    })),
  );
  const ttftMs = weightedAverage(
    chunk.map((bucket) => ({
      value: bucket.performance.average_ttft_ms,
      weight: bucket.performance.ttft_samples ?? 0,
    })),
  );

  return { key, label, tps, cacheHitRate, ttftMs, requests };
}

function sparkBuckets(stats: ModelStats): NormalizedSparkBucket[] {
  if (stats.by_hour.length > 0) {
    return stats.by_hour.map((bucket) => ({
      key: `${bucket.date}T${bucket.hour}`,
      label: `${String(bucket.hour).padStart(2, "0")}:00`,
      tps: bucket.performance.output_tokens_per_second,
      cacheHitRate: bucket.performance.cache_hit_rate,
      ttftMs: bucket.performance.average_ttft_ms ?? null,
      requests: bucket.requests + bucket.failed_requests,
    }));
  }
  if (stats.by_day.length <= MAX_SPARKLINE_DAY_POINTS) {
    return stats.by_day.map((bucket) => ({
      key: bucket.date,
      label: dayLabel(bucket.date, "short"),
      tps: bucket.performance.output_tokens_per_second,
      cacheHitRate: bucket.performance.cache_hit_rate,
      ttftMs: bucket.performance.average_ttft_ms ?? null,
      requests: bucket.requests + bucket.failed_requests,
    }));
  }
  const chunkSize = Math.ceil(
    stats.by_day.length / TARGET_GROUPED_SPARKLINE_POINTS,
  );
  const grouped: NormalizedSparkBucket[] = [];
  for (let start = 0; start < stats.by_day.length; start += chunkSize) {
    grouped.push(
      aggregateDayChunk(stats.by_day.slice(start, start + chunkSize)),
    );
  }
  return grouped;
}

/**
 * Builds sparkline series for the four model metric tiles. Buckets without
 * samples map to value `0` (baseline hairline) with `"—"` display text so
 * missing data never masquerades as 0% or 0 ms.
 */
export function buildModelSparklines(stats: ModelStats): ModelSparklines {
  const buckets = sparkBuckets(stats);
  return {
    tps: buckets.map((bucket) =>
      bucket.tps == null
        ? { key: bucket.key, label: bucket.label, value: 0, display: "—" }
        : { key: bucket.key, label: bucket.label, value: bucket.tps },
    ),
    cacheHitRate: buckets.map((bucket) =>
      bucket.cacheHitRate == null
        ? { key: bucket.key, label: bucket.label, value: 0, display: "—" }
        : {
            key: bucket.key,
            label: bucket.label,
            value: bucket.cacheHitRate * 100,
            display: formatCacheRatePercent(bucket.cacheHitRate),
          },
    ),
    ttft: buckets.map((bucket) =>
      bucket.ttftMs == null
        ? { key: bucket.key, label: bucket.label, value: 0, display: "—" }
        : {
            key: bucket.key,
            label: bucket.label,
            value: bucket.ttftMs,
            display: formatLatencyMs(bucket.ttftMs),
          },
    ),
    requests: buckets.map((bucket) => ({
      key: bucket.key,
      label: bucket.label,
      value: bucket.requests,
    })),
  };
}

/** Joins `stats.by_service` with the provider catalog for tables and bars. */
export function buildProviderRows(
  byService: readonly ModelStatsGroup[],
  services: readonly Service[],
): ModelProviderRow[] {
  const byId = new Map(services.map((service) => [service.id, service]));
  const rows: ModelProviderRow[] = [];
  for (const group of byService) {
    const totalRequests = group.requests + group.failed_requests;
    if (totalRequests === 0 && group.total_tokens === 0) continue;
    if (group.id === null) {
      rows.push({
        key: "__unattributed__",
        serviceId: null,
        name: unattributedServiceLabel(),
        kind: null,
        enabled: null,
        inCatalog: false,
        requests: group.requests,
        failedRequests: group.failed_requests,
        totalRequests,
        successRate: formatSuccessRate(group.requests, group.failed_requests),
        totalTokens: group.total_tokens,
        performance: group.performance,
      });
      continue;
    }
    const service = byId.get(group.id);
    rows.push({
      key: group.id,
      serviceId: group.id,
      name: service ? service.name : unknownServiceLabel(),
      kind: service ? service.kind : null,
      enabled: service ? service.enabled : null,
      inCatalog: service !== undefined,
      requests: group.requests,
      failedRequests: group.failed_requests,
      totalRequests,
      successRate: formatSuccessRate(group.requests, group.failed_requests),
      totalTokens: group.total_tokens,
      performance: group.performance,
    });
  }
  return rows;
}

/** Orders provider rows by cache hit rate descending, putting missing rates last. */
export function sortProvidersByCacheRate(
  rows: readonly ModelProviderRow[],
): ModelProviderRow[] {
  return [...rows].sort((left, right) => {
    const leftRate = left.performance.cache_hit_rate;
    const rightRate = right.performance.cache_hit_rate;
    if (leftRate === null && rightRate !== null) return 1;
    if (leftRate !== null && rightRate === null) return -1;
    if (leftRate !== null && rightRate !== null && rightRate !== leftRate) {
      return rightRate - leftRate;
    }
    if (right.totalTokens !== left.totalTokens) {
      return right.totalTokens - left.totalTokens;
    }
    if (right.totalRequests !== left.totalRequests) {
      return right.totalRequests - left.totalRequests;
    }
    return left.name.localeCompare(right.name, currentLocale());
  });
}

/** Builds client distribution rows ordered by total request count descending. */
export function buildClientBreakdownRows(
  byClient: readonly ModelStatsGroup[],
): ModelClientRow[] {
  const rows: ModelClientRow[] = [];
  for (const group of byClient) {
    const requests = group.requests + group.failed_requests;
    if (requests === 0) continue;
    const clientType = asClientType(group.id);
    const label =
      clientType !== null
        ? clientTypeName(clientType)
        : group.id === null || group.id === "unknown"
          ? clientTypeName(null)
          : group.id;
    rows.push({
      key: group.id ?? "__unknown__",
      clientType,
      label,
      requests,
      succeededRequests: group.requests,
      failedRequests: group.failed_requests,
      totalTokens: group.total_tokens,
    });
  }
  return rows.sort((left, right) => {
    if (right.requests !== left.requests) return right.requests - left.requests;
    if (right.totalTokens !== left.totalTokens) {
      return right.totalTokens - left.totalTokens;
    }
    return left.label.localeCompare(right.label, currentLocale());
  });
}

/**
 * Active models for the master list. Keeps `pinnedModel` visible with zero
 * activity if it was opened explicitly or stayed selected across a range change.
 */
export function buildActiveModelList(
  byModel: readonly UsageGroup[],
  pinnedModel: string | null,
): ActiveModelItem[] {
  const active: ActiveModelItem[] = [];
  for (const group of byModel) {
    if (group.id === null) continue;
    if (group.total_tokens === 0 && group.requests === 0) continue;
    active.push({
      id: group.id,
      total_tokens: group.total_tokens,
      requests: group.requests,
      failed_requests: group.failed_requests,
      performance: group.performance,
    });
  }
  if (pinnedModel && !active.some((item) => item.id === pinnedModel)) {
    active.unshift({
      id: pinnedModel,
      total_tokens: 0,
      requests: 0,
      failed_requests: 0,
    });
  }
  return active;
}
