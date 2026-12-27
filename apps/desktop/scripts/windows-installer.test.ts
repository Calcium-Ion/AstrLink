import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, it } from "vitest";
import { payloadScript } from "./package-windows.mjs";

function script(file: string) {
  return readFileSync(file, "utf8")
    .replace(/^\s*;.*$/gm, "")
    .replace(/\r?\n\s*/g, "\n");
}

function block(source: string, start: string, end: string) {
  const from = source.indexOf(start + "\n");
  expect(from, start).toBeGreaterThanOrEqual(0);
  const to = source.indexOf("\n" + end, from);
  expect(to, end).toBeGreaterThan(from);
  return source.slice(from, to);
}

function inOrder(source: string, ...steps: string[]) {
  let offset = 0;
  for (const step of steps) {
    const index = source.indexOf(step, offset);
    expect(index, step).toBeGreaterThanOrEqual(offset);
    offset = index + step.length;
  }
}

const nsi = script("installer/windows.nsi");
const nsh = script("installer/windows.nsh");
const uninstall = block(nsi, 'Section "Uninstall"', "SectionEnd");
const stop = block(nsh, "Function ${UN}AstrLinkStopProcesses", "FunctionEnd");
const fail = "SetErrorLevel 1603\nAbort";

it("rechecks locks after prerequisites and only publishes a successful extraction", () => {
  expect(nsi).toMatch(/^AllowSkipFiles off$/m);
  const install = nsi.slice(
    nsi.indexOf("Section "),
    nsi.indexOf('Section "Uninstall"'),
  );
  inOrder(
    install,
    "Call EnsureWebView2",
    "!insertmacro AstrLinkInstallVcRuntime",
    "!insertmacro AstrLinkRemoveLegacyInstall",
    "Call AstrLinkStopProcesses\nClearErrors\nCall AstrLinkCheckManagedDirs\nFile /r",
    "\n${If} ${Errors}\n" + fail + "\n${EndIf}",
    "WriteUninstaller",
    'WriteRegStr HKCU "${APP_KEY}" "DisplayVersion"',
    "CreateShortcut",
  );
  expect(install.slice(0, install.indexOf("File /r"))).not.toMatch(
    /WriteUninstaller|WriteReg|CreateShortcut/i,
  );
});

it("gives each file its own deadline and propagates either lock failure", () => {
  const busy = block(nsh, "Function ${UN}AstrLinkFileBusy", "FunctionEnd");
  inOrder(
    busy,
    '!if "${UN}" == "un."',
    "StrCpy $1 0x40010000",
    "!else",
    "StrCpy $1 0x40000000",
    "kernel32::CreateFileW(w r0, i r1, i 1, p 0, i 3",
  );
  const wait = block(nsh, "Function ${UN}AstrLinkWaitForFile", "FunctionEnd");
  inOrder(
    wait,
    "StrCpy $2 0\n${Do}",
    "Call ${UN}AstrLinkFileBusy",
    "${If} $1 = 0\nStrCpy $0 1\n${ExitDo}",
    "${If} $2 >= 80",
    "StrCpy $0 0\n${ExitDo}",
    "Sleep 250\nIntOp $2 $2 + 1",
    "Exch $0",
  );
  const files = block(nsh, "Function ${UN}AstrLinkWaitForFiles", "FunctionEnd");
  const check = "Call ${UN}AstrLinkWaitForFile\nPop $2";
  inOrder(
    files,
    'Push "$INSTDIR\\${ASTRLINK_EXE}"',
    check,
    "${If} $2 = 1",
    '"$INSTDIR\\bin\\*"',
    'Push "$INSTDIR\\bin\\$1"',
    check,
    "${If} $2 = 0\n${ExitDo}",
    "FindClose",
    "Exch $2",
  );
  inOrder(
    stop,
    "Call ${UN}AstrLinkWaitForFiles\nPop $R0\n${If} $R0 != 1",
    fail,
  );
});

it("aborts on both legacy launch and exit failures before removing login keys", () => {
  const legacy = block(nsh, "!macro AstrLinkRemoveLegacyInstall", "!macroend");
  inOrder(
    legacy,
    "ClearErrors\nExecWait '\"$0\" /S _?=$1' $2\n${If} ${Errors}",
    "/SD IDOK\n" + fail,
    "${If} $2 != 0",
    "/SD IDOK\n" + fail,
    'Delete "$0"',
    'DeleteRegValue HKCU "${ASTRLINK_RUN_KEY}"',
  );
});

