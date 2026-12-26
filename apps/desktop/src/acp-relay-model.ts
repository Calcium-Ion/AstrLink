import type { RemoteGrant, RemoteWorker } from "./remote-acp-model";
import { catalogClientIdByName, catalogClientName } from "./client-catalog";

export interface RoleSettings {
  model: string;
  effort: string;
  mode: string;
}
export interface RelayRole extends RoleSettings {
  members?: string[];
  id: string;
  name: string;
  executor: string;
  whenToUse: string;
  instructions: string;
  enabled: boolean;
  approval: "manual" | "caller" | "auto";
  allowTuning: boolean;
  revision: string;
  available?: boolean;
}
export interface RelaySelectOption {
  value: string;
  name?: string;
  description?: string;
}
export interface RelayOptions {
  requestedModel?: string;
  current: RoleSettings;
  models: string[];
  efforts: string[];
  modes: string[];
  modelOptions?: RelaySelectOption[];
  effortOptions?: RelaySelectOption[];
  modeOptions?: RelaySelectOption[];
}
export interface RoleRun {
  groupId?: string;
  groupName?: string;
  groupRunId?: string;
  members?: Pick<RelayRole, "id" | "name" | "revision">[];
  candidates?: Pick<RelayRole, "id" | "name" | "revision">[];
  approval?: "manual" | "caller" | "auto";
  id: string;
  name: string;
  revision: string;
  executor: string;
  selection: "named" | "auto";
  reason?: string;
  configured: RoleSettings;
  requested: RoleSettings;
  reported: RoleSettings;
  state: "starting" | "verified" | "blocked";
  error?: string;
}
export interface ConfigChange {
  changeId: string;
  resource: "role" | "access";
  operation: string;
  target: string;
  client: string;
  status:
    | "pending_approval"
    | "applying"
    | "applied"
    | "rejected"
    | "failed"
    | "conflict";
  created: string;
  revision?: string;
  needsApproval: boolean;
  autoApproval?: boolean;
  before?: Record<string, unknown>;
  after?: Record<string, unknown>;
  affected?: string[];
  activeTasks?: number;
  error?: string;
}
interface RelayProbe {
  state: "preparing" | "checking" | "ok" | "failed" | "prepareFailed";
  detail?: string;
  model?: string;
}

export interface RelayRoute {
  projects?: string[];
  managed?: boolean;
  clientId?: string;
  id: string;
  name: string;
  command: string;
  args: string[];
  path: string;
  envKeys: string[];
  enabled: boolean;
  available: boolean;
  revision: string;
  probe?: RelayProbe;
  optionProbe?: RelayProbe;
}

export interface RouteDraft {
  clientId?: string;
  id: string;
  name: string;
  command: string;
  args: string[];
  env?: Record<string, string | null>;
}

export interface RelayPermission {
  id: string;
  title: string;
  caller?: boolean;
  options: { optionId: string; name: string; kind: string }[];
}

/** A tool call the agent reported while working on a turn. */
export interface RelayStep {
  id: string;
  title: string;
  kind?: string;
  status: "pending" | "in_progress" | "completed" | "failed";
  time: string;
}

export interface RelayTurn {
  role?: RoleRun;
  id: string;
  agent: string;
  agentName: string;
  client: string;
  clientId?: string;
  worker?: string;
  device?: string;
  directory: string;
  task: string;
  state: "running" | "completed" | "failed" | "permission" | "cancelled";
  started: string;
  ended?: string;
  steps: RelayStep[];
  permission?: RelayPermission;
}

export interface RelayCandidate extends RelayRoute {
  clientCommand: string;
  clientPath: string;
  needsAdapter?: boolean;
  requiresClient?: boolean;
}

export function candidateStatus(c: RelayCandidate) {
  if (c.available) return c.needsAdapter ? "autoPrepare" : "ready";
  if (c.path && c.requiresClient && !c.clientPath) return "missingClient";
  if (c.clientPath) return "missingLauncher";
  return "notInstalled";
}

export interface RelayStatus {
  roles?: RelayRole[];
  roleEditUnlockedUntil?: string;
  changes?: ConfigChange[];
  sessionOptions?: Record<string, RelayOptions>;
  instance: "dev" | "default" | "server";
  workers?: RemoteWorker[];
  grants?: RemoteGrant[];
  agents: RelayRoute[];
  candidates: RelayCandidate[];
  /** The poll contains recent calls plus every live call, including approvals. */
  turns: RelayTurn[];
  activity?: { total: number; failed: number; pageSize: number };
}

