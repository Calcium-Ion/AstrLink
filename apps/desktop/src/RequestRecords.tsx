import { ACPCallLink } from "./ACPRelayActivity";
import { useWorkspaceSnapshot } from "./workspace-snapshots";
import { SessionChannelBindings } from "./SessionChannelBindings";
import { SessionMemory } from "./SessionMemory";
import { PluginSlotView, usePluginSlot } from "./plugin-ui";
import { SessionMetadataChips } from "./SessionMetadata";
import {
  Fragment,
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import {
  ArrowUp,
  Bot,
  Brain,
  ChevronDown,
  ChevronUp,
  Copy,
  SlidersHorizontal as ListFilter,
  Ellipsis,
  LoaderCircle,
  MessageSquare,
  RefreshCw,
  SquarePen,
  SlidersHorizontal as Settings2,
  Shredder as Trash2,
  Waypoints,
  X,
} from "@/components/icons";

import { ConfirmDialog as AppConfirmDialog } from "@/components/ConfirmDialog";
import { ToolKindIcon } from "@/components/ToolKindIcon";
import {
  ClientHostPill,
  ClientTypeIcon,
  clientTypeName,
} from "@/components/ClientTypeIcon";
import { DataRow } from "@/components/DataRow";
import { EmptyState } from "@/components/EmptyState";
import { Field } from "@/components/Field";
import { ScrollWorkspace } from "@/components/ScrollWorkspace";
import { FilterSelect } from "@/components/FilterSelect";
import {
  FilterChips,
  FilterMenu,
  type FilterChip,
} from "@/components/FilterMenu";
import { ServiceSelect } from "@/components/ServiceSelect";
import { FormMessage } from "@/components/FormMessage";
import { MultiFilterSelect } from "@/components/MultiFilterSelect";
import {
  customRangeLabel,
  UsageRangePicker,
} from "@/components/UsageRangePicker";
import { HelpPopover } from "@/components/HelpPopover";
import { IconButton } from "@/components/IconButton";
import { ModelLabel } from "@/components/ModelLabel";
import { RequestServiceLabel } from "@/components/RequestServiceLabel";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot } from "@/components/StatusDot";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox, CheckboxMark } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ActivitySlot } from "@/components/ui/activity-slot";
import { cn } from "@/lib/utils";

import { AuditPartSection, HTTPMetaSection } from "./AuditReviewer";
import { AuditSettingsDialog } from "./AuditSettingsDialog";
import { RequestMemory } from "./RequestMemory";
import type { MemoryFocus } from "./request-memory-model";
import {
  buildRecordBundle,
  bundleFilename,
  type BundleFormat,
} from "./audit-bundle";
import { buildSkillDiagnostic } from "./skill-diagnostic";
import { AuditDemandContext, useAuditDemand } from "./audit-demand";
import type { AuditSettings, AuditSettingsPatch } from "./audit-settings-model";
import { useExportEnvironment } from "./export-environment";
import {
  deleteRequestRecord,
  getAuditSettings,
  getRawSealingStatus,
  getRequestAuditContent,
  getRequestSession,
  getSessionPlugins,
  listenRawSealingChanged,
  listRequestRecordChildren,
  listRequestSessions,
  lockRaw,
  purgeRequestRecords,
  saveTextFile,
  updateAuditSettings,
} from "./bridge";
import { copyButtonLabel, useCopyFeedback } from "./copy-feedback";
import { compactTitle } from "./file-path-spans";
import { formatCompactNumber } from "./format-compact-number";
import { formatClockTime, formatDateTime } from "./format-time";
import { i18n, useT } from "./i18n";
import { useLiveClock } from "./live-clock";
import { notify } from "./notify";
import { PageHeader } from "./PageHeader";
import {
  RawSealingDialogs,
  rawPasswordMissing,
  unlockEndText,
  type RawDialog,
} from "./RawSealingControls";
import {
  rawPasswordUnset,
  unlockCheckDelay,
  type RawSealingState,
} from "./raw-sealing-model";
import { rawSealingErrorMessage } from "./raw-sealing-ui";
import type { AccessTokenSummary } from "./access-token-model";
import type { RoutableService } from "./service-model";
import {
  requestServiceIdentity,
  type RequestService,
  type RequestServiceMap,
} from "./request-service-model";
import {
  formatDuration,
  sessionRuntimeMs,
  type RecordFilters,
  type RecordsTarget,
} from "./request-live-model";
import {
  CLIENT_TYPES,
  displayRequestStatus,
  holdsRawPart,
  isModelDiscoveryProtocol,
  statusLabel,
  statusTone,
  type AuditContent,
  type ClientType,
  type RequestActivityCall,
  type RequestRecord,
  type RequestSession,
  type RequestSessionDetail,
  type RequestSessionKind,
  type RequestSessionListQuery,
  type RequestStatus,
  type SessionContext,
  type SessionStatus,
  type SessionBranch,
  type SessionTotals,
} from "./request-record-model";
import {
  RequestActivityBoard,
  useRequestActivityFeed,
} from "./RequestActivityBoard";
import {
  conversationActivity,
  laneAction,
  laneTrail,
  nestSubagents,
  splitActiveSessions,
  type LaneAction,
  type LaneStep,
} from "./request-activity-model";
import {
  RequestContext,
  SessionContextMeter,
  SessionFailedRepeats,
} from "./RequestContext";
import { RequestConversation } from "./RequestConversation";
import { RequestPrivacyAudit } from "./RequestPrivacyAudit";
import { RequestTrajectory } from "./RequestTrajectory";
import {
  applyQueuedSessions,
  groupSessionsByDate,
  listOnlyFiltersActive,
  mergeLiveSessions,
  removeSessions,
  replaceSession,
  reuseUnchangedSessions,
  sessionMatchesFilters,
  sessionRunning,
  sessionSummary,
} from "./session-live-model";
import { protocolEntryPath } from "./service-presets";
import {
  localDayKey,
  resolveUsageTimeFilter,
  usageRangeKey,
  USAGE_RANGE_PRESETS,
  type UsageTimeFilter,
} from "./usage-range";
import type { ConversationContentCache } from "./use-conversation-content";

const PAGE_LIMIT = 50;
const POLL_INTERVAL_MS = 1000;
// Core's contract.MaxPurgeSessionIDs: one sessions purge names at most this many.
const MAX_PURGE_SESSIONS = 1000;
// The desktop host's REQUEST_PURGE_STILL_RUNNING: it stopped waiting for a
// purge that Core keeps running.
const PURGE_STILL_RUNNING = "request_purge_still_running";
const AUDIT_CACHE_MAX_RECORDS = 5;
const AUDIT_CACHE_MAX_BYTES = 32 * 1024 * 1024;
const STATUSES: SessionStatus[] = [
  "pending",
  "succeeded",
  "failed",
  "cancelled",
  "interrupted",
  "blocked",
];
const EMPTY_FILTERS: RecordFilters = {
  status: "",
  serviceId: "",
  protocol: "",
  clientType: "",
  localAccessTokenIds: [],
};

/** The list filters a target sets; the rest start cleared. */
function targetFilters(target: RecordsTarget | undefined): RecordFilters {
  return {
    ...EMPTY_FILTERS,
    serviceId: target?.serviceId ?? "",
    localAccessTokenIds: target?.tokenId ? [target.tokenId] : [],
  };
}

function sameFilters(left: RecordFilters, right: RecordFilters): boolean {
  return (
    left.status === right.status &&
    left.serviceId === right.serviceId &&
    left.protocol === right.protocol &&
    left.clientType === right.clientType &&
    left.localAccessTokenIds.length === right.localAccessTokenIds.length &&
    left.localAccessTokenIds.every(
      (id, index) => id === right.localAccessTokenIds[index],
    )
  );
}

type RecordsView = "monitor" | "detail";
type RecordsKind = RequestSessionKind | "all";
type DetailTab =
  | "conversation"
  | "context"
  | "trajectory"
  | "content"
  | "audit"
  | "binding"
  | "memory"
  /** A tab a plugin's interface registered. */
  | `plugin:${string}`;
// Copies started from a menu lose their button when it closes, so their
// outcome is announced beside the actions instead.
const MENU_COPY_KEYS: ReadonlySet<string> = new Set([
  "bundle-meta",
  "skill-diagnostic",
  "session-id",
]);
const DETAIL_TABS: readonly DetailTab[] = [
  "conversation",
  "context",
  "trajectory",
  "content",
  "audit",
  "binding",
  "memory",
];
type PendingConfirm =
  | { kind: "audit-risk"; patch: AuditSettingsPatch }
  | { kind: "delete"; requestId: string }
  // Whole sessions, from the list selection or the open detail, with the
  // subagent conversations they started, which go with them.
  | {
      kind: "delete-sessions";
      sessionIds: string[];
      calls: number;
      subagents: number;
    }
  | { kind: "purge-all" }
  | { kind: "purge-before"; before: string };

interface LiveState {
  items: RequestSession[];
  queued: RequestSession[];
  nextCursor: string | null;
}

/** The open call's captured bodies, as last read for `requestId`. */
interface AuditRead {
  requestId: string | null;
  /**
   * The state of the call the read answers (see `selectedAuditKey`): a call
   * that has since settled or captured more needs a new read.
   */
  key: string | null;
  content: AuditContent | null;
  loading: boolean;
  error: string | null;
}

const NO_AUDIT_READ: AuditRead = {
  requestId: null,
  key: null,
  content: null,
  loading: false,
  error: null,
};

function auditContentBytes(content: AuditContent): number {
  return (
    (content.request_body?.captured_bytes ?? 0) +
    (content.response_content?.captured_bytes ?? 0) +
    (content.upstream_request_body?.captured_bytes ?? 0) +
    (content.upstream_response_content?.captured_bytes ?? 0)
  );
}

/** Everything the list row shows, so the detail only reloads when it moved. */
/** The session beside `id` in the list: -1 is newer, 1 is older. */
function neighborSession(
  items: RequestSession[],
  id: string | null,
  direction: -1 | 1,
): RequestSession | null {
  const index = id === null ? -1 : items.findIndex((item) => item.id === id);
  if (index < 0) return null;
  return items[index + direction] ?? null;
}

