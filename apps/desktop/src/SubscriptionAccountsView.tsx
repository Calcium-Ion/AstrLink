import { useEffect, useMemo, useState } from "react";

import { Plus, RefreshCw } from "@/components/icons";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { IconButton } from "@/components/IconButton";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { ServiceKindIcon } from "@/components/ServiceKindIcon";
import { StatusDot } from "@/components/StatusDot";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import {
  PACKAGE_STRATEGIES,
  type PackageStrategy,
  type ServicePackage,
} from "./bridge";
import { useT } from "./i18n";
import { PageHeader } from "./PageHeader";
import type { ServiceQuotaEstimate } from "./pricing-model";
import {
  effectivePreferredServiceId,
  isAccountUnavailableForRouting,
  memberWindowTotals,
  packageBrand,
  packageCards,
  packageMemberPlans,
  type PackageCard,
  type UsageEntry,
} from "./service-package-model";
import {
  isSubscriptionKind,
  serviceKindLabel,
  type Service,
} from "./service-model";
import { packageTitle, type StrategyControl } from "./ServicePackageGrid";
import {
  SubscriptionAccountRow,
  type SubscriptionAccountRowActions,
} from "./SubscriptionAccountRow";
import { planTypeLabel } from "./subscription-usage-model";

const ALL_PROVIDERS = "all";

function serviceMatchesAccountQuery(
  service: Service,
  entry: UsageEntry | undefined,
  needle: string,
): boolean {
  if (!needle) return true;
  const plan = planTypeLabel(
    entry?.usage?.plan_type,
    service.subscription?.provider,
  );
  const fields = [
    service.name,
    serviceKindLabel(service.kind),
    service.subscription?.account_hint,
    service.subscription?.provider_account_id,
    plan,
    ...service.models,
  ];
  return fields.some((value) => value?.toLocaleLowerCase().includes(needle));
}

/**
 * Dedicated workspace for managing all subscription accounts across providers.
 * Shares the exact same compact dual-bar account rows, preferred pinning, and
 * direct clone+OAuth add flow as the expanded package tray.
 */
