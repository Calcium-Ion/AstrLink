import { RoleReceipt } from "./ACPRoles";
import type { ReactNode } from "react";
import { i18n, useT } from "./i18n";
import {
  callerId,
  directoryName,
  elapsedSeconds,
  isActive,
  pendingPermissions,
  type RelayAction,
  type RelayPermission,
  type RelayStatus,
  type RelayStep,
  type RelayTurn,
} from "./acp-relay-model";
import { Button } from "@/components/ui/button";
import {
  Trace,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace";
import { ClientMark } from "@/components/ClientMark";
import { DataRow } from "@/components/DataRow";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot } from "@/components/StatusDot";
import {
  ArrowLeft,
  ArrowRight,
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

function TurnDetail({
  status,
  turn,
  busy,
  onAction,
  showList,
  onBack,
  onRole,
}: {
  status: RelayStatus | null;
  turn: RelayTurn;
  busy: boolean;
  onAction: (action: RelayAction) => void;
  showList: boolean;
  onBack: () => void;
  onRole?: (id: string) => void;
}) {
  const t = useT();
  const permission = turn.permission;
  const active = isActive(turn);
  return (
    <Panel
      className={cn("flex min-h-0 flex-col", showList && "@max-[720px]:hidden")}
      data-slot="acp-turn-detail"
    >
      <PanelHeader
        actions={
          <>
            <StatusBadge tone={stateTones[turn.state]}>
              {turnState(turn, t)}
            </StatusBadge>
            {active && (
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
        {permission && (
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
            {turn.task || "—"}
          </p>
        </section>
        <section className="grid grid-cols-1 gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            {t("acpRelay.activity.progress")}
          </h3>
          {turn.steps.length ? (
            <Trace>
              {turn.steps.map((step) => (
                <TraceLine key={step.id} status={stepLine[step.status]}>
                  <TraceIcon>
                    <StepIcon step={step} />
                  </TraceIcon>
                  <TraceTitle title={step.title}>{step.title}</TraceTitle>
                  <TraceDescription>
                    <span className="sr-only">
                      {t(`acpRelay.steps.${step.status}`)}{" "}
                    </span>
                    {clock(step.time, true)}
                  </TraceDescription>
                </TraceLine>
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
  selected: string | null;
  onSelect: (turn: string) => void;
  onAction: (action: RelayAction) => void;
  onRole?: (id: string) => void;
  onSetup: () => void;
}) {
  const t = useT();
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
  const shown = turns.filter((turn) => matches(turn, filter));
  const chosen = shown.find((turn) => turn.id === selected);
  const pending = pendingPermissions(shown)[0];
  const current = chosen ?? pending ?? shown[0];
  // Narrow windows show one pane. Open an actionable request on entry
  // (null), but honor an explicit return to the list ("").
  const showList = !chosen && !(selected === null && pending);
  const count = (state: ActivityFilter) =>
    turns.filter((turn) => matches(turn, state)).length;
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
          key={filter}
          className="relative min-h-0 flex-1 overflow-y-auto overscroll-contain"
          data-tab-scroller
        >
          {groups.length ? (
            groups.map((group) => (
              <section key={group.label}>
                <h3 className="border-b bg-muted/40 px-4 py-1 text-micro text-muted-foreground">
                  {group.label}
                </h3>
                <ul>
                  {group.turns.map((turn) => {
                    const chosen = turn.id === current?.id;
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
                          <span className="block truncate text-xs text-text-secondary">
                            {`${callSource(turn)} → ${callTarget(turn)} · ${directoryName(turn.directory)} · ${clock(turn.started)}`}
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
      </Panel>
      {current ? (
        <TurnDetail
          key={current.id}
          status={status}
          turn={current}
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
