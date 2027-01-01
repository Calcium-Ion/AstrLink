export type UpdateChannel = "stable" | "preview";
export interface UpdatePreferences {
  auto_check: boolean;
  auto_download: boolean;
  idle_auto_update?: boolean;
  channel: UpdateChannel;
  official_mirror: boolean;
}
export const defaultUpdatePreferences = (): UpdatePreferences => ({
  auto_check: true,
  auto_download: true,
  channel: "stable",
  official_mirror: false,
});
export const UPDATE_PHASES = [
  "idle",
  "checking",
  "no_releases",
  "up_to_date",
  "available",
  "manual",
  "downloading",
  "ready",
  "installing",
  "error",
] as const;
export type UpdatePhase = (typeof UPDATE_PHASES)[number];
export interface UpdateRelease {
  version: string;
  notes: string;
  published_at: string | null;
  url: string;
}
export interface UpdateSnapshot {
  revision: number;
  current_version: string;
  latest_version: string | null;
  platform: string;
  arch: string;
  install_supported: boolean;
  install_capability?: {
    mode: "unattended" | "local_auth_required" | "manual_only";
    reason: string;
  };
  configured: boolean;
  development: boolean;
  preferences: UpdatePreferences;
  phase: UpdatePhase;
  release: UpdateRelease | null;
  downloaded_bytes: number;
  total_bytes: number | null;
  download_source: "download_site" | "github" | null;
  last_checked_at: string | null;
  error_code: string | null;
  error_detail: string | null;
  /** When the host accepts the next check after a GitHub rate limit. */
  retry_at: string | null;
}
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Invalid update IPC object");
  return value as Record<string, unknown>;
}
export function parseUpdatePreferences(value: unknown): UpdatePreferences {
  const v = object(value);
  if (
    Object.keys(v)
      .filter((key) => key !== "idle_auto_update")
      .sort()
      .join() !== "auto_check,auto_download,channel,official_mirror" ||
    ("idle_auto_update" in v && typeof v.idle_auto_update !== "boolean") ||
    typeof v.auto_check !== "boolean" ||
    typeof v.auto_download !== "boolean" ||
    !["stable", "preview"].includes(String(v.channel)) ||
    typeof v.official_mirror !== "boolean"
  )
    throw new Error("Invalid update preferences IPC");
  return v as unknown as UpdatePreferences;
}
function parseRelease(value: unknown): UpdateRelease {
  const r = object(value);
  for (const key of ["version", "notes", "url"])
    if (typeof r[key] !== "string")
      throw new Error(`Invalid update release ${key}`);
  if (r.published_at !== null && typeof r.published_at !== "string")
    throw new Error("Invalid update release date");
  const url = new URL(String(r.url));
  if (
    url.origin !== "https://github.com" ||
    !url.pathname.startsWith("/Calcium-Ion/AstrLink/releases/tag/")
  )
    throw new Error("Invalid update release URL");
  return r as unknown as UpdateRelease;
}
export function parseUpdateHistory(value: unknown): UpdateRelease[] {
  if (!Array.isArray(value)) throw new Error("Invalid update history");
  return value.map(parseRelease);
}
export function parseUpdateSnapshot(value: unknown): UpdateSnapshot {
  const v = object(value);
  if (v.install_capability !== undefined) {
    const capability = object(v.install_capability);
    if (
      Object.keys(capability).sort().join() !== "mode,reason" ||
      typeof capability.mode !== "string" ||
      !["unattended", "local_auth_required", "manual_only"].includes(
        String(capability.mode),
      ) ||
      typeof capability.reason !== "string" ||
      capability.reason.trim() === ""
    )
      throw new Error("Invalid install capability");
  }
  if (!UPDATE_PHASES.includes(v.phase as UpdatePhase))
    throw new Error("Invalid update phase");
  for (const key of ["current_version", "platform", "arch"])
    if (typeof v[key] !== "string") throw new Error(`Invalid update ${key}`);
  for (const key of ["install_supported", "configured", "development"])
    if (typeof v[key] !== "boolean") throw new Error(`Invalid update ${key}`);
  if (
    v.download_source !== null &&
    !["download_site", "github"].includes(String(v.download_source))
  )
    throw new Error("Invalid update download_source");
  for (const key of ["revision", "downloaded_bytes", "total_bytes"]) {
    if (key === "total_bytes" && v[key] === null) continue;
    if (!Number.isSafeInteger(v[key]) || (v[key] as number) < 0)
      throw new Error(`Invalid update ${key}`);
  }
  if (
    v.latest_version !== undefined &&
    v.latest_version !== null &&
    typeof v.latest_version !== "string"
  )
    throw new Error("Invalid update latest_version");
  for (const key of [
    "last_checked_at",
    "error_code",
    "error_detail",
    "retry_at",
  ])
    if (v[key] !== null && typeof v[key] !== "string")
      throw new Error(`Invalid update ${key}`);
  parseUpdatePreferences(v.preferences);
  if (v.release !== null) parseRelease(v.release);
  return {
    ...(v as unknown as UpdateSnapshot),
    latest_version: (v.latest_version as string | null | undefined) ?? null,
  };
}
export const browserUpdateSnapshot = (): UpdateSnapshot => ({
  revision: 0,
  current_version: "—",
  latest_version: null,
  platform: "browser",
  arch: "—",
  install_supported: false,
  configured: false,
  development: true,
  preferences: defaultUpdatePreferences(),
  phase: "idle",
  release: null,
  downloaded_bytes: 0,
  total_bytes: null,
  download_source: null,
  last_checked_at: null,
  error_code: null,
  error_detail: null,
  retry_at: null,
});
export function updateBusy(snapshot: UpdateSnapshot): boolean {
  return ["checking", "downloading", "installing"].includes(snapshot.phase);
}
/** Whole seconds until the host accepts another check; 0 once it does. */
export function updateRetryWait(snapshot: UpdateSnapshot, now: number) {
  const until = snapshot.retry_at ? Date.parse(snapshot.retry_at) : NaN;
  return until > now ? Math.ceil((until - now) / 1000) : 0;
}
export type UpdateNotice = "available" | "manual" | "ready" | "error";
/** Mirrors the host's native-notification rule; `available` only counts while
 * it waits on the operator; automatic downloads announce completion or failure. */
