import { describe, expect, it } from "vitest";

import type { ServicePackage } from "./bridge";
import type { Service } from "./service-model";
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
} from "./service-order-model";
import { packageCards } from "./service-package-model";

const now = new Date("2026-12-30T10:00:00Z");

function makeSub(
  id: string,
  name: string,
  overrides: Partial<Service> = {},
): Service {
  return {
    id,
    name,
    kind: "codex_subscription",
    enabled: true,
    models: ["gpt-5.4"],
    capabilities: [],
    subscription: {
      provider: "openai_codex",
      status: "connected",
    },
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    ...overrides,
  };
}

function makeHTTP(
  id: string,
  name: string,
  overrides: Partial<Service> = {},
): Service {
  return {
    id,
    name,
    kind: "openai",
    enabled: true,
    models: ["gpt-5.4"],
    capabilities: [],
    http: {
      base_url: "https://api.example.test/v1",
      auth: { scheme: "bearer" },
      credential_ref: `local://service/${id}`,
    },
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    ...overrides,
  };
}

describe("service-order-model", () => {
  const relayA = makeHTTP("svc_relay_a", "New API", {
    models: ["gpt-5.4", "claude-sonnet-4-6"],
    model_redirects: [
      { from: "sonnet-fast", to: "claude-sonnet-4-6", enabled: true },
      { from: "disabled-alias", to: "gpt-5.4", enabled: false },
      { from: "claude-*", to: "claude-sonnet-4-6", enabled: true },
      { from: "dangling-alias", to: "missing-model", enabled: true },
    ],
  });
  const codexA = makeSub("svc_codex_a", "Codex Work", {
    models: ["gpt-5.4", "gpt-5.3-codex"],
  });
  const codexB = makeSub("svc_codex_b", "Codex Personal", {
    models: ["gpt-5.4"],
  });
  const kimi = makeHTTP("svc_kimi", "Kimi Coding", {
    kind: "kimi_coding",
    models: ["kimi-k2.5"],
  });
  const relayB = makeHTTP("svc_relay_b", "Backup Relay", {
    enabled: false,
    models: ["gpt-5.4"],
  });

  const packages: ServicePackage[] = [
    {
      id: "service:svc_relay_a",
      kind: "service",
      service_ids: [relayA.id],
      strategy: "auto",
    },
    {
      id: "subscription:codex",
      kind: "subscription",
      provider: "openai_codex",
      service_ids: [codexA.id, codexB.id],
      strategy: "preferred",
      preferred_service_id: codexA.id,
    },
    {
      id: "service:svc_kimi",
      kind: "service",
      service_ids: [kimi.id],
      strategy: "auto",
    },
    {
      id: "service:svc_relay_b",
      kind: "service",
      service_ids: [relayB.id],
      strategy: "auto",
    },
  ];

  const cards = packageCards([relayA, codexA, codexB, kimi, relayB], packages);

  it("detects cross-section interleaving and assigns 1-based global ranks", () => {
    expect(hasCrossSectionInterleaving(cards)).toBe(true);
    expect([...packageOrderRankMap(cards).entries()]).toEqual([
      ["service:svc_relay_a", 1],
      ["subscription:codex", 2],
      ["service:svc_kimi", 3],
      ["service:svc_relay_b", 4],
    ]);

    const subsFirst = partitionCardsBySection(cards, "subscription");
    expect(subsFirst.map((card) => card.id)).toEqual([
      "subscription:codex",
      "service:svc_kimi",
      "service:svc_relay_a",
      "service:svc_relay_b",
    ]);
    expect(hasCrossSectionInterleaving(subsFirst)).toBe(false);

    const relaysFirst = partitionCardsBySection(cards, "relay");
    expect(relaysFirst.map((card) => card.id)).toEqual([
      "service:svc_relay_a",
      "service:svc_relay_b",
      "subscription:codex",
      "service:svc_kimi",
    ]);
    expect(hasCrossSectionInterleaving(relaysFirst)).toBe(true);
  });

  it("classifies subscriptions, coding plans, and relays accurately", () => {
    expect(cards.map((card) => cardCategory(card))).toEqual([
      "relay",
      "subscription",
      "coding_plan",
      "relay",
    ]);
  });

  it("formats package titles cleanly even without live usage", () => {
    expect(packageOrderTitle(cards[0])).toBe("New API");
    // Multi-account with no shared plan_type falls back to brand only.
    expect(packageOrderTitle(cards[1])).toBe("Codex");
    // Multi-account with shared plan_type on pkg includes plan.
    expect(
      packageOrderTitle({
        ...cards[1],
        pkg: { ...cards[1].pkg!, plan_type: "plus" },
      }),
    ).toBe("Codex Plus");
    // Multi-account with live usage sharing one plan uses that plan.
    expect(
      packageOrderTitle(cards[1], {
        [codexA.id]: {
          status: "ready",
          usage: {
            service_id: codexA.id,
            fetched_at: "2026-12-30T10:00:00Z",
            plan_type: "pro",
          },
        },
        [codexB.id]: {
          status: "ready",
          usage: {
            service_id: codexB.id,
            fetched_at: "2026-12-30T10:00:00Z",
            plan_type: "pro",
          },
        },
      }),
    ).toBe("Codex Pro");
    // Mixed plans stay brand only.
    expect(
      packageOrderTitle(cards[1], {
        [codexA.id]: {
          status: "ready",
          usage: {
            service_id: codexA.id,
            fetched_at: "2026-12-30T10:00:00Z",
            plan_type: "pro",
          },
        },
        [codexB.id]: {
          status: "ready",
          usage: {
            service_id: codexB.id,
            fetched_at: "2026-12-30T10:00:00Z",
            plan_type: "plus",
          },
        },
      }),
    ).toBe("Codex");
  });

  it("collects listed models and valid non-wildcard redirect aliases", () => {
    expect(cardServedModels(cards[0])).toEqual([
      "claude-sonnet-4-6",
      "gpt-5.4",
      "sonnet-fast",
    ]);
    expect(cardServesModel(cards[0], "sonnet-fast")).toBe(true);
    expect(cardServesModel(cards[0], "disabled-alias")).toBe(false);
    expect(cardServesModel(cards[0], "dangling-alias")).toBe(false);
    expect(allCardModels(cards)).toEqual([
      "claude-sonnet-4-6",
      "gpt-5.3-codex",
      "gpt-5.4",
      "kimi-k2.5",
      "sonnet-fast",
    ]);
  });

  it("reorders visible filtered slices without disturbing unrelated slots", () => {
    // Filtered to gpt-5.4: relayA (#1), codex (#2), relayB (#4); kimi (#3) hidden.
    const visibleIds = [cards[0].id, cards[1].id, cards[3].id];
    const movedTop = moveCardByAction(cards, visibleIds, cards[3].id, "top");
    expect(movedTop.map((card) => card.id)).toEqual([
      "service:svc_relay_b",
      "service:svc_relay_a",
      "service:svc_kimi",
      "subscription:codex",
    ]);

    const movedUp = moveCardByAction(cards, visibleIds, cards[3].id, "up");
    expect(movedUp.map((card) => card.id)).toEqual([
      "service:svc_relay_a",
      "service:svc_relay_b",
      "service:svc_kimi",
      "subscription:codex",
    ]);

    const movedDown = moveCardByAction(cards, visibleIds, cards[0].id, "down");
    expect(movedDown.map((card) => card.id)).toEqual([
      "subscription:codex",
      "service:svc_relay_a",
      "service:svc_kimi",
      "service:svc_relay_b",
    ]);

    // Boundary actions are no-ops.
    expect(
      moveCardByAction(cards, visibleIds, cards[0].id, "top").map((c) => c.id),
    ).toEqual(cards.map((c) => c.id));
    expect(
      moveCardByAction(cards, visibleIds, cards[3].id, "down").map((c) => c.id),
    ).toEqual(cards.map((c) => c.id));

    const replaced = replaceVisibleCardSlots(cards, [
      cards[3],
      cards[1],
      cards[0],
    ]);
    expect(replaced.map((card) => card.id)).toEqual([
      "service:svc_relay_b",
      "subscription:codex",
      "service:svc_kimi",
      "service:svc_relay_a",
    ]);
  });

  it("reconciles local drafts when services are added or removed", () => {
    const reconciled = reconcileDraftCards(cards, [
      "service:svc_removed",
      "service:svc_kimi",
      "service:svc_relay_a",
    ]);
    expect(reconciled.map((card) => card.id)).toEqual([
      "service:svc_kimi",
      "service:svc_relay_a",
      "subscription:codex",
      "service:svc_relay_b",
    ]);
  });

  it("computes package routing availability across subscriptions and key pools", () => {
    expect(cardRoutingAvailability(cards[0], now)).toBe("available");
    expect(cardRoutingAvailability(cards[3], now)).toBe("disabled");

    const disconnectedCard = packageCards(
      [
        makeSub("svc_out", "Codex Out", {
          subscription: { provider: "openai_codex", status: "disconnected" },
        }),
      ],
      null,
    )[0];
    expect(cardRoutingAvailability(disconnectedCard, now)).toBe("disconnected");

    const pausedCard = packageCards(
      [
        makeSub("svc_risk", "Codex Risk", {
          subscription: {
            provider: "openai_codex",
            status: "connected",
            risk: {
              state: "suspended",
              code: "account_suspended",
              observed_at: "2026-12-30T09:00:00Z",
            },
          },
        }),
      ],
      null,
    )[0];
    expect(cardRoutingAvailability(pausedCard, now)).toBe("risk_paused");

    const blockedPoolCard = packageCards(
      [
        makeHTTP("svc_pool", "Pooled", {
          http: {
            base_url: "https://pool.example.test",
            auth: { scheme: "bearer" },
            keys: [
              {
                id: "k1",
                label: "K1",
                enabled: true,
                risk: {
                  state: "suspended",
                  code: "invalid_api_key",
                  observed_at: "2026-12-30T09:00:00Z",
                },
              },
              { id: "k2", label: "K2", enabled: false },
            ],
          },
        }),
      ],
      null,
    )[0];
    expect(cardRoutingAvailability(blockedPoolCard, now)).toBe("risk_paused");
  });

  it("builds Routing summary cards preferring enabled cards and falling back when all disabled", () => {
    expect(serviceOrderSummaryCards(cards, 2).map((card) => card.id)).toEqual([
      "service:svc_relay_a",
      "subscription:codex",
    ]);
    const allDisabled = cards.map((card) => ({
      ...card,
      services: card.services.map((service) => ({
        ...service,
        enabled: false,
      })),
    }));
    expect(
      serviceOrderSummaryCards(allDisabled, 2).map((card) => card.id),
    ).toEqual(["service:svc_relay_a", "subscription:codex"]);
  });
});
