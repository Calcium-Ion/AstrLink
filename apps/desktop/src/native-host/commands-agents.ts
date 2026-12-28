import {
  AgentTools,
  CredentialBroker,
  type BrokerAnswer,
  LocalClients,
  LocalImport,
  ProviderImport,
  Terminal,
  type AgentSkillID,
  type ClientTarget,
  type ConnectionRequest,
  type EditorID,
  type ServiceTerminalRequest,
} from "./bindings";
import type { AgentToolTarget } from "../agent-install-model";
import type { CommandTable } from "./types";

// Commands bound in commands_agents.go: agent tool installs, link and local
// provider imports, local client updates and service terminals. Optional
// arguments the frontend leaves out arrive as null.
export const agentsCommands = {
  credential_broker_revoke: (a: { id: string }) =>
    CredentialBroker.revoke(a.id),
  credential_broker_state: () => CredentialBroker.state(),
  credential_broker_pending: () => CredentialBroker.pending(),
  credential_broker_choices: (a: { id: string }) =>
    CredentialBroker.choices(a.id),
  credential_broker_open_manager: (a: { id: string; name: string }) =>
    CredentialBroker.openManager(a.id, a.name),
  credential_broker_decide: (a: { id: string; answer: BrokerAnswer }) =>
    CredentialBroker.decide(a.id, a.answer),

  agent_debug_status: () => AgentTools.agentDebugStatus(),
  pick_relay_executable: () => AgentTools.pickRelayExecutable(),
  acp_relay_status: () => AgentTools.relayStatus(),
  acp_relay_client: (a: { request: ConnectionRequest }) =>
    AgentTools.relayClient(a.request),
  acp_relay_detail: (a: { turn: string }) => AgentTools.relayDetail(a.turn),
  acp_relay_history: (a: { filter: string; before: string }) =>
    AgentTools.relayHistory(a.filter, a.before),
  acp_relay_action: (a: { action: unknown }) =>
    AgentTools.relayAction(a.action),
  acp_relay_launcher: () => AgentTools.relayLauncher(),
  acp_relay_editors: () => AgentTools.relayEditors(),
  apply_acp_relay_editor: (a: {
    editor: EditorID;
    routes: string[];
    write: boolean;
  }) => AgentTools.applyRelayEditor(a.editor, a.routes, a.write),
  install_agent_debug: (a: {
    skillIds: AgentSkillID[];
    tools: AgentToolTarget[];
  }) =>
    AgentTools.installAgentDebug(
      a.skillIds,
      // The desktop user's home is a target without a distribution.
      a.tools.map(({ wsl, ...target }) =>
        wsl === null ? target : { ...target, wsl },
      ),
    ),
  uninstall_agent_debug: () => AgentTools.uninstallAgentDebug(),

  pending_provider_import: () => ProviderImport.pendingProviderImport(),
  dismiss_provider_import: (a: { id: string }) =>
    ProviderImport.dismissProviderImport(a.id),
  confirm_provider_import: (a: { id: string; input: unknown }) =>
    ProviderImport.confirmProviderImport(a.id, a.input),

  local_import_sources: () => LocalImport.localImportSources(),
  read_local_import: (a: { session: string; sources: string[] }) =>
    LocalImport.readLocalImport(a.session, a.sources),
  probe_local_import_models: (a: {
    session: string;
    candidate: string;
    input: unknown;
  }) => LocalImport.probeLocalImportModels(a.session, a.candidate, a.input),
  confirm_local_import: (a: {
    session: string;
    candidate: string;
    input: unknown;
  }) => LocalImport.confirmLocalImport(a.session, a.candidate, a.input),
  dismiss_local_import: (a: { session: string }) =>
    LocalImport.dismissLocalImport(a.session),

  local_client_status: () => LocalClients.localClientStatus(),
  refresh_local_clients: () => LocalClients.refreshLocalClients(),
  update_local_clients: (a: { targets: ClientTarget[] }) =>
    LocalClients.updateLocalClients(a.targets),
  repair_local_clients: (a: { targets: ClientTarget[] }) =>
    LocalClients.repairLocalClients(a.targets),

  list_terminal_apps: () => Terminal.listTerminalApps(),
  pick_terminal_directory: (a: { start?: string | null }) =>
    Terminal.pickTerminalDirectory(a.start ?? null),
  open_service_terminal: (a: { request: ServiceTerminalRequest }) =>
    Terminal.openServiceTerminal(a.request),
} satisfies CommandTable;
