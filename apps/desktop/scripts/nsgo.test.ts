import { afterEach, it, expect, vi } from "vitest";
import { execFileSync, spawn, type SpawnOptions } from "node:child_process";
import { EventEmitter, once } from "node:events";
import {
  cpSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
  existsSync,
} from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import {
  nativePlatform,
  testDesktop,
  buildArgs,
  normalize,
  targets,
  buildFrontend,
  startDevServer,
  devBuilder,
  createWatchFilter,
  matchesDevWatch,
  launch,
  stop,
} from "./nsgo.mjs";
import { desktopProfile } from "./desktop-profile.mjs";
import {
  desktop,
  moduleName,
  moduleSource,
  stageModule,
  stageTestModfile,
  version,
} from "./stage-nsgo.mjs";

const dirs: string[] = [];
function fixture() {
  const dir = mkdtempSync(path.join(tmpdir(), "nsgo-build-"));
  dirs.push(dir);
  return dir;
}

afterEach(() => {
  vi.unstubAllEnvs();
  vi.useRealTimers();
  for (const dir of dirs.splice(0))
    rmSync(dir, { recursive: true, force: true });
});

it("requires a pinned module checksum before attempting a download", () => {
  const root = fixture();
  const sum = `${moduleName} ${version}/go.mod h1:metadata\n`;
  writeFileSync(path.join(root, "go.mod"), "module example.com/host\n");
  writeFileSync(path.join(root, "go.sum"), sum);
  const execute = vi.fn();
  expect(() => moduleSource(root, execute)).toThrow(
    "Missing NSGo module checksum",
  );
  expect(execute).not.toHaveBeenCalled();
  expect(readFileSync(path.join(root, "go.sum"), "utf8")).toBe(sum);
});

it("isolates downloads from GOFLAGS and rejects a checksum added by the download", () => {
  const root = fixture();
  const mod = "module example.com/host\n";
  const sum = `${moduleName} ${version} h1:pinned\n`;
  writeFileSync(path.join(root, "go.mod"), mod);
  writeFileSync(path.join(root, "go.sum"), sum);
  vi.stubEnv("GOFLAGS", "-modfile=" + path.join(root, "go.mod"));
  const download = vi.fn((cmd, args, { cwd, env }) => {
    expect(cmd).toBe("go");
    expect(args).toContain("-modfile=" + path.join(cwd, "go.mod"));
    expect(env.GOFLAGS).toBe("");
    expect(path.dirname(cwd)).toBe(path.join(root, ".nsgo"));
    expect(readFileSync(path.join(cwd, "go.mod"), "utf8")).toBe(mod);
    expect(readFileSync(path.join(cwd, "go.sum"), "utf8")).toBe(sum);
    writeFileSync(path.join(cwd, "go.mod"), "changed");
    writeFileSync(
      path.join(cwd, "go.sum"),
      `${moduleName} ${version} h1:changed\n`,
    );
    return JSON.stringify({ Dir: root, Version: version, Sum: "h1:changed" });
  });
  expect(() => moduleSource(root, download)).toThrow("checksum mismatch");
  expect(readdirSync(path.join(root, ".nsgo"))).toEqual([]);
  expect(readFileSync(path.join(root, "go.mod"), "utf8")).toBe(mod);
  expect(readFileSync(path.join(root, "go.sum"), "utf8")).toBe(sum);
});

