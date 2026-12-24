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
import {
  apiProbeSource,
  patchedModule,
  patchFiles,
  stageModule,
} from "./stage-nsgo.mjs";
import { verifyBuildSettings, verifyDesktop } from "./verify-desktop.mjs";

const names = [
  "nsgo-v0.7.0-1-webview-transparency.patch",
  "nsgo-v0.7.0-2-webview-drag-regions.patch",
  "nsgo-v0.7.0-3-secondary-tray-click.patch",
  "nsgo-v0.7.0-4-linux-inactive-show.patch",
  "nsgo-v0.7.0-5-window-focus.patch",
  "nsgo-v0.7.0-6-windows-close-and-login.patch",
];

const windowMethods = `package desktop
import "github.com/nsgo-dev/nsgo/core"
type Window struct{}
type Tray struct{}
func (*Tray) OnSecondaryClick(func()) {}
func (*Window) ShowInactive() {}
func (*Window) Focused() bool { return false }
func (*Window) OnFocus(*core.Scope, func(bool)) {}
func (*Window) RequestClose() {}
`;

const dirs: string[] = [];
afterEach(() => {
  for (const dir of dirs.splice(0))
    rmSync(dir, { recursive: true, force: true });
});
function fixture() {
  const root = mkdtempSync(path.join(tmpdir(), "nsgo-fixture-"));
  dirs.push(root);
  const Dir = path.join(root, "source");
  mkdirSync(path.join(Dir, "core"), { recursive: true });
  mkdirSync(path.join(Dir, "desktop"));
  writeFileSync(path.join(Dir, "go.mod"), "module github.com/nsgo-dev/nsgo\n");
  writeFileSync(
    path.join(Dir, "core/core.go"),
    `package core
type Ref struct{}
type Bounds struct{}
type Scope struct{}
func (*Ref) SetWebTransparent(bool) {}
func (*Ref) SetWebDragRegions([]Bounds) {}
func (*Ref) OnWebCreated(*Scope, func()) {}
`,
  );
  writeFileSync(path.join(Dir, "desktop/window.go"), windowMethods);
  writeFileSync(path.join(Dir, "test"), "one\n", { mode: 0o444 });
  const patches = path.join(root, "patches");
  mkdirSync(patches);
  const patch = (n: number, from: string, to: string) =>
    writeFileSync(
      path.join(patches, names[n - 1]),
      `--- a/test\n+++ b/test\n@@ -1 +1 @@\n-${from}\n+${to}\n`,
    );
  for (let n = names.length; n > 0; n--)
    patch(n, n === 1 ? "one" : String(n - 1), String(n));
  return { root, info: { Dir, Sum: "h1:fixture" }, patches, patch };
}

it("requires exactly the six patches before downloading, staging or verifying", () => {
  const { root, patches, patch } = fixture();
  expect(patchFiles(root).map((file) => path.basename(file))).toEqual(names);
  for (const [i, name] of names.entries()) {
    rmSync(path.join(patches, name));
    expect(() => patchedModule(root)).toThrow("missing " + name);
    patch(i + 1, "from", "to");
  }
  writeFileSync(path.join(patches, "other.patch"), "");
  expect(() =>
    verifyDesktop({
      root,
      dir: root,
      platform: "linux-amd64",
      profile: desktopProfile(false, {}),
    }),
  ).toThrow("unexpected other.patch");
  rmSync(patches, { recursive: true });
  expect(() => patchedModule(root)).toThrow("missing " + names[0]);
});

it("requires a pure Go Linux host so the launcher can preserve GTK's native environment", () => {
  const profile = desktopProfile(false, {});
  const settings = [{ Key: "-tags", Value: "astrlink_assets,nsgo_release" }];
  const check = () => verifyBuildSettings(settings, "linux-amd64", profile);
  expect(check).toThrow("CGO_ENABLED=0");
  settings.push({ Key: "CGO_ENABLED", Value: "1" });
  expect(check).toThrow("CGO_ENABLED=0");
  settings[1].Value = "0";
  expect(check).not.toThrow();
  settings[0].Value = "nsgo_release";
  expect(check).toThrow("asset build tags");
});

it("hashes and applies in order outside the module cache", () => {
  const { root, info, patch } = fixture();
  const read = (dir: string) => readFileSync(path.join(dir, "test"), "utf8");
  const result = patchedModule(root, { info });
  expect(read(result)).toBe("6\n");
  expect(patchedModule(root, { info })).toBe(result);
  expect(read(info.Dir)).toBe("one\n");
  patch(6, "5", "changed");
  expect(read(patchedModule(root, { info }))).toBe("changed\n");
  expect(patchedModule(root, { info: { ...info, Sum: "changed" } })).not.toBe(
    result,
  );
  patch(2, "missing", "broken");
  expect(() => patchedModule(root, { info })).toThrow();
  expect(read(result)).toBe("6\n");
  expect(read(info.Dir)).toBe("one\n");
});

it("compiles the patch interfaces on a fresh copy and every cache hit", () => {
  const { root, info } = fixture();
  for (const signature of [
    "SetWebTransparent(bool)",
    "SetWebDragRegions([]core.Bounds)",
    "OnWebCreated(*core.Scope, func())",
    "OnSecondaryClick(func())",
    "ShowInactive()",
    "Focused() bool",
    "OnFocus(*core.Scope, func(bool))",
    "RequestClose()",
  ])
    expect(apiProbeSource).toContain(signature);
  const file = (dir: string) => path.join(dir, "desktop/window.go");
  writeFileSync(file(info.Dir), windowMethods.replace("RequestClose", "Close"));
  expect(() => patchedModule(root, { info })).toThrow(/RequestClose/);
  writeFileSync(file(info.Dir), windowMethods);
  const cached = patchedModule(root, { info });
  const core = path.join(cached, "core/core.go");
  const methods = readFileSync(core, "utf8");
  writeFileSync(core, methods.replace("OnWebCreated", "OnWebLoad"));
  expect(() => patchedModule(root, { info })).toThrow(/OnWebCreated/);
  writeFileSync(core, methods);
  writeFileSync(
    file(cached),
    windowMethods
      .replace("Focused() bool", "Focused() string")
      .replace("return false", 'return ""'),
  );
  expect(() => patchedModule(root, { info })).toThrow(/Focused/);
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
