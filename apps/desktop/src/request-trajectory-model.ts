import { compactTitle } from "./file-path-spans";
import { findMatches } from "./find-model";
import { formatExactNumber } from "./format-compact-number";
import { i18n } from "./i18n";
import {
  privacyKindLabel,
  sortPrivacyKinds,
  type PrivacyKind,
} from "./privacy-kind";
import {
  statusLabel,
  type PrivacyIgnoreReason,
  type RequestEvent,
  type RequestModelRedirect,
  type RequestRecord,
  type RequestStatus,
} from "./request-record-model";
import { formatKeyAttribution } from "./service-key-pool-model";

export type TrajectoryLane = "client" | "gateway" | "upstream";
export type TrajectoryChip =
  | "TURN"
  | "CLIENT"
  | "REDIRECT"
  | "POLICY"
  | "COMPRESS"
  | "ROUTE"
  | "UPSTREAM"
  | "RETRY"
  | "RESTORE"
  | "RESULT"
  | "PLUGIN";

export type TrajectoryTone =
  | "ok"
  | "failed"
  | "blocked"
  | "pending"
  | "cancelled";

export type InspectorPart =
  | "request_body"
  | "upstream_request_body"
  | "upstream_response_content"
  | "response_content"
  | "route"
  | "redirect"
  | "compression"
  | "plugin";

export function inspectorPart(chip: TrajectoryChip): InspectorPart {
  switch (chip) {
    case "TURN":
    case "CLIENT":
      return "request_body";
    case "REDIRECT":
      return "redirect";
    case "POLICY":
      return "upstream_request_body";
    case "COMPRESS":
      return "compression";
    case "ROUTE":
      return "route";
    case "UPSTREAM":
    case "RETRY":
      return "upstream_response_content";
    case "RESTORE":
    case "RESULT":
      return "response_content";
    case "PLUGIN":
      return "plugin";
  }
}

export function inspectorTitle(chip: TrajectoryChip): string {
  switch (chip) {
    case "TURN":
      return i18n.t("trajectory.turnHeaderTitle");
    case "CLIENT":
      return i18n.t("trajectory.clientBody");
    case "REDIRECT":
      return i18n.t("trajectory.modelRedirect");
    case "POLICY":
      return i18n.t("trajectory.hit");
    case "COMPRESS":
      return i18n.t("trajectory.imageCompression");
    case "ROUTE":
      return i18n.t("trajectory.route");
    case "UPSTREAM":
    case "RETRY":
      return i18n.t("trajectory.upstreamResponse");
    case "RESTORE":
      return i18n.t("trajectory.restore");
    case "RESULT":
      return i18n.t("trajectory.result");
    case "PLUGIN":
      return i18n.t("trajectory.plugin");
  }
}

/**
 * The label of a row's phase: a plugin event goes by the name its plugin
 * gave it, such as 「记忆」; every other phase by its own name.
 */
export function trajectoryChipLabel(
  chip: TrajectoryChip,
  title?: string,
): string {
  return chip === "PLUGIN" && title
    ? title
    : i18n.t(`trajectory.chips.${chip}`);
}

const privacyPlaceholderPattern =
  /<(?:PRIVATE_[A-Za-z0-9_]+|SECRET(?:_[A-Za-z0-9]+)?)>/g;

/**
 * Natural stand-ins are indistinguishable from genuine values by eye, which is
 * the point upstream but leaves the operator with no way to tell what was
 * replaced. These patterns mirror the reserved namespaces Core mints from
 * (`core/internal/privacy/placeholders.go`) so the audit panel can name them.
 * Core no longer mints phone, card, or account stand-ins, but requests recorded
 * by earlier builds still carry them.
 */
