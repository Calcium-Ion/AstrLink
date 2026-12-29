import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ACPDelegateOptions } from "./ACPDelegateOptions";
import { useT } from "./i18n";
import { installAgentDebug } from "./bridge";
import { skillUpdateApplied } from "./skill-updates";
import { notify } from "./notify";
import {
  agentRows,
  candidateStatus,
  editorNames,
  sharedRoutes,
  stdioClients,
  usersOf,
  type AgentRow,
  type RelayAction,
  type RelayCaller,
  type RelayEditorID,
  type RelayEditorStatus,
  type RelayRoute,
  type RelayStatus,
  type StdioPreset,
} from "./acp-relay-model";
import {
  defaultDelegateApproval,
  type ApprovalPolicy,
  type AgentInstallStatus,
  type AgentSkillStatus,
  type AgentToolStatus,
} from "./agent-install-model";
import {
  catalogClientName,
  sharedSkillTools,
  skillClientId,
} from "./client-catalog";
import {
  listOf,
  routeLine,
  routeReady,
  StatusLine,
  type StatusLineValue,
  type Translate,
} from "./ACPRelayStatus";
import { ACPRouteDialog } from "./ACPRouteDialog";
import { ACPAgentDialog } from "./ACPAgentDialog";
import { ACPEditorDialog } from "./ACPEditorDialog";
import { ACPQuickConnect } from "./ACPQuickConnect";
import { ACPStdioDialog } from "./ACPStdioDialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { AgentToolIcon } from "@/components/AgentToolIcon";
import { ClientHostMark } from "@/components/ClientTypeIcon";
import { ClientMark } from "@/components/ClientMark";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { DataRow } from "@/components/DataRow";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import { OptionRow } from "@/components/OptionRow";
import { Panel, PanelFooter, PanelHeader } from "@/components/Panel";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import {
  ChevronDown,
  ChevronRight,
  Plus,
  RefreshCw,
  Settings,
  Terminal,
} from "@/components/icons";
import { cn } from "@/lib/utils";

function rowLine(
  row: AgentRow,
  users: RelayCaller[],
  t: Translate,
): StatusLineValue {
  if (!row.route) {
    const status = candidateStatus(row.candidate);
    return {
      tone: row.candidate.available ? "neutral" : "pending",
      text: t(`acpRelay.agentState.${status}`, {
        client: row.candidate.clientCommand,
      }),
    };
  }
  const line = routeLine(row.route, t);
  const parts = [line.text];
  if (!row.route.managed)
    parts.push([row.route.command, ...row.route.args].join(" "));
  if (users.length && row.route.enabled)
    parts.push(
      t("acpRelay.agentState.usedBy", {
        names: listOf(users.map((user) => user.name)),
      }),
    );
  return { ...line, text: parts.join(" · ") };
}

function SectionTitle({ title, hint }: { title: string; hint: string }) {
  return (
    <h3 className="flex min-w-0 items-baseline gap-2 border-b bg-muted/40 px-4 py-1.5 text-xs font-semibold">
      <span className="shrink-0">{title}</span>
      <span className="truncate font-normal text-text-secondary">{hint}</span>
    </h3>
  );
}

function PanelTitle({
  step,
  title,
  hint,
}: {
  step: number;
  title: string;
  hint: string;
}) {
  return (
    <div className="flex min-w-0 items-start gap-2">
      <span
        aria-hidden="true"
        className="mt-px inline-flex size-4 shrink-0 items-center justify-center rounded-full bg-accent text-micro font-semibold text-primary"
      >
        {step}
      </span>
      <div className="min-w-0">
        <h2 className="text-sm font-semibold">{title}</h2>
        <p className="truncate text-xs text-text-secondary">{hint}</p>
      </div>
    </div>
  );
}

