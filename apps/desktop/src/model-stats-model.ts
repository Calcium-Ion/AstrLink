import {
  emptyServicePerformance,
  emptyUsageStatusCounts,
  emptyUsageTotals,
  usageWindowDayKeys,
  usageWindowHourSlots,
  type ServicePerformance,
  type UsageDayBucket,
  type UsageGroup,
  type UsageHourBucket,
  type UsageStatusCounts,
  type UsageTotals,
  type UsageWindow,
} from "./usage-range";
import { parseUsagePerformance } from "./usage-summary-model";

export interface ModelStatsDayBucket extends UsageDayBucket {
  performance: ServicePerformance;
}

export interface ModelStatsHourBucket extends UsageHourBucket {
  performance: ServicePerformance;
}

export interface ModelStatsGroup extends UsageGroup {
  performance: ServicePerformance;
}

/**
 * Deep usage and performance statistics for one served model over a calendar
 * window. Sparse day/hour buckets from Core are padded across every slot of
 * `window` so trend sparklines always see a contiguous ordered series.
 */
export interface ModelStats {
  window: UsageWindow;
  model: string;
  totals: UsageTotals;
  status_counts: UsageStatusCounts;
  performance: ServicePerformance;
  /** One bucket per local day in the window, empty days included. */
  by_day: ModelStatsDayBucket[];
  /** Local-hour buckets for an hourly window, empty hours included; empty otherwise. */
  by_hour: ModelStatsHourBucket[];
  /** Per-provider breakdown with performance populated. */
  by_service: ModelStatsGroup[];
  /** Per-client breakdown with performance populated; unknown clients share id: null. */
  by_client: ModelStatsGroup[];
  scanned_records: number;
}

const sampleKeys = ["cache_sample_input_tokens", "cache_sample_read_tokens"];
const totalKeys = Object.keys(emptyUsageTotals()).filter(
  (key) => !sampleKeys.includes(key),
);
const statusKeys = Object.keys(emptyUsageStatusCounts());

export function emptyModelStats(
  model: string,
  window: UsageWindow,
): ModelStats {
  return {
    window,
    model,
    totals: emptyUsageTotals(),
    status_counts: emptyUsageStatusCounts(),
    performance: emptyServicePerformance(),
    by_day: usageWindowDayKeys(window).map((date) => ({
      date,
      ...emptyUsageTotals(),
      performance: emptyServicePerformance(),
    })),
    by_hour: usageWindowHourSlots(window).map((slot) => ({
      ...slot,
      ...emptyUsageTotals(),
      performance: emptyServicePerformance(),
    })),
    by_service: [],
    by_client: [],
    scanned_records: 0,
  };
}

function objectAt(value: unknown, keys: string[]): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("Invalid model stats object");
  }
  const object = value as Record<string, unknown>;
  if (
    Object.keys(object).length !== keys.length ||
    keys.some((key) => !Object.hasOwn(object, key))
  ) {
    throw new Error("Invalid model stats fields");
  }
  return object;
}

function count(value: unknown): number {
  if (!Number.isSafeInteger(value) || (value as number) < 0) {
    throw new Error("Invalid model stats count");
  }
  return value as number;
}

function arrayAt(value: unknown): unknown[] {
  if (!Array.isArray(value)) throw new Error("Invalid model stats array");
  return value;
}

function totalsObjectAt(
  value: unknown,
  extra: string[] = [],
): Record<string, unknown> {
  const hasSamples =
    value !== null &&
    typeof value === "object" &&
    sampleKeys.some((key) => Object.hasOwn(value, key));
  return objectAt(value, [
    ...extra,
    ...totalKeys,
    ...(hasSamples ? sampleKeys : []),
  ]);
}

function totalsAt(object: Record<string, unknown>): UsageTotals {
  const totals = emptyUsageTotals();
  for (const key of Object.keys(totals) as (keyof UsageTotals)[]) {
    if (Object.hasOwn(object, key)) totals[key] = count(object[key]);
  }
  if (
    totals.cache_sample_read_tokens > totals.cache_sample_input_tokens ||
    totals.cache_sample_input_tokens > totals.input_tokens
  ) {
    throw new Error("Invalid model stats cache sample");
  }
  return totals;
}

