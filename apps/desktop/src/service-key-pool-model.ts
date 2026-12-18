import { i18n } from "./i18n";
import { parseNewAPIChannelConnection } from "./newapi-connection-model";
import type { RequestRecovery } from "./request-record-model";
import {
  isSubscriptionKind,
  type KeyRotationStrategy,
  type Service,
  type ServiceAuthScheme,
  type ServiceKey,
  type ServiceKeyInput,
  type ServiceKeyRisk,
  type ServiceKeyRiskCode,
  type ServiceKind,
} from "./service-model";

export const MAX_SERVICE_KEYS = 64;
export const MAX_SERVICE_KEY_LABEL_LENGTH = 64;
export const MAX_SERVICE_KEY_SECRET_BYTES = 16_384;

const CONTROL_CHAR_PATTERN = /\p{Cc}/u;
const textEncoder = new TextEncoder();

function utf8ByteLength(value: string): number {
  return textEncoder.encode(value).length;
}

function isValidKeySecret(secret: string): boolean {
  return (
    secret.length > 0 &&
    !CONTROL_CHAR_PATTERN.test(secret) &&
    utf8ByteLength(secret) <= MAX_SERVICE_KEY_SECRET_BYTES
  );
}

export const KEY_ROTATION_STRATEGIES: readonly KeyRotationStrategy[] = [
  "priority",
  "round_robin",
  "sticky",
];

const MULTI_KEY_AUTH_SCHEMES: ReadonlySet<ServiceAuthScheme> = new Set([
  "bearer",
  "anthropic_api_key",
  "google_api_key",
  "custom_header",
]);

const KNOWN_KEY_RISK_CODES: ReadonlySet<ServiceKeyRiskCode> = new Set([
  "invalid_api_key",
  "insufficient_quota",
  "auth_forbidden",
  "payment_required",
]);

export type ServiceKeyHealthStatus =
  | "active"
  | "cooling"
  | "suspended"
  | "disabled";

export interface ServiceKeyPoolSummary {
  total: number;
  enabled: number;
  available: number;
  cooling: number;
  suspended: number;
  disabled: number;
  soonestCooldownSeconds: number | null;
}

export interface BatchKeysParseResult {
  secrets: string[];
  duplicateCount: number;
  skippedEmpty: number;
  truncatedCount: number;
}

export interface DraftServiceKey {
  /** Stable React row key (not sent to backend for unsaved keys). */
  clientKey: string;
  /** Saved backend key ID; omitted for unsaved or promoted legacy keys. */
  id?: string;
  label: string;
  enabled: boolean;
  /** Newly entered secret (for new keys or rotating a saved key). */
  secret: string;
  /** Saved key's last characters ("…a1b2") for display. */
  credentialHint?: string;
  /** Promotes existing legacy single-key credential without re-entering secret. */
  keepSingleCredential?: boolean;
  /** Clears persisted suspension risk / live cooldown on Save. */
  clearRisk?: boolean;
  /** Read-only live cooldown deadline from the last fetch. */
  cooldownUntil?: string;
  /** Read-only persisted suspension risk from the last fetch. */
  risk?: ServiceKeyRisk;
}

let draftKeyCounter = 0;

export function createDraftKeyClientID(): string {
  draftKeyCounter += 1;
  return `draft_key_${draftKeyCounter}`;
}

/**
 * Reports whether a provider kind + authentication scheme may use a multi-key
 * API pool. Mirrors Core's `Service.SupportsMultiKey()`.
 */
export function supportsMultiKeyPool(
  kind: ServiceKind,
  authScheme: ServiceAuthScheme,
): boolean {
  return (
    !isSubscriptionKind(kind) &&
    kind !== "plugin" &&
    MULTI_KEY_AUTH_SCHEMES.has(authScheme)
  );
}

/** Reports whether a provider currently has an active multi-key pool. */
export function hasServiceKeyPool(service: Pick<Service, "http">): boolean {
  return Boolean(service.http?.keys && service.http.keys.length > 0);
}

/** Returns the active rotation strategy, defaulting to priority when omitted. */
export function effectiveKeyStrategy(
  strategy?: KeyRotationStrategy,
): KeyRotationStrategy {
  return strategy ?? "priority";
}

/** Human-readable name for one key slot, falling back to "Key #N". */
export function keyDisplayLabel(
  key: Pick<ServiceKey, "label"> & { id?: string },
  index: number,
): string {
  const trimmed = key.label?.trim();
  if (trimmed) return trimmed;
  return i18n.t("services.keyPool.fallbackLabel", { index: index + 1 });
}