export function updateNotice(snapshot: UpdateSnapshot): UpdateNotice | null {
  if (!snapshot.release) return null;
  switch (snapshot.phase) {
    case "available":
      return snapshot.preferences.auto_download ? null : "available";
    case "manual":
    case "ready":
    case "error":
      return snapshot.phase;
    default:
      return null;
  }
}

type ReleaseNotesLang = "zh" | "en" | "ja";

const RELEASE_NOTES_HEADINGS: Readonly<Record<string, ReleaseNotesLang>> = {
  中文: "zh",
  简体中文: "zh",
  中文说明: "zh",
  chinese: "zh",
  english: "en",
  en: "en",
  日本語: "ja",
  japanese: "ja",
  ja: "ja",
};

const LEVEL2_HEADING = /^##[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$/;
const THEMATIC_BREAK = /^\s{0,3}(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$/;

function nextFence(
  line: string,
  fence: { char: "`" | "~"; len: number } | null,
): { char: "`" | "~"; len: number } | null {
  if (fence) {
    const closing = new RegExp(`^\\s{0,3}${fence.char}{${fence.len},}\\s*$`);
    return closing.test(line) ? null : fence;
  }
  const match = /^\s{0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  if (!match) return null;
  const char = match[1][0] as "`" | "~";
  if (char === "`" && match[2].includes("`")) return null;
  return { char, len: match[1].length };
}

function preferredReleaseLangs(language: string): ReleaseNotesLang[] {
  const normalized = language.trim().toLowerCase();
  if (normalized.startsWith("zh")) return ["zh", "en"];
  if (normalized.startsWith("ja")) return ["ja", "en"];
  return ["en"];
}

function trimTrailingRule(lines: string[]): string[] {
  let end = lines.length;
  while (end > 0 && lines[end - 1].trim() === "") end -= 1;
  if (end > 0 && THEMATIC_BREAK.test(lines[end - 1])) {
    end -= 1;
    while (end > 0 && lines[end - 1].trim() === "") end -= 1;
  }
  return lines.slice(0, end);
}

function splitTrailingFooter(lines: string[]): {
  body: string[];
  footer: string[];
} {
  let fence: { char: "`" | "~"; len: number } | null = null;
  let splitAt = -1;
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    const updated = nextFence(line, fence);
    if (updated !== fence) {
      fence = updated;
      continue;
    }
    if (!fence && THEMATIC_BREAK.test(line)) {
      splitAt = i;
    }
  }
  if (splitAt < 0) return { body: lines, footer: [] };
  const after = lines.slice(splitAt + 1);
  if (after.every((line) => line.trim() === "")) {
    return { body: lines.slice(0, splitAt), footer: [] };
  }
  return {
    body: lines.slice(0, splitAt),
    footer: lines.slice(splitAt),
  };
}

/**
 * Selects the matching language section from bilingual/multilingual release
 * notes (such as `## 中文` and `## English`) while preserving shared preamble
 * and trailing footer links. Single-language notes are returned unchanged.
 */
export function localizeReleaseNotes(notes: string, language: string): string {
  const trimmed = notes.trim();
  if (!trimmed) return "";

  const lines = notes.replace(/\r\n?/g, "\n").split("\n");
  const preamble: string[] = [];
  const sections: { lang: ReleaseNotesLang; lines: string[] }[] = [];
  const tail: string[] = [];
  let fence: { char: "`" | "~"; len: number } | null = null;
  let inTail = false;

  for (const line of lines) {
    const updated = nextFence(line, fence);
    if (updated !== fence) {
      fence = updated;
    } else if (!fence) {
      const heading = LEVEL2_HEADING.exec(line);
      if (heading) {
        const lang = RELEASE_NOTES_HEADINGS[heading[1].trim().toLowerCase()];
        if (lang && !inTail) {
          sections.push({ lang, lines: [] });
          continue;
        }
        if (sections.length > 0) {
          inTail = true;
        }
      }
    }

    if (inTail) {
      tail.push(line);
    } else if (sections.length > 0) {
      sections[sections.length - 1].lines.push(line);
    } else {
      preamble.push(line);
    }
  }

  const distinct = new Set(sections.map((section) => section.lang));
  if (distinct.size < 2) return trimmed;

  const last = sections[sections.length - 1];
  const { body: lastBody, footer } = splitTrailingFooter(last.lines);
  last.lines = lastBody;
  for (let i = 0; i < sections.length - 1; i += 1) {
    sections[i].lines = trimTrailingRule(sections[i].lines);
  }

  const pick = (lang: ReleaseNotesLang): string | null => {
    const matched = sections
      .filter((section) => section.lang === lang)
      .map((section) => section.lines.join("\n").trim())
      .filter(Boolean);
    return matched.length > 0 ? matched.join("\n\n") : null;
  };

  let chosen: string | null = null;
  for (const lang of preferredReleaseLangs(language)) {
    chosen = pick(lang);
    if (chosen) break;
  }
  if (!chosen) {
    for (const section of sections) {
      const text = section.lines.join("\n").trim();
      if (text) {
        chosen = text;
        break;
      }
    }
  }
  if (!chosen) return trimmed;

  const parts = [
    preamble.join("\n").trim(),
    chosen,
    [...footer, ...tail].join("\n").trim(),
  ].filter(Boolean);
  return parts.join("\n\n");
}
