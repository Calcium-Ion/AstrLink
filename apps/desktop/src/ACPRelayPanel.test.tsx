// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ACPRelayPanel, type ACPRelayView } from "./ACPRelayPanel";
import { paseoSnippet } from "./acp-relay-model";
import type {
  ConfigChange,
  RelayCandidate,
  RelayEditorStatus,
  RelayRoute,
  RelayStatus,
  RelayTurn,
} from "./acp-relay-model";
import type { AgentInstallStatus, AgentToolId } from "./agent-install-model";
import { applyLocale } from "./i18n";
import { settleClosedLayer } from "./lib/test-layer-settle";

const bridge = vi.hoisted(() => ({
  getRelayStatus: vi.fn(),
  getRelayHistory: vi.fn(),
  getRelayDetail: vi.fn(),
  changeRelay: vi.fn(),
  getRelayEditors: vi.fn(),
  applyRelayEditor: vi.fn(),
  getRelayLauncher: vi.fn(),
  relayClient: vi.fn(),
  getAgentDebugStatus: vi.fn(),
  installAgentDebug: vi.fn(),
  pickRelayExecutable: vi.fn(),
  pickTerminalDirectory: vi.fn(),
}));
vi.mock("./bridge", () => bridge);

const launcher = {
  path: "/Users/me/.astrlink/acp/astrlink-acp",
  instance: "default",
};
const reviewer: RelayRoute = {
  id: "team-review",
  name: "Team reviewer",
  command: "/bin/team",
  args: ["--acp"],
  path: "/bin/team",
  envKeys: ["PRIVATE_KEY"],
  enabled: true,
  available: true,
  revision: "revision-1",
  probe: { state: "ok" },
};
const claude: RelayCandidate = {
  clientId: "claude",
  id: "claude",
  name: "Claude Code",
  command: "claude-agent-acp",
  args: [],
  path: "",
  envKeys: [],
  enabled: false,
  managed: true,
  available: true,
  revision: "",
  clientCommand: "claude",
  clientPath: "/tools/claude",
  needsAdapter: true,
};
const zedPath = "/Users/me/.config/zed/settings.json";
const editors: RelayEditorStatus[] = [
  { editor: "zed", path: zedPath, detected: true, entries: [] },
  {
    editor: "jetbrains",
    path: "/Users/me/.jetbrains/acp.json",
    detected: false,
    entries: [],
  },
];
const tools: AgentInstallStatus = {
  cli_binary: true,
  tools: [
    {
      id: "claude",
      wsl: null,
      detected: true,
      skills: [
        {
          id: "acp-delegate",
          installed: false,
          preview_paths: ["/Users/me/.claude/skills/acp-delegate/SKILL.md"],
        },
      ],
      cli_access: "allow_rules",
      cli_access_installed: false,
      guard: "deny_rules",
      guard_installed: false,
    },
  ],
  shared_paths: [],
  wsl_unchecked: [],
};
const waiting: RelayTurn = {
  id: "turn-1",
  agent: "team-review",
  agentName: "Team reviewer",
  client: "Claude Code",
  directory: "/work/astrlink",
  task: "Review the relay change",
  state: "permission",
  started: new Date().toISOString(),
  steps: [
    {
      id: "call-1",
      title: "Read relay.go",
      kind: "read",
      status: "completed",
      time: new Date().toISOString(),
    },
  ],
  permission: {
    id: "permission-1",
    title: "go test ./internal/acprelay",
    options: [
      { optionId: "allow", name: "Allow once", kind: "allow_once" },
      { optionId: "reject", name: "Reject", kind: "reject_once" },
    ],
  },
};
const completed: RelayTurn = {
  ...waiting,
  id: "turn-2",
  task: "Summarize this week’s changes",
  state: "completed",
  ended: new Date().toISOString(),
  permission: undefined,
};

function relay(change: Partial<RelayStatus> = {}): RelayStatus {
  return {
    instance: "default",
    agents: [reviewer],
    candidates: [],
    turns: [],
    ...change,
  };
}

let container: HTMLDivElement, root: Root;
const onPendingChange = vi.fn();
const onDirtyChange = vi.fn();
async function render(ready: boolean, view?: ACPRelayView) {
  await act(async () =>
    root.render(
      <ACPRelayPanel
        isReady={ready}
        request={view ? { view } : undefined}
        onPendingChange={onPendingChange}
        onDirtyChange={onDirtyChange}
      />,
    ),
  );
}
function buttonIn(scope: ParentNode, text: string) {
  const el = [...scope.querySelectorAll("button")].find(
    (b) => b.textContent?.trim() === text,
  );
  if (!el) throw new Error("Missing button " + text);
  return el;
}
const button = (text: string) => buttonIn(document, text);
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const detail = () =>
  container.querySelector<HTMLElement>('[data-slot="acp-turn-detail"]')!;
async function openTab(label: string, scope: ParentNode = container) {
  const tab = [...scope.querySelectorAll('[role="tab"]')].find((el) =>
    el.textContent?.startsWith(label),
  )!;
  await act(async () => {
    tab.dispatchEvent(
      new MouseEvent("mousedown", { bubbles: true, button: 0 }),
    );
  });
}

beforeEach(async () => {
  (
    globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  vi.clearAllMocks();
  bridge.changeRelay.mockReset();
  await applyLocale("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  bridge.getRelayStatus.mockResolvedValue(relay());
  bridge.getRelayEditors.mockResolvedValue(editors);
  bridge.getAgentDebugStatus.mockResolvedValue(tools);
  bridge.getRelayLauncher.mockResolvedValue(launcher);
  bridge.relayClient.mockReset().mockResolvedValue({ state: "ready" });
  localStorage.removeItem("astrlink:acp-project:default:codex");
  localStorage.removeItem("astrlink:acp-project:default:claude");
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  await settleClosedLayer();
});

it("waits for Core, then shares a detected agent with its switch", async () => {
  const discovered = relay({ agents: [], candidates: [claude] });
  bridge.getRelayStatus.mockResolvedValue(discovered);
  bridge.changeRelay.mockResolvedValue({
    ...discovered,
    agents: [
      {
        ...claude,
        enabled: true,
        revision: "r1",
        probe: { state: "preparing" },
      },
    ],
  });
  await render(false);
  expect(bridge.getRelayStatus).not.toHaveBeenCalled();
  await render(true);
  expect(container.textContent).toContain("downloads its connector");
  expect(container.textContent).toContain("Share an agent");
  expect(container.textContent).toContain("Lody, T3 Code or Paseo");
  expect(container.textContent).not.toMatch(/Zed|JetBrains/);
  expect(container.textContent).toContain("acpl ask Claude Code");
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[aria-label="Share Claude Code"]')!
      .click(),
  );
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "addLocal",
    agent: "claude",
  });
  expect(container.textContent).toContain("Preparing the connector");
  expect(container.textContent).toContain("Claude Code is getting ready");
});

async function openEditorSettings() {
  await openClientPreset("Other clients");
  const summary = [...dialog()!.querySelectorAll("summary")].find(
    (item) => item.textContent === "Manage editor settings",
  );
  await act(async () => summary!.click());
  expect(dialog()!.textContent).toContain("Not connected");
  await act(async () => buttonIn(dialog()!, "Connect").click());
  await settleClosedLayer();
}

it("previews the Zed settings change and writes it on request", async () => {
  bridge.applyRelayEditor.mockResolvedValue({
    path: zedPath,
    launcher,
    lines: [
      { kind: "context", name: "Ollama" },
      { kind: "add", name: "Team reviewer · AstrLink", route: "team-review" },
    ],
    changed: true,
  });
  await render(true);
  await openEditorSettings();
  expect(bridge.applyRelayEditor).toHaveBeenCalledExactlyOnceWith(
    "zed",
    ["team-review"],
    false,
  );
  const preview = dialog()!;
  expect(preview.textContent).toContain("Connect Zed");
  expect(preview.textContent).toContain("~/.config/zed/settings.json");
  expect(preview.textContent).toContain('"Ollama": { … },');
  expect(preview.textContent).toContain(
    '"command": "~/.astrlink/acp/astrlink-acp",',
  );
  expect(preview.textContent).toContain(
    '"args": ["--instance", "default", "stdio", "team-review"]',
  );
  expect(preview.textContent).toContain("settings.json.astrlink.bak");
  await act(async () => buttonIn(preview, "Write to Zed").click());
  expect(bridge.applyRelayEditor).toHaveBeenLastCalledWith(
    "zed",
    ["team-review"],
    true,
  );
  await settleClosedLayer();
  expect(dialog()).toBeNull();
  expect(bridge.getRelayEditors).toHaveBeenCalledTimes(2);
});

it("leaves an unchecked agent out of the editor preview", async () => {
  bridge.applyRelayEditor.mockResolvedValue({
    path: zedPath,
    launcher,
    lines: [],
    changed: false,
  });
  await render(true);
  await openEditorSettings();
  await act(async () =>
    dialog()!.querySelector<HTMLButtonElement>('[role="checkbox"]')!.click(),
  );
  expect(bridge.applyRelayEditor).toHaveBeenLastCalledWith("zed", [], false);
  expect(dialog()!.textContent).toContain("Up to date");
  expect(buttonIn(dialog()!, "Write to Zed").disabled).toBe(true);
});

it("installs the delegation skill only for the chosen tool", async () => {
  bridge.installAgentDebug.mockResolvedValue(undefined);
  await render(true);
  expect(container.textContent).toContain("Delegation skill not installed");
  await act(async () => button("Install").click());
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(confirm.textContent).toContain(
    "Install the delegation skill for Claude Code",
  );
  expect(confirm.textContent).toContain("Monitor");
  expect(buttonIn(confirm, "Caller AI").getAttribute("aria-checked")).toBe(
    "true",
  );
  expect(confirm.querySelector('[role="checkbox"]')).toBeNull();
  await act(async () => buttonIn(confirm, "Install").click());
  await settleClosedLayer();
  expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
    ["acp-delegate"],
    [{ id: "claude", wsl: null, approval: "caller" }],
  );
  expect(bridge.getAgentDebugStatus).toHaveBeenCalledTimes(2);
});

it("persists an explicit ask-per-task choice on the first install", async () => {
  bridge.installAgentDebug.mockResolvedValue(undefined);
  await render(true);
  await act(async () => button("Install").click());
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  await act(async () => buttonIn(confirm, "Ask per task").click());
  await act(async () => buttonIn(confirm, "Install").click());
  await settleClosedLayer();
  expect(bridge.installAgentDebug).toHaveBeenCalledWith(
    ["acp-delegate"],
    [{ id: "claude", wsl: null, approval: "ask" }],
  );
});

function withInstalledSkill(...ids: AgentToolId[]) {
  bridge.getAgentDebugStatus.mockResolvedValue({
    ...tools,
    tools: ids.map((id) => ({
      ...tools.tools[0],
      id,
      skills: [
        {
          ...tools.tools[0].skills[0],
          installed: true,
          preview_paths: [
            "~/.agents/skills/acp-delegate/SKILL.md",
            ...(id === "codex" ? ["~/.codex/AGENTS.md"] : []),
          ],
          ...(id === "pi"
            ? { pi_extension_path: "~/.pi/agent/extensions/acp.ts" }
            : {}),
        },
      ],
    })),
  });
}

const codexRoute = {
  ...reviewer,
  id: "codex",
  clientId: "codex",
  name: "Codex",
};
const piRoute = { ...reviewer, id: "pi", clientId: "pi", name: "Pi" };

it("names the caller reviewing a different agent's tool requests in Chinese", async () => {
  await applyLocale("zh-CN");
  withInstalledSkill("pi");
  bridge.getRelayStatus.mockResolvedValue(relay({ agents: [codexRoute] }));
  await render(true);
  await act(async () => button("已安装").click());
  expect(container.textContent).toContain("acpl 让 Codex 在后台检查当前改动");
  expect(container.textContent).toContain("让 Pi 自行判断");
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[aria-label="Pi 的委派设置"]')!
      .click(),
  );
  const dialog = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(buttonIn(dialog, "AI自行判断").getAttribute("aria-checked")).toBe(
    "true",
  );
  expect(dialog.textContent).toContain("由 Pi 决定是否允许本次操作");
  expect(dialog.textContent).toContain("1 分钟");
  expect(dialog.textContent).toContain("「任务」");
  expect(dialog.textContent).not.toContain("{{tool}}");
});

it("lets each caller choose its own target and copies the selected dev example", async () => {
  withInstalledSkill("codex", "pi");
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      instance: "dev",
      agents: [{ ...claude, enabled: true }, codexRoute, piRoute],
    }),
  );
  await render(true);
  const [codex, pi] = [
    ...container.querySelectorAll<HTMLButtonElement>(
      '[data-slot="acp-callers"] section:last-child button[aria-expanded]',
    ),
  ];
  await act(async () => {
    codex.click();
    pi.click();
  });
  const fromCodex = codex.closest("li")!;
  const fromPi = pi.closest("li")!;
  expect(fromCodex.querySelector('[aria-label="Codex"]')).not.toBeNull();
  expect(fromPi.querySelector('[aria-label="Pi"]')).not.toBeNull();
  expect(fromCodex.querySelector('[aria-label="Copy example"]')).toBeNull();
  await act(async () => {
    fromCodex.querySelector<HTMLButtonElement>('[aria-label="Pi"]')!.click();
    fromPi.querySelector<HTMLButtonElement>('[aria-label="Codex"]')!.click();
  });
  expect(fromCodex.textContent).toContain("have Pi review");
  expect(fromPi.textContent).toContain("have Codex review");
  expect(fromPi.textContent).toContain("--approval caller");
  expect(fromCodex.textContent).toContain("--approval caller");
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  try {
    await act(async () => buttonIn(fromPi, "Copy example").click());
    expect(copy).toHaveBeenCalledExactlyOnceWith(
      expect.stringMatching(
        /^acpl .*\(--instance dev\) to have Codex review.*\nUse --approval caller/,
      ),
    );
  } finally {
    copy.mockRestore();
  }
  await act(async () =>
    fromPi.querySelector<HTMLButtonElement>('[role="checkbox"]')!.click(),
  );
  expect(fromPi.textContent).not.toContain("--approval caller");
  expect(fromCodex.textContent).toContain("--approval caller");
  await act(async () =>
    fromPi
      .querySelector<HTMLButtonElement>('[aria-label="Claude Code"]')!
      .click(),
  );
  expect(fromPi.textContent).toContain("have Claude Code review");
  expect(fromPi.textContent).toContain("--approval caller");
});

