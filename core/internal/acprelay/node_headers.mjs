import { AsyncLocalStorage } from "node:async_hooks";
import { subscribe, unsubscribe } from "node:diagnostics_channel";
import { gatewayTarget } from "./turn_headers.mjs";

// Capture the ID at the call site, before any asynchronous work. A retry
// from an older turn must never acquire the next turn's credentials.
export function modelRequests(accept = () => true) {
  const calls = new AsyncLocalStorage();
  const channel = "undici:request:create";
  const onRequest = ({ request }) => {
    const headers = calls.getStore();
    if (
      !headers ||
      typeof request?.addHeader !== "function" ||
      request.method !== "POST" ||
      !gatewayTarget(request.origin) ||
      !accept(request)
    )
      return;
    for (const [name, value] of Object.entries(headers))
      request.addHeader(name, value);
  };
  subscribe(channel, onRequest);
  return { calls, close: () => unsubscribe(channel, onRequest) };
}