export interface RelayCallDetail extends RelayTurn {
  taskAttachments?: unknown[];
  replyAttachments?: unknown[];
  reply: string;
  updates?: Record<string, unknown[]>;
}

export interface RelayHistoryPage {
  turns: RelayTurn[];
  more: boolean;
}

export function pendingChanges(status: RelayStatus | null) {
  return status?.changes?.filter((c) => c.status === "pending_approval") ?? [];
}
export function relayPendingCount(status: RelayStatus) {
  return (
    pendingPermissions(status.turns).length + pendingChanges(status).length
  );
}
export type RelayAction =
  | {
      action: "saveRole" | "deleteRole";
      role: Omit<RelayRole, "available">;
      revision: string;
    }
  | { action: "probeOptions"; agent: string; model: string; force?: boolean }
  | { action: "approveChange" | "rejectChange"; changeId: string }
  | { action: "unlockRoleEdits" }
  | { action: "lockRoleEdits" }
  | { action: "approveAllChanges"; changeIds: string[] }
  | { action: "clearHistory" }
  | { action: "addLocal"; agent: string }
  | { action: "rescan" }
  | {
      action: "add" | "update";
      agent: string;
      route: RouteDraft;
      enabled: boolean;
      revision?: string;
    }
  | { action: "enable"; agent: string; enabled: boolean; revision: string }
  | { action: "remove"; agent: string; revision: string }
  | { action: "probe"; agent: string }
  | { action: "permission"; turn: string; permission: string; option: string }
  | { action: "cancel"; turn: string };

/** Editors whose agent_servers settings AstrLink writes. */
export type RelayEditorID = "zed" | "jetbrains";

export interface RelayEditorStatus {
  editor: RelayEditorID;
  path: string;
  detected: boolean;
  /** Why the settings file cannot be edited. */
  invalid?: string;
  /** Entries that start this instance's routes; stale ones need rewriting. */
  entries: { name: string; route: string; stale: boolean }[];
}

/** An agent_servers entry as a write would leave it. */
export interface RelayEditorLine {
  kind: "context" | "keep" | "update" | "add" | "remove";
  name: string;
  route?: string;
}

export interface RelayEditorChange {
  path: string;
  /** What added and updated entries start. */
  launcher: RelayLauncher;
  lines: RelayEditorLine[];
  changed: boolean;
  backup?: string;
}

/** Another ACP client starts a local route or single role over stdio. */
export interface RelayLauncher {
  path: string;
  instance: string;
}

export const stdioClients = ["lody", "t3_code", "paseo"] as const;
export const setupClients = [...stdioClients, "generic"] as const;
export type StdioPreset = (typeof setupClients)[number];

export function mcpServerName(launcher: RelayLauncher) {
  return launcher.instance === "dev" ? "acp-link-dev" : "acp-link";
}

/** MCP clients spawn the launcher directly. Keep every argument literal. */
export function mcpPreset(
  launcher: RelayLauncher,
  host: StdioPreset,
  role: string,
  directory: string,
) {
  const name = mcpServerName(launcher);
  const args = ["--instance", launcher.instance, "mcp"];
  if (role) args.push("--role", role);
  if (directory) args.push("--cwd", directory);
  const server = {
    ...(host === "paseo" ? { type: "stdio" } : {}),
    command: launcher.path,
    args,
  };
  const json = JSON.stringify({ mcpServers: { [name]: server } }, null, 2);
  return { name, args, json };
}

export const editorNames: Record<RelayEditorID, string> = {
  zed: catalogClientName("zed"),
  jetbrains: catalogClientName("jetbrains"),
};

export function launcherSuffix(instance: string) {
  return instance === "default" ? " · AstrLink" : " · AstrLink Dev";
}

export interface LauncherTarget {
  id: string;
  name: string;
  role?: boolean;
}

export function launcherArgs(
  launcher: RelayLauncher,
  target: Pick<LauncherTarget, "id" | "role">,
) {
  return [
    "--instance",
    launcher.instance,
    "stdio",
    ...(target.role ? ["--role"] : []),
    target.id,
  ];
}

/** Lody parses a quoted command line directly into argv. */
export function launcherCommand(
  launcher: RelayLauncher,
  target: LauncherTarget,
) {
  return [launcher.path, ...launcherArgs(launcher, target)]
    .map(shellQuote)
    .join(" ");
}