it("allows delegating to a sole shared agent including the caller itself", async () => {
  withInstalledSkill("codex", "pi");
  bridge.getRelayStatus.mockResolvedValue(relay({ agents: [codexRoute] }));
  await render(true);
  const [codex, pi] = [
    ...container.querySelectorAll<HTMLButtonElement>(
      '[data-slot="acp-callers"] section:last-child button[aria-expanded]',
    ),
  ];
  await act(async () => {
    codex.click();
    pi.click();
  });
  expect(codex.closest("li")!.textContent).toContain(
    "Paste into a new Codex chat",
  );
  expect(codex.closest("li")!.textContent).toContain("have Codex review");
  expect(pi.closest("li")!.textContent).toContain("Paste into a new Pi chat");
  expect(pi.closest("li")!.textContent).toContain("have Codex review");
});

it("maps the agy caller to Antigravity and includes its own managed route", async () => {
  withInstalledSkill("agy");
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      agents: [
        {
          ...reviewer,
          id: "antigravity-2",
          clientId: "antigravity",
          name: "My agy",
        },
        codexRoute,
      ],
    }),
  );
  await render(true);
  await act(async () => button("Installed").click());
  const callers = container.querySelector('[data-slot="acp-callers"]')!;
  expect(callers.querySelector('[aria-label="My agy"]')).not.toBeNull();
  await act(async () =>
    callers.querySelector<HTMLButtonElement>('[aria-label="My agy"]')!.click(),
  );
  expect(callers.textContent).toContain("Paste into a new Antigravity chat");
  expect(callers.textContent).toContain("have My agy review");
});

it("offers oi as a caller, includes its own route and defaults to caller review", async () => {
  withInstalledSkill("oi");
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      agents: [
        { ...reviewer, id: "oi", clientId: "oi", name: "oi" },
        codexRoute,
      ],
    }),
  );
  await render(true);
  await act(async () => button("Installed").click());
  const callers = container.querySelector('[data-slot="acp-callers"]')!;
  expect(callers.querySelector('[aria-label="oi"]')).not.toBeNull();
  await act(async () =>
    callers.querySelector<HTMLButtonElement>('[aria-label="Codex"]')!.click(),
  );
  expect(callers.textContent).toContain("Paste into a new oi chat");
  expect(callers.textContent).toContain("have Codex review");
  expect(callers.textContent).toContain("--approval caller");
  await act(async () =>
    callers
      .querySelector<HTMLButtonElement>(
        '[aria-label="Delegation settings for oi"]',
      )!
      .click(),
  );
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(confirm.textContent).toContain("/reload");
  expect(confirm.querySelector('[role="checkbox"]')).toBeNull();
});

it("keeps Codex examples on manual approval when configured and explains how Codex waits", async () => {
  bridge.getAgentDebugStatus.mockResolvedValue({
    ...tools,
    tools: [
      {
        ...tools.tools[0],
        id: "codex",
        skills: [
          { ...tools.tools[0].skills[0], installed: true, approval: "manual" },
        ],
      },
    ],
  });
  bridge.getRelayStatus.mockResolvedValue(relay({ agents: [piRoute] }));
  await render(true);
  await act(async () => button("Installed").click());
  const callers = container.querySelector('[data-slot="acp-callers"]')!;
  expect(callers.textContent).toContain("--async");
  expect(callers.textContent).not.toContain("--approval caller");
  expect(callers.querySelector('[role="checkbox"]')).toBeNull();
  await act(async () =>
    callers
      .querySelector<HTMLButtonElement>(
        '[aria-label="Delegation settings for Codex"]',
      )!
      .click(),
  );
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(confirm.textContent).toContain("active turn");
  expect(buttonIn(confirm, "Manual").getAttribute("aria-checked")).toBe("true");
  expect(confirm.querySelector('[role="checkbox"]')).toBeNull();
});

function quickButton(label: string) {
  return container.querySelector<HTMLButtonElement>(
    '[data-slot="acp-callers"] button[aria-label="' + label + '"]',
  )!;
}

it("shows undetected apps as a neutral status in both modes and checks again on refresh", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
  bridge.relayClient.mockResolvedValue({ state: "missing" });
  await render(true, "setup");
  function checkRows() {
    for (const name of ["Lody", "T3 Code", "Paseo"]) {
      const row = quickButton("Set up " + name).closest("li")!;
      expect(row.textContent).toContain("Not detected");
      expect(row.textContent).not.toMatch(
        /This computer|Connect on selection|Retry/,
      );
      expect(
        row.querySelector('[role="alert"], [role="status"], [role="combobox"]'),
      ).toBeNull();
      expect(row.querySelectorAll("button")).toHaveLength(1);
    }
  }
  checkRows();
  await act(async () => quickButton("Chat with a role").click());
  checkRows();
  bridge.relayClient.mockResolvedValue({ state: "ready" });
  await act(async () => quickButton("Refresh app connections").click());
  expect(quickButton("Connect T3 Code")).toBeTruthy();
  expect(
    bridge.relayClient.mock.calls.every(([r]) => r.action === "status"),
  ).toBe(true);
});

it("distinguishes Lody without its CLI from a failed workspace check", async () => {
  bridge.relayClient.mockImplementation(async (request) => ({
    state: request.client === "lody" ? "missingCLI" : "missing",
  }));
  await render(true, "setup");
  const row = () => quickButton("Set up Lody").closest("li")!;
  expect(row().textContent).toContain("Quick setup requires the Lody CLI");
  expect(row().textContent).not.toContain("Retry");
  expect(row().querySelector('[role="alert"], [role="status"]')).toBeNull();
  bridge.relayClient.mockImplementation(async (request) => ({
    state: request.client === "lody" ? "login" : "missing",
  }));
  await act(async () => quickButton("Refresh app connections").click());
  expect(row().textContent).toContain("Could not load workspaces");
  expect(row().textContent).toContain("Retry");
});

it("connects only the selected role in the chosen Lody workspace and undoes it without a wizard", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [reviewRole, writerRole] }),
  );
  const workspaces = [
    { id: "one", name: "Personal" },
    { id: "two", name: "Team" },
  ];
  bridge.relayClient.mockImplementation(async (request) =>
    request.client === "lody"
      ? {
          workspace: request.workspace || "one",
          workspaces,
          ...(request.action === "connect"
            ? { state: "connected", roleId: request.roleId }
            : { state: "ready" }),
        }
      : { state: "ready" },
  );
  await render(true, "setup");
  expect(
    bridge.relayClient.mock.calls.every(([r]) => r.action === "status"),
  ).toBe(true);
  await chooseOption(quickButton("Choose workspace"), "Team");
  await chooseOption(quickButton("Allow access to"), "Technical writer");
  await act(async () => quickButton("Connect Lody").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    client: "lody",
    action: "connect",
    mode: "mcp",
    workspace: "two",
    roleId: writerRole.id,
  });
  expect(dialog()).toBeNull();
  expect(container.textContent).toContain(
    "New chats can now call “Technical writer”",
  );
  expect(
    container.querySelector('[data-slot="acp-callers"]')!.textContent,
  ).not.toContain(writerRole.instructions);
  await chooseOption(quickButton("Allow access to"), "Regression review");
  await act(async () => quickButton("Undo Lody").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    client: "lody",
    action: "undo",
    mode: "mcp",
    workspace: "two",
    roleId: writerRole.id,
  });
  expect(quickButton("Connect Lody")).toBeTruthy();
  expect(bridge.getRelayLauncher).not.toHaveBeenCalled();
});

it("installs a T3 Code role group for tools and offers only eligible single roles for direct chat", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [groupRole, reviewRole, writerRole] }),
  );
  bridge.relayClient.mockImplementation(async (r) =>
    r.mode === "acp" && r.client === "lody"
      ? { state: "unsupported" }
      : { state: "ready" },
  );
  await render(true, "setup");
  await act(async () => quickButton("Connect T3 Code").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    action: "connect",
    mode: "mcp",
    client: "t3_code",
    roleId: groupRole.id,
  });
  await act(async () => quickButton("Chat with a role").click());
  expect(quickButton("Connect Lody")).toBeNull();
  expect(container.textContent).toContain("Lody cannot add");
  const choices = await chooseOption(quickButton("Chat with"), reviewRole.name);
  expect(choices).toEqual([reviewRole.name, writerRole.name]);
  await act(async () => quickButton("Connect T3 Code").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    action: "connect",
    mode: "acp",
    client: "t3_code",
    roleId: reviewRole.id,
  });
  await act(async () => quickButton("Connect Paseo").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    action: "connect",
    mode: "acp",
    client: "paseo",
    roleId: reviewRole.id,
  });
});

it.each([
  ["codex", "Codex"],
  ["claude", "Claude Code"],
])(
  "connects Paseo in a picked %s project and preserves cancellation",
  async (provider, label) => {
    bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
    const project = "/work/Project A";
    bridge.relayClient.mockImplementation(async (r) =>
      r.client !== "paseo"
        ? { state: "ready" }
        : r.project
          ? { state: "connected", roleId: reviewRole.id }
          : { state: "project" },
    );
    bridge.pickTerminalDirectory
      .mockResolvedValueOnce(null)
      .mockResolvedValueOnce(project);
    await render(true, "setup");
    if (provider === "claude")
      await chooseOption(quickButton("Which AI do you use in Paseo?"), label);
    const select = () =>
      act(async () => quickButton("Select project Paseo").click());
    await select();
    expect(
      bridge.relayClient.mock.calls.every(([r]) => r.action === "status"),
    ).toBe(true);
    await select();
    expect(bridge.relayClient).toHaveBeenCalledWith({
      client: "paseo",
      action: "connect",
      mode: "mcp",
      roleId: reviewRole.id,
      provider,
      project,
    });
    expect(container.textContent).toContain("Project A");
    expect(container.textContent).toContain("Try this in a new Paseo chat");
    expect(container.textContent).toContain(
      provider === "codex" ? "trusted project" : "approve the tool",
    );
    expect(quickButton("Undo Paseo")).toBeTruthy();
  },
);

it("recovers from connection failures and keeps an externally modified entry intact", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
  await render(true, "setup");
  const row = quickButton("Connect T3 Code").closest("li")!;
  bridge.relayClient.mockRejectedValueOnce(new Error("private data"));
  await act(async () => quickButton("Connect T3 Code").click());
  expect(row.textContent).toContain("Could not confirm");
  expect(row.textContent).not.toContain("private data");
  bridge.relayClient.mockResolvedValueOnce({ state: "conflict" });
  await act(async () => buttonIn(row, "Retry").click());
  expect(row.textContent).toContain("No settings were overwritten");
  expect(quickButton("Undo T3 Code")).toBeNull();
  expect(quickButton("Connect T3 Code")).toBeNull();
});

it("allows removing a role connection after the role becomes unavailable", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ roles: [] }));
  bridge.relayClient.mockResolvedValue({ state: "connected", roleId: "gone" });
  await render(true, "setup");
  await act(async () => quickButton("Undo T3 Code").click());
  expect(bridge.relayClient).toHaveBeenLastCalledWith({
    client: "t3_code",
    action: "undo",
    mode: "mcp",
    roleId: "gone",
  });
});

async function openClientPreset(name: string) {
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[aria-label="Set up ' + name + '"]')!
      .click(),
  );
  return dialog()!;
}

function guideField(name: string) {
  return dialog()!.querySelector<HTMLButtonElement>(
    'button[aria-label="' + name + '"]',
  )!;
}

async function guideAction(label = "Next") {
  await act(async () => buttonIn(dialog()!, label).click());
}

async function switchClient(name: string) {
  await chooseOption(guideField("App"), name);
}

async function openMCP(name: string) {
  const scope = await openClientPreset(name);
  await act(async () => guideField("Let my AI ask a role for help").click());
  return scope;
}

it.each([
  ["Lody", "Launch command"],
  ["T3 Code", "Argument 4"],
  ["Paseo", "~/.paseo/config.json"],
])(
  "starts with a use case before showing any %s fields",
  async (name, field) => {
    await render(true);
    const callers = container.querySelector('[data-slot="acp-callers"]')!;
    expect(callers.textContent).not.toMatch(/Zed|JetBrains|IntelliJ/);
    const rows = [...callers.querySelectorAll("section:first-child li")];
    expect(rows.map((row) => row.querySelector("p")?.textContent)).toEqual([
      "Lody",
      "T3 Code",
      "Paseo",
      "Other clients",
    ]);
    expect(
      rows.every((row) => row.querySelector('[aria-label^="Set up "]')),
    ).toBe(true);
    const scope = await openClientPreset(name);
    expect(guideField("App").textContent).toContain(name);
    expect(scope.textContent).not.toMatch(/MCP|stdio|--instance/);
    expect(bridge.getRelayLauncher).not.toHaveBeenCalled();
    expect(scope.querySelector('[aria-current="step"]')?.textContent).toContain(
      "Choose",
    );
    expect(
      guideField("Chat directly with a role or agent").getAttribute(
        "aria-checked",
      ),
    ).toBe("true");
    await guideAction();
    expect(scope.textContent).toContain(field);
    expect(bridge.applyRelayEditor).not.toHaveBeenCalled();
    await guideAction("Added, try it");
    expect(scope.textContent).toContain("Team reviewer · AstrLink");
    expect(scope.textContent).toContain("Connected");
    expect(scope.textContent).not.toContain("list_roles");
    await guideAction("Done");
    await settleClosedLayer();
    expect(dialog()).toBeNull();
  },
);

