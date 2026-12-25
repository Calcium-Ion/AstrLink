import { events } from "./bindings";
import { call, event, nativeRuntime } from "./runtime";
import { hasNativeHost } from "./presence";
import type { Event, UnlistenFn } from "./event";

declare global {
  interface Window {
    __ASTRLINK_WINDOW_LABEL__?: string;
  }
}

export interface CurrentWindow {
  /** The WebView window's role, such as main or trajectory-inspector-N. */
  readonly label: string;
  close(): Promise<void>;
  minimize(): Promise<void>;
  toggleMaximize(): Promise<void>;
  isFocused(): Promise<boolean>;
  isFullscreen(): Promise<boolean>;
  isMaximized(): Promise<boolean>;
  /** Calls handler after the window was resized or changed state. */
  onResized(handler: () => void): Promise<UnlistenFn>;
  onFocusChanged(handler: (event: Event<boolean>) => void): Promise<UnlistenFn>;
}

type Action =
  | "close"
  | "minimize"
  | "toggleMaximize"
  | "isFocused"
  | "isMaximized"
  | "isFullscreen";

const focusChanged = event<boolean>("window:focus");

async function control(action: Action) {
  return call<{ bool?: boolean }>("window.control", { action });
}

async function state(action: Action): Promise<boolean> {
  const result = await control(action);
  if (typeof result.bool !== "boolean") throw new Error("Invalid window state");
  return result.bool;
}

const appWindow: CurrentWindow = {
  get label() {
    return window.__ASTRLINK_WINDOW_LABEL__ ?? "";
  },
  async close() {
    await control("close");
  },
  async minimize() {
    await control("minimize");
  },
  async toggleMaximize() {
    await control("toggleMaximize");
  },
  async isFocused() {
    const runtime = nativeRuntime();
    if (runtime.focused !== undefined) return runtime.focused;
    const focused = await state("isFocused");
    // A focus transition while the read was in flight is more recent.
    return runtime.focused ?? focused;
  },
  isFullscreen: () => state("isFullscreen"),
  isMaximized: () => state("isMaximized"),
  onResized: async (handler) => events.windowResized.on(() => handler()),
  onFocusChanged: async (handler) =>
    focusChanged.on((focused) => {
      if (typeof focused === "boolean") handler({ payload: focused });
    }),
};

/** Returns the window hosting the page; throws outside the desktop app. */
export function getCurrentWindow(): CurrentWindow {
  if (!hasNativeHost())
    throw new Error("not running in the AstrLink desktop app");
  return appWindow;
}
