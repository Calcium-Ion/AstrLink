import { it, expect, vi } from "vitest";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { stageWebView2, payloadScript } from "./package-windows.mjs";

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