it.each([
  ["Lody", "Add server"],
  ["T3 Code", "~/.t3/userdata/settings.json"],
  ["Paseo", ".mcp.json"],
  ["Other clients", "mcpServers"],
])(
  "guides MCP setup in %s without touching client files",
  async (name, text) => {
    bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
    await render(true, "setup");
    const scope = await openMCP(name);
    expect(guideField("App").textContent).toContain(name);
    expect(scope.textContent).toContain("Automatic approvals");
    expect(scope.textContent).not.toContain(launcher.path);
    await guideAction();
    expect(scope.textContent).toContain(text);
    expect(scope.textContent).toContain(launcher.path);
    expect(scope.textContent).not.toContain("--role");
    expect(bridge.applyRelayEditor).not.toHaveBeenCalled();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    await guideAction("Added, try it");
    expect(scope.textContent).toContain("list_roles");
    expect(scope.textContent).toContain("run_role");
    expect(scope.textContent).toContain("wait_task");
    await switchClient(name === "Lody" ? "T3 Code" : "Lody");
    expect(scope.querySelector('[aria-current="step"]')?.textContent).toContain(
      "Add to app",
    );
    expect(scope.textContent).toContain(launcher.path);
  },
);

it("links missing roles to the role editor instead of preparing unusable settings", async () => {
  await render(true);
  const scope = await openMCP("Lody");
  expect(scope.textContent).toContain("No roles are available");
  expect(buttonIn(scope, "Next").disabled).toBe(true);
  expect(bridge.getRelayLauncher).not.toHaveBeenCalled();
  await guideAction("Set up roles");
  await settleClosedLayer();
  expect(dialog()).toBeNull();
  expect(roleEditor()).toBeTruthy();
});

it("can retry launcher preparation without losing the chosen target", async () => {
  bridge.getRelayLauncher.mockRejectedValueOnce(
    new Error("Cannot write launcher"),
  );
  await render(true);
  const scope = await openClientPreset("Lody");
  await guideAction();
  expect(scope.textContent).toContain("Cannot write launcher");
  expect(buttonIn(scope, "Added, try it").disabled).toBe(true);
  await guideAction("Retry");
  expect(scope.textContent).toContain("stdio team-review");
  expect(bridge.getRelayLauncher).toHaveBeenCalledTimes(2);
});

it("copies setup requests for the right app and keeps the selected Paseo agent when going back", async () => {
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
  try {
    await render(true, "setup");
    const scope = await openMCP("T3 Code");
    await chooseOption(guideField("Allow access to"), reviewRole.name);
    await guideAction();
    await guideAction("Copy setup request");
    const t3 = copy.mock.calls.at(-1)![0];
    expect(t3).toContain("T3 Code");
    expect(
      JSON.parse(t3.slice(t3.indexOf("{"))).mcpServers["acp-link"].args,
    ).toEqual(["--instance", "default", "mcp", "--role", "review"]);
    await switchClient("Paseo");
    await guideAction("Copy setup request");
    expect(copy.mock.calls.at(-1)![0]).toContain(".mcp.json");
    await guideAction("Codex");
    await guideAction("Copy setup request");
    const codex = copy.mock.calls.at(-1)![0];
    expect(codex).toContain(".codex/config.toml");
    expect(codex).toContain("[mcp_servers.acp-link]");
    expect(codex).toContain(
      'args = ["--instance","default","mcp","--role","review"]',
    );
    expect(codex).not.toContain(".mcp.json");
    await guideAction("Added, try it");
    expect(scope.textContent).toContain("Paseo · Codex");
    await act(async () => guideField("Copy test message").click());
    expect(copy.mock.calls.at(-1)![0]).toContain("list_roles");
    await guideAction("Back");
    expect(scope.textContent).toContain(".codex/config.toml");
    await guideAction("Back");
    await act(async () =>
      guideField("Chat directly with a role or agent").click(),
    );
    await guideAction();
    await guideAction("Copy setup request");
    const direct = copy.mock.calls.at(-1)![0];
    expect(direct).toContain("~/.paseo/config.json");
    expect(direct).toContain("paseo reload");
    expect(direct).not.toContain("mcpServers");
    expect(copy.mock.calls.flat().join(" ")).not.toContain(
      reviewRole.instructions,
    );
  } finally {
    copy.mockRestore();
  }
});

it("copies scoped MCP presets for role groups with literal paths and arguments", async () => {
  const path = "/Users/Dev User/.astrlink/astrlink-acp";
  const directory = "/work/Project A";
  bridge.getRelayLauncher.mockResolvedValue({ path, instance: "dev" });
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      agents: [{ ...reviewer, projects: [directory] }],
      roles: [
        reviewRole,
        writerRole,
        groupRole,
        { ...reviewRole, id: "hidden", available: false },
        { ...reviewRole, id: "off", enabled: false },
      ],
    }),
  );
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  try {
    await render(true, "setup");
    const scope = await openMCP("T3 Code");
    const options = await chooseOption(
      guideField("Allow access to"),
      "Release panel",
    );
    expect(options).toHaveLength(4);
    const input = scope.querySelector<HTMLInputElement>("input[aria-label]")!;
    const cwd = async (value: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        )!.set!.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    await cwd("relative");
    expect(scope.textContent).toContain("Enter an absolute path");
    expect(
      scope.querySelector('[data-slot="code-block-copy-button"]'),
    ).toBeNull();
    expect(buttonIn(scope, "Next").disabled).toBe(true);
    bridge.pickTerminalDirectory.mockResolvedValueOnce(directory);
    await guideAction("Browse");
    expect(bridge.pickTerminalDirectory).toHaveBeenCalledWith(null);
    expect(input.value).toBe(directory);
    await guideAction();
    const copied = async (selector: string) => {
      await act(async () =>
        scope.querySelector<HTMLButtonElement>(selector)!.click(),
      );
      return copy.mock.calls.at(-1)![0];
    };
    const args = [
      "--instance",
      "dev",
      "mcp",
      "--role",
      "parallel",
      "--cwd",
      directory,
    ];
    for (const host of ["T3 Code", "Paseo", "Other clients"]) {
      if (host !== "T3 Code") await switchClient(host);
      const json = JSON.parse(
        await copied('[data-slot="code-block-copy-button"]'),
      );
      expect(json).toEqual({
        mcpServers: {
          "acp-link-dev": {
            command: path,
            args,
            ...(host === "Paseo" ? { type: "stdio" } : {}),
          },
        },
      });
    }
    await switchClient("Lody");
    expect(await copied('[data-field="command"] button')).toBe(path);
    for (const [index, arg] of args.entries()) {
      expect(await copied(`[data-field="arg-${index}"] button`)).toBe(arg);
    }
    expect(scope.textContent).not.toContain(reviewRole.instructions);
    await guideAction("Added, try it");
    expect(scope.textContent).toContain("Release panel");
    expect(scope.textContent).toContain("acp-link-dev");
    expect(scope.textContent).toContain("wait_task");
    await guideAction("View tasks and approvals");
    await settleClosedLayer();
    expect(dialog()).toBeNull();
    expect(
      container.querySelector('[role="tab"][aria-selected="true"]')
        ?.textContent,
    ).toContain("Tasks");
    expect(bridge.changeRelay).not.toHaveBeenCalled();
  } finally {
    copy.mockRestore();
  }
});

it("lists stdio commands for other ACP clients", async () => {
  await render(true);
  await openClientPreset("Other clients");
  await guideAction();
  expect(bridge.getRelayLauncher).toHaveBeenCalledOnce();
  expect(guideField("App").textContent).toContain("Other clients");
  expect(dialog()!.textContent).toContain(
    "/Users/me/.astrlink/acp/astrlink-acp --instance default stdio team-review",
  );
  expect(dialog()!.textContent).toContain("agent_servers");
});

it("copies the selected agent in each client's format without changing client files", async () => {
  const path = "/Users/Dev User's Mac/.astrlink/bin/astrlink-acp";
  bridge.getRelayLauncher.mockResolvedValue({ path, instance: "dev" });
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      agents: [
        reviewer,
        { ...reviewer, id: "team_code", name: 'Code "review"' },
        { ...reviewer, id: "restricted", projects: ["/work"] },
        { ...reviewer, id: "not-ready", available: false },
        { ...reviewer, id: "disabled", enabled: false },
      ],
    }),
  );
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  try {
    await render(true);
    await openClientPreset("Lody");
    const scope = dialog()!;
    const options = await chooseOption(guideField("Chat with"), "Code");
    expect(options).toHaveLength(2);
    await guideAction();
    const clickCopy = async (selector: string) => {
      await act(async () =>
        scope.querySelector<HTMLButtonElement>(selector)!.click(),
      );
      return copy.mock.calls.at(-1)![0];
    };
    expect(await clickCopy('[data-field="launch"] button')).toBe(
      "'/Users/Dev User'\\''s Mac/.astrlink/bin/astrlink-acp' --instance dev stdio team_code",
    );
    await switchClient("T3 Code");
    expect(await clickCopy('[data-field="command"] button')).toBe(path);
    const args = ["--instance", "dev", "stdio", "team_code"];
    for (const [index, arg] of args.entries()) {
      expect(await clickCopy(`[data-field="arg-${index}"] button`)).toBe(arg);
    }
    await switchClient("Paseo");
    expect(
      JSON.parse(await clickCopy('[data-slot="code-block-copy-button"]')),
    ).toEqual({
      agents: {
        providers: {
          "dev-astrlink-team-u-code": {
            extends: "acp",
            label: 'Code "review" · AstrLink Dev',
            command: [path, ...args],
          },
        },
      },
    });
    expect(scope.textContent).toContain("paseo reload");
    await switchClient("Other clients");
    expect(scope.textContent).not.toContain("team-review");
    expect(scope.textContent).toContain("team_code");
    expect(scope.textContent).not.toMatch(
      /restricted|not-ready|disabled|PRIVATE_KEY|\/bin\/team/,
    );
    expect(bridge.applyRelayEditor).not.toHaveBeenCalled();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
  } finally {
    copy.mockRestore();
  }
});

it("copies a single role without confusing a same-ID agent or exposing instructions", async () => {
  const selected = {
    ...reviewRole,
    id: reviewer.id,
    approval: "auto" as const,
  };
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      agents: [reviewer, { ...reviewer, id: "scoped", projects: ["/work"] }],
      roles: [
        selected,
        { ...reviewRole, id: "off", enabled: false },
        { ...reviewRole, id: "offline", available: false },
        { ...reviewRole, id: "project", executor: "scoped" },
        { ...reviewRole, id: "team", members: ["a", "b"] },
      ],
    }),
  );
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  try {
    await render(true, "setup");
    await openClientPreset("Lody");
    const scope = dialog()!;
    const targets = await chooseOption(
      guideField("Chat with"),
      "Role · Regression review",
    );
    expect(targets).toEqual([
      "Role · Regression review · Team reviewer",
      "Team reviewer · team-review",
    ]);
    expect(scope.textContent).toContain("Review tool requests in Lody");
    await guideAction();
    const args = ["--instance", "default", "stdio", "--role", selected.id];
    const copied = async (selector: string) => {
      await act(async () =>
        scope.querySelector<HTMLButtonElement>(selector)!.click(),
      );
      return copy.mock.calls.at(-1)![0];
    };
    expect(await copied('[data-field="launch"] button')).toBe(
      [launcher.path, ...args].join(" "),
    );
    await switchClient("T3 Code");
    for (const [index, arg] of args.entries()) {
      expect(await copied(`[data-field="arg-${index}"] button`)).toBe(arg);
    }
    await switchClient("Paseo");
    const json = await copied('[data-slot="code-block-copy-button"]');
    expect(JSON.parse(json).agents.providers).toEqual({
      "astrlink-role-team--review": {
        extends: "acp",
        label: "Role · Regression review · AstrLink",
        command: [launcher.path, ...args],
      },
    });
    expect(copy.mock.calls.flat().join(" ")).not.toContain(
      selected.instructions,
    );
    await switchClient("Other clients");
    expect(scope.textContent).toContain("stdio --role team-review");
    await switchClient("Lody");
    expect(scope.textContent).toContain("stdio --role team-review");
    await guideAction("Back");
    await chooseOption(guideField("Chat with"), "Team reviewer");
    await guideAction();
    expect(scope.textContent).toContain("stdio team-review");
    expect(scope.textContent).not.toContain("--role");
    expect(bridge.applyRelayEditor).not.toHaveBeenCalled();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
  } finally {
    copy.mockRestore();
  }
});

it("keeps distinct Paseo provider IDs across separators and instances", () => {
  const ids = new Set<string>();
  for (const instance of ["dev", "default"]) {
    for (const id of ["team_code", "team-code", "team-u-code", "team__code"]) {
      const { agents } = JSON.parse(
        paseoSnippet({ ...launcher, instance }, { ...reviewer, id }),
      );
      const [name] = Object.keys(agents.providers);
      expect(name).toMatch(/^[a-z][a-z0-9-]*$/);
      expect(agents.providers[name].command.at(-1)).toBe(id);
      ids.add(name);
    }
  }
  expect(ids.size).toBe(8);
});

it("explains why project-scoped agents cannot be shared over stdio", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ agents: [{ ...reviewer, projects: ["/work"] }] }),
  );
  await render(true);
  await openClientPreset("Other clients");
  expect(dialog()!.textContent).toContain("Project-restricted agents");
  expect(dialog()!.textContent).not.toContain(launcher.path);
});

it("starts in setup before the first call and links the empty activity view back to setup", async () => {
  await render(true);
  expect(
    container.querySelector('[role="tab"][aria-selected="true"]')?.textContent,
  ).toBe("Tool access");
  await openTab("Tasks");
  const empty = container.querySelector('[data-slot="empty-state"]')!;
  expect(empty.textContent).toContain("No calls yet");
  await act(async () => buttonIn(empty, "Tool access").click());
  expect(container.querySelector('[data-slot="acp-agents"]')).not.toBeNull();
});

