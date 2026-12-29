// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  CONSOLE_SIGNED_OUT,
  ConsoleError,
  consoleRequest,
  webInvoke,
} from "./web-transport";
const fetchMock = vi.fn();
function respond(
  value: unknown,
  status = 200,
  headers: Record<string, string> = {},
) {
  fetchMock.mockResolvedValueOnce(
    new Response(status === 204 ? null : JSON.stringify(value), {
      status,
      headers,
    }),
  );
}
beforeEach(() => vi.stubGlobal("fetch", fetchMock));
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  fetchMock.mockReset();
});
describe("web command transport", () => {
  it("merges every service page and detects repeated cursors", async () => {
    respond({ items: [{ id: "svc_a" }], next_cursor: "cursor&1" });
    respond({ items: [{ id: "svc_b" }], next_cursor: null });
    expect(await webInvoke("list_services")).toEqual({
      items: [{ id: "svc_a" }, { id: "svc_b" }],
      next_cursor: null,
    });
    expect(fetchMock.mock.calls[1][0]).toBe(
      "/control/v1/services?limit=200&cursor=cursor%261",
    );
    respond({ items: [], next_cursor: "loop" });
    respond({ items: [], next_cursor: "loop" });
    await expect(webInvoke("list_services")).rejects.toThrow("pagination");
  });
  it.each([
    ["get_service", { serviceId: "svc_one" }, "/services/svc_one", "service"],
    ["get_privacy_policy", {}, "/policies/policy_privacy_default", "policy"],
    [
      "logout_service",
      { serviceId: "svc_one" },
      "/services/svc_one/logout",
      "service",
    ],
    [
      "clear_service_risk",
      { serviceId: "svc_one" },
      "/services/svc_one/risk/clear",
      "service",
    ],
    [
      "clear_service_key_risk",
      { serviceId: "svc_one", keyId: "key_01" },
      "/services/svc_one/keys/key_01/clear-risk",
      "service",
    ],
  ])("wraps %s with the HTTP ETag", async (command, args, path, wrapper) => {
    respond({ id: "one" }, 200, { ETag: '"v2"' });
    expect(
      await webInvoke(command as string, args as Record<string, unknown>),
    ).toEqual({ [wrapper as string]: { id: "one" }, etag: '"v2"' });
    expect(fetchMock.mock.calls[0][0]).toBe(`/control/v1${path}`);
  });
  it("reads a weak ETag from a compressing proxy as the strong one core sent", async () => {
    respond({ id: "svc_one" }, 200, { ETag: 'W/"sha256:abc"' });
    expect(await webInvoke("get_service", { serviceId: "svc_one" })).toEqual({
      service: { id: "svc_one" },
      etag: '"sha256:abc"',
    });
  });
  it("sends same-origin cookies and the console header with optimistic writes", async () => {
    respond({ id: "svc_one" }, 200, { ETag: '"v3"' });
    await webInvoke("update_service", {
      serviceId: "svc_one",
      etag: '"v2"',
      patch: { name: "new" },
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/control/v1/services/svc_one",
      expect.objectContaining({
        method: "PATCH",
        credentials: "same-origin",
        redirect: "error",
        headers: {
          "Content-Type": "application/merge-patch+json",
          "If-Match": '"v2"',
          "X-AstrLink-Console": "1",
        },
        body: '{"name":"new"}',
      }),
    );
  });
  it("escapes a package ID as one path segment and merge-patches its config", async () => {
    respond({
      id: "subscription:claude",
      kind: "subscription",
      provider: "claude_code",
      plan_type: "max_20x",
      service_ids: ["svc_one"],
      strategy: "preferred",
      preferred_service_id: "svc_one",
    });
    await webInvoke("update_service_package", {
      packageId: "subscription:claude",
      patch: { strategy: "preferred", preferred_service_id: "svc_one" },
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/control/v1/service-packages/subscription%3Aclaude",
      expect.objectContaining({
        method: "PATCH",
        headers: {
          "Content-Type": "application/merge-patch+json",
          "X-AstrLink-Console": "1",
        },
        body: '{"strategy":"preferred","preferred_service_id":"svc_one"}',
      }),
    );
    respond({
      id: "subscription:claude",
      kind: "subscription",
      provider: "claude_code",
      service_ids: ["svc_one"],
      strategy: "preferred",
    });
    await webInvoke("update_service_package", {
      packageId: "subscription:claude",
      patch: { preferred_service_id: null },
    });
    expect(fetchMock).toHaveBeenLastCalledWith(
      "/control/v1/service-packages/subscription%3Aclaude",
      expect.objectContaining({
        method: "PATCH",
        body: '{"preferred_service_id":null}',
      }),
    );
    respond({ packages: [] });
    await webInvoke("get_service_packages");
    expect(fetchMock).toHaveBeenLastCalledWith(
      "/control/v1/service-packages",
      expect.objectContaining({ method: "GET" }),
    );
    fetchMock.mockClear();
    for (const invalidId of [
      "../services/svc_one",
      "subscription:claude:",
      "subscription:claude/x",
    ]) {
      await expect(
        webInvoke("update_service_package", {
          packageId: invalidId,
          patch: { strategy: "auto" },
        }),
      ).rejects.toThrow("Invalid package ID");
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });
  it("keeps repeated token and model query parameters and encodes cursors", async () => {
    respond({ items: [] });
    await webInvoke("list_request_sessions", {
      query: {
        local_access_token_ids: ["token_a", "token_b"],
        models: ["claude-opus-5-5", "gpt-6.1/sol"],
        cursor: "x+y",
        kind: "agent",
      },
    });
    expect(fetchMock.mock.calls[0][0]).toBe(
      "/control/v1/request-sessions?local_access_token_id=token_a&local_access_token_id=token_b&model=claude-opus-5-5&model=gpt-6.1%2Fsol&cursor=x%2By&kind=agent",
    );
  });
  it("reads a project's memory and the texts a call carried", async () => {
    respond({ projects: [] });
    await webInvoke("get_project_memory", {
      query: {
        project: "~/GolandProjects/astrlink 项目",
        client_type: "claude_code",
        day_start: "2026-10-26T00:00:00+08:00",
      },
    });
    expect(fetchMock.mock.calls[0][0]).toBe(
      "/control/v1/request-memory?project=%7E%2FGolandProjects%2Fastrlink+%E9%A1%B9%E7%9B%AE&client_type=claude_code&day_start=2026-10-26T00%3A00%3A00%2B08%3A00",
    );
    respond({ projects: [] });
    await webInvoke("get_project_memory", { query: { no_project: true } });
    expect(fetchMock.mock.calls[1][0]).toBe(
      "/control/v1/request-memory?no_project=true",
    );
    respond({ entry: {}, events: [] });
    await webInvoke("get_project_memory_entry", {
      query: { project: "~/proj", file: "no jitter.md" },
    });
    expect(fetchMock.mock.calls[2][0]).toBe(
      "/control/v1/request-memory/entry?project=%7E%2Fproj&file=no+jitter.md",
    );
    respond({ request_id: "request_one", items: [], writes: [], reads: [] });
    await webInvoke("get_request_context_texts", { requestId: "request_one" });
    expect(fetchMock.mock.calls[3][0]).toBe(
      "/control/v1/requests/request_one/audit/context",
    );
  });
  it.each(["POST", "PUT", "PATCH", "DELETE"] as const)(
    "protects %s requests including login and empty bodies",
    async (method) => {
      respond(null, 204);
      await consoleRequest("/console/v1/login", method);
      expect(fetchMock.mock.calls[0][1].headers["X-AstrLink-Console"]).toBe(
        "1",
      );
    },
  );
  it("signals session expiry from all endpoints", async () => {
    const listener = vi.fn();
    window.addEventListener(CONSOLE_SIGNED_OUT, listener);
    respond({ error: { code: "login_required" } }, 401);
    await expect(webInvoke("get_audit_settings")).rejects.toBeInstanceOf(
      ConsoleError,
    );
    expect(listener).toHaveBeenCalledOnce();
    window.removeEventListener(CONSOLE_SIGNED_OUT, listener);
  });
  it("keeps the reason a quota read failed", async () => {
    respond(
      {
        error: {
          code: "subscription_usage_failed",
          details: [{ reason: "key_rejected" }],
        },
      },
      502,
    );
    await expect(
      webInvoke("get_service_usage", { serviceId: "svc_kimi" }),
    ).rejects.toMatchObject({ reason: "key_rejected" });
  });
  it("adapts raw proofs and refusals without retrying or signing out", async () => {
    respond({ error: { code: "raw_password_invalid" } }, 403);
    expect(
      await webInvoke("unlock_raw", {
        proof: { kind: "password", password: "wrong-test" },
      }),
    ).toEqual({ outcome: "password_invalid" });
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({
      proof: { password: "wrong-test" },
    });
    respond(
      {
        error: {
          code: "raw_password_backoff",
          details: [{ retry_after_seconds: 5 }],
        },
      },
      429,
    );
    expect(
      await webInvoke("unlock_raw", {
        proof: { kind: "password", password: "wrong-test" },
      }),
    ).toEqual({ outcome: "backoff", retry_after_seconds: 5 });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
  it("keeps raw content locked on login and wraps successful unlock", async () => {
    respond({ signed_in: true });
    await consoleRequest("/console/v1/login", "POST", {
      password: "test-password",
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    respond({ unlocked: true });
    expect(
      await webInvoke("unlock_raw", {
        proof: { kind: "password", password: "test-password" },
      }),
    ).toEqual({ outcome: "sealing", status: { unlocked: true } });
  });
  it("copies the revealed token and returns the host boolean shape", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    respond({ access_token: "test-token" });
    expect(await webInvoke("copy_access_token", { tokenId: "token_one" })).toBe(
      true,
    );
    expect(writeText).toHaveBeenCalledWith("test-token");
  });
  it("wraps authorization and opens the device verification URL", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const session = {
      flow: "device_code",
      device_code: { verification_url: "https://example.com/device" },
    };
    respond(session, 202);
    expect(
      await webInvoke("begin_service_authorization", {
        serviceId: "svc_one",
        flow: "browser",
      }),
    ).toEqual({ kind: "session", session });
    expect(open).toHaveBeenCalledWith(
      "https://example.com/device",
      "_blank",
      "noopener,noreferrer",
    );
  });
  it.each([
    [
      "pricing",
      { operation: "configure", serviceId: "svc_one", input: {} },
      "/pricing/services/svc_one",
      "PUT",
    ],
    [
      "pricing",
      { operation: "backfill", serviceId: "svc_one" },
      "/pricing/services/svc_one/backfill",
      "POST",
    ],
    [
      "builtin_tool_action",
      { kind: "web_search", action: "delete_key" },
      "/builtin-tools/web_search/credential",
      "DELETE",
    ],
    [
      "list_service_risk_events",
      { serviceId: "svc_one", limit: 10 },
      "/services/svc_one/risk-events?limit=10",
      "GET",
    ],
    [
      "resume_privacy_model_installation",
      { installationId: "model_one" },
      "/privacy-models/model_one/resume",
      "POST",
    ],
    ["sync_config", { operation: "status" }, "/sync/status", "GET"],
    [
      "sync_config",
      { operation: "configure", input: {} },
      "/sync/config",
      "PUT",
    ],
    [
      "sync_config",
      { operation: "passphrase", input: { passphrase: "x" } },
      "/sync/passphrase",
      "PUT",
    ],
    ["sync_config", { operation: "forget" }, "/sync/passphrase", "DELETE"],
    ["sync_config", { operation: "run" }, "/sync/run", "POST"],
  ])("routes %s", async (command, args, path, method) => {
    respond({});
    await webInvoke(command as string, args as Record<string, unknown>);
    expect(fetchMock).toHaveBeenCalledWith(
      `/control/v1${path}`,
      expect.objectContaining({ method }),
    );
  });
  it.each([
    [
      "plugin_action",
      { action: "host" },
      "GET",
      "/control/v1/plugin-host",
      undefined,
    ],
    [
      "plugin_action",
      { action: "update_host", input: { language: "ja" } },
      "PATCH",
      "/control/v1/plugin-host",
      { language: "ja" },
    ],
    [
      "builtin_tool_action",
      {
        kind: "web_search",
        action: "save_key",
        input: {
          profile_id: "search_one",
          secret: "test-key",
          tool: {
            enabled: true,
            backend: "",
            profile_id: "search_one",
            profiles: [
              {
                id: "search_one",
                name: "Exa",
                backend: "external",
                base_url: "https://api.exa.ai",
              },
            ],
          },
        },
      },
      "PUT",
      "/control/v1/builtin-tools/web_search/credential?profile_id=search_one",
      {
        secret: "test-key",
        tool: {
          enabled: true,
          backend: "",
          profile_id: "search_one",
          profiles: [
            {
              id: "search_one",
              name: "Exa",
              backend: "external",
              base_url: "https://api.exa.ai",
            },
          ],
        },
      },
    ],
    [
      "builtin_tool_action",
      {
        kind: "image_generation",
        action: "status",
        input: { profile_id: "search_one" },
      },
      "GET",
      "/control/v1/builtin-tools/image_generation/credential?profile_id=search_one",
      undefined,
    ],
    [
      "plugin_action",
      { action: "stats", key: "powercontext", input: { days: 7 } },
      "GET",
      "/control/v1/plugins/powercontext/stats?days=7",
      undefined,
    ],
    [
      "plugin_action",
      { action: "credits", key: "powercontext" },
      "GET",
      "/control/v1/plugins/powercontext/credits",
      undefined,
    ],
    [
      "plugin_action",
      { action: "revoke_lookups", key: "powercontext" },
      "DELETE",
      "/control/v1/plugins/powercontext/lookup-credentials",
      undefined,
    ],
    [
      "plugin_action",
      {
        action: "action",
        key: "powercontext",
        input: { action: "refresh", session: "session_1" },
      },
      "POST",
      "/control/v1/plugins/powercontext/actions",
      { action: "refresh", session: "session_1" },
    ],
    [
      "plugin_action",
      { action: "clear_workspaces", key: "powercontext" },
      "DELETE",
      "/control/v1/plugins/powercontext/workspaces",
      undefined,
    ],
    [
      "metadata_action",
      { action: "values", key: "project" },
      "GET",
      "/control/v1/metadata/attributes/project/values",
      undefined,
    ],
    [
      "session_plugins",
      { sessionId: "session_1" },
      "GET",
      "/control/v1/request-sessions/session_1/plugins",
      undefined,
    ],
    [
      "session_plugins",
      { sessionId: "session_1", key: "powercontext", input: { paused: true } },
      "PUT",
      "/control/v1/request-sessions/session_1/plugins/powercontext",
      { paused: true },
    ],
    [
      "session_plugins",
      { sessionId: "session_1", key: "powercontext", refresh: true },
      "POST",
      "/control/v1/request-sessions/session_1/plugins/powercontext/refresh",
      undefined,
    ],
  ])("routes %s %o", async (command, args, method, path, body) => {
    respond({});
    await webInvoke(command, args);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe(path);
    expect(init.method ?? "GET").toBe(method);
    expect(
      init.body === undefined ? undefined : JSON.parse(String(init.body)),
    ).toEqual(body);
  });

  it("aborts a web provider test when cancelled", async () => {
    fetchMock.mockImplementationOnce(
      (_path: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("Aborted", "AbortError")),
          );
        }),
    );
    const pending = webInvoke("test_service", {
      serviceId: "svc_one",
      input: { protocol: "openai.responses", model: "m", stream: true },
      testId: "test_web_cancel",
    });
    expect(
      await webInvoke("cancel_service_test", {
        serviceId: "svc_two",
        testId: "test_web_cancel",
      }),
    ).toBe(false);
    expect(
      await webInvoke("cancel_service_test", {
        serviceId: "svc_one",
        testId: "test_web_cancel",
      }),
    ).toBe(true);
    await expect(pending).rejects.toMatchObject({ name: "AbortError" });
    expect(
      await webInvoke("cancel_service_test", {
        serviceId: "svc_one",
        testId: "test_web_cancel",
      }),
    ).toBe(false);
  });

  it("rejects duplicate and malformed web provider test IDs", async () => {
    fetchMock.mockImplementationOnce(
      (_path: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("Aborted", "AbortError")),
          );
        }),
    );
    const pending = webInvoke("test_service", {
      serviceId: "svc_one",
      input: {},
      testId: "test_web_duplicate",
    });
    await expect(
      webInvoke("test_service", {
        serviceId: "svc_one",
        input: {},
        testId: "test_web_duplicate",
      }),
    ).rejects.toThrow("service_test_already_running");
    await expect(
      webInvoke("test_service", {
        serviceId: "svc_one",
        input: {},
        testId: "x".repeat(129),
      }),
    ).rejects.toThrow("service_test_invalid_id");
    await webInvoke("cancel_service_test", {
      serviceId: "svc_one",
      testId: "test_web_duplicate",
    });
    await expect(pending).rejects.toMatchObject({ name: "AbortError" });
  });

  it("rejects native commands, password reset, unsafe URLs and resource paths before fetching", async () => {
    for (const [command, args] of [
      ["restart_core", {}],
      ["set_raw_password", { action: "reset" }],
      ["get_service", { serviceId: "../health" }],
      ["open_external_url", { url: "javascript:alert(1)" }],
      ["sync_config", { operation: "unknown" }],
      ["toString", {}],
    ] as const) {
      await expect(webInvoke(command, args)).rejects.toThrow();
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("encodes model stats query parameters cleanly", async () => {
    respond({ model: "openai/gpt-5.2" });
    await webInvoke("get_model_stats", {
      model: "openai/gpt-5.2",
      from: "2026-11-13T00:00:00+08:00",
      to: "2026-11-14T00:00:00+08:00",
      timeZone: "Asia/Shanghai",
      bucket: "hour",
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/control/v1/model-stats?model=openai%2Fgpt-5.2&from=2026-11-13T00%3A00%3A00%2B08%3A00&to=2026-11-14T00%3A00%3A00%2B08%3A00&time_zone=Asia%2FShanghai&bucket=hour",
      expect.objectContaining({ method: "GET" }),
    );
  });
});
