// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { FindRequest } from "@/find-model";
import { parseJsonTree } from "@/json-tree-model";

import { JSON_TREE_VIRTUAL_MIN_ROWS, JsonTreeView } from "./JsonTreeView";

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  (
    globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
});

const longText = `${"请帮我总结这段对话。".repeat(40)}结尾标记`;
const imageData = `data:image/png;base64,${"iVBORw0KGgoAAAANSUhEUgAA".repeat(200)}`;
const request = {
  model: "gpt-4.1",
  tools: [{ type: "function", name: "lookup" }],
  input: [
    {
      role: "user",
      content: [
        { type: "input_text", text: longText },
        { type: "input_image", image_url: imageData },
      ],
    },
  ],
};

async function renderTree(text: string) {
  await act(async () => {
    root.render(<JsonTreeView root={parseJsonTree(text).root!} />);
  });
}

function button(label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll("button")].find(
    (item) =>
      item.textContent === label || item.getAttribute("aria-label") === label,
  );
  if (!found) throw new Error(`no button ${label}`);
  return found;
}

describe("JsonTreeView", () => {
  it("folds long text, inline files and tool definitions by default", async () => {
    await renderTree(JSON.stringify(request));
    const text = container.textContent ?? "";
    expect(text).toContain('"model": "gpt-4.1"');
    expect(text).toContain('"type": "input_text"');
    // The prompt shows as a one-line preview with its length.
    expect(text).toContain("请帮我总结这段对话。");
    expect(text).not.toContain("结尾标记");
    expect(text).toContain(`${longText.length.toLocaleString()} 字符`);
    // The image shows what it is, not its payload.
    expect(text).toContain("base64 · image/png");
    expect(text).not.toContain("iVBORw0KGgoAAAANSUhEUgAAiVBORw0KGgo");
    // Tools collapse to a preview.
    expect(text).toContain('"tools": [{…}]');
    expect(text).not.toContain('"name": "lookup"');
  });

  it("unfolds a string and a container on demand", async () => {
    await renderTree(JSON.stringify(request));
    const toggle = button("展开 text");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    await act(async () => toggle.click());
    expect(container.textContent).toContain("结尾标记");
    expect(button("折叠 text").getAttribute("aria-expanded")).toBe("true");

    // Opening a container shows its children, each folded to a preview.
    await act(async () => button("展开 tools").click());
    expect(container.textContent).toContain(
      '0: {type: "function", name: "lookup"}',
    );
  });

  it("expands and collapses everything from the toolbar", async () => {
    await renderTree(JSON.stringify(request));
    await act(async () => button("全部展开").click());
    expect(container.textContent).toContain('"name": "lookup"');
    // Strings stay folded even when every container opens.
    expect(container.textContent).not.toContain("结尾标记");
    // Collapsing keeps the top level listed.
    await act(async () => button("全部折叠").click());
    expect(container.textContent).toContain('"input": [{…}]');
    expect(container.textContent).not.toContain('"role"');
  });

  it("pages long arrays", async () => {
    await renderTree(
      JSON.stringify({ items: Array.from({ length: 150 }, (_, i) => i * 10) }),
    );
    expect(container.textContent).toContain("已显示 100 / 150");
    expect(container.textContent).not.toContain("1490");
    await act(async () => button("再显示 50 项").click());
    expect(container.textContent).toContain("1490");
    expect(container.textContent).not.toContain("已显示");
  });

  it("marks where a truncated capture ends", async () => {
    await renderTree(
      '{"model":"gpt-4.1","input":[{"role":"user","content":"hel',
    );
    const text = container.textContent ?? "";
    expect(text).toContain('"content": "hel');
    expect(text.match(/此处截断/g)).toHaveLength(1);
  });

  it("starts over when it receives another document", async () => {
    await renderTree(JSON.stringify(request));
    await act(async () => button("全部折叠").click());
    await renderTree(JSON.stringify({ other: { nested: true } }));
    expect(container.textContent).toContain('"nested": true');
  });

  it("finds into folded text and paged arrays and marks the hit in view", async () => {
    const items = Array.from({ length: 130 }, (_, index) =>
      index === 120 ? "the 结尾标记 again" : `item ${index}`,
    );
    const onResult = vi.fn();
    const find = (active: number, seq: number): FindRequest => ({
      query: "结尾标记",
      active,
      seq,
      onResult,
    });
    const tree = parseJsonTree(JSON.stringify({ ...request, items })).root!;
    const scrolled = vi
      .spyOn(Element.prototype, "scrollIntoView")
      .mockImplementation(() => {});

    await act(async () => {
      root.render(<JsonTreeView find={find(0, 1)} root={tree} />);
    });

    // Both hits count, though one is folded in the prompt and one is paged out.
    expect(onResult).toHaveBeenLastCalledWith({ count: 2, capped: false });
    // The first hit unfolds the prompt, is marked as the one in view, and is
    // scrolled to.
    const active = container.querySelector('mark[data-find-active="true"]');
    expect(active?.textContent).toBe("结尾标记");
    expect(button("折叠 text").getAttribute("aria-expanded")).toBe("true");
    expect(scrolled).toHaveBeenCalled();

    await act(async () => {
      root.render(<JsonTreeView find={find(1, 2)} root={tree} />);
    });

    // The second hit pages the array far enough to show item 120.
    const marks = [...container.querySelectorAll('[data-testid="find-mark"]')];
    expect(marks).toHaveLength(2);
    expect(
      container
        .querySelector('mark[data-find-active="true"]')
        ?.closest("[data-path]")?.textContent,
    ).toContain("120:");
    scrolled.mockRestore();
  });

  it("marks matching keys as printed", async () => {
    await act(async () => {
      root.render(
        <JsonTreeView
          find={{ query: "MODEL", active: 0, seq: 1, onResult: () => {} }}
          root={parseJsonTree(JSON.stringify(request)).root!}
        />,
      );
    });

    const mark = container.querySelector('[data-testid="find-mark"]');
    expect(mark?.textContent).toBe("model");
    expect(mark?.parentElement?.textContent).toBe('"model"');
  });
});