it("surfaces a call that finished between polls without switching away from setup", async () => {
  vi.useFakeTimers();
  try {
    await render(true);
    bridge.getRelayStatus.mockResolvedValue(relay({ turns: [completed] }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(container.querySelector('[data-slot="acp-agents"]')).not.toBeNull();
    const latest = container.querySelector<HTMLButtonElement>(
      '[data-slot="acp-recent-call"]',
    )!;
    expect(latest.textContent).toContain(completed.task);
    expect(latest.textContent).toContain("Completed");
    await act(async () => latest.click());
    expect(detail().textContent).toContain(completed.task);
  } finally {
    vi.useRealTimers();
  }
});

it("opens recent calls on return and jumps from agent details to that agent's latest call", async () => {
  const newer = {
    ...completed,
    id: "turn-3",
    agent: "other",
    agentName: "Other",
    task: "Newer task",
  };
  bridge.getRelayStatus.mockResolvedValue(relay({ turns: [newer, completed] }));
  await render(true);
  expect(detail().textContent).toContain(newer.task);
  await openTab("Tool access");
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[aria-label="Team reviewer details"]')!
      .click(),
  );
  await act(async () => buttonIn(dialog()!, "View latest call").click());
  await settleClosedLayer();
  expect(detail().textContent).toContain(completed.task);
  expect(detail().textContent).not.toContain(newer.task);
});

it.each(["Pi", "DeepSeek Harness", "Grok Build", "CLI"])(
  "shows %s as the caller of Codex in the list and details without ambiguous initials",
  async (client) => {
    const turn = {
      ...completed,
      client,
      agent: "codex",
      agentName: "Codex",
      task: "hi",
    };
    bridge.getRelayStatus.mockResolvedValue(relay({ turns: [turn] }));
    await render(true);
    const pair = `${client} → Codex`;
    expect(container.querySelector("li")?.textContent).toContain(pair);
    expect(detail().querySelector("h2")?.textContent).toBe(pair);
    expect(container.querySelector('[data-slot="client-initials"]')).toBeNull();
    expect(
      container.querySelectorAll('[data-animated-icon="terminal"]'),
    ).toHaveLength(client === "CLI" ? 2 : 0);
  },
);

it("sends editor tool requests back to the client without any desktop approval controls", async () => {
  const editor = {
    ...waiting,
    client: "Zed",
    permission: { ...waiting.permission!, options: [] },
  };
  bridge.getRelayStatus.mockResolvedValue(relay({ turns: [editor] }));
  await render(true);
  expect(onPendingChange).toHaveBeenLastCalledWith(0);
  const card = detail().querySelector('[data-slot="acp-permission"]')!;
  expect(card.textContent).toContain("Return to Zed");
  expect(card.querySelector("button")).toBeNull();
  await openTab("Tool access");
  expect(
    container.querySelector('[data-slot="acp-permission-banner"]'),
  ).toBeNull();
  expect(
    container.querySelector('[data-slot="acp-recent-call"]')?.textContent,
  ).toContain("Waiting on client");
});

it("waits for the caller without prompting the user until desktop handoff", async () => {
  vi.useFakeTimers();
  try {
    const reviewing = {
      ...waiting,
      permission: { ...waiting.permission!, caller: true, options: [] },
    };
    bridge.getRelayStatus.mockResolvedValue(relay({ turns: [reviewing] }));
    await render(true);
    expect(onPendingChange).toHaveBeenLastCalledWith(0);
    expect(detail().textContent).toContain(
      "Claude Code is reviewing this operation",
    );
    expect(
      detail().querySelector('[data-slot="acp-permission"] button'),
    ).toBeNull();
    bridge.getRelayStatus.mockResolvedValue(relay({ turns: [waiting] }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(onPendingChange).toHaveBeenLastCalledWith(1);
    expect(buttonIn(detail(), "Allow once").disabled).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});

it("answers a delegated permission from the banner", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ turns: [waiting] }));
  bridge.changeRelay.mockResolvedValue(
    relay({ turns: [{ ...waiting, state: "running", permission: undefined }] }),
  );
  await render(true, "setup");
  expect(onPendingChange).toHaveBeenLastCalledWith(1);
  const banner = container.querySelector<HTMLElement>(
    '[data-slot="acp-permission-banner"]',
  )!;
  expect(banner.textContent).toContain("Team reviewer needs permission");
  expect(banner.textContent).toContain("go test ./internal/acprelay");
  await act(async () => buttonIn(banner, "Allow once").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "permission",
    turn: "turn-1",
    permission: "permission-1",
    option: "allow",
  });
  expect(onPendingChange).toHaveBeenLastCalledWith(0);
  expect(
    container.querySelector('[data-slot="acp-permission-banner"]'),
  ).toBeNull();
});

it("keeps the call count and opens a pending request even when a filter hides it", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ turns: [completed, waiting] }),
  );
  await render(true);
  expect(
    container.querySelector('[role="tab"][aria-selected="true"]')?.textContent,
  ).toBe("Tasks2");
  await act(async () => button("Failed0").click());
  expect(detail()).toBeNull();
  await act(async () => button("1 needs approval").click());
  expect(detail().textContent).toContain(waiting.task);
  const body = detail().querySelector<HTMLElement>("[data-tab-scroller]")!;
  body.scrollTop = 480;
  await act(async () => button("1 needs approval").click());
  expect(body.scrollTop).toBe(0);
});

it("pages by the last call and counts all calls while keeping off-page approvals reachable", async () => {
  const older = { ...completed, id: "older", task: "Past review" };
  const newest = { ...completed, id: "newest", task: "Current review" };
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      turns: [newest, completed, waiting],
      activity: { total: 89, failed: 27, pageSize: 2 },
    }),
  );
  bridge.getRelayHistory.mockResolvedValueOnce({
    turns: [older, waiting],
    more: true,
  });
  await render(true);
  expect(button("All89")).toBeTruthy();
  expect(button("Failed27")).toBeTruthy();
  const list = () =>
    container.querySelector<HTMLElement>('[data-slot="acp-turns"]')!;
  const nav = (name: string) =>
    list().querySelector<HTMLButtonElement>(`button[aria-label="${name}"]`)!;
  expect(list().textContent).toContain("1 / 45");
  expect(list().querySelectorAll("li")).toHaveLength(2);
  expect(list().textContent).not.toContain(waiting.task);
  await act(async () => nav("Next page").click());
  expect(bridge.getRelayHistory).toHaveBeenCalledExactlyOnceWith(
    "all",
    completed.id,
  );
  expect(list().textContent).toContain("2 / 45");
  expect(list().textContent).toContain(older.task);
  expect(list().textContent).not.toContain(newest.task);
  await act(async () => nav("Previous page").click());
  expect(list().textContent).toContain(newest.task);
  bridge.getRelayHistory.mockResolvedValueOnce({
    turns: [{ ...older, state: "failed" }],
    more: true,
  });
  await act(async () => button("Failed27").click());
  expect(bridge.getRelayHistory).toHaveBeenLastCalledWith("failed", "");
  expect(list().textContent).toContain("1 / 14");
  expect(detail().textContent).toContain(older.task);
  await act(async () => button("1 needs approval").click());
  expect(detail().textContent).toContain(waiting.task);
  expect(buttonIn(detail(), "Allow once").disabled).toBe(false);
});

it("ignores a delayed history response after switching filters and retries a failed page", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      turns: [completed],
      activity: { total: 2, failed: 1, pageSize: 1 },
    }),
  );
  let resolve!: (data: unknown) => void;
  bridge.getRelayHistory.mockReturnValueOnce(
    new Promise((done) => {
      resolve = done;
    }),
  );
  await render(true);
  const next = () =>
    container.querySelector<HTMLButtonElement>(
      'button[aria-label="Next page"]',
    )!;
  await act(async () => next().click());
  await act(async () => button("Running0").click());
  await act(async () => resolve({ turns: [completed], more: false }));
  expect(detail()).toBeNull();
  await act(async () => button("All2").click());
  bridge.getRelayHistory.mockRejectedValueOnce(
    new Error("history unavailable"),
  );
  await act(async () => next().click());
  expect(container.textContent).toContain("history unavailable");
  bridge.getRelayHistory.mockResolvedValueOnce({
    turns: [{ ...completed, id: "old", task: "Previous call" }],
    more: false,
  });
  await act(async () => button("Retry").click());
  expect(detail().textContent).toContain("Previous call");
  expect(next().disabled).toBe(true);
});

it("opens an older actionable request from a notification even behind editor reviews", async () => {
  const editor = {
    ...waiting,
    id: "editor",
    permission: { ...waiting.permission!, options: [] },
  };
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      turns: [editor, waiting],
      activity: { total: 42, failed: 0, pageSize: 1 },
    }),
  );
  await render(true, "activity");
  expect(buttonIn(detail(), "Allow once").disabled).toBe(false);
  expect(onPendingChange).toHaveBeenLastCalledWith(1);
  expect(bridge.getRelayHistory).not.toHaveBeenCalled();
});

it("opens the activity view a notification asks for", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ turns: [completed, waiting] }),
  );
  await render(true);
  expect(detail().textContent).toContain(waiting.task);
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[data-slot="acp-turns"] li button')!
      .click(),
  );
  expect(detail().textContent).toContain(completed.task);
  await render(true, "activity");
  expect(container.querySelector('[data-slot="acp-turns"]')).not.toBeNull();
  expect(container.textContent).toContain("Review the relay change");
  expect(container.textContent).toContain("Read relay.go");
  const card = container.querySelector<HTMLElement>(
    '[data-slot="acp-permission"]',
  )!;
  expect(card.textContent).toContain(
    "through the CLI without an editor prompt",
  );
  expect(card.parentElement?.firstElementChild).toBe(card);
  expect(buttonIn(card, "Allow once").disabled).toBe(false);
  await render(true, "setup");
  expect(container.querySelector('[data-slot="acp-agents"]')).not.toBeNull();
});

it("tests again and removes an agent from its details", async () => {
  bridge.changeRelay.mockResolvedValue(relay());
  await render(true);
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('[aria-label="Team reviewer details"]')!
      .click(),
  );
  const details = dialog()!;
  expect(details.textContent).toContain("team-review");
  expect(details.textContent).toContain("/bin/team --acp");
  await act(async () => buttonIn(details, "Test again").click());
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probe",
    agent: "team-review",
  });
  await act(async () => buttonIn(details, "Stop sharing and remove").click());
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  await act(async () => buttonIn(confirm, "Remove").click());
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "remove",
    agent: "team-review",
    revision: "revision-1",
  });
  await settleClosedLayer();
  expect(dialog()).toBeNull();
});

it("adds a custom agent from an empty command", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ agents: [] }));
  await render(true);
  await act(async () => button("Custom agent").click());
  expect(
    document.querySelector<HTMLInputElement>("#route-command")?.value,
  ).toBe("");
  expect(bridge.changeRelay).not.toHaveBeenCalled();
});

it("keeps Pi notification consent specific to Pi when the skill is shared", async () => {
  withInstalledSkill("codex", "pi");
  await render(true);
  bridge.installAgentDebug.mockResolvedValue(undefined);
  const setup = container.querySelector<HTMLButtonElement>(
    'button[aria-label="Delegation settings for Pi"]',
  )!;
  await act(async () => setup.click());
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(confirm.textContent).toContain("share this skill");
  expect(buttonIn(confirm, "Caller AI").getAttribute("aria-checked")).toBe(
    "true",
  );
  await act(async () =>
    confirm.querySelector<HTMLButtonElement>('[role="checkbox"]')!.click(),
  );
  const paths = [...confirm.querySelectorAll("details li")].map(
    (li) => li.textContent,
  );
  expect(paths).toContain("~/.agents/skills/acp-delegate/SKILL.md");
  expect(paths).toContain("~/.pi/agent/extensions/acp.ts");
  expect(paths).not.toContain("~/.codex/AGENTS.md");
  await act(async () => buttonIn(confirm, "Save").click());
  await settleClosedLayer();
  expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
    ["acp-delegate"],
    [{ id: "pi", wsl: null, approval: "caller", pi_extension: true }],
  );
});

it("previews Codex instructions when Codex is explicitly selected alongside Pi", async () => {
  withInstalledSkill("codex", "pi");
  bridge.installAgentDebug.mockResolvedValue(undefined);
  await render(true);
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>(
        'button[aria-label="Delegation settings for Codex"]',
      )!
      .click(),
  );
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(confirm.querySelector("details")?.textContent).toContain(
    "~/.codex/AGENTS.md",
  );
  await act(async () => buttonIn(confirm, "Save").click());
  await settleClosedLayer();
  expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
    ["acp-delegate"],
    [{ id: "codex", wsl: null, approval: "caller" }],
  );
});

it("reads only the selected transcript and clears finished calls with an in-app confirmation", async () => {
  const other = { ...completed, id: "other", task: "Previous call" };
  const current = relay({
    turns: [completed, other],
    activity: { total: 79, failed: 1, pageSize: 2 },
  });
  bridge.getRelayStatus.mockResolvedValue(current);
  bridge.getRelayDetail.mockResolvedValueOnce({
    ...completed,
    task: "Complete text beyond the preview",
    taskAttachments: [{ type: "resource_link", name: "instructions.txt" }],
    reply: "Final response text",
    steps: [{ ...waiting.steps[0], title: "Long step title" }],
    updates: { "call-1": [{ rawOutput: "unabridged tool result" }] },
  });
  bridge.changeRelay.mockResolvedValue(
    relay({ activity: { total: 0, failed: 0, pageSize: 20 } }),
  );
  await render(true);
  expect(bridge.getRelayDetail).toHaveBeenCalledExactlyOnceWith(completed.id);
  expect(detail().textContent).toContain("Complete text beyond the preview");
  expect(detail().textContent).toContain("Final response text");
  await act(async () => button("Attachments (1)").click());
  expect(detail().textContent).toContain("instructions.txt");
  await act(async () =>
    detail()
      .querySelectorAll<HTMLButtonElement>(
        '[data-slot="trace-collapsible-trigger"]',
      )[1]!
      .click(),
  );
  expect(detail().textContent).toContain("unabridged tool result");
  await act(async () => button("Clear history").click());
  expect(document.querySelector("[role=alertdialog]")?.textContent).toContain(
    "Running calls",
  );
  await act(async () => button("Cancel").click());
  await settleClosedLayer();
  expect(bridge.changeRelay).not.toHaveBeenCalled();
  await act(async () => button("Clear history").click());
  await act(async () => button("Clear finished calls").click());
  await settleClosedLayer();
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "clearHistory",
  });
  expect(container.textContent).toContain("No calls yet");
});

const reviewRole = {
  id: "review",
  name: "Regression review",
  executor: reviewer.id,
  enabled: true,
  available: true,
  whenToUse: "Review patches for regressions",
  instructions: "Only report actionable findings",
  model: "large",
  effort: "high",
  mode: "read-only",
  approval: "manual" as const,
  allowTuning: false,
  revision: "role-rev",
};

