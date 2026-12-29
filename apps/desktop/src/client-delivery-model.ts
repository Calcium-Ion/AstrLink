import {
  availableModels,
  gatewayModelId,
  maxPiLimit,
  maxListModels,
  type BuiltinClient,
  providerModel,
  serviceUsable,
  type ClientCatalogEntry,
  type ClientConfigClient,
  type ClientConfigModels,
  type ClientConfigStatus,
  type ClientConfigOverview,
} from "./client-config-model";
import type { ConversionEngineCapability } from "./core-model";
import {
  astrlinkAutoModelId,
  type ModelRedirect,
} from "./failure-policy-model";
import {
  bestConversionTarget,
  serviceBuiltinModelProtocol,
  type Service,
} from "./service-model";

/**
 * The protocol each of the six built-in clients sends, for their manual
 * snippets. The dialog reads every client's protocols from the catalog.
 */
export const builtinClientProtocols: Record<BuiltinClient, string> = {
  claude: "anthropic.messages",
  codex: "openai.responses",
  gemini: "google.generate_content",
  opencode: "openai.chat",
  openclaw: "openai.chat",
  pi: "openai.responses",
};

/**
 * The address a client is given for a protocol: OpenAI-style protocols take
 * `/v1`; Anthropic and Gemini clients add their own version path.
 */
export function protocolBaseURL(protocol: string, inferenceURL: string) {
  return protocol.startsWith("openai.") ? `${inferenceURL}/v1` : inferenceURL;
}

/** Gemini puts the model in the URL path, which cannot carry "/". */
function protocolCarries(protocol: string, model: string): boolean {
  return protocol !== "google.generate_content" || !model.includes("/");
}

export interface ModelCatalog {
  services: Service[];
  redirects: ModelRedirect[];
}

export function hasEntry(service: Service, protocol: string): boolean {
  return service.capabilities.some((row) => row.protocol === protocol);
}

/** The upstream format a new entry would convert to, if the engine can. */
export function entryTarget(
  service: Service,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
  streaming = false,
): string | undefined {
  return bestConversionTarget(
    protocol,
    service.capabilities
      .filter(
        (row) =>
          !row.convert_to &&
          (!streaming || (row.streaming && row.mode === "native")),
      )
      .map((row) => row.protocol),
    engine,
    streaming,
  );
}

/** A usable service that takes this entry now, or could once it is enabled. */
export function supportsEntry(
  service: Service,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
): boolean {
  return (
    serviceUsable(service) &&
    (hasEntry(service, protocol) ||
      Boolean(entryTarget(service, protocol, engine)))
  );
}

/** The model's upstream format takes precedence over the entry's conversion. */
function upstreamProtocol(service: Service, model: string) {
  return (
    service.model_protocols?.find((row) => row.model === model)?.protocol ??
    serviceBuiltinModelProtocol(service.kind, model)
  );
}

/** A streaming client needs a compatible route even during conversion. */
function supportsStreamingModel(
  service: Service,
  model: string,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
): boolean {
  if (!serviceUsable(service)) return false;
  const pinned = upstreamProtocol(service, model);
  const reaches = (target: string) =>
    target === protocol ||
    Boolean(
      engine?.available &&
        engine.edges.some(
          (edge) =>
            edge.from === protocol && edge.to === target && edge.streaming,
        ),
    );
  const entries = service.capabilities.filter(
    (row) => row.protocol === protocol,
  );
  if (entries.length)
    return entries.some(
      (row) =>
        row.streaming &&
        (!pinned || row.mode === "native") &&
        reaches(pinned ?? row.convert_to ?? protocol),
    );
  const target = entryTarget(service, protocol, engine, true);
  return target !== undefined && reaches(pinned ?? target);
}

function routedModel(catalog: ModelCatalog, model: string): string {
  return (
    catalog.redirects.find((rule) => rule.enabled && rule.from === model)?.to ??
    model
  );
}

/**
 * The service and upstream ID a model reaches through this entry, preferring
 * one that takes the entry already so the existing route is kept.
 */
function modelRoute(
  catalog: ModelCatalog,
  modelID: string,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
  streaming: boolean,
) {
  const model = routedModel(catalog, modelID);
  let fallback: { service: Service; upstream: string } | undefined;
  for (const service of catalog.services) {
    const upstream = providerModel(service, model);
    if (upstream === undefined) continue;
    const supported = streaming
      ? supportsStreamingModel(service, upstream, protocol, engine)
      : supportsEntry(service, protocol, engine);
    if (!supported) continue;
    if (hasEntry(service, protocol)) return { service, upstream };
    fallback ??= { service, upstream };
  }
  return fallback;
}

