import { updateProbeDirty } from "./update-edits";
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

const BUFFERED_EVENTS = new Set(["plugin-approval-finished"]);
const BUFFERED_EVENT_LIMIT = 32;

type Runtime = {
  transport: Transport;
  focused?: boolean;
  subscriberCount: Map<string, number>;
  buffered: Map<string, unknown[]>;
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
  const runtime: Runtime = {
    transport,
    subscriberCount: new Map(),
    buffered: new Map(),
  };
  let editorLock: { id: string; timer: number } | undefined;
  const unlock = (id: unknown) => {
    if (!editorLock || editorLock.id !== id) return;
    window.clearTimeout(editorLock.timer);
    document.documentElement.removeAttribute("inert");
    editorLock = undefined;
  };
  const probeEditors = (probe: unknown, lock: boolean) => {
    if (typeof probe !== "string") return;
    let dirty = updateProbeDirty(window.__ASTRLINK_WINDOW_LABEL__);
    if (lock && !dirty) {
      const root = document.documentElement;
      dirty = editorLock !== undefined || root.hasAttribute("inert");
      if (!dirty) {
        // Stop further edits in the same event turn as the clean reply.
        // Restore input if the host disappears before releasing its lock.
        root.setAttribute("inert", "");
        editorLock = {
          id: probe,
          timer: window.setTimeout(() => unlock(probe), 60_000),
        };
        dirty = updateProbeDirty(window.__ASTRLINK_WINDOW_LABEL__);
      }
    }
    void transport
      .request("window.control", [{ action: "updateProbe", probe, dirty }])
      .catch(() => {
        // A missing reply defers the install. The host releases partial locks.
      });
  };
  transport.on("window:update-probe", (probe) => probeEditors(probe, false));
  transport.on("window:update-lock", (probe) => probeEditors(probe, true));
  transport.on("window:update-unlock", unlock);
  transport.on("window:focus", (value) => {
    if (typeof value === "boolean") runtime.focused = value;
  });
  for (const name of BUFFERED_EVENTS) {
    transport.on(name, (value) => {
      if ((runtime.subscriberCount.get(name) ?? 0) > 0) return;
      const queue = runtime.buffered.get(name) ?? [];
      if (queue.length >= BUFFERED_EVENT_LIMIT) queue.shift();
      queue.push(value);
      runtime.buffered.set(name, queue);
    });
  }
  const receive = (e: MessageEvent) => {
    // NSGo dispatches a MessageEvent directly. Ignore window.postMessage
    // traffic from frames, other windows and the browser.
    if (e.source === null) transport.receive(e.data);
  };
  const close = () => {
    unlock(editorLock?.id);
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
      const runtime = nativeRuntime();
      if (!BUFFERED_EVENTS.has(name)) {
        return runtime.transport.on(name, (value) => listener(value as T));
      }
      runtime.subscriberCount.set(
        name,
        (runtime.subscriberCount.get(name) ?? 0) + 1,
      );
      let active = true;
      const unlisten = runtime.transport.on(name, (value) =>
        listener(value as T),
      );
      const queued = runtime.buffered.get(name);
      if (queued && queued.length > 0) {
        runtime.buffered.delete(name);
        for (const payload of queued) {
          if (!active) break;
          listener(payload as T);
        }
      }
      return () => {
        if (!active) return;
        active = false;
        const count = (runtime.subscriberCount.get(name) ?? 1) - 1;
        if (count <= 0) runtime.subscriberCount.delete(name);
        else runtime.subscriberCount.set(name, count);
        unlisten();
      };
    },
  };
}
