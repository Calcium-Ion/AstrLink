// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";
import { dragRegions, observeDragRegions } from "./drag-regions";

const call = vi.hoisted(() => vi.fn());
vi.mock("./runtime", async (original) => ({
  ...(await original<typeof import("./runtime")>()),
  call,
}));

function rect(
  element: Element,
  x: number,
  y: number,
  width: number,
  height: number,
) {
  vi.spyOn(element, "getBoundingClientRect").mockReturnValue(
    new DOMRect(x, y, width, height),
  );
}

function chrome() {
  const header = document.createElement("header");
  document.body.append(header);
  rect(header, 0, 0, 500, 36);
  return header;
}

afterEach(() => {
  call.mockReset();
  document.body.replaceChildren();
  delete window.nsgo;
  delete window.__ASTRLINK_NATIVE__;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("excludes both control groups, an accessory and partial-height controls", () => {
  const header = chrome();
  header.innerHTML =
    '<div data-slot="window-controls"></div><div data-slot="window-accessory"></div><div data-slot="window-controls"></div><button>Pin</button>';
  rect(header.children[0], -12, 0, 52, 36);
  rect(header.children[1], 300.5, 0, 100, 36);
  rect(header.children[2], 400, 0, 100, 36);
  rect(header.children[3], 100, 4, 30, 26);
  expect(dragRegions(header)).toEqual([
    { x: 40, y: 0, width: 260.5, height: 4 },
    { x: 40, y: 30, width: 260.5, height: 6 },
    { x: 40, y: 4, width: 60, height: 26 },
    { x: 130, y: 4, width: 170.5, height: 26 },
  ]);
});

it.each([
  "data-no-drag",
  "no-drag",
  'class="no-drag"',
  'style="--app-region: no-drag"',
  'role="switch"',
  'contenteditable="true"',
])("honors %s", (attr) => {
  const header = chrome();
  header.innerHTML = "<span " + attr + "></span>";
  rect(header.children[0], 0, 0, 52, 36);
  expect(dragRegions(header)).toEqual([
    { x: 52, y: 0, width: 448, height: 36 },
  ]);
});

it("skips browser previews and clears hidden title bars", () => {
  const header = chrome();
  rect(header, 0, 0, 0, 0);
  expect(dragRegions(header)).toEqual([]);
  expect(observeDragRegions(header)).toBeUndefined();
  expect(call).not.toHaveBeenCalled();
});

it("coalesces resize callbacks, reports viewport metrics and clears the last measurement", async () => {
  window.__ASTRLINK_NATIVE__ = true;
  window.nsgo = { postMessage: vi.fn() };
  let resized!: () => void;
  const disconnect = vi.fn();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(callback: () => void) {
        resized = callback;
      }
      observe = vi.fn();
      disconnect = disconnect;
    },
  );
  const header = chrome();
  const stop = observeDragRegions(header)!;
  resized();
  resized();
  expect(call).toHaveBeenCalledOnce();
  await Promise.resolve();
  expect(call).toHaveBeenCalledWith("window.dragRegions", {
    viewportWidth: window.innerWidth,
    viewportHeight: window.innerHeight,
    devicePixelRatio: window.devicePixelRatio,
    regions: [{ x: 0, y: 0, width: 500, height: 36 }],
  });
  rect(header, 0, 0, 340, 36);
  resized();
  await Promise.resolve();
  expect(call.mock.lastCall![1].regions[0].width).toBe(340);
  stop();
  expect(disconnect).toHaveBeenCalled();
  expect(call.mock.lastCall![1].regions).toEqual([]);
  await Promise.resolve();
});

it("keeps remounted StrictMode regions when the first mount replies late", async () => {
  window.__ASTRLINK_NATIVE__ = true;
  window.nsgo = { postMessage: vi.fn() };
  let reply!: () => void;
  const delayed = new Promise<void>((resolve) => {
    reply = resolve;
  });
  call.mockReturnValueOnce(delayed);
  const header = chrome();
  const unmount = observeDragRegions(header)!;
  unmount();
  rect(header, 0, 0, 410, 36);
  const stop = observeDragRegions(header)!;
  expect(call).toHaveBeenCalledOnce();
  reply();
  await delayed;
  await Promise.resolve();
  expect(call.mock.calls.map(([, update]) => update.regions)).toEqual([
    [{ x: 0, y: 0, width: 500, height: 36 }],
    [{ x: 0, y: 0, width: 410, height: 36 }],
  ]);
  stop();
  expect(call.mock.lastCall![1].regions).toEqual([]);
  await Promise.resolve();
});

it("ignores an older observer's cleanup after a new owner has mounted", async () => {
  window.__ASTRLINK_NATIVE__ = true;
  window.nsgo = { postMessage: vi.fn() };
  const old = observeDragRegions(chrome())!;
  await Promise.resolve();
  const stop = observeDragRegions(chrome())!;
  await Promise.resolve();
  old();
  await Promise.resolve();
  expect(call).toHaveBeenCalledTimes(2);
  expect(call.mock.lastCall![1].regions).toHaveLength(1);
  stop();
  await Promise.resolve();
});
