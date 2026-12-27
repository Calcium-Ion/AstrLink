import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  copyFileSync,
  lstatSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const crates = ["privacy-worker", "classifier-worker"];

export function rustHost(
  rust = execFileSync("rustc", ["-vV"], { encoding: "utf8" }),
) {
  const host = rust.match(/^host:\s+(.+)$/m)?.[1]?.trim();
  if (!host)
    throw new Error(
      "Unable to determine the Rust host target for the workers.",
    );
  return host;
}

// Only the files shipped with the app belong in the release cache. The
// macOS and Linux runtime libraries are staged from pinned packages separately.
export function workerFiles(target) {
  const windows = target.includes("windows");
  return crates.flatMap((crate) => {
    const dir = `${crate}/target/release`;
    return [
      `${dir}/astrlink-${crate}${windows ? ".exe" : ""}`,
      ...(windows ? [`${dir}/DirectML.dll`] : []),
    ];
  });
}

export function workerCacheKey(sources, rust, env) {
  if (!sources || !rust || !env.ImageOS || !env.ImageVersion)
    throw new Error("Missing worker source, compiler or runner identity");
  const hash = createHash("sha256")
    .update(
      JSON.stringify([
        sources,
        rust,
        env.ImageOS,
        env.ImageVersion,
        env.MACOSX_DEPLOYMENT_TARGET ?? "",
        env.RUSTFLAGS ?? "",
        env.CARGO_INCREMENTAL ?? "",
      ]),
    )
    .digest("hex");
  return `release-workers-v1-${hash}`;
}

function complete(files) {
  if (
    !files.every((file) => {
      const info = lstatSync(file, { throwIfNoEntry: false });
      return info?.isFile() && info.size > 0;
    })
  )
    return false;
  const runtimes = files.filter((file) => file.endsWith("DirectML.dll"));
  return (
    !runtimes.length ||
    readFileSync(runtimes[0]).equals(readFileSync(runtimes[1]))
  );
}

export function buildWorkers(
  apps,
  target,
  { reuse = false, run = execFileSync } = {},
) {
  const files = workerFiles(target).map((file) => path.join(apps, file));
  if (reuse) {
    if (complete(files)) {
      console.log(`Reusing cached release workers for ${target}`);
      return;
    }
    console.warn("Incomplete worker cache, rebuilding both workers");
    // A dangling link or a truncated output must not survive a rebuild.
    for (const file of files) rmSync(file, { force: true });
  }
  for (const crate of crates) {
    const cwd = path.join(apps, crate);
    run(
      "cargo",
      ["build", "--locked", "--release", "--bin", `astrlink-${crate}`],
      {
        cwd,
        stdio: "inherit",
      },
    );
    if (target.includes("windows")) materializeWindowsWorkerRuntime(cwd);
  }
  if (!complete(files))
    throw new Error(
      "Expected both release workers and matching Windows DirectML libraries",
    );
}

function materializeWindowsWorkerRuntime(directory) {
  // ort-sys (`copy-dylibs`) places DirectML.dll next to the executable as a
  // symlink into the user-level ONNX Runtime download cache. CI never caches
  // that directory, so a restored target/ would only hold a dangling link.
  // Replace the link with a real copy before anything archives it.
  const runtime = path.join(directory, "target", "release", "DirectML.dll");
  let info;
  try {
    info = lstatSync(runtime);
  } catch {
    throw new Error(`Windows worker build did not produce ${runtime}`);
  }
  if (!info.isSymbolicLink()) return;
  let source;
  try {
    source = realpathSync(runtime);
  } catch {
    throw new Error(
      `${runtime} is a dangling symlink; clear the Rust build cache and rebuild.`,
    );
  }
  const temporary = `${runtime}.${process.pid}.copy`;
  copyFileSync(source, temporary);
  rmSync(runtime, { force: true });
  renameSync(temporary, runtime);
  console.log(`Materialized ${runtime} from ${source}`);
}

if (
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
) {
  const rust = execFileSync("rustc", ["-vV"], { encoding: "utf8" });
  const target = rustHost(rust);
  if (process.argv[2] === "cache-info") {
    console.log(
      `key=${workerCacheKey(process.env.WORKER_SOURCES, rust, process.env)}`,
    );
    console.log("paths<<EOF");
    for (const file of workerFiles(target)) console.log(`apps/${file}`);
    console.log("EOF");
  } else if (process.argv[2] === "build") {
    buildWorkers(fileURLToPath(new URL("../../", import.meta.url)), target);
  } else {
    throw new Error("Expected cache-info or build");
  }
}
