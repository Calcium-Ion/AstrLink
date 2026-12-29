import type { ServiceKind } from "./service-model";

export type BuiltinToolKind = "web_search" | "image_generation";
export interface ToolBackend {
  backend: "upstream" | "external" | "service_images" | "service_search" | "";
  service_id?: string;
  model?: string;
  base_url?: string;
}
export interface BuiltinToolProfile extends ToolBackend {
  id: string;
  name: string;
}
export interface BuiltinTool extends ToolBackend {
  enabled: boolean;
  profile_id?: string;
  profiles?: BuiltinToolProfile[];
}

export type BuiltinTools = Record<BuiltinToolKind, BuiltinTool>;

/**
 * Provider kinds that generate images with their own key: through the OpenAI
 * Images endpoints, or through MiniMax's image API.
 */
export const builtinImagesServiceKinds: readonly ServiceKind[] = [
  "newapi",
  "openai",
  "openai_compatible",
  "minimax",
  "minimax_coding",
];

/**
 * Provider kinds that answer Codex's standalone web search, /alpha/search,
 * with their own credential.
 */
export const builtinSearchServiceKinds: readonly ServiceKind[] = [
  "codex_subscription",
  "newapi",
];

/** Image models suggested for providers whose model list may omit them. */
export const builtinImageModels: Partial<
  Record<ServiceKind, readonly string[]>
> = {
  minimax: ["image-01", "image-01-live"],
  minimax_coding: ["image-01", "image-01-live"],
};

const imageModelPattern =
  /image|dall-e|flux|seedream|stable-diffusion|sdxl|sd3|cogview|wanx|t2i|recraft|ideogram|kolors|jimeng|hidream/i;

/**
 * Reports whether a model ID names an image generation model. Provider model
 * lists carry only IDs, so the Images API picker goes by known model names.
 */
export function isImageGenerationModel(model: string): boolean {
  return imageModelPattern.test(model) && !/video/i.test(model);
}

/**
 * Reports whether a chat model can run the Responses image_generation tool,
 * which only OpenAI's GPT and o-series models offer.
 */
export function runsImageGenerationTool(model: string): boolean {
  return (
    /(^|\/)(gpt-\d|o\d)/i.test(model) &&
    !/realtime|audio|transcribe|tts|search/i.test(model) &&
    !isImageGenerationModel(model)
  );
}

export function defaultBuiltinTools(): BuiltinTools {
  return {
    web_search: { enabled: false, backend: "upstream" },
    image_generation: { enabled: false, backend: "upstream" },
  };
}

export function parseBuiltinTools(value: unknown): BuiltinTools {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw Error("invalid builtin tools");
  const tools = value as Record<string, unknown>;
  if (
    Object.keys(tools).length !== 2 ||
    !("web_search" in tools) ||
    !("image_generation" in tools)
  )
    throw Error("invalid builtin tools fields");
  for (const kind of ["web_search", "image_generation"] as const) {
    const value = tools[kind];
    if (!value || typeof value !== "object" || Array.isArray(value))
      throw Error("invalid builtin tool");
    const { enabled, profile_id, profiles, ...backend } = value as Record<
      string,
      unknown
    >;
    if (
      typeof enabled !== "boolean" ||
      (profile_id !== undefined && !validId(profile_id))
    )
      throw Error("invalid tool selection");
    if (profiles === undefined) {
      validateBackend(kind, backend, enabled);
      continue;
    }
    if (
      !Array.isArray(profiles) ||
      !profiles.length ||
      profiles.length > 100 ||
      backend.backend !== "" ||
      Object.keys(backend).length !== 1
    )
      throw Error("invalid tool profiles");
    const ids = new Set<string>();
    for (const profile of profiles) {
      const { id, name, ...fields } = profile;
      if (
        !validId(id) ||
        ids.has(id) ||
        typeof name !== "string" ||
        !name.trim() ||
        [...name].length > 96 ||
        hasControls(name)
      )
        throw Error("invalid tool profile");
      ids.add(id);
      validateBackend(kind, fields, true);
    }
    if (typeof profile_id !== "string" || !ids.has(profile_id))
      throw Error("unknown tool profile");
  }
  return structuredClone(tools) as BuiltinTools;
}

