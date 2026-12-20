import { describe, expect, it } from "vitest";

import type { ServicePackage } from "./bridge";
import type { Service } from "./service-model";
import {
  bindingQuota,
  effectivePreferredServiceId,
  isAccountUnavailableForRouting,
  isMixedPlanPackage,
  memberWindowTotals,
  nextSubscriptionAccountName,
  packageCards,
  packageMemberPlans,
  reorderedServices,
} from "./service-package-model";

const now = Date.parse("2026-10-01T12:00:00.000Z");

function subService(
  id: string,
  name: string,
  kind: "codex_subscription" | "claude_subscription" = "codex_subscription",
): Service {
  const provider =
    kind === "codex_subscription" ? "openai_codex" : "claude_code";
  return {
    id,
    name,
    kind,
    enabled: true,
    models: ["gpt-5"],
    capabilities: [],
    subscription: {
      provider,
      status: "connected",
    },
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
  };
}

function relayService(id: string, name: string): Service {
  return {
    id,
    name,
    kind: "openai",
    enabled: true,
    models: ["gpt-5"],
    capabilities: [],
    http: {
      base_url: "https://api.example.test",
      auth: { scheme: "bearer" },
      credential_ref: `local://service/${id}`,
    },
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
  };
}

describe("service-package-model", () => {
  it("groups provider-level packages with mixed plans and preserves preferred_service_id", () => {
    const codexPro = subService("service_codex_pro", "Codex Pro");
    const codexPlus = subService("service_codex_plus", "Codex Plus");
    const claudeMax = subService(
      "service_claude_max",
      "Claude Max",
      "claude_subscription",
    );
    const relay = relayService("service_relay", "Relay");
    const packages: ServicePackage[] = [
      {
        id: "subscription:codex",
        kind: "subscription",
        provider: "openai_codex",
        service_ids: [codexPro.id, codexPlus.id],
        strategy: "preferred",
        preferred_service_id: codexPlus.id,
      },
      {
        id: "subscription:claude",
        kind: "subscription",
        provider: "claude_code",
        plan_type: "max_20x",
        service_ids: [claudeMax.id],
        strategy: "auto",
      },
      {
        id: "service:service_relay",
        kind: "service",
        service_ids: [relay.id],
        strategy: "auto",
      },
    ];

    // Stored order has claude between the two codex accounts; the codex
    // provider card sits where its earliest member is stored.
    const cards = packageCards(
      [codexPro, claudeMax, codexPlus, relay],
      packages,
    );
    expect(cards.map((card) => card.id)).toEqual([
      "subscription:codex",
      "subscription:claude",
      "service:service_relay",
    ]);
    expect(cards[0].services.map((service) => service.id)).toEqual([
      codexPro.id,
      codexPlus.id,
    ]);
    expect(cards[0].pkg?.preferred_service_id).toBe(codexPlus.id);
    expect(cards[0].pkg?.plan_type).toBeUndefined();
    expect(cards[1].pkg?.plan_type).toBe("max_20x");

    // Reordering subscription cards keeps all provider accounts together.
    const reordered = reorderedServices(cards, [cards[1], cards[0]]);
    expect(reordered?.map((service) => service.id)).toEqual([
      claudeMax.id,
      codexPro.id,
      codexPlus.id,
      relay.id,
    ]);
  });

  it("borrows window estimates only when a package has a shared plan_type", () => {
    const codexPro = subService("service_codex_pro", "Codex Pro");
    const codexPlus = subService("service_codex_plus", "Codex Plus");
    const claudeA = subService(
      "service_claude_a",
      "Claude A",
      "claude_subscription",
    );
    const claudeB = subService(
      "service_claude_b",
      "Claude B",
      "claude_subscription",
    );

    const cards = packageCards(
      [codexPro, codexPlus, claudeA, claudeB],
      [
        {
          id: "subscription:codex",
          kind: "subscription",
          provider: "openai_codex",
          // Mixed plans -> plan_type omitted -> never borrows across members.
          service_ids: [codexPro.id, codexPlus.id],
          strategy: "auto",
        },
        {
          id: "subscription:claude",
          kind: "subscription",
          provider: "claude_code",
          // All members share max_20x -> plan_type present -> borrows estimates.
          plan_type: "max_20x",
          service_ids: [claudeA.id, claudeB.id],
          strategy: "auto",
        },
      ],
    );

    const totals = memberWindowTotals(cards, [
      {
        service_id: codexPro.id,
        windows: [{ kind: "primary", total_usd: "200.00" }],
      },
      {
        service_id: claudeA.id,
        windows: [{ kind: "primary", total_usd: "100.00" }],
      },
    ]);

    expect(totals[codexPro.id]).toEqual({ primary: 200 });
    expect(totals[codexPlus.id]).toEqual({});
    expect(totals[claudeA.id]).toEqual({ primary: 100 });
    expect(totals[claudeB.id]).toEqual({ primary: 100 });
  });

  it("computes bindingQuota with rolled-over windows and limit flags", () => {
    const past = new Date(now - 60_000).toISOString();
    const future = new Date(now + 3_600_000).toISOString();

    expect(
      bindingQuota(
        {
          service_id: "service_codex_pro",
          fetched_at: new Date(now - 120_000).toISOString(),
          limit_reached: true,
          primary: { used_percent: 100, reset_at: past },
          secondary: { used_percent: 40, reset_at: future },
        },
        now,
      ),
    ).toEqual({
      remaining: 60,
      resetAt: Date.parse(future),
      window: "secondary",
      exhausted: false,
    });
  });

  it("detects mixed-plan packages and formats distinct member plan labels", () => {
    const codexPro = subService("service_codex_pro", "Codex Pro");
    const codexPlus = subService("service_codex_plus", "Codex Plus");
    const codexTeam = subService("service_codex_team", "Codex Team");
    const pkg: ServicePackage = {
      id: "subscription:codex",
      kind: "subscription",
      provider: "openai_codex",
      service_ids: [codexPro.id, codexPlus.id, codexTeam.id],
      strategy: "auto",
    };

    const mixedUsage = {
      [codexPro.id]: {
        status: "ready" as const,
        usage: {
          service_id: codexPro.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "pro",
        },
      },
      [codexPlus.id]: {
        status: "ready" as const,
        usage: {
          service_id: codexPlus.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "plus",
        },
      },
      [codexTeam.id]: {
        status: "ready" as const,
        usage: {
          service_id: codexTeam.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "team",
        },
      },
    };
    expect(isMixedPlanPackage(pkg, mixedUsage)).toBe(true);
    expect(
      packageMemberPlans([codexPro, codexPlus, codexTeam], mixedUsage),
    ).toEqual(["Pro", "Plus", "Team"]);

    // Case-insensitive duplicates collapse into one plan -> not mixed.
    const samePlanUsage = {
      [codexPro.id]: {
        status: "ready" as const,
        usage: {
          service_id: codexPro.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "Plus",
        },
      },
      [codexPlus.id]: {
        status: "ready" as const,
        usage: {
          service_id: codexPlus.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: " plus ",
        },
      },
    };
    expect(
      isMixedPlanPackage(
        { ...pkg, service_ids: [codexPro.id, codexPlus.id] },
        samePlanUsage,
      ),
    ).toBe(false);
  });

  it("generates clean unique cloned subscription account names and detects unavailable accounts", () => {
    const first = subService("service_codex_1", "Codex");
    const second = subService("service_codex_2", "Codex #2");
    expect(nextSubscriptionAccountName("codex_subscription", [first])).toBe(
      "Codex #2",
    );
    expect(
      nextSubscriptionAccountName("codex_subscription", [first, second]),
    ).toBe("Codex #3");
    expect(
      nextSubscriptionAccountName("codex_subscription", [
        first,
        subService("service_codex_3", "Codex #3"),
      ]),
    ).toBe("Codex #4");

    const nowDate = new Date(now);
    expect(isAccountUnavailableForRouting(first, undefined, nowDate)).toBe(
      false,
    );
    expect(
      isAccountUnavailableForRouting(
        { ...first, enabled: false },
        undefined,
        nowDate,
      ),
    ).toBe(true);
    expect(
      isAccountUnavailableForRouting(
        first,
        {
          status: "ready",
          usage: {
            service_id: first.id,
            fetched_at: "2026-10-01T12:00:00Z",
            limit_reached: true,
            primary: {
              used_percent: 100,
              reset_at: new Date(now + 3_600_000).toISOString(),
            },
          },
        },
        nowDate,
      ),
    ).toBe(true);
  });

  it("resolves effectivePreferredServiceId consistently with Core fallback semantics", () => {
    const first = subService("service_codex_1", "Codex A");
    const second = subService("service_codex_2", "Codex B");
    const basePkg: ServicePackage = {
      id: "subscription:codex",
      kind: "subscription",
      provider: "openai_codex",
      service_ids: [first.id, second.id],
      strategy: "preferred",
    };

    // Unset preferred_service_id falls back to first member in routing order.
    expect(
      effectivePreferredServiceId({ pkg: basePkg, services: [first, second] }),
    ).toBe(first.id);

    // Explicit member preferred_service_id wins.
    expect(
      effectivePreferredServiceId({
        pkg: { ...basePkg, preferred_service_id: second.id },
        services: [first, second],
      }),
    ).toBe(second.id);

    // Stale/removed preferred_service_id falls back to first member.
    expect(
      effectivePreferredServiceId({
        pkg: { ...basePkg, preferred_service_id: "service_deleted" },
        services: [first, second],
      }),
    ).toBe(first.id);

    // Non-preferred strategies return undefined even if preferred_service_id is stored.
    expect(
      effectivePreferredServiceId({
        pkg: {
          ...basePkg,
          strategy: "auto",
          preferred_service_id: second.id,
        },
        services: [first, second],
      }),
    ).toBeUndefined();
  });
});
