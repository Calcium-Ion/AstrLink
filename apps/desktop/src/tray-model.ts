import type { CorePhase, InferencePortFallback } from "./core-model";
import {
  convertUSD,
  displayCurrency,
  formatCurrency,
  smallestUnit,
} from "./currency-display";
import {
  parseTrayPreferences,
  type TrayPreferences,
} from "./preferences-model";
import {
  subscriptionKinds as subscriptionServiceKinds,
  type ServiceKind,
} from "./service-model";
import { cacheHitRate } from "./usage-range";

/**
 * What the tray popover renders. Mirrors `TrayStateSnapshot` in
 * `internal/ui/tray_model.go`; the host is the single source of truth for both
 * the popover and the settings preview.
 */
export interface TrayCoreView {
  phase: CorePhase;
  inference_url: string | null;
  core_version: string | null;
  inference_port_fallback: InferencePortFallback | null;
  last_error: string | null;
  recovery_attempt: number;
  recovery_scheduled: boolean;
  /** An agent is reading records through the CLI right now. */
  observer_active: boolean;
  /** How far that agent's latest read reached, while it is active. */
  observer_read_level: TrayObserverReadLevel | null;
  /** Agent requests for raw audit content awaiting the operator. */
  pending_raw_access: number;
  /** Timed agent grants to raw content still running. */
  active_raw_grants: number;
  /** No raw password is set; only the main window sets one up. */
  raw_password_required: boolean;
  /** The latest raw password or key change this Core recorded. */
  raw_key_event: TrayRawKeyEvent | null;
  /** The raw key differs from the desktop's pin; only the main window resolves it. */
  raw_key_replaced: boolean;
}

export type TrayObserverReadLevel = "metadata" | "shareable" | "raw";

export type TrayRawKeyEventKind =
  | "raw_password_set"
  | "raw_password_changed"
  | "raw_key_reset";

export interface TrayRawKeyEvent {
  kind: TrayRawKeyEventKind;
  /** RFC 3339, from Core. */
  at: string;
}

const rawKeyEventKinds = new Set<TrayRawKeyEventKind>([
  "raw_password_set",
  "raw_password_changed",
  "raw_key_reset",
]);

const observerReadLevels = new Set<TrayObserverReadLevel>([
  "metadata",
  "shareable",
  "raw",
]);

export interface TrayUsageTotals {
  requests: number;
  failed: number;
  total_tokens: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_sample_input_tokens: number;
  cache_sample_read_tokens: number;
}

export interface TrayShare {
  name: string;
  percent: number;
}

export interface TrayCost {
  amount_usd: number;
  unpriced: number;
}

export interface TrayLastRequest {
  started_at: string;
  model: string | null;
  latency_ms: number | null;
  failed: boolean;
}

export interface TrayWindow {
  /** Provider-named limit (Kimi "Monthly", Claude "Opus"); null for the primary pair. */
  label: string | null;
  limit_window_seconds: number | null;
  secondary: boolean;
  used_percent: number;
  reset_at: string | null;
}

export interface TraySubscription {
  name: string;
  kind: ServiceKind;
  windows: TrayWindow[];
}

/** Plan-backed kinds the host lists; mirrors `subscriptionKinds` in `internal/ui/tray_model.go`. */
const subscriptionKinds = new Set<ServiceKind>([
  ...subscriptionServiceKinds,
  "kimi_coding",
  "glm_coding",
  "minimax_coding",
  "opencode_go",
]);

/** Today's privacy counts; mirrors `PrivacyDigest` in `internal/ui/tray_model.go`. */
export interface TrayPrivacy {
  /** The policy switch right now; null when the host could not read it. */
  enabled: boolean | null;
  /** Calls the policy finished checking. */
  checked: number;
  redacted: number;
  warned: number;
  blocked: number;
  /** Calls that reached the model unchecked because the check failed. */
  unchecked: number;
  replaced: number;
  restored: number;
  unrestored: number;
  /** Kinds found, the most frequent first. */
  kinds: Array<{ kind: string; count: number }>;
}

export interface TrayUsageDigest {
  today: TrayUsageTotals | null;
  /** Tokens per local hour of today; 24 slots or empty when unknown. */
  hourly_tokens: number[];
  yesterday_tokens: number | null;
  top_model: TrayShare | null;
  cost_today: TrayCost | null;
  privacy: TrayPrivacy | null;
  top_client: TrayShare | null;
  last_request: TrayLastRequest | null;
  month_tokens: number | null;
  subscriptions: TraySubscription[];
}