function validId(id: unknown): id is string {
  return typeof id === "string" && /^[a-z][a-z0-9_-]{2,95}$/.test(id);
}
function hasControls(text: string) {
  return [...text].some((c) => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127);
}
function validateBackend(
  kind: BuiltinToolKind,
  tool: Record<string, unknown>,
  required: boolean,
) {
  if (
    !["", "upstream", "external", "service_images", "service_search"].includes(
      tool.backend as string,
    ) ||
    (tool.backend === "service_images" && kind !== "image_generation") ||
    (tool.backend === "service_search" && kind !== "web_search")
  )
    throw Error("invalid builtin tool backend");
  for (const [key, value] of Object.entries(tool)) {
    if (
      !["backend", "service_id", "model", "base_url"].includes(key) ||
      typeof value !== "string"
    )
      throw Error("invalid builtin tool field");
  }
  const model = tool.model as string | undefined;
  if (model && ([...model].length > 256 || hasControls(model)))
    throw Error("invalid builtin tool model");
  if (tool.service_id && !validId(tool.service_id))
    throw Error("invalid builtin tool provider");
  if (tool.base_url) {
    const url = new URL(tool.base_url as string);
    if (
      (tool.base_url as string).length > 2048 ||
      !["http:", "https:"].includes(url.protocol) ||
      !url.hostname ||
      url.username ||
      url.password ||
      url.search ||
      (tool.base_url as string).endsWith("?") ||
      url.hash
    )
      throw Error("invalid builtin tool API URL");
  }
  if (
    required &&
    (!tool.backend ||
      ((tool.backend === "upstream" ||
        tool.backend === "service_images" ||
        tool.backend === "service_search") &&
        (!tool.service_id || !tool.model)) ||
      (tool.backend === "external" &&
        (!tool.base_url || (kind === "image_generation" && !tool.model))))
  )
    throw Error("builtin tool configuration is incomplete");
}

export const exaDefault = {
  id: "exa",
  label: "Exa",
  value: "https://api.exa.ai",
} as const;
export const searchPresets = [
  { id: "tavily", label: "Tavily", value: "https://api.tavily.com" },
  exaDefault,
  { id: "deepseek", label: "DeepSeek", value: "https://api.deepseek.com" },
  { id: "keenable", label: "Keenable", value: "https://api.keenable.ai" },
] as const;
export const exaEurope = {
  id: "exa",
  label: "Exa (EU)",
  value: "https://api.eu.exa.ai",
} as const;

// The endpoint is the source of truth, including hand-edited URLs and
// settings saved before the provider picker existed.
export function searchPreset(base?: string) {
  if (!base) return undefined;
  try {
    const host = new URL(base).hostname;
    if ("https://" + host === exaEurope.value) return exaEurope;
    if (host.endsWith(".api.deepseek.com"))
      return searchPresets.find((p) => p.id === "deepseek");
    return searchPresets.find((p) => p.value === "https://" + host);
  } catch {
    return undefined;
  }
}

export function toolProfiles(tool: BuiltinTool): BuiltinToolProfile[] {
  if (tool.profiles) return tool.profiles;
  const { backend, service_id, model, base_url } = tool;
  if (!service_id && !model && !base_url) return [];
  // Keep the old credential in place. The first edit promotes the single setting.
  const name = base_url
    ? (searchPreset(base_url)?.label ?? new URL(base_url).hostname.slice(0, 96))
    : (service_id || model || backend).slice(0, 96);
  return [
    {
      id: tool.profile_id ?? "legacy",
      name,
      backend,
      ...(service_id ? { service_id } : {}),
      ...(model ? { model } : {}),
      ...(base_url ? { base_url } : {}),
    },
  ];
}

export function profileSelection(
  profiles: BuiltinToolProfile[],
  profile_id: string,
  enabled: boolean,
): BuiltinTool {
  return profiles.length
    ? { enabled, backend: "", profile_id, profiles }
    : { enabled: false, backend: "upstream" };
}
