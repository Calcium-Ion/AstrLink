import { afterEach, it, expect, vi } from "vitest";
import { EventEmitter } from "node:events";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
  existsSync,
} from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import {
  nativePlatform,
  buildArgs,
  normalize,
  targets,
  buildFrontend,
  startDevServer,
  devBuilder,
  stop,
} from "./nsgo.mjs";
import { desktopProfile } from "./desktop-profile.mjs";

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
  ["../../core", "clientcatalog/clients.json"],
])(
  "rebuilds both Go sidecars before the desktop for %s/%s",
  async (sub, file) => {
    const root = path.join(fixture(), "apps/desktop");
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
  "waits for desktop exit and only forces a timeout (stuck=%s)",
  async (stuck) => {
    vi.useFakeTimers();
    const child = Object.assign(new EventEmitter(), {
      exitCode: null,
      signalCode: null,
      kill: vi.fn(),
    });
    const exited = vi.fn();
    const done = stop(child).then(exited);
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
