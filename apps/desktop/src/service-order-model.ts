import { codingPlanPresetIDs } from "./service-presets";
import { hasServiceKeyPool, summarizeKeyPool } from "./service-key-pool-model";
import {
  activeServiceRisk,
  isSubscriptionKind,
  type RoutableService,
  type Service,
} from "./service-model";
import {
  packageBrand,
  type PackageCard,
  type UsageEntry,
} from "./service-package-model";
import { planTypeLabel } from "./subscription-usage-model";

export type ServiceOrderCategory = "subscription" | "coding_plan" | "relay";

export type ServiceOrderMoveAction = "top" | "up" | "down";

export type CardRoutingAvailability =
  | "available"
  | "disabled"
  | "disconnected"
  | "risk_paused";

/** Maps each package card ID to its 1-based global priority rank. */
export function packageOrderRankMap<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
): Map<string, number> {
  return new Map(cards.map((card, index) => [card.id, index + 1]));
}

/**
 * True when any relay/API card sits ahead of a subscription/coding-plan card in
 * the global routing order, so the visual section split no longer reflects
 * overall priority on its own.
 */
export function hasCrossSectionInterleaving<
  T extends RoutableService = Service,
>(cards: readonly PackageCard<T>[]): boolean {
  let seenRelay = false;
  for (const card of cards) {
    if (card.section === "relay") seenRelay = true;
    else if (seenRelay) return true;
  }
  return false;
}

/** Distinguishes OAuth subscriptions, coding plans, and API/relay cards. */
export function cardCategory<T extends RoutableService = Service>(
  card: Pick<PackageCard<T>, "pkg" | "services">,
): ServiceOrderCategory {
  const first = card.services[0];
  if (!first) return "relay";
  if (card.pkg?.kind === "subscription" || isSubscriptionKind(first.kind))
    return "subscription";
  if ((codingPlanPresetIDs as readonly string[]).includes(first.kind))
    return "coding_plan";
  return "relay";
}

/**
 * Compact display title for a package card in the unified priority list.
 * Single-service cards use the provider's name; multi-account subscription
 * packages use brand + shared plan when known, otherwise just the brand (never
 * a "plan unread" fallback when live usage wasn't fetched on the Routing page).
 */
export function packageOrderTitle<T extends RoutableService = Service>(
  card: PackageCard<T>,
  usage?: Record<string, UsageEntry | undefined>,
): string {
  if (card.services.length === 1) return card.services[0].name;
  const brand = packageBrand(card);
  const provider = card.services[0]?.subscription?.provider;
  const plan = planTypeLabel(card.pkg?.plan_type, provider);
  if (plan) return `${brand} ${plan}`;
  if (usage) {
    const memberPlans = new Set(
      card.services
        .map((service) =>
          planTypeLabel(usage[service.id]?.usage?.plan_type, provider),
        )
        .filter((value): value is string => Boolean(value)),
    );
    if (memberPlans.size === 1) return `${brand} ${[...memberPlans][0]}`;
  }
  return brand;
}

/**
 * Exact model names a package card can route: every listed model of every
 * member plus enabled non-wildcard per-service redirect sources targeting a
 * listed model (matching Core's UpstreamModelFor).
 */
export function cardServedModels<T extends RoutableService = Service>(
  card: Pick<PackageCard<T>, "services">,
): string[] {
  const models = new Set<string>();
  for (const service of card.services) {
    const listed = new Set(service.models);
    for (const model of service.models) {
      if (model) models.add(model);
    }
    for (const rule of service.model_redirects ?? []) {
      if (
        rule.enabled &&
        rule.from &&
        !rule.from.includes("*") &&
        listed.has(rule.to)
      ) {
        models.add(rule.from);
      }
    }
  }
  return [...models].sort((a, b) => a.localeCompare(b));
}

/** Sorted unique models across all package cards. */
export function allCardModels<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
): string[] {
  const models = new Set<string>();
  for (const card of cards) {
    for (const model of cardServedModels(card)) {
      models.add(model);
    }
  }
  return [...models].sort((a, b) => a.localeCompare(b));
}

export function cardServesModel<T extends RoutableService = Service>(
  card: Pick<PackageCard<T>, "services">,
  model: string,
): boolean {
  if (!model) return true;
  return cardServedModels(card).includes(model);
}

