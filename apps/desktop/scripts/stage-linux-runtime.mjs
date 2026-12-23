import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";

export const runtimeSHA256 =
  "01fb68776a6caf656a4aae75174684c5ab4289699608bde8e3657d550911a838";

export function stageLinuxRuntime(source, dir) {
  const recipe = path.join(source, "cmd/nsgo/steam-linux-runtime");
  const archive = path.join(recipe, "amd64.tar.gz");
  if (
    createHash("sha256").update(readFileSync(archive)).digest("hex") !==
    runtimeSHA256
  )
    throw new Error("NSGo GTK runtime checksum mismatch");
  const out = path.join(dir, "nsgo-gtk");
  mkdirSync(out, { recursive: true });
  execFileSync("tar", ["-xzf", archive, "-C", out]);
  for (const name of [
    "NOTICE",
    "build.sh",
    "sources.lock",
    "cairo-script.patch",
  ])
    copyFileSync(path.join(recipe, name), path.join(out, "licenses", name));
  for (const name of [
    "libgtk-4.so.1",
    "libglib-2.0.so.0",
    "libgraphene-1.0.so.0",
    "libpango-1.0.so.0",
  ])
    if (!statSync(path.join(out, "lib", name)).isFile())
      throw new Error("Missing " + name);
}