export function modelService(
  catalog: ModelCatalog,
  modelID: string,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
  streaming = false,
): Service | undefined {
  return modelRoute(catalog, modelID, protocol, engine, streaming)?.service;
}

/** The entry a model needs enabled before a client can use it. */
export function requiredEntry(
  catalog: ModelCatalog,
  modelID: string,
  protocol: string,
  engine: ConversionEngineCapability | null | undefined,
  streaming = false,
): { service: Service; target: string } | undefined {
  const service = modelService(
    catalog,
    modelID.trim(),
    protocol,
    engine,
    streaming,
  );
  if (!service || hasEntry(service, protocol)) return undefined;
  const target = entryTarget(service, protocol, engine, streaming);
  return target ? { service, target } : undefined;
}

/**
 * The models a client can call: those of usable services that take one of
 * its protocols natively or through a conversion, then enabled redirect
 * sources whose target one of them serves. Kept in service order, each
 * model once.
 */
export function modelCandidates(
  catalog: ModelCatalog,
  protocols: readonly string[],
  engine: ConversionEngineCapability | null | undefined,
  streaming = false,
): string[] {
  return [
    ...availableModels(
      catalog.services,
      catalog.redirects,
      (service, model, upstream) =>
        Boolean(model) &&
        model !== astrlinkAutoModelId &&
        protocols.some(
          (protocol) =>
            protocolCarries(protocol, model) &&
            (streaming
              ? supportsStreamingModel(service, upstream, protocol, engine)
              : supportsEntry(service, protocol, engine)),
        ),
    ),
  ];
}

export function clientNeedsStreaming(client: ClientConfigClient) {
  return client === "pi" || client === "claude_desktop";
}

/** Desktop discovers Claude IDs. Aliases can still be entered explicitly. */
export function clientCandidates(
  catalog: ModelCatalog,
  entry: Pick<ClientCatalogEntry, "id" | "protocols">,
  engine: ConversionEngineCapability | null | undefined,
) {
  const ids = modelCandidates(
    catalog,
    entry.protocols,
    engine,
    clientNeedsStreaming(entry.id),
  );
  // Claude Code strips [1m] before routing. A suffixed catalog entry
  // alone cannot serve the base ID, or opt the user in during auto-fill.
  if (entry.id !== "claude" && entry.id !== "claude_desktop") return ids;
  return ids.filter(
    (id) =>
      !/\[1m\]$/i.test(id) &&
      (entry.id === "claude" ||
        /\bclaude[-.](sonnet|opus|haiku|fable)\b/i.test(id)),
  );
}

/** On a multi-protocol gateway such as New API, use the model's family. */
function familyProtocol(
  model: string,
  kind?: Service["kind"],
): string | undefined {
  if (kind === "gemini") return "google.generate_content";
  if (kind === "anthropic") return "anthropic.messages";
  if (kind === "openai") return "openai.responses";
  const name = model.toLowerCase().split("/").pop() ?? "";
  if (/^gemini\b/.test(name)) return "google.generate_content";
  if (/^claude\b/.test(name)) return "anthropic.messages";
  if (/^(gpt|o\d)\b/.test(name) || name.startsWith("codex")) {
    return "openai.responses";
  }
  return undefined;
}

/**
 * The protocol to write a model with, for a client that takes several: one
 * the gateway serves the model with natively, else one it takes already,
 * else one it can enable. Ties go to the model family's own protocol, then
 * OpenAI Chat, then the client's order.
 */
