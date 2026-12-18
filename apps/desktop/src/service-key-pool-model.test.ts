import { describe, expect, it } from "vitest";

import {
  effectiveKeyStrategy,
  formatCooldownRemaining,
  formatKeyAttribution,
  hasServiceKeyPool,
  isMultiLineKeyPaste,
  keyCooldownRemainingSeconds,
  keyDisplayLabel,
  keyHealthStatus,
  MAX_SERVICE_KEYS,
  MAX_SERVICE_KEY_SECRET_BYTES,
  parseBatchKeysInput,
  serviceKeyDisplayWithHint,
  serviceKeyInputsFromDraft,
  summarizeKeyPool,
  supportsMultiKeyPool,
  validateDraftKeys,
  type DraftServiceKey,
} from "./service-key-pool-model";
import type { Service, ServiceKey } from "./service-model";

describe("service-key-pool-model", () => {
  describe("supportsMultiKeyPool", () => {
    it("allows HTTP providers with API-key authentication schemes", () => {
      expect(supportsMultiKeyPool("openai", "bearer")).toBe(true);
      expect(supportsMultiKeyPool("anthropic", "anthropic_api_key")).toBe(true);
      expect(supportsMultiKeyPool("gemini", "google_api_key")).toBe(true);
      expect(supportsMultiKeyPool("vertex", "google_api_key")).toBe(true);
      expect(supportsMultiKeyPool("custom", "custom_header")).toBe(true);
      expect(supportsMultiKeyPool("newapi", "bearer")).toBe(true);
    });

    it("rejects subscriptions, plugins, none, and google_service_account", () => {
      expect(supportsMultiKeyPool("codex_subscription", "bearer")).toBe(false);
      expect(supportsMultiKeyPool("claude_subscription", "bearer")).toBe(false);
      expect(supportsMultiKeyPool("grok_subscription", "bearer")).toBe(false);
      expect(supportsMultiKeyPool("plugin", "bearer")).toBe(false);
      expect(supportsMultiKeyPool("custom", "none")).toBe(false);
      expect(supportsMultiKeyPool("vertex", "google_service_account")).toBe(
        false,
      );
    });
  });

  describe("display labels and attribution", () => {
    it("formats key labels with fallback to Key #N", () => {
      expect(keyDisplayLabel({ label: "Main" }, 0)).toBe("Main");
      expect(keyDisplayLabel({ label: "  Backup  " }, 1)).toBe("Backup");
      expect(keyDisplayLabel({ label: "" }, 2)).toBe("Key #3");
      expect(keyDisplayLabel({}, 0)).toBe("Key #1");
    });

    it("combines label and non-secret hint", () => {
      expect(
        serviceKeyDisplayWithHint(
          { label: "Primary", credential_hint: "…8f2a" },
          0,
        ),
      ).toBe("Primary (…8f2a)");
      expect(serviceKeyDisplayWithHint({ credential_hint: "…8f2a" }, 1)).toBe(
        "Key #2 (…8f2a)",
      );
      expect(serviceKeyDisplayWithHint({ label: "Solo" }, 0)).toBe("Solo");
    });

    it("formats request recovery key attribution safely", () => {
      expect(formatKeyAttribution(undefined)).toBeNull();
      expect(formatKeyAttribution(null)).toBeNull();
      expect(formatKeyAttribution({})).toBeNull();
      expect(
        formatKeyAttribution({
          service_key_id: "key_01",
          service_key_label: "Primary",
          service_key_hint: "…8f2a",
        }),
      ).toBe("Primary (…8f2a)");
      expect(
        formatKeyAttribution({
          service_key_id: "key_01",
          service_key_label: "Primary",
        }),
      ).toBe("Primary");
      expect(
        formatKeyAttribution({
          service_key_id: "key_01",
          service_key_hint: "…8f2a",
        }),
      ).toBe("…8f2a");
      expect(formatKeyAttribution({ service_key_id: "key_01" })).toBe("key_01");
    });

    it("detects active key pool and effective strategy", () => {
      expect(hasServiceKeyPool({ http: undefined })).toBe(false);
      expect(
        hasServiceKeyPool({
          http: {
            base_url: "https://api.example.com",
            auth: { scheme: "bearer" },
            keys: [],
          },
        } as Pick<Service, "http">),
      ).toBe(false);
      expect(
        hasServiceKeyPool({
          http: {
            base_url: "https://api.example.com",
            auth: { scheme: "bearer" },
            keys: [{ id: "key_1", enabled: true }],
          },
        }),
      ).toBe(true);
      expect(effectiveKeyStrategy(undefined)).toBe("priority");
      expect(effectiveKeyStrategy("round_robin")).toBe("round_robin");
      expect(effectiveKeyStrategy("sticky")).toBe("sticky");
    });
  });

  describe("health status and pool summary", () => {
    const now = new Date("2026-12-18T08:00:00Z");

    it("classifies active, cooling, suspended, and disabled keys", () => {
      expect(keyHealthStatus({ enabled: false }, now)).toBe("disabled");
      expect(
        keyHealthStatus(
          {
            enabled: false,
            risk: {
              state: "suspended",
              code: "invalid_api_key",
              observed_at: "2026-12-18T07:59:00Z",
            },
          },
          now,
        ),
      ).toBe("disabled");
      expect(
        keyHealthStatus(
          {
            enabled: true,
            risk: {
              state: "suspended",
              code: "invalid_api_key",
              observed_at: "2026-12-18T07:59:00Z",
            },
            cooldown_until: "2026-12-18T08:01:00Z",
          },
          now,
        ),
      ).toBe("suspended");
      expect(
        keyHealthStatus(
          {
            enabled: true,
            cooldown_until: "2026-12-18T08:00:42Z",
          },
          now,
        ),
      ).toBe("cooling");
      expect(
        keyHealthStatus(
          {
            enabled: true,
            cooldown_until: "2026-12-18T07:59:59Z",
          },
          now,
        ),
      ).toBe("active");
      expect(keyHealthStatus({ enabled: true }, now)).toBe("active");
    });

    it("computes remaining cooldown seconds and compact durations", () => {
      expect(
        keyCooldownRemainingSeconds(
          { cooldown_until: "2026-12-18T08:00:41.200Z" },
          now,
        ),
      ).toBe(42);
      expect(
        keyCooldownRemainingSeconds(
          { cooldown_until: "2026-12-18T07:59:00Z" },
          now,
        ),
      ).toBe(0);
      expect(formatCooldownRemaining(0)).toBe("");
      expect(formatCooldownRemaining(42)).toBe("42s");
      expect(formatCooldownRemaining(60)).toBe("1m");
      expect(formatCooldownRemaining(125)).toBe("2m 5s");
      expect(formatCooldownRemaining(3600)).toBe("1h");
      expect(formatCooldownRemaining(3900)).toBe("1h 5m");
    });

    it("summarizes counts and soonest cooldown across a pool", () => {
      const keys: ServiceKey[] = [
        { id: "key_1", enabled: true },
        { id: "key_2", enabled: true, cooldown_until: "2026-12-18T08:01:30Z" },
        { id: "key_3", enabled: true, cooldown_until: "2026-12-18T08:00:25Z" },
        {
          id: "key_4",
          enabled: true,
          risk: {
            state: "suspended",
            code: "insufficient_quota",
            observed_at: "2026-12-18T07:55:00Z",
          },
        },
        { id: "key_5", enabled: false },
      ];
      expect(summarizeKeyPool(keys, now)).toEqual({
        total: 5,
        enabled: 4,
        available: 1,
        cooling: 2,
        suspended: 1,
        disabled: 1,
        soonestCooldownSeconds: 25,
      });
    });
  });

  describe("parseBatchKeysInput", () => {
    it("parses one key per line, trims outer whitespace, and preserves punctuation", () => {
      const text = [
        "",
        "  tok-plain-1  ",
        "\ttok-plain-2\t",
        "ak_no_space:val_3",
        "tok,with,commas",
        "   ",
      ].join("\n");

      const result = parseBatchKeysInput(text);
      expect(result).toEqual({
        secrets: [
          "tok-plain-1",
          "tok-plain-2",
          "ak_no_space:val_3",
          "tok,with,commas",
        ],
        duplicateCount: 0,
        skippedEmpty: 2,
        truncatedCount: 0,
      });
    });

    it("deduplicates against existing secrets and within the batch", () => {
      const text = [
        "tok-existing-1",
        "tok-new-1",
        "tok-new-1",
        "tok-new-2",
      ].join("\n");
      const result = parseBatchKeysInput(text, ["tok-existing-1"]);
      expect(result.secrets).toEqual(["tok-new-1", "tok-new-2"]);
      expect(result.duplicateCount).toBe(2);
      expect(result.truncatedCount).toBe(0);
    });

    it("enforces remaining capacity and max 64 keys", () => {
      const lines = Array.from({ length: 70 }, (_, i) => `tok-key-${i + 1}`);
      const cappedDefault = parseBatchKeysInput(lines.join("\n"));
      expect(cappedDefault.secrets).toHaveLength(MAX_SERVICE_KEYS);
      expect(cappedDefault.truncatedCount).toBe(6);

      const cappedRemaining = parseBatchKeysInput(lines.join("\n"), [], 3);
      expect(cappedRemaining.secrets).toHaveLength(3);
      expect(cappedRemaining.truncatedCount).toBe(67);
    });

    it("rejects control characters and >16KB secrets", () => {
      const oversize = "x".repeat(MAX_SERVICE_KEY_SECRET_BYTES + 1);
      const multibyteOversize = "你".repeat(5500); // 16,500 UTF-8 bytes
      const text = [
        "bad\x00null",
        "bad\x07bell",
        "bad\x1besc",
        "bad\x7fdel",
        "bad\tinner-tab",
        oversize,
        multibyteOversize,
        "tok-valid-1",
      ].join("\n");

      const result = parseBatchKeysInput(text);
      expect(result).toEqual({
        secrets: ["tok-valid-1"],
        duplicateCount: 0,
        skippedEmpty: 7,
        truncatedCount: 0,
      });
    });
  });

  describe("isMultiLineKeyPaste", () => {
    it("detects >= 2 non-empty key lines", () => {
      expect(isMultiLineKeyPaste("tok-1\ntok-2")).toBe(true);
      expect(isMultiLineKeyPaste("\n  tok-1\n\ntok-2\n")).toBe(true);
      expect(isMultiLineKeyPaste("tok-single-only\n")).toBe(false);
      expect(isMultiLineKeyPaste("   \n\t\n")).toBe(false);
    });

    it("does not intercept New API JSON or generic JSON objects", () => {
      const newapiJSON = JSON.stringify(
        {
          _type: "newapi_channel_conn",
          key: "tok-xxx",
          url: "https://example.com",
        },
        null,
        2,
      );
      expect(isMultiLineKeyPaste(newapiJSON)).toBe(false);

      const serviceAccountJSON = JSON.stringify(
        {
          type: "service_account",
          project_id: "demo",
          private_key: "-----BEGIN TEST KEY-----",
        },
        null,
        2,
      );
      expect(isMultiLineKeyPaste(serviceAccountJSON)).toBe(false);
    });
  });

  describe("draft helpers", () => {
    it("serializes saved, promoted, rotated, and new draft keys accurately", () => {
      const rows: DraftServiceKey[] = [
        {
          clientKey: "key_1",
          id: "key_1",
          label: " Primary ",
          enabled: true,
          secret: "",
          clearRisk: true,
        },
        {
          clientKey: "draft_1",
          label: "Legacy",
          enabled: true,
          secret: "",
          keepSingleCredential: true,
        },
        {
          clientKey: "key_2",
          id: "key_2",
          label: "",
          enabled: false,
          secret: " tok-rotated ",
          clearRisk: true,
        },
        {
          clientKey: "draft_2",
          label: "New",
          enabled: true,
          secret: "tok-fresh",
        },
      ];
      expect(serviceKeyInputsFromDraft(rows)).toEqual([
        { id: "key_1", label: "Primary", enabled: true, clear_risk: true },
        { label: "Legacy", enabled: true, keep_single_credential: true },
        { id: "key_2", enabled: false, secret: "tok-rotated" },
        { label: "New", enabled: true, secret: "tok-fresh" },
      ]);
    });

    it("validates empty pools, missing secrets, overlong labels, and capacity", () => {
      expect(validateDraftKeys([])).toBeTruthy();
      expect(
        validateDraftKeys([
          { clientKey: "1", label: "", enabled: true, secret: "   " },
        ]),
      ).toBeTruthy();
      expect(
        validateDraftKeys([
          {
            clientKey: "1",
            label: "a".repeat(65),
            enabled: true,
            secret: "tok-1",
          },
        ]),
      ).toBeTruthy();
      expect(
        validateDraftKeys([
          {
            clientKey: "1",
            label: "",
            enabled: true,
            secret: "",
            keepSingleCredential: true,
          },
        ]),
      ).toBeNull();
      expect(
        validateDraftKeys(
          Array.from({ length: MAX_SERVICE_KEYS + 1 }, (_, i) => ({
            clientKey: `k_${i}`,
            label: "",
            enabled: true,
            secret: `tok-${i}`,
          })),
        ),
      ).toBeTruthy();
    });

    it("rejects control characters and >16KB UTF-8 secrets in validateDraftKeys", () => {
      for (const bad of ["tok\x00a", "tok\x07a", "tok\x1ba", "tok\x7fa"]) {
        expect(
          validateDraftKeys([
            { clientKey: "1", label: "K", enabled: true, secret: bad },
          ]),
        ).toBeTruthy();
      }
      expect(
        validateDraftKeys([
          {
            clientKey: "1",
            label: "Oversize",
            enabled: true,
            secret: "a".repeat(MAX_SERVICE_KEY_SECRET_BYTES + 1),
          },
        ]),
      ).toBeTruthy();
      expect(
        validateDraftKeys([
          {
            clientKey: "1",
            label: "MultibyteOversize",
            enabled: true,
            secret: "你".repeat(5500),
          },
        ]),
      ).toBeTruthy();
      expect(
        validateDraftKeys([
          {
            clientKey: "1",
            label: "ExactLimit",
            enabled: true,
            secret: "a".repeat(MAX_SERVICE_KEY_SECRET_BYTES),
          },
        ]),
      ).toBeNull();
    });
  });
});
