// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  getServicePackages: vi.fn(),
  updateServicePackage: vi.fn(),
  updateServicePackageStrategy: vi.fn(),
}));

vi.mock("./bridge", () => bridgeMocks);

import type { ServicePackage } from "./bridge";
import type { UsageEntry } from "./service-package-model";
import type { Service } from "./service-model";
import { useServicePackages } from "./use-service-packages";

const codexA: Service = {
  id: "service_codex_a",
  name: "Codex A",
  kind: "codex_subscription",
  enabled: true,
  models: ["gpt-5"],
  capabilities: [],
  subscription: {
    provider: "openai_codex",
    status: "connected",
  },
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-01T00:00:00Z",
};

const codexB: Service = {
  ...codexA,
  id: "service_codex_b",
  name: "Codex B",
};

const initialPackage: ServicePackage = {
  id: "subscription:codex",
  kind: "subscription",
  provider: "openai_codex",
  service_ids: [codexA.id, codexB.id],
  strategy: "auto",
};

describe("useServicePackages", () => {
  let container: HTMLDivElement;
  let root: Root;
  let latest: ReturnType<typeof useServicePackages> | null = null;

  function Harness({
    services,
    usage = {},
  }: {
    services: Service[];
    usage?: Record<string, UsageEntry | undefined>;
  }) {
    latest = useServicePackages(true, services, usage);
    return null;
  }

  async function flush() {
    for (let i = 0; i < 4; i++) {
      await act(async () => {
        await Promise.resolve();
      });
    }
  }

  beforeEach(() => {
    vi.clearAllMocks();
    latest = null;
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  it("sets preferred account atomically with strategy and clears it", async () => {
    bridgeMocks.getServicePackages.mockResolvedValue([initialPackage]);
    bridgeMocks.updateServicePackage.mockResolvedValueOnce({
      ...initialPackage,
      strategy: "preferred",
      preferred_service_id: codexB.id,
    });

    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} />);
    });
    await flush();
    expect(latest?.packages).toEqual([initialPackage]);

    await act(async () => {
      await latest?.setPreferred(initialPackage.id, codexB.id, "preferred");
    });
    expect(bridgeMocks.updateServicePackage).toHaveBeenCalledWith(
      initialPackage.id,
      { strategy: "preferred", preferred_service_id: codexB.id },
    );
    expect(latest?.packages?.[0]).toEqual({
      ...initialPackage,
      strategy: "preferred",
      preferred_service_id: codexB.id,
    });
    expect(latest?.strategyError).toBeNull();

    // Clear preferred account while keeping strategy.
    bridgeMocks.updateServicePackage.mockResolvedValueOnce({
      ...initialPackage,
      strategy: "preferred",
    });
    await act(async () => {
      await latest?.setPreferred(initialPackage.id, null);
    });
    expect(bridgeMocks.updateServicePackage).toHaveBeenLastCalledWith(
      initialPackage.id,
      { preferred_service_id: null },
    );
    expect(latest?.packages?.[0]).toEqual({
      ...initialPackage,
      strategy: "preferred",
    });
  });

  it("rolls back optimistic preferred update and reloads on error", async () => {
    const withPref: ServicePackage = {
      ...initialPackage,
      strategy: "preferred",
      preferred_service_id: codexA.id,
    };
    bridgeMocks.getServicePackages.mockResolvedValue([withPref]);
    bridgeMocks.updateServicePackage.mockRejectedValueOnce(
      "invalid_preferred_service",
    );

    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} />);
    });
    await flush();
    const initialReads = bridgeMocks.getServicePackages.mock.calls.length;

    await act(async () => {
      await latest?.setPreferred(initialPackage.id, codexB.id, "preferred");
    });
    await flush();

    expect(latest?.packages?.[0]).toEqual(withPref);
    expect(latest?.strategyError).toEqual({
      id: initialPackage.id,
      message: "invalid_preferred_service",
    });
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(
      initialReads + 1,
    );
  });

  it("discards an earlier in-flight getServicePackages response when setPreferred runs and defers mid-save reloads", async () => {
    let resolveReload!: (value: ServicePackage[]) => void;
    let resolvePatch!: (value: ServicePackage) => void;
    const afterPatch: ServicePackage = {
      ...initialPackage,
      strategy: "preferred",
      preferred_service_id: codexB.id,
    };

    bridgeMocks.getServicePackages
      .mockResolvedValueOnce([initialPackage])
      .mockImplementationOnce(
        () =>
          new Promise<ServicePackage[]>((resolve) => {
            resolveReload = resolve;
          }),
      )
      .mockResolvedValueOnce([afterPatch]);

    bridgeMocks.updateServicePackage.mockImplementationOnce(
      () =>
        new Promise<ServicePackage>((resolve) => {
          resolvePatch = resolve;
        }),
    );

    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} />);
    });
    await flush();
    expect(latest?.packages).toEqual([initialPackage]);

    // Trigger a list reload that stays in flight while setPreferred starts.
    await act(async () => {
      latest?.reload();
    });
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(2);

    let pendingSave!: Promise<void>;
    await act(async () => {
      pendingSave = latest!.setPreferred(
        initialPackage.id,
        codexB.id,
        "preferred",
      );
    });
    expect(latest?.packages?.[0]).toEqual(afterPatch);

    // Earlier in-flight getServicePackages resolves with stale "auto" state:
    // it must be discarded and must not overwrite the optimistic preferred update.
    await act(async () => {
      resolveReload([initialPackage]);
    });
    await flush();
    expect(latest?.packages?.[0]).toEqual(afterPatch);

    // Another reload requested while saving must be deferred instead of racing.
    await act(async () => {
      latest?.reload();
    });
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(2);

    // Completing the mutation runs the deferred reload cleanly after saving finishes.
    await act(async () => {
      resolvePatch(afterPatch);
      await pendingSave;
    });
    await flush();
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(3);
    expect(latest?.packages?.[0]).toEqual(afterPatch);
    expect(latest?.savingID).toBeNull();
  });

  it("deduplicates rapid back-to-back mutations in the same tick and avoids stale closures", async () => {
    let resolvePatch!: (value: ServicePackage) => void;
    bridgeMocks.getServicePackages.mockResolvedValue([initialPackage]);
    bridgeMocks.updateServicePackage.mockImplementation(
      () =>
        new Promise<ServicePackage>((resolve) => {
          resolvePatch = resolve;
        }),
    );

    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} />);
    });
    // Capture a stale reference from before packages resolved.
    const staleSetPreferred = latest!.setPreferred;
    await flush();
    expect(latest?.packages).toEqual([initialPackage]);

    let first!: Promise<void>;
    let second!: Promise<void>;
    await act(async () => {
      // Call both within the same tick, using the earlier closure reference.
      first = staleSetPreferred(initialPackage.id, codexB.id, "preferred");
      second = latest!.setPreferred(initialPackage.id, codexA.id, "preferred");
    });

    expect(bridgeMocks.updateServicePackage).toHaveBeenCalledTimes(1);
    expect(bridgeMocks.updateServicePackage).toHaveBeenCalledWith(
      initialPackage.id,
      { strategy: "preferred", preferred_service_id: codexB.id },
    );

    await act(async () => {
      resolvePatch({
        ...initialPackage,
        strategy: "preferred",
        preferred_service_id: codexB.id,
      });
      await Promise.all([first, second]);
    });
    expect(latest?.packages?.[0].preferred_service_id).toBe(codexB.id);
  });

  it("does not refetch mixed-plan packages when fetched_at ticks, while still refetching genuinely unplanned packages", async () => {
    const mixedPackage: ServicePackage = {
      id: "subscription:codex",
      kind: "subscription",
      provider: "openai_codex",
      service_ids: [codexA.id, codexB.id],
      strategy: "auto",
    };
    bridgeMocks.getServicePackages.mockResolvedValue([mixedPackage]);

    const usageTick1: Record<string, UsageEntry> = {
      [codexA.id]: {
        status: "ready",
        usage: {
          service_id: codexA.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "pro",
        },
      },
      [codexB.id]: {
        status: "ready",
        usage: {
          service_id: codexB.id,
          fetched_at: "2026-10-01T12:00:00Z",
          plan_type: "plus",
        },
      },
    };
    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} usage={usageTick1} />);
    });
    await flush();
    const afterInitial = bridgeMocks.getServicePackages.mock.calls.length;

    // Next usage poll refreshes fetched_at for both mixed-plan members:
    // must NOT trigger an extra getServicePackages() call.
    const usageTick2: Record<string, UsageEntry> = {
      [codexA.id]: {
        status: "ready",
        usage: {
          service_id: codexA.id,
          fetched_at: "2026-10-01T12:05:00Z",
          plan_type: "pro",
        },
      },
      [codexB.id]: {
        status: "ready",
        usage: {
          service_id: codexB.id,
          fetched_at: "2026-10-01T12:05:00Z",
          plan_type: "plus",
        },
      },
    };
    await act(async () => {
      root.render(<Harness services={[codexA, codexB]} usage={usageTick2} />);
    });
    await flush();
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(afterInitial);

    // If a member still lacks a known plan_type (genuinely unplanned),
    // fetched_at ticking DOES trigger a refetch.
    const usageUnknown1: Record<string, UsageEntry> = {
      [codexA.id]: {
        status: "ready",
        usage: {
          service_id: codexA.id,
          fetched_at: "2026-10-01T12:10:00Z",
          plan_type: "pro",
        },
      },
      [codexB.id]: {
        status: "ready",
        usage: {
          service_id: codexB.id,
          fetched_at: "2026-10-01T12:10:00Z",
        },
      },
    };
    await act(async () => {
      root.render(
        <Harness services={[codexA, codexB]} usage={usageUnknown1} />,
      );
    });
    await flush();
    const afterUnknown1 = bridgeMocks.getServicePackages.mock.calls.length;
    expect(afterUnknown1).toBeGreaterThan(afterInitial);

    const usageUnknown2: Record<string, UsageEntry> = {
      ...usageUnknown1,
      [codexB.id]: {
        status: "ready",
        usage: {
          service_id: codexB.id,
          fetched_at: "2026-10-01T12:15:00Z",
        },
      },
    };
    await act(async () => {
      root.render(
        <Harness services={[codexA, codexB]} usage={usageUnknown2} />,
      );
    });
    await flush();
    expect(bridgeMocks.getServicePackages).toHaveBeenCalledTimes(
      afterUnknown1 + 1,
    );
  });
});
