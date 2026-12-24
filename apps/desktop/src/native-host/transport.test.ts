import { afterEach, expect, it, vi } from "vitest";
import {
  CHUNK_BYTES,
  chunk,
  chunkBytes,
  INLINE_LIMIT,
  MAX_ACTIVE_CALLS,
  MAX_TRANSFERS,
  TRANSFER_TIMEOUT,
  type Chunk,
  type Outbound,
} from "./protocol";
import { Transport } from "./transport";

const wire = (msg: unknown) =>
  JSON.stringify({ v: 1, document: "d", ...(msg as object) });
function setup() {
  const sent: Outbound[] = [];
  const transport = new Transport("d", (data) => sent.push(JSON.parse(data)));
  transport.ready();
  return {
    transport,
    sent,
    receive: (msg: unknown) => transport.receive(wire(msg)),
  };
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("imports the Web Edition without a window, desktop globals or listeners", async () => {
  vi.resetModules();
  const host = await import("./index");
  expect(host.hasNativeHost()).toBe(false);
  const fake = { addEventListener: vi.fn(), nsgo: { postMessage: vi.fn() } };
  vi.stubGlobal("window", fake);
  vi.resetModules();
  const { isDesktopHost, invoke } = await import("./index");
  expect(isDesktopHost()).toBe(false);
  await expect(invoke("core_status")).rejects.toBe(
    "not running in the AstrLink desktop app",
  );
  expect(fake.addEventListener).not.toHaveBeenCalled();
  expect(fake.nsgo.postMessage).not.toHaveBeenCalled();
  expect(Object.keys(fake)).toEqual(["addEventListener", "nsgo"]);
});

it("correlates out-of-order results per document and keeps error codes", async () => {
  const { transport, sent, receive } = setup();
  expect(sent).toEqual([{ v: 1, kind: "ready", document: "d" }]);
  const one = transport.request("A");
  const two = transport.request("B");
  receive({ kind: "result", id: "1", document: "stale", value: "stale" });
  receive({
    kind: "error",
    id: "2",
    code: "unknown_method",
    message: "unknown",
  });
  receive({ kind: "result", id: "1", value: null });
  await expect(one).resolves.toBeNull();
  await expect(two).rejects.toMatchObject({
    code: "unknown_method",
    message: "unknown",
  });
});

it("honors abort signals, including before send, and rejects on teardown", async () => {
  const { transport, sent, receive } = setup();
  const ctrl = new AbortController();
  const pending = transport.request("wait", [], ctrl.signal);
  ctrl.abort();
  await transport.flushCancels();
  expect(sent.at(-1)).toEqual({ v: 1, document: "d", kind: "cancel", id: "1" });
  await expect(pending).rejects.toMatchObject({ code: "canceled" });
  await expect(
    transport.request("stale", [], ctrl.signal),
  ).rejects.toMatchObject({ code: "canceled" });
  const fn = vi.fn();
  transport.on("hello", fn);
  const other = transport.request("wait");
  transport.dispose();
  transport.dispose();
  await expect(other).rejects.toThrow("Desktop page closed");
  receive({ kind: "event", name: "hello", payload: 1 });
  expect(fn).not.toHaveBeenCalled();
  expect(sent.filter((m) => m.kind === "cancel")).toHaveLength(2);
});

it("rejects aborted calls locally and posts one cancel batch per turn", async () => {
  const { transport, sent, receive } = setup();
  const controllers = [
    new AbortController(),
    new AbortController(),
    new AbortController(),
  ];
  const pending = Promise.allSettled(
    controllers.map(({ signal }) => transport.request("wait", [], signal)),
  );
  const flushes = controllers.map((controller) => {
    controller.abort();
    return transport.flushCancels();
  });
  expect(new Set(flushes).size).toBe(1);
  expect(sent).toHaveLength(4);
  // A reply arriving even before the microtask cannot settle an aborted call.
  receive({ kind: "result", id: "2", value: "late" });
  await Promise.all(flushes);
  expect(sent.slice(4)).toEqual([
    { v: 1, document: "d", kind: "cancel", ids: ["1", "2", "3"] },
  ]);
  for (const outcome of await pending)
    expect(outcome).toMatchObject({
      status: "rejected",
      reason: { code: "canceled" },
    });
});

it("drains pending cancels synchronously on disposal within the wire limit", async () => {
  const { transport, sent } = setup();
  const ctrl = new AbortController();
  const pending = Promise.allSettled(
    Array.from({ length: MAX_ACTIVE_CALLS + 1 }, () =>
      transport.request("wait", [], ctrl.signal),
    ),
  );
  ctrl.abort();
  transport.dispose();
  const cancels = sent.filter((frame) => frame.kind === "cancel");
  expect(cancels).toHaveLength(2);
  expect(cancels[0].ids).toHaveLength(MAX_ACTIVE_CALLS);
  expect(cancels[1].id).toBe(String(MAX_ACTIVE_CALLS + 1));
  await pending;
  expect(sent.filter((frame) => frame.kind === "cancel")).toEqual(cancels);
});

it("waits for matching acknowledgements and reassembles UTF-8 across boundaries", async () => {
  const { transport, sent, receive } = setup();
  const prefix = wire({ kind: "result", id: "1", value: "" }).length - 2;
  const text = "x".repeat(CHUNK_BYTES - prefix - 1) + "🍜" + "字".repeat(30000);
  const pending = transport.request("echo", [text]);
  const first = sent[1] as Chunk;
  expect(first).toMatchObject({ kind: "chunk", id: "1", index: 0, count: 2 });
  const ack = (index: number) => receive({ kind: "chunk_ack", id: "1", index });
  ack(1);
  expect(sent).toHaveLength(2);
  ack(0);
  ack(0);
  expect(sent).toHaveLength(3);
  const last = sent[2] as Chunk;
  expect(last.index).toBe(1);
  const raw = new Uint8Array(first.size);
  raw.set(chunkBytes(first));
  raw.set(chunkBytes(last), CHUNK_BYTES);
  expect(JSON.parse(new TextDecoder().decode(raw)).args).toEqual([text]);
  ack(1);
  const response = new TextEncoder().encode(
    wire({ kind: "result", id: "1", value: text }),
  );
  for (let i = 0; i < 2; i++) {
    receive(chunk("1", response, i));
    expect(sent.at(-1)).toMatchObject({ kind: "chunk_ack", id: "1", index: i });
  }
  await expect(pending).resolves.toBe(text);
});

it("bounds incomplete transfers and frees slots on timeout and abort", async () => {
  vi.useFakeTimers();
  const { transport, sent, receive } = setup();
  const large = "a".repeat(INLINE_LIMIT);
  const pending = Array.from({ length: MAX_TRANSFERS }, () =>
    transport.request("large", [large]).catch((error) => error.code),
  );
  await expect(transport.request("large", [large])).rejects.toThrow();
  vi.advanceTimersByTime(TRANSFER_TIMEOUT);
  expect(await Promise.all(pending)).toEqual(
    Array(MAX_TRANSFERS).fill("canceled"),
  );
  const ctrl = new AbortController();
  const next = transport.request("large", [large], ctrl.signal);
  expect(sent.at(-1)).toMatchObject({ kind: "chunk", index: 0 });
  ctrl.abort();
  await expect(next).rejects.toMatchObject({ code: "canceled" });
  const result = transport.request("partial");
  const id = String(MAX_TRANSFERS + 3);
  receive(chunk(id, new Uint8Array(INLINE_LIMIT + 1), 0));
  vi.advanceTimersByTime(TRANSFER_TIMEOUT);
  await expect(result).rejects.toMatchObject({ code: "canceled" });
  expect(vi.getTimerCount()).toBe(0);
});

it("rejects conflicting inner IDs, invalid lengths and out-of-order data", async () => {
  const { transport, receive, sent } = setup();
  const bytes = new TextEncoder().encode(
    wire({ kind: "result", id: "other", value: "x".repeat(INLINE_LIMIT) }),
  );
  const first = transport.request("test");
  receive(chunk("1", bytes, 0));
  receive(chunk("1", bytes, 1));
  await expect(first).rejects.toMatchObject({ code: "canceled" });
  const second = transport.request("test");
  receive({ ...chunk("2", bytes, 0), data: "bad" });
  await expect(second).rejects.toThrow("Invalid desktop transfer");
  const third = transport.request("test");
  receive(chunk("3", bytes, 1));
  await expect(third).rejects.toThrow("Invalid desktop transfer");
  expect(sent.filter((msg) => msg.kind === "cancel")).toHaveLength(3);
});

it("reassembles chunked events without settling a request", () => {
  const { transport, receive } = setup();
  const fn = vi.fn();
  transport.on("large", fn);
  const payload = "x".repeat(INLINE_LIMIT);
  const bytes = new TextEncoder().encode(
    wire({ kind: "event", name: "large", payload }),
  );
  receive(chunk("event:1", bytes, 0));
  expect(fn).not.toHaveBeenCalled();
  receive(chunk("event:1", bytes, 1));
  expect(fn).toHaveBeenCalledWith(payload);
});

it("sends an exact-limit call inline and chunks the next byte", async () => {
  const { transport, sent } = setup();
  const overhead = new TextEncoder().encode(
    wire({ kind: "call", id: "1", method: "echo", args: [""] }),
  ).length;
  const text = "x".repeat(INLINE_LIMIT - overhead);
  const a = transport.request("echo", [text]);
  const b = transport.request("echo", [text + "!"]);
  expect(sent[1].kind).toBe("call");
  expect(sent[2]).toMatchObject({
    kind: "chunk",
    index: 0,
    size: INLINE_LIMIT + 1,
  });
  transport.dispose();
  await Promise.allSettled([a, b]);
});
