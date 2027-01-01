import { useCallback, useEffect, useRef, useState } from "react";

import { getPrivacyPolicy, listPrivacyModelInstallations } from "./bridge";
import type {
  PrivacyModelInstallation,
  PrivacyPolicy,
} from "./privacy-policy-model";

export const ASTRLINK_GUARD_CATALOG_ID = "catalog_astrlink_guard";
export const ASTRLINK_GUARD_REPO_ID = "QuantumNous/astrlink-guard";
export const ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE = 0.8;

export const GUARD_LOW_CONFIDENCE_DISMISSED_KEY =
  "astrlink.privacy-guard-low-confidence-dismissed.v1";
export const GUARD_LOW_CONFIDENCE_TOAST_ID =
  "astrlink-guard-low-confidence-warning";

export interface GuardLowConfidenceWarning {
  currentConfidence: number;
  recommendedConfidence: number;
  modelName: string;
}

/**
 * Matches AstrLink Guard whether installed from the built-in catalog, pulled
 * from its Hugging Face repository, or imported from a local directory/ONNX
 * file (whose probe names it "AstrLink Guard · <short rev>").
 */
export function isAstrLinkGuardInstallation(
  installation:
    | Pick<
        PrivacyModelInstallation,
        "catalog_id" | "repo_id" | "source" | "adapter" | "name"
      >
    | null
    | undefined,
): boolean {
  if (!installation) return false;
  return (
    installation.catalog_id === ASTRLINK_GUARD_CATALOG_ID ||
    installation.repo_id.toLowerCase() ===
      ASTRLINK_GUARD_REPO_ID.toLowerCase() ||
    (installation.source === "local" &&
      installation.adapter === "hf_token_classification" &&
      (installation.name === "AstrLink Guard" ||
        installation.name.startsWith("AstrLink Guard · ")))
  );
}

/**
 * Returns warning details when a policy runs AstrLink Guard below its designed
 * 0.80 confidence threshold. Set `requireEnabled` for shell-level reminders
 * that should stay quiet while privacy protection is off.
 */
export function guardLowConfidenceWarning(
  policy:
    | Pick<
        PrivacyPolicy,
        "enabled" | "detector" | "local_model_id" | "min_confidence"
      >
    | null
    | undefined,
  installation:
    | Pick<
        PrivacyModelInstallation,
        "id" | "catalog_id" | "repo_id" | "source" | "adapter" | "name"
      >
    | null
    | undefined,
  { requireEnabled = false }: { requireEnabled?: boolean } = {},
): GuardLowConfidenceWarning | null {
  if (!policy || !installation) return null;
  if (requireEnabled && !policy.enabled) return null;
  if (policy.detector !== "local_model") return null;
  if (policy.local_model_id !== installation.id) return null;
  if (!isAstrLinkGuardInstallation(installation)) return null;
  if (
    !Number.isFinite(policy.min_confidence) ||
    policy.min_confidence >= ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE
  ) {
    return null;
  }
  return {
    currentConfidence: policy.min_confidence,
    recommendedConfidence: ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE,
    modelName: installation.name,
  };
}

/**
 * Formats a confidence score for display without rounding values below 0.80 up
 * to "0.80" (which would make a low-confidence warning contradict itself).
 */
export function formatGuardConfidence(value: number): string {
  const two = value.toFixed(2);
  if (Number(two) === value) return two;
  const trimmed = value.toFixed(4).replace(/0+$/, "");
  if (
    value >= ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE ||
    Number(trimmed) < ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE
  ) {
    return trimmed.endsWith(".") ? `${trimmed}0` : trimmed;
  }
  return String(value);
}

function sameGuardLowConfidenceWarning(
  a: GuardLowConfidenceWarning | null,
  b: GuardLowConfidenceWarning | null,
): boolean {
  if (a === b) return true;
  if (a === null || b === null) return false;
  return (
    a.currentConfidence === b.currentConfidence &&
    a.recommendedConfidence === b.recommendedConfidence &&
    a.modelName === b.modelName
  );
}

