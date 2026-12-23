import { realpathSync } from "node:fs";
import * as nodeModule from "node:module";
import { dirname, basename } from "node:path";
import { fileURLToPath } from "node:url";
import { modelRequests } from "./node_headers.mjs";
import { turnHeaders } from "./turn_headers.mjs";

// Gemini's BeforeModel hook only accepts generation parameters. Bind the
// ACP prompt method in the running Node module, not the installed files.
export function bind(agent) {
  const prompt = agent?.prototype?.prompt;
  if (
    typeof prompt !== "function" ||
    !Object.getOwnPropertyDescriptor(agent.prototype, "prompt")?.writable
  )
    return;
  const { calls } = modelRequests(({ path }) =>
    /:(?:streamGenerateContent|generateContent)(?:\?|$)/.test(path),
  );
  agent.prototype.prompt = function (...args) {
    return calls.run(turnHeaders(args[0]?.sessionId), () =>
      prompt.apply(this, args),
    );
  };
}

if (
  nodeModule.registerHooks &&
  process.argv.includes("--acp") &&
  process.argv[1] &&
  realpathSync(process.argv[1]) === process.env.ASTRLINK_ACP_GEMINI
) {
  const bundle = dirname(process.env.ASTRLINK_ACP_GEMINI);
  nodeModule.registerHooks({
    load(url, context, next) {
      const result = next(url, context);
      if (
        result.format !== "module" ||
        !result.source ||
        !url.startsWith("file:")
      )
        return result;
      const path = fileURLToPath(url);
      if (
        dirname(path) !== bundle ||
        !/^gemini-[\w-]+\.js$/.test(basename(path))
      )
        return result;
      const source =
        typeof result.source === "string"
          ? result.source
          : Buffer.from(result.source).toString();
      return {
        ...result,
        source:
          source +
          "\nimport {bind as bindAcpTurnHeaders} from " +
          JSON.stringify(import.meta.url) +
          '; if (typeof GeminiAgent === "function") bindAcpTurnHeaders(GeminiAgent);\n',
      };
    },
  });
}
