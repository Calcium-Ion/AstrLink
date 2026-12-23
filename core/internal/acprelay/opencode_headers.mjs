import { gatewayTarget, turnHeaders } from "./turn_headers.mjs";

// V1 and V2 load different entrypoints from the same plugin.
export default {
  id: "acp-turn-headers",
  async server() {
    return {
      "chat.headers": async ({ sessionID, model, provider }, output) => {
        const url = provider.options?.baseURL ?? model.api?.url;
        if (gatewayTarget(url))
          Object.assign(output.headers, turnHeaders(sessionID));
      },
    };
  },
  async setup(ctx) {
    await ctx.session.hook("http.request", ({ sessionID, request, kind }) => {
      if (kind === "title" || !gatewayTarget(request.url)) return;
      const headers = turnHeaders(sessionID);
      if (headers) {
        for (const [name, value] of Object.entries(headers))
          request.headers.set(name, value);
      }
    });
  },
};