let fallbackDismissed = false;
let fallbackStorage: unknown;
const dismissListeners = new Set<() => void>();

function currentStorage(): Storage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

export function isGuardLowConfidenceDismissed(): boolean {
  const storage = currentStorage();
  if (fallbackDismissed && storage === fallbackStorage) return true;
  if (storage === null) return false;
  try {
    const stored = storage.getItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    if (stored === "1") return true;
    fallbackDismissed = false;
    return false;
  } catch {
    return fallbackDismissed && storage === fallbackStorage;
  }
}

export function dismissGuardLowConfidenceWarning(): void {
  const storage = currentStorage();
  try {
    if (storage === null) throw new Error("storage unavailable");
    storage.setItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY, "1");
    fallbackDismissed = false;
    fallbackStorage = undefined;
  } catch {
    fallbackDismissed = true;
    fallbackStorage = storage;
  }
  for (const listener of dismissListeners) listener();
}

/**
 * Shared dismissal flag for the AstrLink Guard low-confidence warning.
 * Synchronizes immediately across the shell and the safety page, and persists
 * to localStorage when available.
 */
export function useGuardLowConfidenceDismissed(): readonly [
  boolean,
  () => void,
] {
  const [dismissed, setDismissed] = useState(isGuardLowConfidenceDismissed);

  useEffect(() => {
    const onDismiss = () => setDismissed(true);
    dismissListeners.add(onDismiss);
    const onStorage = (event: StorageEvent) => {
      if (
        event.key === null ||
        event.key === GUARD_LOW_CONFIDENCE_DISMISSED_KEY
      ) {
        setDismissed(isGuardLowConfidenceDismissed());
      }
    };
    window.addEventListener("storage", onStorage);
    return () => {
      dismissListeners.delete(onDismiss);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  const dismiss = useCallback(() => {
    dismissGuardLowConfidenceWarning();
  }, []);

  return [dismissed, dismiss] as const;
}

/**
 * Mounted at the app shell so users running AstrLink Guard with a legacy or
 * lowered confidence threshold are alerted even if they never open Safety.
 */
export function useGuardLowConfidenceWarning(
  coreSessionKey: string | null,
  isReady: boolean,
  connectSyncRefreshKey = 0,
) {
  const [dismissed, dismiss] = useGuardLowConfidenceDismissed();
  const [activeWarning, setActiveWarning] =
    useState<GuardLowConfidenceWarning | null>(null);
  const versionRef = useRef(0);

  const setWarning = useCallback((next: GuardLowConfidenceWarning | null) => {
    versionRef.current += 1;
    setActiveWarning((current) =>
      sameGuardLowConfidenceWarning(current, next) ? current : next,
    );
  }, []);

  useEffect(() => {
    const version = versionRef.current + 1;
    versionRef.current = version;
    if (!isReady || coreSessionKey === null || dismissed) {
      setActiveWarning(null);
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const record = await getPrivacyPolicy();
        if (cancelled || versionRef.current !== version) return;
        const policy = record?.policy;
        if (
          !policy ||
          !policy.enabled ||
          policy.detector !== "local_model" ||
          policy.local_model_id === null ||
          !Number.isFinite(policy.min_confidence) ||
          policy.min_confidence >= ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE
        ) {
          setActiveWarning(null);
          return;
        }
        const installations = await listPrivacyModelInstallations();
        if (cancelled || versionRef.current !== version) return;
        const selected =
          installations?.items.find(
            (item) => item.id === policy.local_model_id,
          ) ?? null;
        setActiveWarning(
          guardLowConfidenceWarning(policy, selected, {
            requireEnabled: true,
          }),
        );
      } catch {
        // Advisory reminder: stay quiet when Core cannot be queried.
        if (!cancelled && versionRef.current === version) {
          setActiveWarning(null);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [coreSessionKey, dismissed, isReady, connectSyncRefreshKey]);

  return {
    warning: dismissed ? null : activeWarning,
    dismiss,
    setWarning,
  };
}
