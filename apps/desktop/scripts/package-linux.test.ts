import { expect, it, vi } from "vitest";
import { execFileSync } from "node:child_process";
import {
  cpSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { desktopProfile } from "./desktop-profile.mjs";
import {
  dependencies,
  desktopEntry,
  debianVersion,
  packageLinux,
} from "./package-linux.mjs";
import { debName, assetName } from "./release-updates.mjs";

vi.mock("./stage-linux-runtime.mjs", () => ({ stageLinuxRuntime: vi.fn() }));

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

it.skipIf(process.platform === "win32")(
  "ships the WebKit sandbox profile and its maintainer scripts only in the DEB",
  ({ onTestFinished }) => {
    const root = mkdtempSync(path.join(tmpdir(), "astrlink-deb-"));
    onTestFinished(() => rmSync(root, { recursive: true, force: true }));
    const dir = path.join(root, "build/linux-amd64");
    const profile = desktopProfile(false, {});
    mkdirSync(dir, { recursive: true });
    cpSync("linux", path.join(root, "linux"), { recursive: true });
    mkdirSync(path.join(root, "installer"));
    writeFileSync(path.join(root, "installer/install.sh"), "");
    writeFileSync(path.join(dir, "astrlink"), "executable");
    writeFileSync(path.join(dir, profile.nativeID + ".png"), "icon");
    const run = vi.fn((command: string, args: string[]) => {
      expect(command).toBe("dpkg-deb");
      const work = args[args.indexOf("--build") + 1];
      const policy = "/usr/share/astrlink/webview.apparmor";
      const file = "/etc/apparmor.d/" + profile.nativeID;
      const rules = readFileSync(path.join(work, policy), "utf8");
      expect(rules).toContain(
        `profile ${profile.nativeID} "/opt/astrlink/astrlink" flags=(unconfined)`,
      );
      expect(rules).toContain("userns,");
      const script = (name: string) => {
        const filename = path.join(work, "DEBIAN", name);
        expect(statSync(filename).mode & 0o777).toBe(0o755);
        execFileSync("sh", ["-n", filename]);
        const body = readFileSync(filename, "utf8");
        expect(body).toContain(file);
        expect(body).toContain(policy);
        expect(body).toContain("aa-enabled --quiet");
        return body;
      };
      const install = script("postinst");
      expect(install).toContain("/etc/apparmor.d/abi/4.0");
      expect(install).toContain("apparmor_parser --replace");
      const remove = script("prerm");
      expect(remove).toContain('[ "$1" = remove ]');
      expect(remove).toContain("apparmor_parser --remove");
    });
    packageLinux({ root, dir, profile, source: root, installers: true, run });
    expect(run).toHaveBeenCalledOnce();
    expect(readFileSync(path.join(dir, ".mygo-files"), "utf8")).not.toMatch(
      /apparmor|postinst|prerm|DEBIAN|^usr$/m,
    );
  },
);
