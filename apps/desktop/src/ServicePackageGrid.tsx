import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";

import {
  ChevronDown,
  ChevronUp,
  Ellipsis,
  Flask,
  Pin,
  Plus,
  ShieldCheck,
  SquareStack,
} from "@/components/icons";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { IconButton } from "@/components/IconButton";
import {
  PackageAddSlot,
  PackageCardShell,
  PackageLogo,
  QuotaBar,
  QuotaSummary,
  type QuotaBarTone,
} from "@/components/PackageCard";
import { SegmentedControl } from "@/components/SegmentedControl";
import { ServiceKindIcon } from "@/components/ServiceKindIcon";
import { ServicePerformanceMeter } from "@/components/ServicePerformanceMeter";
import {
  SortableGrid,
  type SortableGridHandle,
  type SortableGridRef,
  type SortableGridSection,
} from "@/components/SortableGrid";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot, type StatusTone } from "@/components/StatusDot";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";

import { useDisplayCurrency } from "./currency-display";
import {
  PACKAGE_STRATEGIES,
  type PackageStrategy,
  type ServicePackage,
} from "./bridge";
import { useT } from "./i18n";
import {
  billingAmount,
  type BillingAmounts,
  type ServiceQuotaEstimate,
} from "./pricing-model";
import { useQuotaDisplayMode, type QuotaDisplayMode } from "./quota-display";
import { packageOrderRankMap } from "./service-order-model";
import {
  cardMatches,
  cardMatchesFilter,
  effectivePreferredServiceId,
  formatEstimateUSD,
  memberWindowTotals,
  packageBrand,
  packageCards,
  packageMemberPlans,
  packageMoney,
  packageQuota,
  readFailureReason,
  remainingTone,
  reorderedServices,
  serviceBrand,
  serviceQuota,
  type CardQuota,
  type PackageCard,
  type QuotaWindow,
  type ServiceFilter,
  type UsageEntry,
  type WindowTotals,
  windowMoney,
} from "./service-package-model";
import {
  effectiveKeyStrategy,
  formatCooldownRemaining,
  hasServiceKeyPool,
  keyCooldownRemainingSeconds,
  keyDisplayLabel,
  keyHealthStatus,
  MAX_SERVICE_KEYS,
  serviceKeyRiskLabel,
  summarizeKeyPool,
  type ServiceKeyHealthStatus,
  type ServiceKeyPoolSummary,
} from "./service-key-pool-model";
import {
  activeServiceRisk,
  hasPlanUsage,
  isSubscriptionKind,
  serviceKindLabel,
  serviceStatusLabel,
  subscriptionRiskLabel,
  type Service,
  type ServiceKey,
} from "./service-model";
import {
  formatQuotaUSD,
  formatResetClock,
  formatResetCountdown,
  planTypeLabel,
  windowLabel,
} from "./subscription-usage-model";
import {
  SubscriptionAccountRow,
  SubscriptionResetButton,
} from "./SubscriptionAccountRow";
import type {
  ServicePerformance,
  UsageRangePreset,
  UsageStatus,
} from "./usage-range";

type Translate = ReturnType<typeof useT>;

/** What the page does for a card; the grid only lays the cards out. */
export interface ServiceCardActions {
  /** Items of a service's ⋯ menu. */
  menu: (service: Service) => ReactNode;
  /** A badge for the service's active risk, or null. */
  risk: (service: Service) => ReactNode;
  /** The line under a single card's name: its address or account. */
  detail: (service: Service) => string;
  edit: (service: Service) => void;
  /** Asks to spend one of a subscription's quota resets. */
  reset: (service: Service) => void;
  test: (service: Service) => void;
  /** Opens connection test pre-selected to one key in a multi-key pool. */
  testKey: (service: Service, keyId: string) => void;
  /** Clears persisted risk and live cooldown on one pool key. */
  clearKeyRisk: (service: Service, keyId: string) => void;
  /** Enables or disables one key in a multi-key pool. */
  toggleKey: (service: Service, keyId: string, enabled: boolean) => void;
  /** Opens the provider editor on Connection ready to add a new pool key. */
  addKey: (service: Service) => void;
  toggle: (service: Service) => void;
  login: (service: Service) => void;
  billing: (service: Service) => void;
  retryUsage: (services: Service[]) => void;
  /** Starts signing in another account of the service's kind. */
  addAccount: (service: Service) => void;
  /** Opens the dedicated Subscription Accounts workspace, optionally focused on one package. */
  managePackage?: (packageId?: string) => void;
  addSubscription: () => void;
  addRelay: () => void;
  clearFilters: () => void;
}

export interface CardBilling {
  status: "idle" | "loading" | "ready" | "error";
  byService: Map<string, BillingAmounts>;
}

export interface StrategyControl {
  savingID: string | null;
  error: { id: string; message: string } | null;
  onChange: (id: string, strategy: PackageStrategy) => void;
  onSetPreferred: (
    packageId: string,
    serviceId: string | null,
    strategy?: PackageStrategy,
  ) => void;
}

interface CardEnv {
  t: Translate;
  mode: QuotaDisplayMode;
  now: Date;
  usage: Record<string, UsageEntry | undefined>;
  performance: {
    status: UsageStatus;
    byService: Record<string, ServicePerformance | undefined>;
  };
  preset: UsageRangePreset;
  billing: CardBilling;
  /** Estimated whole quota windows by service, borrowed within a plan. */
  totals: Record<string, WindowTotals>;
  ready: boolean;
  actingID: string | null;
  /** Services whose quota is being read again. */
  refreshing: ReadonlySet<string>;
  actions: ServiceCardActions;
}

type ServiceDot = "positive" | "pending" | "negative" | "neutral";

function serviceDot(service: Service, now: Date): ServiceDot {
  if (!service.enabled) return "neutral";
  if (hasServiceKeyPool(service)) {
    const summary = summarizeKeyPool(service.http!.keys!, now);
    if (summary.available === 0) {
      if (summary.suspended > 0) return "negative";
      if (summary.cooling > 0) return "pending";
      return "neutral";
    }
    if (summary.suspended > 0 || summary.cooling > 0) return "pending";
    return "positive";
  }
  const risk = activeServiceRisk(service, now);
  if (risk?.state === "suspended") return "negative";
  const status = service.subscription?.status;
  if (status === "needs_reauth" || status === "error") return "negative";
  if (risk) return "pending";
  if (!status || status === "connected") return "positive";
  if (status === "authorizing" || status === "disconnected") return "pending";
  return "negative";
}

const dotTones: Record<ServiceDot, QuotaBarTone> = {
  positive: "positive",
  pending: "warning",
  negative: "critical",
  neutral: "neutral",
};

/** Cards stay at least this wide; the grid drops a column below it. */
const minCardWidth = 236;
const gridGap = 12;

function columnsFor(width: number) {
  return Math.min(
    4,
    Math.max(1, Math.floor((width + gridGap) / (minCardWidth + gridGap))),
  );
}

function joined(...parts: (string | null | undefined | false)[]) {
  return parts.filter(Boolean).join(" · ");
}

/** "2 天后重置" for a reset time, or null when it is unknown. */
function resetWhen(at: number | null, now: Date) {
  if (at === null) return null;
  return formatResetCountdown(
    { used_percent: 0, reset_at: new Date(at).toISOString() },
    now,
  );
}

/** "2 小时后" for a reset time, or null when it is unknown. */
function resetIn(at: number | null, now: Date) {
  if (at === null) return null;
  return formatResetCountdown(
    { used_percent: 0, reset_at: new Date(at).toISOString() },
    now,
    { short: true },
  );
}

export function packageTitle(
  card: PackageCard,
  usage: Record<string, UsageEntry | undefined>,
  t: Translate,
) {
  const brand = packageBrand(card);
  const plan = planTypeLabel(
    card.pkg?.plan_type,
    card.services[0]?.subscription?.provider,
  );
  if (plan) return `${brand} ${plan}`;
  const memberPlans = packageMemberPlans(card.services, usage);
  if (memberPlans.length > 0) return brand;
  return t("packages.unknownPlan", { brand });
}

