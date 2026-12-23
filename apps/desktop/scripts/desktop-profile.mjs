import { readFileSync } from "node:fs";

export const devURL = "http://127.0.0.1:1420";
const version = JSON.parse(
  readFileSync(new URL("../package.json", import.meta.url), "utf8"),
).version;

export function desktopProfile(dev = false, env = process.env) {
  const publicKey = dev ? "" : (env.MYGO_UPDATER_PUBLIC_KEY?.trim() ?? "");
  if (publicKey && !/^[A-Za-z0-9+/]{43}=$/.test(publicKey))
    throw new Error("Invalid MYGO_UPDATER_PUBLIC_KEY");
  const dataDirID = "com.astrlink.desktop" + (dev ? ".isolated" : "");
  return {
    productName: dev ? "AstrLink Dev" : "AstrLink",
    nativeID: "com.astrlink.desktop" + (dev ? ".dev" : ""),
    dataDirID,
    appGroup: "7XWQYGN832." + dataDirID,
    urlScheme: dev ? "astrlink-isolated" : "astrlink",
    version,
    development: dev,
    embeddedAssets: !dev,
    updatesEnabled: !dev && !!publicKey,
    devURL: dev ? devURL : "",
    publicKey,
  };
}

// Default inference ports (18317/18318) follow development in buildinfo.Current.
export function linkerFlags({ publicKey, ...profile }) {
  const prefix = "github.com/QuantumNous/astrlink/desktop/internal/";
  const values = Object.entries(profile).map(
    ([name, value]) => `buildinfo.${name}=${value}`,
  );
  values.push(`updates.publicKey=${publicKey}`);
  return values
    .map((value) => {
      if (/['\r\n]/.test(value)) throw new Error("Invalid build profile");
      return `-X '${prefix}${value}'`;
    })
    .join(" ");
}

export function projectConfig(yaml, profile) {
  // NSGo 0.7 accepts -ldflags, but build tags are configured in build.tags.
  return yaml
    .replace(/^name: .+$/m, "name: " + profile.productName)
    .replace(/^id: .+$/m, "id: " + profile.nativeID)
    .replace(/^version: .+$/m, "version: " + profile.version)
    .replace("  - astrlink\n", "  - " + profile.urlScheme + "\n")
    .replace(
      "png: icons/icon.png",
      profile.development ? "png: icons/dev/icon.png" : "png: icons/icon.png",
    )
    .replace(
      /^build:$/m,
      profile.embeddedAssets ? "build:\n  tags: [astrlink_assets]" : "build:",
    );
}
