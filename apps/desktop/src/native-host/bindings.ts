// Typed desktop services. The frozen bridge contract checks these wire names.
import type {
  BatchUpdatePlan,
  BatchUpdateResult,
  BatchStrategyWire,
  ConnectRole,
  ConnectRoutePreference,
  ConnectSettingsPatch,
  ConnectSnapshot,
  PairInviteView,
  PairJoinView,
  SyncScope,
  SyncTriggerResult,
} from "../connect-model";
import { call, event, nativeRuntime } from "./runtime";

// The variadic runtime call treats every argument as data. Keep the signal
// separate from the positional arguments sent to Go.
const rpc = {
  async call<T>(method: string, args: unknown[], signal?: AbortSignal) {
    return nativeRuntime().transport.request<T>(method, args, signal);
  },
};

// ---- Types ----

export type ConnectMode = "direct_only" | "relay" | "resume";

export interface BrokerState {
  grants: {
    id: string;
    session: string;
    host: string;
    reuse_path?: string;
    scheme: "bearer" | "basic" | "api-key" | "fields" | "placeholder";
    expires: number;
  }[];
  enabled: boolean;
  pending?: {
    id: string;
    agent?: string;
    kind?: string;
    host: string;
    method?: string;
    scheme: "bearer" | "basic" | "api-key" | "fields" | "placeholder";
    field_count?: number;
    expires: number;
  };
  sources: string[];
  receipts: {
    reused: boolean;
    time: number;
    agent?: string;
    host: string;
    path?: string;
    status: number;
    result: string;
  }[];
}
export const CredentialBroker = {
  openPending(): Promise<void> {
    return call("CredentialBroker.OpenPending");
  },
  revoke(id: string): Promise<void> {
    return call("CredentialBroker.Revoke", id);
  },
  state(): Promise<BrokerState> {
    return call("CredentialBroker.State");
  },
};

export interface ConnectionRequest {
  client: "lody" | "t3_code" | "paseo";
  action: "status" | "connect" | "undo";
  mode: "acp" | "mcp";
  roleId?: string;
  workspace?: string;
  project?: string;
  provider?: "claude" | "codex";
}

export interface ConnectionStatus {
  state:
    | "ready"
    | "connected"
    | "conflict"
    | "invalid"
    | "missing"
    | "missingCLI"
    | "login"
    | "workspace"
    | "catalog"
    | "project"
    | "unsupported"
    | "unavailable";
  roleId?: string;
  workspace?: string;
  workspaces?: { id: string; name: string }[];
  notice?: "restart" | "sync" | "disabled";
}

/** Action is what an item does to its place. */
export type Action = "write" | "remove";

/**
 * AgentCLIAccessKind is how a host lets agents run the AstrLink CLI without
 * asking every time.
 */
export type AgentCLIAccessKind =
  | "allow_rules"
  | "exec_policy"
  | "prompt"
  | "unrestricted";

/**
 * AgentGuardKind is how a host can be kept away from AstrLink's local files.
 * Only Claude Code has an enforced mechanism; the others rely on prompt
 * text.
 */
export type AgentGuardKind = "deny_rules" | "instructions" | "skill_only";

/** AgentInstallStatus is what is installed for every tool. */
export interface AgentInstallStatus {
  cli_binary: boolean;
  tools: AgentToolStatus[];
  shared_paths: string[];
  /**
   * WSLUnchecked names WSL distributions whose tools went unchecked
   * because they were not running; checking never starts one.
   */
  wsl_unchecked: string[];
}

/** AgentSkillID names a skill AstrLink installs. */
export type AgentSkillID =
  | "astrlink-debug"
  | "astrlink-private-input"
  | "redaction-placeholders"
  | "acp-delegate";

/** AgentSkillStatus is one skill for one tool. */
export interface AgentSkillStatus {
  update?: { from: string; to: string; state: string };
  approval?: string;
  pi_extension?: boolean;
  pi_extension_path?: string;
  id: AgentSkillID;
  installed: boolean;
  /**
   * PreviewPaths is what installing this skill for the tool writes, apart
   * from the status-wide shared paths.
   */
  preview_paths: string[];
}

/** AgentToolID names an agent tool skills install into. */
export type AgentToolID =
  | "cursor"
  | "claude"
  | "codex"
  | "grok"
  | "pi"
  | "dsh"
  | "oi"
  | "agy"
  | "gemini";

/**
 * AgentToolStatus is one tool in one home. CLI access and guards come with
 * `astrlink-debug`; a skill-only install leaves them untouched.
 */
export interface AgentToolStatus {
  id: AgentToolID;
  /**
   * WSL is the WSL distribution the tool runs in; nil for the desktop
   * user's.
   */
  wsl: string | null;
  detected: boolean;
  skills: AgentSkillStatus[];
  cli_access: AgentCLIAccessKind;
  cli_access_installed: boolean;
  guard: AgentGuardKind;
  guard_installed: boolean;
}

/**
 * AgentToolTarget is a tool selected for install, in the desktop user's
 * home or in a WSL distribution's.
 */
export interface AgentToolTarget {
  approval?: string;
  pi_extension?: boolean;
  id: AgentToolID;
  wsl?: string;
}

/** AppSnapshot is the app's version with Core's state. */
export interface AppSnapshot {
  app_version: string;
  phase: Phase;
  pid: number | null;
  ready: ReadyEvent | null;
  health: HealthResponse | null;
  version: VersionResponse | null;
  capabilities: CapabilitiesResponse | null;
  last_error: string | null;
  inference_port_fallback: InferencePortFallback | null;
  /**
   * InferenceListenActive is which interfaces the running Core was
   * started to answer; nil while stopped. It differs from the saved
   * preference until the next restart.
   */
  inference_listen_active: InferenceListen | null;
  /**
   * RestartPending reports saved launch settings that differ from the
   * ones the running Core started with; they apply after the next restart.
   */
  restart_pending: boolean;
  recovery_attempt: number;
  recovery_scheduled_in_ms: number | null;
}

/**
 * ApplyItem is one place to write or remove, in the desktop user's home or
 * a WSL one.
 */
export interface ApplyItem {
  client: unknown;
  wsl: string | null;
  /** Target is one of the client's targets; nil for a client without. */
  target: string | null;
  action: Action;
  models: Models | null;
  network_ip?: string;
}

/** AuthorizationStart is a started authorization session. */
export interface AuthorizationStart {
  kind: string;
  session: unknown;
}

/**
 * Candidate is a found provider as the dialog shows it; it never carries a
 * key.
 */
export interface Candidate {
  id: string;
  name: string | null;
  address: string;
  /**
   * Protocols are the formats the tools speak to it, as Core protocol
   * ids.
   */
  protocols: string[];
  models: string[];
  key: unknown;
  sources: SourceRef[];
}

export interface CapabilitiesResponse {
  protocol_contract_version: string;
  protocols: ProtocolDescriptor[];
  plan_types: PlanTypeDescriptor[];
  conversion_engine: ConversionEngineDescriptor;
}

/** CatalogEntry is one client the dialog lists. */
export interface CatalogEntry {
  id: string;
  /** Name is the product name, never translated. */
  name: string;
  kind: Kind;
  /**
   * Targets are the write targets of a client with several; empty for
   * one.
   */
  targets: string[];
  /**
   * Protocols are the gateway protocols the client can be written or
   * filled with, preferred first.
   */
  protocols: string[];
  /**
   * List reports whether the client switches among a written list of
   * models.
   */
  list: boolean;
}

/** ClientCatalog is every client the dialog lists. */
export interface ClientCatalog {
  clients: CatalogEntry[];
}

/** ClientID names a client. */
export type ClientID = "codex" | "claude" | "cursor" | "pi";

/**
 * ClientOverview is client configs across the desktop user's home and WSL
 * homes.
 */
export interface ClientOverview {
  clients: ClientStatus[];
  network_addresses?: { interface: string; ip: string }[];
  /** WSLUnchecked are WSL distributions whose clients were not checked. */
  wsl_unchecked: string[];
  /**
   * WSLLocalhost reports whether WSL clients reach the gateway at
   * `localhost`.
   */
  wsl_localhost: boolean;
  /** Installed are the link clients installed on this computer. */
  installed: string[];
}

/** ClientSnapshot is every client's status, published on each change. */
export interface ClientSnapshot {
  revision: number;
  busy: boolean;
  /** Clients are this computer's, then those found in WSL distributions. */
  clients: ClientupdatesClientStatus[];
  /**
   * WSLUnchecked are distributions left unchecked because they were not
   * running.
   */
  wsl_unchecked: string[];
}

/** ClientStatus is one place's config. */
export interface ClientStatus {
  client: unknown;
  /**
   * WSL is the WSL distribution the client runs in; nil for the desktop
   * user's.
   */
  wsl: string | null;
  /** Target is one of the client's targets; nil for a client without. */
  target: string | null;
  detected: boolean;
  /** Home is the home the paths lie in, for showing them from `~`. */
  home: string;
  /**
   * Dir is the client's config directory, where an install is looked
   * for.
   */
  dir: string;
  paths: string[];
  /** Exists reports whether each of Paths exists now. */
  exists: boolean[];
  state: State;
  token_id: string | null;
  network_ip?: string;
  /** Models are the models a config AstrLink wrote holds now. */
  models: CurrentModels;
  /** Notes are situations the dialog explains for this place, by id. */
  notes: string[];
  /**
   * PasteSinceUnix is, for a written client the token is pasted into,
   * since when a request from it with the token shows the paste worked;
   * PasteInto the names it is pasted under.
   */
  paste_since_unix: number | null;
  paste_into: string[];
}

/**
 * ClientTarget is a client to update, on this computer or in a WSL
 * distribution.
 */
export interface ClientTarget {
  id: ClientID;
  /**
   * WSL is the distribution the client lives in; null for this
   * computer.
   */
  wsl: string | null;
}

/** ClientStatus is what the About page shows for one client. */
export interface ClientupdatesClientStatus {
  id: ClientID;
  /**
   * WSL is the distribution the client lives in; null for this
   * computer.
   */
  wsl: string | null;
  phase: string;
  current_version: string | null;
  latest_version: string | null;
  install_method: string;
  executable: string | null;
  other_installations: string[];
  can_update: boolean;
  checked_at: string | null;
  error_code: string | null;
  error_detail: string | null;
  /**
   * Repair is, for a damaged installation, "restore" to put back the
   * version from before an interrupted update or "reinstall" to install
   * the latest again.
   */
  repair: string | null;
  /** PreviousVersion is the version restore puts back. */
  previous_version: string | null;
  /**
   * KeptPrevious is set after a failed update or repair when the version
   * from before still works.
   */
  kept_previous: boolean;
}

/** CloseBehavior is what closing the main window does. */
export type CloseBehavior = "hide_to_tray" | "quit";

/** CodexModelReasoning contains only the chooser data the webview displays. */
export interface CodexModelReasoning {
  levels: string[];
  default: string | null;
  reasoning: boolean | null;
}