it("ignores GOFLAGS redirecting staged replacements to the checkout", () => {
  const repo = fixture();
  const root = path.join(repo, "apps/desktop");
  const source = path.join(repo, "patched nsgo");
  mkdirSync(root, { recursive: true });
  const mod = `module github.com/QuantumNous/astrlink/desktop
replace github.com/QuantumNous/astrlink/core => ../../core
replace github.com/QuantumNous/astrlink/convo => ../../convo
replace github.com/QuantumNous/astrlink/contracts => ../../contracts
`;
  writeFileSync(path.join(root, "go.mod"), mod);
  writeFileSync(path.join(root, "go.sum"), "original");
  vi.stubEnv("GOFLAGS", "-modfile=" + path.join(root, "go.mod"));
  const staged = stageTestModfile(root, { source });
  const work = path.dirname(staged.modfile);
  expect(path.dirname(work)).toBe(path.join(root, ".nsgo"));
  expect(path.basename(work)).toMatch(/^test-/);
  expect(staged.source).toBe(source);
  const { Replace } = JSON.parse(
    execFileSync("go", ["mod", "edit", "-json"], {
      cwd: work,
      env: { ...process.env, GOWORK: "off", GOFLAGS: "" },
      encoding: "utf8",
    }),
  );
  expect(
    Object.fromEntries(
      Replace.map(
        ({ Old, New }: { Old: { Path: string }; New: { Path: string } }) => [
          Old.Path,
          path.normalize(New.Path),
        ],
      ),
    ),
  ).toEqual({
    [moduleName]: source,
    "github.com/QuantumNous/astrlink/core": path.join(repo, "core"),
    "github.com/QuantumNous/astrlink/convo": path.join(repo, "convo"),
    "github.com/QuantumNous/astrlink/contracts": path.join(repo, "contracts"),
  });
  expect(readFileSync(path.join(work, "go.sum"), "utf8")).toBe("original");
  writeFileSync(path.join(work, "go.sum"), "changed");
  staged.clean();
  expect(existsSync(work)).toBe(false);
  expect(readFileSync(path.join(root, "go.mod"), "utf8")).toBe(mod);
  expect(readFileSync(path.join(root, "go.sum"), "utf8")).toBe("original");
});

it("cleans an incomplete modfile stage when copying fails", () => {
  const root = fixture();
  writeFileSync(path.join(root, "go.mod"), "module example.com/host\n");
  expect(() => stageTestModfile(root, { source: root })).toThrow(/go.sum/);
  expect(readdirSync(path.join(root, ".nsgo"))).toEqual([]);
});

it("rebuilds for edited native pet marks and their license", () => {
  const root = fixture();
  const marks = path.join("toys", "view", "marks");
  const dir = path.join(root, "internal", marks);
  cpSync(path.join(desktop, "internal", marks), dir, { recursive: true });
  const changed = createWatchFilter(root, ["internal"]);
  for (const file of ["deepseek.svg", "LICENSE"]) {
    const name = path.join(marks, file);
    expect(changed("internal", name)).toBeNull();
    writeFileSync(path.join(dir, file), "edited");
    expect(changed("internal", name)).toBe(name);
  }
  expect(matchesDevWatch("internal", path.join(marks, "preview.png"))).toBe(
    false,
  );
});

it("stages and watches the shared pet kits even without a frontend build", () => {
  const repo = fixture();
  const root = path.join(repo, "apps/desktop");
  const art = "src/toys/pet-art";
  const dir = path.join(root, art);
  cpSync(path.join(desktop, art), dir, { recursive: true });
  writeFileSync(path.join(root, "go.mod"), "module example.com/host\n");
  writeFileSync(path.join(root, "nsgo.yaml"), "build:\n");
  const changed = createWatchFilter(root);
  const stage = stageModule(root, "darwin-arm64", desktopProfile(true), repo);
  try {
    for (const name of [
      "embed.go",
      "claude.json",
      "codex.json",
      "deepseek.json",
      "gemini.json",
    ]) {
      const file = path.join(dir, name);
      expect(readFileSync(path.join(stage.work, art, name))).toEqual(
        readFileSync(file),
      );
      expect(changed(art, name)).toBeNull();
      writeFileSync(file, "edited");
      expect(changed(art, name)).toBe(name);
    }
    expect(matchesDevWatch(art, "preview.tsx")).toBe(false);
  } finally {
    stage.clean();
  }
});

