import { expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { dependencies, desktopEntry, debianVersion } from "./package-linux.mjs";
import { debName, assetName } from "./release-updates.mjs";

it("preserves the package name, protocol handlers and Debian baseline", () => {
  for (const version of ["1.0.1", "1.0.0-beta.1", "2.0.0-alpha-2"]) {
    expect(assetName(`astrlink_${debianVersion(version)}_amd64.deb`)).toBe(
      debName("linux-amd64", version),
    );
  }
  expect(dependencies).toContain("libwebkitgtk-6.0-4");
  expect(dependencies.join()).not.toMatch(/appindicator|gtk-3/i);
  expect(desktopEntry(true)).toContain("Exec=/usr/bin/astrlink %U");
  expect(desktopEntry(false)).toContain("x-scheme-handler/astrlink");
  const launcher = readFileSync("linux/AppRun", "utf8");
  expect(launcher).toContain("1400");
  expect(launcher).not.toMatch(/DISABLE_SANDBOX|WEBKIT_EXEC_PATH/);
});