function AgentsPanel({
  status,
  editors,
  busy,
  onChange,
  onDetail,
  onCustom,
}: {
  status: RelayStatus;
  editors: RelayEditorStatus[];
  busy: boolean;
  onChange: (action: RelayAction) => void;
  onDetail: (route: string) => void;
  onCustom: () => void;
}) {
  const t = useT();
  const { rows, missing } = agentRows(status);
  const firstUse = !status.agents.some((route) => route.enabled);
  return (
    <Panel className="flex min-h-0 flex-col" data-slot="acp-agents">
      <PanelHeader
        actions={
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            aria-label={t("acpRelay.agents.rescan")}
            title={t("acpRelay.agents.rescan")}
            disabled={busy}
            onClick={() => onChange({ action: "rescan" })}
          >
            <RefreshCw />
          </Button>
        }
      >
        <PanelTitle
          step={1}
          title={t("acpRelay.agents.title")}
          hint={t("acpRelay.agents.hint")}
        />
      </PanelHeader>
      <div
        className="min-h-0 flex-1 @[720px]:overflow-y-auto @[720px]:overscroll-contain"
        data-tab-scroller
      >
        {firstUse && rows.length > 0 && (
          <FormMessage className="mx-3 mt-3">
            {t("acpRelay.agents.firstHint")}
          </FormMessage>
        )}
        {rows.length ? (
          <ul>
            {rows.map((row) => {
              const route = row.route;
              const name = route ? route.name : row.candidate.name;
              const users = route
                ? usersOf(route.id, editors, status.turns)
                : [];
              const shared = Boolean(route?.enabled);
              return (
                <DataRow asChild key={row.key}>
                  <li>
                    <ClientMark
                      client={route?.clientId ?? row.candidate?.id ?? name}
                      size={22}
                    />
                    {route ? (
                      <Button
                        type="button"
                        variant="ghost"
                        className="h-auto min-w-0 flex-1 flex-col items-stretch gap-0.5 rounded-sm p-0 text-left font-normal whitespace-normal text-foreground hover:bg-transparent"
                        onClick={() => onDetail(route.id)}
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <span className="truncate text-sm font-medium">
                            {name}
                          </span>
                          <code className="shrink-0 rounded-sm bg-muted px-1 text-micro text-text-secondary">
                            {route.id}
                          </code>
                        </span>
                        <StatusLine line={rowLine(row, users, t)} />
                      </Button>
                    ) : (
                      <div className="grid min-w-0 flex-1 gap-0.5">
                        <span className="truncate text-sm font-medium">
                          {name}
                        </span>
                        <StatusLine line={rowLine(row, users, t)} />
                      </div>
                    )}
                    <Switch
                      aria-label={t("acpRelay.agents.share", { name })}
                      checked={shared}
                      disabled={
                        busy ||
                        (!shared &&
                          !(route ? route.available : row.candidate.available))
                      }
                      onCheckedChange={(enabled) =>
                        route
                          ? onChange({
                              action: "enable",
                              agent: route.id,
                              revision: route.revision,
                              enabled,
                            })
                          : onChange({
                              action: "addLocal",
                              agent: row.candidate.id,
                            })
                      }
                    />
                    {route ? (
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        aria-label={t("acpRelay.agents.details", { name })}
                        onClick={() => onDetail(route.id)}
                      >
                        <ChevronRight />
                      </Button>
                    ) : (
                      <span aria-hidden="true" className="size-7 shrink-0" />
                    )}
                  </li>
                </DataRow>
              );
            })}
          </ul>
        ) : (
          <p className="px-4 py-6 text-sm text-text-secondary">
            {t("acpRelay.agents.empty")}
          </p>
        )}
      </div>
      <PanelFooter
        className="flex-nowrap py-2 [&>[data-slot=action-group]]:shrink-0"
        actions={
          <Button type="button" size="sm" variant="outline" onClick={onCustom}>
            <Plus />
            {t("acpRelay.agents.custom")}
          </Button>
        }
      >
        {missing.length > 0 && (
          <p
            className="truncate text-xs text-text-secondary"
            title={missing.map((c) => c.name).join(", ")}
          >
            {t("acpRelay.agents.missing", {
              count: missing.length,
              names: listOf(missing.map((c) => c.name)),
            })}
          </p>
        )}
      </PanelFooter>
    </Panel>
  );
}

