import type { ReactNode } from "react";

import {
  Ellipsis,
  Flask,
  Pin,
  RotateCcw,
  ShieldCheck,
} from "@/components/icons";
import { IconButton } from "@/components/IconButton";
import type { QuotaBarTone } from "@/components/PackageCard";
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

import type { PackageStrategy } from "./bridge";
import { useT } from "./i18n";
import { useQuotaDisplayMode } from "./quota-display";
import {
  formatEstimateUSD,
  isAccountUnavailableForRouting,
  readFailureReason,
  remainingTone,
  serviceQuota,
  windowMoney,
  type CardQuota,
  type QuotaWindow,
  type UsageEntry,
  type WindowTotals,
} from "./service-package-model";
import {
  activeServiceRisk,
  hasPlanUsage,
  serviceKindLabel,
  serviceStatusLabel,
  type Service,
} from "./service-model";
import {
  formatResetClock,
  formatResetCountdown,
  planTypeLabel,
  resetCreditExpiryWarning,
  windowLabel,
} from "./subscription-usage-model";
import { useResetCredits } from "./use-reset-credits";

export interface SubscriptionAccountRowActions {
  menu: (service: Service) => ReactNode;
  risk: (service: Service) => ReactNode;
  edit: (service: Service) => void;
  reset: (service: Service) => void;
  test: (service: Service) => void;
  toggle: (service: Service) => void;
  login: (service: Service) => void;
  retryUsage: (services: Service[]) => void;
}

export interface SubscriptionAccountRowStrategy {
  savingID: string | null;
  onSetPreferred: (
    packageId: string,
    serviceId: string | null,
    strategy?: PackageStrategy,
  ) => void;
}

const barFillClasses: Record<QuotaBarTone, string> = {
  positive: "bg-success",
  warning: "bg-warning",
  critical: "bg-destructive",
  neutral: "bg-muted-foreground/40",
};

function barWidth(percent: number): string {
  const value = Math.min(Math.max(percent, 0), 100);
  return `${value > 0 ? Math.max(value, 2) : 0}%`;
}

function sameDay(a: Date, b: Date): boolean {
  return a.toDateString() === b.toDateString();
}

function resetIn(at: number | null, now: Date): string | null {
  if (at === null) return null;
  return formatResetCountdown(
    { used_percent: 0, reset_at: new Date(at).toISOString() },
    now,
    { short: true },
  );
}

function accountRowDotTone(
  service: Service,
  quota: CardQuota,
  hasUsage: boolean,
  now: Date,
): StatusTone {
  if (!service.enabled) return "neutral";
  const risk = activeServiceRisk(service, now);
  if (risk?.state === "suspended") return "negative";
  const status = service.subscription?.status;
  if (status === "needs_reauth" || status === "error") return "negative";
  if (risk) return "pending";
  if (status === "authorizing" || status === "disconnected") return "pending";
  if (hasUsage && quota.kind === "windows" && quota.binding.exhausted)
    return "negative";
  if (hasUsage && quota.kind === "windows" && quota.binding.remaining <= 20)
    return "pending";
  return "positive";
}

/**
 * Quota reset credit button shared between single cards and compact account
 * rows. Stands out while quota runs low and highlights credits expiring soon.
 */
