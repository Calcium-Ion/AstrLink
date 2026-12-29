import { execFileSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { stageLinuxRuntime } from "./stage-linux-runtime.mjs";
import { recordPayload, stageInstaller } from "./package-updates.mjs";

export const dependencies = [
  "libc6 (>= 2.36)",
  "libstdc++6 (>= 12)",
  "libgcc-s1",
  "libgtk-4-1",
  "libwebkitgtk-6.0-4",
  "libjavascriptcoregtk-6.0-1",
  "libsoup-3.0-0",
  "libsecret-1-0",
  "libjpeg62-turbo | libjpeg-turbo8",
  "bubblewrap",
  "xdg-dbus-proxy",
];

export function debianVersion(version) {
  const dash = version.indexOf("-");
  return (
    dash < 0
      ? version
      : version.slice(0, dash) +
        "~" +
        version.slice(dash + 1).replaceAll("-", ".")
  ).replaceAll("+", "~");
}

export function desktopEntry(installed) {
  return `[Desktop Entry]
Type=Application
Name=AstrLink
Exec=${installed ? "/usr/bin/astrlink" : "astrlink"} %U
Icon=astrlink
Categories=Development;
Terminal=false
StartupWMClass=com.astrlink.desktop
MimeType=x-scheme-handler/astrlink;
`;
}

export function packageLinux({
  root,
  dir,
  profile,
  source,
  installers,
  run = execFileSync,
}) {
  stageLinuxRuntime(source, dir);
  const launcher = path.join(dir, "astrlink-launch");
  copyFileSync(path.join(root, "linux/AppRun"), launcher);
  chmodSync(launcher, 0o755);
  if (!installers) return;
  const png = path.join(dir, profile.nativeID + ".png");
  if (existsSync(png)) renameSync(png, path.join(dir, "astrlink.png"));
  else
    copyFileSync(
      path.join(root, "icons/icon.png"),
      path.join(dir, "astrlink.png"),
    );
  rmSync(path.join(dir, profile.nativeID + ".desktop"), { force: true });
  writeFileSync(path.join(dir, "astrlink.desktop"), desktopEntry(false));
  const entries = recordPayload(dir);
  const work = mkdtempSync(path.join(root, "build/deb-"));
  try {
    const version = debianVersion(profile.version);
    const join = (...args) => path.join(work, ...args);
    for (const folder of [
      "DEBIAN",
      "opt/astrlink",
      "usr/bin",
      "usr/share/astrlink",
      "usr/share/applications",
      "usr/share/pixmaps",
    ])
      mkdirSync(join(folder), { recursive: true });
    chmodSync(work, 0o755);
    writeFileSync(
      join("DEBIAN/control"),
      `Package: astrlink
Version: ${version}
Architecture: amd64
Maintainer: AstrLink
Depends: ${dependencies.join(", ")}
Recommends: pkexec
Section: utils
Priority: optional
Description: AstrLink desktop API gateway
`,
    );
    for (const name of entries)
      cpSync(path.join(dir, name), join("opt/astrlink", name), {
        recursive: true,
        verbatimSymlinks: true,
      });
    symlinkSync("/opt/astrlink/astrlink-launch", join("usr/bin/astrlink"));
    symlinkSync(
      "/opt/astrlink/astrlink.png",
      join("usr/share/pixmaps/astrlink.png"),
    );
    writeFileSync(
      join("usr/share/applications/astrlink.desktop"),
      desktopEntry(true),
    );
    // Only the installed DEB has the fixed executable path in the profile.
    const debian = path.join(root, "linux/debian");
    copyFileSync(
      path.join(debian, "webview.apparmor"),
      join("usr/share/astrlink/webview.apparmor"),
    );
    for (const name of ["postinst", "prerm"]) {
      const script = join("DEBIAN", name);
      copyFileSync(path.join(debian, name), script);
      chmodSync(script, 0o755);
    }
    run(
      "dpkg-deb",
      [
        "--root-owner-group",
        "--build",
        work,
        path.join(dir, `astrlink_${version}_amd64.deb`),
      ],
      { stdio: "inherit" },
    );
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
  stageInstaller(root, dir, "install.sh");
}
