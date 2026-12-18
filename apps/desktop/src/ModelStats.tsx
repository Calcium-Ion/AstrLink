import { useEffect, useMemo, useRef, useState } from "react";

import { BarList, type BarListItem } from "@/components/BarList";
import { ClientTypeIcon } from "@/components/ClientTypeIcon";
import { CompactCount } from "@/components/CompactCount";
import { EmptyState } from "@/components/EmptyState";
import { ArrowUpRight, RefreshCw, Search } from "@/components/icons";
import { LoadingState } from "@/components/LoadingState";
import { Metric, MetricGroup } from "@/components/Metric";
import { ModelBrandIcon } from "@/components/ModelBrandIcon";
import { Panel, PanelHeader } from "@/components/Panel";
import { ServiceKindIcon } from "@/components/ServiceKindIcon";
import { Sparkline } from "@/components/Sparkline";
import {
  CacheRate,
  formatCacheRate,
  formatLatencyMs,
  LatencyDuration,
  TokensPerSecond,
} from "@/components/UsagePerformanceDetails";
import { UsageRangePicker } from "@/components/UsageRangePicker";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";
import { useBillingSummary } from "./BillingOverview";
import { getModelStats } from "./bridge";
import { useDisplayCurrency } from "./currency-display";
import {
  formatCompactNumber,
  formatExactNumber,
} from "./format-compact-number";
import { useT } from "./i18n";
import type { ModelStats as ModelStatsData } from "./model-stats-model";
import {
  buildActiveModelList,
  buildClientBreakdownRows,
  buildModelSparklines,
  buildProviderRows,
  formatCacheRatePercent,
  formatPercentNumber,
  formatSuccessRate,
  formatTpsValue,
  formatUsageRangeLabel,
  matchingSummaryWindow,
  modelBillingCost,
  sortProvidersByCacheRate,
  type ModelProviderRow,
} from "./model-stats-view-model";
import type { ServiceCatalog } from "./Overview";
import { PageHeader } from "./PageHeader";
import { billingAmount, hasBillingAmount } from "./pricing-model";
import type { RecordsTarget } from "./request-live-model";
import {
  resolveUsageWindow,
  USAGE_RANGE_PRESETS,
  usageRangeKey,
  type UsageRange,
  type UsageState,
  type UsageWindow,
} from "./usage-range";

type ModelStatsRequestState = {
  status: "blocked" | "idle" | "loading" | "ready" | "error";
  stats: ModelStatsData | null;
  rangeKey: string | null;
  error: string | null;
};

const SEARCH_THRESHOLD = 8;

function errorMessage(error: unknown, fallback: string): string {
  if (error instanceof Error && error.message.trim()) return error.message;
  return fallback;
}