/**
 * Why a single service cannot take requests: a sign-in state or an upstream
 * pause. The dot and the switch already show an available or switched-off
 * service, so those get no words.
 */
function blocker(services: Service[], now: Date): string | null {
  if (services.length !== 1) return null;
  // Judged as if switched on; the switch shows that part.
  const service = { ...services[0], enabled: true };
  if (serviceDot(service, now) === "positive") return null;
  const risk = activeServiceRisk(service, now);
  return risk && service.subscription?.status === "connected"
    ? subscriptionRiskLabel(risk.code, risk.state)
    : serviceStatusLabel(service, now);
}

interface QuotaView {
  tone: QuotaBarTone;
  status: string;
  statusEnd?: ReactNode;
  bar: ReactNode;
  captionStart?: ReactNode;
  captionEnd?: ReactNode;
  busy?: boolean;
}

function windowText(
  window: QuotaWindow,
  secondary: boolean,
  env: CardEnv,
  withReset: boolean,
) {
  const { t, mode, now } = env;
  const name = windowLabel(window.seconds, secondary);
  const percent = Math.round(
    mode === "remaining" ? window.remaining : 100 - window.remaining,
  );
  return joined(
    t(mode === "remaining" ? "packages.windowLeft" : "packages.windowUsed", {
      window: name,
      percent,
    }),
    withReset && resetIn(window.resetAt, now),
  );
}

/**
 * What each estimated window of an account holds, with what is left or used
 * of it in the display mode, and how the estimate is made.
 */
function windowEstimateHint(
  totals: WindowTotals,
  windows: Record<"primary" | "secondary", QuotaWindow | null>,
  env: CardEnv,
) {
  const { t, mode } = env;
  const lines = (["primary", "secondary"] as const).flatMap((kind) => {
    const window = windows[kind];
    const total = totals[kind];
    if (!window || total === undefined) return [];
    const share =
      mode === "remaining" ? window.remaining : 100 - window.remaining;
    return [
      t(
        mode === "remaining"
          ? "packages.estimateLeft"
          : "packages.estimateUsed",
        {
          window: windowLabel(window.seconds, kind === "secondary"),
          total: formatEstimateUSD(total),
          amount: formatEstimateUSD((total * share) / 100),
        },
      ),
    ];
  });
  return [...lines, t("packages.estimateBasis")].join("\n");
}

/** "还剩约 $29", or what was used in the used display mode, for a hint. */
function moneyText(left: number, total: number, env: CardEnv) {
  const { t, mode } = env;
  return mode === "remaining"
    ? t("packages.moneyLeft", { amount: formatEstimateUSD(left) })
    : t("packages.moneyUsed", { amount: formatEstimateUSD(total - left) });
}

/** The caption's "预估总额 $41" under the bar's end, explained on hover. */
function estimateTotal(total: number, hint: string, env: CardEnv) {
  return (
    <span data-testid="quota-estimate" title={hint}>
      {env.t("packages.estimateTotal", { amount: formatEstimateUSD(total) })}
    </span>
  );
}

