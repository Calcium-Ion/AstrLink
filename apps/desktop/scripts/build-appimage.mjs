// Build on Debian 12, deploying WebKitGTK 6 and the matching helper processes.
// The signed archive already contains the NSGo GTK 4.14 compatibility runtime.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  cpSync,
  realpathSync,
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { downloadWithRetry } from "./download-with-retry.mjs";
import { checksums } from "./package-updates.mjs";
import { appImageName } from "./release-updates.mjs";

const desktop = fileURLToPath(new URL("..", import.meta.url));
const platform = "linux-amd64";
const libraryDirectory = "/usr/lib/x86_64-linux-gnu";

/** The tools that build the image, pinned. */
export const tools = [
  {
    name: "linuxdeploy-x86_64.AppImage",
    url: "https://github.com/linuxdeploy/linuxdeploy/releases/download/1-alpha-20251107-1/linuxdeploy-x86_64.AppImage",
    sha256: "c20cd71e3a4e3b80c3483cef793cda3f4e990aca14014d23c544ca3ce1270b4d",
    size: 19_421_688,
  },
  {
    name: "appimagetool-x86_64.AppImage",
    url: "https://github.com/AppImage/appimagetool/releases/download/1.9.1/appimagetool-x86_64.AppImage",
    sha256: "ed4ce84f0d9caff66f50bcca6ff6f35aae54ce8135408b3fa33abfc3cb384eb0",
    size: 15_092_216,
  },
  {
    // The program that mounts and starts the image, which appimagetool
    // would otherwise download.
    name: "runtime-x86_64",
    url: "https://github.com/AppImage/type2-runtime/releases/download/20251108/runtime-x86_64",
    sha256: "2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d",
    size: 944_632,
  },
];

export const libraries = [
  "libgtk-4.so.1",
  "libwebkitgtk-6.0.so.4",
  "libjavascriptcoregtk-6.0.so.1",
  "libsoup-3.0.so.0",
  "libsecret-1.so.0",
  "libjpeg.so.62",
];

export function discoverWebKit(list) {
  const files = list
    .split("\n")
    .filter(
      (file) =>
        file.startsWith("/usr/") &&
        /\/(WebKit\w+Process|injected-bundle\/[^/]+\.so)$/.test(file),
    );
  const directory = path.dirname(
    files.find((x) => x.endsWith("/WebKitWebProcess")) ?? "",
  );
  if (
    !directory.startsWith("/usr/lib/") ||
    !files.includes(directory + "/WebKitNetworkProcess") ||
    files.some((file) => !file.startsWith(directory + "/"))
  )
    throw new Error("Incomplete or inconsistent WebKit helper package");
  return { directory, files };
}

// Release WebKit builds ignore WEBKIT_EXEC_PATH. Replace its compiled path
// with a short relative prefix outside /lib so BubblewrapLauncher's
// --ro-bind-try PKGLIBEXECDIR PKGLIBEXECDIR creates a top-level mountpoint on
// the writable newroot tmpfs instead of inside read-only /lib, and AppRun's
// symlink inside $APPDIR/usr still resolves the bundled helpers.
export const relocatedHelperPrefix = "./w/";

export function relocateHelpers(bytes, directory) {
  const before = Buffer.from(directory);
  const rest = directory.slice(5);
  const pad = before.length - relocatedHelperPrefix.length - rest.length;
  if (!directory.startsWith("/usr/") || pad < 0)
    throw new Error("Invalid WebKit helper prefix");
  const after = Buffer.from(relocatedHelperPrefix + "/".repeat(pad) + rest);
  let count = 0;
  for (
    let pos = bytes.indexOf(before);
    pos >= 0;
    pos = bytes.indexOf(before, pos + before.length)
  ) {
    after.copy(bytes, pos);
    count++;
  }
  if (!count)
    throw new Error("WebKit helper prefix not found in packaged library");
  return count;
}

const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");
function requireValue(value, message) {
  if (!value) throw new Error(message);
  return value;
}

/** Downloads the tools into directory, once, and returns their paths. */
export async function fetchTools(directory, download = downloadWithRetry) {
  mkdirSync(directory, { recursive: true });
  const paths = {};
  for (const tool of tools) {
    const file = path.join(directory, tool.name);
    const cached = existsSync(file) && readFileSync(file);
    if (
      !cached ||
      cached.length !== tool.size ||
      sha256(cached) !== tool.sha256
    ) {
      const bytes = await download(tool.url, tool.name);
      requireValue(
        bytes.length === tool.size && sha256(bytes) === tool.sha256,
        `${tool.name} failed integrity verification`,
      );
      writeFileSync(`${file}.download`, bytes);
      renameSync(`${file}.download`, file);
    }
    chmodSync(file, 0o755);
    paths[tool.name] = file;
  }
  return paths;
}