export function modelProtocol(
  catalog: ModelCatalog,
  model: string,
  protocols: readonly string[],
  engine: ConversionEngineCapability | null | undefined,
  streaming = false,
): string {
  const id = model.trim();
  if (!id) return protocols[0] ?? "openai.chat";
  const choices = protocols
    .filter((protocol) => protocolCarries(protocol, id))
    .map((protocol) => {
      const route = modelRoute(catalog, id, protocol, engine, streaming);
      const row = route?.service.capabilities.find(
        (item) => item.protocol === protocol,
      );
      const pinned =
        route && streaming
          ? upstreamProtocol(route.service, route.upstream)
          : undefined;
      const target = pinned ?? row?.convert_to ?? protocol;
      const preferred =
        route && streaming
          ? (pinned ??
            familyProtocol(route.upstream, route.service.kind) ??
            familyProtocol(id))
          : familyProtocol(id);
      return {
        protocol,
        rank: !route ? 3 : !row ? 2 : target !== protocol ? 1 : 0,
        preference:
          protocol === preferred ? 0 : protocol === "openai.chat" ? 1 : 2,
      };
    });
  choices.sort((a, b) => a.rank - b.rank || a.preference - b.preference);
  return choices[0]?.protocol ?? protocols[0] ?? "openai.chat";
}

type ClaudeFamily = "haiku" | "sonnet" | "opus" | "fable";

/** The version numbers a model ID carries for a family, and its date. */
function familyVersion(
  model: string,
  family: ClaudeFamily,
): { version: number[]; date: number } | null {
  const parts = model.toLowerCase().split(/[^a-z0-9]+/);
  if (!parts.includes(family)) return null;
  const version = parts.filter((part) => /^\d{1,3}$/.test(part)).map(Number);
  const date = Number(parts.find((part) => /^\d{6,8}$/.test(part)) ?? 0);
  return { version, date };
}

function compareVersions(a: number[], b: number[]): number {
  for (let index = 0; index < Math.max(a.length, b.length); index += 1) {
    const difference = (a[index] ?? -1) - (b[index] ?? -1);
    if (difference !== 0) return difference;
  }
  return 0;
}

/**
 * The newest model of a Claude family by name. An alias without a date wins
 * over a dated snapshot of the same version, since it follows the newest.
 */
export function newestModel(
  candidates: readonly string[],
  family: ClaudeFamily,
): string | undefined {
  type Ranked = { model: string; version: number[]; date: number };
  // Positive when `a` is newer than `b`.
  const newer = (a: Ranked, b: Ranked) => {
    const byVersion = compareVersions(a.version, b.version);
    if (byVersion !== 0) return byVersion;
    if ((a.date === 0) !== (b.date === 0)) return a.date === 0 ? 1 : -1;
    return a.date - b.date || b.model.length - a.model.length;
  };
  let best: Ranked | undefined;
  for (const model of candidates) {
    const parsed = familyVersion(model, family);
    if (!parsed) continue;
    const ranked = { model, ...parsed };
    if (!best || newer(ranked, best) > 0) best = ranked;
  }
  return best?.model;
}

/** Claude Code's tiers filled with each family's newest model. */
export function autoFillClaude(
  candidates: readonly string[],
): Pick<
  ModelDraft,
  "model" | "haikuModel" | "sonnetModel" | "opusModel" | "fableModel"
> {
  const haiku = newestModel(candidates, "haiku") ?? "";
  const sonnet = newestModel(candidates, "sonnet") ?? "";
  const opus = newestModel(candidates, "opus") ?? "";
  const fable = newestModel(candidates, "fable") ?? "";
  return {
    model: sonnet || opus || haiku || fable,
    haikuModel: haiku,
    sonnetModel: sonnet,
    opusModel: opus,
    fableModel: fable,
  };
}

/**
 * A Gemini text model: a version and one line name, optionally lite or a
 * preview (gemini-4-carbon, gemini-3.8-flash, gemini-3.1-pro-preview).
 */
const geminiTextModel =
  /^gemini-(\d{1,3}(?:\.\d{1,3})?)-([a-z]+)(-lite)?(-preview(?:-[0-9-]+)?)?$/;
/** Lines that name a speech, image or embedding model instead. */
const geminiMediaLines = new Set([
  "audio",
  "embedding",
  "image",
  "live",
  "transcribe",
  "tts",
]);

/**
 * The newest Gemini text model by version. Within a version a full stable
 * model wins over -lite, then over -preview; remaining ties keep list order.
 */
export function newestGemini(
  candidates: readonly string[],
): string | undefined {
  type Ranked = { model: string; version: number[]; plain: number };
  // Positive when `a` should win over `b`.
  const newer = (a: Ranked, b: Ranked) =>
    compareVersions(a.version, b.version) || a.plain - b.plain;
  let best: Ranked | undefined;
  for (const model of candidates) {
    const name = model.toLowerCase().split("/").pop() ?? "";
    const match = geminiTextModel.exec(name);
    if (!match || geminiMediaLines.has(match[2])) continue;
    const ranked = {
      model,
      version: match[1].split(".").map(Number),
      plain: (match[3] ? 0 : 2) + (match[4] ? 0 : 1),
    };
    if (!best || newer(ranked, best) > 0) best = ranked;
  }
  return best?.model;
}