function quotaView(
  quota: CardQuota,
  services: Service[],
  env: CardEnv,
  hasUsage: boolean,
): QuotaView {
  const { t, mode, now, actions } = env;
  const empty = <QuotaBar kind="empty" />;
  const blocked = blocker(services, now);
  const shown = (remaining: number) =>
    Math.round(mode === "remaining" ? remaining : 100 - remaining);
  const percentLabel = (remaining: number) =>
    t(mode === "remaining" ? "usage.remainingPercent" : "usage.usedPercent", {
      percent: shown(remaining),
    });
  const flat = (remaining: number, tone: QuotaBarTone) => (
    <QuotaBar
      kind="flat"
      label={percentLabel(remaining)}
      percent={mode === "remaining" ? remaining : 100 - remaining}
      tone={tone}
    />
  );
  const dot = services.every((service) => !service.enabled)
    ? "neutral"
    : services.length === 1
      ? dotTones[serviceDot(services[0], now)]
      : "positive";
  if (!hasUsage) {
    const subscription = services[0]?.subscription;
    return {
      tone: dot,
      status: blocked ?? t("packages.noQuotaData"),
      bar: empty,
      captionStart: subscription ? t("packages.signInForQuota") : undefined,
      captionEnd:
        subscription && services[0].enabled ? (
          <Button
            className="h-auto p-0 text-micro"
            disabled={!env.ready || env.actingID === services[0].id}
            onClick={() => actions.login(services[0])}
            type="button"
            variant="link"
          >
            {t("services.signIn")}
          </Button>
        ) : undefined,
    };
  }
  switch (quota.kind) {
    case "loading":
      return {
        tone: "neutral",
        status: t("packages.reading"),
        bar: empty,
        busy: true,
      };
    case "error": {
      const retrying = services.some((service) =>
        env.refreshing.has(service.id),
      );
      const reason = readFailureReason(quota.message, quota.reason);
      return {
        tone: "neutral",
        status: t("packages.unreadable"),
        // No placeholder bar: the reason takes its room.
        bar: null,
        captionStart: (
          <span title={quota.message}>
            {t(`packages.readFailure.${reason.key}`, {
              provider: serviceKindLabel(services[0]!.kind),
              detail: reason.detail,
            })}
            {quota.message && !reason.detail ? (
              <span className="sr-only">{quota.message}</span>
            ) : null}
          </span>
        ),
        captionEnd: (
          <Button
            className="h-auto p-0 text-micro"
            disabled={!env.ready || retrying}
            onClick={() => actions.retryUsage(services)}
            type="button"
            variant="link"
          >
            {t(retrying ? "common.refreshing" : "common.retry")}
          </Button>
        ),
      };
    }
    case "none":
      return {
        tone: dot,
        status: blocked ?? t("packages.noQuotaData"),
        bar: empty,
        captionStart: blocked ? t("packages.noQuotaData") : undefined,
      };
    case "disabled":
      return {
        tone: "neutral",
        status: t("common.disabled"),
        bar: empty,
        captionStart: t("packages.allDisabled", { count: quota.count }),
      };
    case "signedOut":
      return {
        tone: "warning",
        status: t("subscription.disconnected"),
        bar: empty,
        captionStart: t("packages.signInForQuota"),
        captionEnd: quota.disabled
          ? t("packages.disabledCount", { count: quota.disabled })
          : undefined,
      };
    case "windows": {
      const { binding, primary, secondary } = quota;
      const totals = env.totals[services[0]!.id] ?? {};
      const money = windowMoney(quota, totals);
      const usedUp = (window: QuotaWindow, kind: "primary" | "secondary") =>
        window.remaining <= 0 || (binding.exhausted && binding.window === kind);
      const part = (window: QuotaWindow | null) =>
        window
          ? {
              percent:
                mode === "remaining"
                  ? window.remaining
                  : 100 - window.remaining,
              tone: remainingTone(window.remaining),
            }
          : null;
      const label = joined(
        primary && windowText(primary, false, env, false),
        secondary && windowText(secondary, true, env, false),
      );
      // Hovering shows every window with its reset.
      const every = [
        primary && windowText(primary, false, env, true),
        secondary && windowText(secondary, true, env, true),
      ]
        .filter(Boolean)
        .join("\n");
      const total =
        money &&
        estimateTotal(
          money.total,
          windowEstimateHint(totals, { primary, secondary }, env),
          env,
        );
      const off = services[0]?.enabled === false;
      if (primary && secondary) {
        // Like the widget: the status line is the 5-hour window and the
        // caption the week, each with the clock time it resets, as the bar
        // draws the 5 hours inside the week.
        const named = (window: QuotaWindow, kind: "primary" | "secondary") =>
          usedUp(window, kind)
            ? t("packages.windowUsedUp", {
                window: windowLabel(window.seconds, kind === "secondary"),
              })
            : windowText(window, kind === "secondary", env, false);
        const clock = (window: QuotaWindow) =>
          window.resetAt === null
            ? null
            : formatResetClock(window.resetAt, now);
        const weekUsedUp = usedUp(secondary, "secondary");
        const weekTone = remainingTone(secondary.remaining, weekUsedUp);
        return {
          // The week running out stops the account whatever the 5 hours say.
          tone: off
            ? "neutral"
            : weekUsedUp
              ? "critical"
              : remainingTone(primary.remaining, usedUp(primary, "primary")),
          status: joined(blocked, named(primary, "primary")),
          statusEnd: clock(primary),
          bar: (
            <QuotaBar
              inner={part(primary)}
              kind="nested"
              label={label}
              outer={part(secondary)}
            />
          ),
          captionStart: (
            <span title={every}>
              <span
                className={cn(
                  weekTone === "critical" &&
                    "font-semibold text-danger-foreground",
                  weekTone === "warning" &&
                    "font-semibold text-warning-foreground",
                )}
              >
                {named(secondary, "secondary")}
              </span>
              {clock(secondary) ? ` · ${clock(secondary)}` : null}
            </span>
          ),
          captionEnd: total,
        };
      }
      // One window: the status gives its share and the caption when it
      // resets, so neither repeats the other.
      const window = (primary ?? secondary)!;
      return {
        tone: off
          ? "neutral"
          : remainingTone(binding.remaining, binding.exhausted),
        status: binding.exhausted
          ? t("packages.usedUp")
          : joined(blocked, percentLabel(binding.remaining)),
        bar: (
          <QuotaBar
            kind="flat"
            label={label}
            percent={part(window)!.percent}
            tone={remainingTone(binding.remaining, binding.exhausted)}
          />
        ),
        captionStart: (
          <span title={every}>{resetWhen(binding.resetAt, now) ?? label}</span>
        ),
        captionEnd: total,
      };
    }
    case "accounts": {
      const tone = remainingTone(quota.average, quota.live === 0);
      const first = quota.exhausted[0];
      const money = packageMoney(
        services,
        env.usage,
        env.totals,
        now.getTime(),
      );
      const status =
        quota.live === 0
          ? joined(
              t("packages.allUsedUp", { count: quota.known }),
              first &&
                resetIn(first.resetAt, now) &&
                t("packages.backAt", { time: resetIn(first.resetAt, now) }),
            )
          : t(
              mode === "remaining"
                ? "packages.liveAverageLeft"
                : "packages.liveAverageUsed",
              { count: quota.live, percent: shown(quota.average) },
            );
      const lowReset = quota.low && resetIn(quota.low.resetAt, now);
      const firstReset = first && resetIn(first.resetAt, now);
      const note = quota.exhausted.length
        ? quota.live === 0
          ? null
          : firstReset
            ? t("packages.someUsedUpBack", {
                count: quota.exhausted.length,
                time: firstReset,
              })
            : t("packages.someUsedUp", { count: quota.exhausted.length })
        : quota.low
          ? lowReset
            ? t("packages.lowBack", { name: quota.low.name, time: lowReset })
            : t("packages.low", { name: quota.low.name })
          : quota.failed
            ? t("packages.someUnreadable", { count: quota.failed })
            : quota.signedOut
              ? t("packages.someSignedOut", { count: quota.signedOut })
              : quota.pending
                ? t("packages.someReading", { count: quota.pending })
                : t("packages.allPlenty");
      const disabled = quota.disabled
        ? t("packages.disabledCount", { count: quota.disabled })
        : undefined;
      return {
        tone,
        status,
        bar: flat(quota.average, tone),
        // The estimate takes the caption's end; a disabled count moves in.
        captionStart: money ? joined(note, disabled) : note,
        captionEnd: money
          ? estimateTotal(
              money.total,
              [
                moneyText(money.left, money.total, env),
                t("packages.estimateAccounts", { count: money.accounts }),
                t("packages.estimateBasis"),
              ].join("\n"),
              env,
            )
          : disabled,
      };
    }
    case "key": {
      const tone = remainingTone(quota.remaining);
      return {
        tone: dot === "positive" ? tone : dot,
        status: joined(
          blocked,
          t("packages.keyLeft", { amount: formatQuotaUSD(quota.remainingUSD) }),
        ),
        bar: flat(quota.remaining, tone),
        captionStart: t("packages.keyTotal", {
          amount: formatQuotaUSD(quota.totalUSD),
        }),
        captionEnd: `${shown(quota.remaining)}%`,
      };
    }
    case "unlimited":
      return {
        tone: dot,
        status: joined(blocked, t("usage.quotaUnlimited")),
        bar: empty,
        captionStart: quota.usedUSD
          ? t("usage.quotaUsed", { amount: formatQuotaUSD(quota.usedUSD) })
          : undefined,
        captionEnd: t("packages.noTotal"),
      };
    case "balance":
      return {
        tone: dot,
        status: joined(
          blocked,
          t("packages.balance", { amount: quota.balance }),
        ),
        bar: empty,
        captionStart: t("packages.balanceOnly"),
        captionEnd: t("packages.noTotal"),
      };
  }
}

function QuotaArea({
  quota,
  services,
  env,
  hasUsage,
}: {
  quota: CardQuota;
  services: Service[];
  env: CardEnv;
  hasUsage: boolean;
}) {
  const view = quotaView(quota, services, env, hasUsage);
  return (
    <QuotaSummary
      bar={view.bar}
      busy={view.busy}
      captionEnd={view.captionEnd}
      captionStart={view.captionStart}
      status={view.status}
      statusEnd={view.statusEnd}
      tone={view.tone}
    />
  );
}

function sumBilling(services: Service[], billing: CardBilling) {
  let amount = 0;
  const total: BillingAmounts = {
    amount_usd: "0",
    priced: 0,
    unpriced: 0,
    pending: 0,
    revalued: 0,
    requests: 0,
  };
  let found = false;
  for (const service of services) {
    const item = billing.byService.get(service.id);
    if (!item) continue;
    found = true;
    amount += Number(item.amount_usd) || 0;
    total.priced += item.priced;
    total.unpriced += item.unpriced;
    total.pending += item.pending;
    total.revalued += item.revalued;
    total.requests += item.requests;
  }
  total.amount_usd = amount.toFixed(6);
  return found ? total : null;
}

/** The period's cost of some services, as a button that opens the details. */
function CardCost({
  services,
  name = services[0].name,
  env,
  periodLabel,
}: {
  services: Service[];
  /** The card's name; the details open on the first service. */
  name?: string;
  env: CardEnv;
  periodLabel: string;
}) {
  const { t, billing, actions } = env;
  const total = sumBilling(services, billing);
  const amount =
    billing.status === "loading" && !total
      ? "…"
      : billing.status === "error" && !total
        ? "—"
        : // A service with no billed request in the period cost nothing.
          billingAmount(
            total ?? {
              amount_usd: "0",
              priced: 1,
              unpriced: 0,
              pending: 0,
              revalued: 0,
              requests: 0,
            },
          );
  const incomplete = !!total && total.unpriced > 0;
  return (
    <Button
      aria-label={t("packages.costFor", {
        amount,
        period: periodLabel,
        name,
      })}
      className="h-auto shrink-0 p-0 text-xs font-semibold text-foreground tabular-nums"
      data-testid="package-cost"
      onClick={() => actions.billing(services[0])}
      title={incomplete ? t("pricing.incomplete") : undefined}
      type="button"
      variant="link"
    >
      {amount}
      {incomplete ? <span aria-hidden="true">*</span> : null}
    </Button>
  );
}