/** Paseo allows lowercase letters, digits and hyphens. Escape both separators
 * so team_code and team-code can coexist. Keep the route argument literal. */
export function paseoSnippet(launcher: RelayLauncher, target: LauncherTarget) {
  const prefix = launcher.instance === "default" ? "astrlink" : "dev-astrlink";
  const key = target.id.replaceAll("-", "--").replaceAll("_", "-u-");
  const id = target.role ? `${prefix}-role-${key}` : `${prefix}-${key}`;
  const provider = {
    extends: "acp",
    label: (target.name || target.id) + launcherSuffix(launcher.instance),
    command: [launcher.path, ...launcherArgs(launcher, target)],
  };
  return JSON.stringify({ agents: { providers: { [id]: provider } } }, null, 2);
}

/** The agent_servers JSON a user pastes into an editor by hand. */
export function editorSnippet(
  editor: RelayEditorID | null,
  launcher: RelayLauncher,
  routes: LauncherTarget[],
  suffix: string,
) {
  const servers: Record<string, object> = {};
  for (const route of routes) {
    servers[`${route.name || route.id}${suffix}`] = {
      ...(editor === "zed" ? { type: "custom" } : {}),
      command: launcher.path,
      args: launcherArgs(launcher, route),
    };
  }
  return JSON.stringify({ agent_servers: servers }, null, 2);
}

/** Quote one argument for a POSIX shell when it needs it. */
export function shellQuote(value: string) {
  return /^[\w@%+=:,./-]+$/.test(value)
    ? value
    : `'${value.replaceAll("'", `'\\''`)}'`;
}

/** Permission requests only AstrLink can answer; editors answer their own. */
export function pendingPermissions(turns: RelayTurn[]) {
  return turns.filter(
    (turn) => turn.state === "permission" && turn.permission?.options.length,
  );
}

export function isActive(turn: RelayTurn) {
  return turn.state === "running" || turn.state === "permission";
}

/**
 * One row of the shared agent list: a route, with the local client it was
 * added from, or a detected local client nobody shares yet.
 */
export type AgentRow =
  | { key: string; route: RelayRoute; candidate?: RelayCandidate }
  | { key: string; route?: undefined; candidate: RelayCandidate };

export function agentRows(status: RelayStatus | null) {
  const routes = status?.agents ?? [];
  const candidates = status?.candidates ?? [];
  const added = (c: RelayCandidate) =>
    routes.some((route) => route.managed && route.clientId === c.id);
  const rows: AgentRow[] = routes.map((route) => ({
    key: `route:${route.id}`,
    route,
    candidate: route.managed
      ? candidates.find((c) => c.id === route.clientId)
      : undefined,
  }));
  const detected = candidates
    .filter((c) => !added(c) && (c.path || c.clientPath))
    .sort((a, b) => Number(b.available) - Number(a.available));
  rows.push(...detected.map((candidate) => ({ key: candidate.id, candidate })));
  const missing = candidates.filter(
    (c) => !added(c) && !c.path && !c.clientPath,
  );
  return { rows, missing };
}

export function sharedRoutes(status: RelayStatus | null) {
  return (status?.agents ?? []).filter((route) => route.enabled);
}

// Older relays only supplied a name. Leave unrecognized clients unchanged.
export function callerId(turn: Pick<RelayTurn, "client" | "clientId">) {
  return turn.clientId ?? catalogClientIdByName(turn.client) ?? turn.client;
}

export interface RelayCaller {
  id: string;
  name: string;
}

/** Who starts route: editors whose settings hold it, then recent callers. */
export function usersOf(
  route: string,
  editors: RelayEditorStatus[],
  turns: Pick<RelayTurn, "client" | "clientId" | "agent">[],
) {
  const users: RelayCaller[] = editors
    .filter((status) => status.entries.some((entry) => entry.route === route))
    .map(({ editor }) => ({ id: editor, name: editorNames[editor] }));
  for (const turn of turns) {
    if (turn.agent !== route || !turn.client) continue;
    const id = callerId(turn);
    if (!users.some((user) => user.id === id))
      users.push({ id, name: turn.client });
  }
  return users;
}

export function directoryName(directory: string) {
  return directory.split(/[\\/]/).filter(Boolean).pop() ?? directory;
}

/** Elapsed seconds between two instants, or until now. */
export function elapsedSeconds(from: string, to?: string, now = Date.now()) {
  const end = to ? Date.parse(to) : now;
  return Math.max(0, Math.round((end - Date.parse(from)) / 1000));
}
