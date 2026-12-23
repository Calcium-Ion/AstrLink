import { afterEach, expect, it } from "vitest";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
  existsSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { desktopProfile } from "./desktop-profile.mjs";
import { patchedModule, stageModule } from "./stage-nsgo.mjs";

const dirs: string[] = [];
afterEach(() => {
  for (const dir of dirs.splice(0))
    rmSync(dir, { recursive: true, force: true });
});
function fixture() {
  const root = mkdtempSync(path.join(tmpdir(), "nsgo-fixture-"));
  dirs.push(root);
  const Dir = path.join(root, "source");
  mkdirSync(Dir);
  writeFileSync(path.join(Dir, "go.mod"), "module github.com/nsgo-dev/nsgo\n");
  writeFileSync(path.join(Dir, "test"), "one\n", { mode: 0o444 });
  return { root, info: { Dir, Sum: "h1:fixture" } };
}

it("handles zero patches, hashes and applies in order outside the module cache", () => {
  const { root, info } = fixture();
  const read = (dir: string) => readFileSync(path.join(dir, "test"), "utf8");
  const clean = patchedModule(root, info);
  expect(read(clean)).toBe("one\n");
  const patches = path.join(root, "patches");
  mkdirSync(patches);
  const patch = (n: number, from: string, to: string) =>
    writeFileSync(
      path.join(patches, `nsgo-v0.7.0-${n}.patch`),
      `--- a/test\n+++ b/test\n@@ -1 +1 @@\n-${from}\n+${to}\n`,
    );
  patch(2, "two", "three");
  patch(1, "one", "two");
  const result = patchedModule(root, info);
  expect(read(result)).toBe("three\n");
  expect(patchedModule(root, info)).toBe(result);
  expect(read(info.Dir)).toBe("one\n");
  patch(2, "two", "four");
  expect(read(patchedModule(root, info))).toBe("four\n");
  expect(patchedModule(root, { ...info, Sum: "changed" })).not.toBe(result);
  patch(2, "missing", "broken");
  expect(() => patchedModule(root, info)).toThrow();
  expect(read(result)).toBe("three\n");
  expect(read(info.Dir)).toBe("one\n");
});

it("uses absolute local replacements and only the selected resources", () => {
  const { root, info } = fixture();
  writeFileSync(path.join(root, "go.mod"), "module example.com/test\n");
  writeFileSync(path.join(root, "nsgo.yaml"), "name: AstrLink\n");
  for (const platform of ["linux-amd64", "windows-amd64"]) {
    const dir = path.join(root, "resources", platform);
    mkdirSync(dir, { recursive: true });
    writeFileSync(path.join(dir, platform), "");
  }
  const { work, clean } = stageModule(
    root,
    "linux-amd64",
    desktopProfile(false, {}),
    info.Dir,
  );
  expect(existsSync(path.join(work, "resources/linux-amd64"))).toBe(true);
  expect(existsSync(path.join(work, "resources/windows-amd64"))).toBe(false);
  const mod = readFileSync(path.join(work, "go.mod"), "utf8").replaceAll(
    "\\\\",
    "\\",
  );
  for (const item of [
    info.Dir,
    path.resolve(root, "../../core"),
    path.resolve(root, "../../convo"),
  ])
    expect(mod).toContain(item);
  expect(readFileSync(path.join(root, "go.mod"), "utf8")).toBe(
    "module example.com/test\n",
  );
  clean();
  expect(existsSync(work)).toBe(false);
});
