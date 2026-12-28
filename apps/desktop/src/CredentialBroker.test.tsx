// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import {
  CredentialApprovalWindow,
  isCredentialApprovalWindow,
  CredentialBrokerPanel,
} from "./CredentialBroker";
import { settleClosedLayer } from "./lib/test-layer-settle";
import type { BrokerApproval } from "./native-host/bindings";

const rpc = vi.hoisted(() => vi.fn());
vi.mock("./native-host/core", () => ({
  invoke: rpc,
  isDesktopHost: () => true,
}));
const testWindow = vi.hoisted(() => ({ label: "main", close: vi.fn() }));
vi.mock("./native-host/window", () => ({ getCurrentWindow: () => testWindow }));
vi.mock("./native-host/event", () => ({
  listen: async (name: string, fn: () => void) => {
    window.addEventListener(name, fn);
    return () => window.removeEventListener(name, fn);
  },
}));

let pending: BrokerApproval | null;
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  testWindow.label = "credential-approval-one";
  pending = {
    id: "one",
    reason: "核对本月余额和付款记录",
    session: "",
    host: "api.example.com",
    resource: "/v1/balance?limit=2",
    scheme: "bearer",
    sources: ["manual", "onepassword", "1Password", "Passwords"],
  };
  rpc.mockReset().mockImplementation(async (command: string) => {
    switch (command) {
      case "credential_broker_state":
        return {
          enabled: false,
          grants: [],
          sources: ["manual", "Passwords"],
          receipts: [],
        };
      case "credential_broker_pending":
        return pending;
      case "credential_broker_decide":
        pending = null;
        return;
      case "credential_broker_open_manager":
        return;
      case "credential_broker_choices":
        return [
          {
            id: "opaque",
            title: "Example token",
            vault: "Work",
            matched: true,
          },
        ];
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
function secret() {
  const input = document.querySelector<HTMLInputElement>(
    'input[type="password"]',
  );
  if (!input) throw new Error("No masked input");
  return input;
}
it("keeps the approval surface out of the main window and inspectors", () => {
  for (const label of [
    "main",
    "trajectory-inspector-1",
    "plugin-approval",
    "",
  ]) {
    testWindow.label = label;
    expect(isCredentialApprovalWindow()).toBe(false);
  }
  testWindow.label = "credential-approval-request1";
  expect(isCredentialApprovalWindow()).toBe(true);
});

it("owns its entire window and rejects on Escape without submitting an input", async () => {
  await act(async () => root.render(<CredentialApprovalWindow />));
  expect(host.querySelector('main[role="alertdialog"]')).not.toBeNull();
  expect(
    document.querySelector('[data-slot="alert-dialog-overlay"]'),
  ).toBeNull();
  const field = secret();
  field.value = "sensitive";
  field.focus();
  for (const event of [
    new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
    new KeyboardEvent("keydown", {
      key: "Escape",
      isComposing: true,
      bubbles: true,
    }),
  ]) {
    await act(async () => {
      field.dispatchEvent(event);
    });
  }
  expect(rpc).toHaveBeenCalledTimes(1);
  await act(async () => {
    field.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
    );
  });
  expect(field.value).toBe("");
  expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
    id: "one",
    answer: expect.objectContaining({
      source: "deny",
      secret: "",
      remember: false,
    }),
  });
  expect(rpc).toHaveBeenCalledTimes(2);
});

