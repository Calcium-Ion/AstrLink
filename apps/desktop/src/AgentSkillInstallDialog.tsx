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
  debugSkills,
  installableSkills,
  missingParts,
  toolKey,
  toolRows,
  type AgentInstallStatus,
  type AgentSkillId,
  type AgentToolTarget,
} from "./agent-install-model";
import {
  catalogClientName,
  sharedSkillTools,
  skillClientId,
  supportedSkillNames,
} from "./client-catalog";
import { i18n, useT } from "./i18n";
import { notify } from "./notify";
import { skillUpdateLabel, type UpdateGroup } from "./skill-updates";

export interface InstallSelection {
  skills: AgentSkillId[];
  tools: AgentToolTarget[];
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
}: {
  skill: AgentSkillId;
  onClose: () => void;
  onStatus: (status: AgentInstallStatus, seen: boolean) => void;
}) {
  const t = useT();
  const [status, setStatus] = useState<AgentInstallStatus | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let active = true;
    void getAgentDebugStatus().then(
      (next) => {
        if (active) setStatus(next);
      },
      () => {
        if (active) setFailed(true);
      },
    );
    return () => {
      active = false;
    };
  }, [attempt]);
  const install = async ({ skills, tools }: InstallSelection) => {
    onClose();
    try {
      await installAgentDebug(skills, tools);
      notify.success(i18n.t("agentDebug.notifyInstalled"));
    } catch (error) {
      notify.error(
        error instanceof Error ? error.message : i18n.t("agentDebug.failed"),
      );
      return;
    }
    void getAgentDebugStatus().then(
      (next) => onStatus(next, false),
      () => notify.error(i18n.t("agentDebug.failed")),
    );
  };
  if (!status)
    return (
      <ConfirmDialog
        open
        title={titleFor(skill)}
        description={failed ? t("agentDebug.failed") : t("common.checking")}
        onCancel={onClose}
        confirmLabel={failed ? t("common.retry") : t("common.checking")}
        confirmDisabled={!failed}
        onConfirm={() => {
          setFailed(false);
          setAttempt((n) => n + 1);
        }}
      />
    );
  return (
    <AgentSkillInstallDialog
      status={status}
      skill={skill}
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
  onInstall,
  onCancel,
}: {
  status: AgentInstallStatus;
  skill?: AgentSkillId;
  update?: UpdateGroup;
  onInstall: (selection: InstallSelection) => void;
  onCancel: () => void;
}) {
  const t = useT();
  const [skills, setSkills] = useState<AgentSkillId[]>(() =>
    skill ? [skill] : [...debugSkills],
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
            tool &&
            missingParts(tool).some(
              (part) => part === "guard" || part === "cliAccess",
            ),
        ))
    )
      return "partial";
    return "installed";
  };
  const [selected, setSelected] = useState(() =>
    detected
      .filter((group) => groupStatus(group) !== "updates.modified")
      .map(rowKey),
  );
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
            checked={selected.includes(key)}
            onCheckedChange={(checked) =>
              setSelected((prev) =>
                checked === true
                  ? [...prev, key]
                  : prev.filter((item) => item !== key),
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
  const all = selected.length === detected.length;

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
      confirmLabel={t(
        updating ? "agentDebug.updates.confirm" : "agentDebug.installSelected",
        { count: tools.length },
      )}
      confirmDisabled={!skills.length || !tools.length}
      onCancel={onCancel}
      onConfirm={() =>
        onInstall({
          skills: SKILL_IDS.filter((id) => skills.includes(id)),
          tools,
        })
      }
      description={
        <div className="grid min-w-0 gap-2.5">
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
                {t("agentDebug.selectSkills")}
              </legend>
              <Panel>
                {installableSkills.map((id) => (
                  <DataRow asChild key={id} className="gap-2 px-3 py-2">
                    <Label
                      className="cursor-pointer leading-snug text-foreground hover:bg-muted/50"
                      htmlFor={`agent-skill-${id}`}
                    >
                      <Checkbox
                        id={`agent-skill-${id}`}
                        checked={skills.includes(id)}
                        onCheckedChange={(checked) =>
                          setSkills((prev) =>
                            checked === true
                              ? [...prev, id]
                              : prev.filter((item) => item !== id),
                          )
                        }
                      />
                      <span className="grid min-w-0 flex-1 items-center gap-x-3 gap-y-0.5 sm:grid-cols-[9rem_minmax(0,1fr)]">
                        <span>{t(`agentDebug.skills.${id}.name`)}</span>
                        <span className="min-w-0 font-normal text-muted-foreground">
                          {t(`agentDebug.skills.${id}.scope`)}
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
            </div>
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
              {t("agentDebug.overwriteWarning")}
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
                <p>{t("agentDebug.undetectedHint")}</p>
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
