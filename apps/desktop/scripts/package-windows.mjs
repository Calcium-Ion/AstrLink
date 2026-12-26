import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, statSync, writeFileSync } from "node:fs";
import path from "node:path";
import { recordPayload, stageInstaller } from "./package-updates.mjs";
import { downloadWithRetry } from "./download-with-retry.mjs";

const bootstrapper = "MicrosoftEdgeWebview2Setup.exe";
const evergreen = "https://go.microsoft.com/fwlink/p/?LinkId=2124703";

export async function stageWebView2(
  staging,
  download = downloadWithRetry,
  run = execFileSync,
) {
  const file = path.join(staging, bootstrapper);
  writeFileSync(file, await download(evergreen, bootstrapper));
  // Evergreen changes in place. Authenticate the publisher and certificate
  // chain of the exact bytes embedded by NSIS.
  run(
    "powershell.exe",
    [
      "-NoProfile",
      "-NonInteractive",
      "-Command",
      "$ErrorActionPreference='Stop'; $s=Get-AuthenticodeSignature -LiteralPath $env:ASTRLINK_WEBVIEW2; " +
        "if ($s.Status -ne 'Valid' -or $s.SignerCertificate.Subject -notmatch '(^|,\\s*)O=Microsoft Corporation(,|$)') { throw 'Invalid Microsoft WebView2 signature' }",
    ],
    { env: { ...process.env, ASTRLINK_WEBVIEW2: file }, stdio: "inherit" },
  );
}

// Generate explicit deletion commands. Removing the entire installation
// directory could erase user files in a custom or portable location.
export function payloadScript(dir, entries) {
  const checks = [];
  const files = [];
  const directories = [];
  const visit = (name) => {
    if (/["$\r\n]/.test(name)) throw new Error("Unsafe installer path");
    const source = path.join(dir, name);
    const target = '"$INSTDIR\\' + name.replaceAll("/", "\\") + '"';
    // Check each parent before inspecting children, including nested notices.
    checks.push(`Push ${target}`, "Call ${UN}AstrLinkCheckNotReparse");
    if (statSync(source).isDirectory()) {
      for (const child of readdirSync(source)) visit(path.join(name, child));
      directories.push(`RMDir ${target}`);
    } else {
      files.push(target);
    }
  };
  entries.forEach(visit);
  // Keep Delete failures visible to the caller. Nonempty directories may
  // contain user files and are cleaned up separately, on a best-effort basis.
  return [
    "!macro AstrLinkCheckPayloadPaths UN",
    ...checks,
    "!macroend",
    "!macro AstrLinkRemoveFiles",
    ...files.map((file) => `Delete ${file}`),
    ...files.map(
      (file) => `\${IfThen} \${FileExists} ${file} \${|} SetErrors \${|}`,
    ),
    "!macroend",
    "!macro AstrLinkRemoveEmptyDirs",
    ...directories,
    "!macroend",
    "",
  ].join("\n");
}

export async function packageWindows({ root, dir, profile }) {
  const staging = path.join(root, "build/staging");
  const entries = recordPayload(dir);
  writeFileSync(path.join(staging, "payload.nsh"), payloadScript(dir, entries));
  await stageWebView2(staging);
  const nsis = path.join(
    process.env["ProgramFiles(x86)"] ?? "C:\\Program Files (x86)",
    "NSIS",
    "makensis.exe",
  );
  execFileSync(
    existsSync(nsis) ? nsis : "makensis.exe",
    [
      "/V3",
      "/DVERSION=" + profile.version,
      path.join(root, "installer/windows.nsi"),
    ],
    { cwd: root, stdio: "inherit" },
  );
  stageInstaller(root, dir, "install.ps1");
}