export interface TrayState {
  app_version: string;
  platform: string;
  view: TrayCoreView;
  digest: TrayUsageDigest | null;
  digest_age_ms: number | null;
  tray: TrayPreferences;
  /** The popover hangs below its anchor (menu bar) or rises above it (taskbar). */
  popover_below: boolean;
}

export type TrayAction =
  | { kind: "open" }
  | { kind: "navigate"; page: string }
  | { kind: "copy_address" }
  | { kind: "core"; op: "start" | "stop" | "restart" }
  | { kind: "refresh" }
  | { kind: "raw_access" }
  | { kind: "quit" };

const phases = new Set<CorePhase>([
  "stopped",
  "spawning",
  "waiting_for_ready",
  "handshaking",
  "ready",
  "stopping",
  "exited",
  "error",
]);

function invalid(path: string, detail: string): never {
  throw new Error(`Invalid AstrLink tray state at ${path}: ${detail}`);
}

function objectAt(value: unknown, path: string): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return invalid(path, "expected an object");
  }
  return value as Record<string, unknown>;
}

function exactKeys(
  value: Record<string, unknown>,
  expected: readonly string[],
  path: string,
): void {
  const keys = new Set(expected);
  for (const key of Object.keys(value)) {
    if (!keys.has(key)) invalid(`${path}.${key}`, "unexpected field");
  }
  for (const key of expected) {
    if (!Object.hasOwn(value, key)) invalid(`${path}.${key}`, "missing field");
  }
}

function stringAt(value: unknown, path: string, max = 1024): string {
  if (typeof value !== "string" || value.length > max) {
    return invalid(path, `expected a string of at most ${max} characters`);
  }
  return value;
}

function nullableStringAt(
  value: unknown,
  path: string,
  max = 1024,
): string | null {
  return value === null ? null : stringAt(value, path, max);
}

function countAt(value: unknown, path: string): number {
  if (!Number.isSafeInteger(value) || (value as number) < 0) {
    return invalid(path, "expected a non-negative integer");
  }
  return value as number;
}

function nullableCountAt(value: unknown, path: string): number | null {
  return value === null ? null : countAt(value, path);
}

function numberAt(value: unknown, path: string): number {
  if (typeof value !== "number" || !Number.isFinite(value)) {
    return invalid(path, "expected a finite number");
  }
  return value;
}

function booleanAt(value: unknown, path: string): boolean {
  if (typeof value !== "boolean") return invalid(path, "expected a boolean");
  return value;
}

function nullable<T>(
  value: unknown,
  path: string,
  parse: (value: unknown, path: string) => T,
): T | null {
  return value === null ? null : parse(value, path);
}

