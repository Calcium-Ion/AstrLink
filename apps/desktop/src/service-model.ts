import droidCatalog from "../../../core/droidcatalog/models.json";
import type { ConversionEngineSnapshot } from "./service-presets";
import {
  parseServiceProxy,
  type ServiceProxy,
  type ServiceProxyInput,
} from "./service-proxy-model";
import {
  maxModelRedirects,
  parseFailurePolicy,
  parseModelRedirects,
  type BuiltinModelRedirect,
  type FailurePolicy,
  type ModelRedirect,
} from "./failure-policy-model";
import { i18n } from "./i18n";
import type {
  SubscriptionError,
  SubscriptionMode,
  SubscriptionProvider,
  SubscriptionStatus,
} from "./subscription-model";

export type HTTPServiceKind =
  | "opencode_go"
  | "opencode_zen"
  | "kimi_coding"
  | "glm_coding"
  | "minimax_coding"
  | "newapi"
  | "magpie"
  | "openai"
  | "anthropic"
  | "gemini"
  | "vertex"
  | "deepseek"
  | "qwen"
  | "moonshot"
  | "glm"
  | "minimax"
  | "doubao"
  | "xai"
  | "openai_compatible"
  | "custom"
  /** A provider a plugin adapts; Service.plugin names the plugin. */
  | "plugin";

export type ServiceAuthScheme =
  | "none"
  | "bearer"
  | "anthropic_api_key"
  | "google_api_key"
  | "google_service_account"
  | "custom_header";

export interface ServiceAuth {
  scheme: ServiceAuthScheme;
  header_name?: string;
}

export interface ServiceCapability {
  protocol: string;
  mode: "native" | "delegated";
  streaming: boolean;
  convert_to?: string;
}

/** Formats a model's upstream format can name. Mirrors contract modelFormats. */
export const modelFormats = [
  "openai.responses",
  "anthropic.messages",
  "openai.chat",
  "google.generate_content",
] as const;

export type ModelFormat = (typeof modelFormats)[number];

/**
 * One model's upstream format. Mirrors contract.ModelProtocol. A request
 * entering on any of the four formats is converted to it, or passes through
 * when it already uses it.
 */
export interface ModelProtocol {
  model: string;
  protocol: ModelFormat;
}

/** Product names of the formats, the same in every language. */
export const modelFormatLabels: Readonly<Record<ModelFormat, string>> = {
  "openai.responses": "Responses",
  "anthropic.messages": "Messages",
  "openai.chat": "Chat",
  "google.generate_content": "Gemini",
};

export function isModelFormat(value: unknown): value is ModelFormat {
  return (
    typeof value === "string" &&
    (modelFormats as readonly string[]).includes(value)
  );
}

/** Prefer advertised, non-discouraged edges to an actual upstream protocol. */
export function bestConversionTarget(
  from: string,
  upstreamProtocols: readonly string[],
  engine?: ConversionEngineSnapshot | null,
  streaming = false,
): string | undefined {
  if (engine?.available !== true) return undefined;
  const preference = [
    "openai.responses",
    "openai.chat",
    "anthropic.messages",
    "google.generate_content",
  ];
  return engine.edges
    .filter(
      (edge) =>
        edge.from === from &&
        edge.to !== from &&
        (!streaming || edge.streaming) &&
        preference.includes(edge.to) &&
        upstreamProtocols.includes(edge.to) &&
        edge.quality !== "discouraged",
    )
    .sort(
      (a, b) =>
        Number(b.quality === "good") - Number(a.quality === "good") ||
        preference.indexOf(a.to) - preference.indexOf(b.to),
    )[0]?.to;
}

export type ModelDiscoveryProtocol = "openai.models" | "google.models";

export type SubscriptionServiceKind =
  | "codex_subscription"
  | "claude_subscription"
  | "grok_subscription"
  | "antigravity_subscription"
  | "copilot_subscription"
  | "droid_subscription";
export type ServiceKind = SubscriptionServiceKind | HTTPServiceKind;

/** Provider owning each subscription kind; mirrors contract.ServiceKind.SubscriptionProvider. */
export const subscriptionKindProviders: Record<
  SubscriptionServiceKind,
  SubscriptionProvider
> = {
  codex_subscription: "openai_codex",
  claude_subscription: "claude_code",
  grok_subscription: "xai_grok",
  antigravity_subscription: "antigravity",
  copilot_subscription: "github_copilot",
  droid_subscription: "factory_droid",
};

/** Fixed native capabilities; mirrors contract.SubscriptionProvider.Capabilities. */
export const subscriptionNativeCapabilities: Record<
  SubscriptionServiceKind,
  readonly ServiceCapability[]
