import { Transport } from "./transport";

declare global {
  interface Window {
    __ASTRLINK_NATIVE__?: boolean;
    nsgo?: { postMessage(message: string): void };
  }
}

// Check the preload marker as well as the transport. Browser pages can
// contain an unrelated object named nsgo.
export function nativeBridge() {
  if (
    typeof window !== "undefined" &&
    window.__ASTRLINK_NATIVE__ === true &&
    typeof window.nsgo?.postMessage === "function"
  )
    return window.nsgo;
}

type Runtime = {
  transport: Transport;
  focused?: boolean;
};

let current: Runtime | undefined;

export function nativeRuntime(): Runtime {
  const bridge = nativeBridge();
  if (!bridge) throw new Error("not running in the AstrLink desktop app");
  if (current) return current;

  // getRandomValues also works on custom WebView schemes without randomUUID.
  const id = Array.from(window.crypto.getRandomValues(new Uint32Array(4))).join(
    "-",
  );
  const transport = new Transport(id, (raw) => bridge.postMessage(raw));
  const runtime: Runtime = { transport };
  transport.on("window:focus", (value) => {
    if (typeof value === "boolean") runtime.focused = value;
  });
  const receive = (e: MessageEvent) => {
    // NSGo dispatches a MessageEvent directly. Ignore window.postMessage
    // traffic from frames, other windows and the browser.
    if (e.source === null) transport.receive(e.data);
  };
  const close = () => {
    window.removeEventListener("message", receive);
    window.removeEventListener("pagehide", close);
    transport.dispose();
    current = undefined;
  };
  window.addEventListener("message", receive);
  window.addEventListener("pagehide", close);
  current = runtime;
  try {
    transport.ready();
  } catch {
    close();
    throw new Error("Could not initialize desktop messaging");
  }
  return runtime;
}

export async function call<T>(method: string, ...args: unknown[]): Promise<T> {
  return nativeRuntime().transport.request<T>(method, args);
}

export interface HostEvent<T> {
  on(listener: (value: T) => void): () => void;
}

export function event<T>(name: string): HostEvent<T> {
  return {
    on(listener) {
      return nativeRuntime().transport.on(name, (value) =>
        listener(value as T),
      );
    },
  };
}
