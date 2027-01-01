import { useEffect, useState } from "react";
import { ChoiceCard } from "@/components/ChoiceCard";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { DataRow } from "@/components/DataRow";
import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { Panel } from "@/components/Panel";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { RadioGroup } from "@/components/ui/radio-group";
import {
  planConnectBatchUpdate,
  startConnectBatchUpdate,
} from "./connect-bridge";
import {
  batchSkipReason,
  batchStrategies,
  type BatchUpdateItem,
  type BatchUpdateStrategy,
} from "./connect-model";
import { useT } from "./i18n";
import { notify } from "./notify";
import type { ConnectActions } from "./use-connect";

export function ConnectBatchUpdateDialog({
  snapshot,
  busy,
  run,
  deviceId,
  onStarted,
  onClose,
}: ConnectActions & {
  deviceId?: string;
  onStarted: (items: BatchUpdateItem[]) => void;
  onClose: () => void;
}) {
  const t = useT();
  const [strategy, setStrategy] = useState<BatchUpdateStrategy>("native");
  const [queue, setQueue] = useState(false);
  const [excluded, setExcluded] = useState<string[]>([]);
  const [plan, setPlan] = useState<{
    key: string;
    items: BatchUpdateItem[] | null;
  }>();
  const peers = snapshot.peers.filter(
    (peer) => !deviceId || deviceId === peer.device_id,
  );
  const ids = JSON.stringify(peers.map((peer) => peer.device_id));
  const key = JSON.stringify([
    strategy,
    snapshot.group_id,
    snapshot.local_version,
    peers.map((peer) => [
      peer.device_id,
      peer.online,
      peer.version,
      peer.channel,
      peer.install_capability,
      peer.allow_remote_update,
    ]),
  ]);
  useEffect(() => {
    let stale = false;
    const targets: string[] = JSON.parse(ids);
    if (!targets.length) {
      setPlan({ key, items: null });
      return;
    }
    setPlan(undefined);
    void planConnectBatchUpdate(strategy, targets).then(
      (result) => {
        if (!stale) setPlan({ key, items: result.devices });
      },
      () => {
        if (!stale) setPlan({ key, items: null });
      },
    );
    return () => {
      stale = true;
    };
  }, [ids, key, strategy]);
  const items = plan?.key === key ? plan.items : undefined;
  const rows = peers.map((peer) => {
    const item = items?.find((target) => target.device_id === peer.device_id);
    const skip = batchSkipReason(peer, item, queue);
    return {
      peer,
      item,
      skip,
      checked: !skip && !excluded.includes(peer.device_id),
    };
  });
  const selected = rows
    .filter((row) => row.checked)
    .map((row) => row.peer.device_id);
  const start = async () => {
    const done = await run(async () => {
      const result = await startConnectBatchUpdate(strategy, selected, queue);
      onStarted(result.devices);
      const failed = result.devices.filter((item) => item.error);
      if (failed.length)
        notify.warning(t("connect.batch.failed", { count: failed.length }));
      else notify.success(t("connect.batch.sent"));
    });
    if (done) onClose();
  };
  return (
    <ConfirmDialog
      open
      scrollBody
      title={t("connect.batch.title")}
      onCancel={onClose}
      onConfirm={() => void start()}
      disabled={busy}
      confirmDisabled={
        !selected.length || !items || snapshot.local_role !== "primary"
      }
      confirmLabel={t("connect.batch.start", { count: selected.length })}
      description={
        <div className="grid gap-3">
          <p>{t("connect.batch.hint")}</p>
          <RadioGroup
            aria-label={t("connect.batch.strategy")}
            value={strategy}
            disabled={busy}
            className="grid-cols-2 gap-1.5"
            onValueChange={(value) => setStrategy(value as BatchUpdateStrategy)}
          >
            {batchStrategies.map((option) => (
              <ChoiceCard
                key={option}
                selected={strategy === option}
                label={t(`connect.batch.${option}`)}
                className="items-center p-2"
                disabled={busy}
                value={option}
              />
            ))}
          </RadioGroup>
          {strategy === "preview" && (
            <FormMessage tone="warning">
              {t("connect.batch.warning")}
            </FormMessage>
          )}
          {items === undefined ? (
            <LoadingState label={t("common.loading")} />
          ) : items === null ? (
            <FormMessage tone="error">{t("connect.failed")}</FormMessage>
          ) : (
            <Panel>
              {rows.map(({ peer, item, skip, checked }) => (
                <DataRow key={peer.device_id} asChild>
                  <Label className="flex-wrap gap-2 py-2">
                    <Checkbox
                      aria-label={peer.name}
                      checked={checked}
                      disabled={busy || !!skip}
                      onCheckedChange={(value) =>
                        setExcluded((prev) =>
                          value === true
                            ? prev.filter((id) => id !== peer.device_id)
                            : [...prev, peer.device_id],
                        )
                      }
                    />
                    <span className="min-w-0 flex-1 truncate" title={peer.name}>
                      {peer.name}
                    </span>
                    {!peer.online && <span>{t("connect.offline")}</span>}
                    <span className="font-mono">
                      {peer.version}
                      {item?.target_version &&
                        item.target_version !== peer.version &&
                        ` → ${item.target_version}`}
                    </span>
                    {skip && skip !== "offline" && (
                      <span className="text-muted-foreground">
                        {peer.platform === "linux" &&
                          skip === "local_auth_required" &&
                          ".deb · "}
                        {t(`connect.batch.${skip}`)}
                      </span>
                    )}
                  </Label>
                </DataRow>
              ))}
            </Panel>
          )}
          <Label className="leading-normal">
            <Checkbox
              checked={queue}
              disabled={busy}
              onCheckedChange={(value) => setQueue(value === true)}
            />
            {t("connect.batch.queue")}
          </Label>
        </div>
      }
    />
  );
}