export interface ConversionEdge {
  from: ProtocolID;
  to: ProtocolID;
  quality: ConversionQuality;
  streaming: boolean;
}

export interface ConversionEngineDescriptor {
  name: string;
  version: string | null;
  available: boolean;
  edges: ConversionEdge[];
}

export type ConversionQuality = "good" | "fair" | "discouraged";

/** CoreOp is a gateway control of the popover. */
export type CoreOp = "start" | "stop" | "restart";

export interface CostDigest {
  amount_usd: number;
  unpriced: number;
}

/** CurrentModels are the models a client's config holds now. */
export interface CurrentModels {
  defaultProtocol?: string;
  modelProtocols?: Record<string, string>;
  model?: string;
  haikuModel?: string;
  sonnetModel?: string;
  opusModel?: string;
  fableModel?: string;
  subagentModel?: string;
  claude1m?: boolean;
  reasoningEffort?: string;
  models?: string[];
  contextWindow?: number;
  maxTokens?: number;
}

/**
 * DataBackupFile is a file in the data directory whose name matches
 * *.bak*. Such copies are made by hand, outside AstrLink, and can hold every
 * secret and captured body in plain text. Settings points them out;
 * AstrLink never deletes them.
 */
export interface DataBackupFile {
  name: string;
  size_bytes: number;
  modified_unix: number | null;
}

/** DesktopToyPet is the big pet floating where she was left. */
export interface DesktopToyPet {
  size: ToySize;
  character: PetCharacter;
  /** Grab lets her be picked up and thrown with the mouse. */
  grab: boolean;
  /** ClickThrough lets all mouse input reach the underlying window. */
  click_through: boolean;
  hide_on_fullscreen: boolean;
  /** Reply shows a bubble when a reply is written. */
  reply: boolean;
  /** Failover shows a bubble when a call switches route. */
  failover: boolean;
  /**
   * Rate shows the output tokens per second over her head while a
   * conversation works or tokens still flow.
   */
  rate: boolean;
}

/**
 * DesktopToysPreferences are the desktop toys outside the main window, for
 * now the big pet, saved apart from the general settings.
 */
export interface DesktopToysPreferences {
  level: ToyLevel;
  /** Orb floats each conversation's model beside the pet as a winged orb. */
  orb: boolean;
  /**
   * Status shows what she is doing over her head: the tool, tok/s, a
   * thought cloud, a snore.
   */
  status: boolean;
  /** Milestone has her celebrate the day's token milestones. */
  milestone: boolean;
  /**
   * Switched holds the switches flipped by hand. Earlier builds saved
   * every switch under "on", defaults included, so a saved "on" says
   * nothing about a choice; it is no longer read.
   */
  switched: DesktopToysSwitched;
  pet: DesktopToyPet;
}

/**
 * DesktopToysSwitched are the toy switches flipped by hand. One never
 * flipped is left out and follows its default, so a new default reaches
 * everyone who never chose.
 */
export interface DesktopToysSwitched {
  pet?: boolean;
}

/** DiffLine is one line of a diff. */
export interface DiffLine {
  kind: LineKind;
  text: string;
}

/** Display is what the interface shows amounts in, sent to every window. */
export interface Display {
  /**
   * Code is the currency amounts are shown in; USD until Wanted has a
   * rate.
   */
  code: string;
  symbol: string;
  digits: number;
  /** PerUSD is units of Code per US dollar. */
  per_usd: number;
  /** RateDate is the day the rate was published; nil for USD. */
  rate_date: string | null;
  /** Wanted is the currency the setting resolves to. */
  wanted: string;
  /** System is what the automatic setting resolves to on this system. */
  system: string;
}

/** DownloadSource is where an update downloads from. */
export type DownloadSource = "github" | "download_site";

/** EditorChange is what Apply did, or would do. */
export interface EditorChange {
  path: string;
  /** Launcher is what the added and updated entries start. */
  launcher: StdioLauncher;
  lines: EditorLine[];
  changed: boolean;
  /** Backup is the copy of the replaced file; empty when none was taken. */
  backup?: string;
}

/**
 * EditorEntry is an agent_servers entry that starts a route of this
 * instance.
 */
export interface EditorEntry {
  name: string;
  route: string;
  /**
   * Stale is true when the entry starts a launcher that is not the
   * installed one, so writing again repairs it.
   */
  stale: boolean;
}

/** EditorID is an editor whose agent_servers settings ACP Link writes. */
export type EditorID = "zed" | "jetbrains";

/**
 * EditorLine is an agent_servers entry as a change shows it: "context"
 * for one that is not this instance's, then "keep", "update", "add" or
 * "remove".
 */
export interface EditorLine {
  kind: string;
  name: string;
  route?: string;
}

/** EditorStatus is what an editor's settings hold for this instance. */
export interface EditorStatus {
  editor: EditorID;
  path: string;
  /** Detected is whether the editor is installed for this user. */
  detected: boolean;
  /** Invalid is why the file cannot be edited. */
  invalid?: string;
  entries: EditorEntry[];
}

/** FileChanges is what a write or removal changes in one file. */
export interface FileChanges {
  path: string;
  created: boolean;
  deleted: boolean;
  /** Changes counts the keys whose value changes. */
  changes: number;
  /** Unit is what a change counts: `line` for `.env`, else `key`. */
  unit: string;
  /**
   * Lines show the token as its hint, and other secret values by their
   * ends.
   */
  lines: DiffLine[];
}

export interface HealthResponse {
  status: string;
}

export interface HotkeyPreferences {
  quota_panel: string;
}

export interface HotkeyStatus {
  shortcut: string;
  state: "pending" | "registered" | "taken" | "unsupported";
}

/** InferenceListen is which network interfaces the inference port answers. */
export type InferenceListen = "loopback" | "all_interfaces";

/**
 * InferencePortFallback is the saved inference port Core found occupied and
 * the one it answers on for this run.
 */
export interface InferencePortFallback {
  requested_port: number;
  active_port: number;
}

/**
 * InspectorState is what an inspector window pulls on mount, instead of
 * waiting for the main window to notice it exists.
 */
export interface InspectorState {
  selection: unknown;
  pinned: boolean;
  wide: boolean;
}

/** InstallReceipt is what the latest install wrote. */
export interface InstallReceipt {
  version: number;
  skills: ReceiptSkill[];
  installed_at_unix: number;
  /** CLIBinary is nil when no selected skill drives the CLI. */
  cli_binary: string | null;
  files: string[];
  /**
   * WSL lists the WSL distributions holding an install, so uninstall and
   * startup sync reach them. Only the desktop user's receipt lists them.
   */
  wsl: string[];
}

/** Kind is how AstrLink reaches a client. */
export type Kind = "file" | "paste" | "link" | "guide" | "unsupported";

export interface LastRequest {
  started_at: string;
  model: string | null;
  latency_ms: number | null;
  failed: boolean;
}

/** LineKind is what a diff line is. */
export type LineKind = "context" | "add" | "remove" | "gap";

/**
 * LocalKeyStorage is where Core's local key lives, shown as one status line
 * in Settings.
 */
export type LocalKeyStorage = "keychain" | "file" | "keychain_unavailable";

/** Locale is a language the interface is written in. */
export type Locale = "en" | "zh-CN" | "ja";

/** ModelPhase is how far the newer model release is. */
export type ModelPhase = "available" | "ready";

/** Models is what the dialog writes a client with. */
export interface Models {
  model?: string;
  haikuModel?: string;
  sonnetModel?: string;
  opusModel?: string;
  fableModel?: string;
  /** SubagentModel is Claude Code's only: the model its subagents use. */
  subagentModel?: string;
  claude1m?: boolean;
  /** ReasoningEffort is Codex's only: one of its reasoning efforts. */
  reasoningEffort?: string;
  /**
   * Models are, for clients that switch models, the models the client
   * can switch among.
   */
  models?: string[];
  /**
   * ContextWindow and MaxTokens are Pi's only: the context window and
   * output limit its entry for the default model names.
   */
  contextWindow?: number;
  maxTokens?: number;
  /** DefaultProtocol is the gateway protocol Pi models inherit from their provider. */
  defaultProtocol?: string;
  /** ModelProtocols overrides the default gateway protocol for individual models. */
  modelProtocols?: Record<string, string>;
}

/**
 * ObserverReadLevel is how far an agent-side read reached, as Core
 * classifies it.
 */
export type ObserverReadLevel = "metadata" | "shareable" | "raw";

/** Opened is a new import's session and the sources it may read. */
export interface Opened {
  session: string;
  sources: SourceView[];
}

/**
 * PetCharacter is who the big pet is: one of the drawn girls, or whoever
 * has the most conversations going.
 */
export type PetCharacter =
  | "auto"
  | "claude_code"
  | "codex"
  | "deepseek_harness"
  | "gemini_cli";

/** Phase is where Core is in its lifecycle. */
export type Phase =
  | "stopped"
  | "spawning"
  | "waiting_for_ready"
  | "handshaking"
  | "ready"
  | "stopping"
  | "exited"
  | "error";

export type PlanType = "native" | "delegated" | "relaykit";

export interface PlanTypeDescriptor {
  id: PlanType;
  available_in_alpha: boolean;
  uses_local_conversion: boolean;
}

/** PluginApprovalFinished is what every window hears once the user decided. */
export interface PluginApprovalFinished {
  id: string;
  key: string;
  approved: boolean;
  error?: string;
}

/** PolicyRecord is a privacy policy and the ETag its update must quote. */
export interface PolicyRecord {
  policy: unknown;
  etag: string;
}

/** Preferences are the desktop's saved settings. */
export interface Preferences {
  close_behavior: CloseBehavior;
  autostart: boolean;
  autostart_hidden: boolean;
  core_auto_start: boolean;
  core_auto_recover: boolean;
  use_system_proxy: boolean;
  /**
   * InferencePort of preferences saved without it is the original
   * default.
   */
  inference_port: number;
  /** InferenceListen of preferences saved before it existed is loopback. */
  inference_listen: InferenceListen;
  max_concurrent_inspections: number;
  response_start_timeout_seconds: number;
  /**
   * MaxRequestBodyMiB is the largest inference request body in MiB; zero
   * means unlimited.
   */
  max_request_body_mib: number;
  locale: Locale;
  theme: ThemePreference;
  quota_display_mode: QuotaDisplayMode;
  /**
   * DisplayCurrency is what amounts estimated at official API prices are
   * shown in: auto for the system region's currency, or a currency code.
   */
  display_currency: string;
  tray: TrayPreferences;
  hotkeys: HotkeyPreferences;
  updates: UpdatePreferences;
  /**
   * DesktopToys is saved on its own, like Updates, so the settings page
   * and the toys never overwrite each other's changes.
   */
  desktop_toys: DesktopToysPreferences;
}

