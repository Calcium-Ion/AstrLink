import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  readFileSync,
  readdirSync,
  writeFileSync,
  copyFileSync,
} from "node:fs";
import path from "node:path";

// Snapshot the clean NSGo output before creating any installer artifacts.
export function recordPayload(dir) {
  const entries = readdirSync(dir)
    .filter((name) => name !== ".mygo-files")
    .sort();
  if (!entries.length || entries.some((name) => /[:\\/\r\n]/.test(name)))
    throw new Error("Invalid payload");
  writeFileSync(path.join(dir, ".mygo-files"), entries.join("\n") + "\n");
  return [...entries, ".mygo-files"];
}

export function packageUpdates(
  root,
  platform,
  version,
  tag = "",
  env = process.env,
  run = execFileSync,
) {
  const dir = path.join(root, "build", platform);
  const args = [
    "run",
    "./cmd/astrlink-updatepack",
    "-target",
    platform,
    "-version",
    version,
    "-dir",
    dir,
  ];
  if (tag) {
    if (!env.MYGO_UPDATER_PRIVATE_KEY || !env.MYGO_UPDATER_PUBLIC_KEY)
      throw new Error("Update signing keys are required");
    args.push("-tag", tag);
  }
  // Keep the legacy signing key out of the Go subprocess.
  const buildEnv = { ...env };
  delete buildEnv.TAURI_SIGNING_PRIVATE_KEY;
  delete buildEnv.TAURI_SIGNING_PRIVATE_KEY_PASSWORD;
  if (!tag) delete buildEnv.MYGO_UPDATER_PRIVATE_KEY;
  run("go", args, { cwd: root, env: buildEnv, stdio: "inherit" });
}

export function stageInstaller(root, dir, name) {
  copyFileSync(path.join(root, "installer", name), path.join(dir, name));
}

export function checksums(dir) {
  const files = readdirSync(dir)
    .filter(
      (n) =>
        /\.(?:tar\.gz|deb|dmg|AppImage)$/.test(n) ||
        /^astrlink-setup-.*\.exe$/.test(n) ||
        /^install\.(sh|ps1)$/.test(n),
    )
    .sort();
  const sums = files.map(
    (n) =>
      createHash("sha256")
        .update(readFileSync(path.join(dir, n)))
        .digest("hex") +
      "  " +
      n,
  );
  writeFileSync(path.join(dir, "..", "SHA256SUMS"), sums.join("\n") + "\n");
}
