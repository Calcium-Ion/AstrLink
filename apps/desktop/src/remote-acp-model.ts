import {
  sharedSkillTools,
  skillClientId,
  requestClient,
} from "./client-catalog";
import type { AgentToolId } from "./agent-install-model";
import type { RequestRecord } from "./request-record-model";
import { parsePolicySummary } from "./request-trajectory-model";
import type { RelayStatus } from "./acp-relay-model";

export interface RemoteWorker {
  id: string;
  name: string;
  online: boolean;
  projects: string[];
  agents: string[];
}
export interface RemoteGrant {
  id: string;
  name: string;
  worker: string;
  agent: string;
  project: string;
  mode: "run" | "stdio";
  review?: boolean;
}
export type AccessAction =
  | { action: "worker"; name: string }
  | ({ action: "grant" } & Omit<RemoteGrant, "id">)
  | { action: "revoke"; id: string };

export type AccessResult = RelayStatus & { secret?: string };
export const skillZip = "/console/v1/skills/redaction-placeholders.zip";
export const validAlias = (id: string) => /^[a-z0-9][a-z0-9_-]{0,63}$/.test(id);

export function skillDirectory(id: AgentToolId) {
  return (sharedSkillTools.includes(id) ? ".agents" : "." + id) + "/skills";
}
export type SkillShell = "posix" | "windows";

// Keep URLs literal even when a proxy serves the UI from an unusual host.
export function shellURL(url: string, shell: SkillShell) {
  return "'" + url.replaceAll("'", shell === "windows" ? "''" : "'\\''") + "'";
}

// No shell script or user credential is downloaded. Refuse to overwrite an
// existing tree, including one managed by the desktop.
export function skillCommand(
  origin: string,
  tool: AgentToolId,
  shell: SkillShell,
) {
  const url = shellURL(new URL(skillZip, origin).href, shell);
  const dir = skillDirectory(tool);
  if (shell === "windows") {
    return [
      "& {",
      '$dir = Join-Path $HOME "' + dir + '"',
      "if (Test-Path (Join-Path $dir 'redaction-placeholders')) { throw 'Skill already installed' }",
      '$zip = Join-Path ([IO.Path]::GetTempPath()) ("skill-" + [guid]::NewGuid() + ".zip")',
      "try {",
      "  Invoke-WebRequest -Uri " + url + " -OutFile $zip -ErrorAction Stop",
      "  Expand-Archive -LiteralPath $zip -DestinationPath $dir -ErrorAction Stop",
      "} finally { Remove-Item -LiteralPath $zip -ErrorAction SilentlyContinue }",
      "}",
    ].join("\n");
  }
  return [
    "(set -eu",
    'dir="$HOME/' + dir + '"',
    '[ ! -e "$dir/redaction-placeholders" ] && [ ! -L "$dir/redaction-placeholders" ] || { echo "Skill already installed"; exit 1; }',
    "zip=$(mktemp)",
    "trap 'rm -f \"$zip\"' EXIT",
    "curl -fsS " + url + ' -o "$zip"',
    'mkdir -p "$dir"',
    'unzip -n "$zip" -d "$dir")',
  ].join("\n");
}

export function skillEvidence(
  records: Pick<RequestRecord, "client_type" | "events" | "started_at">[],
) {
  const observed = new Map<string, { listed: boolean; at: string }>();
  for (const r of records) {
    const client = r.client_type && requestClient(r.client_type);
    if (!client || observed.has(client.id)) continue;
    const decisions = r.events
      .filter((e) => e.kind === "privacy")
      .map((e) => parsePolicySummary(e.summary))
      .filter(
        (policy) => policy?.action === "redact" && policy.replaced !== null,
      );
    if (decisions.length)
      observed.set(client.id, {
        listed: decisions.some((e) => e?.explainedBy === "skill"),
        at: r.started_at,
      });
  }
  return observed;
}

export function remoteCall(g: RemoteGrant) {
  const args = [
    "--remote",
    g.name,
    g.mode,
    g.worker + "/" + g.agent,
    "--project",
    g.project,
  ];
  if (g.mode === "stdio")
    return JSON.stringify({ command: "astrlink-acp", args }, null, 2);
  args.push("--async");
  if (g.review) args.push("--approval", "caller");
  return "astrlink-acp " + args.join(" ") + " -- 'hi'";
}
export function skillEvidenceFor(
  evidence: ReturnType<typeof skillEvidence>,
  tool: AgentToolId,
) {
  return evidence.get(skillClientId(tool));
}
