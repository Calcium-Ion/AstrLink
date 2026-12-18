import { useEffect, type HTMLAttributes } from "react";
import { cn } from "@/lib/utils";
import { useT } from "../i18n";
import {
  usePerformanceDetails,
  type PerformanceTarget,
} from "../use-performance-details";
import { HelpDisclosure } from "./HelpDisclosure";
import { IconButton } from "./IconButton";
import { ModelBrandIcon } from "./ModelBrandIcon";
import { ArrowRight, RefreshCw } from "./icons";
import { Button } from "./ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "./ui/table";

/** The muted unit after a cache rate or speed. */
export function PerformanceUnit({
  className,
  ...props
}: HTMLAttributes<HTMLSpanElement>) {
  return (
    <span
      className={cn("text-micro font-normal text-muted-foreground", className)}
      {...props}
    />
  );
}

/** A full cache rate reads 100 rather than 100.0. */
export function formatCacheRate(rate: number) {
  const percent = (rate * 100).toFixed(1);
  return percent === "100.0" ? "100" : percent;
}

/** Cache rate with its unit; a missing value stays a bare placeholder. */
export function CacheRate({
  value,
  placeholder,
}: {
  value?: number | null;
  placeholder: string;
}) {
  if (value == null) return placeholder;
  return (
    <>
      {formatCacheRate(value)}
      <PerformanceUnit>%</PerformanceUnit>
    </>
  );
}

/** Output speed with its unit; a missing value stays a bare placeholder. */
export function TokensPerSecond({
  value,
  placeholder,
}: {
  value?: number | null;
  placeholder: string;
}) {
  if (value == null) return placeholder;
  // The unit never wraps onto a line of its own in a narrow column.
  return (
    <span className="whitespace-nowrap">
      {value.toFixed(1)} <PerformanceUnit>tok/s</PerformanceUnit>
    </span>
  );
}

/** Splits a millisecond duration into a rounded figure and ms/s unit. */
export function formatLatencyParts(ms: number): {
  value: string;
  unit: "ms" | "s";
} {
  const rounded = Math.round(ms);
  if (rounded >= 1000) {
    return { value: (ms / 1000).toFixed(1), unit: "s" };
  }
  return { value: String(rounded), unit: "ms" };
}

/** Formats a millisecond duration such as `460 ms` or `1.2 s`. */
export function formatLatencyMs(ms: number): string {
  const { value, unit } = formatLatencyParts(ms);
  return `${value} ${unit}`;
}

/** Latency or TTFT with its unit; a missing value stays a bare placeholder. */
export function LatencyDuration({
  value,
  placeholder,
}: {
  value?: number | null;
  placeholder: string;
}) {
  if (value == null || !Number.isFinite(value) || value < 0) {
    return placeholder;
  }
  const { value: amount, unit } = formatLatencyParts(value);
  return (
    <span className="whitespace-nowrap">
      {amount} <PerformanceUnit>{unit}</PerformanceUnit>
    </span>
  );
}