/** Test, cache and speed details, and the ⋯ menu of one service. */
function ServiceActions({
  service,
  env,
  grip,
}: {
  service: Service;
  env: CardEnv;
  grip?: ReactNode;
}) {
  const { t, actions, ready, actingID, performance, preset } = env;
  const acting = actingID === service.id;
  return (
    <>
      {grip}
      {isSubscriptionKind(service.kind) ? (
        <IconButton
          data-testid="service-add-account"
          disabled={!ready || actingID !== null}
          label={t("packages.addAccount", { brand: serviceBrand(service) })}
          onClick={() => actions.addAccount(service)}
          size="icon-xs"
          type="button"
        >
          <Plus aria-hidden="true" />
        </IconButton>
      ) : null}
      <ServicePerformanceMeter
        performance={performance.byService[service.id]}
        preset={preset}
        ready={ready}
        serviceId={service.id}
        serviceName={service.name}
        status={performance.status}
      />
      <IconButton
        disabled={!ready || acting}
        label={t("serviceTest.testNamed", { name: service.name })}
        onClick={() => actions.test(service)}
        size="icon-xs"
        type="button"
      >
        <Flask aria-hidden="true" />
      </IconButton>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton
            disabled={acting}
            label={t("services.moreNamed", { name: service.name })}
            size="icon-xs"
            type="button"
          >
            <Ellipsis aria-hidden="true" />
          </IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {actions.menu(service)}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}

/** A service's name, which opens its editor, with its plan and trust marks. */
function ServiceName({
  service,
  env,
  sorting = false,
}: {
  service: Service;
  env: CardEnv;
  sorting?: boolean;
}) {
  const { t, actions, actingID, usage } = env;
  const plan =
    !sorting && service.subscription
      ? planTypeLabel(
          usage[service.id]?.usage?.plan_type,
          service.subscription.provider,
        )
      : null;
  return (
    <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
      <Button
        className="block h-auto min-w-0 shrink truncate rounded-sm p-0 text-left text-sm font-semibold text-foreground"
        disabled={actingID === service.id}
        onClick={() => actions.edit(service)}
        title={service.name}
        type="button"
        variant="link"
      >
        {service.name}
      </Button>
      {plan ? (
        <Badge
          className="shrink-0 px-1.5 py-0 text-micro font-semibold tabular-nums"
          data-testid="subscription-plan"
          title={t("subscription.plan", { plan })}
          variant="accent"
        >
          {plan}
        </Badge>
      ) : null}
      {service.privacy_trusted ? (
        <span
          className="inline-flex shrink-0 text-muted-foreground"
          data-testid="privacy-trusted-badge"
          title={t("services.privacyTrustedBadgeHint")}
        >
          <ShieldCheck aria-hidden="true" className="size-3.5" />
          <span className="sr-only">
            {t("services.privacyTrustedBadgeHint")}
          </span>
        </span>
      ) : null}
    </div>
  );
}

/** The line under a service's name: an active risk, pool meta, else its address. */
function ServiceSubline({ service, env }: { service: Service; env: CardEnv }) {
  const risk = env.actions.risk(service);
  if (risk) return <div className="flex min-w-0">{risk}</div>;
  const poolKeys = service.http?.keys;
  const detail = env.actions.detail(service);
  if (poolKeys && poolKeys.length > 0) {
    const strategy = effectiveKeyStrategy(service.http?.key_strategy);
    return (
      <div className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
        <Badge
          className="shrink-0 px-1.5 py-0 text-micro font-medium tabular-nums"
          data-testid="service-key-count-badge"
          variant="secondary"
        >
          {env.t("services.keyPool.keyCount", { count: poolKeys.length })}
        </Badge>
        <Badge
          className="shrink-0 px-1.5 py-0 text-micro font-medium"
          data-testid="service-key-strategy-badge"
          variant="outline"
        >
          {env.t(`services.keyPool.strategiesShort.${strategy}`)}
        </Badge>
        <span
          className="min-w-0 truncate"
          title={service.http?.base_url ?? detail}
        >
          {detail}
        </span>
      </div>
    );
  }
  return (
    <div
      className="min-w-0 truncate text-xs text-muted-foreground"
      title={service.http?.base_url ?? detail}
    >
      {detail}
    </div>
  );
}

const keySegmentClasses: Record<ServiceKeyHealthStatus, string> = {
  active: "bg-success",
  cooling: "bg-warning",
  suspended: "bg-destructive",
  disabled: "bg-muted-foreground/35",
};

const keyStatusTones: Record<ServiceKeyHealthStatus, StatusTone> = {
  active: "positive",
  cooling: "pending",
  suspended: "negative",
  disabled: "neutral",
};

const MAX_DISCRETE_HEALTH_SEGMENTS = 16;

function KeyPoolHealthBar({
  keys,
  now,
  summary,
  label,
}: {
  keys: readonly ServiceKey[];
  now: Date;
  summary: ServiceKeyPoolSummary;
  label: string;
}) {
  if (keys.length <= MAX_DISCRETE_HEALTH_SEGMENTS) {
    return (
      <div
        aria-label={label}
        className="flex h-2.5 w-full gap-0.5 overflow-hidden rounded-full"
        data-testid="key-pool-health-bar"
        role="img"
      >
        {keys.map((key) => {
          const status = keyHealthStatus(key, now);
          return (
            <span
              className={cn(
                "h-full flex-1 rounded-sm",
                keySegmentClasses[status],
              )}
              data-status={status}
              key={key.id}
            />
          );
        })}
      </div>
    );
  }
  const rawBuckets: Array<{ status: ServiceKeyHealthStatus; count: number }> = [
    { status: "active", count: summary.available },
    { status: "cooling", count: summary.cooling },
    { status: "suspended", count: summary.suspended },
    { status: "disabled", count: summary.disabled },
  ];
  const buckets = rawBuckets.filter((bucket) => bucket.count > 0);

  return (
    <div
      aria-label={label}
      className="flex h-2.5 w-full gap-px overflow-hidden rounded-full bg-muted"
      data-testid="key-pool-health-bar"
      role="img"
    >
      {buckets.map((bucket) => (
        <span
          className={cn("h-full", keySegmentClasses[bucket.status])}
          data-status={bucket.status}
          key={bucket.status}
          style={{ width: `${(bucket.count / summary.total) * 100}%` }}
        />
      ))}
    </div>
  );
}

function KeyPoolSummaryArea({
  service,
  env,
}: {
  service: Service;
  env: CardEnv;
}) {
  const { t, now } = env;
  const keys = service.http?.keys ?? [];
  const summary = summarizeKeyPool(keys, now);
  const tone = dotTones[serviceDot(service, now)];
  const statusText = !service.enabled
    ? t("common.disabled")
    : t("services.keyPool.availableSummary", {
        available: summary.available,
        total: summary.total,
      });
  const captionParts: string[] = [];
  if (summary.cooling > 0) {
    captionParts.push(
      t("services.keyPool.coolingCount", {
        count: summary.cooling,
        time: formatCooldownRemaining(summary.soonestCooldownSeconds ?? 0),
      }),
    );
  }
  if (summary.suspended > 0) {
    captionParts.push(
      t("services.keyPool.suspendedCount", { count: summary.suspended }),
    );
  }
  if (summary.disabled > 0) {
    captionParts.push(
      t("services.keyPool.disabledCount", { count: summary.disabled }),
    );
  }
  const captionStart =
    summary.enabled === 0
      ? t("services.keyPool.allDisabled")
      : captionParts.length > 0
        ? captionParts.join(" · ")
        : t("services.keyPool.allAvailable");

  return (
    <QuotaSummary
      bar={
        <KeyPoolHealthBar
          keys={keys}
          label={t("services.keyPool.healthBarLabel", {
            available: summary.available,
            cooling: summary.cooling,
            suspended: summary.suspended,
            disabled: summary.disabled,
          })}
          now={now}
          summary={summary}
        />
      }
      captionStart={captionStart}
      status={statusText}
      tone={tone}
    />
  );
}

function ServiceKeyPoolTray({
  service,
  env,
  trayID,
}: {
  service: Service;
  env: CardEnv;
  trayID: string;
}) {
  const { t, now, ready, actingID, actions } = env;
  const keys = service.http?.keys ?? [];
  const acting = actingID === service.id;
  const strategy = effectiveKeyStrategy(service.http?.key_strategy);
  const summary = summarizeKeyPool(keys, now);

  return (
    <section
      aria-label={t("services.keyPool.trayLabel", { name: service.name })}
      className="grid min-w-0 gap-2.5 rounded-xl border bg-muted/40 p-3 motion-safe:animate-[panel-reveal_220ms_cubic-bezier(0.22,1,0.36,1)]"
      data-testid="service-key-pool-tray"
      id={trayID}
    >
      <div className="grid max-h-72 gap-1.5 overflow-y-auto overscroll-contain">
        {keys.map((key, index) => {
          const label = keyDisplayLabel(key, index);
          const status = keyHealthStatus(key, now);
          const tone = keyStatusTones[status];
          const cooldownSec = keyCooldownRemainingSeconds(key, now);
          const statusLabel =
            status === "active"
              ? t("services.keyPool.statusActive")
              : status === "cooling"
                ? t("services.keyPool.statusCooling", {
                    time: formatCooldownRemaining(cooldownSec),
                  })
                : status === "suspended"
                  ? serviceKeyRiskLabel(key.risk?.code)
                  : t("common.disabled");

          return (
            <div
              className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg border bg-card px-3 py-2"
              data-key-id={key.id}
              data-testid="service-key-row"
              key={key.id}
            >
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <StatusDot tone={tone} />
                <span className="min-w-0 truncate text-xs font-medium">
                  {label}
                </span>
                {key.credential_hint ? (
                  <code className="shrink-0 rounded-sm bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
                    {key.credential_hint}
                  </code>
                ) : null}
                <StatusBadge
                  title={status === "suspended" ? key.risk?.message : undefined}
                  tone={tone}
                >
                  {statusLabel}
                </StatusBadge>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                {status === "cooling" || status === "suspended" ? (
                  <Button
                    className="h-6 px-2 text-xs"
                    data-testid="service-key-clear-risk"
                    disabled={!ready || acting}
                    onClick={() => actions.clearKeyRisk(service, key.id)}
                    size="xs"
                    type="button"
                    variant="outline"
                  >
                    {t(
                      status === "cooling"
                        ? "services.keyPool.clearCooldown"
                        : "services.keyPool.restoreKey",
                    )}
                  </Button>
                ) : null}
                <IconButton
                  data-testid="service-key-test"
                  disabled={!ready || acting}
                  label={t("services.keyPool.testKeyAria", { name: label })}
                  onClick={() => actions.testKey(service, key.id)}
                  size="icon-xs"
                  type="button"
                >
                  <Flask aria-hidden="true" />
                </IconButton>
                <Switch
                  aria-label={t("services.keyPool.toggleKeyAria", {
                    name: label,
                  })}
                  checked={key.enabled}
                  data-testid="service-key-toggle"
                  disabled={!ready || acting}
                  onCheckedChange={(checked) =>
                    actions.toggleKey(service, key.id, checked)
                  }
                  size="sm"
                />
              </div>
            </div>
          );
        })}
      </div>
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 pt-0.5">
        <span className="text-xs text-muted-foreground tabular-nums">
          {t(`services.keyPool.strategies.${strategy}`)} ·{" "}
          {t("services.keyPool.availableSummary", {
            available: summary.available,
            total: summary.total,
          })}
        </span>
        <Button
          data-testid="service-key-pool-add"
          disabled={!ready || acting || keys.length >= MAX_SERVICE_KEYS}
          onClick={() => actions.addKey(service)}
          size="xs"
          type="button"
          variant="outline"
        >
          <Plus aria-hidden="true" />
          {t("services.keyPool.addKey")}
        </Button>
      </div>
    </section>
  );
}

function CardRankLabel({
  rank,
  sorting = false,
  t,
}: {
  rank: number;
  sorting?: boolean;
  t: Translate;
}) {
  return (
    <span
      className={cn(
        "text-micro leading-4 font-semibold tabular-nums select-none",
        sorting ? "text-primary" : "text-muted-foreground/75",
      )}
      data-rank={rank}
      data-testid="package-rank"
      title={t("packages.rankHint", { rank })}
    >
      #{rank}
    </span>
  );
}

function ServiceFooter({
  service,
  quota,
  env,
  periodLabel,
  keyPoolExpanded = false,
  keyPoolTrayID,
  onToggleKeyPool,
}: {
  service: Service;
  quota: CardQuota;
  env: CardEnv;
  periodLabel: string;
  keyPoolExpanded?: boolean;
  keyPoolTrayID?: string;
  onToggleKeyPool?: () => void;
}) {
  const { t, actions, ready, actingID } = env;
  const pooled = hasServiceKeyPool(service);
  const resetCredits =
    env.usage[service.id]?.usage?.rate_limit_reset_credits?.available_count ??
    0;
  return (
    <>
      <CardCost env={env} periodLabel={periodLabel} services={[service]} />
      <span className="ml-auto flex shrink-0 items-center gap-1.5">
        {pooled && onToggleKeyPool ? (
          <Button
            aria-controls={keyPoolExpanded ? keyPoolTrayID : undefined}
            aria-expanded={keyPoolExpanded}
            aria-label={t(
              keyPoolExpanded
                ? "services.keyPool.collapseKeysNamed"
                : "services.keyPool.expandKeysNamed",
              { name: service.name },
            )}
            className="h-auto shrink-0 gap-0.5 p-0 text-xs font-medium"
            data-testid="service-keys-expand"
            onClick={onToggleKeyPool}
            type="button"
            variant="link"
          >
            {t(
              keyPoolExpanded
                ? "services.keyPool.collapseKeys"
                : "services.keyPool.expandKeys",
            )}
            {keyPoolExpanded ? (
              <ChevronUp aria-hidden="true" className="size-3" />
            ) : (
              <ChevronDown aria-hidden="true" className="size-3" />
            )}
          </Button>
        ) : null}
        {isSubscriptionKind(service.kind) &&
        !(hasPlanUsage(service) && resetCredits > 0) ? (
          <Button
            aria-label={t("packages.addAccount", {
              brand: serviceBrand(service),
            })}
            className="h-5.5 gap-0.5 px-1.5 text-micro text-muted-foreground hover:text-foreground"
            data-testid="service-footer-add-account"
            disabled={!ready || actingID !== null}
            onClick={() => actions.addAccount(service)}
            size="xs"
            type="button"
            variant="ghost"
          >
            <Plus aria-hidden="true" className="size-3" />
            {t("packages.addAccountShort")}
          </Button>
        ) : null}
        {hasPlanUsage(service) ? (
          <SubscriptionResetButton
            acting={actingID === service.id}
            availableCount={resetCredits}
            onReset={actions.reset}
            quota={quota}
            ready={ready}
            service={service}
          />
        ) : null}
        <Switch
          aria-label={t("services.enableNamed", { name: service.name })}
          checked={service.enabled}
          disabled={!ready || actingID === service.id}
          onCheckedChange={() => actions.toggle(service)}
          size="sm"
        />
      </span>
    </>
  );
}

/** A relay, key or single account: its own quota, toggle and actions. */
function ServiceCard({
  service,
  env,
  handle,
  periodLabel,
  compact = false,
  packageID,
  rank,
  keyPoolExpanded = false,
  keyPoolTrayID,
  onToggleKeyPool,
}: {
  service: Service;
  env: CardEnv;
  handle?: SortableGridHandle;
  periodLabel: string;
  compact?: boolean;
  packageID?: string;
  rank?: number;
  keyPoolExpanded?: boolean;
  keyPoolTrayID?: string;
  onToggleKeyPool?: () => void;
}) {
  const quota = serviceQuota(env.usage[service.id], env.now.getTime());
  const pooled = hasServiceKeyPool(service);
  const shownRank = handle?.previewRank ?? rank;
  return (
    <PackageCardShell
      actions={
        <ServiceActions env={env} grip={handle?.grip} service={service} />
      }
      aria-label={service.name}
      compact={compact}
      cornerMeta={
        shownRank !== undefined ? (
          <CardRankLabel rank={shownRank} sorting={handle?.sorting} t={env.t} />
        ) : undefined
      }
      data-package-id={packageID}
      data-service-id={service.id}
      data-testid={compact ? "package-account" : "package-card"}
      disabled={!service.enabled}
      dragging={handle?.dragging}
      sorting={handle?.sorting}
      footer={
        <ServiceFooter
          env={env}
          keyPoolExpanded={keyPoolExpanded}
          keyPoolTrayID={keyPoolTrayID}
          onToggleKeyPool={onToggleKeyPool}
          periodLabel={periodLabel}
          quota={quota}
          service={service}
        />
      }
      header={
        <>
          <PackageLogo>
            <ServiceKindIcon kind={service.kind} size={compact ? 18 : 22} />
          </PackageLogo>
          <div className="grid min-w-0 flex-1 gap-0.5 overflow-hidden">
            <ServiceName
              env={env}
              service={service}
              sorting={handle?.sorting}
            />
            <ServiceSubline env={env} service={service} />
          </div>
        </>
      }
    >
      {pooled ? (
        <KeyPoolSummaryArea env={env} service={service} />
      ) : (
        <QuotaArea
          env={env}
          hasUsage={hasPlanUsage(service)}
          quota={quota}
          services={[service]}
        />
      )}
    </PackageCardShell>
  );
}

/** Account names for package captions; hints tell apart repeated names. */
function memberName(services: Service[]) {
  const names = services.map((service) => service.name);
  const unique = new Set(names).size === names.length;
  return (service: Service) =>
    unique
      ? service.name
      : (service.subscription?.account_hint ?? service.name);
}

/** Several accounts of one provider, stacked; the tray below lists them. */
function PackageStackCard({
  card,
  env,
  handle,
  periodLabel,
  rank,
  expanded,
  trayID,
  onToggle,
}: {
  card: PackageCard;
  env: CardEnv;
  handle: SortableGridHandle;
  periodLabel: string;
  rank?: number;
  expanded: boolean;
  trayID: string;
  onToggle: () => void;
}) {
  const { t, usage, now, ready, actingID, actions } = env;
  const { services } = card;
  const title = packageTitle(card, usage, t);
  const brand = packageBrand(card);
  const enabled = services.some((service) => service.enabled);
  const memberPlans = packageMemberPlans(services, usage);
  const activeStrategy = card.pkg?.strategy ?? "auto";
  const preferredId = effectivePreferredServiceId(card);
  const preferredAccount = preferredId
    ? services.find((service) => service.id === preferredId)
    : undefined;
  const subline = joined(
    t("packages.accountCount", { count: services.length }),
    !card.pkg?.plan_type && memberPlans.length > 0 && memberPlans.join(" / "),
    activeStrategy === "preferred" && preferredAccount
      ? t("packages.preferredShort", { name: preferredAccount.name })
      : activeStrategy !== "auto" &&
          t(`packages.strategiesShort.${activeStrategy}`),
  );
  const shownRank = handle.previewRank ?? rank;
  return (
    <PackageCardShell
      actions={
        <>
          {handle.grip}
          <IconButton
            data-testid="package-add-account"
            disabled={!ready || actingID !== null}
            label={t("packages.addAccount", { brand })}
            onClick={() => actions.addAccount(services[0])}
            size="icon-xs"
            type="button"
          >
            <Plus aria-hidden="true" />
          </IconButton>
        </>
      }
      aria-label={title}
      cornerMeta={
        shownRank !== undefined ? (
          <CardRankLabel rank={shownRank} sorting={handle.sorting} t={t} />
        ) : undefined
      }
      data-package-id={card.id}
      data-testid="package-card"
      disabled={!enabled}
      dragging={handle.dragging}
      sorting={handle.sorting}
      footer={
        <>
          <CardCost
            env={env}
            name={title}
            periodLabel={periodLabel}
            services={services}
          />
          <Button
            aria-controls={expanded ? trayID : undefined}
            aria-expanded={expanded}
            aria-label={t(
              expanded ? "packages.collapseNamed" : "packages.expandNamed",
              {
                name: title,
              },
            )}
            className="ml-auto h-auto shrink-0 gap-0.5 p-0 text-xs font-medium"
            data-testid="package-expand"
            onClick={onToggle}
            type="button"
            variant="link"
          >
            {t(expanded ? "packages.collapse" : "packages.expand")}
            {expanded ? (
              <ChevronUp aria-hidden="true" className="size-3" />
            ) : (
              <ChevronDown aria-hidden="true" className="size-3" />
            )}
          </Button>
        </>
      }
      header={
        <>
          <PackageLogo
            count={services.length}
            countLabel={t("packages.accountCount", { count: services.length })}
          >
            <ServiceKindIcon kind={services[0].kind} size={22} />
          </PackageLogo>
          <div className="grid min-w-0 flex-1 gap-0.5 overflow-hidden">
            <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
              <div className="truncate text-sm font-semibold" title={title}>
                {title}
              </div>
              {activeStrategy === "preferred" ? (
                <Badge
                  className="shrink-0 gap-0.5 px-1.5 py-0 text-micro font-semibold"
                  data-testid="package-strategy-badge"
                  variant="accent"
                >
                  <Pin aria-hidden="true" className="size-2.5" />
                  {t("packages.preferredBadge")}
                </Badge>
              ) : null}
            </div>
            <div
              className="truncate text-xs text-muted-foreground"
              title={subline}
            >
              {subline}
            </div>
          </div>
        </>
      }
      stacked
    >
      <QuotaArea
        env={env}
        hasUsage
        quota={packageQuota(
          services,
          usage,
          now.getTime(),
          memberName(services),
        )}
        services={services}
      />
    </PackageCardShell>
  );
}

/** The expanded package: strategy bar, quick actions, and compact dual-bar account rows. */
function PackageTray({
  card,
  env,
  strategy,
  trayID,
}: {
  card: PackageCard;
  env: CardEnv;
  strategy: StrategyControl;
  trayID: string;
}) {
  const { t, ready, actingID, actions, usage, totals, now, refreshing } = env;
  const title = packageTitle(card, usage, t);
  const current = card.pkg?.strategy ?? "auto";
  const preferredId = effectivePreferredServiceId(card);
  const error = strategy.error?.id === card.id ? strategy.error.message : null;
  return (
    <section
      aria-label={t("packages.trayLabel", { name: title })}
      className="grid min-w-0 gap-2.5 rounded-xl border bg-muted/40 p-3 motion-safe:animate-[panel-reveal_220ms_cubic-bezier(0.22,1,0.36,1)]"
      data-testid="package-tray"
      id={trayID}
    >
      <div className="grid gap-1">
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          {card.pkg ? (
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="text-xs font-medium">
                {t("packages.strategy")}
              </span>
              <SegmentedControl<PackageStrategy>
                disabled={!ready || strategy.savingID !== null}
                label={t("packages.strategyNamed", { name: title })}
                onValueChange={(value) => strategy.onChange(card.id, value)}
                options={PACKAGE_STRATEGIES.map((value) => ({
                  value,
                  label: t(`packages.strategies.${value}`),
                }))}
                value={current}
              />
            </div>
          ) : null}
          <div className="ml-auto flex shrink-0 items-center gap-1.5">
            {actions.managePackage ? (
              <Button
                aria-label={t("packages.manageAccountsNamed", { name: title })}
                data-testid="package-manage-accounts"
                onClick={() => actions.managePackage?.(card.id)}
                size="xs"
                type="button"
                variant="outline"
              >
                <SquareStack aria-hidden="true" className="size-3" />
                {t("packages.manageAccounts")}
              </Button>
            ) : null}
            <Button
              aria-label={t("packages.addAccount", {
                brand: packageBrand(card),
              })}
              data-testid="package-tray-add-account"
              disabled={!ready || actingID !== null}
              onClick={() => actions.addAccount(card.services[0])}
              size="xs"
              type="button"
              variant="outline"
            >
              <Plus aria-hidden="true" className="size-3" />
              {t("packages.addAccountButton")}
            </Button>
          </div>
        </div>
        {card.pkg ? (
          <p
            className="min-w-0 text-xs text-muted-foreground"
            data-testid="package-strategy-hint"
          >
            {t(`packages.strategyHints.${current}`)}
          </p>
        ) : null}
      </div>

      <div className="grid max-h-80 gap-1.5 overflow-y-auto overscroll-contain">
        {card.services.map((service) => (
          <SubscriptionAccountRow
            acting={actingID === service.id}
            actions={actions}
            isPreferred={preferredId === service.id}
            key={service.id}
            now={now}
            packageID={card.id}
            packageStrategy={current}
            ready={ready}
            refreshing={refreshing.has(service.id)}
            service={service}
            showPreferredControl={Boolean(card.pkg)}
            strategy={strategy}
            totals={totals[service.id]}
            usage={usage[service.id]}
          />
        ))}
      </div>

      {error ? (
        <FormMessage tone="error">
          {t("packages.strategyFailed", { message: error })}
        </FormMessage>
      ) : null}
    </section>
  );
}

function cardName(
  card: PackageCard,
  usage: Record<string, UsageEntry | undefined>,
  t: Translate,
) {
  return card.services.length > 1
    ? packageTitle(card, usage, t)
    : card.services[0].name;
}

export type ServiceLayoutMode = "grouped" | "unified";

export const SERVICE_LAYOUT_MODE_KEY = "astrlink.service-layout.v1";

function readStoredLayoutMode(): ServiceLayoutMode {
  try {
    return localStorage.getItem(SERVICE_LAYOUT_MODE_KEY) === "unified"
      ? "unified"
      : "grouped";
  } catch {
    return "grouped";
  }
}

function SectionHeader({
  title,
  summary,
  more,
}: {
  title: string;
  summary: string;
  more?: ReactNode;
}) {
  return (
    <div className="flex min-w-0 items-center gap-2">
      <h2 className="shrink-0 text-xs font-semibold text-text-secondary">
        {title}
      </h2>
      <span className="min-w-0 truncate text-xs text-muted-foreground tabular-nums">
        {summary}
      </span>
      {more}
    </div>
  );
}

/**
 * The provider page body: grouped into subscriptions and relays by default,
 * with a clean toggle to switch into one unified priority grid ordered by real
 * global rank (`#1..#N`). Switching modes animates cards smoothly via FLIP.
 */
export function ServicePackageGrid({
  services,
  packages,
  query,
  filter,
  usage,
  performance,
  preset,
  billing,
  estimates,
  ready,
  reorderDisabled,
  actingID,
  refreshing,
  now,
  strategy,
  actions,
  onReorder,
  scrollerRef,
}: {
  /** All services in routing order. */
  services: Service[];
  packages: ServicePackage[] | null;
  query: string;
  filter: ServiceFilter;
  usage: Record<string, UsageEntry | undefined>;
  performance: CardEnv["performance"];
  preset: UsageRangePreset;
  billing: CardBilling;
  /** Estimated whole quota windows, from Core. */
  estimates: ServiceQuotaEstimate[];
  ready: boolean;
  reorderDisabled: boolean;
  actingID: string | null;
  refreshing: ReadonlySet<string>;
  now: Date;
  strategy: StrategyControl;
  actions: ServiceCardActions;
  onReorder: (services: Service[]) => void;
  scrollerRef: RefObject<HTMLDivElement | null>;
}) {
  const t = useT();
  const mode = useQuotaDisplayMode();
  useDisplayCurrency();
  const trayID = useId();
  const gridRef = useRef<SortableGridRef>(null);
  const [columns, setColumns] = useState(4);
  const [expandedID, setExpandedID] = useState<string | null>(null);
  const [showAllRelays, setShowAllRelays] = useState(false);
  const [layoutMode, setLayoutMode] =
    useState<ServiceLayoutMode>(readStoredLayoutMode);

  useLayoutEffect(() => {
    const node = scrollerRef.current;
    if (!node) return;
    const measure = () => {
      if (node.clientWidth > 0) setColumns(columnsFor(node.clientWidth));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [scrollerRef]);

  const allCards = packageCards(services, packages);
  const rankMap = packageOrderRankMap(allCards);
  const showRanks = allCards.length > 1;
  // Packages are re-derived under new IDs, for example once a plan is read;
  // an expanded tray belongs to one package and closes when it goes away.
  const cardIDs = allCards.map((card) => card.id).join("\0");
  useEffect(() => {
    if (expandedID && !cardIDs.split("\0").includes(expandedID))
      setExpandedID(null);
  }, [cardIDs, expandedID]);

  const fields = (service: Service) => [
    service.name,
    serviceKindLabel(service.kind),
    service.http?.base_url,
    service.subscription?.account_hint,
    service.subscription?.provider_account_id,
    planTypeLabel(
      usage[service.id]?.usage?.plan_type,
      service.subscription?.provider,
    ),
    ...(service.http?.keys?.flatMap((key) => [
      key.label,
      key.credential_hint,
    ]) ?? []),
    ...service.models,
  ];
  const filtered = !!query.trim() || filter !== "all";
  const visible = allCards.filter(
    (card) =>
      cardMatchesFilter(card, filter) && cardMatches(card, query, fields),
  );
  const subscriptions = visible.filter(
    (card) => card.section === "subscription",
  );
  const relays = visible.filter((card) => card.section === "relay");
  const hasBothSections =
    allCards.some((card) => card.section === "subscription") &&
    allCards.some((card) => card.section === "relay");
  const effectiveLayout: ServiceLayoutMode = hasBothSections
    ? layoutMode
    : "grouped";
  const showLayoutSwitch = hasBothSections;

  const relayLimit = columns * 2;
  const relaysCollapsed =
    effectiveLayout === "grouped" &&
    !filtered &&
    !showAllRelays &&
    relays.length > relayLimit;
  const shownRelays = relaysCollapsed ? relays.slice(0, relayLimit) : relays;
  const shownSet = new Set([
    ...subscriptions.map((card) => card.id),
    ...shownRelays.map((card) => card.id),
  ]);
  const shownItems =
    effectiveLayout === "unified"
      ? visible
      : visible.filter((card) => shownSet.has(card.id));

  const changeLayout = (next: ServiceLayoutMode) => {
    if (next === layoutMode) return;
    gridRef.current?.prepareFlip();
    setLayoutMode(next);
    try {
      localStorage.setItem(SERVICE_LAYOUT_MODE_KEY, next);
    } catch {
      /* ignore unavailable storage */
    }
  };

  const env: CardEnv = {
    t,
    mode,
    now,
    usage,
    performance,
    preset,
    billing,
    totals: memberWindowTotals(allCards, estimates),
    ready,
    actingID,
    refreshing,
    actions,
  };
  const periodLabel = t(`overview.range.${preset}`);
  const reorder = (next: PackageCard[]) => {
    const result = reorderedServices(allCards, next);
    if (result) onReorder(result);
  };
  const onToggleExpanded = (id: string) =>
    setExpandedID((current) => (current === id ? null : id));

  const expandedFor = (sectionCards: PackageCard[]) => {
    const expanded = sectionCards.find(
      (card) => card.id === expandedID && card.services.length > 1,
    );
    if (expanded) {
      return {
        id: expanded.id,
        content: (
          <PackageTray
            card={expanded}
            env={env}
            strategy={strategy}
            trayID={trayID}
          />
        ),
      };
    }
    const expandedKeyPool = sectionCards.find(
      (card) =>
        card.id === expandedID &&
        card.services.length === 1 &&
        hasServiceKeyPool(card.services[0]),
    );
    if (expandedKeyPool) {
      return {
        id: expandedKeyPool.id,
        content: (
          <ServiceKeyPoolTray
            env={env}
            service={expandedKeyPool.services[0]}
            trayID={trayID}
          />
        ),
      };
    }
    return null;
  };

  const relayServices = relays.flatMap((card) => card.services);
  const hasSubscriptionAccounts = services.some((service) =>
    isSubscriptionKind(service.kind),
  );

  const manageAccountsLink =
    actions.managePackage && hasSubscriptionAccounts ? (
      <Button
        className="h-auto shrink-0 gap-1 p-0 text-xs font-medium text-muted-foreground hover:text-foreground"
        data-testid="subscription-manage-all"
        onClick={() => actions.managePackage?.()}
        type="button"
        variant="link"
      >
        <SquareStack aria-hidden="true" className="size-3.5" />
        {t("packages.manageAccounts")}
      </Button>
    ) : null;

  const layoutSwitchControl = showLayoutSwitch ? (
    <div data-testid="service-layout-switch">
      <SegmentedControl<ServiceLayoutMode>
        label={t("packages.layoutLabel")}
        onValueChange={changeLayout}
        options={[
          { value: "grouped", label: t("packages.layoutGrouped") },
          { value: "unified", label: t("packages.layoutUnified") },
        ]}
        value={effectiveLayout}
        variant="line"
      />
    </div>
  ) : null;

  const topRightControls = (extra?: ReactNode) => {
    const leading = extra ?? manageAccountsLink;
    if (!leading && !layoutSwitchControl) return null;
    return (
      <div className="ml-auto flex shrink-0 items-center gap-3">
        {leading}
        {leading && layoutSwitchControl ? (
          <span aria-hidden="true" className="h-3.5 w-px bg-border" />
        ) : null}
        {layoutSwitchControl}
      </div>
    );
  };

  const sections: SortableGridSection<PackageCard>[] = [];
  if (effectiveLayout === "grouped") {
    if (subscriptions.length > 0) {
      sections.push({
        id: "subscription",
        items: subscriptions,
        testID: "package-section-subscription",
        label: t("packages.orderNamed", {
          section: t("packages.subscriptions"),
        }),
        after: expandedFor(subscriptions),
        header: (
          <SectionHeader
            more={topRightControls()}
            summary={t("packages.subscriptionSummary", {
              cards: subscriptions.length,
              accounts: subscriptions.reduce(
                (total, card) => total + card.services.length,
                0,
              ),
            })}
            title={t("packages.subscriptions")}
          />
        ),
        trailing: (
          <PackageAddSlot
            disabled={!ready}
            hint={t("packages.addSubscriptionHint")}
            onClick={actions.addSubscription}
            title={t("packages.addSubscription")}
          />
        ),
      });
    }
    if (shownRelays.length > 0) {
      const relayMore =
        !filtered && relays.length > relayLimit ? (
          <Button
            aria-expanded={!relaysCollapsed}
            className="h-auto shrink-0 gap-0.5 p-0 text-xs font-medium"
            onClick={() => setShowAllRelays((value) => !value)}
            type="button"
            variant="link"
          >
            {relaysCollapsed
              ? t("packages.showAll", { count: relays.length })
              : t("packages.showLess")}
            {relaysCollapsed ? (
              <ChevronDown aria-hidden="true" className="size-3" />
            ) : (
              <ChevronUp aria-hidden="true" className="size-3" />
            )}
          </Button>
        ) : null;
      sections.push({
        id: "relay",
        items: shownRelays,
        testID: "package-section-relay",
        label: t("packages.orderNamed", { section: t("packages.relays") }),
        after: expandedFor(shownRelays),
        header: (
          <SectionHeader
            more={
              subscriptions.length === 0 ? (
                topRightControls(relayMore)
              ) : relayMore ? (
                <div className="ml-auto flex shrink-0 items-center">
                  {relayMore}
                </div>
              ) : null
            }
            summary={t("packages.relaySummary", {
              count: relayServices.length,
              enabled: relayServices.filter((service) => service.enabled)
                .length,
            })}
            title={t("packages.relays")}
          />
        ),
        trailing: relaysCollapsed ? undefined : (
          <PackageAddSlot
            className={cn(columns === 1 && "min-h-24")}
            disabled={!ready}
            hint={t("packages.addRelayHint")}
            onClick={actions.addRelay}
            title={t("packages.addRelay")}
          />
        ),
      });
    }
  }

  // Real global rank slots occupied by `shownItems`, so during drag previews
  // even a filtered grid displays exact global ranks.
  const shownGlobalSlots = shownItems.map(
    (card, index) => rankMap.get(card.id) ?? index + 1,
  );

  return (
    <div
      className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto"
      data-layout-mode={effectiveLayout}
      data-testid="service-list-scroller"
      ref={scrollerRef}
    >
      {visible.length === 0 ? (
        <EmptyState
          action={
            <Button
              onClick={actions.clearFilters}
              size="sm"
              type="button"
              variant="outline"
            >
              {t("services.clearFilters")}
            </Button>
          }
          description={t("packages.noSearchResults")}
          title={t("common.noSearchResults")}
        />
      ) : (
        <div className="px-0.5 pb-3">
          <SortableGrid
            after={
              effectiveLayout === "unified" ? expandedFor(visible) : undefined
            }
            columns={columns}
            disabled={reorderDisabled}
            gridRef={gridRef}
            itemLabel={(card, position) =>
              t("packages.moveNamed", {
                name: cardName(card, env.usage, t),
                position,
              })
            }
            items={shownItems}
            label={t("packages.orderDialog.listLabel")}
            onChange={reorder}
            renderItem={(card, handle) => {
              const globalPreviewRank =
                handle.previewRank !== undefined
                  ? (shownGlobalSlots[handle.previewRank - 1] ??
                    handle.previewRank)
                  : undefined;
              const rank = showRanks
                ? (globalPreviewRank ?? rankMap.get(card.id))
                : undefined;
              return card.services.length > 1 ? (
                <PackageStackCard
                  card={card}
                  env={env}
                  expanded={card.id === expandedID}
                  handle={
                    globalPreviewRank !== undefined
                      ? { ...handle, previewRank: globalPreviewRank }
                      : handle
                  }
                  onToggle={() => onToggleExpanded(card.id)}
                  periodLabel={periodLabel}
                  rank={rank}
                  trayID={trayID}
                />
              ) : (
                <ServiceCard
                  env={env}
                  handle={
                    globalPreviewRank !== undefined
                      ? { ...handle, previewRank: globalPreviewRank }
                      : handle
                  }
                  keyPoolExpanded={
                    card.id === expandedID &&
                    hasServiceKeyPool(card.services[0])
                  }
                  keyPoolTrayID={trayID}
                  onToggleKeyPool={
                    hasServiceKeyPool(card.services[0])
                      ? () => onToggleExpanded(card.id)
                      : undefined
                  }
                  packageID={card.id}
                  periodLabel={periodLabel}
                  rank={rank}
                  service={card.services[0]}
                />
              );
            }}
            sections={effectiveLayout === "grouped" ? sections : undefined}
            trailing={
              effectiveLayout === "unified" ? (
                <PackageAddSlot
                  className={cn(columns === 1 && "min-h-24")}
                  disabled={!ready}
                  hint={t("packages.addUnifiedHint")}
                  onClick={actions.addRelay}
                  title={t("services.add")}
                />
              ) : undefined
            }
            unifiedHeader={
              effectiveLayout === "unified" ? (
                <SectionHeader
                  more={topRightControls()}
                  summary={t("packages.unifiedSummary")}
                  title={t("packages.unifiedTitle")}
                />
              ) : undefined
            }
            unifiedTestID="package-section-unified"
          />
        </div>
      )}
    </div>
  );
}