function goTestOutput(args: string[], loginAction = "pass") {
  const filter = args[args.indexOf("-run") + 1];
  const tests = filter.slice(2, -2).split("|");
  const events = tests.map((Test) => ({
    Action: Test === "TestLoginLaunchHandoff" ? loginAction : "pass",
    Test,
  }));
  return (
    [
      ...events.filter(({ Action }) => Action !== "missing"),
      { Action: "pass", Package: "github.com/nsgo-dev/nsgo/core" },
    ]
      .map((event) => JSON.stringify(event))
      .join("\r\n") + "\r\n"
  );
}

it.each([
  ["darwin-arm64", "./internal/platform/macos", "TestNonactivatingWindowPanel"],
  [
    "linux-amd64",
    "./internal/platform/linux",
    "TestShowInactiveRefusesWithoutX11",
  ],
  [
    "windows-amd64",
    "./internal/platform/windows",
    "TestWebWithoutRuntimeReportsTheMissingEngine",
  ],
])(
  "tests the checkout and only headless NSGo cases on %s",
  (platform, native, regression) => {
    const root = fixture();
    const modfile = path.join(root, ".nsgo/test-work/go.mod");
    const source = path.join(root, "module");
    const clean = vi.fn();
    const stage = vi.fn(() => ({ modfile, source, clean }));
    vi.stubEnv("GOFLAGS", "-modfile=/elsewhere");
    const execute = vi.fn((_cmd: string, args: string[]) =>
      args.includes("-json") ? goTestOutput(args) : undefined,
    );
    const args = ["-race", "-run", "TestPatchedNSGo"];
    testDesktop(root, platform, args, { stage, execute });
    expect(stage).toHaveBeenCalledWith(root, { platform });
    const packages = ["-modfile=" + modfile, "./..."];
    const env = expect.objectContaining({ GOWORK: "off", GOFLAGS: "" });
    expect(execute.mock.calls).toEqual([
      ["go", ["vet", ...packages], { cwd: root, stdio: "inherit", env }],
      [
        "go",
        ["test", ...packages, ...args],
        {
          cwd: root,
          stdio: "inherit",
          env: expect.objectContaining({
            GOWORK: "off",
            GOFLAGS: "",
            ASTRLINK_NSGO_PATCHED: "1",
          }),
        },
      ],
      [
        "go",
        [
          "test",
          "-json",
          "-mod=readonly",
          "-count=1",
          "-run",
          expect.any(String),
          "./core",
          "./desktop",
          "./internal/driver",
          "./internal/engine",
          ...(native ? [native] : []),
        ],
        expect.objectContaining({
          cwd: source,
          env,
          encoding: "utf8",
          stdio: ["ignore", "pipe", "inherit"],
        }),
      ],
    ]);
    const moduleArgs = execute.mock.calls[2][1];
    const filter = new RegExp(moduleArgs[moduleArgs.indexOf("-run") + 1]);
    expect(filter.test("TestShowInactiveNeedsGTKConfirmation")).toBe(true);
    expect(filter.test("TestWindowFocused")).toBe(true);
    expect(filter.test("TestOrderFrontKeepsTheDockAnimation")).toBe(
      platform.startsWith("darwin-"),
    );
    expect(filter.test("TestWebStartFailureReportsTheHRESULT")).toBe(
      platform.startsWith("windows-"),
    );
    expect(filter.test(regression!)).toBe(true);
    expect(filter.test("TestNativeWindow")).toBe(false);
    expect(clean).toHaveBeenCalledOnce();
  },
);

it.each(["missing", "skip", "fail"])(
  "rejects a %s patched NSGo test and cleans up",
  (action) => {
    const clean = vi.fn();
    const stage = () => ({ modfile: "go.mod", source: "patched", clean });
    const execute = (_cmd: string, args: string[]) => {
      if (!args.includes("-json")) return;
      const stdout = goTestOutput(args, action);
      if (action === "fail")
        throw Object.assign(new Error("go test failed"), { stdout });
      return stdout;
    };
    expect(() =>
      testDesktop(fixture(), "darwin-arm64", [], { stage, execute }),
    ).toThrow(
      "Patched NSGo tests missing or not passed: TestLoginLaunchHandoff",
    );
    expect(clean).toHaveBeenCalledOnce();
  },
);