const savedOptions = {
  [reviewer.id]: {
    current: { model: "large", effort: "high", mode: "read-only" },
    models: ["large", "small"],
    efforts: ["low", "high"],
    modes: ["read-only"],
  },
};

function deferProbe() {
  let finish!: (next: RelayStatus) => void;
  bridge.changeRelay.mockReturnValueOnce(
    new Promise<RelayStatus>((resolve) => {
      finish = resolve;
    }),
  );
  return finish;
}

function refreshOptions() {
  return roleEditor().querySelector<HTMLButtonElement>(
    '[aria-label="Refresh session options"]',
  )!;
}

function settingInput(label: string) {
  return [...roleEditor().querySelectorAll("label")]
    .find((el) => el.textContent?.includes(label))!
    .querySelector("input")!;
}

it.each(["setup", "activity", "changes"] as const)(
  "does not probe hidden roles on %s",
  async (view) => {
    bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
    await render(true, view);
    expect(roleEditor().querySelector("#role-name")).not.toBeNull();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
  },
);

const smallRole = {
  ...reviewRole,
  id: "small-review",
  name: "Small reviewer",
  model: "small",
  revision: "small-rev",
};

async function chooseRole(name: string) {
  const row = [...roleEditor().querySelectorAll("button span[title]")]
    .find((el) => el.textContent === name)
    ?.closest("button");
  await act(async () => row!.click());
}

it("ignores inherited sessionOptions properties for an executor named constructor", async () => {
  const route = { ...reviewer, id: "constructor" };
  const status = relay({
    agents: [route],
    roles: [{ ...reviewRole, executor: route.id }],
    sessionOptions: {},
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce(status);
  await render(true, "setup");
  expect(
    container.querySelector("[data-slot=acp-agents]")?.textContent,
  ).toContain(route.name);
  await openTab("Tasks");
  expect(container.textContent).toContain("No calls yet");
  await openTab("Roles");
  expect(roleSelect("Executor")?.textContent).toContain(route.id);
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "probeOptions",
    agent: route.id,
    model: "large",
  });
});

it.each(["bridge", "checking"] as const)(
  "restarts a preempted model on A → B → A while waiting for %s",
  async (stage) => {
    const status = relay({ roles: [reviewRole, smallRole] });
    bridge.getRelayStatus.mockResolvedValue(status);
    const checking = (model: string) => ({
      ...status,
      agents: [
        { ...reviewer, optionProbe: { state: "checking" as const, model } },
      ],
    });
    const finishA = stage === "bridge" ? deferProbe() : undefined;
    if (!finishA) bridge.changeRelay.mockResolvedValueOnce(checking("large"));
    const finishB = stage === "bridge" ? deferProbe() : undefined;
    if (!finishB) bridge.changeRelay.mockResolvedValueOnce(checking("small"));
    bridge.changeRelay.mockResolvedValueOnce(checking("large"));
    await render(true, "roles");
    await chooseRole(smallRole.name);
    await chooseRole(reviewRole.name);
    await act(async () => {
      finishA?.(checking("large"));
      finishB?.(checking("small"));
    });
    expect(
      bridge.changeRelay.mock.calls.map(([action]) => action.model),
    ).toEqual(["large", "small", "large"]);
    expect(refreshOptions().disabled).toBe(true);
  },
);

it("keeps a model probe failure local to that role and keeps caller controls available", async () => {
  const detail = "Model discovery failed";
  const status = relay({
    agents: [
      { ...reviewer, optionProbe: { state: "failed", model: "large", detail } },
    ],
    roles: [reviewRole, smallRole],
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({ ...status, agents: [reviewer] });
  await render(true, "roles");
  expect(roleEditor().textContent).toContain(detail);
  expect(bridge.changeRelay).not.toHaveBeenCalled();
  await openTab("Tool access");
  expect(
    container.querySelector("[data-slot=acp-agents]")?.textContent,
  ).not.toContain(detail);
  const callers = container.querySelector("[data-slot=acp-callers]")!;
  expect(buttonIn(callers, "Install").disabled).toBe(false);
  await openTab("Roles");
  await chooseRole(smallRole.name);
  expect(roleEditor().textContent).not.toContain(detail);
  await chooseRole(reviewRole.name);
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "small",
  });
});

it("waits for the handshake even when the option probe is for another model", async () => {
  const status = relay({
    roles: [reviewRole],
    agents: [
      {
        ...reviewer,
        probe: { state: "preparing" },
        optionProbe: { state: "checking", model: "small" },
      },
    ],
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    sessionOptions: savedOptions,
  });
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    await pollRelay({
      ...status,
      agents: [
        { ...reviewer, optionProbe: { state: "checking", model: "small" } },
      ],
    });
    expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
      action: "probeOptions",
      agent: reviewer.id,
      model: "large",
    });
  } finally {
    vi.useRealTimers();
  }
});

it.each(["rejected", "failed"] as const)(
  "allows editing after a %s forced refresh of unsupported options",
  async (outcome) => {
    const status = relay({
      agents: [{ ...reviewer, optionProbe: { state: "ok", model: "large" } }],
      roles: [{ ...reviewRole, mode: "", effort: "" }],
      sessionOptions: {
        [reviewer.id]: {
          ...savedOptions[reviewer.id],
          requestedModel: "large",
          modes: [],
          efforts: [],
        },
      },
    });
    bridge.getRelayStatus.mockResolvedValue(status);
    if (outcome === "rejected")
      bridge.changeRelay.mockRejectedValueOnce(new Error("Refresh failed"));
    else
      bridge.changeRelay.mockResolvedValueOnce({
        ...status,
        agents: [
          {
            ...reviewer,
            optionProbe: {
              state: "failed",
              model: "large",
              detail: "Refresh failed",
            },
          },
        ],
      });
    vi.useFakeTimers();
    try {
      await render(true, "roles");
      const fields = ["Session mode / file access", "Thinking level"];
      for (const label of fields)
        expect(settingInput(label).disabled).toBe(true);
      await act(async () => refreshOptions().click());
      expect(roleEditor().textContent).toContain("Refresh failed");
      for (const label of fields)
        expect(settingInput(label).disabled).toBe(false);
      // An intervening poll returning the prior ok snapshot must not re-disable
      // the fallback inputs after a bridge rejection.
      if (outcome === "rejected") {
        await pollRelay({ ...status });
        for (const label of fields)
          expect(settingInput(label).disabled).toBe(false);
      }
      bridge.changeRelay.mockResolvedValueOnce({ ...status });
      await act(async () => refreshOptions().click());
      for (const label of fields)
        expect(settingInput(label).disabled).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  },
);

it("does not display a late manual refresh error on another role with the same executor and model", async () => {
  const sibling = {
    ...reviewRole,
    id: "sibling-review",
    name: "Sibling Review",
    revision: "rev-sibling",
  };
  const status = relay({
    roles: [reviewRole, sibling],
    sessionOptions: savedOptions,
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  let reject!: (cause: Error) => void;
  bridge.changeRelay.mockReturnValueOnce(
    new Promise<RelayStatus>((_, fail) => {
      reject = fail;
    }),
  );

  await render(true, "roles");
  await act(async () => refreshOptions().click());
  await chooseRole(sibling.name);
  await act(async () => reject(new Error("Old refresh failed")));
  expect(
    roleEditor().querySelector<HTMLInputElement>("#role-name")?.value,
  ).toBe(sibling.name);
  expect(bridge.changeRelay).toHaveBeenCalledTimes(1);
  expect(roleEditor().textContent).not.toContain("Old refresh failed");
});

it("does not leak explicit-model choices into an inherited role when default probe fails", async () => {
  const inherited = { ...reviewRole, model: "", effort: "", mode: "" };
  const status = relay({
    roles: [inherited],
    sessionOptions: {
      [reviewer.id]: {
        ...savedOptions[reviewer.id],
        requestedModel: "large",
        models: ["large", "explicit-only"],
      },
    },
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    agents: [
      {
        ...reviewer,
        optionProbe: { state: "failed", detail: "default probe failed" },
      },
    ],
  });
  await render(true, "roles");
  expect(roleSelect("Model")).toBeNull();
  expect(settingInput("Model").disabled).toBe(false);
});

it("drops the former default model when the CLI default changes", async () => {
  const status = relay({ roles: [reviewRole], sessionOptions: savedOptions });
  bridge.getRelayStatus.mockResolvedValue(status);
  const next = {
    ...status,
    sessionOptions: {
      [reviewer.id]: {
        ...savedOptions[reviewer.id],
        current: { ...savedOptions[reviewer.id].current, model: "small" },
      },
    },
  };
  bridge.changeRelay.mockResolvedValueOnce(next);
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    await pollRelay(next);
    expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
      action: "probeOptions",
      agent: reviewer.id,
      model: "large",
    });
    expect(roleSelect("Thinking level")).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

it("uses an empty model list from the selected probe instead of older models", async () => {
  const status = relay({
    roles: [reviewRole, smallRole],
    sessionOptions: savedOptions,
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    sessionOptions: {
      [reviewer.id]: {
        ...savedOptions[reviewer.id],
        requestedModel: "small",
        models: [],
      },
    },
  });
  await render(true, "roles");
  expect(roleSelect("Model")).not.toBeNull();
  await chooseRole(smallRole.name);
  expect(roleSelect("Model")).toBeNull();
  expect(settingInput("Model").value).toBe("small");
});

it("evicts the oldest requested model after eight entries for an executor", async () => {
  const roles = Array.from({ length: 9 }, (_, i) => ({
    ...reviewRole,
    id: "role-" + i,
    name: "Role " + i,
    model: "m" + i,
    revision: "rev-" + i,
  }));
  const status = relay({ roles });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockImplementation(async ({ model }) => ({
    ...status,
    sessionOptions: {
      [reviewer.id]: { ...savedOptions[reviewer.id], requestedModel: model },
    },
  }));
  await render(true, "roles");
  for (const role of roles.slice(1)) await chooseRole(role.name);
  await chooseRole(roles[1].name);
  expect(bridge.changeRelay).toHaveBeenCalledTimes(9);
  await chooseRole(roles[0].name);
  expect(bridge.changeRelay).toHaveBeenCalledTimes(10);
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "m0",
  });
});

it("derives a new ID until edited and keeps a fallback for non-Latin names", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ sessionOptions: savedOptions }),
  );
  await render(true, "roles");
  const create = async () => act(async () => button("New role").click());
  await create();
  const id = () =>
    roleEditor().querySelector<HTMLInputElement>("#role-id")!.value;
  const fallback = id();
  await fillRoleField("name", "Dual Reviewer");
  expect(id()).toBe("dual-reviewer");
  await fillRoleField("name", "评审");
  expect(id()).toBe(fallback);
  expect(id()).toMatch(/^[a-z0-9][a-z0-9_-]{0,63}$/);
  await fillRoleField("id", "custom");
  await fillRoleField("name", "Another name");
  expect(id()).toBe("custom");
  await act(async () => button("Cancel").click());
  await create();
  await fillRoleField("name", "New reviewer");
  expect(id()).toBe("new-reviewer");
});

it("keeps a draft across tabs, separates instructions from role selection and saves the expected revision", async () => {
  const status = relay({ roles: [reviewRole], sessionOptions: savedOptions });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValue(
    relay({
      roles: [
        { ...reviewRole, enabled: false, available: false, revision: "next" },
      ],
    }),
  );
  await render(true, "roles");
  expect(roleEditor().querySelector("#role-id")).toBeNull();
  expect(
    roleEditor().querySelector("[data-slot=panel-header] code")?.textContent,
  ).toBe(reviewRole.id);
  expect(container.querySelector<HTMLTextAreaElement>("#role-use")?.value).toBe(
    reviewRole.whenToUse,
  );
  expect(
    container.querySelector<HTMLTextAreaElement>("#role-instructions")?.value,
  ).toBe(reviewRole.instructions);
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>(
        '[data-slot="acp-roles"] [role="switch"]',
      )!
      .click(),
  );
  await openTab("Tool access");
  await openTab("Roles");
  const scope = container.querySelector('[data-slot="acp-roles"]')!;
  expect(scope.textContent).toContain("Unsaved");
  expect(onDirtyChange).toHaveBeenLastCalledWith(true);
  await act(async () => buttonIn(scope, "Save").click());
  const { available, ...payload } = reviewRole;
  expect(available).toBe(true);
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "saveRole",
    role: { ...payload, enabled: false },
    revision: "role-rev",
  });
  expect(scope.textContent).not.toContain("Unsaved");
  expect(onDirtyChange).toHaveBeenLastCalledWith(false);
  await act(async () => buttonIn(scope, "New role").click());
  expect(container.querySelector<HTMLInputElement>("#role-id")?.disabled).toBe(
    false,
  );
  expect(buttonIn(scope, "Save").disabled).toBe(true);
});

it("automatically probes on opening Roles and keeps editing available while loading", async () => {
  const status = relay({ roles: [{ ...reviewRole, mode: "", effort: "" }] });
  bridge.getRelayStatus.mockResolvedValue(status);
  const finish = deferProbe();
  await render(true, "setup");
  await openTab("Roles");
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "large",
  });
  expect(refreshOptions().disabled).toBe(true);
  expect(roleSelect("Executor")?.disabled).toBe(false);
  expect(roleSelect("Tool approval")?.disabled).toBe(false);
  expect(
    roleEditor().querySelector("#role-name:disabled, textarea:disabled"),
  ).toBeNull();
  const effort = settingInput("Thinking level");
  expect(effort.disabled).toBe(true);
  expect(effort.placeholder).toBe("Loading…");
  await fillRoleField("name", "Edited during load");
  await fillRoleField("instructions", "Pending review");
  expect(buttonIn(roleEditor(), "Save").disabled).toBe(false);
  await act(async () => finish({ ...status, sessionOptions: savedOptions }));
  expect(roleSelect("Thinking level")).not.toBeNull();
  expect(
    roleEditor().querySelector<HTMLInputElement>("#role-name")?.value,
  ).toBe("Edited during load");
  expect(
    roleEditor().querySelector<HTMLTextAreaElement>("#role-instructions")
      ?.value,
  ).toBe("Pending review");
});

