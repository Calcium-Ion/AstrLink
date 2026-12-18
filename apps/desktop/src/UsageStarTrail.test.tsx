// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({ getUsageSummary: vi.fn() }));
vi.mock("./bridge", () => bridgeMocks);

import { applyLocale } from "./i18n";
import {
  emptyUsageSummary,
  emptyUsageTotals,
  resolveUsageWindow,
} from "./usage-range";
import { resetTrailWeekForTests, UsageStarTrail } from "./UsageStarTrail";

describe("UsageStarTrail", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    applyLocale("zh-CN");
    resetTrailWeekForTests();
    bridgeMocks.getUsageSummary.mockReset();
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
  });

  it("runs today's progress arc and now dot up to the local time", async () => {
    const at = new Date(2026, 10, 2, 18, 0);
    const summary = emptyUsageSummary(resolveUsageWindow("7d", at));
    await act(async () =>
      root.render(<UsageStarTrail now={at} status="ready" summary={summary} />),
    );
    const progress = container.querySelector(
      "[data-slot='star-trail-progress']",
    );
    // 18:00 is three quarters round, so the arc ends at the 18 o'clock mark.
    expect(progress?.getAttribute("d")).toMatch(
      /A113,113 0 1 1 19\.00,132\.00$/,
    );
    const dot = container.querySelector("[data-slot='star-trail-now'] circle");
    expect(dot?.getAttribute("cx")).toBe("19");

    // Past midnight the outer ring is no longer today until the summary moves.
    const tomorrow = new Date(2026, 10, 3, 0, 30);
    await act(async () =>
      root.render(
        <UsageStarTrail now={tomorrow} status="ready" summary={summary} />,
      ),
    );
    expect(
      container.querySelector("[data-slot='star-trail-progress']"),
    ).toBeNull();
    expect(container.querySelector("[data-slot='star-trail-now']")).toBeNull();
  });

  it("shows why the disc is missing when the gateway is not ready", async () => {
    await act(async () =>
      root.render(<UsageStarTrail status="blocked" summary={null} />),
    );
    expect(container.textContent).toContain("网关就绪后显示用量趋势");
    expect(
      container.querySelector("[data-slot='star-trail-chart']"),
    ).toBeNull();
  });

  it("draws the kept week at once when the overview is opened again", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("1d", new Date()));
    const week = emptyUsageSummary(resolveUsageWindow("7d", new Date()));
    bridgeMocks.getUsageSummary.mockResolvedValue(week);
    const dayRings = "[aria-label^='星轨：每天']";
    await act(async () =>
      root.render(<UsageStarTrail status="ready" summary={summary} />),
    );
    expect(container.querySelector(dayRings)).not.toBeNull();

    // Back from another page: the next read is still on its way.
    await act(async () => root.unmount());
    root = createRoot(container);
    bridgeMocks.getUsageSummary.mockReturnValue(new Promise(() => {}));
    await act(async () =>
      root.render(<UsageStarTrail status="ready" summary={summary} />),
    );
    expect(container.querySelector(dayRings)).not.toBeNull();
  });

  it("opens model statistics when clicking a named model or folded rest row", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("7d", new Date()));
    summary.by_model = [
      {
        id: "gemini-4-neon",
        ...emptyUsageTotals(),
        requests: 50,
        total_tokens: 400_000,
      },
      {
        id: "claude-opus-5-5",
        ...emptyUsageTotals(),
        requests: 20,
        total_tokens: 100_000,
      },
      {
        id: "claude-haiku-5-5",
        ...emptyUsageTotals(),
        requests: 10,
        total_tokens: 50_000,
      },
      {
        id: "gpt-5.4",
        ...emptyUsageTotals(),
        requests: 8,
        total_tokens: 40_000,
      },
      {
        id: "deepseek-v4",
        ...emptyUsageTotals(),
        requests: 6,
        total_tokens: 30_000,
      },
      {
        id: "qwen-3",
        ...emptyUsageTotals(),
        requests: 4,
        total_tokens: 20_000,
      },
    ];
    const onOpenModelStats = vi.fn();

    await act(async () =>
      root.render(
        <UsageStarTrail
          onOpenModelStats={onOpenModelStats}
          status="ready"
          summary={summary}
        />,
      ),
    );

    const geminiRow = container.querySelector<HTMLElement>(
      "[data-slot='star-trail-model'][data-model='gemini-4-neon'] button",
    )!;
    expect(geminiRow).not.toBeNull();
    await act(async () => geminiRow.click());
    expect(onOpenModelStats).toHaveBeenCalledWith("gemini-4-neon");

    const restRow = container.querySelector<HTMLElement>(
      "[data-slot='star-trail-model']:not([data-model]) button",
    )!;
    expect(restRow).not.toBeNull();
    await act(async () => restRow.click());
    expect(onOpenModelStats).toHaveBeenLastCalledWith(undefined);
  });

  it("keeps unknown-only folded rows non-clickable", async () => {
    const summary = emptyUsageSummary(resolveUsageWindow("7d", new Date()));
    summary.by_model = [
      { id: null, ...emptyUsageTotals(), requests: 3, total_tokens: 500 },
    ];
    const onOpenModelStats = vi.fn();

    await act(async () =>
      root.render(
        <UsageStarTrail
          onOpenModelStats={onOpenModelStats}
          status="ready"
          summary={summary}
        />,
      ),
    );

    expect(
      container.querySelector("[data-slot='star-trail-model'] button"),
    ).toBeNull();
  });
});
