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
  await click("安装「向你申请密码和密钥」Skill");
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

it("refreshes receipts from the change event without requesting credentials", async () => {
  await act(async () => root.render(<CredentialBrokerPanel />));
  rpc.mockResolvedValueOnce({
    enabled: true,
    sources: ["manual", "keychain"],
    receipts: [
      {
        host: "example.org",
        status: 200,
        time: Date.now(),
        result: "redacted",
        reused: false,
      },
    ],
    grants: [],
  });
  await act(async () => {
    window.dispatchEvent(new Event("credential-broker-changed"));
  });
  expect(host.textContent).toContain("example.org");
  expect(host.querySelector("input")).toBeNull();
  expect(rpc.mock.calls).toEqual([
    ["credential_broker_state"],
    ["credential_broker_state"],
  ]);
});
