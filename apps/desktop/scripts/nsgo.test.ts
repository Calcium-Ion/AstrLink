import { it, expect } from "vitest";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
  existsSync,
} from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import { nativePlatform, buildArgs, normalize, targets } from "./nsgo.mjs";
import { desktopProfile } from "./desktop-profile.mjs";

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
  const work = mkdtempSync(path.join(tmpdir(), "nsgo-build-"));
  try {
    const payload = path.join(work, "out/AstrLink-1.0.0-linux_x64");
    const dir = path.join(work, "build/linux-amd64");
    mkdirSync(payload, { recursive: true });
    writeFileSync(path.join(payload, "AstrLink"), "app");
    normalize(work, dir, "linux-amd64", desktopProfile(false, {}));
    expect(existsSync(path.join(dir, "astrlink"))).toBe(true);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
});
