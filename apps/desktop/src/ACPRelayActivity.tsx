import { RoleReceipt } from "./ACPRoles";
import { useEffect, useState, type ReactNode } from "react";
import { getRelayHistory, getRelayDetail } from "./bridge";
import { i18n, useT } from "./i18n";
import {
  callerId,
  directoryName,
  elapsedSeconds,
  isActive,
  pendingPermissions,
  type RelayCallDetail,
  type RelayHistoryPage,
  type RelayAction,
  type RelayPermission,
  type RelayStatus,
  type RelayStep,
  type RelayTurn,
} from "./acp-relay-model";
import {
  Dialog,
  DialogTrigger,
  DialogContent,
  DialogTitle,
} from "@/components/ui/dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Trace,
  TraceDescription,
  TraceCollapsible,
  TraceCollapsibleTrigger,
  TraceCollapsibleContent,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace";
import { ClientMark } from "@/components/ClientMark";
import { DataRow } from "@/components/DataRow";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { Panel, PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import { PaginationControls } from "@/components/PaginatedList";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot } from "@/components/StatusDot";
import {
  ArrowLeft,
  ArrowRight,
  Boxes,
  ChevronRight,
  CircleCheck,
  LoaderCircle,
  MessageSquare,
  X,
} from "@/components/icons";
import { cn } from "@/lib/utils";

type Translate = ReturnType<typeof useT>;

export type ActivityFilter = "all" | "permission" | "running" | "failed";

export const stateTones = {
  running: "neutral",
  permission: "pending",
  completed: "positive",
  failed: "negative",
  cancelled: "neutral",
} as const;

export function formatDuration(seconds: number, t: Translate) {
  if (seconds < 60) return t("acpRelay.duration.s", { s: seconds });
  if (seconds < 3600)
    return t("acpRelay.duration.ms", {
      m: Math.floor(seconds / 60),
      s: String(seconds % 60).padStart(2, "0"),
    });
  return t("acpRelay.duration.hm", {
    h: Math.floor(seconds / 3600),
    m: Math.floor((seconds % 3600) / 60),
  });
}

export function formatAgo(from: string, t: Translate) {
  return t("acpRelay.duration.ago", {
    duration: formatDuration(elapsedSeconds(from), t),
  });
}

function turnState(turn: RelayTurn, t: Translate) {
  if (turn.permission?.caller) return t("acpRelay.activity.callerReview");
  if (turn.state === "permission" && !turn.permission?.options.length)
    return t("acpRelay.activity.waitingInClient");
  return t(`acpRelay.states.${turn.state}`);
}

export function RecentCall({
  turn,
  onOpen,
}: {
  turn: RelayTurn;
  onOpen: (turn: string) => void;
}) {
  const t = useT();
  return (
    <Button
      type="button"
      variant="outline"
      className="h-10 w-full justify-start gap-3 text-left"
      data-slot="acp-recent-call"
      onClick={() => onOpen(turn.id)}
    >
      <span className="shrink-0 text-text-secondary">
        {t("acpRelay.activity.latest")}
      </span>
      <span className="max-w-[40%] truncate">{`${callSource(turn)} → ${callTarget(turn)}`}</span>
      <span className="min-w-0 flex-1 truncate font-normal text-text-secondary">
        {turn.task}
      </span>
      <span className="hidden shrink-0 font-normal text-text-secondary @[640px]:inline">
        {formatAgo(turn.started, t)}
      </span>
      <StatusBadge tone={stateTones[turn.state]}>
        {turnState(turn, t)}
      </StatusBadge>
      <span className="flex shrink-0 items-center gap-1 text-primary">
        {t("acpRelay.activity.open")}
        <ChevronRight aria-hidden="true" />
      </span>
    </Button>
  );
}

function clock(time: string, seconds = false) {
  return new Date(time).toLocaleTimeString(i18n.language, {
    hour: "2-digit",
    minute: "2-digit",
    ...(seconds ? { second: "2-digit" } : {}),
  });
}