describe("JsonTreeView in a scroller", () => {
  // Ten lists of a hundred: the default unfolding opens nine of them, about
  // nine hundred rows, far past the point where rows mount on demand.
  const lists = Object.fromEntries(
    Array.from({ length: 10 }, (_, list) => [
      `list${list}`,
      Array.from({ length: 100 }, (_, item) => list * 1000 + item),
    ]),
  );
  const ROW_PX = 22;
  const VIEWPORT_PX = 330;
  let offsetHeight: ReturnType<typeof vi.spyOn>;
  let boundingRect: ReturnType<typeof vi.spyOn>;
  let scroller: HTMLDivElement;
  let scrollerRoot: Root;
  // Where the rows start in the scroller's content.
  let rowsTop = 0;

  function rowsElement(): HTMLElement | null {
    return (scroller.querySelector('[data-testid="json-tree"]')
      ?.lastElementChild ?? null) as HTMLElement | null;
  }

  beforeEach(() => {
    // Layout does not run here; give rows and the scroller their heights.
    offsetHeight = vi
      .spyOn(HTMLElement.prototype, "offsetHeight", "get")
      .mockImplementation(function (this: HTMLElement) {
        return this.dataset.testid === "scroller" ? VIEWPORT_PX : ROW_PX;
      });
    // The rows move up as the scroller scrolls.
    rowsTop = 0;
    const rect = Element.prototype.getBoundingClientRect;
    boundingRect = vi
      .spyOn(Element.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: Element) {
        if (this !== rowsElement()) return rect.call(this);
        return new DOMRect(0, rowsTop - scroller.scrollTop, 0, 0);
      });
    scroller = document.createElement("div");
    scroller.dataset.testid = "scroller";
    scroller.style.overflowY = "auto";
    scroller.style.height = `${VIEWPORT_PX}px`;
    // How far it can scroll: the height the tree's rows claim.
    Object.defineProperties(scroller, {
      clientHeight: { configurable: true, get: () => VIEWPORT_PX },
      scrollHeight: {
        configurable: true,
        get: () =>
          rowsTop +
          Number.parseFloat(rowsElement()?.style.height ?? "0") +
          2 * ROW_PX,
      },
    });
    container.append(scroller);
    scrollerRoot = createRoot(scroller);
  });

  afterEach(async () => {
    await act(async () => scrollerRoot.unmount());
    offsetHeight.mockRestore();
    boundingRect.mockRestore();
    vi.unstubAllGlobals();
  });

  async function renderInScroller(find?: FindRequest) {
    const tree = parseJsonTree(JSON.stringify(lists)).root!;
    await act(async () => {
      scrollerRoot.render(<JsonTreeView find={find} root={tree} />);
    });
    return tree;
  }

  function mountedRows(): number {
    return scroller.querySelectorAll("[data-path]").length;
  }

  it("mounts only the rows around the viewport of a long tree", async () => {
    await renderInScroller();
    const tree = scroller.querySelector('[data-testid="json-tree"]');
    expect(tree?.getAttribute("data-virtual")).toBe("true");
    expect(scroller.textContent).toContain('"list0": [');
    expect(mountedRows()).toBeGreaterThan(VIEWPORT_PX / ROW_PX);
    expect(mountedRows()).toBeLessThan(JSON_TREE_VIRTUAL_MIN_ROWS);
    // The list keeps the height of every row, mounted or not.
    const rows = tree!.lastElementChild as HTMLElement;
    expect(Number.parseFloat(rows.style.height)).toBeGreaterThan(800 * ROW_PX);

    // Scrolling mounts the rows that come into view.
    scroller.scrollTop = 400 * ROW_PX;
    await act(async () => {
      scroller.dispatchEvent(new Event("scroll"));
    });
    expect(scroller.textContent).not.toContain('"list0": [');
    expect(mountedRows()).toBeLessThan(JSON_TREE_VIRTUAL_MIN_ROWS);
    const paths = [...scroller.querySelectorAll("[data-path]")].map((row) =>
      row.getAttribute("data-path"),
    );
    expect(paths.some((path) => path?.startsWith("$/3/"))).toBe(true);
  });

  it("keeps the window on the viewport when content above the tree grows", async () => {
    // The virtualizer watches its own elements too; only the observer on
    // the tree hears about it growing.
    const observers: Array<{ callback: () => void; watched: Set<Element> }> =
      [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        private readonly entry: (typeof observers)[number];
        constructor(callback: () => void) {
          this.entry = { callback, watched: new Set() };
          observers.push(this.entry);
        }
        observe(element: Element) {
          this.entry.watched.add(element);
        }
        unobserve() {}
        disconnect() {}
      },
    );
    await renderInScroller();
    const tree = scroller.querySelector('[data-testid="json-tree"]')!;
    const watching = observers.filter((entry) => entry.watched.has(tree));
    expect(watching).toHaveLength(1);
    const indexes = () =>
      [...scroller.querySelectorAll("[data-index]")].map((row) =>
        Number(row.getAttribute("data-index")),
      );

    scroller.scrollTop = 400 * ROW_PX;
    await act(async () => {
      scroller.dispatchEvent(new Event("scroll"));
    });
    expect(indexes()).toContain(405);

    // Two hundred rows' worth opens above the tree, pushing it down while
    // the scroller stays put: the viewport now shows the tree's 200th row.
    rowsTop = 200 * ROW_PX;
    await act(async () => {
      watching[0]!.callback();
    });
    expect(indexes()).toContain(205);
    expect(indexes()).not.toContain(400);
    const rows = rowsElement()!;
    const shown = rows.querySelector<HTMLElement>('[data-index="205"]')!;
    // Placed in the rows' own box, below where the tree now starts.
    expect(shown.style.transform).toBe(`translateY(${205 * ROW_PX}px)`);
  });

  it("drops back to plain rows once folded below the limit", async () => {
    await renderInScroller();
    const button = [...scroller.querySelectorAll("button")].find(
      (item) => item.textContent === "全部折叠",
    )!;
    await act(async () => button.click());
    const tree = scroller.querySelector('[data-testid="json-tree"]');
    expect(tree?.hasAttribute("data-virtual")).toBe(false);
    expect(scroller.textContent).toContain('"list9": [9000, 9001');
  });

  it("moves the window to a find hit far below it", async () => {
    const scrollTo = vi.fn(function (
      this: HTMLElement,
      options: ScrollToOptions,
    ) {
      this.scrollTop = options.top ?? 0;
      this.dispatchEvent(new Event("scroll"));
    });
    scroller.scrollTo = scrollTo as unknown as typeof scroller.scrollTo;
    const scrolled = vi
      .spyOn(Element.prototype, "scrollIntoView")
      .mockImplementation(() => {});
    const onResult = vi.fn();
    // In the ninth list, which starts open, about eight hundred rows down.
    await renderInScroller({
      query: "8077",
      active: 0,
      seq: 1,
      onResult,
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(onResult).toHaveBeenLastCalledWith({ count: 1, capped: false });
    expect(scrollTo).toHaveBeenCalled();
    const active = scroller.querySelector('mark[data-find-active="true"]');
    expect(active?.textContent).toBe("8077");
    expect(active?.closest("[data-path]")?.getAttribute("data-path")).toBe(
      "$/8/77",
    );
    expect(mountedRows()).toBeLessThan(JSON_TREE_VIRTUAL_MIN_ROWS);
    expect(scrolled).toHaveBeenCalled();
    scrolled.mockRestore();
  });
});
