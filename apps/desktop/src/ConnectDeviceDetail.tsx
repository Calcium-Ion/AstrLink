import { useState, type Ref } from "react";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { DataRow } from "@/components/DataRow";
import { Field } from "@/components/Field";
import { Input } from "@/components/ui/input";
import { FormMessage } from "@/components/FormMessage";
import { IconButton } from "@/components/IconButton";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { SettingSwitchRow } from "@/components/SettingRow";
import { StatusBadge } from "@/components/StatusBadge";
import { ArrowLeft, Fingerprint, SquarePen } from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { cn } from "@/lib/utils";
import { RecentActivity } from "./ConnectActivity";
import { RoleCards, ScopeFields } from "./ConnectScope";
import { ConnectSyncReviewDialog } from "./ConnectSyncReviewDialog";
import {
  cancelConnectRemoteUpdate,
  removeConnectDevice,
  resolveConnectSyncProposal,
  setConnectDeviceRole,
  setConnectDeviceRoutePreference,
  setConnectDeviceScope,
  renameConnectDevice,
  updateConnectSettings,
} from "./connect-bridge";
import {
  rolePresetScope,
  effectiveSyncScope,
  enabledScopeKeys,
  queuedTargetStrategy,
  scopeKeys,
  type ConnectRole,
  routes,
  updateBlock,
  updateStage,
  updateStages,
  type ConnectPeerView,
} from "./connect-model";
import { useT } from "./i18n";
import type { ConnectActions } from "./use-connect";

export type DetailActions = ConnectActions & {
  onActivity: () => void;
  onSync: (peer?: ConnectPeerView) => void;
  onBatch: (id: string) => void;
  onOpenUpdates?: () => void;
  operations: ReadonlyMap<string, string>;
};
type DetailProps = DetailActions & { peer: ConnectPeerView; local: boolean };

function RemoteInputApproval({ snapshot, busy, run }: ConnectActions) {
  const t = useT();
  const [confirming, setConfirming] = useState(false);
  const disabled = busy || snapshot.paused;
  const setApproval = (enabled: boolean) =>
    run(() =>
      updateConnectSettings({ local_allow_remote_input_approval: enabled }),
    );
  return (
    <>
      <SettingSwitchRow
        label={t("connect.allowRemoteInputApproval")}
        hint={t("connect.allowRemoteInputApprovalHint")}
        checked={!!snapshot.local_allow_remote_input_approval}
        disabled={disabled}
        onCheckedChange={(checked) => {
          if (checked) setConfirming(true);
          else void setApproval(false);
        }}
      />
      <ConfirmDialog
        open={confirming}
        tone="warning"
        title={t("connect.allowRemoteInputApproval")}
        description={<p>{t("connect.allowRemoteInputApprovalBody")}</p>}
        confirmLabel={t("common.confirm")}
        confirmDisabled={disabled}
        onCancel={() => setConfirming(false)}
        onConfirm={async () => {
          if (await setApproval(true)) setConfirming(false);
        }}
      />
    </>
  );
}

