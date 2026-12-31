// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  invoke,
  isDesktopHost,
  listen,
  hasNativeHost,
  getCurrentWindow,
} from "./index";
import { nativeRuntime } from "./runtime";
import { EditorActivity } from "./update-edits";

function desktop() {
  const messages: Record<string, unknown>[] = [];
  window.__ASTRLINK_NATIVE__ = true;
  window.nsgo = {
    postMessage(raw) {
      messages.push(JSON.parse(raw));
    },
  };
  const receive = (msg: Record<string, unknown>) => {
    window.dispatchEvent(
      new MessageEvent("message", {
        data: JSON.stringify({
          v: 1,
          document: messages[0].document,
          ...msg,
        }),
      }),
    );
  };
  return { messages, receive };
}

afterEach(() => {
  window.dispatchEvent(new Event("pagehide"));
  delete window.__ASTRLINK_WINDOW_LABEL__;
  delete window.__ASTRLINK_NATIVE__;
  delete window.nsgo;
  vi.restoreAllMocks();
});

describe("native host", () => {
  it("requires the marker and a callable NSGo bridge, including for window controls", () => {
    expect(hasNativeHost()).toBe(false);
    expect(() => getCurrentWindow()).toThrow();
    window.nsgo = { postMessage: vi.fn() };
    expect(isDesktopHost()).toBe(false);
    delete window.nsgo;
    window.__ASTRLINK_NATIVE__ = true;
    expect(hasNativeHost()).toBe(false);
    desktop();
    expect(hasNativeHost()).toBe(true);
    expect(isDesktopHost()).toBe(true);
    expect(getCurrentWindow().label).toBe("");
  });

  it("maps arguments, returns values and rejects with message strings", async () => {
    const { messages, receive } = desktop();
    const result = invoke("get_service", { serviceId: "svc" });
    expect(messages[0]).toMatchObject({
      v: 1,
      kind: "ready",
      document: expect.any(String),
    });
    expect(messages[1]).toMatchObject({
      kind: "call",
      method: "Services.GetService",
      document: messages[0].document,
      id: "1",
      args: ["svc"],
    });
    receive({ kind: "result", id: "1", value: { etag: "e", service: {} } });
    await expect(result).resolves.toEqual({ etag: "e", service: {} });
    const failed = invoke("core_status");
    receive({
      kind: "error",
      id: "2",
      code: "command_failed",
      message: "AstrLink is not running",
    });
    await expect(failed).rejects.toBe("AstrLink is not running");
    for (const command of ["no_such_command", "toString"]) {
      await expect(invoke(command)).rejects.toBe(
        "unknown desktop command: " + command,
      );
    }
    expect(messages).toHaveLength(3);
  });

  it("uses the production Connect transport for calls and main-window snapshots", async () => {
    const api = await import("../connect-bridge");
    expect(api.connectAvailable()).toBe(false);
    const { messages, receive } = desktop();
    expect(api.connectAvailable()).toBe(true);
    const handler = vi.fn();
    const stop = api.subscribeConnectSnapshot(handler);
    const result = api.startConnectBatchUpdate("match", ["device"], false);
    expect(messages[1]).toMatchObject({
      method: "Connect.StartBatchUpdate",
      args: ["same_version", ["device"], false],
    });
    receive({
      kind: "result",
      id: messages[1].id,
      value: { strategy: "same_version", devices: [] },
    });
    await expect(result).resolves.toEqual({
      strategy: "same_version",
      devices: [],
    });
    const event = {
      kind: "event",
      name: "connect-snapshot-changed",
      payload: { enabled: true },
    };
    receive(event);
    expect(handler).toHaveBeenCalledWith(event.payload);
    stop();
    receive(event);
    expect(handler).toHaveBeenCalledTimes(1);
    delete window.nsgo;
    expect(api.connectAvailable()).toBe(false);
    expect((await api.getConnectSnapshot()).enabled).toBe(false);
  });

  it("posts one atomic Batch Stop before any owner-scoped cancellation RPC", async () => {
    const { messages, receive } = desktop();
    const ids = ["running", "queued-1", "queued-2"];
    const tests = Promise.allSettled(
      ids.map((testId) =>
        invoke("test_service", { serviceId: "svc", testId, input: {} }),
      ),
    );
    const calls = messages.slice(1);
    expect(calls.map((m) => m.method)).toEqual(
      ids.map(() => "Services.TestService"),
    );
    const stops = Promise.allSettled(
      ids.map((testId) =>
        invoke("cancel_service_test", { serviceId: "svc", testId }),
      ),
    );
    expect(messages).toHaveLength(4);
    await nativeRuntime().transport.flushCancels();

    const header = { v: 1, document: messages[0].document };
    expect(messages.slice(4)).toEqual([
      { ...header, kind: "cancel", ids: calls.map((m) => m.id) },
      ...ids.map((testId, i) => ({
        ...header,
        kind: "call",
        id: String(i + 4),
        method: "Services.CancelServiceTest",
        args: ["svc", testId],
      })),
    ]);
    expect(await tests).toEqual(
      ids.map(() => ({ status: "rejected", reason: "service_test_cancelled" })),
    );
    for (const rpc of messages.slice(5))
      receive({ kind: "result", id: rpc.id, value: false });
    expect(await stops).toEqual(
      ids.map(() => ({ status: "fulfilled", value: true })),
    );
  });

  it("cancels a single test before Go registers it and ignores finished tests", async () => {
    const { messages, receive } = desktop();
    const ids = { serviceId: "svc", testId: "test-1" };
    const test = invoke("test_service", { ...ids, input: { model: "m" } });
    const stop = invoke("cancel_service_test", ids);
    await expect(test).rejects.toBe("service_test_cancelled");
    expect(messages.slice(1)).toMatchObject([
      {
        kind: "call",
        id: "1",
        method: "Services.TestService",
        args: ["svc", { model: "m" }, "test-1"],
      },
      { kind: "cancel", id: "1" },
      {
        kind: "call",
        id: "2",
        method: "Services.CancelServiceTest",
        args: ["svc", "test-1"],
      },
    ]);
    receive({ kind: "result", id: "2", value: false });
    await expect(stop).resolves.toBe(true);

    const next = invoke("test_service", { ...ids, input: {} });
    receive({ kind: "result", id: "3", value: "finished" });
    await expect(next).resolves.toBe("finished");
    const late = invoke("cancel_service_test", ids);
    await nativeRuntime().transport.flushCancels();
    receive({ kind: "result", id: "4", value: false });
    await expect(late).resolves.toBe(false);
    expect(messages.filter((m) => m.kind === "cancel")).toHaveLength(1);
  });

  it("does not release a running slot by RPC if the batch post fails", async () => {
    desktop();
    const ids = ["running", "queued"].map((testId) => ({
      serviceId: "svc",
      testId,
    }));
    const tests = Promise.allSettled(
      ids.map((args) => invoke("test_service", { ...args, input: {} })),
    );
    const post = vi
      .spyOn(window.nsgo!, "postMessage")
      .mockImplementation(() => {
        throw new Error("post failed");
      });
    const stops = await Promise.allSettled(
      ids.map((args) => invoke("cancel_service_test", args)),
    );
    expect(post).toHaveBeenCalledOnce();
    expect(JSON.parse(post.mock.calls[0][0])).toMatchObject({
      kind: "cancel",
      ids: ["1", "2"],
    });
    expect(stops).toEqual(
      ids.map(() => ({
        status: "rejected",
        reason: "Could not send desktop cancellation",
      })),
    );
    expect(await tests).toEqual(
      ids.map(() => ({ status: "rejected", reason: "service_test_cancelled" })),
    );
  });

  it("keeps the original test cancellable after Go rejects a duplicate", async () => {
    const { messages, receive } = desktop();
    const ids = { serviceId: "svc", testId: "shared" };
    const first = invoke("test_service", { ...ids, input: {} });
    const duplicate = invoke("test_service", { ...ids, input: {} });
    receive({
      kind: "error",
      id: "2",
      code: "command_failed",
      message: "service_test_already_running",
    });
    await expect(duplicate).rejects.toBe("service_test_already_running");
    const other = invoke("cancel_service_test", { ...ids, serviceId: "other" });
    await nativeRuntime().transport.flushCancels();
    receive({ kind: "result", id: "3", value: false });
    await expect(other).resolves.toBe(false);
    expect(messages.some((m) => m.kind === "cancel")).toBe(false);

    const stop = invoke("cancel_service_test", ids);
    await expect(first).rejects.toBe("service_test_cancelled");
    expect(messages.at(-2)).toMatchObject({ kind: "cancel", id: "1" });
    receive({ kind: "result", id: "4", value: true });
    await expect(stop).resolves.toBe(true);
  });

  it("isolates service tests across page teardown and immediate ID reuse", async () => {
    const old = desktop();
    const ids = { serviceId: "svc", testId: "test-1" };
    const first = invoke("test_service", { ...ids, input: {} });
    window.dispatchEvent(new Event("pagehide"));
    expect(old.messages.at(-1)).toMatchObject({ kind: "cancel", id: "1" });
    const current = desktop();
    const next = invoke("test_service", { ...ids, input: {} });
    await expect(first).rejects.toBe("service_test_cancelled");
    const stop = invoke("cancel_service_test", ids);
    await expect(next).rejects.toBe("service_test_cancelled");
    expect(current.messages.at(-2)).toMatchObject({ kind: "cancel", id: "1" });
    current.receive({ kind: "result", id: "2", value: false });
    await expect(stop).resolves.toBe(true);
  });

  it("never sends a deferred cancellation RPC through a replacement page", async () => {
    const old = desktop();
    const ids = { serviceId: "svc", testId: "reused" };
    const first = invoke("test_service", { ...ids, input: {} });
    const stop = invoke("cancel_service_test", ids);
    window.dispatchEvent(new Event("pagehide"));
    const current = desktop();
    const next = invoke("test_service", { ...ids, input: {} });
    await expect(first).rejects.toBe("service_test_cancelled");
    await expect(stop).rejects.toBe("Desktop page closed");
    expect(old.messages.slice(2)).toMatchObject([{ kind: "cancel", id: "1" }]);
    expect(current.messages).toHaveLength(2);
    current.receive({ kind: "result", id: "1", value: "ok" });
    await expect(next).resolves.toBe("ok");
  });

  it("wraps payloads and unsubscribes idempotently", async () => {
    const { receive } = desktop();
    const handler = vi.fn();
    const unlisten = await listen("theme-preference-changed", handler);
    const fire = () =>
      receive({
        kind: "event",
        name: "theme-preference-changed",
        payload: "dark",
      });
    fire();
    expect(handler).toHaveBeenCalledWith({ payload: "dark" });
    unlisten();
    unlisten();
    fire();
    expect(handler).toHaveBeenCalledOnce();
    await expect(listen("no-such-event", handler)).rejects.toThrow(
      "unknown desktop event",
    );
  });

  it("answers an update probe for the current document and fails closed before the main editor is ready", () => {
    const { messages, receive } = desktop();
    window.__ASTRLINK_WINDOW_LABEL__ = "main";
    nativeRuntime();
    receive({ kind: "event", name: "window:update-probe", payload: "probe-1" });
    const reply = messages.at(-1)!;
    expect(reply).toMatchObject({
      method: "window.control",
      args: [{ action: "updateProbe", probe: "probe-1", dirty: true }],
    });
    receive({ kind: "result", id: reply.id, value: {} });
  });

  it("defers for nested drafts and locks input before acknowledging commitment", async () => {
    const { messages, receive } = desktop();
    window.__ASTRLINK_WINDOW_LABEL__ = "main";
    nativeRuntime();
    const activity = new EditorActivity(async () => {});
    const stop = activity.watch();
    await Promise.resolve();
    const dialog = document.createElement("div");
    dialog.setAttribute("role", "dialog");
    const lock = (id: string, dirty: boolean) => {
      receive({ kind: "event", name: "window:update-lock", payload: id });
      const sent = messages.at(-1)!;
      expect(sent).toMatchObject({
        method: "window.control",
        args: [{ action: "updateProbe", probe: id, dirty }],
      });
      receive({ kind: "result", id: sent.id, value: {} });
    };
    try {
      document.body.append(dialog);
      lock("draft", true);
      expect(document.documentElement.hasAttribute("inert")).toBe(false);
      dialog.remove();
      lock("clean", false);
      expect(document.documentElement.hasAttribute("inert")).toBe(true);
      receive({
        kind: "event",
        name: "window:update-unlock",
        payload: "draft",
      });
      expect(document.documentElement.hasAttribute("inert")).toBe(true);
      receive({
        kind: "event",
        name: "window:update-unlock",
        payload: "clean",
      });
      expect(document.documentElement.hasAttribute("inert")).toBe(false);
    } finally {
      dialog.remove();
      stop();
    }
  });

  it("uses the preload label, window controls and live focus/resize events", async () => {
    const { messages, receive } = desktop();
    window.__ASTRLINK_WINDOW_LABEL__ = "tray-popover";
    const app = getCurrentWindow();
    expect(app.label).toBe("tray-popover");
    for (const action of [
      "isFocused",
      "isFullscreen",
      "isMaximized",
      "close",
      "minimize",
      "toggleMaximize",
    ] as const) {
      const result = app[action]();
      const sent = messages.at(-1)!;
      expect(sent).toMatchObject({
        method: "window.control",
        args: [{ action }],
      });
      const query = action.startsWith("is");
      receive({
        kind: "result",
        id: sent.id,
        value: query ? { bool: true } : {},
      });
      await expect(result).resolves.toBe(query ? true : undefined);
    }
    const focus = vi.fn();
    const resize = vi.fn();
    const off = await app.onFocusChanged(focus);
    const unresize = await app.onResized(resize);
    receive({ kind: "event", name: "window:focus", payload: false });
    receive({ kind: "event", name: "window:resized", payload: {} });
    expect(focus).toHaveBeenCalledWith({ payload: false });
    expect(resize).toHaveBeenCalledOnce();
    off();
    unresize();
    await expect(app.isFocused()).resolves.toBe(false);
    expect(messages).toHaveLength(7);
  });

  it("disposes the old page and ignores stale replies even if IDs repeat", async () => {
    const old = desktop();
    const listener = vi.fn();
    await listen("tray:navigate", listener);
    const previous = invoke("core_status");
    window.dispatchEvent(new Event("pagehide"));
    await expect(previous).rejects.toBe("Desktop page closed");
    expect(old.messages.at(-1)).toMatchObject({ kind: "cancel", id: "1" });
    const current = desktop();
    const result = invoke("core_status");
    expect(old.messages[0].document).not.toBe(current.messages[0].document);
    old.receive({ kind: "result", id: "1", value: "stale" });
    current.receive({ kind: "event", name: "tray:navigate", payload: {} });
    current.receive({ kind: "result", id: "1", value: "ok" });
    await expect(result).resolves.toBe("ok");
    expect(listener).not.toHaveBeenCalled();
  });

  it("buffers plugin-approval-finished events arriving before any listener subscribes", async () => {
    const { receive } = desktop();
    nativeRuntime();
    receive({
      kind: "event",
      name: "plugin-approval-finished",
      payload: { id: "early-1", key: "notes", approved: true },
    });
    const received: unknown[] = [];
    const unlisten = await listen("plugin-approval-finished", (e) => {
      received.push(e.payload);
    });
    expect(received).toEqual([{ id: "early-1", key: "notes", approved: true }]);
    // Subsequent subscriber does not replay already drained buffer, and live events deliver once.
    receive({
      kind: "event",
      name: "plugin-approval-finished",
      payload: { id: "live-2", key: "notes", approved: false },
    });
    expect(received).toEqual([
      { id: "early-1", key: "notes", approved: true },
      { id: "live-2", key: "notes", approved: false },
    ]);
    unlisten();
  });
});
