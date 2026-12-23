import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, statSync, readFileSync } from "node:fs";
import path from "node:path";
import { patchedModule, version } from "./stage-nsgo.mjs";

export function executable(dir, platform, name) {
  if (platform.startsWith("darwin-"))
    return path.join(dir, name + ".app", "Contents/MacOS", name);
  return path.join(
    dir,
    platform.startsWith("windows-") ? name + ".exe" : "astrlink",
  );
}

export function verifyDesktop({
  root,
  dir,
  platform,
  profile,
  installers = true,
}) {
  const mac = platform.startsWith("darwin-"),
    win = platform.startsWith("windows-");
  const binary = executable(dir, platform, profile.productName);
  const resources = mac
    ? path.resolve(path.dirname(binary), "../Resources")
    : dir;
  for (const file of [
    binary,
    ...["core", "cli", "privacy-worker", "classifier-worker"].map((name) =>
      path.join(resources, "bin", "astrlink-" + name + (win ? ".exe" : "")),
    ),
  ]) {
    const info = statSync(file);
    if (!info.isFile() || !info.size || (!win && !(info.mode & 0o111)))
      throw new Error("Invalid application executable: " + file);
  }
  const build = execFileSync("go", ["version", "-m", binary], {
    encoding: "utf8",
  });
  if (
    !build.includes("github.com/nsgo-dev/nsgo\t" + version) ||
    !build.includes("=>\t" + patchedModule(root)) ||
    build.includes("github.com/egoist/mygo")
  )
    throw new Error("Expected a desktop linked against the staged NSGo module");
  if (profile.embeddedAssets !== build.includes("astrlink_assets"))
    throw new Error("Incorrect asset build tags");
  for (const name of readdirSync(resources))
    if (/^(linux|windows|darwin)-(arm64|amd64)$/.test(name))
      throw new Error("Unmerged resource tree: " + name);
  if (mac) {
    const app = path.resolve(resources, "../..");
    execFileSync("codesign", ["--verify", "--strict", app]);
    if (
      !profile.development &&
      !existsSync(path.join(app, "Contents/PlugIns/AstrLinkWidgets.appex"))
    )
      throw new Error("Missing widget");
  } else if (
    installers &&
    !readFileSync(path.join(dir, ".mygo-files"), "utf8")
      .split("\n")
      .includes(path.basename(binary))
  )
    throw new Error("Executable missing from ownership list");
  if (installers) {
    const extension = mac ? ".dmg" : win ? "-amd64.exe" : ".deb";
    if (!readdirSync(dir).some((name) => name.endsWith(extension)))
      throw new Error("Missing " + extension);
  }
  execFileSync(
    "bun",
    ["../../scripts/check-no-production-models.mjs", "--packaged", dir],
    { cwd: root, stdio: "inherit" },
  );
}