const naturalPlaceholderPatterns: ReadonlyArray<[PrivacyKind, RegExp]> = [
  ["email", /\bredacted-[0-9a-f]{12}@private\.invalid\b/gi],
  ["url", /\bhttps:\/\/private\.invalid\/r\/[0-9a-f]{12}\b/gi],
  ["phone", /\+1-555-555-01\d{2}\b/g],
  ["payment_card", /\b4000 ?0000 ?0000 ?0\d{3}\b/g],
  ["account", /\bXX00REDACTED\d{10}\b/gi],
  ["ip_address", /\b(?:203\.0\.113|192\.0\.2|198\.51\.100)\.\d{1,3}\b/g],
  ["ip_address", /\b2001:db8::[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*\b/gi],
];

// A superset of every pattern above: each of their matches contains one of
// these fragments, so text without any cannot hold a placeholder.
const privacyPlaceholderHint =
  /<(?:PRIVATE_|SECRET)|private\.invalid|555-555-01|4000 ?0000 ?0000|XX00REDACTED|203\.0\.113\.|192\.0\.2\.|198\.51\.100\.|2001:db8::/i;

/** False only when `text` certainly holds no privacy placeholder. */
export function mayHoldPrivacyPlaceholder(text: string): boolean {
  return privacyPlaceholderHint.test(text);
}

const privacyTokenKinds: Array<[string, PrivacyKind]> = [
  ["ACCOUNT_NUMBER", "account"],
  ["PAYMENT_CARD", "payment_card"],
  ["IP_ADDRESS", "ip_address"],
  ["ADDRESS", "private_address"],
  ["PERSON", "private_person"],
  ["EMAIL", "email"],
  ["PHONE", "phone"],
  ["DATE", "private_date"],
  ["URL", "url"],
];

export interface PrivacyHitGroup {
  kind: string;
  label: string;
  count: number;
  placeholders: string[];
}

export interface PrivacyHighlightSpan {
  text: string;
  kind?: string;
}

export function privacyHitLabel(kind: string): string {
  return privacyKindLabel(kind);
}

export function recordedPrivacyHits(
  restore: RequestRecord["privacy_restore"],
): PrivacyHitGroup[] {
  if (!restore?.hits?.length) return [];
  return restore.hits.map((hit) => ({
    kind: hit.kind,
    label: privacyHitLabel(hit.kind),
    count: hit.count,
    placeholders: [],
  }));
}

/**
 * What the policy found when it replaced nothing (a warning or a block), by
 * kind. A finding is one kind at one path, so counts add up across paths.
 */
export function recordedPrivacyFindings(
  findings: RequestRecord["privacy_findings"],
): PrivacyHitGroup[] {
  const counts = new Map<string, number>();
  for (const finding of findings ?? []) {
    counts.set(finding.kind, (counts.get(finding.kind) ?? 0) + finding.count);
  }
  return sortPrivacyKinds([...counts.keys()]).map((kind) => ({
    kind,
    label: privacyHitLabel(kind),
    count: counts.get(kind) ?? 0,
    placeholders: [],
  }));
}

/** A 0–1 confidence written the way the dry run writes it: "99.53%". */
export function confidencePercent(value: number): string {
  return `${Number((value * 100).toFixed(2))}%`;
}

/** "81%–99.53%", or one value when both ends read the same. */
export function confidenceRange(min: number, max: number): string {
  const low = confidencePercent(min);
  const high = confidencePercent(max);
  return low === high ? low : `${low}–${high}`;
}

export interface PrivacyConfidenceGroup {
  kind: string;
  label: string;
  min: number;
  max: number;
}

/**
 * The local model's confidence in the accepted matches, by kind, and the
 * threshold they met. Null when no finding carries confidence: the regex
 * detector decided, or the record predates confidence.
 */
export function recordedPrivacyConfidence(
  findings: RequestRecord["privacy_findings"],
): { groups: PrivacyConfidenceGroup[]; threshold: number } | null {
  const groups = new Map<string, PrivacyConfidenceGroup>();
  let threshold: number | null = null;
  for (const { kind, confidence } of findings ?? []) {
    if (!confidence) continue;
    threshold ??= confidence.threshold;
    const group = groups.get(kind);
    groups.set(kind, {
      kind,
      label: privacyHitLabel(kind),
      min: Math.min(group?.min ?? confidence.min, confidence.min),
      max: Math.max(group?.max ?? confidence.max, confidence.max),
    });
  }
  if (threshold === null) return null;
  return {
    groups: sortPrivacyKinds([...groups.keys()]).flatMap(
      (kind) => groups.get(kind) ?? [],
    ),
    threshold,
  };
}

export interface ConfidenceSpan {
  min: number;
  max: number;
}

/** Matches of one kind the policy left in the request for one reason. */
export interface PolicyKindIgnored {
  count: number;
  confidence: ConfidenceSpan | null;
}

export interface PolicyKindRow {
  kind: string;
  label: string;
  /** Matches the policy acted on; 0 when it left every match in place. */
  count: number;
  confidence: ConfidenceSpan | null;
  ignored: Partial<Record<PrivacyIgnoreReason, PolicyKindIgnored>>;
}

export const policyIgnoreReasons: readonly PrivacyIgnoreReason[] = [
  "low_confidence",
  "allowlisted",
  "kind_disabled",
  "astrlink_identifier",
  "example_value",
];

/**
 * The policy step by kind, so a kind's matches, the model's confidence in
 * them, and the matches left in place read across one row. Kinds the policy
 * acted on come first. The threshold is null when no match carries model
 * confidence.
 */
export function policyKindTable(
  hits: PrivacyHitGroup[],
  findings: RequestRecord["privacy_findings"],
  ignored: RequestRecord["privacy_ignored"],
): { rows: PolicyKindRow[]; threshold: number | null } {
  const rows = new Map<string, PolicyKindRow>();
  const rowFor = (kind: string): PolicyKindRow => {
    const existing = rows.get(kind);
    if (existing) return existing;
    const created: PolicyKindRow = {
      kind,
      label: privacyHitLabel(kind),
      count: 0,
      confidence: null,
      ignored: {},
    };
    rows.set(kind, created);
    return created;
  };
  for (const hit of hits) rowFor(hit.kind).count += hit.count;
  const confidence = recordedPrivacyConfidence(findings);
  for (const { kind, min, max } of confidence?.groups ?? []) {
    rowFor(kind).confidence = { min, max };
  }
  let threshold = confidence?.threshold ?? null;
  for (const entry of ignored ?? []) {
    const row = rowFor(entry.kind);
    const previous = row.ignored[entry.reason];
    row.ignored[entry.reason] = {
      count: (previous?.count ?? 0) + entry.count,
      confidence: widenConfidence(
        previous?.confidence ?? null,
        entry.confidence ?? null,
      ),
    };
    threshold ??= entry.confidence?.threshold ?? null;
  }
  return {
    rows: sortPrivacyKinds([...rows.keys()])
      .flatMap((kind) => rows.get(kind) ?? [])
      .sort((left, right) => Number(right.count > 0) - Number(left.count > 0)),
    threshold,
  };
}

/** Without confidence or ignored matches, each kind is just a count. */
export function policyKindsNeedTable(rows: PolicyKindRow[]): boolean {
  return rows.some(
    (row) => row.confidence !== null || Object.keys(row.ignored).length > 0,
  );
}

function widenConfidence(
  span: ConfidenceSpan | null,
  next: ConfidenceSpan | null,
): ConfidenceSpan | null {
  if (!next) return span;
  if (!span) return { min: next.min, max: next.max };
  return {
    min: Math.min(span.min, next.min),
    max: Math.max(span.max, next.max),
  };
}

/**
 * What the privacy policy did to the request. `trusted` covers a request the
 * policy let through uninspected to a trusted provider; `unfinished` covers an
 * inspection that failed or was cut off before it decided.
 */
export type PolicyDecision =
  | "redact"
  | "warn"
  | "block"
  | "allow"
  | "trusted"
  | "inspecting"
  | "unfinished";

type PolicyAction = "allow" | "warn" | "block" | "redact";

/** How the model learned what the placeholders are. */
export type PlaceholderExplanation = "notice" | "skill";

/** A decision Core wrote as the POLICY summary. */
export interface PolicySummary {
  action: PolicyAction;
  /** Distinct values replaced; null when the summary names none. */
  replaced: number | null;
  /**
   * `notice`: Core added its placeholder notice. `skill`: the client already
   * listed the placeholder skill, so no notice was added.
   */
  explainedBy: PlaceholderExplanation | null;
  /** The request went uninspected to a provider the user trusts. */
  trusted: boolean;
}

const policyActions = new Set<string>(["allow", "warn", "block", "redact"]);

/**
 * Core writes "allow", "allow · trusted", "warn", "block", or "redact · 3"
 * with an optional "notice" or "skill" segment. Anything else is an inspection
 * still running or a failure code, which stays in Core's own words.
 */
export function parsePolicySummary(summary: string): PolicySummary | null {
  const [action, ...rest] = summary.split(" · ");
  if (!policyActions.has(action)) return null;
  const count = rest.find((part) => /^\d+$/.test(part));
  return {
    action: action as PolicyAction,
    replaced: count === undefined ? null : Number(count),
    explainedBy: rest.includes("notice")
      ? "notice"
      : rest.includes("skill")
        ? "skill"
        : null,
    trusted: action === "allow" && rest.includes("trusted"),
  };
}

export function placeholderExplanationText(
  explainedBy: PlaceholderExplanation,
): string {
  return i18n.t(
    explainedBy === "notice"
      ? "trajectory.policyNotice"
      : "trajectory.policySkill",
  );
}

// How placeholders were explained is the same on nearly every call, so the
// chain row leaves it to the policy inspector.
function policySummaryText(policy: PolicySummary): string {
  const parts = [
    i18n.t(
      `trajectory.policyDecisions.${policy.trusted ? "trusted" : policy.action}`,
    ),
  ];
  if (policy.replaced !== null) {
    parts.push(i18n.t("trajectory.policyReplaced", { count: policy.replaced }));
  }
  return parts.join(" · ");
}

/** "还原 4 处", naming the tool-argument share when there is one. */
export function restoredText(count: number, tools: number): string {
  return tools > 0
    ? i18n.t("trajectory.restoredCountWithTools", { count, tools })
    : i18n.t("trajectory.restoredCount", { count });
}

// Core writes the restore event as "restore · restored/mapped · tool n".
const RESTORE_SUMMARY = /^restore · (\d+)\/\d+(?: · tool (\d+))?$/;

function restoreSummaryText(summary: string): string | null {
  const match = RESTORE_SUMMARY.exec(summary);
  if (!match) return null;
  return restoredText(Number(match[1]), Number(match[2] ?? 0));
}

/**
 * A recorded mapping means values were replaced whatever the summary says,
 * which also covers records synthesized without events.
 */
export function policyDecision(
  row: Pick<TrajectoryRow, "policy" | "status">,
  restore: RequestRecord["privacy_restore"],
): PolicyDecision {
  const action = row.policy?.action;
  if (action === "redact" || (restore?.mapping_count ?? 0) > 0) {
    return "redact";
  }
  if (action === "warn") return "warn";
  if (row.policy?.trusted) return "trusted";
  if (action === "block" || row.status === "blocked") return "block";
  if (row.status === "pending") return "inspecting";
  if (row.status === "failed" || row.status === "cancelled") {
    return "unfinished";
  }
  return "allow";
}

export function splitPrivacyHighlights(text: string): PrivacyHighlightSpan[] {
  if (!text) return [];
  // Nearly every string in a body holds no stand-in; one scan rules them out
  // before the per-kind patterns each walk the text.
  if (!mayHoldPrivacyPlaceholder(text)) return [{ text }];
  const marks: Array<{ start: number; end: number; kind: string }> = [];
  for (const match of text.matchAll(privacyPlaceholderPattern)) {
    const start = match.index ?? 0;
    marks.push({
      start,
      end: start + match[0].length,
      kind: kindFromPlaceholder(match[0]),
    });
  }
  for (const [kind, pattern] of naturalPlaceholderPatterns) {
    for (const match of text.matchAll(pattern)) {
      const start = match.index ?? 0;
      marks.push({ start, end: start + match[0].length, kind });
    }
  }
  marks.sort((left, right) => left.start - right.start);
  const spans: PrivacyHighlightSpan[] = [];
  let last = 0;
  for (const mark of marks) {
    // A natural stand-in can sit inside a token placeholder's payload, so a
    // later mark that starts behind the cursor is already covered.
    if (mark.start < last) continue;
    if (mark.start > last) {
      spans.push({ text: text.slice(last, mark.start) });
    }
    spans.push({ text: text.slice(mark.start, mark.end), kind: mark.kind });
    last = mark.end;
  }
  if (last < text.length) {
    spans.push({ text: text.slice(last) });
  }
  return spans.length > 0 ? spans : [{ text }];
}

export function extractPrivacyHits(text: string): PrivacyHitGroup[] {
  if (!text || !mayHoldPrivacyPlaceholder(text)) return [];
  const grouped = new Map<string, Set<string>>();
  const record = (kind: string, placeholder: string) => {
    const seen = grouped.get(kind) ?? new Set<string>();
    seen.add(placeholder);
    grouped.set(kind, seen);
  };
  for (const match of text.matchAll(privacyPlaceholderPattern)) {
    record(kindFromPlaceholder(match[0]), match[0]);
  }
  for (const [kind, pattern] of naturalPlaceholderPatterns) {
    for (const match of text.matchAll(pattern)) {
      record(kind, match[0]);
    }
  }
  return sortPrivacyKinds([...grouped.keys()]).map((kind) => {
    const placeholders = [...(grouped.get(kind) ?? [])];
    return {
      kind,
      label: privacyKindLabel(kind),
      count: placeholders.length,
      placeholders,
    };
  });
}

/** A custom kind's marker: custom_org is minted as PRIVATE_CUSTOM_ORG. */
const customTokenKind = /^CUSTOM_[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*$/;

function kindFromPlaceholder(token: string): string {
  const inner = token.slice(1, -1);
  if (inner === "SECRET" || inner.startsWith("SECRET_")) {
    return "common_secret";
  }
  if (!inner.startsWith("PRIVATE_")) {
    return "unknown";
  }
  const rest = inner.slice("PRIVATE_".length).replace(/_[0-9a-f]{16}$/i, "");
  for (const [tokenKind, kind] of privacyTokenKinds) {
    if (rest === tokenKind) return kind;
  }
  if (customTokenKind.test(rest)) return rest.toLowerCase();
  return "unknown";
}

export interface TrajectoryRow {
  id: string;
  requestId: string;
  chip: TrajectoryChip;
  summary: string;
  result: string;
  status: RequestStatus;
  tone: TrajectoryTone;
  startedAt: string;
  endedAt: string | null;
  lane: TrajectoryLane;
  child: boolean;
  turnIndex: number | null;
  /** The request was grouped into an existing conversation. */
  conversationContinued?: boolean;
  /** Set on REDIRECT rows: the client model and the model routed with. */
  redirect?: RequestModelRedirect;
  /** Set on COMPRESS rows whose summary Core wrote in its usual shape. */
  compression?: ImageCompression;
  /** Set on POLICY rows that record a decision. */
  policy?: PolicySummary;
  /** Set on PLUGIN rows: the plugin's key and its name for the event. */
  plugin?: string;
  title?: string;
  /** Non-secret pool key attribution on multi-key upstream/route attempts. */
  serviceKey?: string;
}

export const TIMELINE_GAP_COLLAPSE_MS = 2000;

export interface TrajectoryTimelinePhase {
  rowId: string;
  chip: TrajectoryChip;
  lane: TrajectoryLane;
  tone: TrajectoryTone;
  summary: string;
  /** Offset from the start of the call this phase belongs to. */
  startMs: number;
  durationMs: number;
  /** The phase has no end yet, so its width is whatever the clock says. */
  open: boolean;
}

export interface TrajectoryTimelineCall {
  requestId: string;
  rowId: string;
  turnRowId: string | null;
  turnIndex: number | null;
  turnFirst: boolean;
  startMs: number;
  durationMs: number;
  tone: TrajectoryTone;
  summary: string;
  result: string;
  phases: TrajectoryTimelinePhase[];
  open: boolean;
}

export type TrajectoryTimelineItem =
  | { kind: "call"; call: TrajectoryTimelineCall }
  | {
      kind: "gap";
      durationMs: number;
      collapsed: boolean;
      turnRowId: string | null;
    };

export interface TrajectoryTimeline {
  startedAtMs: number;
  durationMs: number;
  /** Duration the width scale stays linear up to. See `timelineKneeMs`. */
  kneeMs: number;
  items: TrajectoryTimelineItem[];
  /** At least one call is still running, so the strip needs a clock. */
  open: boolean;
}

const chipByKind: Record<RequestEvent["kind"], TrajectoryChip> = {
  accepted: "CLIENT",
  model_redirect: "REDIRECT",
  privacy: "POLICY",
  image_compression: "COMPRESS",
  routed: "ROUTE",
  upstream: "UPSTREAM",
  restore: "RESTORE",
  completed: "RESULT",
  plugin: "PLUGIN",
};

const laneByChip: Record<TrajectoryChip, TrajectoryLane> = {
  TURN: "client",
  CLIENT: "client",
  REDIRECT: "gateway",
  POLICY: "gateway",
  COMPRESS: "gateway",
  ROUTE: "gateway",
  UPSTREAM: "upstream",
  RETRY: "upstream",
  RESTORE: "gateway",
  RESULT: "client",
  PLUGIN: "gateway",
};

export function synthesizeEvents(record: RequestRecord): RequestEvent[] {
  if (record.events.length > 0) return record.events;
  const started = record.started_at;
  const ended = record.completed_at;
  const events: RequestEvent[] = [
    {
      kind: "accepted",
      started_at: started,
      ended_at: ended,
      status: record.status === "pending" ? "pending" : "succeeded",
      summary: [
        record.requested_model ?? i18n.t("records.unspecifiedModel"),
        record.input_protocol,
      ]
        .filter(Boolean)
        .join(" · "),
      attempt_index: record.attempt_index,
    },
  ];
  if (record.model_redirect) {
    events.push({
      kind: "model_redirect",
      started_at: started,
      ended_at: started,
      status: "succeeded",
      summary: modelRedirectSummary(record.model_redirect),
      attempt_index: record.attempt_index,
    });
  }
  if (record.privacy_restore) {
    events.push({
      kind: "privacy",
      started_at: started,
      ended_at: ended,
      status: record.status === "blocked" ? "blocked" : "succeeded",
      summary: record.privacy_restore.enabled
        ? `redact · ${record.privacy_restore.mapping_count}`
        : "allow",
      attempt_index: record.attempt_index,
    });
  }
  if (record.service_id || record.route_id) {
    events.push({
      kind: "routed",
      started_at: started,
      ended_at: ended,
      status: "succeeded",
      summary: record.service_id ?? record.route_id ?? "routed",
      attempt_index: record.attempt_index,
    });
  }
  if (record.attempt_index > 0 || record.http_status !== null) {
    events.push({
      kind: "upstream",
      started_at: started,
      ended_at: ended,
      status: record.status,
      summary:
        record.error?.code ??
        (record.http_status !== null
          ? `HTTP ${record.http_status}`
          : "upstream"),
      attempt_index: record.attempt_index,
    });
  }
  if (record.privacy_restore?.enabled) {
    events.push({
      kind: "restore",
      started_at: started,
      ended_at: ended,
      status: record.status,
      summary: `restore · ${record.privacy_restore.restored_count}/${record.privacy_restore.mapping_count}`,
      attempt_index: record.attempt_index,
    });
  }
  events.push({
    kind: "completed",
    started_at: ended ?? started,
    ended_at: ended,
    status: record.status,
    summary: record.error
      ? `${record.error.category} · ${record.error.code}`
      : statusLabel(record.status),
    attempt_index: record.attempt_index,
  });
  return events;
}

/** Core writes the redirect event summary as "from → to". */
const REDIRECT_SEPARATOR = " → ";

export function modelRedirectSummary(redirect: RequestModelRedirect): string {
  return `${redirect.from}${REDIRECT_SEPARATOR}${redirect.to}`;
}

// The record field is authoritative; the summary is only a fallback for an
// event whose record lost the field. A model name may itself contain the
// arrow, so an ambiguous summary is left as plain text.
function rowRedirect(
  record: RequestRecord,
  event: RequestEvent,
): RequestModelRedirect | undefined {
  if (event.kind !== "model_redirect") return undefined;
  if (record.model_redirect) return record.model_redirect;
  const parts = event.summary.split(REDIRECT_SEPARATOR);
  if (parts.length !== 2 || !parts[0] || !parts[1]) return undefined;
  return { from: parts[0], to: parts[1] };
}

/** What request image compression did to one attempt. */
export interface ImageCompression {
  mode: "lossless" | "lossy";
  /** The lossy quality; null in lossless mode. */
  quality: number | null;
  /** Inline images found, and how many of them were replaced. */
  images: number;
  compressed: number;
  /** Decoded bytes of every inline image, before and after. */
  beforeBytes: number;
  afterBytes: number;
}

// Core writes "lossless · 1/2 images · 75301 → 37406 bytes", or "lossy q80 · …".
const IMAGE_COMPRESSION_SUMMARY =
  /^(lossless|lossy)(?: q(\d+))? · (\d+)\/(\d+) images · (\d+) → (\d+) bytes$/;

export function parseImageCompression(
  summary: string,
): ImageCompression | null {
  const match = IMAGE_COMPRESSION_SUMMARY.exec(summary);
  if (!match) return null;
  return {
    mode: match[1] === "lossy" ? "lossy" : "lossless",
    quality: match[2] ? Number(match[2]) : null,
    compressed: Number(match[3]),
    images: Number(match[4]),
    beforeBytes: Number(match[5]),
    afterBytes: Number(match[6]),
  };
}

export function formatImageBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GB`;
}

export function imageCompressionModeLabel(value: ImageCompression): string {
  return value.mode === "lossy" && value.quality !== null
    ? i18n.t("trajectory.imageCompressionModes.lossyQuality", {
        quality: value.quality,
      })
    : i18n.t(`trajectory.imageCompressionModes.${value.mode}`);
}

/** How much smaller the images got, in whole percent; null when they did not. */
export function imageCompressionSavedPercent(
  value: ImageCompression,
): number | null {
  if (value.beforeBytes <= 0 || value.afterBytes >= value.beforeBytes) {
    return null;
  }
  return Math.round((1 - value.afterBytes / value.beforeBytes) * 100);
}

/** The COMPRESS row text: "1/1 张图片 · 无损 WebP · 73.5 KB → 36.5 KB · 减小 50%". */
export function imageCompressionText(value: ImageCompression): string {
  const saved = imageCompressionSavedPercent(value);
  const parts = [
    i18n.t("trajectory.imageCompressionImages", {
      count: value.images,
      compressed: value.compressed,
    }),
    imageCompressionModeLabel(value),
    `${formatImageBytes(value.beforeBytes)} → ${formatImageBytes(value.afterBytes)}`,
  ];
  if (saved !== null) {
    parts.push(i18n.t("trajectory.imageCompressionSaved", { percent: saved }));
  }
  return parts.join(" · ");
}

/**
 * Groups consecutive root records into user turns the same way Core counts
 * `turn_count`: a new group starts whenever `turn_index` changes, and a null
 * index (no user turns, or a legacy row) is always its own group. Headers are
 * only worth drawing when there is more than one call to group.
 */
export interface TrajectoryTurnGroup {
  turnIndex: number | null;
  records: RequestRecord[];
}

export function groupTurns(turns: RequestRecord[]): TrajectoryTurnGroup[] {
  const groups: TrajectoryTurnGroup[] = [];
  for (const record of turns) {
    const last = groups[groups.length - 1];
    if (
      last &&
      last.turnIndex !== null &&
      record.turn_index !== null &&
      last.turnIndex === record.turn_index
    ) {
      last.records.push(record);
      continue;
    }
    groups.push({ turnIndex: record.turn_index, records: [record] });
  }
  return groups;
}

export function trajectoryRows(
  turns: RequestRecord[],
  childrenByRoot: Record<string, RequestRecord[]>,
): TrajectoryRow[] {
  const rows: TrajectoryRow[] = [];
  const groups = groupTurns(turns);
  const headers = turns.length > 1;
  for (const group of groups) {
    if (headers) {
      rows.push(turnHeaderRow(group));
    }
    for (const turn of group.records) {
      rows.push(...recordTrajectoryRows(turn, childrenByRoot));
    }
  }
  return rows;
}

/** The event list once turns fold under their TURN headers. */
export interface TrajectoryListLayout {
  /** Every header, and the phases of the turns that are open. */
  rows: TrajectoryRow[];
  /** Header ids of the open turns. */
  openTurns: Set<string>;
  /** The header each row sits under, a header mapping to itself. */
  turnByRowId: Map<string, string>;
  /** A call folded into a closed header, to the request id the header carries. */
  anchorByRequestId: Map<string, string>;
}

/**
 * Folds finished turns so a long conversation reads as one line per turn.
 * A turn is open when the operator said so, and otherwise when it is the
 * latest turn, holds the row the operator picked, or is the turn find landed
 * on, so a new turn landing never folds away the call being read. Without
 * headers nothing folds.
 */
export function trajectoryListLayout(
  rows: TrajectoryRow[],
  overrides: ReadonlyMap<string, boolean>,
  selectedRowId: string | null,
  foundTurn: string | null = null,
): TrajectoryListLayout {
  const turnByRowId = new Map<string, string>();
  let latestTurn: string | null = null;
  for (const row of rows) {
    if (row.chip === "TURN") latestTurn = row.id;
    if (latestTurn !== null) turnByRowId.set(row.id, latestTurn);
  }
  const selectedTurn =
    selectedRowId === null ? null : (turnByRowId.get(selectedRowId) ?? null);

  const visible: TrajectoryRow[] = [];
  const openTurns = new Set<string>();
  const anchorByRequestId = new Map<string, string>();
  let header: TrajectoryRow | null = null;
  let open = true;
  for (const row of rows) {
    if (row.chip === "TURN") {
      header = row;
      open =
        overrides.get(row.id) ??
        (row.id === latestTurn ||
          row.id === selectedTurn ||
          row.id === foundTurn);
      if (open) openTurns.add(row.id);
      visible.push(row);
    } else if (open) {
      visible.push(row);
    } else if (header) {
      anchorByRequestId.set(row.requestId, header.requestId);
    }
  }
  return { rows: visible, openTurns, turnByRowId, anchorByRequestId };
}

/** Where a find query lands in the trajectory list. */
export interface TrajectoryFind {
  /**
   * The turn headers holding a hit, in list order. A list without headers
   * has no turns to land on, so its matching rows stand in for them.
   */
  stops: string[];
  /** The rows whose own text holds the query. */
  rows: Set<string>;
}

/**
 * Searches every row, folded turns included, and lands on the turns that
 * hold a hit: in a long conversation the question is which turn something
 * happened in, and the turn's rows then say where. `texts` is what a row
 * reads as in the list.
 */
export function findInTrajectory(
  rows: TrajectoryRow[],
  matcher: RegExp,
  texts: (row: TrajectoryRow) => readonly string[],
): TrajectoryFind {
  const stops: string[] = [];
  const matched = new Set<string>();
  let turn: string | null = null;
  for (const row of rows) {
    if (row.chip === "TURN") turn = row.id;
    if (!texts(row).some((text) => findMatches(text, matcher))) continue;
    matched.add(row.id);
    // A turn's rows are contiguous, so its stop only repeats back to back.
    const stop = turn ?? row.id;
    if (stops[stops.length - 1] !== stop) stops.push(stop);
  }
  return { stops, rows: matched };
}

/** Compact list text; full event summaries remain available to the inspector. */
export function trajectoryListSummaries(
  rows: TrajectoryRow[],
): Map<string, string> {
  const completed = new Map<string, string>();
  for (const row of rows) {
    if (row.chip === "RESULT") {
      completed.set(row.requestId, row.summary);
    }
  }
  return new Map(
    rows.map((row) => {
      const upstream = row.chip === "UPSTREAM" || row.chip === "RETRY";
      if (!upstream && row.chip !== "RESULT") return [row.id, row.summary];
      const outcome = new Set(row.result.split(" · "));
      const repeated = upstream ? completed.get(row.requestId) : undefined;
      // Match the whole summary so partially matching token counts are kept.
      // Child retry rows may prefix that summary with their attempt number.
      const unique =
        repeated && row.summary === repeated
          ? ""
          : repeated && row.summary.endsWith(` · ${repeated}`)
            ? row.summary.slice(0, -` · ${repeated}`.length)
            : row.summary;
      const summary = unique
        .split(" · ")
        .filter((part) => !outcome.has(part))
        .join(" · ");
      return [row.id, summary];
    }),
  );
}

function turnHeaderRow(group: TrajectoryTurnGroup): TrajectoryRow {
  const first = group.records[0];
  const last = group.records[group.records.length - 1];
  const preview = first.input_preview;
  const label =
    group.turnIndex === null
      ? i18n.t("trajectory.turnHeaderUnnumbered")
      : i18n.t("trajectory.turnHeader", { index: group.turnIndex });
  const status = turnGroupStatus(group.records);
  return {
    id: `${first.id}:turn`,
    requestId: first.id,
    chip: "TURN",
    summary: preview ? `${label} · ${compactTitle(preview)}` : label,
    result: i18n.t("trajectory.turnCalls", { count: group.records.length }),
    status,
    tone: statusTone(status),
    startedAt: first.started_at,
    endedAt:
      status === "pending" ? null : (last.completed_at ?? last.started_at),
    lane: "client",
    child: false,
    turnIndex: group.turnIndex,
  };
}

// The header reflects the worst outcome of the calls it groups so a failed
// tool loop is visible before expanding it.
function turnGroupStatus(records: RequestRecord[]): RequestStatus {
  const statuses = new Set(records.map((record) => record.status));
  if (statuses.has("pending")) return "pending";
  if (statuses.has("blocked")) return "blocked";
  if (statuses.has("failed")) return "failed";
  if (statuses.has("cancelled")) return "cancelled";
  return "succeeded";
}

function statusTone(status: RequestStatus): TrajectoryTone {
  switch (status) {
    case "failed":
      return "failed";
    case "blocked":
      return "blocked";
    case "cancelled":
      return "cancelled";
    case "pending":
      return "pending";
    default:
      return "ok";
  }
}

/**
 * The inspector window only receives one record, so the chain has to be
 * rebuilt from that record's events. Child retries are a different request
 * and stay out of this list.
 */
export function inspectorChainRows(record: RequestRecord): TrajectoryRow[] {
  const child = record.parent_request_id !== null;
  const rows: TrajectoryRow[] = [];
  for (const event of withRoutingEvent(record, synthesizeEvents(record))) {
    const row = rowFromEvent(record, event, child);
    if (event.kind === "accepted" && record.session_link) {
      row.conversationContinued = true;
    }
    rows.push(row);
  }
  return uniqueRowIds(rows);
}

// A call no provider could take has a routing decision but often no route
// event. It still gets a ROUTE row, with an empty summary, so the providers
// routing skipped show in the list instead of only in the inspector.
function withRoutingEvent(
  record: RequestRecord,
  events: RequestEvent[],
): RequestEvent[] {
  const decision = record.routing_decision;
  if (
    !decision ||
    decision.selected ||
    decision.skipped.length === 0 ||
    events.some((event) => event.kind === "routed")
  ) {
    return events;
  }
  const at = events.findIndex(
    (event) =>
      event.kind === "upstream" ||
      event.kind === "restore" ||
      event.kind === "completed",
  );
  const started =
    (at < 0 ? events[events.length - 1] : events[at])?.started_at ??
    record.started_at;
  const routed: RequestEvent = {
    kind: "routed",
    started_at: started,
    ended_at: started,
    status: "failed",
    summary: "",
    attempt_index: record.attempt_index,
  };
  return at < 0
    ? [...events, routed]
    : [...events.slice(0, at), routed, ...events.slice(at)];
}

// Candidates rejected in one pass can share a timestamp, and a row id is
// otherwise kind + time + attempt.
function uniqueRowIds(rows: TrajectoryRow[]): TrajectoryRow[] {
  const seen = new Map<string, number>();
  for (const row of rows) {
    const count = seen.get(row.id) ?? 0;
    seen.set(row.id, count + 1);
    if (count > 0) row.id = `${row.id}:${count}`;
  }
  return rows;
}

/** One call's chain followed by its retry children, as the timeline draws it. */
export function recordTrajectoryRows(
  turn: RequestRecord,
  childrenByRoot: Record<string, RequestRecord[]>,
): TrajectoryRow[] {
  const rows = inspectorChainRows(turn);
  const children = childrenByRoot[turn.id] ?? [];
  children.forEach((child, index) => {
    const childRows: TrajectoryRow[] = [];
    for (const event of synthesizeEvents(child)) {
      const row = rowFromEvent(child, event, true);
      if (event.kind === "upstream") {
        row.chip = "RETRY";
        row.summary = i18n.t("trajectory.childRequest", {
          index: index + 1,
          summary: row.summary,
        });
      }
      childRows.push(row);
    }
    rows.push(...uniqueRowIds(childRows));
  });
  return rows;
}

// Records stored before the gateway settled the accepted phase keep it at
// pending for good, which painted the client row of a call that finished half
// an hour ago as still running. Acceptance succeeded the moment the call
// reached a terminal state; the failure lives on the later phases.
function settledEvent(
  record: RequestRecord,
  event: RequestEvent,
): RequestEvent {
  if (
    event.kind !== "accepted" ||
    event.status !== "pending" ||
    record.status === "pending"
  ) {
    return event;
  }
  return { ...event, status: "succeeded" };
}

// Core writes call usage into upstream and result summaries as "in → out".
const USAGE_SEGMENT = /^(\d+) → (\d+)$/;

/** Spell out the bare "in → out" token segment with input/output labels. */
export function readableUsageSummary(summary: string): string {
  return summary
    .split(" · ")
    .map((part) => {
      const match = USAGE_SEGMENT.exec(part);
      if (!match) return part;
      return i18n.t("trajectory.tokenUsage", {
        input: formatExactNumber(Number(match[1])),
        output: formatExactNumber(Number(match[2])),
      });
    })
    .join(" · ");
}

function rowFromEvent(
  record: RequestRecord,
  rawEvent: RequestEvent,
  child: boolean,
): TrajectoryRow {
  const event = settledEvent(record, rawEvent);
  const chip =
    child && event.kind === "upstream" ? "RETRY" : chipByKind[event.kind];
  const redirect = rowRedirect(record, event);
  const compression =
    event.kind === "image_compression"
      ? parseImageCompression(event.summary)
      : null;
  const policy =
    event.kind === "privacy" ? parsePolicySummary(event.summary) : null;
  const serviceKey =
    event.kind === "upstream" || event.kind === "routed"
      ? formatKeyAttribution(record.recovery)
      : null;
  const baseSummary = rowSummary(event, compression, policy);
  const summary =
    event.kind === "upstream" && serviceKey && !baseSummary.includes(serviceKey)
      ? baseSummary
        ? `${serviceKey} · ${baseSummary}`
        : serviceKey
      : baseSummary;
  return {
    id: `${record.id}:${event.kind}:${event.started_at}:${event.attempt_index}`,
    requestId: record.id,
    chip,
    // An empty route summary marks the row `withRoutingEvent` added.
    summary: summary || (event.kind === "routed" ? "" : chip),
    result: eventResult(record, event),
    status: event.status,
    tone: eventTone(record, event),
    startedAt: event.started_at,
    endedAt: event.ended_at,
    lane: laneByChip[chip],
    child,
    turnIndex: null,
    ...(redirect ? { redirect } : {}),
    ...(compression ? { compression } : {}),
    ...(policy ? { policy } : {}),
    ...(event.kind === "plugin" && event.plugin
      ? { plugin: event.plugin }
      : {}),
    ...(event.kind === "plugin" && event.title ? { title: event.title } : {}),
    ...(serviceKey ? { serviceKey } : {}),
  };
}

function rowSummary(
  event: RequestEvent,
  compression: ImageCompression | null,
  policy: PolicySummary | null,
): string {
  if (event.kind === "upstream" || event.kind === "completed") {
    return readableUsageSummary(event.summary);
  }
  if (compression) return imageCompressionText(compression);
  if (policy) return policySummaryText(policy);
  if (event.kind === "restore") {
    return restoreSummaryText(event.summary) ?? event.summary;
  }
  return event.summary;
}

/**
 * The gateway marks the whole call cancelled when the client closes the
 * HTTP connection. That is not an upstream or policy failure: the later
 * phases often already have HTTP 200 and tokens. The cancel belongs on
 * the client RESULT lane so the timeline can say which side aborted.
 */
export function clientDisconnect(record: RequestRecord): boolean {
  if (record.status !== "cancelled" || record.error) return false;
  const stop = record.recovery?.stop_reason;
  return stop === undefined || stop === "cancelled";
}

export function clientDisconnectNote(record: RequestRecord): string | null {
  if (!clientDisconnect(record)) return null;
  if (record.http_status !== null) {
    return i18n.t("trajectory.clientDisconnectedNote", {
      status: record.http_status,
    });
  }
  return i18n.t("trajectory.clientDisconnectedNoteNoUpstream");
}

export function eventTone(
  record: RequestRecord,
  event: RequestEvent,
): TrajectoryTone {
  if (clientDisconnect(record)) {
    switch (event.kind) {
      case "completed":
        return "cancelled";
      case "upstream":
      case "restore":
        if (record.http_status !== null && record.http_status >= 400) {
          return "failed";
        }
        if (event.status === "pending") return "pending";
        return "ok";
      default:
        break;
    }
  }
  switch (event.status) {
    case "failed":
      return "failed";
    case "blocked":
      return "blocked";
    case "cancelled":
      return "cancelled";
    case "pending":
      return "pending";
    default:
      break;
  }
  if (
    (event.kind === "completed" || event.kind === "upstream") &&
    record.http_status !== null &&
    record.http_status >= 400
  ) {
    return "failed";
  }
  return "ok";
}

function eventResult(record: RequestRecord, event: RequestEvent): string {
  if (event.kind === "completed" && clientDisconnect(record)) {
    return i18n.t("trajectory.clientDisconnected");
  }
  if (event.kind === "completed" || event.kind === "upstream") {
    if (record.error && event.status !== "pending") {
      return `${record.error.category} · ${record.error.code}`;
    }
    if (record.http_status !== null) {
      return `HTTP ${record.http_status}`;
    }
  }
  return statusLabel(event.status);
}

export function trajectoryTimeline(
  allRows: TrajectoryRow[],
  nowMs: number,
): TrajectoryTimeline {
  const grouped = new Map<
    string,
    { rows: TrajectoryRow[]; turn: TrajectoryRow | null }
  >();
  const order: string[] = [];
  let lastTurn: TrajectoryRow | null = null;
  for (const row of allRows) {
    if (row.chip === "TURN") {
      lastTurn = row;
      continue;
    }
    if (row.child) continue;
    let group = grouped.get(row.requestId);
    if (!group) {
      group = { rows: [], turn: lastTurn };
      grouped.set(row.requestId, group);
      order.push(row.requestId);
    }
    group.rows.push(row);
  }

  const drafted = order
    .map((requestId) => grouped.get(requestId)!)
    .map((group) => draftTimelineCall(group.rows, group.turn, nowMs))
    .filter((call): call is DraftedCall => call !== null);

  const startedAtMs =
    drafted.length > 0
      ? Math.min(...drafted.map((call) => call.startAbs))
      : nowMs;
  const endedAtMs =
    drafted.length > 0
      ? Math.max(...drafted.map((call) => call.endAbs))
      : nowMs;
  const durationMs = Math.max(1, endedAtMs - startedAtMs);
  if (drafted.length === 0) {
    return {
      startedAtMs,
      durationMs,
      kneeMs: TIMELINE_KNEE_MS,
      items: [],
      open: false,
    };
  }

  drafted.sort((left, right) => left.startAbs - right.startAbs);
  const seenTurns = new Set<string>();
  const calls: TrajectoryTimelineCall[] = drafted.map((draft) => {
    const turnFirst = Boolean(
      draft.turnRowId && !seenTurns.has(draft.turnRowId),
    );
    if (draft.turnRowId) seenTurns.add(draft.turnRowId);
    return {
      requestId: draft.requestId,
      rowId: draft.rowId,
      turnRowId: draft.turnRowId,
      turnIndex: draft.turnIndex,
      turnFirst,
      startMs: Math.max(0, draft.startAbs - startedAtMs),
      durationMs: Math.max(1, draft.endAbs - draft.startAbs),
      tone: draft.tone,
      summary: draft.summary,
      result: draft.result,
      phases: draft.phases,
      open: draft.open,
    };
  });

  const items: TrajectoryTimelineItem[] = [];
  calls.forEach((call, index) => {
    if (index > 0) {
      const previous = calls[index - 1]!;
      const raw = call.startMs - (previous.startMs + previous.durationMs);
      const gapMs = Math.max(0, raw);
      items.push({
        kind: "gap",
        durationMs: gapMs,
        collapsed: gapMs > TIMELINE_GAP_COLLAPSE_MS,
        turnRowId:
          previous.turnRowId && previous.turnRowId === call.turnRowId
            ? previous.turnRowId
            : null,
      });
    }
    items.push({ kind: "call", call });
  });

  return {
    startedAtMs,
    durationMs,
    kneeMs: timelineKneeMs(calls.map((call) => call.durationMs)),
    items,
    open: calls.some((call) => call.open),
  };
}

/**
 * Moves the clock forward on the calls that are still running, leaving every
 * settled call and gap at its previous object identity.
 *
 * `trajectoryTimeline` regroups, re-sorts and re-derives every phase of every
 * call. For a 216-call session that is a lot of work to discover that one
 * upstream wait grew by 100 ms, and it hands React 216 brand-new call objects,
 * so no memoized lane cell can bail out. Rebuilding only the open calls lets
 * the rest of the strip skip the re-render entirely.
 *
 * `kneeMs` deliberately stays put. The knee is the session's own scale, and
 * letting an in-flight call drag it would re-lay out all 216 columns on every
 * tick while the finished bars visibly twitch.
 */
export function extendPendingTimeline(
  timeline: TrajectoryTimeline,
  nowMs: number,
): TrajectoryTimeline {
  if (!timeline.open) return timeline;

  const startedAtMs = timeline.startedAtMs;
  let changed = false;
  const items = timeline.items.map((item) => {
    if (item.kind !== "call" || !item.call.open) return item;
    const call = extendTimelineCall(item.call, startedAtMs, nowMs);
    if (call === item.call) return item;
    changed = true;
    return { kind: "call", call } as TrajectoryTimelineItem;
  });
  if (!changed) return timeline;

  // A gap is the seam between two calls, so a call that grew closes the gap
  // behind it. An open call is normally the last one, but a session can have
  // two in flight at once and the seam still has to be honest.
  let endedAtMs = startedAtMs;
  let previousEndMs = 0;
  for (let index = 0; index < items.length; index += 1) {
    const item = items[index]!;
    if (item.kind === "call") {
      previousEndMs = item.call.startMs + item.call.durationMs;
      endedAtMs = Math.max(endedAtMs, startedAtMs + previousEndMs);
      continue;
    }
    const next = items[index + 1];
    if (!next || next.kind !== "call") continue;
    const gapMs = Math.max(0, next.call.startMs - previousEndMs);
    if (gapMs === item.durationMs) continue;
    items[index] = {
      kind: "gap",
      durationMs: gapMs,
      collapsed: gapMs > TIMELINE_GAP_COLLAPSE_MS,
      turnRowId: item.turnRowId,
    };
  }

  return {
    ...timeline,
    durationMs: Math.max(1, endedAtMs - startedAtMs),
    items,
  };
}

function extendTimelineCall(
  call: TrajectoryTimelineCall,
  startedAtMs: number,
  nowMs: number,
): TrajectoryTimelineCall {
  const callStartAbs = startedAtMs + call.startMs;
  let changed = false;
  let endMs = 0;
  const phases = call.phases.map((phase) => {
    const durationMs = phase.open
      ? Math.max(0, nowMs - (callStartAbs + phase.startMs))
      : phase.durationMs;
    endMs = Math.max(endMs, phase.startMs + durationMs);
    if (durationMs === phase.durationMs) return phase;
    changed = true;
    return { ...phase, durationMs };
  });
  const durationMs = Math.max(1, endMs);
  if (!changed && durationMs === call.durationMs) return call;
  return { ...call, durationMs, phases };
}

export const TIMELINE_KNEE_MS = 5000;

/**
 * Width still means duration, but a single slow call must not eat the axis: a
 * 232 s upstream wait is 75x the median and would leave the short calls at one
 * pixel. Below the knee the scale is the raw duration; above it the excess is
 * compressed logarithmically. Both sides have derivative 1 at the knee, so the
 * scale stays continuous and short calls keep their true proportions.
 */
export function timelineWeight(
  durationMs: number,
  kneeMs: number = TIMELINE_KNEE_MS,
): number {
  if (!Number.isFinite(durationMs) || durationMs <= 0) return 0;
  const knee =
    Number.isFinite(kneeMs) && kneeMs > 0 ? kneeMs : TIMELINE_KNEE_MS;
  if (durationMs <= knee) return durationMs;
  return knee * (1 + Math.log(durationMs / knee));
}

/**
 * The knee has to follow the session, not the clock. A fixed 5 s knee reads
 * every call of a slow session as "long": a session of 7 s to 103 s calls puts
 * all twelve in the logarithmic tail, where the curve is nearly flat, and a
 * 14x spread in waiting time collapses into a 3x spread in width. Anchoring
 * the knee at the median keeps half the calls in the linear region, so the
 * compression only spends itself on the session's own outliers.
 *
 * The floor is the fixed knee, so the knee only ever moves up. A higher knee
 * is a scale closer to linear, which can only widen the contrast between
 * calls, and fast sessions (everything under 5 s) draw exactly as before.
 */
export function timelineKneeMs(durationsMs: number[]): number {
  const sorted = durationsMs
    .filter((duration) => Number.isFinite(duration) && duration > 0)
    .sort((left, right) => left - right);
  if (sorted.length === 0) return TIMELINE_KNEE_MS;
  const middle = sorted.length / 2;
  const median =
    sorted.length % 2 === 0
      ? (sorted[middle - 1]! + sorted[middle]!) / 2
      : sorted[Math.floor(middle)]!;
  return Math.max(TIMELINE_KNEE_MS, median);
}

export interface TrajectoryCallAnchor {
  requestId: string;
}

export interface TrajectoryCallColumn {
  requestId: string;
  offset: number;
  width: number;
}

export interface TrajectoryCallProgress {
  requestId: string;
  fraction: number;
}

/**
 * Which call the list is pointing at for a fractional row offset (scrollTop /
 * row height). TURN headers share the first call's request id, so a header
 * lands on that call at fraction 0. The fraction is how far the offset sits
 * through that call's own rows, so the strip can ease instead of jumping at
 * each request boundary.
 */
export function callProgressAtListOffset(
  rows: readonly TrajectoryCallAnchor[],
  offset: number,
): TrajectoryCallProgress | null {
  if (rows.length === 0) return null;
  const index = Math.min(rows.length, Math.max(0, offset));
  const requestId =
    rows[Math.min(rows.length - 1, Math.floor(index))]!.requestId;
  const { start, length } = callRowSpan(rows, requestId);
  if (length === 0) return { requestId, fraction: 0 };
  const fraction = Math.min(1, Math.max(0, (index - start) / length));
  return { requestId, fraction };
}

/**
 * ScrollLeft that puts the same call (and the same progress through it) at the
 * leading edge of the strip. Clamped so rubber-band overscroll cannot run past
 * the end.
 */
export function scrollLeftForCall(
  columns: readonly TrajectoryCallColumn[],
  requestId: string,
  fraction: number,
  maxScroll: number,
): number {
  if (maxScroll <= 0) return 0;
  const column = columns.find((item) => item.requestId === requestId);
  if (!column) return 0;
  const width = column.width > 0 ? column.width : 0;
  const raw = column.offset + Math.min(1, Math.max(0, fraction)) * width;
  return Math.min(maxScroll, Math.max(0, raw));
}

/** Inverse of `scrollLeftForCall`: which call the strip's leading edge is on. */
export function callProgressAtScrollLeft(
  columns: readonly TrajectoryCallColumn[],
  scrollLeft: number,
): TrajectoryCallProgress | null {
  if (columns.length === 0) return null;
  const x = Math.max(0, scrollLeft);
  for (let index = 0; index < columns.length; index += 1) {
    const column = columns[index]!;
    const end = column.offset + column.width;
    const last = index === columns.length - 1;
    if (x < end || last) {
      const width = column.width > 0 ? column.width : 1;
      const fraction = Math.min(1, Math.max(0, (x - column.offset) / width));
      return { requestId: column.requestId, fraction };
    }
  }
  return { requestId: columns[0]!.requestId, fraction: 0 };
}

/** List scrollTop that shows the same call progress `callProgressAtListOffset` would read. */
export function listOffsetForCall(
  rows: readonly TrajectoryCallAnchor[],
  requestId: string,
  fraction: number,
  rowHeight: number,
): number {
  if (rowHeight <= 0) return 0;
  const { start, length } = callRowSpan(rows, requestId);
  if (length === 0) return 0;
  return (start + Math.min(1, Math.max(0, fraction)) * length) * rowHeight;
}

/**
 * Project across the complete scroll ranges through a shared call position.
 * Aligning leading edges directly clamps the shorter axis too early: dragging
 * its scrollbar to the end could leave the other pane halfway through a
 * conversation. A moving anchor spans the full content from start to finish,
 * including the content inside each viewport, so both ends remain reachable.
 */
export function timelineScrollForList(
  rows: readonly TrajectoryCallAnchor[],
  columns: readonly TrajectoryCallColumn[],
  listOffset: number,
  listMaxScroll: number,
  timelineMaxScroll: number,
): number {
  const last = columns[columns.length - 1];
  const timelineExtent = last ? last.offset + last.width : 0;
  if (listMaxScroll <= 0 || timelineMaxScroll <= 0 || timelineExtent <= 0)
    return 0;
  const ratio = Math.min(1, Math.max(0, listOffset / listMaxScroll));
  const progress = callProgressAtListOffset(rows, ratio * rows.length);
  if (!progress) return 0;
  const position = scrollLeftForCall(
    columns,
    progress.requestId,
    progress.fraction,
    timelineExtent,
  );
  return (position / timelineExtent) * timelineMaxScroll;
}

/** Inverse projection for a user scrolling the timeline. */
export function listScrollForTimeline(
  rows: readonly TrajectoryCallAnchor[],
  columns: readonly TrajectoryCallColumn[],
  timelineOffset: number,
  timelineMaxScroll: number,
  listMaxScroll: number,
): number {
  const last = columns[columns.length - 1];
  const timelineExtent = last ? last.offset + last.width : 0;
  if (
    rows.length === 0 ||
    timelineMaxScroll <= 0 ||
    listMaxScroll <= 0 ||
    timelineExtent <= 0
  )
    return 0;
  const ratio = Math.min(1, Math.max(0, timelineOffset / timelineMaxScroll));
  const progress = callProgressAtScrollLeft(columns, ratio * timelineExtent);
  if (!progress) return 0;
  const position = listOffsetForCall(
    rows,
    progress.requestId,
    progress.fraction,
    1,
  );
  return (position / rows.length) * listMaxScroll;
}

/**
 * Timeline columns as the list sees them. The calls folded into a closed turn
 * have no rows of their own, only the header's, so they become one column
 * spanning the whole turn. Scrolling either pane then still lands the other
 * on the same turn, and keeps moving the same way through it.
 */
export function foldTimelineColumns(
  columns: readonly TrajectoryCallColumn[],
  anchorByRequestId: ReadonlyMap<string, string>,
): TrajectoryCallColumn[] {
  const folded: TrajectoryCallColumn[] = [];
  for (const column of columns) {
    const requestId =
      anchorByRequestId.get(column.requestId) ?? column.requestId;
    const last = folded[folded.length - 1];
    if (last && last.requestId === requestId) {
      last.width = column.offset + column.width - last.offset;
      continue;
    }
    folded.push({ requestId, offset: column.offset, width: column.width });
  }
  return folded;
}

function callRowSpan(
  rows: readonly TrajectoryCallAnchor[],
  requestId: string,
): { start: number; length: number } {
  let start = -1;
  let end = -1;
  for (let index = 0; index < rows.length; index += 1) {
    if (rows[index]!.requestId !== requestId) continue;
    if (start === -1) start = index;
    end = index;
  }
  if (start === -1) return { start: 0, length: 0 };
  return { start, length: end - start + 1 };
}

interface DraftedCall {
  requestId: string;
  rowId: string;
  turnRowId: string | null;
  turnIndex: number | null;
  startAbs: number;
  endAbs: number;
  tone: TrajectoryTone;
  summary: string;
  result: string;
  phases: TrajectoryTimelinePhase[];
  open: boolean;
}

function draftTimelineCall(
  rows: TrajectoryRow[],
  turn: TrajectoryRow | null,
  nowMs: number,
): DraftedCall | null {
  if (rows.length === 0) return null;
  const timed = rows
    .map((row, index) => {
      const startAbs = rowStartAbs(row, nowMs);
      const endAbs = Math.max(startAbs, rowEndAbs(row, nowMs));
      return { row, index, startAbs, endAbs };
    })
    .sort(
      (left, right) =>
        left.startAbs - right.startAbs || left.index - right.index,
    );
  const first = timed[0]!;
  const last = timed[timed.length - 1]!;
  const resultRow = timed.find((item) => item.row.chip === "RESULT") ?? last;
  const startAbs = Math.min(...timed.map((item) => item.startAbs));
  return {
    requestId: first.row.requestId,
    rowId: first.row.id,
    turnRowId: turn?.id ?? null,
    turnIndex: turn?.turnIndex ?? null,
    startAbs,
    endAbs: Math.max(...timed.map((item) => item.endAbs)),
    tone: worstTone(rows.map((row) => row.tone)),
    summary: first.row.summary,
    result: resultRow.row.result,
    phases: timed.map((item) => ({
      rowId: item.row.id,
      chip: item.row.chip,
      lane: item.row.lane,
      tone: item.row.tone,
      summary: item.row.summary,
      startMs: Math.max(0, item.startAbs - startAbs),
      durationMs: Math.max(0, item.endAbs - item.startAbs),
      open: !item.row.endedAt,
    })),
    open: rows.some((row) => !row.endedAt),
  };
}

function rowStartAbs(row: TrajectoryRow, nowMs: number): number {
  const start = Date.parse(row.startedAt);
  return Number.isNaN(start) ? nowMs : start;
}

function rowEndAbs(row: TrajectoryRow, nowMs: number): number {
  if (!row.endedAt) return nowMs;
  const end = Date.parse(row.endedAt);
  return Number.isNaN(end) ? nowMs : end;
}

const toneRank: Record<TrajectoryTone, number> = {
  failed: 0,
  blocked: 1,
  pending: 2,
  cancelled: 3,
  ok: 4,
};

function worstTone(tones: TrajectoryTone[]): TrajectoryTone {
  let worst: TrajectoryTone = "ok";
  for (const tone of tones) {
    if (toneRank[tone] < toneRank[worst]) worst = tone;
  }
  return worst;
}
