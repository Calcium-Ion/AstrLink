import type { AgentToolID } from "./native-host/bindings";
import { skillToolIds } from "./client-catalog";
export type AgentToolId = AgentToolID;

/**
 * A skill AstrLink can install. Only `astrlink-debug` drives the AstrLink CLI,
 * so only it brings the CLI, its access rules, and the host guards.
 */
export type AgentSkillId =
  | "astrlink-debug"
  | "astrlink-private-input"
  | "redaction-placeholders"
  | "acp-delegate";

/**
 * How the host is kept away from AstrLink's local files: enforced deny rules
 * (Claude Code), prompt-only global instructions (Codex), or the skill text
 * alone (hosts without a verified mechanism).
 */
export type AgentGuardKind = "deny_rules" | "instructions" | "skill_only";

/**
 * How the host lets agents run the AstrLink CLI without asking each time:
 * allow rules (Claude Code), a rules file that also lifts the sandbox (Codex),
 * a prompt on first use (hosts without a verified mechanism), or nothing at
 * all (hosts that run every command without asking, such as Pi and DeepSeek
 * Harness).
 */
export type AgentCliAccessKind =
  | "allow_rules"
  | "exec_policy"
  | "prompt"
  | "unrestricted";

export type ApprovalPolicy = "ask" | "caller" | "manual";
export const defaultDelegateApproval: ApprovalPolicy = "caller";

export interface SkillUpdate {
  from: string;
  to: string;
  state: "available" | "modified" | "updated";
}

export interface AgentSkillStatus {
  update?: SkillUpdate;
  approval?: ApprovalPolicy;
  pi_extension?: boolean;
  pi_extension_path?: string;
  id: AgentSkillId;
  installed: boolean;
  /** What installing this skill for the tool writes, apart from `shared_paths`. */
  preview_paths: string[];
}

export interface AgentToolStatus {
  id: AgentToolId;
  /** The WSL distribution the tool runs in; `null` for this computer. */
  wsl: string | null;
  detected: boolean;
  skills: AgentSkillStatus[];
  cli_access: AgentCliAccessKind;
  cli_access_installed: boolean;
  guard: AgentGuardKind;
  guard_installed: boolean;
}

export interface AgentInstallStatus {
  cli_binary: boolean;
  /** This computer's supported tools, then the tools found in WSL distributions. */
  tools: AgentToolStatus[];
  shared_paths: string[];
  /** WSL distributions whose tools went unchecked because they were stopped. */
  wsl_unchecked: string[];
}

/** A tool selected for install, on this computer or in a WSL distribution. */
export interface AgentToolTarget {
  approval?: ApprovalPolicy;
  pi_extension?: boolean;
  id: AgentToolId;
  wsl: string | null;
}

export interface InstallSelection {
  skills: AgentSkillId[];
  tools: AgentToolTarget[];
}

export interface AgentInstallReceiptSkill {
  id: AgentSkillId;
  version: string;
}

export interface AgentInstallReceipt {
  version: number;
  skills: AgentInstallReceiptSkill[];
  installed_at_unix: number;
  /** `null` when no selected skill drives the CLI. */
  cli_binary: string | null;
  files: string[];
  /** WSL distributions holding an install. */
  wsl: string[];
}

export const SKILL_IDS: readonly AgentSkillId[] = [
  "astrlink-debug",
  "redaction-placeholders",
  "acp-delegate",
  "astrlink-private-input",
];
const GUARD_KINDS: readonly AgentGuardKind[] = [
  "deny_rules",
  "instructions",
  "skill_only",
];
const CLI_ACCESS_KINDS: readonly AgentCliAccessKind[] = [
  "allow_rules",
  "exec_policy",
  "prompt",
  "unrestricted",
];

function invalid(path: string, detail: string): never {
  throw new Error(`Invalid AstrLink agent-install IPC at ${path}: ${detail}`);
}

function objectAt(value: unknown, path: string): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return invalid(path, "expected an object");
  }
  return value as Record<string, unknown>;
}

function exactKeys(
  value: Record<string, unknown>,
  expected: readonly string[],
  path: string,
): void {
  const keys = new Set(expected);
  for (const key of Object.keys(value)) {
    if (!keys.has(key)) invalid(`${path}.${key}`, "unexpected field");
  }
  for (const key of expected) {
    if (!Object.hasOwn(value, key)) invalid(`${path}.${key}`, "missing field");
  }
}