function CallerRow({
  icon,
  title,
  line,
  action,
  children,
}: {
  icon: ReactNode;
  title: string;
  line: ReactNode;
  action?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <DataRow asChild className="flex-wrap">
      <li>
        <span className="flex size-6 shrink-0 items-center justify-center">
          {icon}
        </span>
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-medium">{title}</p>
          {line}
        </div>
        {action}
        {children}
      </li>
    </DataRow>
  );
}

function editorLine(
  editor: RelayEditorID,
  status: RelayEditorStatus | undefined,
  shared: RelayRoute[],
  t: Translate,
): { line: StatusLineValue; missing: RelayRoute[]; stale: boolean } {
  const entries = status?.entries ?? [];
  const missing = shared.filter(
    (route) => !entries.some((entry) => entry.route === route.id),
  );
  const stale = entries.some((entry) => entry.stale);
  const prefix = editor === "jetbrains" ? [t("acpRelay.editors.ides")] : [];
  if (status?.invalid)
    return {
      line: {
        tone: "negative",
        text: t("acpRelay.editors.invalid", { path: status.path }),
      },
      missing,
      stale,
    };
  if (!entries.length)
    return {
      line: {
        tone: "neutral",
        text: [
          ...prefix,
          t(
            status?.detected === false
              ? "acpRelay.editors.notDetected"
              : "acpRelay.editors.notConnected",
          ),
        ].join(" · "),
      },
      missing,
      stale,
    };
  const parts = [t("acpRelay.editors.connected", { count: entries.length })];
  if (missing.length)
    parts.push(
      t("acpRelay.editors.unwritten", {
        names: listOf(missing.map((route) => route.name)),
      }),
    );
  if (stale) parts.push(t("acpRelay.editors.stale"));
  return {
    line: {
      tone: missing.length || stale ? "pending" : "positive",
      text: parts.join(" · "),
    },
    missing,
    stale,
  };
}

function delegateSkill(tool: AgentToolStatus) {
  return tool.skills.find((skill) => skill.id === "acp-delegate");
}

function availableDelegateUpdate(skill?: AgentSkillStatus) {
  return skill?.installed && skill.update?.state === "available"
    ? skill.update
    : undefined;
}

function toolName(tool: AgentToolStatus, t: Translate) {
  const name = catalogClientName(skillClientId(tool.id));
  return tool.wsl === null
    ? name
    : `${name} · ${t("agentDebug.wslPlace", { name: tool.wsl })}`;
}

