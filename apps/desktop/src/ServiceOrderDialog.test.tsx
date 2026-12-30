// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ServicePackage } from "./bridge";
import { applyLocale } from "./i18n";
import { settleClosedLayer } from "./lib/test-layer-settle";
import type { Service } from "./service-model";
import { packageCards } from "./service-package-model";
import {
  ServiceOrderDialog,
  ServiceOrderSummaryBar,
} from "./ServiceOrderDialog";

const now = new Date("2026-12-30T10:00:00Z");

const relayA: Service = {
  id: "service_relay_a",
  name: "New API 中转",
  kind: "openai",
  enabled: true,
  models: ["gpt-5.4", "claude-sonnet-4-6"],
  capabilities: [],
  http: {
    base_url: "https://relay.example.test/v1",
    auth: { scheme: "bearer" },
    key_strategy: "round_robin",
    keys: [
      { id: "k1", label: "Key 1", enabled: true },
      { id: "k2", label: "Key 2", enabled: true },
    ],
  },
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const codexWork: Service = {
  id: "service_codex_work",
  name: "Codex Work",
  kind: "codex_subscription",
  enabled: true,
  models: ["gpt-5.4"],
  capabilities: [],
  subscription: { provider: "openai_codex", status: "connected" },
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const codexPersonal: Service = {
  id: "service_codex_personal",
  name: "Codex Personal",
  kind: "codex_subscription",
  enabled: true,
  models: ["gpt-5.4"],
  capabilities: [],
  subscription: { provider: "openai_codex", status: "connected" },
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const claudeMax: Service = {
  id: "service_claude_max",
  name: "Claude Max",
  kind: "claude_subscription",
  enabled: true,
  models: ["claude-sonnet-4-6"],
  capabilities: [],
  subscription: { provider: "claude_code", status: "connected" },
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const disabledRelay: Service = {
  id: "service_relay_disabled",
  name: "OpenAI 官方兜底",
  kind: "openai",
  enabled: false,
  models: ["gpt-5.4"],
  capabilities: [],
  http: {
    base_url: "https://api.openai.com/v1",
    auth: { scheme: "bearer" },
  },
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const packages: ServicePackage[] = [
  {
    id: "service:service_relay_a",
    kind: "service",
    service_ids: [relayA.id],
    strategy: "auto",
  },
  {
    id: "subscription:codex",
    kind: "subscription",
    provider: "openai_codex",
    service_ids: [codexWork.id, codexPersonal.id],
    strategy: "preferred",
    preferred_service_id: codexWork.id,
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
    id: "service:service_relay_disabled",
    kind: "service",
    service_ids: [disabledRelay.id],
    strategy: "auto",
  },
];

const cards = packageCards(
  [relayA, codexWork, codexPersonal, claudeMax, disabledRelay],
  packages,
);

function rows(): HTMLElement[] {
  return [
    ...document.querySelectorAll<HTMLElement>(
      '[data-testid="service-order-row"]',
    ),
  ];
}

function rowSummary() {
  return rows().map((row) => ({
    id: row.dataset.orderRowId,
    rank: row.querySelector('[data-testid="service-order-rank"]')?.textContent,
    highlighted: row.dataset.highlighted === "true",
  }));
}

describe("ServiceOrderDialog and ServiceOrderSummaryBar", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(async () => {
    await applyLocale("zh-CN");
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
    await settleClosedLayer();
    vi.restoreAllMocks();
  });

  it("renders mixed packages in global order, highlights focused card, and saves reordered services", async () => {
    const onSave = vi.fn().mockResolvedValue(true);
    const onOpenChange = vi.fn();

    await act(async () =>
      root.render(
        <ServiceOrderDialog
          cards={cards}
          error={null}
          initialFocusId="subscription:codex"
          now={now}
          onOpenChange={onOpenChange}
          onReload={vi.fn()}
          onSave={onSave}
          open
          ready
          saving={false}
        />,
      ),
    );

    expect(rowSummary()).toEqual([
      { id: "service:service_relay_a", rank: "#1", highlighted: false },
      { id: "subscription:codex", rank: "#2", highlighted: true },
      { id: "subscription:claude", rank: "#3", highlighted: false },
      { id: "service:service_relay_disabled", rank: "#4", highlighted: false },
    ]);

    const codexRow = rows()[1];
    expect(codexRow.textContent).toContain("Codex");
    expect(codexRow.textContent).toContain("订阅");
    expect(codexRow.textContent).toContain("2 个账户");
    expect(codexRow.textContent).toContain("首选 Codex Work");
    expect(rows()[3].textContent).toContain("已停用");

    const saveButton = document.querySelector<HTMLButtonElement>(
      '[data-testid="service-order-save"]',
    )!;
    expect(saveButton.disabled).toBe(true);

    // Move Codex to top (ahead of New API relay).
    await act(async () => {
      codexRow
        .querySelector<HTMLButtonElement>('[data-testid="service-order-top"]')!
        .click();
    });

    expect(rowSummary().map((item) => [item.id, item.rank])).toEqual([
      ["subscription:codex", "#1"],
      ["service:service_relay_a", "#2"],
      ["subscription:claude", "#3"],
      ["service:service_relay_disabled", "#4"],
    ]);
    expect(saveButton.disabled).toBe(false);

    await act(async () => saveButton.click());

    // Multi-account Codex members stay grouped together at the front.
    expect(onSave).toHaveBeenCalledExactlyOnceWith([
      codexWork,
      codexPersonal,
      relayA,
      claudeMax,
      disabledRelay,
    ]);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("supports Subscriptions-first and Relays-first quick presets", async () => {
    const onSave = vi.fn().mockResolvedValue(true);

    await act(async () =>
      root.render(
        <ServiceOrderDialog
          cards={cards}
          error={null}
          now={now}
          onOpenChange={vi.fn()}
          onReload={vi.fn()}
          onSave={onSave}
          open
          ready
          saving={false}
        />,
      ),
    );

    const subsFirst = document.querySelector<HTMLButtonElement>(
      '[data-testid="service-order-subscriptions-first"]',
    )!;
    const relaysFirst = document.querySelector<HTMLButtonElement>(
      '[data-testid="service-order-relays-first"]',
    )!;
    expect(subsFirst.disabled).toBe(false);
    expect(relaysFirst.disabled).toBe(false);

    await act(async () => subsFirst.click());
    expect(rows().map((row) => row.dataset.orderRowId)).toEqual([
      "subscription:codex",
      "subscription:claude",
      "service:service_relay_a",
      "service:service_relay_disabled",
    ]);
    expect(subsFirst.disabled).toBe(true);
    expect(relaysFirst.disabled).toBe(false);

    await act(async () => relaysFirst.click());
    expect(rows().map((row) => row.dataset.orderRowId)).toEqual([
      "service:service_relay_a",
      "service:service_relay_disabled",
      "subscription:codex",
      "subscription:claude",
    ]);
    expect(relaysFirst.disabled).toBe(true);
  });

  it("filters by model while preserving real global ranks and unrelated slots", async () => {
    const onSave = vi.fn().mockResolvedValue(true);

    await act(async () =>
      root.render(
        <ServiceOrderDialog
          cards={cards}
          error={null}
          now={now}
          onOpenChange={vi.fn()}
          onReload={vi.fn()}
          onSave={onSave}
          open
          ready
          saving={false}
        />,
      ),
    );

    const trigger = document.querySelector<HTMLButtonElement>(
      '[data-testid="service-order-model-filter"]',
    )!;
    await act(async () => {
      trigger.dispatchEvent(
        new PointerEvent("pointerdown", { bubbles: true, button: 0 }),
      );
      trigger.click();
    });
    const option = [
      ...document.querySelectorAll<HTMLElement>('[role="option"]'),
    ].find((item) => item.textContent?.includes("gpt-5.4"))!;
    await act(async () => option.click());
    await settleClosedLayer();

    expect(
      document.querySelector('[data-testid="service-order-filter-banner"]')
        ?.textContent,
    ).toContain("gpt-5.4");

    // Claude (#3) does not serve gpt-5.4 and is hidden; disabledRelay keeps rank #4.
    expect(rowSummary().map((item) => [item.id, item.rank])).toEqual([
      ["service:service_relay_a", "#1"],
      ["subscription:codex", "#2"],
      ["service:service_relay_disabled", "#4"],
    ]);

    // Move disabledRelay (#4) up above Codex (#2) -> swaps slots #2 and #4 while Claude stays #3.
    await act(async () => {
      rows()[2]
        .querySelector<HTMLButtonElement>('[data-testid="service-order-up"]')!
        .click();
    });

    expect(rowSummary().map((item) => [item.id, item.rank])).toEqual([
      ["service:service_relay_a", "#1"],
      ["service:service_relay_disabled", "#2"],
      ["subscription:codex", "#4"],
    ]);

    await act(async () => {
      document
        .querySelector<HTMLButtonElement>('[data-testid="service-order-save"]')!
        .click();
    });

    expect(onSave).toHaveBeenCalledExactlyOnceWith([
      relayA,
      disabledRelay,
      claudeMax,
      codexWork,
      codexPersonal,
    ]);
  });

  it("keeps the dialog open on save failure and resets local draft on reload", async () => {
    const onSave = vi.fn().mockResolvedValue(false);
    const onOpenChange = vi.fn();
    const onReload = vi.fn();

    await act(async () =>
      root.render(
        <ServiceOrderDialog
          cards={cards}
          error={null}
          now={now}
          onOpenChange={onOpenChange}
          onReload={onReload}
          onSave={onSave}
          open
          ready
          saving={false}
        />,
      ),
    );

    await act(async () => {
      rows()[1]
        .querySelector<HTMLButtonElement>('[data-testid="service-order-top"]')!
        .click();
    });
    await act(async () => {
      document
        .querySelector<HTMLButtonElement>('[data-testid="service-order-save"]')!
        .click();
    });

    expect(onSave).toHaveBeenCalledOnce();
    expect(onOpenChange).not.toHaveBeenCalled();

    // Parent passes conflict error back in.
    await act(async () =>
      root.render(
        <ServiceOrderDialog
          cards={cards}
          error="412 service order changed"
          now={now}
          onOpenChange={onOpenChange}
          onReload={onReload}
          onSave={onSave}
          open
          ready
          saving={false}
        />,
      ),
    );
    expect(
      document.querySelector('[data-testid="service-order-dialog"]')
        ?.textContent,
    ).toContain("412 service order changed");

    const retryButton = [
      ...document.querySelectorAll<HTMLButtonElement>(
        '[data-testid="service-order-dialog"] button',
      ),
    ].find((button) => button.textContent === "重试")!;
    await act(async () => retryButton.click());

    expect(onReload).toHaveBeenCalledOnce();
    // Local draft reset back to server cards order.
    expect(rows().map((row) => row.dataset.orderRowId)).toEqual(
      cards.map((card) => card.id),
    );
  });

  it("renders Routing summary bar with merged priority chain and edit trigger", async () => {
    const onEdit = vi.fn();
    await act(async () =>
      root.render(
        <ServiceOrderSummaryBar
          cards={cards}
          disabled={false}
          error={null}
          loading={false}
          onEdit={onEdit}
          onReload={vi.fn()}
        />,
      ),
    );

    const chips = [
      ...container.querySelectorAll<HTMLElement>(
        '[data-testid="routing-service-order-chip"]',
      ),
    ];
    // Enabled cards shown first (#1 New API, #2 Codex, #3 Claude Max) + total 4 note.
    expect(chips.map((chip) => chip.textContent)).toEqual([
      "#1New API 中转中转 / API",
      "#2Codex订阅",
      "#3Claude Max订阅",
    ]);
    expect(container.textContent).toContain("共 4 项");

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="routing-service-order-edit"]',
        )!
        .click();
    });
    expect(onEdit).toHaveBeenCalledOnce();
  });
});
