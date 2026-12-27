import { afterEach, expect, it, vi } from "vitest";
import {
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import { buildWorkers, workerCacheKey, workerFiles } from "./build-workers.mjs";

const windows = "x86_64-pc-windows-msvc";
const linux = "x86_64-unknown-linux-gnu";
const temporary: string[] = [];

function fixture(target: string) {
  const apps = mkdtempSync(path.join(os.tmpdir(), "worker-cache-"));
  temporary.push(apps);
  const files = workerFiles(target).map((file: string) =>
    path.join(apps, file),
  );
  for (const file of files) {
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, "cached");
  }
  return { apps, files };
}

afterEach(() => {
  for (const dir of temporary.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

it("shares release workers only across matching sources, compiler, host and build environment", () => {
  const env = {
    ImageOS: "macos15",
    ImageVersion: "1",
    MACOSX_DEPLOYMENT_TARGET: "13.4",
  };
  const rust = "rustc 1.100.0\nhost: aarch64-apple-darwin";
  const key = workerCacheKey("inputs", rust, env);
  expect(
    workerCacheKey("inputs", rust, { ...env, GITHUB_REF: "refs/tags/v1.0.0" }),
  ).toBe(key);
  expect(workerCacheKey("changed", rust, env)).not.toBe(key);
  expect(
    workerCacheKey("inputs", rust.replace("aarch64", "x86_64"), env),
  ).not.toBe(key);
  expect(
    workerCacheKey("inputs", rust.replace("1.100", "1.101"), env),
  ).not.toBe(key);
  for (const name of [...Object.keys(env), "RUSTFLAGS", "CARGO_INCREMENTAL"]) {
    expect(
      workerCacheKey("inputs", rust, { ...env, [name]: "changed" }),
    ).not.toBe(key);
  }
  expect(() => workerCacheKey("", rust, env)).toThrow();
});

it.each([linux, "aarch64-apple-darwin", "x86_64-apple-darwin", windows])(
  "skips Cargo only for an exact and complete hit on %s",
  (target) => {
    const { apps, files } = fixture(target);
    const run = vi.fn();
    expect(files).toHaveLength(target === windows ? 4 : 2);
    buildWorkers(apps, target, { reuse: true, run });
    expect(run).not.toHaveBeenCalled();
    buildWorkers(apps, target, { run });
    expect(run).toHaveBeenCalledTimes(2);
    for (const crate of ["privacy-worker", "classifier-worker"]) {
      expect(run).toHaveBeenCalledWith(
        "cargo",
        ["build", "--locked", "--release", "--bin", `astrlink-${crate}`],
        expect.objectContaining({ cwd: path.join(apps, crate) }),
      );
    }
  },
);

it("rebuilds both workers when a cache entry is missing or empty", () => {
  const { apps, files } = fixture(linux);
  rmSync(files[0]);
  writeFileSync(files[1], "");
  const run = vi.fn((_cmd, args, { cwd }) => {
    writeFileSync(path.join(cwd, "target", "release", args.at(-1)), "rebuilt");
  });
  buildWorkers(apps, linux, { reuse: true, run });
  expect(run).toHaveBeenCalledTimes(2);
  expect(files.map((file: string) => readFileSync(file, "utf8"))).toEqual([
    "rebuilt",
    "rebuilt",
  ]);
});

it("refuses different DirectML libraries even after rebuilding", () => {
  const { apps, files } = fixture(windows);
  writeFileSync(files[1], "mismatch");
  const run = vi.fn((_cmd, args, { cwd }) => {
    const dir = path.join(cwd, "target", "release");
    writeFileSync(path.join(dir, args.at(-1) + ".exe"), "rebuilt");
    writeFileSync(path.join(dir, "DirectML.dll"), cwd);
  });
  expect(() => buildWorkers(apps, windows, { reuse: true, run })).toThrow(
    /DirectML/,
  );
  expect(run).toHaveBeenCalledTimes(2);
});

it.skipIf(process.platform === "win32")(
  "replaces dangling DirectML links and saves self-contained copies",
  () => {
    const { apps, files } = fixture(windows);
    const source = path.join(apps, "download.dll");
    rmSync(files[1]);
    symlinkSync(source, files[1]);
    const run = vi.fn((_cmd, args, { cwd }) => {
      const dir = path.join(cwd, "target", "release");
      writeFileSync(path.join(dir, args.at(-1) + ".exe"), "rebuilt");
      writeFileSync(source, "runtime");
      symlinkSync(source, path.join(dir, "DirectML.dll"));
    });
    buildWorkers(apps, windows, { reuse: true, run });
    rmSync(source);
    for (const dll of [files[1], files[3]]) {
      expect(lstatSync(dll).isFile()).toBe(true);
      expect(readFileSync(dll, "utf8")).toBe("runtime");
    }
  },
);