export function UsagePerformanceDetails({
  target,
  open,
  scopeDescription,
  titleId,
  initialShowTtft = false,
  onTtftVisibilityChange,
  footerAction,
}: {
  target: PerformanceTarget;
  open: boolean;
  scopeDescription: string;
  titleId: string;
  initialShowTtft?: boolean;
  onTtftVisibilityChange?: (visible: boolean) => void;
  footerAction?: {
    label: string;
    onClick: () => void;
  };
}) {
  const t = useT();
  const { rows, refresh, loading } = usePerformanceDetails(target, open);
  const showTtft =
    initialShowTtft ||
    target.kind === "model" ||
    rows.some(
      ({ usage }) =>
        (usage?.performance?.ttft_samples ?? 0) > 0 ||
        usage?.performance?.average_ttft_ms != null,
    );
  useEffect(() => {
    onTtftVisibilityChange?.(showTtft);
  }, [onTtftVisibilityChange, showTtft]);
  return (
    <div className="grid gap-3">
      <div className="flex min-w-0 items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 id={titleId} className="text-sm font-semibold">
            {t("services.performanceDetailsTitle")}
          </h3>
          <p
            className={cn(
              "mt-1 text-xs text-muted-foreground",
              target.kind === "model"
                ? "flex min-w-0 items-center gap-1.5"
                : "truncate",
            )}
            title={target.name}
          >
            {target.kind === "model" ? (
              <>
                <ModelBrandIcon model={target.id} size={13} />
                <span className="truncate">{target.name}</span>
              </>
            ) : (
              target.name
            )}
          </p>
        </div>
        <IconButton
          label={t(loading ? "common.refreshing" : "common.refresh")}
          disabled={loading}
          onClick={refresh}
          size="icon-sm"
          type="button"
        >
          <RefreshCw
            className={
              loading ? "animate-spin motion-reduce:animate-none" : undefined
            }
          />
        </IconButton>
      </div>
      <Table
        className="text-xs tabular-nums"
        aria-label={t("services.performanceDetailsTitle")}
      >
        <TableHeader>
          <TableRow>
            <TableHead className="pl-0">
              {t("services.performancePeriod")}
            </TableHead>
            <TableHead className="text-right">
              {t("services.cacheUtilization")}
            </TableHead>
            <TableHead className={cn("text-right", !showTtft && "pr-0")}>
              TPS
            </TableHead>
            {showTtft ? (
              <TableHead className="pr-0 text-right">TTFT</TableHead>
            ) : null}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map(({ period, status, usage }) => {
            const performance = usage?.performance;
            const placeholder = status === "loading" ? "…" : "—";
            return (
              <TableRow key={period} data-period={period}>
                <TableCell className="pl-0">
                  <div className="font-medium">
                    {t(
                      period === "today"
                        ? "services.performanceToday"
                        : `overview.range.${period}`,
                    )}
                  </div>
                  <div className="mt-1 whitespace-normal text-micro text-muted-foreground">
                    {status === "ready"
                      ? t("services.performanceRequests", {
                          count: usage?.requests ?? 0,
                        })
                      : t(
                          status === "loading"
                            ? "common.loading"
                            : "services.performanceError",
                        )}
                  </div>
                </TableCell>
                <TableCell className="text-right">
                  <div className="font-semibold">
                    <CacheRate
                      value={performance?.cache_hit_rate}
                      placeholder={placeholder}
                    />
                  </div>
                  <div className="mt-1 whitespace-normal text-micro text-muted-foreground">
                    {status === "ready"
                      ? t("services.performanceSampleCount", {
                          count: performance?.cache_samples ?? 0,
                        })
                      : placeholder}
                  </div>
                </TableCell>
                <TableCell className={cn("text-right", !showTtft && "pr-0")}>
                  <div className="font-semibold">
                    <TokensPerSecond
                      value={performance?.output_tokens_per_second}
                      placeholder={placeholder}
                    />
                  </div>
                  <div className="mt-1 whitespace-normal text-micro text-muted-foreground">
                    {status === "ready"
                      ? t("services.performanceSampleCount", {
                          count: performance?.speed_samples ?? 0,
                        })
                      : placeholder}
                  </div>
                </TableCell>
                {showTtft ? (
                  <TableCell className="pr-0 text-right">
                    <div className="font-semibold">
                      <LatencyDuration
                        value={performance?.average_ttft_ms}
                        placeholder={placeholder}
                      />
                    </div>
                    <div className="mt-1 whitespace-normal text-micro text-muted-foreground">
                      {status === "ready"
                        ? t("services.performanceSampleCount", {
                            count: performance?.ttft_samples ?? 0,
                          })
                        : placeholder}
                    </div>
                  </TableCell>
                ) : null}
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      <HelpDisclosure title={t("services.performanceCalculation")}>
        <p>{t("services.performanceWindowsHint")}</p>
        <p>{scopeDescription}</p>
        <p>{t("services.cacheUtilizationHint")}</p>
        <p>{t("services.performanceSpeedHint")}</p>
        {showTtft ? <p>{t("services.performanceTtftHint")}</p> : null}
      </HelpDisclosure>
      {footerAction ? (
        <div
          className="flex justify-end border-t pt-2.5"
          data-slot="performance-details-footer"
        >
          <Button
            className="h-auto px-0 py-0 text-xs text-text-secondary has-[>svg]:px-0"
            onClick={footerAction.onClick}
            size="sm"
            type="button"
            variant="link"
          >
            {footerAction.label}
            <ArrowRight aria-hidden="true" className="size-3.5" />
          </Button>
        </div>
      ) : null}
    </div>
  );
}