/** Preview is what writing or removing one place would change. */
export interface Preview {
  files: FileChanges[];
  /**
   * Replaced counts values AstrLink did not write that the write replaces
   * or removes.
   */
  replaced: number;
  /** Restored counts values a removal puts back. */
  restored: number;
}

/**
 * PrivacyDigest is what the privacy policy did to today's calls. Values and
 * placeholders never reach the host; these are counts only.
 */
export interface PrivacyDigest {
  /**
   * Enabled is the policy switch right now; nil when it could not be
   * read.
   */
  enabled: boolean | null;
  /** Checked counts the calls the policy finished checking. */
  checked: number;
  redacted: number;
  warned: number;
  blocked: number;
  /**
   * Unchecked counts calls that went upstream unchecked because the check
   * failed.
   */
  unchecked: number;
  replaced: number;
  restored: number;
  unrestored: number;
  /** Kinds found, the most frequent first. */
  kinds: PrivacyKindCount[];
}

export interface PrivacyKindCount {
  kind: string;
  count: number;
}

/** PrivacyModelUpdate is a newer release of the model the policy runs. */
export interface PrivacyModelUpdate {
  catalog_id: string;
  name: string;
  version: string;
  phase: ModelPhase;
}

/**
 * ProofArg is the proof the dialog collected: a password, or a request for
 * Touch ID, so no key passes the webview.
 */
export interface ProofArg {
  kind: string;
  password?: string;
}

/** ProofOutcome is what a proof-carrying call ended in. */
export interface ProofOutcome {
  outcome: string;
  /** Grant is the decided grant of OutcomeDecided. */
  grant?: unknown;
  /** Status is the new raw sealing state of OutcomeSealing. */
  status?: unknown;
  /**
   * RetryAfterSeconds is how long OutcomeBackoff waits. It is omitzero:
   * the IPC encodes with encoding/json/v2, whose omitempty keeps zeros.
   */
  retry_after_seconds?: number;
}

export interface ProtocolDescriptor {
  id: ProtocolID;
  phase: ProtocolPhase;
  primary: boolean;
  streaming: boolean;
}

/**
 * ProtocolID is the stable identifier persisted by AstrLink and exposed by the
 * control API. It deliberately does not reuse new-api or RelayKit identifiers.
 */
export type ProtocolID =
  | "plugin.native"
  | "openai.responses"
  | "openai.responses.compact"
  | "anthropic.messages"
  | "google.generate_content"
  | "openai.chat"
  | "openai.completions"
  | "openai.models"
  | "google.models"
  | "openai.embeddings"
  | "google.embeddings"
  | "rerank"
  | "openai.realtime"
  | "openai.images"
  | "openai.audio"
  | "openai.videos"
  | "openai.search";

export type ProtocolPhase = "alpha" | "post_alpha";

/** ProxyCheck is how a client reaches the gateway. */
export interface ProxyCheck {
  /**
   * Client is the route to the address AstrLink writes into client
   * configs.
   */
  client: Route;
  /**
   * Numeric is the route to `http://127.0.0.1:<port>` while the client
   * address is localhost, for configs written by hand or by other tools
   * before the switch.
   */
  numeric: Route | null;
}

/** QuotaDisplayMode is whether quotas show what remains or what is used. */
export type QuotaDisplayMode = "remaining" | "used";

/**
 * RawKeyEvent is the latest raw password or key change this Core recorded,
 * whoever made it.
 */
export interface RawKeyEvent {
  kind: RawKeyEventKind;
  /**
   * At is Core's RFC 3339 timestamp, rendered by the popover in local
   * time.
   */
  at: string;
}

/**
 * RawKeyEventKind is a raw password or key change, as Core's observer log
 * names it.
 */
export type RawKeyEventKind =
  | "raw_password_set"
  | "raw_password_changed"
  | "raw_key_reset";

/** ReadResult is what a read offers and what it skipped. */
export interface ReadResult {
  candidates: Candidate[];
  skipped: Skipped[];
}

/**
 * ReadyEvent is the single machine-readable line emitted to stdout after both
 * listeners are bound. Operational logs belong on stderr.
 */
export interface ReadyEvent {
  event: string;
  core_version: string;
  control_api_version: string;
  protocol_contract_version: string;
  inference_url: string;
  /**
   * ClientInferenceURL is the address written into client configs. It is
   * http://localhost:<port> only while the core also serves [::1]:<port>,
   * because system-proxy bypass rules match `localhost` far more reliably
   * than 127.0.0.1; otherwise it equals InferenceURL.
   */
  client_inference_url: string;
  control_url: string;
}

/** ReceiptSkill is one skill an install wrote. */
export interface ReceiptSkill {
  id: AgentSkillID;
  version: string;
}

/** ReleaseInfo describes one version included in an update. */
export interface ReleaseInfo {
  version: string;
  notes: string;
  published_at: string | null;
  url: string;
}

/**
 * Route is how a system-proxy-aware client reaches one gateway address:
 * "direct" when the system proxy does not apply, "proxied" when requests
 * pass through Proxy and still reach the gateway, "blocked" when they pass
 * through it and never do.
 */
export interface Route {
  route: string;
  proxy?: string;
}

/** ServiceOrder is the order services are tried in. */
export interface ServiceOrder {
  service_ids: string[];
  etag: string;
}

/** ServicePage is every API provider, read page by page. */
export interface ServicePage {
  items: unknown[];
  next_cursor: string | null;
}

/** ServiceRecord is a service and the ETag its update must quote. */
export interface ServiceRecord {
  service: unknown;
  etag: string;
}

/** ServiceTerminalRequest is the terminal the service page asks for. */
export interface ServiceTerminalRequest {
  service_id: string;
  service_name: string;
  client: TerminalClient;
  directory: string;
  model: string | null;
  terminal: TerminalApp;
  inference_url: string;
}

/**
 * SettingsSnapshot is what the settings page shows: the preferences, the
 * login item as the system reports it, the data backups and where Core's
 * local key lives.
 */
export interface SettingsSnapshot {
  values: Preferences;
  quota_panel_hotkey?: HotkeyStatus;
  load_warning: string | null;
  autostart_actual: boolean | null;
  autostart_error: string | null;
  data_backups: DataBackupFile[];
  /** LocalKeyStorage is nil before the first Core start. */
  local_key_storage: LocalKeyStorage | null;
}

export interface Share {
  name: string;
  percent: number;
}

/** SkipReason is why a read does not offer something it found. */
export type SkipReason =
  | "chatgpt_login"
  | "astrlink"
  | "missing"
  | "unreadable"
  | "invalid"
  | "invalid_address"
  | "unsupported"
  | "sign_in";

/** Skipped is something a read found but does not offer, and why. */
export interface Skipped {
  reason: SkipReason;
  tool: Tool;
  wsl: string | null;
  name: string | null;
  path: string | null;
  detail: string | null;
}

/** SnippetFile is one file of a manual setup. */
export interface SnippetFile {
  /** Path is where the file goes, from the home. */
  path: string;
  contents: string;
}

/** SourceRef is the tool and home an entry was read from. */
export interface SourceRef {
  tool: Tool;
  wsl: string | null;
}

/** SourceView is one tool in one home, as the consent step lists it. */
export interface SourceView {
  id: string;
  tool: Tool;
  /** WSL names the WSL distribution, null for the desktop user's home. */
  wsl: string | null;
  /** Paths are the files a read opens, with the home shown as `~`. */
  paths: string[];
}

/** State is a place's config as the dialog shows it. */
export type State =
  | "not_configured"
  | "configured"
  | "outdated"
  | "elsewhere"
  | "modified"
  | "invalid"
  | "manual";

/**
 * StdioLauncher is how an entry starts its route: the installed launcher
 * and the desktop instance ("default" or "dev") it reaches.
 */
export interface StdioLauncher {
  path: string;
  instance: string;
}

export interface SubscriptionDigest {
  name: string;
  /** Kind is one of subscriptionKinds; the panel draws its logo. */
  kind: string;
  windows: WindowDigest[];
}

/** TerminalApp is a terminal app a session can open in. */
export type TerminalApp =
  | "terminal"
  | "iterm2"
  | "warp"
  | "ghostty"
  | "wezterm"
  | "kitty"
  | "alacritty"
  | "gnome_terminal"
  | "konsole"
  | "xfce4_terminal"
  | "x_terminal_emulator"
  | "windows_terminal"
  | "powershell";

/** TerminalChoice is a terminal app the dialog offers. */
export interface TerminalChoice {
  id: TerminalApp;
  name: string;
}

/** TerminalClient is the client a terminal session starts. */
export type TerminalClient = "claude" | "codex";

/** ThemePreference is the theme the user chose. */
export type ThemePreference = "system" | "light" | "dark";

/** Tool is an agent tool whose config files the import reads. */
export type Tool = "claude" | "codex" | "pi";

/** ToyLevel is how much the desktop pet moves. */
export type ToyLevel = "calm" | "normal" | "lively";

/** ToySize is how big the pet draws. */
export type ToySize = "small" | "normal" | "large";

/**
 * TrayAction is an action the popover asks the host to perform:
 * {"kind": "navigate", "page": "records"}, {"kind": "core", "op": "stop"}.
 */
export interface TrayAction {
  kind: TrayActionKind;
  page?: string;
  op?: CoreOp;
}

/** TrayActionKind is what the popover asks the host to do. */
export type TrayActionKind =
  | "open"
  | "navigate"
  | "copy_address"
  | "core"
  | "refresh"
  | "quit";

/**
 * TrayMenubarText is what the macOS status item shows next to the tray
 * icon. Other platforms have no title slot, so the same text goes into the
 * tooltip instead.
 */
export type TrayMenubarText =
  | "none"
  | "requests"
  | "tokens"
  | "cost"
  | "subscription"
  | "alert_only";

/**
 * TrayPage is a page the tray popover can jump to. Overview and settings are
 * always reachable through the fixed "open" and "settings" actions, so they
 * are not listed. The popover renders the enabled subset in this order.
 */
export type TrayPage =
  | "records"
  | "services"
  | "tokens"
  | "safety"
  | "routing"
  | "agent_tools";

/** TrayPreferences configure the tray and its popover. */
export interface TrayPreferences {
  menubar_text: TrayMenubarText;
  copy_address: boolean;
  gateway_controls: boolean;
  usage: TrayUsagePreferences;
  /** Pages are the quick-jump pages in fixed navigation order. */
  pages: TrayPage[];
}

/**
 * TrayStateSnapshot is what the popover (and the settings preview) renders
 * from.
 */
export interface TrayStateSnapshot {
  app_version: string;
  platform: string;
  view: View;
  digest: UsageDigest | null;
  digest_age_ms: number | null;
  tray: TrayPreferences;
  /**
   * PopoverBelow is whether the popover hangs below its anchor (menu
   * bar) or rises above it (taskbar); the panel keeps its shadow padding
   * on the far side.
   */
  popover_below: boolean;
}