/**
 * Replaces only the slots currently occupied by `reorderedVisible` inside
 * `cards`, preserving the exact positions of hidden cards when filtered.
 */
export function replaceVisibleCardSlots<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
  reorderedVisible: readonly PackageCard<T>[],
): PackageCard<T>[] {
  const moved = new Set(reorderedVisible.map((card) => card.id));
  let index = 0;
  return cards.map((card) =>
    moved.has(card.id) ? (reorderedVisible[index++] ?? card) : card,
  );
}

/**
 * Stable partition moving cards of `firstSection` ahead of the rest while
 * preserving intra-section relative order.
 */
export function partitionCardsBySection<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
  firstSection: PackageCard<T>["section"],
): PackageCard<T>[] {
  return [
    ...cards.filter((card) => card.section === firstSection),
    ...cards.filter((card) => card.section !== firstSection),
  ];
}

/** Moves one card within `visibleIds` and merges back into the full card list. */
export function moveCardByAction<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
  visibleIds: readonly string[],
  id: string,
  action: ServiceOrderMoveAction,
): PackageCard<T>[] {
  const byId = new Map(cards.map((card) => [card.id, card]));
  const visible = visibleIds
    .map((itemId) => byId.get(itemId))
    .filter((card): card is PackageCard<T> => Boolean(card));
  const from = visible.findIndex((card) => card.id === id);
  if (from < 0) return [...cards];
  const next = [...visible];
  const [moved] = next.splice(from, 1);
  if (action === "top") {
    if (from === 0) return [...cards];
    next.unshift(moved);
  } else if (action === "up") {
    if (from === 0) return [...cards];
    next.splice(from - 1, 0, moved);
  } else {
    if (from === visible.length - 1) return [...cards];
    next.splice(from + 1, 0, moved);
  }
  return replaceVisibleCardSlots(cards, next);
}

/**
 * Reconciles a local draft ID order against fresh cards from the server: keeps
 * the user's draft order for surviving cards and appends any newly added cards.
 */
export function reconcileDraftCards<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
  draftIds: readonly string[],
): PackageCard<T>[] {
  const byId = new Map(cards.map((card) => [card.id, card]));
  const seen = new Set<string>();
  const resolved: PackageCard<T>[] = [];
  for (const id of draftIds) {
    const card = byId.get(id);
    if (!card || seen.has(id)) continue;
    seen.add(id);
    resolved.push(card);
  }
  for (const card of cards) {
    if (seen.has(card.id)) continue;
    seen.add(card.id);
    resolved.push(card);
  }
  return resolved;
}

/**
 * Mirrors Core's unschedulableReason at package granularity: a package is
 * available if any member can currently take requests.
 */
export function cardRoutingAvailability<T extends RoutableService = Service>(
  card: Pick<PackageCard<T>, "services">,
  now: Date,
): CardRoutingAvailability {
  let hasEnabled = false;
  let hasDisconnected = false;
  let hasRiskPaused = false;

  for (const service of card.services) {
    if (!service.enabled) continue;
    if (hasServiceKeyPool(service)) {
      const summary = summarizeKeyPool(service.http!.keys!, now);
      if (summary.enabled === 0) continue;
      hasEnabled = true;
      if (summary.available > 0) return "available";
      hasRiskPaused = true;
      continue;
    }
    hasEnabled = true;
    if (isSubscriptionKind(service.kind)) {
      if (service.subscription && service.subscription.status !== "connected") {
        hasDisconnected = true;
        continue;
      }
      if (activeServiceRisk(service, now)) {
        hasRiskPaused = true;
        continue;
      }
    }
    return "available";
  }

  if (!hasEnabled) return "disabled";
  if (hasDisconnected) return "disconnected";
  if (hasRiskPaused) return "risk_paused";
  return "disabled";
}

/**
 * Picks up to `limit` cards for the compact priority chain preview in Routing.
 * Prefers enabled cards (preserving their real global rank) and falls back to
 * all cards when every provider is disabled.
 */
export function serviceOrderSummaryCards<T extends RoutableService = Service>(
  cards: readonly PackageCard<T>[],
  limit = 4,
): PackageCard<T>[] {
  const enabled = cards.filter((card) =>
    card.services.some((service) => service.enabled),
  );
  const pool = enabled.length > 0 ? enabled : cards;
  return pool.slice(0, limit);
}
