import { useCallback, useEffect, useRef, useState } from "react";
import { isWebEdition } from "./edition";
import { RemoteACPSetup } from "./RemoteACPSetup";
import { PageHeader } from "./PageHeader";
import { useT } from "./i18n";
import {
  changeRelay,
  getAgentDebugStatus,
  getRelayEditors,
  getRelayStatus,
} from "./bridge";
import {
  pendingPermissions,
  pendingChanges,
  type RelayAction,
  type RelayEditorStatus,
  type RelayStatus,
  type RelayTurn,
} from "./acp-relay-model";
import type { AgentInstallStatus } from "./agent-install-model";
import { ACPRelaySetup } from "./ACPRelaySetup";
import { ACPRoles, ACPConfigChanges } from "./ACPRoles";
import {
  ACPRelayActivity,
  formatAgo,
  permissionChoices,
  RecentCall,
  type ActivityFilter,
} from "./ACPRelayActivity";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { FormMessage } from "@/components/FormMessage";
import { HelpPopover } from "@/components/HelpPopover";
import { StatusBadge } from "@/components/StatusBadge";
import {
  Activity,
  BadgeAlert,
  Bot,
  LockKeyhole,
  Terminal,
  ChevronRight,
  Settings,
  Shredder,
} from "@/components/icons";

export type ACPRelayView = "setup" | "activity" | "roles" | "changes";

const editorRefresh = 10_000;

