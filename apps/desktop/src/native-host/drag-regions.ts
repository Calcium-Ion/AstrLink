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

export function observeDragRegions(header: HTMLElement) {
  if (!hasNativeHost()) return;
  let last = "";
  let sending = false;
  let pending: ReturnType<typeof measurement> | undefined;

  // Serialize updates so a slow native resize cannot overwrite newer bounds.
  const report = async (regions: Region[]) => {
    pending = measurement(regions);
    if (sending) return;
    sending = true;
    while (pending) {
      const update = pending;
      pending = undefined;
      const key = JSON.stringify(update);
      if (key === last) continue;
      try {
        await call("window.dragRegions", update);
        last = key;
      } catch {
        console.error("Unable to update window drag regions");
      }
    }
    sending = false;
  };
  // ResizeObserver already runs before paint. Waiting another animation
  // frame would leave old hit targets over controls that just moved.
  const update = () => void report(dragRegions(header));
  const resize = new ResizeObserver(update);
  const watch = () => {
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
    observeScale();
    update();
  };
  observeScale();
  watch();
  return () => {
    scale.removeEventListener("change", onScale);
    mutations.disconnect();
    resize.disconnect();
    window.removeEventListener("resize", update);
    if (last || sending) void report([]);
  };
}
