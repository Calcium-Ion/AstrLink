import { expect, it } from "vitest";
import {
  chunk,
  chunkBytes,
  CHUNK_BYTES,
  decode,
  encode,
  INLINE_LIMIT,
  MAX_ENVELOPE,
} from "./protocol";

it("preserves wire spelling, nulls, empty collections, Unicode and index zero", () => {
  expect(
    JSON.parse(
      encode("d", {
        kind: "call",
        method: "echo",
        id: "1",
        args: [null, [], {}, "🍵\u2028", undefined],
      }),
    ),
  ).toEqual({
    v: 1,
    document: "d",
    kind: "call",
    method: "echo",
    id: "1",
    args: [null, [], {}, "🍵\u2028", null],
  });
  const ack = encode("d", { kind: "chunk_ack", id: "1", index: 0 });
  expect(decode(ack, "d")).toMatchObject({ kind: "chunk_ack", index: 0 });
  for (const value of [null, [], {}, false, "中文\u2029"]) {
    expect(
      decode(
        JSON.stringify({ v: 1, document: "d", kind: "result", id: "1", value }),
        "d",
      ),
    ).toMatchObject({ value });
  }
});

it("discards wrong documents, versions, reflected calls and malformed frames", () => {
  const base = { v: 1, document: "d", kind: "result", id: "1", value: 0 };
  for (const override of [
    { v: 0 },
    { document: "old" },
    { id: 1 },
    { kind: "call" },
    { value: undefined },
    { kind: "event", name: "foo" },
    { kind: "error", code: "x" },
    { kind: "chunk_ack", index: -1 },
    { value: "笔".repeat(INLINE_LIMIT / 2) },
  ]) {
    expect(decode(JSON.stringify({ ...base, ...override }), "d")).toBeNull();
  }
  for (const raw of [null, "null", base, "{"])
    expect(decode(raw, "d")).toBeNull();
});

it("bounds base64 chunks before allocating or decoding their contents", () => {
  const bytes = new Uint8Array(INLINE_LIMIT + 1).fill(42);
  const first = chunk("1", bytes, 0);
  expect(first.data.length).toBe(INLINE_LIMIT);
  expect(chunkBytes(first).length).toBe(CHUNK_BYTES);
  const end = chunk("1", bytes, 1);
  expect(chunkBytes(end).length).toBe(bytes.length - CHUNK_BYTES);
  for (const diff of [
    { size: MAX_ENVELOPE + 1 },
    { size: 0 },
    { count: 1 },
    { index: -1 },
    { index: 2 },
    { index: 0.1 },
    { data: "!" },
    { data: "!".repeat(INLINE_LIMIT) },
  ]) {
    expect(() => chunkBytes({ ...first, ...diff })).toThrow();
  }
});
