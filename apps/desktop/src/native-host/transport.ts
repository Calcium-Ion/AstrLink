import {
  chunk,
  chunkBytes,
  decode,
  encode,
  CHUNK_BYTES,
  INLINE_LIMIT,
  MAX_ACTIVE_CALLS,
  MAX_ENVELOPE,
  MAX_TRANSFERS,
  TRANSFER_TIMEOUT,
  type Chunk,
  type Delivery,
  type Outbound,
} from "./protocol";

type Listener = (value: unknown) => void;
type Pending = {
  resolve: Listener;
  reject: (reason: Error) => void;
  cleanup: () => void;
};
type Sender = { bytes: Uint8Array; index: number };
type Receiver = { size: number; decoder: TextDecoder; parts: string[] };

export class HostError extends Error {
  constructor(
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

/** Owns one document. No listener or global is installed on import. */
export class Transport {
  private nextID = 0;
  private closed = false;
  private pending = new Map<string, Pending>();
  private listeners = new Map<string, Set<Listener>>();
  private sending = new Map<string, Sender>();
  private receiving = new Map<string, Receiver>();
  private timers = new Map<string, ReturnType<typeof setTimeout>>();
  private cancelIDs = new Set<string>();
  private cancelFlush?: Promise<void>;

  constructor(
    readonly document: string,
    private post: (raw: string) => void,
  ) {}

  ready() {
    this.send({ kind: "ready" });
  }

  private send(msg: Outbound) {
    this.post(encode(this.document, msg));
  }

  assertOpen() {
    if (this.closed) throw new Error("Desktop page closed");
  }

  on(name: string, listener: Listener) {
    this.assertOpen();
    const listeners = this.listeners.get(name) ?? new Set<Listener>();
    this.listeners.set(name, listeners);
    const subscription: Listener = (value) => listener(value);
    listeners.add(subscription);
    return () => {
      if (listeners.delete(subscription) && !listeners.size)
        this.listeners.delete(name);
    };
  }

  request<T>(
    method: string,
    args: unknown[] = [],
    signal?: AbortSignal,
  ): Promise<T> {
    return new Promise((resolve, reject) => {
      this.assertOpen();
      if (signal?.aborted)
        throw new HostError("canceled", "Desktop call canceled");
      const id = String(++this.nextID);
      const raw = encode(this.document, { kind: "call", id, method, args });
      if (raw.length > MAX_ENVELOPE)
        throw new HostError("too_large", "Desktop message too large");
      const bytes = new TextEncoder().encode(raw);
      if (bytes.length > MAX_ENVELOPE)
        throw new HostError("too_large", "Desktop message too large");
      const abort = () => this.cancel(id, "Desktop call canceled");
      this.pending.set(id, {
        resolve: (value) => resolve(value as T),
        reject,
        cleanup: () => signal?.removeEventListener("abort", abort),
      });
      signal?.addEventListener("abort", abort, { once: true });
      try {
        if (bytes.length <= INLINE_LIMIT) {
          this.post(raw);
          return;
        }
        if (this.sending.size >= MAX_TRANSFERS)
          throw new Error("Too many desktop transfers");
        this.sendPart(id, { bytes, index: 0 });
      } catch {
        this.fail(id, new Error("Could not send desktop call"));
      }
    });
  }

  private sendPart(id: string, sender: Sender) {
    this.sending.set(id, sender);
    this.arm(id);
    this.send(chunk(id, sender.bytes, sender.index));
  }

  private arm(id: string) {
    clearTimeout(this.timers.get(id));
    this.timers.set(
      id,
      setTimeout(
        () => this.cancel(id, "Desktop transfer expired"),
        TRANSFER_TIMEOUT,
      ),
    );
  }

  private finish(id: string) {
    clearTimeout(this.timers.get(id));
    this.timers.delete(id);
    this.sending.delete(id);
    this.receiving.delete(id);
    const entry = this.pending.get(id);
    this.pending.delete(id);
    entry?.cleanup();
    return entry;
  }

  private fail(id: string, error: Error) {
    this.finish(id)?.reject(error);
  }

  private cancel(id: string, message: string) {
    this.fail(id, new HostError("canceled", message));
    this.cancelIDs.add(id);
    // Standalone aborts have no caller awaiting the flush.
    if (!this.closed && !this.cancelFlush)
      void this.flushCancels().catch(() => {});
  }

  // All synchronous aborts and their follow-up RPCs share this turn's flush.
  flushCancels(): Promise<void> {
    return (this.cancelFlush ??= new Promise<void>((resolve, reject) => {
      queueMicrotask(() => {
        this.cancelFlush = undefined;
        // A failed post must not be followed by individual RPCs that could
        // release a slot before the host has removed the batch.
        if (this.postCancels()) resolve();
        else reject(new Error("Could not send desktop cancellation"));
      });
    }));
  }

  private postCancels(): boolean {
    const pending = [...this.cancelIDs];
    this.cancelIDs.clear();
    // A page can have more pending promises than the host can admit.
    for (let i = 0; i < pending.length; i += MAX_ACTIVE_CALLS) {
      const ids = pending.slice(i, i + MAX_ACTIVE_CALLS);
      try {
        this.send(
          ids.length === 1
            ? { kind: "cancel", id: ids[0] }
            : { kind: "cancel", ids },
        );
      } catch {
        return false;
      }
    }
    return true;
  }

  receive(raw: unknown) {
    if (this.closed) return;
    const msg = decode(raw, this.document);
    if (!msg) return;
    if (msg.kind === "chunk_ack") {
      const sender = this.sending.get(msg.id);
      if (!sender || sender.index !== msg.index) return;
      if (++sender.index === Math.ceil(sender.bytes.length / CHUNK_BYTES)) {
        this.sending.delete(msg.id);
        clearTimeout(this.timers.get(msg.id));
        this.timers.delete(msg.id);
      } else {
        try {
          this.sendPart(msg.id, sender);
        } catch {
          this.cancel(msg.id, "Could not send desktop chunk");
        }
      }
    } else if (msg.kind === "chunk") {
      if (!this.pending.has(msg.id) && !msg.id.startsWith("event:")) return;
      try {
        this.receivePart(msg);
      } catch {
        this.cancel(msg.id, "Invalid desktop transfer");
      }
    } else {
      this.deliver(msg);
    }
  }

  private receivePart(msg: Chunk) {
    const { id, index, size, count } = msg;
    let receiver = this.receiving.get(id);
    if (!receiver) {
      if (this.receiving.size >= MAX_TRANSFERS || index !== 0)
        throw new Error("Unexpected desktop chunk");
      receiver = {
        size,
        decoder: new TextDecoder("utf-8", { fatal: true }),
        parts: [],
      };
      this.receiving.set(id, receiver);
    }
    if (receiver.size !== size || receiver.parts.length !== index)
      throw new Error("Out of order desktop chunk");
    const last = index === count - 1;
    receiver.parts.push(
      receiver.decoder.decode(chunkBytes(msg), { stream: !last }),
    );
    this.arm(id);
    if (!last) {
      this.send({ kind: "chunk_ack", id, index });
      return;
    }
    const inner = decode(receiver.parts.join(""), this.document, true);
    if (
      !inner ||
      inner.kind === "chunk" ||
      inner.kind === "chunk_ack" ||
      (inner.kind === "event" ? !id.startsWith("event:") : inner.id !== id)
    )
      throw new Error("Invalid desktop envelope");
    this.send({ kind: "chunk_ack", id, index });
    if (inner.kind === "event") this.finish(id);
    this.deliver(inner);
  }

  private deliver(msg: Delivery) {
    switch (msg.kind) {
      case "error":
        this.fail(msg.id, new HostError(msg.code, msg.message));
        return;
      case "result":
        this.finish(msg.id)?.resolve(msg.value);
        return;
      case "event":
        for (const listener of Array.from(this.listeners.get(msg.name) ?? [])) {
          try {
            listener(msg.payload);
          } catch {
            console.error("Desktop event handler failed");
          }
        }
    }
  }

  dispose() {
    if (this.closed) return;
    this.closed = true;
    this.listeners.clear();
    for (const id of new Set([
      ...this.pending.keys(),
      ...this.receiving.keys(),
    ]))
      this.cancel(id, "Desktop page closed");
    // The page may disappear before its next microtask.
    this.postCancels();
  }
}
