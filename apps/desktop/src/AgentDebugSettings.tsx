import { useWorkspaceSnapshot } from "./workspace-snapshots";
import { useEffect, useId, useRef, useState } from "react";

import {
  AgentSkillPermissions,
  AgentSkillScope,
} from "@/components/AgentSkillHelp";
import { AgentToolIcon } from "@/components/AgentToolIcon";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { DataRow } from "@/components/DataRow";
import { FormMessage } from "@/components/FormMessage";
import { DisclosureToggle, HelpDisclosure } from "@/components/HelpDisclosure";
import { HelpPopover } from "@/components/HelpPopover";
import { LockKeyhole, RefreshCw, ShieldCheck } from "@/components/icons";
import { Panel, PanelHeader } from "@/components/Panel";
import { ScrollWorkspace } from "@/components/ScrollWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot } from "@/components/StatusDot";
import { Button } from "@/components/ui/button";
import { AgentSkillInstallDialog } from "./AgentSkillInstallDialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

import {
  getAgentDebugStatus,
  installAgentDebug,
  uninstallAgentDebug,
} from "./bridge";
import {
  SKILL_IDS,
  anySkillInstalled,
  toolInstallation,
  toolKey,
  toolRows,
  type AgentInstallStatus,
  type AgentToolStatus,
  type AgentToolTarget,
  type InstallSelection,
} from "./agent-install-model";
import { i18n, useT } from "./i18n";
import { notify } from "./notify";
import { PageHeader } from "./PageHeader";
import {
  inputRenamed,
  selectionApplied,
  skillUpdateLabel,
  skillUpdateNotice,
  skillUpdates,
  type UpdateGroup,
} from "./skill-updates";
import {
  catalogClientName,
  skillClientId,
  supportedSkillNames,
} from "./client-catalog";

const updateOrder = { available: 0, modified: 1, updated: 2 };
const updateNotes: Record<string, string> = {
  "acp-delegate/0.3.1": "agentDebug.updates.roleGroups",
  "astrlink-private-input/0.3.0": "agentDebug.updates.sessionSupport",
  "astrlink-private-input/0.4.0": "agentDebug.updates.fieldSupport",
  "astrlink-private-input/0.5.0": "agentDebug.updates.reuseScope",
  "astrlink-private-input/0.6.0": "agentDebug.updates.explicitReuse",
  "astrlink-private-input/0.7.0": "agentDebug.updates.urlScope",
};

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : i18n.t("agentDebug.failed");
}

function AgentSetupCell({
  status,
  tool,
}: {
  status: AgentInstallStatus | null;
  tool: AgentToolStatus | undefined;
}) {
  const t = useT();
  if (!status || !tool?.detected) {
    return (
      <span
        className="text-muted-foreground"
        aria-label={t(
          status ? "agentDebug.notDetected" : "agentDebug.unavailable",
        )}
      >
        —
      </span>
    );
  }
  const { installed, missing, complete } = toolInstallation(
    tool,
    status.cli_binary,
  );
  if (!installed.length) {
    return (
      <span className="text-xs text-muted-foreground">
        {t("agentDebug.notInstalled")}
      </span>
    );
  }
  return (
    <div className="grid justify-items-end gap-1">
      <span className="inline-flex items-center gap-1">
        <StatusBadge
          tone={complete ? "positive" : missing.length ? "pending" : "neutral"}
        >
          {t("agentDebug.skillCount", {
            count: installed.length,
            total: SKILL_IDS.length,
          })}
        </StatusBadge>
        <HelpPopover
          label={t("agentDebug.skillDetails", {
            name: [catalogClientName(skillClientId(tool.id)), tool.wsl]
              .filter(Boolean)
              .join(" · "),
          })}
        >
          <dl className="grid gap-2">
            {SKILL_IDS.map((id) => (
              <div key={id} className="flex items-center justify-between gap-3">
                <dt>{t(`agentDebug.skills.${id}.name`)}</dt>
                <dd>
                  {t(
                    !installed.includes(id)
                      ? "agentDebug.notInstalled"
                      : id === "astrlink-debug" && missing.length
                        ? "agentDebug.partial"
                        : "agentDebug.installed",
                  )}
                </dd>
              </div>
            ))}
          </dl>
        </HelpPopover>
      </span>
      {missing.length > 0 && (
        <span className="text-xs whitespace-normal text-warning-foreground">
          {t("agentDebug.missing", {
            items: missing
              .map((part) => t(`agentDebug.parts.${part}`))
              .join(t("agentDebug.partsSeparator")),
          })}
        </span>
      )}
    </div>
  );
}

