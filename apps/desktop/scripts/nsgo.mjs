import { execFileSync, spawn } from "node:child_process";
import {
  existsSync,
  lstatSync,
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
  embeddedJSONRoots,
  goEnv,
  localModules,
  patchFiles,
  stageModule,
  stageTestModfile,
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

function runNSGoTests(execute, source, modules, tests) {
  let output, failure;
  try {
    output = execute(
      "go",
      [
        "test",
        "-json",
        "-mod=readonly",
        "-count=1",
        "-run",
        "^(" + tests.join("|") + ")$",
        ...modules,
      ],
      {
        cwd: source,
        env: goEnv(),
        encoding: "utf8",
        stdio: ["ignore", "pipe", "inherit"],
      },
    );
  } catch (error) {
    // A failing go test still reports individual results on stdout.
    if (error.stdout == null) throw error;
    output = error.stdout;
    failure = error;
  }
  const pending = new Set(tests);
  for (const line of output.toString().split(/\r?\n/)) {
    if (!line) continue;
    const event = JSON.parse(line);
    if (event.Output) process.stdout.write(event.Output);
    if (event.Action === "pass") pending.delete(event.Test);
  }
  if (pending.size)
    throw new Error(
      "Patched NSGo tests missing or not passed: " + [...pending].join(", "),
      { cause: failure },
    );
  if (failure) throw failure;
}

export function testDesktop(
  root,
  platform,
  args,
  { stage = stageTestModfile, execute = execFileSync } = {},
) {
  const { modfile, source, clean } = stage(root, { platform });
  try {
    const packages = ["-modfile=" + modfile, "./..."];
    const env = goEnv();
    execute("go", ["vet", ...packages], { cwd: root, stdio: "inherit", env });
    execute("go", ["test", ...packages, ...args], {
      cwd: root,
      stdio: "inherit",
      env: { ...env, ASTRLINK_NSGO_PATCHED: "1" },
    });

    // Keep tests that display windows out of this run. Native checks use
    // hidden windows or stub out the platform's ordering and activation.
    const tests = [
      "TestShowInactiveNeedsGTKConfirmation",
      "TestWebViewConfiguresLoadsAndReports",
      "TestTrayClickReportsCurrentBoundsWithoutChangingCallbacks",
      "TestWindowClosingCancels",
      "TestWindowFocused",
      "TestWindowCapabilitiesFromAppAndTrayScopes",
      "TestValidateItemAllDeclaredKinds",
      "TestValidateItemRejectsInvalid",
      "TestLoginLaunchHandoff",
    ];
    const modules = [
      "./core",
      "./desktop",
      "./internal/driver",
      "./internal/engine",
    ];
    if (platform.startsWith("darwin-")) {
      modules.push("./internal/platform/macos");
      tests.push(
        "TestOrderFrontKeepsTheDockAnimation",
        "TestNonactivatingWindowPanel",
      );
    } else if (platform.startsWith("linux-")) {
      modules.push("./internal/platform/linux");
      tests.push(
        "TestShowInactiveRefusesWithoutX11",
        "TestLoginProgramPrefersLauncherOutsideImage",
      );
    } else if (platform.startsWith("windows-")) {
      modules.push("./internal/platform/windows");
      tests.push(
        "TestWebWithoutRuntimeReportsTheMissingEngine",
        "TestWebStartFailureReportsTheHRESULT",
        "TestWindowCloseDoesNotCommitToDestruction",
        "TestPrimaryFinishQuitDestroysWindowOnClose",
        "TestTrayEventsDecodeVersion4",
        "TestTrayDoubleClick",
      );
    }
    runNSGoTests(execute, source, modules, tests);
  } finally {
    clean();
  }
}

function frontendOptions(root) {
  return {
    cwd: root,
    stdio: "inherit",
    env: { ...process.env, GOWORK: "off", PUBLIC_ASTRLINK_EDITION: "desktop" },
  };
}

export function buildFrontend(root, execute = execFileSync) {
  // Rsbuild writes the Web Edition to dist-web. Require this desktop build
  // to produce its own entry point, even when an older dist was present.
  const index = path.join(root, "dist/index.html");
  rmSync(index, { force: true });
  execute("bun", ["run", "build"], frontendOptions(root));
  const entry = lstatSync(index, { throwIfNoEntry: false });
  if (!entry?.isFile() || !entry.size)
    throw new Error("Desktop build did not produce a fresh dist/index.html");
}

export function startDevServer(root, start = spawn) {
  // Launch the local executable directly so shutdown also stops Rsbuild.
  return start(
    process.execPath,
    [path.join(root, "node_modules/@rsbuild/core/bin/rsbuild.js"), "dev"],
    frontendOptions(root),
  );
}

async function build(options) {
  const { root, platform, profile, dir, installers } = options;
  if (!profile.embeddedAssets) {
    const helper = platform.startsWith("windows-")
      ? "astrlink-input.exe"
      : "astrlink-input";
    run(
      "go",
      [
        "build",
        "-trimpath",
        "-o",
        path.join(root, "resources", platform, "bin", helper),
        "./cmd/astrlink-input",
      ],
      root,
    );
  }
  if (profile.embeddedAssets) buildFrontend(root);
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

export async function stop(
  child,
  { platform = process.platform, graceMs = 8000, supervised = true } = {},
) {
  if (!child || child.exitCode !== null || child.signalCode) return;
  const done = once(child, "exit");
  if (supervised && child.stdin?.writable) {
    // A concurrent user quit can close the read end before this write.
    child.stdin.once("error", (err) => {
      if (err.code !== "EPIPE") console.error(err);
    });
    child.stdin.end("quit\n");
  }
  // On Windows SIGTERM terminates a process immediately. The desktop
  // needs time to shut down Core. Rsbuild has no supervision pipe.
  if (platform !== "win32" || !supervised) child.kill("SIGTERM");
  // Core.StopAndWait can take two three-second waits during shutdown.
  const force = setTimeout(() => {
    if (child.exitCode === null && !child.signalCode) child.kill("SIGKILL");
  }, graceMs);
  try {
    await done;
  } finally {
    clearTimeout(force);
  }
}

const sidecarRoots = localModules.map((name) => `../../${name}`);
const watchRoots = [
  ".",
  "internal",
  "cmd/astrlink-input",
  ...embeddedJSONRoots,
  ...sidecarRoots,
  "patches",
];

function ignoredWatchPath(name) {
  return /(?:^|[/\\])(?:\.[^/\\]+|node_modules|bin|dist|dist-web)(?:$|[/\\])/.test(
    name,
  );
}

export function matchesDevWatch(sub, name) {
  if (!name || ignoredWatchPath(name)) return false;
  if (sidecarRoots.includes(sub)) {
    return /\.(?:go|mod|sum|s|m|h|json|js|mjs|cjs|ts|md|txt|sql|yaml|yml)$/.test(
      name,
    );
  }
  return (
    /\.(?:go|mod|sum|s|m|h|patch)$/.test(name) ||
    name === "nsgo.yaml" ||
    (embeddedJSONRoots.includes(sub) && name.endsWith(".json")) ||
    (sub === "internal" &&
      /^toys[/\\]view[/\\]marks[/\\](?:[^/\\]+\.svg|LICENSE)$/.test(name)) ||
    (sub === "internal" && /^(ui[/\\]icons|agents[/\\]bundle)/.test(name))
  );
}

function statSignature(file) {
  const info = lstatSync(file, { throwIfNoEntry: false });
  if (!info) return null;
  if (info.isDirectory()) return "dir";
  return `${info.ino}:${info.size}:${info.mtimeMs}:${info.ctimeMs}`;
}

// macOS APFS clonefile (used by fs.cpSync during NSGo staging) emits FSEvents
// "change" notifications on source files without altering their contents or
// metadata. Track inode/size/mtime/ctime so only real edits trigger restarts.
export function createWatchFilter(root, subs = watchRoots) {
  const snapshots = new Map();
  const scanSub = (sub, recordChanges) => {
    const folder = path.resolve(root, sub);
    const seen = new Set();
    let changed = null;
    if (existsSync(folder)) {
      const recursive = sub !== ".";
      const visit = (dir, prefix) => {
        for (const entry of readdirSync(dir, { withFileTypes: true })) {
          const rel = prefix ? path.join(prefix, entry.name) : entry.name;
          if (ignoredWatchPath(rel)) continue;
          const full = path.join(dir, entry.name);
          if (entry.isDirectory()) {
            if (recursive) visit(full, rel);
            continue;
          }
          if (!matchesDevWatch(sub, rel)) continue;
          seen.add(full);
          const sig = statSignature(full);
          if (sig && sig !== "dir" && snapshots.get(full) !== sig) {
            snapshots.set(full, sig);
            if (recordChanges) changed ??= rel;
          }
        }
      };
      visit(folder, "");
    }
    if (recordChanges) {
      const prefix = folder + path.sep;
      for (const key of snapshots.keys()) {
        if (key.startsWith(prefix) && !seen.has(key)) {
          snapshots.delete(key);
          changed ??= path.relative(folder, key);
        }
      }
    }
    return changed;
  };
  for (const sub of subs) scanSub(sub, false);

  return (sub, name) => {
    if (!name) return scanSub(sub, true);
    if (!matchesDevWatch(sub, name)) return null;
    const full = path.resolve(root, sub, name);
    const sig = statSignature(full);
    if (sig === "dir") return null;
    const prev = snapshots.get(full) ?? null;
    if (sig === prev) return null;
    if (sig === null) snapshots.delete(full);
    else snapshots.set(full, sig);
    return name;
  };
}

// The full sidecar:build also stages runtimes and builds Rust workers.
// For Go edits repeat just its two Go builds into the resources NSGo copies.
function buildGoSidecars({ root, platform, profile }, execute) {
  const bin = path.join(root, "resources", platform, "bin");
  mkdirSync(bin, { recursive: true });
  const suffix = platform.startsWith("windows-") ? ".exe" : "";
  for (const name of ["astrlink-core", "astrlink-cli"]) {
    const args = ["build", "-trimpath"];
    if (name === "astrlink-core")
      args.push(
        "-ldflags",
        `-X github.com/QuantumNous/astrlink/core/internal/buildinfo.Version=${profile.version}`,
      );
    args.push("-o", path.join(bin, name + suffix), "./cmd/" + name);
    execute("go", args, path.resolve(root, "../../core"));
  }
}

export function devBuilder(
  options,
  { execute = run, buildDesktop = build } = {},
) {
  let sidecarsDirty = false;
  return {
    changed(sub, name) {
      // Include go:embed inputs. Remember these across debounced desktop
      // changes and during shutdown of the previous process.
      if (!matchesDevWatch(sub, name)) return false;
      if (sidecarRoots.includes(sub)) sidecarsDirty = true;
      return true;
    },
    async build() {
      if (sidecarsDirty) {
        buildGoSidecars(options, execute);
        // A failed build must be retried before launching any desktop.
        sidecarsDirty = false;
      }
      await buildDesktop(options);
    },
  };
}

export function launch(options, args = [], start = spawn) {
  const { dir, platform, profile } = options;
  const binary = platform.startsWith("linux-")
    ? path.join(dir, "astrlink-launch")
    : executable(dir, platform, profile.productName);
  return start(
    binary,
    args,
    profile.development
      ? {
          cwd: desktop,
          stdio: ["pipe", "inherit", "inherit"],
          env: { ...process.env, ASTRLINK_DEV_SHUTDOWN_STDIN: "1" },
        }
      : { cwd: desktop, stdio: "inherit" },
  );
}

async function develop(options) {
  const { root } = options;
  const builder = devBuilder(options);
  const shutdown = new AbortController();
  const quit = () => shutdown.abort();
  const watchers = [];
  let app,
    rebuild,
    stale = false;
  process.on("SIGTERM", quit);
  process.on("SIGINT", quit);
  const web = startDevServer(root);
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
        await builder.build();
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
    const hasChanged = createWatchFilter(root, watchRoots);
    for (const sub of watchRoots) {
      const folder = path.join(root, sub);
      if (!existsSync(folder)) continue;
      watchers.push(
        watch(folder, { recursive: sub !== "." }, (_, name) => {
          const changed = hasChanged(sub, name);
          if (!changed || !builder.changed(sub, changed)) return;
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
    await Promise.all([stop(app), stop(web, { supervised: false })]);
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
  if (command === "test") return testDesktop(desktop, platform, args);
  if (command === "verify") return verifyDesktop(options);
  if (!["dev", "start", "build"].includes(command))
    throw new Error("Expected dev, start, build, prepare, test or verify");
  patchFiles(desktop);
  if (profile.development) run("bun", ["run", "branding:sync"]);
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
