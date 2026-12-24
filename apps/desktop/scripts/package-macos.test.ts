import { it, expect } from "vitest";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { desktopProfile } from "./desktop-profile.mjs";
import { packageMacOS } from "./package-macos.mjs";

it("preserves the separately signed widget and signs the app last", () => {
  const root = mkdtempSync(path.join(tmpdir(), "sign-"));
  try {
    const profile = desktopProfile(false, {});
    for (const file of [
      "icons/icon.icns",
      "build/macos-widget/AstrLinkWidgets.appex/Contents/test",
      "AstrLink.app/Contents/Resources/bin/core",
      "AstrLink.app/Contents/Resources/bridge.dylib",
    ]) {
      mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
      writeFileSync(path.join(root, file), "test");
    }
    const calls: string[] = [];
    const options = {
      root,
      dir: root,
      profile,
      platform: "darwin-arm64",
      installers: true,
      identity: "-",
      run: (name: string, args: string[]) => {
        calls.push([name, ...args].join(" "));
        return (
          "<key>com.apple.security.app-sandbox</key><true/><string>" +
          profile.appGroup +
          "</string>"
        );
      },
    };
    packageMacOS(options);
    expect(calls.join("\n")).not.toContain("--deep");
    const signs = calls.filter((x) => x.includes("--sign"));
    expect(signs).toHaveLength(3);
    expect(signs.at(-1)).toContain("Entitlements.plist");
    expect(signs.join(" ")).not.toContain(".appex");
    expect(calls.at(-1)).toContain("astrlink-dmg");
    expect(() => packageMacOS({ ...options, run: () => "" })).toThrow(
      "sandbox",
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