function VersionPanel({
  peer,
  local,
  onOpenUpdates,
  onBatch,
  operations,
  busy,
  run,
  snapshot,
}: DetailProps) {
  const t = useT();
  const [allowingUpdates, setAllowingUpdates] = useState(false);
  const block = updateBlock(peer);
  const stage = updateStage(peer);
  const operation = peer.update_operation_id || operations.get(peer.device_id);
  const primary = snapshot.local_role === "primary";
  const queued = !!peer.queued_update_target;
  const queuedStrategy = queuedTargetStrategy(peer.queued_update_target);
  const target = queued
    ? queuedStrategy
      ? t(`connect.batch.${queuedStrategy}`)
      : peer.queued_update_target
    : peer.update_target;
  return (
    <Panel>
      <PanelHeader
        size="sm"
        actions={
          local ? (
            <Button
              size="sm"
              variant="link"
              disabled={!onOpenUpdates}
              onClick={onOpenUpdates}
            >
              {t("connect.idleUpdates")}
            </Button>
          ) : (
            <Button
              size="sm"
              variant="outline"
              disabled={busy || !primary || !!block}
              onClick={() => onBatch(peer.device_id)}
            >
              {t("connect.update")}
            </Button>
          )
        }
      >
        <strong>{t("connect.version")}</strong>
      </PanelHeader>
      <DataRow className="flex-wrap gap-2 py-2">
        <strong className="break-all font-mono">{peer.version || "—"}</strong>
        {peer.channel && (
          <Badge variant="secondary">
            {t(`connect.channel.${peer.channel}`)}
          </Badge>
        )}
        {peer.platform && (
          <span className="text-xs text-muted-foreground">
            {peer.platform} · {peer.arch}
          </span>
        )}
        {!local && block && block !== "active" && (
          <span className="text-xs text-warning-foreground">
            {peer.platform === "linux" &&
              block === "local_auth_required" &&
              ".deb · "}
            {t(`connect.batch.${block}`)}
          </span>
        )}
        {peer.busy_requests > 0 && (
          <span className="text-xs text-muted-foreground">
            {t("connect.busy", { count: peer.busy_requests })}
          </span>
        )}
        {!queued && stage < 0 && peer.update_state && (
          <StatusBadge
            tone={
              peer.update_state === "failed" ||
              peer.update_state === "recovery_required"
                ? "negative"
                : peer.update_state === "succeeded"
                  ? "positive"
                  : "neutral"
            }
          >
            {t(`connect.progress.${peer.update_state}`)} {target}
          </StatusBadge>
        )}
        {(stage >= 0 || queued) && (
          <>
            <div className="flex basis-full items-center gap-2">
              <span className="text-xs">
                {t(
                  queued
                    ? "connect.progress.queued"
                    : `connect.progress.${peer.update_state}`,
                )}{" "}
                {target}
              </span>
              <Button
                size="sm"
                variant="outline"
                className="ml-auto"
                disabled={
                  !primary ||
                  busy ||
                  !operation ||
                  peer.update_state === "restarting"
                }
                onClick={() =>
                  operation &&
                  void run(() =>
                    cancelConnectRemoteUpdate(peer.device_id, operation),
                  )
                }
              >
                {t("connect.cancelUpdate")}
              </Button>
            </div>
            {!queued && (
              <Progress
                aria-label={t("connect.version")}
                value={(100 * (stage + 1)) / updateStages.length}
              />
            )}
          </>
        )}
      </DataRow>
      <SettingSwitchRow
        label={t("connect.allowUpdates")}
        checked={peer.allow_remote_update}
        disabled={busy || !local || !snapshot.group_id}
        hint={!local ? t("connect.onTarget") : undefined}
        onCheckedChange={(checked) => {
          if (checked) setAllowingUpdates(true);
          else
            void run(() =>
              updateConnectSettings({ local_allow_remote_update: false }),
            );
        }}
      />
      {local && !!snapshot.group_id && primary && (
        <RemoteInputApproval
          key={snapshot.group_id}
          snapshot={snapshot}
          busy={busy}
          run={run}
        />
      )}
      <ConfirmDialog
        open={allowingUpdates}
        tone="warning"
        title={t("connect.allowUpdates")}
        description={
          <p className="break-words">
            {t("connect.allowUpdatesBody", { name: peer.name })}
          </p>
        }
        confirmLabel={t("common.confirm")}
        confirmDisabled={busy || !local || !snapshot.group_id}
        onCancel={() => setAllowingUpdates(false)}
        onConfirm={() =>
          void run(() =>
            updateConnectSettings({ local_allow_remote_update: true }),
          ).then((done) => {
            if (done) setAllowingUpdates(false);
          })
        }
      />
    </Panel>
  );
}