export interface AgentDebugSettingsProps {
  onBroker?: () => void;
  onStatus?: (status: AgentInstallStatus) => void;
}

export function AgentDebugSettings({
  onBroker,
  onStatus,
}: AgentDebugSettingsProps) {
  const t = useT();
  const [status, setStatus] = useWorkspaceSnapshot<AgentInstallStatus | null>(
    "agent-tools",
    null,
    "desktop",
  );
  const [error, setError] = useState<string | null>(null);
  const [checking, setChecking] = useState(status === null);
  const [busy, setBusy] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);
  const [install, setInstall] = useState<{ update?: UpdateGroup } | null>(null);
  const [fresh, setFresh] = useState(false);
  const [showFolded, setShowFolded] = useState(false);
  const foldedId = useId();

  const refreshGeneration = useRef(0);
  const refresh = async (
    background = false,
    isCurrent = () => true,
  ): Promise<AgentInstallStatus | null> => {
    const generation = ++refreshGeneration.current;
    const current = () =>
      isCurrent() && refreshGeneration.current === generation;
    if (!background || status === null) setChecking(true);
    try {
      const next = await getAgentDebugStatus();
      if (!current()) return null;
      setStatus(next);
      onStatus?.(next);
      setFresh(true);
      setError(null);
      return next;
    } catch (next) {
      if (current()) {
        setFresh(false);
        setError(messageOf(next));
      }
      return null;
    } finally {
      if (current()) setChecking(false);
    }
  };

  useEffect(() => {
    let active = true;
    void refresh(true, () => active);
    return () => {
      active = false;
    };
  }, []);

  const run = async (selection?: InstallSelection): Promise<void> => {
    const update = install?.update;
    refreshGeneration.current += 1;
    setBusy(update?.key ?? (selection ? "install" : "uninstall"));
    setInstall(null);
    setRemoving(false);
    setError(null);
    try {
      if (selection) await installAgentDebug(selection.skills, selection.tools);
      else await uninstallAgentDebug();
      const next = await refresh();
      if (!next) return;
      if (selection && !selectionApplied(next, selection)) {
        setError(
          t(
            update
              ? "agentDebug.updates.notApplied"
              : "agentDebug.skillsIncomplete",
          ),
        );
        return;
      }
      if (update) {
        notify.success(
          t(skillUpdateNotice({ ...update, state: "updated" }), {
            name: t(`agentDebug.skills.${update.id}.name`),
            version: update.to,
          }),
        );
      } else {
        notify.success(
          t(
            selection
              ? "agentDebug.notifyInstalled"
              : "agentDebug.notifyRemoved",
          ),
        );
      }
    } catch (next) {
      setError(messageOf(next));
    } finally {
      setBusy(null);
    }
  };

  const rows = toolRows(status);
  const toolAt = (row: AgentToolTarget) =>
    status?.tools.find((tool) => toolKey(tool) === toolKey(row));
  const detected = status?.tools.filter((tool) => tool.detected) ?? [];
  const installed = detected.filter(
    (tool) => toolInstallation(tool, status?.cli_binary ?? false).complete,
  );
  const anyInstalled = Boolean(
    status?.cli_binary ||
      status?.tools.some(
        (tool) => anySkillInstalled(tool) || tool.cli_access_installed,
      ),
  );
  const installLabel = t(
    anyInstalled ? "agentDebug.manage" : "agentDebug.install",
  );
  const locked = busy !== null || checking;
  // Until a status arrives every row shows; after that, tools that are
  // neither detected nor set up fold behind one toggle.
  const listed = (row: AgentToolTarget): boolean => {
    const tool = toolAt(row);
    return (
      status === null ||
      Boolean(
        tool?.detected || anySkillInstalled(tool) || tool?.cli_access_installed,
      )
    );
  };
  const listedRows = rows.filter(listed);
  const foldedRows = rows.filter((row) => !listed(row));
  const renderToolRow = (row: AgentToolTarget) => {
    const { id } = row;
    const tool = toolAt(row);
    return (
      <TableRow key={toolKey(row)}>
        <TableCell className="py-3 pl-4 whitespace-normal">
          <span className="flex items-center gap-2.5">
            <span className="flex size-8 shrink-0 items-center justify-center rounded-md border bg-background">
              <AgentToolIcon id={id} />
            </span>
            <span className="flex min-w-0 flex-wrap items-center gap-x-0.5 [overflow-wrap:anywhere]">
              <span className="font-medium">
                {catalogClientName(skillClientId(id))}
              </span>
              {row.wsl !== null ? (
                <span className="ml-1.5 text-xs text-muted-foreground">
                  {t("agentDebug.wslPlace", { name: row.wsl })}
                </span>
              ) : null}
              <StatusDot
                label={t(
                  !status
                    ? checking
                      ? "common.checking"
                      : "agentDebug.unavailable"
                    : tool?.detected
                      ? "agentDebug.detected"
                      : "agentDebug.notDetected",
                )}
                tone={
                  tool?.detected
                    ? "positive"
                    : !status && checking
                      ? "pending"
                      : "neutral"
                }
              />
            </span>
          </span>
        </TableCell>
        <TableCell className="pr-4 text-right">
          <AgentSetupCell status={status} tool={tool} />
        </TableCell>
      </TableRow>
    );
  };
  const updates = skillUpdates(status).sort(
    (a, b) => updateOrder[a.state] - updateOrder[b.state],
  );
  return (
    <>
      <ScrollWorkspace
        className="gap-0"
        contentClassName="pb-2"
        contentSlot="agent-tools-content"
        header={
          <PageHeader
            title={t("agentDebug.title")}
            variant="compact"
            actions={
              <>
                {onBroker && (
                  <Button variant="outline" size="sm" onClick={onBroker}>
                    <LockKeyhole aria-hidden="true" />
                    {t("broker.tab")}
                  </Button>
                )}
                <div className="flex items-center gap-1 text-xs text-muted-foreground">
                  <ShieldCheck
                    aria-hidden="true"
                    className="hidden size-3.5 @min-[560px]/workspace-surface:block"
                  />
                  <span className="hidden @min-[560px]/workspace-surface:inline">
                    {t("agentDebug.permissionsTitle")}
                  </span>
                  <AgentSkillPermissions />
                </div>
                <Button
                  disabled={locked || !fresh || detected.length === 0}
                  onClick={() => setInstall({})}
                  type="button"
                  size="sm"
                >
                  {busy === "install"
                    ? t("agentDebug.installing")
                    : installLabel}
                </Button>
              </>
            }
          />
        }
      >
        {updates.length > 0 ? (
          <Panel
            className="mb-3"
            aria-label={t("agentDebug.updates.details")}
            role="region"
          >
            {updates.map((update) => {
              const { id, key, state, to, tools } = update;
              const note = inputRenamed(update)
                ? "agentDebug.updates.privateInput"
                : (updateNotes[`${id}/${to}`] ??
                  `agentDebug.skills.${id}.scope`);
              const names = tools
                .map((tool) =>
                  [catalogClientName(skillClientId(tool.id)), tool.wsl]
                    .filter(Boolean)
                    .join(" · "),
                )
                .join(t("agentDebug.partsSeparator"));
              return (
                <DataRow key={key} className="flex-wrap gap-x-3 gap-y-2">
                  <div className="min-w-0 flex-1 basis-64 space-y-1">
                    <div className="flex flex-wrap items-center gap-2 text-sm">
                      <StatusBadge
                        tone={state === "updated" ? "positive" : "pending"}
                      >
                        {t(`agentDebug.updates.${state}`)}
                      </StatusBadge>
                      <strong>{t(`agentDebug.skills.${id}.name`)} Skill</strong>
                      <span className="text-xs text-text-secondary tabular-nums">
                        {skillUpdateLabel(update)}
                      </span>
                    </div>
                    <p className="text-xs leading-relaxed text-text-secondary [overflow-wrap:anywhere]">
                      {tools.length <= 3 && names + " · "}
                      {state === "modified"
                        ? t("agentDebug.updates.localEdits")
                        : t(note)}
                      {state === "updated" &&
                        " " + t("agentDebug.updates.reopen")}
                    </p>
                    {tools.length > 3 && (
                      <HelpDisclosure
                        title={t("agentDebug.updates.tools", {
                          count: tools.length,
                        })}
                      >
                        <p className="max-h-32 overflow-y-auto [overflow-wrap:anywhere]">
                          {names}
                        </p>
                      </HelpDisclosure>
                    )}
                  </div>
                  {state === "available" && (
                    <Button
                      size="sm"
                      disabled={locked || !fresh}
                      onClick={() => setInstall({ update })}
                    >
                      {t(
                        busy === key
                          ? "agentDebug.updates.updating"
                          : "agentDebug.updates.update",
                      )}
                    </Button>
                  )}
                </DataRow>
              );
            })}
          </Panel>
        ) : (
          <p className="mb-4 text-sm text-text-secondary">
            {t("agentDebug.description")}
          </p>
        )}
        {error ? (
          <FormMessage className="mb-3 [overflow-wrap:anywhere]" tone="error">
            {error}
          </FormMessage>
        ) : null}

        <div className="grid items-start gap-4 @min-[680px]/workspace-surface:grid-cols-2">
          <Panel aria-labelledby="agent-install-heading">
            <PanelHeader
              className="items-center"
              actions={
                <>
                  {anyInstalled ? (
                    <Button
                      disabled={locked}
                      onClick={() => setRemoving(true)}
                      size="sm"
                      type="button"
                      variant="ghost"
                    >
                      {busy === "uninstall"
                        ? t("agentDebug.removing")
                        : t("agentDebug.remove")}
                    </Button>
                  ) : null}
                  <Button
                    disabled={locked}
                    onClick={() => void refresh()}
                    size="sm"
                    type="button"
                    variant="ghost"
                  >
                    <RefreshCw
                      aria-hidden="true"
                      className={
                        checking
                          ? "animate-spin motion-reduce:animate-none"
                          : undefined
                      }
                    />
                    {checking ? t("common.checking") : t("agentDebug.refresh")}
                  </Button>
                </>
              }
            >
              <h2 className="text-sm font-semibold" id="agent-install-heading">
                {t("agentDebug.panelTitle")}
              </h2>
              {(!status || detected.length > 0) && (
                <p
                  aria-live="polite"
                  className="mt-1 text-xs text-muted-foreground"
                >
                  {status
                    ? t("agentDebug.installedCount", {
                        count: installed.length,
                        total: detected.length,
                      })
                    : t(
                        checking
                          ? "agentDebug.statusHint"
                          : "agentDebug.unavailable",
                      )}
                </p>
              )}
            </PanelHeader>

            <Table aria-label={t("agentDebug.panelTitle")}>
              <TableHeader>
                <TableRow className="bg-muted/40 hover:bg-muted/40">
                  <TableHead className="pl-4">
                    {t("agentDebug.toolColumn")}
                  </TableHead>
                  <TableHead className="pr-4 text-right">
                    {t("agentDebug.statusColumn")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {listedRows.map(renderToolRow)}
                {foldedRows.length > 0 ? (
                  <TableRow className="hover:bg-transparent has-aria-expanded:bg-transparent">
                    <TableCell className="py-2.5 pl-4" colSpan={2}>
                      <DisclosureToggle
                        aria-controls={foldedId}
                        onClick={() => setShowFolded((open) => !open)}
                        open={showFolded}
                      >
                        {t("agentDebug.undetectedTools", {
                          count: foldedRows.length,
                        })}
                      </DisclosureToggle>
                    </TableCell>
                  </TableRow>
                ) : null}
              </TableBody>
              {/* Below the toggle, so opening it does not move the toggle. */}
              <TableBody id={foldedId}>
                {showFolded ? foldedRows.map(renderToolRow) : null}
              </TableBody>
            </Table>

            {status?.wsl_unchecked.length ? (
              <p className="mx-4 mb-3 text-xs text-muted-foreground">
                {t("agentDebug.wslUnchecked", {
                  names: status.wsl_unchecked.join(
                    t("agentDebug.partsSeparator"),
                  ),
                })}
              </p>
            ) : null}
            {status && detected.length === 0 ? (
              <FormMessage className="mx-4 mb-3">
                {t("agentDebug.noTools", {
                  names: supportedSkillNames(i18n.language),
                })}
              </FormMessage>
            ) : null}
          </Panel>

          <div className="grid min-w-0 gap-4">
            <Panel aria-labelledby="agent-start-heading">
              <PanelHeader
                className="items-center"
                actions={<AgentSkillScope />}
              >
                <h2 className="text-sm font-semibold" id="agent-start-heading">
                  {t("agentDebug.startTitle")}
                </h2>
              </PanelHeader>
              {SKILL_IDS.map((id) => (
                <DataRow className="grid gap-1" key={id}>
                  <h3 className="text-sm font-medium">
                    {t(`agentDebug.skills.${id}.name`)}
                  </h3>
                  <p className="text-xs leading-relaxed text-muted-foreground">
                    {t(`agentDebug.skills.${id}.purpose`)}
                  </p>
                </DataRow>
              ))}
              <div className="border-t px-4 py-3">
                <HelpDisclosure title={t("agentDebug.help.title")}>
                  <dl className="grid gap-3">
                    {(["install", "connect", "body"] as const).map((topic) => (
                      <div key={topic}>
                        <dt className="font-medium text-foreground">
                          {t(`agentDebug.help.${topic}Title`)}
                        </dt>
                        <dd className="mt-1">
                          {t(`agentDebug.help.${topic}Body`)}
                        </dd>
                      </div>
                    ))}
                  </dl>
                </HelpDisclosure>
              </div>
            </Panel>

            <Panel className="p-4" tone="inset">
              <CopyableValue
                copyLabel={t("agentDebug.copyPrompt")}
                label={t("agentDebug.promptTitle")}
                placeholder=""
                value={t("agentDebug.prompt")}
                variant="block"
              />
              <p className="mt-3 text-xs text-muted-foreground">
                {t("agentDebug.promptHint")}
              </p>
            </Panel>
          </div>
        </div>
      </ScrollWorkspace>

      {install && status && (
        <AgentSkillInstallDialog
          status={status}
          update={install.update}
          onCancel={() => setInstall(null)}
          onInstall={(selection) => void run(selection)}
        />
      )}
      <ConfirmDialog
        confirmLabel={t("agentDebug.remove")}
        description={<p>{t("agentDebug.removeBody")}</p>}
        destructive
        disabled={locked}
        onCancel={() => setRemoving(false)}
        onConfirm={() => void run()}
        open={removing}
        title={t("agentDebug.removeTitle")}
      />
    </>
  );
}
