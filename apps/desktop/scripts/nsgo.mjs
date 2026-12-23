import { execFileSync, spawn } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readdirSync,
  renameSync,
  rmSync,
  watch,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { once } from "node:events";
import { setTimeout as delay } from "node:timers/promises";
import { desktopProfile, devURL, linkerFlags } from "./desktop-profile.mjs";
import {
  desktop,
  stageModule,
  validateStage,
  resolveTarget,
} from "./stage-nsgo.mjs";
import { executable, verifyDesktop } from "./verify-desktop.mjs";
import {
  checksums,
  packageUpdates,
  stageInstaller,
} from "./package-updates.mjs";

export const targets = {
  "darwin-arm64": "macos_arm64",
  "darwin-amd64": "macos_x64",
  "windows-amd64": "windows_x64",
  "linux-amd64": "linux_x64",
};
export function nativePlatform(os = process.platform, arch = process.arch) {
  const platform =
    (os === "win32" ? "windows" : os) + "-" + (arch === "x64" ? "amd64" : arch);
  if (!Object.hasOwn(targets, platform))
    throw new Error("Unsupported desktop platform " + platform);
  return platform;
}
export function buildArgs(platform, profile) {
  return [
    "tool",
    "nsgo",
    "build",
    "-channel",
    "none",
    "-installers=false",
    "-open=false",
    "-version",
    profile.version,
    "-target",
    targets[platform],
    "-output",
    "out",
    "-ldflags",
    linkerFlags(profile),
  ];
}

export function normalize(work, dir, platform, profile) {
  const out = path.join(work, "out");
  const bundles = readdirSync(out, { withFileTypes: true }).filter(
    (e) => e.isDirectory() && e.name.endsWith("-" + targets[platform]),
  );
  if (bundles.length !== 1) throw new Error("Missing or ambiguous NSGo output");
  const built = path.join(out, bundles[0].name);
  if (platform.startsWith("linux-"))
    renameSync(
      path.join(built, profile.productName),
      path.join(built, "astrlink"),
    );
  if (!existsSync(executable(built, platform, profile.productName)))
    throw new Error("Missing desktop executable");
  mkdirSync(path.dirname(dir), { recursive: true });
  rmSync(dir, { recursive: true, force: true });
  renameSync(built, dir);
}

const run = (cmd, args, cwd = desktop) =>
  execFileSync(cmd, args, {
    cwd,
    stdio: "inherit",
    env: { ...process.env, GOWORK: "off" },
  });
async function build(options) {
  const { root, platform, profile, dir, installers } = options;
  const { work, source, clean } = stageModule(root, platform, profile);
  try {
    resolveTarget(work, platform, profile);
    run("go", buildArgs(platform, profile), work);
    normalize(work, dir, platform, profile);
    if (platform.startsWith("darwin-")) {
      const { packageMacOS } = await import("./package-macos.mjs");
      packageMacOS(options);
    } else if (platform.startsWith("linux-")) {
      const { packageLinux } = await import("./package-linux.mjs");
      packageLinux({ ...options, source });
    } else if (installers) {
      const { packageWindows } = await import("./package-windows.mjs");
      await packageWindows(options);
    }
    if (installers) {
      if (platform.startsWith("darwin-"))
        stageInstaller(root, dir, "install.sh");
      else packageUpdates(root, platform, profile.version);
      checksums(dir);
    }
  } finally {
    clean();
  }
}

export async function waitForGeneration(child, signal) {
  for (let i = 0; i < 240; i++) {
    signal.throwIfAborted();
    if (child.exitCode !== null || child.signalCode)
      throw new Error("Rsbuild exited before startup");
    try {
      const res = await fetch(devURL + "/__astrlink_build", {
        signal: AbortSignal.timeout(1000),
      });
      if (res.ok && /^\d+$/.test(await res.text())) return;
    } catch {
      /* Rsbuild may still be binding its socket. */
    }
    await delay(250, undefined, { signal });
  }
  throw new Error("Timed out waiting for Rsbuild on " + devURL);
}

async function stop(child) {
  if (!child || child.exitCode !== null || child.signalCode) return;
  const done = once(child, "exit");
  child.kill("SIGTERM");
  const force = setTimeout(() => child.kill("SIGKILL"), 10000);
  try {
    await done;
  } finally {
    clearTimeout(force);
  }
}
function launch(options, args = []) {
  const { dir, platform, profile } = options;
  const binary = platform.startsWith("linux-")
    ? path.join(dir, "astrlink-launch")
    : executable(dir, platform, profile.productName);
  return spawn(binary, args, { cwd: desktop, stdio: "inherit" });
}

