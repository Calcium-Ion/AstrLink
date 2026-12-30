// @vitest-environment happy-dom
import { act, useRef, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SortableGrid, type SortableGridRef } from "./SortableGrid";

interface CardItem {
  id: string;
  section: "a" | "b";
}

const initialItems: CardItem[] = [
  { id: "c1", section: "a" },
  { id: "c2", section: "b" },
  { id: "c3", section: "a" },
  { id: "c4", section: "b" },
];

const pointer = (type: string, x: number, y: number) =>
  new PointerEvent(type, {
    bubbles: true,
    button: 0,
    pointerId: 1,
    clientX: x,
    clientY: y,
  });

describe("SortableGrid", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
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
    vi.restoreAllMocks();
  });

  it("isolates FLIP animation on inner cards so crossing a slot boundary never oscillates", async () => {
    const onChange = vi.fn();
    const animateCalls: Array<{ id: string; frames: unknown }> = [];

    await act(async () =>
      root.render(
        <SortableGrid
          columns={4}
          itemLabel={(item, pos) => `${item.id} ${pos}`}
          items={initialItems}
          label="cards"
          onChange={onChange}
          renderItem={(item, handle) => (
            <div data-card-body={item.id}>
              {handle.grip}
              <span>{item.id}</span>
            </div>
          )}
        />,
      ),
    );

    // Outer [data-grid-item] slots always reflect pure static CSS Grid layout
    // positions by DOM order (slot 0 = [0, 200], slot 1 = [212, 412], ...),
    // while inner [data-grid-card] can visually lag behind during FLIP animation.
    const slotRect = (slotIndex: number) =>
      ({
        left: slotIndex * 212,
        right: slotIndex * 212 + 200,
        top: 0,
        bottom: 150,
        x: slotIndex * 212,
        y: 0,
        width: 200,
        height: 150,
        toJSON: () => ({}),
      }) as DOMRect;

    const getOrder = () =>
      [...container.querySelectorAll<HTMLElement>("[data-grid-item]")].map(
        (el) => el.dataset.gridItem!,
      );

    // Attach dynamic static slot rects by current DOM slot index, and simulate
    // a mid-flight FLIP offset on inner cards ONLY while an animation is active
    // (mirroring real browser Web Animations: clearAnimations() resets inner to
    // its static slot rect).
    const runningAnimations = new Set<string>();
    for (const slot of container.querySelectorAll<HTMLElement>(
      "[data-grid-item]",
    )) {
      const id = slot.dataset.gridItem!;
      slot.getBoundingClientRect = () => slotRect(getOrder().indexOf(id));
      const inner = slot.querySelector<HTMLElement>("[data-grid-card]")!;
      inner.getBoundingClientRect = () => {
        if (id === "c2" && runningAnimations.has("c2")) return slotRect(1);
        return slotRect(getOrder().indexOf(id));
      };
      inner.animate = vi.fn((frames: unknown) => {
        animateCalls.push({ id, frames });
        runningAnimations.add(id);
        return {
          cancel: vi.fn(() => runningAnimations.delete(id)),
          onfinish: null,
        } as unknown as Animation;
      });
    }

    // Grab c1 (slot 0) and drag right across the gap into slot 1 (c2).
    const c1Slot = container.querySelector<HTMLElement>(
      '[data-grid-item="c1"]',
    )!;
    await act(async () =>
      c1Slot.dispatchEvent(pointer("pointerdown", 100, 50)),
    );
    await act(async () =>
      window.dispatchEvent(pointer("pointermove", 110, 50)),
    );
    expect(getOrder()).toEqual(["c1", "c2", "c3", "c4"]);

    // Cross into slot 1 (x = 220) -> c1 swaps with c2 once, FLIP animates c2's inner card.
    await act(async () =>
      window.dispatchEvent(pointer("pointermove", 220, 50)),
    );
    expect(getOrder()).toEqual(["c2", "c1", "c3", "c4"]);
    expect(animateCalls.some((call) => call.id === "c2")).toBe(true);

    // Keep moving pixel-by-pixel inside slot 1 while c2's inner card visually
    // overlaps slot 1: order MUST NOT ping-pong back to ["c1", "c2", ...].
    for (const x of [221, 222, 225, 218, 214, 230]) {
      await act(async () =>
        window.dispatchEvent(pointer("pointermove", x, 50)),
      );
      expect(getOrder()).toEqual(["c2", "c1", "c3", "c4"]);
    }

    // Hovering inside the 12px gap (x = 205) is a deadzone and never flips back.
    await act(async () =>
      window.dispatchEvent(pointer("pointermove", 205, 50)),
    );
    expect(getOrder()).toEqual(["c2", "c1", "c3", "c4"]);

    await act(async () => window.dispatchEvent(pointer("pointerup", 230, 50)));
    expect(onChange).toHaveBeenCalledExactlyOnceWith([
      initialItems[1],
      initialItems[0],
      initialItems[2],
      initialItems[3],
    ]);
  });

  it("animates cards via FLIP when toggling between grouped sections and unified order without remounting nodes", async () => {
    const animatedIds: string[] = [];

    function Harness() {
      const ref = useRef<SortableGridRef>(null);
      const [unified, setUnified] = useState(false);
      const sections = unified
        ? undefined
        : [
            {
              id: "a",
              items: initialItems.filter((item) => item.section === "a"),
              testID: "sec-a",
            },
            {
              id: "b",
              items: initialItems.filter((item) => item.section === "b"),
              testID: "sec-b",
            },
          ];
      return (
        <>
          <button
            data-testid="toggle-mode"
            onClick={() => {
              ref.current?.prepareFlip();
              setUnified((value) => !value);
            }}
            type="button"
          >
            toggle
          </button>
          <SortableGrid
            columns={2}
            gridRef={ref}
            itemLabel={(item, pos) => `${item.id} ${pos}`}
            items={initialItems}
            label="cards"
            onChange={vi.fn()}
            renderItem={(item) => <div>{item.id}</div>}
            sections={sections}
          />
        </>
      );
    }

    await act(async () => root.render(<Harness />));

    const nodesBefore = new Map(
      [...container.querySelectorAll<HTMLElement>("[data-grid-item]")].map(
        (el) => [el.dataset.gridItem!, el],
      ),
    );
    expect([...nodesBefore.keys()]).toEqual(["c1", "c3", "c2", "c4"]);

    const getDomOrder = () =>
      [...container.querySelectorAll<HTMLElement>("[data-grid-item]")].map(
        (el) => el.dataset.gridItem!,
      );
    for (const [id, slot] of nodesBefore) {
      const inner = slot.querySelector<HTMLElement>("[data-grid-card]")!;
      inner.getBoundingClientRect = () => {
        const index = getDomOrder().indexOf(id);
        return {
          left: (index % 2) * 220,
          top: Math.floor(index / 2) * 160,
          right: (index % 2) * 220 + 200,
          bottom: Math.floor(index / 2) * 160 + 150,
          x: (index % 2) * 220,
          y: Math.floor(index / 2) * 160,
          width: 200,
          height: 150,
          toJSON: () => ({}),
        } as DOMRect;
      };
      inner.animate = vi.fn(() => {
        animatedIds.push(id);
        return { cancel: vi.fn(), onfinish: null } as unknown as Animation;
      });
    }

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>('[data-testid="toggle-mode"]')!
        .click();
    });

    const nodesAfter = [
      ...container.querySelectorAll<HTMLElement>("[data-grid-item]"),
    ];
    expect(nodesAfter.map((el) => el.dataset.gridItem)).toEqual([
      "c1",
      "c2",
      "c3",
      "c4",
    ]);
    // Every DOM slot element was reused in place (no remount).
    for (const el of nodesAfter) {
      expect(el).toBe(nodesBefore.get(el.dataset.gridItem!));
    }
    // Cards c2 and c3 changed position and received FLIP animations.
    expect(animatedIds.sort()).toEqual(["c2", "c3"]);
  });
});