function modelNameAt(value: unknown): string {
  if (
    typeof value !== "string" ||
    value.length === 0 ||
    value.trim() !== value ||
    [...value].length > 1024 ||
    /[\p{Cc}]/u.test(value)
  ) {
    throw new Error("Invalid model stats model name");
  }
  return value;
}

function groupsAt(value: unknown): ModelStatsGroup[] {
  const seen = new Set<string | null>();
  return arrayAt(value).map((entry) => {
    const object = totalsObjectAt(entry, ["id", "performance"]);
    const id = object.id;
    if (
      id !== null &&
      (typeof id !== "string" || !id.trim() || [...id].length > 1024)
    ) {
      throw new Error("Invalid model stats group");
    }
    if (seen.has(id as string | null)) {
      throw new Error("Duplicate model stats group");
    }
    seen.add(id as string | null);
    return {
      id: id as string | null,
      ...totalsAt(object),
      performance: parseUsagePerformance(object.performance),
    };
  });
}

/**
 * Validates Core's sparse model stats response and pads `by_day` / `by_hour`
 * across every slot of `window`.
 */
export function parseModelStats(
  value: unknown,
  window: UsageWindow,
  expectedModel?: string,
): ModelStats {
  const object = objectAt(value, [
    "model",
    "totals",
    "status_counts",
    "performance",
    "by_day",
    "by_hour",
    "by_service",
    "by_client",
    "scanned_records",
  ]);
  const model = modelNameAt(object.model);
  if (expectedModel !== undefined && model !== expectedModel) {
    throw new Error("Mismatched model stats model");
  }
  const stats = emptyModelStats(model, window);
  stats.totals = totalsAt(totalsObjectAt(object.totals));
  stats.scanned_records = count(object.scanned_records);
  const statuses = objectAt(object.status_counts, statusKeys);
  for (const key of statusKeys) {
    stats.status_counts[key as keyof UsageStatusCounts] = count(statuses[key]);
  }
  if (
    stats.scanned_records !==
      stats.totals.requests + stats.totals.failed_requests ||
    stats.status_counts.succeeded !== stats.totals.requests ||
    stats.status_counts.failed !== stats.totals.failed_requests
  ) {
    throw new Error("Inconsistent model stats counts");
  }
  stats.performance = parseUsagePerformance(object.performance);
  stats.by_service = groupsAt(object.by_service);
  stats.by_client = groupsAt(object.by_client);

  const fill = (raw: unknown, hourly: boolean) => {
    const buckets: Array<ModelStatsDayBucket | ModelStatsHourBucket> = hourly
      ? stats.by_hour
      : stats.by_day;
    const keyOf = (date: unknown, hour: unknown) =>
      hourly ? `${date}T${hour}` : String(date);
    const byKey = new Map(
      buckets.map((bucket) => [
        keyOf(bucket.date, "hour" in bucket ? bucket.hour : undefined),
        bucket,
      ]),
    );
    const seen = new Set<string>();
    for (const entry of arrayAt(raw)) {
      const bucket = totalsObjectAt(entry, [
        "date",
        ...(hourly ? ["hour"] : []),
        "performance",
      ]);
      if (
        typeof bucket.date !== "string" ||
        !/^\d{4}-\d{2}-\d{2}$/.test(bucket.date) ||
        (hourly &&
          (!Number.isInteger(bucket.hour) ||
            (bucket.hour as number) < 0 ||
            (bucket.hour as number) > 23))
      ) {
        throw new Error("Invalid model stats bucket");
      }
      const key = keyOf(bucket.date, bucket.hour);
      const target = byKey.get(key);
      if (!target || seen.has(key)) {
        throw new Error("Unexpected model stats bucket");
      }
      seen.add(key);
      Object.assign(target, totalsAt(bucket));
      target.performance = parseUsagePerformance(bucket.performance);
    }
  };
  fill(object.by_day, false);
  fill(object.by_hour, true);
  return stats;
}