it("disables unsupported settings but lets the user clear previously configured values", async () => {
  const status = relay({
    agents: [piRoute],
    roles: [{ ...reviewRole, executor: piRoute.id, mode: "" }],
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    sessionOptions: {
      [piRoute.id]: {
        ...savedOptions[reviewer.id],
        efforts: [],
        modes: [],
      },
    },
  });
  await render(true, "roles");
  const mode = settingInput("Session mode / file access");
  expect(mode.disabled).toBe(true);
  expect(mode.placeholder).toBe("Inherit from CLI (not supported)");
  expect(settingInput("Thinking level").disabled).toBe(false);
});

it("clears a saved Pi thinking level from mode only on explicit edit", async () => {
  const role = {
    ...reviewRole,
    executor: piRoute.id,
    effort: "xhigh",
    mode: "xhigh",
    approval: "caller" as const,
  };
  const status = relay({
    agents: [piRoute],
    roles: [role],
    sessionOptions: {
      [piRoute.id]: {
        current: { model: role.model, effort: "xhigh", mode: "" },
        models: [role.model],
        efforts: ["low", "xhigh"],
        effortOptions: [
          { value: "low", name: "Thinking: low" },
          { value: "xhigh", name: "Thinking: xhigh" },
        ],
        modes: [],
      },
    },
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValue({
    ...status,
    roles: [{ ...role, mode: "", revision: "next" }],
  });
  await render(true, "roles");
  const mode = "Session mode / file access";
  expect(roleSelect(mode)).toBeNull();
  expect(settingInput(mode).disabled).toBe(true);
  expect(settingInput(mode).value).toBe("");
  expect(roleSelect("Thinking level")?.textContent).toBe("Thinking: xhigh");
  await selectRoleOption("Thinking level", "Thinking: low");
  expect(buttonIn(roleEditor(), "Save").disabled).toBe(true);
  await act(async () => buttonIn(roleEditor(), "Clear mode").click());
  await act(async () => buttonIn(roleEditor(), "Cancel").click());
  expect(bridge.changeRelay).not.toHaveBeenCalled();
  await act(async () => buttonIn(roleEditor(), "Clear mode").click());
  await act(async () => buttonIn(roleEditor(), "Save").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "saveRole",
    revision: role.revision,
    role: expect.objectContaining({
      mode: "",
      effort: "xhigh",
      approval: "caller",
    }),
  });
  expect(settingInput(mode).disabled).toBe(true);
  expect(roleEditor().textContent).not.toContain("Clear mode");
});

it("debounces custom models, avoids repeated attempts and surfaces manual refresh errors", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ roles: [reviewRole] }));
  bridge.changeRelay.mockRejectedValue(new Error("Probe unavailable"));
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    expect(bridge.changeRelay).toHaveBeenCalledTimes(1);
    expect(roleEditor().textContent).not.toContain("Probe unavailable");
    const model = settingInput("Model");
    const type = async (value: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        )!.set!.call(model, value);
        model.dispatchEvent(new Event("input", { bubbles: true }));
      });
    await type("custom");
    await act(async () => vi.advanceTimersByTimeAsync(300));
    await type("custom-2");
    await act(async () => vi.advanceTimersByTimeAsync(349));
    expect(bridge.changeRelay).toHaveBeenCalledTimes(1);
    await act(async () => vi.advanceTimersByTimeAsync(1));
    expect(bridge.changeRelay).toHaveBeenLastCalledWith({
      action: "probeOptions",
      agent: reviewer.id,
      model: "custom-2",
    });
    await act(async () => refreshOptions().click());
    expect(roleEditor().textContent).toContain("Probe unavailable");
    await act(async () => vi.advanceTimersByTimeAsync(2500));
    expect(bridge.changeRelay).toHaveBeenCalledTimes(3);
  } finally {
    vi.useRealTimers();
  }
});

it("keeps a save made while an automatic probe is in flight", async () => {
  const status = relay({ roles: [reviewRole] });
  bridge.getRelayStatus.mockResolvedValue(status);
  const finish = deferProbe();
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    roles: [{ ...reviewRole, name: "Saved", revision: "saved" }],
  });
  await render(true, "roles");
  await fillRoleField("name", "Saved");
  await act(async () => buttonIn(roleEditor(), "Save").click());
  expect(bridge.changeRelay).toHaveBeenLastCalledWith(
    expect.objectContaining({ action: "saveRole" }),
  );
  await act(async () => finish(status));
  expect(
    roleEditor().querySelector<HTMLInputElement>("#role-name")?.value,
  ).toBe("Saved");
  expect(roleEditor().textContent).not.toContain("Unsaved");
});

it("immediately probes the new executor's default model on a switch", async () => {
  const status = relay({
    roles: [reviewRole],
    agents: [reviewer, piRoute],
    sessionOptions: savedOptions,
  });
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay.mockResolvedValueOnce({
    ...status,
    agents: [reviewer, { ...piRoute, probe: { state: "checking" } }],
  });
  await render(true, "roles");
  await selectRoleOption("Executor", "Pi");
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "probeOptions",
    agent: piRoute.id,
    model: "",
  });
  expect(settingInput("Model").disabled).toBe(true);
  expect(settingInput("Model").placeholder).toBe("Loading…");
});

it("ignores a late probe after a newer poll and probes a changed route revision", async () => {
  const status = relay({ roles: [reviewRole] });
  bridge.getRelayStatus.mockResolvedValue(status);
  const finish = deferProbe();
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    const newer = {
      ...status,
      roles: [{ ...reviewRole, name: "Updated role", revision: "next" }],
    };
    await pollRelay({ ...newer, sessionOptions: savedOptions });
    await act(async () => finish(status));
    expect(
      roleEditor().querySelector<HTMLInputElement>("#role-name")?.value,
    ).toBe("Updated role");
    const changed = {
      ...newer,
      agents: [{ ...reviewer, revision: "changed" }],
    };
    bridge.changeRelay.mockResolvedValueOnce(changed);
    await pollRelay(changed);
    expect(bridge.changeRelay).toHaveBeenCalledTimes(2);
  } finally {
    vi.useRealTimers();
  }
});

it.each([
  ["Apply this change", "approveChange", "applied"],
  ["Reject", "rejectChange", "rejected"],
] as const)(
  "shows both sides of the access proposal and submits only its ID on %s",
  async (label, action, result) => {
    const item = {
      changeId: "cfg",
      resource: "access" as const,
      operation: "set",
      target: "gemini",
      client: "Claude Code",
      status: "pending_approval" as const,
      created: new Date().toISOString(),
      before: { caller: false },
      after: { caller: true },
      needsApproval: true,
    };
    bridge.getRelayStatus.mockResolvedValue(relay({ changes: [item] }));
    bridge.changeRelay.mockResolvedValue(
      relay({ changes: [{ ...item, status: result }] }),
    );
    await render(true);
    const part = container.querySelector('[data-slot="acp-changes"]')!;
    expect(part.textContent).toContain("gemini");
    expect(part.textContent).not.toContain("Approve all");
    expect(part.textContent).toContain("Disabled");
    expect(part.textContent).toContain("Enabled");
    expect(onPendingChange).toHaveBeenLastCalledWith(1);
    await act(async () => buttonIn(part, label).click());
    expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
      action,
      changeId: "cfg",
    });
    expect(onPendingChange).toHaveBeenLastCalledWith(0);
  },
);

it("shows a blocked role task with requested and reported settings in task detail", async () => {
  const settings = { model: "large", effort: "high", mode: "read-only" };
  const turn: RelayTurn = {
    ...completed,
    state: "failed",
    role: {
      id: "review",
      name: reviewRole.name,
      executor: reviewer.id,
      revision: "r1",
      selection: "auto",
      reason: "Regression risk",
      candidates: [
        { id: "review", name: "Regression review", revision: "r1" },
        { id: "former", name: "Former role", revision: "r0" },
      ],
      approval: "auto",
      state: "blocked",
      configured: settings,
      requested: { ...settings, effort: "xhigh" },
      reported: { ...settings, effort: "low" },
    },
  };
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      turns: [turn],
      sessionOptions: savedOptions,
      roles: [{ ...reviewRole, id: "other", name: "Another role" }, reviewRole],
    }),
  );
  bridge.getRelayDetail.mockResolvedValue({ ...turn, reply: "" });
  await render(true, "activity");
  const receipt = detail().querySelector('[data-slot="acp-role-receipt"]')!;
  for (const label of [
    "Automatic selection",
    "Tool approval · Auto-approve",
    "Regression risk",
    "Blocked before delivery",
    "xhigh",
    "low",
  ])
    expect(receipt.textContent).toContain(label);
  expect(receipt.textContent).not.toContain(
    "Tool approval · Automatic selection",
  );
  expect(receipt.textContent).toContain("Former role");
  expect(receipt.textContent).not.toContain("Another role");
  await act(async () => buttonIn(receipt, reviewRole.name).click());
  expect(container.querySelector<HTMLInputElement>("#role-name")?.value).toBe(
    reviewRole.name,
  );
});

const pendingRole: ConfigChange = {
  changeId: "role-one",
  resource: "role",
  operation: "create",
  target: "review",
  client: "Codex",
  status: "pending_approval",
  created: new Date().toISOString(),
  after: { approval: "manual" },
  needsApproval: true,
};

const pendingEditor: ConfigChange = {
  changeId: "edit-zed",
  resource: "access",
  operation: "editor",
  target: "zed",
  client: "Claude Code",
  status: "pending_approval",
  created: new Date().toISOString(),
  after: { routes: [reviewer.id] },
  needsApproval: true,
};

it("requires individual preview for editor changes even alongside a pending role", async () => {
  bridge.applyRelayEditor.mockRejectedValue(
    new Error("Editor settings unreadable"),
  );
  bridge.getRelayStatus.mockResolvedValue(
    relay({ changes: [pendingEditor, pendingRole] }),
  );
  await render(true, "changes");
  expect(bridge.applyRelayEditor).toHaveBeenCalledExactlyOnceWith(
    "zed",
    [reviewer.id],
    false,
  );
  expect(container.textContent).toContain("Editor settings unreadable");
  expect(container.textContent).not.toContain("Approve all");
  expect(button("Apply this change").disabled).toBe(true);
  expect(button("Reject").disabled).toBe(false);
  expect(bridge.changeRelay).not.toHaveBeenCalled();
});

function roleSelect(label: string) {
  return container.querySelector<HTMLButtonElement>(
    `[data-slot="acp-roles"] [role="combobox"][aria-label="${label}"]`,
  );
}

async function selectRoleOption(label: string, name: string) {
  return chooseOption(roleSelect(label)!, name);
}

async function chooseOption(trigger: HTMLButtonElement, name: string) {
  await act(async () => {
    trigger.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        button: 0,
        pointerType: "mouse",
      }),
    );
  });
  const options = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ];
  const chosen = options.find((option) => option.textContent?.startsWith(name));
  await act(async () => chosen!.click());
  await settleClosedLayer();
  return options.map((option) => option.textContent);
}

it("shows rich options only for the probed model and preserves the mode ID across model switches", async () => {
  const status = relay({ roles: [{ ...reviewRole, mode: "agent" }] });
  bridge.getRelayStatus.mockResolvedValue(status);
  const description = "Review risky actions before running them.";
  bridge.changeRelay.mockResolvedValue({
    ...status,
    sessionOptions: {
      [reviewer.id]: {
        current: { model: "large", effort: "high", mode: "agent" },
        models: ["large", "small", "legacy"],
        modelOptions: [{ value: "small", name: "Fast model" }],
        efforts: ["high"],
        effortOptions: [{ value: "high", name: "High" }],
        modes: ["agent", "read-only"],
        modeOptions: [
          { value: "agent", name: "Auto review", description },
          {
            value: "agent",
            name: "Duplicate",
            description: "Wrong description",
          },
          {
            value: "agent-full-access",
            name: "Full access",
            description: "Allow all file operations.",
          },
        ],
      },
    },
  });
  await render(true, "roles");
  const mode = "Session mode / file access";
  expect(roleSelect(mode)?.textContent).toBe("Auto review");
  expect(container.textContent).toContain(description);
  expect(roleSelect("Thinking level")?.textContent).toBe("High");
  const modes = await selectRoleOption(mode, "Full access");
  expect(modes).toContain("read-only");
  expect(modes).toHaveLength(4);
  expect(modes.join(" ")).not.toContain("Duplicate");
  expect(modes).toContainEqual(
    expect.stringMatching(/Auto review.*agent.*Review risky actions/),
  );
  expect(modes).toContainEqual(
    expect.stringMatching(/Full access.*agent-full-access/),
  );
  expect(roleSelect(mode)?.textContent).toBe("Full access");
  expect(container.textContent).toContain("Allow all file operations.");
  const finish = deferProbe();
  const models = await selectRoleOption("Model", "Fast model");
  expect(models).toContain("legacy");
  expect(roleSelect("Model")?.textContent).toBe("Fast model");
  expect(roleSelect("Thinking level")).toBeNull();
  expect(roleSelect(mode)).toBeNull();
  const modeInput = [...roleEditor().querySelectorAll("label")]
    .find((label) => label.textContent?.includes(mode))
    ?.querySelector("input");
  expect(modeInput?.value).toBe("agent-full-access");
  expect(container.textContent).not.toContain(description);
  expect(container.textContent).not.toContain("Allow all file operations.");
  await act(async () =>
    finish({
      ...status,
      sessionOptions: {
        [reviewer.id]: {
          requestedModel: "small",
          current: { model: "small", effort: "low", mode: "agent" },
          models: ["large", "small"],
          efforts: ["low"],
          modes: ["agent", "agent-full-access"],
          modeOptions: [
            {
              value: "agent-full-access",
              name: "Full access",
              description: "Full access on the small model.",
            },
          ],
        },
      },
    }),
  );
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "small",
  });
  expect(roleSelect(mode)?.textContent).toBe("Full access");
  expect(container.textContent).toContain("Full access on the small model.");
  expect(bridge.changeRelay).toHaveBeenCalledTimes(2);
  await selectRoleOption("Model", "large");
  expect(roleSelect(mode)?.textContent).toBe("Full access");
  expect(container.textContent).toContain("Allow all file operations.");
  expect(bridge.changeRelay).toHaveBeenCalledTimes(2);
  await act(async () => refreshOptions().click());
  expect(bridge.changeRelay).toHaveBeenCalledTimes(3);
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "large",
    force: true,
  });
});