/**
 * TrayUsagePreferences are the usage lines the tray menu can show. Every
 * line is optional so the menu stays short by default; the operator enables
 * the numbers they like.
 */
export interface TrayUsagePreferences {
  today: boolean;
  cost: boolean;
  /**
   * Privacy is what the privacy policy replaced, restored and blocked
   * today.
   */
  privacy: boolean;
  subscription_windows: boolean;
  top_model: boolean;
  compare_yesterday: boolean;
  cache_hit: boolean;
  top_client: boolean;
  last_request: boolean;
  month_total: boolean;
}

/** UpdateChannel is which releases updates offer. */
export type UpdateChannel = "stable" | "preview";

/** UpdatePhase is where an app update is. */
export type UpdatePhase =
  | "idle"
  | "checking"
  | "no_releases"
  | "up_to_date"
  | "available"
  | "manual"
  | "downloading"
  | "ready"
  | "installing"
  | "error";

/**
 * UpdatePreferences are the update settings of About, saved apart from the
 * general settings.
 */
export interface UpdatePreferences {
  auto_check: boolean;
  auto_download: boolean;
  idle_auto_update: boolean;
  channel: UpdateChannel;
  /**
   * OfficialMirror checks and downloads updates through the project
   * download site instead of GitHub.
   */
  official_mirror: boolean;
}

/** UpdateSnapshot is the update state About shows (app-update-status). */
export interface UpdateSnapshot {
  revision: number;
  current_version: string;
  latest_version: string | null;
  platform: string;
  arch: string;
  install_supported: boolean;
  install_capability: {
    mode: "unattended" | "local_auth_required" | "manual_only";
    reason: string;
  };
  configured: boolean;
  development: boolean;
  preferences: UpdatePreferences;
  phase: UpdatePhase;
  release: ReleaseInfo | null;
  downloaded_bytes: number;
  total_bytes: number | null;
  download_source: DownloadSource | null;
  last_checked_at: string | null;
  error_code: string | null;
  error_detail: string | null;
  /** RetryAt is when GitHub accepts the next check after a rate limit. */
  retry_at: string | null;
}

/**
 * UsageDigest is everything the popover's usage cards need, collected in
 * one pass. Each field is independent: a failed lookup hides its card, not
 * the whole panel.
 */
export interface UsageDigest {
  today: UsageTotals | null;
  /**
   * HourlyTokens is tokens per local hour of today, 24 slots, empty when
   * unknown.
   */
  hourly_tokens: number[];
  yesterday_tokens: number | null;
  top_model: Share | null;
  cost_today: CostDigest | null;
  privacy: PrivacyDigest | null;
  top_client: Share | null;
  last_request: LastRequest | null;
  month_tokens: number | null;
  subscriptions: SubscriptionDigest[];
}

export interface UsageTotals {
  requests: number;
  failed: number;
  total_tokens: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_sample_input_tokens: number;
  cache_sample_read_tokens: number;
}

export interface VersionResponse {
  core_version: string;
  control_api_version: string;
  protocol_contract_version: string;
  build_commit: string;
}

/**
 * View is the slice of Core state that native surfaces (the tray) render
 * from. It is published on every change, so it stays small and cheap to
 * compare: no capabilities, no health payload, no countdown that ticks on
 * its own.
 */
export interface View {
  phase: Phase;
  /**
   * InferenceURL is the client-facing inference address
   * (client_inference_url), which the tray shows, copies, and syncs into
   * client configs.
   */
  inference_url: string | null;
  core_version: string | null;
  inference_port_fallback: InferencePortFallback | null;
  last_error: string | null;
  recovery_attempt: number;
  recovery_scheduled: boolean;
  /**
   * ObserverActive reports an agent reading records through the agent
   * CLI right now.
   */
  observer_active: boolean;
  /**
   * ObserverReadLevel is how far that agent's latest read reached, while
   * it is active.
   */
  observer_read_level: ObserverReadLevel | null;
  /**
   * PendingRawAccess counts agent requests for raw audit content awaiting
   * the operator.
   */
  pending_raw_access: number;
  /** ActiveRawGrants counts timed agent grants still running. */
  active_raw_grants: number;
  /**
   * RawPasswordRequired reports that no raw password is set yet; only the
   * main window's setup sets it.
   */
  raw_password_required: boolean;
  raw_key_event: RawKeyEvent | null;
  /**
   * RawKeyReplaced reports a raw key that differs from the one the
   * desktop pinned; only the main window resolves it.
   */
  raw_key_replaced: boolean;
}

/** WindowChrome is what the frontend draws its own title bar from. */
export interface WindowChrome {
  platform: string;
  /**
   * DecorationLayout is GTK's gtk-decoration-layout on Linux, nil
   * elsewhere.
   */
  decoration_layout: string | null;
}

export interface WindowDigest {
  /**
   * Label is a provider-named limit (Kimi "Monthly", Claude "Opus"); nil
   * for the primary/secondary windows, which the panel labels by their
   * length.
   */
  label: string | null;
  limit_window_seconds: number | null;
  secondary: boolean;
  used_percent: number;
  reset_at: string | null;
}

/** WindowState is what a custom title bar draws from. */
export interface WindowState {
  focused: boolean;
  full_screen: boolean;
  maximized: boolean;
}

// ---- Services ----

/** Core starts and stops the Core process and reports its state. */
export const Core = {
  /** CoreStatus returns the app version and Core's state. */
  coreStatus(): Promise<AppSnapshot> {
    return call("Core.CoreStatus");
  },
  /** RestartCore stops Core, waiting for it, and starts it again. */
  restartCore(): Promise<AppSnapshot> {
    return call("Core.RestartCore");
  },
  /** StartCore starts Core, which may wait on a keychain prompt. */
  startCore(): Promise<AppSnapshot> {
    return call("Core.StartCore");
  },
  /** StopCore stops Core and waits for it to end. */
  stopCore(): Promise<AppSnapshot> {
    return call("Core.StopCore");
  },
} as const;

/** Preferences are the desktop's own settings. */
export const Preferences = {
  /** GetPreferences returns the settings snapshot. */
  getPreferences(): Promise<SettingsSnapshot> {
    return call("Preferences.GetPreferences");
  },
  /**
   * UpdatePreferences validates and saves the preferences, turns the login
   * item on or off to match, and applies them to Core and every window.
   */
  updatePreferences(input: unknown): Promise<SettingsSnapshot> {
    return call("Preferences.UpdatePreferences", input);
  },
} as const;

/** Shell opens links in the system browser. */
export const Shell = {
  /** OpenAuthorizationURL opens an authorization provider's page. */
  openAuthorizationURL(url: string): Promise<void> {
    return call("Shell.OpenAuthorizationURL", url);
  },
  /**
   * OpenExternalURL opens an https link in the system browser. A file the
   * gateway generated, such as an image, opens there too.
   */
  openExternalURL(url: string): Promise<void> {
    return call("Shell.OpenExternalURL", url);
  },
} as const;

/**
 * Services are the API providers: their records, order, packages, usage,
 * tests, probes and authorization.
 */
export const Services = {
  /**
   * BeginServiceAuthorization starts an OAuth or device code session and
   * opens the page Core names in the browser. The session still starts when
   * the browser cannot open: the page can be opened again from the app.
   * `claude auth login` opens its page itself.
   */
  beginServiceAuthorization(
    serviceID: string,
    flow: string,
  ): Promise<AuthorizationStart> {
    return call("Services.BeginServiceAuthorization", serviceID, flow);
  },
  /** CancelServiceAuthorization ends a provider's authorization session. */
  cancelServiceAuthorization(serviceID: string): Promise<unknown> {
    return call("Services.CancelServiceAuthorization", serviceID);
  },
  /**
   * CancelServiceTest cancels a test this window started, reporting whether
   * one was running. Flush transport aborts first so queued tests cannot
   * take the slot this RPC may release.
   */
  cancelServiceTest(serviceID: string, testID: string): Promise<boolean> {
    return call("Services.CancelServiceTest", serviceID, testID);
  },
  /**
   * ClearServiceKeyRisk clears persistent suspension risk and live rate-limit
   * cooldown for one key in a multi-key HTTP provider.
   */
  clearServiceKeyRisk(
    serviceID: string,
    keyID: string,
  ): Promise<ServiceRecord> {
    return call("Services.ClearServiceKeyRisk", serviceID, keyID);
  },
  /**
   * ClearServiceRisk restores scheduling for a subscription paused by an
   * upstream risk signal. Core keeps the credentials and records a cleared
   * event.
   */
  clearServiceRisk(serviceID: string): Promise<ServiceRecord> {
    return call("Services.ClearServiceRisk", serviceID);
  },
  /** CompleteServiceAuthorization hands Core the code the operator pasted. */
  completeServiceAuthorization(
    serviceID: string,
    sessionID: string,
    code: string,
  ): Promise<unknown> {
    return call(
      "Services.CompleteServiceAuthorization",
      serviceID,
      sessionID,
      code,
    );
  },
  /** CreateService adds a provider. */
  createService(input: unknown): Promise<ServiceRecord> {
    return call("Services.CreateService", input);
  },
  /** DeleteService removes a provider the page read at etag. */
  deleteService(serviceID: string, etag: string): Promise<void> {
    return call("Services.DeleteService", serviceID, etag);
  },
  /**
   * GetClaudeCLI reads the claude CLI official Claude accounts run. The
   * desktop never installs it; the status links to the official
   * instructions instead.
   */
  getClaudeCLI(): Promise<unknown> {
    return call("Services.GetClaudeCLI");
  },
  /** GetService reads one provider with its ETag. */
  getService(serviceID: string): Promise<ServiceRecord> {
    return call("Services.GetService", serviceID);
  },
  /** GetServiceAuthorization reads a provider's authorization session. */
  getServiceAuthorization(serviceID: string): Promise<unknown> {
    return call("Services.GetServiceAuthorization", serviceID);
  },
  /** GetServiceOrder reads the order the providers are tried in. */
  getServiceOrder(): Promise<ServiceOrder> {
    return call("Services.GetServiceOrder");
  },
  /** GetServicePackages reads the providers grouped by package. */
  getServicePackages(): Promise<unknown> {
    return call("Services.GetServicePackages");
  },
  /**
   * GetServiceResetCredits reads the credits that can reset a subscription's
   * quota.
   */
  getServiceResetCredits(serviceID: string): Promise<unknown> {
    return call("Services.GetServiceResetCredits", serviceID);
  },
  /**
   * GetServiceUsage reads a subscription's quota. fresh asks Core to drop its
   * 30s snapshot and query the provider now; only operator-initiated
   * refreshes set it.
   */
  getServiceUsage(serviceID: string, fresh: boolean | null): Promise<unknown> {
    return call("Services.GetServiceUsage", serviceID, fresh);
  },
  /**
   * ListServiceRiskEvents lists a subscription's recent upstream risk
   * events, newest first.
   */
  listServiceRiskEvents(
    serviceID: string,
    limit: number | null,
  ): Promise<unknown> {
    return call("Services.ListServiceRiskEvents", serviceID, limit);
  },
  /**
   * ListServices reads every API provider. Core pages them; the desktop reads
   * all pages so the frontend never pages.
   */
  listServices(): Promise<ServicePage> {
    return call("Services.ListServices");
  },
  /** LogoutService signs a subscription out. */
  logoutService(serviceID: string): Promise<ServiceRecord> {
    return call("Services.LogoutService", serviceID);
  },
  /** ProbeDraftServiceModels lists the models of a provider not yet saved. */
  probeDraftServiceModels(input: unknown): Promise<unknown> {
    return call("Services.ProbeDraftServiceModels", input);
  },
  /** ProbeServiceModels lists the models a saved provider offers. */
  probeServiceModels(serviceID: string, input: unknown): Promise<unknown> {
    return call("Services.ProbeServiceModels", serviceID, input);
  },
  /** ProbeServiceProxy checks that a custom proxy reaches the provider. */
  probeServiceProxy(input: unknown): Promise<unknown> {
    return call("Services.ProbeServiceProxy", input);
  },
  /** ResetServiceUsage resets a provider's local usage. */
  resetServiceUsage(serviceID: string): Promise<unknown> {
    return call("Services.ResetServiceUsage", serviceID);
  },
  /**
   * TestService sends one connection test. With a testID the window can
   * cancel it (CancelServiceTest); a test that finished wins over a
   * cancellation that came at the same time.
   */
  testService(
    serviceID: string,
    input: unknown,
    testID: string | null,
    signal?: AbortSignal,
  ): Promise<unknown> {
    return rpc.call("Services.TestService", [serviceID, input, testID], signal);
  },
  /** UpdateService patches a provider the page read at etag. */
  updateService(
    serviceID: string,
    etag: string,
    patch: unknown,
  ): Promise<ServiceRecord> {
    return call("Services.UpdateService", serviceID, etag, patch);
  },
  /** UpdateServiceOrder replaces the order of the providers. */
  updateServiceOrder(
    serviceIDs: string[],
    etag: string,
  ): Promise<ServiceOrder> {
    return call("Services.UpdateServiceOrder", serviceIDs, etag);
  },
  /** UpdateServicePackage updates how a package picks among its providers. */
  updateServicePackage(packageID: string, patch: unknown): Promise<unknown> {
    return call("Services.UpdateServicePackage", packageID, patch);
  },
} as const;