async function develop(options) {
  const { root } = options;
  const shutdown = new AbortController();
  const quit = () => shutdown.abort();
  const watchers = [];
  let app,
    rebuild,
    stale = false;
  process.on("SIGTERM", quit);
  process.on("SIGINT", quit);
  // Start the local executable directly, so shutdown also stops Rsbuild.
  const web = spawn(
    process.execPath,
    [path.join(root, "node_modules/@rsbuild/core/bin/rsbuild.js"), "dev"],
    { cwd: root, stdio: "inherit" },
  );
  web.once("exit", (code) => {
    if (!shutdown.signal.aborted) {
      process.exitCode = code || 1;
      quit();
    }
  });
  web.once("error", (error) => {
    process.exitCode = 1;
    console.error(error);
    quit();
  });
  const restart = async () => {
    if (rebuild) {
      stale = true;
      return;
    }
    do {
      stale = false;
      rebuild = (async () => {
        const previous = app;
        app = undefined;
        await stop(previous);
        if (shutdown.signal.aborted) return;
        await build(options);
        if (shutdown.signal.aborted) return;
        const child = launch(options);
        app = child;
        child.once("exit", (code) => {
          // A user quit ends the session. During a rebuild the coordinator
          // detached this child from app before requesting its exit.
          if (app !== child || shutdown.signal.aborted) return;
          process.exitCode = code ?? 1;
          quit();
        });
        child.once("error", (error) => {
          process.exitCode = 1;
          console.error(error);
          quit();
        });
      })();
      try {
        await rebuild;
      } catch (error) {
        console.error(error);
      } finally {
        rebuild = null;
      }
    } while (stale && !shutdown.signal.aborted);
  };
  let timer;
  try {
    await waitForGeneration(web, shutdown.signal);
    for (const sub of [
      ".",
      "internal",
      "src/i18n/locales",
      "../../core",
      "../../convo",
      "patches",
    ]) {
      const folder = path.join(root, sub);
      if (!existsSync(folder)) continue;
      watchers.push(
        watch(folder, { recursive: sub !== "." }, (_, name) => {
          if (
            !name ||
            !(
              /\.(?:go|mod|sum|s|m|h|patch)$/.test(name) ||
              name === "nsgo.yaml" ||
              sub === "src/i18n/locales" ||
              (sub === "internal" &&
                /^(ui[/\\]icons|agents[/\\]bundle)/.test(name))
            )
          )
            return;
          clearTimeout(timer);
          timer = setTimeout(restart, 250);
        }),
      );
    }
    await restart();
    if (!shutdown.signal.aborted) await once(shutdown.signal, "abort");
  } finally {
    quit();
    clearTimeout(timer);
    for (const watcher of watchers) watcher.close();
    await rebuild?.catch(() => {});
    await Promise.all([stop(app), stop(web)]);
    process.off("SIGTERM", quit);
    process.off("SIGINT", quit);
  }
}

export async function main([command, ...args]) {
  const platform = nativePlatform(),
    profile = desktopProfile(command === "dev");
  const dir = path.join(
    desktop,
    profile.development ? ".nsgo/dev" : "build",
    platform,
  );
  const options = {
    root: desktop,
    platform,
    profile,
    dir,
    installers: command === "build" || command === "verify",
  };
  if (command === "prepare") {
    const stage = stageModule(desktop, platform, profile);
    try {
      validateStage(stage.work);
      console.log("Prepared NSGo", stage.source);
    } finally {
      stage.clean();
    }
    return;
  }
  if (command === "verify") return verifyDesktop(options);
  if (!["dev", "start", "build"].includes(command))
    throw new Error("Expected dev, start, build, prepare or verify");
  run("bun", ["run", profile.development ? "branding:sync" : "build"]);
  if (!args.includes("--staged")) run("bun", ["run", "sidecar:build"]);
  if (platform.startsWith("darwin-") && !profile.development)
    run("bun", [
      "scripts/build-macos-widget.mjs",
      "--arch",
      platform.split("-")[1],
    ]);
  if (command === "dev") return develop(options);
  await build(options);
  if (command === "start") {
    const app = launch(options, args);
    const [code] = await once(app, "exit");
    process.exitCode = code ?? 1;
  }
}
if (
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
)
  await main(process.argv.slice(2));