/** Formats a key label alongside its non-secret suffix hint when available. */
export function serviceKeyDisplayWithHint(
  key: Pick<ServiceKey, "label" | "credential_hint"> & { id?: string },
  index: number,
): string {
  const label = keyDisplayLabel(key, index);
  const hint = key.credential_hint?.trim();
  return hint ? `${label} (${hint})` : label;
}

/**
 * Formats non-secret key attribution recorded on a request attempt, such as
 * `"Primary (…8f2a)"`, `"…8f2a"`, or the key ID. Never exposes raw secrets.
 */
export function formatKeyAttribution(
  recovery?: Pick<
    RequestRecovery,
    "service_key_id" | "service_key_label" | "service_key_hint"
  > | null,
): string | null {
  if (!recovery) return null;
  const label = recovery.service_key_label?.trim() ?? "";
  const hint = recovery.service_key_hint?.trim() ?? "";
  const id = recovery.service_key_id?.trim() ?? "";
  if (label && hint) return `${label} (${hint})`;
  if (label) return label;
  if (hint) return hint;
  if (id) return id;
  return null;
}

/** Remaining live rate-limit cooldown in whole seconds, or 0 when inactive. */
export function keyCooldownRemainingSeconds(
  key: Pick<ServiceKey, "cooldown_until">,
  now: Date = new Date(),
): number {
  if (!key.cooldown_until) return 0;
  const until = Date.parse(key.cooldown_until);
  if (!Number.isFinite(until)) return 0;
  const diffMs = until - now.getTime();
  return diffMs > 0 ? Math.ceil(diffMs / 1000) : 0;
}