it("cleans the patched modfile and stops on a failed vet", () => {
  const clean = vi.fn();
  const stage = () => ({ modfile: "go.mod", source: "patched", clean });
  const execute = vi.fn(() => {
    throw new Error("vet failed");
  });
  expect(() =>
    testDesktop(fixture(), "darwin-amd64", [], { stage, execute }),
  ).toThrow("vet failed");
  expect(execute).toHaveBeenCalledOnce();
  expect(clean).toHaveBeenCalledOnce();
});

it("always builds and serves the desktop edition, even in a Web Edition shell", () => {
  vi.stubEnv("PUBLIC_ASTRLINK_EDITION", "web");
  const root = fixture();
  const options = expect.objectContaining({
    cwd: root,
    env: expect.objectContaining({ PUBLIC_ASTRLINK_EDITION: "desktop" }),
  });
  const build = vi.fn(() => {
    mkdirSync(path.join(root, "dist"));
    writeFileSync(path.join(root, "dist/index.html"), "<html>desktop</html>");
  });
  buildFrontend(root, build);
  expect(build).toHaveBeenCalledWith("bun", ["run", "build"], options);
  const start = vi.fn();
  startDevServer(root, start);
  expect(start).toHaveBeenCalledWith(
    process.execPath,
    [expect.stringContaining("rsbuild.js"), "dev"],
    options,
  );
  expect(process.env.PUBLIC_ASTRLINK_EDITION).toBe("web");
});

it("rejects missing, stale or empty desktop output when only dist-web was built", () => {
  const root = fixture();
  const index = path.join(root, "dist/index.html");
  mkdirSync(path.dirname(index));
  mkdirSync(path.join(root, "dist-web"));
  writeFileSync(index, "previous desktop");
  const webOnly = () =>
    writeFileSync(path.join(root, "dist-web/index.html"), "web");
  expect(() => buildFrontend(root, webOnly)).toThrow("fresh dist/index.html");
  expect(() => buildFrontend(root, () => writeFileSync(index, ""))).toThrow(
    "fresh dist/index.html",
  );
});

it.each([
  ["../../core", "internal/handler.go"],
  ["../../convo", "message.go"],
  ["../../contracts", "connect/protocol.go"],
  ["../../core", "clientcatalog/clients.json"],
])(
  "rebuilds both Go sidecars before the desktop for %s/%s",
  async (sub, file) => {
    const root = path.join(fixture(), "apps/desktop");
    const watched = path.resolve(root, sub, file);
    mkdirSync(path.dirname(watched), { recursive: true });
    writeFileSync(watched, "original");
    const hasChanged = createWatchFilter(root);
    expect(hasChanged(sub, file)).toBeNull();
    writeFileSync(watched, "edited");
    expect(hasChanged(sub, file)).toBe(file);
    const profile = desktopProfile(true, {});
    const platform = "windows-amd64";
    const steps: string[] = [];
    const execute = vi.fn((command: string, args: string[]) => {
      steps.push(command + " " + args.at(-1));
    });
    const builder = devBuilder(
      { root, profile, platform },
      {
        execute,
        buildDesktop: () => steps.push("desktop"),
      },
    );
    expect(builder.changed(sub, file)).toBe(true);
    // A second desktop edit within the debounce interval can't mask the first.
    expect(builder.changed("internal", "core/manager.go")).toBe(true);
    await builder.build();
    expect(steps).toEqual([
      "go ./cmd/astrlink-core",
      "go ./cmd/astrlink-cli",
      "desktop",
    ]);
    for (const name of ["astrlink-core", "astrlink-cli"]) {
      expect(execute).toHaveBeenCalledWith(
        "go",
        expect.arrayContaining([
          "build",
          "-trimpath",
          "-o",
          path.join(root, "resources", platform, "bin", name + ".exe"),
          "./cmd/" + name,
        ]),
        path.resolve(root, "../../core"),
      );
    }
    expect(execute.mock.calls[0][1]).toContain(
      "-X github.com/QuantumNous/astrlink/core/internal/buildinfo.Version=" +
        profile.version,
    );
    steps.length = 0;
    expect(builder.changed(".", "main.go")).toBe(true);
    await builder.build();
    expect(steps).toEqual(["desktop"]);
  },
);

