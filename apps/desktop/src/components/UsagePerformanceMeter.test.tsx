// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { settleClosedLayer } from "@/lib/test-layer-settle";
import { UsagePerformanceMeter } from "./UsagePerformanceMeter";
import { performanceDetailWindows } from "../use-performance-details";
import { emptyUsageTotals, type UsageWindow } from "../usage-range";

const bridge = vi.hoisted(() => ({ getUsageSummary: vi.fn() }));
vi.mock("../bridge", () => bridge);
const performance = {
  cache_hit_rate: 0.25,
  output_tokens_per_second: 40,
  cache_samples: 2,
  speed_samples: 2,
};
const group = (id: string, rate: number) => ({
  id,
  ...emptyUsageTotals(),
  requests: 4,
  performance: { ...performance, cache_hit_rate: rate },
});

describe("performance detail popover", () => {
  let host: HTMLDivElement;
  let root: Root;
  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    bridge.getUsageSummary.mockReset();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  const render = async (kind: "service" | "token", id = "target_one") => {
    await act(async () =>
      root.render(
        <UsagePerformanceMeter
          performance={performance}
          status="ready"
          periodLabel="近 7 天"
          scopeDescription="所选对象的统计"
          ready
          target={{ kind, id, name: "Test target" }}
        />,
      ),
    );
  };
  const open = async () => {
    await act(async () =>
      host
        .querySelector<HTMLButtonElement>(
          'button[aria-label="查看 Test target 的缓存命中率与 TPS"]',
        )!
        .click(),
    );
  };

  it("loads today, seven and thirty days on demand for the selected provider", async () => {
    bridge.getUsageSummary.mockImplementation(async (window: UsageWindow) => ({
      by_service: [
        group("another_provider", 0.99),
        group(
          "target_one",
          window.preset === "1d" ? 0 : window.preset === "7d" ? 0.5 : 0.75,
        ),
      ],
      by_token: [],
    }));
    await render("service");
    expect(bridge.getUsageSummary).not.toHaveBeenCalled();
    // The values are the trigger; no separate period row or icon button.
    const triggers = host.querySelectorAll("button");
    expect(triggers).toHaveLength(1);
    expect(triggers[0].textContent).toContain("25.0%");
    expect(triggers[0].textContent).toContain("40.0 tok/s");
    await open();
    expect(bridge.getUsageSummary).toHaveBeenCalledTimes(3);
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(
      dialog.querySelector('[data-period="today"]')?.textContent,
    ).toContain("0.0%");
    expect(dialog.querySelector('[data-period="7d"]')?.textContent).toContain(
      "50.0%",
    );
    expect(dialog.querySelector('[data-period="30d"]')?.textContent).toContain(
      "75.0%",
    );
    expect(dialog.textContent).not.toContain("99.0%");
    expect(dialog.querySelector("details")?.open).toBe(false);
    expect(dialog.textContent).toContain("4 次成功请求");
    expect(dialog.textContent).toContain("2 个样本");
    const today = bridge.getUsageSummary.mock.calls[0][0] as UsageWindow;
    expect(new Date(today.from).getHours()).toBe(0);
  });

  it("uses token groups and keeps successful periods when one fails, with retry", async () => {
    bridge.getUsageSummary.mockImplementation(async (window: UsageWindow) => {
      if (window.preset === "7d") throw new Error("Unavailable");
      return {
        by_service: [group("target_one", 0.99)],
        by_token: window.preset === "30d" ? [] : [group("target_one", 0.2)],
      };
    });
    await render("token");
    await open();
    const dialog = () => document.querySelector('[role="dialog"]')!;
    expect(
      dialog().querySelector('[data-period="today"]')?.textContent,
    ).toContain("20.0%");
    expect(dialog().querySelector('[data-period="7d"]')?.textContent).toContain(
      "统计加载失败",
    );
    expect(
      dialog().querySelector('[data-period="30d"]')?.textContent,
    ).toContain("—");
    bridge.getUsageSummary.mockResolvedValue({
      by_token: [group("target_one", 0.4)],
      by_service: [],
    });
    await act(async () =>
      dialog()
        .querySelector<HTMLButtonElement>('button[aria-label="刷新"]')!
        .click(),
    );
    expect(dialog().querySelector('[data-period="7d"]')?.textContent).toContain(
      "40.0%",
    );
  });

  it("ignores late results after switching the target", async () => {
    const finish: Array<(value: unknown) => void> = [];
    bridge.getUsageSummary.mockImplementation(
      () => new Promise((resolve) => finish.push(resolve)),
    );
    await render("service");
    await open();
    bridge.getUsageSummary.mockResolvedValue({
      by_service: [group("target_two", 0.6)],
      by_token: [],
    });
    await render("service", "target_two");
    await act(async () =>
      finish.forEach((resolve) =>
        resolve({ by_service: [group("target_one", 0.99)], by_token: [] }),
      ),
    );
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      "60.0%",
    );
    expect(
      document.querySelector('[role="dialog"]')?.textContent,
    ).not.toContain("99.0%");
  });

  it("shows a full cache rate without a trailing decimal", async () => {
    await act(async () =>
      root.render(
        <UsagePerformanceMeter
          performance={{ ...performance, cache_hit_rate: 1 }}
          status="ready"
          periodLabel="近 7 天"
          scopeDescription="所选对象的统计"
          ready
          target={{ kind: "service", id: "target_one", name: "Test target" }}
        />,
      ),
    );
    const text = host.querySelector("button")!.textContent;
    expect(text).toContain("100%");
    expect(text).not.toContain("100.0");
  });

  it("uses local calendar days instead of relabeling a rolling 24-hour window", () => {
    const now = new Date(2026, 8, 25, 17, 38);
    const windows = performanceDetailWindows(now);
    expect(
      windows.map(({ window }) => new Date(window.from).getDate()),
    ).toEqual([25, 19, 27]);
    for (const { window } of windows) {
      expect(new Date(window.from).getHours()).toBe(0);
      expect(new Date(window.to).getDate()).toBe(26);
      expect(new Date(window.to).getHours()).toBe(0);
    }
  });

  it("loads model groups with TTFT and closes the popover before invoking onOpenDetails", async () => {
    const onOpenDetails = vi.fn();
    bridge.getUsageSummary.mockImplementation(async (window: UsageWindow) => ({
      by_service: [group("claude-sonnet-4", 0.99)],
      by_token: [],
      by_model: [
        {
          id: "claude-sonnet-4",
          ...emptyUsageTotals(),
          requests:
            window.preset === "1d" ? 6 : window.preset === "7d" ? 30 : 90,
          performance: {
            cache_hit_rate: window.preset === "1d" ? 0.8 : 0.65,
            output_tokens_per_second: 74.2,
            average_ttft_ms:
              window.preset === "1d"
                ? 460
                : window.preset === "7d"
                  ? 1240
                  : null,
            average_latency_ms: 2100,
            cache_samples: 5,
            speed_samples: 6,
            ttft_samples: window.preset === "30d" ? 0 : 4,
            latency_samples: 6,
          },
        },
      ],
    }));

    await act(async () =>
      root.render(
        <UsagePerformanceMeter
          layout="icon"
          onOpenDetails={onOpenDetails}
          performance={{
            cache_hit_rate: 0.65,
            output_tokens_per_second: 74.2,
            average_ttft_ms: 1240,
            cache_samples: 5,
            speed_samples: 6,
            ttft_samples: 4,
          }}
          periodLabel="近 7 天"
          ready
          scopeDescription="按该模型汇总"
          status="ready"
          target={{
            kind: "model",
            id: "claude-sonnet-4",
            name: "claude-sonnet-4",
          }}
          testId="model-performance"
        />,
      ),
    );

    const trigger = host.querySelector<HTMLButtonElement>(
      '[data-testid="model-performance"]',
    )!;
    await act(async () => trigger.click());

    const dialog = document.querySelector('[role="dialog"]')!;
    expect(dialog).toBeTruthy();
    expect(dialog.textContent).toContain("TTFT");
    expect(dialog.textContent).toContain("claude-sonnet-4");
    expect(dialog.textContent).not.toContain("99.0%");
    expect(
      dialog.querySelector('[data-period="today"]')?.textContent,
    ).toContain("460 ms");
    expect(dialog.querySelector('[data-period="7d"]')?.textContent).toContain(
      "1.2 s",
    );
    expect(dialog.querySelector('[data-period="30d"]')?.textContent).toContain(
      "—",
    );

    const compareButton = [...dialog.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("按提供商对比"),
    )!;
    expect(compareButton).toBeTruthy();
    // Footer action sits outside HelpDisclosure in its own full-width band.
    const footer = dialog.querySelector(
      '[data-slot="performance-details-footer"]',
    )!;
    expect(footer).toBeTruthy();
    expect(footer.contains(compareButton)).toBe(true);
    const disclosure = dialog.querySelector("details")!;
    expect(disclosure.contains(footer)).toBe(false);
    expect(disclosure.parentElement).toBe(footer.parentElement);
    expect(dialog.className).toContain("w-[460px]");
    expect(dialog.querySelector("table")?.className).not.toContain(
      "table-fixed",
    );

    await act(async () => compareButton.click());
    await settleClosedLayer();

    expect(document.querySelector('[role="dialog"]')).toBeNull();
    expect(onOpenDetails).toHaveBeenCalledTimes(1);
  });

  it("widens a service popover dynamically when 7d/30d details return TTFT", async () => {
    let resolveToday!: (value: unknown) => void;
    let resolveWeek!: (value: unknown) => void;
    let resolveMonth!: (value: unknown) => void;
    bridge.getUsageSummary.mockImplementation((window: UsageWindow) => {
      if (window.preset === "1d") {
        return new Promise((resolve) => {
          resolveToday = resolve;
        });
      }
      if (window.preset === "7d") {
        return new Promise((resolve) => {
          resolveWeek = resolve;
        });
      }
      return new Promise((resolve) => {
        resolveMonth = resolve;
      });
    });

    // Active period starts without TTFT metrics -> opens at narrow w-96.
    await render("service");
    await open();

    const dialog = () => document.querySelector('[role="dialog"]')!;
    expect(dialog().className).toContain("w-96");
    expect(dialog().className).not.toContain("w-[460px]");

    await act(async () => {
      resolveToday({
        by_service: [group("target_one", 0.25)],
        by_token: [],
        by_model: [],
      });
      resolveWeek({
        by_service: [
          {
            id: "target_one",
            ...emptyUsageTotals(),
            requests: 4,
            performance: {
              ...performance,
              average_ttft_ms: 350,
              ttft_samples: 3,
            },
          },
        ],
        by_token: [],
        by_model: [],
      });
      resolveMonth({
        by_service: [group("target_one", 0.5)],
        by_token: [],
        by_model: [],
      });
    });

    // Once 7d resolves with TTFT, the popover widens to w-[460px] and shows TTFT.
    expect(dialog().className).toContain("w-[460px]");
    expect(dialog().textContent).toContain("TTFT");
    expect(dialog().textContent).toContain("350 ms");
    expect(dialog().textContent).toContain("3 个样本");
  });
});
