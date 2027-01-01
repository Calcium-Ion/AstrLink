import { useEffect, useState } from "react";
import { ActionGroup } from "@/components/ActionGroup";
import { ChoiceCard } from "@/components/ChoiceCard";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { PanelBody } from "@/components/Panel";
import { StatusBadge } from "@/components/StatusBadge";
import { Connect, Download, Plus, RefreshCw } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { RadioGroup } from "@/components/ui/radio-group";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { PageHeader } from "./PageHeader";
import { ConnectActivity } from "./ConnectActivity";
import { ConnectBatchUpdateDialog } from "./ConnectBatchUpdateDialog";
import { ConnectDeviceList } from "./ConnectDeviceList";
import { ConnectRelayChoice } from "./ConnectRelayChoice";
import { ConnectNetwork } from "./ConnectNetwork";
import { ConnectPairDialog, type PairMode } from "./ConnectPairDialog";
import {
  connectAvailable,
  enableConnect,
  syncConnectNow,
  type ConnectMode,
} from "./connect-bridge";
import {
  countUpdatablePeers,
  enabledScopeKeys,
  mailboxActive,
  syncResultKey,
  type ConnectPeerView,
  customRelay,
  networkStatus,
  validRelayUrl,
} from "./connect-model";
import { i18n, useT } from "./i18n";
import { notify } from "./notify";
import {
  activateConnect,
  refreshConnect,
  rememberConnectUpdates,
  useConnectActions,
  useConnectSnapshot,
} from "./use-connect";

function ConnectStart({
  relay,
  savedUrl,
  onRelay,
  mode,
  disabled,
  onMode,
  onEnable,
  onJoin,
}: {
  relay: string | null;
  savedUrl: string;
  onRelay: (url: string | null) => void;
  mode: ConnectMode;
  disabled: boolean;
  onMode: (mode: ConnectMode) => void;
  onEnable: () => void;
  onJoin: () => void;
}) {
  const t = useT();
  const automaticLabel =
    relay === null ? t("connect.start.official") : t("connect.start.custom");
  return (
    <PanelBody className="grid place-items-center px-0 py-2">
      <div className="grid w-full max-w-2xl gap-3">
        <EmptyState
          variant="page"
          className="gap-2 py-0"
          illustration={
            <Connect aria-hidden="true" className="size-8 text-primary" />
          }
          title={t("connect.start.title")}
          description={t("connect.start.intro")}
        />
        <RadioGroup
          aria-label={t("connect.start.mode")}
          value={mode}
          disabled={disabled}
          className="grid-cols-1 gap-2 sm:grid-cols-2"
          onValueChange={(value) => onMode(value as ConnectMode)}
        >
          {(["relay", "direct_only"] as const).map((value) => {
            const automatic = value === "relay";
            return (
              <ChoiceCard
                key={value}
                value={value}
                disabled={disabled}
                selected={mode === value}
                className="p-3 [&_small]:mt-1 [&_strong]:leading-5"
                label={automatic ? automaticLabel : t("connect.start.direct")}
                description={
                  <>
                    {automatic &&
                      relay &&
                      validRelayUrl(relay.trim()) &&
                      relay === savedUrl && (
                        <span className="block break-all font-mono">
                          {relay}
                        </span>
                      )}
                    {automatic
                      ? t("connect.start.officialHint")
                      : t("connect.start.directHint")}
                  </>
                }
              />
            );
          })}
        </RadioGroup>
        {mode === "relay" && (
          <ConnectRelayChoice
            value={relay}
            savedUrl={savedUrl}
            disabled={disabled}
            onChange={onRelay}
          />
        )}
        {!connectAvailable() && (
          <FormMessage>{t("connect.unavailable")}</FormMessage>
        )}
        <ActionGroup className="mx-auto justify-center">
          <Button variant="outline" disabled={disabled} onClick={onJoin}>
            {t("connect.start.join")}
          </Button>
          <Button
            disabled={
              disabled ||
              (mode === "relay" &&
                relay !== null &&
                !validRelayUrl(relay.trim()))
            }
            onClick={onEnable}
          >
            {t("connect.start.enable")}
          </Button>
        </ActionGroup>
        <p className="text-xs text-muted-foreground text-center">
          {t("connect.start.keystoreHint")}
        </p>
      </div>
    </PanelBody>
  );
}