export function SubscriptionAccountsView({
  services,
  packages,
  initialPackageId,
  usage,
  estimates,
  ready,
  busy,
  actingID,
  refreshing,
  now,
  error,
  packagesError,
  onReloadPackages,
  strategy,
  actions,
  onAddAccount,
  onAddSubscription,
  onRefresh,
  onBack,
}: {
  /** All services in routing order. */
  services: Service[];
  packages: ServicePackage[] | null;
  initialPackageId?: string;
  usage: Record<string, UsageEntry | undefined>;
  estimates: ServiceQuotaEstimate[];
  ready: boolean;
  busy: boolean;
  actingID: string | null;
  refreshing: ReadonlySet<string>;
  now: Date;
  error: string | null;
  packagesError: string | null;
  onReloadPackages: () => void;
  strategy: StrategyControl;
  actions: SubscriptionAccountRowActions;
  onAddAccount: (service: Service) => void;
  onAddSubscription: () => void;
  onRefresh: () => void;
  onBack: () => void;
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const [selectedPackageID, setSelectedPackageID] = useState<string>(
    initialPackageId ?? ALL_PROVIDERS,
  );

  useEffect(() => {
    setSelectedPackageID(initialPackageId ?? ALL_PROVIDERS);
  }, [initialPackageId]);

  const allCards = useMemo(
    () => packageCards(services, packages),
    [services, packages],
  );
  const totals = useMemo(
    () => memberWindowTotals(allCards, estimates),
    [allCards, estimates],
  );
  const subscriptionCards = useMemo(
    () =>
      allCards.filter((card) =>
        card.services.some((service) => isSubscriptionKind(service.kind)),
      ),
    [allCards],
  );

  // Fall back to "All" if the previously selected package was removed.
  const activePackageID =
    selectedPackageID !== ALL_PROVIDERS &&
    subscriptionCards.some((card) => card.id === selectedPackageID)
      ? selectedPackageID
      : ALL_PROVIDERS;

  const selectedCard = useMemo(
    () =>
      activePackageID === ALL_PROVIDERS
        ? null
        : (subscriptionCards.find((card) => card.id === activePackageID) ??
          null),
    [activePackageID, subscriptionCards],
  );

  const needle = query.trim().toLocaleLowerCase();

  const visibleGroups = useMemo(() => {
    const scope = selectedCard ? [selectedCard] : subscriptionCards;
    return scope
      .map((card) => ({
        card,
        services: card.services.filter(
          (service) =>
            isSubscriptionKind(service.kind) &&
            serviceMatchesAccountQuery(service, usage[service.id], needle),
        ),
      }))
      .filter((group) => group.services.length > 0);
  }, [needle, selectedCard, subscriptionCards, usage]);

  const totalAccountCount = useMemo(
    () =>
      subscriptionCards.reduce(
        (sum, card) =>
          sum +
          card.services.filter((service) => isSubscriptionKind(service.kind))
            .length,
        0,
      ),
    [subscriptionCards],
  );

  const scopedServices = useMemo(
    () =>
      (selectedCard ? [selectedCard] : subscriptionCards).flatMap((card) =>
        card.services.filter((service) => isSubscriptionKind(service.kind)),
      ),
    [selectedCard, subscriptionCards],
  );

  const summaryCounts = useMemo(() => {
    let available = 0;
    let disabled = 0;
    let attention = 0;
    for (const service of scopedServices) {
      if (!service.enabled) {
        disabled++;
      } else if (
        isAccountUnavailableForRouting(service, usage[service.id], now)
      ) {
        attention++;
      } else {
        available++;
      }
    }
    return {
      total: scopedServices.length,
      available,
      disabled,
      attention,
    };
  }, [now, scopedServices, usage]);

  const providerOptions = useMemo(
    () => [
      {
        value: ALL_PROVIDERS,
        label: t("subscriptionAccounts.allProviders"),
        count: totalAccountCount,
      },
      ...subscriptionCards.map((card) => ({
        value: card.id,
        label: packageBrand(card),
        count: card.services.length,
      })),
    ],
    [subscriptionCards, t, totalAccountCount],
  );

  const selectedStrategy = selectedCard?.pkg?.strategy ?? "auto";
  const selectedPreferredId = selectedCard
    ? effectivePreferredServiceId(selectedCard)
    : undefined;
  const selectedPreferredAccount =
    selectedCard && selectedPreferredId
      ? selectedCard.services.find(
          (service) => service.id === selectedPreferredId,
        )
      : undefined;
  const selectedStrategyError =
    selectedCard && strategy.error?.id === selectedCard.id
      ? strategy.error.message
      : null;

  const handlePrimaryAdd = () => {
    if (selectedCard?.services[0]) {
      onAddAccount(selectedCard.services[0]);
      return;
    }
    onAddSubscription();
  };

  const renderGroupHeader = (card: PackageCard) => {
    const title = packageTitle(card, usage, t);
    const brand = packageBrand(card);
    const memberPlans = packageMemberPlans(card.services, usage);
    const currentStrategy = card.pkg?.strategy ?? "auto";
    const meta = [
      t("packages.accountCount", { count: card.services.length }),
      !card.pkg?.plan_type && memberPlans.length > 0
        ? memberPlans.join(" / ")
        : null,
    ]
      .filter(Boolean)
      .join(" · ");

    return (
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b bg-muted/30 px-3 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <ServiceKindIcon kind={card.services[0].kind} size={18} />
          <span className="truncate text-xs font-semibold">{title}</span>
          <span className="truncate text-micro text-muted-foreground tabular-nums">
            {meta}
          </span>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {card.pkg && card.services.length > 1 ? (
            <SegmentedControl<PackageStrategy>
              disabled={!ready || strategy.savingID !== null}
              label={t("packages.strategyNamed", { name: title })}
              onValueChange={(value) => strategy.onChange(card.id, value)}
              options={PACKAGE_STRATEGIES.map((value) => ({
                value,
                label: t(`packages.strategiesShort.${value}`),
              }))}
              value={currentStrategy}
            />
          ) : null}
          <Button
            aria-label={t("packages.addAccount", { brand })}
            data-testid={`group-add-account-${card.id}`}
            disabled={!ready || actingID !== null}
            onClick={() => onAddAccount(card.services[0])}
            size="xs"
            type="button"
            variant="outline"
          >
            <Plus aria-hidden="true" className="size-3" />
            {t("packages.addAccountButton")}
          </Button>
        </div>
      </div>
    );
  };

  return (
    <section
      aria-labelledby="subscription-accounts-heading"
      className="@container gutter-frame flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden"
      data-testid="subscription-accounts-view"
    >
      <PageHeader
        actions={
          <>
            <SearchInput
              className="w-52 @max-[720px]:w-40"
              clearLabel={t("common.clearSearch")}
              label={t("subscriptionAccounts.searchLabel")}
              onValueChange={setQuery}
              placeholder={t("subscriptionAccounts.searchPlaceholder")}
              value={query}
            />
            <IconButton
              disabled={!ready || busy}
              label={
                busy
                  ? t("common.refreshing")
                  : t("subscriptionAccounts.refreshUsage")
              }
              onClick={onRefresh}
              size="icon"
              type="button"
            >
              <RefreshCw
                aria-hidden="true"
                className={cn(
                  "motion-reduce:animate-none",
                  (busy || refreshing.size > 0) &&
                    "animate-spin motion-reduce:animate-none",
                )}
              />
            </IconButton>
            <Button
              data-testid="subscription-accounts-add"
              disabled={!ready || busy || actingID !== null}
              onClick={handlePrimaryAdd}
              type="button"
            >
              <Plus aria-hidden="true" />
              {t("packages.addAccountButton")}
            </Button>
          </>
        }
        actionsClassName="ml-auto min-w-0 shrink flex-wrap justify-end gap-1.5"
        back={{
          label: t("services.title"),
          onClick: onBack,
        }}
        className="mb-2 flex-wrap gap-y-2"
        title={t("subscriptionAccounts.title")}
        titleId="subscription-accounts-heading"
        variant="compact"
      />

      {subscriptionCards.length > 0 ? (
        <div className="mb-2 flex shrink-0 flex-wrap items-center justify-between gap-2">
          <SegmentedControl<string>
            label={t("subscriptionAccounts.filterProvider")}
            onValueChange={setSelectedPackageID}
            options={providerOptions}
            value={activePackageID}
          />
          {selectedCard?.pkg && selectedCard.services.length > 1 ? (
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <span className="text-xs font-medium text-muted-foreground">
                {t("packages.strategy")}
              </span>
              <SegmentedControl<PackageStrategy>
                disabled={!ready || strategy.savingID !== null}
                label={t("packages.strategyNamed", {
                  name: packageTitle(selectedCard, usage, t),
                })}
                onValueChange={(value) =>
                  strategy.onChange(selectedCard.id, value)
                }
                options={PACKAGE_STRATEGIES.map((value) => ({
                  value,
                  label: t(`packages.strategies.${value}`),
                }))}
                value={selectedStrategy}
              />
            </div>
          ) : null}
        </div>
      ) : null}

      {subscriptionCards.length > 0 ? (
        <div
          className="mb-2 flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 border-b pb-2 text-xs text-muted-foreground tabular-nums"
          data-testid="subscription-accounts-summary"
        >
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span>
              {t("subscriptionAccounts.summaryTotal", {
                count: summaryCounts.total,
              })}
            </span>
            <span className="inline-flex items-center gap-1.5 text-foreground">
              <StatusDot tone="positive" />
              {t("subscriptionAccounts.summaryHealthy", {
                count: summaryCounts.available,
              })}
            </span>
            {summaryCounts.attention > 0 ? (
              <span className="inline-flex items-center gap-1.5 text-warning-foreground">
                <StatusDot tone="pending" />
                {t("subscriptionAccounts.summaryAttention", {
                  count: summaryCounts.attention,
                })}
              </span>
            ) : null}
            {summaryCounts.disabled > 0 ? (
              <span className="inline-flex items-center gap-1.5">
                <StatusDot tone="neutral" />
                {t("subscriptionAccounts.summaryDisabled", {
                  count: summaryCounts.disabled,
                })}
              </span>
            ) : null}
          </div>
          {selectedCard?.pkg && selectedCard.services.length > 1 ? (
            <span
              className="truncate text-micro text-muted-foreground"
              data-testid="subscription-accounts-routing-summary"
              title={t(`packages.strategyHints.${selectedStrategy}`)}
            >
              {selectedStrategy === "preferred" && selectedPreferredAccount
                ? t("subscriptionAccounts.activePreferred", {
                    name: selectedPreferredAccount.name,
                  })
                : t("subscriptionAccounts.activeRouting", {
                    strategy: t(`packages.strategies.${selectedStrategy}`),
                  })}
            </span>
          ) : null}
        </div>
      ) : null}

      {error ? (
        <FormMessage className="mb-2" tone="error">
          {error}
        </FormMessage>
      ) : null}
      {packagesError && services.length > 0 ? (
        <FormMessage className="mb-2" tone="warning">
          {t("packages.loadFailed", { message: packagesError })}
          <Button onClick={onReloadPackages} type="button" variant="ghost">
            {t("common.retry")}
          </Button>
        </FormMessage>
      ) : null}
      {selectedStrategyError ? (
        <FormMessage className="mb-2" tone="error">
          {t("packages.strategyFailed", { message: selectedStrategyError })}
        </FormMessage>
      ) : null}

      <div
        className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain"
        data-testid="subscription-accounts-list"
      >
        {busy && subscriptionCards.length === 0 ? (
          <EmptyState title={t("services.loading")} />
        ) : subscriptionCards.length === 0 ? (
          <EmptyState
            action={
              <Button
                disabled={!ready || busy}
                onClick={onAddSubscription}
                size="sm"
                type="button"
              >
                <Plus aria-hidden="true" />
                {t("packages.addSubscription")}
              </Button>
            }
            description={t("subscriptionAccounts.emptyHint")}
            title={t("subscriptionAccounts.emptyTitle")}
          />
        ) : visibleGroups.length === 0 ? (
          <EmptyState
            action={
              <Button
                onClick={() => setQuery("")}
                size="sm"
                type="button"
                variant="outline"
              >
                {t("services.clearFilters")}
              </Button>
            }
            description={t("subscriptionAccounts.emptySearchHint")}
            title={t("common.noSearchResults")}
          />
        ) : selectedCard ? (
          <div className="grid gap-1.5 pb-3">
            {visibleGroups[0].services.map((service) => (
              <SubscriptionAccountRow
                acting={actingID === service.id}
                actions={actions}
                isPreferred={selectedPreferredId === service.id}
                key={service.id}
                now={now}
                packageID={selectedCard.id}
                packageStrategy={selectedStrategy}
                ready={ready}
                refreshing={refreshing.has(service.id)}
                service={service}
                showPreferredControl={
                  Boolean(selectedCard.pkg) && selectedCard.services.length > 1
                }
                strategy={strategy}
                totals={totals[service.id]}
                usage={usage[service.id]}
              />
            ))}
          </div>
        ) : (
          <div className="grid gap-3 pb-3">
            {visibleGroups.map(({ card, services: groupServices }) => {
              const currentStrategy = card.pkg?.strategy ?? "auto";
              const groupPreferredId = effectivePreferredServiceId(card);
              const groupError =
                strategy.error?.id === card.id ? strategy.error.message : null;
              return (
                <section
                  aria-label={packageTitle(card, usage, t)}
                  className="overflow-hidden rounded-lg border bg-card"
                  data-package-id={card.id}
                  data-testid="subscription-accounts-group"
                  key={card.id}
                >
                  {renderGroupHeader(card)}
                  <div className="grid gap-1.5 p-2">
                    {groupError ? (
                      <FormMessage tone="error">
                        {t("packages.strategyFailed", { message: groupError })}
                      </FormMessage>
                    ) : null}
                    {groupServices.map((service) => (
                      <SubscriptionAccountRow
                        acting={actingID === service.id}
                        actions={actions}
                        isPreferred={groupPreferredId === service.id}
                        key={service.id}
                        now={now}
                        packageID={card.id}
                        packageStrategy={currentStrategy}
                        ready={ready}
                        refreshing={refreshing.has(service.id)}
                        service={service}
                        showPreferredControl={
                          Boolean(card.pkg) && card.services.length > 1
                        }
                        strategy={strategy}
                        totals={totals[service.id]}
                        usage={usage[service.id]}
                      />
                    ))}
                  </div>
                </section>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
