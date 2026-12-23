import { hasNativeHost } from "./presence";
import { call } from "./runtime";

type Region = { x: number; y: number; width: number; height: number };
const excluded = [
  '[data-slot="window-controls"]',
  '[data-slot="window-accessory"]',
  "button",
  "a",
  "input",
  "select",
  "textarea",
  "label",
  "summary",
  "[contenteditable]",
  "[tabindex]",
  "[role=button]",
  "[role=switch]",
  "[role=link]",
  "[data-no-drag]",
  "[no-drag]",
  ".no-drag",
].join(",");

// Subtract the intersection as two full-width strips and two middle strips.
// Keeping fractional CSS pixels lets the host do the final scale conversion.
function subtract(region: Region, hole: DOMRect): Region[] {
  const { x, y, width, height } = region;
  const left = Math.max(x, hole.left);
  const right = Math.min(x + width, hole.right);
  const top = Math.max(y, hole.top);
  const bottom = Math.min(y + height, hole.bottom);
  if (left >= right || top >= bottom) return [region];
  return [
    { x, y, width, height: top - y },
    { x, y: bottom, width, height: y + height - bottom },
    { x, y: top, width: left - x, height: bottom - top },
    { x: right, y: top, width: x + width - right, height: bottom - top },
  ].filter((r) => r.width > 0 && r.height > 0);
}

function noDrag(element: Element) {
  return (
    element.matches(excluded) ||
    getComputedStyle(element).getPropertyValue("--app-region").trim() ===
      "no-drag"
  );
}

export function dragRegions(header: HTMLElement): Region[] {
  const rect = header.getBoundingClientRect();
  const x = Math.max(0, rect.left);
  const y = Math.max(0, rect.top);
  const width = Math.min(window.innerWidth, rect.right) - x;
  const height = Math.min(window.innerHeight, rect.bottom) - y;
  if (width <= 0 || height <= 0 || noDrag(header)) return [];
  let regions = [{ x, y, width, height }];
  for (const element of header.querySelectorAll("*")) {
    if (!noDrag(element)) continue;
    const hole = element.getBoundingClientRect();
    // Drop excess fragments rather than covering interactive controls.
    regions = regions.flatMap((region) => subtract(region, hole)).slice(0, 64);
  }
  return regions;
}

function measurement(regions: Region[]) {
  return {
    regions,
    viewportWidth: window.innerWidth,
    viewportHeight: window.innerHeight,
    devicePixelRatio: window.devicePixelRatio,
  };
}

// The native window has one set of regions. Its writer must outlive a React
// effect so a remount can replace a queued clear while a call is in flight.
class DragReports {
  owner = 0;
  private last = "";
  private sending = false;
  private pending?: { owner: number; bounds: ReturnType<typeof measurement> };

  async report(owner: number, regions: Region[]) {
    if (owner !== this.owner) return;
    this.pending = { owner, bounds: measurement(regions) };
    if (this.sending) return;
    this.sending = true;
    while (this.pending) {
      const update = this.pending;
      this.pending = undefined;
      if (update.owner !== this.owner) continue;
      const key = JSON.stringify(update);
      if (key === this.last) continue;
      try {
        await call("window.dragRegions", update.bounds);
        if (update.owner === this.owner) this.last = key;
      } catch {
        console.error("Unable to update window drag regions");
      }
    }
    this.sending = false;
  }
}

const reports = new WeakMap<Document, DragReports>();

export function observeDragRegions(header: HTMLElement) {
  if (!hasNativeHost()) return;
  const doc = header.ownerDocument;
  const writer = reports.get(doc) ?? new DragReports();
  reports.set(doc, writer);
  const owner = ++writer.owner;
  let stopped = false;
  const current = () => !stopped && owner === writer.owner;
  // ResizeObserver already runs before paint. Waiting another animation
  // frame would leave old hit targets over controls that just moved.
  const update = () => {
    if (current()) void writer.report(owner, dragRegions(header));
  };
  const resize = new ResizeObserver(update);
  const watch = () => {
    if (!current()) return;
    resize.disconnect();
    resize.observe(header);
    for (const element of header.querySelectorAll("*")) resize.observe(element);
    update();
  };
  const mutations = new MutationObserver(watch);
  mutations.observe(header, {
    childList: true,
    subtree: true,
    attributes: true,
  });
  window.addEventListener("resize", update);
  let scale: MediaQueryList;
  const observeScale = () => {
    scale = window.matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`);
    scale.addEventListener("change", onScale, { once: true });
  };
  const onScale = () => {
    if (!current()) return;
    observeScale();
    update();
  };
  observeScale();
  watch();
  return () => {
    if (stopped) return;
    stopped = true;
    scale.removeEventListener("change", onScale);
    mutations.disconnect();
    resize.disconnect();
    window.removeEventListener("resize", update);
    if (owner === writer.owner) void writer.report(owner, []);
  };
}
