import {
  Fragment,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type Ref,
} from "react";
import { createPortal } from "react-dom";

import { GripVertical } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import { cn } from "@/lib/utils";

const dragThreshold = 4;
const edgeScroll = 48;
const flipDurationMs = 280;
const flipEasing = "cubic-bezier(0.22, 1, 0.36, 1)";

export interface SortableGridHandle {
  /** A grip for keyboard moves: Arrow keys move the item one slot. */
  grip: ReactNode;
  dragging: boolean;
  /** True while this grid is actively dragging any item. */
  sorting: boolean;
  /** 1-based visual slot index during an active drag preview, else undefined. */
  previewRank?: number;
}

export interface SortableGridRef {
  /** Captures current card positions before an external layout mode toggle. */
  prepareFlip: () => void;
}

export interface SortableGridSection<T extends { id: string }> {
  id: string;
  items: T[];
  header?: ReactNode;
  trailing?: ReactNode;
  after?: { id: string; content: ReactNode } | null;
  testID?: string;
  /** Accessible name for this section container. */
  label?: string;
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

/**
 * A grid of equal slots reordered by dragging an item or by arrow keys on its
 * grip. Supports either one unified `items` grid or grouped `sections` inside
 * a single stable CSS Grid container so toggling between grouped and unified
 * views smoothly animates every card via FLIP without remounting nodes.
 *
 * Hit-testing always measures the outer static slot `[data-grid-item]`, while
 * FLIP Web Animations run strictly on the inner `[data-grid-card]` wrapper.
 * Because the outer slot never transforms, animating cards cannot hijack
 * pointer hit-tests and cross-boundary dragging never oscillates.
 */
export function SortableGrid<T extends { id: string }>({
  gridRef,
  items,
  sections,
  unifiedHeader,
  unifiedTestID,
  columns,
  label,
  disabled = false,
  itemLabel,
  onDragStart,
  onChange,
  renderItem,
  after,
  trailing,
  className,
  style,
}: {
  gridRef?: Ref<SortableGridRef>;
  /** All items in unified priority order. */
  items: T[];
  /**
   * Optional visual sections. When omitted (or only one section is passed),
   * the grid renders one flat unified layout ordered by `items`. When two or
   * more sections are passed, cards render under their section headers and
   * reorder within their section while keeping the exact same DOM nodes for
   * FLIP transitions into/out of the unified view.
   */
  sections?: SortableGridSection<T>[];
  unifiedHeader?: ReactNode;
  unifiedTestID?: string;
  columns: number;
  label: string;
  disabled?: boolean;
  itemLabel: (item: T, position: number) => string;
  onDragStart?: () => void;
  onChange: (items: T[]) => void;
  renderItem: (item: T, handle: SortableGridHandle) => ReactNode;
  after?: { id: string; content: ReactNode } | null;
  trailing?: ReactNode;
  className?: string;
  style?: CSSProperties;
}) {
  const t = useT();
  const root = useRef<HTMLDivElement>(null);
  const [preview, setPreview] = useState<{
    scopeID: string | null;
    order: string[];
  } | null>(null);
  const [active, setActive] = useState<{
    id: string;
    scopeID: string | null;
  } | null>(null);
  const [ghost, setGhost] = useState<{
    left: number;
    top: number;
    width: number;
    height: number;
  } | null>(null);

  // Short-lived FLIP snapshots captured on inner `[data-grid-card]` elements.
  const flipRects = useRef<Map<string, DOMRect> | null>(null);
  const ghostRect = useRef<{ id: string; rect: DOMRect } | null>(null);
  const activeAnimations = useRef<Animation[]>([]);
  const drag = useRef<{
    id: string;
    scopeID: string | null;
    scopeOrder: string[];
    pointer: number;
    x: number;
    y: number;
    moved: boolean;
    order: string[];
    membership: string;
    offsetX: number;
    offsetY: number;
    width: number;
    height: number;
  } | null>(null);
  const focusAfterMove = useRef<string | null>(null);

  const nonEmptySections = sections?.filter(
    (section) => section.items.length > 0,
  );
  const grouped = (nonEmptySections?.length ?? 0) > 1;
  const singleSection =
    !grouped && nonEmptySections?.length === 1 ? nonEmptySections[0] : null;

  const byID = new Map(items.map((item) => [item.id, item]));
  const ids = items.map((item) => item.id);
  const membership = [...ids].sort().join("\0");

  const resolvedScopeItems = (scopeID: string | null, base: T[]): T[] => {
    if (!preview || preview.scopeID !== scopeID) return base;
    const baseSet = new Set(base.map((item) => item.id));
    if (
      preview.order.length !== base.length ||
      !preview.order.every((id) => baseSet.has(id))
    ) {
      return base;
    }
    return preview.order
      .map((id) => byID.get(id))
      .filter((item): item is T => !!item);
  };

  const findScroller = (): HTMLElement | null => {
    let node = root.current?.parentElement ?? null;
    while (node && !/(auto|scroll)/.test(getComputedStyle(node).overflowY))
      node = node.parentElement;
    return node;
  };

  const captureRects = () => {
    if (prefersReducedMotion()) return;
    const container = root.current;
    if (!container) return;
    const map = new Map<string, DOMRect>();
    for (const slot of container.querySelectorAll<HTMLElement>(
      "[data-grid-item]",
    )) {
      const id = slot.dataset.gridItem;
      if (!id) continue;
      const card = slot.querySelector<HTMLElement>("[data-grid-card]") ?? slot;
      const rect = card.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) map.set(id, rect);
    }
    if (map.size > 0) flipRects.current = map;
  };

