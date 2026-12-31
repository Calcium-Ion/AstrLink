import { useLayoutEffect, useRef, useState } from "react";
import { EmptyState } from "@/components/EmptyState";
import { IconButton } from "@/components/IconButton";
import { Panel, PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusDot } from "@/components/StatusDot";
import { StatusBadge } from "@/components/StatusBadge";
import { Search, Server, X } from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { ConnectDeviceDetail, type DetailActions } from "./ConnectDeviceDetail";
import {
  localDevice,
  networkStatus,
  peerSyncSummary,
  peerUpdatable,
} from "./connect-model";
import { useT } from "./i18n";

export function ConnectDeviceList({
  onNetwork,
  ...props
}: DetailActions & { onNetwork: () => void }) {
  const t = useT();
  const { snapshot } = props;
  const [selection, setSelection] = useState<string>();
  const backButton = useRef<HTMLButtonElement>(null);
  const origin = useRef<HTMLButtonElement | null>(null);
  const [filter, setFilter] = useState<"all" | "online" | "updatable">("all");
  const [search, setSearch] = useState<string>();
  const self = localDevice(snapshot);
  const query = search?.toLocaleLowerCase().trim();
  const devices = [self, ...snapshot.peers].filter((peer) => {
    if (
      (filter === "online" && !peer.online) ||
      (filter === "updatable" && !peerUpdatable(peer, snapshot))
    )
      return false;
    return (
      !query ||
      [
        peer.name,
        peer.platform,
        peer.version,
        peer.fingerprint,
        peer === self ? t("connect.local") : "",
      ].some((part) => part.toLocaleLowerCase().includes(query))
    );
  });
  const selected = devices.find((peer) => peer.device_id === selection);
  const detail = selected ?? devices[0];
  const proposals = snapshot.pending_sync_proposals.length;
  useLayoutEffect(() => {
    if (!origin.current) return;
    if (selection !== undefined) {
      backButton.current?.focus({ preventScroll: true });
    } else {
      origin.current.focus({ preventScroll: true });
      origin.current = null;
    }
  }, [selection]);
  return (
    <SplitWorkspace className="grid-rows-[minmax(0,1fr)] overflow-hidden @[720px]:grid-cols-[minmax(17rem,30%)_minmax(0,1fr)]">
      <Panel
        className={cn(
          "min-h-0 flex-col @[720px]:flex",
          selected ? "hidden" : "flex",
        )}
      >
        <PanelHeader
          size="sm"
          className="gap-1 px-2 py-1 [&>div:first-child]:flex-1 [&>div:first-child>div]:w-full"
          actions={
            <IconButton
              label={t(
                search === undefined ? "connect.search" : "connect.closeSearch",
              )}
              onClick={() => {
                setSearch(search === undefined ? "" : undefined);
                setFilter("all");
                setSelection(undefined);
              }}
            >
              {search === undefined ? <Search /> : <X />}
            </IconButton>
          }
        >
          {search === undefined ? (
            <SegmentedControl
              label={t("connect.filter")}
              value={filter}
              onValueChange={(next) => {
                setFilter(next);
                setSelection(undefined);
              }}
              options={[
                { value: "all", label: t("common.all") },
                { value: "updatable", label: t("connect.updatable") },
                { value: "online", label: t("connect.online") },
              ]}
            />
          ) : (
            <SearchInput
              size="sm"
              label={t("connect.search")}
              placeholder={t("connect.search")}
              clearLabel={t("common.clearSearch")}
              value={search}
              onValueChange={setSearch}
            />
          )}
        </PanelHeader>
        <PanelBody className="p-1" aria-label={t("connect.tabs.devices")}>
          {!devices.length && (
            <EmptyState title={t("common.noSearchResults")} variant="inline" />
          )}
          {devices.map((peer) => {
            const route = peer.active_route;
            const ms = route ? peer.routes[`${route}_ms`] : null;
            const update = peerUpdatable(peer, snapshot);
            return (
              <Button
                key={peer.device_id}
                variant="ghost"
                aria-pressed={peer === detail}
                className={cn(
                  "mb-1 flex h-auto w-full items-start justify-start gap-2 p-2 text-left font-normal has-[>svg]:px-2",
                  peer === detail && "bg-accent text-accent-foreground",
                )}
                onClick={(event) => {
                  const row = event.currentTarget;
                  const workspace = row.closest(
                    '[data-slot="split-workspace"]',
                  );
                  origin.current =
                    workspace && workspace.clientWidth < 720 ? row : null;
                  setSelection(peer.device_id);
                }}
              >
                <Server aria-hidden="true" className="mt-0.5 size-4" />
                <span className="grid min-w-0 flex-1 gap-1">
                  <span className="flex min-w-0 items-center gap-1">
                    <strong className="truncate text-sm" title={peer.name}>
                      {peer.name || t("connect.local")}
                    </strong>
                    {peer === self && (
                      <Badge variant="outline">{t("connect.local")}</Badge>
                    )}
                    <Badge variant="secondary" className="ml-auto">
                      {t(`connect.badge.${peer.role}`)}
                    </Badge>
                  </span>
                  <span className="flex flex-wrap items-center gap-x-1.5 text-text-secondary">
                    <StatusDot tone={peer.online ? "positive" : "neutral"} />
                    {peer.online
                      ? route
                        ? t(`connect.route.${route}`)
                        : t("connect.online")
                      : t("connect.offline")}
                    {peer.online && ms !== null && (
                      <span className="tabular-nums">{ms} ms</span>
                    )}
                    <span
                      className="ml-auto"
                      title={
                        peer.synced_revision > 0
                          ? t("connect.revision", {
                              revision: peer.synced_revision,
                            })
                          : undefined
                      }
                    >
                      {t(peerSyncSummary(peer, snapshot))}
                    </span>
                  </span>
                  <span className="flex min-w-0 items-center gap-1 text-muted-foreground">
                    <span className="truncate font-mono">
                      {peer.version || "—"}
                    </span>
                    {peer === self && proposals > 0 && (
                      <StatusBadge tone="pending">
                        {t("connect.proposals", { count: proposals })}
                      </StatusBadge>
                    )}
                    {update && (
                      <span className="truncate text-primary">
                        → {peer.update_target || snapshot.local_version}
                      </span>
                    )}
                    {peer.platform === "linux" &&
                      peer.install_capability === "local_auth_required" && (
                        <Badge variant="outline">.deb</Badge>
                      )}
                  </span>
                </span>
              </Button>
            );
          })}
        </PanelBody>
        <PanelFooter
          className="gap-1 px-2 py-0.5 text-xs text-muted-foreground"
          actions={
            <Button variant="link" size="sm" onClick={onNetwork}>
              {t("connect.tabs.network")}
            </Button>
          }
        >
          {t(networkStatus(snapshot))}
        </PanelFooter>
      </Panel>
      {detail ? (
        <ConnectDeviceDetail
          key={detail.device_id}
          backButton={backButton}
          {...props}
          peer={detail}
          local={detail === self}
          showDetail={!!selected}
          onBack={() => setSelection(undefined)}
        />
      ) : (
        <Panel className="hidden min-h-0 items-center justify-center @[720px]:flex">
          <EmptyState title={t("connect.emptyDetail")} variant="inline" />
        </Panel>
      )}
    </SplitWorkspace>
  );
}