it("uses only a default probe for inherited effort and mode choices", async () => {
  const status = relay({ roles: [reviewRole] });
  const options = {
    current: { model: reviewRole.model, effort: "high", mode: reviewRole.mode },
    models: [reviewRole.model],
    efforts: ["high", "low"],
    modes: [reviewRole.mode],
    modeOptions: [
      {
        value: reviewRole.mode,
        name: "Read only",
        description: "Only inspect files.",
      },
    ],
  };
  bridge.getRelayStatus.mockResolvedValue(status);
  bridge.changeRelay
    .mockResolvedValueOnce({
      ...status,
      sessionOptions: {
        [reviewer.id]: { ...options, requestedModel: reviewRole.model },
      },
    })
    .mockResolvedValueOnce({
      ...status,
      sessionOptions: {
        [reviewer.id]: {
          ...options,
          modeOptions: [{ value: reviewRole.mode, name: "CLI default" }],
        },
      },
    });
  await render(true, "roles");
  const mode = "Session mode / file access";
  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: reviewRole.model,
  });
  expect(roleSelect("Thinking level")).not.toBeNull();
  expect(roleSelect(mode)?.textContent).toBe("Read only");
  expect(roleEditor().textContent).toContain("Only inspect files.");
  await selectRoleOption("Model", "Inherit from CLI");

  expect(bridge.changeRelay).toHaveBeenLastCalledWith({
    action: "probeOptions",
    agent: reviewer.id,
    model: "",
  });
  expect(roleSelect("Thinking level")).not.toBeNull();
  expect(roleSelect(mode)?.textContent).toBe("CLI default");
  expect(roleEditor().textContent).not.toContain("Only inspect files.");
  await selectRoleOption("Model", reviewRole.model);
  expect(bridge.changeRelay).toHaveBeenCalledTimes(2);
  expect(roleSelect("Thinking level")).not.toBeNull();
  expect(roleSelect(mode)?.textContent).toBe("Read only");
  expect(roleEditor().textContent).toContain("Only inspect files.");
});

it("saves automatic tool approval on a role", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [reviewRole], sessionOptions: savedOptions }),
  );
  bridge.changeRelay.mockResolvedValue(
    relay({ roles: [{ ...reviewRole, approval: "auto" }] }),
  );
  await render(true, "roles");
  await selectRoleOption("Tool approval", "Auto-approve");
  await act(async () => button("Save").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "saveRole",
    role: expect.objectContaining({ id: reviewRole.id, approval: "auto" }),
    revision: reviewRole.revision,
  });
});

it.each(["roles", "changes"] as const)(
  "unlocks CLI role edits on %s, counts down, locks and expires without a poll",
  async (view) => {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    try {
      const locked = relay();
      const unlocked = relay({
        roleEditUnlockedUntil: new Date(Date.now() + 900_000).toISOString(),
      });
      bridge.getRelayStatus.mockResolvedValue(locked);
      bridge.changeRelay
        .mockResolvedValueOnce(unlocked)
        .mockResolvedValueOnce(locked)
        .mockResolvedValueOnce(unlocked);
      await render(true, view);
      const unlock = "Unlock CLI edits (15m)";
      const header = container.querySelector('[data-slot="page-header"]')!;
      const timers = vi.getTimerCount();
      await act(async () => button(unlock).click());
      expect(bridge.changeRelay).toHaveBeenLastCalledWith({
        action: "unlockRoleEdits",
      });
      expect(header.textContent).toContain("15:00");
      await act(async () => vi.advanceTimersByTimeAsync(1000));
      expect(header.textContent).toContain("14:59");
      await act(async () => button("14:59 Lock CLI edits").click());
      expect(bridge.changeRelay).toHaveBeenLastCalledWith({
        action: "lockRoleEdits",
      });
      expect(vi.getTimerCount()).toBe(timers);
      await act(async () => button(unlock).click());
      vi.setSystemTime(Date.now() + 898_000);
      await act(async () => vi.advanceTimersByTimeAsync(1000));
      expect(header.textContent).toContain(unlock);
      expect(vi.getTimerCount()).toBe(timers);
      expect(bridge.changeRelay).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  },
);

const roleUpdate: ConfigChange = {
  ...pendingRole,
  changeId: "role-two",
  operation: "update",
  target: "writer",
  after: { approval: "caller" },
};

async function selectProposal(target: string) {
  const row = [
    ...container.querySelectorAll<HTMLButtonElement>(
      '[data-slot="acp-changes"] [data-slot="data-row"]',
    ),
  ].find((button) => button.textContent?.startsWith(target));
  await act(async () => row!.click());
}

it("approves only pending role edits when an editor preview is also pending", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      changes: [
        pendingRole,
        pendingEditor,
        roleUpdate,
        { ...pendingRole, changeId: "old", status: "applied" },
      ],
    }),
  );
  bridge.changeRelay.mockResolvedValue(relay({ changes: [pendingEditor] }));
  bridge.applyRelayEditor.mockRejectedValueOnce(new Error("Preview needed"));
  await render(true, "changes");
  expect(onPendingChange).toHaveBeenLastCalledWith(3);
  await act(async () => button("Approve all (2)").click());
  expect(document.querySelector('[role="alertdialog"]')).toBeNull();
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "approveAllChanges",
    changeIds: ["role-one", "role-two"],
  });
  expect(onPendingChange).toHaveBeenLastCalledWith(1);
  expect(bridge.applyRelayEditor).not.toHaveBeenCalled();
  await selectProposal(pendingEditor.target);
  expect(container.textContent).toContain("Preview needed");
  expect(button("Apply this change").disabled).toBe(true);
  expect(bridge.getAgentDebugStatus).toHaveBeenCalledTimes(2);
  expect(bridge.getRelayEditors).toHaveBeenCalledTimes(2);
});

it.each([
  {
    resource: "access",
    operation: "set",
    after: { caller: true },
    warning: "access changes",
  },
  {
    resource: "role",
    operation: "update",
    after: { approval: "auto" },
    warning: "one-time permission requests",
  },
  {
    resource: "role",
    operation: "enable",
    after: { enabled: true },
    autoApproval: true,
    warning: "one-time permission requests",
  },
] as const)(
  "requires confirmation for a batch with a sensitive $resource $operation change",
  async ({ warning, ...sensitive }) => {
    bridge.getRelayStatus.mockResolvedValue(
      relay({
        changes: [
          {
            ...pendingRole,
            changeId: "sensitive",
            target: "sensitive",
            ...sensitive,
          },
          pendingRole,
        ],
      }),
    );
    bridge.changeRelay.mockResolvedValue(relay());
    await render(true, "changes");
    if (sensitive.operation === "update")
      expect(container.querySelector("table")?.textContent).toContain(
        "Auto-approve",
      );
    const label = "Approve all (2)";
    await act(async () => button(label).click());
    const confirm = () =>
      document.querySelector<HTMLElement>('[role="alertdialog"]')!;
    expect(confirm().textContent).toContain(warning);
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    await act(async () => buttonIn(confirm(), "Cancel").click());
    await settleClosedLayer();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    await act(async () => button(label).click());
    await act(async () => buttonIn(confirm(), label).click());
    await settleClosedLayer();
    expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
      action: "approveAllChanges",
      changeIds: ["sensitive", "role-one"],
    });
  },
);

it("dismisses a batch confirmation if polling replaces a pending change", async () => {
  const batch = (changeId: string) =>
    relay({
      changes: [
        pendingRole,
        { ...roleUpdate, changeId, after: { approval: "auto" } },
      ],
    });
  vi.useFakeTimers();
  try {
    bridge.getRelayStatus
      .mockResolvedValueOnce(batch("before"))
      .mockResolvedValue(batch("after"));
    await render(true, "changes");
    await act(async () => button("Approve all (2)").click());
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
    await act(async () => vi.advanceTimersByTimeAsync(2000));
  } finally {
    vi.useRealTimers();
  }
  await settleClosedLayer();
  expect(document.querySelector('[role="alertdialog"]')).toBeNull();
  expect(bridge.changeRelay).not.toHaveBeenCalled();
});

it("refreshes individual results and host state immediately after a partial batch failure", async () => {
  bridge.getRelayStatus
    .mockResolvedValueOnce(relay({ changes: [pendingRole, roleUpdate] }))
    .mockResolvedValue(
      relay({
        changes: [
          { ...pendingRole, status: "applied" },
          { ...roleUpdate, status: "failed", error: "Role revision changed" },
        ],
      }),
    );
  bridge.changeRelay.mockRejectedValueOnce(new Error("Some approvals failed"));
  await render(true, "changes");
  await act(async () => button("Approve all (2)").click());
  expect(bridge.getRelayStatus).toHaveBeenCalledTimes(2);
  expect(bridge.getAgentDebugStatus).toHaveBeenCalledTimes(2);
  expect(bridge.getRelayEditors).toHaveBeenCalledTimes(2);
  expect(onPendingChange).toHaveBeenLastCalledWith(0);
  expect(container.textContent).toContain("Some approvals failed");
  const changes = container.querySelector('[data-slot="acp-changes"]')!;
  expect(changes.textContent).toContain("Applied");
  expect(changes.textContent).toContain("Failed");
  expect(changes.textContent).not.toContain("Approve all");
});

it("ignores a delayed status refresh after a failed approval is retried", async () => {
  const pending = relay({ changes: [pendingRole] });
  let resolveRefresh!: (status: RelayStatus) => void;
  bridge.getRelayStatus.mockResolvedValueOnce(pending).mockReturnValueOnce(
    new Promise<RelayStatus>((resolve) => {
      resolveRefresh = resolve;
    }),
  );
  bridge.changeRelay
    .mockRejectedValueOnce(new Error("Approval failed"))
    .mockResolvedValueOnce(
      relay({ changes: [{ ...pendingRole, status: "applied" }] }),
    );
  await render(true, "changes");
  await act(async () => button("Apply this change").click());
  expect(bridge.getRelayStatus).toHaveBeenCalledTimes(2);
  expect(bridge.getAgentDebugStatus).toHaveBeenCalledTimes(2);
  expect(bridge.getRelayEditors).toHaveBeenCalledTimes(2);
  await act(async () => button("Apply this change").click());
  await act(async () => resolveRefresh(pending));
  expect(container.textContent).toContain("Applied");
  expect(onPendingChange).toHaveBeenLastCalledWith(0);
});

const writerRole = {
  ...reviewRole,
  id: "writer",
  name: "Technical writer",
  approval: "auto" as const,
  revision: "writer-rev",
};
const groupRole = {
  ...reviewRole,
  id: "parallel",
  name: "Release panel",
  executor: "",
  model: "",
  effort: "",
  mode: "",
  members: [reviewRole.id, writerRole.id],
  revision: "group-rev",
};

function roleEditor() {
  return container.querySelector<HTMLElement>('[data-slot="acp-roles"]')!;
}

function memberChecks() {
  return [
    ...roleEditor().querySelectorAll<HTMLButtonElement>(
      '[data-slot="acp-group-members"] [role=checkbox]',
    ),
  ];
}

async function fillRoleField(id: string, value: string) {
  const input = roleEditor().querySelector<
    HTMLInputElement | HTMLTextAreaElement
  >("#role-" + id)!;
  const prototype =
    input instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : HTMLInputElement.prototype;
  await act(async () => {
    Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(
      input,
      value,
    );
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

it("creates a parallel group with only single roles and clears executor settings", async () => {
  const roles = [reviewRole, writerRole, groupRole];
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles, sessionOptions: savedOptions }),
  );
  bridge.changeRelay.mockResolvedValue(
    relay({
      roles: [
        ...roles,
        { ...groupRole, id: "release", name: "Release review" },
      ],
    }),
  );
  await render(true, "roles");
  const scope = roleEditor();
  await act(async () => buttonIn(scope, "New role").click());
  await fillRoleField("name", "Release review");
  await fillRoleField("id", "release");
  await fillRoleField("use", "Review before release");
  await selectRoleOption("Tool approval", "Auto-approve");
  await act(async () => buttonIn(scope, "Parallel group").click());
  expect(scope.textContent).not.toContain("Executor");
  expect(refreshOptions()).toBeNull();
  expect(scope.textContent).not.toContain("Model");
  expect(scope.textContent).not.toContain("Tool approval");
  expect(scope.textContent).toContain("Group instructions");
  expect(
    scope.querySelector("[data-slot=acp-group-members]")?.textContent,
  ).toContain("Auto-approve");
  expect(memberChecks()).toHaveLength(2);
  expect(buttonIn(scope, "Save").disabled).toBe(true);
  await act(async () => memberChecks()[0].click());
  expect(buttonIn(scope, "Save").disabled).toBe(true);
  await act(async () => buttonIn(scope, "Single role").click());
  expect(roleSelect("Executor")?.textContent).toContain(reviewer.name);
  expect(roleSelect("Tool approval")?.textContent).toBe("Manual");
  await act(async () => buttonIn(scope, "Parallel group").click());
  expect(memberChecks()[0].getAttribute("aria-checked")).toBe("false");
  await act(async () => memberChecks()[1].click());
  await act(async () => memberChecks()[0].click());
  expect(buttonIn(scope, "Save").disabled).toBe(false);
  await fillRoleField("instructions", "Check the release notes first.");
  await act(async () => buttonIn(scope, "Save").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "saveRole",
    revision: "",
    role: {
      id: "release",
      name: "Release review",
      whenToUse: "Review before release",
      instructions: "Check the release notes first.",
      revision: "",
      enabled: true,
      executor: "",
      model: "",
      effort: "",
      mode: "",
      approval: "manual",
      allowTuning: false,
      members: [writerRole.id, reviewRole.id],
    },
  });
  expect(scope.querySelector("[data-slot=segmented-control]")).toBeNull();
});