function DelegateRow({
  tool,
  shared,
  hasRoles,
  instance,
  busy,
  onInstall,
}: {
  tool: AgentToolStatus;
  shared: RelayRoute[];
  hasRoles: boolean;
  instance: RelayStatus["instance"];
  busy: boolean;
  onInstall: () => void;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [reviewOverride, setReviewOverride] = useState<boolean>();
  const skill = delegateSkill(tool);
  const policy = skill?.approval ?? defaultDelegateApproval;
  const installed = skill?.installed;
  const update = availableDelegateUpdate(skill);
  const preview = useRef<HTMLDivElement>(null);
  const labelId = useId();
  const name = toolName(tool, t);
  const example =
    shared.length === 1
      ? shared[0]
      : shared.find((route) => route.id === target);
  const callerReview =
    policy !== "manual" && (reviewOverride ?? policy === "caller");
  useLayoutEffect(() => {
    const box = preview.current;
    if (!box) return;
    // The two panels share a scroller in narrow windows. Keep the page still.
    const inner = box.closest<HTMLElement>("[data-tab-scroller]");
    const scroller =
      inner && inner.scrollHeight > inner.clientHeight
        ? inner
        : box.closest<HTMLElement>('[data-slot="split-workspace"]');
    if (!scroller) return;
    const bounds = box.getBoundingClientRect();
    const viewport = scroller.getBoundingClientRect();
    const delta = Math.min(
      bounds.bottom - viewport.bottom + 12,
      bounds.top - viewport.top,
    );
    if (delta > 0) scroller.scrollTop += delta;
  }, [open, target, callerReview]);
  const targetName = (route: RelayRoute) =>
    shared.some((other) => other.id !== route.id && other.name === route.name)
      ? `${route.name} (${route.id})`
      : route.name;
  return (
    <CallerRow
      icon={<AgentToolIcon id={tool.id} size={20} />}
      title={name}
      line={
        <p className="truncate text-xs text-text-secondary">
          {update ? (
            <span className="tabular-nums">
              {update.from} → {update.to}
            </span>
          ) : (
            t(
              skill?.update?.state === "modified"
                ? "agentDebug.updates.modified"
                : !installed
                  ? "acpRelay.delegate.notInstalled"
                  : shared.length
                    ? "acpRelay.delegate.installedLine"
                    : "acpRelay.delegate.installed",
            )
          )}
        </p>
      }
      action={
        <div className="flex items-center gap-1">
          {installed && shared.length > 0 && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              aria-expanded={open}
              onClick={() => setOpen((value) => !value)}
            >
              {update ? (
                t("acpRelay.delegate.showExample")
              ) : (
                <StatusBadge tone="positive">
                  {t("acpRelay.delegate.installed")}
                </StatusBadge>
              )}
              <ChevronDown
                className={cn("transition-transform", open && "rotate-180")}
              />
            </Button>
          )}
          {!installed || update ? (
            <Button
              type="button"
              size="sm"
              variant={update ? "default" : "outline"}
              disabled={busy}
              onClick={onInstall}
              aria-label={
                update
                  ? t("acpRelay.delegate.updateTitle", { tool: name })
                  : undefined
              }
            >
              {t(
                update
                  ? "agentDebug.updates.update"
                  : "acpRelay.delegate.install",
              )}
            </Button>
          ) : (
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              disabled={busy}
              onClick={onInstall}
              aria-label={t("acpRelay.delegate.settings", { tool: name })}
              title={t("acpRelay.delegate.settings", { tool: name })}
            >
              <Settings />
            </Button>
          )}
        </div>
      }
    >
      {installed && open && shared.length > 0 && (
        <div
          ref={preview}
          className="grid w-full min-w-0 grid-cols-1 gap-2 rounded-md bg-muted p-3 [&_strong]:truncate"
        >
          {hasRoles && (
            <CopyableValue
              variant="block"
              label={t("acpRelay.roles.auto")}
              value={t(
                instance === "dev"
                  ? "acpRelay.delegate.devAutoPrompt"
                  : "acpRelay.delegate.autoPrompt",
              )}
              placeholder=""
              copyLabel={t("acpRelay.delegate.copy")}
            />
          )}
          {shared.length > 1 && (
            <>
              <p id={labelId} className="text-xs text-text-secondary">
                {t("acpRelay.delegate.tryHint", { tool: name })}
              </p>
              <OptionRow
                labelId={labelId}
                value={example?.id ?? ""}
                onValueChange={(id) => {
                  setTarget(id);
                  setReviewOverride(undefined);
                }}
                options={shared.map((route) => ({
                  value: route.id,
                  id: `${labelId}-${route.id}`,
                  label: targetName(route),
                  icon: () => (
                    <ClientMark
                      client={route.clientId ?? route.name}
                      size={16}
                    />
                  ),
                }))}
              />
            </>
          )}
          {example && (
            <>
              {policy !== "manual" && (
                <Label className="leading-normal">
                  <Checkbox
                    checked={callerReview}
                    onCheckedChange={(value) =>
                      setReviewOverride(value === true)
                    }
                  />
                  {t("acpRelay.delegate.callerReview", { tool: name })}
                </Label>
              )}
              <CopyableValue
                variant="block"
                label={t("acpRelay.delegate.example", { tool: name })}
                value={[
                  t(
                    instance === "dev"
                      ? "acpRelay.delegate.devPrompt"
                      : "acpRelay.delegate.prompt",
                    { agent: targetName(example) },
                  ),
                  t(
                    callerReview
                      ? "acpRelay.delegate.reviewPrompt"
                      : "acpRelay.delegate.manualPrompt",
                  ),
                ]
                  .filter(Boolean)
                  .join("\n")}
                placeholder=""
                copyLabel={t("acpRelay.delegate.copy")}
              />
            </>
          )}
        </div>
      )}
    </CallerRow>
  );
}