function fixturePayload(root: string) {
  const files = [
    "AstrLink.exe",
    "bin/DirectML.dll",
    "licenses/LICENSES/license.txt",
    "notices/worker/notice.txt",
  ];
  for (const file of files) {
    mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    writeFileSync(path.join(root, file), "fixture");
  }
  const generated = payloadScript(root, [
    "AstrLink.exe",
    "bin",
    "licenses",
    "notices",
  ]);
  return { files, generated };
}

it("checks managed paths parent first and verifies every owned file after deletion", ({
  onTestFinished,
}) => {
  const root = mkdtempSync(path.join(tmpdir(), "astrlink-payload-"));
  onTestFinished(() => rmSync(root, { recursive: true, force: true }));
  const { files, generated } = fixturePayload(root);
  const checks = block(
    generated,
    "!macro AstrLinkCheckPayloadPaths UN",
    "!macroend",
  );
  const remove = block(generated, "!macro AstrLinkRemoveFiles", "!macroend");
  for (const file of files) {
    const parts = file.split("/");
    const target = '"$INSTDIR\\' + parts.join("\\") + '"';
    inOrder(
      checks,
      ...parts.map(
        (_, i) =>
          'Push "$INSTDIR\\' +
          parts.slice(0, i + 1).join("\\") +
          '"\nCall ${UN}AstrLinkCheckNotReparse',
      ),
    );
    inOrder(
      remove,
      "Delete " + target,
      "${FileExists} " + target + " ${|} SetErrors",
    );
  }
  expect(remove).not.toContain("RMDir");
  expect(generated).not.toMatch(/RMDir \/r/i);
  const guard = block(
    nsh,
    "Function ${UN}AstrLinkCheckNotReparse",
    "FunctionEnd",
  );
  inOrder(
    guard,
    "kernel32::GetFileAttributesW",
    "${If} $1 <> -1",
    "IntOp $1 $1 & 0x400 ; FILE_ATTRIBUTE_REPARSE_POINT",
    "${If} $1 <> 0",
    fail,
  );
  const managed = block(
    nsh,
    "Function ${UN}AstrLinkCheckManagedDirs",
    "FunctionEnd",
  );
  expect(managed).toContain('!insertmacro AstrLinkCheckPayloadPaths "${UN}"');
  inOrder(
    stop,
    "Call ${UN}AstrLinkCheckManagedDirs",
    "Call ${UN}AstrLinkProcesses",
  );
});

it("compiles the installer and uninstaller with NSIS 3", ({
  onTestFinished,
  skip,
}) => {
  const flag = process.platform === "win32" ? "/" : "-";
  const version = spawnSync("makensis", [flag + "VERSION"], {
    encoding: "utf8",
  });
  if (version.error) {
    if ("code" in version.error && version.error.code === "ENOENT") {
      skip("makensis is not on PATH");
    }
    throw version.error;
  }
  expect(version.status, version.stderr).toBe(0);
  expect(version.stdout).toMatch(/^v?3\./);

  const root = mkdtempSync(path.join(tmpdir(), "astrlink-nsis-"));
  onTestFinished(() => rmSync(root, { recursive: true, force: true }));
  const staging = path.join(root, "build/staging");
  const payload = path.join(root, "build/windows-amd64");
  mkdirSync(staging, { recursive: true });
  mkdirSync(path.join(root, "installer"));
  for (const file of ["installer/windows.nsi", "installer/windows.nsh"]) {
    copyFileSync(file, path.join(root, file));
  }
  writeFileSync(
    path.join(staging, "payload.nsh"),
    fixturePayload(payload).generated,
  );
  writeFileSync(
    path.join(staging, "vc_redist.x64.nsh"),
    '!define ASTRLINK_VC_RUNTIME_VERSION "14.0.0.0"\n',
  );
  for (const file of ["vc_redist.x64.exe", "MicrosoftEdgeWebview2Setup.exe"]) {
    writeFileSync(path.join(staging, file), "fixture");
  }
  execFileSync(
    "makensis",
    [flag + "V3", flag + "DVERSION=1.0.0", "installer/windows.nsi"],
    { cwd: root },
  );
});