/** Compact remaining cooldown label such as "42s", "2m 15s", or "1h 5m". */
export function formatCooldownRemaining(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "";
  const whole = Math.ceil(seconds);
  if (whole < 60) return `${whole}s`;
  if (whole < 3600) {
    const minutes = Math.floor(whole / 60);
    const remSeconds = whole % 60;
    return remSeconds > 0 ? `${minutes}m ${remSeconds}s` : `${minutes}m`;
  }
  const hours = Math.floor(whole / 3600);
  const remMinutes = Math.floor((whole % 3600) / 60);
  return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`;
}

/** Classifies a single key slot's scheduling health at `now`. */
export function keyHealthStatus(
  key: Pick<ServiceKey, "enabled" | "risk" | "cooldown_until">,
  now: Date = new Date(),
): ServiceKeyHealthStatus {
  if (!key.enabled) return "disabled";
  if (key.risk?.state === "suspended") return "suspended";
  if (keyCooldownRemainingSeconds(key, now) > 0) return "cooling";
  return "active";
}

/** Human-readable reason label for a suspended key risk code. */
export function serviceKeyRiskLabel(
  code?: ServiceKeyRiskCode | string,
): string {
  if (code && KNOWN_KEY_RISK_CODES.has(code as ServiceKeyRiskCode)) {
    return i18n.t(`services.keyPool.risk.${code}`);
  }
  return i18n.t("services.keyPool.risk.genericSuspended");
}

/** Summarizes health counts and soonest cooldown across a provider's key pool. */
export function summarizeKeyPool(
  keys: readonly ServiceKey[],
  now: Date = new Date(),
): ServiceKeyPoolSummary {
  let enabled = 0;
  let available = 0;
  let cooling = 0;
  let suspended = 0;
  let disabled = 0;
  let soonestCooldownSeconds: number | null = null;

  for (const key of keys) {
    if (key.enabled) enabled += 1;
    const status = keyHealthStatus(key, now);
    if (status === "disabled") {
      disabled += 1;
    } else if (status === "suspended") {
      suspended += 1;
    } else if (status === "cooling") {
      cooling += 1;
      const remaining = keyCooldownRemainingSeconds(key, now);
      if (
        remaining > 0 &&
        (soonestCooldownSeconds === null || remaining < soonestCooldownSeconds)
      ) {
        soonestCooldownSeconds = remaining;
      }
    } else {
      available += 1;
    }
  }

  return {
    total: keys.length,
    enabled,
    available,
    cooling,
    suspended,
    disabled,
    soonestCooldownSeconds,
  };
}

function parseSingleBatchLine(line: string): string | null {
  const secret = line
    .replace(/\r$/, "")
    .replace(/^[ \t]+/, "")
    .replace(/[ \t]+$/, "");
  if (!secret || !isValidKeySecret(secret)) return null;
  return secret;
}

/**
 * Parses multi-line batch key input: one API key per line. Ignores blank lines,
 * rejects secrets with control characters or exceeding 16 KB, deduplicates
 * against existing secrets and within the pasted batch, and enforces
 * `remainingCapacity`.
 */
export function parseBatchKeysInput(
  text: string,
  existingSecrets: Iterable<string> = [],
  remainingCapacity: number = MAX_SERVICE_KEYS,
): BatchKeysParseResult {
  const seen = new Set<string>();
  for (const secret of existingSecrets) {
    const trimmed = secret.trim();
    if (trimmed) seen.add(trimmed);
  }
  const capacity = Math.max(0, Math.min(remainingCapacity, MAX_SERVICE_KEYS));
  const secrets: string[] = [];
  let duplicateCount = 0;
  let skippedEmpty = 0;
  let truncatedCount = 0;

  for (const line of text.split(/\r?\n/)) {
    const secret = parseSingleBatchLine(line);
    if (!secret) {
      skippedEmpty += 1;
      continue;
    }
    if (seen.has(secret)) {
      duplicateCount += 1;
      continue;
    }
    seen.add(secret);
    if (secrets.length >= capacity) {
      truncatedCount += 1;
      continue;
    }
    secrets.push(secret);
  }

  return { secrets, duplicateCount, skippedEmpty, truncatedCount };
}

/**
 * Detects a multi-line paste of >= 2 non-empty key lines in the single API Key
 * input without intercepting JSON payloads such as New API
 * `newapi_channel_conn` quick-fill or Google service account credentials.
 */
export function isMultiLineKeyPaste(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed) return false;
  if (parseNewAPIChannelConnection(text).matched) return false;
  if (trimmed.startsWith("{") && trimmed.endsWith("}")) {
    try {
      const parsed: unknown = JSON.parse(trimmed);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        return false;
      }
    } catch {
      // Not valid JSON; treat as regular text lines.
    }
  }
  let count = 0;
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim()) continue;
    count += 1;
    if (count >= 2) return true;
  }
  return false;
}

/** Converts a saved service's key pool into editable draft rows. */
export function draftKeysFromService(service: Service): DraftServiceKey[] {
  return (service.http?.keys ?? []).map((key) => ({
    clientKey: key.id,
    id: key.id,
    label: key.label ?? "",
    enabled: key.enabled,
    secret: "",
    ...(key.credential_hint ? { credentialHint: key.credential_hint } : {}),
    ...(key.cooldown_until ? { cooldownUntil: key.cooldown_until } : {}),
    ...(key.risk ? { risk: key.risk } : {}),
  }));
}

/** Converts editor draft rows into the wire `ServiceKeyInput[]` payload. */
export function serviceKeyInputsFromDraft(
  keys: readonly DraftServiceKey[],
): ServiceKeyInput[] {
  return keys.map((key) => {
    const label = key.label.trim();
    const secret = key.secret.trim();
    return {
      ...(key.id ? { id: key.id } : {}),
      ...(label ? { label } : {}),
      enabled: key.enabled,
      ...(secret ? { secret } : {}),
      ...(!key.id && !secret && key.keepSingleCredential
        ? { keep_single_credential: true }
        : {}),
      ...(key.id && key.clearRisk && !secret ? { clear_risk: true } : {}),
    };
  });
}

/** Validates multi-key pool draft rows before create, update, or probe. */
export function validateDraftKeys(
  keys: readonly DraftServiceKey[],
): string | null {
  if (keys.length === 0) {
    return i18n.t("services.keyPool.validation.empty");
  }
  if (keys.length > MAX_SERVICE_KEYS) {
    return i18n.t("services.keyPool.validation.tooMany", {
      max: MAX_SERVICE_KEYS,
    });
  }
  for (const key of keys) {
    const trimmedLabel = key.label.trim();
    if (
      [...trimmedLabel].length > MAX_SERVICE_KEY_LABEL_LENGTH ||
      CONTROL_CHAR_PATTERN.test(key.label)
    ) {
      return i18n.t("services.keyPool.validation.labelInvalid");
    }
    const trimmedSecret = key.secret.trim();
    if (
      key.secret.length > 0 &&
      (CONTROL_CHAR_PATTERN.test(key.secret) ||
        utf8ByteLength(trimmedSecret) > MAX_SERVICE_KEY_SECRET_BYTES)
    ) {
      return i18n.t("services.keyPool.validation.secretInvalid");
    }
    if (!key.id && !key.keepSingleCredential && trimmedSecret === "") {
      return i18n.t("services.keyPool.validation.missingSecret");
    }
  }
  return null;
}