type SyncChange =
  | { kind: "role"; role: ConnectRole }
  | { kind: "sensitive"; key: "credentials" | "tokens" }
  | { kind: "automatic" };

function SyncPanel({ peer, local, snapshot, busy, run }: DetailProps) {
  const t = useT();
  const [review, setReview] = useState<string>();
  const [change, setChange] = useState<SyncChange>();
  const primary = snapshot.local_role === "primary";
  const lastPrimary =
    local && primary && !snapshot.peers.some((item) => item.role === "primary");
  const roleLocked = !primary || lastPrimary;
  const scopeLocked = !snapshot.group_id || (!local && !primary);
  const changeLocked =
    change?.kind === "role"
      ? roleLocked
      : change?.kind === "sensitive"
        ? scopeLocked || (change.key === "credentials" && !peer.scope.services)
        : !local || peer.role !== "restricted";
  const applyChange = async () => {
    if (busy || !change || changeLocked) return;
    const done = await run(() => {
      switch (change.kind) {
        case "role":
          return setConnectDeviceRole(
            peer.device_id,
            change.role,
            rolePresetScope(change.role),
          );
        case "sensitive":
          return setConnectDeviceScope(
            peer.device_id,
            effectiveSyncScope({ ...peer.scope, [change.key]: true }),
          );
        case "automatic":
          return updateConnectSettings({ local_confirm_before_sync: false });
      }
    });
    if (done) setChange(undefined);
  };
  const proposals = local ? snapshot.pending_sync_proposals : [];
  const proposal = proposals.find((item) => item.proposal_id === review);
  return (
    <Panel>
      <PanelHeader size="sm">
        <strong>{t("connect.sync")}</strong>
      </PanelHeader>
      <div className="grid gap-2 border-b p-2.5">
        {proposals.map((item) => (
          <FormMessage
            key={item.proposal_id}
            className="flex items-center justify-between gap-2"
            tone="warning"
          >
            {t("connect.review.hint")}
            <Button
              size="sm"
              disabled={busy}
              onClick={() => setReview(item.proposal_id)}
            >
              {t("connect.review.title")}
            </Button>
          </FormMessage>
        ))}
        <RoleCards
          role={peer.role}
          disabled={busy || roleLocked}
          onChange={(role) => setChange({ kind: "role", role })}
        />
        {lastPrimary && (
          <p className="text-xs text-muted-foreground">
            {t("connect.lastPrimary")}
          </p>
        )}
      </div>
      <ScopeFields
        scope={peer.scope}
        disabled={busy || scopeLocked}
        onChange={(scope) => {
          const key = (["credentials", "tokens"] as const).find(
            (name) => scope[name] && !peer.scope[name],
          );
          if (key) setChange({ kind: "sensitive", key });
          else void run(() => setConnectDeviceScope(peer.device_id, scope));
        }}
      />
      {peer.role === "restricted" &&
        (local ? (
          <SettingSwitchRow
            label={t("connect.confirmWrite")}
            checked={snapshot.local_confirm_before_sync}
            disabled={busy}
            onCheckedChange={(checked) => {
              if (!checked) setChange({ kind: "automatic" });
              else
                void run(() =>
                  updateConnectSettings({ local_confirm_before_sync: true }),
                );
            }}
          />
        ) : (
          <DataRow className="text-xs text-muted-foreground">
            {t("connect.confirmWrite")} · {t("connect.onTarget")}
          </DataRow>
        ))}
      <ConfirmDialog
        open={!!change}
        tone="warning"
        title={change ? t(`connect.permission.${change.kind}`) : ""}
        description={
          <div className="grid gap-2 [overflow-wrap:anywhere]">
            <strong>{peer.name || t("connect.local")}</strong>
            {change?.kind === "role" && (
              <>
                <p>
                  {t("connect.permission.roleBody", {
                    role: t(`connect.role.${change.role}`),
                  })}
                </p>
                <p>
                  {t("connect.pair.scope")} ·{" "}
                  {scopeKeys
                    .filter((key) => rolePresetScope(change.role)[key])
                    .map((key) => t(`settings.sync.scope.${key}`))
                    .join(" · ")}
                </p>
              </>
            )}
            {change?.kind === "sensitive" && (
              <p>
                {t("connect.permission.sensitiveBody", {
                  scope: t(`settings.sync.scope.${change.key}`),
                })}
              </p>
            )}
            {change?.kind === "automatic" && (
              <p>{t("connect.permission.automaticBody")}</p>
            )}
          </div>
        }
        confirmLabel={t("common.confirm")}
        confirmDisabled={busy || changeLocked}
        onCancel={() => setChange(undefined)}
        onConfirm={() => void applyChange()}
      />
      {proposal && (
        <ConnectSyncReviewDialog
          busy={busy}
          proposal={proposal}
          onClose={() => setReview(undefined)}
          onResolve={(approve) =>
            void run(() =>
              resolveConnectSyncProposal(proposal.proposal_id, approve),
            ).then((done) => {
              if (done) setReview(undefined);
            })
          }
        />
      )}
    </Panel>
  );
}