/**
 * The model a client starts on. Provider lists are sorted by name, which
 * puts a vendor's oldest model, or an agent like Google's
 * antigravity-preview, first. So when the first candidate is Claude's, or
 * comes from an Anthropic or Gemini provider among `services`, it gives way
 * to that vendor's newest: the main model `autoFillClaude` picks for
 * Claude, `newestGemini` for Gemini. Any other first candidate stays.
 */
export function defaultModel(
  candidates: readonly string[],
  services: readonly Pick<Service, "kind" | "models">[] = [],
): string {
  const first = candidates[0] ?? "";
  const name = first.toLowerCase().split("/").pop() ?? "";
  const kind = services.find((service) => service.models.includes(first))?.kind;
  if (/^claude\b/.test(name) || kind === "anthropic") {
    return autoFillClaude(candidates).model || first;
  }
  if (name.startsWith("gemini-") || kind === "gemini") {
    return newestGemini(candidates) ?? first;
  }
  return first;
}

/** The model fields as the form holds them. */
export interface ModelDraft {
  model: string;
  /** An automatically suggested Pi model follows the entry until the user chooses one. */
  autoModel: boolean;
  haikuModel: string;
  sonnetModel: string;
  opusModel: string;
  fableModel: string;
  subagentModel: string;
  claude1m: boolean;
  /** Blank leaves Codex's default. */
  reasoningEffort: string;
  /** Null follows the default list; see `listSelection`. */
  models: string[] | null;
  /** Blank until Pi has a saved or explicitly chosen default. */
  defaultProtocol: string;
  modelProtocols: ReadonlyMap<string, string>;
  contextWindow: string;
  maxTokens: string;
}

export const claudeTiers = [
  "haikuModel",
  "sonnetModel",
  "opusModel",
  "fableModel",
  "subagentModel",
] as const;

/** Turning the switch off also removes legacy, manually typed suffixes. */
export function claudeWindowEdit(
  draft: ModelDraft,
  checked: boolean,
): Partial<ModelDraft> {
  const patch: Partial<ModelDraft> = { claude1m: checked };
  if (!checked) {
    for (const key of ["model", ...claudeTiers] as const)
      patch[key] = gatewayModelId("claude", draft[key].trim());
  }
  return patch;
}

/**
 * The form a place starts from: the models its config holds now; else
 * `defaultModel` of the candidates `services` offer, and for Claude Code
 * each family's newest model.
 */
export function initialDraft(
  status: Pick<ClientConfigStatus, "client" | "models"> &
    Partial<Pick<ClientConfigStatus, "token_id">>,
  candidates: readonly string[],
  services: readonly Pick<Service, "kind" | "models">[] = [],
): ModelDraft {
  const current = status.models;
  const text = (value: number | undefined) => (value ? String(value) : "");
  const draft: ModelDraft = {
    model: current.model ?? "",
    autoModel: status.client === "pi" && !current.model,
    haikuModel: current.haikuModel ?? "",
    sonnetModel: current.sonnetModel ?? "",
    opusModel: current.opusModel ?? "",
    fableModel: current.fableModel ?? "",
    subagentModel: current.subagentModel ?? "",
    claude1m: current.claude1m ?? false,
    reasoningEffort: current.reasoningEffort ?? "",
    models: null,
    defaultProtocol: current.defaultProtocol ?? "",
    modelProtocols: new Map(Object.entries(current.modelProtocols ?? {})),
    contextWindow: text(current.contextWindow),
    maxTokens: text(current.maxTokens),
  };
  if (status.client === "claude") {
    const holds = ["model", ...claudeTiers].some(
      (field) => current[field as keyof ClientConfigModels],
    );
    return holds ? draft : { ...draft, ...autoFillClaude(candidates) };
  }
  if (status.client === "claude_desktop" && !draft.model) {
    // An existing profile with no pinned models uses /v1/models discovery.
    if (status.token_id && !current.models?.length)
      return { ...draft, models: [] };
    draft.model = autoFillClaude(candidates).model;
  }
  if (!draft.model) draft.model = defaultModel(candidates, services);
  return draft;
}

