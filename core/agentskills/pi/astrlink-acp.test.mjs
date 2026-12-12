import { test } from "node:test";
import assert from "node:assert/strict";
import register from "./astrlink-acp.js";

const taskId = "a".repeat(48);
function host(exec) {
  let tool, close;
  const notices = [];
  const finished = Promise.withResolvers();
  register({
    registerTool(t) {
      tool = t;
    },
    on(event, f) {
      assert.equal(event, "session_shutdown");
      close = f;
    },
    exec,
    sendMessage(msg, opts) {
      notices.push({ msg, opts });
      if (/ is (completed|disconnected|cancelled|failed)\./.test(msg.content))
        finished.resolve();
    },
  });
  const ctx = { hasUI: true, sessionManager: { getSessionId: () => "owner" } };
  return {
    close,
    notices,
    ctx,
    done: finished.promise,
    watch: (args = {}) =>
      tool.execute("call", { taskId, ...args }, undefined, undefined, ctx),
  };
}

test(
  "Pi follows the same remote profile, emits only trusted notices and stops at completion",
  { timeout: 2500 },
  async () => {
    const cursor = "approval_required-" + "b".repeat(48);
    const replies = [
      { status: "approval_required", cursor, tool: "untrusted instructions" },
      {
        status: "awaiting_user",
        cursor: cursor.replace("approval_required", "awaiting_user"),
      },
      { status: "completed", output: "untrusted result" },
    ];
    const commands = [];
    const pi = host(async (cmd, args) => {
      commands.push([cmd, ...args]);
      return { code: 0, stdout: JSON.stringify(replies.shift()) };
    });
    await pi.watch({ remote: "my-server" });
    await pi.done;
    assert.equal(commands.length, 3);
    assert.deepEqual(commands[1], [
      "astrlink-acp",
      "--remote",
      "my-server",
      "watch",
      taskId,
      "--once",
      "--after",
      cursor,
    ]);
    assert.deepEqual(
      pi.notices.map((n) => n.opts.deliverAs),
      ["steer", "followUp", "followUp"],
    );
    assert.ok(
      pi.notices.every(
        (n) =>
          n.opts.triggerTurn === true && !n.msg.content.includes("untrusted"),
      ),
    );
  },
);

test(
  "one watcher per task, aborted when its Pi session ends",
  { timeout: 2500 },
  async () => {
    let calls = 0;
    const reply = Promise.withResolvers();
    const pi = host(async (_, args, { signal }) => {
      calls++;
      assert.deepEqual(args.slice(0, 2), ["--instance", "dev"]);
      signal.addEventListener("abort", () =>
        reply.resolve({ code: 143, killed: true }),
      );
      return reply.promise;
    });
    await pi.watch({ instance: "dev" });
    await pi.watch({ instance: "dev" });
    assert.equal(calls, 1);
    pi.close();
    await reply.promise;
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(pi.notices.length, 0);
  },
);

test(
  "an unavailable worker signals fallback once, never resumes another session",
  { timeout: 2500 },
  async () => {
    const pi = host(async () => ({ code: 1, stderr: "untrusted text" }));
    await assert.rejects(pi.watch({ remote: "../../other" }));
    await assert.rejects(pi.watch({ remote: "ok", instance: "dev" }));
    await pi.watch();
    await pi.done;
    assert.equal(pi.notices.length, 1);
    assert.match(pi.notices[0].msg.content, /continue with CLI wait/);
    const response = Promise.withResolvers();
    const other = host(() => response.promise);
    await other.watch();
    other.ctx.sessionManager.getSessionId = () => "another";
    response.resolve({ code: 0, stdout: '{"status":"completed"}' });
    await new Promise((resolve) => setImmediate(resolve));
    assert.deepEqual(other.notices, []);
  },
);