it("offers skill installation without a project, service or key form", async () => {
  const install = vi.fn();
  await act(async () =>
    root.render(<CredentialBrokerPanel onInstall={install} />),
  );
  expect(host.querySelector("input")).toBeNull();
  await click("安装「向你申请密码和密钥」Skill");
  expect(install).toHaveBeenCalledOnce();
  expect(rpc).toHaveBeenCalledTimes(1);
});
it.each([true, false])(
  "handles a single manual prompt, allow=%s",
  async (allow) => {
    await act(async () => root.render(<CredentialApprovalWindow />));
    expect(document.body.textContent).toContain("https://api.example.com");
    expect(document.body.textContent).toContain("GET /v1/balance?limit=2");
    const field = secret();
    field.value = "synthetic-input";
    expect(JSON.stringify(rpc.mock.calls)).not.toContain("synthetic-input");
    await click(allow ? "仅允许这一次" : "拒绝");
    await settleClosedLayer();
    expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
      id: "one",
      answer: {
        remember: false,
        source: allow ? "manual" : "deny",
        secret: allow ? "synthetic-input" : "",
        username: "",
        choice: "",
      },
    });
    expect(field.value).toBe("");
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
  },
);
it("opens a chosen password manager only on click and waits for the user", async () => {
  await act(async () => root.render(<CredentialApprovalWindow />));
  expect(rpc).toHaveBeenCalledTimes(1);
  await click("1Password");
  expect(rpc).toHaveBeenCalledWith("credential_broker_open_manager", {
    id: "one",
    name: "1Password",
  });
  expect(secret().value).toBe("");
  expect(rpc).toHaveBeenCalledTimes(2);
});
it("clears unused input before selecting a vault item and passes only its prompt-scoped ID", async () => {
  await act(async () => root.render(<CredentialApprovalWindow />));
  const field = secret();
  field.value = "unused";
  await click("从 1Password 选择");
  expect(field.value).toBe("");
  expect(rpc).toHaveBeenCalledWith("credential_broker_choices", { id: "one" });
  await click("仅允许这一次");
  await settleClosedLayer();
  expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
    id: "one",
    answer: {
      remember: false,
      source: "onepassword",
      secret: "",
      username: "",
      choice: "opaque",
    },
  });
  expect(JSON.stringify(rpc.mock.calls)).not.toContain("unused");
});
it("isolates prompts across disconnects and requires a username for Keychain", async () => {
  await act(async () => root.render(<CredentialApprovalWindow />));
  secret().value = "unused";
  pending = {
    ...pending!,
    id: "two",
    scheme: "basic",
    sources: ["manual", "keychain"],
  };
  await act(async () => {
    window.dispatchEvent(new Event("credential-broker-changed"));
  });
  expect(rpc).toHaveBeenCalledTimes(1);
  testWindow.label = "credential-approval-two";
  await act(async () => root.render(<CredentialApprovalWindow key="two" />));
  expect(secret().value).toBe("");
  await click("系统钥匙串");
  const username = document.querySelector<HTMLInputElement>("input");
  if (!username) throw new Error("No username input");
  username.value = "sample";
  await click("仅允许这一次");
  await settleClosedLayer();
  expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
    id: "two",
    answer: {
      remember: false,
      source: "keychain",
      secret: "",
      username: "sample",
      choice: "",
    },
  });
});

it("offers opt-in reuse only when the broker recognizes an agent session", async () => {
  pending = {
    ...pending!,
    agent: "Claude Code",
    session: "Claude Code · b0a826fb",
    reuse_path: "/v1/*",
  };
  await act(async () => root.render(<CredentialApprovalWindow />));
  const box = document.querySelector<HTMLButtonElement>('[role="checkbox"]');
  expect(box?.getAttribute("aria-checked")).toBe("false");
  expect(host.querySelector("h1")?.textContent).toBe(
    "Claude Code 请你填写信息",
  );
  expect(document.body.textContent).toContain("Claude Code · b0a826fb");
  expect(host.textContent).toContain("仅限本站 GET /v1/*");
  expect(host.textContent).toContain("申请理由可以不同");
  expect(host.textContent).toContain("须明确指定本次授权才能免弹窗");
  expect(host.textContent).not.toContain("切换账号");
  expect(document.body.textContent).not.toContain("Codex");
  await act(async () => box?.click());
  secret().value = "synthetic-input";
  expect(host.textContent).toContain("Agent 会收到本次授权编号");
  await click("允许 15 分钟");
  await settleClosedLayer();
  expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
    id: "one",
    answer: expect.objectContaining({ remember: true, source: "manual" }),
  });
});