/**
 * Pricing is the price catalog, the estimates and the billing of each
 * provider.
 */
export const Pricing = {
  geminiValidatedRejections(
    tokenID: string,
    models: string[],
  ): Promise<string[]> {
    return call("Pricing.GeminiValidatedRejections", tokenID, models);
  },
  /**
   * Pricing runs one pricing operation: status, catalog, estimates, model,
   * sync, summary, report, configure or backfill.
   */
  pricing(
    operation: string,
    serviceID: string | null,
    input: unknown,
  ): Promise<unknown> {
    return call("Pricing.Pricing", operation, serviceID, input);
  },
  /** ResolveCodexModels follows each gateway model through the selected token's providers. */
  resolveCodexModels(
    tokenID: string,
    models: string[],
  ): Promise<Record<string, unknown>> {
    return call("Pricing.ResolveCodexModels", tokenID, models);
  },
} as const;

/** Sync is the configuration sync. */
export const Sync = {
  /**
   * SyncConfig runs one sync operation: configure stores the settings,
   * passphrase sets the package passphrase, forget clears it, run syncs now,
   * and status and config read the stored state.
   */
  syncConfig(operation: string, input: unknown): Promise<unknown> {
    return call("Sync.SyncConfig", operation, input);
  },
} as const;

/** Connect manages device pairing, sync and remote updates in the main window. */
export const Connect = {
  getSnapshot(): Promise<ConnectSnapshot> {
    return call("Connect.GetSnapshot");
  },
  clearActivities(): Promise<ConnectSnapshot> {
    return call("Connect.ClearActivities");
  },
  enable(mode: ConnectMode): Promise<ConnectSnapshot> {
    return call("Connect.Enable", mode);
  },
  disable(forget: boolean): Promise<ConnectSnapshot> {
    return call("Connect.Disable", forget);
  },
  updateSettings(patch: ConnectSettingsPatch): Promise<ConnectSnapshot> {
    return call("Connect.UpdateSettings", patch);
  },
  renameDevice(deviceId: string, name: string): Promise<ConnectSnapshot> {
    return call("Connect.RenameDevice", deviceId, name);
  },
  setDeviceRole(
    deviceId: string,
    role: ConnectRole,
    scope: SyncScope | null,
  ): Promise<ConnectSnapshot> {
    return call("Connect.SetDeviceRole", deviceId, role, scope);
  },
  setDeviceScope(deviceId: string, scope: SyncScope): Promise<ConnectSnapshot> {
    return call("Connect.SetDeviceScope", deviceId, scope);
  },
  setDeviceRoutePreference(
    deviceId: string,
    route: ConnectRoutePreference,
  ): Promise<ConnectSnapshot> {
    return call("Connect.SetDeviceRoutePreference", deviceId, route);
  },
  startPairInvite(
    role: ConnectRole,
    scope: SyncScope,
  ): Promise<PairInviteView> {
    return call("Connect.StartPairInvite", role, scope);
  },
  cancelPair(): Promise<ConnectSnapshot> {
    return call("Connect.CancelPair");
  },
  confirmPair(accept: boolean): Promise<ConnectSnapshot> {
    return call("Connect.ConfirmPair", accept);
  },
  joinWithPairUri(uri: string): Promise<PairJoinView> {
    return call("Connect.JoinWithPairURI", uri);
  },
  removeDevice(deviceId: string): Promise<ConnectSnapshot> {
    return call("Connect.RemoveDevice", deviceId);
  },
  manualRekey(): Promise<ConnectSnapshot> {
    return call("Connect.ManualRekey");
  },
  syncNow(deviceId: string): Promise<SyncTriggerResult> {
    return call("Connect.SyncNow", deviceId);
  },
  resolveSyncProposal(
    proposalId: string,
    approve: boolean,
  ): Promise<ConnectSnapshot> {
    return call("Connect.ResolveSyncProposal", proposalId, approve);
  },
  planBatchUpdate(
    strategy: BatchStrategyWire,
    deviceIds: string[],
  ): Promise<BatchUpdatePlan> {
    return call("Connect.PlanBatchUpdate", strategy, deviceIds);
  },
  startBatchUpdate(
    strategy: BatchStrategyWire,
    deviceIds: string[],
    queueOffline: boolean,
  ): Promise<BatchUpdateResult> {
    return call("Connect.StartBatchUpdate", strategy, deviceIds, queueOffline);
  },
  cancelRemoteUpdate(
    deviceId: string,
    operationId: string,
  ): Promise<ConnectSnapshot> {
    return call("Connect.CancelRemoteUpdate", deviceId, operationId);
  },
} as const;

/** Records are the request records, sessions and project memory. */
export const Records = {
  /** DeleteRequestRecord deletes one request record. */
  deleteRequestRecord(requestID: string): Promise<void> {
    return call("Records.DeleteRequestRecord", requestID);
  },
  /** GetProjectMemory reads a project's memory view. */
  getProjectMemory(query: unknown): Promise<unknown> {
    return call("Records.GetProjectMemory", query);
  },
  /**
   * GetProjectMemoryEntry reads one memory of a project and the turns that
   * noted or read it.
   */
  getProjectMemoryEntry(query: unknown): Promise<unknown> {
    return call("Records.GetProjectMemoryEntry", query);
  },
  /** GetRequestActivity reads what changed since a timestamp. */
  getRequestActivity(since: string): Promise<unknown> {
    return call("Records.GetRequestActivity", since);
  },
  /** GetRequestAuditContent reads the captured content of one request. */
  getRequestAuditContent(requestID: string): Promise<unknown> {
    return call("Records.GetRequestAuditContent", requestID);
  },
  /**
   * GetRequestContextTexts reads the texts a request's captured body
   * carried: rules, memory, summary.
   */
  getRequestContextTexts(requestID: string): Promise<unknown> {
    return call("Records.GetRequestContextTexts", requestID);
  },
  /**
   * GetRequestConversationContent reads a request's captured content cut down
   * to what the conversation view draws from it.
   */
  getRequestConversationContent(requestID: string): Promise<unknown> {
    return call("Records.GetRequestConversationContent", requestID);
  },
  /** GetRequestRecord reads one request record. */
  getRequestRecord(requestID: string): Promise<unknown> {
    return call("Records.GetRequestRecord", requestID);
  },
  /** GetRequestSession reads one session. */
  getRequestSession(sessionID: string): Promise<unknown> {
    return call("Records.GetRequestSession", sessionID);
  },
  /**
   * GetSessionChannelBindings reads the providers a session is bound to,
   * with the binding events before the cursor.
   */
  getSessionChannelBindings(
    sessionID: string,
    before: number | null,
  ): Promise<unknown> {
    return call("Records.GetSessionChannelBindings", sessionID, before);
  },
  /** ListRequestRecordChildren lists the calls a request made. */
  listRequestRecordChildren(requestID: string): Promise<unknown> {
    return call("Records.ListRequestRecordChildren", requestID);
  },
  /** ListRequestRecords lists request records matching query. */
  listRequestRecords(query: unknown): Promise<unknown> {
    return call("Records.ListRequestRecords", query);
  },
  /** ListRequestSessions lists request sessions matching query. */
  listRequestSessions(query: unknown): Promise<unknown> {
    return call("Records.ListRequestSessions", query);
  },
  /** PurgeRequestRecords deletes records in bulk; Core may take minutes. */
  purgeRequestRecords(input: unknown): Promise<unknown> {
    return call("Records.PurgeRequestRecords", input);
  },
  /** ReleaseSessionChannelBindings releases a session's provider bindings. */
  releaseSessionChannelBindings(sessionID: string): Promise<unknown> {
    return call("Records.ReleaseSessionChannelBindings", sessionID);
  },
} as const;

/**
 * Routing is the global routing settings, the built-in tools and the
 * client identities.
 */
export const Routing = {
  /**
   * BuiltinToolAction reads, saves, deletes or tests a built-in tool's
   * credential.
   */
  builtinToolAction(
    kind: string,
    action: string,
    input: unknown,
  ): Promise<unknown> {
    return call("Routing.BuiltinToolAction", kind, action, input);
  },
  /**
   * GetClientIdentities reads the learned and built-in client identity
   * versions.
   */
  getClientIdentities(): Promise<unknown> {
    return call("Routing.GetClientIdentities");
  },
  /** GetRoutingSettings reads the global routing settings. */
  getRoutingSettings(): Promise<unknown> {
    return call("Routing.GetRoutingSettings");
  },
  /** UpdateRoutingSettings patches the global routing settings. */
  updateRoutingSettings(patch: unknown): Promise<unknown> {
    return call("Routing.UpdateRoutingSettings", patch);
  },
} as const;

