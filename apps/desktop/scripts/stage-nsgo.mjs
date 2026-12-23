import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { projectConfig } from "./desktop-profile.mjs";

export const desktop = fileURLToPath(new URL("../", import.meta.url));
export const version = "v0.7.0";
const moduleName = "github.com/nsgo-dev/nsgo";
const goEnv = { ...process.env, GOWORK: "off" };
export function moduleSource(root = desktop) {
  const info = JSON.parse(
    execFileSync(
      "go",
      ["mod", "download", "-json", moduleName + "@" + version],
      { cwd: root, env: goEnv, encoding: "utf8" },
    ),
  );
  const sums = readFileSync(path.join(root, "go.sum"), "utf8").split(/\r?\n/);
  if (
    !info.Dir ||
    info.Version !== version ||
    !info.Sum ||
    !sums.includes(`${moduleName} ${version} ${info.Sum}`)
  )
    throw new Error("NSGo module checksum mismatch");
  return info;
}

export function patchFiles(root) {
  const dir = path.join(root, "patches");
  return existsSync(dir)
    ? readdirSync(dir)
        .filter(
          (name) =>
            name.startsWith("nsgo-" + version + "-") && name.endsWith(".patch"),
        )
        .sort()
        .map((name) => path.join(dir, name))
    : [];
}

export function patchedModule(root, info = moduleSource(root)) {
  const patches = patchFiles(root);
  const hash = createHash("sha256").update(version).update(info.Sum);
  for (const file of patches)
    hash
      .update(path.basename(file))
      .update(createHash("sha256").update(readFileSync(file)).digest());
  const cache = path.join(root, ".nsgo", "modules");
  const dest = path.join(cache, version + "-" + hash.digest("hex"));
  if (existsSync(path.join(dest, "go.mod"))) return dest;
  mkdirSync(cache, { recursive: true });
  const work = mkdtempSync(path.join(cache, "stage-"));
  try {
    cpSync(info.Dir, work, { recursive: true, verbatimSymlinks: true });
    // A Go module cache is read-only. Only the private copy is writable.
    for (const entry of readdirSync(work, {
      recursive: true,
      withFileTypes: true,
    })) {
      if (entry.isSymbolicLink()) throw new Error("Unexpected module symlink");
      const file = path.join(entry.parentPath, entry.name);
      chmodSync(file, statSync(file).mode | 0o200);
    }
    for (const patch of patches)
      execFileSync("git", ["apply", "--whitespace=error", patch], {
        cwd: work,
        stdio: "pipe",
        env: { ...process.env, GIT_CEILING_DIRECTORIES: cache },
      });
    try {
      renameSync(work, dest);
    } catch (error) {
      if (!existsSync(path.join(dest, "go.mod"))) throw error;
    }
    return dest;
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

export function stageModule(
  root,
  platform,
  profile,
  source = patchedModule(root),
) {
  const base = path.join(root, ".nsgo");
  mkdirSync(base, { recursive: true });
  const work = mkdtempSync(path.join(base, "build-"));
  const clean = () => rmSync(work, { recursive: true, force: true });
  try {
    const copy = (name, to = name) =>
      cpSync(path.join(root, name), path.join(work, to), {
        recursive: true,
        verbatimSymlinks: true,
      });
    for (const name of readdirSync(root))
      if (/\.(go|mod|sum|s|m|h|c|syso)$/.test(name)) copy(name);
    for (const name of [
      "internal",
      "src/i18n/locales",
      "icons",
      ...(profile.embeddedAssets ? ["dist"] : []),
    ])
      if (existsSync(path.join(root, name))) copy(name);
    if (existsSync(path.join(root, "resources", platform)))
      copy(path.join("resources", platform), "resources");
    const yaml = readFileSync(path.join(root, "nsgo.yaml"), "utf8").replaceAll(
      "\r\n",
      "\n",
    );
    writeFileSync(path.join(work, "nsgo.yaml"), projectConfig(yaml, profile));
    execFileSync(
      "go",
      [
        "mod",
        "edit",
        `-replace=${moduleName}=${source}`,
        ...["core", "convo"].map(
          (name) =>
            `-replace=github.com/QuantumNous/astrlink/${name}=${path.resolve(root, "../..", name)}`,
        ),
      ],
      { cwd: work, env: goEnv },
    );
    return { work, source, clean };
  } catch (error) {
    clean();
    throw error;
  }
}

// Resolve platform-only NSGo dependencies (notably the QR decoder on
// Windows and Linux) before the CLI runs its read-only license scan.
// Only the disposable module may acquire additional requirements.
export function resolveTarget(work, platform, profile) {
  const [GOOS, GOARCH] = platform.split("-");
  execFileSync(
    "go",
    [
      "list",
      "-mod=mod",
      "-deps",
      ...(profile.embeddedAssets ? ["-tags=astrlink_assets"] : []),
      ".",
    ],
    {
      cwd: work,
      env: { ...goEnv, GOOS, GOARCH, CGO_ENABLED: "0" },
      stdio: ["ignore", "ignore", "inherit"],
    },
  );
}

// Validate the exact staged YAML with the pinned (and patched) loader.
export function validateStage(work) {
  const probe = path.join(work, "check-config.go");
  writeFileSync(
    probe,
    `package main
import ("log"; "github.com/nsgo-dev/nsgo/project")
func main(){if _, err:=project.Load("."); err!=nil{log.Fatal(err)}}
`,
  );
  try {
    execFileSync("go", ["run", probe], {
      cwd: work,
      env: goEnv,
      stdio: "inherit",
    });
  } finally {
    rmSync(probe, { force: true });
  }
}
