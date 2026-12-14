const NEWAPI_CHANNEL_CONN_TYPE = "newapi_channel_conn";
const MAX_BASE_URL_LENGTH = 2_048;
const MAX_SECRET_LENGTH = 16_384;
const MAX_NAME_CHARS = 128;

/**
 * Normalized fields extracted from a New API `newapi_channel_conn` clipboard
 * payload, e.g. `{"_type":"newapi_channel_conn","key":"sk-...","url":"https://..."}`.
 */
export interface NewAPIChannelConnection {
  /** Normalized http(s) URL without trailing slashes, when present. */
  url?: string;
  /** URL host (hostname and optional port), for suggesting a provider name. */
  host?: string;
  /** API key, when present. */
  key?: string;
  /** Optional provider name, when present and valid. */
  name?: string;
}

export type NewAPIChannelConnectionErrorReason =
  | "invalid_url"
  | "invalid_key"
  | "empty"
  | "too_long";

export type NewAPIChannelConnectionParseResult =
  | { matched: false }
  | { matched: true; ok: true; connection: NewAPIChannelConnection }
  | { matched: true; ok: false; reason: NewAPIChannelConnectionErrorReason };

function hasControlOrReplacement(value: string): boolean {
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f) || code === 0xfffd) {
      return true;
    }
  }
  return false;
}

function hostOf(rawURL: string): string {
  const trimmed = rawURL.trim();
  if (!trimmed) return "";
  try {
    return new URL(trimmed).host;
  } catch {
    return "";
  }
}

/**
 * Recognizes and validates a New API channel connection payload.
 *
 * Non-JSON text and JSON objects whose `_type` is not `"newapi_channel_conn"`
 * return `{ matched: false }` so ordinary input continues unchanged.
 */
export function parseNewAPIChannelConnection(
  raw: string,
): NewAPIChannelConnectionParseResult {
  const trimmed = raw.trim();
  if (!trimmed.startsWith("{") || !trimmed.endsWith("}")) {
    return { matched: false };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return { matched: false };
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return { matched: false };
  }
  const record = parsed as Record<string, unknown>;
  if (record._type !== NEWAPI_CHANNEL_CONN_TYPE) {
    return { matched: false };
  }

  const connection: NewAPIChannelConnection = {};

  if (record.url !== undefined && record.url !== null) {
    if (typeof record.url !== "string") {
      return { matched: true, ok: false, reason: "invalid_url" };
    }
    const rawURL = record.url.trim();
    if (rawURL !== "") {
      if (hasControlOrReplacement(rawURL)) {
        return { matched: true, ok: false, reason: "invalid_url" };
      }
      let parsedURL: URL;
      try {
        parsedURL = new URL(rawURL);
      } catch {
        return { matched: true, ok: false, reason: "invalid_url" };
      }
      if (
        (parsedURL.protocol !== "http:" && parsedURL.protocol !== "https:") ||
        parsedURL.hostname === "" ||
        parsedURL.username !== "" ||
        parsedURL.password !== "" ||
        parsedURL.search !== "" ||
        parsedURL.hash !== "" ||
        rawURL.includes("?") ||
        rawURL.includes("#")
      ) {
        return { matched: true, ok: false, reason: "invalid_url" };
      }
      const normalized = rawURL.replace(/\/+$/, "");
      if (normalized.length > MAX_BASE_URL_LENGTH) {
        return { matched: true, ok: false, reason: "too_long" };
      }
      connection.url = normalized;
      connection.host = parsedURL.host;
    }
  }

  if (record.key !== undefined && record.key !== null) {
    if (typeof record.key !== "string") {
      return { matched: true, ok: false, reason: "invalid_key" };
    }
    const rawKey = record.key.trim();
    if (rawKey !== "") {
      if (hasControlOrReplacement(rawKey)) {
        return { matched: true, ok: false, reason: "invalid_key" };
      }
      if (rawKey.length > MAX_SECRET_LENGTH) {
        return { matched: true, ok: false, reason: "too_long" };
      }
      connection.key = rawKey;
    }
  }

  if (typeof record.name === "string") {
    const rawName = record.name.trim();
    if (
      rawName !== "" &&
      !hasControlOrReplacement(rawName) &&
      [...rawName].length <= MAX_NAME_CHARS
    ) {
      connection.name = rawName;
    }
  }

  if (!connection.url && !connection.key) {
    return { matched: true, ok: false, reason: "empty" };
  }
  return { matched: true, ok: true, connection };
}

/**
 * Picks the provider name after quick-filling a New API connection.
 *
 * Keeps any name the user already customized (and never renames while editing);
 * replaces an empty name, the preset default, or the previous address's host.
 */
export function nextNameForNewAPIChannelConnection({
  allowAutoName,
  connection,
  currentBaseURL,
  currentName,
  defaultName,
}: {
  allowAutoName: boolean;
  connection: NewAPIChannelConnection;
  currentBaseURL: string;
  currentName: string;
  defaultName: string;
}): string {
  if (!allowAutoName) return currentName;
  const suggested = connection.name ?? connection.host;
  if (!suggested || [...suggested].length > MAX_NAME_CHARS) return currentName;
  const trimmedName = currentName.trim();
  const previousHost = hostOf(currentBaseURL);
  if (
    trimmedName === "" ||
    trimmedName === defaultName ||
    (previousHost !== "" && trimmedName === previousHost)
  ) {
    return suggested;
  }
  return currentName;
}

/** Reports which connection fields a payload supplied, for user feedback. */
export function newAPIChannelConnectionFilledFields(
  connection: NewAPIChannelConnection,
): "both" | "url" | "key" {
  if (connection.url && connection.key) return "both";
  return connection.url ? "url" : "key";
}