function boundedString(value: unknown, path: string, max = 4096): string {
  if (typeof value !== "string" || value.length === 0 || value.length > max) {
    return invalid(path, "expected a bounded non-empty string");
  }
  return value;
}

function booleanAt(value: unknown, path: string): boolean {
  if (typeof value !== "boolean") invalid(path, "expected a boolean");
  return value;
}

function skillIdAt(value: unknown, path: string): AgentSkillId {
  if (value === "api-authorization") return "astrlink-private-input";
  if (!SKILL_IDS.includes(value as AgentSkillId))
    invalid(path, "unknown skill");
  return value as AgentSkillId;
}

function parseSkillUpdate(value: unknown, path: string): SkillUpdate {
  const root = objectAt(value, path);
  exactKeys(root, ["from", "to", "state"], path);
  const { state } = root;
  if (state !== "available" && state !== "modified" && state !== "updated")
    return invalid(path + ".state", "unknown skill update state");
  return {
    from: boundedString(root.from, path + ".from", 64),
    to: boundedString(root.to, path + ".to", 64),
    state,
  };
}

function parseSkill(value: unknown, path: string): AgentSkillStatus {
  const { update, approval, pi_extension, pi_extension_path, ...root } =
    objectAt(value, path);
  exactKeys(root, ["id", "installed", "preview_paths"], path);
  if (
    approval !== undefined &&
    approval !== "manual" &&
    approval !== "caller" &&
    approval !== "ask"
  )
    invalid(path + ".approval", "unknown approval policy");
  return {
    ...(update === undefined
      ? {}
      : { update: parseSkillUpdate(update, path + ".update") }),
    ...(approval === undefined ? {} : { approval }),
    ...(pi_extension === undefined
      ? {}
      : { pi_extension: booleanAt(pi_extension, path + ".pi_extension") }),
    ...(pi_extension_path === undefined
      ? {}
      : {
          pi_extension_path: boundedString(
            pi_extension_path,
            path + ".pi_extension_path",
            8192,
          ),
        }),
    id: skillIdAt(root.id, `${path}.id`),
    installed: booleanAt(root.installed, `${path}.installed`),
    preview_paths: parsePaths(root.preview_paths, `${path}.preview_paths`),
  };
}

function parseTool(value: unknown, path: string): AgentToolStatus {
  const root = objectAt(value, path);
  exactKeys(
    root,
    [
      "id",
      "wsl",
      "detected",
      "skills",
      "cli_access",
      "cli_access_installed",
      "guard",
      "guard_installed",
    ],
    path,
  );
  if (!Array.isArray(root.skills))
    invalid(`${path}.skills`, "expected an array");
  if (!skillToolIds.includes(root.id as AgentToolId)) {
    invalid(`${path}.id`, "unknown tool");
  }
  if (!CLI_ACCESS_KINDS.includes(root.cli_access as AgentCliAccessKind)) {
    invalid(`${path}.cli_access`, "unknown CLI access kind");
  }
  if (!GUARD_KINDS.includes(root.guard as AgentGuardKind)) {
    invalid(`${path}.guard`, "unknown guard kind");
  }
  return {
    id: root.id as AgentToolId,
    wsl: root.wsl === null ? null : boundedString(root.wsl, `${path}.wsl`, 255),
    detected: booleanAt(root.detected, `${path}.detected`),
    skills: root.skills.map((skill, index) =>
      parseSkill(skill, `${path}.skills[${index}]`),
    ),
    cli_access: root.cli_access as AgentCliAccessKind,
    cli_access_installed: booleanAt(
      root.cli_access_installed,
      `${path}.cli_access_installed`,
    ),
    guard: root.guard as AgentGuardKind,
    guard_installed: booleanAt(root.guard_installed, `${path}.guard_installed`),
  };
}

function parseNames(value: unknown, path: string): string[] {
  if (!Array.isArray(value)) invalid(path, "expected an array");
  return value.map((item, index) =>
    boundedString(item, `${path}[${index}]`, 255),
  );
}

function parsePaths(value: unknown, path: string): string[] {
  if (!Array.isArray(value)) invalid(path, "expected an array");
  return value.map((item, index) =>
    boundedString(item, `${path}[${index}]`, 8192),
  );
}