export function ConnectDevices({
  onOpenSyncSettings,
  onOpenUpdates,
}: {
  onOpenSyncSettings?: () => void;
  onOpenUpdates?: () => void;
}) {
  const t = useT();
  const snapshot = useConnectSnapshot();
  const { run, clearActivities, pending, operations, retryMode, retryRelay } =
    useConnectActions();
  const [selectedMode, setSelectedMode] = useState<ConnectMode>("relay");
  const [relayDraft, setRelayDraft] = useState<string | null>();
  const [pair, setPair] = useState<PairMode>();
  const [batch, setBatch] = useState<{ deviceId?: string }>();
  const [tab, setTab] = useState("devices");
  const title = t("nav.devices");
  const blocked = !!(
    snapshot?.keystore_locked ||
    snapshot?.review_required ||
    snapshot?.forget_pending
  );
  useEffect(() => {
    if (blocked) {
      setPair(undefined);
      setBatch(undefined);
    }
  }, [blocked]);
  if (!snapshot)
    return (
      <>
        <PageHeader title={title} />
        {snapshot === null ? (
          <EmptyState
            title={t("connect.failed")}
            action={
              <Button onClick={() => void refreshConnect()}>
                {t("common.retry")}
              </Button>
            }
          />
        ) : (
          <LoadingState label={t("common.loading")} />
        )}
      </>
    );
  const relay =
    relayDraft === undefined
      ? customRelay(snapshot.transports) || null
      : relayDraft;
  const resumeMode =
    retryMode ?? (snapshot.transports.relay ? "relay" : "direct_only");
  const mode = snapshot.keystore_locked ? resumeMode : selectedMode;
  const paused = snapshot.paused || (!snapshot.enabled && !!snapshot.group_id);
  const active =
    snapshot.enabled ||
    !!snapshot.group_id ||
    snapshot.review_required ||
    snapshot.forget_pending ||
    (paused && !blocked);
  const busy = pending || blocked || paused || !connectAvailable();
  const actions = { snapshot, busy, run };
  const count = countUpdatablePeers(snapshot);
  const proposals = snapshot.pending_sync_proposals.length;
  const noPeersToSync = !snapshot.peers.length && !mailboxActive(snapshot);
  const scopeNames = (peer?: ConnectPeerView) =>
    enabledScopeKeys(snapshot.local_scope, peer?.scope)
      .map((key) => t(`settings.sync.scope.${key}`))
      .join(i18n.language === "en" ? ", " : "、");
  const groupScopes = scopeNames();
  const syncTitle = !groupScopes
    ? t("connect.noScopes")
    : noPeersToSync
      ? t("connect.noPeersToSync")
      : t("connect.syncScopes", { scopes: groupScopes });
  const sync = (peer?: ConnectPeerView) => {
    const scopes = peer ? scopeNames(peer) : groupScopes;
    if (!scopes || (!peer && noPeersToSync)) return;
    void run(async () => {
      const result = await syncConnectNow(peer?.device_id ?? "");
      notify.success(
        t(syncResultKey(snapshot, result), {
          scopes,
          name: peer?.name,
        }),
      );
    });
  };
  const summary = t("connect.summary", {
    online: 1 + snapshot.peers.filter((peer) => peer.online).length,
    total: snapshot.peers.length + 1,
    network: t(networkStatus(snapshot)),
  });
  const canManage = snapshot.local_role === "primary" || !snapshot.group_id;

  const notice = (blocked || paused) && (
    <FormMessage
      className="flex min-w-0 max-w-fit flex-auto basis-40 items-center justify-between gap-2 px-2 py-0.5"
      tone="warning"
    >
      {t(
        snapshot.review_required
          ? "connect.reviewRequired"
          : snapshot.forget_pending
            ? "connect.forgetPending"
            : snapshot.keystore_locked
              ? "connect.locked"
              : "connect.paused",
      )}
      {!snapshot.review_required && !snapshot.forget_pending && (
        <Button
          variant="outline"
          size="sm"
          disabled={pending}
          onClick={() => {
            if (snapshot.keystore_locked && snapshot.enabled) {
              void refreshConnect();
              return;
            }
            if (snapshot.keystore_locked && !retryMode) {
              void run(() => enableConnect("resume"));
              return;
            }
            void run(() => activateConnect(resumeMode, retryRelay));
          }}
        >
          {t(snapshot.keystore_locked ? "common.retry" : "connect.resume")}
        </Button>
      )}
    </FormMessage>
  );

  return (
    <>
      <PageHeader
        title={title}
        className="mb-1.5 py-1 @max-[500px]/workspace-surface:flex-wrap @max-[500px]/workspace-surface:gap-1"
        titleGroupClassName="@max-[500px]/workspace-surface:w-full [&_h1]:shrink-0"
        titleSuffix={
          active && (
            <>
              {proposals > 0 && (
                <StatusBadge
                  tone="pending"
                  title={t("connect.proposals", { count: proposals })}
                >
                  <span className="hidden @[700px]/workspace-surface:inline">
                    {t("connect.proposals", { count: proposals })}
                  </span>
                  <span
                    className="@[700px]/workspace-surface:hidden"
                    aria-label={t("connect.proposals", { count: proposals })}
                  >
                    {proposals}
                  </span>
                </StatusBadge>
              )}
              <span
                className="hidden truncate text-xs text-muted-foreground @max-[500px]/workspace-surface:block @[700px]/workspace-surface:block"
                title={summary}
              >
                {summary}
              </span>
            </>
          )
        }
        actions={
          active && (
            <>
              <span title={syncTitle} className="inline-flex">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={
                    busy || !snapshot.group_id || !groupScopes || noPeersToSync
                  }
                  title={syncTitle}
                  onClick={() => sync()}
                >
                  <RefreshCw aria-hidden="true" />
                  <span className="@max-[380px]/workspace-surface:sr-only">
                    {t("connect.syncAll")}
                  </span>
                </Button>
              </span>
              <Button
                variant="outline"
                size="sm"
                disabled={busy || !canManage || !snapshot.peers.length}
                onClick={() => setBatch({})}
              >
                <Download aria-hidden="true" />
                {t("connect.batch.button", { count })}
              </Button>
              <Button
                size="sm"
                disabled={busy || !canManage}
                onClick={() => setPair("invite")}
              >
                <Plus aria-hidden="true" />
                {t("connect.add")}
              </Button>
            </>
          )
        }
      />
      {!active && notice && <div>{notice}</div>}
      {!active ? (
        <ConnectStart
          relay={relay}
          onRelay={setRelayDraft}
          savedUrl={snapshot.transports.custom_relay_url}
          mode={mode}
          onMode={setSelectedMode}
          disabled={busy}
          onEnable={() => void run(() => activateConnect(mode, relay))}
          onJoin={() => setPair("join")}
        />
      ) : (
        <Tabs
          className="min-h-0 min-w-0 flex-1 gap-1.5 overflow-hidden"
          value={tab}
          onValueChange={setTab}
        >
          <div className="flex min-w-0 shrink-0 flex-wrap items-center justify-between gap-x-2 gap-y-1">
            <TabsList aria-label={title} scrollable className="shrink-0">
              {["devices", "network", "activity"].map((key) => (
                <TabsTrigger key={key} value={key}>
                  {t(`connect.tabs.${key}`)}
                </TabsTrigger>
              ))}
            </TabsList>
            {notice || (
              <span
                className="min-w-0 flex-1 truncate text-right text-xs text-muted-foreground @max-[500px]/workspace-surface:hidden @[700px]/workspace-surface:hidden"
                title={summary}
              >
                {summary}
              </span>
            )}
          </div>
          <TabsContent
            value="devices"
            className="min-h-0 flex-1 overflow-hidden"
          >
            <ConnectDeviceList
              {...actions}
              operations={operations}
              onSync={sync}
              onNetwork={() => setTab("network")}
              onActivity={() => setTab("activity")}
              onBatch={(deviceId) => setBatch({ deviceId })}
              onOpenUpdates={onOpenUpdates}
            />
          </TabsContent>
          <TabsContent
            value="network"
            className="min-h-0 flex-1 overflow-hidden"
          >
            <ConnectNetwork
              {...actions}
              transportBusy={pending || blocked || !connectAvailable()}
              forgetBusy={
                pending || snapshot.keystore_locked || !connectAvailable()
              }
              onOpenSyncSettings={onOpenSyncSettings}
            />
          </TabsContent>
          <TabsContent
            value="activity"
            className="min-h-0 flex-1 overflow-hidden"
          >
            <ConnectActivity
              items={snapshot.activities}
              onClear={clearActivities}
              clearDisabled={
                pending || snapshot.keystore_locked || !connectAvailable()
              }
            />
          </TabsContent>
        </Tabs>
      )}
      {pair && !blocked && (
        <ConnectPairDialog
          snapshot={snapshot}
          initialMode={pair}
          connectionMode={mode}
          initialRelay={relay}
          onClose={() => setPair(undefined)}
        />
      )}
      {batch && !blocked && (
        <ConnectBatchUpdateDialog
          {...actions}
          deviceId={batch.deviceId}
          onStarted={(devices) =>
            rememberConnectUpdates(snapshot.group_id, devices)
          }
          onClose={() => setBatch(undefined)}
        />
      )}
    </>
  );
}