function sessionRow(
  scroller: HTMLElement | null,
  sessionId: string,
): HTMLButtonElement | null {
  const escaped =
    typeof CSS !== "undefined" && typeof CSS.escape === "function"
      ? CSS.escape(sessionId)
      : sessionId.replace(/["\\]/g, "\\$&");
  const row = scroller?.querySelector(`[data-session-id="${escaped}"]`);
  return row instanceof HTMLButtonElement ? row : null;
}

function sessionSummaryKey(session: RequestSession): string {
  return [
    session.id,
    session.status,
    session.client_type ?? "",
    session.client_host ?? "",
    session.acp_call_id ?? "",
    session.branch_from_session_id ?? "",
    session.branch_count ?? 0,
    session.requested_model ?? "",
    session.model_redirect?.from ?? "",
    session.model_redirect?.to ?? "",
    session.reasoning_effort ?? "",
    session.reasoning_effort_update ?? "",
    session.turn_count,
    session.call_count,
    session.last_started_at,
    session.completed_at ?? "",
    session.duration_ms,
    session.running_since ?? "",
    session.tool_duration_ms ?? "",
    session.average_ttft_ms ?? "",
    session.output_tokens_per_second ?? "",
    session.privacy_warned ? "warned" : "",
    ...session.active_request_starts,
  ].join("|");
}

/**
 * Everything the detail view draws from a conversation. Replacing an unchanged
 * detail rebuilds every trajectory row and refires the retry-children fetch for
 * every root, so an idle poll has to be able to prove nothing moved.
 */
function sessionDetailKey(detail: RequestSessionDetail): string {
  const parts: Array<string | number> = [
    sessionSummaryKey(detail),
    detail.turns.length,
  ];
  for (const branch of detail.branches ?? []) {
    parts.push(branch.id, branch.title, branch.started_at);
  }
  for (const turn of detail.turns) {
    parts.push(
      turn.id,
      turn.status,
      turn.client_type ?? "",
      turn.client_host ?? "",
      turn.acp_call_id ?? "",
      turn.requested_model ?? "",
      turn.model_redirect?.from ?? "",
      turn.model_redirect?.to ?? "",
      turn.reasoning_effort ?? "",
      turn.reasoning_effort_update ?? "",
      turn.http_status ?? "",
      turn.latency_ms ?? "",
      turn.completed_at ?? "",
      turn.child_count,
      turn.events.length,
      turn.audit.request_body_captured ? "1" : "0",
      turn.audit.response_content_captured ? "1" : "0",
      turn.audit.upstream_request_body_captured ? "1" : "0",
      turn.audit.upstream_response_content_captured ? "1" : "0",
    );
    for (const event of turn.events) {
      parts.push(event.kind, event.status, event.ended_at ?? "");
    }
  }
  return parts.join("|");
}

export function RequestRecords({
  onDirtyChange,
  accessTokens,
  accessTokensReady,
  coreSessionKey,
  initialDetailTab = "conversation",
  isReady,
  services,
  target,
}: {
  onDirtyChange?: (dirty: boolean) => void;
  accessTokens: AccessTokenSummary[];
  accessTokensReady: boolean;
  coreSessionKey: string | null;
  /** The reading tab a session opens on until the operator picks one. */
  initialDetailTab?: "conversation" | "trajectory";
  isReady: boolean;
  services: (RoutableService & RequestService)[];
  /**
   * The narrowing another page opened the list on. Each navigation is a new
   * object, so opening the same target again restores what was cleared.
   */
  target?: RecordsTarget;
}) {
  const t = i18n.t.bind(i18n);
  const servicesById = useMemo(
    () => Object.fromEntries(services.map((service) => [service.id, service])),
    [services],
  );
  const accessTokenOptions = useMemo(
    () => accessTokens.map((token) => ({ value: token.id, label: token.name })),
    [accessTokens],
  );
  const [view, setView] = useState<RecordsView>("monitor");
  const moreFiltersTriggerRef = useRef<HTMLButtonElement>(null);
  const [kind, setKind] = useState<RecordsKind>("inference");
  // The memory tab sits beside the lists and keeps the one last read.
  const [memoryOpen, setMemoryOpen] = useState(false);
  const memoryReloadRef = useRef<(() => void) | null>(null);
  // A memory a conversation asked to open; the key opens it again.
  const [memoryFocus, setMemoryFocus] = useState<
    (MemoryFocus & { key: number }) | null
  >(null);
  const listScrollTopRef = useRef<number | null>(null);
  const [detailOpenTab, setDetailOpenTab] = useState<DetailTab | null>(null);
  const [filters, setFilters] = useState<RecordFilters>(() =>
    targetFilters(target),
  );
  const [models, setModels] = useState<string[]>(() => target?.models ?? []);
  const [dateRange, setDateRange] = useState<UsageTimeFilter | null>(
    () => target?.range ?? null,
  );
  // Core matches the status of each call, not a conversation's outcome, so a
  // conversation that failed and then recovered still lists. That keeps every
  // call the tray or the overview counted on screen.
  const [callStatus, setCallStatus] = useState<RequestStatus | null>(
    () => target?.status ?? null,
  );
  const callStatusLabel = callStatus
    ? t("records.callStatus", { status: statusLabel(callStatus) })
    : "";
  // Core applies the token, model, time and call status filters, so each
  // combination retains its own list.
  const serverFilterKey = [
    filters.localAccessTokenIds.join("\u0000"),
    models.join("\u0000"),
    dateRange === null ? "" : usageRangeKey(dateRange),
    callStatus ?? "",
  ].join("\u0001");
  // A preset range moves with the clock, so every read resolves it again.
  const sessionQuery = (cursor?: string): RequestSessionListQuery => {
    const window =
      dateRange === null ? null : resolveUsageTimeFilter(dateRange, new Date());
    return {
      limit: PAGE_LIMIT,
      kind: kind === "all" ? undefined : kind,
      local_access_token_ids: filters.localAccessTokenIds.length
        ? filters.localAccessTokenIds
        : undefined,
      ...(models.length ? { models } : {}),
      ...(window ? { from: window.from, to: window.to } : {}),
      ...(callStatus ? { status: callStatus } : {}),
      ...(cursor === undefined ? {} : { cursor }),
    };
  };
  const [live, setLive] = useWorkspaceSnapshot<LiveState>(
    `request-list:${coreSessionKey}:${kind}:${serverFilterKey}`,
    {
      items: [],
      queued: [],
      nextCursor: null,
    },
  );
  const [listStatus, setListStatus] = useWorkspaceSnapshot<
    "blocked" | "loading" | "ready" | "error"
  >(
    `request-list-status:${coreSessionKey}:${kind}:${serverFilterKey}`,
    "blocked",
  );
  const [listError, setListError] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const [syncWarning, setSyncWarning] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  // A session whose detail is still on the way; see openDetail.
  const [openingId, setOpeningId] = useState<string | null>(null);
  const [selectedTurnId, setSelectedTurnId] = useState<string | null>(null);
  const [overlaySessions, setOverlaySessions] = useState<
    Record<string, RequestSessionDetail>
  >({});
  const [overlayRecords, setOverlayRecords] = useState<
    Record<string, RequestRecord>
  >({});
  const [auditRead, setAuditRead] = useState<AuditRead>(NO_AUDIT_READ);
  // Views on screen that read the open call's captured bodies. Opening a
  // conversation decrypts nothing until one of them shows.
  const [auditDemand, setAuditDemand] = useState(0);
  const addAuditDemand = useCallback(
    (delta: 1 | -1) => setAuditDemand((current) => current + delta),
    [],
  );
  const [error, setError] = useState<string | null>(null);

  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settings, setSettings] = useState<AuditSettings | null>(null);
  const [settingsDraft, setSettingsDraft] = useState<AuditSettings | null>(
    null,
  );
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [settingsError, setSettingsError] = useState<string | null>(null);
  const [settingsNotice, setSettingsNotice] = useState<string | null>(null);
  const [purgeDraft, setPurgeDraft] = useState<PurgeDraft | null>(null);
  const [purgeBusy, setPurgeBusy] = useState(false);
  const recordsDirty = Boolean(
    (settingsOpen &&
      settings &&
      settingsDraft &&
      Object.keys(diffSettings(settings, settingsDraft)).length) ||
      purgeDraft?.before ||
      purgeDraft?.customDays,
  );
  useEffect(() => {
    onDirtyChange?.(recordsDirty);
  }, [onDirtyChange, recordsDirty]);
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);
  const [deleting, setDeleting] = useState(false);
  // Selection mode, started from the purge button, makes list rows checkboxes.
  const [selecting, setSelecting] = useState(false);
  const [checkedIds, setCheckedIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [pendingConfirm, setPendingConfirm] = useState<PendingConfirm | null>(
    null,
  );
  const [rawSealing, setRawSealing] = useState<RawSealingState | null>(null);
  const [rawSealingError, setRawSealingError] = useState<string | null>(null);
  const [rawDialog, setRawDialog] = useState<RawDialog | null>(null);
  // Bumped to read the open record's audit content again, e.g. after an
  // unlock changed which raw parts Core may return.
  const [auditNonce, setAuditNonce] = useState(0);

  const generationRef = useRef(0);
  const listGenerationRef = useRef(0);
  const auditGenerationRef = useRef(0);
  // The read the held content answers, so a view asking again for the same
  // call in the same state reuses it instead of decrypting it once more.
  const auditReadKeyRef = useRef<string | null>(null);
  const auditCacheRef = useRef<Map<string, AuditContent>>(new Map());
  // Goes wherever the audit cache goes: both hold what was decrypted.
  const conversationCacheRef = useRef<ConversationContentCache>(new Map());
  const pollInFlightRef = useRef(false);
  const pollFailureRef = useRef(0);
  const manualPollRef = useRef<(() => void) | null>(null);
  const atTopRef = useRef(true);
  const viewRef = useRef<RecordsView>("monitor");
  const selectingRef = useRef(false);
  const monitorScrollRef = useRef<HTMLDivElement | null>(null);
  // The list's offset when a session opened. WKWebView drops the offset of a
  // size container hidden with display: none, so the list restores its own.
  const monitorScrollTopRef = useRef<number | null>(null);
  const selectedFocusRef = useRef<string | null>(null);
  const openGenerationRef = useRef(0);
  const selectedIdRef = useRef(selectedId);
  const overlaySessionsRef = useRef(overlaySessions);
  // A session openDetail has just fetched, so selecting it need not again.
  const freshDetailRef = useRef<string | null>(null);

  viewRef.current = view;
  selectingRef.current = selecting;
  selectedIdRef.current = selectedId;
  overlaySessionsRef.current = overlaySessions;

  const allRecords = useMemo(
    () => [...live.queued, ...live.items],
    [live.items, live.queued],
  );
  const visibleItems = useMemo(
    () =>
      live.items.filter((session) => sessionMatchesFilters(session, filters)),
    [filters, live.items],
  );
  const queuedVisibleCount = useMemo(
    () =>
      live.queued.filter((session) => sessionMatchesFilters(session, filters))
        .length,
    [filters, live.queued],
  );
  // Core pages ignore the list-only filters, so a narrowed list keeps reading
  // earlier pages until it shows `target` matches or reaches the oldest one.
  // Otherwise a rare status matched nothing among the loaded pages and read as
  // no match at all. `asked` is the cursor last read: a page that failed is
  // read again only from load earlier. A new filter or list starts over.
  const narrowed = listOnlyFiltersActive(filters);
  const fillKey = [
    coreSessionKey,
    kind,
    serverFilterKey,
    filters.status,
    filters.serviceId,
    filters.protocol,
    filters.clientType,
  ].join("\u0000");
  const [fill, setFill] = useState<{
    key: string;
    target: number;
    asked: string | null;
  }>({ key: fillKey, target: PAGE_LIMIT, asked: null });
  const fillTarget = fill.key === fillKey ? fill.target : PAGE_LIMIT;
  const fillAsked = fill.key === fillKey ? fill.asked : null;
  const filling =
    narrowed &&
    listStatus === "ready" &&
    live.nextCursor !== null &&
    live.nextCursor !== fillAsked &&
    visibleItems.length < fillTarget;
  // Only rows on screen count, so a filter change never deletes sessions the
  // operator can no longer see.
  const selectableItems = useMemo(
    () => visibleItems.filter((session) => !sessionRunning(session)),
    [visibleItems],
  );
  const checkedItems = useMemo(
    () => selectableItems.filter((session) => checkedIds.has(session.id)),
    [checkedIds, selectableItems],
  );
  const allChecked =
    selectableItems.length > 0 &&
    checkedItems.length === selectableItems.length;
  const selectedSession = useMemo(() => {
    if (!selectedId) return null;
    return (
      overlaySessions[selectedId] ??
      allRecords.find((session) => session.id === selectedId) ??
      null
    );
  }, [allRecords, overlaySessions, selectedId]);
  const selectedTurns = useMemo(
    () => overlaySessions[selectedId ?? ""]?.turns ?? [],
    [overlaySessions, selectedId],
  );
  const selected = useMemo(() => {
    if (!selectedTurnId) return selectedTurns[selectedTurns.length - 1] ?? null;
    return (
      selectedTurns.find((record) => record.id === selectedTurnId) ??
      overlayRecords[selectedTurnId] ??
      selectedTurns[selectedTurns.length - 1] ??
      null
    );
  }, [overlayRecords, selectedTurnId, selectedTurns]);

  // The detail carries every root turn of the conversation, so it must not be
  // refetched just because the session list poll handed back a new array. It
  // reloads when the summary says the conversation moved, and keeps its own 1 s
  // loop while a call is in flight so the running turn's phases stay live.
  const selectedSummaryKey = useMemo(() => {
    const summary = selectedId
      ? allRecords.find((session) => session.id === selectedId)
      : undefined;
    return summary ? sessionSummaryKey(summary) : null;
  }, [allRecords, selectedId]);
  const detailIsLive =
    selectedId !== null &&
    (selectedSession?.status === "pending" ||
      selectedTurns.some((turn) => turn.status === "pending"));

  useEffect(() => {
    if (!selectedId) return;
    let cancelled = false;
    let running = false;
    const load = async () => {
      if (cancelled || running) return;
      running = true;
      try {
        const detail = await getRequestSession(selectedId);
        if (cancelled) return;
        setOverlaySessions((current) => {
          const previous = current[detail.id];
          if (
            previous &&
            sessionDetailKey(previous) === sessionDetailKey(detail)
          ) {
            return current;
          }
          return { ...current, [detail.id]: detail };
        });
        setSelectedTurnId((current) => {
          if (current && detail.turns.some((turn) => turn.id === current)) {
            return current;
          }
          return detail.turns[detail.turns.length - 1]?.id ?? null;
        });
      } catch {
        /* detail view shows missing via selectedSession === null */
      } finally {
        running = false;
      }
    };
    const fresh = freshDetailRef.current === selectedId;
    freshDetailRef.current = null;
    if (!fresh) void load();
    if (!detailIsLive) {
      return () => {
        cancelled = true;
      };
    }
    const timer = window.setInterval(() => {
      if (!document.hidden) void load();
    }, POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [selectedId, selectedSummaryKey, detailIsLive]);
  const protocolOptions = useMemo(() => {
    const protocols = new Set<string>();
    services.forEach((service) =>
      service.capabilities.forEach((capability) =>
        protocols.add(capability.protocol),
      ),
    );
    allRecords.forEach((session) => protocols.add(session.input_protocol));
    return [...protocols]
      .filter(
        (protocol) =>
          kind === "all" ||
          isModelDiscoveryProtocol(protocol) === (kind === "discovery"),
      )
      .sort();
  }, [allRecords, services, kind]);
  // Only clients that actually sent traffic are worth offering; unknown
  // traffic is the catch-all, so it trails the named clients.
  const clientOptions = useMemo(() => {
    const seen = new Set<ClientType>(
      allRecords.map((session) => session.client_type ?? "unknown"),
    );
    if (filters.clientType) seen.add(filters.clientType);
    return [
      ...CLIENT_TYPES.filter(
        (clientType) => clientType !== "unknown" && seen.has(clientType),
      ),
      ...(seen.has("unknown") ? (["unknown"] as const) : []),
    ];
  }, [allRecords, filters.clientType]);
  // Every model a loaded call named. Core narrows the list to the chosen
  // models, so names an earlier list showed stay: choosing one model must not
  // drop the others from the menu or move the rows below them.
  const [calledModels, setCalledModels] = useWorkspaceSnapshot<
    readonly string[]
  >(`request-models:${coreSessionKey}`, []);
  useEffect(() => {
    setCalledModels((current) => {
      const names = new Set(current);
      allRecords.forEach((session) => {
        if (session.requested_model) names.add(session.requested_model);
        if (session.model_redirect?.to) names.add(session.model_redirect.to);
      });
      return names.size === current.length ? current : [...names];
    });
  }, [allRecords, setCalledModels]);
  // The models providers list, plus any a loaded call named and the ones
  // chosen, so a choice never drops out of its own list.
  const modelOptions = useMemo(() => {
    const names = new Set([...models, ...calledModels]);
    services.forEach((service) =>
      service.models.forEach((model) => names.add(model)),
    );
    return [...names]
      .sort((left, right) => left.localeCompare(right))
      .map((model) => ({ value: model, label: model }));
  }, [calledModels, models, services]);

  useEffect(() => {
    const generation = generationRef.current + 1;
    generationRef.current = generation;
    auditGenerationRef.current += 1;
    auditCacheRef.current.clear();
    conversationCacheRef.current.clear();
    pollFailureRef.current = 0;
    pollInFlightRef.current = false;
    atTopRef.current = true;
    viewRef.current = "monitor";
    monitorScrollTopRef.current = null;
    openGenerationRef.current += 1;
    setOpeningId(null);
    setView("monitor");
    setSelectedId(null);
    setSelectedTurnId(null);
    setOverlaySessions({});
    setOverlayRecords({});
    auditReadKeyRef.current = null;
    setAuditRead(NO_AUDIT_READ);
    const initialFilters = targetFilters(target);
    setFilters((current) =>
      sameFilters(current, initialFilters) ? current : initialFilters,
    );
    const initialModels = target?.models ?? [];
    setModels((current) =>
      current.join("\u0000") === initialModels.join("\u0000")
        ? current
        : initialModels,
    );
    setDateRange(target?.range ?? null);
    setCallStatus(target?.status ?? null);
    // The counts a target comes from cover model calls only.
    if (target?.status || target?.models?.length) setKind("inference");
    setSettingsOpen(false);
    setSettings(null);
    setSettingsDraft(null);
    setSettingsError(null);
    setSettingsNotice(null);
    setPurgeDraft(null);
    setPendingConfirm(null);
    setSelecting(false);
    setCheckedIds(new Set());
    setRawSealing(null);
    setRawSealingError(null);
    setRawDialog(null);
    setError(null);
    setSyncWarning(null);

    if (!isReady) return;
    void getAuditSettings()
      .then((current) => {
        if (generationRef.current !== generation) return;
        setSettings({ ...current });
        setSettingsDraft({ ...current });
      })
      .catch((requestError: unknown) => {
        if (generationRef.current !== generation) return;
        setError(messageOf(requestError, i18n.t("records.auditReadFailed")));
      });
    void getRawSealingStatus()
      .then((current) => {
        if (generationRef.current !== generation) return;
        setRawSealing(current);
      })
      .catch((requestError: unknown) => {
        if (generationRef.current !== generation) return;
        setRawSealingError(rawSealingErrorMessage(requestError));
      });
  }, [coreSessionKey, isReady, target]);

  useEffect(() => {
    if (!accessTokensReady) return;
    const valid = new Set(accessTokens.map((token) => token.id));
    setFilters((current) => {
      const next = current.localAccessTokenIds.filter((id) => valid.has(id));
      if (next.length === current.localAccessTokenIds.length) return current;
      return { ...current, localAccessTokenIds: next };
    });
  }, [accessTokens, accessTokensReady]);

  useEffect(() => {
    const generation = ++listGenerationRef.current;
    pollInFlightRef.current = false;
    pollFailureRef.current = 0;
    atTopRef.current = true;
    monitorScrollTopRef.current = null;
    if (monitorScrollRef.current) monitorScrollRef.current.scrollTop = 0;
    if (!isReady) setLive({ items: [], queued: [], nextCursor: null });
    setLoadingMore(false);
    setListError(null);
    setSyncWarning(null);
    setListStatus((current) =>
      isReady ? (current === "ready" ? "ready" : "loading") : "blocked",
    );
    if (!isReady) return;
    pollInFlightRef.current = true;
    void listRequestSessions(sessionQuery())
      .then((page) => {
        if (listGenerationRef.current !== generation) return;
        // Coming back to the page usually finds the list it left. Keeping
        // those objects spares every mounted row a second render.
        setLive((current) => {
          const items = reuseUnchangedSessions(current.items, page.items);
          if (
            items === current.items &&
            current.queued.length === 0 &&
            page.next_cursor === current.nextCursor
          ) {
            return current;
          }
          return { items, queued: [], nextCursor: page.next_cursor };
        });
        setListStatus("ready");
      })
      .catch((requestError: unknown) => {
        if (listGenerationRef.current !== generation) return;
        setListStatus("error");
        setListError(listErrorMessage(requestError));
      })
      .finally(() => {
        if (listGenerationRef.current === generation) {
          pollInFlightRef.current = false;
        }
      });
    return () => {
      listGenerationRef.current += 1;
    };
  }, [coreSessionKey, isReady, kind, serverFilterKey]);

  useEffect(() => {
    if (!isReady) return;
    const generation = listGenerationRef.current;
    const poll = async (manual = false) => {
      if (
        pollInFlightRef.current ||
        (!manual && document.visibilityState === "hidden")
      ) {
        return;
      }
      pollInFlightRef.current = true;
      try {
        const page = await listRequestSessions(sessionQuery());
        if (listGenerationRef.current !== generation) return;
        setLive((current) => {
          // Rows must not shift under a pointer about to check one.
          const queueNew =
            current.queued.length > 0 ||
            viewRef.current !== "monitor" ||
            selectingRef.current ||
            !atTopRef.current;
          const merged = mergeLiveSessions(
            current.items,
            current.queued,
            page.items,
            queueNew,
          );
          const nextCursor =
            current.items.length === 0 ? page.next_cursor : current.nextCursor;
          // Keeping the old state object when the poll brought nothing new is
          // what stops the whole page from re-rendering every second.
          if (
            merged.items === current.items &&
            merged.queued === current.queued &&
            nextCursor === current.nextCursor
          ) {
            return current;
          }
          return {
            items: merged.items,
            queued: merged.queued,
            nextCursor,
          };
        });
        pollFailureRef.current = 0;
        setSyncWarning(null);
        setListError(null);
        setListStatus("ready");
        if (manual) notify.success(i18n.t("records.synced"));
      } catch (requestError: unknown) {
        if (listGenerationRef.current !== generation) return;
        pollFailureRef.current += 1;
        if (manual) {
          setError(
            isControlTransportError(requestError)
              ? i18n.t("records.controlUnavailable")
              : messageOf(requestError, i18n.t("records.refreshFailed")),
          );
        }
        if (pollFailureRef.current >= 3) {
          setSyncWarning(i18n.t("records.liveInterrupted"));
        }
      } finally {
        if (listGenerationRef.current === generation) {
          pollInFlightRef.current = false;
        }
      }
    };
    const timer = window.setInterval(() => void poll(), POLL_INTERVAL_MS);
    manualPollRef.current = () => {
      setError(null);
      void poll(true);
    };
    const onVisibilityChange = () => {
      if (document.visibilityState !== "hidden") void poll();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibilityChange);
      manualPollRef.current = null;
    };
  }, [coreSessionKey, isReady, kind, serverFilterKey]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // Menus and dialogs consume Escape before it reaches the page.
      if (event.key !== "Escape" || event.defaultPrevented) return;
      if (pendingConfirm) {
        setPendingConfirm(null);
        return;
      }
      if (settingsOpen) {
        setSettingsOpen(false);
        return;
      }
      if (purgeDraft) {
        setPurgeDraft(null);
        return;
      }
      if (viewRef.current === "detail") {
        returnToMonitor();
        return;
      }
      if (selecting) exitSelection();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  });

  useEffect(
    () => () => {
      auditGenerationRef.current += 1;
      auditCacheRef.current.clear();
      conversationCacheRef.current.clear();
    },
    [],
  );

  const setViewAndRef = (next: RecordsView) => {
    viewRef.current = next;
    setView(next);
  };

  const cacheInsert = (id: string, content: AuditContent) => {
    const cache = auditCacheRef.current;
    cache.delete(id);
    cache.set(id, content);
    let totalBytes = 0;
    for (const value of cache.values()) totalBytes += auditContentBytes(value);
    while (
      cache.size > AUDIT_CACHE_MAX_RECORDS ||
      (totalBytes > AUDIT_CACHE_MAX_BYTES && cache.size > 1)
    ) {
      const oldest = cache.keys().next().value;
      if (oldest === undefined) break;
      const evicted = cache.get(oldest);
      if (evicted) totalBytes -= auditContentBytes(evicted);
      cache.delete(oldest);
    }
  };

  // Decrypts on demand: only while a view on screen reads the open call's
  // bodies (see useAuditDemand), so a conversation with megabytes of capture
  // opens on its metadata alone. Cached content shows instantly; a
  // generation counter drops stale responses when the selected turn changes
  // quickly. Pending records are never cached so the content refreshes once
  // the record reaches a terminal status. Raw parts under a raw key are never
  // cached either: they must not outlive the unlock that returned them.
  const selectedIsPending = selected?.status === "pending";
  const selectedAuditKey = selected
    ? [
        selected.id,
        selectedIsPending,
        selected.audit.request_body_captured,
        selected.audit.response_content_captured,
        selected.audit.upstream_request_body_captured,
        selected.audit.upstream_response_content_captured,
        auditNonce,
      ].join(":")
    : "";
  const auditWanted = auditDemand > 0;
  useEffect(() => {
    if (view !== "detail" || !selected) {
      // Opening the detail again reads anew what the cache does not keep.
      auditReadKeyRef.current = null;
      return;
    }
    if (!auditWanted || auditReadKeyRef.current === selectedAuditKey) return;
    const key = selectedAuditKey;
    auditReadKeyRef.current = key;
    const requestId = selected.id;
    // Every new answer, a cached one too, outdates a read still on its way
    // for another call, which would otherwise land over it.
    const generation = ++auditGenerationRef.current;
    const cached = auditCacheRef.current.get(requestId);
    if (cached) {
      setAuditRead({
        requestId,
        key,
        content: cached,
        loading: false,
        error: null,
      });
      return;
    }
    const cacheable = !selectedIsPending;
    setAuditRead({ requestId, key, content: null, loading: true, error: null });
    void getRequestAuditContent(requestId)
      .then((content) => {
        if (auditGenerationRef.current !== generation) return;
        // Raw parts show only while unlocked.
        if (cacheable && !holdsRawPart(content)) {
          cacheInsert(requestId, content);
        }
        setAuditRead({ requestId, key, content, loading: false, error: null });
      })
      .catch((requestError: unknown) => {
        if (auditGenerationRef.current !== generation) return;
        // The next view that asks tries again.
        if (auditReadKeyRef.current === key) auditReadKeyRef.current = null;
        const message = messageOf(
          requestError,
          i18n.t("records.auditContentFailed"),
        );
        setAuditRead({
          requestId,
          key,
          content: null,
          loading: false,
          error: message.includes("409")
            ? i18n.t("records.auditKeyBroken")
            : message,
        });
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedId, selected?.id, selectedAuditKey, auditWanted]);

  // What the open call's views see: a read for another call, or for this
  // one before it settled or captured more, is not theirs; one asked for but
  // not yet started already counts as loading.
  const auditShown =
    selected && auditRead.key === selectedAuditKey ? auditRead : null;
  const auditContent = auditShown?.content ?? null;
  const auditLoading = auditShown ? auditShown.loading : auditWanted;
  const auditError = auditShown?.error ?? null;

  /**
   * The captured bodies of one call for a copy or an export, which need them
   * whether or not a view has read them: what is held for the call as it
   * stands, or cached, otherwise a fresh read. That read goes into the cache
   * under the same rules, so a body tab opened next shows it at once.
   */
  const readAuditContent = (requestId: string): Promise<AuditContent> => {
    if (auditShown?.requestId === requestId && auditShown.content) {
      return Promise.resolve(auditShown.content);
    }
    const cached = auditCacheRef.current.get(requestId);
    if (cached) return Promise.resolve(cached);
    const generation = auditGenerationRef.current;
    const cacheable = selected?.id === requestId && !selectedIsPending;
    return getRequestAuditContent(requestId).then((content) => {
      if (
        cacheable &&
        auditGenerationRef.current === generation &&
        !holdsRawPart(content)
      ) {
        cacheInsert(requestId, content);
      }
      return content;
    });
  };

  // Core locks an idle unlock session on its own; a raw part that comes back
  // locked means the unlock this page remembers has ended.
  const rawLockedShown =
    auditContent !== null &&
    Object.values(auditContent.withheld).some(
      (part) => part?.reason === "raw_locked",
    );
  const rawUnlockedShown = rawSealing?.unlocked === true;
  useEffect(() => {
    if (!rawLockedShown || !rawUnlockedShown) return;
    void refreshRawSealing();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rawLockedShown, rawUnlockedShown]);

  // Check again when the unlock this page knows of ends. Reads push Core's
  // idle deadline back, so a session still open arms the next check; one
  // that ended takes the raw parts off the screen.
  const unlockExpiresAt = rawSealing?.unlocked
    ? rawSealing.unlock_expires_at
    : null;
  const [unlockCheck, setUnlockCheck] = useState(0);
  useEffect(() => {
    if (!unlockExpiresAt) return;
    const timer = window.setTimeout(() => {
      void refreshRawSealing().then((current) => {
        if (current?.unlocked) {
          setUnlockCheck((count) => count + 1);
          return;
        }
        reloadAudit();
      });
    }, unlockCheckDelay(unlockExpiresAt));
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unlockExpiresAt, unlockCheck]);

  // The password gate, the Security page, or another window may set, reset,
  // unlock, or lock the raw key.
  useEffect(() => {
    if (!isReady) return;
    let active = true;
    let stop: (() => void) | null = null;
    listenRawSealingChanged(() => {
      if (active) void refreshRawSealing();
    }).then(
      (unlisten) => {
        if (active) stop = unlisten;
        else unlisten();
      },
      (error: unknown) => {
        console.error("AstrLink cannot watch the raw sealing state", error);
      },
    );
    return () => {
      active = false;
      stop?.();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [coreSessionKey, isReady]);

  // Raw protection, set up here or anywhere else, turns the parts that
  // waited for it into locked ones.
  const rawProtected =
    rawSealing === null ? undefined : !rawSealing.password_required;
  const rawProtectedRef = useRef(rawProtected);
  useEffect(() => {
    const previous = rawProtectedRef.current;
    rawProtectedRef.current = rawProtected;
    if (previous === false && rawProtected === true) reloadAudit();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rawProtected]);

  // Stable, so the memoized list rows skip the page's re-renders. A session
  // opens once its detail is in hand: switching first blanked the whole
  // workspace, or dropped the session being read, until the detail arrived.
  const openDetail = useCallback(
    (sessionId: string, at?: { requestId: string; tab: DetailTab }) => {
      const generation = ++openGenerationRef.current;
      const show = (turnId: string | null) => {
        if (viewRef.current === "monitor") {
          monitorScrollTopRef.current =
            monitorScrollRef.current?.scrollTop ?? 0;
        }
        selectedFocusRef.current = sessionId;
        setOpeningId(null);
        setSelectedId(sessionId);
        setSelectedTurnId(at?.requestId ?? turnId);
        setDetailOpenTab(at?.tab ?? null);
        viewRef.current = "detail";
        setView("detail");
      };
      if (overlaySessionsRef.current[sessionId]) {
        show(null);
        return;
      }
      setOpeningId(sessionId);
      getRequestSession(sessionId).then(
        (detail) => {
          if (openGenerationRef.current !== generation) return;
          if (selectedIdRef.current !== sessionId) {
            freshDetailRef.current = sessionId;
          }
          setOverlaySessions((current) => ({
            ...current,
            [detail.id]: detail,
          }));
          show(detail.turns[detail.turns.length - 1]?.id ?? null);
        },
        (requestError: unknown) => {
          if (openGenerationRef.current !== generation) return;
          setOpeningId(null);
          notify.error(messageOf(requestError, i18n.t("records.readFailed")));
        },
      );
    },
    [],
  );
  // A call the memory tab names opens in its conversation.
  const openMemoryCall = useCallback(
    (sessionId: string, requestId: string) =>
      openDetail(sessionId, { requestId, tab: "conversation" }),
    [openDetail],
  );
  // A memory a conversation wrote opens in the memory tab. The list keeps
  // its place for when the reader goes back to it.
  const openMemoryEntry = useCallback(
    (focus: MemoryFocus) => {
      openGenerationRef.current += 1;
      setOpeningId(null);
      if (!memoryOpen) {
        listScrollTopRef.current = monitorScrollTopRef.current;
        monitorScrollTopRef.current = null;
        setSelecting(false);
        setCheckedIds(new Set());
        setMemoryOpen(true);
      }
      viewRef.current = "monitor";
      setView("monitor");
      setMemoryFocus((current) => ({ ...focus, key: (current?.key ?? 0) + 1 }));
    },
    [memoryOpen],
  );
  // WKWebView drops the list's offset while the memory tab hides it, so it
  // comes back where the reader left it.
  useLayoutEffect(() => {
    const top = listScrollTopRef.current;
    const scroller = monitorScrollRef.current;
    if (memoryOpen || top === null || !scroller) return;
    listScrollTopRef.current = null;
    scroller.scrollTop = top;
  }, [memoryOpen]);

  // Before paint, so going back never flashes the top of the list.
  useLayoutEffect(() => {
    const scroller = monitorScrollRef.current;
    const top = monitorScrollTopRef.current;
    if (view !== "monitor" || !scroller || top === null) return;
    monitorScrollTopRef.current = null;
    scroller.scrollTop = top;
    // Paging through sessions in the detail can leave the last one read
    // outside the restored view.
    const requestId = selectedFocusRef.current;
    const row = requestId ? sessionRow(scroller, requestId) : null;
    if (!row) return;
    const port = scroller.getBoundingClientRect();
    const box = row.getBoundingClientRect();
    if (box.top < port.top) scroller.scrollTop += box.top - port.top;
    else if (box.bottom > port.bottom) {
      scroller.scrollTop += box.bottom - port.bottom;
    }
  }, [view]);

  const returnToMonitor = () => {
    openGenerationRef.current += 1;
    setOpeningId(null);
    setViewAndRef("monitor");
    window.requestAnimationFrame(() => {
      const requestId = selectedFocusRef.current;
      if (!requestId) return;
      sessionRow(monitorScrollRef.current, requestId)?.focus({
        preventScroll: true,
      });
    });
  };

  const clearDecrypted = () => {
    auditCacheRef.current.clear();
    conversationCacheRef.current.clear();
    auditGenerationRef.current += 1;
    auditReadKeyRef.current = null;
    setAuditRead(NO_AUDIT_READ);
    notify.success(i18n.t("records.clearedMemory"));
    returnToMonitor();
  };

  const applyQueue = () => {
    setLive((current) => ({
      ...current,
      items: applyQueuedSessions(current.items, current.queued),
      queued: [],
    }));
    atTopRef.current = true;
    monitorScrollRef.current?.scrollTo({ top: 0, behavior: "smooth" });
  };

  const loadMore = async () => {
    if (!live.nextCursor || loadingMore) return;
    const generation = listGenerationRef.current;
    const cursor = live.nextCursor;
    setLoadingMore(true);
    try {
      const page = await listRequestSessions(sessionQuery(cursor));
      if (listGenerationRef.current !== generation) return;
      setLive((current) => {
        // A first page that landed meanwhile restarted the list from a newer
        // cursor; this page would leave a gap behind it.
        if (current.nextCursor !== cursor) return current;
        const known = new Set(
          [...current.items, ...current.queued].map((session) => session.id),
        );
        return {
          ...current,
          items: [
            ...current.items,
            ...page.items.filter((session) => !known.has(session.id)),
          ],
          nextCursor: page.next_cursor,
        };
      });
    } catch (requestError: unknown) {
      if (listGenerationRef.current !== generation) return;
      setError(messageOf(requestError, i18n.t("records.loadMoreFailed")));
    } finally {
      if (listGenerationRef.current === generation) setLoadingMore(false);
    }
  };

  // Reads the next page now; a narrowed list then reads on until it shows a
  // page more of matches.
  const loadEarlier = () => {
    setError(null);
    setFill({
      key: fillKey,
      target: visibleItems.length + PAGE_LIMIT,
      asked: live.nextCursor,
    });
    void loadMore();
  };

  // Reading back on its own leaves the error banner alone, so it never hides
  // a failure the operator has not seen yet.
  useEffect(() => {
    if (!filling || loadingMore) return;
    setFill({ key: fillKey, target: fillTarget, asked: live.nextCursor });
    void loadMore();
  }, [filling, loadingMore, live.nextCursor]);

  /** Drops deleted conversations from the list without reloading its pages. */
  const dropFromList = (gone: ReadonlySet<string>) => {
    setLive((current) => {
      const items = removeSessions(current.items, gone);
      const queued = removeSessions(current.queued, gone);
      return items === current.items && queued === current.queued
        ? current
        : { ...current, items, queued };
    });
  };

  // Deleting one call keeps its conversation open while calls remain, so the
  // next one can go without finding the conversation in the list again.
  const commitDelete = async (requestId: string) => {
    const generation = listGenerationRef.current;
    const sessionId = selectedId;
    const parentId =
      selected?.id === requestId ? selected.parent_request_id : null;
    setDeleting(true);
    try {
      await deleteRequestRecord(requestId);
    } catch (requestError: unknown) {
      setDeleting(false);
      notify.error(messageOf(requestError, i18n.t("records.deleteFailed")));
      return;
    }
    auditCacheRef.current.delete(requestId);
    conversationCacheRef.current.clear();
    setOverlayRecords((current) =>
      Object.fromEntries(
        Object.entries(current).filter(
          ([id, record]) =>
            id !== requestId && record.parent_request_id !== requestId,
        ),
      ),
    );
    let remaining: RequestSessionDetail | null = null;
    if (sessionId) {
      try {
        const detail = await getRequestSession(sessionId);
        if (detail.turns.length > 0) remaining = detail;
      } catch {
        // The conversation went with its last call.
      }
    }
    setDeleting(false);
    if (sessionId) {
      if (listGenerationRef.current === generation) {
        if (remaining) {
          const summary = sessionSummary(remaining);
          setLive((current) => ({
            ...current,
            items: replaceSession(current.items, summary),
            queued: replaceSession(current.queued, summary),
          }));
        } else {
          dropFromList(new Set([sessionId]));
        }
      }
      setOverlaySessions((current) => {
        const next = { ...current };
        if (remaining) next[sessionId] = remaining;
        else delete next[sessionId];
        return next;
      });
    }
    if (remaining) {
      const turns = remaining.turns;
      setSelectedTurnId(
        parentId !== null && turns.some((turn) => turn.id === parentId)
          ? parentId
          : (turns[turns.length - 1]?.id ?? null),
      );
    } else {
      returnToMonitor();
    }
    notify.success(i18n.t("records.deleted"));
  };

  const commitDeleteSessions = async (sessionIds: string[]) => {
    const generation = listGenerationRef.current;
    // The detail deletes the session it shows and has nothing left to show.
    const fromDetail = viewRef.current === "detail";
    setDeleting(true);
    setError(null);
    let deleted = 0;
    try {
      for (
        let start = 0;
        start < sessionIds.length;
        start += MAX_PURGE_SESSIONS
      ) {
        const chunk = sessionIds.slice(start, start + MAX_PURGE_SESSIONS);
        await purgeRequestRecords({ scope: "sessions", session_ids: chunk });
        deleted += chunk.length;
        const gone = new Set(chunk);
        if (listGenerationRef.current === generation) dropFromList(gone);
        setOverlaySessions((current) =>
          Object.fromEntries(
            Object.entries(current).filter(([id]) => !gone.has(id)),
          ),
        );
        if (selectedIdRef.current && gone.has(selectedIdRef.current)) {
          setSelectedId(null);
          setSelectedTurnId(null);
        }
      }
      if (fromDetail) returnToMonitor();
      else exitSelection();
      notify.success(i18n.t("records.sessionsDeleted", { count: deleted }));
    } catch (requestError: unknown) {
      const message =
        unansweredPurgeMessage(requestError) ??
        messageOf(requestError, i18n.t("records.deleteFailed"));
      if (fromDetail) notify.error(message);
      else setError(message);
    } finally {
      auditCacheRef.current.clear();
      conversationCacheRef.current.clear();
      setDeleting(false);
    }
  };

  const startSelection = () => {
    setCheckedIds(new Set());
    setSelecting(true);
  };

  const exitSelection = () => {
    setSelecting(false);
    setCheckedIds(new Set());
    // Selection held new sessions back; at the top they arrive as usual.
    if (atTopRef.current) {
      setLive((current) =>
        current.queued.length === 0
          ? current
          : {
              ...current,
              items: applyQueuedSessions(current.items, current.queued),
              queued: [],
            },
      );
    }
  };

  // Stable, so checking one row re-renders only that row.
  const toggleChecked = useCallback((sessionId: string) => {
    setCheckedIds((current) => {
      const next = new Set(current);
      if (!next.delete(sessionId)) next.add(sessionId);
      return next;
    });
  }, []);

  const toggleAllChecked = () => {
    setCheckedIds(
      allChecked
        ? new Set()
        : new Set(selectableItems.map((session) => session.id)),
    );
  };

  const confirmDeleteChecked = () => {
    if (checkedItems.length === 0) return;
    setPendingConfirm({
      kind: "delete-sessions",
      sessionIds: checkedItems.map((session) => session.id),
      calls: checkedItems.reduce((sum, session) => sum + session.call_count, 0),
      subagents: checkedItems.reduce(
        (sum, session) => sum + (session.subagent_count ?? 0),
        0,
      ),
    });
  };

  const commitPurge = async (
    input: { scope: "all" } | { scope: "before"; before: string },
  ) => {
    const generation = listGenerationRef.current;
    setPurgeBusy(true);
    setError(null);
    try {
      const result = await purgeRequestRecords(input);
      auditCacheRef.current.clear();
      conversationCacheRef.current.clear();
      setPurgeDraft(null);
      notify.success(
        i18n.t("records.purged", {
          records: result.deleted_records,
          blobs: result.deleted_audit_blobs,
        }),
      );
      const page = await listRequestSessions(sessionQuery());
      if (listGenerationRef.current !== generation) return;
      setLive({
        items: page.items,
        queued: [],
        nextCursor: page.next_cursor,
      });
      setOverlaySessions({});
    } catch (requestError: unknown) {
      const unanswered = unansweredPurgeMessage(requestError);
      // Nothing is left for the dialog to do; the page says what happened.
      if (unanswered) setPurgeDraft(null);
      setError(
        unanswered ?? messageOf(requestError, i18n.t("records.purgeFailed")),
      );
    } finally {
      setPurgeBusy(false);
    }
  };

  const openSettings = async () => {
    setSettingsOpen(true);
    setSettingsBusy(true);
    setSettingsError(null);
    setSettingsNotice(null);
    void refreshRawSealing();
    try {
      const current = await getAuditSettings();
      setSettings({ ...current });
      setSettingsDraft({ ...current });
    } catch (requestError: unknown) {
      setSettingsError(
        messageOf(requestError, i18n.t("records.auditReadFailed")),
      );
    } finally {
      setSettingsBusy(false);
    }
  };

  const commitSettings = async (
    patch: AuditSettingsPatch,
    successNotice = i18n.t("records.auditSaved"),
  ) => {
    setSettingsBusy(true);
    setSettingsError(null);
    setSettingsNotice(null);
    try {
      const updated = await updateAuditSettings(patch);
      setSettings({ ...updated });
      setSettingsDraft({ ...updated });
      if (settingsOpen) {
        setSettingsNotice(successNotice);
      } else {
        notify.success(successNotice);
      }
    } catch (requestError: unknown) {
      const message = messageOf(
        requestError,
        i18n.t("records.auditSaveFailed"),
      );
      if (settingsOpen) {
        setSettingsError(message);
      } else {
        setError(message);
      }
    } finally {
      setSettingsBusy(false);
    }
  };

  const saveSettings = () => {
    if (!settings || !settingsDraft) {
      setSettingsError(i18n.t("records.auditNotReady"));
      return;
    }
    const patch = diffSettings(settings, settingsDraft);
    if (Object.keys(patch).length === 0) {
      setSettingsNotice(i18n.t("records.auditNoChanges"));
      return;
    }
    void commitSettings(patch);
  };

  const bodyCaptureEnabled = Boolean(
    settings?.request_body_enabled || settings?.response_content_enabled,
  );
  const rawPasswordNeeded = rawPasswordMissing(rawSealing);

  const toggleBodyCapture = (enabled: boolean) => {
    if (!settings || settingsBusy) return;
    if (enabled) {
      if (settings.request_body_enabled && settings.response_content_enabled) {
        return;
      }
      void confirmCaptureEnable();
      return;
    }
    if (!settings.request_body_enabled && !settings.response_content_enabled) {
      return;
    }
    void commitSettings(
      {
        request_body_enabled: false,
        response_content_enabled: false,
      },
      i18n.t("records.captureOff"),
    );
  };

  /** Reads the sealing state again; null when it failed or went stale. */
  const refreshRawSealing = async (): Promise<RawSealingState | null> => {
    const generation = generationRef.current;
    try {
      const current = await getRawSealingStatus();
      if (generationRef.current !== generation) return null;
      setRawSealing(current);
      setRawSealingError(null);
      return current;
    } catch (requestError: unknown) {
      if (generationRef.current !== generation) return null;
      setRawSealingError(rawSealingErrorMessage(requestError));
      return null;
    }
  };

  const reloadAudit = () => {
    auditCacheRef.current.clear();
    conversationCacheRef.current.clear();
    auditGenerationRef.current += 1;
    // A view still reading the bodies fetches them again. The old ones go at
    // once either way: raw parts must not stay on screen, or in memory for
    // the next view to paint, after the unlock that returned them.
    auditReadKeyRef.current = null;
    setAuditRead(NO_AUDIT_READ);
    setAuditNonce((current) => current + 1);
  };

  // Without a raw password, turning capture on must set one up in the same
  // confirmation. This decides on Core's state, not the platform.
  const confirmCaptureEnable = async () => {
    const generation = generationRef.current;
    setSettingsBusy(true);
    const current = await refreshRawSealing();
    setSettingsBusy(false);
    if (generationRef.current !== generation) return;
    // Without a fresh sealing state this cannot be decided; refuse rather
    // than decide on the last one, which may predate a reset.
    if (!current) {
      const message = i18n.t("records.captureSealingUnknown");
      if (settingsOpen) {
        setSettingsError(message);
      } else {
        notify.error(message);
      }
      return;
    }
    if (rawPasswordMissing(current)) {
      setRawDialog({ kind: "capture" });
      return;
    }
    setPendingConfirm({
      kind: "audit-risk",
      patch: {
        request_body_enabled: true,
        response_content_enabled: true,
        audit_risk_acknowledged: true,
      },
    });
  };

  const closeRawDialog = (done: boolean) => {
    const closing = rawDialog;
    setRawDialog(null);
    if (!closing) return;
    if (closing.kind === "capture") {
      if (done) {
        void commitSettings(
          {
            request_body_enabled: true,
            response_content_enabled: true,
            audit_risk_acknowledged: true,
          },
          i18n.t("records.captureOn"),
        );
        return;
      }
      const cancelled = i18n.t("records.captureCancelled");
      if (settingsOpen) {
        setSettingsNotice(cancelled);
      } else {
        notify.success(cancelled);
      }
      return;
    }
    // An unlock shows raw parts; a reset deleted them.
    if (done && (closing.kind === "unlock" || closing.kind === "reset")) {
      reloadAudit();
    }
  };

  const unlockRawContent = async () => {
    const generation = generationRef.current;
    const current = await refreshRawSealing();
    if (generationRef.current !== generation) return;
    // The last state read may be stale: it could offer a proof that no longer
    // applies, or reload parts as if an ended unlock were still open.
    if (!current) {
      notify.error(i18n.t("records.unlockSealingUnknown"));
      return;
    }
    if (current.unlocked) {
      reloadAudit();
      return;
    }
    // Only the raw password unlocks raw content.
    setRawDialog({ kind: rawPasswordUnset(current) ? "set" : "unlock" });
  };

  const lockRawContent = async () => {
    try {
      const current = await lockRaw();
      setRawSealing(current);
    } catch (requestError: unknown) {
      notify.error(
        i18n.t("rawSealing.lockFailed", {
          message: rawSealingErrorMessage(requestError),
        }),
      );
      return;
    }
    notify.success(i18n.t("rawSealing.lockedNow"));
    reloadAudit();
  };

  const resolveConfirm = () => {
    const pending = pendingConfirm;
    setPendingConfirm(null);
    if (!pending) return;
    if (pending.kind === "audit-risk") {
      void commitSettings(pending.patch, i18n.t("records.captureOn"));
    } else if (pending.kind === "delete") {
      void commitDelete(pending.requestId);
    } else if (pending.kind === "delete-sessions") {
      void commitDeleteSessions(pending.sessionIds);
    } else if (pending.kind === "purge-all") {
      void commitPurge({ scope: "all" });
    } else {
      void commitPurge({ scope: "before", before: pending.before });
    }
  };

  const clearFilters = () => {
    setFilters(EMPTY_FILTERS);
    setModels([]);
    setDateRange(null);
    setCallStatus(null);
  };
  const advancedFilterCount =
    Number(Boolean(filters.serviceId)) +
    Number(Boolean(filters.protocol)) +
    filters.localAccessTokenIds.length;
  const activeChips: FilterChip[] = [];
  const addChip = (
    id: string,
    label: string,
    value: string,
    onRemove: () => void,
  ) => {
    const text = `${label}: ${value}`;
    activeChips.push({
      id,
      label: text,
      removeLabel: t("records.clearFilterNamed", { label: text }),
      onRemove,
    });
  };
  if (filters.clientType)
    addChip(
      "client",
      t("records.client"),
      clientTypeName(filters.clientType),
      () => setFilters((current) => ({ ...current, clientType: "" })),
    );
  if (dateRange !== null)
    addChip(
      "time",
      t("records.time"),
      typeof dateRange === "object"
        ? customRangeLabel(dateRange, t("usageRange.today"))
        : t(`overview.range.${dateRange}`),
      () => setDateRange(null),
    );
  if (filters.status)
    addChip("status", t("records.status"), statusLabel(filters.status), () =>
      setFilters((current) => ({ ...current, status: "" })),
    );
  if (filters.serviceId)
    addChip(
      "service",
      t("records.providerFilter"),
      serviceLabel(filters.serviceId, services) ?? filters.serviceId,
      () => setFilters((current) => ({ ...current, serviceId: "" })),
    );
  if (models.length > 0)
    addChip(
      "models",
      t("records.model"),
      models.length === 1
        ? models[0]
        : t("records.selectedModels", { count: models.length }),
      () => setModels([]),
    );
  if (filters.protocol)
    addChip(
      "protocol",
      t("records.protocol"),
      protocolEntryPath(filters.protocol),
      () => setFilters((current) => ({ ...current, protocol: "" })),
    );
  if (filters.localAccessTokenIds.length > 0)
    addChip(
      "tokens",
      t("records.accessToken"),
      filters.localAccessTokenIds.length === 1
        ? (accessTokenOptions.find(
            (option) => option.value === filters.localAccessTokenIds[0],
          )?.label ?? t("records.selectedTokens", { count: 1 }))
        : t("records.selectedTokens", {
            count: filters.localAccessTokenIds.length,
          }),
      () => setFilters((current) => ({ ...current, localAccessTokenIds: [] })),
    );

  return (
    <>
      <div className="flex h-full min-h-0 min-w-0 flex-1">
        <Tabs
          aria-labelledby="request-records-heading"
          className="flex h-full min-h-0 min-w-0 flex-1 flex-col gap-0 overflow-hidden"
          hidden={view !== "monitor"}
          value={memoryOpen ? "memory" : kind}
          onValueChange={(value) => {
            if (value === "memory") {
              listScrollTopRef.current =
                monitorScrollRef.current?.scrollTop ?? null;
              setSelecting(false);
              setCheckedIds(new Set());
              setMemoryOpen(true);
              return;
            }
            setMemoryOpen(false);
            // Back from the memory tab, the list is as it was left.
            if (value === kind) return;
            setKind(value as RecordsKind);
            setFilters((current) => ({ ...current, protocol: "" }));
            // The counts cover model calls only. Kept on another list, the
            // narrowing would add model discovery they never counted.
            if (value !== "inference") setCallStatus(null);
            // Model discovery names no model, so a model filter empties it.
            if (value === "discovery") setModels([]);
            setCheckedIds(new Set());
            setError(null);
          }}
        >
          <ScrollWorkspace
            // The memory panel below takes the room the list leaves.
            className={cn("gap-0", memoryOpen && "h-auto flex-none")}
            contentAsChild
            headerClassName="gap-0"
            header={
              <>
                {view === "monitor" ? (
                  <PageHeader
                    actions={
                      // Selection takes the actions' place without changing
                      // their size, so nothing on the page moves.
                      <div className="relative">
                        <div
                          className={cn(
                            "flex flex-wrap items-center justify-end gap-2",
                            selecting && "invisible",
                          )}
                        >
                          <Label className="mr-2 inline-flex cursor-pointer items-center gap-2 text-xs font-normal text-text-secondary">
                            <span>{t("records.captureTitle")}</span>
                            {settings ? (
                              <Switch
                                aria-label={t("records.captureTitle")}
                                checked={bodyCaptureEnabled}
                                disabled={!isReady || settingsBusy}
                                onCheckedChange={toggleBodyCapture}
                                size="sm"
                              />
                            ) : (
                              <span
                                aria-hidden
                                className="inline-block h-5 w-9"
                              />
                            )}
                          </Label>
                          <div className="inline-flex">
                            <Button
                              className="rounded-r-none"
                              disabled={!isReady}
                              onClick={startSelection}
                              size="sm"
                              type="button"
                              variant="outline"
                            >
                              <Trash2 aria-hidden="true" />
                              {t("records.cleanUp")}
                            </Button>
                            <DropdownMenu>
                              <DropdownMenuTrigger asChild>
                                <Button
                                  aria-label={t("records.moreCleanup")}
                                  className="-ml-px rounded-l-none px-1.5"
                                  disabled={!isReady}
                                  size="sm"
                                  type="button"
                                  variant="outline"
                                >
                                  <ChevronDown aria-hidden="true" />
                                </Button>
                              </DropdownMenuTrigger>
                              <DropdownMenuContent align="end">
                                <DropdownMenuItem
                                  onSelect={() => setPurgeDraft({ before: "" })}
                                >
                                  {t("records.purgeBeforeOption")}
                                </DropdownMenuItem>
                                <DropdownMenuSeparator />
                                <DropdownMenuItem
                                  onSelect={() =>
                                    setPendingConfirm({ kind: "purge-all" })
                                  }
                                  variant="destructive"
                                >
                                  {t("records.purgeAllOption")}
                                </DropdownMenuItem>
                              </DropdownMenuContent>
                            </DropdownMenu>
                          </div>
                          <Button
                            variant="outline"
                            disabled={!isReady}
                            onClick={() => void openSettings()}
                            size="sm"
                            title={
                              rawPasswordNeeded
                                ? t("rawSealing.hint.unset")
                                : undefined
                            }
                            type="button"
                          >
                            <Settings2 aria-hidden="true" />
                            {t("records.auditSettings")}
                            {rawPasswordNeeded ? (
                              <StatusDot
                                data-slot="raw-password-dot"
                                tone="pending"
                              />
                            ) : null}
                          </Button>
                        </div>
                        {selecting ? (
                          <div
                            className="absolute inset-y-0 right-0 flex items-center gap-2 whitespace-nowrap"
                            data-testid="request-selection-actions"
                          >
                            <span
                              className="mr-1 text-xs tabular-nums text-muted-foreground"
                              role="status"
                            >
                              {t("records.selectedSessions", {
                                count: checkedItems.length,
                              })}
                            </span>
                            <Label className="mr-1 inline-flex cursor-pointer items-center gap-2 text-xs font-normal text-text-secondary">
                              <Checkbox
                                checked={allChecked}
                                disabled={
                                  selectableItems.length === 0 || deleting
                                }
                                onCheckedChange={toggleAllChecked}
                              />
                              {t("records.selectAllSessions")}
                            </Label>
                            <Button
                              disabled={deleting}
                              onClick={exitSelection}
                              size="sm"
                              type="button"
                              variant="outline"
                            >
                              {t("common.cancel")}
                            </Button>
                            <Button
                              disabled={checkedItems.length === 0 || deleting}
                              onClick={confirmDeleteChecked}
                              size="sm"
                              type="button"
                              variant={
                                checkedItems.length > 0
                                  ? "destructive"
                                  : "outline"
                              }
                            >
                              <Trash2 aria-hidden="true" />
                              {t("common.delete")}
                            </Button>
                          </div>
                        ) : null}
                      </div>
                    }
                    className="mb-0 flex-wrap"
                    description={t("records.description")}
                    title={t("records.title")}
                    titleId="request-records-heading"
                    titleSuffix={
                      <span className="inline-flex shrink-0 items-center gap-1.5 text-micro whitespace-nowrap text-muted-foreground">
                        <StatusDot
                          tone={
                            !isReady
                              ? "neutral"
                              : syncWarning || listStatus === "error"
                                ? "pending"
                                : "positive"
                          }
                        />
                        {t("records.syncEverySecond")}
                      </span>
                    }
                  />
                ) : null}
                <RequestActivityBoard
                  coreSessionKey={coreSessionKey}
                  isReady={isReady}
                />
                {/* The list's own actions share the tab line, so the filters
                    below keep a full row of equal columns. */}
                <div className="flex min-w-0 shrink-0 items-center gap-2 border-b">
                  <TabsList
                    aria-label={t("records.kind")}
                    className="min-w-0 flex-1 justify-start"
                    variant="line"
                  >
                    <TabsTrigger className="flex-none" value="inference">
                      <MessageSquare aria-hidden="true" />
                      {t("records.inference")}
                    </TabsTrigger>
                    <TabsTrigger className="flex-none" value="discovery">
                      <ListFilter aria-hidden="true" />
                      {t("records.discovery")}
                    </TabsTrigger>
                    <TabsTrigger className="flex-none" value="all">
                      {t("common.all")}
                    </TabsTrigger>
                    <TabsTrigger className="flex-none" value="memory">
                      <Brain aria-hidden="true" />
                      {t("memoryView.tab")}
                    </TabsTrigger>
                  </TabsList>
                  {callStatus && !memoryOpen ? (
                    // Set from a count elsewhere, so it reads as a filter in
                    // force rather than one more control to pick from.
                    <Button
                      aria-label={t("records.clearFilterNamed", {
                        label: callStatusLabel,
                      })}
                      onClick={() => setCallStatus(null)}
                      size="sm"
                      type="button"
                      variant="secondary"
                    >
                      {callStatusLabel}
                      <X aria-hidden="true" />
                    </Button>
                  ) : null}
                  <IconButton
                    variant="outline"
                    disabled={
                      !isReady || (!memoryOpen && listStatus === "loading")
                    }
                    label={t("common.refresh")}
                    onClick={() =>
                      memoryOpen
                        ? memoryReloadRef.current?.()
                        : manualPollRef.current?.()
                    }
                    type="button"
                  >
                    <RefreshCw aria-hidden="true" />
                  </IconButton>
                </div>
                {error ? (
                  <FormMessage className="mt-2.5 shrink-0" tone="error">
                    {error}
                  </FormMessage>
                ) : null}
                {syncWarning ? (
                  <FormMessage
                    className="mt-2.5 flex shrink-0 items-center gap-2"
                    tone="warning"
                  >
                    <StatusDot tone="pending" />
                    {syncWarning}
                  </FormMessage>
                ) : null}
                <div
                  className="w-full min-w-0 border-b bg-background py-2"
                  hidden={memoryOpen}
                >
                  <div className="grid min-w-0 grid-cols-6 gap-2 @[640px]:grid-cols-[minmax(0,1.2fr)_minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_auto]">
                    {/* Keep the common scopes available while secondary filters live in the menu. */}
                    <FilterSelect
                      ariaLabel={t("records.filter", {
                        label: t("records.client"),
                      })}
                      className="col-span-3 w-full @[640px]:col-span-1"
                      label={t("records.client")}
                      onChange={(clientType) =>
                        setFilters((current) => ({
                          ...current,
                          clientType: clientType as ClientType | "",
                        }))
                      }
                      options={[
                        { label: t("common.all"), value: "" },
                        ...clientOptions.map((clientType) => ({
                          label: clientTypeName(clientType),
                          value: clientType,
                          displayLabel: (
                            <span className="inline-flex min-w-0 items-center gap-2">
                              <ClientTypeIcon
                                clientType={clientType}
                                decorative
                                size={16}
                              />
                              <span className="truncate">
                                {clientTypeName(clientType)}
                              </span>
                            </span>
                          ),
                        })),
                      ]}
                      value={filters.clientType}
                      variant="filled"
                    />
                    <MultiFilterSelect
                      allLabel={t("common.all")}
                      ariaLabel={t("records.filter", {
                        label: t("records.model"),
                      })}
                      className="col-span-3 w-full @[640px]:col-span-1"
                      clearLabel={t("records.clearModelFilter")}
                      disabled={!isReady || kind === "discovery"}
                      emptyMessage={t("records.noModelResults")}
                      label={t("records.model")}
                      onChange={setModels}
                      options={modelOptions}
                      searchPlaceholder={t("records.searchModels")}
                      selectedCountLabel={(count) =>
                        t("records.selectedModels", { count })
                      }
                      value={models}
                    />
                    <UsageRangePicker
                      align="start"
                      ariaLabel={t("records.filter", {
                        label: t("records.time"),
                      })}
                      allLabel={t("common.all")}
                      className="col-span-2 w-full @[640px]:col-span-1"
                      label={t("records.time")}
                      onChange={(next) => setDateRange(next)}
                      presets={USAGE_RANGE_PRESETS}
                      value={dateRange}
                    />
                    <FilterSelect
                      ariaLabel={t("records.filter", {
                        label: t("records.status"),
                      })}
                      className="col-span-2 w-full @[640px]:col-span-1"
                      label={t("records.status")}
                      onChange={(status) =>
                        setFilters((current) => ({
                          ...current,
                          status: status as SessionStatus | "",
                        }))
                      }
                      options={[
                        { label: t("common.all"), value: "" },
                        ...STATUSES.map((status) => ({
                          label: statusLabel(status),
                          value: status,
                        })),
                      ]}
                      value={filters.status}
                    />
                    <Popover>
                      <PopoverTrigger asChild>
                        <Button
                          aria-label={t("records.moreFilters")}
                          className="col-span-2 min-w-0 @[640px]:col-span-1"
                          ref={moreFiltersTriggerRef}
                          size="sm"
                          type="button"
                          variant={
                            advancedFilterCount > 0 ? "secondary" : "outline"
                          }
                        >
                          <ListFilter aria-hidden="true" />
                          {t("records.moreFilters")}
                          {advancedFilterCount > 0 ? (
                            <Badge
                              variant="secondary"
                              className="px-1 text-micro tabular-nums"
                            >
                              {advancedFilterCount}
                            </Badge>
                          ) : null}
                        </Button>
                      </PopoverTrigger>
                      <PopoverContent
                        align="end"
                        aria-label={t("records.moreFilters")}
                        className="w-80 p-0"
                      >
                        <FilterMenu
                          activeCount={advancedFilterCount}
                          clearLabel={t("records.clearFilters")}
                          onClear={() => {
                            setFilters((current) => ({
                              ...current,
                              serviceId: "",
                              protocol: "",
                              localAccessTokenIds: [],
                            }));
                          }}
                          selectedCountLabel={(count) =>
                            t("records.filterCount", { count })
                          }
                          title={t("records.moreFilters")}
                          groups={[
                            {
                              id: "service",
                              label: t("records.providerFilter"),
                              count: Number(Boolean(filters.serviceId)),
                              content: (
                                <ServiceSelect
                                  ariaLabel={t("records.filter", {
                                    label: t("records.providerFilter"),
                                  })}
                                  className="w-full"
                                  label=""
                                  onChange={(serviceId) =>
                                    setFilters((current) => ({
                                      ...current,
                                      serviceId,
                                    }))
                                  }
                                  allLabel={t("common.all")}
                                  services={services}
                                  value={filters.serviceId}
                                />
                              ),
                            },
                            {
                              id: "protocol",
                              label: t("records.protocol"),
                              count: Number(Boolean(filters.protocol)),
                              content: (
                                <FilterSelect
                                  ariaLabel={t("records.filter", {
                                    label: t("records.protocol"),
                                  })}
                                  className="w-full"
                                  label=""
                                  onChange={(protocol) =>
                                    setFilters((current) => ({
                                      ...current,
                                      protocol,
                                    }))
                                  }
                                  options={[
                                    { label: t("common.all"), value: "" },
                                    ...protocolOptions.map((protocol) => ({
                                      label: protocolEntryPath(protocol),
                                      value: protocol,
                                    })),
                                  ]}
                                  value={filters.protocol}
                                />
                              ),
                            },
                            {
                              id: "tokens",
                              label: t("records.accessToken"),
                              count: filters.localAccessTokenIds.length,
                              content: (
                                <MultiFilterSelect
                                  allLabel={t("common.all")}
                                  ariaLabel={t("records.filter", {
                                    label: t("records.accessToken"),
                                  })}
                                  className="w-full"
                                  clearLabel={t("records.clearTokenFilter")}
                                  disabled={!isReady || !accessTokensReady}
                                  emptyMessage={t(
                                    "records.noAccessTokenResults",
                                  )}
                                  label=""
                                  onChange={(localAccessTokenIds) =>
                                    setFilters((current) => ({
                                      ...current,
                                      localAccessTokenIds,
                                    }))
                                  }
                                  options={accessTokenOptions}
                                  searchPlaceholder={t(
                                    "records.searchAccessTokens",
                                  )}
                                  selectAllLabel={t("records.selectAllTokens")}
                                  selectedCountLabel={(count) =>
                                    t("records.selectedTokens", { count })
                                  }
                                  value={filters.localAccessTokenIds}
                                />
                              ),
                            },
                          ]}
                        />
                      </PopoverContent>
                    </Popover>
                  </div>
                  <FilterChips
                    chips={activeChips}
                    clearLabel={t("records.clearFilters")}
                    fallbackFocusRef={moreFiltersTriggerRef}
                    label={t("records.activeFilters")}
                    onClear={clearFilters}
                    overflowLabel={(count) =>
                      t("records.moreActiveFilters", { count })
                    }
                  />
                </div>
              </>
            }
          >
            <TabsContent
              value={kind}
              // The memory tab hides the list rather than unmounting it, so
              // its rows are there when the reader comes back.
              forceMount
              hidden={memoryOpen}
              className="@container/request-list min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain"
              data-testid="request-records-scroll"
              onScroll={(event) => {
                atTopRef.current = event.currentTarget.scrollTop <= 8;
              }}
              ref={monitorScrollRef}
            >
              <div className="sticky top-0 z-7">
                {/* Keep queued updates at the top of the list without taking up row space. */}
                {queuedVisibleCount > 0 ? (
                  <div className="relative">
                    <Button
                      className="absolute top-2 left-1/2 -translate-x-1/2 shadow-md"
                      onClick={applyQueue}
                      size="sm"
                      type="button"
                    >
                      {t("records.newRecords", { count: queuedVisibleCount })}
                    </Button>
                  </div>
                ) : null}
              </div>

              {!isReady || listStatus === "blocked" ? (
                <EmptyState
                  className="my-4 min-h-64"
                  title={t("records.waitingReady")}
                  description={t("records.waitingHint")}
                />
              ) : listStatus === "error" && listError ? (
                <EmptyState
                  className="my-4 min-h-64"
                  title={t("records.readFailedTitle")}
                  description={listError}
                />
              ) : (listStatus === "loading" && live.items.length === 0) ||
                // A narrowed list is not empty until earlier pages are read.
                (visibleItems.length === 0 && (filling || loadingMore)) ? (
                <RecordSkeleton />
              ) : visibleItems.length === 0 ? (
                <EmptyState
                  className="my-4 min-h-64"
                  title={t(
                    kind === "discovery"
                      ? "records.emptyDiscovery"
                      : kind === "inference"
                        ? "records.emptyInference"
                        : "records.empty",
                  )}
                  action={
                    callStatus && activeChips.length === 0 ? (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={clearFilters}
                      >
                        {" "}
                        {t("records.clearFilters")}
                      </Button>
                    ) : undefined
                  }
                />
              ) : (
                <SessionStream
                  checkedIds={selecting ? checkedIds : null}
                  coreSessionKey={coreSessionKey}
                  onOpen={selecting ? toggleChecked : openDetail}
                  selectedId={openingId ?? selectedId}
                  services={servicesById}
                  sessions={visibleItems}
                />
              )}

              {live.nextCursor ? (
                <Button
                  className="mx-auto my-3 flex"
                  variant="outline"
                  disabled={loadingMore}
                  onClick={loadEarlier}
                  type="button"
                >
                  {loadingMore ? t("common.loading") : t("records.loadEarlier")}
                </Button>
              ) : null}
            </TabsContent>
          </ScrollWorkspace>
          <TabsContent
            className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden pe-(--scrollbar-gutter-width)"
            value="memory"
          >
            <RequestMemory
              focus={memoryFocus}
              isReady={isReady}
              live={view === "monitor"}
              onOpenCall={openMemoryCall}
              reloadRef={memoryReloadRef}
            />
          </TabsContent>
        </Tabs>

        {view === "detail" && selectedSession && selected ? (
          <AuditDemandContext.Provider value={addAuditDemand}>
            <RecordDetail
              auditContent={auditContent}
              auditError={auditError}
              auditLoading={auditLoading}
              auditSettings={settings}
              conversationCache={conversationCacheRef.current}
              deleting={deleting}
              initialTab={initialDetailTab}
              openTab={detailOpenTab}
              newerAvailable={
                neighborSession(visibleItems, selectedId, -1) !== null
              }
              olderAvailable={
                neighborSession(visibleItems, selectedId, 1) !== null
              }
              onBack={returnToMonitor}
              onClearDecrypted={clearDecrypted}
              onNavigate={(direction) => {
                const next = neighborSession(
                  visibleItems,
                  openingId ?? selectedId,
                  direction,
                );
                if (next) openDetail(next.id);
              }}
              onDelete={() =>
                setPendingConfirm({ kind: "delete", requestId: selected.id })
              }
              onDeleteSession={() =>
                setPendingConfirm({
                  kind: "delete-sessions",
                  sessionIds: [selectedSession.id],
                  calls: selectedSession.call_count,
                  subagents:
                    overlaySessions[selectedSession.id]?.subagents?.length ??
                    selectedSession.subagent_count ??
                    0,
                })
              }
              onLockRaw={() => void lockRawContent()}
              onRegisterRecords={(records) =>
                setOverlayRecords((current) => ({ ...current, ...records }))
              }
              onOpenMemory={openMemoryEntry}
              onOpenSession={openDetail}
              onReadAudit={readAuditContent}
              onSelectTurn={setSelectedTurnId}
              onSetRawPassword={() => setRawDialog({ kind: "set" })}
              onUnlockRaw={() => void unlockRawContent()}
              rawSealing={rawSealing}
              record={selected}
              serviceName={serviceLabel(selected.service_id, services)}
              serviceNames={Object.fromEntries(
                services.map((service) => [service.id, service.name]),
              )}
              services={servicesById}
              session={selectedSession}
              sessionContext={overlaySessions[selectedSession.id]?.context}
              branches={overlaySessions[selectedSession.id]?.branches}
              subagents={overlaySessions[selectedSession.id]?.subagents}
              withSubagents={
                overlaySessions[selectedSession.id]?.with_subagents
              }
              turns={selectedTurns}
            />
          </AuditDemandContext.Provider>
        ) : null}
      </div>

      {settingsOpen && pendingConfirm === null && rawDialog === null ? (
        <AuditSettingsDialog
          busy={settingsBusy}
          draft={settingsDraft}
          error={settingsError}
          notice={settingsNotice}
          onCancel={() => setSettingsOpen(false)}
          onChange={(key, value) => {
            setSettingsDraft((current) =>
              current ? { ...current, [key]: value } : current,
            );
            setSettingsError(null);
            setSettingsNotice(null);
          }}
          onRawPasswordAction={(action) => {
            setSettingsError(null);
            setSettingsNotice(null);
            setRawDialog({ kind: action });
          }}
          onSave={saveSettings}
          rawSealing={rawSealing}
          rawSealingError={rawSealingError}
        />
      ) : null}

      <RawSealingDialogs
        dialog={rawDialog}
        onClose={closeRawDialog}
        onStatus={(next) => {
          setRawSealing(next);
          setRawSealingError(null);
        }}
        status={rawSealing}
      />

      {purgeDraft && pendingConfirm === null ? (
        <PurgeDialog
          busy={purgeBusy}
          draft={purgeDraft}
          onChange={setPurgeDraft}
          onCancel={() => setPurgeDraft(null)}
          onSubmit={(before) =>
            setPendingConfirm({ kind: "purge-before", before })
          }
        />
      ) : null}

      {pendingConfirm ? (
        <AppConfirmDialog
          confirmLabel={
            pendingConfirm.kind === "audit-risk"
              ? t("records.confirmEnable")
              : pendingConfirm.kind === "delete" ||
                  pendingConfirm.kind === "delete-sessions"
                ? t("records.confirmDelete")
                : t("records.confirmPurge")
          }
          description={<p>{confirmMessage(pendingConfirm)}</p>}
          destructive={pendingConfirm.kind !== "audit-risk"}
          disabled={settingsBusy || deleting || purgeBusy}
          onCancel={() => {
            if (pendingConfirm.kind === "audit-risk") {
              const cancelled = i18n.t("records.captureCancelled");
              if (settingsOpen) {
                setSettingsNotice(cancelled);
              } else {
                notify.success(cancelled);
              }
            }
            setPendingConfirm(null);
          }}
          onConfirm={resolveConfirm}
          open
          title={
            pendingConfirm.kind === "audit-risk"
              ? t("records.enableCaptureTitle")
              : pendingConfirm.kind === "delete"
                ? t("records.deleteTitle")
                : pendingConfirm.kind === "delete-sessions"
                  ? pendingConfirm.sessionIds.length === 1
                    ? t("records.deleteSessionTitle")
                    : t("records.deleteSessionsTitle", {
                        count: pendingConfirm.sessionIds.length,
                      })
                  : t("records.purgeTitle")
          }
        />
      ) : null}
    </>
  );
}

/**
 * The moving durations in the detail view. Each one owns its own clock so the
 * trajectory list and the timeline beside it are never in the repaint path of
 * a label counting up.
 */
function SessionDuration({ session }: { session: RequestSession }) {
  const nowMs = useLiveClock(session.running_since !== null);
  return <>{formatDuration(sessionRuntimeMs(session, nowMs))}</>;
}

// The shortest row, a model discovery, is about 40px tall.
const FIRST_FRAME_ROW_PX = 40;
const ROWS_PER_FRAME = 10;

/**
 * How many of `total` rows to mount. WebKit spends ~2.5 ms styling and laying
 * out one session row, so mounting a full page of 50 held the switch to this
 * page for ~180 ms. The first frame gets what can fit in the window; the rest
 * follow a chunk per frame. Rows already mounted stay mounted.
 */
function useProgressiveRowCount(total: number): number {
  const [mounted, setMounted] = useState(() =>
    Math.ceil(window.innerHeight / FIRST_FRAME_ROW_PX),
  );
  const shown = Math.min(total, mounted);
  useEffect(() => {
    if (shown >= total) return;
    const frame = window.requestAnimationFrame(() =>
      setMounted(shown + ROWS_PER_FRAME),
    );
    return () => window.cancelAnimationFrame(frame);
  }, [shown, total]);
  return shown;
}

/**
 * Width of the widest status badge in the current language. Each row is its
 * own grid, so a status column sized to its content would differ per row.
 */
function useStatusColumnWidth() {
  const ref = useRef<HTMLSpanElement>(null);
  const [width, setWidth] = useState<number | null>(null);
  useLayoutEffect(() => {
    const sizer = ref.current;
    if (!sizer) return;
    const measure = () => {
      const measured = Math.ceil(sizer.getBoundingClientRect().width);
      setWidth(measured > 0 ? measured : null);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(sizer);
    return () => observer.disconnect();
  }, []);
  return { ref, width };
}

const NO_CALLS: readonly RequestActivityCall[] = [];

function SessionStream({
  coreSessionKey,
  sessions,
  services,
  selectedId,
  checkedIds,
  onOpen,
}: {
  coreSessionKey: string | null;
  sessions: RequestSession[];
  services: RequestServiceMap;
  selectedId: string | null;
  /** The checked rows in selection mode, where `onOpen` toggles a row. */
  checkedIds: ReadonlySet<string> | null;
  onOpen: (sessionId: string) => void;
}) {
  const t = i18n.t.bind(i18n);
  // The live board's read of the last few minutes tells each lane its steps.
  const recentCalls = useRequestActivityFeed(coreSessionKey)?.calls ?? NO_CALLS;
  // A subagent sits under the conversation that started it; one whose parent
  // is not on this page stands on its own.
  const { roots, subagentsOf } = useMemo(
    () => nestSubagents(sessions),
    [sessions],
  );
  // Conversations in progress lead the list. One waiting between calls moves
  // down into its day once its wait runs out, so the list re-reads the clock
  // every second while any is in progress, even if no poll brings news.
  const nowMs = Date.now();
  const { active, rest } = splitActiveSessions(roots, nowMs, subagentsOf);
  useLiveClock(active.length > 0, 1000);
  // Only the date buckets need "now", and those turn over once a day.
  const groups = groupSessionsByDate(rest);
  let remaining = useProgressiveRowCount(roots.length) - active.length;
  const statusColumn = useStatusColumnWidth();
  const hasClientHost = sessions.some((session) =>
    Boolean(session.client_host),
  );
  const feedStyle = {
    ...(statusColumn.width === null
      ? {}
      : { "--request-status-column": `${statusColumn.width}px` }),
    ...(hasClientHost ? { "--request-client-column": "2.625rem" } : {}),
  } as CSSProperties;
  return (
    <div
      aria-label={t("records.sessionFlow")}
      className="relative pb-3"
      role="feed"
      style={
        statusColumn.width !== null || hasClientHost ? feedStyle : undefined
      }
    >
      <span
        aria-hidden="true"
        className="invisible absolute top-0 left-0 grid"
        ref={statusColumn.ref}
      >
        {STATUSES.map((status) => (
          <StatusBadge className="col-start-1 row-start-1" key={status}>
            {/* Generated content keeps the labels out of the page text and find-in-page. */}
            <span
              className="before:content-[attr(data-label)]"
              data-label={statusLabel(status)}
            />
          </StatusBadge>
        ))}
      </span>
      {active.length > 0 ? (
        <section
          className="mt-3 first:mt-0"
          data-testid="active-sessions"
          key="active"
        >
          <div className="flex items-center gap-2 px-3 pt-4 pb-2 text-xs font-medium text-muted-foreground">
            <span>{t("records.activityInProgress")}</span>
            <Badge className="font-normal tabular-nums" variant="secondary">
              {t("records.countItems", { count: active.length })}
            </Badge>
          </div>
          {active.map((session) => {
            // Only subagents still at work get a row; the rest are a
            // click away in the conversation's details.
            const working = (subagentsOf.get(session.id) ?? []).filter(
              (subagent) => conversationActivity(subagent, nowMs) !== null,
            );
            return (
              <Fragment key={session.id}>
                <SessionLane
                  checked={checkedIds?.has(session.id)}
                  onOpen={onOpen}
                  recentCalls={recentCalls}
                  selected={session.id === selectedId}
                  services={services}
                  session={session}
                  subagents={subagentCount(session, subagentsOf)}
                  trunk={working.length > 0}
                />
                {working.map((subagent, index) => (
                  <SubagentLane
                    checked={checkedIds?.has(subagent.id)}
                    key={subagent.id}
                    last={index === working.length - 1}
                    onOpen={onOpen}
                    recentCalls={recentCalls}
                    selected={subagent.id === selectedId}
                    session={subagent}
                  />
                ))}
              </Fragment>
            );
          })}
        </section>
      ) : null}
      {groups.map((group) => {
        const rows = group.sessions.slice(0, remaining);
        remaining -= rows.length;
        if (rows.length === 0) return null;
        return (
          <section className="mt-3 first:mt-0" key={group.key}>
            <div className="flex items-center gap-2 px-3 pt-4 pb-2 text-xs font-medium text-muted-foreground">
              <span>{group.label}</span>
              <Badge className="font-normal tabular-nums" variant="secondary">
                {t("records.countItems", { count: group.sessions.length })}
              </Badge>
            </div>
            {rows.map((session) =>
              isModelDiscoveryProtocol(session.input_protocol) ? (
                <DiscoveryRow
                  checked={checkedIds?.has(session.id)}
                  key={session.id}
                  onOpen={onOpen}
                  selected={session.id === selectedId}
                  services={services}
                  session={session}
                />
              ) : (
                <SessionRow
                  checked={checkedIds?.has(session.id)}
                  key={session.id}
                  onOpen={onOpen}
                  selected={session.id === selectedId}
                  services={services}
                  session={session}
                  subagents={subagentCount(session, subagentsOf)}
                />
              ),
            )}
          </section>
        );
      })}
    </div>
  );
}

/**
 * How many subagents a conversation started: the gateway's count, or the
 * ones on this page when it has none.
 */
function subagentCount(
  session: RequestSession,
  subagentsOf: ReadonlyMap<string, readonly RequestSession[]>,
): number {
  return Math.max(
    session.subagent_count ?? 0,
    subagentsOf.get(session.id)?.length ?? 0,
  );
}

/**
 * How a list row behaves: it opens its session, or in selection mode
 * (`checked` defined) it is a checkbox. A running session cannot be checked;
 * its records stay until it ends.
 */
function rowBehavior(
  session: RequestSession,
  checked: boolean | undefined,
  selected: boolean,
  onOpen: (sessionId: string) => void,
  t: typeof i18n.t,
) {
  const selecting = checked !== undefined;
  const locked = selecting && sessionRunning(session);
  return {
    locked,
    props: {
      "aria-checked": selecting ? checked : undefined,
      "aria-current": !selecting && selected ? ("true" as const) : undefined,
      "aria-disabled": locked || undefined,
      onClick: () => {
        if (!locked) onOpen(session.id);
      },
      role: selecting ? "checkbox" : undefined,
      title: locked ? t("records.sessionRunningDelete") : undefined,
    },
  };
}

const DiscoveryRow = memo(function DiscoveryRow({
  session,
  services,
  selected,
  checked,
  onOpen,
}: {
  session: RequestSession;
  services: RequestServiceMap;
  selected: boolean;
  /** Set in selection mode, where the row is a checkbox. */
  checked: boolean | undefined;
  onOpen: (sessionId: string) => void;
}) {
  const t = useT();
  const nowMs = useLiveClock(session.running_since !== null);
  const service = requestServiceIdentity(session, services);
  const behavior = rowBehavior(session, checked, selected, onOpen, t);
  return (
    <DataRow
      asChild
      className="grid grid-cols-[max(5rem,var(--request-status-column,0px))_var(--request-client-column,1.25rem)_minmax(0,1fr)_auto] gap-x-3 gap-y-1 px-3 py-2.5 @[680px]:grid-cols-[max(5rem,var(--request-status-column,0px))_var(--request-client-column,1.25rem)_minmax(0,1fr)_5rem_6rem]"
    >
      <Button
        {...behavior.props}
        className="h-auto w-full rounded-none bg-transparent text-left font-normal whitespace-normal text-foreground hover:bg-muted/60 focus-visible:bg-accent focus-visible:ring-inset aria-checked:bg-accent aria-[current=true]:bg-accent"
        data-session-id={session.id}
        data-testid="request-session-row"
        type="button"
        variant="ghost"
      >
        <StatusBadge
          className="col-start-1 row-span-2 row-start-1 self-center justify-self-center @[680px]:row-span-1"
          tone={
            session.status === "cancelled"
              ? "neutral"
              : statusTone(session.status)
          }
        >
          {statusLabel(session.status)}
        </StatusBadge>
        {checked === undefined ? (
          <ClientTypeIcon
            className="col-start-2 row-start-1 mt-0.5"
            clientHost={session.client_host}
            clientType={session.client_type}
          />
        ) : (
          <CheckboxMark
            checked={checked}
            className="col-start-2 row-start-1 mt-1 justify-self-center"
            disabled={behavior.locked}
          />
        )}
        <span className="col-start-3 row-start-1 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          <span className="text-xs font-medium">
            {t("records.fetchModels")}
          </span>
          {service.id ? (
            <RequestServiceLabel className="text-xs" service={service} />
          ) : null}
          <code className="truncate text-micro text-muted-foreground">
            GET {protocolEntryPath(session.input_protocol)}
          </code>
        </span>
        <span className="col-start-3 row-start-2 text-micro tabular-nums text-muted-foreground @[680px]:col-start-4 @[680px]:row-start-1 @[680px]:text-right">
          {formatDuration(sessionRuntimeMs(session, nowMs))}
        </span>
        <time
          className="col-start-4 row-start-1 text-right text-micro tabular-nums text-muted-foreground @[680px]:col-start-5"
          dateTime={session.last_started_at}
          title={formatDateTime(session.last_started_at)}
        >
          {formatClockTime(session.last_started_at)}
        </time>
      </Button>
    </DataRow>
  );
});

const SessionRow = memo(function SessionRow({
  session,
  services,
  selected,
  checked,
  onOpen,
  subagents = 0,
}: {
  session: RequestSession;
  services: RequestServiceMap;
  selected: boolean;
  /** Set in selection mode, where the row is a checkbox. */
  checked: boolean | undefined;
  onOpen: (sessionId: string) => void;
  /** Subagents the conversation started; their rows fold into this one. */
  subagents?: number;
}) {
  // Memoized, so it subscribes to the language itself.
  const t = useT();
  // The elapsed time is interpolated into a translated sentence, so the row is
  // the smallest thing that can repaint it. Only active requests tick.
  const nowMs = useLiveClock(session.running_since !== null);
  const service = requestServiceIdentity(session, services);
  const behavior = rowBehavior(session, checked, selected, onOpen, t);
  const title = compactTitle(session.title) || t("records.untitledSession");
  return (
    <DataRow
      asChild
      className="grid grid-cols-[max(4.5rem,var(--request-status-column,0px))_var(--request-client-column,1.25rem)_minmax(0,1fr)_auto] items-start gap-x-3 gap-y-1.5 px-3 py-2.5"
    >
      <Button
        {...behavior.props}
        className="h-auto w-full rounded-none bg-transparent text-left font-normal whitespace-normal text-foreground hover:bg-muted/60 focus-visible:bg-accent focus-visible:ring-inset aria-checked:bg-accent aria-[current=true]:bg-accent"
        data-session-id={session.id}
        data-testid="request-session-row"
        type="button"
        variant="ghost"
      >
        <StatusBadge
          className="col-start-1 row-span-2 row-start-1 self-center justify-self-center"
          tone={
            session.status === "cancelled"
              ? "neutral"
              : statusTone(session.status)
          }
        >
          {statusLabel(session.status)}
        </StatusBadge>
        {checked === undefined ? (
          <ClientTypeIcon
            className="col-start-2 row-start-1 mt-0.5"
            clientHost={session.client_host}
            clientType={session.client_type}
          />
        ) : (
          <CheckboxMark
            checked={checked}
            className="col-start-2 row-start-1 mt-1 justify-self-center"
            disabled={behavior.locked}
          />
        )}
        <span className="col-span-2 col-start-3 row-start-1 flex min-w-0 items-center gap-2 @[560px]/request-list:col-span-1">
          <strong
            className="min-w-0 truncate text-sm font-medium"
            title={session.title || title}
          >
            {title}
          </strong>
          <BranchBadge session={session} />
          {session.acp_call_id && (
            <Badge
              variant="secondary"
              className="shrink-0"
              data-slot="acp-marker"
            >
              {t("acpRelay.title")}
            </Badge>
          )}
          {session.privacy_warned ? (
            <StatusBadge
              className="shrink-0"
              data-testid="privacy-warned-marker"
              title={t("records.privacyWarnedHint")}
              tone="pending"
            >
              {t("records.privacyWarned")}
            </StatusBadge>
          ) : null}
        </span>
        <span className="col-span-full row-start-3 grid min-w-0 grid-cols-[minmax(0,1fr)_8rem] items-center gap-x-3 gap-y-1 text-xs leading-5 @[560px]/request-list:col-span-3 @[560px]/request-list:col-start-2 @[560px]/request-list:row-start-2 @[560px]/request-list:grid-cols-[minmax(0,1fr)_minmax(0,0.75fr)_minmax(0,1.7fr)_4rem]">
          <code
            className="min-w-0 max-w-full truncate font-mono text-muted-foreground"
            title={protocolEntryPath(session.input_protocol)}
          >
            {protocolEntryPath(session.input_protocol)}
          </code>
          <RequestServiceLabel
            className="max-w-40 font-medium text-text-secondary"
            label={
              session.call_count > 1 ? t("records.latestProvider") : undefined
            }
            labelClassName="sr-only"
            service={service}
          />
          <span className="inline-flex min-w-0 flex-wrap gap-x-1 whitespace-nowrap tabular-nums text-muted-foreground">
            {t(
              session.turn_count === session.call_count
                ? "records.sessionMetaTurns"
                : "records.sessionMeta",
              {
                count: session.turn_count,
                turns: session.turn_count,
                calls: session.call_count,
                duration: formatDuration(sessionRuntimeMs(session, nowMs)),
              },
            )}
            {subagents > 0 ? (
              <span>{` · ${t("records.subagentCount", { count: subagents })}`}</span>
            ) : null}
            {session.output_tokens_per_second != null ? (
              <span title={t("records.outputSpeed")}>
                {` · ${session.output_tokens_per_second.toFixed(1)} tok/s`}
              </span>
            ) : null}
          </span>
          <time
            className="text-right text-xs leading-5 tabular-nums text-muted-foreground"
            dateTime={session.last_started_at}
            title={formatDateTime(session.last_started_at)}
          >
            {formatClockTime(session.last_started_at)}
          </time>
        </span>
        {/* Capped by the list width, not a fixed size: a redirect shows two names. */}
        <ModelLabel
          className="col-span-2 col-start-3 row-start-2 text-xs text-text-secondary @[560px]/request-list:col-span-1 @[560px]/request-list:col-start-4 @[560px]/request-list:row-start-1 @[560px]/request-list:max-w-[50cqw] @[560px]/request-list:justify-end"
          fallback={t("records.unspecifiedModel")}
          model={session.requested_model}
          reasoningEffort={session.reasoning_effort}
          reasoningUpdate={session.reasoning_effort_update}
          redirectedTo={session.model_redirect?.to}
        />
      </Button>
    </DataRow>
  );
});

/**
 * A conversation in progress, drawn like a worker on a job board: the model
 * serving it on the left and the conversation in its slot. The slot is tinted
 * while a call runs; between calls it shows how long the conversation has
 * waited and how its last call ended.
 */
const SessionLane = memo(function SessionLane({
  session,
  services,
  selected,
  checked,
  onOpen,
  recentCalls,
  subagents = 0,
  trunk = false,
}: {
  session: RequestSession;
  services: RequestServiceMap;
  selected: boolean;
  /** Set in selection mode, where the lane is a checkbox. */
  checked: boolean | undefined;
  onOpen: (sessionId: string) => void;
  /** Every conversation's calls of the last few minutes. */
  recentCalls: readonly RequestActivityCall[];
  /** Subagents the conversation started. */
  subagents?: number;
  /** Set when subagent rows follow, which hang off this lane's slot. */
  trunk?: boolean;
}) {
  const t = useT();
  const trail = useMemo(
    () => laneTrail(recentCalls, session),
    [recentCalls, session],
  );
  const calling = sessionRunning(session);
  // Lanes count whole seconds, so their clock ticks once a second.
  const nowMs = useLiveClock(true, 1000);
  const since = conversationActivity(session, nowMs)?.since ?? nowMs;
  const calls = Math.max(1, session.active_request_starts.length);
  const service = requestServiceIdentity(session, services);
  const behavior = rowBehavior(session, checked, selected, onOpen, t);
  const title = compactTitle(session.title) || t("records.untitledSession");
  const selecting = checked !== undefined;
  const outcome =
    !calling && session.status !== "succeeded" ? session.status : null;
  return (
    <DataRow
      asChild
      className={cn(
        "grid items-center gap-x-3 gap-y-2 px-3 py-2.5",
        selecting
          ? "grid-cols-[1.25rem_minmax(0,1fr)] @[560px]/request-list:grid-cols-[1.25rem_minmax(0,11rem)_minmax(0,1fr)]"
          : "grid-cols-1 @[560px]/request-list:grid-cols-[minmax(0,11rem)_minmax(0,1fr)]",
        trunk && "border-b-0",
      )}
    >
      <Button
        {...behavior.props}
        className="h-auto w-full rounded-none bg-transparent text-left font-normal whitespace-normal text-foreground hover:bg-muted/60 focus-visible:bg-accent focus-visible:ring-inset aria-checked:bg-accent aria-[current=true]:bg-accent"
        data-activity={calling ? "calling" : "idle"}
        data-session-id={session.id}
        data-testid="request-session-row"
        type="button"
        variant="ghost"
      >
        {selecting ? (
          <CheckboxMark
            checked={checked}
            className="row-span-2 justify-self-center @[560px]/request-list:row-span-1"
            disabled={behavior.locked}
          />
        ) : null}
        <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5 @[560px]/request-list:flex-col @[560px]/request-list:items-start">
          <ModelLabel
            className="text-xs font-medium text-text-secondary"
            fallback={t("records.unspecifiedModel")}
            model={session.requested_model}
            reasoningEffort={session.reasoning_effort}
            reasoningUpdate={session.reasoning_effort_update}
            redirectDisplay="target"
            redirectedTo={session.model_redirect?.to}
          />
          <RequestServiceLabel
            className="max-w-full text-micro text-muted-foreground"
            label={
              session.call_count > 1 ? t("records.latestProvider") : undefined
            }
            labelClassName="sr-only"
            service={service}
          />
        </span>
        <span className="relative block min-w-0">
          <ActivitySlot
            className="grid grid-cols-[var(--request-client-column,1.25rem)_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-0.5 px-2.5 py-1.5"
            state={calling ? "running" : "idle"}
          >
            <ClientTypeIcon
              clientHost={session.client_host}
              clientType={session.client_type}
            />
            <span className="flex min-w-0 items-center gap-2">
              <strong
                className="min-w-0 truncate text-sm font-medium"
                title={session.title || title}
              >
                {title}
              </strong>
              <BranchBadge session={session} />
              {session.acp_call_id && (
                <Badge
                  variant="secondary"
                  className="shrink-0"
                  data-slot="acp-marker"
                >
                  {t("acpRelay.title")}
                </Badge>
              )}
              {session.privacy_warned ? (
                <StatusBadge
                  className="shrink-0"
                  data-testid="privacy-warned-marker"
                  title={t("records.privacyWarnedHint")}
                  tone="pending"
                >
                  {t("records.privacyWarned")}
                </StatusBadge>
              ) : null}
            </span>
            {calling || !outcome ? (
              <LaneActionLabel
                action={laneAction(session)}
                calls={calls}
                elapsedMs={nowMs - since}
              />
            ) : (
              <span
                className="inline-flex items-center gap-1.5 justify-self-end text-xs whitespace-nowrap tabular-nums text-muted-foreground"
                data-testid="lane-state"
                title={t("records.laneIdleHint")}
              >
                <StatusBadge
                  tone={
                    outcome === "cancelled" ? "neutral" : statusTone(outcome)
                  }
                >
                  {statusLabel(outcome)}
                </StatusBadge>
                {t("records.laneIdle", {
                  duration: formatLaneDuration(nowMs - since),
                })}
              </span>
            )}
            <span className="col-span-2 col-start-2 flex min-w-0 items-center justify-between gap-3 text-xs leading-5 text-muted-foreground">
              <LaneTrail firstCall={session.call_count === 1} steps={trail} />
              <span className="min-w-0 truncate tabular-nums">
                {t(
                  session.turn_count === session.call_count
                    ? "records.sessionMetaTurns"
                    : "records.sessionMeta",
                  {
                    count: session.turn_count,
                    turns: session.turn_count,
                    calls: session.call_count,
                    duration: formatLaneDuration(
                      sessionRuntimeMs(session, nowMs),
                    ),
                  },
                )}
                {subagents > 0 ? (
                  <span>{` · ${t("records.subagentCount", { count: subagents })}`}</span>
                ) : null}
                {session.output_tokens_per_second != null ? (
                  <span title={t("records.outputSpeed")}>
                    {` · ${session.output_tokens_per_second.toFixed(1)} tok/s`}
                  </span>
                ) : null}
              </span>
              <SessionContextMeter
                className="hidden @[480px]/request-list:inline-flex"
                session={session}
              />
            </span>
            <SessionFailedRepeats
              className="col-span-2 col-start-2"
              session={session}
            />
          </ActivitySlot>
          {trunk ? (
            // The trunk the subagent rows below branch off.
            <span
              aria-hidden="true"
              className="absolute top-full left-2.5 h-2.5 border-l border-border"
            />
          ) : null}
        </span>
      </Button>
    </DataRow>
  );
});

/**
 * A subagent at work for the conversation above, in one compact row under
 * its lane: what it was asked, its last steps and what it does now. Its
 * counts are on hover.
 */
const SubagentLane = memo(function SubagentLane({
  session,
  selected,
  checked,
  onOpen,
  recentCalls,
  last,
}: {
  session: RequestSession;
  selected: boolean;
  /** Set in selection mode, where the row is a checkbox. */
  checked: boolean | undefined;
  onOpen: (sessionId: string) => void;
  /** Every conversation's calls of the last few minutes. */
  recentCalls: readonly RequestActivityCall[];
  /** The last row under its conversation, where the branch ends. */
  last: boolean;
}) {
  const t = useT();
  const trail = useMemo(
    () => laneTrail(recentCalls, session),
    [recentCalls, session],
  );
  const calling = sessionRunning(session);
  const nowMs = useLiveClock(true, 1000);
  const since = conversationActivity(session, nowMs)?.since ?? nowMs;
  const calls = Math.max(1, session.active_request_starts.length);
  const behavior = rowBehavior(session, checked, selected, onOpen, t);
  const title = compactTitle(session.title) || t("records.untitledSession");
  const selecting = checked !== undefined;
  const meta = t(
    session.turn_count === session.call_count
      ? "records.sessionMetaTurns"
      : "records.sessionMeta",
    {
      count: session.turn_count,
      turns: session.turn_count,
      calls: session.call_count,
      duration: formatLaneDuration(sessionRuntimeMs(session, nowMs)),
    },
  );
  const outcome =
    !calling && session.status !== "succeeded" ? session.status : null;
  return (
    <DataRow
      asChild
      className={cn(
        "grid items-center gap-x-3 px-3 py-1.5",
        selecting
          ? "grid-cols-[1.25rem_minmax(0,1fr)] @[560px]/request-list:grid-cols-[1.25rem_minmax(0,11rem)_minmax(0,1fr)]"
          : "grid-cols-1 @[560px]/request-list:grid-cols-[minmax(0,11rem)_minmax(0,1fr)]",
        !last && "border-b-0",
      )}
    >
      <Button
        {...behavior.props}
        className="h-auto w-full rounded-none bg-transparent text-left font-normal whitespace-normal text-foreground hover:bg-muted/60 focus-visible:bg-accent focus-visible:ring-inset aria-checked:bg-accent aria-[current=true]:bg-accent"
        data-activity={calling ? "calling" : "idle"}
        data-session-id={session.id}
        data-testid="subagent-session-row"
        type="button"
        variant="ghost"
      >
        {selecting ? (
          <CheckboxMark
            checked={checked}
            className="justify-self-center"
            disabled={behavior.locked}
          />
        ) : null}
        {/* The model column stays empty: the lane above names the model. */}
        <span
          aria-hidden="true"
          className="hidden @[560px]/request-list:block"
        />
        <span className="relative block min-w-0 pl-6">
          {/* A hairline elbow from the trunk into this row. */}
          <span
            aria-hidden="true"
            className="absolute top-[-0.375rem] left-2.5 h-[calc(50%+0.375rem)] w-3.5 rounded-bl-md border-b border-l border-border"
          />
          {last ? null : (
            <span
              aria-hidden="true"
              className="absolute top-1/2 bottom-[-0.375rem] left-2.5 border-l border-border"
            />
          )}
          <ActivitySlot
            className="grid grid-cols-[1.25rem_minmax(0,1fr)_auto_auto] items-center gap-x-3 px-2.5 py-1"
            state={calling ? "running" : "idle"}
            title={meta}
          >
            <span
              className="inline-flex justify-center text-muted-foreground"
              title={t("records.subagent")}
            >
              <Bot
                animateOnHover={false}
                aria-hidden="true"
                className="size-4"
              />
            </span>
            <span
              className="min-w-0 truncate text-sm"
              title={session.title || title}
            >
              {session.acp_call_id && (
                <Badge variant="secondary" className="mr-1">
                  {t("acpRelay.title")}
                </Badge>
              )}
              {title}
            </span>
            <span className="hidden text-xs text-muted-foreground @[720px]/request-list:flex">
              <LaneTrail firstCall={session.call_count === 1} steps={trail} />
            </span>
            {calling || !outcome ? (
              <LaneActionLabel
                action={laneAction(session)}
                calls={calls}
                elapsedMs={nowMs - since}
              />
            ) : (
              <StatusBadge
                tone={outcome === "cancelled" ? "neutral" : statusTone(outcome)}
              >
                {statusLabel(outcome)}
              </StatusBadge>
            )}
          </ActivitySlot>
        </span>
      </Button>
    </DataRow>
  );
});

/**
 * The steps before a lane's current action, one mark each, oldest first.
 * Names and how long the tools ran are on hover and for screen readers.
 */
function LaneTrail({
  firstCall,
  steps,
}: {
  firstCall: boolean;
  steps: readonly LaneStep[];
}) {
  const t = useT();
  if (steps.length === 0) {
    return firstCall ? (
      <span className="shrink-0">{t("records.laneFirstCall")}</span>
    ) : (
      <span />
    );
  }
  return (
    <span
      className="flex min-w-0 shrink-0 items-center gap-1.5"
      data-testid="lane-trail"
    >
      {steps.map((step, index) => {
        const name =
          step.kind === "tool"
            ? step.tool
            : t(
                step.kind === "reasoning"
                  ? "records.laneStepThinking"
                  : "records.laneStepAnswer",
              );
        const counted = step.count > 1 ? `${name} ×${step.count}` : name;
        const label =
          step.ranMs === null
            ? counted
            : t("records.laneStepRan", {
                step: counted,
                duration: formatDuration(step.ranMs),
              });
        return (
          <span className="inline-flex items-center gap-1.5" key={index}>
            {index > 0 ? (
              <span aria-hidden className="size-1 rounded-full bg-border" />
            ) : null}
            <span
              className="inline-flex items-center gap-0.5 text-text-secondary"
              title={label}
            >
              {step.kind === "tool" ? (
                <ToolKindIcon className="size-3.5" name={step.tool} />
              ) : step.kind === "reasoning" ? (
                <Brain
                  animateOnHover={false}
                  aria-hidden="true"
                  className="size-3.5"
                />
              ) : (
                <MessageSquare
                  animateOnHover={false}
                  aria-hidden="true"
                  className="size-3.5"
                />
              )}
              <span className="sr-only">{label}</span>
              {step.count > 1 ? (
                <span
                  aria-hidden="true"
                  className="text-micro tabular-nums text-muted-foreground"
                >
                  ×{step.count}
                </span>
              ) : null}
            </span>
          </span>
        );
      })}
    </span>
  );
}

/**
 * A lane's time in whole seconds, as minutes past one. Lanes tick once a
 * second, so tenths would only flicker.
 */
function formatLaneDuration(elapsedMs: number): string {
  const elapsed = Math.max(0, elapsedMs);
  return elapsed < 60_000
    ? `${Math.floor(elapsed / 1000)} s`
    : formatDuration(elapsed);
}

/**
 * What a lane says its conversation is doing and for how long, in whole
 * seconds. While a call runs, the label shimmers and a wait spins; the slot
 * around it holds still, so several lanes do not flicker as a whole.
 */
function LaneActionLabel({
  action,
  calls,
  elapsedMs,
}: {
  action: LaneAction;
  calls: number;
  elapsedMs: number;
}) {
  const t = useT();
  const running =
    action.kind === "waiting" ||
    action.kind === "thinking" ||
    action.kind === "writing" ||
    action.kind === "calling";
  const duration = formatLaneDuration(elapsedMs);
  const iconClass = "size-3.5 shrink-0";
  let icon: ReactNode = null;
  let label: string;
  let hint: string | undefined;
  switch (action.kind) {
    case "waiting":
      icon = (
        <LoaderCircle
          animateOnHover={false}
          aria-hidden="true"
          className={cn(iconClass, "motion-safe:animate-spin")}
        />
      );
      label = t("records.laneWaiting", { duration });
      break;
    case "thinking":
      icon = (
        <Brain
          animateOnHover={false}
          aria-hidden="true"
          className={iconClass}
        />
      );
      label = t("records.laneThinking", { duration });
      break;
    case "writing":
      icon = (
        <SquarePen
          animateOnHover={false}
          aria-hidden="true"
          className={iconClass}
        />
      );
      label = t("records.laneWriting", { duration });
      break;
    case "calling":
      icon = <ToolKindIcon className={iconClass} name={action.tool} />;
      label = action.tool
        ? t("records.laneCallingTool", { tool: action.tool, duration })
        : t("records.laneCallingAnyTool", { duration });
      break;
    case "running": {
      // The conversation view joins tool names the same way.
      const shown = action.tools.slice(0, 2);
      const names = shown.join(" · ");
      icon = <ToolKindIcon className={iconClass} name={action.tools[0]} />;
      label = t("records.laneRunningTools", {
        tools:
          action.tools.length > shown.length
            ? `${names} +${action.tools.length - shown.length}`
            : names,
        duration,
      });
      hint = t("records.laneRunningToolsHint");
      break;
    }
    case "replied":
      icon = (
        <MessageSquare
          animateOnHover={false}
          aria-hidden="true"
          className={iconClass}
        />
      );
      label = t("records.laneReplied", { duration });
      hint = t("records.laneRepliedHint");
      break;
    case "idle":
      label = t("records.laneIdle", { duration });
      hint = t("records.laneIdleHint");
      break;
  }
  if (running && calls > 1) {
    label = t("records.laneCallingMany", { count: calls, duration });
  }
  return (
    <span
      className={cn(
        "inline-flex min-w-0 items-center gap-1.5 justify-self-end text-xs whitespace-nowrap tabular-nums",
        running ? "font-medium text-primary" : "text-muted-foreground",
      )}
      data-action={action.kind}
      data-testid="lane-state"
      title={hint}
    >
      {icon}
      <span
        className={cn(
          "min-w-0 truncate",
          running && "shimmer motion-reduce:shimmer-none",
        )}
      >
        {label}
      </span>
    </span>
  );
}

function BranchBadge({ session }: { session: RequestSession }) {
  const t = useT();
  if (!session.branch_from_session_id && !session.branch_count) return null;
  return (
    <Badge variant={session.branch_from_session_id ? "accent" : "secondary"}>
      <Waypoints animateOnHover={false} aria-hidden="true" />
      {session.branch_from_session_id
        ? t("records.branch")
        : t("records.branchCount", { count: session.branch_count })}
    </Badge>
  );
}

function RelatedSessionsMenu({
  items,
  depth,
  onOpen,
}: {
  items: readonly (RequestSession | SessionBranch)[];
  /** Only the subagent menu is a tree. Branches are direct forks. */
  depth?: ReadonlyMap<string, number>;
  onOpen: (id: string) => void;
}) {
  const t = useT();
  const Icon = depth ? Bot : Waypoints;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          className="text-muted-foreground"
          data-testid={depth ? "session-subagents" : "session-branches"}
          size="xs"
          type="button"
          variant="ghost"
        >
          <Icon animateOnHover={false} aria-hidden="true" />
          {depth
            ? t("records.subagentCount", { count: items.length })
            : t("records.branchCount", { count: items.length })}
          <ChevronDown aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="start"
        aria-label={depth ? t("records.subagentList") : t("records.branchList")}
        className="max-w-[min(24rem,calc(100vw-2rem))]"
      >
        {items.map((item) => (
          <DropdownMenuItem
            data-depth={depth?.get(item.id)}
            data-session-id={item.id}
            key={item.id}
            onSelect={() => onOpen(item.id)}
            style={
              depth
                ? {
                    paddingInlineStart: `${0.5 + (depth.get(item.id) ?? 0)}rem`,
                  }
                : undefined
            }
          >
            {"status" in item && (
              <StatusDot
                label={statusLabel(item.status)}
                tone={statusTone(item.status)}
              />
            )}
            <span className="min-w-0 truncate" title={item.title}>
              {compactTitle(item.title) || t("records.untitledSession")}
            </span>
            <span className="ml-auto shrink-0 pl-3 text-micro tabular-nums text-muted-foreground">
              {"turn_count" in item
                ? t("records.turnsCount", { count: item.turn_count })
                : formatDateTime(item.started_at)}
            </span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function RecordDetail({
  serviceNames,
  services,
  record,
  session,
  turns,
  serviceName,
  auditContent,
  auditLoading,
  auditError,
  auditSettings,
  conversationCache,
  deleting,
  rawSealing,
  initialTab,
  openTab,
  newerAvailable,
  olderAvailable,
  onBack,
  onDelete,
  onDeleteSession,
  onNavigate,
  onClearDecrypted,
  onLockRaw,
  onSelectTurn,
  onRegisterRecords,
  onSetRawPassword,
  onUnlockRaw,
  onOpenSession,
  onOpenMemory,
  onReadAudit,
  sessionContext,
  branches,
  subagents,
  withSubagents,
}: {
  record: RequestRecord;
  serviceNames: Record<string, string>;
  services: RequestServiceMap;
  session: RequestSession;
  /** What the conversation sent the model call by call, from its detail. */
  sessionContext?: SessionContext;
  turns: RequestRecord[];
  serviceName: string | null;
  auditContent: AuditContent | null;
  auditLoading: boolean;
  auditError: string | null;
  auditSettings: AuditSettings | null;
  conversationCache: ConversationContentCache;
  deleting: boolean;
  rawSealing: RawSealingState | null;
  initialTab: "conversation" | "trajectory";
  /** The tab a link opened the session on, over the remembered one. */
  openTab?: DetailTab | null;
  newerAvailable: boolean;
  olderAvailable: boolean;
  onBack: () => void;
  /** Deletes the selected call with its retries. */
  onDelete: () => void;
  /** Deletes every call of the conversation. */
  onDeleteSession: () => void;
  onNavigate: (direction: -1 | 1) => void;
  onClearDecrypted: () => void;
  onLockRaw: () => void;
  onSelectTurn: (requestId: string) => void;
  onRegisterRecords: (records: Record<string, RequestRecord>) => void;
  /** Sets up the raw password, for parts kept out while there was none. */
  onSetRawPassword: () => void;
  onUnlockRaw: () => void;
  /** Opens a related conversation, even one outside the current page. */
  onOpenSession: (sessionId: string) => void;
  /** Opens a memory a call wrote in the memory tab. */
  onOpenMemory?: (focus: MemoryFocus) => void;
  /** Reads a call's captured bodies for a copy or export that needs them. */
  onReadAudit: (requestId: string) => Promise<AuditContent>;
  /**
   * The conversations this one started as subagents, theirs included, each
   * right after the one that started it.
   */
  subagents?: readonly RequestSession[];
  branches?: readonly SessionBranch[];
  /** This conversation together with every subagent under it. */
  withSubagents?: SessionTotals;
}) {
  const t = useT();
  const copyFeedback = useCopyFeedback();
  const [bundleSize, setBundleSize] = useState<number | null>(null);
  // The tab the operator reads conversations in is a habit, not a property
  // of one session, so it is remembered across sessions and page visits.
  const [rememberedTab, setRememberedTab] = useWorkspaceSnapshot<DetailTab>(
    "request-detail-tab",
    initialTab,
    "desktop",
  );
  const discovery = isModelDiscoveryProtocol(session.input_protocol);
  const defaultTab: DetailTab =
    rememberedTab === "conversation" && discovery
      ? "trajectory"
      : rememberedTab;
  const [detailTab, setDetailTabState] = useState<DetailTab>(
    openTab ?? defaultTab,
  );
  const setDetailTab = (tab: DetailTab) => {
    setDetailTabState(tab);
    if (tab === "conversation" || tab === "trajectory") setRememberedTab(tab);
  };
  const [outlineOpen, setOutlineOpen] = useWorkspaceSnapshot(
    "request-conversation-outline",
    true,
    "desktop",
  );
  // The memory tab shows once a plugin that loads blocks takes part in the
  // session, or a plugin's interface adds to it.
  const [pluginsInSession, setPluginsInSession] = useState(false);
  const sessionSections = usePluginSlot("session.section");
  const memoryAvailable = pluginsInSession || sessionSections.length > 0;
  const pluginTabs = usePluginSlot("request.tab");
  useEffect(() => {
    if (discovery) {
      setPluginsInSession(false);
      return;
    }
    let current = true;
    getSessionPlugins(session.id)
      .then((plugins) => {
        if (current) setPluginsInSession(plugins.length > 0);
      })
      .catch(() => {
        if (current) setPluginsInSession(false);
      });
    return () => {
      current = false;
    };
  }, [discovery, session.id]);
  const [childrenByRoot, setChildrenByRoot] = useState<
    Record<string, RequestRecord[]>
  >({});
  // Running calls keep their records, so the whole conversation waits.
  const sessionLive =
    sessionRunning(session) || turns.some((turn) => turn.status === "pending");
  const isChild = record.parent_request_id !== null;
  const requestPart = auditContent?.request_body ?? null;
  const responsePart = auditContent?.response_content ?? null;
  const upstreamRequestPart = auditContent?.upstream_request_body ?? null;
  const upstreamResponsePart = auditContent?.upstream_response_content ?? null;

  useEffect(() => {
    setDetailTabState(openTab ?? defaultTab);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.id]);

  // The content tab lays out every captured body of the open call.
  useAuditDemand(detailTab === "content");

  // One request per root that retried, so this must not re-run on a new `turns`
  // array alone: a conversation with 95 turns would refire a burst of calls
  // every time the detail reloaded. Pin the roots until the set or one of their
  // attempt counts actually changes.
  const rootsWithChildren = useMemo(
    () => turns.filter((turn) => turn.child_count > 0),
    [turns],
  );
  const childRootsKey = rootsWithChildren
    .map((turn) => `${turn.id}:${turn.child_count}`)
    .join(",");
  const childRoots = useMemo(() => rootsWithChildren, [childRootsKey]);

  useEffect(() => {
    if (childRoots.length === 0) {
      setChildrenByRoot((current) =>
        Object.keys(current).length === 0 ? current : {},
      );
      return;
    }
    let cancelled = false;
    void Promise.all(
      childRoots.map(async (turn) => {
        const page = await listRequestRecordChildren(turn.id);
        return [turn.id, page.items] as const;
      }),
    )
      .then((entries) => {
        if (cancelled) return;
        setChildrenByRoot(Object.fromEntries(entries));
        const registered: Record<string, RequestRecord> = {};
        for (const [, items] of entries) {
          for (const child of items) registered[child.id] = child;
        }
        if (Object.keys(registered).length > 0) onRegisterRecords(registered);
      })
      .catch(() => {
        if (!cancelled) setChildrenByRoot({});
      });
    return () => {
      cancelled = true;
    };
  }, [childRoots]);

  // Failures and tokens across the whole conversation, retries included,
  // for the one-line summary under the title.
  const everyRecord = useMemo(
    () => [...turns, ...Object.values(childrenByRoot).flat()],
    [turns, childrenByRoot],
  );
  // A failure means what it means in the usage figures and the tray; a policy
  // block is its own outcome, as on each call's badge. Unlike those figures,
  // retried attempts count here, because they explain the conversation.
  const failedCalls = everyRecord.filter(
    (item) => displayRequestStatus(item.status, item.http_status) === "failed",
  ).length;
  const blockedCalls = everyRecord.filter(
    (item) => item.status === "blocked",
  ).length;
  const sessionTokens = everyRecord.reduce<{
    input: number;
    output: number;
  } | null>((sum, item) => {
    if (!item.usage) return sum;
    return {
      input: (sum?.input ?? 0) + item.usage.input_tokens,
      output: (sum?.output ?? 0) + item.usage.output_tokens,
    };
  }, null);

  // A subagent of a subagent sits one step in from the one that started it,
  // which the list puts right before it.
  const subagentDepth = useMemo(() => {
    const depth = new Map<string, number>();
    for (const subagent of subagents ?? []) {
      const parent = depth.get(subagent.parent_session_id ?? "");
      depth.set(subagent.id, parent == null ? 0 : parent + 1);
    }
    return depth;
  }, [subagents]);

  const exportEnvironment = useExportEnvironment(auditSettings);
  // The same diagnosis context for copy and export: a record alone cannot
  // show the session failures or settings that explain it.
  const bundleContext = {
    serviceLabel: serviceName,
    session,
    turns,
    childrenByRoot,
    serviceNames,
    environment: exportEnvironment,
  };

  // A bundle carries the call's HTTP envelope and bodies whichever tab is
  // open, so it reads them itself when no view has. A failed read still
  // yields the metadata.
  const readBundleContent = (): Promise<AuditContent | null> =>
    onReadAudit(record.id).catch(() => {
      notify.error(t("records.auditContentFailed"));
      return null;
    });

  const copyBundle = (includeBodies: boolean) => {
    const build = (content: AuditContent | null) => {
      const bundle = buildRecordBundle(record, content, {
        ...bundleContext,
        includeBodies,
      });
      setBundleSize(includeBodies ? bundle.length : null);
      return bundle;
    };
    copyFeedback.copy(
      includeBodies ? "bundle" : "bundle-meta",
      auditContent !== null
        ? build(auditContent)
        : readBundleContent().then(build),
    );
  };

  const copySkillDiagnostic = () => {
    copyFeedback.copy(
      "skill-diagnostic",
      buildSkillDiagnostic({
        session,
        selectedRequestId: record.id,
        turns,
        childrenByRoot,
        serviceNames,
      }),
    );
  };

  const exportBundle = (format: BundleFormat) => {
    const filename = bundleFilename(record.id, format);
    void (
      auditContent !== null
        ? Promise.resolve(auditContent)
        : readBundleContent()
    )
      .then((content) =>
        saveTextFile(
          filename,
          buildRecordBundle(record, content, {
            ...bundleContext,
            includeBodies: true,
            format,
          }),
        ),
      )
      .then((path) => {
        if (path) notify.success(t("records.exported", { path }));
      })
      .catch(() => {
        notify.error(t("records.exportFailed"));
      });
  };

  const clientHost = session.client_host ?? record.client_host;
  const sourceId = session.branch_from_session_id;
  // A session may include both delegated and ordinary requests.
  const acpCall = record.acp_call_id;

  return (
    <section
      aria-labelledby="request-detail-heading"
      className="@container/detail flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
    >
      <PageHeader
        back={{ label: t("records.live"), onClick: onBack }}
        className="mb-0 flex-wrap gap-x-4 gap-y-2"
        titleGroupClassName="flex-1 basis-64"
        title={
          isModelDiscoveryProtocol(session.input_protocol)
            ? t("records.fetchModels")
            : compactTitle(session.title) || t("records.untitledSession")
        }
        titleId="request-detail-heading"
        titlePrefix={
          <ClientTypeIcon
            clientHost={clientHost}
            clientType={record.client_type ?? session.client_type}
          />
        }
        overline={
          <span className="flex min-w-0 flex-wrap items-center gap-1.5">
            <StatusBadge
              className="shrink-0"
              data-testid="record-status"
              tone={statusTone(session.status)}
            >
              {statusLabel(session.status)}
              {session.status === "pending" ? (
                <span className="ml-1.5 tabular-nums">
                  <SessionDuration session={session} />
                </span>
              ) : null}
            </StatusBadge>
            {clientHost ? <ClientHostPill clientHost={clientHost} /> : null}
            {acpCall && <ACPCallLink id={acpCall} />}
            {sourceId && (
              <Button
                className="text-muted-foreground"
                data-testid="branch-source"
                onClick={() => onOpenSession(sourceId)}
                size="xs"
                type="button"
                variant="ghost"
              >
                <Waypoints animateOnHover={false} aria-hidden="true" />
                {t("records.branchSource")}
              </Button>
            )}
            {branches && branches.length > 0 ? (
              <RelatedSessionsMenu items={branches} onOpen={onOpenSession} />
            ) : null}
            {subagents && subagents.length > 0 ? (
              <RelatedSessionsMenu
                items={subagents}
                depth={subagentDepth}
                onOpen={onOpenSession}
              />
            ) : null}
            {session.parent_session_id ? (
              <Button
                className="text-muted-foreground"
                data-testid="parent-session"
                onClick={() => {
                  if (session.parent_session_id) {
                    onOpenSession(session.parent_session_id);
                  }
                }}
                size="xs"
                title={t("records.parentConversationHint")}
                type="button"
                variant="ghost"
              >
                <ArrowUp animateOnHover={false} aria-hidden="true" />
                {t("records.parentConversation")}
              </Button>
            ) : null}
          </span>
        }
        titleSuffix={
          <>
            <span aria-hidden="true" className="text-border">
              ·
            </span>
            <RequestServiceLabel
              className="max-w-64 text-xs"
              labelClassName="sr-only"
              service={requestServiceIdentity(record, services)}
            />
            {!discovery && session.requested_model ? (
              <>
                <span aria-hidden="true" className="text-border">
                  ·
                </span>
                <ModelLabel
                  className="max-w-56 text-xs"
                  model={session.requested_model}
                  reasoningEffort={session.reasoning_effort}
                  reasoningUpdate={session.reasoning_effort_update}
                  redirectedTo={session.model_redirect?.to}
                />
              </>
            ) : null}
            {!discovery ? (
              <SessionMetadataChips
                refreshKey={`${session.call_count}:${session.status}`}
                sessionId={session.id}
              />
            ) : null}
          </>
        }
        actionsClassName="flex-wrap justify-end gap-1.5"
        actions={
          <>
            {copyFeedback.activeKey !== null &&
            MENU_COPY_KEYS.has(copyFeedback.activeKey) ? (
              <span className="text-micro text-muted-foreground" role="status">
                {copyButtonLabel(copyFeedback, copyFeedback.activeKey)}
              </span>
            ) : null}
            <IconButton
              data-testid="newer-session"
              disabled={!newerAvailable}
              label={t("records.newerSession")}
              onClick={() => onNavigate(-1)}
              type="button"
            >
              <ChevronUp aria-hidden="true" />
            </IconButton>
            <IconButton
              data-testid="older-session"
              disabled={!olderAvailable}
              label={t("records.olderSession")}
              onClick={() => onNavigate(1)}
              type="button"
            >
              <ChevronDown aria-hidden="true" />
            </IconButton>
            <div className="inline-flex">
              <Button
                className="rounded-r-none"
                onClick={() => copyBundle(true)}
                size="sm"
                type="button"
                variant="outline"
              >
                <Copy aria-hidden="true" />
                {copyButtonLabel(
                  copyFeedback,
                  "bundle",
                  t("records.copyAll"),
                  bundleSize !== null
                    ? t("records.copiedBytes", {
                        size: formatBytes(bundleSize),
                      })
                    : t("common.copied"),
                )}
              </Button>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    aria-label={t("records.copyExportOptions")}
                    className="-ml-px rounded-l-none px-1.5"
                    size="sm"
                    type="button"
                    variant="outline"
                  >
                    <ChevronDown aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem onSelect={() => copyBundle(false)}>
                    <Copy aria-hidden="true" />
                    {copyButtonLabel(
                      copyFeedback,
                      "bundle-meta",
                      t("records.copyMetaHttp"),
                    )}
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onSelect={() => exportBundle("markdown")}>
                    {t("records.exportMarkdown")}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => exportBundle("txt")}>
                    {t("records.exportTxt")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  aria-label={t("records.moreActions")}
                  data-testid="record-more-actions"
                  size="icon-sm"
                  type="button"
                  variant="outline"
                >
                  <Ellipsis aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  data-testid="copy-skill-diagnostic"
                  onSelect={copySkillDiagnostic}
                  title={t("records.copySkillDiagnosticHint")}
                >
                  <Copy aria-hidden="true" />
                  {copyButtonLabel(
                    copyFeedback,
                    "skill-diagnostic",
                    t("records.copySkillDiagnostic"),
                  )}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() => copyFeedback.copy("session-id", session.id)}
                >
                  <Copy aria-hidden="true" />
                  {copyButtonLabel(
                    copyFeedback,
                    "session-id",
                    t("records.copySessionId"),
                  )}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  disabled={deleting || record.status === "pending"}
                  onSelect={onDelete}
                  variant="destructive"
                >
                  <Trash2 aria-hidden="true" />
                  {record.status === "pending"
                    ? t("records.deletePending")
                    : deleting
                      ? t("records.deleting")
                      : t("records.deleteCall")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  data-testid="delete-session"
                  disabled={deleting || sessionLive}
                  onSelect={onDeleteSession}
                  variant="destructive"
                >
                  <Trash2 aria-hidden="true" />
                  {sessionLive
                    ? t("records.sessionRunningDelete")
                    : t("records.deleteSession")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        }
      />

      <Tabs
        className="flex min-h-0 min-w-0 flex-1 flex-col gap-0"
        onValueChange={(value) => {
          if (
            DETAIL_TABS.includes(value as DetailTab) ||
            pluginTabs.some((entry) => `plugin:${entry.id}` === value)
          ) {
            setDetailTab(value as DetailTab);
          }
        }}
        // A session no plugin loads for has no memory tab to stay on.
        value={
          (detailTab === "memory" && !memoryAvailable) ||
          (detailTab.startsWith("plugin:") &&
            !pluginTabs.some((entry) => `plugin:${entry.id}` === detailTab))
            ? "trajectory"
            : detailTab
        }
      >
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b py-1.5">
          <TabsList aria-label={t("records.sections")} className="h-8">
            {!discovery && (
              <TabsTrigger
                onClick={() => setDetailTab("conversation")}
                value="conversation"
              >
                {t("conversation.tab")}
              </TabsTrigger>
            )}
            {!discovery && (
              <TabsTrigger
                onClick={() => setDetailTab("context")}
                value="context"
              >
                {t("sessionContext.tab")}
              </TabsTrigger>
            )}
            <TabsTrigger
              onClick={() => setDetailTab("trajectory")}
              value="trajectory"
            >
              {t("records.tabTrajectory")}
            </TabsTrigger>
            <TabsTrigger
              onClick={() => setDetailTab("content")}
              value="content"
            >
              {t("records.tabContent")}
            </TabsTrigger>
            {!discovery && memoryAvailable ? (
              <TabsTrigger
                value="memory"
                onClick={() => setDetailTab("memory")}
              >
                {t("sessionMemory.tab")}
              </TabsTrigger>
            ) : null}
            {!discovery && (
              <TabsTrigger
                value="binding"
                onClick={() => setDetailTab("binding")}
              >
                {t("binding.tab")}
              </TabsTrigger>
            )}
            <TabsTrigger onClick={() => setDetailTab("audit")} value="audit">
              {t("records.tabAudit")}
            </TabsTrigger>
            {pluginTabs.map((entry) => (
              <TabsTrigger
                key={entry.id}
                onClick={() => setDetailTab(`plugin:${entry.id}`)}
                value={`plugin:${entry.id}`}
              >
                {entry.title ?? entry.pluginName}
              </TabsTrigger>
            ))}
          </TabsList>
          <dl
            data-testid="session-performance"
            className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-micro text-muted-foreground [&>div+div]:before:mr-2 [&>div+div]:before:text-border [&>div+div]:before:content-['·']"
          >
            {detailTab === "conversation" ? (
              <div className="flex items-center">
                <dt className="sr-only">{t("conversation.outline")}</dt>
                <dd>
                  <Button
                    aria-pressed={outlineOpen}
                    className={cn(
                      "h-6 px-1.5 text-micro text-muted-foreground",
                      outlineOpen && "bg-accent text-accent-foreground",
                    )}
                    data-testid="conversation-outline-toggle"
                    onClick={() => setOutlineOpen((current) => !current)}
                    size="xs"
                    type="button"
                    variant="ghost"
                  >
                    {t("conversation.outline")}
                  </Button>
                </dd>
              </div>
            ) : null}
            {discovery ? (
              <div className="flex items-center gap-1.5">
                <dt>{t("records.duration")}</dt>
                <dd className="font-medium tabular-nums text-foreground">
                  <SessionDuration session={session} />
                </dd>
              </div>
            ) : null}
            <div className="flex items-center">
              <dt className="sr-only">{t("records.turns")}</dt>
              <dd className="tabular-nums text-foreground">
                {t("records.turnsCount", { count: session.turn_count })}
              </dd>
            </div>
            <div className="flex items-center">
              <dt className="sr-only">{t("records.calls")}</dt>
              <dd className="tabular-nums text-foreground">
                {t("conversation.calls", { count: session.call_count })}
              </dd>
            </div>
            {failedCalls > 0 ? (
              <div className="flex items-center">
                <dt className="sr-only">{t("status.failed")}</dt>
                <dd
                  className="tabular-nums text-danger-foreground"
                  data-testid="session-failed-calls"
                >
                  {t("conversation.failures", { count: failedCalls })}
                </dd>
              </div>
            ) : null}
            {blockedCalls > 0 ? (
              <div className="flex items-center">
                <dt className="sr-only">{t("status.blocked")}</dt>
                <dd
                  className="tabular-nums text-blocked-foreground"
                  data-testid="session-blocked-calls"
                >
                  {t("conversation.blocked", { count: blockedCalls })}
                </dd>
              </div>
            ) : null}
            {sessionTokens ? (
              <div className="flex items-center">
                <dt className="sr-only">{t("records.totalTokens")}</dt>
                <dd
                  className="tabular-nums text-foreground"
                  title={`${t("records.inputTokens")} ${sessionTokens.input.toLocaleString()} · ${t("records.outputTokens")} ${sessionTokens.output.toLocaleString()}`}
                >
                  {t("conversation.tokens", {
                    input: formatCompactNumber(sessionTokens.input),
                    output: formatCompactNumber(sessionTokens.output),
                  })}
                </dd>
              </div>
            ) : null}
            {withSubagents ? (
              <div
                className="flex items-center gap-1.5"
                data-testid="session-with-subagents"
                title={`${t("records.subagentCount", { count: subagents?.length ?? 0 })} · ${t("records.inputTokens")} ${withSubagents.input_tokens.toLocaleString()} · ${t("records.outputTokens")} ${withSubagents.output_tokens.toLocaleString()}`}
              >
                <dt>{t("conversation.withSubagents")}</dt>
                <dd className="tabular-nums text-foreground">
                  {t("conversation.calls", {
                    count: withSubagents.call_count,
                  })}
                  {" · "}
                  {t("conversation.tokens", {
                    input: formatCompactNumber(withSubagents.input_tokens),
                    output: formatCompactNumber(withSubagents.output_tokens),
                  })}
                </dd>
              </div>
            ) : null}
            {!discovery ? (
              <>
                <div className="flex items-center gap-1.5">
                  <dt>{t("records.modelDuration")}</dt>
                  <dd className="tabular-nums text-foreground">
                    <SessionDuration session={session} />
                  </dd>
                </div>
                <div
                  className="flex items-center gap-1.5"
                  title={t("records.toolDurationHint")}
                >
                  <dt>{t("records.toolDuration")}</dt>
                  <dd className="tabular-nums text-foreground">
                    {session.tool_duration_ms == null
                      ? "\u2014"
                      : `\u2248 ${formatDuration(session.tool_duration_ms)}`}
                  </dd>
                </div>
                <div
                  className="flex items-center gap-1.5"
                  title={t("records.averageTTFT")}
                >
                  <dt>{t("records.ttft")}</dt>
                  <dd className="tabular-nums text-foreground">
                    {session.average_ttft_ms == null
                      ? "\u2014"
                      : formatDuration(session.average_ttft_ms)}
                  </dd>
                </div>
                <div className="flex items-center gap-1">
                  <dt className="sr-only">{t("records.outputSpeed")}</dt>
                  <dd className="tabular-nums text-foreground">
                    {session.output_tokens_per_second == null
                      ? "\u2014 tok/s"
                      : `${session.output_tokens_per_second.toFixed(1)} tok/s`}
                  </dd>
                  <HelpPopover label={t("records.performanceStats")}>
                    <div className="space-y-2">
                      <p>{t("records.modelDurationHint")}</p>
                      <p>{t("records.toolDurationHint")}</p>
                      <p>{t("records.averageTTFTHint")}</p>
                      <p>{t("records.outputSpeedHint")}</p>
                      <p>{t("records.performanceMissingHint")}</p>
                    </div>
                  </HelpPopover>
                </div>
              </>
            ) : null}
          </dl>
        </div>

        <TabsContent
          className="mt-0 flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
          value="binding"
        >
          <SessionChannelBindings
            key={session.id}
            sessionId={session.id}
            serviceNames={serviceNames}
            onSelectRequest={(id) => {
              onSelectTurn(id);
              setDetailTab("trajectory");
            }}
          />
        </TabsContent>

        {pluginTabs.map((entry) => (
          <TabsContent
            className="mt-0 min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain py-3"
            data-tab-scroller
            key={entry.id}
            value={`plugin:${entry.id}`}
          >
            {detailTab === `plugin:${entry.id}` ? (
              <PluginSlotView
                context={{ session: session.id, request: record.id }}
                entry={entry}
              />
            ) : null}
          </TabsContent>
        ))}

        {!discovery && memoryAvailable ? (
          <TabsContent
            className="mt-0 flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
            value="memory"
          >
            <SessionMemory
              key={session.id}
              onSelectRequest={(id) => {
                onSelectTurn(id);
                setDetailTab("trajectory");
              }}
              records={turns}
              refreshKey={`${session.call_count}:${session.status}`}
              sessionId={session.id}
            />
          </TabsContent>
        ) : null}

        {!discovery && (
          <TabsContent
            className="mt-0 flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
            value="conversation"
          >
            <RequestConversation
              auditContent={auditContent}
              auditError={auditError}
              auditLoading={auditLoading}
              childrenByRoot={childrenByRoot}
              contentCache={conversationCache}
              context={sessionContext}
              copyFeedback={copyFeedback}
              onOpenMemory={onOpenMemory}
              onSelectRequest={onSelectTurn}
              onUnlockRaw={onUnlockRaw}
              outlineOpen={outlineOpen}
              rawSealing={rawSealing}
              selectedRequestId={record.id}
              services={services}
              session={session}
              turns={turns}
            />
          </TabsContent>
        )}

        {!discovery && (
          <TabsContent
            className="mt-0 flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
            value="context"
          >
            <RequestContext
              context={sessionContext}
              onOpenCall={(id) => {
                onSelectTurn(id);
                setDetailTab("conversation");
              }}
              onSelectRequest={onSelectTurn}
              selectedRequestId={record.id}
              session={session}
              turns={turns}
            />
          </TabsContent>
        )}

        <TabsContent
          className="mt-0 flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
          value="trajectory"
        >
          <RequestTrajectory
            auditContent={auditContent}
            auditError={auditError}
            auditLoading={auditLoading}
            childrenByRoot={childrenByRoot}
            copyFeedback={copyFeedback}
            onSelectRequest={onSelectTurn}
            onUnlockRaw={onUnlockRaw}
            selectedRequestId={record.id}
            services={services}
            turns={turns}
          />
        </TabsContent>

        <TabsContent
          className="min-h-0 min-w-0 flex-1 space-y-3 overflow-auto overscroll-contain py-4 [scrollbar-gutter:stable]"
          value="content"
        >
          {auditError ? (
            <p className="text-xs text-danger-foreground" role="alert">
              {auditError}
            </p>
          ) : null}
          {auditLoading ? (
            <p className="text-xs text-muted-foreground" role="status">
              {t("records.decrypting")}
            </p>
          ) : auditContent ? (
            <>
              {rawSealing?.unlocked ? (
                <FormMessage
                  className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5"
                  data-slot="raw-unlocked"
                  tone="notice"
                >
                  <span className="min-w-0">
                    {unlockEndText(rawSealing, "unlocked")}
                  </span>
                  <Button
                    onClick={onLockRaw}
                    size="xs"
                    type="button"
                    variant="outline"
                  >
                    {t("rawSealing.lock")}
                  </Button>
                </FormMessage>
              ) : null}
              {rawPasswordMissing(rawSealing) &&
              Object.values(auditContent.withheld).some(
                (part) => part?.reason === "raw_not_kept",
              ) ? (
                // Capture is on without a raw password, so raw parts are
                // still dropped; point at the setup without blocking.
                <FormMessage
                  className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5"
                  data-slot="raw-not-kept"
                  tone="notice"
                >
                  <span className="min-w-0">{t("rawSealing.notKeptHint")}</span>
                  <Button
                    onClick={onSetRawPassword}
                    size="xs"
                    type="button"
                    variant="outline"
                  >
                    {t("rawSealing.setupAction")}
                  </Button>
                </FormMessage>
              ) : null}
              {!isChild ? (
                <>
                  <HTTPMetaSection
                    copyFeedback={copyFeedback}
                    meta={auditContent.http_meta}
                    title={t("records.clientHttp")}
                  />
                  <AuditPartSection
                    copyFeedback={copyFeedback}
                    onUnlock={onUnlockRaw}
                    part={requestPart}
                    protocol={record.input_protocol}
                    fileName={`astrlink-${record.id}-request-body`}
                    sectionKey="request-body"
                    title={t("records.clientBody")}
                    withheld={auditContent.withheld.request_body}
                  />
                  <AuditPartSection
                    copyFeedback={copyFeedback}
                    onUnlock={onUnlockRaw}
                    part={responsePart}
                    protocol={record.input_protocol}
                    fileName={`astrlink-${record.id}-response-content`}
                    sectionKey="response-content"
                    title={t("records.clientResponseContent")}
                    withheld={auditContent.withheld.response_content}
                  />
                </>
              ) : null}
              <HTTPMetaSection
                copyFeedback={copyFeedback}
                copyKey="upstream-http-meta"
                meta={auditContent.upstream_http_meta}
                title={t("records.upstreamHttp")}
              />
              <AuditPartSection
                copyFeedback={copyFeedback}
                onUnlock={onUnlockRaw}
                part={upstreamRequestPart}
                protocol={record.input_protocol}
                fileName={`astrlink-${record.id}-upstream-request-body`}
                sectionKey="upstream-request-body"
                title={t("records.upstreamBody")}
                withheld={auditContent.withheld.upstream_request_body}
              />
              <AuditPartSection
                copyFeedback={copyFeedback}
                onUnlock={onUnlockRaw}
                part={upstreamResponsePart}
                protocol={record.input_protocol}
                fileName={`astrlink-${record.id}-upstream-response-content`}
                sectionKey="upstream-response-content"
                title={t("records.upstreamResponseContent")}
                withheld={auditContent.withheld.upstream_response_content}
              />
            </>
          ) : (
            <p className="text-xs text-muted-foreground">
              {t("records.noDecrypted")}
            </p>
          )}
          <div className="flex items-center justify-between gap-3 rounded-lg bg-muted px-3 py-2 text-xs text-muted-foreground">
            <span>{t("records.decryptMemoryOnly")}</span>
            <Button onClick={onClearDecrypted} type="button" variant="outline">
              {t("records.clearDecrypted")}
            </Button>
          </div>
        </TabsContent>

        <TabsContent
          className="min-h-0 min-w-0 flex-1 overflow-auto overscroll-contain py-4 [scrollbar-gutter:stable]"
          value="audit"
        >
          <RequestPrivacyAudit
            auditContent={auditContent}
            auditError={auditError}
            auditLoading={auditLoading}
            onSelectCall={onSelectTurn}
            selectedRequestId={record.id}
            turns={turns}
          />
        </TabsContent>
      </Tabs>
    </section>
  );
}

function RecordSkeleton() {
  const t = i18n.t.bind(i18n);
  return (
    <div aria-label={t("records.loading")} className="grid gap-2 p-3">
      {Array.from({ length: 6 }, (_, index) => (
        <div
          className="grid animate-pulse gap-2 rounded-md border p-3"
          key={index}
        >
          <span className="h-3 w-2/3 rounded bg-muted" />
          <span className="h-2 w-1/2 rounded bg-muted" />
        </div>
      ))}
    </div>
  );
}

type PurgeDraft = {
  before: string;
  preset?: number;
  customDays?: string;
};

// Resolve once when chosen so polling and confirmation keep the displayed minute.
function purgeDaysAgo(days: number): string {
  if (!Number.isSafeInteger(days) || days < 1) return "";
  const date = new Date();
  date.setDate(date.getDate() - days);
  if (!Number.isFinite(date.getTime()) || date.getFullYear() < 1) return "";
  return `${localDayKey(date).padStart(10, "0")}T${date.toTimeString().slice(0, 5)}`;
}

function PurgeDialog({
  busy,
  draft,
  onChange,
  onCancel,
  onSubmit,
}: {
  busy: boolean;
  draft: PurgeDraft;
  onChange: (value: PurgeDraft) => void;
  onCancel: () => void;
  onSubmit: (before: string) => void;
}) {
  const t = useT();
  const cutoff = new Date(draft.before);
  const invalidDays = !!draft.customDays && !draft.before;
  return (
    <Dialog open onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("records.purgeBeforeOption")}</DialogTitle>
          <DialogDescription>{t("records.purgeBeforeHint")}</DialogDescription>
        </DialogHeader>
        <div className="grid grid-cols-3 items-center gap-2 sm:grid-cols-[repeat(3,1fr)_1.6fr]">
          {[30, 60, 180].map((days) => (
            <Button
              aria-pressed={draft.preset === days}
              disabled={busy}
              key={days}
              onClick={() =>
                onChange({ before: purgeDaysAgo(days), preset: days })
              }
              type="button"
              variant={draft.preset === days ? "default" : "outline"}
            >
              {t("common.daysAgo", { count: days })}
            </Button>
          ))}
          <Label className="col-span-3 min-w-0 whitespace-nowrap sm:col-span-1">
            <Input
              aria-invalid={invalidDays}
              aria-label={t("records.purgeCustomDays")}
              disabled={busy}
              inputMode="numeric"
              onChange={(event) => {
                const customDays = event.currentTarget.value;
                const before = /^\d+$/.test(customDays)
                  ? purgeDaysAgo(Number(customDays))
                  : "";
                onChange({ before, customDays });
              }}
              placeholder={t("usageRange.custom")}
              value={draft.customDays ?? ""}
            />
            {t("records.purgeDaysAgoUnit")}
          </Label>
        </div>
        {invalidDays ? (
          <FormMessage tone="error">
            {t("records.purgeInvalidDays")}
          </FormMessage>
        ) : null}
        <Field label={t("records.purgeCutoff")}>
          <Input
            disabled={busy}
            onChange={(event) =>
              onChange({ before: event.currentTarget.value })
            }
            type="datetime-local"
            value={draft.before}
          />
        </Field>
        <DialogFooter>
          <Button
            variant="outline"
            disabled={busy}
            onClick={onCancel}
            type="button"
          >
            {t("common.cancel")}
          </Button>
          <Button
            disabled={busy || !Number.isFinite(cutoff.getTime())}
            onClick={() => onSubmit(cutoff.toISOString())}
            type="button"
          >
            {busy ? t("records.purging") : t("records.runPurge")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function confirmMessage(pending: PendingConfirm): string {
  if (pending.kind === "audit-risk") {
    return i18n.t("records.enableCaptureBody");
  }
  if (pending.kind === "delete") {
    return i18n.t("records.deleteBody");
  }
  if (pending.kind === "delete-sessions") {
    const calls = i18n.t("records.callCount", { count: pending.calls });
    return pending.subagents > 0
      ? i18n.t("records.deleteSessionsWithSubagentsBody", {
          calls,
          subagents: i18n.t("records.subagentCount", {
            count: pending.subagents,
          }),
        })
      : i18n.t("records.deleteSessionsBody", { calls });
  }
  if (pending.kind === "purge-all") {
    return i18n.t("records.purgeAllBody");
  }
  return i18n.t("records.purgeBeforeBody", {
    time: formatDateTime(pending.before),
  });
}

function diffSettings(
  baseline: AuditSettings,
  draft: AuditSettings,
): AuditSettingsPatch {
  const patch: AuditSettingsPatch = {};
  (Object.keys(baseline) as Array<keyof AuditSettings>).forEach((key) => {
    if (baseline[key] !== draft[key]) {
      Object.assign(patch, { [key]: draft[key] });
    }
  });
  return patch;
}

function serviceLabel(
  serviceId: string | null,
  services: RoutableService[],
): string | null {
  if (!serviceId) return null;
  return services.find((service) => service.id === serviceId)?.name ?? null;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function messageOf(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

function isControlTransportError(error: unknown): boolean {
  const message = error instanceof Error ? error.message : String(error ?? "");
  return /error sending request|timed out|timeout|connection reset|connection refused|connection closed/i.test(
    message,
  );
}

// Each purge request finishes whole or changes nothing, so a missing answer
// never leaves part of one deleted.
function unansweredPurgeMessage(error: unknown): string | null {
  if (error instanceof Error && error.message === PURGE_STILL_RUNNING) {
    return i18n.t("records.purgeStillRunning");
  }
  if (isControlTransportError(error)) return i18n.t("records.purgeNoAnswer");
  return null;
}

function listErrorMessage(error: unknown): string {
  if (isControlTransportError(error)) {
    return i18n.t("records.controlUnavailable");
  }
  return messageOf(error, i18n.t("records.readFailed"));
}