export function SubscriptionResetButton({
  service,
  quota,
  availableCount,
  ready,
  acting,
  onReset,
}: {
  service: Service;
  quota: CardQuota;
  availableCount: number;
  ready: boolean;
  acting: boolean;
  onReset: (service: Service) => void;
}) {
  const t = useT();
  const { state, now } = useResetCredits(
    availableCount > 0 ? service.id : undefined,
    availableCount,
  );
  if (availableCount <= 0) return null;
  const expiring =
    state.status === "ready"
      ? resetCreditExpiryWarning(state.details, now)
      : null;
  const low =
    quota.kind === "windows" &&
    (quota.binding.exhausted || quota.binding.remaining <= 20);
  const label = t("packages.resetQuota", { count: availableCount });
  let text = String(availableCount);
  let tone = low
    ? "bg-accent font-semibold text-primary"
    : "text-muted-foreground";
  let name = label;
  if (expiring) {
    const at = new Date(expiring.expiresAt);
    const tomorrow = new Date(now);
    tomorrow.setDate(tomorrow.getDate() + 1);
    text = t(
      sameDay(at, new Date(now))
        ? "packages.resetExpiresToday"
        : sameDay(at, tomorrow)
          ? "packages.resetExpiresTomorrow"
          : "packages.resetExpiresSoon",
      { count: expiring.count },
    );
    tone = expiring.urgent
      ? "bg-danger-wash font-semibold text-danger-foreground"
      : "bg-warning-wash font-semibold text-warning-foreground";
    name = t("packages.resetExpiringLabel", { reset: label, expiring: text });
  }
  return (
    <IconButton
      className={cn("tabular-nums", tone)}
      data-testid="subscription-usage-reset"
      disabled={!ready || acting}
      label={name}
      onClick={() => onReset(service)}
      size="xs"
      type="button"
    >
      <RotateCcw aria-hidden="true" />
      {text}
    </IconButton>
  );
}

/**
 * Compact high-density row for one subscription account, shared by the
 * expanded multi-account tray and the dedicated Subscription Accounts view.
 */
