import { expect, it } from "vitest";
import definitions from "../../../core/clientcatalog/clients.json";
import { callerId, usersOf } from "./acp-relay-model";
import {
  catalogClientName,
  acpClientIds,
  sharedSkillTools,
  requestClient,
  skillClientId,
  tokenClientIds,
  updateClientIds,
} from "./client-catalog";
import { clientBrandMark } from "./client-setup-clients";
import { clientConfigClients } from "./client-config-model";
import { CLIENT_TYPES } from "./request-record-model";

it("maps every request type to exactly one catalog product without changing the wire IDs", () => {
  const types = definitions.flatMap(({ request }) =>
    request ? [request.type] : [],
  );
  expect(types.sort()).toEqual(
    CLIENT_TYPES.filter((type) => type !== "unknown").sort(),
  );
  expect(requestClient("unknown")).toBeUndefined();
  expect(requestClient("claude_code")?.id).toBe("claude");
  expect(requestClient("gemini_cli")?.id).toBe("gemini");
  expect(requestClient("grok_cli")).toEqual({
    id: skillClientId("grok"),
    name: "Grok CLI",
  });
  expect(requestClient("deepseek_harness")?.id).toBe(skillClientId("dsh"));
  expect(requestClient("copilot")?.name).toBe("GitHub Copilot");
});

it("keeps the same identity across tokens, requests, updates and ACP", () => {
  for (const id of updateClientIds) {
    expect(tokenClientIds).toContain(id);
    expect(callerId({ client: catalogClientName(id) })).toBe(id);
  }
  const pi = skillClientId("pi");
  expect(clientConfigClients).toContain(pi);
  expect(requestClient("pi")?.id).toBe(pi);
  expect(updateClientIds).toEqual(["codex", "claude", "cursor", "pi"]);
  expect(callerId({ client: "CLI" })).toBe("CLI");
  expect(clientBrandMark("constructor")).toBeUndefined();
  expect(clientBrandMark("__proto__")).toBeUndefined();
});

it("identifies oi consistently as a skill host, shared agent and caller", () => {
  const id = skillClientId("oi");
  expect(sharedSkillTools).toContain("oi");
  expect(acpClientIds).toContain(id);
  expect(requestClient("oi")?.id).toBe(id);
  expect(callerId({ client: "OI" })).toBe(id);
  expect(clientBrandMark(id)).toBeDefined();
});

it("uses the reported ID to deduplicate editor names and keeps unknown callers distinct", () => {
  const turns = [
    { agent: "codex", client: "GoLand", clientId: "jetbrains" },
    { agent: "codex", client: "JetBrains" },
    { agent: "codex", client: "unrecognized" },
    { agent: "codex", client: "Pi" },
  ];
  expect(usersOf("codex", [], turns)).toEqual([
    { id: "jetbrains", name: "GoLand" },
    { id: "unrecognized", name: "unrecognized" },
    { id: "pi", name: "Pi" },
  ]);
});