it("keeps registration until shutdown and removal of all owned files succeed", () => {
  expect(block(nsh, "!macro customUnInstall", "!macroend")).toContain(
    "Call un.AstrLinkStopProcesses",
  );
  inOrder(
    uninstall,
    "!insertmacro customUnInstall",
    "--nsgo-unregister-toast",
    "Call un.AstrLinkCheckManagedDirs",
    'Push "$INSTDIR\\AstrLink.exe"',
    "Call un.AstrLinkWaitForFile\nPop $0\n${If} $0 != 1",
    fail,
    "ClearErrors\nCall un.AstrLinkCheckManagedDirs\n!insertmacro AstrLinkRemoveFiles\n${If} ${Errors}",
    '${OrIf} ${FileExists} "$INSTDIR\\AstrLink.exe"',
    fail,
    "!insertmacro AstrLinkRemoveEmptyDirs",
    "Call un.AstrLinkRemoveLoginEntry",
    'DeleteRegKey HKCU "${APP_KEY}"',
  );
  expect(
    uninstall.slice(0, uninstall.indexOf("!insertmacro AstrLinkRemoveFiles")),
  ).not.toContain("DeleteRegKey");
});

it("waits for the smoke desktop and its Core before starting the uninstaller", () => {
  const smoke = script("scripts/verify-windows-package.ps1");
  inOrder(
    smoke,
    "function Stop-SmokeDesktop",
    "Stop-Process -InputObject $desktopProcess",
    "$desktopProcess.WaitForExit(",
    "$coreProcess.WaitForExit(",
    "$desktopProcess.Dispose()",
    "$coreProcess.Dispose()",
    "$owner.ParentProcessId -ne $desktop.Id",
    '$owner.ExecutablePath -ne $files["astrlink-core.exe"]',
    "GetProcessById($owner.ProcessId)",
    "$null = $smokeCore.Handle",
    "Stop-SmokeDesktop $desktop $smokeCore",
    'Start-Process -FilePath "$installDir\\Uninstall.exe"',
    "$exited = $uninstall.WaitForExit(120000)",
    "$uninstall.ExitCode -ne 0",
    "exit code $($uninstall.ExitCode)",
    '"timeout"',
    "Remaining payload",
    '"uninstall.log"',
    "throw $report",
    "Uninstall left an owned file",
  );
});

it("only clears NSGo login values for this copy's quoted or unquoted command", () => {
  const login = block(
    nsh,
    "Function un.AstrLinkRemoveLoginEntry",
    "FunctionEnd",
  );
  const run = 'HKCU "${ASTRLINK_RUN_KEY}" "com.astrlink.desktop"';
  inOrder(
    login,
    "ReadRegStr $0 " + run,
    "${If} $0 == '\"$INSTDIR\\AstrLink.exe\" --nsgo-launched-at-login'",
    "${OrIf} $0 == '$INSTDIR\\AstrLink.exe --nsgo-launched-at-login'",
    "DeleteRegValue " + run,
    'DeleteRegValue HKCU "${ASTRLINK_APPROVED_KEY}" "com.astrlink.desktop"',
    "${EndIf}",
  );
});

it("reads /UPDATE and /R only before /ARGS (space or tab) and relaunches with the raw tail", () => {
  const split = block(nsh, "Function AstrLinkSplitArgs", "FunctionEnd");
  inOrder(
    split,
    'StrCpy $AstrLinkLegacyArgs ""',
    "${If} $7 == '\"'",
    "${ElseIf} $4 = 0",
    '${If} $7 == " "',
    '${OrIf} $7 == "$\\t"',
    "${ElseIf} $5 = 1",
    "StrCpy $8 $0 5 $3",
    '${If} $8 == "/ARGS"',
    "IntOp $9 $3 + 5",
    "StrCpy $8 $0 1 $9",
    '${If} $8 == ""',
    '${OrIf} $8 == " "',
    '${OrIf} $8 == "$\\t"',
    '${If} $3 = 0\nStrCpy $1 ""',
    'StrCpy $AstrLinkLegacyArgs $0 "" $9',
  );
  const init = block(nsh, "!macro customInit", "!macroend");
  expect(init).toContain(
    [
      "${GetParameters} $0",
      "Push $0",
      "Call AstrLinkSplitArgs",
      "Pop $0",
      '${GetOptions} $0 "/UPDATE" $1',
      "${IfNot} ${Errors}",
      "SetSilent silent",
      '${GetOptions} $0 "/R" $1',
      "${IfNot} ${Errors}",
      "StrCpy $AstrLinkLegacyRelaunch 1",
    ].join("\n"),
  );
  const install = block(nsh, "!macro customInstall", "!macroend");
  expect(install).not.toMatch(/GetParameters|GetOptions|\$CMDLINE/);
  expect(install).toContain(
    "${If} $AstrLinkLegacyRelaunch == 1\n" +
      "Exec '\"$INSTDIR\\${ASTRLINK_EXE}\" $AstrLinkLegacyArgs'",
  );
});