export function parseAgentInstallStatus(value: unknown): AgentInstallStatus {
  const root = objectAt(value, "$");
  exactKeys(
    root,
    ["cli_binary", "tools", "shared_paths", "wsl_unchecked"],
    "$",
  );
  if (!Array.isArray(root.tools)) invalid("$.tools", "expected an array");
  return {
    cli_binary: booleanAt(root.cli_binary, "$.cli_binary"),
    tools: root.tools.map((tool, index) =>
      parseTool(tool, `$.tools[${index}]`),
    ),
    shared_paths: parsePaths(root.shared_paths, "$.shared_paths"),
    wsl_unchecked: parseNames(root.wsl_unchecked, "$.wsl_unchecked"),
  };
}

export function parseAgentInstallReceipt(value: unknown): AgentInstallReceipt {
  const root = objectAt(value, "$");
  exactKeys(
    root,
    ["version", "skills", "installed_at_unix", "cli_binary", "files", "wsl"],
    "$",
  );
  if (!Array.isArray(root.skills)) invalid("$.skills", "expected an array");
  if (!Array.isArray(root.files)) invalid("$.files", "expected an array");
  if (typeof root.version !== "number" || !Number.isInteger(root.version)) {
    invalid("$.version", "expected an integer");
  }
  if (
    typeof root.installed_at_unix !== "number" ||
    !Number.isFinite(root.installed_at_unix)
  ) {
    invalid("$.installed_at_unix", "expected a number");
  }
  return {
    version: root.version,
    skills: root.skills.map((value, index) => {
      const path = `$.skills[${index}]`;
      const skill = objectAt(value, path);
      exactKeys(skill, ["id", "version"], path);
      return {
        id: skillIdAt(skill.id, `${path}.id`),
        version: boundedString(skill.version, `${path}.version`),
      };
    }),
    installed_at_unix: root.installed_at_unix,
    cli_binary:
      root.cli_binary === null
        ? null
        : boundedString(root.cli_binary, "$.cli_binary", 8192),
    files: root.files.map((path, index) =>
      boundedString(path, `$.files[${index}]`, 8192),
    ),
    wsl: parseNames(root.wsl, "$.wsl"),
  };
}

export function toolLabelKey(id: AgentToolId): AgentToolId {
  return id;
}

/** Identifies a tool by where it runs: this computer or a WSL distribution. */
type ToolKey = string;

export function toolKey(tool: AgentToolTarget): ToolKey {
  return `${tool.wsl ?? ""}/${tool.id}`;
}

/** This computer's tools always show; a WSL distribution lists what it has. */
export function toolRows(status: AgentInstallStatus | null): AgentToolTarget[] {
  return [
    ...skillToolIds.map((id) => ({ id, wsl: null })),
    ...(status?.tools
      .filter((tool) => tool.wsl !== null)
      .map(({ id, wsl }) => ({ id, wsl })) ?? []),
  ];
}

export function skillInstalled(
  tool: AgentToolStatus | undefined,
  id: AgentSkillId,
): boolean {
  return Boolean(
    tool?.skills.some((skill) => skill.id === id && skill.installed),
  );
}

export function anySkillInstalled(tool: AgentToolStatus | undefined): boolean {
  return Boolean(tool?.skills.some((skill) => skill.installed));
}

type DebugPart = "cliBinary" | "cliAccess" | "guard" | "instructions";

// Other skills work independently of the debugging CLI and its host rules.
export function missingDebugParts(
  tool: AgentToolStatus,
  cliBinary: boolean,
): DebugPart[] {
  if (!skillInstalled(tool, "astrlink-debug")) return [];
  const missing: DebugPart[] = [];
  if (!cliBinary) missing.push("cliBinary");
  if (
    (tool.cli_access === "allow_rules" || tool.cli_access === "exec_policy") &&
    !tool.cli_access_installed
  )
    missing.push("cliAccess");
  if (tool.guard !== "skill_only" && !tool.guard_installed)
    missing.push(tool.guard === "instructions" ? "instructions" : "guard");
  return missing;
}

export function toolInstallation(tool: AgentToolStatus, cliBinary: boolean) {
  const installed = SKILL_IDS.filter((id) => skillInstalled(tool, id));
  const missing = missingDebugParts(tool, cliBinary);
  return {
    installed,
    missing,
    complete: installed.length === SKILL_IDS.length && missing.length === 0,
  };
}

export function allSkillsInstalled(status: AgentInstallStatus): boolean {
  const detected = status.tools.filter((tool) => tool.detected);
  return (
    detected.length > 0 &&
    detected.every((tool) => toolInstallation(tool, status.cli_binary).complete)
  );
}