/** Audit is the audit settings and the local data state. */
export const Audit = {
  /** GetAuditSettings reads what Core captures. */
  getAuditSettings(): Promise<unknown> {
    return call("Audit.GetAuditSettings");
  },
  /** LocalDataStatus counts saved data this device can no longer decrypt. */
  localDataStatus(): Promise<unknown> {
    return call("Audit.LocalDataStatus");
  },
  /**
   * UpdateAuditSettings patches what Core captures. Enabling body capture
   * needs the operator's acknowledgement in the patch.
   */
  updateAuditSettings(patch: unknown): Promise<unknown> {
    return call("Audit.UpdateAuditSettings", patch);
  },
} as const;

/** Tokens are the local access tokens clients use. */
export const Tokens = {
  /**
   * CopyAccessToken copies a token from Core straight to the clipboard: the
   * token never reaches the webview, and no click gesture has to outlast the
   * reveal. false means the clipboard refused it.
   */
  copyAccessToken(tokenID: string): Promise<boolean> {
    return call("Tokens.CopyAccessToken", tokenID);
  },
  /**
   * CreateAccessToken creates a token, limited to some providers when
   * serviceScope is set.
   */
  createAccessToken(
    name: string,
    serviceScope: string | null,
    serviceIDs: string[],
  ): Promise<unknown> {
    return call("Tokens.CreateAccessToken", name, serviceScope, serviceIDs);
  },
  /** DeleteAccessToken deletes a token. */
  deleteAccessToken(tokenID: string): Promise<void> {
    return call("Tokens.DeleteAccessToken", tokenID);
  },
  /** ListAccessTokens lists the tokens. */
  listAccessTokens(): Promise<unknown> {
    return call("Tokens.ListAccessTokens");
  },
  /**
   * ListNetworkAddresses lists the addresses other devices reach this
   * machine by, read on each call so a changed network shows its current
   * address.
   */
  listNetworkAddresses(): Promise<unknown> {
    return call("Tokens.ListNetworkAddresses");
  },
  /** UpdateAccessToken renames a token and replaces the providers it may use. */
  updateAccessToken(
    tokenID: string,
    name: string,
    serviceScope: string,
    serviceIDs: string[],
  ): Promise<unknown> {
    return call(
      "Tokens.UpdateAccessToken",
      tokenID,
      name,
      serviceScope,
      serviceIDs,
    );
  },
} as const;

/** Usage is the usage and privacy summaries. */
export const Usage = {
  /**
   * GetImageCompressionTotals reads what request image compression has saved
   * since counting began.
   */
  getImageCompressionTotals(): Promise<unknown> {
    return call("Usage.GetImageCompressionTotals");
  },
  /** GetModelStats reads deep statistics for one served model over a window in buckets. */
  getModelStats(
    model: string,
    from: string,
    to: string,
    timeZone: string,
    bucket: string,
  ): Promise<unknown> {
    return call("Usage.GetModelStats", model, from, to, timeZone, bucket);
  },
  /**
   * GetPrivacySummary reads what the privacy policy did over a window, with
   * the usage summary's window, time zone and bucket rules.
   */
  getPrivacySummary(
    from: string,
    to: string,
    timeZone: string,
    bucket: string,
  ): Promise<unknown> {
    return call("Usage.GetPrivacySummary", from, to, timeZone, bucket);
  },
  /** GetUsageSummary reads the usage over a window in buckets. */
  getUsageSummary(
    from: string,
    to: string,
    timeZone: string,
    bucket: string,
  ): Promise<unknown> {
    return call("Usage.GetUsageSummary", from, to, timeZone, bucket);
  },
  /** ListAccessTokenUsage reads each token's usage today. */
  listAccessTokenUsage(todayFrom: string): Promise<unknown> {
    return call("Usage.ListAccessTokenUsage", todayFrom);
  },
} as const;

/** Privacy is the privacy policy and its local models. */
export const Privacy = {
  /** DeletePrivacyModelInstallation deletes an installed model and its files. */
  deletePrivacyModelInstallation(installationID: string): Promise<void> {
    return call("Privacy.DeletePrivacyModelInstallation", installationID);
  },
  /** DryRunPrivacyPolicy shows what the policy would do to a sample. */
  dryRunPrivacyPolicy(input: unknown): Promise<unknown> {
    return call("Privacy.DryRunPrivacyPolicy", input);
  },
  /** GetPrivacyModelCatalog reads the models the app offers. */
  getPrivacyModelCatalog(): Promise<unknown> {
    return call("Privacy.GetPrivacyModelCatalog");
  },
  /** GetPrivacyModelInstallation reads one installed model. */
  getPrivacyModelInstallation(installationID: string): Promise<unknown> {
    return call("Privacy.GetPrivacyModelInstallation", installationID);
  },
  /**
   * GetPrivacyModelReleases reads the catalog with the newest releases.
   * refresh asks Core to skip its hour-long release cache and query the Hub
   * now; only operator-initiated refreshes set it.
   */
  getPrivacyModelReleases(refresh: boolean | null): Promise<unknown> {
    return call("Privacy.GetPrivacyModelReleases", refresh);
  },
  /** GetPrivacyPolicy reads the privacy policy with its ETag. */
  getPrivacyPolicy(): Promise<PolicyRecord> {
    return call("Privacy.GetPrivacyPolicy");
  },
  /** GetPrivacyRegexBuiltinRules reads the built-in detection rules. */
  getPrivacyRegexBuiltinRules(): Promise<unknown> {
    return call("Privacy.GetPrivacyRegexBuiltinRules");
  },
  /** InstallPrivacyModel installs a model; its weights download afterwards. */
  installPrivacyModel(input: unknown): Promise<unknown> {
    return call("Privacy.InstallPrivacyModel", input);
  },
  /** ListPrivacyModelInstallations lists the installed models. */
  listPrivacyModelInstallations(): Promise<unknown> {
    return call("Privacy.ListPrivacyModelInstallations");
  },
  /** ListPrivacyPolicies lists the privacy policies. */
  listPrivacyPolicies(): Promise<unknown> {
    return call("Privacy.ListPrivacyPolicies");
  },
  /** PausePrivacyModelInstallation pauses a model's download. */
  pausePrivacyModelInstallation(installationID: string): Promise<unknown> {
    return call("Privacy.PausePrivacyModelInstallation", installationID);
  },
  /** ProbeLocalPrivacyModel reads a model directory on this machine. */
  probeLocalPrivacyModel(input: unknown): Promise<unknown> {
    return call("Privacy.ProbeLocalPrivacyModel", input);
  },
  /** ProbePrivacyModel reads a Hub model's files before it is installed. */
  probePrivacyModel(input: unknown): Promise<unknown> {
    return call("Privacy.ProbePrivacyModel", input);
  },
  /** ResumePrivacyModelInstallation resumes a model's download. */
  resumePrivacyModelInstallation(installationID: string): Promise<unknown> {
    return call("Privacy.ResumePrivacyModelInstallation", installationID);
  },
  /** UpdatePrivacyPolicy patches the privacy policy the page read at etag. */
  updatePrivacyPolicy(etag: string, patch: unknown): Promise<PolicyRecord> {
    return call("Privacy.UpdatePrivacyPolicy", etag, patch);
  },
} as const;

/** Raw exposes operator sealing and unlock commands to the desktop bridge. */
export const Raw = {
  /**
   * AcknowledgeRawKey accepts a raw key replaced outside the desktop, such as
   * by the operator's own `astrlink-core raw-password`. Only the key's own
   * password accepts it: that shows the operator chose the key. Core's verify
   * route checks the proof without starting an unlock session, and the key
   * its answer names is pinned.
   */
  acknowledgeRawKey(arg: ProofArg): Promise<ProofOutcome> {
    return call("Raw.AcknowledgeRawKey", arg);
  },
  /**
   * EnrollRawBiometric sets up Touch ID for raw content with the raw
   * password, for a password set before Touch ID was offered or after it was
   * turned off. Refusals come back as outcomes, so the dialog can ask again.
   */
  enrollRawBiometric(password: string): Promise<ProofOutcome> {
    return call("Raw.EnrollRawBiometric", password);
  },
  /**
   * LockRaw is the operator's own lock, which also revokes every agent
   * grant, as the session lock does.
   */
  lockRaw(): Promise<unknown> {
    return call("Raw.LockRaw");
  },
  /**
   * RawSealingStatus is the raw sealing state plus whether the raw key was
   * replaced outside the desktop.
   */
  rawSealingStatus(): Promise<unknown> {
    return call("Raw.RawSealingStatus");
  },
  /**
   * RemoveRawBiometric turns Touch ID off for raw content: Core drops the
   * envelope and the keychain item goes with it. The raw password keeps
   * working.
   */
  removeRawBiometric(): Promise<unknown> {
    return call("Raw.RemoveRawBiometric");
  },
  /**
   * SetRawPassword sets, changes, or resets the raw password. password is the
   * new one; proof opens the existing key where Core needs it. Core takes
   * any Touch ID envelope out with the old password; where Touch ID is
   * available the new password sets it up again at once.
   */
  setRawPassword(
    action: string,
    password: string | null,
    arg: ProofArg | null,
  ): Promise<ProofOutcome> {
    return call("Raw.SetRawPassword", action, password, arg);
  },
  /** UnlockRaw unlocks raw parts for the operator's own reading. */
  unlockRaw(arg: ProofArg): Promise<ProofOutcome> {
    return call("Raw.UnlockRaw", arg);
  },
} as const;

/** Window is the windows' chrome and placement. */
export const Window = {
  /**
   * WindowChromePreferences returns the platform and, on Linux, where the
   * desktop puts the window buttons.
   */
  windowChromePreferences(): Promise<WindowChrome> {
    return call("Window.WindowChromePreferences");
  },
  /** WindowState returns the state of the window the call came from. */
  windowState(): Promise<WindowState> {
    return call("Window.WindowState");
  },
} as const;

/** MainWindow is the main window's placement and release. */
export const MainWindow = {
  /**
   * FitMainWindowToContent shortens a freshly placed main window to the
   * overview's first two modules, height CSS pixels drawn at
   * devicePixelRatio. It applies once and never makes the window taller.
   */
  fitMainWindowToContent(
    height: number,
    devicePixelRatio: number,
  ): Promise<boolean> {
    return call("MainWindow.FitMainWindowToContent", height, devicePixelRatio);
  },
  /**
   * SetMainWindowUnsaved keeps the hidden main window from being released
   * while it holds unsaved edits.
   */
  setMainWindowUnsaved(unsaved: boolean): Promise<void> {
    return call("MainWindow.SetMainWindowUnsaved", unsaved);
  },
} as const;

