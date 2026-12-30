import { Fragment, useEffect, useMemo, useRef, useState } from "react";

import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ArrowUpDown,
} from "@/components/icons";
import { FormMessage } from "@/components/FormMessage";
import { IconButton } from "@/components/IconButton";
import { OrderedList } from "@/components/OrderedList";
import { PackageLogo } from "@/components/PackageCard";
import { ServiceKindIcon } from "@/components/ServiceKindIcon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";

import { useT } from "./i18n";
import {
  effectiveKeyStrategy,
  hasServiceKeyPool,
} from "./service-key-pool-model";
import type { RoutableService, Service } from "./service-model";
import {
  allCardModels,
  cardCategory,
  cardRoutingAvailability,
  cardServedModels,
  cardServesModel,
  hasCrossSectionInterleaving,
  moveCardByAction,
  packageOrderRankMap,
  packageOrderTitle,
  partitionCardsBySection,
  reconcileDraftCards,
  replaceVisibleCardSlots,
  serviceOrderSummaryCards,
  type CardRoutingAvailability,
  type ServiceOrderCategory,
  type ServiceOrderMoveAction,
} from "./service-order-model";
import {
  effectivePreferredServiceId,
  reorderedServices,
  type PackageCard,
  type UsageEntry,
} from "./service-package-model";

const ALL_MODELS = "__all__";

function categoryBadgeVariant(
  category: ServiceOrderCategory,
): "accent" | "secondary" | "outline" {
  switch (category) {
    case "subscription":
      return "accent";
    case "coding_plan":
      return "secondary";
    case "relay":
      return "outline";
  }
}

function availabilityBadgeClass(availability: CardRoutingAvailability): string {
  switch (availability) {
    case "disconnected":
      return "border-warning-foreground/25 bg-warning-wash text-warning-foreground";
    case "risk_paused":
      return "border-danger-foreground/25 bg-danger-wash text-danger-foreground";
    default:
      return "";
  }
}

function rowMetaSummary<T extends RoutableService>(
  card: PackageCard<T>,
  selectedModel: string,
  t: ReturnType<typeof useT>,
): string {
  const parts: string[] = [];
  if (card.services.length > 1) {
    parts.push(t("packages.accountCount", { count: card.services.length }));
    const strategy = card.pkg?.strategy ?? "auto";
    const preferredId = effectivePreferredServiceId(card);
    const preferred = preferredId
      ? card.services.find((service) => service.id === preferredId)
      : undefined;
    const strategyText =
      strategy === "preferred" && preferred
        ? t("packages.preferredShort", { name: preferred.name })
        : t(`packages.strategiesShort.${strategy}`);
    parts.push(
      t("packages.orderDialog.packageStrategyMeta", { strategy: strategyText }),
    );
  } else if (card.services[0] && hasServiceKeyPool(card.services[0])) {
    const keys = card.services[0].http?.keys ?? [];
    const strategy = effectiveKeyStrategy(card.services[0].http?.key_strategy);
    parts.push(t("services.keyPool.keyCount", { count: keys.length }));
    parts.push(t(`services.keyPool.strategiesShort.${strategy}`));
  }

  const modelCount = cardServedModels(card).length;
  if (selectedModel !== ALL_MODELS) {
    parts.push(
      t("packages.orderDialog.matchedModelCount", {
        count: modelCount,
      }),
    );
  } else if (modelCount > 0) {
    parts.push(t("packages.orderDialog.modelCount", { count: modelCount }));
  } else {
    parts.push(t("packages.orderDialog.noModels"));
  }
  return parts.join(" · ");
}

export interface ServiceOrderDialogProps<T extends RoutableService = Service> {
  open: boolean;
  cards: PackageCard<T>[];
  usage?: Record<string, UsageEntry | undefined>;
  initialFocusId?: string | null;
  now?: Date;
  ready: boolean;
  saving: boolean;
  error: string | null;
  onReload: () => void;
  onOpenChange: (open: boolean) => void;
  onSave: (services: T[]) => Promise<boolean>;
}