/** Clients whose switchable list also counts the default model. */
function listsDefault(client: ClientConfigClient) {
  return client === "codex" || client === "pi" || client === "claude_desktop";
}

/**
 * The models a list client switches between: what the user picked, else
 * the list the config holds now, else every candidate. Models the catalog no
 * longer offers drop out once it is known.
 */
export function listSelection(
  draft: ModelDraft,
  status: Pick<ClientConfigStatus, "models" | "client">,
  candidates: readonly string[],
  catalogKnown: boolean,
): string[] {
  if (draft.models) return draft.models;
  const current = status.models.models;
  if (!current && listsDefault(status.client)) {
    // Reserve places for explicit Pi overrides even when their models cannot
    // use the new default entry. The remaining places follow its candidates.
    const selected = new Set(
      [draft.model.trim(), ...draft.modelProtocols.keys()].filter(Boolean),
    );
    for (const model of candidates) {
      if (selected.size >= maxListModels) break;
      if (model) selected.add(model);
    }
    return [...selected];
  }
  if (!current) return [...candidates];
  return catalogKnown
    ? current.filter((model) => candidates.includes(model))
    : current;
}

/** A typed limit in tokens: undefined when blank, null when invalid. */
export function piLimit(text: string): number | null | undefined {
  const value = text.trim();
  if (!value) return undefined;
  const tokens = /^[0-9]{1,9}$/.test(value) ? Number(value) : 0;
  return tokens >= 1 && tokens <= maxPiLimit ? tokens : null;
}

export function piModelProtocol(draft: ModelDraft, model: string): string {
  return draft.modelProtocols.get(model.trim()) ?? draft.defaultProtocol;
}

/** A selected Pi model whose entry the gateway cannot serve or enable. */
export function unavailablePiEntry(
  draft: ModelDraft,
  list: readonly string[],
  catalog: ModelCatalog,
  available: ReadonlySet<string> | null,
  engine: ConversionEngineCapability | null | undefined,
): { model: string; protocol: string } | undefined {
  for (const model of new Set([draft.model.trim(), ...list].filter(Boolean))) {
    const protocol = piModelProtocol(draft, model);
    if (
      !protocolCarries(protocol, model) ||
      (available?.has(model) &&
        !modelService(catalog, model, protocol, engine, true))
    ) {
      return { model, protocol };
    }
  }
}

/** What keeps a place from being written. */
export function draftProblem(
  client: ClientConfigClient,
  draft: ModelDraft,
  list: readonly string[] = draft.models ?? [],
): "model" | "limits" | "list" | null {
  if (
    listsDefault(client) &&
    new Set([draft.model.trim(), ...list].filter(Boolean)).size > maxListModels
  )
    return "list";
  if (client !== "claude" && client !== "claude_desktop" && !draft.model.trim())
    return "model";
  if (
    client === "pi" &&
    (piLimit(draft.contextWindow) === null || piLimit(draft.maxTokens) === null)
  ) {
    return "limits";
  }
  return null;
}

/** The models sent for a write; blank fields are left out. */
export function draftModels(
  entry: Pick<ClientCatalogEntry, "id" | "list" | "protocols">,
  draft: ModelDraft,
  list: readonly string[],
  protocolOf: (model: string) => string,
): ClientConfigModels {
  const client = entry.id;
  const model = draft.model.trim();
  if (client === "claude") {
    const models: ClientConfigModels = Object.fromEntries(
      (["model", ...claudeTiers] as const)
        .map((key) => [key, draft[key].trim()])
        .filter(([, value]) => value),
    );
    if (draft.claude1m) models.claude1m = true;
    return models;
  }
  const models: ClientConfigModels = { model };
  if (client === "codex" && draft.reasoningEffort) {
    models.reasoningEffort = draft.reasoningEffort;
  }
  if (entry.list)
    models.models = listsDefault(client)
      ? [...new Set([model, ...list].filter(Boolean))]
      : [...list];
  if (client === "pi") {
    for (const key of ["contextWindow", "maxTokens"] as const) {
      const tokens = piLimit(draft[key]);
      if (tokens) models[key] = tokens;
    }
  }
  if (entry.protocols.length > 1 && client === "pi") {
    models.defaultProtocol = draft.defaultProtocol;
    const selected = new Set([model, ...list]);
    const overrides = [...draft.modelProtocols].filter(([id]) =>
      selected.has(id),
    );
    if (overrides.length) models.modelProtocols = Object.fromEntries(overrides);
  } else if (entry.protocols.length > 1) {
    models.modelProtocols = Object.fromEntries(
      [...new Set([model, ...(models.models ?? [])])]
        .filter(Boolean)
        .map((id) => [id, protocolOf(id)]),
    );
  }
  return models;
}

