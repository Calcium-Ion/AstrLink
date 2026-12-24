import { expect, it, vi } from "vitest";
import { packageUpdates, recordPayload } from "./package-updates.mjs";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

it("keeps installer files outside the ownership manifest", () => {
  const root = mkdtempSync(path.join(tmpdir(), "payload-"));
  try {
    writeFileSync(path.join(root, "astrlink"), "app");
    recordPayload(root);
    writeFileSync(path.join(root, "install.sh"), "");
    expect(readFileSync(path.join(root, ".mygo-files"), "utf8")).toBe(
      "astrlink\n",
    );
  } finally {
    rmSync(root, { force: true, recursive: true });
  }
});

it("signs only at release staging and never forwards legacy private keys", () => {
  const run = vi.fn();
  const env = {
    MYGO_UPDATER_PRIVATE_KEY: "synthetic",
    MYGO_UPDATER_PUBLIC_KEY: "key",
    TAURI_SIGNING_PRIVATE_KEY: "legacy",
  };
  packageUpdates(".", "darwin-amd64", "1.0.0", "", env, run);
  expect(run.mock.calls[0][2].env).toEqual({ MYGO_UPDATER_PUBLIC_KEY: "key" });
  packageUpdates(".", "darwin-amd64", "1.0.0", "v1.0.0", env, run);
  expect(run.mock.calls[1][1]).toContain("-tag");
  expect(run.mock.calls[1][2].env.TAURI_SIGNING_PRIVATE_KEY).toBeUndefined();
  expect(() =>
    packageUpdates(".", "linux-amd64", "1.0.0", "v1.0.0", {}, run),
  ).toThrow();
});