function parseView(value: unknown, path: string): TrayCoreView {
  const view = objectAt(value, path);
  exactKeys(
    view,
    [
      "phase",
      "inference_url",
      "core_version",
      "inference_port_fallback",
      "last_error",
      "recovery_attempt",
      "recovery_scheduled",
      "observer_active",
      "observer_read_level",
      "pending_raw_access",
      "active_raw_grants",
      "raw_password_required",
      "raw_key_event",
      "raw_key_replaced",
    ],
    path,
  );
  if (typeof view.phase !== "string" || !phases.has(view.phase as CorePhase)) {
    invalid(`${path}.phase`, "unknown Core phase");
  }
  const fallback = nullable(
    view.inference_port_fallback,
    `${path}.inference_port_fallback`,
    (raw, rawPath) => {
      const object = objectAt(raw, rawPath);
      exactKeys(object, ["requested_port", "active_port"], rawPath);
      return {
        requested_port: countAt(
          object.requested_port,
          `${rawPath}.requested_port`,
        ),
        active_port: countAt(object.active_port, `${rawPath}.active_port`),
      };
    },
  );
  return {
    phase: view.phase as CorePhase,
    inference_url: nullableStringAt(
      view.inference_url,
      `${path}.inference_url`,
      256,
    ),
    core_version: nullableStringAt(
      view.core_version,
      `${path}.core_version`,
      64,
    ),
    inference_port_fallback: fallback,
    last_error: nullableStringAt(view.last_error, `${path}.last_error`, 4096),
    recovery_attempt: countAt(
      view.recovery_attempt,
      `${path}.recovery_attempt`,
    ),
    recovery_scheduled: booleanAt(
      view.recovery_scheduled,
      `${path}.recovery_scheduled`,
    ),
    observer_active: booleanAt(view.observer_active, `${path}.observer_active`),
    observer_read_level: nullable(
      view.observer_read_level,
      `${path}.observer_read_level`,
      (raw, rawPath) => {
        if (
          typeof raw !== "string" ||
          !observerReadLevels.has(raw as TrayObserverReadLevel)
        ) {
          invalid(rawPath, "unknown read level");
        }
        return raw as TrayObserverReadLevel;
      },
    ),
    pending_raw_access: countAt(
      view.pending_raw_access,
      `${path}.pending_raw_access`,
    ),
    active_raw_grants: countAt(
      view.active_raw_grants,
      `${path}.active_raw_grants`,
    ),
    raw_password_required: booleanAt(
      view.raw_password_required,
      `${path}.raw_password_required`,
    ),
    raw_key_event: nullable(
      view.raw_key_event,
      `${path}.raw_key_event`,
      (raw, rawPath) => {
        const event = objectAt(raw, rawPath);
        exactKeys(event, ["kind", "at"], rawPath);
        if (
          typeof event.kind !== "string" ||
          !rawKeyEventKinds.has(event.kind as TrayRawKeyEventKind)
        ) {
          invalid(`${rawPath}.kind`, "unknown raw key event");
        }
        const at = nullableStringAt(event.at, `${rawPath}.at`, 64);
        if (at === null || Number.isNaN(Date.parse(at))) {
          invalid(`${rawPath}.at`, "expected an RFC 3339 time");
        }
        return { kind: event.kind as TrayRawKeyEventKind, at };
      },
    ),
    raw_key_replaced: booleanAt(
      view.raw_key_replaced,
      `${path}.raw_key_replaced`,
    ),
  };
}

function parseShare(value: unknown, path: string): TrayShare {
  const share = objectAt(value, path);
  exactKeys(share, ["name", "percent"], path);
  const percent = countAt(share.percent, `${path}.percent`);
  if (percent > 100) invalid(`${path}.percent`, "expected 0 through 100");
  return { name: stringAt(share.name, `${path}.name`, 256), percent };
}

function parsePrivacy(value: unknown, path: string): TrayPrivacy {
  const privacy = objectAt(value, path);
  exactKeys(
    privacy,
    [
      "enabled",
      "checked",
      "redacted",
      "warned",
      "blocked",
      "unchecked",
      "replaced",
      "restored",
      "unrestored",
      "kinds",
    ],
    path,
  );
  if (!Array.isArray(privacy.kinds) || privacy.kinds.length > 16) {
    invalid(`${path}.kinds`, "expected at most 16 kinds");
  }
  const counts = {
    checked: countAt(privacy.checked, `${path}.checked`),
    redacted: countAt(privacy.redacted, `${path}.redacted`),
    warned: countAt(privacy.warned, `${path}.warned`),
    blocked: countAt(privacy.blocked, `${path}.blocked`),
  };
  if (counts.redacted + counts.warned + counts.blocked > counts.checked) {
    invalid(`${path}.checked`, "fewer checks than outcomes");
  }
  return {
    enabled: nullable(privacy.enabled, `${path}.enabled`, booleanAt),
    ...counts,
    unchecked: countAt(privacy.unchecked, `${path}.unchecked`),
    replaced: countAt(privacy.replaced, `${path}.replaced`),
    restored: countAt(privacy.restored, `${path}.restored`),
    unrestored: countAt(privacy.unrestored, `${path}.unrestored`),
    kinds: (privacy.kinds as unknown[]).map((raw, index) => {
      const kindPath = `${path}.kinds[${index}]`;
      const kind = objectAt(raw, kindPath);
      exactKeys(kind, ["kind", "count"], kindPath);
      return {
        kind: stringAt(kind.kind, `${kindPath}.kind`, 64),
        count: countAt(kind.count, `${kindPath}.count`),
      };
    }),
  };
}

