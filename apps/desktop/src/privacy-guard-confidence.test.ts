// @vitest-environment happy-dom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  ASTRLINK_GUARD_CATALOG_ID,
  ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE,
  ASTRLINK_GUARD_REPO_ID,
  dismissGuardLowConfidenceWarning,
  formatGuardConfidence,
  GUARD_LOW_CONFIDENCE_DISMISSED_KEY,
  guardLowConfidenceWarning,
  isAstrLinkGuardInstallation,
  isGuardLowConfidenceDismissed,
} from "./privacy-guard-confidence";

const guardInstallation = {
  id: "model_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  source: "catalog" as const,
  catalog_id: ASTRLINK_GUARD_CATALOG_ID,
  repo_id: ASTRLINK_GUARD_REPO_ID,
  adapter: "hf_token_classification" as const,
  name: "AstrLink Guard",
};

const basePolicy = {
  enabled: true,
  detector: "local_model" as const,
  local_model_id: guardInstallation.id,
  min_confidence: 0.6,
};

describe("privacy-guard-confidence", () => {
  beforeEach(() => {
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
  });

  it("identifies AstrLink Guard across catalog, custom repo, and local imports", () => {
    expect(isAstrLinkGuardInstallation(guardInstallation)).toBe(true);
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        source: "custom",
        catalog_id: null,
        repo_id: "quantumnous/AstrLink-Guard",
        name: "Custom Guard",
      }),
    ).toBe(true);
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        source: "local",
        catalog_id: null,
        repo_id: "local/model-aaaaaaaaaaaa",
        name: "AstrLink Guard · 1a2b3c4d",
      }),
    ).toBe(true);
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        source: "local",
        catalog_id: null,
        repo_id: "local/model-bbbbbbbbbbbb",
        name: "AstrLink Guard",
      }),
    ).toBe(true);

    // Non-Guard models stay unaffected.
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        catalog_id: "catalog_sheltron_ettin_32m",
        repo_id: "sheltron-ai/privacy-filter-ettin-32m",
        name: "Ettin Privacy 32M",
      }),
    ).toBe(false);
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        source: "local",
        catalog_id: null,
        repo_id: "local/model-cccccccccccc",
        adapter: "astrlink_sensitive_guard",
        name: "AstrLink Sensitive Data Guard 32M",
      }),
    ).toBe(false);
    expect(
      isAstrLinkGuardInstallation({
        ...guardInstallation,
        source: "local",
        catalog_id: null,
        repo_id: "local/model-dddddddddddd",
        name: "Local privacy model · deadbeef",
      }),
    ).toBe(false);
    expect(isAstrLinkGuardInstallation(null)).toBe(false);
  });

  it("warns only when AstrLink Guard is selected below 0.80", () => {
    expect(guardLowConfidenceWarning(basePolicy, guardInstallation)).toEqual({
      currentConfidence: 0.6,
      recommendedConfidence: ASTRLINK_GUARD_RECOMMENDED_MIN_CONFIDENCE,
      modelName: "AstrLink Guard",
    });
    expect(
      guardLowConfidenceWarning(
        { ...basePolicy, min_confidence: 0.79 },
        guardInstallation,
      ),
    ).not.toBeNull();
    expect(
      guardLowConfidenceWarning(
        { ...basePolicy, min_confidence: 0.8 },
        guardInstallation,
      ),
    ).toBeNull();
    expect(
      guardLowConfidenceWarning(
        { ...basePolicy, min_confidence: 0.9 },
        guardInstallation,
      ),
    ).toBeNull();
    expect(
      guardLowConfidenceWarning(
        { ...basePolicy, detector: "regex", local_model_id: null },
        guardInstallation,
      ),
    ).toBeNull();
    expect(
      guardLowConfidenceWarning(
        {
          ...basePolicy,
          local_model_id: "model_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        },
        guardInstallation,
      ),
    ).toBeNull();
    expect(
      guardLowConfidenceWarning(
        { ...basePolicy, min_confidence: Number.NaN },
        guardInstallation,
      ),
    ).toBeNull();
  });

  it("respects requireEnabled for shell-level reminders", () => {
    const disabled = { ...basePolicy, enabled: false };
    expect(
      guardLowConfidenceWarning(disabled, guardInstallation, {
        requireEnabled: false,
      }),
    ).not.toBeNull();
    expect(
      guardLowConfidenceWarning(disabled, guardInstallation, {
        requireEnabled: true,
      }),
    ).toBeNull();
  });

  it("formats confidence scores without rounding values below 0.80 up to 0.80", () => {
    expect(formatGuardConfidence(0)).toBe("0.00");
    expect(formatGuardConfidence(0.6)).toBe("0.60");
    expect(formatGuardConfidence(0.75)).toBe("0.75");
    expect(formatGuardConfidence(0.8)).toBe("0.80");
    expect(formatGuardConfidence(0.799)).toBe("0.799");
    expect(formatGuardConfidence(0.7999)).toBe("0.7999");
    expect(formatGuardConfidence(0.79999)).toBe("0.79999");
  });

  it("persists dismissal to localStorage and falls back in memory when storage fails", () => {
    expect(isGuardLowConfidenceDismissed()).toBe(false);
    dismissGuardLowConfidenceWarning();
    expect(localStorage.getItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY)).toBe("1");
    expect(isGuardLowConfidenceDismissed()).toBe(true);

    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    expect(isGuardLowConfidenceDismissed()).toBe(false);

    const blocked = () => {
      throw new Error("storage blocked");
    };
    vi.stubGlobal("localStorage", { getItem: blocked, setItem: blocked });
    expect(isGuardLowConfidenceDismissed()).toBe(false);
    dismissGuardLowConfidenceWarning();
    expect(isGuardLowConfidenceDismissed()).toBe(true);
  });
});
