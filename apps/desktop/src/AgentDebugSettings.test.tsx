// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridge = vi.hoisted(() => ({
  getAgentDebugStatus: vi.fn(),
  installAgentDebug: vi.fn(),
  uninstallAgentDebug: vi.fn(),
}));
vi.mock("./bridge", () => bridge);

const notifyMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
}));
vi.mock("./notify", () => ({ notify: notifyMocks }));

import { SKILL_IDS } from "./agent-install-model";
import { applyLocale } from "./i18n";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { QuickSkillInstall } from "./AgentSkillInstallDialog";
import { AgentDebugSettings } from "./AgentDebugSettings";

const allSkills = {
  debug: true,
  placeholder: true,
  delegate: true,
  input: true,
};
type SkillFlags = Partial<typeof allSkills>;
const skillFlags = {
  "astrlink-debug": "debug",
  "redaction-placeholders": "placeholder",
  "acp-delegate": "delegate",
  "astrlink-private-input": "input",
} as const;

// The debugging CLI and delegation launcher are separate parts of the preview.
function skills(
  root: string,
  {
    debug = false,
    placeholder = false,
    delegate = false,
    input = false,
  }: SkillFlags,
  hostFiles: string[] = [],
) {
  return [
    {
      id: "astrlink-debug" as const,
      installed: debug,
      preview_paths: [
        `${root}/astrlink-debug`,
        "/tmp/.astrlink/bin/astrlink",
        ...hostFiles,
      ],
    },
    {
      id: "redaction-placeholders" as const,
      installed: placeholder,
      preview_paths: [`${root}/redaction-placeholders`],
    },
    {
      id: "acp-delegate" as const,
      installed: delegate,
      preview_paths: [
        `${root}/acp-delegate`,
        "/tmp/.astrlink/bin/astrlink-acp",
      ],
    },
    {
      id: "astrlink-private-input" as const,
      installed: input,
      preview_paths: [`${root}/astrlink-private-input`],
    },
  ];
}