function parseDigest(value: unknown, path: string): TrayUsageDigest {
  const digest = objectAt(value, path);
  exactKeys(
    digest,
    [
      "today",
      "hourly_tokens",
      "yesterday_tokens",
      "top_model",
      "cost_today",
      "privacy",
      "top_client",
      "last_request",
      "month_tokens",
      "subscriptions",
    ],
    path,
  );
  const today = nullable(digest.today, `${path}.today`, (raw, rawPath) => {
    const totals = objectAt(raw, rawPath);
    const sampleKeys = [
      "cache_sample_input_tokens",
      "cache_sample_read_tokens",
    ];
    const hasSample = sampleKeys.some((key) => Object.hasOwn(totals, key));
    exactKeys(
      totals,
      [
        "requests",
        "failed",
        "total_tokens",
        "input_tokens",
        "cache_read_tokens",
        ...(hasSample ? sampleKeys : []),
      ],
      rawPath,
    );
    const today: TrayUsageTotals = {
      requests: countAt(totals.requests, `${rawPath}.requests`),
      failed: countAt(totals.failed, `${rawPath}.failed`),
      total_tokens: countAt(totals.total_tokens, `${rawPath}.total_tokens`),
      input_tokens: countAt(totals.input_tokens, `${rawPath}.input_tokens`),
      cache_read_tokens: countAt(
        totals.cache_read_tokens,
        `${rawPath}.cache_read_tokens`,
      ),
      cache_sample_input_tokens: hasSample
        ? countAt(
            totals.cache_sample_input_tokens,
            `${rawPath}.cache_sample_input_tokens`,
          )
        : 0,
      cache_sample_read_tokens: hasSample
        ? countAt(
            totals.cache_sample_read_tokens,
            `${rawPath}.cache_sample_read_tokens`,
          )
        : 0,
    };
    if (
      today.cache_sample_read_tokens > today.cache_sample_input_tokens ||
      today.cache_sample_input_tokens > today.input_tokens
    ) {
      invalid(rawPath, "invalid cache usage sample");
    }
    return today;
  });
  if (
    !Array.isArray(digest.hourly_tokens) ||
    (digest.hourly_tokens.length !== 0 && digest.hourly_tokens.length !== 24)
  ) {
    invalid(`${path}.hourly_tokens`, "expected 0 or 24 entries");
  }
  const hourly = (digest.hourly_tokens as unknown[]).map((tokens, index) =>
    countAt(tokens, `${path}.hourly_tokens[${index}]`),
  );
  const cost = nullable(
    digest.cost_today,
    `${path}.cost_today`,
    (raw, rawPath) => {
      const object = objectAt(raw, rawPath);
      exactKeys(object, ["amount_usd", "unpriced"], rawPath);
      const amount = numberAt(object.amount_usd, `${rawPath}.amount_usd`);
      if (amount < 0)
        invalid(`${rawPath}.amount_usd`, "expected a non-negative amount");
      return {
        amount_usd: amount,
        unpriced: countAt(object.unpriced, `${rawPath}.unpriced`),
      };
    },
  );
  const privacy = nullable(digest.privacy, `${path}.privacy`, parsePrivacy);
  const last = nullable(
    digest.last_request,
    `${path}.last_request`,
    (raw, rawPath) => {
      const object = objectAt(raw, rawPath);
      exactKeys(
        object,
        ["started_at", "model", "latency_ms", "failed"],
        rawPath,
      );
      const startedAt = stringAt(
        object.started_at,
        `${rawPath}.started_at`,
        64,
      );
      if (Number.isNaN(Date.parse(startedAt)))
        invalid(`${rawPath}.started_at`, "expected a timestamp");
      return {
        started_at: startedAt,
        model: nullableStringAt(object.model, `${rawPath}.model`, 256),
        latency_ms: nullableCountAt(object.latency_ms, `${rawPath}.latency_ms`),
        failed: booleanAt(object.failed, `${rawPath}.failed`),
      };
    },
  );
  if (
    !Array.isArray(digest.subscriptions) ||
    digest.subscriptions.length > 16
  ) {
    invalid(`${path}.subscriptions`, "expected a bounded array");
  }
  const subscriptions = (digest.subscriptions as unknown[]).map(
    (raw, index) => {
      const subscriptionPath = `${path}.subscriptions[${index}]`;
      const object = objectAt(raw, subscriptionPath);
      exactKeys(object, ["name", "kind", "windows"], subscriptionPath);
      if (
        typeof object.kind !== "string" ||
        !subscriptionKinds.has(object.kind as ServiceKind)
      ) {
        invalid(`${subscriptionPath}.kind`, "unknown subscription kind");
      }
      if (
        !Array.isArray(object.windows) ||
        object.windows.length === 0 ||
        object.windows.length > 8
      ) {
        invalid(`${subscriptionPath}.windows`, "expected 1 through 8 windows");
      }
      return {
        name: stringAt(object.name, `${subscriptionPath}.name`, 256),
        kind: object.kind as ServiceKind,
        windows: (object.windows as unknown[]).map((rawWindow, windowIndex) => {
          const windowPath = `${subscriptionPath}.windows[${windowIndex}]`;
          const window = objectAt(rawWindow, windowPath);
          exactKeys(
            window,
            [
              "label",
              "limit_window_seconds",
              "secondary",
              "used_percent",
              "reset_at",
            ],
            windowPath,
          );
          const used = numberAt(
            window.used_percent,
            `${windowPath}.used_percent`,
          );
          if (used < 0)
            invalid(
              `${windowPath}.used_percent`,
              "expected a non-negative percent",
            );
          const resetAt = nullableStringAt(
            window.reset_at,
            `${windowPath}.reset_at`,
            64,
          );
          if (resetAt !== null && Number.isNaN(Date.parse(resetAt))) {
            invalid(`${windowPath}.reset_at`, "expected a timestamp");
          }
          return {
            label: nullableStringAt(window.label, `${windowPath}.label`, 64),
            limit_window_seconds: nullableCountAt(
              window.limit_window_seconds,
              `${windowPath}.limit_window_seconds`,
            ),
            secondary: booleanAt(window.secondary, `${windowPath}.secondary`),
            used_percent: used,
            reset_at: resetAt,
          };
        }),
      };
    },
  );
  return {
    today,
    hourly_tokens: hourly,
    yesterday_tokens: nullableCountAt(
      digest.yesterday_tokens,
      `${path}.yesterday_tokens`,
    ),
    top_model: nullable(digest.top_model, `${path}.top_model`, parseShare),
    cost_today: cost,
    privacy,
    top_client: nullable(digest.top_client, `${path}.top_client`, parseShare),
    last_request: last,
    month_tokens: nullableCountAt(digest.month_tokens, `${path}.month_tokens`),
    subscriptions,
  };
}

