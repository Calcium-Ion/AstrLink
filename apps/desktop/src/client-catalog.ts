import definitions from "../../../core/clientcatalog/clients.json";
import type { AgentToolID, ClientID } from "./mygo";

const names = new Map(definitions.map((client) => [client.id, client.name]));
export function catalogClientName(id: string) {
  return names.get(id) ?? id;
}

const idsByName = new Map(
  definitions.map((client) => [client.name.toLowerCase(), client.id]),
);
export function catalogClientIdByName(name: string) {
  return idsByName.get(name.toLowerCase());
}

export const acpClientIds = definitions.filter((c) => c.acp).map((c) => c.id);

export const tokenClientIds = definitions
  .filter((c) => c.token)
  .map((c) => c.id);

// The request API keeps its historic type IDs (e.g. claude_code). Map them
// back to the same client that owns the token settings and the brand mark.
const requests = new Map(
  definitions.flatMap(({ id, name, request }) =>
    request
      ? [[request.type, { id, name: request.name ?? name }] as const]
      : [],
  ),
);
export function requestClient(type: string) {
  return requests.get(type);
}

const updates = new Map<
  ClientID,
  {
    order: number;
    label: string;
    guide: string;
    npm?: string;
  }
>();
for (const { id, name, npm, update } of definitions) {
  if (!update) continue;
  updates.set(id as ClientID, {
    order: update.order,
    label: update.name ?? name,
    guide: update.guide,
    npm,
  });
}
export function updateClient(id: ClientID) {
  return updates.get(id)!;
}
export const updateClientIds = [...updates.keys()].sort(
  (a, b) => updateClient(a).order - updateClient(b).order,
);

// Skill receipts use grok and dsh, while the token catalog uses the product
// IDs grok_build and deepseek_harness. Resolve that relationship here.
const hosts = definitions
  .flatMap(({ id, skill }) =>
    skill
      ? [
          {
            client: id,
            tool: skill.id as AgentToolID,
            shared: skill.shared,
            order: skill.order,
          },
        ]
      : [],
  )
  .sort((a, b) => a.order - b.order);
const clientsByTool = new Map(hosts.map(({ tool, client }) => [tool, client]));
export const skillToolIds = hosts.map(({ tool }) => tool);
export const sharedSkillTools = hosts
  .filter(({ shared }) => shared)
  .map(({ tool }) => tool);
export function skillClientId(tool: AgentToolID) {
  return clientsByTool.get(tool) ?? tool;
}

export const sharedSkillNames = sharedSkillTools
  .map((id) => catalogClientName(skillClientId(id)))
  .join(" · ");

export function supportedSkillNames(locale: string) {
  return new Intl.ListFormat(locale, { type: "disjunction" }).format(
    skillToolIds.map((id) => catalogClientName(skillClientId(id))),
  );
}