function RoutePanel({ peer, snapshot, busy, run }: DetailProps) {
  const t = useT();
  return (
    <Panel>
      <PanelHeader
        size="sm"
        actions={
          <Button
            variant="link"
            size="sm"
            disabled={busy || peer.preferred_route === "auto"}
            onClick={() =>
              void run(() =>
                setConnectDeviceRoutePreference(peer.device_id, "auto"),
              )
            }
          >
            {t("connect.route.auto")}
          </Button>
        }
      >
        <strong>{t("connect.routes")}</strong>
      </PanelHeader>
      <div className="grid grid-cols-3 gap-2 p-2">
        {routes.map((route) => {
          const latency = peer.routes[`${route}_ms`];
          const active = peer.online && peer.active_route === route;
          const available =
            snapshot.transports[route] && (latency !== null || active);
          return (
            <Button
              variant="outline"
              key={route}
              aria-pressed={route === peer.preferred_route}
              className={cn(
                "h-auto flex-col gap-0.5 px-1 py-2 whitespace-normal aria-pressed:border-primary",
                active && "bg-accent text-accent-foreground",
              )}
              disabled={busy || !available}
              onClick={() =>
                void run(() =>
                  setConnectDeviceRoutePreference(peer.device_id, route),
                )
              }
            >
              {t(`connect.route.${route}`)}
              <span className="text-micro">
                {active && t("connect.route.active")}{" "}
                {available
                  ? latency !== null && `${latency} ms`
                  : t("connect.route.unavailable")}
              </span>
            </Button>
          );
        })}
      </div>
    </Panel>
  );
}

