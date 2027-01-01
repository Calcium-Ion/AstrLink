import { SKILL_IDS } from "@/agent-install-model";
import { useT } from "@/i18n";
import { HelpPopover } from "@/components/HelpPopover";

export function AgentSkillPermissions() {
  const t = useT();
  return (
    <HelpPopover label={t("agentDebug.permissionsTitle")} size="wide">
      <div className="grid gap-2">
        <p>{t("agentDebug.permissionsBody")}</p>
        <p>{t("agentDebug.installScopeHosts")}</p>
        <p>{t("agentDebug.delegateApproval")}</p>
        <p>{t("agentDebug.inputPermission")}</p>
      </div>
    </HelpPopover>
  );
}

export function AgentSkillScope() {
  const t = useT();
  return (
    <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
      {t("agentDebug.installScopeTitle")}
      <HelpPopover label={t("agentDebug.installScopeTitle")} size="wide">
        <div className="grid gap-2">
          <p>{t("agentDebug.installScopeBody")}</p>
          {SKILL_IDS.map((id) => (
            <p key={id}>
              <strong>{t(`agentDebug.skills.${id}.name`)}</strong>{" "}
              {t(`agentDebug.skills.${id}.scope`)}
            </p>
          ))}
        </div>
      </HelpPopover>
    </span>
  );
}
