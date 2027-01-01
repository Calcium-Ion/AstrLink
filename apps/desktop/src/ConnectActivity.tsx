import { useState } from "react";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { FormMessage } from "@/components/FormMessage";
import { Shredder as Trash2 } from "@/components/icons";
import { DataRow } from "@/components/DataRow";
import { EmptyState } from "@/components/EmptyState";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatusDot } from "@/components/StatusDot";
import { Button } from "@/components/ui/button";
import { currentLocale, useT } from "./i18n";
import type { ConnectActivityItem } from "./connect-model";

const categories = ["sync", "update", "member"] as const;
function category(kind: string) {
  return kind.startsWith("sync.")
    ? "sync"
    : kind.startsWith("update.")
      ? "update"
      : "member";
}

// Only known event codes get a translation. Never render arbitrary host text.
const events = [
  "group.created",
  "group.joined",
  "group.changed",
  "group.rekeyed",
  "session.opened",
  "session.rejected",
  "sync.applied",
  "sync.pending",
  "sync.failed",
  "update.started",
  "update.succeeded",
  "update.failed",
];

function ActivityRows({ items }: { items: ConnectActivityItem[] }) {
  const t = useT();
  const format = new Intl.DateTimeFormat(currentLocale(), {
    dateStyle: "short",
    timeStyle: "short",
  });
  if (!items.length)
    return (
      <EmptyState
        className="m-3"
        variant="inline"
        title={t("connect.noActivity")}
      />
    );
  return items.map(({ kind, at }, index) => {
    const time = Date.parse(at);
    return (
      <DataRow key={index} className="flex-wrap gap-2 text-xs">
        <StatusDot
          tone={
            kind.endsWith(".failed") || kind === "session.rejected"
              ? "negative"
              : "neutral"
          }
        />
        <span>
          {events.includes(kind)
            ? t(`connect.event.${kind}`)
            : t(`connect.category.${category(kind)}`)}
        </span>
        {Number.isFinite(time) && (
          <time
            dateTime={at}
            className="ml-auto text-muted-foreground tabular-nums"
          >
            {format.format(time)}
          </time>
        )}
      </DataRow>
    );
  });
}

export function RecentActivity({
  items,
  deviceId,
  onOpen,
}: {
  items: ConnectActivityItem[];
  deviceId: string;
  onOpen: () => void;
}) {
  const t = useT();
  const recent = items.filter(
    (item) => "device_id" in item && item.device_id === deviceId,
  );
  const scoped = items.some((item) => "device_id" in item);
  return (
    <Panel>
      <PanelHeader
        size="sm"
        actions={
          <Button size="sm" variant="link" onClick={onOpen}>
            {t("connect.tabs.activity")}
          </Button>
        }
      >
        <strong>{t("connect.recent")}</strong>
        {!scoped && items.length > 0 && (
          <span className="ml-2 text-xs text-muted-foreground">
            {t("connect.groupActivity")}
          </span>
        )}
      </PanelHeader>
      <ActivityRows items={(scoped ? recent : items).slice(0, 4)} />
    </Panel>
  );
}

export function ConnectActivity({
  items,
  onClear,
  clearDisabled,
}: {
  items: ConnectActivityItem[];
  onClear?: () => Promise<void>;
  clearDisabled?: boolean;
}) {
  const t = useT();
  const [filter, setFilter] = useState<"all" | (typeof categories)[number]>(
    "all",
  );
  const [confirming, setConfirming] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [clearFailed, setClearFailed] = useState(false);
  const disabled = clearDisabled || items.length === 0 || clearing;
  async function clear() {
    if (!onClear || disabled) return;
    setClearing(true);
    setClearFailed(false);
    try {
      await onClear();
    } catch {
      setClearFailed(true);
    } finally {
      setClearing(false);
      setConfirming(false);
    }
  }
  return (
    <Panel className="flex h-full min-h-0 flex-col">
      <PanelHeader
        size="sm"
        actions={
          onClear && (
            <Button
              variant="ghost"
              size="sm"
              disabled={disabled}
              aria-label={t("connect.clearActivity")}
              title={t("connect.clearActivity")}
              onClick={() => setConfirming(true)}
            >
              <Trash2 aria-hidden="true" />
              <span className="@max-[480px]/workspace-surface:hidden">
                {t("connect.clearActivity")}
              </span>
            </Button>
          )
        }
      >
        <SegmentedControl
          scrollable
          label={t("connect.tabs.activity")}
          value={filter}
          onValueChange={setFilter}
          options={[
            { value: "all", label: t("common.all") },
            ...categories.map((value) => ({
              value,
              label: t(`connect.category.${value}`),
            })),
          ]}
        />
      </PanelHeader>
      {clearFailed && (
        <FormMessage tone="error" className="m-3">
          {t("connect.failed")}
        </FormMessage>
      )}
      <PanelBody className="p-0">
        <ActivityRows
          items={items.filter(
            (item) => filter === "all" || category(item.kind) === filter,
          )}
        />
      </PanelBody>
      <ConfirmDialog
        open={confirming}
        title={t("connect.clearActivityTitle")}
        description={t("connect.clearActivityBody")}
        confirmLabel={t("connect.clearActivityConfirm")}
        pendingLabel={clearing ? t("connect.clearingActivity") : undefined}
        destructive
        disabled={clearing}
        confirmDisabled={disabled}
        onCancel={() => setConfirming(false)}
        onConfirm={() => void clear()}
      />
    </Panel>
  );
}
