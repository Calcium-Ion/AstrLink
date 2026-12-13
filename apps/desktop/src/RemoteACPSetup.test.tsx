// @vitest-environment happy-dom
// @vitest-environment-options {"url":"https://gateway.example/"}
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { applyLocale } from "./i18n";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { WebAgentTools } from "./WebAgentTools";
import { RemoteACPSetup } from "./RemoteACPSetup";
import {
  skillCommand,
  skillDirectory,
  skillZip,
  remoteCall,
  validAlias,
  type RemoteGrant,
} from "./remote-acp-model";
import type { RelayStatus } from "./acp-relay-model";
const { requests, request } = vi.hoisted(() => ({
  requests: vi.fn(),
  request: vi.fn(),
}));
vi.mock("./bridge", () => ({ listRequestRecords: requests }));
vi.mock("./web-transport", () => ({ consoleRequest: request }));
let container: HTMLDivElement, root: Root;
beforeEach(async () => {
  vi.clearAllMocks();
  await applyLocale("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  await settleClosedLayer();
});
function button(text: string) {
  const result = [...document.querySelectorAll("button")].find((b) =>
    b.textContent?.trim().startsWith(text),
  );
  if (!result) throw Error("missing button " + text);
  return result;
}
const worker = {
  id: "1",
  name: "linux",
  online: true,
  projects: ["api"],
  agents: ["codex"],
};
const grant: RemoteGrant = {
  id: "2",
  name: "my-pi",
  worker: "linux",
  agent: "codex",
  project: "api",
  mode: "run",
  review: true,
};
const status: RelayStatus = {
  instance: "server",
  workers: [worker],
  grants: [grant],
  agents: [],
  turns: [],
  candidates: [],
};

it("uses the most recent redaction evidence per client and lets the user switch installation targets", async () => {
  const record = (client_type: string, summary: string, kind = "privacy") => ({
    client_type,
    events: [{ kind, summary }],
    started_at: "2026-09-01T11:00:00Z",
  });
  requests.mockResolvedValue({
    items: [
      record("codex", "redact · 2 · skill", "plugin"),
      record("pi", "allow"),
      record("pi", "redact · 1 · skill"),
      record("claude_code", "redact · 4 · notice"),
      record("claude_code", "redact · 2 · skill"),
    ],
  });
  const onACP = vi.fn();
  await act(async () => root.render(<WebAgentTools onACP={onACP} />));
  expect(requests).toHaveBeenCalledWith({ limit: 100 });
  expect(container.textContent).toContain("Redaction skill for Pi");
  expect(container.textContent).toContain("~/.agents/skills");
  expect(container.querySelector("a[download]")?.getAttribute("href")).toEqual(
    skillZip,
  );
  expect(
    container.querySelector('button[aria-pressed="true"]')?.textContent,
  ).toContain("Detected");
  expect(button("Claude Code").textContent).toContain("Not listed");
  expect(button("Codex").textContent).toContain("No evidence");
  await act(async () => button("Claude Code").click());
  expect(container.textContent).toContain("~/.claude/skills");
  expect(container.textContent).toContain("https://gateway.example" + skillZip);
  await act(async () => button("Remote delegation").click());
  expect(onACP).toHaveBeenCalledOnce();
});

it("keeps instructions credential-free and refuses overwriting an existing skill", () => {
  expect(skillDirectory("pi")).toBe(skillDirectory("codex"));
  expect(skillDirectory("dsh")).toBe(".agents/skills");
  expect(skillDirectory("grok")).toBe(".grok/skills");
  const mac = skillCommand("https://demo.example", "pi", "posix");
  const windows = skillCommand("https://demo.example", "cursor", "windows");
  for (const cmd of [mac, windows]) {
    expect(cmd).toContain("https://demo.example" + skillZip);
    expect(cmd).toContain("Skill already installed");
    expect(cmd).not.toMatch(/token|Bearer|-Force|astrlink-debug/);
  }
  expect(mac).toContain("unzip -n");
  expect(windows).toContain(".cursor/skills");
  expect(windows).toContain("Expand-Archive");
  expect(validAlias("../other")).toBe(false);
  expect(validAlias("a".repeat(65))).toBe(false);
});

it("uses the shared directory for oi on remote clients", () => {
  expect(skillDirectory("oi")).toBe(".agents/skills");
  expect(skillCommand("https://gateway.example", "oi", "posix")).toContain(
    ".agents/skills",
  );
});

it("uses the Antigravity CLI skill directory on both platforms", () => {
  const dir = ".gemini/antigravity-cli/skills";
  expect(skillDirectory("agy")).toBe(dir);
  for (const shell of ["posix", "windows"] as const) {
    expect(skillCommand("https://gateway.example", "agy", shell)).toContain(
      dir,
    );
  }
});

it("separates editor launch settings from optional caller approvals", () => {
  expect(remoteCall(grant)).toBe(
    "astrlink-acp --remote my-pi run linux/codex --project api --async --approval caller -- 'hi'",
  );
  expect(remoteCall({ ...grant, review: false })).not.toContain("--approval");
  expect(
    JSON.parse(remoteCall({ ...grant, mode: "stdio", review: false })),
  ).toEqual({
    command: "astrlink-acp",
    args: ["--remote", "my-pi", "stdio", "linux/codex", "--project", "api"],
  });
});

it("preselects caller review for new delegations only, keeping an explicit opt-out", async () => {
  await act(async () =>
    root.render(<RemoteACPSetup status={status} onUpdate={vi.fn()} />),
  );
  await act(async () => button("Authorize device").click());
  const approval = () =>
    document.querySelector<HTMLButtonElement>(
      '[role="dialog"] [role="checkbox"]',
    );
  expect(approval()?.getAttribute("aria-checked")).toBe("true");
  await act(async () => approval()!.click());
  await act(async () => button("Editor").click());
  expect(approval()).toBeNull();
  await act(async () => button("Delegation").click());
  expect(approval()?.getAttribute("aria-checked")).toBe("false");
});

it("keeps existing grants without caller review on manual approval", async () => {
  await act(async () =>
    root.render(
      <RemoteACPSetup
        status={{ ...status, grants: [{ ...grant, review: false }] }}
        onUpdate={vi.fn()}
      />,
    ),
  );
  const panel = container.querySelector('[data-slot="remote-grants"]')!;
  const connect = [...panel.querySelectorAll("button")].find(
    (b) => b.textContent === "Connect",
  )!;
  await act(async () => connect.click());
  const dialog = document.querySelector('[role="dialog"]');
  expect(dialog?.textContent).toContain("--client pi --approval manual");
  expect(dialog?.textContent).not.toContain("--approval caller");
  expect(dialog?.textContent).not.toContain("Caller AI");
});

it("only offers online workers and shows device-specific instructions, never a saved token", async () => {
  const onUpdate = vi.fn();
  await act(async () =>
    root.render(
      <RemoteACPSetup
        status={{ ...status, workers: [] }}
        onUpdate={onUpdate}
      />,
    ),
  );
  expect(button("Authorize device").disabled).toBe(true);
  await act(async () =>
    root.render(<RemoteACPSetup status={status} onUpdate={onUpdate} />),
  );
  expect(button("Authorize device").disabled).toBe(false);
  const grantPanel = container.querySelector('[data-slot="remote-grants"]')!;
  const guide = [...grantPanel.querySelectorAll("button")].find(
    (b) => b.textContent === "Connect",
  )!;
  await act(async () => guide.click());
  const dialog = document.querySelector('[role="dialog"]');
  expect(dialog?.textContent).toContain("astrlink-acp login");
  expect(dialog?.textContent).toContain(
    "--name my-pi --token-file ./acp-my-pi.token",
  );
  expect(dialog?.textContent).toContain(remoteCall(grant));
  expect(dialog?.textContent).not.toContain("Download acp-");
  expect(request).not.toHaveBeenCalled();
  expect(dialog?.textContent).toContain("--client pi --approval caller");
  await act(async () =>
    dialog!.querySelector<HTMLButtonElement>('[role="checkbox"]')!.click(),
  );
  expect(dialog?.textContent).toContain("--approval caller --pi-extension");
  await act(async () => button("Manual").click());
  expect(dialog?.textContent).toContain("--approval manual --pi-extension");
  expect(dialog?.textContent).not.toContain("--approval caller");
  await act(async () => {
    dialog!.querySelector('[role="combobox"]')!.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        button: 0,
        pointerType: "mouse",
      }),
    );
  });
  const agy = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((option) => option.textContent?.trim() === "Antigravity");
  await act(async () => agy!.click());
  await settleClosedLayer();
  expect(dialog?.textContent).toContain("--client agy --approval manual");
  expect(dialog?.textContent).toContain("/skills reload");
  expect(dialog?.textContent).not.toContain("--pi-extension");
});

it("does not deliver issued secrets to the shared status or expose them in command text", async () => {
  const onUpdate = vi.fn();
  const secret = "acpw_" + "9".repeat(48);
  request.mockResolvedValue({ value: { ...status, secret } });
  await act(async () =>
    root.render(
      <RemoteACPSetup
        status={{ ...status, workers: [], grants: [] }}
        onUpdate={onUpdate}
      />,
    ),
  );
  await act(async () => button("Add worker").click());
  const input = document.querySelector<HTMLInputElement>(
    "[role=dialog] input",
  )!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!.call(input, "linux");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => button("Issue credential").click());
  expect(request).toHaveBeenCalledWith("/console/v1/acp", "POST", {
    action: "worker",
    name: "linux",
  });
  expect(onUpdate).toHaveBeenCalledWith(status);
  expect(document.body.textContent).toContain("Download acp-linux.token");
  expect(document.body.textContent).not.toContain(secret);
  expect(document.body.textContent).toContain(
    "--project api=/workspace/api --agent codex",
  );
});
