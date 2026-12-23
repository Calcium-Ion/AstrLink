// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  invoke,
  isDesktopHost,
  listen,
  hasNativeHost,
  getCurrentWindow,
} from "./index";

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

  it("cancels the transport immediately even before Go registers a service test", async () => {
    const { messages, receive } = desktop();
    const ids = { serviceId: "svc", testId: "test-1" };
    const test = invoke("test_service", { ...ids, input: { model: "m" } });
    const stop = invoke("cancel_service_test", ids);
    // No reply or microtask turn should be needed to interrupt admission.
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
    await expect(test).rejects.toBe("service_test_cancelled");
    receive({ kind: "result", id: "2", value: false });
    await expect(stop).resolves.toBe(true);

    const next = invoke("test_service", { ...ids, input: {} });
    receive({ kind: "result", id: "3", value: "finished" });
    await expect(next).resolves.toBe("finished");
    const late = invoke("cancel_service_test", ids);
    receive({ kind: "result", id: "4", value: false });
    await expect(late).resolves.toBe(false);
    expect(messages.filter((m) => m.kind === "cancel")).toHaveLength(1);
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
    receive({ kind: "result", id: "3", value: false });
    await expect(other).resolves.toBe(false);
    expect(messages.some((m) => m.kind === "cancel")).toBe(false);

    const stop = invoke("cancel_service_test", ids);
    expect(messages.at(-2)).toMatchObject({ kind: "cancel", id: "1" });
    receive({ kind: "result", id: "4", value: true });
    await expect(first).rejects.toBe("service_test_cancelled");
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
    expect(current.messages.at(-2)).toMatchObject({ kind: "cancel", id: "1" });
    current.receive({ kind: "result", id: "2", value: false });
    await expect(next).rejects.toBe("service_test_cancelled");
    await expect(stop).resolves.toBe(true);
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
});
