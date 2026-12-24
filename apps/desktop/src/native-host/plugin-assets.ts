import { call } from "./runtime";

type Asset = { content: string; mimeType: string };
const scripts = new Map<string, { key: string; mapURL?: string }>();

function blobURL({ content, mimeType }: Asset) {
  return URL.createObjectURL(new Blob([content], { type: mimeType }));
}

export function pluginForBlob(url: string) {
  return scripts.get(url)?.key ?? null;
}

export function releasePluginURL(url: string) {
  const asset = scripts.get(url);
  if (!asset) return;
  scripts.delete(url);
  URL.revokeObjectURL(url);
  if (asset.mapURL) URL.revokeObjectURL(asset.mapURL);
  if (scripts.size === 0) window.removeEventListener("pagehide", releaseAll);
}

function releaseAll() {
  for (const url of scripts.keys()) releasePluginURL(url);
}

/** Only Core's wrapper comment needs rewriting. Relative source map URLs
 * cannot be resolved against a blob: script URL. Missing maps are optional. */
export async function pluginAssetURL(key: string, version: string) {
  const asset = (file: string) =>
    call<Asset>("plugin.asset", { key, file, version });
  const script = await asset("client.js");
  const marker = /\/\/# sourceMappingURL=client\.js\.map\s*$/;
  let mapURL: string | undefined;
  if (marker.test(script.content)) {
    const map = await asset("client.js.map").catch(() => null);
    if (map) mapURL = blobURL(map);
    script.content = script.content.replace(
      marker,
      mapURL ? "//# sourceMappingURL=" + mapURL : "",
    );
  }
  try {
    const url = blobURL(script);
    if (scripts.size === 0) window.addEventListener("pagehide", releaseAll);
    scripts.set(url, { key, mapURL });
    return url;
  } catch (error) {
    if (mapURL) URL.revokeObjectURL(mapURL);
    throw error;
  }
}
