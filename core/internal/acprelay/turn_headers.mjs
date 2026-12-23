import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const dir = process.env.ASTRLINK_ACP_DIR;
const gateway = new URL(process.env.ASTRLINK_ACP_GATEWAY);
const single = process.env.ASTRLINK_ACP_SINGLE === "1";

// Only the client knows which session is making this call. Its private
// directory is populated before the relay writes the prompt to stdin.
export function turnHeaders(sessionID) {
  if (!single && !sessionID) return;
  try {
    const name = single
      ? "launch"
      : createHash("sha256").update(sessionID).digest("hex");
    const headers = JSON.parse(readFileSync(join(dir, name), "utf8"));
    const id = headers["X-AstrLink-ACP-Call-ID"];
    const proof = headers["X-AstrLink-ACP-Call-Proof"];
    if (/^[0-9a-f]{48}$/.test(id) && /^[0-9a-f]{48}$/.test(proof)) {
      return {
        "X-AstrLink-ACP-Call-ID": id,
        "X-AstrLink-ACP-Call-Proof": proof,
      };
    }
  } catch {
    // Missing, finished and overlapping turns carry no credentials.
  }
}

export function gatewayTarget(url) {
  try {
    const target = new URL(url);
    if (target.username || target.password) return false;
    return (
      target.origin === gateway.origin ||
      (gateway.protocol === "http:" &&
        gateway.hostname === "127.0.0.1" &&
        (target.hostname === "localhost" || target.hostname === "[::1]") &&
        target.protocol === gateway.protocol &&
        target.port === gateway.port)
    );
  } catch {
    return false;
  }
}