export function SubscriptionAccountRow({
  service,
  packageID,
  packageStrategy,
  isPreferred = false,
  showPreferredControl = false,
  strategy,
  usage,
  totals,
  now,
  ready,
  acting,
  refreshing,
  actions,
}: {
  service: Service;
  packageID?: string;
  packageStrategy?: PackageStrategy;
  isPreferred?: boolean;
  showPreferredControl?: boolean;
  strategy?: SubscriptionAccountRowStrategy;
  usage: UsageEntry | undefined;
  totals: WindowTotals | undefined;
  now: Date;
  ready: boolean;
  acting: boolean;
  refreshing: boolean;
  actions: SubscriptionAccountRowActions;
}) {
  const t = useT();
  const mode = useQuotaDisplayMode();
  const hasUsage = hasPlanUsage(service);
  const quota = serviceQuota(usage, now.getTime());
  const dotTone = accountRowDotTone(service, quota, hasUsage, now);
  const plan = service.subscription
    ? planTypeLabel(usage?.usage?.plan_type, service.subscription.provider)
    : null;
  const accountHint = service.subscription?.account_hint?.trim() || "";
  const showHint =
    accountHint !== "" &&
    accountHint.toLocaleLowerCase() !== service.name.trim().toLocaleLowerCase();
  const isPinnedPreferred = Boolean(
    isPreferred && packageStrategy === "preferred",
  );
  const failingOver =
    isPinnedPreferred && isAccountUnavailableForRouting(service, usage, now);
  const riskBadge = actions.risk(service);
  const resetCredits =
    usage?.usage?.rate_limit_reset_credits?.available_count ?? 0;

  const money =
    hasUsage && quota.kind === "windows" ? windowMoney(quota, totals) : null;
  const estimateHint =
    quota.kind === "windows" && money && totals
      ? [
          ...(["primary", "secondary"] as const).flatMap((kind) => {
            const win = quota[kind];
            const total = totals[kind];
            if (!win || total === undefined) return [];
            const share =
              mode === "remaining" ? win.remaining : 100 - win.remaining;
            return [
              t(
                mode === "remaining"
                  ? "packages.estimateLeft"
                  : "packages.estimateUsed",
                {
                  window: windowLabel(win.seconds, kind === "secondary"),
                  total: formatEstimateUSD(total),
                  amount: formatEstimateUSD((total * share) / 100),
                },
              ),
            ];
          }),
          t("packages.estimateBasis"),
        ].join("\n")
      : undefined;

  const renderWindow = (
    win: QuotaWindow,
    kind: "primary" | "secondary",
    bindingExhausted: boolean,
    bindingWindow: "primary" | "secondary",
  ) => {
    const isSecondary = kind === "secondary";
    const name = windowLabel(win.seconds, isSecondary);
    const usedUp =
      win.remaining <= 0 || (bindingExhausted && bindingWindow === kind);
    const tone = service.enabled
      ? remainingTone(win.remaining, usedUp)
      : "neutral";
    const displayPercent = Math.round(
      mode === "remaining" ? win.remaining : 100 - win.remaining,
    );
    const fillPercent =
      mode === "remaining" ? win.remaining : 100 - win.remaining;
    const resetShort = resetIn(win.resetAt, now);
    const resetClock =
      win.resetAt !== null ? formatResetClock(win.resetAt, now) : null;
    const barLabel = usedUp
      ? t("packages.windowUsedUp", { window: name })
      : t(
          mode === "remaining" ? "packages.windowLeft" : "packages.windowUsed",
          { window: name, percent: displayPercent },
        );
    const hoverText = [barLabel, resetClock ?? resetShort]
      .filter(Boolean)
      .join(" · ");

    return (
      <div
        className="grid min-w-0 gap-1"
        data-testid="account-quota-window"
        data-window={kind}
        key={kind}
        title={hoverText}
      >
        <div className="flex min-w-0 items-baseline justify-between gap-1.5 text-micro leading-4">
          <span className="truncate font-medium text-muted-foreground">
            {name}
          </span>
          <span className="flex shrink-0 items-baseline gap-1 tabular-nums">
            <span
              className={cn(
                "font-semibold",
                tone === "critical"
                  ? "text-danger-foreground"
                  : tone === "warning"
                    ? "text-warning-foreground"
                    : "text-foreground",
              )}
            >
              {usedUp ? t("packages.usedUp") : `${displayPercent}%`}
            </span>
            {resetShort ? (
              <span className="text-muted-foreground">{resetShort}</span>
            ) : null}
          </span>
        </div>
        <div
          aria-label={barLabel}
          className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
          data-bar="flat"
          data-slot="quota-bar"
          data-tone={tone}
          role="img"
        >
          <div
            className={cn(
              "h-full rounded-full transition-[width] duration-300",
              barFillClasses[tone],
            )}
            style={{ width: barWidth(fillPercent) }}
          />
        </div>
      </div>
    );
  };

  const renderQuotaCell = () => {
    if (!hasUsage) {
      const canSignIn =
        service.enabled &&
        service.subscription &&
        service.subscription.status !== "authorizing";
      return (
        <div className="flex min-w-0 items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="truncate">{serviceStatusLabel(service, now)}</span>
          {canSignIn ? (
            <Button
              data-testid="account-sign-in"
              disabled={!ready || acting}
              onClick={() => actions.login(service)}
              size="xs"
              type="button"
              variant="outline"
            >
              {t("services.signIn")}
            </Button>
          ) : null}
        </div>
      );
    }

    switch (quota.kind) {
      case "loading":
        return (
          <span
            aria-busy="true"
            className="text-xs text-muted-foreground"
            data-testid="account-quota-loading"
          >
            {t("packages.reading")}
          </span>
        );
      case "error": {
        const reason = readFailureReason(quota.message, quota.reason);
        return (
          <div className="flex min-w-0 items-center justify-between gap-2 text-micro text-muted-foreground">
            <span className="min-w-0 truncate" title={quota.message}>
              {t(`packages.readFailure.${reason.key}`, {
                provider: serviceKindLabel(service.kind),
                detail: reason.detail,
              })}
            </span>
            <Button
              className="h-auto shrink-0 p-0 text-micro"
              disabled={!ready || refreshing}
              onClick={() => actions.retryUsage([service])}
              type="button"
              variant="link"
            >
              {t(refreshing ? "common.refreshing" : "common.retry")}
            </Button>
          </div>
        );
      }
      case "windows": {
        const hasBoth = Boolean(quota.primary && quota.secondary);
        return (
          <div
            className={cn(
              "grid min-w-0 gap-x-3 gap-y-1.5",
              hasBoth ? "grid-cols-2 max-[560px]:grid-cols-1" : "grid-cols-1",
            )}
          >
            {quota.primary
              ? renderWindow(
                  quota.primary,
                  "primary",
                  quota.binding.exhausted,
                  quota.binding.window,
                )
              : null}
            {quota.secondary
              ? renderWindow(
                  quota.secondary,
                  "secondary",
                  quota.binding.exhausted,
                  quota.binding.window,
                )
              : null}
          </div>
        );
      }
      case "unlimited":
        return (
          <span className="text-xs text-muted-foreground">
            {t("usage.quotaUnlimited")}
          </span>
        );
      case "balance":
        return (
          <span className="text-xs text-muted-foreground tabular-nums">
            {t("packages.balance", { amount: quota.balance })}
          </span>
        );
      default:
        return (
          <span className="text-xs text-muted-foreground">
            {t("packages.noQuotaData")}
          </span>
        );
    }
  };

  return (
    <div
      aria-label={service.name}
      className={cn(
        "flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border bg-card px-3 py-2 transition-colors",
        isPinnedPreferred && "border-primary/40",
        !service.enabled && "bg-muted/30",
      )}
      data-package-id={packageID}
      data-preferred={isPinnedPreferred ? "true" : undefined}
      data-service-id={service.id}
      data-testid="package-account"
    >
      <div
        className={cn(
          "flex min-w-44 flex-1 items-center gap-2",
          !service.enabled && "opacity-60",
        )}
      >
        <StatusDot tone={dotTone} />
        <div className="grid min-w-0 flex-1 gap-0.5">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <Button
              className="block h-auto min-w-0 truncate rounded-sm p-0 text-left text-xs font-semibold text-foreground"
              disabled={acting}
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
            {failingOver ? (
              <StatusBadge
                className="px-1.5 py-0"
                data-testid="package-preferred-failover"
                tone="pending"
              >
                {t("packages.preferredFailoverBadge")}
              </StatusBadge>
            ) : isPinnedPreferred ? (
              <Badge
                className="shrink-0 gap-1 px-1.5 py-0 text-micro font-semibold"
                data-testid="package-preferred-badge"
                variant="accent"
              >
                <Pin aria-hidden="true" className="size-2.5" />
                {t("packages.preferredBadge")}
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
            {riskBadge}
          </div>
          {showHint || money ? (
            <div className="flex min-w-0 items-center gap-2 text-micro text-muted-foreground">
              {showHint ? (
                <span className="min-w-0 truncate" title={accountHint}>
                  {accountHint}
                </span>
              ) : null}
              {money ? (
                <span
                  className="shrink-0 tabular-nums"
                  data-testid="quota-estimate"
                  title={estimateHint}
                >
                  {t("packages.estimateTotal", {
                    amount: formatEstimateUSD(money.total),
                  })}
                </span>
              ) : null}
            </div>
          ) : null}
        </div>
      </div>

      <div
        className={cn(
          "min-w-52 flex-1 basis-56",
          !service.enabled && "opacity-60",
        )}
      >
        {renderQuotaCell()}
      </div>

      <div className="ml-auto flex shrink-0 items-center gap-1.5">
        {hasUsage ? (
          <SubscriptionResetButton
            acting={acting}
            availableCount={resetCredits}
            onReset={actions.reset}
            quota={quota}
            ready={ready}
            service={service}
          />
        ) : null}
        {showPreferredControl && packageID && strategy ? (
          <Button
            aria-label={t(
              isPinnedPreferred
                ? "packages.unsetPreferredNamed"
                : "packages.setPreferredNamed",
              { name: service.name },
            )}
            aria-pressed={isPinnedPreferred}
            className={cn(
              isPinnedPreferred &&
                "border-primary/40 bg-accent text-accent-foreground hover:bg-accent/90",
            )}
            data-testid="package-set-preferred"
            disabled={!ready || strategy.savingID !== null}
            onClick={() =>
              isPinnedPreferred
                ? strategy.onSetPreferred(packageID, null, "auto")
                : strategy.onSetPreferred(packageID, service.id, "preferred")
            }
            size="xs"
            title={
              isPinnedPreferred ? t("packages.unsetPreferredHint") : undefined
            }
            type="button"
            variant="outline"
          >
            <Pin aria-hidden="true" className="size-3" />
            {t(
              isPinnedPreferred
                ? "packages.preferredBadge"
                : "packages.setPreferred",
            )}
          </Button>
        ) : null}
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
        <Switch
          aria-label={t("services.enableNamed", { name: service.name })}
          checked={service.enabled}
          disabled={!ready || acting}
          onCheckedChange={() => actions.toggle(service)}
          size="sm"
        />
      </div>
    </div>
  );
}