/** Files saves what pages export, and files the gateway generated. */
export const Files = {
  /**
   * SaveGatewayFile asks where to save a file the gateway generated, such
   * as an image or a video, offering defaultFilename, and saves it there as
   * it streams in. It returns the path, nil when the operator canceled.
   */
  saveGatewayFile(
    link: string,
    defaultFilename: string,
  ): Promise<string | null> {
    return call("Files.SaveGatewayFile", link, defaultFilename);
  },
  /**
   * SaveTextFile asks where to save contents, offering defaultFilename, and
   * writes it there. It returns the path, nil when the operator canceled.
   */
  saveTextFile(
    defaultFilename: string,
    contents: string,
  ): Promise<string | null> {
    return call("Files.SaveTextFile", defaultFilename, contents);
  },
} as const;

/**
 * Currency is the currency amounts estimated at official API prices show
 * in.
 */
export const Currency = {
  /** DisplayCurrency returns the display currency and its rate to USD. */
  displayCurrency(): Promise<Display> {
    return call("Currency.DisplayCurrency");
  },
} as const;

/** Tray is the tray popover's and the tray settings' view of the tray. */
export const Tray = {
  /**
   * TakeTrayNavigation hands over the page the tray last asked the main
   * window to open, once.
   */
  takeTrayNavigation(): Promise<string | null> {
    return call("Tray.TakeTrayNavigation");
  },
  /** TrayAction performs an action the popover asks for. */
  trayAction(action: TrayAction): Promise<void> {
    return call("Tray.TrayAction", action);
  },
  /**
   * TrayState returns what the popover renders, for the stored tray
   * preferences or tray, a draft the settings page previews.
   */
  trayState(tray: TrayPreferences | null): Promise<TrayStateSnapshot> {
    return call("Tray.TrayState", tray);
  },
} as const;

/** TrajectoryInspector is the trajectory inspector windows. */
export const TrajectoryInspector = {
  /** CloseTrajectoryInspectors closes the inspectors that are not pinned. */
  closeTrajectoryInspectors(): Promise<void> {
    return call("TrajectoryInspector.CloseTrajectoryInspectors");
  },
  /**
   * SetTrajectoryInspectorPinned pins or unpins the calling inspector and
   * returns the state that took effect.
   */
  setTrajectoryInspectorPinned(pinned: boolean): Promise<boolean> {
    return call("TrajectoryInspector.SetTrajectoryInspectorPinned", pinned);
  },
  /**
   * SetTrajectoryInspectorWide widens or narrows the calling inspector and
   * returns the state that took effect.
   */
  setTrajectoryInspectorWide(wide: boolean): Promise<boolean> {
    return call("TrajectoryInspector.SetTrajectoryInspectorWide", wide);
  },
  /**
   * ShowTrajectoryInspector shows selection in the inspector following the
   * list, opening one when there is none, and returns its label.
   */
  showTrajectoryInspector(selection: unknown): Promise<string> {
    return call("TrajectoryInspector.ShowTrajectoryInspector", selection);
  },
  /**
   * TrajectoryInspectorState is what the calling inspector shows, which it
   * pulls as it mounts.
   */
  trajectoryInspectorState(): Promise<InspectorState> {
    return call("TrajectoryInspector.TrajectoryInspectorState");
  },
  /**
   * UpdateTrajectoryInspector refreshes the inspector following the list,
   * if one is open.
   */
  updateTrajectoryInspector(selection: unknown): Promise<void> {
    return call("TrajectoryInspector.UpdateTrajectoryInspector", selection);
  },
} as const;

export interface PetVisibility {
  hidden_until: number;
  fullscreen: boolean;
}

/** Toys are the desktop pet's commands. */
export const Toys = {
  getPetVisibility(): Promise<PetVisibility> {
    return call("Toys.GetPetVisibility");
  },
  resumeDesktopPet(): Promise<PetVisibility> {
    return call("Toys.ResumeDesktopPet");
  },
  importLegacyPetMemo(raw: string): Promise<boolean> {
    return call("Toys.ImportLegacyPetMemo", raw);
  },
  /** UpdateDesktopToys saves the pet's preferences and applies them at once. */
  updateDesktopToys(input: DesktopToysPreferences): Promise<SettingsSnapshot> {
    return call("Toys.UpdateDesktopToys", input);
  },
} as const;

/**
 * Plugins is the plugin page: list, rescan, settings, credentials, tests,
 * status, installs from source, the marketplace, and the plugins' part in
 * a session.
 */
export const Plugins = {
  /**
   * OpenPluginApproval lets the main window reopen native review.
   * Returns false when no change is waiting.
   */
  openPluginApproval(): Promise<boolean> {
    return call("Plugins.OpenPluginApproval");
  },
  /**
   * PluginAction runs one plugin page action. A change of settings that
   * grants the plugin more, and an install or rollback from source, wait
   * for the user in the confirmation window; the rest is sent at once.
   */
  pluginAction(
    action: string,
    key: string,
    name: string,
    input: unknown,
  ): Promise<unknown> {
    return call("Plugins.PluginAction", action, key, name, input);
  },
  /**
   * SessionPlugins reads the plugins' part in a session, pauses or resumes a
   * plugin there, or makes its next request load the plugin's block again.
   */
  sessionPlugins(
    sessionID: string,
    key: string,
    input: unknown,
    refresh: boolean,
  ): Promise<unknown> {
    return call("Plugins.SessionPlugins", sessionID, key, input, refresh);
  },
} as const;

/**
 * Metadata is the request attributes, an access token's default metadata
 * and a session's bindings.
 */
export const Metadata = {
  /**
   * AccessTokenMetadata reads an access token's default metadata, or
   * replaces it with input.
   */
  accessTokenMetadata(tokenID: string, input: unknown): Promise<unknown> {
    return call("Metadata.AccessTokenMetadata", tokenID, input);
  },
  /**
   * MetadataAction lists, creates, updates or deletes a request attribute,
   * or reads the values one took.
   */
  metadataAction(
    action: string,
    key: string,
    input: unknown,
  ): Promise<unknown> {
    return call("Metadata.MetadataAction", action, key, input);
  },
  /**
   * SessionMetadata reads a session's bindings, sets one by hand, or unbinds
   * one, which Core stores as none.
   */
  sessionMetadata(
    sessionID: string,
    key: string,
    input: unknown,
    unbind: boolean,
  ): Promise<unknown> {
    return call("Metadata.SessionMetadata", sessionID, key, input, unbind);
  },
} as const;

/** PluginFolders is the folder picker of the plugin install dialog. */
export const PluginFolders = {
  /**
   * PickPluginFolder asks for the folder of a plugin project to install,
   * starting at start when it is one. It returns nil when the operator
   * canceled.
   */
  pickPluginFolder(start: string | null): Promise<string | null> {
    return call("PluginFolders.PickPluginFolder", start);
  },
} as const;

/**
 * Clients writes and removes the config files of the coding clients,
 * previews and copies their setups, and checks what reaches the gateway.
 */
export const Clients = {
  /**
   * ApplyClientConfigs writes and removes several clients' configs with one
   * token. Without confirmed, nothing is written while any of them needs
   * confirmation.
   */
  applyClientConfigs(
    tokenID: string | null,
    inferenceURL: string,
    items: ApplyItem[],
    confirmed: boolean,
  ): Promise<unknown> {
    return call(
      "Clients.ApplyClientConfigs",
      tokenID,
      inferenceURL,
      items,
      confirmed,
    );
  },
  /**
   * CCSwitchInstalled reports whether CC Switch is installed, whose provider
   * switches overwrite the configs AstrLink writes.
   */
  ccSwitchInstalled(): Promise<boolean> {
    return call("Clients.CCSwitchInstalled");
  },
  /**
   * CheckClientProxy reports whether the system proxy keeps Codex from
   * reaching the gateway. It only reads, and never changes proxy settings.
   */
  checkClientProxy(inferenceURL: string): Promise<ProxyCheck> {
    return call("Clients.CheckClientProxy", inferenceURL);
  },
  /**
   * ClientCatalog is every client the dialog lists, in its order: the ones
   * AstrLink writes, then the ones it explains.
   */
  clientCatalog(): Promise<ClientCatalog> {
    return call("Clients.ClientCatalog");
  },
  /**
   * ClientConfigStatus is the client configs in the desktop user's home and
   * in running WSL distributions. A WSL home that cannot be read is reported
   * unchecked.
   */
  clientConfigStatus(inferenceURL: string | null): Promise<ClientOverview> {
    return call("Clients.ClientConfigStatus", inferenceURL);
  },
  /** CodexModelReasoning lists the same model-specific choices the writer uses. */
  codexModelReasoning(
    tokenID: string,
    inferenceURL: string,
    models: string[],
  ): Promise<Record<string, CodexModelReasoning>> {
    return call("Clients.CodexModelReasoning", tokenID, inferenceURL, models);
  },
  /**
   * CopyClientConfigSnippet copies one file of the real snippet straight to
   * the clipboard, like CopyAccessToken: the token never reaches the webview.
   * false means the clipboard refused it.
   */
  copyClientConfigSnippet(
    tokenID: string,
    client: unknown,
    models: Models,
    inferenceURL: string,
    file: number,
  ): Promise<boolean> {
    return call(
      "Clients.CopyClientConfigSnippet",
      tokenID,
      client,
      models,
      inferenceURL,
      file,
    );
  },
  /**
   * OpenClientImportLink opens a client's import link with a token, which
   * never reaches the webview. The link carries it, so neither it nor the
   * opener's error is logged.
   */
  openClientImportLink(
    tokenID: string,
    client: string,
    protocol: string,
    inferenceURL: string,
  ): Promise<void> {
    return call(
      "Clients.OpenClientImportLink",
      tokenID,
      client,
      protocol,
      inferenceURL,
    );
  },
  /**
   * PreviewClientConfigChanges is what writing or removing one client's
   * config would change, with the token shown as its hint.
   */
  previewClientConfigChanges(
    tokenID: string | null,
    client: unknown,
    target: string | null,
    distribution: string | null,
    action: Action,
    models: Models | null,
    inferenceURL: string,
    networkIP: string,
  ): Promise<Preview | null> {
    return call(
      "Clients.PreviewClientConfigChanges",
      tokenID,
      client,
      target,
      distribution,
      action,
      models,
      inferenceURL,
      networkIP,
    );
  },
  /**
   * PreviewClientConfigSnippet is the files ApplyClientConfigs would write
   * for a client that has none, with the token shown as its hint.
   */
  previewClientConfigSnippet(
    tokenID: string,
    client: unknown,
    models: Models,
    inferenceURL: string,
  ): Promise<SnippetFile[]> {
    return call(
      "Clients.PreviewClientConfigSnippet",
      tokenID,
      client,
      models,
      inferenceURL,
    );
  },
  /**
   * RemoveClientConfig removes AstrLink's config from one client, putting
   * back what it replaced.
   */
  removeClientConfig(
    client: unknown,
    target: string | null,
    distribution: string | null,
  ): Promise<void> {
    return call("Clients.RemoveClientConfig", client, target, distribution);
  },
} as const;

