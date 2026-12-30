// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { CredentialBrokerPanel } from "./CredentialBroker";

const rpc = vi.hoisted(() => vi.fn());
vi.mock("./native-host/core", () => ({
  invoke: rpc,
  isDesktopHost: () => true,
}));
vi.mock("./native-host/event", () => ({
  listen: async (name: string, fn: () => void) => {
    window.addEventListener(name, fn);
    return () => window.removeEventListener(name, fn);
  },
}));

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  rpc.mockReset().mockImplementation(async (command: string) => {
    switch (command) {
      case "credential_broker_state":
        return {
          enabled: false,
          grants: [],
          sources: ["manual", "Passwords"],
          receipts: [],
        };
      default:
        throw new Error("Unexpected command");
    }
  });
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});
async function click(label: string) {
  const button = Array.from(document.querySelectorAll("button")).find(
    (b) => b.getAttribute("aria-label") === label || b.textContent === label,
  );
  if (!button) throw new Error("Missing button " + label);
  await act(async () => button.click());
}
it("offers skill installation without a project, service or key form", async () => {
  const install = vi.fn();
  await act(async () =>
    root.render(<CredentialBrokerPanel onInstall={install} />),
  );
  expect(host.querySelector("input")).toBeNull();
  await click("安装「私密输入」Skill");
  expect(install).toHaveBeenCalledOnce();
  expect(rpc).toHaveBeenCalledTimes(1);
});
it("shows the scoped grant and revokes it using only its public identifier", async () => {
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual"],
    receipts: [],
    grants: [
      {
        id: "grant1",
        host: "api.example.com",
        reuse_path: "/v1/*",
        scheme: "bearer",
        expires: Date.now() + 900000,
        session: "Pi · b0a826fb",
      },
    ],
  });
  rpc.mockResolvedValueOnce(undefined);
  await act(async () => root.render(<CredentialBrokerPanel />));
  expect(host.textContent).toContain("api.example.com");
  expect(host.textContent).toContain("GET /v1/*");
  expect(host.textContent).toContain("Pi · b0a826fb");
  expect(host.textContent).not.toContain("Codex");
  await click("撤销");
  expect(rpc).toHaveBeenCalledWith("credential_broker_revoke", {
    id: "grant1",
  });
  expect(host.textContent).not.toContain("b0a826fb");
});

it("shows a pending request banner and opens the isolated native input window", async () => {
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual", "onepassword"],
    pending: {
      id: "req1",
      agent: "Claude Code",
      host: "api.stripe.com",
      scheme: "bearer",
      field_count: 1,
      expires: Date.now() + 95000,
    },
    grants: [],
    receipts: [],
  });
  rpc.mockResolvedValueOnce(undefined);
  await act(async () => root.render(<CredentialBrokerPanel />));
  expect(host.textContent).toContain("Claude Code 正在等待隐私输入");
  expect(host.textContent).toContain("https://api.stripe.com");
  expect(host.textContent).toContain("1 个附加字段");
  expect(host.querySelector("input")).toBeNull();
  await click("打开填写窗口");
  expect(rpc).toHaveBeenCalledWith("credential_broker_open_pending");
});

it("can revoke an unused private entry without exposing its marker", async () => {
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual"],
    receipts: [],
    grants: [
      {
        id: "revoke-project",
        host: "项目名称",
        scheme: "placeholder",
        expires: Date.now() + 900000,
        session: "Claude Code · b0a826fb",
      },
    ],
  });
  rpc.mockResolvedValueOnce(undefined);
  await act(async () => root.render(<CredentialBrokerPanel />));
  expect(host.textContent).toContain("项目名称");
  expect(host.textContent).toContain("受保护的输入");
  expect(host.textContent).not.toContain("revoke-project");
  await click("撤销");
  expect(rpc).toHaveBeenCalledWith("credential_broker_revoke", {
    id: "revoke-project",
  });
  expect(host.textContent).not.toContain("项目名称");
});
it("refreshes receipts from the change event without requesting credentials", async () => {
  await act(async () => root.render(<CredentialBrokerPanel />));
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual", "keychain"],
    receipts: [
      {
        agent: "Claude Code",
        host: "example.org",
        path: "/v1/balance",
        status: 200,
        time: Date.now(),
        result: "redacted",
        reused: false,
      },
      {
        host: "placeholder",
        status: 200,
        time: Date.now(),
        result: "protected",
        reused: false,
      },
      {
        host: "terminal",
        status: 200,
        time: Date.now(),
        result: "executed",
        reused: false,
      },
      {
        host: "process",
        status: 200,
        time: Date.now(),
        result: "executed",
        reused: false,
      },
    ],
    grants: [],
  });
  await act(async () => {
    window.dispatchEvent(new Event("credential-broker-changed"));
  });
  expect(host.textContent).toContain("example.org");
  expect(host.textContent).toContain("GET /v1/balance");
  expect(host.textContent).toContain("Claude Code");
  expect(host.textContent).toContain("受保护的输入");
  expect(host.textContent).toContain("已生成占位符");
  expect(host.textContent).toContain("本机命令");
  expect(host.textContent).toContain("Agent 终端");
  expect(host.textContent).toContain("命令已执行");
  expect(host.querySelector("input")).toBeNull();
  expect(rpc.mock.calls).toEqual([
    ["credential_broker_state"],
    ["credential_broker_state"],
  ]);
});

it("shows compact structured scope rules in the help popover", async () => {
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual", "keychain", "1Password", "Passwords"],
    receipts: [],
    grants: [],
  });
  await act(async () => root.render(<CredentialBrokerPanel />));
  await click("使用说明与示例");
  const popover = document.querySelector("[data-slot='popover-content']");
  expect(popover).not.toBeNull();
  const terms = Array.from(popover!.querySelectorAll("dt")).map((el) =>
    el.textContent?.trim(),
  );
  const definitions = Array.from(popover!.querySelectorAll("dd")).map((el) =>
    el.textContent?.trim(),
  );
  expect(terms).toEqual(["客户端", "常见用途", "隐私保护", "授权确认"]);
  expect(definitions).toHaveLength(4);
  expect(
    popover!.querySelector("button[aria-label='复制示例']"),
  ).not.toBeNull();
});
