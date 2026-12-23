import { modelRequests } from "./node_headers.mjs";
import { turnHeaders } from "./turn_headers.mjs";

export const name = "acp-turn-headers";
export function apply(ctx) {
  const { calls, close } = modelRequests();
  ctx.on("dispose", close);
  ctx.on("llm/stream", (options, next) => {
    const headers = turnHeaders(options.sessionId);
    if (!headers && !calls.getStore()) return next();
    // DSH adapters are lazy. Both construction and each iterator operation
    // need the same context, without changing any other concurrent stream.
    const iterator = calls.run(headers, () => next()[Symbol.asyncIterator]());
    const stream = {
      [Symbol.asyncIterator]() {
        return this;
      },
    };
    for (const method of ["next", "return", "throw"]) {
      if (typeof iterator[method] === "function") {
        stream[method] = (...args) =>
          calls.run(headers, () => iterator[method](...args));
      }
    }
    return stream;
  });
}