export function ConnectDeviceDetail(
  props: DetailProps & {
    showDetail: boolean;
    onBack: () => void;
    backButton: Ref<HTMLButtonElement>;
  },
) {
  const { local, peer, busy, snapshot, run, onBack, onActivity, showDetail } =
    props;
  const t = useT();
  const [fingerprint, setFingerprint] = useState(false);
  const [remove, setRemove] = useState(false);
  const [draft, setDraft] = useState<string>();
  const primary = snapshot.local_role === "primary";
  const name = draft?.trim() ?? "";
  const nameTooLong = Array.from(name).length > 40;
  const canRename =
    primary && !busy && !!name && name !== peer.name && !nameTooLong;
  const noScopes =
    enabledScopeKeys(snapshot.local_scope, peer.scope).length === 0;
  const syncHint = noScopes ? t("connect.noScopes") : undefined;
  const rename = async () => {
    if (
      canRename &&
      (await run(() => renameConnectDevice(peer.device_id, name)))
    )
      setDraft(undefined);
  };
  return (
    <Panel
      className={cn(
        "min-h-0 flex-col @[720px]:flex",
        showDetail ? "flex" : "hidden",
      )}
    >
      <PanelHeader
        size="sm"
        className="gap-1 px-2"
        actions={
          <>
            {showDetail && (
              <IconButton
                ref={props.backButton}
                className="@[720px]:hidden"
                label={t("common.back")}
                onClick={onBack}
              >
                <ArrowLeft />
              </IconButton>
            )}
            <IconButton
              label={t("connect.fingerprint")}
              aria-expanded={fingerprint}
              onClick={() => setFingerprint(!fingerprint)}
            >
              <Fingerprint />
            </IconButton>
            {(!local || !primary) && (
              <span className="inline-flex" title={syncHint}>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={
                    busy || !snapshot.group_id || !peer.online || noScopes
                  }
                  title={syncHint}
                  onClick={() => props.onSync(local ? undefined : peer)}
                >
                  {t(
                    local
                      ? "connect.pullNow"
                      : primary
                        ? "connect.syncToPeer"
                        : "connect.pullFromPeer",
                  )}
                </Button>
              </span>
            )}
            {!local && primary && (
              <Button
                size="sm"
                className="text-destructive"
                variant="ghost"
                disabled={busy}
                onClick={() => setRemove(true)}
              >
                {t("connect.remove")}
              </Button>
            )}
          </>
        }
      >
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <div className="flex min-w-0 items-center gap-1">
            <strong className="truncate" title={peer.name}>
              {peer.name || t("connect.local")}
            </strong>
            {primary && (
              <IconButton
                label={t("connect.rename")}
                disabled={busy}
                onClick={() => setDraft(peer.name)}
              >
                <SquarePen />
              </IconButton>
            )}
          </div>
          <Badge variant="secondary">{t(`connect.badge.${peer.role}`)}</Badge>
          <StatusBadge tone={peer.online ? "positive" : "neutral"}>
            {peer.online
              ? peer.active_route
                ? t(`connect.route.${peer.active_route}`)
                : t("connect.online")
              : t("connect.offline")}
          </StatusBadge>
        </div>
      </PanelHeader>
      <PanelBody className="space-y-2 bg-muted/40 p-2">
        {fingerprint && (
          <CopyableValue
            label={t("connect.fingerprint")}
            copyLabel={t("common.copy")}
            placeholder="—"
            value={peer.fingerprint}
          />
        )}
        <VersionPanel {...props} />
        <SyncPanel {...props} />
        {!local && <RoutePanel {...props} />}
        <RecentActivity
          items={snapshot.activities}
          deviceId={peer.device_id}
          onOpen={onActivity}
        />
      </PanelBody>
      <ConfirmDialog
        open={primary && draft !== undefined}
        title={t("connect.rename")}
        disabled={busy}
        confirmDisabled={!canRename}
        confirmLabel={t("common.save")}
        onCancel={() => setDraft(undefined)}
        onConfirm={() => void rename()}
        description={
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void rename();
            }}
          >
            <Field
              label={t("connect.renameLabel")}
              hint={
                nameTooLong ? (
                  <span role="alert" className="text-destructive">
                    {t("connect.renameTooLong")}
                  </span>
                ) : (
                  t("connect.renameHint")
                )
              }
              inDialog
            >
              <Input
                aria-invalid={nameTooLong}
                disabled={busy}
                value={draft ?? ""}
                placeholder={t("connect.renamePlaceholder")}
                onChange={(event) => setDraft(event.target.value)}
              />
            </Field>
          </form>
        }
      />
      <ConfirmDialog
        open={remove}
        disabled={busy}
        tone="warning"
        destructive
        title={t("connect.remove")}
        confirmLabel={t("connect.remove")}
        description={
          <p className="[overflow-wrap:anywhere]">
            {t("connect.removeBody", { name: peer.name })}
          </p>
        }
        onCancel={() => setRemove(false)}
        onConfirm={() =>
          void run(() => removeConnectDevice(peer.device_id)).then((done) => {
            if (done) setRemove(false);
          })
        }
      />
    </Panel>
  );
}