function FirstUse({
  status,
  shared,
}: {
  status: RelayStatus;
  shared: RelayRoute[];
}) {
  const t = useT();
  const names = (shared.length ? shared : status.agents).map((r) => r.name);
  const sample = names.length
    ? names.slice(0, 2)
    : status.candidates
        .filter((c) => c.available)
        .slice(0, 2)
        .map((c) => c.name);
  const agent = sample[0] ?? "Codex";
  return (
    <div
      className="min-h-0 flex-1 space-y-3 p-3 @[720px]:overflow-y-auto @[720px]:overscroll-contain"
      data-tab-scroller
    >
      <section className="grid gap-2 rounded-md border p-4">
        <h3 className="flex items-center gap-2 text-sm font-semibold">
          {stdioClients.map((host) => (
            <ClientHostMark key={host} clientHost={host} size={16} />
          ))}
          {t("acpRelay.firstUse.editorTitle")}
        </h3>
        <p className="text-xs text-text-secondary">
          {t("acpRelay.firstUse.editorBody")}
        </p>
        <div
          aria-hidden="true"
          className="flex items-center gap-3 rounded-md bg-muted p-3"
        >
          <div className="w-48 rounded-md border bg-card p-1 text-xs shadow-xs">
            <p className="px-2 py-1 text-micro text-muted-foreground">
              {t("acpRelay.firstUse.menu")}
            </p>
            {sample.map((name, index) => (
              <p
                key={name}
                className={cn(
                  "truncate rounded-sm px-2 py-1",
                  index === 0 && "bg-accent",
                )}
              >
                {`${name} · AstrLink`}
              </p>
            ))}
          </div>
          <span className="text-xs text-text-secondary">
            {t("acpRelay.firstUse.menuCaption")}
          </span>
        </div>
      </section>
      <section className="grid gap-2 rounded-md border p-4">
        <h3 className="flex items-center gap-2 text-sm font-semibold">
          <ClientMark client="claude" size={16} />
          <ClientMark client="codex" size={16} />
          {t("acpRelay.firstUse.delegateTitle")}
        </h3>
        <p className="text-xs text-text-secondary">
          {t("acpRelay.firstUse.delegateBody")}
        </p>
        <div
          aria-hidden="true"
          className="grid gap-2 rounded-md bg-muted p-3 text-xs"
        >
          <p className="ml-auto max-w-[80%] rounded-md bg-accent px-3 py-1.5">
            {t("acpRelay.firstUse.ask", { agent })}
          </p>
          <p className="mr-auto max-w-[80%] rounded-md border bg-card px-3 py-1.5 text-text-secondary">
            {t("acpRelay.firstUse.reply", { agent })}
          </p>
        </div>
      </section>
    </div>
  );
}

function EditorSettings({
  editors,
  shared,
  onEditor,
}: {
  editors: RelayEditorStatus[] | null;
  shared: RelayRoute[];
  onEditor: (editor: RelayEditorID) => void;
}) {
  const t = useT();
  return (
    <HelpDisclosure title={t("acpRelay.editors.settings")}>
      <ul className="rounded-md border text-foreground">
        {(["zed", "jetbrains"] as const).map((editor) => {
          const editorStatus = editors?.find((item) => item.editor === editor);
          const { line, missing, stale } = editorLine(
            editor,
            editorStatus,
            shared,
            t,
          );
          const connected = Boolean(editorStatus?.entries.length);
          const needs = connected && (missing.length > 0 || stale);
          return (
            <CallerRow
              key={editor}
              icon={<ClientMark client={editor} size={20} />}
              title={editorNames[editor]}
              line={<StatusLine line={line} />}
              action={
                <Button
                  type="button"
                  size="sm"
                  variant={needs ? "default" : connected ? "ghost" : "outline"}
                  disabled={!editors}
                  onClick={() => onEditor(editor)}
                >
                  {needs
                    ? missing.length
                      ? t("acpRelay.editors.sync", {
                          count: missing.length,
                        })
                      : t("acpRelay.editors.repair")
                    : t(
                        connected
                          ? "acpRelay.editors.manage"
                          : "acpRelay.editors.connect",
                      )}
                </Button>
              }
            />
          );
        })}
      </ul>
    </HelpDisclosure>
  );
}

