import { useEffect, useMemo, useState } from "react";

/**
 * Ticks once per second ONLY while at least one timestamp in `cooldownUntils`
 * lies in the future, clearing its interval as soon as all cooldowns expire.
 * When `fixedNow` is provided, no timer is started and `fixedNow` is returned.
 */
export function useCooldownClock(
  cooldownUntils: readonly (string | undefined)[],
  fixedNow?: Date,
): Date {
  const [, setTick] = useState(0);
  const nowMs = fixedNow ? fixedNow.getTime() : Date.now();

  let maxUntilMs = 0;
  if (!fixedNow) {
    for (const value of cooldownUntils) {
      if (!value) continue;
      const parsed = Date.parse(value);
      if (Number.isFinite(parsed) && parsed > nowMs && parsed > maxUntilMs) {
        maxUntilMs = parsed;
      }
    }
  }

  const active = !fixedNow && maxUntilMs > nowMs;

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      setTick((value) => value + 1);
      if (Date.now() >= maxUntilMs) {
        window.clearInterval(timer);
      }
    }, 1_000);
    return () => window.clearInterval(timer);
  }, [active, maxUntilMs]);

  return useMemo(() => fixedNow ?? new Date(nowMs), [fixedNow, nowMs]);
}