it.each([false, true])(
  "renders a field-only form with no built-in key, allow=%s",
  async (allow) => {
    pending = {
      ...pending!,
      scheme: "fields",
      sources: ["manual"],
      fields: [
        {
          label: "公司编号",
          header: "X-Company-Id",
          type: "text",
          hint: "选择账单所属公司",
        },
        { label: "校验码", header: "X-Check", type: "secret" },
        { label: "月份", header: "X-Month", type: "number" },
      ],
    };
    await act(async () => root.render(<CredentialApprovalWindow />));
    expect(host.textContent).toContain("核对本月余额和付款记录");
    expect(host.textContent).toContain("X-Company-Id");
    expect(host.textContent).toContain("选择账单所属公司");
    expect(host.textContent).not.toContain("API 密钥");
    const fields = Array.from(host.querySelectorAll("input"));
    expect(fields.map((input) => input.type)).toEqual([
      "text",
      "password",
      "text",
    ]);
    fields[0].value = "example-company";
    fields[1].value = "fake-code";
    fields[2].value = "bad";
    await click("仅允许这一次");
    expect(rpc).toHaveBeenCalledTimes(1);
    fields[2].value = "12";
    await click(allow ? "仅允许这一次" : "拒绝");
    expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
      id: "one",
      answer: {
        remember: false,
        source: allow ? "manual" : "deny",
        username: "",
        choice: "",
        secret: "",
        ...(allow ? { values: ["example-company", "fake-code", "12"] } : {}),
      },
    });
    expect(fields.every((input) => input.value === "")).toBe(true);
  },
);

it("sends only the filled values for a mixed form, in request order", async () => {
  pending = {
    ...pending!,
    fields: [
      { label: "公司编号", header: "X-Company-Id", type: "text" },
      {
        label: "地区",
        header: "X-Region",
        type: "select",
        options: ["eu", "us"],
      },
    ],
  };
  await act(async () => root.render(<CredentialApprovalWindow />));
  const company = host.querySelector<HTMLInputElement>(
    'input[aria-label="公司编号"]',
  )!;
  company.value = "demo-id";
  secret().value = "fake-key";
  const select = host.querySelector<HTMLButtonElement>('[role="combobox"]')!;
  await act(async () => select.click());
  const eu = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((option) => option.textContent === "eu")!;
  await act(async () =>
    eu.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
    ),
  );
  await settleClosedLayer();
  await click("仅允许这一次");
  expect(rpc).toHaveBeenCalledWith("credential_broker_decide", {
    id: "one",
    answer: {
      remember: false,
      source: "manual",
      username: "",
      choice: "",
      secret: "fake-key",
      values: ["demo-id", "eu"],
    },
  });
});

it("warns before retiring the previous account on a host", async () => {
  pending = {
    ...pending!,
    session: "Claude Code · b0a826fb",
    switch_account: true,
  };
  await act(async () => root.render(<CredentialApprovalWindow />));
  expect(host.textContent).toContain("切换账号");
  expect(host.textContent).toContain("清除本会话在该域名下的旧授权");
  expect(
    host.querySelector('[role="checkbox"]')?.getAttribute("aria-checked"),
  ).toBe("false");
});

it("never offers reuse to an unscoped peer", async () => {
  await act(async () => root.render(<CredentialApprovalWindow />));
  expect(document.querySelector('[role="checkbox"]')).toBeNull();
  expect(document.body.textContent).toContain("仅允许这一次");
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
        scheme: "bearer",
        expires: Date.now() + 900000,
        session: "Pi · b0a826fb",
      },
    ],
  });
  rpc.mockResolvedValueOnce(undefined);
  await act(async () => root.render(<CredentialBrokerPanel />));
  expect(host.textContent).toContain("api.example.com");
  expect(host.textContent).toContain("Pi · b0a826fb");
  expect(host.textContent).not.toContain("Codex");
  await click("立即撤销");
  expect(rpc).toHaveBeenCalledWith("credential_broker_revoke", {
    id: "grant1",
  });
  expect(host.textContent).not.toContain("b0a826fb");
});