> = {
  codex_subscription: [
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.responses.compact", mode: "native", streaming: false },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
  claude_subscription: [
    { protocol: "anthropic.messages", mode: "native", streaming: true },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
  antigravity_subscription: [
    { protocol: "google.generate_content", mode: "native", streaming: true },
    { protocol: "google.models", mode: "native", streaming: false },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
  grok_subscription: [
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
  copilot_subscription: [
    { protocol: "anthropic.messages", mode: "native", streaming: true },
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
  droid_subscription: [
    { protocol: "anthropic.messages", mode: "native", streaming: true },
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
    { protocol: "openai.models", mode: "native", streaming: false },
  ],
};

/**
 * The only upstream protocols a local conversion may emit for each
 * subscription; mirrors contract.SubscriptionProvider.ConversionTargets.
 */
export const subscriptionConversionTargets: Record<
  SubscriptionServiceKind,
  readonly string[]
> = {
  codex_subscription: ["openai.responses"],
  claude_subscription: ["anthropic.messages"],
  grok_subscription: ["openai.responses", "openai.chat"],
  antigravity_subscription: ["google.generate_content"],
  copilot_subscription: [
    "anthropic.messages",
    "openai.responses",
    "openai.chat",
  ],
  droid_subscription: ["anthropic.messages", "openai.responses", "openai.chat"],
};

export const subscriptionKinds = Object.keys(
  subscriptionKindProviders,
) as readonly SubscriptionServiceKind[];

export function isSubscriptionKind(
  kind: unknown,
): kind is SubscriptionServiceKind {
  return (
    typeof kind === "string" && Object.hasOwn(subscriptionKindProviders, kind)
  );
}

/**
 * API-key services whose provider publishes a first-party quota route
 * (mirrors core codingplan.Supports): the coding plans, plus New API, whose
 * keys carry their own prepaid quota. OpenCode Zen is pay-as-you-go and has
 * no usage API, so it is deliberately absent.
 */
export const codingPlanUsageKinds: ReadonlySet<ServiceKind> =
  new Set<ServiceKind>([
    "opencode_go",
    "kimi_coding",
    "glm_coding",
    "minimax_coding",
    "newapi",
  ]);

/** True when the service row can show a live plan quota meter. */
export function hasPlanUsage(service: {
  kind: ServiceKind;
  subscription?: { status: SubscriptionStatus } | null;
  http?: unknown;
}): boolean {
  if (service.subscription) return service.subscription.status === "connected";
  return codingPlanUsageKinds.has(service.kind) && service.http != null;
}

export interface VertexConnection {
  project_id: string;
  location: string;
}

export function vertexBaseURL(location: string): string {
  if (location === "global") return "https://aiplatform.googleapis.com";
  if (location === "us" || location === "eu")
    return `https://aiplatform.${location}.rep.googleapis.com`;
  return `https://${location}-aiplatform.googleapis.com`;
}

export function vertexLocation(baseURL: string): string {
  try {
    const host = new URL(baseURL).hostname;
    const multiRegion = /^aiplatform\.(us|eu)\.rep\.googleapis\.com$/.exec(
      host,
    );
    if (multiRegion) return multiRegion[1];
    return (
      /^([a-z]+-[a-z]+[0-9]+)-aiplatform\.googleapis\.com$/.exec(host)?.[1] ??
      "global"
    );
  } catch {
    return "global";
  }
}

export function serviceAccountSummary(
  secret: string,
): { email: string; project: string } | null {
  try {
    const key = JSON.parse(secret);
    if (
      key?.type === "service_account" &&
      typeof key.project_id === "string" &&
      key.project_id &&
      typeof key.client_email === "string" &&
      key.client_email &&
      typeof key.private_key === "string" &&
      key.private_key
    )
      return { email: key.client_email, project: key.project_id };
  } catch {
    /* An incomplete key stays editable. */
  }
  return null;
}

export function validVertexConnection(vertex: VertexConnection): boolean {
  return (
    vertex.project_id.length <= 254 &&
    /^(?:(?:[a-z0-9.-]+:)?[a-z][a-z0-9-]{4,28}[a-z0-9]|[0-9]{1,20})$/.test(
      vertex.project_id,
    ) &&
    vertex.location.length <= 64 &&
    /^(?:global|us|eu|[a-z]+-[a-z]+[0-9]+)$/.test(vertex.location)
  );
}

export type KeyRotationStrategy = "priority" | "round_robin" | "sticky";

export type ServiceKeyRiskState = "suspended";

export type ServiceKeyRiskCode =
  | "invalid_api_key"
  | "insufficient_quota"
  | "auth_forbidden"
  | "payment_required";

export interface ServiceKeyRisk {
  state: ServiceKeyRiskState;
  code: ServiceKeyRiskCode;
  message?: string;
  http_status?: number;
  observed_at: string;
}

export interface ServiceKey {
  id: string;
  label?: string;
  enabled: boolean;
  credential_ref?: string;
  /** Saved key's last characters ("…a1b2"); only on operator reads. */
  credential_hint?: string;
  /** Active in-memory rate-limit cooldown deadline for this key, if any. */
  cooldown_until?: string;
  risk?: ServiceKeyRisk;
}

export interface ServiceKeyInput {
  id?: string;
  label?: string;
  enabled?: boolean;
  secret?: string;
  keep_single_credential?: boolean;
  clear_risk?: boolean;
}

export interface HTTPServiceConnection {
  base_url: string;
  auth: ServiceAuth;
  credential_ref?: string;
  vertex?: VertexConnection;
  model_list_path?: string;
  /** Saved key's last characters ("…a1b2"); only on a single-service read. */
  credential_hint?: string;
  key_strategy?: KeyRotationStrategy;
  keys?: ServiceKey[];
}

export interface SubscriptionServiceConnection {
  provider: SubscriptionProvider;
  status: SubscriptionStatus;
  account_hint?: string;
  provider_account_id?: string;
  /** Claude only; absent on accounts created before modes existed (legacy). */
  mode?: SubscriptionMode;
  credential_ref?: string;
  authorization_boundary?: string;
  token_expires_at?: string;
  last_refresh_at?: string;
  last_error?: SubscriptionError;
  risk?: SubscriptionRisk;
}

/**
 * `suspended` keeps the account out of scheduling until the user clears it;
 * `cooling` resumes automatically at `paused_until`.
 */
export type SubscriptionRiskState = "suspended" | "cooling";

/** Current upstream risk signal of a subscription account; mirrors contract SubscriptionRisk. */
export interface SubscriptionRisk {
  state: SubscriptionRiskState;
  code: string;
  message?: string;
  http_status?: number;
  observed_at: string;
  paused_until?: string;
  occurrences?: number;
}

export type SubscriptionRiskEventKind = SubscriptionRiskState | "cleared";

/** One entry of a subscription's risk history; mirrors contract SubscriptionRiskEvent. */
export interface SubscriptionRiskEvent {
  id: number;
  service_id: string;
  kind: SubscriptionRiskEventKind;
  code?: string;
  message?: string;
  http_status?: number;
  observed_at: string;
  paused_until?: string;
}

export interface Service {
  proxy?: ServiceProxy;
  responses_websocket_enabled?: boolean;
  /** Requests to this provider skip the privacy policy; omitted when false. */
  privacy_trusted?: boolean;
  /** This provider's own redirects; routing keeps the requested model. */
  model_redirects?: ModelRedirect[];
  /** Models pinned to an upstream format, sorted by model. Omitted when empty. */
  model_protocols?: ModelProtocol[];
  failure_policy?: FailurePolicy;
  id: string;
  name: string;
  kind: ServiceKind;
  enabled: boolean;
  models: string[];
  capabilities: ServiceCapability[];
  http?: HTTPServiceConnection;
  subscription?: SubscriptionServiceConnection;
  /** The plugin that adapts a provider of kind plugin. */
  plugin?: ServicePlugin;
  created_at: string;
  updated_at: string;
}

/** A plugin that adapts a provider, and which of its providers this is. */
export interface ServicePlugin {
  key: string;
  provider: string;
  /** new_api for a task plugin's provider that is another new-api gateway with the plugin installed. */
  upstream?: "new_api";
  /** What a task plugin reads as the provider's own settings, such as vertexRegion. */
  settings?: Record<string, unknown>;
}

export type RoutableService = Pick<
  Service,
  | "id"
  | "name"
  | "kind"
  | "enabled"
  | "models"
  | "capabilities"
  | "failure_policy"
  | "http"
  | "subscription"
  | "model_redirects"
>;

export interface ServicePage {
  items: Service[];
  next_cursor: string | null;
}

export interface ServiceRecord {
  service: Service;
  etag: string;
}

export type SubscriptionServiceCreateInput = {
  proxy?: ServiceProxyInput | null;
  responses_websocket_enabled?: boolean;
  privacy_trusted?: boolean;
  model_redirects?: ModelRedirect[];
  model_protocols?: ModelProtocol[];
  claude_model_aliases_enabled?: boolean;
  failure_policy?: FailurePolicy;
  name: string;
  kind: SubscriptionServiceKind;
  /** Claude only; Core defaults new Claude accounts to official. */
  subscription_mode?: SubscriptionMode;
  enabled?: boolean;
  models?: string[];
  capabilities?: ServiceCapability[];
};

export type HTTPServiceCreateInput = {
  proxy?: ServiceProxyInput | null;
  responses_websocket_enabled?: boolean;
  privacy_trusted?: boolean;
  model_redirects?: ModelRedirect[];
  model_protocols?: ModelProtocol[];
  claude_model_aliases_enabled?: boolean;
  failure_policy?: FailurePolicy;
  name: string;
  kind: HTTPServiceKind;
  enabled?: boolean;
  models?: string[];
  http: {
    base_url: string;
    auth: ServiceAuth;
    credential?: { secret: string };
    vertex?: VertexConnection;
    model_list_path?: string;
    key_strategy?: KeyRotationStrategy;
    keys?: ServiceKeyInput[];
  };
  capabilities: ServiceCapability[];
  /** Required for kind plugin. */
  plugin?: ServicePlugin;
};

export type ServiceCreateInput =
  | SubscriptionServiceCreateInput
  | HTTPServiceCreateInput;

export type ServicePatchInput = {
  proxy?: ServiceProxyInput | null;
  responses_websocket_enabled?: boolean;
  privacy_trusted?: boolean;
  model_redirects?: ModelRedirect[];
  /** Replaces the whole table. `[]` clears it. */
  model_protocols?: ModelProtocol[];
  failure_policy?: FailurePolicy | null;
  name?: string;
  enabled?: boolean;
  models?: string[];
  http?: {
    base_url?: string;
    auth?: ServiceAuth;
    credential?: { secret: string } | null;
    vertex?: VertexConnection | null;
    model_list_path?: string | null;
    key_strategy?: KeyRotationStrategy | null;
    keys?: ServiceKeyInput[] | null;
  };
  capabilities?: ServiceCapability[];
};

export interface ServiceModelProbe {
  service_id?: string;
  protocol: ModelDiscoveryProtocol;
  model_ids: string[];
  /** Formats the upstream list names for models that offer exactly one. */
  model_protocols?: ModelProtocol[];
}

export interface DraftServiceModelProbeInput {
  proxy?: ServiceProxyInput | null;
  service_id?: string;
  kind: HTTPServiceKind;
  http: HTTPServiceCreateInput["http"];
  protocol: ModelDiscoveryProtocol;
}

type JsonObject = Record<string, unknown>;

const resourceIDPattern = /^[a-z][a-z0-9_-]{2,95}$/;
const protocolIDPattern = /^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$/;
const headerNamePattern = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
const localCredentialRefPattern = /^local:\/\/service\/[a-z][a-z0-9_-]{2,95}$/;
const serviceKeyIDPattern = /^[A-Za-z0-9_-]{3,64}$/;
const localServiceKeyCredentialRefPattern =
  /^local:\/\/service\/[a-z][a-z0-9_-]{2,95}\/key\/[A-Za-z0-9_-]{3,64}$/;
const keyRotationStrategies = new Set<KeyRotationStrategy>([
  "priority",
  "round_robin",
  "sticky",
]);
const serviceKeyRiskCodes = new Set<ServiceKeyRiskCode>([
  "invalid_api_key",
  "insufficient_quota",
  "auth_forbidden",
  "payment_required",
]);
// Accounts keep their OAuth tokens sealed in Core's database; accounts not
// migrated yet still name the OS keystore.
const subscriptionCredentialRefPattern =
  /^local:\/\/subscription\/[a-z][a-z0-9_-]{2,95}$/;
const keyringCredentialRefPattern =
  /^keyring:\/\/[A-Za-z0-9._~-]+\/[A-Za-z0-9._~!$&'()*+,;=:@/-]*[A-Za-z0-9._~!$&'()*+,;=:@-]$/;
const rfc3339Pattern =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/;
const etagPattern = /^"sha256:[0-9a-f]{64}"$/;
const errorCodePattern = /^[a-z][a-z0-9_]{1,63}$/;
const credentialLeakPattern =
  /(?:Bearer\s+[A-Za-z0-9._~+/=-]{12,}|code_verifier=[A-Za-z0-9._~-]{20,}|eyJ[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{10,})/i;

const httpKinds = new Set<HTTPServiceKind>([
  "opencode_go",
  "opencode_zen",
  "kimi_coding",
  "glm_coding",
  "minimax_coding",
  "newapi",
  "magpie",
  "openai",
  "anthropic",
  "gemini",
  "vertex",
  "deepseek",
  "qwen",
  "moonshot",
  "glm",
  "minimax",
  "doubao",
  "xai",
  "openai_compatible",
  "custom",
  "plugin",
]);
const authSchemes = new Set<ServiceAuthScheme>([
  "none",
  "bearer",
  "anthropic_api_key",
  "google_api_key",
  "google_service_account",
  "custom_header",
]);
const subscriptionStatuses = new Set<SubscriptionStatus>([
  "disconnected",
  "authorizing",
  "connected",
  "needs_reauth",
  "error",
]);

function invalid(path: string, message: string): never {
  throw new Error(`Invalid Service IPC response at ${path}: ${message}`);
}

function objectAt(value: unknown, path: string): JsonObject {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return invalid(path, "expected an object");
  }
  return value as JsonObject;
}

function keysAt(
  object: JsonObject,
  required: readonly string[],
  optional: readonly string[],
  path: string,
): void {
  const allowed = new Set([...required, ...optional]);
  for (const key of Object.keys(object)) {
    if (!allowed.has(key)) invalid(`${path}.${key}`, "unexpected field");
  }
  for (const key of required) {
    if (!Object.hasOwn(object, key)) invalid(`${path}.${key}`, "missing field");
  }
}

function stringAt(
  value: unknown,
  path: string,
  min: number,
  max: number,
): string {
  if (typeof value !== "string") {
    return invalid(path, `expected ${min} to ${max} characters`);
  }
  const length = [...value].length;
  if (length < min || length > max) {
    return invalid(path, `expected ${min} to ${max} characters`);
  }
  return value;
}

function timestampAt(value: unknown, path: string): string {
  const timestamp = stringAt(value, path, 20, 64);
  if (!rfc3339Pattern.test(timestamp) || Number.isNaN(Date.parse(timestamp))) {
    invalid(path, "expected an RFC 3339 timestamp");
  }
  return timestamp;
}

function parseAuth(value: unknown, path: string): ServiceAuth {
  const auth = objectAt(value, path);
  keysAt(auth, ["scheme"], ["header_name"], path);
  if (
    typeof auth.scheme !== "string" ||
    !authSchemes.has(auth.scheme as ServiceAuthScheme)
  ) {
    invalid(`${path}.scheme`, "unknown authentication scheme");
  }
  const scheme = auth.scheme as ServiceAuthScheme;
  if (scheme === "custom_header") {
    const headerName = stringAt(
      auth.header_name,
      `${path}.header_name`,
      1,
      128,
    );
    if (!headerNamePattern.test(headerName)) {
      invalid(`${path}.header_name`, "invalid header name");
    }
    return { scheme, header_name: headerName };
  }
  if (Object.hasOwn(auth, "header_name")) {
    invalid(`${path}.header_name`, "only custom_header may set header_name");
  }
  return { scheme };
}

function parseCapability(value: unknown, path: string): ServiceCapability {
  const capability = objectAt(value, path);
  keysAt(capability, ["protocol", "mode", "streaming"], ["convert_to"], path);
  const protocol = stringAt(capability.protocol, `${path}.protocol`, 3, 96);
  if (!protocolIDPattern.test(protocol))
    invalid(`${path}.protocol`, "invalid protocol ID");
  if (capability.mode !== "native" && capability.mode !== "delegated") {
    invalid(`${path}.mode`, "unknown capability mode");
  }
  if (typeof capability.streaming !== "boolean") {
    invalid(`${path}.streaming`, "expected a boolean");
  }
  const parsed: ServiceCapability = {
    protocol,
    mode: capability.mode,
    streaming: capability.streaming,
  };
  if (Object.hasOwn(capability, "convert_to")) {
    const convertTo = stringAt(
      capability.convert_to,
      `${path}.convert_to`,
      3,
      96,
    );
    if (!protocolIDPattern.test(convertTo)) {
      invalid(`${path}.convert_to`, "invalid protocol ID");
    }
    if (convertTo === protocol) {
      invalid(`${path}.convert_to`, "must change protocol");
    }
    parsed.convert_to = convertTo;
  }
  return parsed;
}

function parseModels(value: unknown, path: string, maximum = 2_000): string[] {
  if (!Array.isArray(value) || value.length > maximum) {
    return invalid(path, `expected an array with at most ${maximum} items`);
  }
  const models = value.map((model, index) =>
    stringAt(model, `${path}[${index}]`, 1, 256),
  );
  if (new Set(models).size !== models.length) invalid(path, "duplicate model");
  return models;
}

function parseModelProtocols(
  value: unknown,
  path: string,
  maximum: number,
): ModelProtocol[] {
  if (!Array.isArray(value) || value.length > maximum) {
    return invalid(path, `expected an array with at most ${maximum} items`);
  }
  const seen = new Set<string>();
  return value.map((item, index) => {
    const entryPath = `${path}[${index}]`;
    const entry = objectAt(item, entryPath);
    keysAt(entry, ["model", "protocol"], [], entryPath);
    const model = stringAt(entry.model, `${entryPath}.model`, 1, 256);
    if (seen.has(model)) invalid(`${entryPath}.model`, "duplicate model");
    seen.add(model);
    if (!isModelFormat(entry.protocol)) {
      invalid(`${entryPath}.protocol`, "unknown upstream format");
    }
    return { model, protocol: entry.protocol };
  });
}

function parseServiceKeyRisk(value: unknown, path: string): ServiceKeyRisk {
  const risk = objectAt(value, path);
  keysAt(
    risk,
    ["state", "code", "observed_at"],
    ["message", "http_status"],
    path,
  );
  const state = stringAt(risk.state, `${path}.state`, 1, 32);
  if (state !== "suspended") {
    invalid(`${path}.state`, "must be suspended");
  }
  const code = stringAt(risk.code, `${path}.code`, 1, 64);
  if (!serviceKeyRiskCodes.has(code as ServiceKeyRiskCode)) {
    invalid(`${path}.code`, "unknown service key risk code");
  }
  const observedAt = timestampAt(risk.observed_at, `${path}.observed_at`);
  let message: string | undefined;
  if (Object.hasOwn(risk, "message")) {
    message = stringAt(risk.message, `${path}.message`, 0, 240);
    if (credentialLeakPattern.test(message)) {
      invalid(`${path}.message`, "must not contain credential material");
    }
  }
  let httpStatus: number | undefined;
  if (Object.hasOwn(risk, "http_status")) {
    if (
      typeof risk.http_status !== "number" ||
      !Number.isInteger(risk.http_status) ||
      risk.http_status < 100 ||
      risk.http_status > 599
    ) {
      invalid(`${path}.http_status`, "must be an HTTP status");
    }
    httpStatus = risk.http_status;
  }
  return {
    state: "suspended",
    code: code as ServiceKeyRiskCode,
    observed_at: observedAt,
    ...(message ? { message } : {}),
    ...(httpStatus !== undefined ? { http_status: httpStatus } : {}),
  };
}

function parseServiceKey(value: unknown, path: string): ServiceKey {
  const item = objectAt(value, path);
  keysAt(
    item,
    ["id", "enabled"],
    ["label", "credential_ref", "credential_hint", "cooldown_until", "risk"],
    path,
  );
  const id = stringAt(item.id, `${path}.id`, 3, 64);
  if (!serviceKeyIDPattern.test(id)) {
    invalid(`${path}.id`, "invalid service key id");
  }
  if (typeof item.enabled !== "boolean") {
    invalid(`${path}.enabled`, "must be a boolean");
  }
  const enabled = item.enabled;
  let label: string | undefined;
  if (Object.hasOwn(item, "label")) {
    label = stringAt(item.label, `${path}.label`, 0, 64);
  }
  let credentialRef: string | undefined;
  if (Object.hasOwn(item, "credential_ref")) {
    credentialRef = stringAt(
      item.credential_ref,
      `${path}.credential_ref`,
      1,
      512,
    );
    if (!localServiceKeyCredentialRefPattern.test(credentialRef)) {
      invalid(
        `${path}.credential_ref`,
        "must use local://service/<id>/key/<key_id>",
      );
    }
  }
  let credentialHint: string | undefined;
  if (Object.hasOwn(item, "credential_hint")) {
    credentialHint = stringAt(
      item.credential_hint,
      `${path}.credential_hint`,
      2,
      16,
    );
    if (!credentialHint.startsWith("…")) {
      invalid(`${path}.credential_hint`, "must be a saved-key display hint");
    }
  }
  let cooldownUntil: string | undefined;
  if (Object.hasOwn(item, "cooldown_until")) {
    cooldownUntil = timestampAt(item.cooldown_until, `${path}.cooldown_until`);
  }
  let risk: ServiceKeyRisk | undefined;
  if (Object.hasOwn(item, "risk")) {
    risk = parseServiceKeyRisk(item.risk, `${path}.risk`);
  }
  return {
    id,
    enabled,
    ...(label ? { label } : {}),
    ...(credentialRef ? { credential_ref: credentialRef } : {}),
    ...(credentialHint ? { credential_hint: credentialHint } : {}),
    ...(cooldownUntil ? { cooldown_until: cooldownUntil } : {}),
    ...(risk ? { risk } : {}),
  };
}

function parseHTTPConnection(
  value: unknown,
  path: string,
): HTTPServiceConnection {
  const connection = objectAt(value, path);
  keysAt(
    connection,
    ["base_url", "auth"],
    [
      "credential_ref",
      "model_list_path",
      "credential_hint",
      "vertex",
      "key_strategy",
      "keys",
    ],
    path,
  );
  const baseURL = stringAt(connection.base_url, `${path}.base_url`, 1, 2048);
  let parsed: URL;
  try {
    parsed = new URL(baseURL);
  } catch {
    return invalid(`${path}.base_url`, "invalid URL");
  }
  if (
    (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
    parsed.username !== "" ||
    parsed.password !== "" ||
    parsed.search !== "" ||
    parsed.hash !== ""
  ) {
    invalid(`${path}.base_url`, "unsafe upstream URL");
  }
  let credentialRef: string | undefined;
  if (Object.hasOwn(connection, "credential_ref")) {
    credentialRef = stringAt(
      connection.credential_ref,
      `${path}.credential_ref`,
      1,
      512,
    );
    if (!localCredentialRefPattern.test(credentialRef)) {
      invalid(`${path}.credential_ref`, "must use local://service/<id>");
    }
  }
  let modelListPath: string | undefined;
  if (Object.hasOwn(connection, "model_list_path")) {
    modelListPath = stringAt(
      connection.model_list_path,
      `${path}.model_list_path`,
      1,
      512,
    );
  }
  let credentialHint: string | undefined;
  if (Object.hasOwn(connection, "credential_hint")) {
    credentialHint = stringAt(
      connection.credential_hint,
      `${path}.credential_hint`,
      2,
      16,
    );
    if (!credentialRef || !credentialHint.startsWith("…")) {
      invalid(`${path}.credential_hint`, "must be a saved-key display hint");
    }
  }
  const auth = parseAuth(connection.auth, `${path}.auth`);
  let vertex: VertexConnection | undefined;
  if (Object.hasOwn(connection, "vertex")) {
    const value = objectAt(connection.vertex, `${path}.vertex`);
    keysAt(value, ["project_id", "location"], [], `${path}.vertex`);
    vertex = {
      project_id: stringAt(
        value.project_id,
        `${path}.vertex.project_id`,
        1,
        254,
      ),
      location: stringAt(value.location, `${path}.vertex.location`, 1, 64),
    };
    if (
      !validVertexConnection(vertex) ||
      baseURL !== vertexBaseURL(vertex.location) ||
      auth.scheme !== "google_service_account"
    )
      invalid(path, "invalid Vertex connection");
  }
  if (vertex && credentialHint)
    invalid(path, "Vertex credentials must not have a key hint");
  let keyStrategy: KeyRotationStrategy | undefined;
  if (Object.hasOwn(connection, "key_strategy")) {
    const rawStrategy = stringAt(
      connection.key_strategy,
      `${path}.key_strategy`,
      1,
      32,
    );
    if (!keyRotationStrategies.has(rawStrategy as KeyRotationStrategy)) {
      invalid(`${path}.key_strategy`, "unknown key rotation strategy");
    }
    keyStrategy = rawStrategy as KeyRotationStrategy;
  }
  let keys: ServiceKey[] | undefined;
  if (Object.hasOwn(connection, "keys")) {
    if (!Array.isArray(connection.keys) || connection.keys.length > 64) {
      invalid(`${path}.keys`, "must be an array of at most 64 keys");
    }
    keys = connection.keys.map((entry, index) =>
      parseServiceKey(entry, `${path}.keys[${index}]`),
    );
  }
  return {
    base_url: baseURL,
    auth,
    ...(vertex ? { vertex } : {}),
    ...(credentialRef ? { credential_ref: credentialRef } : {}),
    ...(modelListPath ? { model_list_path: modelListPath } : {}),
    ...(credentialHint ? { credential_hint: credentialHint } : {}),
    ...(keyStrategy ? { key_strategy: keyStrategy } : {}),
    ...(keys ? { keys } : {}),
  };
}

function parseSubscriptionError(
  value: unknown,
  path: string,
): SubscriptionError {
  const error = objectAt(value, path);
  keysAt(error, ["code", "message"], [], path);
  const code = stringAt(error.code, `${path}.code`, 2, 64);
  const message = stringAt(error.message, `${path}.message`, 1, 240);
  if (!errorCodePattern.test(code))
    invalid(`${path}.code`, "invalid error code");
  if (credentialLeakPattern.test(message)) {
    invalid(`${path}.message`, "must not contain credential material");
  }
  return { code, message };
}

const riskStates = new Set<SubscriptionRiskState>(["suspended", "cooling"]);
const riskEventKinds = new Set<SubscriptionRiskEventKind>([
  "suspended",
  "cooling",
  "cleared",
]);
const maxRiskEvents = 50;

function riskCodeAt(value: unknown, path: string): string {
  const code = stringAt(value, path, 2, 64);
  if (!errorCodePattern.test(code)) invalid(path, "invalid risk code");
  return code;
}

function riskMessageAt(value: unknown, path: string): string {
  const message = stringAt(value, path, 0, 240);
  if (credentialLeakPattern.test(message)) {
    invalid(path, "must not contain credential material");
  }
  return message;
}

function integerAt(
  value: unknown,
  path: string,
  min: number,
  max = Number.MAX_SAFE_INTEGER,
): number {
  if (
    typeof value !== "number" ||
    !Number.isSafeInteger(value) ||
    value < min ||
    value > max
  ) {
    return invalid(path, `expected an integer from ${min} to ${max}`);
  }
  return value;
}

function parseSubscriptionRisk(value: unknown, path: string): SubscriptionRisk {
  const risk = objectAt(value, path);
  keysAt(
    risk,
    ["state", "code", "observed_at"],
    ["message", "http_status", "paused_until", "occurrences"],
    path,
  );
  if (
    typeof risk.state !== "string" ||
    !riskStates.has(risk.state as SubscriptionRiskState)
  ) {
    invalid(`${path}.state`, "unknown risk state");
  }
  const state = risk.state as SubscriptionRiskState;
  const result: SubscriptionRisk = {
    state,
    code: riskCodeAt(risk.code, `${path}.code`),
    observed_at: timestampAt(risk.observed_at, `${path}.observed_at`),
  };
  if (Object.hasOwn(risk, "message")) {
    result.message = riskMessageAt(risk.message, `${path}.message`);
  }
  if (Object.hasOwn(risk, "http_status")) {
    result.http_status = integerAt(
      risk.http_status,
      `${path}.http_status`,
      100,
      599,
    );
  }
  if (state === "cooling") {
    result.paused_until = timestampAt(
      risk.paused_until,
      `${path}.paused_until`,
    );
  } else if (Object.hasOwn(risk, "paused_until")) {
    invalid(`${path}.paused_until`, "only cooling may set paused_until");
  }
  if (Object.hasOwn(risk, "occurrences")) {
    result.occurrences = integerAt(risk.occurrences, `${path}.occurrences`, 1);
  }
  return result;
}

function parseSubscriptionRiskEvent(
  value: unknown,
  path: string,
): SubscriptionRiskEvent {
  const event = objectAt(value, path);
  keysAt(
    event,
    ["id", "service_id", "kind", "observed_at"],
    ["code", "message", "http_status", "paused_until"],
    path,
  );
  const serviceID = stringAt(event.service_id, `${path}.service_id`, 3, 96);
  if (!resourceIDPattern.test(serviceID)) {
    invalid(`${path}.service_id`, "invalid resource ID");
  }
  if (
    typeof event.kind !== "string" ||
    !riskEventKinds.has(event.kind as SubscriptionRiskEventKind)
  ) {
    invalid(`${path}.kind`, "unknown risk event kind");
  }
  const result: SubscriptionRiskEvent = {
    id: integerAt(event.id, `${path}.id`, 1),
    service_id: serviceID,
    kind: event.kind as SubscriptionRiskEventKind,
    observed_at: timestampAt(event.observed_at, `${path}.observed_at`),
  };
  if (Object.hasOwn(event, "code")) {
    result.code = riskCodeAt(event.code, `${path}.code`);
  }
  if (Object.hasOwn(event, "message")) {
    result.message = riskMessageAt(event.message, `${path}.message`);
  }
  if (Object.hasOwn(event, "http_status")) {
    result.http_status = integerAt(
      event.http_status,
      `${path}.http_status`,
      100,
      599,
    );
  }
  if (Object.hasOwn(event, "paused_until")) {
    result.paused_until = timestampAt(
      event.paused_until,
      `${path}.paused_until`,
    );
  }
  return result;
}

/**
 * Parses GET /services/{id}/risk-events. When `serviceID` is given every
 * event must belong to that service, so a stale or crossed reply cannot
 * render another account's history.
 */
export function parseSubscriptionRiskEvents(
  value: unknown,
  serviceID?: string,
): SubscriptionRiskEvent[] {
  const page = objectAt(value, "$");
  keysAt(page, ["items"], [], "$");
  if (!Array.isArray(page.items) || page.items.length > maxRiskEvents) {
    return invalid(
      "$.items",
      `expected an array with at most ${maxRiskEvents} items`,
    );
  }
  return page.items.map((item, index) => {
    const event = parseSubscriptionRiskEvent(item, `$.items[${index}]`);
    if (serviceID !== undefined && event.service_id !== serviceID) {
      invalid(`$.items[${index}].service_id`, "belongs to another service");
    }
    return event;
  });
}

function parseSubscriptionConnection(
  value: unknown,
  path: string,
): SubscriptionServiceConnection {
  const subscription = objectAt(value, path);
  keysAt(
    subscription,
    ["provider", "status"],
    [
      "account_hint",
      "provider_account_id",
      "mode",
      "credential_ref",
      "authorization_boundary",
      "token_expires_at",
      "last_refresh_at",
      "last_error",
      "risk",
    ],
    path,
  );
  if (
    subscription.provider !== "openai_codex" &&
    subscription.provider !== "claude_code" &&
    subscription.provider !== "xai_grok" &&
    subscription.provider !== "antigravity" &&
    subscription.provider !== "github_copilot" &&
    subscription.provider !== "factory_droid"
  ) {
    invalid(`${path}.provider`, "unknown subscription provider");
  }
  if (
    typeof subscription.status !== "string" ||
    !subscriptionStatuses.has(subscription.status as SubscriptionStatus)
  ) {
    invalid(`${path}.status`, "unknown subscription status");
  }
  const status = subscription.status as SubscriptionStatus;
  const result: SubscriptionServiceConnection = {
    provider: subscription.provider,
    status,
  };
  if (Object.hasOwn(subscription, "mode")) {
    if (subscription.mode !== "legacy" && subscription.mode !== "official") {
      invalid(`${path}.mode`, "unknown subscription mode");
    }
    result.mode = subscription.mode;
  }
  for (const [field, max] of [
    ["account_hint", 128],
    ["provider_account_id", 256],
    ["authorization_boundary", 240],
  ] as const) {
    if (!Object.hasOwn(subscription, field)) continue;
    const text = stringAt(subscription[field], `${path}.${field}`, 1, max);
    if (credentialLeakPattern.test(text)) {
      invalid(`${path}.${field}`, "must not contain credential material");
    }
    result[field] = text;
  }
  if (Object.hasOwn(subscription, "credential_ref")) {
    const credentialRef = stringAt(
      subscription.credential_ref,
      `${path}.credential_ref`,
      1,
      512,
    );
    if (
      !subscriptionCredentialRefPattern.test(credentialRef) &&
      !keyringCredentialRefPattern.test(credentialRef)
    ) {
      invalid(
        `${path}.credential_ref`,
        "must use local://subscription/<id> or keyring://",
      );
    }
    result.credential_ref = credentialRef;
  }
  if (Object.hasOwn(subscription, "token_expires_at")) {
    result.token_expires_at = timestampAt(
      subscription.token_expires_at,
      `${path}.token_expires_at`,
    );
  }
  if (Object.hasOwn(subscription, "last_refresh_at")) {
    result.last_refresh_at = timestampAt(
      subscription.last_refresh_at,
      `${path}.last_refresh_at`,
    );
  }
  if (Object.hasOwn(subscription, "last_error")) {
    result.last_error = parseSubscriptionError(
      subscription.last_error,
      `${path}.last_error`,
    );
  }
  if (Object.hasOwn(subscription, "risk")) {
    result.risk = parseSubscriptionRisk(subscription.risk, `${path}.risk`);
  }
  return result;
}

const pluginKeyPattern = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const pluginNamePattern = /^[a-z][a-z0-9-]{0,31}$/;

function parseServicePlugin(value: unknown, path: string): ServicePlugin {
  const plugin = objectAt(value, path);
  keysAt(plugin, ["key", "provider"], ["upstream", "settings"], path);
  const key = stringAt(plugin.key, `${path}.key`, 1, 64);
  const provider = stringAt(plugin.provider, `${path}.provider`, 1, 32);
  if (!pluginKeyPattern.test(key) || !pluginNamePattern.test(provider))
    invalid(path, "invalid plugin provider");
  const parsed: ServicePlugin = { key, provider };
  if (plugin.upstream !== undefined) {
    if (plugin.upstream !== "new_api")
      invalid(`${path}.upstream`, "unknown upstream");
    parsed.upstream = "new_api";
  }
  if (plugin.settings !== undefined)
    parsed.settings = objectAt(plugin.settings, `${path}.settings`);
  return parsed;
}

export function parseService(value: unknown, path = "$"): Service {
  const service = objectAt(value, path);
  keysAt(
    service,
    [
      "id",
      "name",
      "kind",
      "enabled",
      "models",
      "capabilities",
      "created_at",
      "updated_at",
    ],
    [
      "http",
      "subscription",
      "failure_policy",
      "responses_websocket_enabled",
      "privacy_trusted",
      "model_redirects",
      "model_protocols",
      "proxy",
      "plugin",
    ],
    path,
  );
  const id = stringAt(service.id, `${path}.id`, 3, 96);
  if (!resourceIDPattern.test(id)) invalid(`${path}.id`, "invalid service ID");
  const name = stringAt(service.name, `${path}.name`, 1, 128);
  if (
    !isSubscriptionKind(service.kind) &&
    (typeof service.kind !== "string" ||
      !httpKinds.has(service.kind as HTTPServiceKind))
  ) {
    invalid(`${path}.kind`, "unknown service kind");
  }
  if (typeof service.enabled !== "boolean")
    invalid(`${path}.enabled`, "expected a boolean");
  if (
    Object.hasOwn(service, "responses_websocket_enabled") &&
    typeof service.responses_websocket_enabled !== "boolean"
  ) {
    invalid(`${path}.responses_websocket_enabled`, "expected a boolean");
  }
  const websocketSetting = Object.hasOwn(service, "responses_websocket_enabled")
    ? {
        responses_websocket_enabled:
          service.responses_websocket_enabled as boolean,
      }
    : {};
  if (
    Object.hasOwn(service, "privacy_trusted") &&
    typeof service.privacy_trusted !== "boolean"
  ) {
    invalid(`${path}.privacy_trusted`, "expected a boolean");
  }
  const trustSetting =
    service.privacy_trusted === true ? { privacy_trusted: true } : {};
  let modelRedirects: ModelRedirect[] = [];
  try {
    modelRedirects = parseModelRedirects(service.model_redirects);
  } catch {
    invalid(`${path}.model_redirects`, "invalid model redirects");
  }
  const redirectSettings =
    modelRedirects.length > 0 ? { model_redirects: modelRedirects } : {};
  const modelProtocols = Object.hasOwn(service, "model_protocols")
    ? parseModelProtocols(
        service.model_protocols,
        `${path}.model_protocols`,
        2_000,
      )
    : [];
  const protocolSettings =
    modelProtocols.length > 0 ? { model_protocols: modelProtocols } : {};
  const models = parseModels(service.models, `${path}.models`);
  if (!Array.isArray(service.capabilities)) {
    invalid(`${path}.capabilities`, "expected an array");
  }
  const capabilities = service.capabilities.map((capability, index) =>
    parseCapability(capability, `${path}.capabilities[${index}]`),
  );
  if (service.kind === "vertex") {
    const auth = parseHTTPConnection(service.http, `${path}.http`).auth.scheme;
    const formats: readonly string[] = serviceModelFormats("vertex", auth);
    if (modelProtocols.some((entry) => !formats.includes(entry.protocol)))
      invalid(`${path}.model_protocols`, "unsupported Vertex upstream format");
    for (const capability of capabilities) {
      if (
        (!isModelFormat(capability.protocol) &&
          capability.protocol !== "openai.models" &&
          capability.protocol !== "google.models") ||
        (capability.protocol === "openai.responses" &&
          !capability.convert_to) ||
        (auth === "google_api_key" &&
          isModelFormat(capability.protocol) &&
          (capability.convert_to ?? capability.protocol) !==
            "google.generate_content") ||
        (capability.convert_to && !formats.includes(capability.convert_to))
      )
        invalid(
          `${path}.capabilities`,
          "unsupported Vertex entry or conversion target",
        );
    }
  }
  const createdAt = timestampAt(service.created_at, `${path}.created_at`);
  const updatedAt = timestampAt(service.updated_at, `${path}.updated_at`);
  if (Date.parse(updatedAt) < Date.parse(createdAt)) {
    invalid(`${path}.updated_at`, "must not precede created_at");
  }

  if (isSubscriptionKind(service.kind)) {
    if (
      !Object.hasOwn(service, "subscription") ||
      Object.hasOwn(service, "http")
    ) {
      invalid(path, "subscription service requires only subscription");
    }
    const subscription = parseSubscriptionConnection(
      service.subscription,
      `${path}.subscription`,
    );
    if (subscription.provider !== subscriptionKindProviders[service.kind]) {
      invalid(
        `${path}.subscription.provider`,
        "provider does not match service kind",
      );
    }
    return {
      id,
      name,
      kind: service.kind,
      enabled: service.enabled,
      ...websocketSetting,
      ...trustSetting,
      ...redirectSettings,
      ...protocolSettings,
      ...(service.proxy !== undefined
        ? { proxy: parseServiceProxy(service.proxy, id) }
        : {}),
      models,
      capabilities,
      subscription,
      created_at: createdAt,
      updated_at: updatedAt,
      ...(Object.hasOwn(service, "failure_policy")
        ? {
            failure_policy: parseFailurePolicy(
              service.failure_policy,
              `${path}.failure_policy`,
            ),
          }
        : {}),
    };
  }
  if (
    !Object.hasOwn(service, "http") ||
    Object.hasOwn(service, "subscription")
  ) {
    invalid(path, "HTTP service requires only http");
  }
  const http = parseHTTPConnection(service.http, `${path}.http`);
  if (
    service.kind !== "vertex" &&
    (http.vertex || http.auth.scheme === "google_service_account")
  )
    invalid(path, "vertex configuration requires a Vertex service");
  if (
    service.kind === "vertex" &&
    !["google_service_account", "google_api_key"].includes(http.auth.scheme)
  )
    invalid(path, "Vertex requires a service account or Express API key");
  return {
    id,
    name,
    kind: service.kind as HTTPServiceKind,
    enabled: service.enabled,
    ...websocketSetting,
    ...trustSetting,
    ...redirectSettings,
    ...protocolSettings,
    ...(service.proxy !== undefined
      ? { proxy: parseServiceProxy(service.proxy, id) }
      : {}),
    models,
    capabilities,
    http,
    ...(service.kind === "plugin"
      ? { plugin: parseServicePlugin(service.plugin, `${path}.plugin`) }
      : {}),
    created_at: createdAt,
    updated_at: updatedAt,
    ...(Object.hasOwn(service, "failure_policy")
      ? {
          failure_policy: parseFailurePolicy(
            service.failure_policy,
            `${path}.failure_policy`,
          ),
        }
      : {}),
  };
}

export function parseServiceModelProbe(value: unknown): ServiceModelProbe {
  const probe = objectAt(value, "$");
  keysAt(
    probe,
    ["protocol", "model_ids"],
    ["service_id", "model_protocols"],
    "$",
  );
  if (
    probe.protocol !== "openai.models" &&
    probe.protocol !== "google.models"
  ) {
    invalid("$.protocol", "unknown model discovery protocol");
  }
  const result: ServiceModelProbe = {
    protocol: probe.protocol,
    model_ids: parseModels(probe.model_ids, "$.model_ids", 10_000),
  };
  if (Object.hasOwn(probe, "service_id")) {
    const serviceID = stringAt(probe.service_id, "$.service_id", 3, 96);
    if (!resourceIDPattern.test(serviceID))
      invalid("$.service_id", "invalid service ID");
    result.service_id = serviceID;
  }
  if (Object.hasOwn(probe, "model_protocols")) {
    const modelProtocols = parseModelProtocols(
      probe.model_protocols,
      "$.model_protocols",
      10_000,
    );
    if (modelProtocols.length > 0) result.model_protocols = modelProtocols;
  }
  return result;
}

export function parseServicePage(value: unknown): ServicePage {
  const page = objectAt(value, "$");
  keysAt(page, ["items", "next_cursor"], [], "$");
  if (!Array.isArray(page.items)) invalid("$.items", "expected an array");
  const nextCursor =
    page.next_cursor === null
      ? null
      : stringAt(page.next_cursor, "$.next_cursor", 1, 512);
  return {
    items: page.items.map((service, index) =>
      parseService(service, `$.items[${index}]`),
    ),
    next_cursor: nextCursor,
  };
}

export function parseServiceRecord(value: unknown): ServiceRecord {
  const record = objectAt(value, "$");
  keysAt(record, ["service", "etag"], [], "$");
  const etag = stringAt(record.etag, "$.etag", 3, 128);
  if (!etagPattern.test(etag)) invalid("$.etag", "invalid strong entity tag");
  return { service: parseService(record.service, "$.service"), etag };
}

export function serviceKindLabel(kind: ServiceKind): string {
  return i18n.t(`kind.${kind}`);
}

export function serviceStatusLabel(
  service: Service,
  now: Date = new Date(),
): string {
  if (!service.enabled) return i18n.t("common.disabled");
  if (!service.subscription) return i18n.t("common.enabled");
  const { last_error: lastError, status } = service.subscription;
  let label = i18n.t(`subscription.${status}`);
  if (status === "needs_reauth" && lastError?.message) {
    label = i18n.t("subscription.statusDetail", {
      status: label,
      detail: lastError.message,
    });
  }
  const risk = activeServiceRisk(service, now);
  if (!risk) return label;
  return i18n.t("subscription.statusWithRisk", {
    status: label,
    risk: subscriptionRiskLabel(risk.code, risk.state),
  });
}

/**
 * The risk that currently keeps a subscription out of scheduling. A cooling
 * risk whose `paused_until` has passed no longer applies: core resumes the
 * account on its own, so it is reported as inactive before the next refresh.
 */
export function activeServiceRisk(
  service: Pick<Service, "subscription">,
  now: Date,
): SubscriptionRisk | undefined {
  const risk = service.subscription?.risk;
  if (!risk) return undefined;
  if (risk.state === "suspended") return risk;
  const until = Date.parse(risk.paused_until ?? "");
  return Number.isFinite(until) && until > now.getTime() ? risk : undefined;
}

/** Human label for a risk code; unknown codes fall back to a state-level label. */
export function subscriptionRiskLabel(
  code: string | undefined,
  state: SubscriptionRiskEventKind,
): string {
  const key = `subscription.risk.${code ?? ""}`;
  if (code && errorCodePattern.test(code) && i18n.exists(key)) {
    return i18n.t(key);
  }
  if (state === "cleared") return i18n.t("services.riskEventCleared");
  return i18n.t(
    state === "suspended"
      ? "subscription.risk.genericSuspended"
      : "subscription.risk.genericCooling",
  );
}

export function supportsResponsesWebSocket(
  service: Pick<Service, "kind" | "capabilities" | "plugin">,
): boolean {
  // Copilot, Droid and Vertex do not expose native Responses WebSockets, and
  // a task plugin's provider answers Responses through its tasks.
  if (
    service.kind === "copilot_subscription" ||
    service.kind === "droid_subscription" ||
    service.kind === "vertex" ||
    service.plugin?.provider === "task"
  )
    return false;
  return (
    service.kind === "codex_subscription" ||
    service.capabilities.some(
      (capability) =>
        capability.protocol === "openai.responses" &&
        capability.streaming &&
        !capability.convert_to,
    )
  );
}

/**
 * Model ids Claude Code sends, mapped to the dotted ids GitHub Copilot lists,
 * newest first. Mirrors contract.ServiceKind.BuiltinModelRedirects.
 */
const copilotClaudeRedirects: readonly BuiltinModelRedirect[] = [
  ["claude-fable-5-2", "claude-fable-5.2"],
  ["claude-fable-5-1", "claude-fable-5.1"],
  ["claude-opus-5-5", "claude-opus-5.5"],
  ["claude-sonnet-5-5", "claude-sonnet-5.5"],
  ["claude-haiku-5-5", "claude-haiku-5.5"],
  ["claude-opus-4-8", "claude-opus-4.8"],
  ["claude-opus-4-6", "claude-opus-4.6"],
  ["claude-sonnet-4-6", "claude-sonnet-4.6"],
  ["claude-opus-4-5", "claude-opus-4.5"],
  ["claude-sonnet-4-5", "claude-sonnet-4.5"],
  ["claude-haiku-4-5", "claude-haiku-4.5"],
  ["claude-opus-4-1", "claude-opus-4.1"],
].map(([from, defaultTo]) => ({ from, defaultTo, defaultEnabled: true }));

/** Built-in redirect rows a provider of this kind applies until changed. */
export function serviceBuiltinRedirects(
  kind: ServiceKind,
): readonly BuiltinModelRedirect[] {
  return kind === "copilot_subscription" ? copilotClaudeRedirects : [];
}

const dottedClaudeModel = /^claude-(.+)-([0-9]+)\.([0-9]+)$/;

/**
 * Adds a rule for each Claude model a Copilot provider newly lists without a
 * built-in row, from Claude Code's id to the dotted id (claude-fable-6-0 to
 * claude-fable-6.0). Existing rules for either name stay as they are.
 */
export function withClaudeCodeRedirects(
  kind: ServiceKind,
  redirects: readonly ModelRedirect[],
  previousModels: readonly string[],
  models: readonly string[],
): ModelRedirect[] {
  const result = [...redirects];
  if (kind !== "copilot_subscription") return result;
  const builtins = serviceBuiltinRedirects(kind);
  const previous = new Set(previousModels);
  for (const model of models) {
    const match = previous.has(model) ? null : dottedClaudeModel.exec(model);
    if (!match || result.length >= maxModelRedirects) continue;
    const from = `claude-${match[1]}-${match[2]}-${match[3]}`;
    if (
      builtins.some((builtin) => builtin.defaultTo === model) ||
      result.some(
        (redirect) =>
          redirect.from === from ||
          redirect.to === from ||
          redirect.from === model,
      )
    ) {
      continue;
    }
    result.push({ from, to: model, enabled: true });
  }
  return result;
}

/**
 * Formats a provider of this kind can pin a model to. A subscription speaks
 * a fixed wire format, so its conversion targets bound the choice. Mirrors
 * contract.ServiceKind.ModelFormats, in the order the editor lists them.
 */
export function serviceModelFormats(
  kind: ServiceKind,
  auth?: ServiceAuthScheme,
): readonly ModelFormat[] {
  if (kind === "vertex" && auth === "google_api_key")
    return ["google.generate_content"];
  if (kind === "vertex")
    return modelFormats.filter((format) => format !== "openai.responses");
  if (!isSubscriptionKind(kind)) return modelFormats;
  const targets = subscriptionConversionTargets[kind];
  return modelFormats.filter((format) => targets.includes(format));
}

const droidModels = new Map(droidCatalog.models.map((row) => [row.id, row]));
const droidFallbacks = droidCatalog.fallbacks.map(({ pattern, protocol }) => ({
  pattern: new RegExp(pattern),
  protocol,
}));

/** Mirrors contract.Service.ModelProtocol after any model redirects. */
export function serviceModelProtocol(service: Service, model: string) {
  return (
    service.model_protocols?.find((row) => row.model === model)?.protocol ??
    serviceBuiltinModelProtocol(service.kind, model)
  );
}

/**
 * The format a provider of this kind calls a model in while the model has no
 * entry of its own. OpenCode, Copilot and Droid serve each model in one
 * format. Other kinds have none. Keep in step with
 * contract.ServiceKind.BuiltinModelProtocol.
 */
export function serviceBuiltinModelProtocol(
  kind: ServiceKind,
  model: string,
): ModelFormat | undefined {
  const id = model.toLowerCase();
  if (kind === "copilot_subscription") {
    if (id.startsWith("claude-")) return "anthropic.messages";
    if (
      id.startsWith("gpt-5") ||
      id.includes("codex") ||
      id.startsWith("o1") ||
      id.startsWith("o3") ||
      id.startsWith("o4")
    )
      return "openai.responses";
    return "openai.chat";
  }
  if (kind === "droid_subscription") {
    const key = id.trim();
    const protocol =
      droidModels.get(key)?.protocol ??
      droidFallbacks.find((rule) => rule.pattern.test(key))?.protocol ??
      droidCatalog.default.protocol;
    if (!isModelFormat(protocol)) throw new Error("Invalid Droid model format");
    return protocol;
  }
  if (kind !== "opencode_go" && kind !== "opencode_zen") return undefined;
  if (id.startsWith("gemini-")) return "google.generate_content";
  if (
    id.startsWith("gpt-") ||
    id.startsWith("grok-") ||
    id.startsWith("muse-spark-")
  )
    return "openai.responses";
  if (
    id.startsWith("claude-") ||
    id.startsWith("qwen") ||
    id === "union-alpha" ||
    (kind === "opencode_go" && id.startsWith("minimax-"))
  )
    return "anthropic.messages";
  return "openai.chat";
}

// Core sorts the table by model. Code-unit order gives the same order for
// model IDs.
function sortedByModel(entries: ModelProtocol[]): ModelProtocol[] {
  return entries.sort((a, b) =>
    a.model < b.model ? -1 : a.model > b.model ? 1 : 0,
  );
}

/** Pins every model to protocol, or makes it automatic again with null. */
export function withModelProtocols(
  entries: readonly ModelProtocol[],
  models: readonly string[],
  protocol: ModelFormat | null,
): ModelProtocol[] {
  const changed = new Set(models);
  const next = entries.filter((entry) => !changed.has(entry.model));
  if (protocol !== null) {
    for (const model of changed) next.push({ model, protocol });
  }
  return sortedByModel(next);
}

/** Drops the formats of models the provider no longer lists. */
export function pruneModelProtocols(
  entries: readonly ModelProtocol[],
  models: readonly string[],
): ModelProtocol[] {
  const listed = new Set(models);
  return entries.filter((entry) => listed.has(entry.model));
}

/**
 * Adds the formats a fetched model list names for the models it newly adds.
 * A model that already has a format keeps it. A format the kind cannot pin,
 * or one equal to the kind's built-in choice, adds no entry.
 */
export function withDiscoveredModelProtocols(
  kind: ServiceKind,
  entries: readonly ModelProtocol[],
  previousModels: readonly string[],
  models: readonly string[],
  discovered: readonly ModelProtocol[],
): ModelProtocol[] {
  if (kind === "vertex") return [...entries];
  const formats = serviceModelFormats(kind);
  const previous = new Set(previousModels);
  const listed = new Set(models);
  const pinned = new Set(entries.map((entry) => entry.model));
  const next = [...entries];
  for (const { model, protocol } of discovered) {
    if (!listed.has(model) || previous.has(model) || pinned.has(model))
      continue;
    if (
      !formats.includes(protocol) ||
      serviceBuiltinModelProtocol(kind, model) === protocol
    )
      continue;
    pinned.add(model);
    next.push({ model, protocol });
  }
  return sortedByModel(next);
}

/** Whether two tables pin the same models to the same formats. */
export function sameModelProtocols(
  a: readonly ModelProtocol[],
  b: readonly ModelProtocol[],
): boolean {
  if (a.length !== b.length) return false;
  const formats = new Map(a.map((entry) => [entry.model, entry.protocol]));
  return b.every((entry) => formats.get(entry.model) === entry.protocol);
}

export function responsesWebSocketEnabled(
  service: Pick<Service, "kind" | "responses_websocket_enabled">,
): boolean {
  return (
    service.responses_websocket_enabled ?? service.kind === "codex_subscription"
  );
}