const status = {
  cli_binary: false,
  tools: [
    {
      id: "cursor" as const,
      wsl: null,
      detected: true,
      skills: skills("/tmp/.cursor/skills", {}),
      cli_access: "prompt" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "claude" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.claude/skills", {}, ["/tmp/.claude/settings.json"]),
      cli_access: "allow_rules" as const,
      cli_access_installed: false,
      guard: "deny_rules" as const,
      guard_installed: false,
    },
    {
      id: "codex" as const,
      wsl: null,
      detected: true,
      skills: skills("/tmp/.agents/skills", { debug: true }, [
        "/tmp/.codex/rules/astrlink.rules",
        "/tmp/.codex/AGENTS.md",
      ]),
      cli_access: "exec_policy" as const,
      cli_access_installed: true,
      guard: "instructions" as const,
      guard_installed: true,
    },
    {
      id: "grok" as const,
      wsl: null,
      detected: true,
      skills: skills("/tmp/.grok/skills", {}),
      cli_access: "prompt" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "pi" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.agents/skills", { debug: true }),
      cli_access: "unrestricted" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "dsh" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.agents/skills", {}),
      cli_access: "unrestricted" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "oi" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.agents/skills", {}),
      cli_access: "prompt" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "agy" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.gemini/antigravity-cli/skills", {}),
      cli_access: "prompt" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
    {
      id: "gemini" as const,
      wsl: null,
      detected: false,
      skills: skills("/tmp/.gemini/skills", {}),
      cli_access: "prompt" as const,
      cli_access_installed: false,
      guard: "skill_only" as const,
      guard_installed: false,
    },
  ],
  shared_paths: ["/tmp/.astrlink/agent-installs.json"],
  wsl_unchecked: [],
};

type ToolFixture = (typeof status.tools)[number];

/** Install targets on this computer, in table order. */
function local(...ids: string[]) {
  return ids.map((id) => ({ id, wsl: null }));
}

function withSkills(tool: ToolFixture, flags: SkillFlags): ToolFixture {
  return {
    ...tool,
    skills: tool.skills.map((skill) => ({
      ...skill,
      installed: flags[skillFlags[skill.id]] ?? false,
    })),
  };
}

/** All supported tools on this computer, only these detected, nothing installed. */
function detectedOnly(...ids: string[]) {
  return {
    ...status,
    cli_binary: false,
    tools: status.tools.map((tool) => ({
      ...withSkills(tool, {}),
      detected: ids.includes(tool.id),
      cli_access_installed: false,
      guard_installed: false,
    })),
  };
}

describe("AgentDebugSettings", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    bridge.getAgentDebugStatus.mockReset().mockResolvedValue(status);
    bridge.installAgentDebug.mockReset().mockResolvedValue({
      version: 2,
      skills: [{ id: "astrlink-debug", version: "0.3.0" }],
      installed_at_unix: 1,
      cli_binary: "/tmp/.astrlink/bin/astrlink",
      files: status.shared_paths,
      wsl: [],
    });
    bridge.uninstallAgentDebug.mockReset().mockResolvedValue(undefined);
    notifyMocks.success.mockReset();
    notifyMocks.error.mockReset();
  });

  afterEach(async () => {
    await applyLocale("zh-CN");
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
    container.remove();
  });

  it("targets only the selected skill and existing hosts when updating", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) =>
        tool.id === "cursor"
          ? {
              ...tool,
              skills: [
                ...tool.skills.filter(
                  (skill) => skill.id !== "astrlink-private-input",
                ),
                {
                  id: "astrlink-private-input",
                  installed: true,
                  preview_paths: [],
                  update: { state: "available", from: "0.2.0", to: "0.3.0" },
                },
              ],
            }
          : tool,
      ),
    });
    await act(async () => root.render(<AgentDebugSettings />));
    expect(container.textContent).toContain("识别到当前会话后");
    const cell = [...container.querySelectorAll("tbody tr")]
      .find((row) => row.textContent?.includes("Cursor"))
      ?.querySelectorAll("td")[1];
    expect(cell?.textContent).toBe("已安装 1 / 4");
    await act(async () => button("更新 Skill").click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain("更新「私密输入」Skill");
    await act(async () => button("为 1 个 Agent 更新", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["astrlink-private-input"],
      local("cursor"),
    );
    // The mock still reports an available update after the install.
    expect(notifyMocks.success).not.toHaveBeenCalled();
    expect(container.textContent).toContain("未能更新");
  });

  it("updates delegation in place, limited to the listed version and locations", async () => {
    const fixture = detectedOnly("claude", "codex", "pi", "gemini", "cursor");
    const withDelegation = (state: "available" | "updated") => ({
      ...fixture,
      tools: [
        ...fixture.tools,
        {
          ...fixture.tools.find((tool) => tool.id === "claude")!,
          wsl: "Ubuntu",
        },
      ].map((tool) => ({
        ...tool,
        skills: [
          ...tool.skills.filter((skill) => skill.id !== "acp-delegate"),
          {
            id: "acp-delegate",
            installed: tool.detected && tool.id !== "gemini",
            preview_paths: ["/skills/acp-delegate"],
            approval: tool.id === "claude" ? "manual" : "ask",
            pi_extension: tool.id === "pi",
            update: {
              state:
                tool.id === "cursor"
                  ? "modified"
                  : tool.wsl
                    ? "available"
                    : state,
              from: tool.wsl ? "0.3.0" : "0.2.0",
              to: "0.3.1",
            },
          },
        ],
      })),
    });
    bridge.getAgentDebugStatus
      .mockResolvedValueOnce(withDelegation("available"))
      .mockResolvedValue(withDelegation("updated"));
    const onStatus = vi.fn();
    await act(async () =>
      root.render(<AgentDebugSettings onStatus={onStatus} />),
    );
    const row = () =>
      [...container.querySelectorAll('[data-slot="data-row"]')].find((item) =>
        item.textContent?.includes("Claude Code、Codex、Pi"),
      )!;
    expect(row().textContent).toContain("多个角色并行评审");
    await act(async () => button("更新 Skill", row()).click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain("更新「ACP 任务委派」Skill");
    expect(dialog.textContent).toContain("0.2.0 → 0.3.1");
    expect(dialog.textContent).toContain("保留现有委派设置");
    expect(dialog.textContent).toContain("Codex / Pi（共享 Skill）");
    expect(dialog.textContent).not.toMatch(/Cursor|Gemini CLI|Ubuntu/);
    expect(dialog.querySelectorAll('[role="checkbox"]')).toHaveLength(2);
    await act(async () => button("取消全选", dialog).click());
    expect(button("更新 Skill", dialog).disabled).toBe(true);
    await act(async () => button("全选", dialog).click());
    expect(bridge.installAgentDebug).not.toHaveBeenCalled();
    await act(async () => button("为 3 个 Agent 更新", dialog).click());
    await settleClosedLayer();
    // No approval or Pi extension override: the host retains both settings.
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["acp-delegate"],
      local("claude", "codex", "pi"),
    );
    expect(onStatus).toHaveBeenLastCalledWith(withDelegation("updated"));
    expect(notifyMocks.success).toHaveBeenCalledWith(
      expect.stringContaining("「ACP 任务委派」Skill 已更新至 0.3.1"),
    );
    expect(row().textContent).toContain("已更新");
    expect(row().textContent).toContain("新开 Agent 会话后生效");
    expect(row().querySelector("button")).toBeNull();
  });

  it("shows detected tools and confirms install", async () => {
    await act(async () => {
      root.render(<AgentDebugSettings />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.querySelector("h1")?.textContent).toBe("Agent 工具");
    expect(container.textContent).toContain("工具接入");
    expect(container.textContent).toContain("Cursor");
    expect(
      container.querySelector("[role='img'][aria-label='已检测到']"),
    ).not.toBeNull();
    expect(
      container.querySelector("[role='img'][aria-label='未检测到']"),
    ).not.toBeNull();
    expect(container.textContent).toContain("Codex");
    expect(
      [...container.querySelectorAll("tbody tr")]
        .find((row) => row.textContent?.includes("Codex"))
        ?.querySelectorAll("td")[1]?.textContent,
    ).toBe("已安装 1 / 4缺少调试命令行工具");
    expect(container.textContent).toContain("Grok Build");
    expect(container.textContent).toContain("0 / 3");
    expect(container.textContent).toContain("各项 Skill 能做什么？");
    expect(container.textContent).toContain("ACP 任务委派");
    expect(container.textContent).toContain("私密输入");
    expect(container.textContent).not.toContain("只读访问");

    const install = [...container.querySelectorAll("button")].find(
      (button) => button.textContent === "安装 / 更新",
    );
    if (!install) throw new Error("missing install button");
    await act(async () => {
      install.click();
      await Promise.resolve();
    });
    expect(document.body.textContent).toContain(
      "/tmp/.agents/skills/astrlink-debug",
    );

    const dialog = document.querySelector("[role='alertdialog']");
    const requestSkill = dialog
      ?.querySelector("#agent-skill-astrlink-private-input")
      ?.closest("label");
    expect(requestSkill?.textContent).toContain("私密输入");
    expect(requestSkill?.textContent).toContain(
      "在 AstrLink 弹窗里输入密码或密钥",
    );
    expect(requestSkill?.textContent).toContain("不会发给 Agent");
    const confirm = dialog
      ? [...dialog.querySelectorAll("button")].find(
          (button) => button.textContent === "安装到 3 个 Agent",
        )
      : undefined;
    if (!confirm) throw new Error("missing confirm");
    expect(dialog?.textContent).toContain("选择 Skill（4 / 4）");
    expect(dialog?.textContent).toContain("默认由发起任务的 AI 确认工具操作");
    expect(dialog?.textContent).toContain("/tmp/.astrlink/bin/astrlink-acp");
    for (const id of SKILL_IDS) {
      expect(skillCheckbox(id).getAttribute("aria-checked")).toBe("true");
    }
    expect(bridge.installAgentDebug).not.toHaveBeenCalled();
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      cli_binary: true,
      tools: status.tools.map((tool) =>
        tool.detected ? withSkills(tool, allSkills) : tool,
      ),
    });
    await act(async () => {
      confirm.click();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(bridge.installAgentDebug).toHaveBeenCalledWith(
      SKILL_IDS,
      local("cursor", "codex", "grok"),
    );
    expect(notifyMocks.success).toHaveBeenCalled();
  });

  it("identifies a missing component and refreshes after repair", async () => {
    const partial = {
      ...status,
      cli_binary: true,
      tools: [
        {
          ...withSkills(status.tools[2], allSkills),
          cli_access_installed: false,
        },
      ],
    };
    bridge.getAgentDebugStatus
      .mockResolvedValueOnce(partial)
      .mockResolvedValue({
        ...partial,
        tools: [{ ...partial.tools[0], cli_access_installed: true }],
      });
    await act(async () => root.render(<AgentDebugSettings />));
    const row = [...container.querySelectorAll("tbody tr")].find((row) =>
      row.textContent?.includes("Codex"),
    );
    expect(row?.querySelectorAll("td")[1]?.textContent).toBe(
      "已安装 4 / 4缺少命令放行规则",
    );
    expect(container.textContent).toContain("0 / 1");
    await act(async () => button("安装 / 更新").click());
    await act(async () =>
      button(
        "安装到 1 个 Agent",
        document.querySelector("[role='alertdialog']")!,
      ).click(),
    );
    expect(bridge.installAgentDebug).toHaveBeenCalledTimes(1);
    expect(button("安装 / 更新").disabled).toBe(false);
    expect(row?.querySelectorAll("td")[1]?.textContent).toBe("已安装 4 / 4");
    expect(container.textContent).toContain("1 / 1");
  });

  it("folds the host rules into each tool's status", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      cli_binary: true,
      tools: [
        withSkills(status.tools[0], { debug: true }),
        {
          ...withSkills({ ...status.tools[1], detected: true }, allSkills),
          cli_access_installed: true,
        },
        withSkills(status.tools[2], allSkills),
        { ...status.tools[3], detected: false },
        withSkills({ ...status.tools[4], detected: true }, allSkills),
      ],
    });
    await act(async () => root.render(<AgentDebugSettings />));
    const statusCell = (name: string) =>
      [...container.querySelectorAll("tbody tr")]
        .find((row) => row.textContent?.includes(name))
        ?.querySelectorAll("td")[1]?.textContent;
    const header = container.querySelector("thead")?.textContent;
    expect(header).toBe("AgentSkill 状态");
    // Hosts that ask on first run, never ask, or have no guard location need
    // no rule of their own.
    expect(statusCell("Cursor")).toBe("已安装 1 / 4");
    expect(statusCell("Claude")).toBe("已安装 4 / 4缺少文件访问限制");
    expect(statusCell("Codex")).toBe("已安装 4 / 4");
    // Neither detected nor set up, so it waits behind the toggle.
    expect(statusCell("Grok")).toBeUndefined();
    await act(async () => foldToggle().click());
    expect(statusCell("Grok")).toBe("—");
    expect(statusCell("Pi")).toBe("已安装 4 / 4");
    expect(container.textContent).toContain("2 / 4 个 Agent 已完成全套安装");

    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: [withSkills({ ...status.tools[1], detected: true }, allSkills)],
    });
    await act(async () => button("重新检测").click());
    expect(statusCell("Claude")).toBe(
      "已安装 4 / 4缺少调试命令行工具、命令放行规则、文件访问限制",
    );
  });

  it("shows all four skills in the details and distinguishes optional skills from debug dependencies", async () => {
    const fixture = detectedOnly("cursor", "claude", "codex", "grok");
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...fixture,
      cli_binary: true,
      tools: [
        withSkills(fixture.tools[0], { input: true }),
        withSkills(fixture.tools[1], { delegate: true }),
        {
          ...withSkills(fixture.tools[2], allSkills),
          cli_access_installed: true,
        },
        withSkills(fixture.tools[3], { debug: true, placeholder: true }),
      ],
    });
    await act(async () => root.render(<AgentDebugSettings />));
    const cells = [...container.querySelectorAll("tbody tr td:nth-child(2)")];
    expect(cells.map((cell) => cell.textContent)).toEqual([
      "已安装 1 / 4",
      "已安装 1 / 4",
      "已安装 4 / 4缺少文件访问说明",
      "已安装 2 / 4",
    ]);
    expect(container.textContent).toContain("0 / 4 个 Agent 已完成全套安装");
    const details = cells[0].querySelector<HTMLButtonElement>("button")!;
    await act(async () => details.click());
    const popover = document.querySelector('[data-slot="popover-content"]')!;
    expect(popover.textContent).toContain("私密输入已安装");
    expect(popover.textContent).toContain("ACP 任务委派未安装");
    expect(popover.querySelectorAll("dt")).toHaveLength(4);
    await act(async () => details.click());
    await settleClosedLayer();
  });

  it("keeps locally edited installs unselected and verifies all selected skills before announcing success", async () => {
    const fixture = detectedOnly("cursor", "claude");
    const edited = {
      ...fixture,
      tools: fixture.tools.map((tool) =>
        tool.id !== "cursor"
          ? tool
          : {
              ...tool,
              skills: tool.skills.map((item) =>
                item.id !== "acp-delegate"
                  ? item
                  : {
                      ...item,
                      installed: true,
                      update: { state: "modified", from: "0.3.0", to: "0.3.1" },
                    },
              ),
            },
      ),
    };
    bridge.getAgentDebugStatus.mockResolvedValue(edited);
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(checkbox("cursor").getAttribute("aria-checked")).toBe("false");
    await act(async () => checkbox("cursor").click());
    expect(dialog.textContent).toContain("保留检测到的修改");
    expect(dialog.textContent).not.toContain("会覆盖这些修改");
    await act(async () => checkbox("claude").click());
    for (const id of SKILL_IDS) {
      if (id !== "acp-delegate")
        await act(async () => skillCheckbox(id).click());
    }
    await act(async () => button("安装到 1 个 Agent", dialog).click());
    await settleClosedLayer();
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["acp-delegate"],
      local("cursor"),
    );
    expect(notifyMocks.success).not.toHaveBeenCalled();
    expect(container.querySelector('[role="alert"]')?.textContent).toContain(
      "部分 Skill 未安装或未更新",
    );
  });

  it("installs only Grok and previews only its paths and the shared runtime", async () => {
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    for (const id of ["cursor", "codex", "grok"]) {
      expect(checkbox(id).getAttribute("aria-checked")).toBe("true");
    }
    expect(checkbox("claude").disabled).toBe(true);
    // Pi is not detected, so Codex installs alone.
    expect(dialog.textContent).not.toContain("共享 Skill");
    expect(checkbox("pi").disabled).toBe(true);
    await act(async () => skillCheckbox("redaction-placeholders").click());
    await act(async () => skillCheckbox("acp-delegate").click());
    await act(async () => skillCheckbox("astrlink-private-input").click());
    expect(dialog.textContent).toContain("选择 Skill（1 / 4）");
    for (const id of ["cursor", "codex", "grok"]) {
      await act(async () => checkbox(id).click());
    }
    expect(button("安装 Skill", dialog).disabled).toBe(true);
    expect(button("取消", dialog).disabled).toBe(false);
    expect(pathsPreview(dialog)).toBeUndefined();
    await act(async () => checkbox("grok").click());
    expect(button("安装到 1 个 Agent", dialog).disabled).toBe(false);
    expect(dialog.textContent).toContain("/tmp/.grok/skills/astrlink-debug");
    expect(dialog.textContent).toContain("/tmp/.astrlink/bin/astrlink");
    expect(dialog.textContent).toContain("/tmp/.astrlink/agent-installs.json");
    expect(dialog.textContent).not.toContain("redaction-placeholders");
    expect(dialog.textContent).not.toContain("astrlink-acp");
    expect(dialog.textContent).not.toContain("astrlink-private-input");
    expect(dialog.textContent).not.toContain("/tmp/.agents");
    expect(dialog.textContent).not.toContain("/tmp/.codex");
    expect(dialog.textContent).not.toContain("/tmp/.cursor");
    await act(async () => button("安装到 1 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["astrlink-debug"],
      local("grok"),
    );
  });

  it("starts with every detected tool and supports multiple tools", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) => ({
        ...withSkills(tool, {}),
        cli_access_installed: false,
      })),
    });
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 Skill").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    for (const id of [
      "astrlink-debug",
      "redaction-placeholders",
      "acp-delegate",
      "astrlink-private-input",
    ]) {
      expect(skillCheckbox(id).getAttribute("aria-checked")).toBe("true");
    }
    expect(button("安装到 3 个 Agent", dialog).disabled).toBe(false);
    await act(async () => checkbox("codex").click());
    await act(async () => button("安装到 2 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("cursor", "grok"),
    );
  });

  it("counts standalone redaction without requiring the debugging CLI or host rules", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: [
        status.tools[0],
        withSkills(
          { ...status.tools[1], detected: true },
          { placeholder: true },
        ),
        withSkills(status.tools[2], { placeholder: true }),
        status.tools[3],
        withSkills(
          { ...status.tools[4], detected: true },
          { placeholder: true },
        ),
      ],
    });
    await act(async () => root.render(<AgentDebugSettings />));
    const statusCell = (name: string) =>
      [...container.querySelectorAll("tbody tr")]
        .find((row) => row.textContent?.includes(name))
        ?.querySelectorAll("td")[1]?.textContent;
    expect(statusCell("Cursor")).toBe("未安装");
    expect(statusCell("Claude")).toBe("已安装 1 / 4");
    expect(statusCell("Pi")).toBe("已安装 1 / 4");
    // No skill that runs the CLI is installed, so neither the missing CLI
    // access nor the missing CLI is a problem.
    expect(container.textContent).toContain("0 / 5");
    expect(container.textContent).not.toContain("缺少调试命令行工具");
  });

  it("installs the placeholder skill alone and previews only its files", async () => {
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    expect(dialog.textContent).toContain("仅 Skill，不含命令行工具和命令权限");
    for (const id of SKILL_IDS) {
      await act(async () => skillCheckbox(id).click());
    }
    expect(button("安装 Skill", dialog).disabled).toBe(true);
    expect(pathsPreview(dialog)).toBeUndefined();
    await act(async () => skillCheckbox("redaction-placeholders").click());
    expect(button("安装到 3 个 Agent", dialog).disabled).toBe(false);
    expect(dialog.textContent).toContain(
      "/tmp/.agents/skills/redaction-placeholders",
    );
    expect(dialog.textContent).not.toContain(
      "/tmp/.agents/skills/astrlink-debug",
    );
    expect(dialog.textContent).not.toContain("/tmp/.astrlink/bin/astrlink");
    expect(dialog.textContent).not.toContain("/tmp/.codex");
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) =>
        withSkills(tool, { placeholder: tool.detected }),
      ),
    });
    await act(async () => button("安装到 3 个 Agent", dialog).click());
    expect(notifyMocks.success).toHaveBeenCalledOnce();
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["redaction-placeholders"],
      local("cursor", "codex", "grok"),
    );
  });

  it("shows one shared Codex / Pi option with both statuses and install targets", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      cli_binary: true,
      tools: [
        ...status.tools.slice(0, 2),
        {
          ...withSkills(status.tools[2], allSkills),
          cli_access_installed: false,
        },
        status.tools[3],
        withSkills({ ...status.tools[4], detected: true }, allSkills),
      ],
    });
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    // Codex already has a skill in the directory Pi reads too.
    const shared = checkbox("codex-pi");
    expect(shared.getAttribute("aria-checked")).toBe("true");
    expect(dialog.querySelector("#agent-install-codex")).toBeNull();
    expect(dialog.querySelector("#agent-install-pi")).toBeNull();
    expect(shared.closest("label")?.textContent).toContain(
      "Codex / Pi（共享 Skill）部分安装",
    );
    expect(dialog.textContent).toContain(
      "共享的工具使用同一个 ~/.agents/skills 目录",
    );
    expect(dialog.textContent).toContain("/tmp/.codex/rules/astrlink.rules");
    expect(
      [...dialog.querySelectorAll("li")].filter(
        (item) => item.textContent === "/tmp/.agents/skills/astrlink-debug",
      ),
    ).toHaveLength(1);
    // Narrow the selection to the shared option.
    await act(async () => checkbox("cursor").click());
    await act(async () => checkbox("grok").click());
    await act(async () => shared.click());
    expect(shared.getAttribute("aria-checked")).toBe("false");
    expect(button("安装 Skill", dialog).disabled).toBe(true);
    expect(pathsPreview(dialog)).toBeUndefined();
    await act(async () => shared.click());
    expect(shared.getAttribute("aria-checked")).toBe("true");
    await act(async () => skillCheckbox("astrlink-debug").click());
    await act(async () => skillCheckbox("astrlink-debug").click());
    await act(async () => button("安装到 2 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("codex", "pi"),
    );
  });

  it("keeps Pi selectable on its own when Codex is not detected", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) => ({
        ...withSkills(tool, {}),
        detected: tool.id === "pi",
        cli_access_installed: false,
      })),
    });
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 Skill").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    expect(dialog.querySelector("#agent-install-codex-pi")).toBeNull();
    expect(checkbox("codex").disabled).toBe(true);
    expect(checkbox("pi").disabled).toBe(false);
    expect(checkbox("pi").getAttribute("aria-checked")).toBe("true");
    expect(dialog.textContent).not.toContain("/tmp/.codex");
    await act(async () => button("安装到 1 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("pi"),
    );
  });

  it("groups oi, DeepSeek Harness, Codex and Pi for the shared install", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      cli_binary: true,
      tools: status.tools.map((tool) =>
        ["codex", "pi", "dsh", "oi"].includes(tool.id)
          ? withSkills({ ...tool, detected: true }, allSkills)
          : tool,
      ),
    });
    await act(async () => root.render(<AgentDebugSettings />));
    expect(container.textContent).toContain("DeepSeek Harness");
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    const shared = checkbox("codex-pi-dsh-oi");
    expect(shared.getAttribute("aria-checked")).toBe("true");
    for (const id of ["codex", "pi", "dsh", "oi"]) {
      expect(dialog.querySelector(`#agent-install-${id}`)).toBeNull();
    }
    expect(shared.closest("label")?.textContent).toContain(
      "Codex / Pi / DeepSeek Harness / oi（共享 Skill）已安装",
    );
    // The other detected tools, Cursor and Grok Build, start selected too.
    await act(async () => button("安装到 6 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("cursor", "codex", "grok", "pi", "dsh", "oi"),
    );
  });

  it("shows the shared option on Pi when Codex is not detected", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) => ({
        ...withSkills(tool, {}),
        detected: tool.id === "pi" || tool.id === "dsh",
        cli_access_installed: false,
      })),
    });
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 Skill").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    expect(checkbox("codex").disabled).toBe(true);
    expect(dialog.querySelector("#agent-install-pi")).toBeNull();
    expect(dialog.querySelector("#agent-install-dsh")).toBeNull();
    const shared = checkbox("pi-dsh");
    expect(shared.closest("label")?.textContent).toContain(
      "Pi / DeepSeek Harness（共享 Skill）未安装",
    );
    expect(shared.getAttribute("aria-checked")).toBe("true");
    await act(async () => button("安装到 2 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("pi", "dsh"),
    );
  });

  it("lists WSL tools beside this computer's and installs them by distribution", async () => {
    const wslRoot = String.raw`\\wsl$\Ubuntu\home\me`;
    const inUbuntu = (tool: ToolFixture, root: string): ToolFixture => ({
      ...tool,
      wsl: "Ubuntu" as unknown as null,
      detected: true,
      skills: skills(`${wslRoot}\\${root}`, {}),
      cli_access_installed: false,
      guard_installed: false,
    });
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: [
        ...status.tools,
        inUbuntu(status.tools[1]!, ".claude\\skills"),
        inUbuntu(status.tools[2]!, ".agents\\skills"),
        inUbuntu(status.tools[4]!, ".agents\\skills"),
      ],
      wsl_unchecked: ["Debian"],
    });
    await act(async () => root.render(<AgentDebugSettings />));
    const rows = [...container.querySelectorAll("tbody tr")].map(
      (row) => row.querySelector("td")?.textContent ?? "",
    );
    expect(rows).toHaveLength(8);
    ["Claude Code", "Codex", "Pi"].forEach((name, index) => {
      expect(rows[4 + index]).toContain(name);
      expect(rows[4 + index]?.endsWith("WSL · Ubuntu")).toBe(true);
    });
    expect(rows.slice(0, 4).some((row) => row.includes("WSL"))).toBe(false);
    // Local tools without an installation or setup stay folded below WSL.
    expect(rows[7]).toBe("未检测到的工具（5）");
    expect(container.textContent).toContain("0 / 6");
    expect(container.textContent).toContain(
      "Debian 未运行，没有检测其中的工具。启动后点「重新检测」。",
    );

    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    // Detected tools start selected in every home.
    expect(checkbox("codex").getAttribute("aria-checked")).toBe("true");
    expect(checkbox("wsl-Ubuntu-claude").getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(checkbox("wsl-Ubuntu-codex-pi").getAttribute("aria-checked")).toBe(
      "true",
    );
    const passwordSkill = dialog.querySelector<HTMLButtonElement>(
      "#agent-skill-astrlink-private-input",
    )!;
    await act(async () => passwordSkill.click());
    expect(checkbox("wsl-Ubuntu-codex-pi").getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(checkbox("wsl-Ubuntu-claude").getAttribute("aria-checked")).toBe(
      "true",
    );
    await act(async () => passwordSkill.click());
    // Codex and Pi share a skill directory only within one home.
    expect(dialog.querySelector("#agent-install-wsl-Ubuntu-pi")).toBeNull();
    expect(dialog.querySelector("#agent-install-wsl-Ubuntu-codex")).toBeNull();
    expect(checkbox("pi").getAttribute("aria-checked")).toBe("false");
    // Unchecking Ubuntu's option leaves this computer's Codex selected.
    await act(async () => checkbox("wsl-Ubuntu-codex-pi").click());
    expect(checkbox("wsl-Ubuntu-codex-pi").getAttribute("aria-checked")).toBe(
      "false",
    );
    expect(checkbox("codex").getAttribute("aria-checked")).toBe("true");
    await act(async () => checkbox("wsl-Ubuntu-codex-pi").click());
    expect(checkbox("codex").getAttribute("aria-checked")).toBe("true");
    expect(checkbox("pi").getAttribute("aria-checked")).toBe("false");
    expect(dialog.textContent).toContain(`${wslRoot}\\.agents\\skills`);
    for (const id of ["cursor", "grok", "wsl-Ubuntu-claude"]) {
      await act(async () => checkbox(id).click());
    }
    await act(async () => button("安装到 3 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      [
        { id: "codex", wsl: null },
        { id: "codex", wsl: "Ubuntu" },
        { id: "pi", wsl: "Ubuntu" },
      ],
    );
  });

  it("opens the install dialog with a preselected skill", async () => {
    await act(async () =>
      root.render(
        <QuickSkillInstall
          skill="redaction-placeholders"
          onClose={() => root.render(null)}
          onStatus={vi.fn()}
        />,
      ),
    );
    const dialog = document.querySelector("[role='alertdialog']");
    if (!dialog) throw new Error("dialog did not open");
    expect(dialog.textContent).toContain("安装隐私脱敏 Skill");
    expect(dialog.querySelector("[id^=agent-skill-]")).toBeNull();
    // Every detected tool starts selected, the set-up Codex included.
    await act(async () => button("安装到 3 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["redaction-placeholders"],
      local("cursor", "codex", "grok"),
    );

    expect(document.querySelector("[role='alertdialog']")).toBeNull();
  });

  it("preselects every detected tool when nothing is installed yet", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      tools: status.tools.map((tool) => ({
        ...withSkills(tool, {}),
        cli_access_installed: false,
      })),
    });
    await act(async () =>
      root.render(
        <QuickSkillInstall
          skill="redaction-placeholders"
          onClose={() => root.render(null)}
          onStatus={vi.fn()}
        />,
      ),
    );
    const dialog = document.querySelector("[role='alertdialog']")!;
    await act(async () => button("安装到 3 个 Agent", dialog).click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["redaction-placeholders"],
      local("cursor", "codex", "grok"),
    );
  });

  it("selects every detected tool when the install dialog opens", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue(
      detectedOnly("claude", "codex"),
    );
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 Skill").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    expect(checkbox("claude").getAttribute("aria-checked")).toBe("true");
    expect(checkbox("codex").getAttribute("aria-checked")).toBe("true");
    const confirm = button("安装到 2 个 Agent", dialog);
    expect(confirm.disabled).toBe(false);
    await act(async () => confirm.click());
    expect(bridge.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      SKILL_IDS,
      local("claude", "codex"),
    );
  });

  it("keeps undetected tools collapsed in the tool list and the dialog", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue(
      detectedOnly("claude", "codex"),
    );
    await act(async () => root.render(<AgentDebugSettings />));
    expect(toolRowNames()).toEqual([
      "Claude Code",
      "Codex",
      "未检测到的工具（7）",
    ]);
    const toggle = foldToggle();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    const folded = document.getElementById(
      toggle.getAttribute("aria-controls")!,
    );
    expect(folded?.tagName).toBe("TBODY");
    expect(folded?.children).toHaveLength(0);
    await act(async () => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    // The toggle stays put; the folded tools open below it.
    expect(toolRowNames()).toEqual([
      "Claude Code",
      "Codex",
      "未检测到的工具（7）",
      "Cursor",
      "Grok Build",
      "Pi",
      "DeepSeek Harness",
      "oi",
      "Antigravity",
      "Gemini CLI",
    ]);
    expect(folded?.children).toHaveLength(7);

    await act(async () => button("安装 Skill").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    const undetected = checkbox("cursor").closest("details");
    if (!undetected) throw new Error("undetected tools are not folded");
    expect(dialog.contains(undetected)).toBe(true);
    expect(undetected.hasAttribute("open")).toBe(false);
    expect(undetected.querySelector("summary")?.textContent).toBe(
      "未检测到的工具（7）",
    );
    expect(undetected.textContent).toContain(
      "安装并启动一次对应的 Agent，然后返回「Agent 工具」页，点击「重新检测」。",
    );
    for (const id of ["cursor", "grok", "pi", "dsh", "oi", "agy", "gemini"]) {
      expect(undetected.contains(checkbox(id))).toBe(true);
      expect(checkbox(id).disabled).toBe(true);
    }
    for (const id of ["claude", "codex"]) {
      expect(checkbox(id).closest("details")).toBeNull();
    }
  });

  it("folds every tool and says so when none is detected", async () => {
    bridge.getAgentDebugStatus.mockResolvedValue(detectedOnly());
    await act(async () => root.render(<AgentDebugSettings />));
    expect(toolRowNames()).toEqual(["未检测到的工具（9）"]);
    expect(foldToggle().getAttribute("aria-expanded")).toBe("false");
    expect(container.textContent).toContain(
      "暂未检测到支持的工具。请先安装并启动一次 Cursor、Claude Code、Codex、Grok Build、Pi、DeepSeek Harness、oi、Antigravity或Gemini CLI，再重新检测。",
    );
    expect(button("安装 Skill").disabled).toBe(true);
  });

  it("cancels an empty selection without installing", async () => {
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("安装 / 更新").click());
    const dialog = document.querySelector("[role='alertdialog']")!;
    for (const id of ["cursor", "codex", "grok"]) {
      await act(async () => checkbox(id).click());
    }
    expect(button("安装 Skill", dialog).disabled).toBe(true);
    await act(async () => button("取消", dialog).click());
    expect(bridge.installAgentDebug).not.toHaveBeenCalled();
    expect(document.querySelector("[role='alertdialog']")).toBeNull();
  });

  it("offers a retry after status failure and prevents installing without detected tools", async () => {
    bridge.getAgentDebugStatus.mockRejectedValueOnce(
      new Error("Status unavailable"),
    );
    await act(async () => root.render(<AgentDebugSettings />));
    expect(container.querySelector("[role='alert']")?.textContent).toBe(
      "Status unavailable",
    );
    expect(button("安装 Skill").disabled).toBe(true);
    expect(container.textContent).not.toContain("检查中");
    // Without a status nothing is known to be missing, so nothing folds.
    expect(toolRowNames()).toHaveLength(status.tools.length);
    expect(container.querySelector("tbody button")).toBeNull();
    bridge.getAgentDebugStatus.mockResolvedValue({
      ...status,
      cli_binary: false,
      tools: [],
    });
    await act(async () => button("重新检测").click());
    expect(container.querySelector("[role='alert']")).toBeNull();
    expect(container.textContent).toContain("暂未检测到支持的工具");
    expect(button("安装 Skill").disabled).toBe(true);
  });

  it("copies the diagnostic prompt and keeps uninstall behind confirmation", async () => {
    const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    await act(async () => root.render(<AgentDebugSettings />));
    await act(async () => button("复制示例").click());
    expect(copy).toHaveBeenCalledWith(
      expect.stringContaining("使用 astrlink-debug"),
    );
    expect(button("已复制")).toBeTruthy();
    await act(async () => button("卸载").click());
    expect(bridge.uninstallAgentDebug).not.toHaveBeenCalled();
    const dialog = document.querySelector("[role='alertdialog']")!;
    await act(async () => button("卸载", dialog).click());
    expect(bridge.uninstallAgentDebug).toHaveBeenCalledTimes(1);
    copy.mockRestore();
  });

  it("keeps the common questions behind one collapsed entry", async () => {
    await act(async () => root.render(<AgentDebugSettings />));
    const help = container.querySelectorAll("details");
    expect(help).toHaveLength(1);
    expect(help[0].hasAttribute("open")).toBe(false);
    expect(help[0].querySelector("summary")?.textContent).toBe("常见问题");
    expect(
      [...help[0].querySelectorAll("dt")].map((term) => term.textContent),
    ).toEqual([
      "未检测到或安装不完整？",
      "Agent 连不上 AstrLink？",
      "为什么看不到请求正文？",
    ]);
  });

  function skillCheckbox(id: string): HTMLButtonElement {
    const found = document.querySelector<HTMLButtonElement>(
      `#agent-skill-${id}`,
    );
    if (!found) throw new Error(`Missing skill checkbox: ${id}`);
    return found;
  }

  function checkbox(id: string): HTMLButtonElement {
    const found = document.querySelector<HTMLButtonElement>(
      `#agent-install-${id}`,
    );
    if (!found) throw new Error(`Missing checkbox: ${id}`);
    return found;
  }

  /** The "将写入的位置" preview, which shows only for a complete selection. */
  function pathsPreview(dialog: ParentNode): HTMLDetailsElement | undefined {
    return [...dialog.querySelectorAll("details")].find(
      (details) =>
        details.querySelector("summary")?.textContent === "查看将写入的位置",
    );
  }

  function foldToggle(): HTMLButtonElement {
    const found = container.querySelector<HTMLButtonElement>(
      "tbody button[aria-controls]",
    );
    if (!found) throw new Error("Missing undetected tools toggle");
    return found;
  }

  /** The first cell of each tool table row, the toggle row included. */
  function toolRowNames(): string[] {
    return [...container.querySelectorAll("tbody tr")].map((row) => {
      // Brand marks carry an SVG title; read only the visible name.
      const cell = row.querySelector("td")?.cloneNode(true) as Element;
      cell
        .querySelectorAll("[aria-hidden='true']")
        .forEach((node) => node.remove());
      return cell.textContent ?? "";
    });
  }

  function button(
    text: string,
    scope: ParentNode = container,
  ): HTMLButtonElement {
    const found = [...scope.querySelectorAll("button")].find(
      (item) => item.textContent === text,
    );
    if (!found) throw new Error(`Missing button: ${text}`);
    return found;
  }
});
