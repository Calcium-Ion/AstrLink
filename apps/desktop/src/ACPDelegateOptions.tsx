import type { ApprovalPolicy, AgentToolId } from "./agent-install-model";
import {
  catalogClientName,
  sharedSkillNames,
  skillClientId,
} from "./client-catalog";
import { useT } from "./i18n";
import { Label } from "@/components/ui/label";
import { Checkbox } from "@/components/ui/checkbox";
import { SegmentedControl } from "@/components/SegmentedControl";

export function ACPDelegateOptions({
  policy,
  onPolicy,
  client,
  watch,
  onWatch,
  allowReview = true,
  shared = false,
}: {
  policy: ApprovalPolicy;
  onPolicy: (policy: ApprovalPolicy) => void;
  client: AgentToolId;
  watch: boolean;
  onWatch: (v: boolean) => void;
  allowReview?: boolean;
  shared?: boolean;
}) {
  const t = useT();
  return (
    <div className="grid min-w-0 grid-cols-1 gap-2 text-left">
      {allowReview ? (
        <>
          <span className="text-xs font-medium text-foreground">
            {t("acpRelay.delegate.approval")}
          </span>
          <SegmentedControl
            label={t("acpRelay.delegate.approval")}
            value={policy}
            onValueChange={onPolicy}
            options={[
              { value: "manual", label: t("acpRelay.delegate.manual") },
              { value: "caller", label: t("acpRelay.delegate.caller") },
              { value: "ask", label: t("acpRelay.delegate.ask") },
            ]}
          />
          <p className="text-xs leading-relaxed whitespace-pre-line text-text-secondary">
            {t(
              policy === "caller"
                ? "acpRelay.delegate.callerHint"
                : policy === "ask"
                  ? "acpRelay.delegate.askHint"
                  : "acpRelay.delegate.manualHint",
              { tool: catalogClientName(skillClientId(client)) },
            )}
          </p>
        </>
      ) : (
        <p className="text-xs text-text-secondary">
          {t("remoteACP.webReview")}
        </p>
      )}
      {shared && (
        <p className="text-xs text-muted-foreground">
          {t("acpRelay.delegate.sharedPolicy", { names: sharedSkillNames })}
        </p>
      )}
      {client !== "pi" && (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {t(
            client === "claude"
              ? "acpRelay.delegate.claudeHint"
              : client === "codex"
                ? "acpRelay.delegate.codexHint"
                : client === "oi"
                  ? "acpRelay.delegate.oiHint"
                  : "acpRelay.delegate.genericHint",
          )}
        </p>
      )}
      {client === "pi" && (
        <div className="grid gap-1 border-t pt-3">
          <Label className="leading-normal">
            <Checkbox
              checked={watch}
              onCheckedChange={(v) => onWatch(v === true)}
            />
            {t("acpRelay.delegate.watch")}
          </Label>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t("acpRelay.delegate.watchHint")}
          </p>
        </div>
      )}
    </div>
  );
}
