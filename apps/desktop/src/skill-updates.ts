import { useCallback, useEffect, useRef, useState } from "react";
import { missingDebugParts, toolKey } from "./agent-install-model";
import type {
  AgentInstallStatus,
  AgentSkillId,
  AgentToolTarget,
  InstallSelection,
  SkillUpdate,
} from "./agent-install-model";
import { getAgentDebugStatus } from "./bridge";
import { isWebEdition } from "./edition";

export type UpdateGroup = SkillUpdate & {
  id: AgentSkillId;
  key: string;
  tools: AgentToolTarget[];
};

export function inputRenamed({ id, from, to }: UpdateGroup) {
  return id === "astrlink-private-input" && from === to;
}

export function skillUpdateLabel(group: UpdateGroup) {
  return inputRenamed(group)
    ? "api-authorization → astrlink-private-input"
    : `${group.from} → ${group.to}`;
}

export function skillUpdateNotice(group: UpdateGroup) {
  if (inputRenamed(group) && group.state !== "modified")
    return group.state === "updated"
      ? "agentDebug.updates.renamedNotice"
      : "agentDebug.updates.renameAvailableNotice";
  return `agentDebug.updates.${group.state}Notice` as const;
}

export function skillUpdates(status: AgentInstallStatus | null): UpdateGroup[] {
  const groups = new Map<string, UpdateGroup>();
  for (const { id: tool, wsl, skills } of status?.tools ?? []) {
    for (const { id, installed, update } of skills) {
      if (!installed || !update) continue;
      const key = [id, update.state, update.from, update.to].join("/");
      const group = groups.get(key) ?? { id, key, ...update, tools: [] };
      group.tools.push({ id: tool, wsl });
      groups.set(key, group);
    }
  }
  return [...groups.values()];
}

// The installer preserves files edited since the preview, even on success.
export function skillUpdateApplied(
  status: AgentInstallStatus,
  id: AgentSkillId,
  targets: AgentToolTarget[],
) {
  return targets.every((target) => {
    const tool = status.tools.find((item) => toolKey(item) === toolKey(target));
    if (!tool?.detected) return false;
    if (
      id === "astrlink-debug" &&
      missingDebugParts(tool, status.cli_binary).length > 0
    )
      return false;
    const skill = tool.skills.find((item) => item.id === id);
    return (
      skill?.installed && (!skill.update || skill.update.state === "updated")
    );
  });
}

export function selectionApplied(
  status: AgentInstallStatus,
  { skills, tools }: InstallSelection,
) {
  return skills.every((id) => skillUpdateApplied(status, id, tools));
}

// Keep only a version per skill locally. Never persist paths or tool/WSL names.
function unread(group: UpdateGroup, seen: boolean) {
  if (group.state !== "updated") return true;
  try {
    const key = "astrlink.skill.seen." + group.id;
    if (seen) localStorage.setItem(key, group.to);
    const previous =
      group.id === "astrlink-private-input" && !inputRenamed(group)
        ? localStorage.getItem("astrlink.skill.seen.api-authorization")
        : null;
    return !seen && (localStorage.getItem(key) ?? previous) !== group.to;
  } catch {
    return !seen;
  }
}

export function useSkillUpdates() {
  const [notices, setNotices] = useState<UpdateGroup[]>([]);
  // Undefined during detection, null if the startup check failed.
  const [skillStatus, setSkillStatus] = useState<AgentInstallStatus | null>();
  const refreshed = useRef(false);
  const onStatus = useCallback(
    (status: AgentInstallStatus, seen: boolean | AgentSkillId = true) => {
      refreshed.current = true;
      setSkillStatus(status);
      // Updating one skill in its own settings must leave unrelated notices unread.
      setNotices(
        skillUpdates(status).filter((group) =>
          unread(group, seen === true || seen === group.id),
        ),
      );
    },
    [],
  );
  useEffect(() => {
    if (isWebEdition) return;
    let active = true;
    // Check once after native startup sync. Refreshes from the tools page
    // take precedence, including a manual install or removal while waiting.
    void getAgentDebugStatus()
      .then((status) => {
        if (active && !refreshed.current) onStatus(status, false);
      })
      .catch(() => {
        // The guide and tools page both let the user retry detection.
        if (active && !refreshed.current) setSkillStatus(null);
      });
    return () => {
      active = false;
    };
  }, [onStatus]);
  return { notices, onStatus, skillStatus };
}