function dayLabel(time: string, t: Translate, now = new Date()) {
  const day = new Date(time);
  const midnight = (d: Date) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((midnight(now) - midnight(day)) / 86_400_000);
  if (days === 0) return t("acpRelay.activity.today");
  if (days === 1) return t("acpRelay.activity.yesterday");
  return day.toLocaleDateString(i18n.language, {
    year: day.getFullYear() === now.getFullYear() ? undefined : "numeric",
    month: "short",
    day: "numeric",
  });
}

/** The answers the banner offers inline: one refusal, one approval. */
export function permissionChoices(permission: RelayPermission) {
  const options = permission.options;
  const pick = (prefix: string) =>
    options.find((o) => o.kind === `${prefix}_once`) ??
    options.find((o) => o.kind.startsWith(prefix));
  const chosen = [pick("reject"), pick("allow")].filter((o) => o !== undefined);
  return chosen.length ? chosen : options.slice(0, 2);
}

function matches(turn: RelayTurn, filter: ActivityFilter) {
  return filter === "all" || turn.state === filter;
}

function useActivityPage(
  status: RelayStatus | null,
  filter: ActivityFilter,
  cursors: string[],
) {
  const turns = status?.turns ?? [];
  const stats = status?.activity;
  const size = Math.max(1, stats?.pageSize ?? turns.length);
  function count(state: ActivityFilter) {
    if (stats && state === "all") return stats.total;
    if (stats && state === "failed") return stats.failed;
    return turns.filter((turn) => matches(turn, state)).length;
  }
  const pages = Math.max(1, Math.ceil(count(filter) / size));
  const page = Math.min(cursors.length, pages - 1);
  const before = cursors[page - 1] ?? "";
  // All live calls arrive with the poll. Fetch only older pages and failures
  // outside the first page, using the last displayed ID as the exclusive cursor.
  const remote =
    (filter === "all" && page > 0) ||
    (filter === "failed" && !!stats && stats.total > size && stats.failed > 0);
  const key = filter + "/" + before;
  const [result, setResult] = useState<{
    key: string;
    data?: RelayHistoryPage;
    error?: string;
  } | null>(null);
  const [retry, setRetry] = useState(0);
  const finished =
    filter === "failed"
      ? stats?.failed
      : (stats?.total ?? 0) - turns.filter((turn) => !turn.ended).length;
  useEffect(() => {
    if (!remote || (filter !== "all" && filter !== "failed")) {
      setResult(null);
      return;
    }
    let active = true;
    void getRelayHistory(filter, before).then(
      (data) => {
        if (active) setResult({ key, data });
      },
      (cause) => {
        if (active) setResult({ key, error: String(cause) });
      },
    );
    return () => {
      active = false;
    };
  }, [remote, filter, before, key, finished, retry]);
  const current = remote && result?.key === key ? result : null;
  const local = turns.filter((turn) => matches(turn, filter));
  if (filter === "permission" && local.length > size) {
    // Keep actionable requests ahead of reviews handled by the caller or IDE.
    local.sort(
      (a, b) =>
        Number(!!b.permission?.options.length) -
        Number(!!a.permission?.options.length),
    );
  }
  const shown = remote
    ? (current?.data?.turns ?? []).map(
        (row) => turns.find((turn) => turn.id === row.id) ?? row,
      )
    : local.slice(page * size, (page + 1) * size);
  return {
    shown,
    count,
    page,
    pages: current?.data && !current.data.more ? page + 1 : pages,
    more: remote ? !!current?.data?.more && shown.length > 0 : page + 1 < pages,
    loading: remote && !current,
    error: current?.error,
    retry: () => {
      setResult(null);
      setRetry((n) => n + 1);
    },
  };
}

function callSource(turn: RelayTurn) {
  return turn.device ? turn.client + " · " + turn.device : turn.client;
}
function callTarget(turn: RelayTurn) {
  const name = turn.role
    ? turn.role.name + " · " + turn.agentName
    : turn.agentName;
  return turn.worker ? name + " @ " + turn.worker : name;
}