export function parseTrayState(value: unknown): TrayState {
  const root = objectAt(value, "$");
  exactKeys(
    root,
    [
      "app_version",
      "platform",
      "view",
      "digest",
      "digest_age_ms",
      "tray",
      "popover_below",
    ],
    "$",
  );
  return {
    app_version: stringAt(root.app_version, "$.app_version", 64),
    platform: stringAt(root.platform, "$.platform", 32),
    view: parseView(root.view, "$.view"),
    digest: nullable(root.digest, "$.digest", parseDigest),
    digest_age_ms: nullableCountAt(root.digest_age_ms, "$.digest_age_ms"),
    tray: parseTrayPreferences(root.tray, "$.tray"),
    popover_below: booleanAt(root.popover_below, "$.popover_below"),
  };
}

/** Compact token counts for tiles: 912, 1.2K, 348K, 1.2M, 48M, 2B. */
export function formatCompactTokens(tokens: number): string {
  const value = Math.max(0, tokens);
  const scale = (divisor: number, unit: string) => {
    const scaled = value / divisor;
    if (scaled >= 100) return `${Math.round(scaled)}${unit}`;
    const text = scaled.toFixed(1).replace(/\.0$/, "");
    return `${text}${unit}`;
  };
  if (value >= 1_000_000_000) return scale(1_000_000_000, "B");
  if (value >= 1_000_000) return scale(1_000_000, "M");
  if (value >= 1_000) return scale(1_000, "K");
  return `${Math.round(value)}`;
}

/** Today's cost in the display currency: `$0.83`, `<$0.01`, `$0.00`. */
export function formatUsd(amountUSD: number): string {
  const currency = displayCurrency();
  const amount = convertUSD(amountUSD, currency);
  const unit = smallestUnit(currency);
  if (!Number.isFinite(amount) || amount <= 0)
    return formatCurrency(0, currency.digits, currency);
  if (amount < unit)
    return `<${formatCurrency(unit, currency.digits, currency)}`;
  return formatCurrency(amount, currency.digits, currency);
}

/** Signed percent change of today against yesterday; null without a baseline. */
export function percentChange(today: number, yesterday: number): number | null {
  if (yesterday <= 0) return null;
  return Math.round(((today - yesterday) * 100) / yesterday);
}

export function cacheHitPercent(totals: TrayUsageTotals): number | null {
  const rate = cacheHitRate(totals);
  return rate === null ? null : Math.round(rate * 100);
}