/**
 * AgentTools installs AstrLink's skills, CLI access and guards for the
 * agent tools in the desktop user's home and in WSL homes.
 */
export const AgentTools = {
  /**
   * AgentDebugStatus is what is installed for every tool. Stopped WSL
   * distributions are listed unchecked; checking never starts one.
   */
  agentDebugStatus(): Promise<AgentInstallStatus> {
    return call("AgentTools.AgentDebugStatus");
  },
  /**
   * ApplyRelayEditor makes editor start exactly routes through ACP Link.
   * Without write it only previews the change; writing installs the
   * launcher first.
   */
  applyRelayEditor(
    editor: EditorID,
    routes: string[],
    write: boolean,
  ): Promise<EditorChange> {
    return call("AgentTools.ApplyRelayEditor", editor, routes, write);
  },
  /** InstallAgentDebug installs skillIDs for tools. */
  installAgentDebug(
    skillIDs: AgentSkillID[],
    tools: AgentToolTarget[],
  ): Promise<InstallReceipt> {
    return call("AgentTools.InstallAgentDebug", skillIDs, tools);
  },
  /** PickRelayExecutable lets the operator register a local ACP program outside PATH. */
  pickRelayExecutable(): Promise<string | null> {
    return call("AgentTools.PickRelayExecutable");
  },
  relayAction(action: unknown): Promise<unknown> {
    return call("AgentTools.RelayAction", action);
  },
  relayClient(request: ConnectionRequest): Promise<ConnectionStatus> {
    return call("AgentTools.RelayClient", request);
  },
  relayDetail(turn: string): Promise<unknown> {
    return call("AgentTools.RelayDetail", turn);
  },
  /** RelayEditors reports the routes each editor starts through ACP Link. */
  relayEditors(): Promise<EditorStatus[]> {
    return call("AgentTools.RelayEditors");
  },
  relayHistory(filter: string, before: string): Promise<unknown> {
    return call("AgentTools.RelayHistory", filter, before);
  },
  /**
   * RelayLauncher installs the launcher another ACP client starts as
   * `<path> --instance <instance> stdio <route>`.
   */
  relayLauncher(): Promise<StdioLauncher> {
    return call("AgentTools.RelayLauncher");
  },
  relayStatus(): Promise<unknown> {
    return call("AgentTools.RelayStatus");
  },
  /**
   * UninstallAgentDebug removes every install. It also reaches recorded WSL
   * distributions that are stopped, starting them, so no skill is left
   * pointing at the removed CLI.
   */
  uninstallAgentDebug(): Promise<void> {
    return call("AgentTools.UninstallAgentDebug");
  },
} as const;

/** ProviderImport confirms the provider an astrlink:// link describes. */
export const ProviderImport = {
  /**
   * ConfirmProviderImport creates the linked provider from what the dialog
   * filled in.
   */
  confirmProviderImport(id: string, input: unknown): Promise<ServiceRecord> {
    return call("ProviderImport.ConfirmProviderImport", id, input);
  },
  /** DismissProviderImport drops the link id and its key. */
  dismissProviderImport(id: string): Promise<void> {
    return call("ProviderImport.DismissProviderImport", id);
  },
  /** PendingProviderImport is the link waiting for the user, if any. */
  pendingProviderImport(): Promise<unknown | null> {
    return call("ProviderImport.PendingProviderImport");
  },
} as const;

/**
 * LocalImport imports the providers the agent tools on this computer
 * already use.
 */
export const LocalImport = {
  /** ConfirmLocalImport creates a found provider with the key the read found. */
  confirmLocalImport(
    session: string,
    candidate: string,
    input: unknown,
  ): Promise<ServiceRecord> {
    return call("LocalImport.ConfirmLocalImport", session, candidate, input);
  },
  /** DismissLocalImport ends the import and drops every key it read. */
  dismissLocalImport(session: string): Promise<void> {
    return call("LocalImport.DismissLocalImport", session);
  },
  /**
   * LocalImportSources locates the tools' config files without opening any
   * of them, and starts a new import that replaces any earlier one.
   */
  localImportSources(): Promise<Opened> {
    return call("LocalImport.LocalImportSources");
  },
  /**
   * ProbeLocalImportModels is the one model-list request a found provider
   * gets before it is created.
   */
  probeLocalImportModels(
    session: string,
    candidate: string,
    input: unknown,
  ): Promise<unknown> {
    return call(
      "LocalImport.ProbeLocalImportModels",
      session,
      candidate,
      input,
    );
  },
  /**
   * ReadLocalImport reads the checked sources. The result names keys only by
   * hint.
   */
  readLocalImport(session: string, sources: string[]): Promise<ReadResult> {
    return call("LocalImport.ReadLocalImport", session, sources);
  },
} as const;

/**
 * LocalClients checks and updates the AI clients installed on this
 * computer and in WSL.
 */
export const LocalClients = {
  /** LocalClientStatus is the latest status. */
  localClientStatus(): Promise<ClientSnapshot> {
    return call("LocalClients.LocalClientStatus");
  },
  /** RefreshLocalClients checks every client for updates in the background. */
  refreshLocalClients(): Promise<ClientSnapshot> {
    return call("LocalClients.RefreshLocalClients");
  },
  /**
   * RepairLocalClients puts back or reinstalls targets whose installation no
   * longer starts.
   */
  repairLocalClients(targets: ClientTarget[]): Promise<ClientSnapshot> {
    return call("LocalClients.RepairLocalClients", targets);
  },
  /** UpdateLocalClients updates targets in the background. */
  updateLocalClients(targets: ClientTarget[]): Promise<ClientSnapshot> {
    return call("LocalClients.UpdateLocalClients", targets);
  },
} as const;

/**
 * Terminal opens a terminal running Claude Code or Codex through one
 * provider.
 */
export const Terminal = {
  /** ListTerminalApps lists the terminals installed here. */
  listTerminalApps(): Promise<TerminalChoice[]> {
    return call("Terminal.ListTerminalApps");
  },
  /**
   * OpenServiceTerminal opens request.Terminal in request.Directory running
   * the client through one provider. The session uses the token the client
   * is set up with here, or the first token when AstrLink has not set the
   * client up.
   */
  openServiceTerminal(request: ServiceTerminalRequest): Promise<void> {
    return call("Terminal.OpenServiceTerminal", request);
  },
  /**
   * PickTerminalDirectory asks for the folder a terminal opens in, starting
   * at start when it is one. It returns nil when the operator canceled.
   */
  pickTerminalDirectory(start: string | null): Promise<string | null> {
    return call("Terminal.PickTerminalDirectory", start);
  },
} as const;

/**
 * Release is the service of app and privacy model updates
 * (src/native-host/commands-release.ts). Checks, downloads and installs
 * outlive the page that asked for them.
 */
export const Release = {
  /** AppUpdateHistory lists the versions skipped on the way to the offered update. */
  appUpdateHistory(version: string): Promise<ReleaseInfo[]> {
    return call("Release.AppUpdateHistory", version);
  },
  /** AppUpdateStatus is the app update state. */
  appUpdateStatus(): Promise<UpdateSnapshot> {
    return call("Release.AppUpdateStatus");
  },
  /** CheckAppUpdate looks for an update now. */
  checkAppUpdate(): Promise<UpdateSnapshot> {
    return call("Release.CheckAppUpdate");
  },
  /** Override the source for this download only, or use the saved preference. */
  downloadAppUpdate(source: DownloadSource | null): Promise<UpdateSnapshot> {
    return call("Release.DownloadAppUpdate", source);
  },
  /**
   * InstallAppUpdate stops Core, installs the update and starts the new
   * version.
   */
  installAppUpdate(): Promise<UpdateSnapshot> {
    return call("Release.InstallAppUpdate");
  },
  /** PrivacyModelUpdateStatus is the privacy model reminder, null without one. */
  privacyModelUpdateStatus(): Promise<PrivacyModelUpdate | null> {
    return call("Release.PrivacyModelUpdateStatus");
  },
  /** UpdateUpdatePreferences saves the update settings of About. */
  updateUpdatePreferences(input: unknown): Promise<UpdateSnapshot> {
    return call("Release.UpdateUpdatePreferences", input);
  },
} as const;

// ---- Events ----

/** Events sent by the Go side. Subscribe with `events.name.on(listener)`. */
export const events = {
  connectSnapshotChanged: event<ConnectSnapshot>("connect-snapshot-changed"),
  credentialBrokerChanged: event<unknown>("credential-broker-changed"),
  /** AppUpdateStatus carries the update snapshot to the main window. */
  appUpdateStatus: event<unknown>("app-update-status"),
  /** PrivacyModelUpdate tells the main window of a new privacy model release. */
  privacyModelUpdate: event<unknown>("privacy-model-update"),
  /** ProviderImport tells the main window an astrlink:// import is pending. */
  providerImport: event<unknown>("provider-import"),
  /** TrayNavigate asks the main window to take the page the tray chose. */
  trayNavigate: event<{}>("tray:navigate"),
  petVisibilityChanged: event<PetVisibility>("pet-visibility-changed"),
  /** TrajectoryInspectorSelect hands an inspector window its selection. */
  trajectoryInspectorSelect: event<unknown>("trajectory-inspector:select"),
  /**
   * RawSealingChanged tells every window the raw content was unlocked,
   * locked or its key changed.
   */
  rawSealingChanged: event<{}>("raw-sealing-changed"),
  /** LocalClientStatus carries the local AI clients' version snapshot. */
  localClientStatus: event<unknown>("local-client-status"),
  /** ACPPermissions carries how many permission requests wait in ACP Link. */
  acpPermissions: event<number>("acp-permissions"),
  /** DisplayCurrencyChanged carries the currency amounts are shown in. */
  displayCurrencyChanged: event<unknown>("display-currency-changed"),
  /**
   * QuotaDisplayModeChanged carries whether quotas show what is used or
   * what remains.
   */
  quotaDisplayModeChanged: event<string>("quota-display-mode-changed"),
  quotaPanelHotkeyChanged: event<HotkeyStatus>("quota-panel-hotkey-changed"),
  /** ThemePreferenceChanged carries the theme the user chose. */
  themePreferenceChanged: event<string>("theme-preference-changed"),
  /**
   * PluginApprovalFinished tells every window that the user decided the
   * plugin change waiting in the plugin confirmation window.
   */
  pluginApprovalFinished: event<PluginApprovalFinished>(
    "plugin-approval-finished",
  ),
  /**
   * WindowResized tells a window's page that it was resized, maximized or
   * went into or out of full screen, so a custom title bar reads its
   * state again (getCurrentWindow().onResized).
   */
  windowResized: event<{}>("window:resized"),
} as const;