it("shows group names and retains group editing with no members checked, up to eight", async () => {
  const others = Array.from({ length: 7 }, (_, i) => ({
    ...reviewRole,
    id: "other-" + i,
    name: "Reviewer " + i,
  }));
  const roles = [
    groupRole,
    reviewRole,
    { ...writerRole, enabled: false, available: false },
    ...others,
  ];
  bridge.getRelayStatus.mockResolvedValue(relay({ agents: [], roles }));
  await render(true, "roles");
  const scope = roleEditor();
  expect(scope.textContent).toContain(
    "Parallel · 2 roles · Regression review + Technical writer",
  );
  expect(scope.textContent).toContain("Disabled");
  expect(scope.querySelector("[data-slot=segmented-control]")).toBeNull();
  expect(buttonIn(scope, "New role").disabled).toBe(false);
  await act(async () => memberChecks()[0].click());
  await act(async () => memberChecks()[1].click());
  expect(memberChecks()).toHaveLength(9);
  expect(buttonIn(scope, "Save").disabled).toBe(true);
  for (let i = 0; i < 8; i++) await act(async () => memberChecks()[i].click());
  expect(memberChecks()[8].disabled).toBe(true);
  expect(scope.textContent).toContain("8 selected / 2–8");
  expect(buttonIn(scope, "Save").disabled).toBe(false);
  await act(async () => memberChecks()[2].click());
  expect(memberChecks()[8].disabled).toBe(false);
  await act(async () => buttonIn(scope, "Cancel").click());
  await act(async () => buttonIn(scope, "New role").click());
  expect(memberChecks()).toHaveLength(9);
});

it("explains why a parallel group needs more saved single roles", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [reviewRole], sessionOptions: savedOptions }),
  );
  await render(true, "roles");
  await act(async () => buttonIn(roleEditor(), "New role").click());
  await act(async () => buttonIn(roleEditor(), "Parallel group").click());
  expect(roleEditor().textContent).toContain(
    "Create at least two single roles",
  );
});

it("labels member IDs in a CLI group proposal", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      changes: [
        {
          ...pendingRole,
          target: groupRole.id,
          after: { members: groupRole.members },
        },
      ],
    }),
  );
  await render(true, "changes");
  const diff = container.querySelector('[data-slot="acp-changes"] table')!;
  expect(diff.textContent).toContain("Member roles");
  expect(diff.textContent).toContain("review, writer");
});

function groupTurn(
  member: typeof reviewRole | typeof writerRole,
  run = "run-a",
): RelayTurn {
  const settings = {
    model: member.model,
    mode: member.mode,
    effort: member.effort,
  };
  return {
    ...completed,
    id: run + "-" + member.id,
    task: member.name + " task",
    role: {
      id: member.id,
      name: member.name,
      executor: member.executor,
      revision: member.revision,
      groupId: groupRole.id,
      groupName: groupRole.name,
      groupRunId: run,
      selection: "named",
      configured: settings,
      requested: settings,
      reported: settings,
      state: "verified",
    },
  };
}

function siblingStrip() {
  return detail().querySelector<HTMLElement>(
    '[data-slot="acp-group-switcher"]',
  );
}

it("switches parallel reviewers in deterministic order and opens the saved group from the receipt", async () => {
  const writer = groupTurn(writerRole);
  const review = groupTurn(reviewRole);
  bridge.getRelayStatus.mockResolvedValue(
    relay({
      roles: [reviewRole, writerRole, groupRole],
      turns: [writer, review, groupTurn(reviewRole, "run-b"), completed],
    }),
  );
  await render(true, "activity");
  const list = container.querySelector("[data-slot=acp-turns]")!;
  expect(list.querySelector("li")?.textContent).toContain(groupRole.name);
  expect(detail().textContent).toContain(writer.task);
  expect(siblingStrip()?.textContent).toContain(groupRole.name);
  expect(
    [...siblingStrip()!.querySelectorAll("button")].map((b) => b.textContent),
  ).toEqual([reviewRole.name, writerRole.name]);
  expect(
    buttonIn(siblingStrip()!, writerRole.name).getAttribute("aria-current"),
  ).toBe("true");
  await act(async () => buttonIn(siblingStrip()!, reviewRole.name).click());
  expect(detail().textContent).toContain(review.task);
  expect(
    buttonIn(siblingStrip()!, reviewRole.name).getAttribute("aria-current"),
  ).toBe("true");
  await act(async () =>
    list.querySelectorAll<HTMLButtonElement>("li button")[2].click(),
  );
  expect(siblingStrip()).toBeNull();
  await act(async () =>
    list.querySelectorAll<HTMLButtonElement>("li button")[3].click(),
  );
  expect(siblingStrip()).toBeNull();
  expect(detail().textContent).not.toContain(groupRole.name);
  await act(async () =>
    list.querySelectorAll<HTMLButtonElement>("li button")[0].click(),
  );
  const receipt = detail().querySelector("[data-slot=acp-role-receipt]")!;
  await act(async () => buttonIn(receipt, groupRole.name).click());
  expect(
    roleEditor().querySelector<HTMLInputElement>("#role-name")?.value,
  ).toBe(groupRole.name);
  expect(bridge.changeRelay).not.toHaveBeenCalled();
  expect(memberChecks().map((c) => c.getAttribute("aria-checked"))).toEqual([
    "true",
    "true",
  ]);
});

it("switches between a history page and its live sibling without changing pages", async () => {
  const live: RelayTurn = {
    ...groupTurn(writerRole),
    state: "running",
    ended: undefined,
  };
  const past = groupTurn(reviewRole);
  bridge.getRelayStatus.mockResolvedValue(
    relay({ turns: [live], activity: { total: 2, failed: 0, pageSize: 1 } }),
  );
  bridge.getRelayHistory.mockResolvedValueOnce({ turns: [past], more: false });
  bridge.getRelayDetail.mockImplementation(async (id: string) => ({
    ...(id === past.id ? past : live),
    reply: "Reply for " + id,
  }));
  await render(true, "activity");
  await act(async () =>
    container
      .querySelector<HTMLButtonElement>('button[aria-label="Next page"]')!
      .click(),
  );
  expect(detail().textContent).toContain("Reply for " + past.id);
  expect(siblingStrip()!.querySelectorAll("button")).toHaveLength(2);
  await act(async () => buttonIn(siblingStrip()!, writerRole.name).click());
  expect(detail().textContent).toContain("Reply for " + live.id);
  expect(
    container.querySelector("[data-slot=acp-turns]")?.textContent,
  ).toContain("2 / 2");
  await act(async () => buttonIn(siblingStrip()!, reviewRole.name).click());
  expect(detail().textContent).toContain("Reply for " + past.id);
  expect(bridge.getRelayHistory).toHaveBeenCalledTimes(1);
});

it.each([
  { operation: "enable", after: { enabled: true } },
  { operation: "update", after: { members: groupRole.members } },
  { operation: "update", after: { instructions: "Check release artifacts." } },
])(
  "warns about automatic approval for an individual $operation with $after",
  async ({ operation, after }) => {
    const change = {
      ...pendingRole,
      target: groupRole.id,
      operation,
      after,
      autoApproval: true,
    };
    bridge.getRelayStatus.mockResolvedValue(relay({ changes: [change] }));
    bridge.changeRelay.mockResolvedValue(
      relay({ changes: [{ ...change, status: "applied" }] }),
    );
    await render(true, "changes");
    const warning =
      "automatically approves one-time tool permission requests without asking you";
    const scope = container.querySelector('[data-slot="acp-changes"]')!;
    expect(
      scope.querySelector('[role="status"] strong')?.textContent,
    ).toContain(warning);
    expect(scope.textContent).not.toContain("Approve all");
    await act(async () => buttonIn(scope, "Apply this change").click());
    expect(scope.textContent).not.toContain(warning);
  },
);

async function pollRelay(next: RelayStatus) {
  bridge.getRelayStatus.mockResolvedValue(next);
  await act(async () => vi.advanceTimersByTimeAsync(2000));
}

it("blocks saving a draft until a member removed by a poll is unchecked", async () => {
  const extra = { ...reviewRole, id: "obsolete", name: "Old reviewer" };
  const status = relay({ roles: [groupRole, reviewRole, writerRole] });
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [...status.roles!, extra] }),
  );
  bridge.changeRelay.mockResolvedValue(status);
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    await act(async () => memberChecks()[2].click());
    expect(buttonIn(roleEditor(), "Save").disabled).toBe(false);
    await pollRelay(status);
  } finally {
    vi.useRealTimers();
  }
  const missing = memberChecks().find(
    (c) => c.getAttribute("aria-label") === extra.id,
  )!;
  expect(missing.getAttribute("aria-checked")).toBe("true");
  expect(missing.closest("label")?.textContent).toContain(extra.id);
  expect(
    missing.closest("label")?.querySelector('[data-tone="negative"]')
      ?.textContent,
  ).toContain("Unavailable or removed");
  expect(buttonIn(roleEditor(), "Save").disabled).toBe(true);
  await act(async () => missing.click());
  expect(memberChecks()).toHaveLength(2);
  expect(buttonIn(roleEditor(), "Save").disabled).toBe(false);
  await act(async () => buttonIn(roleEditor(), "Save").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "saveRole",
    revision: groupRole.revision,
    role: expect.objectContaining({ members: groupRole.members }),
  });
});

it.each([
  { reason: "replaced", roles: [writerRole] },
  {
    reason: "updated",
    roles: [{ ...reviewRole, revision: "updated", name: "New revision" }],
  },
  { reason: "removed", roles: [] },
])(
  "cancels deletion if a poll shows the original role was $reason",
  async ({ roles }) => {
    bridge.getRelayStatus.mockResolvedValue(
      relay({ roles: [reviewRole], sessionOptions: savedOptions }),
    );
    vi.useFakeTimers();
    try {
      await render(true, "roles");
      await act(async () => buttonIn(roleEditor(), "Delete").click());
      await pollRelay(relay({ roles, sessionOptions: savedOptions }));
    } finally {
      vi.useRealTimers();
    }
    const dialog = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain(reviewRole.name);
    await act(async () => buttonIn(dialog, "Delete").click());
    await settleClosedLayer();
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(bridge.changeRelay).not.toHaveBeenCalled();
    expect(roleEditor().textContent).toContain("The role changed elsewhere.");
  },
);

it("deletes only the confirmed role after polling reorders the list", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ roles: [reviewRole, writerRole], sessionOptions: savedOptions }),
  );
  bridge.changeRelay.mockResolvedValue(relay({ roles: [writerRole] }));
  vi.useFakeTimers();
  try {
    await render(true, "roles");
    await act(async () => buttonIn(roleEditor(), "Delete").click());
    await pollRelay(relay({ roles: [writerRole, reviewRole] }));
  } finally {
    vi.useRealTimers();
  }
  const confirm = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  await act(async () => buttonIn(confirm, "Delete").click());
  await settleClosedLayer();
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "deleteRole",
    role: expect.objectContaining({ id: reviewRole.id, name: reviewRole.name }),
    revision: reviewRole.revision,
  });
});

it("pins the initially displayed proposal when new requests arrive before approval", async () => {
  bridge.getRelayStatus.mockResolvedValue(relay({ changes: [pendingRole] }));
  bridge.changeRelay.mockResolvedValue(relay({ changes: [roleUpdate] }));
  vi.useFakeTimers();
  try {
    await render(true, "changes");
    await pollRelay(relay({ changes: [roleUpdate, pendingRole] }));
  } finally {
    vi.useRealTimers();
  }
  const scope = container.querySelector('[data-slot="acp-changes"]')!;
  expect(scope.querySelector('[aria-current="true"]')?.textContent).toContain(
    pendingRole.target,
  );
  await act(async () => buttonIn(scope, "Apply this change").click());
  expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
    action: "approveChange",
    changeId: pendingRole.changeId,
  });
});

it("requires a new selection when the reviewed proposal disappears during polling", async () => {
  bridge.getRelayStatus.mockResolvedValue(
    relay({ changes: [pendingRole, roleUpdate] }),
  );
  bridge.changeRelay.mockResolvedValue(
    relay({ changes: [{ ...roleUpdate, status: "applied" }] }),
  );
  vi.useFakeTimers();
  try {
    await render(true, "changes");
    const scope = container.querySelector('[data-slot="acp-changes"]')!;
    const original = buttonIn(scope, "Apply this change");
    await pollRelay(relay({ changes: [roleUpdate] }));
    expect(original.isConnected).toBe(false);
    expect(scope.textContent).toContain(
      "This proposal expired or is no longer available.",
    );
    expect(scope.querySelector("[aria-current=true]")).toBeNull();
    expect(scope.textContent).not.toContain("Apply this change");
    expect(scope.textContent).not.toContain("Reject");
    await act(async () => original.click());
    expect(bridge.changeRelay).not.toHaveBeenCalled();

    // A later poll cannot silently re-arm the action even if the old ID returns.
    await pollRelay(relay({ changes: [pendingRole, roleUpdate] }));
    expect(scope.textContent).not.toContain("Apply this change");
    expect(scope.textContent).not.toContain("Approve all");
    await selectProposal(roleUpdate.target);
    expect(scope.textContent).not.toContain("This proposal expired");
    await act(async () => buttonIn(scope, "Apply this change").click());
    expect(bridge.changeRelay).toHaveBeenCalledExactlyOnceWith({
      action: "approveChange",
      changeId: roleUpdate.changeId,
    });
  } finally {
    vi.useRealTimers();
  }
});

it("marks the auto-selected group as chosen instead of its executing member", async () => {
  const turn = groupTurn(reviewRole);
  turn.role = {
    ...turn.role!,
    selection: "auto",
    candidates: [reviewRole, groupRole],
  };
  bridge.getRelayStatus.mockResolvedValue(
    relay({ turns: [turn], roles: [reviewRole, groupRole] }),
  );
  await render(true, "activity");
  const candidates = detail().querySelector(
    "[data-slot=acp-role-receipt] details",
  )!;
  const badges = candidates.querySelectorAll(
    '[data-slot="badge"][data-tone="positive"]',
  );
  expect(badges).toHaveLength(1);
  expect(badges[0].textContent).toBe("Selected");
  expect(badges[0].parentElement?.textContent).toContain(groupRole.name);
  expect(badges[0].parentElement?.textContent).not.toContain(reviewRole.name);
});
