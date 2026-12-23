import { it, expect, vi } from "vitest";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { stageWebView2, payloadScript } from "./package-windows.mjs";

it("defers prerequisites and legacy removal until after directory selection and shutdown", () => {
  const script = readFileSync("installer/windows.nsi", "utf8").replace(
    '!include "windows.nsh"',
    () => readFileSync("installer/windows.nsh", "utf8"),
  );
  const init = script.match(/Function \.onInit\b([\s\S]*?)FunctionEnd/)![1];
  const customInit = script.match(/!macro customInit\b([\s\S]*?)!macroend/)![1];
  expect(init).toContain("!insertmacro customInit");
  expect(customInit).toMatch(/"\/UPDATE"[\s\S]*SetSilent silent/);
  expect(init + customInit).not.toMatch(
    /EnsureWebView2|AstrLinkInstallVcRuntime|AstrLinkRemoveLegacyInstall|AstrLinkStopProcesses/,
  );
  const sections = [
    ...script.matchAll(/^Section([^\n]*)\n([\s\S]*?)^SectionEnd/gm),
  ];
  expect(script.indexOf("!insertmacro MUI_PAGE_DIRECTORY")).toBeGreaterThan(-1);
  expect(sections[0].index).toBeGreaterThan(
    script.indexOf("!insertmacro MUI_PAGE_DIRECTORY"),
  );
  expect(sections.map((m) => m[1].trim())).toEqual([
    '"-AstrLinkProcesses"',
    '"-AstrLinkPrerequisites"',
    "",
    '"Uninstall"',
  ]);
  expect(sections[0][2].trim()).toBe("Call AstrLinkStopProcesses");
  expect(sections[1][2].trim().split(/\s*\r?\n\s*/)).toEqual([
    "Call EnsureWebView2",
    "!insertmacro AstrLinkInstallVcRuntime",
    "!insertmacro AstrLinkRemoveLegacyInstall",
  ]);
  expect(sections[2][2]).toContain('File /r /x "astrlink-setup-*.exe"');
});

it("requires an authenticated Evergreen bootstrapper", async () => {
  const root = mkdtempSync(path.join(tmpdir(), "webview2-"));
  try {
    const verify = vi.fn(() => {
      throw new Error("invalid signature");
    });
    await expect(
      stageWebView2(root, async () => Buffer.from("fixture"), verify),
    ).rejects.toThrow("invalid signature");
    expect(JSON.stringify(verify.mock.calls[0][1])).toContain(
      "Get-AuthenticodeSignature",
    );
    expect(payloadScript(root, ["MicrosoftEdgeWebview2Setup.exe"])).toContain(
      'Delete "$INSTDIR\\MicrosoftEdgeWebview2Setup.exe"',
    );
    expect(() => payloadScript(root, ["$INSTDIR"])).toThrow("Unsafe");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

it("keeps the current user, upgrade, lock and toast hooks", () => {
  const script =
    readFileSync("installer/windows.nsi", "utf8") +
    readFileSync("installer/windows.nsh", "utf8");
  for (const hook of [
    "RequestExecutionLevel user",
    "InstallDirRegKey HKCU",
    "--nsgo-register-toast=",
    "--nsgo-unregister-toast",
    "AstrLinkSameUser",
    "AstrLinkWaitForFiles",
    "/UPDATE",
    "/ARGS",
    "/R",
    "AstrLinkInstallVcRuntime",
    "AstrLinkRemoveLegacyInstall",
    "MicrosoftEdgeWebview2Setup.exe",
    "3010",
  ])
    expect(script).toContain(hook);
  expect(script).not.toContain('RMDir /r "$INSTDIR"');
});
