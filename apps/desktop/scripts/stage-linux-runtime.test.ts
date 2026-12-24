import { expect, it } from "vitest";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import { stageLinuxRuntime } from "./stage-linux-runtime.mjs";
import { discoverWebKit, relocateHelpers } from "./build-appimage.mjs";

it("rejects a modified compatibility runtime before extraction", () => {
  const root = mkdtempSync(path.join(tmpdir(), "gtk-"));
  try {
    const recipe = path.join(root, "cmd/nsgo/steam-linux-runtime");
    mkdirSync(recipe, { recursive: true });
    writeFileSync(path.join(recipe, "amd64.tar.gz"), "bogus");
    expect(() => stageLinuxRuntime(root, root)).toThrow("checksum");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

it("relocates only the WebKit helper prefix discovered in the package", () => {
  const dir = "/usr/lib/x86_64-linux-gnu/webkitgtk-6.0";
  const manifest = discoverWebKit(
    [
      dir + "/WebKitNetworkProcess",
      dir + "/WebKitWebProcess",
      dir + "/injected-bundle/libwebkitgtkinjectedbundle.so",
    ].join("\n"),
  );
  expect(manifest.directory).toBe(dir);
  const data = Buffer.from(
    "/usr/other\0" + dir + "\0" + dir + "/WebKitWebProcess\0",
  );
  const original = data.length;
  expect(relocateHelpers(data, dir)).toBe(2);
  expect(data.length).toBe(original);
  expect(data.toString()).toContain("/usr/other\0./w//lib/");
  expect(() => relocateHelpers(data, dir)).toThrow("helper");
  expect(() => discoverWebKit(dir + "/WebKitWebProcess")).toThrow("WebKit");
});
