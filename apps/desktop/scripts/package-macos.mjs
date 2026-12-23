import { execFileSync } from "node:child_process";
import { copyFileSync, cpSync, existsSync, readdirSync } from "node:fs";
import path from "node:path";

export function nestedCode(app) {
  const contents = path.join(app, "Contents"),
    resources = path.join(contents, "Resources");
  const list = (dir, include) =>
    existsSync(dir)
      ? readdirSync(dir, { withFileTypes: true })
          .filter(include)
          .map((e) => path.join(dir, e.name))
          .sort()
      : [];
  return [
    ...list(path.join(resources, "bin"), (e) => e.isFile()),
    ...list(resources, (e) => e.isFile() && e.name.endsWith(".dylib")),
    ...list(path.join(contents, "Frameworks"), (e) => !e.isSymbolicLink()),
  ];
}

export function packageMacOS({
  root,
  dir,
  platform,
  profile,
  installers,
  identity = process.env.APPLE_SIGNING_IDENTITY?.trim() || "-",
  run = execFileSync,
}) {
  const app = path.join(dir, profile.productName + ".app");
  const contents = path.join(app, "Contents");
  const widget = "AstrLinkWidgets.appex";
  const extension = path.join(contents, "PlugIns", widget);
  const dev = profile.development;
  const call = (name, args) => run(name, args, { cwd: root, encoding: "utf8" });
  const sign = (file, extra = []) =>
    call("codesign", [
      "--force",
      "--sign",
      identity,
      ...(identity === "-" ? [] : ["--timestamp", "--options", "runtime"]),
      ...extra,
      file,
    ]);
  const verify = (file) => call("codesign", ["--verify", "--strict", file]);
  copyFileSync(
    path.join(root, dev ? "icons/dev/icon.icns" : "icons/icon.icns"),
    path.join(contents, "Resources/AppIcon.icns"),
  );
  if (!dev)
    cpSync(path.join(root, "build/macos-widget", widget), extension, {
      recursive: true,
      verbatimSymlinks: true,
    });
  for (const code of nestedCode(app)) sign(code);
  if (!dev) {
    // The widget was already signed with its own sandbox entitlements.
    verify(extension);
    const entitlements = call("codesign", [
      "-d",
      "--entitlements",
      "-",
      "--xml",
      extension,
    ]);
    if (
      !/<key>com\.apple\.security\.app-sandbox<\/key>\s*<true\s*\/>/.test(
        entitlements,
      ) ||
      !entitlements.includes("<string>" + profile.appGroup + "</string>")
    )
      throw new Error("Incorrect widget sandbox or App Group");
  }
  sign(app, [
    "--entitlements",
    dev ? "macos/Entitlements.dev.plist" : "macos/Entitlements.plist",
  ]);
  verify(app);
  if (!installers) return;
  const image = path.join(
    dir,
    `astrlink-${profile.version}-${platform.split("-")[1]}.dmg`,
  );
  run("go", ["run", "./cmd/astrlink-dmg", "-app", app, "-output", image], {
    cwd: root,
    stdio: "inherit",
  });
  if (identity !== "-") sign(image);
}
