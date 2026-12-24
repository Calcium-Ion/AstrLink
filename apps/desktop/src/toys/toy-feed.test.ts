// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { reportHits } from "./toy-feed";

const invoke = vi.hoisted(() => vi.fn());
vi.mock("../native-host/core", () => ({ invoke }));

function rects(x: number) {
  return [{ x, y: 10, w: 24, h: 32, click: true }];
}

function delayNextHit() {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const reply = new Promise<void>((ok, fail) => {
    resolve = ok;
    reject = fail;
  });
  invoke.mockReturnValueOnce(reply);
  return { resolve, reject, reply };
}

beforeEach(() => {
  window.__ASTRLINK_NATIVE__ = true;
  window.nsgo = { postMessage: vi.fn() };
  invoke.mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  window.dispatchEvent(new Event("pagehide"));
  delete window.nsgo;
  delete window.__ASTRLINK_NATIVE__;
});

it("serializes delayed hits and sends only the latest pending bounds and release", async () => {
  const press = delayNextHit();
  const drag = delayNextHit();
  reportHits(rects(1), true, false);
  reportHits(rects(2), true);
  reportHits(rects(3), true);
  expect(invoke).toHaveBeenCalledTimes(1);
  press.resolve();
  await press.reply;
  expect(invoke).toHaveBeenCalledTimes(2);
  expect(invoke).toHaveBeenLastCalledWith("toys_hit", {
    rects: rects(3),
    hold: true,
    carry: true,
  });
  reportHits(rects(4), true);
  reportHits(rects(5));
  expect(invoke).toHaveBeenCalledTimes(2);
  drag.resolve();
  await drag.reply;
  expect(invoke).toHaveBeenCalledTimes(3);
  expect(invoke).toHaveBeenLastCalledWith("toys_hit", {
    rects: rects(5),
    hold: false,
    carry: false,
  });
});

it.each(["success", "failure"])(
  "flushes the unmount clear after a late %s",
  async (outcome) => {
    const drag = delayNextHit();
    reportHits(rects(1), true);
    reportHits(rects(2), true);
    reportHits([]);
    expect(invoke).toHaveBeenCalledOnce();
    if (outcome === "success") drag.resolve();
    else drag.reject(new Error("update failed"));
    await drag.reply.catch(() => {});
    expect(invoke).toHaveBeenCalledTimes(2);
    expect(invoke).toHaveBeenLastCalledWith("toys_hit", {
      rects: [],
      hold: false,
      carry: false,
    });
    reportHits(rects(3));
    expect(invoke).toHaveBeenCalledTimes(3);
  },
);

it("discards pending hits on pagehide without disturbing the next instance", async () => {
  const old = delayNextHit();
  const current = delayNextHit();
  reportHits(rects(1), true);
  reportHits(rects(2), true);
  window.dispatchEvent(new Event("pagehide"));
  reportHits(rects(3));
  old.resolve();
  await old.reply;
  reportHits([]);
  expect(invoke).toHaveBeenCalledTimes(2);
  current.resolve();
  await current.reply;
  expect(invoke.mock.calls.map(([, hits]) => hits.rects)).toEqual([
    rects(1),
    rects(3),
    [],
  ]);
});
