import { gatewayTarget, turnHeaders } from "./turn_headers.mjs";

export default function acpHeaders(pi) {
  pi.on("before_provider_headers", (event, ctx) => {
    if (gatewayTarget(ctx.model?.baseUrl)) {
      Object.assign(
        event.headers,
        turnHeaders(ctx.sessionManager?.getSessionId()),
      );
    }
  });
}
