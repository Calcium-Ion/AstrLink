import { useEffect, useState } from "react";
import { AgentToolIcon } from "@/components/AgentToolIcon";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { DataRow } from "@/components/DataRow";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { Panel } from "@/components/Panel";
import { StatusBadge } from "@/components/StatusBadge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { getAgentDebugStatus, installAgentDebug } from "./bridge";
import {
  SKILL_IDS,
  missingDebugParts,
  toolKey,
  toolRows,
  type AgentInstallStatus,
  type AgentSkillId,
  type AgentToolTarget,
  type InstallSelection,
} from "./agent-install-model";
import {
  catalogClientName,
  sharedSkillTools,
  skillClientId,
  supportedSkillNames,
} from "./client-catalog";
import { i18n, useT } from "./i18n";
import { notify } from "./notify";
import {
  selectionApplied,
  skillUpdateLabel,
  type UpdateGroup,
} from "./skill-updates";

export function selectionInstalledMessage({ skills, tools }: InstallSelection) {
  return i18n.t("onboarding.selectionInstalled", {
    count: tools.length,
    skills: i18n.t("onboarding.selectedSkills", { count: skills.length }),
  });
}

function titleFor(skill?: AgentSkillId) {
  if (skill === "astrlink-private-input")
    return i18n.t("broker.install", {
      name: i18n.t("agentDebug.skills.astrlink-private-input.name"),
    });
  return skill
    ? i18n.t("agentDebug.singleInstall", {
        name: i18n.t(`agentDebug.skills.${skill}.name`),
      })
    : i18n.t("agentDebug.installTitle");
}

// Shortcuts use a fresh status without mounting Agent Tools or acknowledging
// updates the user hasn't seen.
export function QuickSkillInstall({
  skill,
  onClose,
  onStatus,
  onInstalled,
}: {
  skill: AgentSkillId | "all";
  onClose: () => void;
  onStatus: (status: AgentInstallStatus, seen: boolean) => void;
  onInstalled?: (selection: InstallSelection) => void;
}) {
  const t = useT();
  const [status, setStatus] = useState<AgentInstallStatus | null>(null);
  const [detection, setDetection] = useState<"checking" | "failed" | "ready">(
    "checking",
  );
  const [attempt, setAttempt] = useState(0);
  const [installing, setInstalling] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const single = skill === "all" ? undefined : skill;
  useEffect(() => {
    let active = true;
    void getAgentDebugStatus().then(
      (next) => {
        if (!active) return;
        setStatus(next);
        setDetection("ready");
        if (!single) onStatus(next, false);
      },
      () => {
        if (active) setDetection("failed");
      },
    );
    return () => {
      active = false;
    };
  }, [attempt, onStatus, single]);
  const retry = () => {
    setError(null);
    setDetection("checking");
    setAttempt((n) => n + 1);
  };
  const install = async (selection: InstallSelection) => {
    const { skills, tools } = selection;
    // Single-skill shortcuts run in the background. The guide stays open
    // until the selected skills are verified, so a failed install is retryable.
    if (single) onClose();
    else {
      setInstalling(true);
      setError(null);
    }
    try {
      await installAgentDebug(skills, tools);
      if (single) notify.success(t("agentDebug.notifyInstalled"));
      const next = await getAgentDebugStatus();
      onStatus(next, false);
      if (single) return;
      // A successful write can still leave a locally edited copy in place.
      if (!selectionApplied(next, selection)) {
        setStatus(next);
        setError(t("agentDebug.skillsIncomplete"));
        return;
      }
      onInstalled?.(selection);
      onClose();
      notify.success(selectionInstalledMessage(selection));
    } catch (error) {
      const message =
        error instanceof Error ? error.message : t("agentDebug.failed");
      if (single) notify.error(message);
      else setError(message);
    } finally {
      if (!single) setInstalling(false);
    }
  };
  const failed = detection === "failed";
  if (!status)
    return (
      <ConfirmDialog
        open
        title={titleFor(single)}
        description={
          failed ? t("agentDebug.detectionFailed") : t("agentDebug.statusHint")
        }
        onCancel={onClose}
        confirmLabel={failed ? t("common.retry") : t("common.checking")}
        confirmDisabled={!failed}
        onConfirm={retry}
      />
    );
  return (
    <AgentSkillInstallDialog
      status={status}
      skill={single}
      installing={installing}
      error={failed ? t("agentDebug.detectionFailed") : error}
      detection={detection}
      onRefresh={retry}
      onCancel={onClose}
      onInstall={(selection) => void install(selection)}
    />
  );
}

