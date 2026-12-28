import { useCallback, useEffect, useRef, useState } from "react";
import type {
  AgentInstallStatus,
  AgentSkillId,
  AgentToolTarget,
  SkillUpdate,
} from "./agent-install-model";
import { getAgentDebugStatus } from "./bridge";
import { isWebEdition } from "./edition";

type UpdateGroup = SkillUpdate & {
  id: AgentSkillId;
  key: string;
  tools: AgentToolTarget[];
};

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

// Keep only a version per skill locally. Never persist paths or tool/WSL names.
function unread(group: UpdateGroup, seen: boolean) {
  if (group.state !== "updated") return true;
  try {
    const key = "astrlink.skill.seen." + group.id;
    if (seen) localStorage.setItem(key, group.to);
    return !seen && localStorage.getItem(key) !== group.to;
  } catch {
    return !seen;
  }
}

export function useSkillUpdates() {
  const [notices, setNotices] = useState<UpdateGroup[]>([]);
  const refreshed = useRef(false);
  const onStatus = useCallback((status: AgentInstallStatus, seen = true) => {
    refreshed.current = true;
    setNotices(skillUpdates(status).filter((group) => unread(group, seen)));
  }, []);
  useEffect(() => {
    if (isWebEdition) return;
    let active = true;
    // Check once after native startup sync. Refreshes from the tools page
    // take precedence, including a manual install or removal while waiting.
    void getAgentDebugStatus()
      .then((status) => {
        if (active && !refreshed.current)
          setNotices(
            skillUpdates(status).filter((group) => unread(group, false)),
          );
      })
      .catch(() => {
        /* The tools page exposes detection errors and a retry. */
      });
    return () => {
      active = false;
    };
  }, []);
  return { notices, onStatus };
}