/** A place worth listing: this computer, or a WSL home that has the client. */
export function placeShown(status: ClientConfigStatus): boolean {
  return (
    status.wsl === null || status.detected || status.state !== "not_configured"
  );
}

/** A place a write can go to: the client is there and its file is readable. */
export function placeWritable(status: ClientConfigStatus): boolean {
  return (
    status.state !== "invalid" &&
    (status.detected || status.state !== "not_configured")
  );
}

/** A config this token wrote, which unchecking removes. */
export function ownedConfig(
  status: ClientConfigStatus,
  tokenId: string,
): boolean {
  return (
    status.token_id === tokenId &&
    ["configured", "outdated", "modified"].includes(status.state)
  );
}

/**
 * Whether a place starts checked: only what this token already configures.
 * Clients nobody set up wait for the user to pick them. Other tokens, other
 * gateways, other tools and edited configs stay as they are unless the dialog
 * opens on what needs attention. A client that is open refuses writes until
 * it quits.
 */
export function checkedByDefault(
  status: ClientConfigStatus,
  tokenId: string,
  needsAttention: boolean,
): boolean {
  if (!placeWritable(status) || status.notes.includes("running")) return false;
  if (needsAttention) return true;
  return (
    status.token_id === tokenId &&
    (status.state === "configured" || status.state === "outdated")
  );
}

/** A place: a client in a home and, for a client with several, a target. */
export type PlaceRef = Pick<ClientConfigStatus, "client" | "wsl" | "target">;

export function placeKey(place: PlaceRef): string {
  return `${place.client}:${place.wsl ?? ""}:${place.target ?? ""}`;
}

/** A client in one home: every target written there together. */
export function homeKey(place: Pick<PlaceRef, "client" | "wsl">): string {
  return `${place.client}:${place.wsl ?? ""}`;
}

/** The rail's groups, in order. */
export const railGroups = [
  "installed",
  "missing",
  "guide",
  "unsupported",
] as const;
export type RailGroup = (typeof railGroups)[number];

/**
 * Where a client sits in the rail: found on this computer (a written client
 * with a detected or configured place, or a link client the host found), not
 * found, filled in the client itself, or unable to reach the gateway.
 */
export function railGroupOf(
  entry: Pick<ClientCatalogEntry, "id" | "kind">,
  overview: Pick<ClientConfigOverview, "clients" | "installed">,
): RailGroup {
  if (entry.kind === "guide") return "guide";
  if (entry.kind === "unsupported") return "unsupported";
  if (entry.kind === "link") {
    return overview.installed.includes(entry.id) ? "installed" : "missing";
  }
  return overview.clients.some(
    (status) =>
      status.client === entry.id &&
      (status.detected || status.state !== "not_configured"),
  )
    ? "installed"
    : "missing";
}

/** Whether a search matches a client by name or id, ignoring case and spaces. */
export function clientMatches(
  entry: Pick<ClientCatalogEntry, "id" | "name">,
  query: string,
): boolean {
  const flat = (text: string) =>
    text.toLocaleLowerCase().replace(/[\s_-]+/g, "");
  const wanted = flat(query);
  return (
    !wanted ||
    flat(entry.name).includes(wanted) ||
    flat(entry.id).includes(wanted)
  );
}

/**
 * The place a client's home shows its settings and state for: the one that
 * needs attention, else this token's config, else any config, else one a
 * write can go to. Checks do not move it, so the form keeps its values.
 */
export function leadPlace(
  places: readonly ClientConfigStatus[],
  tokenId: string,
  needsAttention: (status: ClientConfigStatus) => boolean,
): ClientConfigStatus | undefined {
  return (
    places.find(needsAttention) ??
    places.find((status) => ownedConfig(status, tokenId)) ??
    places.find((status) => status.state !== "not_configured") ??
    places.find(placeWritable) ??
    places[0]
  );
}