type Group = AgentToolTarget[];
const rowKey = ([first]: Group) => toolKey(first);
function groupTools(status: AgentInstallStatus, rows = toolRows(status)) {
  const groups = new Map<string, Group>();
  for (const row of rows) {
    const detected = status.tools.some(
      (tool) => toolKey(tool) === toolKey(row) && tool.detected,
    );
    const group =
      detected && sharedSkillTools.includes(row.id)
        ? (row.wsl ?? "") + "/shared"
        : toolKey(row);
    const members = groups.get(group) ?? [];
    members.push(row);
    groups.set(group, members);
  }
  return [...groups.values()];
}

export function AgentSkillInstallDialog({
  status,
  update,
  skill = update?.id,
  installing = false,
  detection = "ready",
  error,
  onRefresh,
  onInstall,
  onCancel,
}: {
  status: AgentInstallStatus;
  skill?: AgentSkillId;
  update?: UpdateGroup;
  installing?: boolean;
  detection?: "checking" | "failed" | "ready";
  error?: string | null;
  onRefresh?: () => void;
  onInstall: (selection: InstallSelection) => void;
  onCancel: () => void;
}) {
  const t = useT();
  const [skills, setSkills] = useState<AgentSkillId[]>(() =>
    skill ? [skill] : [...SKILL_IDS],
  );
  const toolAt = (row: AgentToolTarget) =>
    status.tools.find((tool) => toolKey(tool) === toolKey(row));
  // A version-specific update must never turn into a first install, even
  // when the user clicks Select all. Keep shared tools in the same group.
  const groups = groupTools(status, update?.tools);
  const detected = groups.filter(([row]) => toolAt(row)?.detected);
  const absent = groups.filter(([row]) => !toolAt(row)?.detected);
  const groupStatus = (group: Group) => {
    const tools = group.map(toolAt);
    if (!tools[0]?.detected) return "notDetected";
    if (!skills.length) return "detected";
    const selected = tools.flatMap((tool) =>
      skills.map((id) => tool?.skills.find((item) => item.id === id)),
    );
    if (selected.some((item) => item?.update?.state === "modified"))
      return "updates.modified";
    if (selected.some((item) => item?.update?.state === "available"))
      return "updates.available";
    if (!selected.some((item) => item?.installed)) return "notInstalled";
    if (
      selected.some((item) => !item?.installed) ||
      (skills.includes("astrlink-debug") &&
        tools.some(
          (tool) =>
            tool && missingDebugParts(tool, status.cli_binary).length > 0,
        ))
    )
      return "partial";
    return "installed";
  };
  // Keep manual choices on recheck, even when the installer is opened
  // before the first agent is detected.
  const [chosen, setSelected] = useState<string[] | null>(null);
  const selected =
    chosen ??
    detected
      .filter((group) => groupStatus(group) !== "updates.modified")
      .map(rowKey);
  const picked = detected.filter((group) => selected.includes(rowKey(group)));
  const keys = new Set(picked.flat().map(toolKey));
  const tools = toolRows(status).filter((row) => keys.has(toolKey(row)));
  const updating =
    !!update ||
    (skills.length === 1 &&
      picked.length > 0 &&
      picked.every((group) => groupStatus(group) === "updates.available"));
  const paths =
    skills.length && tools.length
      ? [
          ...new Set([
            ...status.shared_paths,
            ...status.tools
              .filter((tool) => keys.has(toolKey(tool)))
              .flatMap((tool) => tool.skills)
              .filter((item) => skills.includes(item.id))
              .flatMap((item) => item.preview_paths),
          ]),
        ]
      : [];
  const renderGroup = (group: Group) => {
    const [{ wsl }] = group;
    const key = rowKey(group);
    const id =
      "agent-install-" +
      (wsl === null ? "" : "wsl-" + wsl + "-") +
      group.map((row) => row.id).join("-");
    const state = groupStatus(group);
    const disabled = state === "notDetected";
    const names = group
      .map((row) => catalogClientName(skillClientId(row.id)))
      .join(" / ");
    return (
      <DataRow asChild key={key} className="gap-2 px-3 py-2">
        <Label
          htmlFor={id}
          className={
            disabled
              ? "text-muted-foreground"
              : "cursor-pointer text-foreground hover:bg-muted/50"
          }
        >
          <Checkbox
            id={id}
            disabled={disabled}
            checked={!disabled && selected.includes(key)}
            onCheckedChange={(checked) =>
              setSelected(
                checked === true
                  ? [...selected, key]
                  : selected.filter((item) => item !== key),
              )
            }
          />
          <span className="flex shrink-0 -space-x-1.5">
            {group.map((row) => (
              <AgentToolIcon
                key={toolKey(row)}
                id={row.id}
                size={18}
                className="rounded-full bg-card ring-2 ring-card"
              />
            ))}
          </span>
          <span className="min-w-0 flex-1 leading-snug [overflow-wrap:anywhere]">
            {group.length > 1 ? t("agentDebug.sharedTools", { names }) : names}
            {wsl !== null && (
              <span className="ml-1.5 text-muted-foreground">
                {t("agentDebug.wslPlace", { name: wsl })}
              </span>
            )}
          </span>
          {state === "installed" ||
          state === "updates.available" ||
          state === "updates.modified" ||
          state === "partial" ? (
            <StatusBadge tone={state === "installed" ? "positive" : "pending"}>
              {t(`agentDebug.${state}`)}
            </StatusBadge>
          ) : (
            <span className="font-normal text-muted-foreground">
              {t(`agentDebug.${state}`)}
            </span>
          )}
        </Label>
      </DataRow>
    );
  };
  const all = picked.length === detected.length;
  const checking = detection === "checking";
  const canInstall = skills.length > 0 && tools.length > 0;

  return (
    <ConfirmDialog
      open
      scrollBody
      title={
        updating
          ? t("agentDebug.updates.title", {
              name: t(`agentDebug.skills.${skills[0]}.name`),
            })
          : titleFor(skill)
      }
      confirmLabel={
        canInstall
          ? t(
              updating
                ? "agentDebug.updates.confirm"
                : "agentDebug.installSelected",
              { count: tools.length },
            )
          : t(updating ? "agentDebug.updates.update" : "agentDebug.install")
      }
      confirmDisabled={!canInstall || detection !== "ready"}
      pendingLabel={
        installing
          ? t("agentDebug.installing")
          : checking
            ? t("common.checking")
            : undefined
      }
      disabled={installing}
      onCancel={() => !installing && onCancel()}
      onConfirm={() =>
        onInstall({
          skills: SKILL_IDS.filter((id) => skills.includes(id)),
          tools,
        })
      }
      description={
        <div className="grid min-w-0 gap-2.5" inert={installing || checking}>
          {error && (
            <FormMessage
              tone="error"
              className="sticky top-0 z-10 [overflow-wrap:anywhere]"
            >
              {error}
            </FormMessage>
          )}
          {skill ? (
            <p className="text-xs leading-relaxed text-text-secondary">
              {update && (
                <strong className="mr-2 text-foreground tabular-nums">
                  {skillUpdateLabel(update)}
                </strong>
              )}
              {updating
                ? skill === "acp-delegate"
                  ? t("agentDebug.updates.delegateBody")
                  : t("agentDebug.updates.updateBody")
                : skill === "astrlink-private-input"
                  ? t("broker.installBody")
                  : t(`agentDebug.skills.${skill}.scope`)}
            </p>
          ) : (
            <fieldset className="grid min-w-0 gap-1">
              <legend className="mb-1 text-xs font-medium text-foreground">
                {t("agentDebug.selectSkills", {
                  count: skills.length,
                  total: SKILL_IDS.length,
                })}
              </legend>
              <Panel>
                {SKILL_IDS.map((id) => (
                  <DataRow asChild key={id} className="gap-2 px-3 py-2">
                    <Label
                      className="cursor-pointer leading-snug text-foreground hover:bg-muted/50"
                      htmlFor={`agent-skill-${id}`}
                    >
                      <Checkbox
                        id={`agent-skill-${id}`}
                        checked={skills.includes(id)}
                        onCheckedChange={(checked) => {
                          if (detected.length) setSelected(selected);
                          setSkills((prev) =>
                            checked === true
                              ? [...prev, id]
                              : prev.filter((item) => item !== id),
                          );
                        }}
                      />
                      <span className="grid min-w-0 flex-1 items-center gap-x-3 gap-y-0.5 sm:grid-cols-[9rem_minmax(0,1fr)]">
                        <span>{t(`agentDebug.skills.${id}.name`)}</span>
                        <span className="min-w-0 font-normal text-muted-foreground">
                          {t(`agentDebug.skills.${id}.scope`)}
                          {id === "acp-delegate" &&
                            " " + t("agentDebug.delegateApproval")}
                        </span>
                      </span>
                    </Label>
                  </DataRow>
                ))}
              </Panel>
            </fieldset>
          )}
          <div
            className="grid min-w-0 gap-1"
            role="group"
            aria-label={t("agentDebug.selectTools")}
          >
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-foreground">
                {t("agentDebug.selectTools")}
              </span>
              <div className="flex items-center gap-1">
                {detected.length > 0 && (
                  <Button
                    size="sm"
                    type="button"
                    variant="ghost"
                    onClick={() => setSelected(all ? [] : detected.map(rowKey))}
                  >
                    {t(all ? "agentDebug.selectNone" : "agentDebug.selectAll")}
                  </Button>
                )}
                {onRefresh && (
                  <Button
                    size="sm"
                    type="button"
                    variant="ghost"
                    onClick={onRefresh}
                  >
                    {t("agentDebug.refresh")}
                  </Button>
                )}
              </div>
            </div>
            {onRefresh && status.wsl_unchecked.length > 0 && (
              <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]">
                {t("agentDebug.wslUnchecked", {
                  names: status.wsl_unchecked.join(
                    t("agentDebug.partsSeparator"),
                  ),
                })}
              </p>
            )}
            {detected.length ? (
              <Panel>{detected.map(renderGroup)}</Panel>
            ) : (
              <FormMessage>
                {t("agentDebug.noTools", {
                  names: supportedSkillNames(i18n.language),
                })}
              </FormMessage>
            )}
          </div>
          {picked.some(
            (group) => groupStatus(group) === "updates.modified",
          ) && (
            <FormMessage tone="warning">
              {t("agentDebug.localEditsWarning")}
            </FormMessage>
          )}
          <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2">
            {absent.length > 0 && (
              <HelpDisclosure
                title={t("agentDebug.undetectedTools", {
                  count: absent.length,
                })}
              >
                <Panel>{absent.map(renderGroup)}</Panel>
                <p>
                  {t(
                    onRefresh
                      ? "agentDebug.recheckHint"
                      : "agentDebug.undetectedHint",
                  )}
                </p>
              </HelpDisclosure>
            )}
            {paths.length > 0 && (
              <HelpDisclosure title={t("agentDebug.pathsTitle")}>
                {picked.some((group) => group.length > 1) && (
                  <p>{t("agentDebug.sharedSkills")}</p>
                )}
                <ul className="list-disc pl-4 font-mono text-xs text-text-secondary">
                  {paths.map((path) => (
                    <li key={path} className="[overflow-wrap:anywhere]">
                      {path}
                    </li>
                  ))}
                </ul>
              </HelpDisclosure>
            )}
          </div>
          {!skill && (
            <p className="text-xs text-muted-foreground">
              {t("agentDebug.selectionHint")}
            </p>
          )}
        </div>
      }
    />
  );
}