function CallersPanel({
  status,
  tools,
  busy,
  onStdio,
  onRoles,
  onInstall,
}: {
  status: RelayStatus;
  tools: AgentInstallStatus | null;
  busy: boolean;
  onStdio: (preset: StdioPreset) => void;
  onRoles: () => void;
  onInstall: (tool: AgentToolStatus) => void;
}) {
  const t = useT();
  const shared = sharedRoutes(status);
  const ready = shared.filter(routeReady);
  const [refresh, setRefresh] = useState(0);
  const [managing, setManaging] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const pending: AgentToolStatus[] = [];
  const other: AgentToolStatus[] = [];
  for (const tool of tools?.tools ?? []) {
    if (!tool.detected) continue;
    if (availableDelegateUpdate(delegateSkill(tool))) pending.push(tool);
    else other.push(tool);
  }
  const detected = [...pending, ...other];
  const undetected = (tools?.tools.length ?? 0) - detected.length;
  const preparing = shared.find((route) => !routeReady(route));
  const hasUpdates = pending.length > 0;
  const showTools = ready.length > 0 || managing || hasUpdates;
  const delegation = (
    <section className="not-last:border-b">
      <SectionTitle
        title={
          hasUpdates
            ? t("agentDebug.skills.acp-delegate.name") + " Skill"
            : t("acpRelay.delegate.title")
        }
        hint={t(
          hasUpdates
            ? "agentDebug.updates.available"
            : "acpRelay.delegate.hint",
        )}
      />
      {!tools ? (
        <LoadingState className="w-full py-6" label={t("common.checking")} />
      ) : detected.length ? (
        <ul>
          {detected.map((tool) => (
            <DelegateRow
              key={`${tool.wsl ?? ""}/${tool.id}`}
              tool={tool}
              shared={ready}
              hasRoles={!!status.roles?.some((role) => role.available)}
              instance={status.instance}
              busy={busy}
              onInstall={() => onInstall(tool)}
            />
          ))}
        </ul>
      ) : (
        <p className="px-4 py-3 text-xs text-text-secondary">
          {t("acpRelay.delegate.noTools")}
        </p>
      )}
    </section>
  );
  return (
    <Panel className="flex min-h-0 flex-col" data-slot="acp-callers">
      <PanelHeader
        actions={
          showTools ? (
            <Button
              size="icon-sm"
              variant="ghost"
              disabled={connecting}
              aria-label={t("acpRelay.quick.refresh")}
              onClick={() => setRefresh((n) => n + 1)}
            >
              <RefreshCw />
            </Button>
          ) : (
            <Button
              size="sm"
              variant="outline"
              onClick={() => setManaging(true)}
            >
              {t("acpRelay.quick.manage")}
            </Button>
          )
        }
      >
        <PanelTitle
          step={2}
          title={t("acpRelay.callers.title")}
          hint={
            ready.length
              ? t("acpRelay.callers.hint")
              : preparing
                ? t("acpRelay.callers.preparing", { name: preparing.name })
                : t("acpRelay.callers.waiting")
          }
        />
      </PanelHeader>
      {!showTools ? (
        <FirstUse status={status} shared={shared} />
      ) : (
        <div
          className="min-h-0 flex-1 @[720px]:overflow-y-auto @[720px]:overscroll-contain"
          data-tab-scroller
        >
          {hasUpdates && delegation}
          <section>
            <ACPQuickConnect
              status={status}
              refresh={refresh}
              onRoles={onRoles}
              onAdvanced={onStdio}
              busy={connecting}
              setBusy={setConnecting}
            />
            <ul>
              <CallerRow
                icon={<Terminal className="size-5 text-text-secondary" />}
                title={t("acpRelay.other.title")}
                line={null}
                action={
                  <Button
                    size="sm"
                    variant="outline"
                    aria-label={t("acpRelay.guide.open", {
                      name: t("acpRelay.other.title"),
                    })}
                    onClick={() => onStdio("generic")}
                  >
                    {t("acpRelay.guide.setup")}
                    <ChevronRight />
                  </Button>
                }
              />
            </ul>
          </section>
          {!hasUpdates && delegation}
        </div>
      )}
      {ready.length > 0 && undetected > 0 && (
        <PanelFooter className="py-2">
          <p className="text-xs text-text-secondary">
            {t("acpRelay.delegate.undetected", { count: undetected })}
          </p>
        </PanelFooter>
      )}
    </Panel>
  );
}

