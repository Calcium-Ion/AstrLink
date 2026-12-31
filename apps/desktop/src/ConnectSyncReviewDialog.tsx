import { ConfirmDialog } from "@/components/ConfirmDialog";
import { DataRow } from "@/components/DataRow";
import { Panel } from "@/components/Panel";
import { Button } from "@/components/ui/button";
import { scopeKeys, type ConnectPendingSyncProposal } from "./connect-model";
import { useT } from "./i18n";

export function ConnectSyncReviewDialog({
  proposal,
  busy,
  onClose,
  onResolve,
}: {
  proposal: ConnectPendingSyncProposal;
  busy: boolean;
  onClose: () => void;
  onResolve: (approve: boolean) => void;
}) {
  const t = useT();
  const { preview } = proposal;
  return (
    <ConfirmDialog
      open
      title={t("connect.review.title")}
      confirmLabel={t("connect.review.approve")}
      disabled={busy}
      onConfirm={() => onResolve(true)}
      onCancel={onClose}
      secondaryAction={
        <Button
          variant="outline"
          disabled={busy}
          onClick={() => onResolve(false)}
        >
          {t("connect.review.reject")}
        </Button>
      }
      description={
        <>
          <p>{t("connect.review.hint")}</p>
          <Panel>
            {scopeKeys.map((key) => (
              <DataRow key={key}>
                {t(`settings.sync.scope.${key}`)}{" "}
                <strong className="ml-auto tabular-nums">{preview[key]}</strong>
              </DataRow>
            ))}
            <DataRow className="flex-wrap">
              {t("connect.review.totals", preview)}
            </DataRow>
          </Panel>
        </>
      }
    />
  );
}
