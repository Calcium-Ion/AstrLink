// Keep in step with internal/bridge/contract.go. Sizes are UTF-8 bytes.
export const VERSION = 1;
export const INLINE_LIMIT = 256 * 1024;
export const CHUNK_BYTES = 192 * 1024;
export const MAX_ENVELOPE = 128 * 1024 * 1024;
export const MAX_TRANSFERS = 4;
export const MAX_ACTIVE_CALLS = 256;
export const TRANSFER_TIMEOUT = 30_000;

export type Chunk = {
  kind: "chunk";
  id: string;
  index: number;
  count: number;
  size: number;
  data: string;
};

export type Delivery =
  | { kind: "event"; name: string; payload: unknown }
  | { kind: "result"; id: string; value: unknown }
  | { kind: "error"; id: string; code: string; message: string };

type Frame =
  | Delivery
  | Chunk
  | { kind: "chunk_ack"; id: string; index: number };

export type Outbound =
  | { kind: "ready" }
  | { kind: "call"; id: string; method: string; args: unknown[] }
  | { kind: "cancel"; id: string; ids?: string[] }
  | { kind: "cancel"; id?: string; ids: string[] }
  | { kind: "chunk_ack"; id: string; index: number }
  | Chunk;

export function encode(document: string, msg: Outbound): string {
  if (msg.kind === "cancel") {
    const { id, ids = [] } = msg;
    if (
      !Array.isArray(ids) ||
      ids.length > MAX_ACTIVE_CALLS ||
      (id === undefined ? !ids.length : !validID(id)) ||
      !Array.from(ids).every(validID)
    )
      throw new Error("Invalid desktop cancellation");
  }
  return JSON.stringify({ v: VERSION, document, ...msg });
}

function validID(id: unknown): id is string {
  return (
    typeof id === "string" &&
    id.length > 0 &&
    id.length <= 128 &&
    new TextEncoder().encode(id).length <= 128
  );
}

// Decode only host -> page messages. Unrelated MessageEvents and replies for
// the previous document never reach pending calls or subscriptions.
export function decode(
  raw: unknown,
  document: string,
  assembled = false,
): Frame | null {
  if (
    typeof raw !== "string" ||
    raw.length > (assembled ? MAX_ENVELOPE : INLINE_LIMIT + 2048)
  )
    return null;
  let msg;
  try {
    msg = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!msg || msg.v !== VERSION || msg.document !== document) return null;
  if (
    !assembled &&
    msg.kind !== "chunk" &&
    new TextEncoder().encode(raw).length > INLINE_LIMIT
  )
    return null;
  if (msg.kind === "event")
    return typeof msg.name === "string" &&
      msg.name &&
      Object.hasOwn(msg, "payload")
      ? msg
      : null;
  if (!validID(msg.id)) return null;
  switch (msg.kind) {
    case "result":
      return Object.hasOwn(msg, "value") ? msg : null;
    case "error":
      return typeof msg.code === "string" && typeof msg.message === "string"
        ? msg
        : null;
    case "chunk_ack":
      return !assembled && Number.isSafeInteger(msg.index) && msg.index >= 0
        ? msg
        : null;
    case "chunk":
      return !assembled ? msg : null;
    default:
      return null;
  }
}

export function chunk(id: string, bytes: Uint8Array, index: number): Chunk {
  const part = bytes.subarray(index * CHUNK_BYTES, (index + 1) * CHUNK_BYTES);
  // Keep argument lists below the JS engine's call stack limit.
  let binary = "";
  for (let i = 0; i < part.length; i += 8192)
    binary += String.fromCharCode(...part.subarray(i, i + 8192));
  return {
    kind: "chunk",
    id,
    index,
    count: Math.ceil(bytes.length / CHUNK_BYTES),
    size: bytes.length,
    data: btoa(binary),
  };
}

export function chunkBytes(msg: Chunk): Uint8Array {
  const { index, count, size, data } = msg;
  if (
    !Number.isSafeInteger(size) ||
    size <= INLINE_LIMIT ||
    size > MAX_ENVELOPE ||
    count !== Math.ceil(size / CHUNK_BYTES) ||
    !Number.isSafeInteger(index) ||
    index < 0 ||
    index >= count
  ) {
    throw new Error("Invalid desktop chunk header");
  }
  const length = Math.min(CHUNK_BYTES, size - index * CHUNK_BYTES);
  if (typeof data !== "string" || data.length !== 4 * Math.ceil(length / 3))
    throw new Error("Invalid desktop chunk size");
  const binary = atob(data);
  if (binary.length !== length) throw new Error("Invalid desktop chunk data");
  const bytes = new Uint8Array(length);
  for (let i = 0; i < length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}