export function ACPRelaySetup({
  isReady,
  status,
  editors,
  tools,
  busy,
  onSave,
  onChange,
  onEditorsChanged,
  onToolsChanged,
  onOpenActivity,
  onOpenRoles,
}: {
  isReady: boolean;
  status: RelayStatus | null;
  editors: RelayEditorStatus[] | null;
  tools: AgentInstallStatus | null;
  busy: boolean;
  onSave: (action: RelayAction) => Promise<void>;
  onChange: (action: RelayAction) => void;
  onEditorsChanged: () => void;
  onToolsChanged: () => Promise<AgentInstallStatus | null>;
  onOpenActivity: (turn: string | null) => void;
  onOpenRoles: () => void;
}) {
  const t = useT();
  const [detail, setDetail] = useState("");
  const [edit, setEdit] = useState<RelayRoute | "new" | null>(null);
  const [editor, setEditor] = useState<RelayEditorID | null>(null);
  const [stdio, setStdio] = useState<StdioPreset | null>(null);
  const [install, setInstall] = useState<AgentToolStatus | null>(null);
  const [installing, setInstalling] = useState(false);
  const [policy, setPolicy] = useState<ApprovalPolicy>(defaultDelegateApproval);
  const [watch, setWatch] = useState(false);
  const currentSkill = install ? delegateSkill(install) : undefined;
  const update = availableDelegateUpdate(currentSkill);
  const changeWatch =
    install?.id === "pi" && watch !== !!currentSkill?.pi_extension;
  const [installError, setInstallError] = useState("");

  if (!status) {
    const label = t(isReady ? "common.checking" : "overview.waitingReady");
    return (
      <SplitWorkspace>
        <Panel>
          <LoadingState className="w-full py-10" label={label} />
        </Panel>
        <Panel>
          <LoadingState className="w-full py-10" label={label} />
        </Panel>
      </SplitWorkspace>
    );
  }
  const route = status.agents.find((item) => item.id === detail);
  const routeTurns = status.turns.filter((turn) => turn.agent === detail);
  const installPaths =
    install && tools
      ? [
          ...new Set([
            ...tools.shared_paths,
            ...(changeWatch && currentSkill?.pi_extension_path
              ? [currentSkill.pi_extension_path]
              : []),
            ...(currentSkill?.preview_paths ?? []),
          ]),
        ]
      : [];
  async function runInstall() {
    if (!install || !tools) return;
    setInstalling(true);
    setInstallError("");
    try {
      await installAgentDebug(
        ["acp-delegate"],
        [
          {
            id: install.id,
            wsl: install.wsl,
            approval: policy,
            ...(install.id === "pi" && changeWatch
              ? { pi_extension: watch }
              : {}),
          },
        ],
      );
      const next = await onToolsChanged();
      setInstall(null);
      if (!next) return;
      if (update && !skillUpdateApplied(next, "acp-delegate", [install])) {
        notify.warning(t("agentDebug.updates.notApplied"));
        return;
      }
      notify.success(
        t(update ? "acpRelay.delegate.updated" : "acpRelay.delegate.done", {
          tool: toolName(install, t),
        }),
      );
    } catch (cause) {
      setInstallError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setInstalling(false);
    }
  }
  return (
    <>
      <SplitWorkspace className="auto-rows-max">
        <AgentsPanel
          status={status}
          editors={editors ?? []}
          busy={busy}
          onChange={onChange}
          onDetail={setDetail}
          onCustom={() => setEdit("new")}
        />
        <CallersPanel
          status={status}
          tools={tools}
          busy={busy || installing}
          onStdio={setStdio}
          onRoles={onOpenRoles}
          onInstall={(tool) => {
            const skill = delegateSkill(tool);
            setPolicy(skill?.approval ?? defaultDelegateApproval);
            setWatch(!!skill?.pi_extension);
            setInstallError("");
            setInstall(tool);
          }}
        />
      </SplitWorkspace>
      {route && (
        <ACPAgentDialog
          route={route}
          users={usersOf(route.id, editors ?? [], status.turns)}
          sessions={routeTurns.length}
          busy={busy}
          onChange={onChange}
          onEdit={() => {
            setDetail("");
            setEdit(route);
          }}
          onOpenActivity={() => {
            setDetail("");
            onOpenActivity(routeTurns[0].id);
          }}
          onClose={() => setDetail("")}
        />
      )}
      {edit && (
        <ACPRouteDialog
          route={edit === "new" ? undefined : edit}
          onSave={onSave}
          onClose={() => setEdit(null)}
        />
      )}
      {editor && (
        <ACPEditorDialog
          editor={editor}
          status={editors?.find((item) => item.editor === editor)}
          routes={status.agents}
          onClose={() => setEditor(null)}
          onWritten={onEditorsChanged}
        />
      )}
      {stdio && (
        <ACPStdioDialog
          initialPreset={stdio}
          onRoles={() => {
            setStdio(null);
            onOpenRoles();
          }}
          onTasks={() => {
            setStdio(null);
            onOpenActivity(null);
          }}
          editorSettings={
            <EditorSettings
              editors={editors}
              shared={sharedRoutes(status)}
              onEditor={(id) => {
                setStdio(null);
                setEditor(id);
              }}
            />
          }
          roles={status.roles}
          routes={sharedRoutes(status).filter(
            (route) => routeReady(route) && !route.projects?.length,
          )}
          onClose={() => setStdio(null)}
        />
      )}
      <ConfirmDialog
        open={install !== null}
        scrollBody
        title={t(
          update
            ? "acpRelay.delegate.updateTitle"
            : currentSkill?.installed
              ? "acpRelay.delegate.settings"
              : "acpRelay.delegate.installTitle",
          {
            tool: install ? toolName(install, t) : "",
          },
        )}
        description={
          <div className="grid gap-3">
            {update ? (
              <p>
                <strong className="mr-2 text-foreground tabular-nums">
                  {update.from} → {update.to}
                </strong>
                {t("agentDebug.updates.reopen")}
              </p>
            ) : (
              <p>
                {t("acpRelay.delegate.installBody", {
                  tool: install ? toolName(install, t) : "",
                })}
              </p>
            )}
            {currentSkill?.update?.state === "modified" && (
              <FormMessage tone="warning">
                {t("agentDebug.updates.localEdits")}
              </FormMessage>
            )}
            <ACPDelegateOptions
              policy={policy}
              onPolicy={setPolicy}
              client={install?.id ?? "pi"}
              watch={watch}
              onWatch={setWatch}
              shared={!!install && sharedSkillTools.includes(install.id)}
            />
            {installPaths.length > 0 && (
              <HelpDisclosure title={t("agentDebug.pathsTitle")}>
                <ul className="max-h-40 list-disc overflow-y-auto pl-4 text-left font-mono text-xs text-text-secondary">
                  {installPaths.map((path) => (
                    <li key={path} className="[overflow-wrap:anywhere]">
                      {path}
                    </li>
                  ))}
                </ul>
              </HelpDisclosure>
            )}
            {installError && (
              <FormMessage tone="error">{installError}</FormMessage>
            )}
          </div>
        }
        confirmLabel={t(
          update
            ? installing
              ? "agentDebug.updates.updating"
              : "agentDebug.updates.update"
            : currentSkill?.installed
              ? "common.save"
              : "acpRelay.delegate.install",
        )}
        disabled={installing}
        onCancel={() => setInstall(null)}
        onConfirm={() => void runInstall()}
      />
    </>
  );
}