/**
 * Unified priority editor across subscriptions, coding plans, and API relays.
 * Operates at ServicePackage granularity to match Core's packageOrder rules.
 */
export function ServiceOrderDialog<T extends RoutableService = Service>({
  open,
  cards,
  usage,
  initialFocusId = null,
  now,
  ready,
  saving,
  error,
  onReload,
  onOpenChange,
  onSave,
}: ServiceOrderDialogProps<T>) {
  const t = useT();
  const listContainerRef = useRef<HTMLDivElement>(null);
  const [draftIds, setDraftIds] = useState<string[] | null>(null);
  const [selectedModel, setSelectedModel] = useState<string>(ALL_MODELS);
  const [highlightedId, setHighlightedId] = useState<string | null>(null);
  const wasOpen = useRef(false);

  useEffect(() => {
    const justOpened = open && !wasOpen.current;
    wasOpen.current = open;
    if (!open) {
      setDraftIds(null);
      setSelectedModel(ALL_MODELS);
      setHighlightedId(null);
      return;
    }
    if (justOpened) {
      setDraftIds(null);
      setSelectedModel(ALL_MODELS);
      setHighlightedId(initialFocusId ?? null);
    }
  }, [open, initialFocusId]);

  const draftCards = useMemo(
    () => (draftIds ? reconcileDraftCards(cards, draftIds) : cards),
    [cards, draftIds],
  );
  const rankMap = useMemo(() => packageOrderRankMap(draftCards), [draftCards]);
  const models = useMemo(() => allCardModels(draftCards), [draftCards]);
  const effectiveModel =
    selectedModel !== ALL_MODELS && models.includes(selectedModel)
      ? selectedModel
      : ALL_MODELS;
  const visibleCards = useMemo(
    () =>
      effectiveModel === ALL_MODELS
        ? draftCards
        : draftCards.filter((card) => cardServesModel(card, effectiveModel)),
    [draftCards, effectiveModel],
  );

  const visibleIds = useMemo(
    () => visibleCards.map((card) => card.id),
    [visibleCards],
  );

  useEffect(() => {
    if (!open || !highlightedId) return;
    const target = listContainerRef.current?.querySelector<HTMLElement>(
      `[data-order-row-id="${CSS.escape(highlightedId)}"]`,
    );
    target?.scrollIntoView?.({ block: "nearest" });
  }, [open, highlightedId]);

  const hasBothSections =
    visibleCards.some((card) => card.section === "subscription") &&
    visibleCards.some((card) => card.section === "relay");

  const alreadySubscriptionsFirst =
    hasBothSections && !hasCrossSectionInterleaving(visibleCards);
  const alreadyRelaysFirst = useMemo(() => {
    if (!hasBothSections) return false;
    let seenSubscription = false;
    for (const card of visibleCards) {
      if (card.section === "subscription") seenSubscription = true;
      else if (seenSubscription) return false;
    }
    return true;
  }, [hasBothSections, visibleCards]);

  const dirty =
    draftCards.length === cards.length &&
    draftCards.some((card, index) => card.id !== cards[index]?.id);

  const referenceTime = now ?? new Date();

  const applyVisibleReorder = (nextVisible: PackageCard<T>[]) => {
    const merged = replaceVisibleCardSlots(draftCards, nextVisible);
    setDraftIds(merged.map((card) => card.id));
  };

  const handleAction = (id: string, action: ServiceOrderMoveAction) => {
    const merged = moveCardByAction(draftCards, visibleIds, id, action);
    setDraftIds(merged.map((card) => card.id));
    setHighlightedId(id);
  };

  const handleSectionPreset = (firstSection: PackageCard<T>["section"]) => {
    const partitioned = partitionCardsBySection(visibleCards, firstSection);
    applyVisibleReorder(partitioned);
    setHighlightedId(null);
  };

  const handleReload = () => {
    setDraftIds(null);
    onReload();
  };

  const handleSave = async () => {
    if (!ready || saving || !dirty) return;
    const nextServices = reorderedServices(cards, draftCards);
    if (!nextServices) return;
    const ok = await onSave(nextServices);
    if (ok) onOpenChange(false);
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!saving) onOpenChange(next);
      }}
    >
      <DialogContent
        className="flex max-h-[calc(100dvh-2rem)] flex-col gap-3 overflow-hidden sm:max-w-xl"
        data-testid="service-order-dialog"
      >
        <DialogHeader className="shrink-0 text-left">
          <DialogTitle>{t("packages.orderDialog.title")}</DialogTitle>
          <DialogDescription>
            {t("packages.orderDialog.description")}
          </DialogDescription>
        </DialogHeader>

        {models.length > 0 || hasBothSections ? (
          <div className="flex shrink-0 flex-wrap items-center gap-2">
            {models.length > 0 ? (
              <Select
                disabled={saving}
                value={effectiveModel}
                onValueChange={setSelectedModel}
              >
                <SelectTrigger
                  aria-label={t("packages.orderDialog.modelFilterLabel")}
                  className="min-w-48 max-w-full flex-1 sm:flex-initial"
                  data-testid="service-order-model-filter"
                  size="sm"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={ALL_MODELS}>
                    {t("packages.orderDialog.allModels")}
                  </SelectItem>
                  {models.map((model) => (
                    <SelectItem key={model} value={model}>
                      {t("packages.orderDialog.modelOption", { model })}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : null}
            {hasBothSections ? (
              <div className="flex shrink-0 items-center gap-1.5">
                <Button
                  data-testid="service-order-subscriptions-first"
                  disabled={saving || alreadySubscriptionsFirst}
                  onClick={() => handleSectionPreset("subscription")}
                  size="sm"
                  type="button"
                  variant="outline"
                >
                  {t("packages.orderDialog.subscriptionsFirst")}
                </Button>
                <Button
                  data-testid="service-order-relays-first"
                  disabled={saving || alreadyRelaysFirst}
                  onClick={() => handleSectionPreset("relay")}
                  size="sm"
                  type="button"
                  variant="outline"
                >
                  {t("packages.orderDialog.relaysFirst")}
                </Button>
              </div>
            ) : null}
          </div>
        ) : null}

        {error ? (
          <FormMessage className="shrink-0" tone="error">
            <span>{error}</span>
            <Button
              disabled={saving}
              onClick={handleReload}
              size="xs"
              type="button"
              variant="ghost"
            >
              {t("common.retry")}
            </Button>
          </FormMessage>
        ) : null}

        {effectiveModel !== ALL_MODELS ? (
          <p
            className="shrink-0 rounded-md border border-accent-foreground/20 bg-accent px-2.5 py-1.5 text-xs text-accent-foreground"
            data-testid="service-order-filter-banner"
          >
            {t("packages.orderDialog.filteredHint", {
              model: effectiveModel,
              count: visibleCards.length,
            })}
          </p>
        ) : null}

        <div
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain rounded-lg border bg-background"
          ref={listContainerRef}
        >
          {visibleCards.length === 0 ? (
            <p className="px-4 py-8 text-center text-xs text-muted-foreground">
              {t("packages.orderDialog.emptyForModel", {
                model: effectiveModel,
              })}
            </p>
          ) : (
            <OrderedList
              compact
              disabled={saving || !ready}
              itemLabel={(card) =>
                t("packages.orderDialog.moveNamed", {
                  name: packageOrderTitle(card, usage),
                  position: rankMap.get(card.id) ?? 1,
                })
              }
              items={visibleCards}
              label={t("packages.orderDialog.listLabel")}
              onChange={(nextVisible) => applyVisibleReorder(nextVisible)}
              positionOf={(card) => rankMap.get(card.id) ?? 1}
              showPosition={false}
            >
              {(card, index, controls) => {
                const rank = rankMap.get(card.id) ?? index + 1;
                const title = packageOrderTitle(card, usage);
                const category = cardCategory(card);
                const availability = cardRoutingAvailability(
                  card,
                  referenceTime,
                );
                const unavailable = availability !== "available";
                const highlighted = highlightedId === card.id;
                const firstService = card.services[0];

                return (
                  <div
                    className={cn(
                      "flex min-w-0 items-center gap-2 px-2.5 py-2 transition-colors",
                      unavailable && "bg-muted/35",
                      highlighted &&
                        "bg-accent/60 ring-2 ring-primary/35 ring-inset",
                    )}
                    data-highlighted={highlighted || undefined}
                    data-order-row-id={card.id}
                    data-testid="service-order-row"
                  >
                    {controls}
                    <span
                      className="min-w-6 shrink-0 text-right text-xs font-semibold text-primary tabular-nums"
                      data-testid="service-order-rank"
                    >
                      #{rank}
                    </span>
                    {firstService ? (
                      <PackageLogo
                        count={
                          card.services.length > 1
                            ? card.services.length
                            : undefined
                        }
                        countLabel={t("packages.accountCount", {
                          count: card.services.length,
                        })}
                      >
                        <ServiceKindIcon kind={firstService.kind} size={18} />
                      </PackageLogo>
                    ) : null}
                    <div
                      className={cn(
                        "grid min-w-0 flex-1 gap-0.5",
                        unavailable && "opacity-60",
                      )}
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span
                          className="min-w-0 truncate text-sm font-medium"
                          title={title}
                        >
                          {title}
                        </span>
                        <Badge variant={categoryBadgeVariant(category)}>
                          {t(`packages.orderDialog.categories.${category}`)}
                        </Badge>
                        {unavailable ? (
                          <Badge
                            className={availabilityBadgeClass(availability)}
                            variant={
                              availability === "disabled"
                                ? "secondary"
                                : "outline"
                            }
                          >
                            {t(
                              `packages.orderDialog.availability.${availability}`,
                            )}
                          </Badge>
                        ) : null}
                      </div>
                      <span className="min-w-0 truncate text-micro text-muted-foreground">
                        {rowMetaSummary(card, effectiveModel, t)}
                      </span>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <Button
                        aria-label={t("packages.orderDialog.moveToTopNamed", {
                          name: title,
                        })}
                        data-testid="service-order-top"
                        disabled={saving || !ready || index === 0}
                        onClick={() => handleAction(card.id, "top")}
                        size="xs"
                        type="button"
                        variant="outline"
                      >
                        {t("packages.orderDialog.moveToTop")}
                      </Button>
                      <IconButton
                        data-testid="service-order-up"
                        disabled={saving || !ready || index === 0}
                        label={t("packages.orderDialog.moveUpNamed", {
                          name: title,
                        })}
                        onClick={() => handleAction(card.id, "up")}
                        size="icon-xs"
                        type="button"
                      >
                        <ArrowUp aria-hidden="true" />
                      </IconButton>
                      <IconButton
                        data-testid="service-order-down"
                        disabled={
                          saving || !ready || index === visibleCards.length - 1
                        }
                        label={t("packages.orderDialog.moveDownNamed", {
                          name: title,
                        })}
                        onClick={() => handleAction(card.id, "down")}
                        size="icon-xs"
                        type="button"
                      >
                        <ArrowDown aria-hidden="true" />
                      </IconButton>
                    </div>
                  </div>
                );
              }}
            </OrderedList>
          )}
        </div>

        <p className="shrink-0 text-micro leading-4 text-muted-foreground">
          {t("packages.orderDialog.note")}
        </p>

        <DialogFooter className="shrink-0 items-center sm:justify-between">
          <span className="text-xs text-muted-foreground">
            {t(
              dirty
                ? "packages.orderDialog.dirtyHint"
                : "packages.orderDialog.idleHint",
            )}
          </span>
          <div className="flex items-center gap-2">
            <Button
              disabled={saving}
              onClick={() => onOpenChange(false)}
              size="sm"
              type="button"
              variant="outline"
            >
              {t("common.cancel")}
            </Button>
            <Button
              data-testid="service-order-save"
              disabled={saving || !ready || !dirty}
              onClick={() => void handleSave()}
              size="sm"
              type="button"
            >
              {saving ? t("common.saving") : t("packages.orderDialog.save")}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Compact unified priority preview strip for Routing -> Recovery, opening the
 * shared ServiceOrderDialog without taking vertical room from failure policies.
 */
export function ServiceOrderSummaryBar<T extends RoutableService = Service>({
  cards,
  loading,
  disabled,
  error,
  onReload,
  onEdit,
}: {
  cards: PackageCard<T>[];
  loading: boolean;
  disabled: boolean;
  error: string | null;
  onReload: () => void;
  onEdit: () => void;
}) {
  const t = useT();
  const rankMap = useMemo(() => packageOrderRankMap(cards), [cards]);
  const summaryCards = useMemo(
    () => serviceOrderSummaryCards(cards, 4),
    [cards],
  );

  return (
    <div className="grid gap-2" data-testid="routing-service-order-summary">
      <div className="flex min-w-0 flex-wrap items-center gap-2 rounded-lg border bg-muted/40 px-3 py-2">
        <span className="shrink-0 text-xs font-medium text-text-secondary">
          {t("packages.orderDialog.summaryLabel")}
        </span>
        {loading && cards.length === 0 ? (
          <span className="text-xs text-muted-foreground">
            {t("common.loading")}
          </span>
        ) : cards.length === 0 ? (
          <span className="text-xs text-muted-foreground">
            {t("packages.orderDialog.summaryEmpty")}
          </span>
        ) : (
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
            {summaryCards.map((card, index) => {
              const rank = rankMap.get(card.id) ?? index + 1;
              const title = packageOrderTitle(card);
              const category = cardCategory(card);
              return (
                <Fragment key={card.id}>
                  {index > 0 ? (
                    <ArrowRight
                      aria-hidden="true"
                      className="size-3 shrink-0 text-muted-foreground"
                    />
                  ) : null}
                  <span
                    className="inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-md border bg-card px-2 py-0.5 text-xs"
                    data-testid="routing-service-order-chip"
                  >
                    <span className="shrink-0 font-semibold text-primary tabular-nums">
                      #{rank}
                    </span>
                    <span className="min-w-0 truncate font-medium">
                      {title}
                    </span>
                    <Badge variant={categoryBadgeVariant(category)}>
                      {t(`packages.orderDialog.categories.${category}`)}
                    </Badge>
                  </span>
                </Fragment>
              );
            })}
            {cards.length > summaryCards.length ? (
              <span className="text-xs text-muted-foreground tabular-nums">
                {t("packages.orderDialog.summaryTotal", {
                  count: cards.length,
                })}
              </span>
            ) : null}
          </div>
        )}
        {cards.length > 1 ? (
          <Button
            className="ml-auto shrink-0"
            data-testid="routing-service-order-edit"
            disabled={disabled}
            onClick={onEdit}
            size="sm"
            type="button"
            variant="outline"
          >
            <ArrowUpDown aria-hidden="true" />
            {t("packages.orderDialog.editAction")}
          </Button>
        ) : null}
      </div>
      {error ? (
        <FormMessage tone="error">
          <span>{error}</span>
          <Button onClick={onReload} size="xs" type="button" variant="ghost">
            {t("common.retry")}
          </Button>
        </FormMessage>
      ) : null}
    </div>
  );
}