it("retries a failed Go sidecar build before the next desktop build", async () => {
  const execute = vi.fn().mockImplementationOnce(() => {
    throw new Error("Go build failed");
  });
  const buildDesktop = vi.fn();
  const builder = devBuilder(
    {
      root: fixture(),
      profile: desktopProfile(true, {}),
      platform: "linux-amd64",
    },
    { execute, buildDesktop },
  );
  builder.changed("../../core", "go.mod");
  await expect(builder.build()).rejects.toThrow("Go build failed");
  expect(buildDesktop).not.toHaveBeenCalled();
  builder.changed(".", "main.go");
  await builder.build();
  expect(execute).toHaveBeenCalledTimes(3);
  expect(buildDesktop).toHaveBeenCalledOnce();
});

it.each([false, true])(
  "sends Unix SIGTERM as well as the pipe request and waits for exit (stuck=%s)",
  async (stuck) => {
    vi.useFakeTimers();
    const child = Object.assign(new EventEmitter(), {
      exitCode: null,
      signalCode: null,
      stdin: { writable: true, once: vi.fn(), end: vi.fn() },
      kill: vi.fn(),
    });
    const exited = vi.fn();
    const done = stop(child, { platform: "linux" }).then(exited);
    expect(child.stdin.end).toHaveBeenCalledWith("quit\n");
    expect(child.kill.mock.calls).toEqual([["SIGTERM"]]);
    await vi.advanceTimersByTimeAsync(7999);
    expect(child.kill).toHaveBeenCalledOnce();
    expect(exited).not.toHaveBeenCalled();
    if (stuck) {
      await vi.advanceTimersByTimeAsync(1);
      expect(child.kill.mock.calls).toEqual([["SIGTERM"], ["SIGKILL"]]);
      expect(exited).not.toHaveBeenCalled();
    }
    child.emit("exit", 0);
    await done;
    await vi.runAllTimersAsync();
    expect(child.kill).toHaveBeenCalledTimes(stuck ? 2 : 1);
    expect(exited).toHaveBeenCalledOnce();
  },
);

it.each([false, true])(
  "stops a real child via the Windows pipe and forces only a missed deadline (stuck=%s)",
  async (stuck) => {
    const child = launch(
      {
        dir: fixture(),
        platform: "windows-amd64",
        profile: desktopProfile(true, {}),
      },
      [],
      (_binary: string, _args: string[], options: SpawnOptions) => {
        expect(options.stdio).toEqual(["pipe", "inherit", "inherit"]);
        // Capture stdout just for the child to acknowledge startup and EOF.
        return spawn(
          process.execPath,
          [
            "-e",
            `
          let request = "";
          process.stdin.setEncoding("utf8");
          process.stdin.on("data", chunk => { request += chunk });
          process.stdin.on("end", () => {
            if (request !== "quit\\n" || process.env.ASTRLINK_DEV_SHUTDOWN_STDIN !== "1")
              process.exit(10);
            process.stdout.write("closed");
            if (${stuck}) setInterval(() => {}, 1000);
          });
          process.stdout.write("ready");
        `,
          ],
          { ...options, stdio: ["pipe", "pipe", "inherit"] },
        );
      },
    );
    const kill = vi.spyOn(child, "kill");
    try {
      expect(String((await once(child.stdout, "data"))[0])).toBe("ready");
      const closed = once(child.stdout, "data");
      const done = stop(child, { platform: "win32", graceMs: 500 });
      expect(kill).not.toHaveBeenCalled();
      expect(String((await closed)[0])).toBe("closed");
      expect(kill).not.toHaveBeenCalled();
      await done;
      if (stuck) {
        expect(kill.mock.calls).toEqual([["SIGKILL"]]);
      } else {
        expect(kill).not.toHaveBeenCalled();
        expect(child.exitCode).toBe(0);
      }
    } finally {
      if (child.exitCode === null && !child.signalCode) child.kill("SIGKILL");
    }
  },
);