function AgentMark({
  status,
  agent,
  size,
}: {
  status: RelayStatus | null;
  agent: string;
  size: number;
}) {
  const route = status?.agents.find((item) => item.id === agent);
  return (
    <ClientMark client={route?.clientId ?? route?.name ?? agent} size={size} />
  );
}

function Pair({
  status,
  turn,
  size,
}: {
  status: RelayStatus | null;
  turn: RelayTurn;
  size: number;
}) {
  return (
    <span className="flex shrink-0 items-center gap-0.5" aria-hidden="true">
      <ClientMark client={callerId(turn)} size={size} />
      <ArrowRight className="size-3 text-muted-foreground" />
      <AgentMark status={status} agent={turn.agent} size={size} />
    </span>
  );
}

function StepIcon({ step }: { step: RelayStep }) {
  switch (step.status) {
    case "completed":
      return <CircleCheck className="text-success-foreground" />;
    case "failed":
      return <X className="text-danger-foreground" />;
    case "in_progress":
      return <LoaderCircle className="animate-spin" />;
    default:
      return <span className="size-2 rounded-full border border-current" />;
  }
}

const stepLine = {
  pending: "pending",
  in_progress: "running",
  failed: "error",
  completed: undefined,
} as const;

function useCallDetail(id: string | undefined, ended?: string) {
  const [data, setData] = useState<RelayCallDetail>();
  const [error, setError] = useState(false);
  useEffect(() => {
    if (!id) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = async () => {
      try {
        const next = await getRelayDetail(id);
        if (!active) return;
        setData(next);
        setError(false);
        if (next && !next.ended && !ended) timer = setTimeout(load, 2000);
      } catch {
        if (active) setError(true);
      }
    };
    void load();
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [id, ended]);
  return { detail: data?.id === id ? data : undefined, error };
}

function RawContent({ events }: { events: unknown[] }) {
  return (
    <pre className="max-h-80 overflow-auto rounded-sm bg-muted p-2 font-mono text-xs whitespace-pre-wrap [overflow-wrap:anywhere]">
      {JSON.stringify(events, null, 2)}
    </pre>
  );
}

function Attachments({ blocks }: { blocks?: unknown[] }) {
  const t = useT();
  if (!blocks?.length) return null;
  return (
    <TraceCollapsible>
      <TraceCollapsibleTrigger className="text-xs">
        {t("acpRelay.activity.attachments", { count: blocks.length })}
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <RawContent events={blocks} />
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

function ExecutionStep({
  step,
  updates,
}: {
  step: RelayStep;
  updates?: unknown[];
}) {
  const t = useT();
  const line = (
    <TraceLine status={stepLine[step.status]}>
      <TraceIcon>
        <StepIcon step={step} />
      </TraceIcon>
      <TraceTitle
        title={step.title}
        className="whitespace-pre-wrap [overflow-wrap:anywhere]"
      >
        {step.title || step.kind || step.id}
      </TraceTitle>
      <TraceDescription>
        <span className="sr-only">{t(`acpRelay.steps.${step.status}`)} </span>
        {clock(step.time, true)}
      </TraceDescription>
    </TraceLine>
  );
  if (!updates?.length) return line;
  return (
    <TraceCollapsible>
      <TraceCollapsibleTrigger>{line}</TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <RawContent events={updates} />
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

// Open the exact call from a request without losing the request list or filter.
export function ACPCallLink({ id }: { id: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button
          type="button"
          size="xs"
          variant="outline"
          className="shrink-0 gap-1"
          title={t("acpRelay.activity.openCall")}
          aria-label={t("acpRelay.activity.openCall")}
        >
          {t("acpRelay.title")}
          <ChevronRight aria-hidden="true" />
        </Button>
      </DialogTrigger>
      <DialogContent
        variant="workspace"
        className="sm:max-w-3xl"
        aria-describedby={undefined}
      >
        <DialogTitle className="shrink-0 px-4 py-3 text-sm">
          {t("acpRelay.title")} · {t("acpRelay.views.activity")}
        </DialogTitle>
        {open && <LinkedCall key={id} id={id} />}
      </DialogContent>
    </Dialog>
  );
}

function LinkedCall({ id }: { id: string }) {
  const t = useT();
  const { detail, error } = useCallDetail(id);
  if (error)
    return (
      <FormMessage tone="error" className="m-3">
        {t("acpRelay.activity.detailError")}
      </FormMessage>
    );
  if (!detail)
    return <LoadingState className="m-auto" label={t("common.loading")} />;
  return (
    <TurnDetail
      status={null}
      turn={detail}
      loaded={detail}
      busy={false}
      showList={false}
    />
  );
}

function GroupSwitcher({
  current,
  turns,
  shown,
  onSelect,
}: {
  current: RelayTurn;
  turns: RelayTurn[];
  shown: RelayTurn[];
  onSelect: (id: string) => void;
}) {
  const t = useT();
  const runId = current.role?.groupRunId;
  if (!runId) return null;
  // History pages can overlap the live poll. Prefer the latest state per turn.
  const byId = new Map<string, RelayTurn>();
  for (const turn of [...shown, ...turns]) {
    if (turn.role?.groupRunId === runId) byId.set(turn.id, turn);
  }
  if (byId.size < 2) return null;
  const name = (turn: RelayTurn) => turn.role?.name || turn.agentName;
  const siblings = [...byId.values()].sort(
    (a, b) =>
      Date.parse(a.started) - Date.parse(b.started) ||
      name(a).localeCompare(name(b)) ||
      a.id.localeCompare(b.id),
  );
  const groupName = current.role?.groupName || t("acpRelay.roles.group");
  return (
    <div
      role="group"
      aria-label={groupName}
      data-slot="acp-group-switcher"
      className="flex min-w-0 flex-wrap items-center gap-1.5"
    >
      <span className="flex min-w-0 max-w-full items-center gap-1 text-xs font-medium text-text-secondary">
        <Boxes aria-hidden="true" className="size-3.5 shrink-0" />
        <span className="truncate" title={groupName}>
          {groupName}
        </span>
      </span>
      {siblings.map((turn) => (
        <Button
          key={turn.id}
          type="button"
          size="xs"
          className="max-w-full"
          variant={turn.id === current.id ? "secondary" : "outline"}
          aria-current={turn.id === current.id ? "true" : undefined}
          title={name(turn) + " · " + turnState(turn, t)}
          onClick={() => onSelect(turn.id)}
        >
          <StatusDot tone={stateTones[turn.state]} />
          <span className="truncate">{name(turn)}</span>
        </Button>
      ))}
    </div>
  );
}

function TurnDetail({
  status,
  turn,
  busy,
  onAction,
  showList,
  onBack,
  onRole,
  groupSwitcher,
  loaded,
}: {
  status: RelayStatus | null;
  turn: RelayTurn;
  busy: boolean;
  onAction?: (action: RelayAction) => void;
  showList: boolean;
  onBack?: () => void;
  onRole?: (id: string) => void;
  groupSwitcher?: ReactNode;
  loaded?: RelayCallDetail;
}) {
  const t = useT();
  const { detail, error } = useCallDetail(
    status?.activity ? turn.id : undefined,
    turn.ended,
  );
  const full = loaded ?? detail;
  const steps = full?.steps ?? turn.steps;
  const permission = turn.permission;
  const active = isActive(turn);
  return (
    <Panel
      className={cn(
        "flex min-h-0 flex-1 flex-col",
        showList && "@max-[720px]:hidden",
      )}
      data-slot="acp-turn-detail"
    >
      <PanelHeader
        actions={
          <>
            <StatusBadge tone={stateTones[turn.state]}>
              {turnState(turn, t)}
            </StatusBadge>
            {active && onAction && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => onAction({ action: "cancel", turn: turn.id })}
              >
                {t("acpRelay.activity.cancel")}
              </Button>
            )}
          </>
        }
      >
        <div className="flex min-w-0 items-center gap-2">
          {onBack && (
            <Button
              type="button"
              size="icon-xs"
              variant="ghost"
              className="@[720px]:hidden"
              aria-label={t("acpRelay.activity.back")}
              onClick={onBack}
            >
              <ArrowLeft aria-hidden="true" />
            </Button>
          )}
          <Pair status={status} turn={turn} size={18} />
          <h2 className="truncate text-sm font-semibold">
            {t("acpRelay.activity.delegatedTo", {
              client: callSource(turn),
              agent: callTarget(turn),
            })}
          </h2>
        </div>
        <p
          className="truncate text-xs text-text-secondary"
          title={turn.directory}
        >
          {[
            turn.directory,
            t("acpRelay.activity.startedAt", { time: clock(turn.started) }),
            formatDuration(elapsedSeconds(turn.started, turn.ended), t),
          ].join(" · ")}
        </p>
      </PanelHeader>
      <PanelBody className="grid grid-cols-1 content-start gap-5">
        {groupSwitcher}
        {permission && onAction && (
          <FormMessage
            asChild
            tone="warning"
            className="grid grid-cols-1 gap-2 p-3 [overflow-wrap:anywhere]"
          >
            <section data-slot="acp-permission">
              <h3 className="text-sm font-medium">
                {t("acpRelay.activity.wants", { agent: turn.agentName })}
              </h3>
              <p className="rounded-sm border bg-background px-2 py-1.5 font-mono text-xs break-all text-foreground">
                {permission.title}
              </p>
              <p className="text-xs text-text-secondary">
                {permission.caller
                  ? t("acpRelay.activity.waitingForCaller", {
                      client: turn.client,
                    })
                  : permission.options.length
                    ? t("acpRelay.activity.waiting")
                    : t("acpRelay.activity.answerInEditor", {
                        client: turn.client,
                      })}
              </p>
              {permission.options.length > 0 && (
                <div className="flex flex-wrap items-center gap-2">
                  {permission.options.map((option) => (
                    <Button
                      type="button"
                      size="sm"
                      variant={
                        option.kind === "allow_once" ? "default" : "outline"
                      }
                      className="h-auto max-w-full py-1 whitespace-normal"
                      key={option.optionId}
                      disabled={busy}
                      onClick={() =>
                        onAction({
                          action: "permission",
                          turn: turn.id,
                          permission: permission.id,
                          option: option.optionId,
                        })
                      }
                    >
                      {option.name}
                    </Button>
                  ))}
                </div>
              )}
            </section>
          </FormMessage>
        )}
        {turn.role && (
          <RoleReceipt run={turn.role} roles={status?.roles} onRole={onRole} />
        )}
        <section className="grid grid-cols-1 gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            {t("acpRelay.activity.task")}
          </h3>
          <p className="rounded-md bg-muted px-3 py-2 text-sm whitespace-pre-wrap [overflow-wrap:anywhere]">
            {(full?.task ?? turn.task) || "—"}
          </p>
          <Attachments blocks={full?.taskAttachments} />
        </section>
        {error && (
          <FormMessage tone="error">
            {t("acpRelay.activity.detailError")}
          </FormMessage>
        )}
        {full && (
          <section className="grid grid-cols-1 gap-2" data-slot="acp-reply">
            <h3 className="text-xs font-medium text-muted-foreground">
              {t("acpRelay.activity.reply")}
            </h3>
            <div className="select-text text-sm whitespace-pre-wrap [overflow-wrap:anywhere]">
              {full.reply ||
                t(
                  active
                    ? "acpRelay.activity.waitingReply"
                    : "acpRelay.activity.noReply",
                )}
            </div>
            <Attachments blocks={full.replyAttachments} />
          </section>
        )}
        <section className="grid grid-cols-1 gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            {t("acpRelay.activity.progress")}
          </h3>
          {steps.length ? (
            <Trace>
              {steps.map((step) => (
                <ExecutionStep
                  key={step.id}
                  step={step}
                  updates={full?.updates?.[step.id]}
                />
              ))}
            </Trace>
          ) : (
            <p className="text-xs text-muted-foreground">
              {t(
                active
                  ? "acpRelay.activity.noStepsYet"
                  : "acpRelay.activity.noSteps",
              )}
            </p>
          )}
        </section>
        <p className="text-xs text-muted-foreground">
          {t("acpRelay.callName")} <code>{turn.agent}</code>
        </p>
      </PanelBody>
    </Panel>
  );
}

export function ACPRelayActivity({
  isReady,
  status,
  busy,
  filter,
  onFilterChange,
  cursors,
  onPageChange,
  selected,
  onSelect,
  onAction,
  onRole,
  onSetup,
}: {
  isReady: boolean;
  status: RelayStatus | null;
  busy: boolean;
  filter: ActivityFilter;
  onFilterChange: (filter: ActivityFilter) => void;
  cursors: string[];
  onPageChange: (next: string[]) => void;
  selected: string | null;
  onSelect: (turn: string) => void;
  onAction: (action: RelayAction) => void;
  onRole?: (id: string) => void;
  onSetup: () => void;
}) {
  const t = useT();
  const { shown, count, page, pages, more, loading, error, retry } =
    useActivityPage(status, filter, cursors);
  if (!status)
    return (
      <Panel className="h-full">
        <LoadingState
          className="w-full py-10"
          label={t(isReady ? "common.checking" : "overview.waitingReady")}
        />
      </Panel>
    );
  const turns = status.turns;
  if (!turns.length)
    return (
      <Panel className="h-full">
        <EmptyState
          className="h-full"
          variant="page"
          illustration={
            <MessageSquare className="size-8 text-muted-foreground" />
          }
          title={t("acpRelay.activity.empty")}
          description={t("acpRelay.activity.emptyHint")}
          action={
            <Button type="button" variant="outline" onClick={onSetup}>
              {t("acpRelay.views.setup")}
            </Button>
          }
        />
      </Panel>
    );
  // A sibling may be live but outside this page or its current filter.
  const chosen =
    shown.find((turn) => turn.id === selected) ??
    turns.find(
      (turn) =>
        turn.id === selected &&
        turn.role?.groupRunId &&
        shown.some((row) => row.role?.groupRunId === turn.role?.groupRunId),
    );

  const pending = pendingPermissions(shown)[0];
  const current = chosen ?? pending ?? shown[0];
  // Narrow windows show one pane. Open an actionable request on entry
  // (null), but honor an explicit return to the list ("").
  const showList = !chosen && !(selected === null && pending);
  const groups: { label: string; turns: RelayTurn[] }[] = [];
  for (const turn of shown) {
    const label = dayLabel(turn.started, t);
    const last = groups.at(-1);
    if (last?.label === label) last.turns.push(turn);
    else groups.push({ label, turns: [turn] });
  }
  return (
    <SplitWorkspace className="grid-rows-[minmax(0,1fr)] overflow-hidden @[720px]:grid-cols-[minmax(21rem,2fr)_minmax(0,3fr)]">
      <Panel
        className={cn(
          "@container/acp-turns flex min-h-0 flex-col",
          !showList && "@max-[720px]:hidden",
        )}
        data-slot="acp-turns"
      >
        <PanelHeader size="sm" className="px-2">
          <SegmentedControl
            label={t("acpRelay.activity.filterLabel")}
            value={filter}
            onValueChange={onFilterChange}
            options={(["all", "permission", "running", "failed"] as const).map(
              (value) => ({
                value,
                label: t(`acpRelay.activity.filters.${value}`),
                count: count(value),
              }),
            )}
          />
        </PanelHeader>
        <div
          key={filter + page}
          className="relative min-h-0 flex-1 overflow-y-auto overscroll-contain"
          data-tab-scroller
        >
          {loading ? (
            <LoadingState className="w-full py-6" label={t("common.loading")} />
          ) : error ? (
            <FormMessage tone="error" className="m-3">
              {error}
              <Button type="button" variant="outline" size="sm" onClick={retry}>
                {t("common.retry")}
              </Button>
            </FormMessage>
          ) : groups.length ? (
            groups.map((group) => (
              <section key={group.label}>
                <h3 className="border-b bg-muted/40 px-4 py-1 text-micro text-muted-foreground">
                  {group.label}
                </h3>
                <ul>
                  {group.turns.map((turn) => {
                    const chosen = turn.id === current?.id;
                    const route = `${callSource(turn)} → ${callTarget(turn)}`;
                    const context = `${directoryName(turn.directory)} · ${clock(turn.started)}`;
                    return (
                      <TurnRow
                        key={turn.id}
                        chosen={chosen}
                        onClick={() => onSelect(turn.id)}
                      >
                        <Pair status={status} turn={turn} size={16} />
                        <span className="min-w-0 flex-1">
                          <span
                            className="block truncate text-sm font-medium"
                            title={turn.task}
                          >
                            {turn.task || "—"}
                          </span>
                          <span className="flex min-w-0 items-center gap-1 text-xs text-text-secondary">
                            {turn.role?.groupName && (
                              <Badge
                                variant="secondary"
                                className="max-w-[42%]"
                                title={turn.role.groupName}
                              >
                                <Boxes
                                  aria-hidden="true"
                                  className="shrink-0"
                                />
                                <span className="truncate">
                                  {turn.role.groupName}
                                </span>
                              </Badge>
                            )}
                            <span
                              className="truncate"
                              title={route + " · " + context}
                            >
                              {turn.role?.groupName ? callTarget(turn) : route}{" "}
                              · {context}
                            </span>
                          </span>
                        </span>
                        {turn.state !== "permission" && (
                          <span className="contents @min-[22rem]/acp-turns:hidden">
                            <StatusDot tone={stateTones[turn.state]} />
                            <span className="sr-only">
                              {turnState(turn, t)}
                            </span>
                          </span>
                        )}
                        <StatusBadge
                          className={
                            turn.state !== "permission"
                              ? "hidden @min-[22rem]/acp-turns:inline-flex"
                              : undefined
                          }
                          tone={stateTones[turn.state]}
                        >
                          {turnState(turn, t)}
                        </StatusBadge>
                      </TurnRow>
                    );
                  })}
                </ul>
              </section>
            ))
          ) : (
            <p className="px-4 py-6 text-center text-sm text-text-secondary">
              {t("acpRelay.activity.noMatch")}
            </p>
          )}
        </div>
        {pages > 1 && (
          <PanelFooter className="shrink-0 justify-center px-2 py-1">
            <PaginationControls
              label={t("acpRelay.views.activity")}
              currentPage={page}
              pageCount={pages}
              hasNext={more}
              onPageChange={(next) =>
                onPageChange(
                  next < page
                    ? cursors.slice(0, next)
                    : [...cursors.slice(0, page), shown[shown.length - 1].id],
                )
              }
            />
          </PanelFooter>
        )}
      </Panel>
      {current ? (
        <TurnDetail
          key={current.id}
          status={status}
          turn={current}
          groupSwitcher={
            current.role?.groupRunId && (
              <GroupSwitcher
                current={current}
                turns={turns}
                shown={shown}
                onSelect={onSelect}
              />
            )
          }
          onRole={onRole}
          busy={busy}
          onAction={onAction}
          showList={showList}
          onBack={() => onSelect("")}
        />
      ) : (
        <Panel className="hidden items-center justify-center text-sm text-text-secondary @[720px]:flex">
          {t("acpRelay.activity.select")}
        </Panel>
      )}
    </SplitWorkspace>
  );
}

function TurnRow({
  chosen,
  onClick,
  children,
}: {
  chosen: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <li className="border-b last:border-b-0">
      <DataRow asChild className="border-b-0">
        <Button
          type="button"
          variant="ghost"
          className="h-auto w-full justify-start rounded-none text-left font-normal whitespace-normal text-foreground hover:bg-muted/60 focus-visible:ring-inset aria-[current=true]:bg-accent"
          aria-current={chosen ? "true" : undefined}
          data-selected={chosen}
          onClick={onClick}
        >
          {children}
        </Button>
      </DataRow>
    </li>
  );
}
