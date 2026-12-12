import { useEffect, useState } from "react";
import { useT } from "./i18n";
import { listRequestRecords } from "./bridge";
import {
  catalogClientName,
  skillToolIds,
  skillClientId,
  sharedSkillTools,
  sharedSkillNames,
} from "./client-catalog";
import type { AgentToolId } from "./agent-install-model";
import {
  skillCommand,
  skillDirectory,
  skillEvidence,
  skillEvidenceFor,
  skillZip,
  type SkillShell,
} from "./remote-acp-model";
import { PageHeader } from "./PageHeader";
import { Button } from "@/components/ui/button";
import { ClientMark } from "@/components/ClientMark";
import { CopyableValue } from "@/components/CopyableValue";
import { Panel, PanelHeader, PanelBody } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatusBadge } from "@/components/StatusBadge";
import { FormMessage } from "@/components/FormMessage";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import {
  Select,
  SelectTrigger,
  SelectContent,
  SelectValue,
  SelectItem,
} from "@/components/ui/select";
import { RefreshCw } from "@/components/icons";

export function WebAgentTools({ onACP }: { onACP: () => void }) {
  const t = useT();
  const [selected, setTool] = useState<AgentToolId>();
  const [shell, setShell] = useState<SkillShell>(
    /Windows/i.test(navigator.userAgent) ? "windows" : "posix",
  );
  const [evidence, setEvidence] = useState<ReturnType<typeof skillEvidence>>();
  const [failure, setFailure] = useState(false);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    let live = true;
    setFailure(false);
    void listRequestRecords({ limit: 100 })
      .then((result) => {
        if (!live) return;
        setEvidence(skillEvidence(result.items));
      })
      .catch(() => {
        if (live) setFailure(true);
      });
    return () => {
      live = false;
    };
  }, [refresh]);
  const tool =
    selected ??
    skillToolIds.find(
      (id) => skillClientId(id) === evidence?.keys().next().value,
    ) ??
    "claude";
  const name = catalogClientName(skillClientId(tool));
  const origin = window.location.origin;
  const evidenceForSelection = skillEvidenceFor(evidence ?? new Map(), tool);
  const shared = sharedSkillTools.includes(tool);
  function clientOption(id: AgentToolId) {
    const observed =
      !failure && evidence ? skillEvidenceFor(evidence, id) : undefined;
    return (
      <>
        <ClientMark client={skillClientId(id)} size={18} />
        <span className="min-w-0 flex-1 truncate text-left">
          {catalogClientName(skillClientId(id))}
        </span>
        <StatusBadge tone={observed?.listed ? "positive" : "neutral"}>
          {t(
            failure
              ? "webSkills.unknown"
              : observed?.listed
                ? "webSkills.listed"
                : observed
                  ? "webSkills.absent"
                  : "webSkills.waiting",
          )}
        </StatusBadge>
      </>
    );
  }
  const refreshButton = (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={t("webSkills.refresh")}
      onClick={() => setRefresh((n) => n + 1)}
    >
      <RefreshCw />
    </Button>
  );
  return (
    <div className="flex h-full min-h-0 flex-col gap-2 overflow-hidden">
      <PageHeader
        title={t("nav.agentTools")}
        description={t("webSkills.description")}
        actions={
          <Button variant="outline" size="sm" onClick={onACP}>
            {t("webSkills.toAcp")}
          </Button>
        }
      />
      <div className="min-h-0 flex-1">
        <SplitWorkspace className="grid-rows-[auto_minmax(0,1fr)] overflow-hidden @[720px]:grid-cols-[minmax(16rem,2fr)_minmax(0,3fr)]">
          <div className="flex min-w-0 items-center gap-2 @[720px]:hidden">
            <Select
              value={tool}
              onValueChange={(v) => setTool(v as AgentToolId)}
            >
              <SelectTrigger
                className="min-w-0 flex-1"
                aria-label={t("webSkills.target")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {skillToolIds.map((id) => (
                  <SelectItem key={id} value={id}>
                    <span className="flex min-w-0 items-center gap-2">
                      {clientOption(id)}
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {refreshButton}
          </div>
          <Panel className="hidden min-h-0 flex-col @[720px]:flex">
            <PanelHeader actions={refreshButton}>
              <h2 className="text-sm font-semibold">{t("webSkills.target")}</h2>
            </PanelHeader>
            <PanelBody className="p-2">
              {skillToolIds.map((id) => {
                return (
                  <Button
                    type="button"
                    key={id}
                    variant={tool === id ? "secondary" : "ghost"}
                    aria-pressed={id === tool}
                    className="h-auto w-full justify-start gap-2 py-3"
                    onClick={() => setTool(id)}
                  >
                    {clientOption(id)}
                  </Button>
                );
              })}
              <p className="p-2 text-xs leading-relaxed text-muted-foreground">
                {t("webSkills.evidence")}
              </p>
            </PanelBody>
          </Panel>
          <Panel className="flex min-h-0 flex-col">
            <PanelHeader
              actions={
                <Button asChild size="sm" variant="outline">
                  <a href={skillZip} download>
                    {t("webSkills.download")}
                  </a>
                </Button>
              }
            >
              <h2 className="text-sm font-semibold">
                {t("webSkills.install", { name })}
              </h2>
            </PanelHeader>
            <PanelBody className="grid grid-cols-1 content-start gap-3">
              <p className="text-xs leading-relaxed text-text-secondary">
                {t("webSkills.where", { path: "~/" + skillDirectory(tool) })}{" "}
                {shared &&
                  t("webSkills.shared", {
                    names: sharedSkillNames,
                  })}
              </p>
              <p className="text-xs leading-relaxed text-muted-foreground @[720px]:hidden">
                {t("webSkills.evidence")}
              </p>
              {!failure && evidenceForSelection && (
                <p className="text-xs text-muted-foreground">
                  {t("webSkills.checked", {
                    time: new Date(evidenceForSelection.at).toLocaleString(),
                  })}
                </p>
              )}
              {location.protocol !== "https:" && (
                <FormMessage tone="warning">{t("webSkills.http")}</FormMessage>
              )}
              <CopyableValue
                variant="block"
                label={t("webSkills.prompt")}
                value={t("webSkills.promptBody", {
                  name,
                  url: new URL(skillZip, origin).href,
                  path: "~/" + skillDirectory(tool),
                })}
                placeholder=""
                copyLabel={t("webSkills.copyPrompt")}
              />
              <SegmentedControl
                label={t("webSkills.shell")}
                value={shell}
                onValueChange={setShell}
                options={[
                  { value: "posix", label: "macOS / Linux" },
                  { value: "windows", label: "PowerShell" },
                ]}
              />
              <CopyableValue
                variant="block"
                label={t("webSkills.command")}
                value={skillCommand(origin, tool, shell)}
                placeholder=""
                copyLabel={t("webSkills.copyCommand")}
              />
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t("webSkills.next")}
              </p>
            </PanelBody>
          </Panel>
        </SplitWorkspace>
      </div>
    </div>
  );
}