function RoleEditButton({
  until,
  busy,
  onAction,
}: {
  until?: string;
  busy: boolean;
  onAction: (action: RelayAction) => void;
}) {
  const t = useT();
  const deadline = until ? Date.parse(until) : 0;
  const [now, setNow] = useState(Date.now);
  const unlocked = deadline > now;
  useEffect(() => {
    if (!unlocked) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [unlocked]);
  const remaining = Math.ceil((deadline - now) / 1000);
  const time = [Math.floor(remaining / 60), remaining % 60]
    .map((part) => String(part).padStart(2, "0"))
    .join(":");
  const label = t(unlocked ? "acpRelay.roles.lock" : "acpRelay.roles.unlock");
  return (
    <Button
      type="button"
      size="sm"
      variant="outline"
      disabled={busy}
      title={unlocked ? label : t("acpRelay.roles.unlockHint")}
      onClick={() =>
        onAction({ action: unlocked ? "lockRoleEdits" : "unlockRoleEdits" })
      }
    >
      {unlocked ? (
        <StatusBadge tone="pending" className="tabular-nums">
          {time}
        </StatusBadge>
      ) : (
        <LockKeyhole aria-hidden="true" />
      )}
      <span className="@max-[730px]:sr-only">
        {unlocked && " "}
        {label}
      </span>
    </Button>
  );
}

function PermissionBanner({
  pending,
  busy,
  onAction,
  onOpen,
}: {
  pending: RelayTurn[];
  busy: boolean;
  onAction: (action: RelayAction) => void;
  onOpen: () => void;
}) {
  const t = useT();
  const turn = pending[0];
  const permission = turn?.permission;
  if (!turn || !permission) return null;
  return (
    <FormMessage
      asChild
      tone="warning"
      className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm"
    >
      <div data-slot="acp-permission-banner">
        <BadgeAlert aria-hidden="true" className="size-4 shrink-0" />
        <span className="max-w-[40%] truncate font-semibold">
          {t("acpRelay.banner.title", { agent: turn.agentName })}
        </span>
        <span className="min-w-0 flex-1 truncate text-foreground">
          <span title={permission.title}>{permission.title}</span>
          <span className="text-text-secondary">
            {" · "}
            {t("acpRelay.banner.from", {
              client: turn.client,
              time: formatAgo(turn.started, t),
            })}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          {permissionChoices(permission).map((option) => (
            <Button
              className="hidden @[720px]:inline-flex"
              key={option.optionId}
              type="button"
              size="sm"
              variant={option.kind.startsWith("allow") ? "default" : "outline"}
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
          <Button type="button" size="sm" variant="ghost" onClick={onOpen}>
            {pending.length > 1
              ? t("acpRelay.banner.all", { count: pending.length })
              : t("acpRelay.banner.open")}
            <ChevronRight />
          </Button>
        </span>
      </div>
    </FormMessage>
  );
}

export function ACPRelayPanel({
  onDirtyChange,
  isReady,
  request,
  onPendingChange,
  onDelegateInstalled,
}: {
  isReady: boolean;
  /** The navigation that opened the page; a new one picks its view again. */
  request?: { view?: ACPRelayView };
  onPendingChange?: (count: number) => void;
  onDirtyChange?: (dirty: boolean) => void;
  onDelegateInstalled?: (status: AgentInstallStatus) => void;
}) {
  const t = useT();
  const [status, setStatus] = useState<RelayStatus | null>(null);
  const [editors, setEditors] = useState<RelayEditorStatus[] | null>(null);
  const [tools, setTools] = useState<AgentInstallStatus | null>(null);
  const [error, setError] = useState("");
  const [pollError, setPollError] = useState("");
  const [clearing, setClearing] = useState(false);
  const [busy, setBusy] = useState(false);
  const generation = useRef(0);
  const probeGeneration = useRef(0);
  const [view, setView] = useState<ACPRelayView | undefined>(request?.view);
  const [filter, setFilter] = useState<ActivityFilter>("all");
  const [cursors, setCursors] = useState<string[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const activityRef = useRef<HTMLDivElement>(null);
  const [requestedRole, requestRole] = useState<{ id: string }>();

  // The target may already be selected with its approval above the viewport.
  function revealDetail() {
    const body = activityRef.current?.querySelector<HTMLElement>(
      '[data-slot="acp-turn-detail"] [data-tab-scroller]',
    );
    if (body) body.scrollTop = 0;
  }

  useEffect(() => {
    setView(request?.view);
    setFilter("all");
    setCursors([]);
    setSelected(null);
    revealDetail();
  }, [request]);

  // Choose once per visit. A first call arriving during setup must not
  // unmount the user's editor or switch tabs under them.
  const total = status?.activity?.total ?? status?.turns.length ?? 0;
  const changeCount = pendingChanges(status).length;
  const changesLabel = t(
    view === "changes" ? "acpRelay.roles.tasks" : "acpRelay.roles.changes",
  );
  const initialView =
    status &&
    (changeCount && !pendingPermissions(status.turns).length
      ? "changes"
      : total
        ? "activity"
        : status.roles?.length
          ? "roles"
          : "setup");
  useEffect(() => {
    if (initialView) setView((current) => current ?? initialView);
  }, [initialView, request]);

  useEffect(() => {
    generation.current++;
    if (!isReady) {
      setStatus(null);
      setPollError("");
      setError("");
      return;
    }
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      const epoch = generation.current;
      try {
        const next = await getRelayStatus();
        if (active && epoch === generation.current) {
          probeGeneration.current++;
          setStatus(next);
          setPollError("");
        }
      } catch (cause) {
        if (active && epoch === generation.current) setPollError(String(cause));
      } finally {
        if (active) timer = setTimeout(() => void refresh(), 2000);
      }
    }
    void refresh();
    return () => {
      active = false;
      clearTimeout(timer);
      generation.current++;
    };
  }, [isReady]);

  async function refreshEditors() {
    try {
      setEditors(await getRelayEditors());
    } catch (cause) {
      setError(String(cause));
    }
  }
  async function refreshTools(
    onRefresh?: (status: AgentInstallStatus) => void,
  ) {
    try {
      const next = await getAgentDebugStatus();
      setTools(next);
      onRefresh?.(next);
      return next;
    } catch (cause) {
      setError(String(cause));
      return null;
    }
  }
  useEffect(() => {
    if (isWebEdition) return;
    void refreshTools();
    void refreshEditors();
    const timer = setInterval(() => void refreshEditors(), editorRefresh);
    return () => clearInterval(timer);
  }, []);

  const turns = status?.turns ?? [];
  const pending = pendingPermissions(turns);
  const finished = total - turns.filter((turn) => !turn.ended).length;
  const firstPendingOffPage =
    pending.length > 0 &&
    turns.indexOf(pending[0]) >= (status?.activity?.pageSize ?? turns.length);
  // A notification can point to a task older than the latest page.
  useEffect(() => {
    if (
      request?.view === "activity" &&
      selected === null &&
      firstPendingOffPage
    ) {
      setFilter("permission");
    }
  }, [request, selected, firstPendingOffPage]);
  useEffect(() => {
    if (status) onPendingChange?.(pending.length + changeCount);
  }, [status, pending.length, changeCount, onPendingChange]);

  // A probe can be superseded by a poll or save, but must never cancel one.
  const probeOptions = useCallback(
    async (agent: string, model: string, force = false) => {
      const epoch = generation.current;
      const probe = ++probeGeneration.current;
      const next = await changeRelay({
        action: "probeOptions",
        agent,
        model,
        ...(force ? { force: true } : {}),
      });
      if (epoch === generation.current && probe === probeGeneration.current) {
        setStatus(next);
        setPollError("");
      }
    },
    [],
  );

  async function save(action: RelayAction) {
    const epoch = ++generation.current;
    const approving =
      action.action === "approveChange" ||
      action.action === "approveAllChanges";
    function applyStatus(next: RelayStatus) {
      if (epoch !== generation.current) return;
      generation.current++;
      setStatus(next);
      setPollError("");
    }
    setBusy(true);
    setError("");
    try {
      applyStatus(await changeRelay(action));
    } catch (cause) {
      // Earlier approvals may have succeeded before a later item failed.
      if (approving && epoch === generation.current) {
        void getRelayStatus().then(applyStatus, () => {
          // Preserve the approval error. The regular poll will retry.
        });
      }
      throw cause;
    } finally {
      if (approving && !isWebEdition) {
        void refreshTools();
        void refreshEditors();
      }
      setBusy(false);
    }
  }
  function change(action: RelayAction) {
    void save(action).catch((cause) => setError(String(cause)));
  }
  function openActivity(
    turn: string | null,
    nextFilter: ActivityFilter = "all",
  ) {
    setFilter(nextFilter);
    setCursors([]);
    setSelected(turn);
    setView("activity");
  }
  function openPending() {
    revealDetail();
    openActivity(
      pending[0].id,
      pending.length > 1 || firstPendingOffPage ? "permission" : "all",
    );
  }

  return (
    <Tabs
      className="h-full min-h-0 overflow-hidden"
      data-slot="acp-relay"
      value={view === "changes" ? "activity" : (view ?? initialView ?? "setup")}
      onValueChange={(next) =>
        next === "activity"
          ? openActivity(null)
          : setView(next === "roles" ? "roles" : "setup")
      }
    >
      <PageHeader
        className="mb-0 py-1"
        title={t("acpRelay.title")}
        titleSuffix={
          <>
            <HelpPopover label={t("acpRelay.helpLabel")}>
              {t(isWebEdition ? "remoteACP.help" : "acpRelay.help")}
            </HelpPopover>
            <TabsList
              aria-label={t("acpRelay.views.label")}
              className="ml-2 @max-[600px]:ml-0 @max-[600px]:[&_svg]:hidden"
              scrollable
              variant="line"
            >
              <TabsTrigger value="activity">
                <Activity aria-hidden="true" />
                {t("acpRelay.views.activity")}
                <Badge variant="secondary" className="tabular-nums">
                  {total}
                </Badge>
              </TabsTrigger>
              {!isWebEdition && (
                <TabsTrigger value="roles">
                  <Bot aria-hidden="true" />
                  {t("acpRelay.roles.tab")}
                </TabsTrigger>
              )}
              <TabsTrigger value="setup">
                <Settings aria-hidden="true" />
                {t("acpRelay.views.setup")}
              </TabsTrigger>
            </TabsList>
          </>
        }
        actions={
          <>
            {!isWebEdition && (view === "roles" || view === "changes") && (
              <RoleEditButton
                key={status?.roleEditUnlockedUntil}
                until={status?.roleEditUnlockedUntil}
                busy={busy || !status}
                onAction={change}
              />
            )}
            {!isWebEdition &&
              (view === "changes" || !!status?.changes?.length) && (
                <Button
                  type="button"
                  size="sm"
                  title={changesLabel}
                  variant={changeCount ? "outline" : "ghost"}
                  onClick={() =>
                    view === "changes" ? openActivity(null) : setView("changes")
                  }
                >
                  <Terminal />
                  <span className="@max-[600px]:sr-only">{changesLabel}</span>
                  {changeCount > 0 && (
                    <StatusBadge tone="pending">{changeCount}</StatusBadge>
                  )}
                </Button>
              )}
            {view === "activity" && finished > 0 && status?.activity && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={busy}
                aria-label={t("acpRelay.activity.clear")}
                title={t("acpRelay.activity.clear")}
                onClick={() => setClearing(true)}
              >
                <Shredder aria-hidden="true" />
                <span className="hidden @[700px]:inline">
                  {t("acpRelay.activity.clear")}
                </span>
              </Button>
            )}
            {pending.length > 0 && view === "activity" ? (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={openPending}
              >
                <StatusBadge tone="pending">
                  {t("acpRelay.pending", { count: pending.length })}
                </StatusBadge>
                <ChevronRight aria-hidden="true" />
              </Button>
            ) : (
              !total &&
              view === "setup" && (
                <span className="hidden text-xs text-text-secondary @[680px]:block">
                  {t(isWebEdition ? "remoteACP.subtitle" : "acpRelay.subtitle")}
                </span>
              )
            )}
          </>
        }
      />
      <ConfirmDialog
        open={clearing}
        title={t("acpRelay.activity.clearTitle")}
        description={t("acpRelay.activity.clearHint")}
        confirmLabel={t("acpRelay.activity.confirmClear")}
        tone="warning"
        destructive
        disabled={busy}
        onCancel={() => setClearing(false)}
        onConfirm={() => {
          setClearing(false);
          void save({ action: "clearHistory" })
            .then(() => openActivity(null))
            .catch((cause) => setError(String(cause)));
        }}
      />
      {(error || pollError) && (
        <FormMessage tone="error">{error || pollError}</FormMessage>
      )}
      <TabsContent value="setup" className="flex min-h-0 flex-col gap-2">
        {pending.length > 0 ? (
          <PermissionBanner
            pending={pending}
            busy={busy}
            onAction={change}
            onOpen={openPending}
          />
        ) : turns.length > 0 ? (
          <RecentCall turn={turns[0]} onOpen={openActivity} />
        ) : null}
        <div className="min-h-0 flex-1">
          {isWebEdition ? (
            <RemoteACPSetup
              status={status}
              onUpdate={(next) => {
                generation.current++;
                setStatus(next);
                setPollError("");
              }}
            />
          ) : (
            <ACPRelaySetup
              isReady={isReady}
              status={status}
              editors={editors}
              tools={tools}
              busy={busy}
              onSave={save}
              onChange={change}
              onEditorsChanged={() => void refreshEditors()}
              onToolsChanged={() => refreshTools(onDelegateInstalled)}
              onOpenActivity={openActivity}
              onOpenRoles={() => setView("roles")}
            />
          )}
        </div>
      </TabsContent>
      {!isWebEdition && (
        <TabsContent
          forceMount
          className="flex min-h-0 flex-col overflow-hidden data-[state=inactive]:hidden"
          value="roles"
        >
          <ACPRoles
            onDirtyChange={onDirtyChange}
            active={view === "roles"}
            onProbe={probeOptions}
            requestedRole={requestedRole}
            status={status}
            busy={busy}
            onSave={save}
            onSetup={() => setView("setup")}
          />
        </TabsContent>
      )}
      <TabsContent
        ref={activityRef}
        value="activity"
        className="flex min-h-0 flex-col overflow-hidden"
      >
        {view === "changes" ? (
          <ACPConfigChanges
            changes={status?.changes ?? []}
            busy={busy}
            onAction={change}
          />
        ) : (
          <ACPRelayActivity
            isReady={isReady}
            status={status}
            busy={busy}
            filter={filter}
            onFilterChange={(next) => openActivity("", next)}
            cursors={cursors}
            onPageChange={(next) => {
              setCursors(next);
              setSelected("");
            }}
            selected={selected}
            onRole={(id) => {
              requestRole({ id });
              setView("roles");
            }}
            onSelect={setSelected}
            onAction={change}
            onSetup={() => setView("setup")}
          />
        )}
      </TabsContent>
    </Tabs>
  );
}