export function ModelStats({
  catalog,
  coreSessionKey = null,
  initialModel,
  isReady,
  onBack,
  onOpenRecords,
  onRefreshUsage,
  onUsageRangeChange,
  usage,
  usageRange,
}: {
  catalog: ServiceCatalog;
  coreSessionKey?: string | null;
  initialModel?: string;
  isReady: boolean;
  onBack: () => void;
  onOpenRecords: (target: RecordsTarget) => void;
  onRefreshUsage?: () => void;
  onUsageRangeChange: (range: UsageRange) => void;
  usage: UsageState;
  usageRange: UsageRange;
}) {
  const t = useT();
  useDisplayCurrency();
  const rangeKey = usageRangeKey(usageRange);

  const activeFromUsage = useMemo(
    () => buildActiveModelList(usage.summary?.by_model ?? [], null),
    [usage.summary],
  );
  const [selectedModel, setSelectedModel] = useState<string | null>(
    () => initialModel ?? activeFromUsage[0]?.id ?? null,
  );
  const prevInitialModelRef = useRef(initialModel);
  useEffect(() => {
    if (prevInitialModelRef.current !== initialModel) {
      prevInitialModelRef.current = initialModel;
      if (initialModel !== undefined) {
        setSelectedModel(initialModel);
      }
    }
  }, [initialModel]);

  useEffect(() => {
    if (selectedModel === null && activeFromUsage.length > 0) {
      setSelectedModel(activeFromUsage[0].id);
    }
  }, [activeFromUsage, selectedModel]);

  const listModels = useMemo(
    () => buildActiveModelList(usage.summary?.by_model ?? [], selectedModel),
    [usage.summary, selectedModel],
  );

  const [searchQuery, setSearchQuery] = useState("");
  const showSearch = listModels.length > SEARCH_THRESHOLD;
  const filteredModels = useMemo(() => {
    const query = showSearch ? searchQuery.trim().toLowerCase() : "";
    if (!query) return listModels;
    return listModels.filter((item) => item.id.toLowerCase().includes(query));
  }, [listModels, searchQuery, showSearch]);

  const [reloadToken, setReloadToken] = useState(0);
  const [requestState, setRequestState] = useState<ModelStatsRequestState>({
    status: isReady ? "idle" : "blocked",
    stats: null,
    rangeKey: null,
    error: null,
  });
  const generationRef = useRef(0);
  const loadFailedTextRef = useRef("");
  loadFailedTextRef.current = t("modelStats.loadFailed");

  const summaryWindow = matchingSummaryWindow(usage.summary, usageRange);
  const activeWindowRef = useRef<{
    cacheKey: string;
    window: UsageWindow;
  } | null>(null);
  const activeWindowCacheKey = `${rangeKey}:${reloadToken}:${summaryWindow?.from ?? ""}:${summaryWindow?.to ?? ""}`;
  if (
    !activeWindowRef.current ||
    activeWindowRef.current.cacheKey !== activeWindowCacheKey
  ) {
    const nextWindow =
      summaryWindow ?? resolveUsageWindow(usageRange, new Date());
    const prev = activeWindowRef.current?.window;
    const sameBounds =
      prev !== undefined &&
      prev.preset === nextWindow.preset &&
      prev.from === nextWindow.from &&
      prev.to === nextWindow.to &&
      prev.time_zone === nextWindow.time_zone;
    activeWindowRef.current = {
      cacheKey: activeWindowCacheKey,
      window: sameBounds ? prev : nextWindow,
    };
  }
  const activeWindow = activeWindowRef.current.window;

  useEffect(() => {
    if (!isReady) {
      generationRef.current += 1;
      setRequestState({
        status: "blocked",
        stats: null,
        rangeKey: null,
        error: null,
      });
      return;
    }
    if (!selectedModel) {
      generationRef.current += 1;
      setRequestState({
        status: "idle",
        stats: null,
        rangeKey: null,
        error: null,
      });
      return;
    }
    const generation = ++generationRef.current;
    let cancelled = false;

    setRequestState((current) => ({
      status: "loading",
      stats:
        current.stats?.model === selectedModel && current.rangeKey === rangeKey
          ? current.stats
          : null,
      rangeKey,
      error: null,
    }));

    void getModelStats(selectedModel, activeWindow)
      .then((next) => {
        if (cancelled || generationRef.current !== generation) return;
        setRequestState({
          status: "ready",
          stats: next,
          rangeKey,
          error: null,
        });
      })
      .catch((error) => {
        if (cancelled || generationRef.current !== generation) return;
        setRequestState({
          status: "error",
          stats: null,
          rangeKey,
          error: errorMessage(error, loadFailedTextRef.current),
        });
      });

    return () => {
      cancelled = true;
    };
  }, [
    activeWindow,
    coreSessionKey,
    isReady,
    rangeKey,
    reloadToken,
    selectedModel,
  ]);

  const displayStats =
    requestState.stats &&
    requestState.stats.model === selectedModel &&
    requestState.rangeKey === rangeKey
      ? requestState.stats
      : null;

  const billingWindow = selectedModel ? activeWindow : null;
  const { summary: billingSummary } = useBillingSummary({
    from: billingWindow?.from,
    to: billingWindow?.to,
    ready: isReady && selectedModel !== null && usage.status !== "blocked",
    revision: `${reloadToken}:${billingWindow?.from ?? ""}:${billingWindow?.to ?? ""}`,
  });

  const cost = selectedModel
    ? modelBillingCost(billingSummary, selectedModel)
    : null;
  const costText = cost && hasBillingAmount(cost) ? billingAmount(cost) : null;

  const rangeLabel = formatUsageRangeLabel(
    usageRange,
    t("usageRange.today"),
    (preset) => t(`overview.range.${preset}`),
  );

  const sparklines = useMemo(
    () => (displayStats ? buildModelSparklines(displayStats) : null),
    [displayStats],
  );
  const providerRows = useMemo(
    () =>
      displayStats
        ? buildProviderRows(displayStats.by_service, catalog.items)
        : [],
    [catalog.items, displayStats],
  );
  const providerCacheBars = useMemo<BarListItem[]>(
    () =>
      sortProvidersByCacheRate(providerRows).map((row) => ({
        key: row.key,
        label: (
          <span
            className="inline-flex max-w-36 items-center gap-1.5 truncate"
            title={row.name}
          >
            {row.kind ? <ServiceKindIcon kind={row.kind} size={13} /> : null}
            <span className="truncate">{row.name}</span>
          </span>
        ),
        value:
          row.performance.cache_hit_rate != null
            ? row.performance.cache_hit_rate * 100
            : 0,
        display:
          row.performance.cache_hit_rate != null
            ? formatCacheRatePercent(row.performance.cache_hit_rate)
            : "—",
      })),
    [providerRows],
  );
  const clientRows = useMemo(
    () =>
      displayStats ? buildClientBreakdownRows(displayStats.by_client) : [],
    [displayStats],
  );
  const clientCallBars = useMemo<BarListItem[]>(
    () =>
      clientRows.map((row) => ({
        key: row.key,
        label: (
          <span
            className="inline-flex max-w-36 items-center gap-1.5 truncate"
            title={row.label}
          >
            <ClientTypeIcon clientType={row.clientType} decorative size={13} />
            <span className="truncate">{row.label}</span>
          </span>
        ),
        value: row.requests,
        display: t("overview.requestTimes", {
          value: formatCompactNumber(row.requests),
        }),
      })),
    [clientRows, t],
  );

  const openProviderRecords = (row: ModelProviderRow) => {
    if (!row.inCatalog || !row.serviceId || !displayStats) return;
    onOpenRecords({
      serviceId: row.serviceId,
      models: [displayStats.model],
      range: usageRange,
    });
  };

  const totalRequests = displayStats
    ? displayStats.totals.requests + displayStats.totals.failed_requests
    : 0;
  const overallSuccessRate = displayStats
    ? formatSuccessRate(
        displayStats.totals.requests,
        displayStats.totals.failed_requests,
      )
    : null;
  const hasUsage =
    displayStats !== null &&
    (totalRequests > 0 || displayStats.totals.total_tokens > 0);

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden"
      data-slot="model-stats-workspace"
    >
      <PageHeader
        actions={
          <>
            <UsageRangePicker
              ariaLabel={t("overview.rangeLabel")}
              className="min-w-24"
              custom
              onChange={(next) => {
                if (next !== null) onUsageRangeChange(next);
              }}
              presets={USAGE_RANGE_PRESETS}
              value={usageRange}
            />
            <Button
              disabled={!selectedModel}
              onClick={() => {
                if (!selectedModel) return;
                onOpenRecords({ models: [selectedModel], range: usageRange });
              }}
              size="sm"
              type="button"
              variant="outline"
            >
              {t("modelStats.viewRequests")}
              <ArrowUpRight aria-hidden="true" className="size-3.5" />
            </Button>
          </>
        }
        back={{ label: t("overview.title"), onClick: onBack }}
        title={t("modelStats.title")}
      />

      {!isReady ? (
        <div className="flex min-h-0 flex-1 items-center justify-center">
          <EmptyState
            className="w-full max-w-md border-0"
            title={t("modelStats.waitingGateway")}
          />
        </div>
      ) : listModels.length === 0 ? (
        <div className="flex min-h-0 flex-1 items-center justify-center">
          {usage.status === "loading" ? (
            <LoadingState label={t("modelStats.loading")} />
          ) : usage.status === "error" ? (
            <EmptyState
              action={
                onRefreshUsage ? (
                  <Button
                    onClick={onRefreshUsage}
                    size="sm"
                    type="button"
                    variant="outline"
                  >
                    {t("common.retry")}
                  </Button>
                ) : undefined
              }
              className="w-full max-w-md border-0"
              description={usage.error ?? undefined}
              title={t("modelStats.loadFailed")}
            />
          ) : (
            <EmptyState
              className="w-full max-w-md border-0"
              description={t("modelStats.emptyDescription")}
              title={t("modelStats.emptyTitle")}
            />
          )}
        </div>
      ) : (
        <div className="grid min-h-0 flex-1 grid-cols-1 grid-rows-[auto_minmax(0,1fr)] gap-3 overflow-hidden @min-[720px]/workspace-surface:grid-cols-[248px_minmax(0,1fr)] @min-[720px]/workspace-surface:grid-rows-1">
          <Panel
            aria-labelledby="model-stats-list-heading"
            className="flex max-h-44 min-h-0 flex-col @min-[720px]/workspace-surface:max-h-none"
            data-testid="model-stats-list"
          >
            <PanelHeader size="sm">
              <h2
                className="text-xs font-semibold tabular-nums"
                id="model-stats-list-heading"
              >
                {t("modelStats.activeModels")} · {listModels.length}
              </h2>
            </PanelHeader>
            {showSearch ? (
              <div className="relative shrink-0 border-b px-2.5 py-1.5">
                <Search
                  aria-hidden="true"
                  className="pointer-events-none absolute top-1/2 left-4.5 size-3.5 -translate-y-1/2 text-muted-foreground"
                />
                <Input
                  aria-label={t("modelStats.searchModels")}
                  className="h-7 pl-7 text-xs"
                  onChange={(event) =>
                    setSearchQuery(event.currentTarget.value)
                  }
                  placeholder={t("modelStats.searchPlaceholder")}
                  type="search"
                  value={searchQuery}
                />
              </div>
            ) : null}
            <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
              {filteredModels.length === 0 ? (
                <p className="px-3 py-4 text-center text-xs text-muted-foreground">
                  {t("services.noModelSuggestions")}
                </p>
              ) : (
                <ul className="divide-y divide-border">
                  {filteredModels.map((item) => {
                    const selected = item.id === selectedModel;
                    const speed = item.performance?.output_tokens_per_second;
                    const cache = item.performance?.cache_hit_rate;
                    return (
                      <li key={item.id}>
                        <Button
                          aria-current={selected ? "true" : undefined}
                          className={cn(
                            "flex h-auto w-full min-w-0 flex-col items-stretch justify-start gap-1 rounded-none px-3 py-2 text-left font-normal focus-visible:ring-inset",
                            selected
                              ? "bg-muted hover:bg-muted"
                              : "bg-transparent hover:bg-muted/50",
                          )}
                          data-model={item.id}
                          data-selected={selected ? "true" : "false"}
                          data-testid="model-stats-item"
                          onClick={() => setSelectedModel(item.id)}
                          type="button"
                          variant="ghost"
                        >
                          <span className="flex w-full min-w-0 items-center justify-between gap-2">
                            <span className="flex min-w-0 items-center gap-1.5">
                              <ModelBrandIcon model={item.id} size={14} />
                              <span
                                className={cn(
                                  "truncate text-xs text-foreground",
                                  selected ? "font-semibold" : "font-medium",
                                )}
                                title={item.id}
                              >
                                {item.id}
                              </span>
                            </span>
                            <CompactCount
                              className="shrink-0 text-xs font-medium text-foreground"
                              value={item.total_tokens}
                            />
                          </span>
                          <span className="flex w-full min-w-0 items-center justify-between gap-2 pl-5 text-micro text-muted-foreground tabular-nums">
                            <span className="truncate">
                              {speed != null ? formatTpsValue(speed) : "—"}
                            </span>
                            <span className="shrink-0">
                              {t("overview.cache")}{" "}
                              {cache != null
                                ? `${formatCacheRate(cache)}%`
                                : "—"}
                            </span>
                          </span>
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </Panel>

          <div
            aria-busy={requestState.status === "loading"}
            className="@container/model-stats-report flex min-h-0 min-w-0 flex-col gap-3 overflow-y-auto overscroll-contain pb-1"
            data-testid="model-stats-report"
          >
            {requestState.status === "loading" && !displayStats ? (
              <Panel className="flex min-h-56 items-center justify-center p-6">
                <LoadingState label={t("modelStats.loading")} />
              </Panel>
            ) : requestState.status === "error" ? (
              <Panel className="p-6">
                <EmptyState
                  action={
                    <Button
                      onClick={() => setReloadToken((current) => current + 1)}
                      size="sm"
                      type="button"
                      variant="outline"
                    >
                      {t("common.retry")}
                    </Button>
                  }
                  className="border-0 py-4"
                  description={requestState.error ?? undefined}
                  title={t("modelStats.loadFailed")}
                />
              </Panel>
            ) : displayStats ? (
              <>
                <Panel data-testid="model-stats-summary">
                  <PanelHeader
                    actions={
                      <div className="flex items-center gap-2 text-xs text-muted-foreground tabular-nums">
                        {requestState.status === "loading" ? (
                          <RefreshCw
                            aria-hidden="true"
                            className="size-3 animate-spin motion-reduce:animate-none"
                          />
                        ) : null}
                        <span>
                          {[
                            rangeLabel,
                            t("modelStats.requestsCount", {
                              count: totalRequests,
                              formatted: formatExactNumber(totalRequests),
                            }),
                            costText,
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </span>
                      </div>
                    }
                    size="sm"
                  >
                    <div className="flex min-w-0 items-center gap-2">
                      <ModelBrandIcon model={displayStats.model} size={16} />
                      <h2
                        className="truncate text-sm font-semibold"
                        title={displayStats.model}
                      >
                        {displayStats.model}
                      </h2>
                    </div>
                  </PanelHeader>

                  {!hasUsage ? (
                    <EmptyState
                      className="border-0 py-10"
                      description={t("modelStats.noUsageInRangeHint")}
                      title={t("modelStats.noUsageInRangeTitle")}
                    />
                  ) : (
                    <>
                      <MetricGroup
                        className="@min-[560px]/model-stats-report:grid-cols-4"
                        data-testid="model-stats-metrics"
                        responsive={false}
                      >
                        <Metric
                          detail={t("modelStats.metrics.tpsDetail", {
                            count: displayStats.performance.speed_samples,
                            formatted: formatExactNumber(
                              displayStats.performance.speed_samples,
                            ),
                            output: formatCompactNumber(
                              displayStats.totals.output_tokens,
                            ),
                          })}
                          label={t("modelStats.metrics.tps")}
                          size="sm"
                          trend={
                            sparklines ? (
                              <Sparkline
                                format={formatTpsValue}
                                label={t("modelStats.metrics.tps")}
                                points={sparklines.tps}
                              />
                            ) : undefined
                          }
                          value={
                            <TokensPerSecond
                              placeholder="—"
                              value={
                                displayStats.performance
                                  .output_tokens_per_second
                              }
                            />
                          }
                        />
                        <Metric
                          detail={t("modelStats.metrics.cacheDetail", {
                            read: formatCompactNumber(
                              displayStats.totals.cache_read_tokens,
                            ),
                            write: formatCompactNumber(
                              displayStats.totals.cache_write_tokens,
                            ),
                          })}
                          label={t("modelStats.metrics.cacheHitRate")}
                          size="sm"
                          trend={
                            sparklines ? (
                              <Sparkline
                                format={formatPercentNumber}
                                label={t("modelStats.metrics.cacheHitRate")}
                                points={sparklines.cacheHitRate}
                              />
                            ) : undefined
                          }
                          value={
                            <CacheRate
                              placeholder="—"
                              value={displayStats.performance.cache_hit_rate}
                            />
                          }
                        />
                        <Metric
                          detail={t("modelStats.metrics.avgLatency", {
                            value:
                              displayStats.performance.average_latency_ms !=
                              null
                                ? formatLatencyMs(
                                    displayStats.performance.average_latency_ms,
                                  )
                                : "—",
                          })}
                          label={t("modelStats.metrics.avgTtft")}
                          size="sm"
                          trend={
                            sparklines ? (
                              <Sparkline
                                format={formatLatencyMs}
                                label={t("modelStats.metrics.avgTtft")}
                                points={sparklines.ttft}
                              />
                            ) : undefined
                          }
                          value={
                            <LatencyDuration
                              placeholder="—"
                              value={displayStats.performance.average_ttft_ms}
                            />
                          }
                        />
                        <Metric
                          detail={
                            overallSuccessRate
                              ? t("modelStats.metrics.outcomesWithRate", {
                                  succeeded: formatExactNumber(
                                    displayStats.totals.requests,
                                  ),
                                  failed: formatExactNumber(
                                    displayStats.totals.failed_requests,
                                  ),
                                  rate: overallSuccessRate,
                                })
                              : t("modelStats.metrics.outcomes", {
                                  succeeded: formatExactNumber(
                                    displayStats.totals.requests,
                                  ),
                                  failed: formatExactNumber(
                                    displayStats.totals.failed_requests,
                                  ),
                                })
                          }
                          label={t("modelStats.metrics.totalTokens")}
                          size="sm"
                          trend={
                            sparklines ? (
                              <Sparkline
                                format={(value) =>
                                  t("overview.requestTimes", {
                                    value: formatCompactNumber(value),
                                  })
                                }
                                label={t("modelStats.metrics.requestsTrend")}
                                points={sparklines.requests}
                              />
                            ) : undefined
                          }
                          value={
                            <CompactCount
                              value={displayStats.totals.total_tokens}
                            />
                          }
                        />
                      </MetricGroup>

                      <div className="grid grid-cols-1 gap-x-8 gap-y-4 border-t px-4 py-3.5 @min-[520px]/model-stats-report:grid-cols-2">
                        <section data-testid="model-stats-provider-cache">
                          <h3 className="mb-2 text-micro font-medium text-muted-foreground">
                            {t("modelStats.providerCacheTitle")}
                          </h3>
                          {providerCacheBars.length > 0 ? (
                            <BarList
                              items={providerCacheBars}
                              label={t("modelStats.providerCacheTitle")}
                              max={100}
                            />
                          ) : (
                            <p className="text-xs text-muted-foreground">
                              {t("modelStats.noProviderData")}
                            </p>
                          )}
                        </section>
                        <section data-testid="model-stats-client-calls">
                          <h3 className="mb-2 text-micro font-medium text-muted-foreground">
                            {t("modelStats.clientCallsTitle")}
                          </h3>
                          {clientCallBars.length > 0 ? (
                            <BarList
                              items={clientCallBars}
                              label={t("modelStats.clientCallsTitle")}
                            />
                          ) : (
                            <p className="text-xs text-muted-foreground">
                              {t("modelStats.noClientData")}
                            </p>
                          )}
                        </section>
                      </div>
                    </>
                  )}
                </Panel>

                {hasUsage && providerRows.length > 0 ? (
                  <Panel data-testid="model-stats-providers">
                    <PanelHeader
                      actions={
                        <span className="text-micro text-muted-foreground">
                          {t("modelStats.providerTableHint")}
                        </span>
                      }
                      size="sm"
                    >
                      <h3 className="text-xs font-semibold">
                        {t("modelStats.providerTableTitle")}
                      </h3>
                    </PanelHeader>
                    <Table
                      aria-label={t("modelStats.providerTableTitle")}
                      className="text-xs tabular-nums"
                    >
                      <TableHeader>
                        <TableRow className="hover:bg-transparent">
                          <TableHead className="pl-4">
                            {t("modelStats.columns.provider")}
                          </TableHead>
                          <TableHead className="text-right">
                            {t("modelStats.columns.requests")}
                          </TableHead>
                          <TableHead className="text-right">
                            {t("modelStats.columns.successRate")}
                          </TableHead>
                          <TableHead className="text-right">
                            {t("modelStats.columns.cacheRate")}
                          </TableHead>
                          <TableHead className="text-right">
                            {t("modelStats.columns.tps")}
                          </TableHead>
                          <TableHead className="text-right">
                            {t("modelStats.columns.ttft")}
                          </TableHead>
                          <TableHead className="pr-4 text-right">
                            {t("modelStats.columns.tokens")}
                          </TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {providerRows.map((row) => {
                          const clickable =
                            row.inCatalog && row.serviceId !== null;
                          return (
                            <TableRow
                              className={cn(
                                clickable
                                  ? "cursor-pointer hover:bg-muted/60"
                                  : "hover:bg-transparent",
                              )}
                              data-provider-id={row.serviceId ?? "unattributed"}
                              data-testid="model-stats-provider-row"
                              key={row.key}
                              onClick={
                                clickable
                                  ? () => openProviderRecords(row)
                                  : undefined
                              }
                            >
                              <TableCell className="max-w-52 pl-4">
                                <div className="flex min-w-0 items-center gap-2">
                                  {row.kind ? (
                                    <ServiceKindIcon
                                      kind={row.kind}
                                      size={14}
                                    />
                                  ) : (
                                    <span
                                      aria-hidden="true"
                                      className="inline-block size-3.5 shrink-0"
                                    />
                                  )}
                                  {clickable ? (
                                    <Button
                                      aria-label={t(
                                        "modelStats.inspectProvider",
                                        {
                                          provider: row.name,
                                          model: displayStats.model,
                                        },
                                      )}
                                      className="h-auto max-w-full min-w-0 shrink justify-start px-0 py-0 text-left text-xs font-medium text-foreground"
                                      onClick={(event) => {
                                        event.stopPropagation();
                                        openProviderRecords(row);
                                      }}
                                      size="xs"
                                      title={row.name}
                                      type="button"
                                      variant="link"
                                    >
                                      <span className="truncate">
                                        {row.name}
                                      </span>
                                    </Button>
                                  ) : (
                                    <span
                                      className="min-w-0 truncate text-muted-foreground"
                                      title={row.name}
                                    >
                                      {row.name}
                                    </span>
                                  )}
                                </div>
                              </TableCell>
                              <TableCell className="text-right">
                                {formatExactNumber(row.totalRequests)}
                              </TableCell>
                              <TableCell className="text-right">
                                {row.successRate ?? "—"}
                              </TableCell>
                              <TableCell className="text-right">
                                <CacheRate
                                  placeholder="—"
                                  value={row.performance.cache_hit_rate}
                                />
                              </TableCell>
                              <TableCell className="text-right">
                                <TokensPerSecond
                                  placeholder="—"
                                  value={
                                    row.performance.output_tokens_per_second
                                  }
                                />
                              </TableCell>
                              <TableCell className="text-right">
                                <LatencyDuration
                                  placeholder="—"
                                  value={row.performance.average_ttft_ms}
                                />
                              </TableCell>
                              <TableCell className="pr-4 text-right font-medium">
                                <CompactCount value={row.totalTokens} />
                              </TableCell>
                            </TableRow>
                          );
                        })}
                      </TableBody>
                    </Table>
                  </Panel>
                ) : null}
              </>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}