it("keeps the supervisor pipe exclusive to dev desktop launches", () => {
  const start = vi.fn();
  launch(
    {
      dir: fixture(),
      platform: "windows-amd64",
      profile: desktopProfile(false, {}),
    },
    ["--flag"],
    start,
  );
  expect(start).toHaveBeenCalledWith(expect.any(String), ["--flag"], {
    cwd: expect.any(String),
    stdio: "inherit",
  });
});

it("uses the package version, disables framework updates, installers and opening", () => {
  const profile = desktopProfile(false, {});
  expect(nativePlatform("darwin", "arm64")).toBe("darwin-arm64");
  expect(nativePlatform("win32", "x64")).toBe("windows-amd64");
  expect(Object.values(targets)).toEqual([
    "macos_arm64",
    "macos_x64",
    "windows_x64",
    "linux_x64",
  ]);
  expect(buildArgs("linux-amd64", profile).slice(0, -1)).toEqual([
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
    "linux_x64",
    "-output",
    "out",
    "-ldflags",
  ]);
});

it("normalizes the Linux host and retains only fresh resources", () => {
  const work = fixture();
  const payload = path.join(work, "out/AstrLink-1.0.0-linux_x64");
  const dir = path.join(work, "build/linux-amd64");
  mkdirSync(payload, { recursive: true });
  writeFileSync(path.join(payload, "AstrLink"), "app");
  normalize(work, dir, "linux-amd64", desktopProfile(false, {}));
  expect(existsSync(path.join(dir, "astrlink"))).toBe(true);
});

it("ignores unchanged APFS clone events and triggers only on real edits or deletions", () => {
  const repo = fixture();
  const root = path.join(repo, "apps/desktop");
  const locales = path.join(root, "src/i18n/locales");
  const coreDir = path.join(repo, "core/internal");
  mkdirSync(locales, { recursive: true });
  mkdirSync(coreDir, { recursive: true });
  const en = path.join(locales, "en.json");
  const goFile = path.join(coreDir, "server.go");
  writeFileSync(en, '{"a":1}');
  writeFileSync(goFile, "package internal\n");

  const hasChanged = createWatchFilter(root, [
    "src/i18n/locales",
    "../../core",
  ]);
  // Spurious clonefile FSEvent with unchanged stat must not retrigger dev rebuilds.
  expect(hasChanged("src/i18n/locales", "en.json")).toBeNull();
  expect(hasChanged("../../core", "internal/server.go")).toBeNull();
  expect(hasChanged("src/i18n/locales", "")).toBeNull();

  // Ignored noise inside core must never trigger rebuilds.
  expect(matchesDevWatch("../../core", ".git/index")).toBe(false);
  expect(matchesDevWatch("../../core", "bin/astrlink-core")).toBe(false);
  expect(matchesDevWatch("src/i18n/locales", ".DS_Store")).toBe(false);

  // Real edit, creation, deletion and coalesced empty-name rescan trigger once.
  writeFileSync(en, '{"a":1,"b":2}');
  expect(hasChanged("src/i18n/locales", "en.json")).toBe("en.json");
  expect(hasChanged("src/i18n/locales", "en.json")).toBeNull();

  const added = path.join(coreDir, "extra.go");
  writeFileSync(added, "package internal\n");
  expect(hasChanged("../../core", null)).toBe(
    path.join("internal", "extra.go"),
  );
  expect(hasChanged("../../core", null)).toBeNull();

  rmSync(added);
  expect(hasChanged("../../core", path.join("internal", "extra.go"))).toBe(
    path.join("internal", "extra.go"),
  );
  expect(
    hasChanged("../../core", path.join("internal", "extra.go")),
  ).toBeNull();
});