/**
 * Adds the app of archive to appDir, in usr/lib/astrlink, with the AppRun
 * and, at the root, the desktop entry and icon the desktop build wrote for it.
 */
export function addApp(appDir, archive, root = desktop) {
  const app = path.join(appDir, "usr/lib/astrlink");
  mkdirSync(app, { recursive: true });
  execFileSync("tar", ["-xzf", archive, "-C", app]);
  requireValue(
    existsSync(path.join(app, "astrlink")),
    `${path.basename(archive)} holds no astrlink executable`,
  );
  rmSync(path.join(appDir, "AppRun"), { force: true });
  copyFileSync(path.join(root, "linux/AppRun"), path.join(appDir, "AppRun"));
  chmodSync(path.join(appDir, "AppRun"), 0o755);
  for (const name of ["astrlink.desktop", "astrlink.png"])
    copyFileSync(path.join(app, name), path.join(appDir, name));
  symlinkSync("astrlink.png", path.join(appDir, ".DirIcon"));
}

export async function buildAppImage(root = desktop) {
  requireValue(
    process.platform === "linux" && process.arch === "x64",
    "The AppImage is built on x86_64 Linux",
  );
  const { version } = JSON.parse(
    readFileSync(path.join(root, "package.json"), "utf8"),
  );
  const build = path.join(root, "build", platform);
  const archive = path.join(build, `astrlink-${version}-${platform}.tar.gz`);
  requireValue(
    existsSync(archive),
    `Missing ${path.basename(archive)}: run bun run desktop:build first`,
  );
  const work = path.join(root, "build", "appimage");
  const appDir = path.join(work, "AstrLink.AppDir");
  rmSync(appDir, { recursive: true, force: true });
  mkdirSync(appDir, { recursive: true });
  const toolDirectory = path.join(work, "tools");
  const tool = await fetchTools(toolDirectory);
  const env = {
    ...process.env,
    // The tools are AppImages too, which then need no FUSE.
    APPIMAGE_EXTRACT_AND_RUN: "1",
    ARCH: "x86_64",
    // The system's libraries come stripped.
    NO_STRIP: "1",
    PATH: `${toolDirectory}:${process.env.PATH}`,
  };

  const { directory, files } = discoverWebKit(
    execFileSync("dpkg-query", ["-L", "libwebkitgtk-6.0-4"], {
      encoding: "utf8",
    }),
  );
  for (const source of files) {
    requireValue(existsSync(source), `Missing ${source}`);
    const target = path.join(appDir, source);
    mkdirSync(path.dirname(target), { recursive: true });
    copyFileSync(source, target);
    chmodSync(target, statSync(source).mode);
  }
  const deployed = libraries.map((name) => {
    const file = path.join(libraryDirectory, name);
    requireValue(existsSync(file), `Missing ${file}`);
    return `--library=${file}`;
  });
  execFileSync(
    tool["linuxdeploy-x86_64.AppImage"],
    ["--appdir", appDir, ...deployed],
    { env, stdio: "inherit" },
  );

  const webkit = realpathSync(
    path.join(appDir, "usr/lib/libwebkitgtk-6.0.so.4"),
  );
  if (!webkit.startsWith(appDir + path.sep))
    throw new Error("WebKit escaped staging directory");
  const bytes = readFileSync(webkit);
  relocateHelpers(bytes, directory);
  writeFileSync(webkit, bytes);
  const share = path.join(appDir, "usr/share");
  cpSync("/usr/share/glib-2.0/schemas", path.join(share, "glib-2.0/schemas"), {
    recursive: true,
  });
  execFileSync("glib-compile-schemas", [path.join(share, "glib-2.0/schemas")]);
  // Map ./w/lib/... inside $APPDIR/usr to $APPDIR/usr/lib/... so WebKit's
  // relocated PKGLIBEXECDIR resolves both outside and inside bwrap's sandbox.
  symlinkSync(".", path.join(appDir, "usr/w"));
  addApp(appDir, archive, root);
  writeFileSync(
    path.join(appDir, "webkit-helpers.json"),
    JSON.stringify({ directory, files }),
  );
  const output = path.join(build, appImageName(platform, version));
  rmSync(output, { force: true });
  execFileSync(
    tool["appimagetool-x86_64.AppImage"],
    [
      "--no-appstream",
      "--runtime-file",
      tool["runtime-x86_64"],
      appDir,
      output,
    ],
    { env, stdio: "inherit" },
  );
  const header = readFileSync(output).subarray(0, 11);
  requireValue(
    header.subarray(0, 4).equals(Buffer.from("\x7fELF", "latin1")) &&
      header.subarray(8, 11).equals(Buffer.from("AI\x02", "latin1")),
    `${path.basename(output)} is not an AppImage`,
  );
  console.log(`Built ${path.relative(root, output)}`);
  checksums(build);
  return output;
}

if (
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
) {
  try {
    await buildAppImage();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
