// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ServicePackage } from "./bridge";
import { applyQuotaDisplayMode } from "./quota-display";
import type { UsageEntry } from "./service-package-model";
import type { Service } from "./service-model";
import { SubscriptionAccountsView } from "./SubscriptionAccountsView";

const now = new Date("2026-10-01T12:00:00.000Z");

const codexPro: Service = {
  id: "service_codex_pro",
  name: "Codex Work",
  kind: "codex_subscription",
  enabled: true,
  models: ["gpt-5"],
  capabilities: [],
  subscription: {
    provider: "openai_codex",
    status: "connected",
    account_hint: "work-codex",
  },
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const codexPlus: Service = {
  id: "service_codex_plus",
  name: "Codex Personal",
  kind: "codex_subscription",
  enabled: true,
  models: ["gpt-5"],
  capabilities: [],
  subscription: {
    provider: "openai_codex",
    status: "connected",
    account_hint: "personal-codex",
  },
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const claudeNeedsAuth: Service = {
  id: "service_claude_1",
  name: "Claude Max",
  kind: "claude_subscription",
  enabled: true,
  models: ["claude-sonnet-4-5"],
  capabilities: [],
  subscription: {
    provider: "claude_code",
    status: "needs_reauth",
    mode: "official",
    account_hint: "max-claude",
  },
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const relay: Service = {
  id: "service_relay",
  name: "Relay API",
  kind: "openai",
  enabled: true,
  models: ["gpt-5"],
  capabilities: [],
  http: {
    base_url: "https://relay.example.test",
    auth: { scheme: "bearer" },
    credential_ref: "local://service/service_relay",
  },
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const mixedCodexPkg: ServicePackage = {
  id: "subscription:codex",
  kind: "subscription",
  provider: "openai_codex",
  service_ids: [codexPro.id, codexPlus.id],
  strategy: "preferred",
  preferred_service_id: codexPlus.id,
};

const claudePkg: ServicePackage = {
  id: "subscription:claude",
  kind: "subscription",
  provider: "claude_code",
  plan_type: "max_20x",
  service_ids: [claudeNeedsAuth.id],
  strategy: "auto",
};

const sampleUsage: Record<string, UsageEntry> = {
  [codexPro.id]: {
    status: "ready",
    usage: {
      service_id: codexPro.id,
      fetched_at: now.toISOString(),
      plan_type: "pro",
      limit_reached: false,
      primary: {
        used_percent: 30,
        limit_window_seconds: 18_000,
        reset_at: new Date(now.getTime() + 3 * 3_600_000).toISOString(),
      },
      secondary: {
        used_percent: 15,
        limit_window_seconds: 604_800,
        reset_at: new Date(now.getTime() + 72 * 3_600_000).toISOString(),
      },
    },
  },
  [codexPlus.id]: {
    status: "ready",
    usage: {
      service_id: codexPlus.id,
      fetched_at: now.toISOString(),
      plan_type: "plus",
      limit_reached: true,
      primary: {
        used_percent: 100,
        limit_window_seconds: 18_000,
        reset_at: new Date(now.getTime() + 2 * 3_600_000).toISOString(),
      },
      secondary: {
        used_percent: 50,
        limit_window_seconds: 604_800,
        reset_at: new Date(now.getTime() + 96 * 3_600_000).toISOString(),
      },
    },
  },
};

function makeProps(
  overrides: Partial<Parameters<typeof SubscriptionAccountsView>[0]> = {},
): Parameters<typeof SubscriptionAccountsView>[0] {
  return {
    services: [codexPro, codexPlus, claudeNeedsAuth, relay],
    packages: [mixedCodexPkg, claudePkg],
    usage: sampleUsage,
    estimates: [],
    ready: true,
    busy: false,
    actingID: null,
    refreshing: new Set(),
    now,
    error: null,
    packagesError: null,
    onReloadPackages: vi.fn(),
    strategy: {
      savingID: null,
      error: null,
      onChange: vi.fn(),
      onSetPreferred: vi.fn(),
    },
    actions: {
      menu: () => null,
      risk: () => null,
      edit: vi.fn(),
      reset: vi.fn(),
      test: vi.fn(),
      toggle: vi.fn(),
      login: vi.fn(),
      retryUsage: vi.fn(),
    },
    onAddAccount: vi.fn(),
    onAddSubscription: vi.fn(),
    onRefresh: vi.fn(),
    onBack: vi.fn(),
    ...overrides,
  };
}

describe("SubscriptionAccountsView", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    applyQuotaDisplayMode("remaining");
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    applyQuotaDisplayMode("remaining");
    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  it("groups accounts by provider, renders dual 5h/7d bars, failover status, and inline sign-in", async () => {
    const props = makeProps();
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    const groups = [
      ...container.querySelectorAll<HTMLElement>(
        '[data-testid="subscription-accounts-group"]',
      ),
    ];
    expect(groups.map((g) => g.dataset.packageId)).toEqual([
      "subscription:codex",
      "subscription:claude",
    ]);
    // Mixed-plan Codex group shows provider brand + plan summary.
    expect(groups[0].textContent).toContain("Codex");
    expect(groups[0].textContent).toContain("Pro / Plus");

    // Preferred account Codex Personal is exhausted -> shows failover badge.
    const plusRow = container.querySelector<HTMLElement>(
      `[data-testid="package-account"][data-service-id="${codexPlus.id}"]`,
    )!;
    expect(
      plusRow.querySelector('[data-testid="package-preferred-failover"]'),
    ).not.toBeNull();

    // Respects quota display mode ("remaining" -> 70% / 85%, then "used" -> 30% / 15%).
    const proRow = container.querySelector<HTMLElement>(
      `[data-testid="package-account"][data-service-id="${codexPro.id}"]`,
    )!;
    expect(
      proRow
        .querySelector(
          '[data-testid="account-quota-window"][data-window="primary"] [data-slot="quota-bar"]',
        )
        ?.getAttribute("aria-label"),
    ).toBe("5 小时 剩 70%");
    expect(
      proRow
        .querySelector(
          '[data-testid="account-quota-window"][data-window="secondary"] [data-slot="quota-bar"]',
        )
        ?.getAttribute("aria-label"),
    ).toBe("每周 剩 85%");

    await act(async () => {
      applyQuotaDisplayMode("used");
    });
    expect(
      proRow
        .querySelector(
          '[data-testid="account-quota-window"][data-window="primary"] [data-slot="quota-bar"]',
        )
        ?.getAttribute("aria-label"),
    ).toBe("5 小时 已用 30%");
    expect(
      proRow
        .querySelector(
          '[data-testid="account-quota-window"][data-window="secondary"] [data-slot="quota-bar"]',
        )
        ?.getAttribute("aria-label"),
    ).toBe("每周 已用 15%");

    // Needs-reauth Claude account shows inline sign-in action.
    const signInBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="account-sign-in"]',
    )!;
    await act(async () => signInBtn.click());
    expect(props.actions.login).toHaveBeenCalledWith(claudeNeedsAuth);

    // Primary "+ 添加账号" on "全部" tab opens the provider picker.
    const primaryAdd = container.querySelector<HTMLButtonElement>(
      '[data-testid="subscription-accounts-add"]',
    )!;
    await act(async () => primaryAdd.click());
    expect(props.onAddSubscription).toHaveBeenCalledTimes(1);
    expect(props.onAddAccount).not.toHaveBeenCalled();
  });

  it("preselects a provider via initialPackageId, wires primary add to direct clone, and supports search + strategy", async () => {
    const props = makeProps({ initialPackageId: "subscription:codex" });
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    // Flat list for Codex only (no provider group cards).
    expect(
      container.querySelectorAll('[data-testid="subscription-accounts-group"]')
        .length,
    ).toBe(0);
    expect(
      container.querySelectorAll('[data-testid="package-account"]').length,
    ).toBe(2);

    // Summary strip reports 2 accounts (1 available, 1 limited/attention) + preferred routing summary.
    const summary = container.querySelector(
      '[data-testid="subscription-accounts-summary"]',
    )!;
    expect(summary.textContent).toContain("共 2 个账号");
    expect(summary.textContent).toContain("1 可用");
    expect(summary.textContent).toContain("1 限额或异常");
    expect(summary.textContent).toContain("首选优先 · Codex Personal");

    // Primary "+ 添加账号" while focused on Codex clones Codex directly.
    const primaryAdd = container.querySelector<HTMLButtonElement>(
      '[data-testid="subscription-accounts-add"]',
    )!;
    await act(async () => primaryAdd.click());
    expect(props.onAddAccount).toHaveBeenCalledWith(codexPro);
    expect(props.onAddSubscription).not.toHaveBeenCalled();

    // Switching strategy calls strategy.onChange.
    const mostLeft = [
      ...container.querySelectorAll<HTMLButtonElement>('[role="radio"]'),
    ].find((btn) => btn.textContent === "额度剩余最多优先")!;
    await act(async () => mostLeft.click());
    expect(props.strategy.onChange).toHaveBeenCalledWith(
      "subscription:codex",
      "most_remaining",
    );

    // Clicking "设为首选" on Codex Work pins it atomically.
    const pinWork = container.querySelector<HTMLButtonElement>(
      `[data-service-id="${codexPro.id}"] [data-testid="package-set-preferred"]`,
    )!;
    await act(async () => pinWork.click());
    expect(props.strategy.onSetPreferred).toHaveBeenCalledWith(
      "subscription:codex",
      codexPro.id,
      "preferred",
    );

    // Non-matching search shows empty search state with clear button.
    const search = container.querySelector<HTMLInputElement>(
      'input[aria-label="搜索订阅账号"]',
    )!;
    const setter = Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!;
    await act(async () => {
      setter.call(search, "no-match-xyz");
      search.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(
      container.querySelectorAll('[data-testid="package-account"]').length,
    ).toBe(0);
    const clearBtn = [
      ...container.querySelectorAll<HTMLButtonElement>("button"),
    ].find((btn) => btn.textContent === "清除筛选")!;
    await act(async () => clearBtn.click());
    expect(
      container.querySelectorAll('[data-testid="package-account"]').length,
    ).toBe(2);
  });

  it("renders empty state when there are no subscription accounts", async () => {
    const props = makeProps({ services: [relay], packages: [] });
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    expect(container.textContent).toContain("还没有订阅账号");
    const addSub = [
      ...container.querySelectorAll<HTMLButtonElement>("button"),
    ].find((btn) => btn.textContent?.includes("登录订阅账户"))!;
    await act(async () => addSub.click());
    expect(props.onAddSubscription).toHaveBeenCalledTimes(1);
  });

  it("shows loading state while busy with no accounts loaded yet", async () => {
    const props = makeProps({ services: [], packages: [], busy: true });
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    expect(container.textContent).toContain("正在加载 API 提供商");
    expect(container.textContent).not.toContain("还没有订阅账号");
  });

  it("highlights the fallback first account when preferred strategy omits preferred_service_id", async () => {
    const fallbackPkg: ServicePackage = {
      id: "subscription:codex",
      kind: "subscription",
      provider: "openai_codex",
      service_ids: [codexPro.id, codexPlus.id],
      strategy: "preferred",
    };
    const props = makeProps({
      packages: [fallbackPkg, claudePkg],
      initialPackageId: "subscription:codex",
    });
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    const summary = container.querySelector(
      '[data-testid="subscription-accounts-summary"]',
    )!;
    expect(summary.textContent).toContain("首选优先 · Codex Work");

    const proRow = container.querySelector<HTMLElement>(
      `[data-service-id="${codexPro.id}"]`,
    )!;
    expect(proRow.getAttribute("data-preferred")).toBe("true");
    expect(
      proRow.querySelector('[data-testid="package-preferred-badge"]'),
    ).not.toBeNull();
    expect(
      proRow
        .querySelector('[data-testid="package-set-preferred"]')
        ?.getAttribute("aria-pressed"),
    ).toBe("true");
  });

  it("ignores stale pre-logout usage dot tone and estimate on disconnected accounts", async () => {
    const disconnectedCodex: Service = {
      ...codexPlus,
      id: "service_codex_disconnected",
      name: "Codex Signed Out",
      subscription: {
        provider: "openai_codex",
        status: "disconnected",
      },
    };
    const props = makeProps({
      services: [disconnectedCodex],
      packages: [
        {
          id: "subscription:codex",
          kind: "subscription",
          provider: "openai_codex",
          service_ids: [disconnectedCodex.id],
          strategy: "auto",
        },
      ],
      usage: {
        [disconnectedCodex.id]: {
          status: "ready",
          usage: {
            service_id: disconnectedCodex.id,
            fetched_at: "2026-12-20T11:55:00Z",
            plan_type: "plus",
            limit_reached: true,
            primary: {
              used_percent: 100,
              reset_at: "2026-12-20T14:00:00Z",
              limit_window_seconds: 18_000,
            },
          },
        },
      },
      estimates: [
        {
          service_id: disconnectedCodex.id,
          windows: [{ kind: "primary", total_usd: "20" }],
        },
      ],
    });
    await act(async () => {
      root.render(<SubscriptionAccountsView {...props} />);
    });

    const row = container.querySelector<HTMLElement>(
      `[data-service-id="${disconnectedCodex.id}"]`,
    )!;
    expect(
      row.querySelector("span[data-tone]")?.getAttribute("data-tone"),
    ).toBe("pending");
    expect(row.querySelector('[data-testid="quota-estimate"]')).toBeNull();
  });
});