  useImperativeHandle(gridRef, () => ({
    prepareFlip: captureRects,
  }));

  const clearAnimations = () => {
    for (const animation of activeAnimations.current) {
      animation.cancel();
    }
    activeAnimations.current = [];
  };

  const layoutSignature = `${grouped ? "g" : "u"}:${
    preview ? `${preview.scopeID ?? "all"}:${preview.order.join(",")}` : ""
  }:${ids.join(",")}`;

  useLayoutEffect(() => {
    const container = root.current;
    const previous = flipRects.current;
    flipRects.current = null;
    const landed = ghostRect.current;
    ghostRect.current = null;
    if (!container || !previous || prefersReducedMotion()) return;

    // Cancel running animations before measuring layout destination rects so
    // each inner card starts cleanly from its captured visual rect and settles
    // onto its exact static slot.
    clearAnimations();
    const animating: Animation[] = [];
    for (const slot of container.querySelectorAll<HTMLElement>(
      "[data-grid-item]",
    )) {
      const id = slot.dataset.gridItem;
      if (!id || id === active?.id) continue;
      const card = slot.querySelector<HTMLElement>("[data-grid-card]");
      if (!card || typeof card.animate !== "function") continue;
      const isLandingCard = active === null && landed?.id === id;
      const before = isLandingCard ? landed.rect : previous.get(id);
      if (!before) continue;
      const afterRect = card.getBoundingClientRect();
      if (afterRect.width === 0 || afterRect.height === 0) continue;
      const dx = before.left - afterRect.left;
      const dy = before.top - afterRect.top;
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) continue;
      const animation = card.animate(
        [
          {
            transform: `translate3d(${dx}px, ${dy}px, 0)${isLandingCard ? " scale(1.03)" : ""}`,
          },
          { transform: "translate3d(0, 0, 0) scale(1)" },
        ],
        { duration: flipDurationMs, easing: flipEasing },
      );
      animation.onfinish = () => {
        const idx = activeAnimations.current.indexOf(animation);
        if (idx >= 0) activeAnimations.current.splice(idx, 1);
      };
      animating.push(animation);
    }
    activeAnimations.current = animating;
  }, [layoutSignature, active]);

  useEffect(() => clearAnimations, []);

  const cancel = (withFlip = false) => {
    if (withFlip && drag.current?.moved) {
      captureRects();
      const ghostNode =
        document.querySelector<HTMLElement>("[data-grid-ghost]");
      if (ghostNode) {
        const rect = ghostNode.getBoundingClientRect();
        if (rect.width > 0 && rect.height > 0) {
          ghostRect.current = { id: drag.current.id, rect };
        }
      }
    }
    drag.current = null;
    setPreview(null);
    setActive(null);
    setGhost(null);
  };

  useEffect(() => {
    if (!active) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") cancel(true);
    };
    const onBlur = () => cancel(true);
    window.addEventListener("keydown", onKey, true);
    window.addEventListener("blur", onBlur);
    return () => {
      window.removeEventListener("keydown", onKey, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [active]);

  useEffect(() => {
    if (disabled) cancel(false);
  }, [disabled]);

  useEffect(() => {
    if (drag.current && drag.current.membership !== membership) cancel(false);
  }, [membership]);

  useLayoutEffect(() => {
    const id = focusAfterMove.current;
    if (!id || disabled) return;
    focusAfterMove.current = null;
    const focused = document.activeElement;
    if (
      focused &&
      focused !== document.body &&
      !root.current?.contains(focused)
    )
      return;
    root.current
      ?.querySelector<HTMLButtonElement>(
        `[data-grid-item="${CSS.escape(id)}"] [data-grid-grip]`,
      )
      ?.focus({ preventScroll: true });
  });

  // Measure only the outer untransformed `[data-grid-item]` slot within the
  // active drag scope. Inner `[data-grid-card]` FLIP transforms never affect
  // these rects, eliminating cross-boundary ping-pong oscillation.
  const slotAt = (
    x: number,
    y: number,
    from: string[],
    scopeID: string | null,
  ) => {
    const selector =
      scopeID === null
        ? "[data-grid-item]"
        : `[data-grid-item][data-grid-scope="${CSS.escape(scopeID)}"]`;
    for (const element of root.current?.querySelectorAll<HTMLElement>(
      selector,
    ) ?? []) {
      const box = element.getBoundingClientRect();
      if (x >= box.left && x <= box.right && y >= box.top && y <= box.bottom) {
        return from.indexOf(element.dataset.gridItem ?? "");
      }
    }
    return -1;
  };

  const scrollNear = (y: number) => {
    const node = findScroller();
    if (!node) return;
    const box = node.getBoundingClientRect();
    if (y < box.top + edgeScroll) node.scrollTop -= 12;
    else if (y > box.bottom - edgeScroll) node.scrollTop += 12;
  };

  const mergeScopeOrder = (scopeOrder: string[]): T[] => {
    const movedSet = new Set(scopeOrder);
    let idx = 0;
    return items
      .map((item) =>
        movedSet.has(item.id) ? (byID.get(scopeOrder[idx++]!) ?? item) : item,
      )
      .filter((item): item is T => !!item);
  };

  const start = (
    event: ReactPointerEvent<HTMLElement>,
    id: string,
    scopeID: string | null,
    scopeItems: T[],
  ) => {
    if (disabled || drag.current || event.button !== 0) return;
    const target = event.target as HTMLElement;
    if (
      !target.closest("[data-grid-grip]") &&
      target.closest(
        "a,button,input,select,textarea,[role=switch],[data-no-drag]",
      )
    )
      return;
    const box = event.currentTarget.getBoundingClientRect();
    const scopeOrder = scopeItems.map((item) => item.id);
    drag.current = {
      id,
      scopeID,
      scopeOrder,
      pointer: event.pointerId,
      x: event.clientX,
      y: event.clientY,
      moved: false,
      order: scopeOrder,
      membership,
      offsetX: event.clientX - box.left,
      offsetY: event.clientY - box.top,
      width: box.width,
      height: box.height,
    };
    const move = (next: PointerEvent) => {
      const state = drag.current;
      if (!state || next.pointerId !== state.pointer) return;
      if (!state.moved) {
        if (
          Math.hypot(next.clientX - state.x, next.clientY - state.y) <
          dragThreshold
        )
          return;
        state.moved = true;
        window.getSelection()?.removeAllRanges();
        onDragStart?.();
        setActive({ id: state.id, scopeID: state.scopeID });
      }
      setGhost({
        left: next.clientX - state.offsetX,
        top: next.clientY - state.offsetY,
        width: state.width,
        height: state.height,
      });
      scrollNear(next.clientY);
      const to = slotAt(next.clientX, next.clientY, state.order, state.scopeID);
      const from = state.order.indexOf(state.id);
      if (to < 0 || to === from) return;
      captureRects();
      const nextOrder = [...state.order];
      nextOrder.splice(from, 1);
      nextOrder.splice(to, 0, state.id);
      state.order = nextOrder;
      setPreview({ scopeID: state.scopeID, order: nextOrder });
    };
    const stop = (end: PointerEvent) => {
      const state = drag.current;
      if (state && end.pointerId !== state.pointer) return;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
      window.removeEventListener("pointercancel", stop);
      if (!state) return;
      const changed =
        end.type === "pointerup" &&
        state.moved &&
        state.order.some((value, index) => value !== state.scopeOrder[index]);
      if (state.moved) {
        const swallow = (click: MouseEvent) => click.stopPropagation();
        window.addEventListener("click", swallow, {
          capture: true,
          once: true,
        });
        window.setTimeout(
          () => window.removeEventListener("click", swallow, true),
          0,
        );
      }
      cancel(true);
      if (changed) onChange(mergeScopeOrder(state.order));
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop);
    window.addEventListener("pointercancel", stop);
  };

  const moveBy = (id: string, delta: number, scopeItems: T[]) => {
    const scopeIDs = scopeItems.map((item) => item.id);
    const from = scopeIDs.indexOf(id);
    const to = from + delta;
    if (disabled || from < 0 || to < 0 || to >= scopeIDs.length) return;
    captureRects();
    const reordered = [...scopeIDs];
    const [moved] = reordered.splice(from, 1);
    reordered.splice(to, 0, moved!);
    focusAfterMove.current = id;
    onChange(mergeScopeOrder(reordered));
  };

  const buildCells = (
    baseList: T[],
    scopeID: string | null,
    scopeAfter: { id: string; content: ReactNode } | null | undefined,
    scopeTrailing: ReactNode | undefined,
    isUnifiedMode: boolean,
    sectionTestID?: string,
  ): ReactNode[] => {
    const list = resolvedScopeItems(scopeID, baseList);
    const scopeSorting = active !== null && active.scopeID === scopeID;
    const cellCount = list.length + (scopeTrailing ? 1 : 0);
    const afterIndex = (() => {
      if (!scopeAfter) return -1;
      const baseIDs = baseList.map((item) => item.id);
      const index = (scopeSorting ? baseIDs : list.map((i) => i.id)).indexOf(
        scopeAfter.id,
      );
      if (index < 0) return -1;
      return (
        Math.min((Math.floor(index / columns) + 1) * columns, cellCount) - 1
      );
    })();

    const cells: ReactNode[] = list.map((item, index) => {
      const position = index + 1;
      const grip = (
        <Button
          aria-label={itemLabel(item, position)}
          className="cursor-grab touch-none text-muted-foreground active:cursor-grabbing"
          data-grid-grip=""
          disabled={disabled}
          onKeyDown={(event) => {
            const delta = {
              ArrowLeft: -1,
              ArrowUp: -1,
              ArrowRight: 1,
              ArrowDown: 1,
            }[event.key];
            if (!delta) return;
            event.preventDefault();
            if (!drag.current) moveBy(item.id, delta, baseList);
          }}
          size="icon-xs"
          title={t("services.reorderCardKeys")}
          type="button"
          variant="ghost"
        >
          <GripVertical />
        </Button>
      );
      return (
        <div
          className="min-w-0"
          data-grid-item={item.id}
          data-grid-scope={scopeID ?? undefined}
          data-testid={sectionTestID}
          key={`item:${item.id}`}
          onPointerDown={(event) => start(event, item.id, scopeID, baseList)}
        >
          <div className="min-w-0" data-grid-card="">
            {renderItem(item, {
              grip,
              dragging: active?.id === item.id,
              sorting: active !== null,
              previewRank: isUnifiedMode && scopeSorting ? position : undefined,
            })}
          </div>
        </div>
      );
    });
    if (scopeTrailing) {
      cells.push(
        <Fragment key={`trailing:${scopeID ?? "unified"}`}>
          {scopeTrailing}
        </Fragment>,
      );
    }
    if (afterIndex >= 0 && scopeAfter) {
      cells.splice(
        afterIndex + 1,
        0,
        <div
          className="col-span-full min-w-0"
          data-grid-tray={scopeAfter.id}
          data-testid={sectionTestID}
          key={`tray:${scopeAfter.id}`}
        >
          {scopeAfter.content}
        </div>,
      );
    }
    return cells;
  };

  const flatCells = (() => {
    if (!grouped) {
      const cells: ReactNode[] = [];
      const header = singleSection?.header ?? unifiedHeader;
      if (header) {
        cells.push(
          <div
            className="col-span-full min-w-0"
            data-testid={singleSection ? undefined : unifiedTestID}
            key={
              singleSection ? `header:${singleSection.id}` : "header:unified"
            }
          >
            {header}
          </div>,
        );
      }
      cells.push(
        ...buildCells(
          items,
          null,
          singleSection?.after ?? after,
          singleSection?.trailing ?? trailing,
          true,
          singleSection?.testID,
        ),
      );
      return cells;
    }

    const cells: ReactNode[] = [];
    nonEmptySections!.forEach((section, sectionIndex) => {
      if (section.header) {
        cells.push(
          <div
            className={cn("col-span-full min-w-0", sectionIndex > 0 && "mt-2")}
            data-section-header={section.id}
            key={`header:${section.id}`}
          >
            {section.header}
          </div>,
        );
      }
      cells.push(
        ...buildCells(
          section.items,
          section.id,
          section.after,
          section.trailing,
          false,
          section.testID,
        ),
      );
    });
    return cells;
  })();

  const activeScopeLabel = (() => {
    if (!active) return singleSection?.label ?? label;
    if (active.scopeID === null) return singleSection?.label ?? label;
    return (
      nonEmptySections?.find((section) => section.id === active.scopeID)
        ?.label ?? label
    );
  })();

  const activePreviewRank = (() => {
    if (!active || active.scopeID !== null) return undefined;
    const currentOrder = preview?.scopeID === null ? preview.order : ids;
    const index = currentOrder.indexOf(active.id);
    return index >= 0 ? index + 1 : undefined;
  })();

  return (
    <div
      aria-label={activeScopeLabel}
      className={cn("grid gap-3", active && "select-none", className)}
      data-grid-slots="true"
      data-sorting={active ? "true" : undefined}
      ref={root}
      role="group"
      style={{
        gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))`,
        ...style,
      }}
    >
      {flatCells}
      {active && ghost && byID.get(active.id)
        ? createPortal(
            <div
              aria-hidden="true"
              className="pointer-events-none fixed z-50 scale-[1.03] cursor-grabbing rounded-xl shadow-xl ring-2 ring-primary/50"
              data-grid-ghost=""
              inert
              style={ghost}
            >
              {renderItem(byID.get(active.id)!, {
                grip: null,
                dragging: false,
                sorting: true,
                previewRank: activePreviewRank,
              })}
            </div>,
            document.body,
          )
        : null}
    </div>
  );
}
