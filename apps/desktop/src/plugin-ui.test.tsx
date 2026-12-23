// @vitest-environment happy-dom

import { act, StrictMode, type ComponentType } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  asset: vi.fn(),
  web: false,
  listPlugins: vi.fn(),
  getPluginHostSettings: vi.fn(),
  getPlugin: vi.fn(),
  updatePlugin: vi.fn(),
  callPluginUi: vi.fn(),
  warning: vi.fn(),
}));

vi.mock("./edition", () => ({
  get isWebEdition() {
    return mocks.web;
  },
}));
vi.mock("./native-host/runtime", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./native-host/runtime")>()),
  call: mocks.asset,
}));
vi.mock("./bridge", () => ({
  listPlugins: mocks.listPlugins,
  getPluginHostSettings: mocks.getPluginHostSettings,
  getPlugin: mocks.getPlugin,
  updatePlugin: mocks.updatePlugin,
  callPluginUi: mocks.callPluginUi,
}));
vi.mock("./notify", () => ({
  notify: {
    warning: mocks.warning,
    info: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
}));

import {
  PluginSlot,
  PluginUiLoader,
  pluginClientURL,
  pluginOfScript,
  pluginUi,
  setPluginUiSafeMode,
  type PluginClientHost,
} from "./plugin-ui";

type Sdk = {
  registerSlot: (
    slot: string,
    component: ComponentType<{ context: unknown }>,
    options?: { title?: string },
  ) => () => void;
  call: (name: string, input?: unknown) => Promise<unknown>;
  t: (texts: Record<string, string>, vars?: Record<string, unknown>) => string;
};

let root: Root;
let container: HTMLDivElement;
/** What each plugin's code does once loaded, by key. */
let plugins: Record<string, (client: PluginClientHost) => void>;
let appended: string[];
const loadingKey = "astrlink:plugin-ui-loading";

function delayAsset() {
  let release!: () => void;
  mocks.asset.mockReturnValueOnce(
    new Promise((resolve) => {
      release = () =>
        resolve({ content: "script", mimeType: "text/javascript" });
    }),
  );
  return release;
}

function list(...entries: { key: string; version?: string }[]) {
  return {
    directory: "/data/plugins",
    plugins: entries.map(({ key, version }) => ({
      key,
      name: key.toUpperCase(),
      version: "1.0.0",
      source: "directory",
      enabled: true,
      state: "loaded",
      requested_capabilities: ["ui.code"],
      granted_capabilities: ["ui.code"],
      needs_network: false,
      ...(version ? { ui_version: version } : {}),
    })),
  };
}

async function settle() {
  await act(async () => {
    for (let index = 0; index < 5; index++) await Promise.resolve();
  });
}

describe("plugin interfaces", () => {
  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    localStorage.clear();
    plugins = {};
    appended = [];
    mocks.web = false;
    mocks.asset.mockResolvedValue({
      content: "script",
      mimeType: "text/javascript",
    });
    let nextID = 0;
    vi.spyOn(URL, "createObjectURL").mockImplementation(
      () => "blob:test-" + ++nextID,
    );
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    mocks.getPluginHostSettings.mockResolvedValue({ web_ui: false });
    mocks.updatePlugin.mockResolvedValue({ config: {} });
    // The window "loads" a script by running what the plugin's code would.
    const append = HTMLHeadElement.prototype.append;
    vi.spyOn(document.head, "append").mockImplementation(function (
      this: HTMLHeadElement,
      ...nodes: (Node | string)[]
    ) {
      for (const node of nodes) {
        if (node instanceof HTMLScriptElement && node.dataset.plugin) {
          const key = node.dataset.plugin;
          appended.push(node.src);
          queueMicrotask(() => {
            const code = plugins[key] as
              | ((client: PluginClientHost) => void)
              | undefined;
            if (code) window.__astrlinkPlugins?.define(key, code);
            node.dispatchEvent(new Event(code ? "load" : "error"));
          });
          continue;
        }
        append.call(this, node);
      }
    });
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    vi.useRealTimers();
    container.remove();
    for (const key of Object.keys(pluginUi.get().loaded)) pluginUi.drop(key);
    vi.restoreAllMocks();
  });

  async function render() {
    await act(async () => {
      root.render(
        <>
          <PluginUiLoader isReady onNavigate={() => {}} sessionKey="core-1" />
          <PluginSlot name="overview.widget" />
        </>,
      );
    });
    await settle();
  }

  it("loads a plugin's code, which registers its components and calls its backend", async () => {
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    mocks.callPluginUi.mockResolvedValue({ count: 3 });
    let sdk: Sdk | null = null;
    plugins.notes = (client) => {
      sdk = client.module("@astrlink/plugin/client") as Sdk;
      const react = client.module("react") as typeof import("react");
      expect(typeof react.useState).toBe("function");
      sdk.registerSlot(
        "overview.widget",
        () => <p data-testid="notes-widget">notes</p>,
        { title: "Notes" },
      );
    };
    await render();
    expect(appended).toEqual(["blob:test-1"]);
    expect(mocks.asset).toHaveBeenCalledWith("plugin.asset", {
      key: "notes",
      file: "client.js",
      version: "v1",
    });
    expect(pluginOfScript(appended[0])).toBe("notes");
    expect(
      container.querySelector('[data-testid="notes-widget"]')?.textContent,
    ).toBe("notes");
    expect(
      container
        .querySelector('[data-plugin="notes"]')
        ?.getAttribute("aria-label"),
    ).toBe("Notes");
    expect(await sdk!.call("count", { day: 1 })).toEqual({ count: 3 });
    expect(mocks.callPluginUi).toHaveBeenCalledWith("notes", "count", {
      day: 1,
    });
    expect(
      sdk!.t({ en: "{{n}} notes", "zh-CN": "{{n}} 条笔记" }, { n: 2 }),
    ).toBe("2 条笔记");
    expect(() => sdk!.registerSlot("nowhere", () => null)).toThrow(
      "unknown slot",
    );

    // Turned off in Core, its components go.
    mocks.listPlugins.mockResolvedValue(list({ key: "notes" }));
    await act(async () => pluginUi.refresh());
    await settle();
    expect(container.querySelector('[data-testid="notes-widget"]')).toBeNull();
    expect(pluginOfScript(appended[0])).toBeNull();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith(appended[0]);
  });

  it("keeps a failing component to itself and turns an interface off that keeps failing", async () => {
    mocks.listPlugins.mockResolvedValue(
      list({ key: "broken", version: "v1" }, { key: "fine", version: "v1" }),
    );
    vi.spyOn(console, "error").mockImplementation(() => {});
    plugins.broken = (client) => {
      const sdk = client.module("@astrlink/plugin/client") as Sdk;
      for (let index = 0; index < 3; index++)
        sdk.registerSlot("overview.widget", () => {
          throw new Error("kaput");
        });
    };
    plugins.fine = (client) => {
      (client.module("@astrlink/plugin/client") as Sdk).registerSlot(
        "overview.widget",
        () => <p data-testid="fine-widget">fine</p>,
      );
    };
    await render();
    await settle();
    // Three failures within a minute: the broken interface is turned off.
    expect(mocks.updatePlugin).toHaveBeenCalledWith("broken", {
      ui_enabled: false,
    });
    expect(mocks.warning).toHaveBeenCalledWith(
      expect.stringContaining("BROKEN"),
    );
    expect(
      pluginUi.get().entries.some((entry) => entry.plugin === "broken"),
    ).toBe(false);
    expect(
      container.querySelector('[data-testid="fine-widget"]'),
    ).not.toBeNull();
  });

  it("loads nothing in safe mode, and enters it after a start that did not finish loading", async () => {
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    plugins.notes = (client) =>
      (client.module("@astrlink/plugin/client") as Sdk).registerSlot(
        "overview.widget",
        () => <p data-testid="notes-widget">notes</p>,
      );
    localStorage.setItem("astrlink:plugin-ui-loading", String(Date.now()));
    await render();
    expect(pluginUi.get().safeMode).toBe("crashed");
    expect(mocks.warning).toHaveBeenCalled();
    expect(appended).toEqual([]);

    await act(async () => setPluginUiSafeMode(false));
    await settle();
    expect(
      container.querySelector('[data-testid="notes-widget"]'),
    ).not.toBeNull();

    await act(async () => setPluginUiSafeMode(true));
    expect(container.querySelector('[data-testid="notes-widget"]')).toBeNull();
    expect(localStorage.getItem("astrlink:plugin-ui-safe-mode")).toBe("1");
    await act(async () => setPluginUiSafeMode(false));
    await settle();
  });

  it("ignores a superseded asset and revokes the old URL without dropping the new version", async () => {
    vi.spyOn(Date, "now").mockReturnValue(Date.now());
    const release = delayAsset();
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    plugins.notes = () => {};
    await render();
    const old = localStorage.getItem(loadingKey);
    expect(old).toBeTruthy();
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v2" }));
    await act(async () => pluginUi.refresh());
    await settle();
    const current = localStorage.getItem(loadingKey);
    expect(current).toBeTruthy();
    expect(current).not.toBe(old);
    release();
    await settle();
    expect(localStorage.getItem(loadingKey)).toBe(current);
    expect(appended).toEqual(["blob:test-1"]);
    expect(pluginUi.get().loaded.notes).toBe("v2");
    expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:test-2");
    expect(pluginOfScript("blob:test-1")).toBe("notes");
  });

  it("loads all bundles with at most three asset requests in flight", async () => {
    const keys = ["one", "two", "three", "four", "five", "six", "seven"];
    mocks.listPlugins.mockResolvedValue(
      list(...keys.map((key) => ({ key, version: "v1" }))),
    );
    const replies = keys.map(() => delayAsset());
    for (const key of keys) plugins[key] = () => {};
    await render();
    expect(mocks.asset).toHaveBeenCalledTimes(3);
    for (const [i, reply] of replies.entries()) {
      await act(async () => reply());
      await settle();
      expect(mocks.asset).toHaveBeenCalledTimes(Math.min(i + 4, keys.length));
    }
    expect(Object.keys(pluginUi.get().loaded)).toEqual(keys);
  });

  it("shares the asset limit across refreshes and skips canceled waiters", async () => {
    const keys = ["one", "two", "three", "four", "five"];
    mocks.listPlugins.mockResolvedValue(
      list(...keys.map((key) => ({ key, version: "v1" }))),
    );
    const [first, second, third] = [delayAsset(), delayAsset(), delayAsset()];
    await render();
    plugins.next = () => {};
    mocks.listPlugins.mockResolvedValue(list({ key: "next", version: "v2" }));
    await act(async () => pluginUi.refresh());
    await settle();
    expect(mocks.asset).toHaveBeenCalledTimes(3);
    await act(async () => second());
    await settle();
    expect(mocks.asset.mock.calls.map(([, asset]) => asset.key)).toEqual([
      "one",
      "two",
      "three",
      "next",
    ]);
    first();
    third();
    await settle();
    expect(pluginUi.get().loaded).toEqual({ next: "v2" });
    expect(appended).toHaveLength(1);
  });

  it.each(["disabled", "empty", "list error", "unmount", "manual safe mode"])(
    "clears an interrupted load on %s before a clean restart",
    async (reason) => {
      const release = delayAsset();
      mocks.listPlugins.mockResolvedValue(
        list({ key: "notes", version: "v1" }),
      );
      await render();
      expect(localStorage.getItem(loadingKey)).toBeTruthy();
      mocks.listPlugins.mockResolvedValue(list());
      if (reason === "unmount") {
        await act(async () => root.render(null));
      } else if (reason === "manual safe mode") {
        await act(async () => setPluginUiSafeMode(true));
      } else {
        if (reason === "disabled")
          mocks.listPlugins.mockResolvedValueOnce(list({ key: "notes" }));
        if (reason === "list error")
          mocks.listPlugins.mockRejectedValueOnce(new Error("offline"));
        await act(async () => pluginUi.refresh());
      }
      expect(localStorage.getItem(loadingKey)).toBeNull();
      release();
      await settle();
      expect(appended).toEqual([]);
      await act(async () => root.render(null));
      localStorage.removeItem("astrlink:plugin-ui-safe-mode");
      await render();
      expect(pluginUi.get().safeMode).toBe("off");
      expect(mocks.warning).not.toHaveBeenCalled();
    },
  );

  it("clears a settling load on a no-op refresh without fetching it again", async () => {
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    plugins.notes = () => {};
    await render();
    expect(localStorage.getItem(loadingKey)).toBeTruthy();
    await act(async () => pluginUi.refresh());
    await settle();
    expect(localStorage.getItem(loadingKey)).toBeNull();
    expect(mocks.asset).toHaveBeenCalledOnce();
    expect(pluginUi.get().loaded.notes).toBe("v1");
  });

  it("allows only the latest load's settle timer to clear its marker", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    plugins.notes = () => {};
    await render();
    const release = delayAsset();
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v2" }));
    await act(async () => pluginUi.refresh());
    const current = localStorage.getItem(loadingKey);
    expect(current).toBeTruthy();
    vi.advanceTimersByTime(10_000);
    expect(localStorage.getItem(loadingKey)).toBe(current);
    await act(async () => release());
    await settle();
    vi.advanceTimersByTime(9_999);
    expect(localStorage.getItem(loadingKey)).toBe(current);
    vi.advanceTimersByTime(1);
    expect(localStorage.getItem(loadingKey)).toBeNull();
  });

  it("detects the marker left by a crashed renderer even with StrictMode effect replay", async () => {
    const release = delayAsset();
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    await render();
    const interrupted = localStorage.getItem(loadingKey);
    expect(interrupted).toBeTruthy();
    await act(async () => root.render(null));
    release();
    await settle();
    // Restore exactly the persistent state at the moment of the crash.
    localStorage.setItem(loadingKey, interrupted!);
    await act(async () =>
      root.render(
        <StrictMode>
          <PluginUiLoader isReady onNavigate={() => {}} sessionKey="core-2" />
        </StrictMode>,
      ),
    );
    expect(pluginUi.get().safeMode).toBe("crashed");
    expect(localStorage.getItem(loadingKey)).toBeNull();
    expect(mocks.warning).toHaveBeenCalledOnce();
    expect(mocks.asset).toHaveBeenCalledOnce();
    expect(appended).toEqual([]);
  });

  it("keeps same-origin web loading without desktop globals", async () => {
    mocks.web = true;
    mocks.getPluginHostSettings.mockResolvedValue({ web_ui: true });
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    plugins.notes = () => {};
    await render();
    expect(appended[0]).toContain("/control/v1/plugins/notes/client.js?v=v1");
    await expect(pluginClientURL("notes", "v 1")).resolves.toBe(
      "/control/v1/plugins/notes/client.js?v=v%201",
    );
    expect(pluginOfScript(appended[0])).toBe("notes");
    expect(pluginOfScript("https://example.com/app.js")).toBeNull();
    expect(mocks.asset).not.toHaveBeenCalled();
    expect(URL.createObjectURL).not.toHaveBeenCalled();
  });

  it("does not install a rejected asset and releases failed scripts", async () => {
    mocks.asset.mockRejectedValueOnce(new Error("unauthorized"));
    mocks.listPlugins.mockResolvedValue(list({ key: "notes", version: "v1" }));
    vi.spyOn(console, "error").mockImplementation(() => {});
    await render();
    expect(appended).toEqual([]);
    await act(async () => pluginUi.refresh());
    await settle();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:test-1");
    expect(pluginUi.get().loaded).toEqual({});
  });
});
