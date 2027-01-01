import { useDisplayCurrency } from "./currency-display";
import type { ConversionEngineCapability } from "./core-model";
import {
  useConnectSyncRefreshKey,
  useWorkspaceSnapshot,
} from "./workspace-snapshots";
import { ActionGroup } from "@/components/ActionGroup";
import {
  type FormEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import {
  Check,
  Connect as Cable,
  Copy,
  Key as KeyRound,
  LoaderCircle,
  Plus,
  RefreshCw,
  ScanText,
  Shredder as Trash2,
  SquarePen,
} from "@/components/icons";

import { CompactCount } from "@/components/CompactCount";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { FormMessage } from "@/components/FormMessage";
import { DataField, DataRow } from "@/components/DataRow";
import { EmptyState } from "@/components/EmptyState";
import { HelpPopover } from "@/components/HelpPopover";
import { IconButton } from "@/components/IconButton";
import { SegmentedControl } from "@/components/SegmentedControl";
import { UsagePerformanceMeter } from "@/components/UsagePerformanceMeter";
import { BillingNote } from "./PricingWorkspace";
import { billingAmount, type BillingAmounts } from "./pricing-model";
import { Field } from "@/components/Field";
import { ListToolbar } from "@/components/ListToolbar";
import { Panel } from "@/components/Panel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useExitSnapshot } from "@/lib/exit-snapshot";

import {
  copyAccessToken,
  createAccessToken,
  updateAccessToken,
  deleteAccessToken,
  listAccessTokenUsage,
  removeClientConfig,
} from "./bridge";
import type {
  AccessTokenServices,
  AccessTokenSummary,
} from "./access-token-model";
import {
  AccessTokenScopeBadge,
  AccessTokenServicesField,
  type AccessTokenServicesDraft,
} from "./AccessTokenServicesField";
import type { Service } from "./service-model";
import type { ClientConfigClient } from "./client-config-model";
import { controlErrorCode } from "./control-error";
import { currentLocale, i18n } from "./i18n";
import { notify } from "./notify";
import { PageHeader } from "./PageHeader";
import { startOfTodayIso, type ServicePerformance } from "./usage-range";
import { TokenMetadataDialog } from "./TokenMetadataDialog";
import { ClientSetupDialog } from "./ClientSetupDialog";
import { TokenClientMarks, clientNames } from "@/components/TokenClientMarks";
import {
  clientsUsing as clientsUsingToken,
  clientConfigsChanged,
  configsUsing as configsUsingToken,
  useClientConfigs,
} from "./use-client-configs";

export type AccessTokenCatalogStatus =
  | "blocked"
  | "loading"
  | "ready"
  | "error";

export interface AccessTokenCatalog {
  status: AccessTokenCatalogStatus;
  items: AccessTokenSummary[];
  error: string | null;
  stale: boolean;
}

type TokenUsageSlice = {
  total_tokens: number;
  billing: BillingAmounts | null;
  performance?: ServicePerformance;
};

type TokenUsageStats = {
  status: "loading" | "ready" | "error";
  today: TokenUsageSlice | null;
  lifetime: TokenUsageSlice | null;
};

function emptyBilling(): BillingAmounts {
  return {
    amount_usd: "0",
    priced: 0,
    unpriced: 0,
    pending: 0,
    revalued: 0,
    requests: 0,
  };
}

function messageOf(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

/** Why the token dialog refused, and which field is to blame. */
type CreateError = {
  message: string;
  nameInvalid: boolean;
  servicesInvalid?: boolean;
};

function createErrorOf(error: unknown, editing: boolean): CreateError {
  switch (controlErrorCode(error)) {
    // Core compares names ignoring case; nothing else collides on create.
    case "conflict":
      return { message: i18n.t("tokens.nameTaken"), nameInvalid: true };
    case "access_token_limit":
      return { message: i18n.t("tokens.limitReached"), nameInvalid: false };
    case "invalid_access_token_services":
      return {
        message: i18n.t("tokens.scopeStale"),
        nameInvalid: false,
        servicesInvalid: true,
      };
    default:
      return {
        message: messageOf(
          error,
          i18n.t(editing ? "tokens.updateFailed" : "tokens.createFailed"),
        ),
        nameInvalid: false,
      };
  }
}

const allServices: AccessTokenServicesDraft = { scope: "all", ids: [] };

function servicesPayload(draft: AccessTokenServicesDraft): AccessTokenServices {
  return draft.scope === "selected"
    ? { service_scope: "selected", service_ids: draft.ids }
    : { service_scope: "all", service_ids: [] };
}

function createdAtLabel(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return i18n.t("tokens.unknown");
  return new Intl.DateTimeFormat(currentLocale(), {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  }).format(date);
}

function tokenCountPlaceholder(
  slice: TokenUsageSlice | null,
  status: TokenUsageStats["status"],
): string {
  return status === "loading" && slice === null ? "…" : "—";
}

export function AccessTokenManager({
  conversionEngine,
  catalog,
  coreSessionKey,
  inferenceURL,
  isReady,
  onRefresh,
  onDirtyChange,
  onTokenCreated,
  onTokenDeleted,
  onTokenUpdated,
  services,
  servicesReady,
}: {
  conversionEngine?: ConversionEngineCapability | null;
  catalog: AccessTokenCatalog;
  coreSessionKey: string | null;
  inferenceURL: string;
  isReady: boolean;
  onRefresh: () => void;
  onDirtyChange?: (dirty: boolean) => void;
  onTokenCreated: (token: AccessTokenSummary) => void;
  onTokenDeleted: (tokenId: string) => void;
  onTokenUpdated: (token: AccessTokenSummary) => void;
  services: Service[];
  servicesReady: boolean;
}) {
  const t = i18n.t.bind(i18n);
  const currency = useDisplayCurrency();
  const [query, setQuery] = useState("");
  const [period, setPeriod] = useState<"today" | "lifetime">("today");
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  // The token being edited; null while the dialog creates a new one.
  const [editing, setEditing] = useState<AccessTokenSummary | null>(null);
  const [servicesDraft, setServicesDraft] =
    useState<AccessTokenServicesDraft>(allServices);
  const [creating, setCreating] = useState(false);
  // The dialog covers the page message, so it shows its own failures.
  const [createError, setCreateError] = useState<CreateError | null>(null);
  // Closing clears the draft; keep the exit animation on what was entered.
  const shownName = useExitSnapshot(name, createOpen);
  const shownCreating = useExitSnapshot(creating, createOpen);
  const shownCreateError = useExitSnapshot(createError, createOpen);
  const shownEditing = useExitSnapshot(editing, createOpen);
  const shownServices = useExitSnapshot(servicesDraft, createOpen);
  const [deletingID, setDeletingID] = useState<string | null>(null);
  const [pendingDelete, setPendingDelete] = useState<AccessTokenSummary | null>(
    null,
  );
  const [copyingID, setCopyingID] = useState<string | null>(null);
  const [copiedID, setCopiedID] = useState<string | null>(null);
  const [setupToken, setSetupToken] = useState<AccessTokenSummary | null>(null);
  const [metadataToken, setMetadataToken] = useState<AccessTokenSummary | null>(
    null,
  );
  const { configs: clientConfigs, available: clientModels } =
    useClientConfigs(inferenceURL);
  const [removeConfigs, setRemoveConfigs] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const connectSyncRefreshKey = useConnectSyncRefreshKey();
  const [usageByToken, setUsageByToken] = useWorkspaceSnapshot<
    Record<string, TokenUsageStats>
  >(`token-usage:${coreSessionKey}`, {});
  const sessionGeneration = useRef(0);
  const revealGeneration = useRef(0);
  const usageGeneration = useRef(0);
  const nameInput = useRef<HTMLInputElement | null>(null);

  const selected = editing?.service_ids ?? [];
  const tokenDirty =
    setupToken !== null ||
    (createOpen &&
      (creating ||
        name !== (editing?.name ?? "") ||
        servicesDraft.scope !== (editing?.service_scope ?? "all") ||
        (servicesDraft.scope === "selected" &&
          (selected.length !== servicesDraft.ids.length ||
            servicesDraft.ids.some((id) => !selected.includes(id))))));
  useEffect(() => {
    onDirtyChange?.(tokenDirty);
  }, [onDirtyChange, tokenDirty]);
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);

  useEffect(() => {
    sessionGeneration.current += 1;
    revealGeneration.current += 1;
    usageGeneration.current += 1;
    setCreateOpen(false);
    setQuery("");
    setName("");
    setEditing(null);
    setServicesDraft(allServices);
    setCreating(false);
    setCreateError(null);
    setDeletingID(null);
    setPendingDelete(null);
    setCopyingID(null);
    setCopiedID(null);
    setSetupToken(null);
    setMetadataToken(null);
    setError(null);
  }, [coreSessionKey]);

  useEffect(() => {
    if (createOpen) nameInput.current?.focus();
  }, [createOpen]);

  // A client may hold the token on this computer and in WSL distributions.
  const configsUsing = (tokenId: string | undefined) =>
    configsUsingToken(clientConfigs, tokenId);
  const clientsUsing = (tokenId: string | undefined): ClientConfigClient[] =>
    clientsUsingToken(clientConfigs, tokenId);

  const refreshTokenUsage = useCallback(async () => {
    const generation = usageGeneration.current + 1;
    usageGeneration.current = generation;
    if (!isReady || catalog.status !== "ready" || catalog.items.length === 0) {
      setUsageByToken({});
      return;
    }

    const tokenIds = catalog.items.map((token) => token.id);
    setUsageByToken((current) => {
      const next: Record<string, TokenUsageStats> = {};
      for (const id of tokenIds) {
        next[id] = {
          status: "loading",
          today: current[id]?.today ?? null,
          lifetime: current[id]?.lifetime ?? null,
        };
      }
      return next;
    });

    try {
      const response = await listAccessTokenUsage(startOfTodayIso(new Date()));
      if (usageGeneration.current !== generation) return;
      const totals = new Map(
        response.items.map((item) => [item.token_id, item]),
      );
      const next: Record<string, TokenUsageStats> = {};
      for (const tokenId of tokenIds) {
        const usage = totals.get(tokenId);
        next[tokenId] = {
          status: "ready",
          today: {
            total_tokens: usage?.today_tokens ?? 0,
            billing: usage ? usage.today_billing : emptyBilling(),
            performance: usage?.today_performance,
          },
          lifetime: {
            total_tokens: usage?.total_tokens ?? 0,
            billing: usage ? usage.total_billing : emptyBilling(),
            performance: usage?.total_performance,
          },
        };
      }
      setUsageByToken(next);
    } catch {
      if (usageGeneration.current !== generation) return;
      setUsageByToken((current) => {
        const next: Record<string, TokenUsageStats> = {};
        for (const tokenId of tokenIds) {
          next[tokenId] = {
            status: "error",
            today: current[tokenId]?.today ?? null,
            lifetime: current[tokenId]?.lifetime ?? null,
          };
        }
        return next;
      });
    }
  }, [catalog.items, catalog.status, isReady, setUsageByToken]);

  useEffect(() => {
    void refreshTokenUsage();
    const timer = window.setInterval(() => {
      if (!document.hidden) void refreshTokenUsage();
    }, 60_000);
    return () => {
      usageGeneration.current += 1;
      window.clearInterval(timer);
    };
  }, [refreshTokenUsage, coreSessionKey, connectSyncRefreshKey]);

  const closeCreate = () => {
    setCreateOpen(false);
    setName("");
    setEditing(null);
    setServicesDraft(allServices);
    setCreateError(null);
  };

  const openCreate = () => {
    setEditing(null);
    setName("");
    setServicesDraft(allServices);
    setCreateError(null);
    setCreateOpen(true);
    setError(null);
  };

  const openEdit = (token: AccessTokenSummary) => {
    // A deleted provider cannot be saved again; drop it from the draft.
    const known = new Set(services.map((service) => service.id));
    setEditing(token);
    setName(token.name);
    setServicesDraft({
      scope: token.service_scope,
      ids: servicesReady
        ? token.service_ids.filter((id) => known.has(id))
        : token.service_ids,
    });
    setCreateError(null);
    setCreateOpen(true);
    setError(null);
  };

  const submitCreate = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    // The closing frame still shows the draft that was just cleared.
    if (!createOpen) return;
    const trimmedName = name.trim();
    if (!trimmedName) {
      setCreateError({
        message: i18n.t("tokens.nameRequired"),
        nameInvalid: true,
      });
      nameInput.current?.focus();
      return;
    }
    if ([...trimmedName].length > 64) {
      setCreateError({
        message: i18n.t("tokens.nameTooLong"),
        nameInvalid: true,
      });
      nameInput.current?.focus();
      return;
    }
    if (servicesDraft.scope === "selected" && servicesDraft.ids.length === 0) {
      setCreateError({
        message: i18n.t("tokens.scopeRequired"),
        nameInvalid: false,
        servicesInvalid: true,
      });
      return;
    }
    if (!isReady || creating) return;

    const generation = sessionGeneration.current;
    const target = editing;
    setCreating(true);
    setCreateError(null);
    try {
      if (target) {
        const token = await updateAccessToken(
          target.id,
          trimmedName,
          servicesPayload(servicesDraft),
        );
        if (sessionGeneration.current !== generation) return;
        onTokenUpdated(token);
        closeCreate();
        notify.success(i18n.t("tokens.updated", { name: token.name }));
      } else {
        const result =
          servicesDraft.scope === "selected"
            ? await createAccessToken(
                trimmedName,
                servicesPayload(servicesDraft),
              )
            : await createAccessToken(trimmedName);
        if (sessionGeneration.current !== generation) return;
        onTokenCreated(result.token);
        setCopiedID(null);
        closeCreate();
        notify.success(i18n.t("tokens.created", { name: result.token.name }));
      }
    } catch (requestError) {
      if (sessionGeneration.current === generation) {
        const failure = createErrorOf(requestError, target !== null);
        setCreateError(failure);
        if (failure.nameInvalid) nameInput.current?.focus();
      }
    } finally {
      if (sessionGeneration.current === generation) setCreating(false);
    }
  };

  const copyToken = async (tokenId: string) => {
    if (!isReady || copyingID !== null) return;

    const generation = revealGeneration.current + 1;
    const session = sessionGeneration.current;
    revealGeneration.current = generation;
    setCopyingID(tokenId);
    setCopiedID(null);
    setError(null);
    try {
      // The host copies the token itself, so it never reaches the webview.
      const copied = await copyAccessToken(tokenId);
      if (
        sessionGeneration.current !== session ||
        revealGeneration.current !== generation
      ) {
        return;
      }
      if (copied) {
        setCopiedID(tokenId);
      } else {
        setError(i18n.t("tokens.copyManual"));
      }
    } catch (requestError) {
      if (
        sessionGeneration.current === session &&
        revealGeneration.current === generation
      ) {
        setError(messageOf(requestError, i18n.t("tokens.copyFailed")));
      }
    } finally {
      if (
        sessionGeneration.current === session &&
        revealGeneration.current === generation
      ) {
        setCopyingID(null);
      }
    }
  };

  const refresh = () => {
    revealGeneration.current += 1;
    setCopyingID(null);
    setCopiedID(null);
    onRefresh();
  };

  const remove = async () => {
    if (pendingDelete === null || deletingID !== null) return;
    const token = pendingDelete;
    const configured = removeConfigs ? configsUsing(token.id) : [];
    const generation = sessionGeneration.current;
    revealGeneration.current += 1;
    setCopyingID(null);
    setCopiedID(null);
    setDeletingID(token.id);
    setError(null);
    try {
      await deleteAccessToken(token.id);
      if (sessionGeneration.current !== generation) return;
      onTokenDeleted(token.id);
      setPendingDelete(null);
      notify.success(i18n.t("tokens.deleted", { name: token.name }));
      const failed = new Set<ClientConfigClient>();
      for (const config of configured) {
        try {
          await removeClientConfig(config.client, config.wsl, config.target);
        } catch {
          failed.add(config.client);
        }
      }
      if (failed.size > 0) {
        notify.error(
          i18n.t("tokens.removeConfigsFailed", {
            clients: clientNames([...failed]),
          }),
        );
      }
      if (configured.length > 0) clientConfigsChanged();
    } catch (requestError) {
      if (sessionGeneration.current === generation) {
        setError(messageOf(requestError, i18n.t("tokens.deleteFailed")));
      }
    } finally {
      if (sessionGeneration.current === generation) setDeletingID(null);
    }
  };

  const search = query.trim().toLocaleLowerCase();
  const visibleTokens = catalog.items.filter((token) =>
    `${token.name} ${token.hint}`.toLocaleLowerCase().includes(search),
  );

  const catalogBusy =
    catalog.status === "loading" || creating || deletingID !== null;
  const deleteClients = clientsUsing(pendingDelete?.id);

  return (
    <section
      className="@container gutter-frame flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden"
      aria-labelledby="token-manager-heading"
    >
      <PageHeader
        variant="compact"
        className="@max-[560px]:flex-wrap @max-[560px]:items-start @max-[560px]:gap-3"
        actions={
          <>
            <Button
              disabled={!isReady || catalogBusy}
              onClick={openCreate}
              size="sm"
              type="button"
            >
              <Plus />
              {t("tokens.createToken")}
            </Button>
            <Button
              variant="outline"
              disabled={!isReady || catalogBusy}
              onClick={refresh}
              size="sm"
              type="button"
            >
              <RefreshCw
                className={
                  catalog.status === "loading"
                    ? "animate-spin motion-reduce:animate-none"
                    : undefined
                }
              />
              {catalog.status === "loading"
                ? t("common.refreshing")
                : t("common.refresh")}
            </Button>
          </>
        }
        description={t("tokens.description")}
        title={t("tokens.title")}
        titleId="token-manager-heading"
        titleSuffix={
          <Badge variant="secondary" className="tabular-nums">
            {search
              ? `${visibleTokens.length} / ${catalog.items.length}`
              : catalog.items.length}
          </Badge>
        }
      />

      <div className="mb-3 shrink-0">
        <CopyableValue
          label={t("overview.apiAddress")}
          value={inferenceURL}
          placeholder={t("overview.waitingReady")}
          copyLabel={t("overview.copyApiAddress")}
        />
      </div>

      {(!isReady || catalog.status === "blocked") && (
        <FormMessage className="mb-3" tone="notice">
          {catalog.items.length ? t("tokens.stale") : t("tokens.blocked")}
        </FormMessage>
      )}
      {catalog.status === "error" && catalog.error ? (
        <FormMessage className="mb-3" tone="error">
          {catalog.error}
        </FormMessage>
      ) : null}
      {error ? (
        <FormMessage className="mb-3" tone="error">
          {error}
        </FormMessage>
      ) : null}

      <div className="mb-3 shrink-0">
        <ListToolbar
          title={t("tokens.listLabel")}
          count={
            search
              ? `${visibleTokens.length} / ${catalog.items.length}`
              : catalog.items.length
          }
          query={query}
          onQueryChange={setQuery}
          searchLabel={t("tokens.search")}
          placeholder={t("tokens.searchPlaceholder")}
          clearLabel={t("common.clearSearch")}
          filters={
            <SegmentedControl
              label={t("tokens.usagePeriod")}
              options={[
                { value: "today", label: t("tokens.today") },
                { value: "lifetime", label: t("tokens.lifetime") },
              ]}
              value={period}
              onValueChange={setPeriod}
            />
          }
          help={{
            label: t("tokens.usageHelp"),
            content: t("tokens.usageExplanation"),
          }}
        />
      </div>
      <div
        aria-busy={catalog.status === "loading"}
        aria-label={t("tokens.listLabel")}
        className="@container/token-list gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto pb-1 pr-1"
      >
        {catalog.status === "blocked" && catalog.items.length === 0 ? (
          <EmptyState
            description={t("tokens.waitingHint")}
            title={t("tokens.waiting")}
          />
        ) : catalog.status === "loading" && catalog.items.length === 0 ? (
          <div className="grid gap-2" aria-label={t("tokens.loading")}>
            <span className="h-[4.75rem] animate-pulse rounded-md border bg-muted" />
            <span className="h-[4.75rem] animate-pulse rounded-md border bg-muted" />
            <span className="h-[4.75rem] animate-pulse rounded-md border bg-muted" />
          </div>
        ) : catalog.status === "error" && catalog.items.length === 0 ? (
          <EmptyState
            action={
              <Button
                variant="outline"
                disabled={!isReady}
                onClick={refresh}
                type="button"
              >
                {t("common.retry")}
              </Button>
            }
            description={t("tokens.unavailableHint")}
            title={t("tokens.unavailable")}
          />
        ) : catalog.items.length === 0 ? (
          <EmptyState
            action={
              <Button disabled={!isReady} onClick={openCreate} type="button">
                <Plus />
                {t("tokens.createToken")}
              </Button>
            }
            description={t("tokens.emptyHint")}
            title={t("tokens.empty")}
          />
        ) : visibleTokens.length === 0 ? (
          <EmptyState
            title={t("common.noSearchResults")}
            description={t("tokens.noSearchResults")}
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() => setQuery("")}
                type="button"
              >
                {t("common.clearSearch")}
              </Button>
            }
          />
        ) : (
          <Panel>
            {visibleTokens.map((token) => {
              const isCopying = copyingID === token.id;
              const isCopied = copiedID === token.id;
              const usage = usageByToken[token.id];
              const usageStatus =
                usage?.status ?? (isReady ? "loading" : "error");
              const slice = usage?.[period];
              const incomplete =
                slice?.billing &&
                slice.billing.unpriced + slice.billing.pending > 0;
              return (
                <DataRow
                  asChild
                  className="grid grid-cols-1 gap-x-4 gap-y-3 py-3 @max-[160px]/token-list:px-2 @[480px]/token-list:grid-cols-[minmax(0,1fr)_auto] @[720px]/token-list:grid-cols-[minmax(9rem,1fr)_minmax(0,1.6fr)_auto]"
                  key={token.id}
                >
                  <article data-testid="access-token-row">
                    <div className="flex min-w-0 items-center gap-3">
                      <span className="flex size-9 shrink-0 items-center justify-center rounded-md bg-muted text-text-secondary">
                        <KeyRound aria-hidden="true" className="size-4" />
                      </span>
                      <div className="grid min-w-0 gap-1">
                        <span className="flex min-w-0 items-center gap-1.5">
                          <strong
                            className="truncate text-sm font-semibold"
                            title={token.name}
                          >
                            {token.name}
                          </strong>
                          <TokenClientMarks
                            available={clientModels}
                            configs={clientConfigs}
                            tokenId={token.id}
                            tokenName={token.name}
                          />
                          <AccessTokenScopeBadge
                            services={services}
                            servicesReady={servicesReady}
                            token={token}
                          />
                        </span>
                        <code
                          className="truncate font-mono text-xs text-muted-foreground"
                          title={token.hint}
                        >
                          {token.hint}
                        </code>
                        <span
                          className="truncate text-micro tabular-nums text-muted-foreground"
                          title={createdAtLabel(token.created_at)}
                        >
                          {t("tokens.createdAt")} ·{" "}
                          {createdAtLabel(token.created_at)}
                        </span>
                      </div>
                    </div>
                    <div className="row-start-2 grid grid-cols-2 gap-x-3 gap-y-1 @[400px]/token-list:col-span-full @[400px]/token-list:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)] @[720px]/token-list:col-span-1 @[720px]/token-list:col-start-2 @[720px]/token-list:row-start-1">
                      <DataField
                        className="row-span-2 grid grid-rows-subgrid"
                        label={t(
                          period === "today"
                            ? "tokens.todayAmount"
                            : "tokens.lifetimeAmount",
                          { currency: currency.code },
                        )}
                        value={
                          <span className="inline-flex items-center gap-1.5 font-semibold tabular-nums">
                            {slice?.billing
                              ? billingAmount(slice.billing)
                              : tokenCountPlaceholder(null, usageStatus)}
                            {incomplete || usageStatus === "error" ? (
                              <HelpPopover label={t("tokens.usageStatus")}>
                                {usageStatus === "error" ? (
                                  <p>{t("tokens.usageFailed")}</p>
                                ) : null}
                                {slice?.billing ? (
                                  <BillingNote amounts={slice.billing} />
                                ) : null}
                              </HelpPopover>
                            ) : null}
                          </span>
                        }
                      />
                      <DataField
                        className="row-span-2 grid grid-rows-subgrid"
                        label={t(
                          period === "today"
                            ? "tokens.todayTokens"
                            : "tokens.lifetimeTokens",
                        )}
                        value={
                          <CompactCount
                            placeholder={tokenCountPlaceholder(
                              slice ?? null,
                              usageStatus,
                            )}
                            value={slice?.total_tokens}
                          />
                        }
                      />
                      <UsagePerformanceMeter
                        layout="fields"
                        key={`${coreSessionKey}:${token.id}`}
                        target={{
                          kind: "token",
                          id: token.id,
                          name: token.name,
                        }}
                        ready={isReady && !catalog.stale}
                        performance={
                          usageStatus === "error"
                            ? undefined
                            : slice?.performance
                        }
                        status={usageStatus}
                        periodLabel={t(
                          period === "today"
                            ? "tokens.today"
                            : "tokens.lifetime",
                        )}
                        scopeDescription={t("tokens.performanceScope")}
                      />
                    </div>
                    <ActionGroup className="row-start-3 gap-1 *:h-auto *:min-h-7 *:max-w-full *:flex-wrap *:wrap-anywhere *:whitespace-normal @max-[480px]/token-list:ml-0 @max-[480px]/token-list:justify-start @[480px]/token-list:col-start-2 @[480px]/token-list:row-start-1 @[720px]/token-list:col-start-3">
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={
                          !isReady ||
                          catalog.status !== "ready" ||
                          catalog.stale ||
                          deletingID !== null ||
                          !inferenceURL
                        }
                        onClick={() => setSetupToken(token)}
                        type="button"
                        aria-label={t("clientSetup.configureToken", {
                          name: token.name,
                        })}
                        title={t("clientSetup.configureToken", {
                          name: token.name,
                        })}
                      >
                        <Cable aria-hidden="true" />
                        {t("clientSetup.title")}
                      </Button>
                      <IconButton
                        disabled={!isReady || deletingID !== null}
                        label={t("tokenMetadata.open", { name: token.name })}
                        onClick={() => setMetadataToken(token)}
                        size="icon-sm"
                        type="button"
                        variant="ghost"
                      >
                        <ScanText aria-hidden="true" />
                      </IconButton>
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={
                          !isReady ||
                          catalog.stale ||
                          deletingID !== null ||
                          creating
                        }
                        onClick={() => openEdit(token)}
                        type="button"
                        aria-label={t("tokens.editToken", { name: token.name })}
                        title={t("tokens.editToken", { name: token.name })}
                      >
                        <SquarePen aria-hidden="true" />
                        <span className="@[480px]/token-list:sr-only @[960px]/token-list:not-sr-only">
                          {t("tokens.edit")}
                        </span>
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={
                          !isReady || deletingID !== null || copyingID !== null
                        }
                        onClick={() => void copyToken(token.id)}
                        type="button"
                        title={
                          isCopying
                            ? t("common.copying")
                            : isCopied
                              ? t("common.copied")
                              : t("common.copy")
                        }
                      >
                        {isCopying ? (
                          <LoaderCircle
                            animateOnHover={false}
                            className="animate-spin motion-reduce:animate-none"
                          />
                        ) : isCopied ? (
                          <Check />
                        ) : (
                          <Copy />
                        )}
                        <span className="@[480px]/token-list:sr-only @[960px]/token-list:not-sr-only">
                          {isCopying
                            ? t("common.copying")
                            : isCopied
                              ? t("common.copied")
                              : t("common.copy")}
                        </span>
                      </Button>
                      <Button
                        className="text-danger-foreground hover:bg-danger-wash hover:text-danger-foreground"
                        title={
                          deletingID === token.id
                            ? t("tokens.deleting")
                            : t("common.delete")
                        }
                        disabled={!isReady || deletingID !== null}
                        onClick={() => {
                          revealGeneration.current += 1;
                          setCopyingID(null);
                          setCopiedID(null);
                          setPendingDelete(token);
                          setRemoveConfigs(true);
                          setError(null);
                        }}
                        type="button"
                        size="sm"
                        variant="ghost"
                      >
                        <Trash2 />
                        <span className="@[480px]/token-list:sr-only @[960px]/token-list:not-sr-only">
                          {deletingID === token.id
                            ? t("tokens.deleting")
                            : t("common.delete")}
                        </span>
                      </Button>
                    </ActionGroup>
                  </article>
                </DataRow>
              );
            })}
          </Panel>
        )}
      </div>

      <Dialog
        open={createOpen}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && !creating) closeCreate();
        }}
      >
        <DialogContent showCloseButton={!shownCreating}>
          <DialogHeader>
            <KeyRound
              aria-hidden="true"
              className="mb-1 size-5 text-muted-foreground"
              strokeWidth={1.5}
            />
            <DialogTitle>
              {shownEditing ? t("tokens.editTitle") : t("tokens.createTitle")}
            </DialogTitle>
            <DialogDescription>
              {shownEditing ? t("tokens.editHint") : t("tokens.createHint")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(event) => void submitCreate(event)}>
            <div className="grid gap-1">
              <Field htmlFor="access-token-name" label={t("tokens.name")}>
                <Input
                  aria-describedby={
                    shownCreateError?.nameInvalid
                      ? "access-token-name-error"
                      : undefined
                  }
                  aria-invalid={shownCreateError?.nameInvalid || undefined}
                  autoComplete="off"
                  id="access-token-name"
                  maxLength={64}
                  onChange={(event) => {
                    setName(event.currentTarget.value);
                    setCreateError(null);
                  }}
                  placeholder={t("tokens.namePlaceholder")}
                  ref={nameInput}
                  value={shownName}
                />
              </Field>
              {shownCreateError && !shownCreateError.servicesInvalid ? (
                <FormMessage id="access-token-name-error" tone="error">
                  {shownCreateError.message}
                </FormMessage>
              ) : null}
            </div>
            <div className="mt-4">
              <AccessTokenServicesField
                disabled={shownCreating}
                error={
                  shownCreateError?.servicesInvalid
                    ? shownCreateError.message
                    : null
                }
                onChange={(next) => {
                  setServicesDraft(next);
                  if (createError?.servicesInvalid) setCreateError(null);
                }}
                services={services}
                value={shownServices}
              />
            </div>
            <DialogFooter className="mt-5">
              <Button
                variant="outline"
                disabled={shownCreating}
                onClick={closeCreate}
                type="button"
              >
                {t("common.cancel")}
              </Button>
              <Button disabled={shownCreating} type="submit">
                {shownEditing
                  ? shownCreating
                    ? t("common.saving")
                    : t("common.save")
                  : shownCreating
                    ? t("tokens.creating")
                    : t("tokens.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      {setupToken &&
        isReady &&
        catalog.status === "ready" &&
        !catalog.stale &&
        catalog.items.some((token) => token.id === setupToken.id) && (
          <ClientSetupDialog
            conversionEngine={conversionEngine}
            key={`${coreSessionKey}:${inferenceURL}:${setupToken.id}`}
            token={setupToken}
            tokens={catalog.items}
            inferenceURL={inferenceURL}
            attentionFirst
            onClose={() => setSetupToken(null)}
          />
        )}
      <TokenMetadataDialog
        onClose={() => setMetadataToken(null)}
        token={metadataToken}
      />
      <ConfirmDialog
        cancelLabel={t("common.cancel")}
        confirmLabel={
          deletingID === pendingDelete?.id
            ? t("tokens.deleting")
            : t("tokens.confirmDelete")
        }
        description={
          <>
            <p>
              {catalog.items.length === 1
                ? t("tokens.deleteLast", { name: pendingDelete?.name ?? "" })
                : t("tokens.deleteBody", { name: pendingDelete?.name ?? "" })}
            </p>
            <p>{t("tokens.irreversible")}</p>
            {deleteClients.length > 0 ? (
              <>
                <p>
                  {t("tokens.usedBy", {
                    name: pendingDelete?.name ?? "",
                    clients: clientNames(deleteClients),
                  })}
                </p>
                <Label className="flex items-center gap-2 text-foreground">
                  <Checkbox
                    checked={removeConfigs}
                    disabled={deletingID !== null}
                    onCheckedChange={(checked) =>
                      setRemoveConfigs(checked === true)
                    }
                  />
                  {t("tokens.removeConfigs")}
                </Label>
              </>
            ) : null}
          </>
        }
        destructive
        disabled={deletingID !== null}
        onCancel={() => setPendingDelete(null)}
        onConfirm={() => void remove()}
        open={pendingDelete !== null}
        title={t("tokens.deleteTitle")}
      />
    </section>
  );
}
