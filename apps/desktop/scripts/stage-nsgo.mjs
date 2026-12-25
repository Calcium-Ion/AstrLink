import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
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
export const moduleName = "github.com/nsgo-dev/nsgo";
// These Go packages embed JSON shared with the frontend.
export const embeddedJSONRoots = ["src/i18n/locales", "src/toys/pet-art"];

// Inherited -modfile flags must never redirect staging to another module.
export function goEnv() {
  return { ...process.env, GOWORK: "off", GOFLAGS: "" };
}

function copyModfiles(root, prefix) {
  const base = path.join(root, ".nsgo");
  mkdirSync(base, { recursive: true });
  const work = mkdtempSync(path.join(base, prefix));
  const clean = () => rmSync(work, { recursive: true, force: true });
  try {
    for (const name of ["go.mod", "go.sum"])
      copyFileSync(path.join(root, name), path.join(work, name));
    return { work, modfile: path.join(work, "go.mod"), clean };
  } catch (error) {
    clean();
    throw error;
  }
}

export function moduleSource(root = desktop, execute = execFileSync) {
  const sums = readFileSync(path.join(root, "go.sum"), "utf8").split(/\r?\n/);
  const prefix = `${moduleName} ${version} `;
  if (
    !sums.some(
      (line) => line.startsWith(prefix) && line.slice(prefix.length).trim(),
    )
  )
    throw new Error("Missing NSGo module checksum in go.sum");

  // Even an explicit download can update go.sum. Only trust the original pins.
  const { work, modfile, clean } = copyModfiles(root, "download-");
  try {
    const info = JSON.parse(
      execute(
        "go",
        [
          "mod",
          "download",
          "-json",
          "-modfile=" + modfile,
          moduleName + "@" + version,
        ],
        { cwd: work, env: goEnv(), encoding: "utf8" },
      ),
    );
    if (
      !info.Dir ||
      info.Version !== version ||
      !info.Sum ||
      !sums.includes(prefix + info.Sum)
    )
      throw new Error("NSGo module checksum mismatch");
    return info;
  } finally {
    clean();
  }
}

const expectedPatches = [
  "nsgo-v0.7.0-1-webview-transparency.patch",
  "nsgo-v0.7.0-2-webview-drag-regions.patch",
  "nsgo-v0.7.0-3-secondary-tray-click.patch",
  "nsgo-v0.7.0-4-linux-inactive-show.patch",
  "nsgo-v0.7.0-5-window-focus.patch",
  "nsgo-v0.7.0-6-windows-close-and-login.patch",
];

export function patchFiles(root) {
  const dir = path.join(root, "patches");
  const actual = existsSync(dir)
    ? readdirSync(dir).filter((name) => name.endsWith(".patch"))
    : [];
  const missing = expectedPatches.filter((name) => !actual.includes(name));
  const unexpected = actual.filter((name) => !expectedPatches.includes(name));
  if (missing.length || unexpected.length)
    throw new Error(
      "Invalid NSGo patch set" +
        (missing.length ? " (missing " + missing.join(", ") + ")" : "") +
        (unexpected.length
          ? " (unexpected " + unexpected.join(", ") + ")"
          : ""),
    );
  return expectedPatches.map((name) => path.join(dir, name));
}

export const apiProbeSource = `package probe

import (
  "${moduleName}/core"
  "${moduleName}/desktop"
)

var _ interface{ SetWebTransparent(bool) } = (*core.Ref)(nil)
var _ interface{ SetWebDragRegions([]core.Bounds) } = (*core.Ref)(nil)
var _ interface{ OnWebCreated(*core.Scope, func()) } = (*core.Ref)(nil)
var _ interface{ OnSecondaryClick(func()) } = (*desktop.Tray)(nil)
var _ interface{ ShowInactive() } = (*desktop.Window)(nil)
var _ interface{ Focused() bool; OnFocus(*core.Scope, func(bool)) } = (*desktop.Window)(nil)
var _ interface{ RequestClose() } = (*desktop.Window)(nil)
`;

// Build a non-main package in the patched module's dependency context.
// Keep the probe outside the shared cache entry and skip linking or running it.
function verifyAPIs(source, platform) {
  const tmp = mkdtempSync(path.join(path.dirname(source), "probe-"));
  try {
    const probe = path.resolve(tmp, "probe.go");
    writeFileSync(probe, apiProbeSource);
    const env = { ...goEnv(), CGO_ENABLED: "0" };
    if (platform) [env.GOOS, env.GOARCH] = platform.split("-");
    execFileSync("go", ["build", "-mod=readonly", "-buildvcs=false", probe], {
      cwd: source,
      env,
      stdio: "pipe",
    });
    return source;
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
}

export function patchedModule(root, { info, platform } = {}) {
  const patches = patchFiles(root);
  info ??= moduleSource(root);
  const hash = createHash("sha256").update(version).update(info.Sum);
  for (const file of patches)
    hash
      .update(path.basename(file))
      .update(createHash("sha256").update(readFileSync(file)).digest());
  const cache = path.join(root, ".nsgo", "modules");
  const dest = path.join(cache, version + "-" + hash.digest("hex"));
  if (existsSync(path.join(dest, "go.mod"))) return verifyAPIs(dest, platform);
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
    verifyAPIs(work, platform);
    try {
      renameSync(work, dest);
    } catch (error) {
      if (!existsSync(path.join(dest, "go.mod"))) throw error;
      return verifyAPIs(dest, platform);
    }
    return dest;
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

function replaceModules(root, work, source) {
  execFileSync(
    "go",
    [
      "mod",
      "edit",
      "-modfile=" + path.join(work, "go.mod"),
      `-replace=${moduleName}=${source}`,
      ...["core", "convo"].map(
        (name) =>
          `-replace=github.com/QuantumNous/astrlink/${name}=${path.resolve(root, "../..", name)}`,
      ),
    ],
    { cwd: work, env: goEnv() },
  );
}

// Keep tests in the checkout so repository-relative fixtures still resolve.
export function stageTestModfile(root, { platform, source } = {}) {
  source ??= patchedModule(root, { platform });
  const { work, modfile, clean } = copyModfiles(root, "test-");
  try {
    replaceModules(root, work, source);
    return { modfile, source, clean };
  } catch (error) {
    clean();
    throw error;
  }
}

export function stageModule(
  root,
  platform,
  profile,
  source = patchedModule(root, { platform }),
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
      ...embeddedJSONRoots,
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
    replaceModules(root, work, source);
    return { work, source, clean };
  } catch (error) {
    clean();
    throw error;
  }
}

// Check platform-only dependencies before the CLI's license scan. Staging
// must not hide a missing requirement in the checked-in module.
export function resolveTarget(work, platform, profile) {
  const [GOOS, GOARCH] = platform.split("-");
  execFileSync(
    "go",
    [
      "list",
      "-mod=readonly",
      "-deps",
      ...(profile.embeddedAssets ? ["-tags=astrlink_assets"] : []),
      ".",
    ],
    {
      cwd: work,
      env: { ...goEnv(), GOOS, GOARCH, CGO_ENABLED: "0" },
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
      env: goEnv(),
      stdio: "inherit",
    });
  } finally {
    rmSync(probe, { force: true });
  }
}
